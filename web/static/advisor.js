(() => {
  const REFRESH_MS = 120000;

  function esc(str) {
    return String(str == null ? '' : str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  function fmtTime(iso) {
    if (!iso) return '--';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '--';
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  }

  function renderAdvisor(rep) {
    const sec = document.getElementById('advisorSection');
    if (!sec || !rep) return;
    const mode = (rep.power_mode || 'NORMAL').toUpperCase();
    sec.dataset.mode = mode.toLowerCase();

    const modeBadge = document.getElementById('advisorModeBadge');
    if (modeBadge) {
      modeBadge.textContent = mode;
      modeBadge.className = `advisor-mode-badge mode-${mode.toLowerCase()}`;
    }

    const headEl = document.getElementById('advisorHeadline');
    if (headEl) headEl.textContent = rep.headline || `${mode} energy mode active`;

    const diagEl = document.getElementById('advisorDiagnosis');
    if (diagEl) diagEl.textContent = rep.diagnosis || '';

    const metaEl = document.getElementById('advisorMeta');
    if (metaEl) {
      const bits = [];
      if (rep.model) bits.push(rep.model + (rep.thinking_level ? ` (${rep.thinking_level})` : ''));
      if (rep.generated_at) bits.push(`Updated ${fmtTime(rep.generated_at)}`);
      metaEl.textContent = bits.join(' · ');
    }

    const pillsEl = document.getElementById('advisorPills');
    if (pillsEl) {
      const pills = [];
      if (rep.est_runway_hours > 0) {
        pills.push(`<span class="advisor-pill">⏱️ Runway: <strong>~${rep.est_runway_hours.toFixed(0)}h</strong> to 15%</span>`);
      }
      if (rep.expected_harvest_24h_wh != null) {
        pills.push(`<span class="advisor-pill">☀️ 24h Est: <strong>${Math.round(rep.expected_harvest_24h_wh)} Wh</strong></span>`);
      }
      if (rep.bms_unlock_estimate) {
        pills.push(`<span class="advisor-pill">🧊 BMS: <strong>${esc(rep.bms_unlock_estimate)}</strong></span>`);
      }
      if (rep.camera_policy && rep.camera_policy.snapshot_interval_min) {
        const p = rep.camera_policy;
        const extras = [
          p.allow_panorama ? 'Pano ✓' : 'Pano paused',
          p.allow_night_watch ? 'NightWatch ✓' : 'NightWatch paused',
        ].join(' · ');
        pills.push(`<span class="advisor-pill">📷 ANRAN: <strong>${p.snapshot_interval_min}m</strong> snaps (${extras})</span>`);
      }
      if (rep.forecast_summary && rep.forecast_summary.next_sunny_window) {
        pills.push(`<span class="advisor-pill">🌤️ Next Sun: <strong>${esc(rep.forecast_summary.next_sunny_window)}</strong></span>`);
      }
      pillsEl.innerHTML = pills.join('');
    }

    const anomEl = document.getElementById('advisorAnomaly');
    if (anomEl) {
      if (rep.anomaly_detected && rep.anomaly_summary) {
        anomEl.textContent = `⚠️ Anomaly: ${rep.anomaly_summary}`;
        anomEl.style.display = 'block';
      } else {
        anomEl.style.display = 'none';
      }
    }

    const recsEl = document.getElementById('advisorRecs');
    if (recsEl) {
      const recs = Array.isArray(rep.recommendations) ? rep.recommendations : [];
      recsEl.innerHTML = recs.map(r => `<li>${esc(r)}</li>`).join('');
      recsEl.style.display = recs.length ? 'flex' : 'none';
    }
  }

  async function fetchAdvisor() {
    try {
      const resp = await fetch('/api/advisor', { cache: 'no-store' });
      if (!resp.ok) return;
      const rep = await resp.json();
      renderAdvisor(rep);
    } catch (_) {}
  }

  async function triggerAdvisorRun() {
    const btn = document.getElementById('advisorRefreshBtn');
    if (btn) {
      btn.disabled = true;
      btn.textContent = '…';
    }
    try {
      const resp = await fetch('/api/advisor/run', { method: 'POST' });
      if (resp.ok) {
        const rep = await resp.json();
        renderAdvisor(rep);
      } else {
        await fetchAdvisor();
      }
    } catch (_) {
      await fetchAdvisor();
    } finally {
      if (btn) {
        btn.disabled = false;
        btn.textContent = '↻';
      }
    }
  }

  window.addEventListener('DOMContentLoaded', () => {
    const btn = document.getElementById('advisorRefreshBtn');
    if (btn) btn.addEventListener('click', triggerAdvisorRun);
    fetchAdvisor();
    setInterval(() => {
      if (!document.hidden && !window.isKioskAsleep) fetchAdvisor();
    }, REFRESH_MS);
  });
})();
