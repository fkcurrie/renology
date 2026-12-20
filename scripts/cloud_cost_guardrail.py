#!/usr/bin/env python3
"""
scripts/cloud_cost_guardrail.py - Daily Cloud Cost & Free-Tier Watchdog
Audits Renology (solaria-solar), ANRAN (anran-cameras), and cottage Vertex AI
usage (gca-gke-2025) to keep total monthly GCP spend near CA$0.

Checks:
  1. Cloud Run config invariants (min-instances=0, memory<=256Mi, no CPU boost, IAP on)
  2. Cloud Run 24h request logs: detects hidden long-polling (>=5s avg on non-stream paths)
     and projects monthly vCPU-seconds against the 180,000 vCPU-s Always-Free tier
  3. Combined Artifact Registry storage vs 500 MB Always-Free tier
  4. GCS gs://anran-cameras-clips total size vs 2 GiB cap
  5. Cottage 24h Vertex AI call counts (renology Advisor + anran-beemonitor)

Silent when healthy; emails frank@sfle.ca immediately on any critical cost regression.
"""

import argparse
import datetime
import json
import os
import re
import subprocess
import sys
from collections import defaultdict
from pathlib import Path
from typing import Any, Dict, List, Tuple

REAL_HOME = "/home/fcurrie"
STATE_DIR = Path(REAL_HOME) / ".local/state/cloud-cost-guardrail"
LATEST_FILE = STATE_DIR / "latest.json"
STATE_FILE = STATE_DIR / "state.json"

MAIL_VENV_PY = "/home/fcurrie/Projects/sfle-gmail-email-agent/.venv/bin/python"
MAIL_CONFIG = "/home/fcurrie/.config/sfle-gmail-email-agent/config.yaml"
ALERT_RECIPIENT = "frank@sfle.ca"

FREE_TIER_VCPU_S_MONTH = 180_000.0
WARN_VCPU_S_MONTH = 90_000.0       # 50% of Cloud Run Always-Free tier
FREE_TIER_AR_MB = 500.0
WARN_GCS_MIB = 2048.0              # 2 GiB cap for gs://anran-cameras-clips
MAX_RENOLOGY_NEON_24H = 3
MAX_RENOLOGY_ADVISOR_24H = 22
MAX_ANRAN_VERTEX_24H = 40

# Endpoints legitimately expected to stream or take >5s on user action
EXEMPT_LONG_PATHS = (
    "/api/camera/stream",
    "/api/camera/ingress",
    "/snapshot.jpg",
    "/video.mp4",
)


def run_cmd(cmd: List[str], env_extra: Dict[str, str] | None = None, timeout: int = 35) -> Tuple[int, str, str]:
    env = os.environ.copy()
    env["HOME"] = REAL_HOME
    env["CLOUDSDK_CORE_DISABLE_PROMPTS"] = "1"
    if env_extra:
        env.update(env_extra)
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, env=env, timeout=timeout)
        return proc.returncode, proc.stdout, proc.stderr
    except Exception as exc:
        return 1, "", str(exc)


def parse_mem_mi(mem_str: str) -> int:
    s = (mem_str or "").strip()
    if s.endswith("Mi"):
        return int(s[:-2])
    if s.endswith("Gi"):
        return int(float(s[:-2]) * 1024)
    return 0


