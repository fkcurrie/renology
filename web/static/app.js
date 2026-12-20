/**
 * Renology Solar Kiosk — Frontend Engine
 * 100% Pure Vanilla JS — Zero External Dependencies — 100% Offline
 * Features:
 *   - Automotive Battery Fuel Gauge (E to F, 0-100%, damping physics)
 *   - Automotive Solar Panel Voltage Speedometer (0-100V, redline, dial ticks)
 *   - Local Weather Station Integration (192.168.0.163:8088 /api/weather)
 *   - Dynamic Viewport Scaling & HiDPI Retina support
 *   - Animated Heartbeat Connection Monitor (< 18s freshness check)
 *   - 24-Hour Diurnal Cycle & 7-Day Production Charts
 */

(function () {
  'use strict';

  // --- State ---
  let targetSOC = 100;
  let displayedSOC = 0; // for smooth needle animation
  let targetPvVolts = 0;
  let displayedPvVolts = 0; // inner voltage needle (0-100V)
  let targetPvWatts = 0;
  let displayedPvWatts = 0; // outer primary power needle (0-400W)
  let targetPvAmps = 0;
  let historyData = null;
  let isFullscreen = false;
  let latestWeatherSolarRad = null;
  let latestWeatherOutdoorTemp = null;
  let lastTelemetry = null;

  // --- DOM Elements ---
  const elClock = document.getElementById('clockDisplay');
  const elHeartbeatContainer = document.getElementById('heartbeatContainer');
  const elHeartbeatIcon = document.getElementById('heartbeatIcon');
  const elHeartbeatLabel = document.getElementById('heartbeatLabel');
  const elDeviceName = document.getElementById('deviceName');
  const elModel = document.getElementById('controllerModel');
  const elBattType = document.getElementById('batteryTypeBadge');
  const elChargingState = document.getElementById('chargingStateBadge');
  const elSystemRating = document.getElementById('systemRatingBadge');
  
  // Header Weather Capsule
  const elHdrWeatherTemp = document.getElementById('hdrWeatherTemp');
  const elHdrWeatherHum = document.getElementById('hdrWeatherHum');
  const elHdrWeatherSolar = document.getElementById('hdrWeatherSolar');

  // Human Story Banner
  const elHumanStoryBanner = document.getElementById('humanStoryBanner');
  const elStoryPulseDot = document.getElementById('storyPulseDot');
  const elStoryIcon = document.getElementById('storyIcon');
  const elStoryHeadline = document.getElementById('storyHeadline');
  const elStoryDesc = document.getElementById('storyDesc');
  const elStoryEquivText = document.getElementById('storyEquivText');

  // Battery Card
  const elGaugeSoc = document.getElementById('gaugeSocVal');
  const elGaugeSub = document.getElementById('gaugeStatusSub');
  const elGaugeCapacitySub = document.getElementById('gaugeCapacitySub');
  const elBattV = document.getElementById('battVoltageVal');
  const elBattA = document.getElementById('battCurrentVal');
  const elBattW = document.getElementById('battPowerVal');
  const elBattFreezeStatus = document.getElementById('battFreezeStatus');
  const elBattHealthRating = document.getElementById('battHealthRating');

  // Speedometer & Solar Card
  const elSpeedoPower = document.getElementById('speedoPowerVal');
  const elSpeedoVolts = document.getElementById('speedoVoltsVal');
  const elSpeedoFlowSub = document.getElementById('speedoFlowSub');
  const elSolarPower = document.getElementById('solarPowerVal');
  const elPvV = document.getElementById('pvVoltageVal');
  const elPvA = document.getElementById('pvCurrentVal');
  const elPowerToday = document.getElementById('powerTodayVal');
  const elPvPeakTodayVal = document.getElementById('pvPeakTodayVal');
  const elChargingAhVal = document.getElementById('chargingAhVal');
  const elLifetimeKwh = document.getElementById('lifetimeKwhVal');

  // Solar Potential & Curtailment
  const elCurtailmentBadge = document.getElementById('curtailmentBadge');
  const elActualHarvestVal = document.getElementById('actualHarvestVal');
  const elCurtailmentTag = document.getElementById('curtailmentTag');
  const elCurtailmentBarFill = document.getElementById('curtailmentBarFill');
  const elSunPotentialVal = document.getElementById('sunPotentialVal');

  // Cottage & Environment Card
  const elCtrlTemp = document.getElementById('ctrlTempVal');
  const elBattTemp = document.getElementById('battTempVal');
  const elCabinTempVal = document.getElementById('cabinTempVal');
  const elCabinHumVal = document.getElementById('cabinHumVal');
  const elFaultCode = document.getElementById('faultCodeVal');
  const elRssi = document.getElementById('bleRssiVal');
  const elWeatherStatusBadge = document.getElementById('weatherStatusBadge');
  const elWeatherOutdoorTemp = document.getElementById('weatherOutdoorTemp');
  const elWeatherTempF = document.getElementById('weatherTempF');
  const elWeatherSolarRad = document.getElementById('weatherSolarRad');
  const elWeatherSolarFluxDesc = document.getElementById('weatherSolarFluxDesc');
  const elWeatherRainVal = document.getElementById('weatherRainVal');
  const elWeatherRainRate = document.getElementById('weatherRainRate');
  const elDorsetDayLength = document.getElementById('dorsetDayLength');
  const elDorsetSolarNoon = document.getElementById('dorsetSolarNoon');
  const elWeatherStationSub = document.getElementById('weatherStationSub');

  // Voltworks 1000W Inverter & Autonomy Hub
  const elAutonomyUsableWh = document.getElementById('autonomyUsableWh');
  const elAutonomySocSub = document.getElementById('autonomySocSub');
  const elRunStarlink = document.getElementById('runStarlink');
  const elRunLaptop = document.getElementById('runLaptop');
  const elRunFridge = document.getElementById('runFridge');
  const elRunLights = document.getElementById('runLights');
  const elRunStandby = document.getElementById('runStandby');
  const elHeadroomText = document.getElementById('headroomText');
  const elHeadroomBarFill = document.getElementById('headroomBarFill');

  // Controls & Charts
  const elFullscreenBtn = document.getElementById('fullscreenBtn');
  const elPeak24h = document.getElementById('peak24hBadge');
  const elTotal7d = document.getElementById('total7dBadge');
  const tooltip24h = document.getElementById('tooltip24h');
  const tooltip7d = document.getElementById('tooltip7d');

  // History Chart & Timespan Selector Elements
  const elHistoryChartIcon = document.getElementById('historyChartIcon');
  const elHistoryChartTitle = document.getElementById('historyChartTitle');
  const elHistoryChartLegend = document.getElementById('historyChartLegend');
  const elTempChartLegend = document.getElementById('tempChartLegend');
  const elWindow24hLabel = document.getElementById('window24hLabel');
  const elWindowTempLabel = document.getElementById('windowTempLabel');
  const elLegTempIndoor = document.getElementById('legTempIndoor');
  const elLegTempOutdoor = document.getElementById('legTempOutdoor');
  const elLegItemVolts = document.getElementById('legItemVolts');
  const elLegItemPower = document.getElementById('legItemPower');
  const elLegItemBatt = document.getElementById('legItemBatt');
  const elLegItemSoc = document.getElementById('legItemSoc');
  const elLegItemPeak = document.getElementById('legItemPeak');
  const elLegItemSun = document.getElementById('legItemSun');
  const elLegItemSunPot = document.getElementById('legItemSunPot');
  const elSpeedoTempBoost = document.getElementById('speedoTempBoost');
  const elWeatherArrayOpticalW = document.getElementById('weatherArrayOpticalW');
  const elTimespanSelector = document.getElementById('timespanSelector');

  // --- Canvases ---
  const canvasGauge = document.getElementById('fuelGaugeCanvas');
  const ctxGauge = canvasGauge ? canvasGauge.getContext('2d') : null;

  const canvasSpeedo = document.getElementById('speedometerCanvas');
  const ctxSpeedo = canvasSpeedo ? canvasSpeedo.getContext('2d') : null;

  const canvas24h = document.getElementById('chart24hCanvas');
  const ctx24h = canvas24h ? canvas24h.getContext('2d') : null;

  const canvas7d = document.getElementById('chart7dCanvas');
  const ctx7d = canvas7d ? canvas7d.getContext('2d') : null;

  // --- Clock (Always displayed in Dorset, Ontario / America/Toronto solar panel local time) ---
  function updateClock() {
    if (elClock) {
      elClock.textContent = new Intl.DateTimeFormat('en-CA', {
        timeZone: 'America/Toronto',
        hour12: false,
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit'
      }).format(new Date());
    }
  }
  setInterval(() => {
    if (!document.hidden && !isKioskAsleep) updateClock();
  }, 1000);
  updateClock();

  // --- High-DPI & Responsive Canvas Scaling ---
  function setupHiDPI(canvas, ctx) {
    if (!canvas || !ctx) return null;
    const dpr = window.devicePixelRatio || 1;
    const parent = canvas.parentElement;
    let width = parent ? parent.clientWidth : canvas.width;
    let height = parent ? parent.clientHeight : canvas.height;
    if (width <= 0) width = 300;
    if (height <= 0) height = 200;

    const targetW = Math.round(width * dpr);
    const targetH = Math.round(height * dpr);
    if (canvas.width !== targetW || canvas.height !== targetH) {
      canvas.width = targetW;
      canvas.height = targetH;
    }
    ctx.resetTransform();
    ctx.scale(dpr, dpr);
    return { width, height };
  }

  // =========================================================================
  // AUTOMOTIVE FUEL GAUGE DIAL (BATTERY SOC: 0 - 100%)
  // =========================================================================
  const START_ANGLE_FUEL = 0.82 * Math.PI; // ~147 degrees
  const END_ANGLE_FUEL = 2.18 * Math.PI;   // ~392 degrees
  const SWEEP_ANGLE_FUEL = END_ANGLE_FUEL - START_ANGLE_FUEL;

  function socToAngle(soc) {
    const clamped = Math.max(0, Math.min(100, soc));
    return START_ANGLE_FUEL + (clamped / 100.0) * SWEEP_ANGLE_FUEL;
  }

  function drawFuelGauge() {
    if (!ctxGauge) return;
    const dims = setupHiDPI(canvasGauge, ctxGauge);
    if (!dims) return;
    const w = dims.width;
    const h = dims.height;
    const cx = w / 2;
    const cy = h * 0.70;
    const r = Math.min(w * 0.44, h * 0.58);

    ctxGauge.clearRect(0, 0, w, h);

    // 1. Gauge Background Track
    ctxGauge.beginPath();
    ctxGauge.arc(cx, cy, r, START_ANGLE_FUEL, END_ANGLE_FUEL);
    ctxGauge.strokeStyle = 'rgba(255, 255, 255, 0.08)';
    ctxGauge.lineWidth = 14;
    ctxGauge.lineCap = 'round';
    ctxGauge.stroke();

    // 2. Color-Coded Zones
    // Red reserve (0-20%)
    ctxGauge.beginPath();
    ctxGauge.arc(cx, cy, r, socToAngle(0), socToAngle(20));
    ctxGauge.strokeStyle = '#ef4444';
    ctxGauge.lineWidth = 14;
    ctxGauge.stroke();

    // Amber mid zone (20-50%)
    ctxGauge.beginPath();
    ctxGauge.arc(cx, cy, r, socToAngle(20), socToAngle(50));
    ctxGauge.strokeStyle = '#f59e0b';
    ctxGauge.lineWidth = 14;
    ctxGauge.stroke();

    // Emerald full zone (50-100%)
    ctxGauge.beginPath();
    ctxGauge.arc(cx, cy, r, socToAngle(50), socToAngle(100));
    ctxGauge.strokeStyle = '#10b981';
    ctxGauge.lineWidth = 14;
    ctxGauge.lineCap = 'round';
    ctxGauge.stroke();

    // 3. Active Fill Glow Arc up to displayedSOC
    if (displayedSOC > 1) {
      ctxGauge.beginPath();
      ctxGauge.arc(cx, cy, r, START_ANGLE_FUEL, socToAngle(displayedSOC));
      ctxGauge.strokeStyle = displayedSOC <= 20 ? '#ef4444' : displayedSOC <= 50 ? '#f59e0b' : '#34d399';
      ctxGauge.lineWidth = 6;
      ctxGauge.shadowColor = ctxGauge.strokeStyle;
      ctxGauge.shadowBlur = 10;
      ctxGauge.stroke();
      ctxGauge.shadowBlur = 0;
    }

    // 4. Tick Marks & Calibrations
    const tickCount = 20; // Every 5%
    for (let i = 0; i <= tickCount; i++) {
      const pct = (i / tickCount) * 100;
      const angle = socToAngle(pct);
      const isMajor = (i % 5 === 0); // 0, 25, 50, 75, 100
      const innerR = isMajor ? r - 20 : r - 14;
      const outerR = r - 8;

      const cos = Math.cos(angle);
      const sin = Math.sin(angle);

      ctxGauge.beginPath();
      ctxGauge.moveTo(cx + innerR * cos, cy + innerR * sin);
      ctxGauge.lineTo(cx + outerR * cos, cy + outerR * sin);
      ctxGauge.strokeStyle = isMajor ? '#ffffff' : 'rgba(255, 255, 255, 0.3)';
      ctxGauge.lineWidth = isMajor ? 2.5 : 1.2;
      ctxGauge.stroke();

      // Major labels (E, 1/4, 1/2, 3/4, F)
      if (isMajor) {
        const textR = r - 32;
        const tx = cx + textR * cos;
        const ty = cy + textR * sin;
        ctxGauge.save();
        ctxGauge.font = 'bold 12px -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif';
        ctxGauge.textAlign = 'center';
        ctxGauge.textBaseline = 'middle';
        
        let label = '';
        if (pct === 0) {
          label = 'E';
          ctxGauge.fillStyle = '#f87171';
        } else if (pct === 25) {
          label = '1/4';
          ctxGauge.fillStyle = '#cbd5e1';
        } else if (pct === 50) {
          label = '1/2';
          ctxGauge.fillStyle = '#f1f5f9';
        } else if (pct === 75) {
          label = '3/4';
          ctxGauge.fillStyle = '#cbd5e1';
        } else if (pct === 100) {
          label = 'F';
          ctxGauge.fillStyle = '#34d399';
        }
        ctxGauge.fillText(label, tx, ty);
        ctxGauge.restore();
      }
    }

    // 5. Automotive Needle
    const needleAngle = socToAngle(displayedSOC);
    const needleLen = r - 6;
    const needleBaseW = 7;

    ctxGauge.save();
    ctxGauge.translate(cx, cy);
    ctxGauge.rotate(needleAngle);

    // Needle shadow
    ctxGauge.beginPath();
    ctxGauge.moveTo(0, -needleBaseW);
    ctxGauge.lineTo(needleLen, 0);
    ctxGauge.lineTo(0, needleBaseW);
    ctxGauge.lineTo(-16, 0);
    ctxGauge.closePath();
    ctxGauge.fillStyle = '#f87171';
    ctxGauge.shadowColor = '#ef4444';
    ctxGauge.shadowBlur = 12;
    ctxGauge.fill();

    // Needle tip highlight
    ctxGauge.beginPath();
    ctxGauge.moveTo(needleLen - 30, 0);
    ctxGauge.lineTo(needleLen, 0);
    ctxGauge.strokeStyle = '#ffffff';
    ctxGauge.lineWidth = 2.5;
    ctxGauge.stroke();

    ctxGauge.restore();

    // 6. Needle Metallic Center Hub Cap
    ctxGauge.beginPath();
    ctxGauge.arc(cx, cy, 17, 0, 2 * Math.PI);
    const hubGrad = ctxGauge.createRadialGradient(cx - 3, cy - 3, 2, cx, cy, 17);
    hubGrad.addColorStop(0, '#64748b');
    hubGrad.addColorStop(0.6, '#1e293b');
    hubGrad.addColorStop(1, '#0f172a');
    ctxGauge.fillStyle = hubGrad;
    ctxGauge.fill();
    ctxGauge.strokeStyle = '#94a3b8';
    ctxGauge.lineWidth = 2;
    ctxGauge.stroke();

    ctxGauge.beginPath();
    ctxGauge.arc(cx, cy, 5, 0, 2 * Math.PI);
    ctxGauge.fillStyle = '#f87171';
    ctxGauge.fill();
  }

  // =========================================================================
  // DUAL-NEEDLE SOLAR SPEEDOMETER
  //   Outer primary arc & bold orange needle : Solar Power Flow  (0 - 400W)
  //   Inner secondary arc & slim cyan needle : String Voltage    (0 - 100V)
  // =========================================================================
  // Sweeps 240 degrees from 150 deg (bottom-left) to 390 deg (bottom-right)
  const START_ANGLE_SPEEDO = 0.83 * Math.PI; // ~150 degrees
  const END_ANGLE_SPEEDO = 2.17 * Math.PI;   // ~390 degrees
  const SWEEP_ANGLE_SPEEDO = END_ANGLE_SPEEDO - START_ANGLE_SPEEDO;
  const MAX_SPEEDO_WATTS = 400; // 4x 100W nominal 2S2P array

  function wattsToAngle(watts) {
    const clamped = Math.max(0, Math.min(MAX_SPEEDO_WATTS, watts));
    return START_ANGLE_SPEEDO + (clamped / MAX_SPEEDO_WATTS) * SWEEP_ANGLE_SPEEDO;
  }

  function voltsToAngle(volts) {
    const clamped = Math.max(0, Math.min(100, volts));
    return START_ANGLE_SPEEDO + (clamped / 100.0) * SWEEP_ANGLE_SPEEDO;
  }

  function drawSpeedometer() {
    if (!ctxSpeedo) return;
    const dims = setupHiDPI(canvasSpeedo, ctxSpeedo);
    if (!dims) return;
    const w = dims.width;
    const h = dims.height;
    const cx = w / 2;
    const isCompact = h < 165;
    const topPad = isCompact ? 20 : 25;
    const cy = isCompact ? h * 0.58 : h * 0.55;
    const r = Math.max(36, Math.min(w * 0.37, cy - topPad));
    const rVolt = r * 0.68;

    ctxSpeedo.clearRect(0, 0, w, h);

    // 1. OUTER PRIMARY TRACK — Solar Power (0 - 400W)
    const outerTrackW = isCompact ? 8 : 11;
    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, r, START_ANGLE_SPEEDO, END_ANGLE_SPEEDO);
    ctxSpeedo.strokeStyle = 'rgba(255, 255, 255, 0.08)';
    ctxSpeedo.lineWidth = outerTrackW;
    ctxSpeedo.lineCap = 'round';
    ctxSpeedo.stroke();

    // Subtle colour zones on outer power track
    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, r, wattsToAngle(0), wattsToAngle(150));
    ctxSpeedo.strokeStyle = 'rgba(34, 197, 94, 0.28)';
    ctxSpeedo.lineWidth = outerTrackW;
    ctxSpeedo.lineCap = 'butt';
    ctxSpeedo.stroke();

    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, r, wattsToAngle(150), wattsToAngle(320));
    ctxSpeedo.strokeStyle = 'rgba(245, 158, 11, 0.34)';
    ctxSpeedo.lineWidth = outerTrackW;
    ctxSpeedo.stroke();

    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, r, wattsToAngle(320), wattsToAngle(400));
    ctxSpeedo.strokeStyle = 'rgba(251, 146, 60, 0.52)';
    ctxSpeedo.lineWidth = outerTrackW;
    ctxSpeedo.lineCap = 'round';
    ctxSpeedo.stroke();

    // Active Luminous Power Flow Arc (0 -> displayedPvWatts; off at 0W!)
    if (displayedPvWatts >= 0.5) {
      ctxSpeedo.beginPath();
      ctxSpeedo.arc(cx, cy, r, START_ANGLE_SPEEDO, wattsToAngle(displayedPvWatts));
      ctxSpeedo.strokeStyle = displayedPvWatts >= 280 ? '#fb923c' : '#f59e0b';
      ctxSpeedo.lineWidth = isCompact ? 5 : 6.5;
      ctxSpeedo.lineCap = 'round';
      ctxSpeedo.shadowColor = '#f59e0b';
      ctxSpeedo.shadowBlur = 10;
      ctxSpeedo.stroke();
      ctxSpeedo.shadowBlur = 0;
    }

    // Outer Power Ticks & Labels (0..400W)
    const powerLabelStep = isCompact ? 100 : 50;
    for (let pw = 0; pw <= MAX_SPEEDO_WATTS; pw += 25) {
      const angle = wattsToAngle(pw);
      const isMajor = (pw % 50 === 0);
      const innerR = isMajor ? r - (isCompact ? 12 : 16) : r - (isCompact ? 8 : 11);
      const outerR = r - (outerTrackW / 2 + 1);
      const cos = Math.cos(angle);
      const sin = Math.sin(angle);

      ctxSpeedo.beginPath();
      ctxSpeedo.moveTo(cx + innerR * cos, cy + innerR * sin);
      ctxSpeedo.lineTo(cx + outerR * cos, cy + outerR * sin);
      ctxSpeedo.strokeStyle = isMajor ? 'rgba(254, 215, 170, 0.92)' : 'rgba(255, 255, 255, 0.28)';
      ctxSpeedo.lineWidth = isMajor ? 2.0 : 1.0;
      ctxSpeedo.stroke();

      if (pw % powerLabelStep === 0) {
        const isEnd = (pw === 0 || pw === MAX_SPEEDO_WATTS);
        const textR = r + (isCompact ? 12 : 15);
        let lx = cx + textR * cos;
        let ly = cy + textR * sin;
        if (isEnd) {
          lx += (pw === 0 ? -6 : 10);
          ly -= (isCompact ? 6 : 4);
        }
        ctxSpeedo.save();
        ctxSpeedo.font = `700 ${isCompact ? 9.5 : 10.5}px -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif`;
        ctxSpeedo.textAlign = 'center';
        ctxSpeedo.textBaseline = 'middle';
        ctxSpeedo.fillStyle = pw >= 300 ? '#fdba74' : '#f1f5f9';
        ctxSpeedo.fillText(pw === MAX_SPEEDO_WATTS ? '400W' : String(pw), lx, ly);
        ctxSpeedo.restore();
      }
    }

    // 2. INNER SECONDARY TRACK — String Voltage (0 - 100V, Redline >= 85V)
    const voltTrackW = isCompact ? 4 : 5;
    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, rVolt, voltsToAngle(0), voltsToAngle(60));
    ctxSpeedo.strokeStyle = 'rgba(56, 189, 248, 0.28)';
    ctxSpeedo.lineWidth = voltTrackW;
    ctxSpeedo.lineCap = 'round';
    ctxSpeedo.stroke();

    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, rVolt, voltsToAngle(60), voltsToAngle(85));
    ctxSpeedo.strokeStyle = 'rgba(245, 158, 11, 0.38)';
    ctxSpeedo.lineWidth = voltTrackW;
    ctxSpeedo.lineCap = 'butt';
    ctxSpeedo.stroke();

    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, rVolt, voltsToAngle(85), voltsToAngle(100));
    ctxSpeedo.strokeStyle = 'rgba(239, 68, 68, 0.78)';
    ctxSpeedo.lineWidth = voltTrackW;
    ctxSpeedo.lineCap = 'round';
    ctxSpeedo.stroke();

    // Active Cyan Voltage Arc (0 -> displayedPvVolts)
    const voltColor = displayedPvVolts >= 85 ? '#ef4444' : (displayedPvVolts >= 60 ? '#f59e0b' : '#38bdf8');
    if (displayedPvVolts > 0.5) {
      ctxSpeedo.beginPath();
      ctxSpeedo.arc(cx, cy, rVolt, START_ANGLE_SPEEDO, voltsToAngle(displayedPvVolts));
      ctxSpeedo.strokeStyle = voltColor;
      ctxSpeedo.lineWidth = isCompact ? 3.5 : 4.5;
      ctxSpeedo.lineCap = 'round';
      ctxSpeedo.shadowColor = voltColor;
      ctxSpeedo.shadowBlur = 7;
      ctxSpeedo.stroke();
      ctxSpeedo.shadowBlur = 0;
    }

    // Inner Voltage Ticks & Compact Calibrations (0..100V)
    const voltLabelStep = isCompact ? 50 : 20;
    for (let v = 0; v <= 100; v += 10) {
      const angle = voltsToAngle(v);
      const isMajor = (v % 20 === 0);
      const cos = Math.cos(angle);
      const sin = Math.sin(angle);
      const tIn = rVolt - (isMajor ? 6 : 4);
      const tOut = rVolt - 1;
      ctxSpeedo.beginPath();
      ctxSpeedo.moveTo(cx + tIn * cos, cy + tIn * sin);
      ctxSpeedo.lineTo(cx + tOut * cos, cy + tOut * sin);
      ctxSpeedo.strokeStyle = v >= 85 ? '#f87171' : (isMajor ? 'rgba(125, 211, 252, 0.85)' : 'rgba(125, 211, 252, 0.35)');
      ctxSpeedo.lineWidth = isMajor ? 1.5 : 1.0;
      ctxSpeedo.stroke();

      if (v % voltLabelStep === 0) {
        const labelR = rVolt - (isCompact ? 13 : 15);
        ctxSpeedo.save();
        ctxSpeedo.font = `700 ${isCompact ? 8 : 9}px -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif`;
        ctxSpeedo.textAlign = 'center';
        ctxSpeedo.textBaseline = 'middle';
        ctxSpeedo.fillStyle = v >= 85 ? '#fca5a5' : '#7dd3fc';
        ctxSpeedo.fillText(v === 100 ? '100V' : `${v}V`, cx + labelR * cos, cy + labelR * sin);
        ctxSpeedo.restore();
      }
    }

    // 3. SECONDARY NEEDLE — String Voltage (slim cyan needle reaching inner ring)
    const voltAngle = voltsToAngle(displayedPvVolts);
    const voltNeedleLen = rVolt + 4;
    ctxSpeedo.save();
    ctxSpeedo.translate(cx, cy);
    ctxSpeedo.rotate(voltAngle);
    ctxSpeedo.beginPath();
    ctxSpeedo.moveTo(0, -3);
    ctxSpeedo.lineTo(voltNeedleLen, 0);
    ctxSpeedo.lineTo(0, 3);
    ctxSpeedo.lineTo(-10, 0);
    ctxSpeedo.closePath();
    ctxSpeedo.fillStyle = voltColor;
    ctxSpeedo.shadowColor = voltColor;
    ctxSpeedo.shadowBlur = 9;
    ctxSpeedo.fill();
    ctxSpeedo.beginPath();
    ctxSpeedo.moveTo(voltNeedleLen - 16, 0);
    ctxSpeedo.lineTo(voltNeedleLen, 0);
    ctxSpeedo.strokeStyle = '#e0f2fe';
    ctxSpeedo.lineWidth = 1.6;
    ctxSpeedo.stroke();
    ctxSpeedo.restore();

    // 4. PRIMARY NEEDLE — Solar Power Flow (bold gold/orange reaching outer ring)
    const powerAngle = wattsToAngle(displayedPvWatts);
    const powerNeedleLen = r - 3;
    const powerActive = displayedPvWatts >= 0.5;
    ctxSpeedo.save();
    ctxSpeedo.translate(cx, cy);
    ctxSpeedo.rotate(powerAngle);
    ctxSpeedo.beginPath();
    ctxSpeedo.moveTo(0, -5);
    ctxSpeedo.lineTo(powerNeedleLen, 0);
    ctxSpeedo.lineTo(0, 5);
    ctxSpeedo.lineTo(-14, 0);
    ctxSpeedo.closePath();
    ctxSpeedo.fillStyle = powerActive ? '#fb923c' : '#94a3b8';
    ctxSpeedo.shadowColor = powerActive ? '#f97316' : 'rgba(148, 163, 184, 0.35)';
    ctxSpeedo.shadowBlur = powerActive ? 12 : 4;
    ctxSpeedo.fill();
    ctxSpeedo.beginPath();
    ctxSpeedo.moveTo(powerNeedleLen - 22, 0);
    ctxSpeedo.lineTo(powerNeedleLen, 0);
    ctxSpeedo.strokeStyle = powerActive ? '#ffffff' : '#cbd5e1';
    ctxSpeedo.lineWidth = 2.2;
    ctxSpeedo.stroke();
    ctxSpeedo.restore();

    // 5. Layered Hub Cap (cyan outer ring + solar orange core dot)
    const hubR = isCompact ? 11 : 14;
    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, hubR, 0, 2 * Math.PI);
    const hubGrad = ctxSpeedo.createRadialGradient(cx - 2, cy - 2, 1, cx, cy, hubR);
    hubGrad.addColorStop(0, '#94a3b8');
    hubGrad.addColorStop(0.55, '#334155');
    hubGrad.addColorStop(1, '#0f172a');
    ctxSpeedo.fillStyle = hubGrad;
    ctxSpeedo.fill();
    ctxSpeedo.strokeStyle = voltColor;
    ctxSpeedo.lineWidth = 1.8;
    ctxSpeedo.stroke();

    ctxSpeedo.beginPath();
    ctxSpeedo.arc(cx, cy, isCompact ? 3.5 : 4.5, 0, 2 * Math.PI);
    ctxSpeedo.fillStyle = powerActive ? '#f97316' : '#94a3b8';
    ctxSpeedo.fill();

    // 6. Update Dual Digital Center Readout
    if (elSpeedoPower) {
      elSpeedoPower.innerHTML = `${Math.round(displayedPvWatts)}<span class="unit">W</span>`;
    }
    if (elSpeedoVolts) {
      elSpeedoVolts.innerHTML = `${displayedPvVolts.toFixed(1)}<span class="unit">V</span>`;
    }
    if (elSpeedoFlowSub) {
      if (targetPvWatts >= 1) {
        elSpeedoFlowSub.textContent = `CHARGING · ${targetPvAmps.toFixed(2)}A FLOW`;
        elSpeedoFlowSub.className = 'speedo-label tone-charging';
      } else if (targetPvVolts >= 15) {
        elSpeedoFlowSub.textContent = `VOLTS ONLY · 0.00A NO FLOW`;
        elSpeedoFlowSub.className = 'speedo-label tone-pressure';
      } else {
        elSpeedoFlowSub.textContent = `SOLAR STANDBY (0.00A)`;
        elSpeedoFlowSub.className = 'speedo-label tone-standby';
      }
    }
  }

  let needleAnimId = null;

  // Smooth needle damping loop for both instrument dials
  function animateNeedles() {
    let changed = false;

    const diffSOC = targetSOC - displayedSOC;
    if (Math.abs(diffSOC) > 0.05) {
      displayedSOC += diffSOC * 0.12;
      drawFuelGauge();
      changed = true;
    } else if (displayedSOC !== targetSOC) {
      displayedSOC = targetSOC;
      drawFuelGauge();
    }

    let speedoDirty = false;
    const diffVolts = targetPvVolts - displayedPvVolts;
    if (Math.abs(diffVolts) > 0.05) {
      displayedPvVolts += diffVolts * 0.10;
      speedoDirty = true;
      changed = true;
    } else if (displayedPvVolts !== targetPvVolts) {
      displayedPvVolts = targetPvVolts;
      speedoDirty = true;
    }

    const diffWatts = targetPvWatts - displayedPvWatts;
    if (Math.abs(diffWatts) > 0.25) {
      displayedPvWatts += diffWatts * 0.12;
      speedoDirty = true;
      changed = true;
    } else if (displayedPvWatts !== targetPvWatts) {
      displayedPvWatts = targetPvWatts;
      speedoDirty = true;
    }

    if (speedoDirty) {
      drawSpeedometer();
    }

    if (changed) {
      needleAnimId = requestAnimationFrame(animateNeedles);
    } else {
      needleAnimId = null;
    }
  }

  function triggerNeedleAnimation() {
    if (!needleAnimId) {
      needleAnimId = requestAnimationFrame(animateNeedles);
    }
  }
  triggerNeedleAnimation();

  // =========================================================================
  // 24-HOUR SOLAR POWER & VOLTAGE DUAL-AXIS CHART
  // =========================================================================
  let cachedPoints24h = null;
  let cachedMetrics24h = null;
  let activeHoverIdx24h = -1;
  let cachedPeakBadge24h = null;
  let isHoveringPeakBadge = false;

  // Official NOAA / NRC Canada astronomical ephemeris for Dorset, Ontario (45.2447° N, 78.8950° W)
  function getDorsetSunTimes(refDate) {
    if (historyData && historyData.sun_times && historyData.sun_times.sunrise && historyData.sun_times.sunset) {
      return historyData.sun_times;
    }
    const d = refDate || new Date();
    const lat = 45.2447;
    const lon = -78.8950;
    const startOfYear = new Date(Date.UTC(d.getUTCFullYear(), 0, 1));
    const dayOfYear = Math.floor((d.getTime() - startOfYear.getTime()) / (24 * 3600 * 1000)) + 1;
    const gamma = (2 * Math.PI / 365) * (dayOfYear - 1);
    const eqtime = 229.18 * (0.000075 + 0.001868 * Math.cos(gamma) - 0.032077 * Math.sin(gamma)
                             - 0.014615 * Math.cos(2 * gamma) - 0.040849 * Math.sin(2 * gamma));
    const decl = 0.006918 - 0.399912 * Math.cos(gamma) + 0.070257 * Math.sin(gamma)
                 - 0.006758 * Math.cos(2 * gamma) + 0.000907 * Math.sin(2 * gamma)
                 - 0.002697 * Math.cos(3 * gamma) + 0.00148 * Math.sin(3 * gamma);
    const zenithRad = 90.833 * Math.PI / 180;
    const latRad = lat * Math.PI / 180;
    const cosHA = (Math.cos(zenithRad) / (Math.cos(latRad) * Math.cos(decl))) - (Math.tan(latRad) * Math.tan(decl));
    if (cosHA > 1 || cosHA < -1) return null;
    const haDeg = Math.acos(cosHA) * 180 / Math.PI;
    const solarNoonUTCMin = 720 - (4 * lon) - eqtime;
    const sunriseUTCMin = solarNoonUTCMin - (haDeg * 4);
    const sunsetUTCMin = solarNoonUTCMin + (haDeg * 4);

    const midnightUTC = Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate());
    const sr = new Date(midnightUTC + sunriseUTCMin * 60000);
    const ss = new Date(midnightUTC + sunsetUTCMin * 60000);
    const sn = new Date(midnightUTC + solarNoonUTCMin * 60000);

    const formatDorsetTimeStr = dObj => new Intl.DateTimeFormat('en-CA', {
      timeZone: 'America/Toronto',
      hour12: false,
      hour: '2-digit',
      minute: '2-digit'
    }).format(dObj);

    const pad = n => (n < 10 ? '0' + n : '' + n);
    const srTime = formatDorsetTimeStr(sr);
    const ssTime = formatDorsetTimeStr(ss);
    const snTime = formatDorsetTimeStr(sn);
    const dayLenMin = Math.round((ss.getTime() - sr.getTime()) / 60000);
    const dayLength = Math.floor(dayLenMin / 60) + 'h ' + pad(dayLenMin % 60) + 'm';

    return {
      location: 'Dorset, Ontario',
      latitude: lat,
      longitude: lon,
      sunrise: sr.toISOString(),
      sunset: ss.toISOString(),
      solar_noon: sn.toISOString(),
      sunrise_time: srTime,
      sunset_time: ssTime,
      solar_noon_time: snTime,
      day_length: dayLength,
      source: 'NOAA / NRC Canada Astronomical Ephemeris'
    };
  }

  function draw24hChart(points, mode) {
    if (!ctx24h || !points || points.length === 0) return;
    if (!mode) mode = currentTimespan || 'today';
    cachedPoints24h = points;
    const dims = setupHiDPI(canvas24h, ctx24h);
    if (!dims) return;
    const w = dims.width;
    const h = dims.height;

    // Margins: left for Watts, right for Volts, bottom for timestamps
    const isNarrow = w < 460;
    const padLeft = isNarrow ? 50 : 45;
    const padRight = isNarrow ? 44 : 38;
    const padTop = 28;
    const padBottom = 28;
    const plotW = w - padLeft - padRight;
    const plotH = h - padTop - padBottom;

    ctx24h.clearRect(0, 0, w, h);

    let maxW = 50;
    let maxV = 40;
    let peakSolarW = 0;
    let peakSolarV = 0;

    points.forEach(p => {
      const sw = p.solar_power_w || 0;
      const bw = p.battery_power_w || 0;
      const pvV = p.pv_voltage_v || 0;
      const sunW = p.sun_potential_w || 0;
      if (sw > peakSolarW) peakSolarW = sw;
      if (pvV > peakSolarV) peakSolarV = pvV;
      if (sw > maxW) maxW = sw;
      if (bw > maxW) maxW = bw;
      if (sunW > maxW) maxW = sunW;
      if (pvV > maxV) maxV = pvV;
    });

    // Map peakSolarW to true Solar Power generation for the active period (not bucketed average)
    let periodTruePeakSolarW = 0;
    if (mode === 'today') {
      if (historyData && historyData.days_7d) {
        const todayRec = historyData.days_7d.find(d => d.day_label === 'Today' || (d.date && lastTelemetry && lastTelemetry.timestamp && d.date === lastTelemetry.timestamp.substring(0, 10)));
        if (todayRec && todayRec.peak_solar_w) periodTruePeakSolarW = Math.max(periodTruePeakSolarW, todayRec.peak_solar_w);
      }
      if (lastTelemetry) {
        if (lastTelemetry.max_charging_power_today_w) periodTruePeakSolarW = Math.max(periodTruePeakSolarW, lastTelemetry.max_charging_power_today_w);
        if (lastTelemetry.pv_power_w) periodTruePeakSolarW = Math.max(periodTruePeakSolarW, lastTelemetry.pv_power_w);
      }
    } else if (mode === 'week') {
      if (historyData && historyData.days_7d) {
        periodTruePeakSolarW = historyData.days_7d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
      }
    } else if (mode === 'month') {
      if (historyData && historyData.days_30d) {
        periodTruePeakSolarW = historyData.days_30d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
      }
    } else if (mode === 'quarter') {
      if (historyData && historyData.days_90d) {
        periodTruePeakSolarW = historyData.days_90d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
      }
    } else if (mode === 'halfyear') {
      if (historyData && historyData.days_180d) {
        periodTruePeakSolarW = historyData.days_180d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
      }
    } else if (mode === 'year') {
      if (historyData && historyData.days_365d) {
        periodTruePeakSolarW = historyData.days_365d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
      } else if (historyData && historyData.months_12m) {
        periodTruePeakSolarW = historyData.months_12m.reduce((m, d) => Math.max(m, d.peak_watts || 0), 0);
      }
    }

    // Map peakSolarV to true Solar Voltage peak for the active period (so high values persist across downsampling)
    let periodTruePeakSolarV = 0;
    if (mode === 'today') {
      if (historyData && historyData.days_7d) {
        const todayRec = historyData.days_7d.find(d => d.day_label === 'Today' || (d.date && lastTelemetry && lastTelemetry.timestamp && d.date === lastTelemetry.timestamp.substring(0, 10)));
        if (todayRec && todayRec.max_pv_v) periodTruePeakSolarV = Math.max(periodTruePeakSolarV, todayRec.max_pv_v);
      }
      if (lastTelemetry && lastTelemetry.pv_voltage_v) {
        periodTruePeakSolarV = Math.max(periodTruePeakSolarV, lastTelemetry.pv_voltage_v);
      }
    } else if (mode === 'week') {
      if (historyData && historyData.days_7d) {
        periodTruePeakSolarV = historyData.days_7d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
      }
    } else if (mode === 'month') {
      if (historyData && historyData.days_30d) {
        periodTruePeakSolarV = historyData.days_30d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
      }
    } else if (mode === 'quarter') {
      if (historyData && historyData.days_90d) {
        periodTruePeakSolarV = historyData.days_90d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
      }
    } else if (mode === 'halfyear') {
      if (historyData && historyData.days_180d) {
        periodTruePeakSolarV = historyData.days_180d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
      }
    } else if (mode === 'year') {
      if (historyData && historyData.days_365d) {
        periodTruePeakSolarV = historyData.days_365d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
      }
    }

    if (periodTruePeakSolarV > peakSolarV) {
      peakSolarV = periodTruePeakSolarV;
    }

    // Monotonic persistence guarantee: a broader timespan must never drop below a shorter nested timespan
    if (historyData) {
      if (mode === 'month' || mode === 'quarter' || mode === 'halfyear' || mode === 'year') {
        if (historyData.days_7d) {
          const wV = historyData.days_7d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
          const wW = historyData.days_7d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
          if (wV > peakSolarV) peakSolarV = wV;
          if (wW > peakSolarW) peakSolarW = wW;
        }
      }
      if (mode === 'quarter' || mode === 'halfyear' || mode === 'year') {
        if (historyData.days_30d) {
          const mV = historyData.days_30d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
          const mW = historyData.days_30d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
          if (mV > peakSolarV) peakSolarV = mV;
          if (mW > peakSolarW) peakSolarW = mW;
        }
      }
      if (mode === 'halfyear' || mode === 'year') {
        if (historyData.days_90d) {
          const qV = historyData.days_90d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
          const qW = historyData.days_90d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
          if (qV > peakSolarV) peakSolarV = qV;
          if (qW > peakSolarW) peakSolarW = qW;
        }
      }
      if (mode === 'year') {
        if (historyData.days_180d) {
          const hV = historyData.days_180d.reduce((m, d) => Math.max(m, d.max_pv_v || 0), 0);
          const hW = historyData.days_180d.reduce((m, d) => Math.max(m, d.peak_solar_w || 0), 0);
          if (hV > peakSolarV) peakSolarV = hV;
          if (hW > peakSolarW) peakSolarW = hW;
        }
      }
    }

    if (periodTruePeakSolarW > peakSolarW) {
      peakSolarW = periodTruePeakSolarW;
    }

    if (peakSolarW > maxW) maxW = peakSolarW;
    if (peakSolarV > maxV) maxV = peakSolarV;
    maxW = Math.ceil(maxW / 50) * 50;
    maxV = Math.ceil(maxV / 10) * 10;
    cachedMetrics24h = { padLeft, padRight, padTop, padBottom, plotW, plotH, maxW, maxV, w, h, mode };

    if (elPeak24h) {
      if (mode === 'week') {
        elPeak24h.textContent = `7d Peak Solar: ${peakSolarW} W • Max Solar: ${peakSolarV.toFixed(1)} V`;
      } else if (mode === 'month') {
        elPeak24h.textContent = `30d Peak Solar: ${peakSolarW} W • Max Solar: ${peakSolarV.toFixed(1)} V`;
      } else if (mode === 'quarter') {
        elPeak24h.textContent = `Quarter Peak Solar: ${peakSolarW} W • Max Solar: ${peakSolarV.toFixed(1)} V`;
      } else if (mode === 'halfyear') {
        elPeak24h.textContent = `6-Month Peak Solar: ${peakSolarW} W • Max Solar: ${peakSolarV.toFixed(1)} V`;
      } else if (mode === 'year') {
        elPeak24h.textContent = `1-Year Peak Solar: ${peakSolarW} W • Max Solar: ${peakSolarV.toFixed(1)} V`;
      } else {
        elPeak24h.textContent = `24h Peak Solar: ${peakSolarW} W • Max Solar: ${peakSolarV.toFixed(1)} V`;
      }
      const details = resolvePeakRecordDetails(mode, peakSolarV, peakSolarW);
      elPeak24h.title = `${details.title}: Max ${details.voltageStr} set ${details.voltageTimeStr} • Peak ${details.powerStr} set ${details.powerTimeStr}`;
      elPeak24h.style.cursor = 'pointer';
    }

    // Toggle sun & peak legend items based on mode & peak
    if (elLegItemSun) {
      elLegItemSun.style.display = (mode === 'today') ? 'inline-flex' : 'none';
    }
    if (elLegItemPeak) {
      elLegItemPeak.style.display = (peakSolarW > 0) ? 'inline-flex' : 'none';
    }

    // Determine Sunrise and Sunset positions for Dorset, Ontario
    let xSunrise = null;
    let xSunset = null;
    let sunTimes = null;

    if (mode === 'today') {
      let tStart = 0;
      let tEnd = 0;
      if (points.length > 0 && points[0].timestamp && points[points.length - 1].timestamp) {
        tStart = new Date(points[0].timestamp).getTime();
        tEnd = new Date(points[points.length - 1].timestamp).getTime();
      }
      const tSpan = tEnd - tStart;
      sunTimes = getDorsetSunTimes(tEnd ? new Date(tEnd) : new Date());

      if (sunTimes && sunTimes.sunrise && sunTimes.sunset) {
        const srBase = new Date(sunTimes.sunrise).getTime();
        const ssBase = new Date(sunTimes.sunset).getTime();

        if (tSpan > 0) {
          // Check previous day, current day, and next day to locate instances in window
          [-86400000, 0, 86400000].forEach(offset => {
            const srT = srBase + offset;
            if (srT >= tStart && srT <= tEnd) {
              xSunrise = padLeft + ((srT - tStart) / tSpan) * plotW;
            }
            const ssT = ssBase + offset;
            if (ssT >= tStart && ssT <= tEnd) {
              xSunset = padLeft + ((ssT - tStart) / tSpan) * plotW;
            }
          });
        }

        // Proportional fallback within 24h
        if (xSunrise === null && sunTimes.sunrise_time) {
          const [h, m] = sunTimes.sunrise_time.split(':').map(Number);
          xSunrise = padLeft + ((h * 60 + m) / 1440) * plotW;
        }
        if (xSunset === null && sunTimes.sunset_time) {
          const [h, m] = sunTimes.sunset_time.split(':').map(Number);
          xSunset = padLeft + ((h * 60 + m) / 1440) * plotW;
        }
      }

      if (elWindow24hLabel && sunTimes) {
        elWindow24hLabel.innerHTML = `24-Hour Flow &bull; <span style="color:#fbbf24;">🌅 ${sunTimes.sunrise_time}</span> &bull; <span style="color:#f97316;">🌇 ${sunTimes.sunset_time}</span> <span style="color:#94a3b8;">(${sunTimes.day_length} day in Dorset, ON)</span>`;
      }
    } else if (elWindow24hLabel) {
      if (mode === 'week') elWindow24hLabel.textContent = '7-Day Continuous Solar & Battery Flow (15m avg)';
      else if (mode === 'month') elWindow24hLabel.textContent = '30-Day Continuous Solar & Battery Flow (3h avg)';
      else if (mode === 'quarter') elWindow24hLabel.textContent = 'Quarterly Solar & Battery Flow (6h avg)';
      else if (mode === 'halfyear') elWindow24hLabel.textContent = '6-Month Solar & Battery Flow (12h avg)';
      else if (mode === 'year') elWindow24hLabel.textContent = '1-Year Solar & Battery Flow (24h avg)';
      else elWindow24hLabel.textContent = 'Multi-Timespan Solar & Battery Flow';
    }

    // 1. Grid Lines & Dual Y-Axis Labels
    const ySteps = 4;
    for (let i = 0; i <= ySteps; i++) {
      const yVal = Math.round((maxW / ySteps) * i);
      const vVal = Math.round((maxV / ySteps) * i);
      const yPos = padTop + plotH - (i / ySteps) * plotH;

      ctx24h.beginPath();
      ctx24h.moveTo(padLeft, yPos);
      ctx24h.lineTo(w - padRight, yPos);
      ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.06)';
      ctx24h.lineWidth = 1;
      ctx24h.stroke();

      // Left Y-Axis: Watts (High-Contrast Amber / Bright Slate)
      ctx24h.font = isNarrow ? '600 11.5px var(--font-mono)' : '10.5px var(--font-mono)';
      ctx24h.fillStyle = i === ySteps ? '#fbbf24' : '#cbd5e1';
      ctx24h.textAlign = 'right';
      ctx24h.fillText(`${yVal}W`, padLeft - 6, yPos + 4);

      // Right Y-Axis: Solar Volts (High-Contrast Sky Blue)
      ctx24h.fillStyle = i === ySteps ? '#38bdf8' : '#7dd3fc';
      ctx24h.textAlign = 'left';
      ctx24h.fillText(`${vVal}V`, w - padRight + 6, yPos + 4);
    }

    // Axis Unit Headers
    ctx24h.font = isNarrow ? 'bold 10.5px var(--font-mono)' : 'bold 9.5px var(--font-mono)';
    ctx24h.fillStyle = '#fbbf24';
    ctx24h.textAlign = 'right';
    ctx24h.fillText('WATTS', padLeft - 6, padTop - 10);

    ctx24h.fillStyle = '#38bdf8';
    ctx24h.textAlign = 'left';
    ctx24h.fillText('VOLTS', w - padRight + 6, padTop - 10);

    // 2. Build Coordinate Sets
    const coords = [];
    points.forEach((p, idx) => {
      const x = padLeft + (idx / (points.length - 1)) * plotW;
      const ySolar = padTop + plotH - ((p.solar_power_w || 0) / maxW) * plotH;
      const yBatt = padTop + plotH - ((p.battery_power_w || 0) / maxW) * plotH;
      const yVolt = padTop + plotH - ((p.pv_voltage_v || 0) / maxV) * plotH;
      const ySoc = padTop + plotH - ((p.battery_soc || 0) / 100) * plotH;
      const ySun = padTop + plotH - ((p.sun_potential_w || 0) / maxW) * plotH;
      coords.push({ x, ySolar, yBatt, yVolt, ySoc, ySun, p });
    });

    // Background Daylight Shading Band for Dorset, Ontario
    if (mode === 'today' && xSunrise !== null && xSunset !== null) {
      const xLeft = Math.max(padLeft, Math.min(xSunrise, xSunset));
      const xRight = Math.min(w - padRight, Math.max(xSunrise, xSunset));
      if (xRight > xLeft) {
        ctx24h.save();
        const dayBandGrad = ctx24h.createLinearGradient(0, padTop, 0, padTop + plotH);
        dayBandGrad.addColorStop(0, 'rgba(251, 191, 36, 0.05)');
        dayBandGrad.addColorStop(0.5, 'rgba(251, 191, 36, 0.025)');
        dayBandGrad.addColorStop(1, 'rgba(251, 191, 36, 0.008)');
        ctx24h.fillStyle = dayBandGrad;
        ctx24h.fillRect(xLeft, padTop, xRight - xLeft, plotH);
        ctx24h.restore();
      }
    }

    // BMS Charge-FET Cutoff Shading Bands (icy cyan tint when cold BMS blocked charging)
    if (coords.length > 1) {
      let spanStart = -1;
      const drawCutoffSpan = (sIdx, eIdx) => {
        const halfStep = plotW / Math.max(1, (coords.length - 1) * 2);
        const xL = Math.max(padLeft, coords[sIdx].x - halfStep);
        const xR = Math.min(w - padRight, coords[eIdx].x + halfStep);
        if (xR <= xL) return;
        ctx24h.save();
        ctx24h.fillStyle = 'rgba(56, 189, 248, 0.11)';
        ctx24h.fillRect(xL, padTop, xR - xL, plotH);
        ctx24h.fillStyle = 'rgba(56, 189, 248, 0.72)';
        ctx24h.fillRect(xL, padTop, xR - xL, 2.5);
        if (xR - xL >= 105) {
          ctx24h.font = 'bold 9.5px var(--font-mono)';
          ctx24h.fillStyle = '#7dd3fc';
          ctx24h.textAlign = 'center';
          ctx24h.fillText('❄️ BMS CUTOFF', (xL + xR) / 2, padTop + plotH - 22);
        }
        ctx24h.restore();
      };
      for (let i = 0; i < coords.length; i++) {
        const active = Boolean(coords[i].p && coords[i].p.bms_charge_cutoff);
        if (active && spanStart === -1) {
          spanStart = i;
        } else if (!active && spanStart !== -1) {
          drawCutoffSpan(spanStart, i - 1);
          spanStart = -1;
        }
      }
      if (spanStart !== -1) {
        drawCutoffSpan(spanStart, coords.length - 1);
      }
    }

    // 3. Layer A: Battery SOC Overlay (Subtle dotted line, 0-100%)
    ctx24h.beginPath();
    ctx24h.setLineDash([3, 4]);
    coords.forEach((pt, idx) => {
      if (idx === 0) ctx24h.moveTo(pt.x, pt.ySoc);
      else ctx24h.lineTo(pt.x, pt.ySoc);
    });
    ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.25)';
    ctx24h.lineWidth = 1.2;
    ctx24h.stroke();
    ctx24h.setLineDash([]); // reset

    // 4. Layer B: Solar Voltage Curve (Vivid Sky Blue #38bdf8)
    ctx24h.save();
    ctx24h.beginPath();
    ctx24h.setLineDash([]);
    coords.forEach((pt, i) => {
      if (i === 0) ctx24h.moveTo(pt.x, pt.yVolt);
      else ctx24h.lineTo(pt.x, pt.yVolt);
    });
    ctx24h.strokeStyle = '#38bdf8';
    ctx24h.lineWidth = 2.4;
    ctx24h.shadowColor = 'rgba(56, 189, 248, 0.45)';
    ctx24h.shadowBlur = 5;
    ctx24h.stroke();
    ctx24h.restore();

    // 5. Layer C: Solar Power Area Fill (Warm Amber)
    ctx24h.beginPath();
    ctx24h.moveTo(coords[0].x, padTop + plotH);
    coords.forEach(pt => ctx24h.lineTo(pt.x, pt.ySolar));
    ctx24h.lineTo(coords[coords.length - 1].x, padTop + plotH);
    ctx24h.closePath();

    const areaGrad = ctx24h.createLinearGradient(0, padTop, 0, padTop + plotH);
    areaGrad.addColorStop(0, 'rgba(245, 158, 11, 0.35)');
    areaGrad.addColorStop(0.7, 'rgba(245, 158, 11, 0.08)');
    areaGrad.addColorStop(1, 'rgba(245, 158, 11, 0.0)');
    ctx24h.fillStyle = areaGrad;
    ctx24h.fill();

    // 6. Layer D: Solar Power Line (Solid Amber - Primary Hero Metric)
    ctx24h.save();
    ctx24h.beginPath();
    coords.forEach((pt, i) => {
      if (i === 0) ctx24h.moveTo(pt.x, pt.ySolar);
      else ctx24h.lineTo(pt.x, pt.ySolar);
    });
    ctx24h.strokeStyle = '#f59e0b';
    ctx24h.lineWidth = 2.4;
    ctx24h.shadowColor = 'rgba(245, 158, 11, 0.45)';
    ctx24h.shadowBlur = 5;
    ctx24h.stroke();
    ctx24h.restore();

    // Layer D.2: Available Optical Sun Power Curve (Dashed Warm Amber/Gold #fbbf24)
    if (mode === 'today') {
      const hasSunData = points.some(p => p.sun_potential_w !== undefined && p.sun_potential_w > 0);
      if (hasSunData) {
        ctx24h.save();
        ctx24h.beginPath();
        ctx24h.setLineDash([4, 4]);
        coords.forEach((pt, i) => {
          if (i === 0) ctx24h.moveTo(pt.x, pt.ySun);
          else ctx24h.lineTo(pt.x, pt.ySun);
        });
        ctx24h.strokeStyle = '#fbbf24';
        ctx24h.lineWidth = 2.0;
        ctx24h.shadowColor = 'rgba(251, 191, 36, 0.45)';
        ctx24h.shadowBlur = 4;
        ctx24h.stroke();
        ctx24h.restore();
      }
      if (elLegItemSunPot) {
        elLegItemSunPot.style.display = hasSunData ? 'inline-flex' : 'none';
      }
    } else if (elLegItemSunPot) {
      elLegItemSunPot.style.display = 'none';
    }

    // 7. Layer E: Battery Routing Power Line (Emerald Green)
    ctx24h.beginPath();
    coords.forEach((pt, i) => {
      if (i === 0) ctx24h.moveTo(pt.x, pt.yBatt);
      else ctx24h.lineTo(pt.x, pt.yBatt);
    });
    ctx24h.strokeStyle = '#10b981';
    ctx24h.lineWidth = 1.8;
    ctx24h.stroke();

    // Layer E.2: Vertical Lines for Sunrise and Sunset (Dorset, Ontario)
    if (mode === 'today' && sunTimes) {
      // --- SUNRISE VERTICAL LINE & BADGE ---
      if (xSunrise !== null && xSunrise >= padLeft && xSunrise <= w - padRight) {
        ctx24h.save();
        ctx24h.beginPath();
        ctx24h.setLineDash([5, 4]);
        ctx24h.moveTo(xSunrise, padTop);
        ctx24h.lineTo(xSunrise, padTop + plotH);
        ctx24h.strokeStyle = 'rgba(251, 191, 36, 0.9)';
        ctx24h.lineWidth = 1.8;
        ctx24h.shadowColor = '#fbbf24';
        ctx24h.shadowBlur = 6;
        ctx24h.stroke();
        ctx24h.setLineDash([]);

        // Top Pill Badge
        const srLabel = `🌅 ${sunTimes.sunrise_time || '07:11'}`;
        ctx24h.font = 'bold 10px var(--font-mono, monospace)';
        const pillW = ctx24h.measureText(srLabel).width + 12;
        const pillH = 18;
        const pillX = Math.max(padLeft + 2, Math.min(w - padRight - pillW - 2, xSunrise - pillW / 2));
        const pillY = padTop + 2;

        ctx24h.fillStyle = 'rgba(15, 23, 42, 0.92)';
        ctx24h.strokeStyle = '#fbbf24';
        ctx24h.lineWidth = 1.2;
        ctx24h.beginPath();
        if (ctx24h.roundRect) ctx24h.roundRect(pillX, pillY, pillW, pillH, 4);
        else ctx24h.rect(pillX, pillY, pillW, pillH);
        ctx24h.fill();
        ctx24h.stroke();

        ctx24h.fillStyle = '#fef08a';
        ctx24h.textAlign = 'center';
        ctx24h.fillText(srLabel, pillX + pillW / 2, pillY + 13);

        // Bottom Label
        ctx24h.font = 'bold 9.5px var(--font-mono, monospace)';
        ctx24h.fillStyle = '#fde68a';
        ctx24h.textAlign = 'center';
        ctx24h.fillText('SUNRISE', xSunrise, padTop + plotH - 4);
        ctx24h.restore();
      }

      // --- SUNSET VERTICAL LINE & BADGE ---
      if (xSunset !== null && xSunset >= padLeft && xSunset <= w - padRight) {
        ctx24h.save();
        ctx24h.beginPath();
        ctx24h.setLineDash([5, 4]);
        ctx24h.moveTo(xSunset, padTop);
        ctx24h.lineTo(xSunset, padTop + plotH);
        ctx24h.strokeStyle = 'rgba(249, 115, 22, 0.9)';
        ctx24h.lineWidth = 1.8;
        ctx24h.shadowColor = '#f97316';
        ctx24h.shadowBlur = 6;
        ctx24h.stroke();
        ctx24h.setLineDash([]);

        // Top Pill Badge
        const ssLabel = `🌇 ${sunTimes.sunset_time || '19:00'}`;
        ctx24h.font = 'bold 10px var(--font-mono, monospace)';
        const pillW = ctx24h.measureText(ssLabel).width + 12;
        const pillH = 18;
        const pillX = Math.max(padLeft + 2, Math.min(w - padRight - pillW - 2, xSunset - pillW / 2));
        const pillY = padTop + 2;

        ctx24h.fillStyle = 'rgba(15, 23, 42, 0.92)';
        ctx24h.strokeStyle = '#f97316';
        ctx24h.lineWidth = 1.2;
        ctx24h.beginPath();
        if (ctx24h.roundRect) ctx24h.roundRect(pillX, pillY, pillW, pillH, 4);
        else ctx24h.rect(pillX, pillY, pillW, pillH);
        ctx24h.fill();
        ctx24h.stroke();

        ctx24h.fillStyle = '#fed7aa';
        ctx24h.textAlign = 'center';
        ctx24h.fillText(ssLabel, pillX + pillW / 2, pillY + 13);

        // Bottom Label
        ctx24h.font = 'bold 9.5px var(--font-mono, monospace)';
        ctx24h.fillStyle = '#fdba74';
        ctx24h.textAlign = 'center';
        ctx24h.fillText('SUNSET', xSunset, padTop + plotH - 4);
        ctx24h.restore();
      }
    }

    // =========================================================================
    // LAYER E.3: PEAK REFERENCE LINE & HUD PILL BADGE (Touching Blue Curve at Peak)
    // =========================================================================
    if (peakSolarV > 0 && maxV > 0) {
      const clampedPeak = Math.min(peakSolarV, maxV);
      const yPeak = padTop + plotH - (clampedPeak / maxV) * plotH;

      // 1. Draw Dotted Red Peak Datum Line across chart
      ctx24h.save();
      ctx24h.beginPath();
      ctx24h.setLineDash([4, 4]);
      ctx24h.moveTo(padLeft, yPeak);
      ctx24h.lineTo(w - padRight, yPeak);
      ctx24h.strokeStyle = isHoveringPeakBadge ? '#f87171' : '#ef4444';
      ctx24h.lineWidth = isHoveringPeakBadge ? 2.0 : 1.5;
      ctx24h.shadowColor = isHoveringPeakBadge ? 'rgba(239, 68, 68, 0.85)' : 'rgba(239, 68, 68, 0.55)';
      ctx24h.shadowBlur = isHoveringPeakBadge ? 8 : 5;
      ctx24h.stroke();
      ctx24h.setLineDash([]);
      ctx24h.restore();

      // 2. Format Badge Text per Timespan
      let timespanTag = 'PEAK';
      if (mode === 'week') timespanTag = '7D PEAK';
      else if (mode === 'month') timespanTag = '30D PEAK';
      else if (mode === 'quarter') timespanTag = '90D PEAK';
      else if (mode === 'halfyear') timespanTag = '180D PEAK';
      else if (mode === 'year') timespanTag = '365D PEAK';
      else timespanTag = '24H PEAK';

      const valStr = peakSolarV % 1 === 0 ? peakSolarV.toFixed(0) : peakSolarV.toFixed(1);
      const badgeText = `▲ ${timespanTag}: ${valStr}V`;

      // 3. Compute Pill Geometry
      ctx24h.save();
      ctx24h.font = 'bold 10px var(--font-mono, monospace)';
      const textMetrics = ctx24h.measureText(badgeText);
      const pillW = Math.round(textMetrics.width + 16);
      const pillH = 18;

      // 4. Horizontal Placement: Right-docked inside Volts axis
      const pillX = w - padRight - pillW - 8;

      // 5. Vertical Placement & Boundary Clamping
      let pillY = Math.round(yPeak - pillH / 2);

      // Clamp within plot vertical bounds
      if (pillY < padTop + 2) {
        pillY = padTop + 2;
      } else if (pillY + pillH > padTop + plotH - 2) {
        pillY = padTop + plotH - pillH - 2;
      }

      // Smart Evasion: If near top and overlapping sunset badge in Today mode
      if (mode === 'today' && xSunset !== null && yPeak < padTop + 24) {
        const sunsetPillApproxW = 75;
        const sunsetPillX = Math.max(padLeft + 2, Math.min(w - padRight - sunsetPillApproxW - 2, xSunset - sunsetPillApproxW / 2));
        if (Math.abs(pillX - sunsetPillX) < (pillW + sunsetPillApproxW) / 2) {
          pillY = Math.min(padTop + plotH - pillH - 2, Math.round(yPeak + 4));
        }
      }

      // Record Badge Geometry for Hover & Touch hit-testing
      cachedPeakBadge24h = {
        x: pillX,
        y: pillY,
        w: pillW,
        h: pillH,
        peakSolarV,
        peakSolarW,
        mode,
        badgeText,
        yPeak
      };

      // 6. Render Automotive HUD Pill Container
      ctx24h.beginPath();
      if (ctx24h.roundRect) {
        ctx24h.roundRect(pillX, pillY, pillW, pillH, 4);
      } else {
        ctx24h.rect(pillX, pillY, pillW, pillH);
      }
      ctx24h.fillStyle = isHoveringPeakBadge ? 'rgba(30, 41, 59, 0.98)' : 'rgba(15, 23, 42, 0.94)';
      ctx24h.strokeStyle = isHoveringPeakBadge ? '#f87171' : 'rgba(239, 68, 68, 0.85)';
      ctx24h.lineWidth = isHoveringPeakBadge ? 1.8 : 1.2;
      ctx24h.shadowColor = isHoveringPeakBadge ? 'rgba(239, 68, 68, 0.80)' : 'rgba(239, 68, 68, 0.40)';
      ctx24h.shadowBlur = isHoveringPeakBadge ? 8 : 4;
      ctx24h.fill();
      ctx24h.stroke();

      // 7. Render High-Contrast Typography
      ctx24h.shadowBlur = 0;
      ctx24h.textAlign = 'center';
      ctx24h.textBaseline = 'middle';
      ctx24h.fillStyle = isHoveringPeakBadge ? '#ffffff' : '#fee2e2';
      ctx24h.fillText(badgeText, pillX + pillW / 2, pillY + pillH / 2);

      ctx24h.restore();
    } else {
      cachedPeakBadge24h = null;
    }

    // 8. Layer F: Active Hover / Touch Indicator Crosshair
    if (activeHoverIdx24h >= 0 && activeHoverIdx24h < coords.length) {
      const hPt = coords[activeHoverIdx24h];
      ctx24h.beginPath();
      ctx24h.moveTo(hPt.x, padTop);
      ctx24h.lineTo(hPt.x, padTop + plotH);
      ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.4)';
      ctx24h.lineWidth = 1.5;
      ctx24h.setLineDash([2, 3]);
      ctx24h.stroke();
      ctx24h.setLineDash([]);

      // Solar Volts dot (blue)
      ctx24h.beginPath();
      ctx24h.arc(hPt.x, hPt.yVolt, 4.5, 0, 2 * Math.PI);
      ctx24h.fillStyle = '#38bdf8';
      ctx24h.fill();
      ctx24h.strokeStyle = '#fff';
      ctx24h.lineWidth = 1.5;
      ctx24h.stroke();

      // Solar Power dot (amber)
      ctx24h.beginPath();
      ctx24h.arc(hPt.x, hPt.ySolar, 4, 0, 2 * Math.PI);
      ctx24h.fillStyle = '#f59e0b';
      ctx24h.fill();
      ctx24h.strokeStyle = '#fff';
      ctx24h.lineWidth = 1.5;
      ctx24h.stroke();

      // Battery Power dot (emerald)
      ctx24h.beginPath();
      ctx24h.arc(hPt.x, hPt.yBatt, 3.5, 0, 2 * Math.PI);
      ctx24h.fillStyle = '#10b981';
      ctx24h.fill();
      ctx24h.strokeStyle = '#fff';
      ctx24h.lineWidth = 1.5;
      ctx24h.stroke();
    }

    // 9. X-Axis Time Labels
    ctx24h.font = isNarrow ? '600 11.5px var(--font-family)' : '10.5px var(--font-family)';
    ctx24h.fillStyle = '#cbd5e1';
    ctx24h.textAlign = 'center';

    const numLabels = w < 420 ? 4 : (w < 700 ? 5 : 6);
    const hourStep = Math.max(1, Math.floor(points.length / numLabels));
    for (let idx = 0; idx < points.length; idx += hourStep) {
      const pt = coords[idx];
      let timeStr = '';
      if (pt.p.timestamp) {
        const d = new Date(pt.p.timestamp);
        if (!isNaN(d.getTime())) {
          if (mode === 'today') {
            timeStr = d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', hour12: false });
          } else if (mode === 'week') {
            timeStr = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', weekday: 'short' });
          } else if (mode === 'year') {
            timeStr = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', month: 'short' });
          } else {
            timeStr = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', month: 'short', day: 'numeric' });
          }
        }
      }
      if (!timeStr) timeStr = pt.p.time_label || '';
      ctx24h.fillText(timeStr, pt.x, h - 8);
    }
  }

  // Resolve exact peak record details from backend historyData.peaks or client-side fallback
  function resolvePeakRecordDetails(mode, peakSolarV, peakSolarW) {
    let title = 'ALL-TIME SOLAR RECORD';
    if (mode === 'today') title = '24H SOLAR RECORD';
    else if (mode === 'week') title = '7-DAY SOLAR RECORD';
    else if (mode === 'month') title = '30-DAY SOLAR RECORD';
    else if (mode === 'quarter') title = '90-DAY SOLAR RECORD';
    else if (mode === 'halfyear') title = '180-DAY SOLAR RECORD';
    else if (mode === 'year') title = 'ALL-TIME SOLAR RECORD';

    let voltageStr = `${(peakSolarV || 0).toFixed(1)} V`;
    let voltageTimeStr = 'Recorded Today';
    let powerStr = `${peakSolarW || 0} W`;
    let powerTimeStr = 'Recorded Today';
    let status = 'MPPT Active Tracking';
    let batteryNote = '100% Reserve';

    // 1. Try to read from backend historyData.peaks
    if (historyData && historyData.peaks) {
      const pKey = mode === 'halfyear' ? 'halfyear' : mode;
      const pr = historyData.peaks[pKey] || historyData.peaks['year'] || historyData.peaks['today'];
      if (pr) {
        if (pr.voltage > 0) voltageStr = `${pr.voltage.toFixed(1)} V`;
        if (pr.voltage_time_str) voltageTimeStr = pr.voltage_time_str;
        if (pr.solar_power_w > 0) powerStr = `${pr.solar_power_w} W`;
        if (pr.solar_power_time_str) powerTimeStr = pr.solar_power_time_str;
        if (pr.charging_status) status = `${pr.charging_status} Active`;
        if (pr.battery_soc > 0) {
          batteryNote = `${pr.battery_soc}% SOC${pr.battery_voltage_v > 0 ? ' • ' + pr.battery_voltage_v.toFixed(1) + 'V' : ''}`;
        }
        return { title, voltageStr, voltageTimeStr, powerStr, powerTimeStr, status, batteryNote };
      }
    }

    // 2. Client-side fallback from points & days
    if (cachedPoints24h && cachedPoints24h.length > 0) {
      let vPt = null;
      let wPt = null;
      for (const pt of cachedPoints24h) {
        if (!vPt && pt.pv_voltage_v && Math.abs(pt.pv_voltage_v - peakSolarV) < 0.15) {
          vPt = pt;
        }
        if (!wPt && pt.solar_power_w && pt.solar_power_w >= (peakSolarW || 0) - 2) {
          wPt = pt;
        }
      }

      if (vPt && vPt.timestamp) {
        const d = new Date(vPt.timestamp);
        if (!isNaN(d.getTime())) {
          if (mode === 'today') {
            voltageTimeStr = `Today at ${d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: 'numeric', minute: '2-digit' })}`;
          } else {
            voltageTimeStr = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', weekday: 'short', month: 'short', day: 'numeric' }) + ' at ' + d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: 'numeric', minute: '2-digit' });
          }
        }
      }
      if (wPt && wPt.timestamp) {
        const d = new Date(wPt.timestamp);
        if (!isNaN(d.getTime())) {
          if (mode === 'today') {
            powerTimeStr = `Today at ${d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: 'numeric', minute: '2-digit' })}`;
          } else {
            powerTimeStr = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', weekday: 'short', month: 'short', day: 'numeric' }) + ' at ' + d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: 'numeric', minute: '2-digit' });
          }
        }
      }
    }

    return { title, voltageStr, voltageTimeStr, powerStr, powerTimeStr, status, batteryNote };
  }

  // Display rich HUD popover when hovering directly over the peak badge
  function showPeakBadgeTooltip(clientX, clientY, badge) {
    if (!tooltip24h || !canvas24h) return;
    const rect = canvas24h.getBoundingClientRect();
    const mode = badge.mode || currentTimespan;

    const details = resolvePeakRecordDetails(mode, badge.peakSolarV, badge.peakSolarW);

    tooltip24h.classList.add('peak-tooltip-active');
    tooltip24h.innerHTML = `
      <div class="peak-tooltip-header">
        <span class="peak-trophy">🏆</span>
        <span class="peak-header-title">${details.title}</span>
      </div>
      <div class="peak-tooltip-body">
        <div class="peak-metric-row">
          <span class="metric-label">☀️ Max Solar Volts:</span>
          <span class="metric-val volt-val">${details.voltageStr}</span>
        </div>
        <div class="peak-time-row">
          <span class="time-label">🕒 Record Set:</span>
          <span class="time-val">${details.voltageTimeStr}</span>
        </div>
        <div class="peak-metric-row" style="margin-top: 5px; padding-top: 5px; border-top: 1px dashed rgba(255,255,255,0.15);">
          <span class="metric-label">⚡ Peak Generation:</span>
          <span class="metric-val watt-val">${details.powerStr}</span>
        </div>
        <div class="peak-time-row">
          <span class="time-label">🕒 Record Set:</span>
          <span class="time-val">${details.powerTimeStr}</span>
        </div>
        <div class="peak-context-row">
          <span class="context-pill">${details.status}</span>
          <span class="context-pill">${details.batteryNote}</span>
        </div>
      </div>
    `;

    tooltip24h.style.display = 'block';

    const tipX = clientX - rect.left;
    const tipY = clientY - rect.top;

    let leftPos = tipX - 250;
    if (leftPos < 8) {
      leftPos = Math.min(rect.width - 250, tipX + 15);
    }
    let topPos = Math.max(8, tipY - 40);
    if (topPos + 180 > rect.height) {
      topPos = Math.max(8, rect.height - 185);
    }

    tooltip24h.style.left = `${leftPos}px`;
    tooltip24h.style.top = `${topPos}px`;
  }

  // Hover and Touch interaction handlers for 24h / timespan chart
  function handle24hHover(clientX, clientY) {
    if (!canvas24h || !cachedPoints24h || !cachedMetrics24h || !tooltip24h) return;
    const rect = canvas24h.getBoundingClientRect();
    const xInCanvas = (clientX - rect.left) * (cachedMetrics24h.w / rect.width);
    const yInCanvas = (clientY - rect.top) * (cachedMetrics24h.h / rect.height);
    const { padLeft, plotW, mode } = cachedMetrics24h;

    // 1. Check hit test against the Peak HUD badge
    let overBadge = false;
    if (cachedPeakBadge24h) {
      const padHitX = 14;
      const padHitY = 10;
      if (
        xInCanvas >= cachedPeakBadge24h.x - padHitX &&
        xInCanvas <= cachedPeakBadge24h.x + cachedPeakBadge24h.w + padHitX &&
        yInCanvas >= cachedPeakBadge24h.y - padHitY &&
        yInCanvas <= cachedPeakBadge24h.y + cachedPeakBadge24h.h + padHitY
      ) {
        overBadge = true;
      }
    }

    if (overBadge) {
      canvas24h.style.cursor = 'pointer';
      activeHoverIdx24h = -1; // disable standard crosshair
      if (!isHoveringPeakBadge) {
        isHoveringPeakBadge = true;
        draw24hChart(cachedPoints24h, mode);
      }
      showPeakBadgeTooltip(clientX, clientY, cachedPeakBadge24h);
      return;
    }

    // If previously hovering over badge but now moved off
    if (isHoveringPeakBadge) {
      isHoveringPeakBadge = false;
      canvas24h.style.cursor = 'crosshair';
      tooltip24h.classList.remove('peak-tooltip-active');
      draw24hChart(cachedPoints24h, mode);
    }

    const xRel = xInCanvas - padLeft;
    if (xRel < 0 || xRel > plotW) {
      tooltip24h.style.display = 'none';
      tooltip24h.classList.remove('peak-tooltip-active');
      if (activeHoverIdx24h !== -1) {
        activeHoverIdx24h = -1;
        draw24hChart(cachedPoints24h, mode);
      }
      return;
    }

    canvas24h.style.cursor = 'crosshair';
    tooltip24h.classList.remove('peak-tooltip-active');

    const ratio = Math.max(0, Math.min(1, xRel / plotW));
    const idx = Math.min(cachedPoints24h.length - 1, Math.round(ratio * (cachedPoints24h.length - 1)));
    activeHoverIdx24h = idx;
    draw24hChart(cachedPoints24h, mode);

    const p = cachedPoints24h[idx];
    const pvV = (p.pv_voltage_v || 0).toFixed(1);
    const solW = p.solar_power_w || 0;
    const battW = p.battery_power_w || 0;
    const soc = p.battery_soc || 0;
    const battV = (p.battery_voltage_v || 0).toFixed(2);
    
    let timeStr = '';
    if (p.timestamp) {
      const d = new Date(p.timestamp);
      if (!isNaN(d.getTime())) {
        if (mode === 'today') {
          timeStr = d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', hour12: false });
        } else if (mode === 'week') {
          const day = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', weekday: 'short', month: 'short', day: 'numeric' });
          const tm = d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', hour12: false });
          timeStr = `${day} ${tm}`;
        } else if (mode === 'year') {
          timeStr = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', month: 'short', day: 'numeric', year: 'numeric' });
        } else {
          const day = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', month: 'short', day: 'numeric' });
          const tm = d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', hour12: false });
          timeStr = `${day} ${tm}`;
        }
      }
    }
    if (!timeStr) timeStr = p.time_label || '';

    let badge = '';
    if (mode === 'today' && p.timestamp) {
      const dPt = new Date(p.timestamp);
      const st = getDorsetSunTimes(dPt);
      if (st && st.sunrise && st.sunset) {
        const srT = new Date(st.sunrise).getTime();
        const ssT = new Date(st.sunset).getTime();
        const pT = dPt.getTime();
        if (Math.abs(pT - srT) <= 15 * 60000) {
          badge = `<div style="margin-top: 4px; padding: 2px 6px; background: rgba(251, 191, 36, 0.25); border: 1px solid rgba(251, 191, 36, 0.7); border-radius: 4px; font-size: 10px; color: #fef08a;">🌅 Sunrise in Dorset, ON (${st.sunrise_time})</div>`;
        } else if (Math.abs(pT - ssT) <= 15 * 60000) {
          badge = `<div style="margin-top: 4px; padding: 2px 6px; background: rgba(249, 115, 22, 0.25); border: 1px solid rgba(249, 115, 22, 0.7); border-radius: 4px; font-size: 10px; color: #fed7aa;">🌇 Sunset in Dorset, ON (${st.sunset_time})</div>`;
        }
      }
    }
    if (!badge) {
      if (p.bms_charge_cutoff) {
        badge = `<div style="margin-top: 4px; padding: 2px 6px; background: rgba(56, 189, 248, 0.22); border: 1px solid rgba(56, 189, 248, 0.7); border-radius: 4px; font-size: 10px; color: #bae6fd;">❄️ BMS Charge Cutoff — SOC held (~${soc}% est.), live terminal ${battV}V</div>`;
      } else if (p.pv_voltage_v >= 20.0 && solW === 0 && soc >= 98) {
        badge = '<div style="margin-top: 4px; padding: 2px 6px; background: rgba(245, 158, 11, 0.2); border: 1px solid rgba(245, 158, 11, 0.6); border-radius: 4px; font-size: 10px; color: #fef08a;">☀️ Sun Active • Solar Curtailed (Battery Full)</div>';
      } else if (p.pv_voltage_v >= 20.0 && solW > 0) {
        badge = '<div style="margin-top: 4px; padding: 2px 6px; background: rgba(16, 185, 129, 0.2); border: 1px solid rgba(16, 185, 129, 0.6); border-radius: 4px; font-size: 10px; color: #6ee7b7;">⚡ Active Solar Charging</div>';
      } else if (p.pv_voltage_v < 8.0) {
        badge = '<div style="margin-top: 4px; padding: 2px 6px; background: rgba(100, 116, 139, 0.2); border: 1px solid rgba(100, 116, 139, 0.4); border-radius: 4px; font-size: 10px; color: #94a3b8;">🌙 Night / No Sun</div>';
      }
    }

    let weatherExtra = '';
    if (p.sun_potential_w !== undefined && p.sun_potential_w > 0) {
      const srad = p.solar_irradiance_wm2 || 0;
      weatherExtra += `<div style="color: #fbbf24; font-weight: 600; font-size: 11px;">☼ Available Sun: <strong>${p.sun_potential_w} W</strong> <span style="font-size:10px; color:#cbd5e1;">(${srad} W/m²)</span></div>`;
      if (solW > 0 && p.sun_potential_w > 0) {
        const captureRatio = Math.min(100, Math.round((solW / p.sun_potential_w) * 100));
        weatherExtra += `<div style="color: #34d399; font-size: 10px;">⚡ Capture Ratio: <strong>${captureRatio}% of Available Sun</strong></div>`;
      } else if (solW === 0 && soc >= 98 && !p.bms_charge_cutoff) {
        weatherExtra += `<div style="color: #fbbf24; font-size: 10px;">☀️ Curtailed: <strong>${p.sun_potential_w}W Available (Bank Full)</strong></div>`;
      }
    }

    tooltip24h.innerHTML = `
      <div style="font-weight: 700; color: #f8fafc; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 2px;">🕒 ${timeStr}</div>
      <div style="color: #38bdf8; font-weight: 600;">☀️ Solar Panel: <strong>${pvV} V</strong></div>
      <div style="color: #f59e0b; font-weight: 600;">⚡ Solar Power: <strong>${solW} W</strong></div>
      ${weatherExtra}
      <div style="color: #10b981; font-weight: 600;">🔋 Battery Power: <strong>${battW} W</strong></div>
      <div style="color: #cbd5e1; font-size: 10px;">🟢 Battery SOC: <strong>~${soc}%</strong> (${battV}V)</div>
      ${badge}
    `;

    tooltip24h.style.display = 'block';
    const tipX = clientX - rect.left;
    const tipY = clientY - rect.top;
    const maxTipX = Math.max(8, rect.width - 200);
    if (tipX > rect.width * 0.55) {
      tooltip24h.style.left = `${Math.max(8, tipX - 190)}px`;
    } else {
      tooltip24h.style.left = `${Math.min(maxTipX, tipX + 15)}px`;
    }
    tooltip24h.style.top = `${Math.max(10, tipY - 50)}px`;
  }

  function handle24hLeave() {
    if (tooltip24h) {
      tooltip24h.style.display = 'none';
      tooltip24h.classList.remove('peak-tooltip-active');
    }
    if (isHoveringPeakBadge) {
      isHoveringPeakBadge = false;
      if (canvas24h) canvas24h.style.cursor = 'crosshair';
    }
    if (activeHoverIdx24h !== -1) {
      activeHoverIdx24h = -1;
    }
    if (cachedPoints24h) draw24hChart(cachedPoints24h, cachedMetrics24h ? cachedMetrics24h.mode : currentTimespan);
  }

  // =========================================================================
  // MULTI-TIMESPAN SOLAR HARVEST CHARTS (Week, Month, Quarter, Half Year, Year)
  // =========================================================================
  let currentTimespan = 'today';
  try {
    const urlParams = new URLSearchParams(window.location.search);
    const spanParam = urlParams.get('span');
    if (spanParam && ['today', 'week', 'month', 'quarter', 'halfyear', 'year'].includes(spanParam)) {
      currentTimespan = spanParam;
    } else {
      const savedSpan = localStorage.getItem('renology_timespan');
      if (savedSpan && ['today', 'week', 'month', 'quarter', 'halfyear', 'year'].includes(savedSpan)) {
        currentTimespan = savedSpan;
      }
    }
  } catch (_) {}

  let cachedMultiDays = null;
  let cachedMultiMetrics = null;
  let activeHoverIdxMulti = -1;

  let cachedYearMonths = null;
  let cachedYearMetrics = null;
  let activeHoverIdxYear = -1;

  function drawMultiDayChart(days, mode) {
    if (!ctx24h || !days || days.length === 0) return;
    cachedMultiDays = days;
    const dims = setupHiDPI(canvas24h, ctx24h);
    if (!dims) return;
    const w = dims.width;
    const h = dims.height;

    const padLeft = 48;
    const padRight = 42;
    const padTop = 20;
    const padBottom = 28;
    const plotW = w - padLeft - padRight;
    const plotH = h - padTop - padBottom;

    ctx24h.clearRect(0, 0, w, h);

    let maxWh = 100;
    let maxPeakW = 50;
    let totalWh = 0;

    days.forEach(d => {
      const wh = d.energy_wh ?? d.total_energy_wh ?? 0;
      const pw = d.peak_solar_w || 0;
      totalWh += wh;
      if (wh > maxWh) maxWh = wh;
      if (pw > maxPeakW) maxPeakW = pw;
    });

    maxWh = Math.ceil(maxWh / 100) * 100;
    maxPeakW = Math.ceil(maxPeakW / 50) * 50;
    cachedMultiMetrics = { padLeft, padRight, padTop, padBottom, plotW, plotH, maxWh, maxPeakW, w, h, days };

    const recordedDays = days.filter(d => (d.energy_wh ?? d.total_energy_wh ?? 0) > 0 || (d.peak_solar_w || 0) > 0);
    const totalKWh = (totalWh / 1000.0).toFixed(2);
    const avgWh = recordedDays.length > 0 ? Math.round(totalWh / recordedDays.length) : 0;

    if (elPeak24h) {
      const recNote = recordedDays.length < days.length ? ` (${recordedDays.length} of ${days.length}d recorded)` : '';
      if (mode === 'week') {
        elPeak24h.textContent = `7-Day Total: ${totalWh.toLocaleString()} Wh${recNote} • Peak: ${maxPeakW} W`;
      } else if (mode === 'month') {
        elPeak24h.textContent = `30-Day: ${totalKWh} kWh (${totalWh.toLocaleString()} Wh)${recNote} • Peak: ${maxPeakW} W`;
      } else if (mode === 'quarter') {
        elPeak24h.textContent = `Quarter: ${totalKWh} kWh${recNote} • Daily Avg: ${avgWh} Wh • Peak: ${maxPeakW} W`;
      } else if (mode === 'halfyear') {
        elPeak24h.textContent = `6-Month: ${totalKWh} kWh${recNote} • Daily Avg: ${avgWh} Wh • Peak: ${maxPeakW} W`;
      } else {
        elPeak24h.textContent = `Total: ${totalKWh} kWh${recNote} • Peak: ${maxPeakW} W`;
      }
    }

    // 1. Grid Lines & Dual Y-Axes
    const ySteps = 4;
    for (let i = 0; i <= ySteps; i++) {
      const yWh = Math.round((maxWh / ySteps) * i);
      const yWatts = Math.round((maxPeakW / ySteps) * i);
      const yPos = padTop + plotH - (i / ySteps) * plotH;

      ctx24h.beginPath();
      ctx24h.moveTo(padLeft, yPos);
      ctx24h.lineTo(w - padRight, yPos);
      ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.05)';
      ctx24h.lineWidth = 1;
      ctx24h.stroke();

      // Left Y-Axis: Wh (Cyan)
      ctx24h.font = '10px var(--font-mono)';
      ctx24h.fillStyle = i === ySteps ? '#06b6d4' : '#64748b';
      ctx24h.textAlign = 'right';
      ctx24h.fillText(yWh >= 1000 ? `${(yWh / 1000).toFixed(1)}k` : `${yWh}`, padLeft - 6, yPos + 3);

      // Right Y-Axis: Peak Watts (Amber)
      ctx24h.fillStyle = i === ySteps ? '#fbbf24' : '#d97706';
      ctx24h.textAlign = 'left';
      ctx24h.fillText(`${yWatts}W`, w - padRight + 6, yPos + 3);
    }

    // Headers
    ctx24h.font = 'bold 9px var(--font-mono)';
    ctx24h.fillStyle = '#06b6d4';
    ctx24h.textAlign = 'right';
    ctx24h.fillText('YIELD (Wh)', padLeft - 6, padTop - 6);

    ctx24h.fillStyle = '#f59e0b';
    ctx24h.textAlign = 'left';
    ctx24h.fillText('PEAK WATTS', w - padRight + 6, padTop - 6);

    // 2. Line Graph Coordinates
    const barCount = days.length;
    const slotW = plotW / (barCount > 1 ? (barCount - 1) : 1);

    const coords = [];
    days.forEach((d, idx) => {
      const wh = d.energy_wh ?? d.total_energy_wh ?? 0;
      const pw = d.peak_solar_w || 0;
      const cx = barCount > 1 ? (padLeft + idx * slotW) : (padLeft + plotW / 2);
      const cyWh = padTop + plotH - (wh / maxWh) * plotH;
      const cyPeak = padTop + plotH - (pw / maxPeakW) * plotH;
      coords.push({ cx, cyWh, cyPeak, d, wh, pw, idx });
    });

    // 3. Daily Energy Yield (Wh) Area & Line
    const areaGrad = ctx24h.createLinearGradient(0, padTop, 0, padTop + plotH);
    areaGrad.addColorStop(0, 'rgba(6, 182, 212, 0.28)');
    areaGrad.addColorStop(1, 'rgba(6, 182, 212, 0.01)');

    ctx24h.beginPath();
    ctx24h.moveTo(coords[0].cx, padTop + plotH);
    coords.forEach(pt => ctx24h.lineTo(pt.cx, pt.cyWh));
    ctx24h.lineTo(coords[coords.length - 1].cx, padTop + plotH);
    ctx24h.closePath();
    ctx24h.fillStyle = areaGrad;
    ctx24h.fill();

    // Yield Line Stroke (Cyan)
    ctx24h.beginPath();
    coords.forEach((pt, i) => {
      if (i === 0) ctx24h.moveTo(pt.cx, pt.cyWh);
      else ctx24h.lineTo(pt.cx, pt.cyWh);
    });
    ctx24h.strokeStyle = '#06b6d4';
    ctx24h.lineWidth = 2.4;
    ctx24h.stroke();

    // 4. Peak Solar Watts (W) Line (Amber)
    ctx24h.beginPath();
    ctx24h.setLineDash([3, 3]);
    let startedPeak = false;
    coords.forEach((pt) => {
      if (pt.pw > 0) {
        if (!startedPeak) {
          ctx24h.moveTo(pt.cx, pt.cyPeak);
          startedPeak = true;
        } else {
          ctx24h.lineTo(pt.cx, pt.cyPeak);
        }
      }
    });
    if (startedPeak) {
      ctx24h.strokeStyle = 'rgba(245, 158, 11, 0.75)';
      ctx24h.lineWidth = 1.8;
      ctx24h.stroke();
    }
    ctx24h.setLineDash([]);

    // Dotted Red Horizontal Reference Line & HUD Pill Badge for Period Peak (Touching Cyan/Blue Yield Curve at Peak)
    const periodPeakWh = days.reduce((max, d) => Math.max(max, d.energy_wh ?? d.total_energy_wh ?? 0), 0);
    if (periodPeakWh > 0 && maxWh > 0) {
      const clampedPeriodPeak = Math.min(periodPeakWh, maxWh);
      const yPeak = padTop + plotH - (clampedPeriodPeak / maxWh) * plotH;

      ctx24h.save();
      ctx24h.beginPath();
      ctx24h.setLineDash([4, 4]);
      ctx24h.moveTo(padLeft, yPeak);
      ctx24h.lineTo(w - padRight, yPeak);
      ctx24h.strokeStyle = '#ef4444';
      ctx24h.lineWidth = 1.5;
      ctx24h.shadowColor = 'rgba(239, 68, 68, 0.55)';
      ctx24h.shadowBlur = 5;
      ctx24h.stroke();
      ctx24h.setLineDash([]);

      let spanTag = 'PEAK';
      if (mode === 'week') spanTag = '7D PEAK';
      else if (mode === 'month') spanTag = '30D PEAK';
      else if (mode === 'quarter') spanTag = '90D PEAK';
      else if (mode === 'halfyear') spanTag = '180D PEAK';
      else if (mode === 'year') spanTag = '365D PEAK';

      const peakTag = `▲ ${spanTag}: ${Math.round(periodPeakWh)}Wh`;
      ctx24h.font = 'bold 10px var(--font-mono, monospace)';
      const textMetrics = ctx24h.measureText(peakTag);
      const pillW = Math.round(textMetrics.width + 16);
      const pillH = 18;
      const pillX = w - padRight - pillW - 8;
      let pillY = Math.round(yPeak - pillH / 2);
      if (pillY < padTop + 2) pillY = padTop + 2;
      else if (pillY + pillH > padTop + plotH - 2) pillY = padTop + plotH - pillH - 2;

      ctx24h.beginPath();
      if (ctx24h.roundRect) ctx24h.roundRect(pillX, pillY, pillW, pillH, 4);
      else ctx24h.rect(pillX, pillY, pillW, pillH);
      ctx24h.fillStyle = 'rgba(15, 23, 42, 0.94)';
      ctx24h.strokeStyle = 'rgba(239, 68, 68, 0.85)';
      ctx24h.lineWidth = 1.2;
      ctx24h.shadowColor = 'rgba(239, 68, 68, 0.40)';
      ctx24h.shadowBlur = 4;
      ctx24h.fill();
      ctx24h.stroke();

      ctx24h.shadowBlur = 0;
      ctx24h.textAlign = 'center';
      ctx24h.textBaseline = 'middle';
      ctx24h.fillStyle = '#fee2e2';
      ctx24h.fillText(peakTag, pillX + pillW / 2, pillY + pillH / 2);
      ctx24h.restore();
    }

    // 5. Data Points / Markers
    coords.forEach(pt => {
      const isToday = pt.d.day_label === 'Today';
      const isHovered = (activeHoverIdxMulti === pt.idx);
      const isRecorded = (pt.wh > 0 || pt.pw > 0);

      // Node on Yield Line
      if (isRecorded || isToday || barCount <= 7) {
        ctx24h.beginPath();
        ctx24h.arc(pt.cx, pt.cyWh, isHovered ? 6 : (isToday ? 4.5 : 3.5), 0, 2 * Math.PI);
        ctx24h.fillStyle = isHovered ? '#ffffff' : (isToday ? '#f59e0b' : (isRecorded ? '#06b6d4' : '#64748b'));
        ctx24h.fill();
        ctx24h.strokeStyle = '#0f172a';
        ctx24h.lineWidth = 1.5;
        ctx24h.stroke();
      }

      // Node on Peak Watts Line
      if (pt.pw > 0 && (barCount <= 30 || isHovered)) {
        ctx24h.beginPath();
        ctx24h.arc(pt.cx, pt.cyPeak, isHovered ? 5 : 3, 0, 2 * Math.PI);
        ctx24h.fillStyle = '#fbbf24';
        ctx24h.fill();
      }
    });

    // 6. Active Hover Crosshair
    if (activeHoverIdxMulti >= 0 && activeHoverIdxMulti < coords.length) {
      const hPt = coords[activeHoverIdxMulti];
      ctx24h.beginPath();
      ctx24h.moveTo(hPt.cx, padTop);
      ctx24h.lineTo(hPt.cx, padTop + plotH);
      ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.5)';
      ctx24h.lineWidth = 1.2;
      ctx24h.setLineDash([2, 3]);
      ctx24h.stroke();
      ctx24h.setLineDash([]);

      // Highlight Yield node
      ctx24h.beginPath();
      ctx24h.arc(hPt.cx, hPt.cyWh, 6, 0, 2 * Math.PI);
      ctx24h.fillStyle = '#06b6d4';
      ctx24h.fill();
      ctx24h.strokeStyle = '#ffffff';
      ctx24h.lineWidth = 2;
      ctx24h.stroke();

      // Highlight Peak node if > 0
      if (hPt.pw > 0) {
        ctx24h.beginPath();
        ctx24h.arc(hPt.cx, hPt.cyPeak, 5, 0, 2 * Math.PI);
        ctx24h.fillStyle = '#fbbf24';
        ctx24h.fill();
        ctx24h.strokeStyle = '#ffffff';
        ctx24h.lineWidth = 1.5;
        ctx24h.stroke();
      }
    }

    // 7. X-Axis Labels
    ctx24h.font = '10px var(--font-family)';
    ctx24h.fillStyle = '#94a3b8';
    ctx24h.textAlign = 'center';

    let labelStep = 1;
    if (barCount > 60) labelStep = Math.ceil(barCount / (w < 450 ? 4 : 6));
    else if (barCount > 20) labelStep = Math.ceil(barCount / (w < 450 ? 4 : 7));
    else if (barCount > 10) labelStep = (w < 450 ? 3 : 2);
    else if (barCount > 6 && w < 420) labelStep = 2;

    for (let idx = 0; idx < barCount; idx += labelStep) {
      const pt = coords[idx];
      let lbl = pt.d.day_label || pt.d.date;
      if (barCount > 14 && pt.d.date && pt.d.date.length >= 10) {
        lbl = pt.d.date.substring(5);
      }
      ctx24h.fillText(lbl, pt.cx, h - 8);
    }
  }

  function drawYearlyChart(months) {
    if (!ctx24h || !months || months.length === 0) return;
    cachedYearMonths = months;
    const dims = setupHiDPI(canvas24h, ctx24h);
    if (!dims) return;
    const w = dims.width;
    const h = dims.height;

    const padLeft = 52;
    const padRight = 45;
    const padTop = 20;
    const padBottom = 28;
    const plotW = w - padLeft - padRight;
    const plotH = h - padTop - padBottom;

    ctx24h.clearRect(0, 0, w, h);

    let maxKWh = 1.0;
    let maxAvgWh = 100;
    let totalAnnualWh = 0;
    let peakMonth = months[0];

    months.forEach(m => {
      const wh = m.total_energy_wh || 0;
      const kwh = m.total_energy_kwh || (wh / 1000.0);
      const avg = m.daily_avg_wh || (m.days_counted ? Math.round(wh / m.days_counted) : Math.round(wh / 30));
      totalAnnualWh += wh;
      if (kwh > maxKWh) maxKWh = kwh;
      if (avg > maxAvgWh) maxAvgWh = avg;
      if (wh > (peakMonth.total_energy_wh || 0)) peakMonth = m;
    });

    maxKWh = Math.ceil(maxKWh * 1.15 * 10) / 10;
    maxAvgWh = Math.ceil(maxAvgWh / 100) * 100;
    cachedYearMetrics = { padLeft, padRight, padTop, padBottom, plotW, plotH, maxKWh, maxAvgWh, w, h, months };

    const totalAnnualKWh = (totalAnnualWh / 1000.0).toFixed(1);
    if (elPeak24h) {
      elPeak24h.textContent = `Annual: ${totalAnnualKWh} kWh • Peak Month: ${peakMonth.month_label || peakMonth.month_key} (${(peakMonth.total_energy_wh/1000).toFixed(1)} kWh)`;
    }

    // 1. Grid Lines & Dual Y-Axes
    const ySteps = 4;
    for (let i = 0; i <= ySteps; i++) {
      const yKWh = ((maxKWh / ySteps) * i).toFixed(1);
      const yAvg = Math.round((maxAvgWh / ySteps) * i);
      const yPos = padTop + plotH - (i / ySteps) * plotH;

      ctx24h.beginPath();
      ctx24h.moveTo(padLeft, yPos);
      ctx24h.lineTo(w - padRight, yPos);
      ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.06)';
      ctx24h.lineWidth = 1;
      ctx24h.stroke();

      // Left Y-Axis: kWh
      ctx24h.font = '10px var(--font-mono)';
      ctx24h.fillStyle = i === ySteps ? '#fbbf24' : '#64748b';
      ctx24h.textAlign = 'right';
      ctx24h.fillText(`${yKWh}k`, padLeft - 6, yPos + 3);

      // Right Y-Axis: Daily Avg Wh
      ctx24h.fillStyle = i === ySteps ? '#10b981' : '#059669';
      ctx24h.textAlign = 'left';
      ctx24h.fillText(`${yAvg}Wh/d`, w - padRight + 6, yPos + 3);
    }

    // Headers
    ctx24h.font = 'bold 9px var(--font-mono)';
    ctx24h.fillStyle = '#f59e0b';
    ctx24h.textAlign = 'right';
    ctx24h.fillText('MONTHLY (kWh)', padLeft - 6, padTop - 6);

    ctx24h.fillStyle = '#10b981';
    ctx24h.textAlign = 'left';
    ctx24h.fillText('DAILY AVG', w - padRight + 6, padTop - 6);

    // 2. Line Graph Coordinates
    const barCount = months.length;
    const slotW = plotW / (barCount > 1 ? (barCount - 1) : 1);

    const coords = [];
    months.forEach((m, idx) => {
      const wh = m.total_energy_wh || 0;
      const kwh = m.total_energy_kwh || (wh / 1000.0);
      const avg = m.daily_avg_wh || (m.days_counted ? Math.round(wh / m.days_counted) : 0);
      const cx = padLeft + idx * slotW;
      const cyKWh = padTop + plotH - (kwh / maxKWh) * plotH;
      const cyAvg = padTop + plotH - (avg / maxAvgWh) * plotH;
      coords.push({ cx, cyKWh, cyAvg, m, kwh, avg, wh, idx });
    });

    // 3. Monthly Production (kWh) Area & Line
    const areaGrad = ctx24h.createLinearGradient(0, padTop, 0, padTop + plotH);
    areaGrad.addColorStop(0, 'rgba(245, 158, 11, 0.25)');
    areaGrad.addColorStop(1, 'rgba(245, 158, 11, 0.01)');

    ctx24h.beginPath();
    ctx24h.moveTo(coords[0].cx, padTop + plotH);
    coords.forEach(pt => ctx24h.lineTo(pt.cx, pt.cyKWh));
    ctx24h.lineTo(coords[coords.length - 1].cx, padTop + plotH);
    ctx24h.closePath();
    ctx24h.fillStyle = areaGrad;
    ctx24h.fill();

    // Line stroke (Amber)
    ctx24h.beginPath();
    coords.forEach((pt, i) => {
      if (i === 0) ctx24h.moveTo(pt.cx, pt.cyKWh);
      else ctx24h.lineTo(pt.cx, pt.cyKWh);
    });
    ctx24h.strokeStyle = '#f59e0b';
    ctx24h.lineWidth = 2.4;
    ctx24h.stroke();

    // 4. Daily Average Harvest Line (Emerald dashed)
    ctx24h.beginPath();
    ctx24h.setLineDash([3, 3]);
    let startedYearAvg = false;
    coords.forEach((pt) => {
      const hasData = (pt.m.total_energy_wh > 0 || pt.m.days_counted > 0);
      if (hasData) {
        if (!startedYearAvg) {
          ctx24h.moveTo(pt.cx, pt.cyAvg);
          startedYearAvg = true;
        } else {
          ctx24h.lineTo(pt.cx, pt.cyAvg);
        }
      }
    });
    if (startedYearAvg) {
      ctx24h.strokeStyle = '#10b981';
      ctx24h.lineWidth = 2.0;
      ctx24h.stroke();
    }
    ctx24h.setLineDash([]);

    // 5. Data Point Nodes
    coords.forEach(pt => {
      const isHovered = (activeHoverIdxYear === pt.idx);
      const isRecorded = (pt.m.total_energy_wh > 0 || pt.m.days_counted > 0);

      // Monthly kWh Node
      ctx24h.beginPath();
      ctx24h.arc(pt.cx, pt.cyKWh, isHovered ? 6 : (isRecorded ? 4.5 : 3), 0, 2 * Math.PI);
      ctx24h.fillStyle = isHovered ? '#ffffff' : (isRecorded ? '#f59e0b' : '#64748b');
      ctx24h.fill();
      ctx24h.strokeStyle = '#0f172a';
      ctx24h.lineWidth = 1.5;
      ctx24h.stroke();

      // Daily Avg Node
      if (isRecorded) {
        ctx24h.beginPath();
        ctx24h.arc(pt.cx, pt.cyAvg, isHovered ? 5 : 3.5, 0, 2 * Math.PI);
        ctx24h.fillStyle = '#10b981';
        ctx24h.fill();
      }

      // X-Axis month label
      ctx24h.font = '10px var(--font-family)';
      ctx24h.fillStyle = isHovered ? '#f59e0b' : '#cbd5e1';
      ctx24h.textAlign = 'center';
      const rawLabel = pt.m.month_label ? pt.m.month_label.split(' ')[0] : (pt.m.month_key ? pt.m.month_key.substring(5) : '');
      const label = (w < 450 && rawLabel.length > 3) ? rawLabel.substring(0, 3) : rawLabel;
      ctx24h.fillText(label, pt.cx, h - 8);
    });

    // 6. Active Hover Crosshair
    if (activeHoverIdxYear >= 0 && activeHoverIdxYear < coords.length) {
      const hPt = coords[activeHoverIdxYear];
      ctx24h.beginPath();
      ctx24h.moveTo(hPt.cx, padTop);
      ctx24h.lineTo(hPt.cx, padTop + plotH);
      ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.5)';
      ctx24h.lineWidth = 1.2;
      ctx24h.setLineDash([2, 3]);
      ctx24h.stroke();
      ctx24h.setLineDash([]);

      ctx24h.beginPath();
      ctx24h.arc(hPt.cx, hPt.cyKWh, 6, 0, 2 * Math.PI);
      ctx24h.fillStyle = '#f59e0b';
      ctx24h.fill();
      ctx24h.strokeStyle = '#ffffff';
      ctx24h.lineWidth = 2;
      ctx24h.stroke();
    }
  }

  function handleMultiDayHover(clientX, clientY) {
    if (!canvas24h || !cachedMultiDays || !cachedMultiMetrics || !tooltip24h) return;
    const rect = canvas24h.getBoundingClientRect();
    const xInCanvas = (clientX - rect.left) * (cachedMultiMetrics.w / rect.width);
    const { padLeft, plotW, days } = cachedMultiMetrics;

    const xRel = xInCanvas - padLeft;
    if (xRel < 0 || xRel > plotW) {
      handleMultiDayLeave();
      return;
    }

    const ratio = Math.max(0, Math.min(1, xRel / plotW));
    const idx = Math.min(days.length - 1, Math.round(ratio * (days.length - 1)));
    activeHoverIdxMulti = idx;
    drawMultiDayChart(days, currentTimespan);

    const d = days[idx];
    const wh = d.energy_wh ?? d.total_energy_wh ?? 0;
    const kwh = (wh / 1000.0).toFixed(2);
    const peakW = d.peak_solar_w || 0;
    const soc = d.avg_battery_soc || 0;
    const maxV = d.max_pv_v ? d.max_pv_v.toFixed(1) : null;
    const isUnrecorded = (wh === 0 && peakW === 0 && soc === 0);

    if (isUnrecorded) {
      tooltip24h.innerHTML = `
        <div style="font-weight: 700; color: #f8fafc; font-size: 12px; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 3px;">
          📅 ${d.day_label || d.date} <span style="font-size: 10px; color: #94a3b8; font-weight: normal;">(${d.date || ''})</span>
        </div>
        <div style="color: #94a3b8; font-size: 11px; margin-top: 4px; line-height: 1.4;">
          ⚪ <em>No telemetry recorded</em><br><span style="font-size: 10px; color: #64748b;">(Prior to monitoring setup on Sep 27, 2026)</span>
        </div>
      `;
    } else {
      tooltip24h.innerHTML = `
        <div style="font-weight: 700; color: #f8fafc; font-size: 12px; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 3px;">
          📅 ${d.day_label || d.date} <span style="font-size: 10px; color: #94a3b8; font-weight: normal;">(${d.date || ''})</span>
        </div>
        <div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;">
          <span style="color: #38bdf8;">⚡ Daily Yield:</span>
          <span style="font-weight: 700; color: #38bdf8;">${wh.toLocaleString()} Wh (${kwh} kWh)</span>
        </div>
        <div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;">
          <span style="color: #fbbf24;">☀️ Peak Solar:</span>
          <span style="font-weight: 700; color: #fbbf24;">${peakW} W</span>
        </div>
        ${maxV ? `<div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;"><span style="color: #38bdf8;">🔋 Max Solar Volts:</span><span style="font-weight: 700; color: #38bdf8;">${maxV} V</span></div>` : ''}
        ${soc > 0 ? `<div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;"><span style="color: #34d399;">🔋 Avg Battery SOC:</span><span style="font-weight: 700; color: #34d399;">${soc}%</span></div>` : ''}
      `;
    }

    tooltip24h.style.display = 'block';
    const tipX = clientX - rect.left;
    const tipY = clientY - rect.top;
    const maxTipX = Math.max(8, rect.width - 200);
    if (tipX > rect.width * 0.55) {
      tooltip24h.style.left = `${Math.max(8, tipX - 195)}px`;
    } else {
      tooltip24h.style.left = `${Math.min(maxTipX, tipX + 15)}px`;
    }
    tooltip24h.style.top = `${Math.max(10, tipY - 50)}px`;
  }

  function handleMultiDayLeave() {
    if (tooltip24h) tooltip24h.style.display = 'none';
    if (activeHoverIdxMulti !== -1) {
      activeHoverIdxMulti = -1;
      if (cachedMultiDays) drawMultiDayChart(cachedMultiDays, currentTimespan);
    }
  }

  function handleYearlyHover(clientX, clientY) {
    if (!canvas24h || !cachedYearMonths || !cachedYearMetrics || !tooltip24h) return;
    const rect = canvas24h.getBoundingClientRect();
    const xInCanvas = (clientX - rect.left) * (cachedYearMetrics.w / rect.width);
    const { padLeft, plotW, months } = cachedYearMetrics;

    const xRel = xInCanvas - padLeft;
    if (xRel < 0 || xRel > plotW) {
      handleYearlyLeave();
      return;
    }

    const ratio = Math.max(0, Math.min(1, xRel / plotW));
    const idx = Math.min(months.length - 1, Math.round(ratio * (months.length - 1)));
    activeHoverIdxYear = idx;
    drawYearlyChart(months);

    const m = months[idx];
    const kwh = m.total_energy_kwh || ((m.total_energy_wh || 0) / 1000.0);
    const avg = m.daily_avg_wh || (m.days_counted ? Math.round(m.total_energy_wh / m.days_counted) : 0);
    const isUnrecordedMonth = (kwh === 0 && (m.total_energy_wh || 0) === 0 && (m.peak_watts || 0) === 0);

    if (isUnrecordedMonth) {
      tooltip24h.innerHTML = `
        <div style="font-weight: 700; color: #f8fafc; font-size: 12px; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 3px;">
          📅 ${m.month_label || m.month_key}
        </div>
        <div style="color: #94a3b8; font-size: 11px; margin-top: 4px; line-height: 1.4;">
          ⚪ <em>No telemetry recorded</em><br><span style="font-size: 10px; color: #64748b;">(Prior to monitoring setup on Sep 27, 2026)</span>
        </div>
      `;
    } else {
      tooltip24h.innerHTML = `
        <div style="font-weight: 700; color: #f8fafc; font-size: 12px; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 3px;">
          📅 ${m.month_label || m.month_key}
        </div>
        <div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;">
          <span style="color: #fbbf24;">⚡ Total Generation:</span>
          <span style="font-weight: 700; color: #fbbf24;">${kwh.toFixed(1)} kWh</span>
        </div>
        <div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;">
          <span style="color: #34d399;">☀️ Daily Average:</span>
          <span style="font-weight: 700; color: #34d399;">${avg} Wh/day</span>
        </div>
        <div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;">
          <span style="color: #38bdf8;">⚡ Peak Solar Power:</span>
          <span style="font-weight: 700; color: #38bdf8;">${m.peak_watts || 0} W</span>
        </div>
      `;
    }

    tooltip24h.style.display = 'block';
    const tipX = clientX - rect.left;
    const tipY = clientY - rect.top;
    const maxTipX = Math.max(8, rect.width - 200);
    if (tipX > rect.width * 0.55) {
      tooltip24h.style.left = `${Math.max(8, tipX - 195)}px`;
    } else {
      tooltip24h.style.left = `${Math.min(maxTipX, tipX + 15)}px`;
    }
    tooltip24h.style.top = `${Math.max(10, tipY - 50)}px`;
  }

  function handleYearlyLeave() {
    if (tooltip24h) tooltip24h.style.display = 'none';
    if (activeHoverIdxYear !== -1) {
      activeHoverIdxYear = -1;
      if (cachedYearMonths) drawYearlyChart(cachedYearMonths);
    }
  }

  // =========================================================================
  // CONTROLLER & BATTERY TEMPERATURE CHART (5m Today + Multi-Timespan)
  // =========================================================================
  let currentChartView = 'solar';
  try {
    const vp = new URLSearchParams(window.location.search).get('view');
    if (vp === 'temps' || vp === 'solar') {
      currentChartView = vp;
    } else {
      const savedView = localStorage.getItem('renology_chart_view');
      if (savedView === 'temps' || savedView === 'solar') {
        currentChartView = savedView;
      }
    }
  } catch (_) {}

  let cachedTempPoints = null;
  let cachedTempMetrics = null;
  let activeHoverIdxTemp = -1;

  function drawTempChart(points, mode) {
    if (!ctx24h || !points || points.length === 0) return;
    if (!mode) mode = currentTimespan || 'today';
    cachedTempPoints = points;
    const dims = setupHiDPI(canvas24h, ctx24h);
    if (!dims) return;
    const w = dims.width;
    const h = dims.height;

    const isNarrow = w < 460;
    const padLeft = isNarrow ? 44 : 44;
    const padRight = isNarrow ? 18 : 22;
    const padTop = 24;
    const padBottom = 28;
    const plotW = w - padLeft - padRight;
    const plotH = h - padTop - padBottom;

    ctx24h.clearRect(0, 0, w, h);

    let minT = Infinity;
    let maxT = -Infinity;
    let battMin = Infinity;
    let battMax = -Infinity;
    let lastBatt = null;
    let lastCtrl = null;
    let hasIndoor = false;
    let hasOutdoor = false;

    for (let i = 0; i < points.length; i++) {
      const p = points[i];
      if (p.battery_temp_c != null) {
        const v = Number(p.battery_temp_c);
        if (v < minT) minT = v;
        if (v > maxT) maxT = v;
        if (v < battMin) battMin = v;
        if (v > battMax) battMax = v;
        lastBatt = v;
      }
      if (p.controller_temp_c != null) {
        const v = Number(p.controller_temp_c);
        if (v < minT) minT = v;
        if (v > maxT) maxT = v;
        lastCtrl = v;
      }
      if (p.indoor_temp_c != null) {
        hasIndoor = true;
        const v = Number(p.indoor_temp_c);
        if (v < minT) minT = v;
        if (v > maxT) maxT = v;
      }
      if (p.outdoor_temp_c != null) {
        hasOutdoor = true;
        const v = Number(p.outdoor_temp_c);
        if (v < minT) minT = v;
        if (v > maxT) maxT = v;
      }
    }

    if (elLegTempIndoor) elLegTempIndoor.style.display = hasIndoor ? 'flex' : 'none';
    if (elLegTempOutdoor) elLegTempOutdoor.style.display = hasOutdoor ? 'flex' : 'none';

    if (!Number.isFinite(minT) || !Number.isFinite(maxT)) {
      ctx24h.fillStyle = '#94a3b8';
      ctx24h.font = '13px var(--font-family)';
      ctx24h.textAlign = 'center';
      ctx24h.fillText('No temperature samples recorded in this period yet.', w / 2, h / 2);
      if (elPeak24h) elPeak24h.textContent = 'No temp data';
      return;
    }

    // Keep 0°C freeze floor & +10°C BMS release band visible during cold weather
    if (minT > -1 && maxT <= 18) {
      minT = Math.min(minT, -1);
      maxT = Math.max(maxT, 11);
    } else {
      minT = Math.floor((minT - 2) / 2) * 2;
      maxT = Math.ceil((maxT + 2) / 2) * 2;
    }
    const spanT = Math.max(4, maxT - minT);
    const stepT = spanT <= 14 ? 2 : (spanT <= 30 ? 5 : 10);
    const yMin = Math.floor(minT / stepT) * stepT;
    const yMax = Math.ceil(maxT / stepT) * stepT;
    const ySpan = Math.max(stepT, yMax - yMin);

    const n = points.length;
    const xAt = idx => padLeft + (n > 1 ? (idx / (n - 1)) * plotW : plotW / 2);
    const yAt = tempC => padTop + plotH - ((tempC - yMin) / ySpan) * plotH;

    cachedTempMetrics = { padLeft, padRight, padTop, padBottom, plotW, plotH, yMin, yMax, ySpan, w, h, mode };

    // Header summary pill
    if (elPeak24h) {
      if (lastBatt !== null && lastCtrl !== null) {
        const delta = lastCtrl - lastBatt;
        const sign = delta >= 0 ? '+' : '';
        elPeak24h.textContent = `Batt ${lastBatt.toFixed(1)}°C · Ctrl ${lastCtrl.toFixed(1)}°C (Δ${sign}${delta.toFixed(1)}° · ${battMin.toFixed(0)}–${battMax.toFixed(0)}°C)`;
      } else if (battMin !== Infinity) {
        elPeak24h.textContent = `Batt ${battMin.toFixed(1)}°C – ${battMax.toFixed(1)}°C`;
      }
    }

    // 1. Shaded +5°C to +10°C BMS release hysteresis band
    const bandLo = Math.max(yMin, 5);
    const bandHi = Math.min(yMax, 10);
    if (bandHi > bandLo) {
      const yTop = yAt(bandHi);
      const yBot = yAt(bandLo);
      ctx24h.fillStyle = 'rgba(16, 185, 129, 0.09)';
      ctx24h.fillRect(padLeft, yTop, plotW, yBot - yTop);
    }

    // 2. Shaded BMS Charge Cutoff vertical intervals
    const slotW = n > 1 ? plotW / (n - 1) : plotW;
    ctx24h.fillStyle = 'rgba(56, 189, 248, 0.08)';
    for (let i = 0; i < n; i++) {
      if (points[i].bms_charge_cutoff) {
        const x0 = Math.max(padLeft, xAt(i) - slotW * 0.5);
        const x1 = Math.min(padLeft + plotW, xAt(i) + slotW * 0.5);
        ctx24h.fillRect(x0, padTop, x1 - x0, plotH);
      }
    }

    // 3. Horizontal Grid Lines & Left Y-Axis (°C)
    ctx24h.font = '10px var(--font-mono)';
    for (let tv = yMin; tv <= yMax + 0.001; tv += stepT) {
      const yPos = yAt(tv);
      ctx24h.beginPath();
      ctx24h.moveTo(padLeft, yPos);
      ctx24h.lineTo(padLeft + plotW, yPos);
      ctx24h.strokeStyle = 'rgba(255, 255, 255, 0.06)';
      ctx24h.lineWidth = 1;
      ctx24h.stroke();

      ctx24h.fillStyle = tv === 0 ? '#f87171' : '#94a3b8';
      ctx24h.textAlign = 'right';
      ctx24h.fillText(`${Math.round(tv)}°C`, padLeft - 6, yPos + 3);
    }

    // 4. 0°C LiFePO4 Freeze Cutoff Datum Line
    if (0 >= yMin && 0 <= yMax) {
      const yZero = yAt(0);
      ctx24h.save();
      ctx24h.beginPath();
      ctx24h.setLineDash([5, 4]);
      ctx24h.moveTo(padLeft, yZero);
      ctx24h.lineTo(padLeft + plotW, yZero);
      ctx24h.strokeStyle = 'rgba(239, 68, 68, 0.85)';
      ctx24h.lineWidth = 1.4;
      ctx24h.stroke();
      ctx24h.restore();
    }

    // 5. Subtle ΔT fill ribbon between Controller and Battery RTS curves
    let segStart = -1;
    const flushRibbon = (a, b) => {
      if (b - a < 1) return;
      ctx24h.beginPath();
      for (let k = a; k <= b; k++) {
        const x = xAt(k);
        const y = yAt(Number(points[k].controller_temp_c));
        if (k === a) ctx24h.moveTo(x, y);
        else ctx24h.lineTo(x, y);
      }
      for (let k = b; k >= a; k--) {
        ctx24h.lineTo(xAt(k), yAt(Number(points[k].battery_temp_c)));
      }
      ctx24h.closePath();
      ctx24h.fillStyle = 'rgba(148, 163, 184, 0.13)';
      ctx24h.fill();
    };
    for (let i = 0; i < n; i++) {
      const hasBoth = points[i].battery_temp_c != null && points[i].controller_temp_c != null;
      if (hasBoth) {
        if (segStart === -1) segStart = i;
      } else if (segStart !== -1) {
        flushRibbon(segStart, i - 1);
        segStart = -1;
      }
    }
    if (segStart !== -1) flushRibbon(segStart, n - 1);

    // Helper to stroke a discontinuous line series cleanly across data gaps
    const drawSeries = (key, color, width, dash) => {
      ctx24h.save();
      ctx24h.strokeStyle = color;
      ctx24h.lineWidth = width;
      ctx24h.lineJoin = 'round';
      ctx24h.lineCap = 'round';
      if (dash) ctx24h.setLineDash(dash);
      let drawing = false;
      ctx24h.beginPath();
      for (let i = 0; i < n; i++) {
        const raw = points[i][key];
        if (raw == null) {
          drawing = false;
          continue;
        }
        const x = xAt(i);
        const y = yAt(Number(raw));
        if (!drawing) {
          ctx24h.moveTo(x, y);
          drawing = true;
        } else {
          ctx24h.lineTo(x, y);
        }
      }
      ctx24h.stroke();
      ctx24h.restore();
    };

    // 6. Draw Temperature Series (back to front)
    if (hasOutdoor) drawSeries('outdoor_temp_c', 'rgba(148, 163, 184, 0.65)', 1.3, [2, 3]);
    if (hasIndoor) drawSeries('indoor_temp_c', 'rgba(167, 139, 250, 0.85)', 1.6, [5, 3]);
    drawSeries('controller_temp_c', '#f59e0b', 2.0, null);
    drawSeries('battery_temp_c', '#38bdf8', 2.4, null);

    // 7. X-Axis Time Labels
    const targetTicks = isNarrow ? 5 : 8;
    const stepX = Math.max(1, Math.floor((n - 1) / Math.max(1, targetTicks - 1)));
    ctx24h.font = '10px var(--font-mono)';
    ctx24h.fillStyle = '#94a3b8';
    ctx24h.textAlign = 'center';
    for (let i = 0; i < n; i += stepX) {
      const p = points[i];
      let lbl = p.time_label || '';
      if (p.timestamp) {
        const d = new Date(p.timestamp);
        if (!isNaN(d.getTime())) {
          if (mode === 'today') {
            lbl = d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', hour12: false });
          } else if (mode === 'week') {
            lbl = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', weekday: 'short', day: 'numeric' });
          } else {
            lbl = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', month: 'short', day: 'numeric' });
          }
        }
      }
      ctx24h.fillText(lbl, xAt(i), padTop + plotH + 16);
    }

    // 8. Active Hover / Touch Crosshair
    if (activeHoverIdxTemp >= 0 && activeHoverIdxTemp < n) {
      const hx = xAt(activeHoverIdxTemp);
      const hp = points[activeHoverIdxTemp];
      ctx24h.save();
      ctx24h.beginPath();
      ctx24h.moveTo(hx, padTop);
      ctx24h.lineTo(hx, padTop + plotH);
      ctx24h.strokeStyle = 'rgba(226, 232, 240, 0.45)';
      ctx24h.lineWidth = 1;
      ctx24h.setLineDash([3, 3]);
      ctx24h.stroke();
      ctx24h.restore();

      const drawDot = (val, fill) => {
        if (val == null) return;
        ctx24h.beginPath();
        ctx24h.arc(hx, yAt(Number(val)), 4.5, 0, Math.PI * 2);
        ctx24h.fillStyle = fill;
        ctx24h.fill();
        ctx24h.strokeStyle = '#0f172a';
        ctx24h.lineWidth = 1.5;
        ctx24h.stroke();
      };
      drawDot(hp.outdoor_temp_c, '#94a3b8');
      drawDot(hp.indoor_temp_c, '#a78bfa');
      drawDot(hp.controller_temp_c, '#f59e0b');
      drawDot(hp.battery_temp_c, '#38bdf8');
    }
  }

  function handleTempHover(clientX, clientY) {
    if (!canvas24h || !cachedTempPoints || !cachedTempMetrics || !tooltip24h) return;
    const rect = canvas24h.getBoundingClientRect();
    const xInCanvas = (clientX - rect.left) * (cachedTempMetrics.w / rect.width);
    const { padLeft, plotW, mode } = cachedTempMetrics;

    const xRel = xInCanvas - padLeft;
    if (xRel < 0 || xRel > plotW) {
      handleTempLeave();
      return;
    }

    canvas24h.style.cursor = 'crosshair';
    tooltip24h.classList.remove('peak-tooltip-active');

    const ratio = Math.max(0, Math.min(1, xRel / plotW));
    const idx = Math.min(cachedTempPoints.length - 1, Math.round(ratio * (cachedTempPoints.length - 1)));
    activeHoverIdxTemp = idx;
    drawTempChart(cachedTempPoints, mode);

    const p = cachedTempPoints[idx];
    let timeStr = p.time_label || '';
    if (p.timestamp) {
      const d = new Date(p.timestamp);
      if (!isNaN(d.getTime())) {
        if (mode === 'today') {
          timeStr = d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', hour12: false });
        } else {
          const day = d.toLocaleDateString('en-CA', { timeZone: 'America/Toronto', weekday: 'short', month: 'short', day: 'numeric' });
          const tm = d.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', hour12: false });
          timeStr = `${day} ${tm}`;
        }
      }
    }

    const fmtC = v => (v == null ? '—' : `${Number(v).toFixed(1)} °C`);
    const deltaHtml = (p.controller_temp_c != null && p.battery_temp_c != null)
      ? `<div style="color: #cbd5e1; font-size: 10px;">ΔT (Ctrl − Ext RTS): <strong>${(Number(p.controller_temp_c) - Number(p.battery_temp_c) >= 0 ? '+' : '')}${(Number(p.controller_temp_c) - Number(p.battery_temp_c)).toFixed(1)} °C</strong></div>`
      : '';
    const indoorHtml = p.indoor_temp_c != null
      ? `<div style="color: #a78bfa; font-weight: 600;">🏠 Cabin Indoor: <strong>${fmtC(p.indoor_temp_c)}</strong></div>`
      : '';
    const outdoorHtml = p.outdoor_temp_c != null
      ? `<div style="color: #94a3b8; font-weight: 600;">🌲 Outdoor: <strong>${fmtC(p.outdoor_temp_c)}</strong></div>`
      : '';
    const battVHtml = p.battery_voltage_v > 5
      ? `<div style="color: #cbd5e1; font-size: 10px; margin-top: 2px;">🔋 Terminal: <strong>${Number(p.battery_voltage_v).toFixed(2)} V</strong> (~${p.battery_soc || 0}%)</div>`
      : '';
    const bmsHtml = p.bms_charge_cutoff
      ? '<div style="margin-top: 4px; padding: 2px 6px; background: rgba(56, 189, 248, 0.22); border: 1px solid rgba(56, 189, 248, 0.7); border-radius: 4px; font-size: 10px; color: #bae6fd;">❄️ BMS Charge Cutoff Active (ext RTS ≠ cell core)</div>'
      : '';

    tooltip24h.innerHTML = `
      <div style="font-weight: 700; color: #f8fafc; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 2px;">🕒 ${timeStr}</div>
      <div style="color: #f59e0b; font-weight: 600;">⚡ Controller: <strong>${fmtC(p.controller_temp_c)}</strong></div>
      <div style="color: #38bdf8; font-weight: 600;">🔋 Rover RTS (External): <strong>${fmtC(p.battery_temp_c)}</strong></div>
      ${deltaHtml}
      ${indoorHtml}
      ${outdoorHtml}
      ${battVHtml}
      ${bmsHtml}
    `;

    tooltip24h.style.display = 'block';
    const tipX = clientX - rect.left;
    const tipY = clientY - rect.top;
    const maxTipX = Math.max(8, rect.width - 210);
    if (tipX > rect.width * 0.55) {
      tooltip24h.style.left = `${Math.max(8, tipX - 200)}px`;
    } else {
      tooltip24h.style.left = `${Math.min(maxTipX, tipX + 15)}px`;
    }
    tooltip24h.style.top = `${Math.max(10, tipY - 55)}px`;
  }

  function handleTempLeave() {
    if (tooltip24h) {
      tooltip24h.style.display = 'none';
      tooltip24h.classList.remove('peak-tooltip-active');
    }
    if (activeHoverIdxTemp !== -1) {
      activeHoverIdxTemp = -1;
      if (cachedTempPoints) drawTempChart(cachedTempPoints, cachedTempMetrics ? cachedTempMetrics.mode : currentTimespan);
    }
  }

  function setChartView(view) {
    if (view !== 'solar' && view !== 'temps') return;
    currentChartView = view;
    activeHoverIdx24h = -1;
    activeHoverIdxTemp = -1;
    if (tooltip24h) tooltip24h.style.display = 'none';
    try {
      localStorage.setItem('renology_chart_view', view);
    } catch (_) {}
    document.querySelectorAll('.view-btn').forEach(btn => {
      const isActive = (btn.dataset.view === view);
      btn.classList.toggle('active', isActive);
      btn.setAttribute('aria-selected', isActive ? 'true' : 'false');
    });
    renderHistoryTimespanChart();
  }

  document.querySelectorAll('.view-btn').forEach(btn => {
    btn.addEventListener('click', e => {
      e.preventDefault();
      setChartView(btn.dataset.view);
    });
  });

  if (currentChartView !== 'solar') {
    document.querySelectorAll('.view-btn').forEach(btn => {
      const isActive = (btn.dataset.view === currentChartView);
      btn.classList.toggle('active', isActive);
      btn.setAttribute('aria-selected', isActive ? 'true' : 'false');
    });
  }

  function handleUnifiedHistoryHover(clientX, clientY) {
    if (currentChartView === 'temps') {
      handleTempHover(clientX, clientY);
      return;
    }
    handle24hHover(clientX, clientY);
  }

  function handleUnifiedHistoryLeave() {
    if (currentChartView === 'temps') {
      handleTempLeave();
      return;
    }
    handle24hLeave();
  }

  function renderHistoryTimespanChart() {
    if (!historyData) return;

    if (currentChartView === 'temps') {
      if (elHistoryChartIcon) elHistoryChartIcon.textContent = '🌡️';
      if (elHistoryChartLegend) elHistoryChartLegend.style.display = 'none';
      if (elTempChartLegend) elTempChartLegend.style.display = 'flex';
      if (currentTimespan === 'today') {
        if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'TEMPERATURES — TODAY (24H · 5M)';
        if (elWindowTempLabel) elWindowTempLabel.textContent = '24-Hour Thermal Trend (5m intervals)';
        drawTempChart(historyData.points_24h_5m || historyData.points_24h || [], 'today');
      } else if (currentTimespan === 'week') {
        if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'TEMPERATURES — PAST 7 DAYS';
        if (elWindowTempLabel) elWindowTempLabel.textContent = 'Past 7 Days Thermal Trend (15m buckets)';
        drawTempChart(historyData.points_7d || [], 'week');
      } else if (currentTimespan === 'month') {
        if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'TEMPERATURES — PAST 30 DAYS';
        if (elWindowTempLabel) elWindowTempLabel.textContent = 'Past 30 Days Thermal Trend (3h buckets)';
        drawTempChart(historyData.points_30d || [], 'month');
      } else if (currentTimespan === 'quarter') {
        if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'TEMPERATURES — PAST 90 DAYS (QUARTER)';
        if (elWindowTempLabel) elWindowTempLabel.textContent = 'Past 90 Days Thermal Trend (6h buckets)';
        drawTempChart(historyData.points_90d || [], 'quarter');
      } else if (currentTimespan === 'halfyear') {
        if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'TEMPERATURES — PAST 6 MONTHS';
        if (elWindowTempLabel) elWindowTempLabel.textContent = 'Past 180 Days Thermal Trend (12h buckets)';
        drawTempChart(historyData.points_180d || [], 'halfyear');
      } else if (currentTimespan === 'year') {
        if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'TEMPERATURES — PAST 12 MONTHS';
        if (elWindowTempLabel) elWindowTempLabel.textContent = 'Past 365 Days Thermal Trend (24h buckets)';
        drawTempChart(historyData.points_365d || [], 'year');
      }
      return;
    }

    if (elHistoryChartIcon) elHistoryChartIcon.textContent = '📈';
    if (elHistoryChartLegend) elHistoryChartLegend.style.display = 'flex';
    if (elTempChartLegend) elTempChartLegend.style.display = 'none';

    if (elLegItemVolts) elLegItemVolts.style.display = 'flex';
    if (elLegItemPower) {
      elLegItemPower.style.display = 'flex';
      elLegItemPower.innerHTML = '<span class="legend-dot solar-dot"></span> Solar Power (W)';
    }
    if (elLegItemBatt) {
      elLegItemBatt.style.display = 'flex';
      elLegItemBatt.innerHTML = '<span class="legend-dot batt-dot"></span> Battery Power (W)';
    }
    if (elLegItemSoc) elLegItemSoc.style.display = 'flex';
    if (elLegItemPeak) elLegItemPeak.style.display = 'flex';

    if (currentTimespan === 'today') {
      if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'SOLAR POWER — TODAY (24H)';
      if (elWindow24hLabel) elWindow24hLabel.textContent = '24-Hour Solar & Battery Flow (15m peak buckets)';
      draw24hChart(historyData.points_24h || [], 'today');
    } else if (currentTimespan === 'week') {
      if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'SOLAR POWER — PAST 7 DAYS';
      if (elWindow24hLabel) elWindow24hLabel.textContent = 'Past 7 Days Continuous Flow (15m peak buckets)';
      draw24hChart(historyData.points_7d || [], 'week');
    } else if (currentTimespan === 'month') {
      if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'SOLAR POWER — PAST 30 DAYS';
      if (elWindow24hLabel) elWindow24hLabel.textContent = 'Past 30 Days Continuous Flow (3h peak buckets)';
      draw24hChart(historyData.points_30d || [], 'month');
    } else if (currentTimespan === 'quarter') {
      if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'SOLAR POWER — PAST 90 DAYS (QUARTER)';
      if (elWindow24hLabel) elWindow24hLabel.textContent = 'Past 90 Days Continuous Flow (6h peak buckets)';
      draw24hChart(historyData.points_90d || [], 'quarter');
    } else if (currentTimespan === 'halfyear') {
      if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'SOLAR POWER — PAST 6 MONTHS (HALF YEAR)';
      if (elWindow24hLabel) elWindow24hLabel.textContent = 'Past 180 Days Continuous Flow (12h peak buckets)';
      draw24hChart(historyData.points_180d || [], 'halfyear');
    } else if (currentTimespan === 'year') {
      if (elHistoryChartTitle) elHistoryChartTitle.textContent = 'SOLAR POWER — PAST 12 MONTHS (WHOLE YEAR)';
      if (elWindow24hLabel) elWindow24hLabel.textContent = 'Past 365 Days Continuous Flow (24h peak buckets)';
      draw24hChart(historyData.points_365d || [], 'year');
    }
  }

  function setTimespan(span) {
    currentTimespan = span;
    try {
      localStorage.setItem('renology_timespan', span);
    } catch (_) {}
    document.querySelectorAll('.span-btn').forEach(btn => {
      const isActive = (btn.dataset.span === span);
      btn.classList.toggle('active', isActive);
      btn.setAttribute('aria-selected', isActive ? 'true' : 'false');
    });
    renderHistoryTimespanChart();
  }

  // Setup Timespan Tab Click & Touch Handlers
  document.querySelectorAll('.span-btn').forEach(btn => {
    btn.addEventListener('click', e => {
      e.preventDefault();
      setTimespan(btn.dataset.span);
    });
  });

  // Apply initially saved timespan tab state
  if (currentTimespan !== 'today') {
    document.querySelectorAll('.span-btn').forEach(btn => {
      const isActive = (btn.dataset.span === currentTimespan);
      btn.classList.toggle('active', isActive);
      btn.setAttribute('aria-selected', isActive ? 'true' : 'false');
    });
  }

  if (canvas24h) {
    canvas24h.addEventListener('mousemove', e => handleUnifiedHistoryHover(e.clientX, e.clientY));
    canvas24h.addEventListener('mouseleave', handleUnifiedHistoryLeave);
    canvas24h.addEventListener('touchmove', e => {
      if (e.touches.length > 0) {
        handleUnifiedHistoryHover(e.touches[0].clientX, e.touches[0].clientY);
      }
    }, { passive: true });
    canvas24h.addEventListener('touchend', handleUnifiedHistoryLeave);
  }


  // =========================================================================
  // 7-DAY SOLAR PRODUCTION LINE CHART
  // =========================================================================
  let cached7dDays = null;
  let cached7dMetrics = null;
  let activeHoverIdx7d = -1;

  function draw7dChart(days) {
    if (!ctx7d || !days || days.length === 0) return;
    cached7dDays = days;
    const dims = setupHiDPI(canvas7d, ctx7d);
    if (!dims) return;
    const w = dims.width;
    const h = dims.height;

    const padLeft = 45;
    const padRight = 36;
    const padTop = 18;
    const padBottom = 26;
    const plotW = w - padLeft - padRight;
    const plotH = h - padTop - padBottom;

    ctx7d.clearRect(0, 0, w, h);

    let maxWh = 100;
    let maxPeakW = 50;
    let totalWh = 0;
    days.forEach(d => {
      const wh = d.energy_wh ?? d.total_energy_wh ?? 0;
      const pw = d.peak_solar_w || 0;
      totalWh += wh;
      if (wh > maxWh) maxWh = wh;
      if (pw > maxPeakW) maxPeakW = pw;
    });
    maxWh = Math.ceil(maxWh / 100) * 100;
    maxPeakW = Math.ceil(maxPeakW / 50) * 50;
    cached7dMetrics = { padLeft, padRight, padTop, padBottom, plotW, plotH, maxWh, maxPeakW, w, h, days };

    const recordedDays = days.filter(d => (d.energy_wh ?? d.total_energy_wh ?? 0) > 0 || (d.peak_solar_w || 0) > 0);
    if (elTotal7d) elTotal7d.textContent = `7-Day: ${totalWh.toLocaleString()} Wh (${recordedDays.length} of 7d recorded)`;

    // 1. Grid Lines & Dual Y-Axes (Wh Left, Peak Watts Right)
    const ySteps = 4;
    for (let i = 0; i <= ySteps; i++) {
      const yVal = Math.round((maxWh / ySteps) * i);
      const yWatts = Math.round((maxPeakW / ySteps) * i);
      const yPos = padTop + plotH - (i / ySteps) * plotH;

      ctx7d.beginPath();
      ctx7d.moveTo(padLeft, yPos);
      ctx7d.lineTo(w - padRight, yPos);
      ctx7d.strokeStyle = 'rgba(255, 255, 255, 0.05)';
      ctx7d.lineWidth = 1;
      ctx7d.stroke();

      // Left Y-Axis: Wh (Cyan)
      ctx7d.font = '10px var(--font-mono)';
      ctx7d.fillStyle = i === ySteps ? '#06b6d4' : '#64748b';
      ctx7d.textAlign = 'right';
      ctx7d.fillText(`${yVal}Wh`, padLeft - 6, yPos + 3);

      // Right Y-Axis: Peak Watts (Amber)
      ctx7d.fillStyle = i === ySteps ? '#fbbf24' : '#d97706';
      ctx7d.textAlign = 'left';
      ctx7d.fillText(`${yWatts}W`, w - padRight + 6, yPos + 3);
    }

    // 2. Line Graph Coordinates
    const barCount = days.length;
    const slotW = plotW / (barCount > 1 ? (barCount - 1) : 1);

    const coords = [];
    days.forEach((d, idx) => {
      const wh = d.energy_wh ?? d.total_energy_wh ?? 0;
      const pw = d.peak_solar_w || 0;
      const cx = barCount > 1 ? (padLeft + idx * slotW) : (padLeft + plotW / 2);
      const cyWh = padTop + plotH - (wh / maxWh) * plotH;
      const cyPeak = padTop + plotH - (pw / maxPeakW) * plotH;
      coords.push({ cx, cyWh, cyPeak, d, wh, pw, idx });
    });

    // 3. Daily Energy Yield (Wh) Area & Line
    const areaGrad = ctx7d.createLinearGradient(0, padTop, 0, padTop + plotH);
    areaGrad.addColorStop(0, 'rgba(6, 182, 212, 0.28)');
    areaGrad.addColorStop(1, 'rgba(6, 182, 212, 0.01)');

    ctx7d.beginPath();
    ctx7d.moveTo(coords[0].cx, padTop + plotH);
    coords.forEach(pt => ctx7d.lineTo(pt.cx, pt.cyWh));
    ctx7d.lineTo(coords[coords.length - 1].cx, padTop + plotH);
    ctx7d.closePath();
    ctx7d.fillStyle = areaGrad;
    ctx7d.fill();

    // Yield Line Stroke (Cyan)
    ctx7d.beginPath();
    coords.forEach((pt, i) => {
      if (i === 0) ctx7d.moveTo(pt.cx, pt.cyWh);
      else ctx7d.lineTo(pt.cx, pt.cyWh);
    });
    ctx7d.strokeStyle = '#06b6d4';
    ctx7d.lineWidth = 2.4;
    ctx7d.stroke();

    // 4. Peak Solar Watts (W) Line (Amber)
    ctx7d.beginPath();
    ctx7d.setLineDash([3, 3]);
    let startedPeak = false;
    coords.forEach((pt) => {
      if (pt.pw > 0) {
        if (!startedPeak) {
          ctx7d.moveTo(pt.cx, pt.cyPeak);
          startedPeak = true;
        } else {
          ctx7d.lineTo(pt.cx, pt.cyPeak);
        }
      }
    });
    if (startedPeak) {
      ctx7d.strokeStyle = 'rgba(245, 158, 11, 0.75)';
      ctx7d.lineWidth = 1.8;
      ctx7d.stroke();
    }
    ctx7d.setLineDash([]);

    // Dotted Red Horizontal Reference Line & HUD Pill Badge for 7D Period Peak (Touching Cyan/Blue Yield Curve at Peak)
    const periodPeak7dWh = days.reduce((max, d) => Math.max(max, d.energy_wh ?? d.total_energy_wh ?? 0), 0);
    if (periodPeak7dWh > 0 && maxWh > 0) {
      const clamped7dPeak = Math.min(periodPeak7dWh, maxWh);
      const yPeak = padTop + plotH - (clamped7dPeak / maxWh) * plotH;

      ctx7d.save();
      ctx7d.beginPath();
      ctx7d.setLineDash([4, 4]);
      ctx7d.moveTo(padLeft, yPeak);
      ctx7d.lineTo(w - padRight, yPeak);
      ctx7d.strokeStyle = '#ef4444';
      ctx7d.lineWidth = 1.5;
      ctx7d.shadowColor = 'rgba(239, 68, 68, 0.55)';
      ctx7d.shadowBlur = 5;
      ctx7d.stroke();
      ctx7d.setLineDash([]);

      const peakTag = `▲ 7D PEAK: ${Math.round(periodPeak7dWh)}Wh`;
      ctx7d.font = 'bold 10px var(--font-mono, monospace)';
      const textMetrics = ctx7d.measureText(peakTag);
      const pillW = Math.round(textMetrics.width + 16);
      const pillH = 18;
      const pillX = w - padRight - pillW - 8;
      let pillY = Math.round(yPeak - pillH / 2);
      if (pillY < padTop + 2) pillY = padTop + 2;
      else if (pillY + pillH > padTop + plotH - 2) pillY = padTop + plotH - pillH - 2;

      ctx7d.beginPath();
      if (ctx7d.roundRect) ctx7d.roundRect(pillX, pillY, pillW, pillH, 4);
      else ctx7d.rect(pillX, pillY, pillW, pillH);
      ctx7d.fillStyle = 'rgba(15, 23, 42, 0.94)';
      ctx7d.strokeStyle = 'rgba(239, 68, 68, 0.85)';
      ctx7d.lineWidth = 1.2;
      ctx7d.shadowColor = 'rgba(239, 68, 68, 0.40)';
      ctx7d.shadowBlur = 4;
      ctx7d.fill();
      ctx7d.stroke();

      ctx7d.shadowBlur = 0;
      ctx7d.textAlign = 'center';
      ctx7d.textBaseline = 'middle';
      ctx7d.fillStyle = '#fee2e2';
      ctx7d.fillText(peakTag, pillX + pillW / 2, pillY + pillH / 2);
      ctx7d.restore();
    }

    // 5. Data Points & Badges
    coords.forEach(pt => {
      const isToday = pt.d.day_label === 'Today';
      const isHovered = (activeHoverIdx7d === pt.idx);
      const isRecorded = (pt.wh > 0 || pt.pw > 0);

      // Node on Yield Line
      ctx7d.beginPath();
      ctx7d.arc(pt.cx, pt.cyWh, isHovered ? 6 : (isToday ? 5 : (isRecorded ? 4 : 3)), 0, 2 * Math.PI);
      ctx7d.fillStyle = isHovered ? '#ffffff' : (isToday ? '#f59e0b' : (isRecorded ? '#06b6d4' : '#64748b'));
      ctx7d.fill();
      ctx7d.strokeStyle = '#0f172a';
      ctx7d.lineWidth = 1.5;
      ctx7d.stroke();

      // Node on Peak Watts Line
      if (pt.pw > 0) {
        ctx7d.beginPath();
        ctx7d.arc(pt.cx, pt.cyPeak, isHovered ? 5 : 3.5, 0, 2 * Math.PI);
        ctx7d.fillStyle = '#fbbf24';
        ctx7d.fill();

        // Label above point
        ctx7d.font = 'bold 9px var(--font-mono)';
        ctx7d.fillStyle = '#fbbf24';
        ctx7d.textAlign = 'center';
        ctx7d.fillText(`${pt.pw}W`, pt.cx, Math.max(padTop + 10, pt.cyPeak - 6));
      }

      // X-Axis Day Label
      ctx7d.font = (isToday ? 'bold 10px ' : '9px ') + 'var(--font-family)';
      ctx7d.fillStyle = isToday ? '#f59e0b' : '#cbd5e1';
      ctx7d.textAlign = 'center';
      const dayLabel = (w < 420 && pt.d.day_label === 'Yesterday') ? 'Yest' : pt.d.day_label;
      ctx7d.fillText(dayLabel, pt.cx, h - 8);
    });

    // 6. Active Hover Crosshair
    if (activeHoverIdx7d >= 0 && activeHoverIdx7d < coords.length) {
      const hPt = coords[activeHoverIdx7d];
      ctx7d.beginPath();
      ctx7d.moveTo(hPt.cx, padTop);
      ctx7d.lineTo(hPt.cx, padTop + plotH);
      ctx7d.strokeStyle = 'rgba(255, 255, 255, 0.5)';
      ctx7d.lineWidth = 1.2;
      ctx7d.setLineDash([2, 3]);
      ctx7d.stroke();
      ctx7d.setLineDash([]);

      ctx7d.beginPath();
      ctx7d.arc(hPt.cx, hPt.cyWh, 6, 0, 2 * Math.PI);
      ctx7d.fillStyle = '#06b6d4';
      ctx7d.fill();
      ctx7d.strokeStyle = '#ffffff';
      ctx7d.lineWidth = 2;
      ctx7d.stroke();
    }
  }

  function handle7dHover(clientX, clientY) {
    if (!canvas7d || !cached7dDays || !cached7dMetrics || !tooltip7d) return;
    const rect = canvas7d.getBoundingClientRect();
    const xInCanvas = (clientX - rect.left) * (cached7dMetrics.w / rect.width);
    const { padLeft, plotW, days } = cached7dMetrics;

    const xRel = xInCanvas - padLeft;
    if (xRel < 0 || xRel > plotW) {
      handle7dLeave();
      return;
    }

    const ratio = Math.max(0, Math.min(1, xRel / plotW));
    const idx = Math.min(days.length - 1, Math.round(ratio * (days.length - 1)));
    activeHoverIdx7d = idx;
    draw7dChart(days);

    const d = days[idx];
    const wh = d.energy_wh ?? d.total_energy_wh ?? 0;
    const peakW = d.peak_solar_w || 0;
    const isUnrecorded = (wh === 0 && peakW === 0);

    if (isUnrecorded) {
      tooltip7d.innerHTML = `
        <div style="font-weight: 700; color: #f8fafc; font-size: 12px; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 3px;">
          📅 ${d.day_label || d.date} <span style="font-size: 10px; color: #94a3b8; font-weight: normal;">(${d.date || ''})</span>
        </div>
        <div style="color: #94a3b8; font-size: 11px;">⚪ <em>No telemetry recorded</em><br><span style="font-size: 10px; color: #64748b;">(Prior to monitoring setup)</span></div>
      `;
    } else {
      tooltip7d.innerHTML = `
        <div style="font-weight: 700; color: #f8fafc; font-size: 12px; margin-bottom: 4px; border-bottom: 1px solid rgba(255,255,255,0.1); padding-bottom: 3px;">
          📅 ${d.day_label || d.date} <span style="font-size: 10px; color: #94a3b8; font-weight: normal;">(${d.date || ''})</span>
        </div>
        <div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;">
          <span style="color: #38bdf8;">⚡ Daily Yield:</span>
          <span style="font-weight: 700; color: #38bdf8;">${wh.toLocaleString()} Wh</span>
        </div>
        <div style="display: flex; justify-content: space-between; gap: 12px; font-size: 11px;">
          <span style="color: #fbbf24;">☀️ Peak Solar:</span>
          <span style="font-weight: 700; color: #fbbf24;">${peakW} W</span>
        </div>
      `;
    }

    tooltip7d.style.display = 'block';
    const tipX = clientX - rect.left;
    const tipY = clientY - rect.top;
    const maxTipX = Math.max(8, rect.width - 190);
    if (tipX > rect.width * 0.55) {
      tooltip7d.style.left = `${Math.max(8, tipX - 180)}px`;
    } else {
      tooltip7d.style.left = `${Math.min(maxTipX, tipX + 15)}px`;
    }
    tooltip7d.style.top = `${Math.max(10, tipY - 50)}px`;
  }

  function handle7dLeave() {
    if (tooltip7d) tooltip7d.style.display = 'none';
    if (activeHoverIdx7d !== -1) {
      activeHoverIdx7d = -1;
      if (cached7dDays) draw7dChart(cached7dDays);
    }
  }

  if (canvas7d) {
    canvas7d.addEventListener('mousemove', e => handle7dHover(e.clientX, e.clientY));
    canvas7d.addEventListener('mouseleave', handle7dLeave);
    canvas7d.addEventListener('touchmove', e => {
      if (e.touches.length > 0) {
        handle7dHover(e.touches[0].clientX, e.touches[0].clientY);
      }
    }, { passive: true });
    canvas7d.addEventListener('touchend', handle7dLeave);
  }

  // =========================================================================
  // CONNECTION STATUS (HEARTBEAT VS ALARM BELL)
  // =========================================================================
  function updateConnectionStatus(isOnline, lastTime, ageSec) {
    if (!elHeartbeatContainer || !elHeartbeatIcon || !elHeartbeatLabel) return;
    if (isOnline) {
      elHeartbeatContainer.className = 'connection-heartbeat online';
      elHeartbeatIcon.textContent = '❤️';
      elHeartbeatIcon.className = 'heartbeat-icon beating';
      elHeartbeatLabel.textContent = 'LINK ACTIVE';
      elHeartbeatContainer.title = `Bluetooth Link Active • Last packet: ${lastTime || 'just now'}`;
    } else {
      elHeartbeatContainer.className = 'connection-heartbeat offline';
      elHeartbeatIcon.textContent = '🔔';
      elHeartbeatIcon.className = 'heartbeat-icon alarm';
      elHeartbeatLabel.textContent = 'LINK DOWN';
      const ageInfo = (ageSec !== undefined && ageSec !== null) ? ` (${ageSec}s ago)` : '';
      elHeartbeatContainer.title = `Bluetooth Link Interrupted — No response from controller${ageInfo}`;
    }
    if (window.RenologyPowerFlow) {
      window.RenologyPowerFlow.setOnline(isOnline);
    }
  }

  // =========================================================================
  // WEATHER STATION TELEMETRY (PORT 8088 PROXY)
  // =========================================================================
  async function fetchWeather() {
    try {
      const resp = await fetch('/api/weather');
      if (!resp.ok) return;
      const data = await resp.json();
      const m = data.measurements || {};
      const status = data.status;

      // Check weather data freshness (< 15 minutes / 900 seconds)
      let isWeatherFresh = false;
      if (data.updated_at) {
        const ts = data.updated_at.includes('T') ? data.updated_at : data.updated_at.replace(' ', 'T');
        const updatedTime = new Date(ts).getTime();
        const ageSec = (Date.now() - updatedTime) / 1000;
        if (!isNaN(ageSec) && ageSec >= 0 && ageSec < 900) {
          isWeatherFresh = true;
        }
      }

      if (status === 'online' && isWeatherFresh && m.outdoor_temperature_c !== undefined) {
        // Online station with live sensor measurements
        if (elWeatherStatusBadge) {
          elWeatherStatusBadge.textContent = 'Station Active';
          elWeatherStatusBadge.className = 'badge weather-badge online';
        }
        if (elHdrWeatherTemp) elHdrWeatherTemp.textContent = `${m.outdoor_temperature_c}°C`;
        if (elHdrWeatherHum) elHdrWeatherHum.textContent = `${m.outdoor_humidity_pct}%`;
        if (elHdrWeatherSolar) elHdrWeatherSolar.textContent = `${m.solar_radiation_wm2 ?? '--'} W/m²`;

        // Temperature coefficient: calculate cold boost or heat derating on string voltage
        if (m.outdoor_temperature_c !== undefined && m.outdoor_temperature_c !== null) {
          latestWeatherOutdoorTemp = Number(m.outdoor_temperature_c);
          const deltaT = 25.0 - latestWeatherOutdoorTemp;
          const voltDelta = (deltaT * 0.17).toFixed(1);
          if (elSpeedoTempBoost) {
            if (deltaT >= 0) {
              elSpeedoTempBoost.textContent = `+${voltDelta}V Cold Boost (${latestWeatherOutdoorTemp.toFixed(1)}°C)`;
              elSpeedoTempBoost.style.color = '#38bdf8';
            } else {
              elSpeedoTempBoost.textContent = `${voltDelta}V Heat Derate (${latestWeatherOutdoorTemp.toFixed(1)}°C)`;
              elSpeedoTempBoost.style.color = '#f59e0b';
            }
          }
        }

        if (m.solar_radiation_wm2 !== undefined && m.solar_radiation_wm2 !== null) {
          latestWeatherSolarRad = Number(m.solar_radiation_wm2);
          const arrayOptW = Math.round((latestWeatherSolarRad / 1000) * 400);
          if (elWeatherArrayOpticalW) {
            elWeatherArrayOpticalW.textContent = `~${arrayOptW}W Input (400W Array)`;
          }
          if (lastTelemetry) {
            const effSoc = (lastTelemetry.battery_lfp_soc_percent != null) ? lastTelemetry.battery_lfp_soc_percent : lastTelemetry.battery_soc_percent;
            updateSolarPotentialAndCurtailment(
              lastTelemetry.pv_voltage_v,
              lastTelemetry.pv_power_w,
              effSoc,
              lastTelemetry.max_charging_power_today_w,
              Boolean(lastTelemetry.bms_charge_cutoff)
            );
          }
        }

        if (elWeatherOutdoorTemp) elWeatherOutdoorTemp.innerHTML = `${m.outdoor_temperature_c}<span class="unit">°C</span>`;
        if (elWeatherTempF) {
          const rhStr = m.outdoor_humidity_pct !== undefined ? ` • ${m.outdoor_humidity_pct}% RH` : '';
          elWeatherTempF.textContent = `${m.outdoor_temperature_f || '--'}°F${rhStr}`;
        }
        if (elCabinTempVal && m.indoor_temperature_c !== undefined) {
          elCabinTempVal.innerHTML = `${Number(m.indoor_temperature_c).toFixed(1)}<span class="unit">°C</span>`;
        }
        if (elCabinHumVal && m.indoor_humidity_pct !== undefined) {
          elCabinHumVal.textContent = `${m.indoor_humidity_pct}% RH`;
        }
        if (elWeatherSolarRad) elWeatherSolarRad.innerHTML = `${m.solar_radiation_wm2 || 0}<span class="unit">W/m²</span>`;
        if (elWeatherSolarFluxDesc) {
          const srad = Number(m.solar_radiation_wm2 || 0);
          if (srad >= 600) elWeatherSolarFluxDesc.textContent = 'Peak Direct Sunlight';
          else if (srad >= 200) elWeatherSolarFluxDesc.textContent = 'Moderate Sunlight';
          else if (srad > 0) elWeatherSolarFluxDesc.textContent = 'Low Sun / Overcast';
          else elWeatherSolarFluxDesc.textContent = 'Sun Below Horizon';
        }
        if (elWeatherRainVal) {
          const rainMm = (m.daily_rain_mm !== undefined && m.daily_rain_mm !== null) ? Number(m.daily_rain_mm) : 0;
          elWeatherRainVal.innerHTML = `${rainMm.toFixed(1)}<span class="unit">mm</span>`;
        }
        if (elWeatherRainRate) {
          const rate = Number(m.rain_rate_mm_hr || 0);
          const rainMm = Number(m.daily_rain_mm || 0);
          if (rate > 0) {
            elWeatherRainRate.textContent = `${rate.toFixed(1)} mm/h • Active Rain`;
          } else if (rainMm > 0) {
            elWeatherRainRate.textContent = `Overcast • Rain Earlier`;
          } else {
            elWeatherRainRate.textContent = `0.0 mm/h • Dry Skies`;
          }
        }
        
        // Update Dorset Ephemeris in Card 3
        const ephem = getDorsetSunTimes(new Date());
        if (ephem) {
          if (elDorsetDayLength) elDorsetDayLength.textContent = ephem.day_length || '11h 48m';
          if (elDorsetSolarNoon) elDorsetSolarNoon.textContent = `Noon: ${ephem.solar_noon_time || '13:05'} EDT`;
        }

        if (elWeatherStationSub) elWeatherStationSub.textContent = `EasyWeather DD85 (${data.updated_at || 'synced'})`;

        if (window.RenologyPowerFlow) {
          window.RenologyPowerFlow.updateWeather({
            online: true,
            solarRadWM2: latestWeatherSolarRad,
            outdoorTempC: latestWeatherOutdoorTemp
          });
        }
        if (lastTelemetry) {
          const effSoc = (lastTelemetry.battery_lfp_soc_percent != null) ? lastTelemetry.battery_lfp_soc_percent : lastTelemetry.battery_soc_percent;
          updateSolarPotentialAndCurtailment(
            lastTelemetry.pv_voltage_v,
            lastTelemetry.pv_power_w,
            effSoc,
            lastTelemetry.max_charging_power_today_w,
            Boolean(lastTelemetry.bms_charge_cutoff)
          );
          updateHumanNarrative(lastTelemetry);
        }
      } else {
        // Standby or waiting for report or stale data (>15m)
        latestWeatherSolarRad = null;
        latestWeatherOutdoorTemp = null;
        if (window.RenologyPowerFlow) {
          window.RenologyPowerFlow.updateWeather({
            online: false,
            solarRadWM2: null,
            outdoorTempC: null
          });
        }
        if (elSpeedoTempBoost) elSpeedoTempBoost.textContent = '';
        if (elWeatherArrayOpticalW) elWeatherArrayOpticalW.textContent = '-- W on 400W Array';
        if (elWeatherStatusBadge) {
          elWeatherStatusBadge.textContent = 'Station Offline';
          elWeatherStatusBadge.className = 'badge weather-badge';
        }
        if (elHdrWeatherTemp) elHdrWeatherTemp.textContent = '--°C';
        if (elHdrWeatherHum) elHdrWeatherHum.textContent = '--%';
        if (elHdrWeatherSolar) elHdrWeatherSolar.textContent = '-- W/m²';
        if (elWeatherStationSub) {
          const offDetail = data.updated_at ? ` (Offline since ${data.updated_at})` : '';
          elWeatherStationSub.textContent = `Station Standby${offDetail}`;
        }
        const ephem = getDorsetSunTimes(new Date());
        if (ephem) {
          if (elDorsetDayLength) elDorsetDayLength.textContent = ephem.day_length || '11h 48m';
          if (elDorsetSolarNoon) elDorsetSolarNoon.textContent = `Noon: ${ephem.solar_noon_time || '13:05'} EDT`;
        }
        if (lastTelemetry) {
          const effSoc = (lastTelemetry.battery_lfp_soc_percent != null) ? lastTelemetry.battery_lfp_soc_percent : lastTelemetry.battery_soc_percent;
          updateSolarPotentialAndCurtailment(
            lastTelemetry.pv_voltage_v,
            lastTelemetry.pv_power_w,
            effSoc,
            lastTelemetry.max_charging_power_today_w,
            Boolean(lastTelemetry.bms_charge_cutoff)
          );
          updateHumanNarrative(lastTelemetry);
        }
      }
    } catch (err) {
      console.warn('Weather fetch error:', err);
    }
  }

  // =========================================================================
  // SOLAR POTENTIAL & CURTAILMENT ANALYTICS
  // =========================================================================
  function updateSolarPotentialAndCurtailment(pvVolts, pvWatts, battSoc, maxChargingToday, bmsCutoff) {
    if (!elCurtailmentBadge || !elActualHarvestVal || !elCurtailmentTag || !elCurtailmentBarFill || !elSunPotentialVal) return;

    pvVolts = Number(pvVolts) || 0;
    pvWatts = Number(pvWatts) || 0;
    battSoc = Number(battSoc) || 0;
    bmsCutoff = Boolean(bmsCutoff);

    // 4x 100W panels in 2S2P = 400W nominal capacity
    const arrayCapacityW = 400;

    // Calculate Sun Potential Power:
    let sunPotentialW = 0;
    if (latestWeatherSolarRad !== null && latestWeatherSolarRad > 0) {
      // 1000 W/m² = STC full sun (100% array capacity)
      sunPotentialW = Math.round((latestWeatherSolarRad / 1000) * arrayCapacityW);
      // Floor under high panel voltage (if panels are at 38V+, sun is direct)
      if (pvVolts >= 38) {
        sunPotentialW = Math.max(sunPotentialW, Math.round(arrayCapacityW * 0.85));
      }
    } else {
      // Voltage heuristic fallback
      if (pvVolts >= 38) sunPotentialW = Math.round(arrayCapacityW * 0.90);
      else if (pvVolts >= 32) sunPotentialW = Math.round(arrayCapacityW * 0.60);
      else if (pvVolts >= 20) sunPotentialW = Math.round(arrayCapacityW * 0.30);
      else if (pvVolts >= 16) sunPotentialW = Math.round(arrayCapacityW * 0.15);
      else sunPotentialW = 0;
    }

    const effectivePot = Math.max(pvWatts, sunPotentialW);
    const sradDetail = (latestWeatherSolarRad !== null && latestWeatherSolarRad > 0) ? ` (${Math.round(latestWeatherSolarRad)} W/m²)` : '';
    elSunPotentialVal.textContent = `~${effectivePot} W${sradDetail}`;
    elActualHarvestVal.textContent = `${pvWatts} W`;

    // Determine Curtailment State
    if (bmsCutoff) {
      elCurtailmentBadge.textContent = '❄️ BMS Charge Cutoff';
      elCurtailmentBadge.className = 'badge curtailment-badge night';
      elCurtailmentTag.textContent = pvVolts >= 16
        ? 'BMS COLD CUTOFF • CHARGING BLOCKED'
        : 'BMS COLD CUTOFF • DISCHARGE OK';
      elCurtailmentTag.style.color = '#7dd3fc';
      elCurtailmentBarFill.style.width = '0%';
      elCurtailmentBarFill.style.background = '#38bdf8';
    } else if (pvVolts >= 16 && battSoc >= 95 && pvWatts < 60) {
      // Battery is full (>95%) with active PV voltage, but controller is throttled
      const throttledPct = Math.min(100, Math.max(50, Math.round((1 - (pvWatts / Math.max(1, effectivePot))) * 100)));

      elCurtailmentBadge.textContent = '☀️ Full Sun • Tank Full';
      elCurtailmentBadge.className = 'badge curtailment-badge throttled';
      elCurtailmentTag.textContent = `TANK FULL • ${effectivePot}W CURTAILED ON STANDBY (${throttledPct}%)`;
      elCurtailmentTag.style.color = '#fbbf24';
      elCurtailmentBarFill.style.width = `${Math.max(5, Math.round((pvWatts / Math.max(1, effectivePot)) * 100))}%`;
      elCurtailmentBarFill.style.background = 'linear-gradient(90deg, #f59e0b, #ef4444)';
    } else if (pvWatts >= 60 || (pvWatts > 10 && battSoc < 95)) {
      // Actively harvesting MPPT power into battery/load
      const harvestPct = Math.min(100, Math.round((pvWatts / Math.max(1, effectivePot)) * 100));

      elCurtailmentBadge.textContent = '⚡ Charging Battery';
      elCurtailmentBadge.className = 'badge curtailment-badge harvesting';
      elCurtailmentTag.textContent = `CHARGING AT ${pvWatts}W (${harvestPct}% OF AVAILABLE SUN)`;
      elCurtailmentTag.style.color = '#34d399';
      elCurtailmentBarFill.style.width = `${harvestPct}%`;
      elCurtailmentBarFill.style.background = 'linear-gradient(90deg, #10b981, #06b6d4)';
    } else {
      // Low sun / Night / Inactive
      elCurtailmentBadge.textContent = '🌙 Low Sun / Standby';
      elCurtailmentBadge.className = 'badge curtailment-badge night';
      elCurtailmentTag.textContent = 'RUNNING ON BATTERY STORAGE';
      elCurtailmentTag.style.color = '#94a3b8';
      elCurtailmentBarFill.style.width = '0%';
      elCurtailmentBarFill.style.background = '#64748b';
    }
  }

  function updateHumanNarrative(t) {
    if (!elHumanStoryBanner) return;

    const pvVolts = Number(t.pv_voltage_v) || 0;
    const pvWatts = Number(t.pv_power_w) || 0;
    const roverSoc = Number(t.battery_soc_percent) || 0;
    const battSoc = (t.battery_lfp_soc_percent != null) ? Number(t.battery_lfp_soc_percent) : roverSoc;
    const battV = Number(t.battery_voltage_v) || 0;
    const todayWh = Number(t.power_generation_today_wh) || 0;
    const fault = Number(t.fault_code) || 0;

    // Calculate relatable everyday equivalents
    if (elStoryEquivText) {
      if (todayWh >= 300) {
        const laptopHrs = (todayWh / 65).toFixed(1);
        elStoryEquivText.textContent = `Today: ~${laptopHrs}h Laptop Run (${todayWh}Wh)`;
      } else if (todayWh >= 15) {
        const phones = Math.max(1, Math.round(todayWh / 15));
        elStoryEquivText.textContent = `Today: ~${phones} Phone Charges (${todayWh}Wh)`;
      } else {
        elStoryEquivText.textContent = `Today: Harvest Started (${todayWh}Wh)`;
      }
    }

    // Check astronomical ephemeris for daylight
    let isAstronomicalDay = true;
    try {
      const ephem = getDorsetSunTimes(new Date());
      if (ephem && ephem.sunrise && ephem.sunset) {
        const now = new Date();
        const sr = new Date(ephem.sunrise);
        const ss = new Date(ephem.sunset);
        isAstronomicalDay = (now >= sr && now < ss);
      }
    } catch (_) {}

    // Format environmental snippet if weather station is reporting
    let envSnippet = '';
    if (latestWeatherSolarRad !== null && latestWeatherOutdoorTemp !== null) {
      envSnippet = ` (${Math.round(latestWeatherSolarRad)} W/m² flux • ${latestWeatherOutdoorTemp.toFixed(1)}°C)`;
    } else if (latestWeatherOutdoorTemp !== null) {
      envSnippet = ` (${latestWeatherOutdoorTemp.toFixed(1)}°C)`;
    }

    // Determine narrative state
    const bmsCutoff = Boolean(t.bms_charge_cutoff);
    if (fault !== 0) {
      elHumanStoryBanner.className = 'human-story-banner alert';
      if (elStoryIcon) elStoryIcon.textContent = '⚠️';
      if (elStoryHeadline) elStoryHeadline.textContent = `SYSTEM ALERT • CODE 0x${fault.toString(16).toUpperCase()}`;
      if (elStoryDesc) elStoryDesc.textContent = 'Hardware fault detected on the solar charge controller. Check connection wiring.';
    } else if (bmsCutoff) {
      elHumanStoryBanner.className = 'human-story-banner';
      const bTempNow = t.battery_temp_c !== undefined ? Number(t.battery_temp_c) : null;
      const sinceMs = t.bms_cutoff_since ? Date.parse(t.bms_cutoff_since) : NaN;
      const cutoffHours = Number.isFinite(sinceMs) ? Math.max(0, (Date.now() - sinceMs) / 3600000) : 0;
      const prolongedWarmRTS = cutoffHours >= 24 && bTempNow !== null && bTempNow >= 4;
      const voltMode = battV >= 13.9 ? `${battV.toFixed(1)}V OPEN-CIRCUIT BOOST` : `${battV.toFixed(1)}V BODY-DIODE DROP`;
      if (elStoryIcon) elStoryIcon.textContent = prolongedWarmRTS ? '⚠️' : '❄️';
      if (elStoryHeadline) {
        elStoryHeadline.textContent = prolongedWarmRTS
          ? `BMS CHARGE CUTOFF (COLD CORE / POSSIBLE LATCH) • ~${battSoc}% HELD (${voltMode})`
          : `BMS CHARGE CUTOFF • ~${battSoc}% HELD (${voltMode})`;
      }
      if (elStoryDesc) {
        const reason = t.bms_cutoff_reason || 'Internal LiFePO4 BMS opened its Charge MOSFET';
        if (prolongedWarmRTS) {
          elStoryDesc.textContent = `${reason}. Rover RTS (external, not internal cell temp) reads ${bTempNow}°C — the 21 kg pack inside the insulated cooler may still be below its +5°C BMS release point, or may need a physical reset once warm${envSnippet}.`;
        } else {
          const probeNote = bTempNow !== null ? ` External Rover RTS reads ${bTempNow}°C (not internal cell temp).` : '';
          elStoryDesc.textContent = `${reason}.${probeNote} Charging resumes automatically once internal cells warm above the BMS release threshold${envSnippet}.`;
        }
      }
    } else if (battV > 5 && battV <= 12.5) {
      // Critical LiFePO4 voltage reserve warning (overrides Rover's inflated lead-acid %)
      elHumanStoryBanner.className = 'human-story-banner alert';
      if (elStoryIcon) elStoryIcon.textContent = '🪫';
      if (elStoryHeadline) elStoryHeadline.textContent = `LOW LFP RESERVE • ${battV.toFixed(2)}V (~${battSoc}% EST.)`;
      if (elStoryDesc) elStoryDesc.textContent = `LiFePO4 pack is near the bottom voltage knee (${battV.toFixed(2)}V · Rover ${roverSoc}% · PV ${pvWatts}W)${envSnippet}. Non-essential loads paused until ≥13.2V.`;
    } else if (battSoc >= 95 && pvVolts >= 16 && pvWatts < 60) {
      // Tank full in daylight - charging curtailed / standby
      elHumanStoryBanner.className = 'human-story-banner';
      if (elStoryIcon) elStoryIcon.textContent = '☀️';
      if (elStoryHeadline) elStoryHeadline.textContent = 'BATTERY TANK 100% FULL • SOLAR ON STANDBY';
      if (elStoryDesc) elStoryDesc.textContent = `Everything looks great! The sun is up${envSnippet} and your 400W array is resting on standby with the battery tank topped up at 100%.`;
    } else if (battSoc >= 95 && pvWatts >= 60) {
      // Tank full, powering active loads directly from sunlight
      elHumanStoryBanner.className = 'human-story-banner charging';
      if (elStoryIcon) elStoryIcon.textContent = '⚡';
      if (elStoryHeadline) elStoryHeadline.textContent = 'POWERING APPLIANCES DIRECT FROM SUN';
      if (elStoryDesc) elStoryDesc.textContent = `Battery is full! The sun is powering your appliances directly with ${pvWatts}W of free clean energy${envSnippet}.`;
    } else if (pvWatts >= 25 && battSoc < 95) {
      // Active charging
      elHumanStoryBanner.className = 'human-story-banner charging';
      if (elStoryIcon) elStoryIcon.textContent = '⚡';
      if (elStoryHeadline) elStoryHeadline.textContent = `ACTIVELY CHARGING BATTERY (${pvWatts}W)`;
      if (elStoryDesc) elStoryDesc.textContent = `The 400W solar array is pouring ${pvWatts}W into your battery tank (currently ${battSoc}%)${envSnippet}.`;
    } else if (!isAstronomicalDay || (pvVolts < 10 && pvWatts === 0)) {
      // Night / resting (only when sun has astronomically set, or panel voltage indicates dark night)
      elHumanStoryBanner.className = 'human-story-banner night';
      if (elStoryIcon) elStoryIcon.textContent = '🌙';
      if (elStoryHeadline) elStoryHeadline.textContent = 'SUN HAS SET • RUNNING SMOOTHLY ON BATTERY';
      if (elStoryDesc) elStoryDesc.textContent = `Panels are asleep for the night${envSnippet}. Your battery has plenty of stored energy (${battSoc}%, ${battV.toFixed(1)}V).`;
    } else {
      // Daylight, but low solar / overcast
      elHumanStoryBanner.className = 'human-story-banner';
      if (elStoryIcon) elStoryIcon.textContent = '⛅';
      if (elStoryHeadline) elStoryHeadline.textContent = 'OVERCAST / LOW SUN • TRICKLE CHARGE';
      if (elStoryDesc) elStoryDesc.textContent = `Cloudy conditions outside${envSnippet}. Harvesting ${pvWatts}W of diffuse daylight into the battery.`;
    }
  }

  // =========================================================================
  // API FETCH & REAL-TIME POLLING
  // =========================================================================
  let consecutiveFetchErrors = 0;

  async function fetchStatus() {
    try {
      const resp = await fetch('/api/status');
      if (!resp.ok) {
        consecutiveFetchErrors++;
        // Tolerate transient HTTP hiccups; only mark link down after persistent failures (6 polls @ 5s = 30s)
        if (consecutiveFetchErrors >= 6) {
          updateConnectionStatus(false);
        }
        return;
      }
      const t = await resp.json();
      consecutiveFetchErrors = 0;

      // Check packet freshness (< 60 seconds)
      // Polling cadence is 15s. Over the weak BLE link to the power shed (-91 to -100 dBm),
      // transient retries or a single missed poll take 15-30s. A 60s threshold (4 missed polls)
      // prevents false-positive "LINK DOWN" alert flapping while promptly catching real drops.
      let isFresh = false;
      let syncStr = '';
      let ageSec = null;
      if (t.timestamp) {
        const syncDate = new Date(t.timestamp);
        ageSec = (Date.now() - syncDate.getTime()) / 1000;
        syncStr = syncDate.toLocaleTimeString('en-CA', { timeZone: 'America/Toronto', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
        if (ageSec < 60) {
          isFresh = true;
        }
      }
      updateConnectionStatus(isFresh, syncStr, ageSec ? Math.round(ageSec) : null);

      // Update Device Header
      if (t.device_name && elDeviceName) elDeviceName.textContent = t.device_name;
      if (t.model && elModel) elModel.textContent = t.model;
      if (elBattType) {
        const prof = t.controller_profile;
        const capAh = Number(t.battery_capacity_ah) > 0 ? Number(t.battery_capacity_ah) : 170;
        const btLower = String(t.battery_type || '').toLowerCase();
        const isUser = (prof && (prof.battery_type_code === 0 || prof.battery_type_code === 5)) ||
          btLower.includes('user') || btLower.includes('custom');
        const isLi = (prof && prof.battery_type_code === 4) || btLower.includes('lithium') || btLower.includes('lfp');
        if (isUser) {
          elBattType.textContent = `${capAh}Ah LiFePO4 · USER`;
        } else if (isLi) {
          elBattType.textContent = `${capAh}Ah LiFePO4 · LI`;
        } else if (t.battery_type) {
          elBattType.textContent = t.battery_type;
        }
      }
      if (t.charging_status && elChargingState) {
        if (t.charging_status === 'MPPT') {
          elChargingState.textContent = 'Smart Solar Active';
        } else {
          elChargingState.textContent = `${t.charging_status} Active`;
        }
      }

      if (t.rated_voltage_v && t.rated_current_a && elSystemRating) {
        elSystemRating.textContent = `${t.rated_current_a}A • ${t.rated_voltage_v}V System`;
      }

      // Update Battery Dial & Metrics (prefer stabilised resting-anchored / BMS-aware LFP SOC)
      const hasLfpSoc = t.battery_lfp_soc_percent != null;
      const roverSoc = t.battery_soc_percent || 0;
      const bmsCutoff = Boolean(t.bms_charge_cutoff);
      const socSource = t.battery_soc_source || '';
      targetSOC = hasLfpSoc ? Number(t.battery_lfp_soc_percent) : roverSoc;
      if (elGaugeSoc) {
        elGaugeSoc.innerHTML = hasLfpSoc
          ? `<span class="unit">~</span>${targetSOC}<span class="unit">%</span>`
          : `${targetSOC}<span class="unit">%</span>`;
      }

      // 170Ah @ 12.8V Nominal LiFePO4 Battery = 2,176 Wh Total Capacity (RNG-BATT-LFP-12-170)
      const bankAh = Number(t.battery_capacity_ah) > 0 ? Number(t.battery_capacity_ah) : 170;
      const bankTotalWh = Math.round(bankAh * 12.8);
      const usableWh = Math.round((targetSOC / 100.0) * bankTotalWh);

      function formatCutoffElapsed(sinceIso) {
        if (!sinceIso) return '';
        const ms = Date.now() - Date.parse(sinceIso);
        if (!Number.isFinite(ms) || ms < 60000) return '';
        const totalHrs = Math.floor(ms / 3600000);
        if (totalHrs < 1) return `${Math.max(1, Math.floor(ms / 60000))}m`;
        if (totalHrs < 24) return `${totalHrs}h`;
        const d = Math.floor(totalHrs / 24);
        const h = totalHrs % 24;
        return h > 0 ? `${d}d ${h}h` : `${d}d`;
      }
      const cutoffDurTxt = bmsCutoff ? formatCutoffElapsed(t.bms_cutoff_since) : '';

      if (elGaugeCapacitySub) {
        if (bmsCutoff) {
          const anchorTxt = t.resting_anchor_v ? `${Number(t.resting_anchor_v).toFixed(1)}V rest` : 'pre-cutoff';
          elGaugeCapacitySub.textContent = `~${usableWh.toLocaleString()} Wh Est (${bankAh}Ah) · Held (${anchorTxt} · Rover ${roverSoc}%)`;
        } else if (hasLfpSoc && socSource === 'wh_bounded_charge') {
          elGaugeCapacitySub.textContent = `~${usableWh.toLocaleString()} Wh Est (${bankAh}Ah) · Wh-Bounded (Rover ${roverSoc}%)`;
        } else if (hasLfpSoc && socSource === 'resting_ocv') {
          elGaugeCapacitySub.textContent = `~${usableWh.toLocaleString()} Wh Est (${bankAh}Ah) · Resting OCV (Rover ${roverSoc}%)`;
        } else if (hasLfpSoc) {
          elGaugeCapacitySub.textContent = `~${usableWh.toLocaleString()} Wh Est (${bankAh}Ah) · LFP Curve (Rover ${roverSoc}%)`;
        } else {
          elGaugeCapacitySub.textContent = `${usableWh.toLocaleString()} Wh Stored (${bankAh}Ah)`;
        }
      }

      if (elGaugeSub) {
        const bv = Number(t.battery_voltage_v) || 0;
        if (bmsCutoff) {
          elGaugeSub.textContent = cutoffDurTxt ? `❄️ BMS CUTOFF · ${cutoffDurTxt}` : '❄️ BMS CHARGE CUTOFF';
          elGaugeSub.style.color = '#38bdf8';
        } else if (bv > 5 && bv <= 12.4) {
          elGaugeSub.textContent = 'CRITICAL LFP RESERVE';
          elGaugeSub.style.color = '#ef4444';
        } else if (targetSOC >= 98) {
          elGaugeSub.textContent = 'FULLY CHARGED';
          elGaugeSub.style.color = '#10b981';
        } else if (targetSOC <= 20 || (bv > 5 && bv <= 12.8 && socSource !== 'wh_bounded_charge')) {
          elGaugeSub.textContent = 'LOW BATTERY RESERVE';
          elGaugeSub.style.color = '#ef4444';
        } else {
          elGaugeSub.textContent = 'NORMAL RESERVE';
          elGaugeSub.style.color = '#f59e0b';
        }
      }

      if (elBattV) {
        elBattV.innerHTML = `${(t.battery_voltage_v || 0).toFixed(1)}<span class="unit">V</span>`;
        if (bmsCutoff) {
          elBattV.title = t.bms_cutoff_reason || 'BMS Charge-FET Cutoff active (voltage reflects body-diode drop or open-circuit Boost)';
        } else if (t.resting_anchor_v) {
          elBattV.title = `Live terminal voltage (resting anchor: ${Number(t.resting_anchor_v).toFixed(1)}V)`;
        } else {
          elBattV.title = 'Live battery terminal voltage';
        }
      }
      if (elBattA) elBattA.innerHTML = `${(t.battery_current_a || 0).toFixed(2)}<span class="unit">A</span>`;
      if (elBattW) elBattW.innerHTML = `${(t.battery_power_w || 0).toFixed(1)}<span class="unit">W</span>`;

      // Battery Health & Cold-Weather Freeze Protection
      const bTemp = t.battery_temp_c !== undefined ? t.battery_temp_c : 20;
      const sinceMsFreeze = t.bms_cutoff_since ? Date.parse(t.bms_cutoff_since) : NaN;
      const cutoffHrsFreeze = Number.isFinite(sinceMsFreeze) ? Math.max(0, (Date.now() - sinceMsFreeze) / 3600000) : 0;
      const prolongedWarmFreeze = bmsCutoff && cutoffHrsFreeze >= 24 && bTemp >= 4;
      if (elBattFreezeStatus) {
        if (prolongedWarmFreeze) {
          elBattFreezeStatus.textContent = cutoffDurTxt
            ? `⚠️ BMS Cutoff · ${cutoffDurTxt} (Ext RTS ${bTemp}°C · Cold Core/Latch)`
            : `⚠️ BMS Cutoff (Ext RTS ${bTemp}°C · Check When Warm)`;
          elBattFreezeStatus.title = 'BMS Charge-FET remains open >24h while external Rover RTS reads ≥4°C. External RTS is not internal 170Ah cell core temp (cooler inertia/hysteresis or latched BMS).';
          elBattFreezeStatus.className = 'freeze-warn-tag';
        } else if (bmsCutoff) {
          elBattFreezeStatus.textContent = cutoffDurTxt
            ? `❄️ BMS Cutoff · ${cutoffDurTxt} (Ext RTS ${bTemp}°C)`
            : `❄️ BMS Charge Cutoff (Ext RTS ${bTemp}°C)`;
          elBattFreezeStatus.title = 'Internal LiFePO4 BMS Charge-FET open. Rover RTS is an external probe, not internal cell temperature.';
          elBattFreezeStatus.className = 'freeze-warn-tag';
        } else if (bTemp <= 0) {
          elBattFreezeStatus.textContent = '❄️ FREEZE LOCKOUT (≤0°C RTS)';
          elBattFreezeStatus.className = 'freeze-warn-tag';
        } else if (bTemp <= 4) {
          elBattFreezeStatus.textContent = `⚠️ Cold Caution (${bTemp}°C Ext RTS)`;
          elBattFreezeStatus.className = 'freeze-warn-tag';
        } else {
          elBattFreezeStatus.textContent = `🛡️ Freeze Safe (>0°C Ext RTS)`;
          elBattFreezeStatus.className = 'safe-freeze-tag';
        }
      }
      if (elBattHealthRating) {
        const prof = t.controller_profile;
        if (prof && prof.boost_v) {
          const modeLabel = (prof.battery_type_code === 0 || prof.battery_type_code === 5)
            ? 'USER'
            : (prof.battery_type_code === 4 ? 'LI' : (prof.battery_type || 'LFP'));
          const health = String(prof.health_status || '').toLowerCase();
          const tcTxt = prof.temp_comp_coeff != null
            ? (prof.temp_comp_coeff === 0 ? '0mV (OFF)' : `-${prof.temp_comp_coeff}mV`)
            : 'unread';
          const warnTxt = Array.isArray(prof.health_warnings) && prof.health_warnings.length
            ? ` | Warnings: ${prof.health_warnings.join('; ')}`
            : ' | Verified optimal for 170Ah LiFePO4';

          if (health === 'critical') {
            elBattHealthRating.textContent = `🚨 ROVER ${modeLabel}: UNSAFE CONFIG`;
            elBattHealthRating.style.color = '#ef4444';
          } else if (health === 'suboptimal') {
            elBattHealthRating.textContent = `⚠️ ROVER ${modeLabel}: Float ${Number(prof.float_v || 0).toFixed(1)}V`;
            elBattHealthRating.style.color = '#f59e0b';
          } else {
            elBattHealthRating.textContent = `✅ ${modeLabel} · ${bankAh}Ah LFP (${Number(prof.boost_v).toFixed(1)}/${Number(prof.float_v || 0).toFixed(1)}V)`;
            elBattHealthRating.style.color = '#10b981';
          }
          elBattHealthRating.title = `Rover 0xE002–0xE014: ${prof.battery_type}, Cap=${prof.nominal_capacity_ah || '--'}Ah, Sys=${prof.system_voltage_setting} (${prof.recognized_voltage_v}V), OVD=${Number(prof.over_voltage_v || 0).toFixed(1)}V, ChgLim=${Number(prof.charging_limit_v || 0).toFixed(1)}V, Boost=${Number(prof.boost_v).toFixed(1)}V (${prof.boost_duration_min || 0}m), Float=${Number(prof.float_v || 0).toFixed(1)}V, Eq=${prof.equalize_duration_min || 0}m/${prof.equalize_interval_days || 0}d, TempComp=${tcTxt}${warnTxt}`;
        } else {
          elBattHealthRating.textContent = `HEALTH: 100% (${bankAh}Ah LFP)`;
          elBattHealthRating.style.color = '';
        }
      }

      // Update Dual-Needle Speedometer & Solar PV Metrics
      targetPvVolts = t.pv_voltage_v || 0;
      targetPvWatts = t.pv_power_w || 0;
      targetPvAmps = t.pv_current_a || 0;
      drawSpeedometer();
      triggerNeedleAnimation();
      if (elSolarPower) elSolarPower.innerHTML = `${t.pv_power_w || 0}<span class="unit">W</span>`;
      if (elPvV) elPvV.innerHTML = `${(t.pv_voltage_v || 0).toFixed(1)}<span class="unit">V</span>`;
      if (elPvA) elPvA.innerHTML = `${(t.pv_current_a || 0).toFixed(2)}<span class="unit">A</span>`;
      if (elPowerToday) elPowerToday.innerHTML = `${t.power_generation_today_wh || 0}<span class="unit">Wh</span>`;
      
      const peakW = t.max_charging_power_today_w || 0;
      const chgAh = t.charging_ah_today || 0;
      if (elPvPeakTodayVal) elPvPeakTodayVal.innerHTML = `${peakW}<span class="unit">W</span>`;
      if (elChargingAhVal) elChargingAhVal.innerHTML = `${chgAh.toFixed(1)}<span class="unit">Ah</span>`;

      if (t.power_generation_total_kwh && elLifetimeKwh) {
        elLifetimeKwh.textContent = `${t.power_generation_total_kwh.toLocaleString()} kWh`;
      }

      // Update Voltworks 1000W Inverter & Autonomy Hub
      if (elAutonomyUsableWh) elAutonomyUsableWh.textContent = `${usableWh.toLocaleString()} Wh`;
      if (elAutonomySocSub) {
        elAutonomySocSub.textContent = `${bankAh}Ah LiFePO4 • ~${targetSOC}% Est.${bmsCutoff ? (cutoffDurTxt ? ` (BMS Cutoff ${cutoffDurTxt})` : ' (BMS Cutoff)') : ''}`;
      }

      function formatRuntime(hours) {
        if (hours <= 0) return '0 hrs';
        if (hours < 1) return `~${Math.round(hours * 60)} mins`;
        if (hours >= 48) return `~${(hours / 24).toFixed(1)} Days`;
        return `~${hours.toFixed(1)} hrs`;
      }

      // Tare consumption of the Voltworks 1000W Pure Sine Inverter (~8W idle)
      const tareW = 8;
      const starlinkH = usableWh > 0 ? (usableWh / (50 + tareW)) : 0;
      const laptopH = usableWh > 0 ? (usableWh / (45 + tareW)) : 0;
      const fridgeH = usableWh > 0 ? (usableWh / (35 + tareW)) : 0;
      const lightsH = usableWh > 0 ? (usableWh / (15 + tareW)) : 0;
      const standbyH = usableWh > 0 ? (usableWh / tareW) : 0;

      if (elRunStarlink) elRunStarlink.textContent = formatRuntime(starlinkH);
      if (elRunLaptop) elRunLaptop.textContent = formatRuntime(laptopH);
      if (elRunFridge) elRunFridge.textContent = formatRuntime(fridgeH);
      if (elRunLights) elRunLights.textContent = formatRuntime(lightsH);
      if (elRunStandby) elRunStandby.textContent = formatRuntime(standbyH);

      // Inverter Power Headroom (1000W Continuous / 2000W Surge)
      const dischargeW = Math.max(0, -(Number(t.battery_power_w) || 0));
      const headroomW = Math.max(0, 1000 - Math.round(dischargeW));
      const headroomPct = Math.min(100, Math.max(0, Math.round((headroomW / 1000) * 100)));
      if (elHeadroomText) {
        elHeadroomText.textContent = `${headroomW}W Available (${headroomPct}%)`;
      }
      if (elHeadroomBarFill) {
        elHeadroomBarFill.style.width = `${headroomPct}%`;
        if (headroomPct < 20) {
          elHeadroomBarFill.style.background = '#ef4444';
        } else if (headroomPct < 50) {
          elHeadroomBarFill.style.background = '#f59e0b';
        } else {
          elHeadroomBarFill.style.background = 'linear-gradient(90deg, #10b981, #06b6d4)';
        }
      }

      // Update Solar Potential, Curtailment & Human Story Analytics
      lastTelemetry = t;
      updateSolarPotentialAndCurtailment(
        t.pv_voltage_v,
        t.pv_power_w,
        targetSOC,
        t.max_charging_power_today_w,
        bmsCutoff
      );
      updateHumanNarrative(t);
      if (window.RenologyPowerFlow) {
        window.RenologyPowerFlow.updateTelemetry(t, isFresh);
      }

      // Update System Hardware
      if (elCtrlTemp) elCtrlTemp.textContent = `${t.controller_temp_c || 0}°C`;
      if (elBattTemp) {
        elBattTemp.textContent = `${t.battery_temp_c || 0}°C`;
        elBattTemp.title = `External Rover RTS probe (${t.battery_temp_c || 0}°C) — measures ambient near probe, NOT internal 170Ah BMS cell core temperature.`;
      }

      if (elFaultCode) {
        if (t.fault_code === 0) {
          elFaultCode.textContent = '0 (Healthy)';
          elFaultCode.className = 'stat-number normal-status';
        } else {
          elFaultCode.textContent = `Alert (0x${t.fault_code.toString(16)})`;
          elFaultCode.className = 'stat-number highlight-val';
        }
      }

      if (t.rssi && elRssi) {
        elRssi.textContent = `${t.rssi} dBm`;
      }

      // Update Live Sync Status Indicator
      const elLastUpdated = document.getElementById('lastUpdatedText');
      if (elLastUpdated && t.timestamp) {
        const d = new Date(t.timestamp);
        elLastUpdated.textContent = `Live Telemetry Synced: ${d.toLocaleTimeString()} (15s BLE loop • PV: ${(t.pv_voltage_v || 0).toFixed(1)}V)`;
      }
    } catch (err) {
      consecutiveFetchErrors++;
      if (consecutiveFetchErrors >= 6) {
        updateConnectionStatus(false);
      }
      console.warn('Status poll error:', err);
    }
  }

  async function fetchHistory(retryCount = 0) {
    try {
      const resp = await fetch('/api/history');
      if (!resp.ok) {
        if (retryCount < 3) setTimeout(() => fetchHistory(retryCount + 1), 2000);
        return;
      }
      historyData = await resp.json();

      renderHistoryTimespanChart();
      if (historyData.days_7d) {
        draw7dChart(historyData.days_7d);
      }
    } catch (err) {
      console.warn('History poll error:', err);
      if (retryCount < 3) setTimeout(() => fetchHistory(retryCount + 1), 2000);
    }
  }

  function redrawAll() {
    drawFuelGauge();
    drawSpeedometer();
    if (historyData) {
      renderHistoryTimespanChart();
      if (historyData.days_7d) draw7dChart(historyData.days_7d);
    }
  }

  // --- Dynamic Screen & Container Resizing ---
  if (window.ResizeObserver) {
    const ro = new ResizeObserver(() => {
      redrawAll();
    });
    document.querySelectorAll('.gauge-wrapper, .speedometer-wrapper, .chart-container').forEach(el => ro.observe(el));
  }

  // --- Fullscreen API ---
  if (elFullscreenBtn) {
    elFullscreenBtn.addEventListener('click', () => {
      if (!document.fullscreenElement) {
        document.documentElement.requestFullscreen().catch(err => {
          console.warn('Fullscreen error:', err);
        });
      } else {
        document.exitFullscreen();
      }
    });

    document.addEventListener('fullscreenchange', () => {
      isFullscreen = !!document.fullscreenElement;
      elFullscreenBtn.textContent = isFullscreen ? '✕ Exit' : '⛶ Fullscreen';
      setTimeout(redrawAll, 80);
    });
  }

  // Debounce canvas redraws during window resizes.
  let resizeTimer = null;
  window.addEventListener('resize', () => {
    if (resizeTimer) clearTimeout(resizeTimer);
    resizeTimer = setTimeout(redrawAll, 120);
  });

  // --- Initial Launch ---
  redrawAll();
  fetchStatus();
  fetchHistory();
  fetchWeather();

  // Polling loops aligned to the 15s BLE / 30s Cloud Run cadence (saves Cloud Run free tier & Surface Go 2 thermals).
  const STATUS_POLL_MS = 15000;
  const WEATHER_POLL_MS = 30000;
  const HISTORY_POLL_MS = 60000;
  let statusInterval = setInterval(fetchStatus, STATUS_POLL_MS);
  let weatherInterval = setInterval(fetchWeather, WEATHER_POLL_MS);
  let historyInterval = setInterval(fetchHistory, HISTORY_POLL_MS);

  // Surface Go 2 Power Optimization: Pause polling when screen is sleeping or tab is hidden
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) {
      if (statusInterval) { clearInterval(statusInterval); statusInterval = null; }
      if (weatherInterval) { clearInterval(weatherInterval); weatherInterval = null; }
      if (historyInterval) { clearInterval(historyInterval); historyInterval = null; }
    } else {
      if (!isKioskAsleep) {
        fetchStatus();
        fetchWeather();
        fetchHistory();
        if (!statusInterval) statusInterval = setInterval(fetchStatus, STATUS_POLL_MS);
        if (!weatherInterval) weatherInterval = setInterval(fetchWeather, WEATHER_POLL_MS);
        if (!historyInterval) historyInterval = setInterval(fetchHistory, HISTORY_POLL_MS);
      }
    }
  });

  // =========================================================================
  // SURFACE GO 2 FANLESS THERMAL OPTIMIZATION (DPMS SCREEN SLEEP SYNC)
  // =========================================================================
  // When the tablet display turns off (DPMS), X11 does not dispatch HTML5 visibility
  // events (document.hidden stays false). To prevent Firefox WebRender from burning
  // CPU/thermals in the dark, we sync with /api/display on localhost kiosk sessions.
  const isLocalKiosk = (window.location.hostname === 'localhost' || window.location.hostname === '127.0.0.1');
  let isKioskAsleep = false;

  function sleepKiosk() {
    if (isKioskAsleep) return;
    isKioskAsleep = true;
    document.body.classList.add('screen-asleep');
    if (needleAnimId) {
      cancelAnimationFrame(needleAnimId);
      needleAnimId = null;
    }
    if (statusInterval) { clearInterval(statusInterval); statusInterval = null; }
    if (weatherInterval) { clearInterval(weatherInterval); weatherInterval = null; }
    if (historyInterval) { clearInterval(historyInterval); historyInterval = null; }
    if (window.RenologyNotifications) window.RenologyNotifications.setAsleep(true);
    if (window.RenologyPowerFlow) window.RenologyPowerFlow.setAsleep(true);
  }

  function wakeKiosk() {
    if (!isKioskAsleep) return;
    isKioskAsleep = false;
    document.body.classList.remove('screen-asleep');
    if (!statusInterval) statusInterval = setInterval(fetchStatus, STATUS_POLL_MS);
    if (!weatherInterval) weatherInterval = setInterval(fetchWeather, WEATHER_POLL_MS);
    if (!historyInterval) historyInterval = setInterval(fetchHistory, HISTORY_POLL_MS);
    if (window.RenologyNotifications) window.RenologyNotifications.setAsleep(false);
    if (window.RenologyPowerFlow) window.RenologyPowerFlow.setAsleep(false);
    fetchStatus();
    fetchWeather();
    fetchHistory();
    triggerNeedleAnimation();
  }

  async function checkDisplayState() {
    if (!isLocalKiosk) return;
    try {
      const res = await fetch('/api/display');
      if (res.ok) {
        const info = await res.json();
        if (info.screen_asleep && !isKioskAsleep) {
          sleepKiosk();
        } else if (!info.screen_asleep && isKioskAsleep) {
          wakeKiosk();
        }
      }
    } catch (_) {}
  }

  if (isLocalKiosk) {
    // Poll display state every 3 seconds
    setInterval(checkDisplayState, 3000);

    // Instant wake on physical touchscreen tap, mouse movement, or keypress
    ['pointerdown', 'touchstart', 'mousedown', 'keydown'].forEach(evt => {
      window.addEventListener(evt, () => {
        if (isKioskAsleep) wakeKiosk();
      }, { passive: true });
    });
  }

  // --- PWA Install Prompt & Service Worker Registration ---
  let deferredInstallPrompt = null;
  const elInstallAppBtn = document.getElementById('installAppBtn');

  window.addEventListener('beforeinstallprompt', (e) => {
    if (isLocalKiosk) return;
    e.preventDefault();
    deferredInstallPrompt = e;
    if (elInstallAppBtn) {
      elInstallAppBtn.style.display = 'inline-flex';
    }
  });

  window.addEventListener('appinstalled', () => {
    deferredInstallPrompt = null;
    if (elInstallAppBtn) {
      elInstallAppBtn.style.display = 'none';
    }
  });

  if (elInstallAppBtn) {
    elInstallAppBtn.addEventListener('click', async () => {
      if (!deferredInstallPrompt) return;
      deferredInstallPrompt.prompt();
      try {
        await deferredInstallPrompt.userChoice;
      } catch (_) {}
      deferredInstallPrompt = null;
      elInstallAppBtn.style.display = 'none';
    });
  }

  if ('serviceWorker' in navigator && !isLocalKiosk) {
    window.addEventListener('load', () => {
      navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch(() => {});
    });
  }

  // Show signed-in Google Cloud IAP identity in header when served via Cloud Run IAP.
  if (!isLocalKiosk) {
    fetch('/api/health', { credentials: 'include' })
      .then(r => r.ok ? r.json() : null)
      .then(data => {
        const pill = document.getElementById('iapUserPill');
        if (pill && data && data.user) {
          pill.textContent = `🔒 ${data.user}`;
          pill.style.display = 'inline-flex';
        }
      })
      .catch(() => {});
  }

})();
