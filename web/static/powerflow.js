// ============================================================================
// Renology Animated Live Power-Flow Diagram Engine
// Pure Vanilla JS — Zero External Dependencies — CSS-Composited SVG Flow
// ============================================================================
(function (root) {
  'use strict';

  function num(val, fallback) {
    const n = Number(val);
    return Number.isFinite(n) ? n : (fallback || 0);
  }

  function flowDurationSec(watts, minDur, maxDur, fullScaleW) {
    if (watts <= 0) return 0;
    const ratio = Math.min(1, Math.max(0, watts / fullScaleW));
    // Non-linear ease so trickle (10W) is noticeably calm while 200W+ zips smoothly
    const eased = Math.pow(ratio, 0.55);
    return Number((maxDur - eased * (maxDur - minDur)).toFixed(2));
  }

  function fmtStarlinkHours(socPct, bankWh) {
    const capWh = num(bankWh, 2176) || 2176;
    const usableWh = Math.round((Math.max(0, Math.min(100, socPct)) / 100) * capWh);
    const hrs = usableWh / 58; // 50W Starlink + 8W Voltworks tare
    if (hrs <= 0) return '0h';
    if (hrs < 1) return `~${Math.round(hrs * 60)}m`;
    if (hrs >= 48) return `~${(hrs / 24).toFixed(1)}d`;
    return `~${hrs.toFixed(1)}h`;
  }

  /**
   * Pure state classifier for the 4-node solar electrical schematic.
   * Exported for deterministic Node.js unit testing as well as live browser rendering.
   */
  function classifyPowerFlow(telemetry, weather, isOnline) {
    const t = telemetry || {};
    const w = weather || {};
    const online = isOnline !== false;

    const pvV = num(t.pv_voltage_v, 0);
    const pvA = num(t.pv_current_a, 0);
    const pvW = Math.round(num(t.pv_power_w, 0));
    const battV = num(t.battery_voltage_v, 0);
    const battA = num(t.battery_current_a, 0);
    const battW = num(t.battery_power_w, 0);
    const roverSoc = Math.round(num(t.battery_soc_percent, 0));
    const hasLfp = t.battery_lfp_soc_percent != null;
    const lfpSoc = hasLfp ? Math.round(num(t.battery_lfp_soc_percent, roverSoc)) : roverSoc;
    const socSource = String(t.battery_soc_source || '');
    const bmsCutoff = Boolean(t.bms_charge_cutoff);
    const bmsReason = String(t.bms_cutoff_reason || '');
    const anchorV = num(t.resting_anchor_v, 0);
    const bankAh = num(t.battery_capacity_ah, 170) || 170;
    const bankWh = Math.round(bankAh * 12.8);
    const profile = t.controller_profile || null;
    const battTemp = t.battery_temp_c != null ? num(t.battery_temp_c, 0) : null;
    const ctrlTemp = t.controller_temp_c != null ? num(t.controller_temp_c, 0) : null;
    const hasTemp = battTemp !== null && (battTemp !== 0 || (ctrlTemp !== null && ctrlTemp !== 0) || Boolean(t.mac_address));
    const chargeStatus = String(t.charging_status || 'Standby');
    const loadStatus = String(t.load_status || 'Off');
    const loadW = Math.round(num(t.load_power_w, 0));
    const loadA = num(t.load_current_a, 0);
    const faultCode = num(t.fault_code, 0);
    const faultDescs = Array.isArray(t.fault_descriptions) ? t.fault_descriptions : [];
    const solarRad = (w.online && w.solarRadWM2 != null && Number.isFinite(Number(w.solarRadWM2)))
      ? Number(w.solarRadWM2)
      : null;

    const effectiveChargeW = battW > 0.5 ? Math.round(battW) : pvW;
    const effectiveChargeA = battA > 0.01 ? battA : (battV > 5 ? pvW / battV : 0);
    const isLowLfpReserve = !bmsCutoff && battV > 5 && (battV <= 12.5 || (hasLfp && lfpSoc <= 15));
    const isFreezeLockout = hasTemp && battV > 5 && battTemp <= 0;
    const isHarvestAnomaly = !bmsCutoff && solarRad !== null && solarRad >= 200 && battV > 5 && battV < 13.4 && pvW < 20;
    const isTankFull = !bmsCutoff && (lfpSoc >= 95 || (battV >= 13.4 && socSource !== 'wh_bounded_charge' && !hasLfp));
    const isMovingPower = !bmsCutoff && (pvW >= 1 || battA >= 0.08 || battW >= 1);

    // Default neutral state
    let mode = 'daylight_idle';
    let severity = 'idle';
    let verdict = `⛅ LOW LIGHT — PANELS READY (${pvV.toFixed(1)}V · 0W)`;

    // Conduit descriptors: { state: 'flowing'|'idle'|'curtailed'|'blocked'|'warning'|'fault'|'standby'|'standby-night', tone, durSec, label }
    let pvConduit = { state: 'idle', tone: 'muted', durSec: 0, label: `${pvV.toFixed(1)}V · 0W` };
    let battConduit = { state: 'idle', tone: 'muted', durSec: 0, label: 'Idle · 0.0A' };
    let loadConduit = { state: 'standby', tone: 'cyan', durSec: 4.5, label: '12V Bus · ~8W' };

    let solarTone = 'idle';
    let mpptTone = 'idle';
    let battTone = isLowLfpReserve ? 'critical' : (lfpSoc >= 85 ? 'healthy' : (lfpSoc <= 25 ? 'warning' : 'normal'));
    let invTone = 'ready';

    if (!online) {
      mode = 'offline';
      severity = 'offline';
      verdict = '📡 LINK OFFLINE — LAST KNOWN STATE';
      pvConduit = { state: 'idle', tone: 'offline', durSec: 0, label: 'Link Stale' };
      battConduit = { state: 'idle', tone: 'offline', durSec: 0, label: 'Link Stale' };
      loadConduit = { state: 'idle', tone: 'offline', durSec: 0, label: 'Last Known' };
      solarTone = 'offline';
      mpptTone = 'offline';
      invTone = 'offline';
    } else if (faultCode !== 0) {
      mode = 'fault';
      severity = 'fault';
      const hex = '0x' + faultCode.toString(16).toUpperCase();
      verdict = `⚠️ CONTROLLER FAULT (${hex})`;
      pvConduit = { state: 'fault', tone: 'fault', durSec: 0, label: 'Fault Halted' };
      battConduit = { state: 'fault', tone: 'fault', durSec: 0, label: 'Check Rover' };
      solarTone = 'warning';
      mpptTone = 'fault';
    } else if (bmsCutoff) {
      const sinceMs = t.bms_cutoff_since ? Date.parse(t.bms_cutoff_since) : NaN;
      const cutoffHours = Number.isFinite(sinceMs) ? Math.max(0, (Date.now() - sinceMs) / 3600000) : 0;
      const prolongedWarmRTS = cutoffHours >= 24 && hasTemp && battTemp >= 4;
      mode = 'bms_cutoff';
      severity = prolongedWarmRTS ? 'warning' : 'freeze';
      verdict = prolongedWarmRTS
        ? `⚠️ BMS CHARGE CUTOFF (COLD CORE / POSSIBLE LATCH) — ~${lfpSoc}% HELD`
        : `❄️ BMS CHARGE CUTOFF — CHARGING BLOCKED (~${lfpSoc}% HELD)`;
      pvConduit = pvV >= 15
        ? { state: 'curtailed', tone: 'freeze', durSec: 0, label: `${pvV.toFixed(1)}V · Blocked` }
        : { state: 'idle', tone: 'night', durSec: 0, label: 'Asleep · 0W' };
      battConduit = { state: 'blocked', tone: 'freeze', durSec: 0, label: '❄️ BMS Cutoff · 0.0A' };
      solarTone = pvV >= 15 ? 'standby' : 'night';
      mpptTone = 'freeze';
      battTone = 'freeze';
    } else if (isFreezeLockout) {
      mode = 'freeze_lockout';
      severity = 'freeze';
      verdict = `❄️ FREEZE GUARD (${battTemp}°C) — CHARGING BLOCKED`;
      pvConduit = pvW > 0
        ? { state: 'warning', tone: 'warning', durSec: 2.8, label: `${pvW}W · Check Cutoff` }
        : { state: 'curtailed', tone: 'freeze', durSec: 0, label: `${pvV.toFixed(1)}V · Standby` };
      battConduit = { state: 'blocked', tone: 'freeze', durSec: 0, label: `❄️ Locked (${battTemp}°C)` };
      solarTone = pvV >= 16 ? 'standby' : 'night';
      mpptTone = 'freeze';
      battTone = 'freeze';
    } else if (isHarvestAnomaly) {
      mode = 'harvest_anomaly';
      severity = 'warning';
      verdict = `⚠️ SUN PRESENT (${Math.round(solarRad)} W/m²) — ONLY ${pvW}W (CHECK PANELS)`;
      pvConduit = { state: 'warning', tone: 'warning', durSec: 0, label: `⚠️ ${Math.round(solarRad)} W/m² → ${pvW}W` };
      battConduit = effectiveChargeA >= 0.1
        ? { state: 'flowing', tone: 'warning', durSec: 3.4, label: `+${effectiveChargeA.toFixed(1)}A Trickle` }
        : { state: 'warning', tone: 'warning', durSec: 0, label: 'No Charge · 0.0A' };
      solarTone = 'warning';
      mpptTone = 'warning';
    } else if (isTankFull && pvV >= 16 && pvW < 25 && (chargeStatus === 'Floating' || chargeStatus === 'Deactivated' || effectiveChargeA < 0.4)) {
      if (pvW >= 5 || effectiveChargeA >= 0.25) {
        mode = 'float_maintaining';
        severity = 'curtailed';
        verdict = `☀️ BATTERY FULL (${lfpSoc}%) — FLOAT TOP-UP (+${effectiveChargeW}W)`;
        pvConduit = { state: 'flowing', tone: 'gold', durSec: 3.6, label: `⚡ ${pvW}W Float` };
        battConduit = { state: 'flowing', tone: 'emerald', durSec: 3.6, label: `+${effectiveChargeA.toFixed(1)}A Float` };
        solarTone = 'standby';
        mpptTone = 'float';
      } else {
        mode = 'full_curtailed';
        severity = 'curtailed';
        verdict = `☀️ BATTERY FULL (${lfpSoc}%) — SOLAR ON STANDBY`;
        pvConduit = { state: 'curtailed', tone: 'gold', durSec: 0, label: `${pvV.toFixed(1)}V Ready · 0W` };
        battConduit = { state: 'curtailed', tone: 'emerald', durSec: 0, label: '✓ Full · Standby' };
        solarTone = 'standby';
        mpptTone = 'float';
      }
    } else if (isMovingPower) {
      const dur = flowDurationSec(Math.max(pvW, effectiveChargeW), 0.75, 3.4, 240);
      if (pvW >= 120 || effectiveChargeW >= 120) {
        mode = 'charging_high';
        severity = 'charging';
        verdict = `⚡ HIGH SOLAR CHARGE (+${effectiveChargeW}W · +${effectiveChargeA.toFixed(1)}A)`;
        solarTone = 'active';
        mpptTone = 'active';
      } else if (pvW >= 25 || effectiveChargeW >= 25) {
        mode = 'charging_active';
        severity = 'charging';
        verdict = `⚡ CHARGING BATTERY (+${effectiveChargeW}W · +${effectiveChargeA.toFixed(1)}A)`;
        solarTone = 'active';
        mpptTone = 'active';
      } else {
        mode = 'charging_trickle';
        severity = 'trickle';
        verdict = `⛅ TRICKLE CHARGE (+${effectiveChargeW}W · +${effectiveChargeA.toFixed(1)}A)`;
        solarTone = 'trickle';
        mpptTone = 'trickle';
      }
      pvConduit = {
        state: 'flowing',
        tone: mode === 'charging_trickle' ? 'cyan' : 'gold',
        durSec: dur,
        label: `⚡ ${pvW}W · ${pvA.toFixed(1)}A`
      };
      battConduit = {
        state: 'flowing',
        tone: 'emerald',
        durSec: dur,
        label: `+${effectiveChargeA.toFixed(1)}A · +${effectiveChargeW}W`
      };
      if (!isLowLfpReserve) battTone = 'charging';
    } else if (pvV < 10 && pvW === 0) {
      mode = 'night_battery';
      severity = 'night';
      verdict = isLowLfpReserve
        ? `🪫 LOW LFP RESERVE (${battV.toFixed(2)}V · ~${lfpSoc}%) — NIGHT STANDBY`
        : `🌙 NIGHT — RUNNING ON BATTERY (${lfpSoc}% · ${battV.toFixed(1)}V)`;
      pvConduit = { state: 'idle', tone: 'night', durSec: 0, label: 'Asleep · 0W' };
      battConduit = { state: 'idle', tone: 'night', durSec: 0, label: 'Idle · 0.0A' };
      solarTone = 'night';
      mpptTone = 'night';
    } else {
      mode = 'daylight_idle';
      severity = isLowLfpReserve ? 'warning' : 'idle';
      verdict = isLowLfpReserve
        ? `🪫 LOW LFP RESERVE (${battV.toFixed(2)}V) — PANELS AT ${pvV.toFixed(1)}V · 0W`
        : `⛅ LOW SUN — PANELS READY (${pvV.toFixed(1)}V · 0W)`;
      pvConduit = { state: 'idle', tone: 'muted', durSec: 0, label: `${pvV.toFixed(1)}V · 0W` };
      battConduit = { state: 'idle', tone: 'muted', durSec: 0, label: 'Idle · 0.0A' };
      solarTone = 'standby';
      mpptTone = 'idle';
    }

    // Battery -> Inverter / DC Loads conduit (independent of solar charging)
    if (online) {
      if (loadW > 0 || loadStatus.toLowerCase() === 'on') {
        const lDur = flowDurationSec(Math.max(loadW, 10), 0.9, 3.2, 180);
        loadConduit = {
          state: 'flowing',
          tone: 'cyan',
          durSec: lDur,
          label: `⚡ ${loadW}W DC (${loadA.toFixed(1)}A)`
        };
        invTone = 'active';
      } else if (mode === 'night_battery') {
        loadConduit = {
          state: 'standby-night',
          tone: 'indigo',
          durSec: 4.8,
          label: 'On Battery · ~8W'
        };
        invTone = 'ready';
      } else {
        loadConduit = {
          state: 'standby',
          tone: 'cyan',
          durSec: 0,
          label: '12V Bus · ~8W'
        };
        invTone = 'ready';
      }
    }

    // Step-down conversion summary for MPPT node
    const mpptSub = (pvV >= 15 && battV > 5 && isMovingPower)
      ? `${pvV.toFixed(0)}V → ${battV.toFixed(1)}V`
      : (ctrlTemp !== null && hasTemp ? `${ctrlTemp}°C · ${t.model || 'Rover MPPT'}` : (t.model || 'Rover MPPT'));

    const solarSub = solarRad !== null
      ? `${pvV.toFixed(1)}V · ${pvA.toFixed(1)}A · ${Math.round(solarRad)} W/m²`
      : `${pvV.toFixed(1)}V · ${pvA.toFixed(1)}A`;

    const battStateTag = bmsCutoff
      ? 'BMS CUTOFF'
      : (isFreezeLockout
        ? 'FREEZE LOCK'
        : (isLowLfpReserve
          ? 'LOW LFP'
          : (battConduit.state === 'flowing'
            ? 'CHARGING'
            : (isTankFull ? 'FULL' : 'STORAGE'))));

    const battSub = `${battV.toFixed(2)}V · ${hasTemp ? `${battTemp}°C · ` : ''}${battStateTag}`;
    const invPrimary = loadW > 0 ? `${loadW} W DC` : '1000W Ready';
    const invSub = loadW > 0
      ? `DC Port On · ~${fmtStarlinkHours(lfpSoc, bankWh)} Starlink`
      : `~8W Tare · ${fmtStarlinkHours(lfpSoc, bankWh)} Starlink`;

    const tcTxt = profile && profile.temp_comp_coeff != null
      ? (profile.temp_comp_coeff === 0 ? ', TempComp 0 (OFF)' : `, TempComp -${profile.temp_comp_coeff}mV (UNSAFE)`)
      : '';
    const profileSummary = profile
      ? ` Verified Rover profile: ${profile.battery_type || 'LFP'} (${profile.system_voltage_setting || 'Auto'} / ${profile.recognized_voltage_v || 12}V), Boost ${num(profile.boost_v, 14.2).toFixed(1)}V${profile.boost_duration_min ? ` (${profile.boost_duration_min}m)` : ''}, Float ${num(profile.float_v, 13.4).toFixed(1)}V${tcTxt}${profile.health_status ? ` [${profile.health_status.toUpperCase()}]` : ''}.`
      : '';

    // Plain-English interactive inspector details per component
    const faultDetail = faultDescs.length ? faultDescs.join(', ') : `Code 0x${faultCode.toString(16).toUpperCase()}`;
    const details = {
      solar: !online
        ? 'Bluetooth telemetry from the solar shed is currently stale; showing the last received panel metrics.'
        : bmsCutoff
          ? `Panels are at ${pvV.toFixed(1)}V (0W) because the battery's internal BMS has opened its Charge MOSFET in cold temperatures, refusing charging current.`
          : isHarvestAnomaly
            ? `Weather station measures ${Math.round(solarRad)} W/m² of sunlight, yet the 400W 2S2P array is only outputting ${pvW}W (${pvV.toFixed(1)}V). Check panels for snow, wet leaves, or tree shading.`
            : mode === 'full_curtailed'
              ? `Your 400W 2S2P array has ${pvV.toFixed(1)}V of open-circuit sunshine ready, but the battery is full (${lfpSoc}%), so the MPPT controller is holding current near 0A on standby.`
              : isMovingPower
                ? `Your 4x 100W (2S2P) array is generating ${pvW}W (${pvV.toFixed(1)}V at ${pvA.toFixed(2)}A)${solarRad !== null ? ` under ${Math.round(solarRad)} W/m² of sunlight` : ''} and feeding it into the Rover MPPT.`
                : `Panels are currently producing 0W (${pvV.toFixed(1)}V)${solarRad !== null ? ` with ${Math.round(solarRad)} W/m² measured outdoors` : ''}.`,

      mppt: faultCode !== 0
        ? `Renogy Rover MPPT reports an active hardware fault: ${faultDetail}. Charging is paused until cleared.${profileSummary}`
        : bmsCutoff
          ? `Renogy Rover (${chargeStatus}) is blocked from pushing current because the LiFePO4 BMS opened its Charge MOSFET (live terminal ${battV.toFixed(2)}V · 0.00A).${profileSummary}`
          : isFreezeLockout
            ? `Battery temperature is ${battTemp}°C (≤ 0°C). LiFePO4 cells should not be charged below freezing to prevent lithium plating.${profileSummary}`
            : isMovingPower
              ? `Renogy Rover (${chargeStatus}) is stepping ${pvV.toFixed(1)}V solar DC down to ${battV.toFixed(2)}V and pushing +${effectiveChargeA.toFixed(2)}A (+${effectiveChargeW}W) into the battery bank${hasTemp ? ` (controller ${ctrlTemp}°C)` : ''}.${profileSummary}`
              : `Renogy Rover (${chargeStatus}) is currently resting with 0A flowing into the battery${hasTemp ? ` (controller ${ctrlTemp}°C)` : ''}.${profileSummary}`,

      battery: bmsCutoff
        ? `${bmsReason || 'Internal LiFePO4 BMS Charge-FET Cutoff active'}. Holding estimated reserve at ~${lfpSoc}% (~${Math.round((lfpSoc / 100) * bankWh).toLocaleString()} Wh of ${bankAh}Ah${anchorV > 5 ? ` from ${anchorV.toFixed(1)}V pre-cutoff rest` : ''}); live terminal reads ${battV.toFixed(2)}V (Rover raw ${roverSoc}%). Note: Rover RTS (${hasTemp ? `${battTemp}°C` : '—'}) is an external probe, not internal cell core temperature.`
        : isFreezeLockout
          ? `${bankAh}Ah LiFePO4 bank is at ~${lfpSoc}% (${battV.toFixed(2)}V) and ${battTemp}°C — freeze guard active.`
          : isLowLfpReserve
            ? `${bankAh}Ah LiFePO4 bank is at ${battV.toFixed(2)}V (~${lfpSoc}% calibrated LFP estimate; Rover raw ${roverSoc}%). Near the lower voltage knee — conserve load until ≥ 13.2V.`
            : battConduit.state === 'flowing'
              ? `${bankAh}Ah LiFePO4 bank (~${lfpSoc}% est. · ${battV.toFixed(2)}V · Rover raw ${roverSoc}%) is actively receiving +${effectiveChargeA.toFixed(2)}A (+${effectiveChargeW}W) of charge${hasTemp ? ` at ${battTemp}°C` : ''}.`
              : `${bankAh}Ah LiFePO4 bank holds ~${Math.round((lfpSoc / 100) * bankWh).toLocaleString()} Wh (~${lfpSoc}% est. · ${battV.toFixed(2)}V${hasTemp ? ` · ${battTemp}°C` : ''} · Rover raw ${roverSoc}%). No charging current is entering right now.`,

      inverter: loadW > 0
        ? `Rover DC load output is active at ${loadW}W (${loadA.toFixed(2)}A). Voltworks 1000W pure sine wave inverter is connected directly to the 12V LiFePO4 bank.`
        : `Voltworks 1000W pure sine wave inverter (~8W idle tare) connects directly to the 12V LiFePO4 posts without a shunt, so AC appliance draw is not metered individually. Estimated Starlink (50W) runtime on current reserve: ${fmtStarlinkHours(lfpSoc, bankWh)}.`
    };

    return {
      mode,
      severity,
      verdict,
      isMovingPower,
      lfpSoc,
      nodes: {
        solar: { tone: solarTone, primary: `${pvW} W`, sub: solarSub },
        mppt: { tone: mpptTone, primary: faultCode !== 0 ? 'FAULT' : (bmsCutoff ? 'BMS Cutoff' : chargeStatus), sub: mpptSub },
        battery: { tone: battTone, primary: hasLfp ? `~${lfpSoc}%` : `${lfpSoc}%`, sub: battSub, fillPct: Math.max(0, Math.min(100, lfpSoc)) },
        inverter: { tone: invTone, primary: invPrimary, sub: invSub }
      },
      conduits: {
        pvToMppt: pvConduit,
        mpptToBatt: battConduit,
        battToInv: loadConduit
      },
      details
    };
  }

  // Export for Node.js unit testing when required outside a browser
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { classifyPowerFlow, flowDurationSec };
    if (typeof document === 'undefined') return;
  }

  // =========================================================================
  // BROWSER SVG RENDERER
  // =========================================================================
  const elSection = document.getElementById('powerFlowSection');
  if (!elSection) return;

  const elVerdict = document.getElementById('pfVerdictBadge');
  const elDetailBar = document.getElementById('pfDetailBar');
  const elDetailTitle = document.getElementById('pfDetailTitle');
  const elDetailText = document.getElementById('pfDetailText');
  const elDetailClose = document.getElementById('pfDetailClose');

  // Nodes
  const elNodeSolar = document.getElementById('pfNodeSolar');
  const elNodeMppt = document.getElementById('pfNodeMppt');
  const elNodeBatt = document.getElementById('pfNodeBatt');
  const elNodeInv = document.getElementById('pfNodeInv');

  const elSolarPrimary = document.getElementById('pfSolarPrimary');
  const elSolarSub = document.getElementById('pfSolarSub');
  const elMpptPrimary = document.getElementById('pfMpptPrimary');
  const elMpptSub = document.getElementById('pfMpptSub');
  const elBattPrimary = document.getElementById('pfBattPrimary');
  const elBattSub = document.getElementById('pfBattSub');
  const elBattFillRect = document.getElementById('pfBattFillRect');
  const elInvPrimary = document.getElementById('pfInvPrimary');
  const elInvSub = document.getElementById('pfInvSub');

  // Conduits
  const conduitsDOM = {
    pvToMppt: {
      group: document.getElementById('pfConduitPv'),
      flow: document.getElementById('pfFlowPv'),
      label: document.getElementById('pfLabelPv')
    },
    mpptToBatt: {
      group: document.getElementById('pfConduitBatt'),
      flow: document.getElementById('pfFlowBatt'),
      label: document.getElementById('pfLabelBatt')
    },
    battToInv: {
      group: document.getElementById('pfConduitLoad'),
      flow: document.getElementById('pfFlowLoad'),
      label: document.getElementById('pfLabelLoad')
    }
  };

  let latestTelemetry = null;
  let latestWeather = { online: false, solarRadWM2: null, outdoorTempC: null };
  let latestOnline = true;
  let latestState = null;
  let selectedNode = null;
  let isAsleep = false;

  const nodeTitles = {
    solar: '☀️ 400W Solar Array (4×100W 2S2P)',
    mppt: '⚡ Renogy Rover MPPT Charge Controller',
    battery: '🔋 170Ah LiFePO4 Battery Bank (2,176 Wh)',
    inverter: '🔌 Voltworks 1000W Pure Sine Inverter & Loads'
  };

  function setSVGClass(el, base, tone) {
    if (!el) return;
    el.setAttribute('class', `${base} tone-${tone}`);
  }

  function applyConduit(dom, cfg) {
    if (!dom || !dom.group) return;
    dom.group.setAttribute('class', `pf-conduit state-${cfg.state} tone-${cfg.tone}`);
    if (dom.flow) {
      if (cfg.durSec > 0) {
        dom.flow.style.setProperty('--flow-dur', `${cfg.durSec}s`);
      } else {
        dom.flow.style.removeProperty('--flow-dur');
      }
    }
    if (dom.label) {
      dom.label.textContent = cfg.label;
    }
  }

  function renderDetailBar() {
    if (!elDetailBar) return;
    if (!selectedNode || !latestState) {
      elDetailBar.style.display = 'none';
      return;
    }
    elDetailBar.style.display = 'flex';
    if (elDetailTitle) elDetailTitle.textContent = nodeTitles[selectedNode] || selectedNode;
    if (elDetailText) elDetailText.textContent = latestState.details[selectedNode] || '';
  }

  function render() {
    if (isAsleep || !latestTelemetry) return;
    const st = classifyPowerFlow(latestTelemetry, latestWeather, latestOnline);
    latestState = st;

    elSection.setAttribute('data-flow-mode', st.mode);
    elSection.setAttribute('data-severity', st.severity);

    if (elVerdict) {
      elVerdict.textContent = st.verdict;
      elVerdict.className = `pf-verdict-badge severity-${st.severity}`;
    }

    // Update 4 component nodes
    setSVGClass(elNodeSolar, 'pf-node', st.nodes.solar.tone);
    setSVGClass(elNodeMppt, 'pf-node', st.nodes.mppt.tone);
    setSVGClass(elNodeBatt, 'pf-node', st.nodes.battery.tone);
    setSVGClass(elNodeInv, 'pf-node', st.nodes.inverter.tone);

    if (elSolarPrimary) elSolarPrimary.textContent = st.nodes.solar.primary;
    if (elSolarSub) elSolarSub.textContent = st.nodes.solar.sub;
    if (elMpptPrimary) {
      elMpptPrimary.textContent = st.nodes.mppt.primary;
      elMpptPrimary.setAttribute(
        'class',
        st.nodes.mppt.primary.length > 7 ? 'pf-node-primary pf-node-primary-sm' : 'pf-node-primary'
      );
    }
    if (elMpptSub) elMpptSub.textContent = st.nodes.mppt.sub;
    if (elBattPrimary) elBattPrimary.textContent = st.nodes.battery.primary;
    if (elBattSub) elBattSub.textContent = st.nodes.battery.sub;
    if (elInvPrimary) elInvPrimary.textContent = st.nodes.inverter.primary;
    if (elInvSub) elInvSub.textContent = st.nodes.inverter.sub;

    // Dynamic battery SVG fill bar (inner battery cavity spans y=13..35, height 22)
    if (elBattFillRect) {
      const maxH = 22;
      const h = Math.max(2, Math.round((st.nodes.battery.fillPct / 100) * maxH));
      const y = 35 - h;
      elBattFillRect.setAttribute('y', String(y));
      elBattFillRect.setAttribute('height', String(h));
      let fillCol = '#10b981';
      if (st.nodes.battery.tone === 'freeze') fillCol = '#38bdf8';
      else if (st.nodes.battery.tone === 'critical') fillCol = '#ef4444';
      else if (st.nodes.battery.tone === 'warning') fillCol = '#f59e0b';
      elBattFillRect.setAttribute('fill', fillCol);
    }

    // Update 3 animated conduits
    applyConduit(conduitsDOM.pvToMppt, st.conduits.pvToMppt);
    applyConduit(conduitsDOM.mpptToBatt, st.conduits.mpptToBatt);
    applyConduit(conduitsDOM.battToInv, st.conduits.battToInv);

    renderDetailBar();
  }

  function toggleNodeDetail(nodeKey) {
    selectedNode = (selectedNode === nodeKey) ? null : nodeKey;
    [
      [elNodeSolar, 'solar'],
      [elNodeMppt, 'mppt'],
      [elNodeBatt, 'battery'],
      [elNodeInv, 'inverter']
    ].forEach(([el, key]) => {
      if (el) el.setAttribute('aria-pressed', selectedNode === key ? 'true' : 'false');
    });
    renderDetailBar();
  }

  [
    [elNodeSolar, 'solar'],
    [elNodeMppt, 'mppt'],
    [elNodeBatt, 'battery'],
    [elNodeInv, 'inverter']
  ].forEach(([el, key]) => {
    if (!el) return;
    el.addEventListener('click', () => toggleNodeDetail(key));
    el.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        toggleNodeDetail(key);
      }
    });
  });

  if (elDetailClose) {
    elDetailClose.addEventListener('click', () => toggleNodeDetail(null));
  }

  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      if (elScanModal && elScanModal.style.display !== 'none') {
        closePanelScanModal();
        return;
      }
      if (selectedNode) {
        toggleNodeDetail(null);
      }
    }
  });

  // =========================================================================
  // DAILY SOLAR PANEL VISUAL SCAN PILL & PHOTO LIGHTBOX (/api/panel-scan)
  // =========================================================================
  const elScanBtn = document.getElementById('pfPanelScanBtn');
  const elScanModal = document.getElementById('panelScanModal');
  const elScanClose = document.getElementById('panelScanCloseBtn');
  const elScanLease = document.getElementById('panelScanLeaseBanner');
  const elScanPhoto = document.getElementById('panelScanPhoto');
  const elScanEmpty = document.getElementById('panelScanEmpty');
  const elScanCond = document.getElementById('panelScanCondition');
  const elScanTime = document.getElementById('panelScanTimestamp');
  const elScanSummary = document.getElementById('panelScanSummary');
  const elScanMetrics = document.getElementById('panelScanMetrics');
  const elScanWinPill = document.getElementById('panelScanWindowPill');
  const elScanPeakTime = document.getElementById('panelScanPeakTime');
  const elScanPeakMeta = document.getElementById('panelScanPeakMeta');
  const elScanLowTime = document.getElementById('panelScanLowTime');
  const elScanLowMeta = document.getElementById('panelScanLowMeta');

  let latestPanelScanPayload = null;

  function formatScanTime(iso) {
    if (!iso) return '--';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '--';
    return d.toLocaleString('en-CA', {
      timeZone: 'America/Toronto',
      month: 'short',
      day: 'numeric',
      hour: 'numeric',
      minute: '2-digit'
    });
  }

  function formatScanClockShort(iso) {
    if (!iso) return '';
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    return d.toLocaleTimeString('en-CA', {
      timeZone: 'America/Toronto',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false
    });
  }

  function windowLabelText(wt) {
    switch (wt) {
      case 'peak_sun': return 'Peak-Sun Scan';
      case 'low_sun': return 'Low-Sun Daylight';
      case 'anomaly': return 'Harvest Anomaly';
      case 'manual': return 'Manual Scan';
      default: return 'Driveway PTZ';
    }
  }

  function renderPanelScanUI(data) {
    latestPanelScanPayload = data;
    const rep = data && data.latest ? data.latest : null;
    const win = data && data.windows ? data.windows : null;

    if (win) {
      if (elScanPeakTime && win.peak_sun_time) elScanPeakTime.textContent = win.peak_sun_time;
      if (elScanPeakMeta) {
        elScanPeakMeta.textContent = win.peak_sun_source === 'history'
          ? `30d peak avg ${Number(win.peak_sun_avg_w || 0).toFixed(1)}W (max ${Math.round(win.peak_sun_max_w || 0)}W)`
          : 'Default daylight peak';
      }
      if (elScanLowTime && win.low_sun_time) elScanLowTime.textContent = win.low_sun_time;
      if (elScanLowMeta) {
        elScanLowMeta.textContent = win.low_sun_source === 'history'
          ? `30d shade dip (${Number(win.low_sun_avg_w || 0).toFixed(1)}W · ${Math.round(win.low_sun_avg_wm2 || 0)} W/m²)`
          : 'Default afternoon check';
      }
    }

    if (elScanBtn) {
      if (!rep) {
        elScanBtn.className = 'pf-scan-pill tone-idle';
        elScanBtn.textContent = win && win.peak_sun_time
          ? `🔍 Panel Scan (${win.peak_sun_time} / ${win.low_sun_time})`
          : '🔍 Panel Scan';
      } else if (rep.state === 'scanning') {
        elScanBtn.className = 'pf-scan-pill tone-scanning';
        elScanBtn.textContent = '📹 Scanning Panels (Camera Leased)…';
      } else if (rep.obstructed && rep.condition && rep.condition !== 'clear' && rep.condition !== 'shaded') {
        const isCrit = rep.severity === 'major' || rep.coverage_pct >= 50;
        const icon = (rep.condition === 'snow' || rep.condition === 'frost') ? '❄️' : (rep.condition === 'leaves' ? '🍂' : '⚠️');
        elScanBtn.className = `pf-scan-pill ${isCrit ? 'tone-critical' : 'tone-warning'}`;
        elScanBtn.textContent = `${icon} ${rep.condition.toUpperCase()} ~${rep.coverage_pct}%`;
      } else if (rep.condition === 'shaded' || rep.shaded_pct >= 50) {
        const tm = formatScanClockShort(rep.scanned_at);
        elScanBtn.className = 'pf-scan-pill tone-shaded';
        elScanBtn.textContent = `🌲 Panels Clear · Shaded${tm ? ` (${tm})` : ''}`;
      } else {
        const tm = formatScanClockShort(rep.scanned_at);
        elScanBtn.className = 'pf-scan-pill tone-clear';
        elScanBtn.textContent = `✅ Panels Clear${tm ? ` (${tm})` : ''}`;
      }
    }

    if (elScanLease) {
      elScanLease.style.display = (rep && rep.state === 'scanning') ? 'block' : 'none';
    }
    if (elScanWinPill && rep) {
      elScanWinPill.textContent = windowLabelText(rep.window_type);
    }
    if (elScanPhoto && elScanEmpty) {
      if (rep && rep.has_image && rep.image_url) {
        if (elScanPhoto.getAttribute('data-src') !== rep.image_url) {
          elScanPhoto.setAttribute('data-src', rep.image_url);
          elScanPhoto.src = rep.image_url;
        }
        elScanPhoto.style.display = 'block';
        elScanEmpty.style.display = 'none';
      } else {
        elScanPhoto.style.display = 'none';
        elScanEmpty.style.display = 'block';
      }
    }
    if (rep && elScanCond) {
      const cond = (rep.condition || 'unknown').toUpperCase();
      if (rep.obstructed && rep.condition !== 'clear' && rep.condition !== 'shaded') {
        elScanCond.textContent = `⚠️ ${cond} DETECTED (~${rep.coverage_pct}% coverage)`;
      } else if (rep.condition === 'shaded') {
        elScanCond.textContent = `🌲 PANELS CLEAN · TREE SHADE (${rep.shaded_pct}% shaded)`;
      } else if (rep.state === 'error') {
        elScanCond.textContent = '⚠️ Last Scan Interrupted';
      } else {
        elScanCond.textContent = `✅ PANELS CLEAR (${rep.sunlit_pct ? `${rep.sunlit_pct}% sunlit` : 'No Snow / Leaves'})`;
      }
    }
    if (rep && elScanTime) {
      elScanTime.textContent = formatScanTime(rep.scanned_at || rep.updated_at);
    }
    if (rep && elScanSummary && rep.summary) {
      elScanSummary.textContent = rep.summary;
    }
    if (rep && elScanMetrics) {
      const chips = [];
      chips.push(`PV ${Math.round(rep.pv_power_w || 0)}W`);
      if (rep.solar_rad_wm2 != null) chips.push(`Sky ${Math.round(rep.solar_rad_wm2)} W/m²`);
      if (rep.outdoor_temp_c != null) chips.push(`Out ${Number(rep.outdoor_temp_c).toFixed(1)}°C`);
      if (rep.shaded_pct > 0) chips.push(`Shade ${rep.shaded_pct}%`);
      if (rep.camera_battery_pct != null) chips.push(`Driveway Cam ${rep.camera_battery_pct}%`);
      if (rep.alignment_offset_pct != null) chips.push(`Return Align ±${Number(rep.alignment_offset_pct).toFixed(1)}%`);
      elScanMetrics.innerHTML = '';
      chips.forEach((txt) => {
        const s = document.createElement('span');
        s.className = 'panel-scan-chip';
        s.textContent = txt;
        elScanMetrics.appendChild(s);
      });
    }
  }

  function fetchPanelScan() {
    if (isAsleep) return;
    fetch('/api/panel-scan', { cache: 'no-store' })
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => { if (d) renderPanelScanUI(d); })
      .catch(() => {});
  }

  function openPanelScanModal() {
    if (!elScanModal) return;
    elScanModal.style.display = 'flex';
    fetchPanelScan();
  }

  function closePanelScanModal() {
    if (!elScanModal) return;
    elScanModal.style.display = 'none';
  }

  if (elScanBtn) elScanBtn.addEventListener('click', openPanelScanModal);
  if (elScanClose) elScanClose.addEventListener('click', closePanelScanModal);
  if (elScanModal) {
    elScanModal.addEventListener('click', (e) => {
      if (e.target === elScanModal) closePanelScanModal();
    });
  }

  fetchPanelScan();
  setInterval(fetchPanelScan, 60000);
  if (typeof window !== 'undefined' && window.location && window.location.search.indexOf('panel_scan=1') >= 0) {
    openPanelScanModal();
  }

  root.RenologyPowerFlow = {
    classifyPowerFlow,
    updateTelemetry(t, isOnline) {
      latestTelemetry = t;
      if (typeof isOnline === 'boolean') latestOnline = isOnline;
      render();
    },
    updateWeather(w) {
      latestWeather = Object.assign({ online: false, solarRadWM2: null, outdoorTempC: null }, w || {});
      render();
    },
    setOnline(isOnline) {
      latestOnline = Boolean(isOnline);
      render();
    },
    setAsleep(asleep) {
      isAsleep = Boolean(asleep);
      if (!isAsleep) {
        render();
        fetchPanelScan();
      }
    },
    refreshPanelScan: fetchPanelScan
  };
})(typeof window !== 'undefined' ? window : globalThis);