def audit_cloud_run_service(
    config_name: str, project: str, region: str, service: str, lookback_hours: int
) -> Dict[str, Any]:
    env = {"CLOUDSDK_ACTIVE_CONFIG_NAME": config_name}
    result: Dict[str, Any] = {
        "project": project,
        "region": region,
        "service": service,
        "critical": [],
        "warnings": [],
    }

    # 1. Service configuration check
    rc, out, err = run_cmd(
        [
            "gcloud", "run", "services", "describe", service,
            "--project", project, "--region", region, "--format=json",
        ],
        env_extra=env,
    )
    if rc != 0:
        result["warnings"].append(f"{service}: failed to describe Cloud Run service ({err.strip()[:120]})")
        return result

    svc = json.loads(out)
    meta_ann = svc.get("metadata", {}).get("annotations", {}) or {}
    tmpl = svc.get("spec", {}).get("template", {}) or {}
    tmpl_ann = tmpl.get("metadata", {}).get("annotations", {}) or {}
    containers = tmpl.get("spec", {}).get("containers", [{}])
    res_lim = (containers[0].get("resources", {}) or {}).get("limits", {}) or {}

    min_scale = int(tmpl_ann.get("autoscaling.knative.dev/minScale", "0") or "0")
    cpu_boost = str(tmpl_ann.get("run.googleapis.com/startup-cpu-boost", "false")).lower() == "true"
    iap_enabled = str(meta_ann.get("run.googleapis.com/iap-enabled", "false")).lower() == "true"
    mem_str = res_lim.get("memory", "")
    cpu_str = res_lim.get("cpu", "1")
    mem_mi = parse_mem_mi(mem_str)
    cpu_val = float(cpu_str) if cpu_str else 1.0

    result["config"] = {
        "revision": svc.get("status", {}).get("latestReadyRevisionName", ""),
        "min_instances": min_scale,
        "memory": mem_str,
        "cpu": cpu_str,
        "cpu_boost": cpu_boost,
        "iap_enabled": iap_enabled,
    }

    if min_scale > 0:
        result["critical"].append(f"{service} ({project}): min-instances={min_scale} (must be 0 for free tier)")
    if not iap_enabled:
        result["critical"].append(f"{service} ({project}): IAP is NOT enabled")
    if mem_mi > 256:
        result["warnings"].append(f"{service} ({project}): memory={mem_str} exceeds 256Mi low-cost target")
    if cpu_boost:
        result["warnings"].append(f"{service} ({project}): startup-cpu-boost=true (disable to save cold-start vCPU)")

    # 2. Request log audit (latency & billable vCPU-s projection)
    since_dt = datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(hours=lookback_hours)
    since_iso = since_dt.strftime("%Y-%m-%dT%H:%M:%SZ")
    log_filter = (
        f'resource.type="cloud_run_revision" '
        f'AND resource.labels.service_name="{service}" '
        f'AND httpRequest.requestUrl!="" '
        f'AND timestamp>="{since_iso}"'
    )
    rc, out, err = run_cmd(
        [
            "gcloud", "logging", "read", log_filter,
            "--project", project, "--limit=5000",
            "--format=value(httpRequest.latency,httpRequest.requestUrl)",
        ],
        env_extra=env,
        timeout=45,
    )
    if rc != 0:
        result["warnings"].append(f"{service}: failed to read request logs ({err.strip()[:120]})")
        return result

    path_counts: Dict[str, int] = defaultdict(int)
    path_lat_s: Dict[str, float] = defaultdict(float)
    total_reqs = 0
    total_billed_s = 0.0
    total_raw_s = 0.0

    for line in out.splitlines():
        parts = line.strip().split("\t")
        if len(parts) < 2:
            parts = line.strip().split()
        if len(parts) < 2:
            continue
        lat_raw, url = parts[0], parts[1]
        try:
            lat_s = float(lat_raw.rstrip("s"))
        except ValueError:
            continue
        path = re.sub(r"^https?://[^/]+", "", url).split("?", 1)[0]
        total_reqs += 1
        total_raw_s += lat_s
        # Cloud Run bills active container time in 100ms increments
        billed_s = max(0.1, lat_s) * cpu_val
        total_billed_s += billed_s
        path_counts[path] += 1
        path_lat_s[path] += lat_s

    scale_to_month = (24.0 * 30.0) / float(lookback_hours)
    proj_month_vcpu_s = round(total_billed_s * scale_to_month, 1)

    top_paths = sorted(
        (
            {
                "path": p,
                "count": c,
                "total_s": round(path_lat_s[p], 2),
                "avg_s": round(path_lat_s[p] / c, 3),
            }
            for p, c in path_counts.items()
        ),
        key=lambda x: x["total_s"],
        reverse=True,
    )

    result["traffic"] = {
        "lookback_hours": lookback_hours,
        "requests": total_reqs,
        "raw_latency_s": round(total_raw_s, 2),
        "est_billed_vcpu_s": round(total_billed_s, 2),
        "projected_monthly_vcpu_s": proj_month_vcpu_s,
        "top_paths": top_paths[:6],
    }

    # Long-poll regression check
    for entry in top_paths:
        if any(entry["path"].endswith(ex) or ex in entry["path"] for ex in EXEMPT_LONG_PATHS):
            continue
        if entry["count"] >= 5 and entry["avg_s"] >= 5.0:
            result["critical"].append(
                f"{service} ({project}): long-polling detected on {entry['path']} "
                f"({entry['count']} reqs in {lookback_hours}h, avg {entry['avg_s']:.1f}s, total {entry['total_s']:.0f}s)"
            )

    return result


def audit_artifact_registry(config_name: str, project: str) -> Dict[str, Any]:
    env = {"CLOUDSDK_ACTIVE_CONFIG_NAME": config_name}
    rc, out, err = run_cmd(
        ["gcloud", "artifacts", "repositories", "list", "--project", project, "--format=json"],
        env_extra=env,
    )
    if rc != 0:
        return {"project": project, "total_mb": 0.0, "error": err.strip()[:120]}
    repos = json.loads(out)
    items = []
    total_mb = 0.0
    for r in repos:
        size_mb = float(r.get("sizeBytes", 0) or 0) / (1024 * 1024)
        total_mb += size_mb
        items.append({"name": r.get("name", "").split("/")[-1], "mb": round(size_mb, 1)})
    return {"project": project, "total_mb": round(total_mb, 1), "repos": items}


def audit_anran_gcs() -> Dict[str, Any]:
    env = {"CLOUDSDK_ACTIVE_CONFIG_NAME": "anran-deploy"}
    rc, out, err = run_cmd(
        ["gcloud", "storage", "du", "-s", "gs://anran-cameras-clips", "--project", "anran-cameras"],
        env_extra=env,
    )
    if rc != 0 or not out.strip():
        return {"bucket": "gs://anran-cameras-clips", "mib": 0.0, "error": err.strip()[:120]}
    try:
        size_bytes = int(out.strip().split()[0])
        return {"bucket": "gs://anran-cameras-clips", "mib": round(size_bytes / (1024 * 1024), 1)}
    except Exception:
        return {"bucket": "gs://anran-cameras-clips", "mib": 0.0, "error": out.strip()[:120]}


def audit_cottage_vertex() -> Dict[str, Any]:
    cmd = [
        "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", "surface-go2",
        (
            "bash -lc '"
            "ren_all=$(journalctl --user -u renology.service --since \"24 hours ago\" --no-pager 2>/dev/null | grep -c \"\\[Advisor\\]\" || true); "
            "ren_neon=$(journalctl --user -u renology.service --since \"24 hours ago\" --no-pager 2>/dev/null | grep \"\\[Advisor\\]\" | grep -c \"gemini-4-neon\" || true); "
            "anran_ai=$(journalctl --user -u anran-beemonitor.service --since \"24 hours ago\" --no-pager 2>/dev/null | grep -v \"skipping scheduled\" | grep -ciE \"completed solar panel visual scan|recorded driveway sighting|cottage inspection.*completed|Gemini 4.0.*failed\" || true); "
            "echo \"$ren_all $ren_neon $anran_ai\""
            "'"
        ),
    ]
    rc, out, err = run_cmd(cmd, timeout=20)
    if rc != 0 or not out.strip():
        return {"reachable": False, "error": (err or out).strip()[:120]}
    parts = out.strip().splitlines()[-1].split()
    try:
        return {
            "reachable": True,
            "renology_advisor_24h": int(parts[0]),
            "renology_neon_24h": int(parts[1]),
            "anran_vertex_24h": int(parts[2]),
        }
    except Exception:
        return {"reachable": False, "error": out.strip()[:120]}


def send_alert_email(subject: str, body: str) -> Tuple[bool, str]:
    """Send alert email to frank@sfle.ca using sfle-gmail-email-agent SMTP over IPv4."""
    helper = """
import email.utils, json, smtplib, socket, sys
from email.message import EmailMessage
from email_agent.config import load_config, resolve_secret_env

orig_getaddrinfo = socket.getaddrinfo
def ipv4_only(host, port, family=0, type=0, proto=0, flags=0):
    return orig_getaddrinfo(host, port, socket.AF_INET, type, proto, flags)
socket.getaddrinfo = ipv4_only

payload = json.load(sys.stdin)
cfg, _ = load_config(payload["config_path"])
acc = next(a for a in cfg.accounts if a.email.lower() == payload["recipient"].lower())
pw = "".join(resolve_secret_env(acc.password_env, cfg).split())
if not pw:
    raise RuntimeError("Empty SMTP password for " + acc.email)

msg = EmailMessage()
msg["From"] = acc.email
msg["To"] = payload["recipient"]
msg["Subject"] = payload["subject"]
msg["Date"] = email.utils.format_datetime(email.utils.parsedate_to_datetime(email.utils.formatdate(localtime=True)))
msg["Message-ID"] = email.utils.make_msgid(domain="sfle.ca")
msg.set_content(payload["body"])

with smtplib.SMTP_SSL("smtp.gmail.com", 465, timeout=15) as smtp:
    smtp.login(acc.email, pw)
    smtp.send_message(msg)
print("SENT_OK")
"""
    payload = json.dumps({
        "config_path": MAIL_CONFIG,
        "recipient": ALERT_RECIPIENT,
        "subject": subject,
        "body": body,
    })
    try:
        proc = subprocess.run(
            [MAIL_VENV_PY, "-c", helper],
            input=payload,
            capture_output=True,
            text=True,
            env={**os.environ, "HOME": REAL_HOME},
            timeout=30,
        )
        if proc.returncode == 0 and "SENT_OK" in proc.stdout:
            return True, "sent"
        return False, (proc.stderr or proc.stdout).strip()
    except Exception as exc:
        return False, str(exc)


def format_report(report: Dict[str, Any]) -> str:
    lines = [
        f"Cloud Cost Guardrail Report ({report['timestamp']})",
        f"Status: {report['status']}",
        "",
        "Cloud Run (Projected Monthly vCPU-s vs 180,000 Free Tier):",
    ]
    for svc in report["cloud_run"]:
        cfg = svc.get("config", {})
        tr = svc.get("traffic", {})
        lines.append(
            f"  - {svc['service']} ({svc['project']}): "
            f"{tr.get('projected_monthly_vcpu_s', 0):,.0f} vCPU-s/mo "
            f"({tr.get('requests', 0)} reqs in {tr.get('lookback_hours', 0)}h, "
            f"mem={cfg.get('memory','?')}, min={cfg.get('min_instances','?')}, "
            f"boost={cfg.get('cpu_boost','?')}, iap={cfg.get('iap_enabled','?')})"
        )
    lines.append(
        f"  Combined Cloud Run: {report['combined_monthly_vcpu_s']:,.0f} / "
        f"{FREE_TIER_VCPU_S_MONTH:,.0f} vCPU-s ({report['free_tier_pct']:.1f}% of free tier)"
    )
    lines.append("")
    lines.append(
        f"Artifact Registry: {report['combined_ar_mb']:.1f} MB combined "
        f"(free tier: {FREE_TIER_AR_MB:.0f} MB)"
    )
    lines.append(
        f"GCS Clips Bucket:  {report['gcs'].get('mib', 0):.1f} MiB "
        f"(warn cap: {WARN_GCS_MIB:.0f} MiB)"
    )
    v = report["cottage_vertex"]
    if v.get("reachable"):
        lines.append(
            f"Cottage Vertex AI (24h): Renology Advisor={v['renology_advisor_24h']} "
            f"(Neon={v['renology_neon_24h']}), ANRAN={v['anran_vertex_24h']}"
        )
    else:
        lines.append(f"Cottage Vertex AI (24h): unreachable ({v.get('error', 'unknown')})")

    if report["critical"]:
        lines.append("")
        lines.append("CRITICAL FINDINGS:")
        for item in report["critical"]:
            lines.append(f"  [!] {item}")
    if report["warnings"]:
        lines.append("")
        lines.append("WARNINGS:")
        for item in report["warnings"]:
            lines.append(f"  [-] {item}")
    return "\n".join(lines)


def main() -> int:
    parser = argparse.ArgumentParser(description="Daily Cloud Cost & Free-Tier Watchdog")
    parser.add_argument("--hours", type=int, default=24, help="Cloud Run log lookback window in hours (default 24)")
    parser.add_argument("--no-email", action="store_true", help="Print report without sending email")
    parser.add_argument("--force-email", action="store_true", help="Send digest email even when healthy")
    args = parser.parse_args()

    ren_cr = audit_cloud_run_service("renology-deploy", "solaria-solar", "us-central1", "renology", args.hours)
    anran_cr = audit_cloud_run_service("anran-deploy", "anran-cameras", "northamerica-northeast1", "anran-dashboard", args.hours)

    ar_ren = audit_artifact_registry("renology-deploy", "solaria-solar")
    ar_anran = audit_artifact_registry("anran-deploy", "anran-cameras")
    gcs = audit_anran_gcs()
    vertex = audit_cottage_vertex()

    combined_vcpu = (
        ren_cr.get("traffic", {}).get("projected_monthly_vcpu_s", 0.0)
        + anran_cr.get("traffic", {}).get("projected_monthly_vcpu_s", 0.0)
    )
    combined_ar_mb = round(ar_ren.get("total_mb", 0.0) + ar_anran.get("total_mb", 0.0), 1)

    critical: List[str] = list(ren_cr["critical"]) + list(anran_cr["critical"])
    warnings: List[str] = list(ren_cr["warnings"]) + list(anran_cr["warnings"])

    if combined_vcpu > WARN_VCPU_S_MONTH:
        critical.append(
            f"Combined Cloud Run projection {combined_vcpu:,.0f} vCPU-s/mo exceeds "
            f"50% of 180,000 vCPU-s free tier"
        )
    if combined_ar_mb > FREE_TIER_AR_MB:
        warnings.append(
            f"Combined Artifact Registry {combined_ar_mb:.1f} MB exceeds 500 MB free tier "
            f"(solaria-solar={ar_ren.get('total_mb', 0):.1f} MB, anran-cameras={ar_anran.get('total_mb', 0):.1f} MB)"
        )
    if gcs.get("mib", 0.0) > WARN_GCS_MIB:
        warnings.append(f"gs://anran-cameras-clips is {gcs['mib']:.1f} MiB (> {WARN_GCS_MIB:.0f} MiB cap)")
    if vertex.get("reachable"):
        if vertex["renology_neon_24h"] > MAX_RENOLOGY_NEON_24H:
            critical.append(
                f"Renology Energy Advisor called gemini-4-neon {vertex['renology_neon_24h']}x in 24h "
                f"(cap: {MAX_RENOLOGY_NEON_24H}/day)"
            )
        if vertex["renology_advisor_24h"] > MAX_RENOLOGY_ADVISOR_24H:
            warnings.append(
                f"Renology Energy Advisor ran {vertex['renology_advisor_24h']}x in 24h "
                f"(cap: {MAX_RENOLOGY_ADVISOR_24H}/day)"
            )
        if vertex["anran_vertex_24h"] > MAX_ANRAN_VERTEX_24H:
            critical.append(
                f"ANRAN Vertex AI ran {vertex['anran_vertex_24h']}x in 24h (cap: {MAX_ANRAN_VERTEX_24H}/day)"
            )

    status = "CRITICAL" if critical else ("WARNING" if warnings else "HEALTHY")
    report = {
        "timestamp": datetime.datetime.now().astimezone().isoformat(timespec="seconds"),
        "status": status,
        "cloud_run": [ren_cr, anran_cr],
        "combined_monthly_vcpu_s": round(combined_vcpu, 1),
        "free_tier_pct": round((combined_vcpu / FREE_TIER_VCPU_S_MONTH) * 100.0, 2),
        "artifact_registry": [ar_ren, ar_anran],
        "combined_ar_mb": combined_ar_mb,
        "gcs": gcs,
        "cottage_vertex": vertex,
        "critical": critical,
        "warnings": warnings,
    }

    STATE_DIR.mkdir(parents=True, exist_ok=True)
    LATEST_FILE.write_text(json.dumps(report, indent=2), encoding="utf-8")

    summary = format_report(report)
    print(summary)

    prev_state: Dict[str, Any] = {}
    if STATE_FILE.exists():
        try:
            prev_state = json.loads(STATE_FILE.read_text(encoding="utf-8"))
        except Exception:
            prev_state = {}

    should_email = args.force_email
    now_ts = datetime.datetime.now(datetime.timezone.utc).timestamp()

    if critical:
        last_crit_ts = float(prev_state.get("last_critical_email_ts", 0))
        if prev_state.get("last_critical") != critical or (now_ts - last_crit_ts) >= 24 * 3600:
            should_email = True
    elif warnings:
        # Storage warnings only email every 14 days unless storage jumped by >150 MB
        last_warn_ts = float(prev_state.get("last_warning_email_ts", 0))
        prev_ar = float(prev_state.get("last_ar_mb", 0))
        if (now_ts - last_warn_ts) >= 14 * 86400 or (combined_ar_mb - prev_ar) >= 150.0:
            should_email = True

    if should_email and not args.no_email:
        subj = f"[GCP Cost Guardrail] {status}: Renology & ANRAN ({report['free_tier_pct']:.1f}% Cloud Run free tier)"
        ok, detail = send_alert_email(subj, summary)
        print(f"Email dispatch: ok={ok} ({detail})")
        if ok:
            if critical:
                prev_state["last_critical_email_ts"] = now_ts
                prev_state["last_critical"] = critical
            if warnings:
                prev_state["last_warning_email_ts"] = now_ts
                prev_state["last_ar_mb"] = combined_ar_mb
            STATE_FILE.write_text(json.dumps(prev_state, indent=2), encoding="utf-8")

    return 2 if critical else 0


if __name__ == "__main__":
    sys.exit(main())
