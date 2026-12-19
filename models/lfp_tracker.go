package models

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// NominalBankWh is the usable nominal energy of the 170Ah 12.8V LiFePO4 bank
	// (Renogy RNG-BATT-LFP-12-170 = 2,176 Wh).
	NominalBankWh = 2176.0

	// BatterySOCSource values surfaced on Telemetry.BatterySOCSource.
	SOCSourceRestingOCV      = "resting_ocv"
	SOCSourceWhBoundedCharge = "wh_bounded_charge"
	SOCSourceBMSCutoffHeld   = "bms_cutoff_held"
	SOCSourceLiveCurve       = "live_lfp_curve"

	// Settling and window parameters tuned for 5s–15s Rover BLE telemetry
	// with 0.1V ADC resolution.
	restingSettleDuration  = 15 * time.Minute
	restingMedianWindow    = 15 * time.Minute
	cutoffStepMaxGap       = 16 * time.Minute
	cutoffDiodeDropMinV    = 0.45
	cutoffColdTempMaxC     = 8
	cutoffOpenBoostMinV    = 13.9
	cutoffOpenBoostHoldDur = 45 * time.Second
	cutoffCollapseWindow   = 16 * time.Minute
)

type voltSample struct {
	ts time.Time
	v  float64
}

// LFPTracker maintains a stateful, physics-grounded 4S LiFePO4 State-of-Charge
// estimator and BMS Charge-FET Cutoff detector over sequential Renogy Rover
// telemetry records.
//
// Because Renogy Rover controllers lack a shunt/Coulomb counter and report
// battery voltage in coarse 0.1V steps, raw voltage lookups suffer from two
// major artefacts:
//  1. Cold BMS Charge-FET Cutoff: when the internal battery BMS opens its
//     Charge MOSFET near 0°C, nighttime resting voltage drops by one silicon
//     body-diode (~0.6V, e.g. 12.9V -> 12.3V), while daytime PV floats the
//     Rover's open-circuit output rail straight to Boost (~14.3–14.4V at 0W).
//  2. Charging surface charge: even a 3–15W daytime solar trickle raises cold
//     terminal voltage by +0.2–0.4V (12.8V -> 13.2V), falsely jumping a raw OCV
//     curve from 15% to 70% on <1% actual energy input.
//
// LFPTracker eliminates both artefacts by anchoring SOC on settled resting OCV,
// bounding daytime upward SOC gains by measured harvested Wh, and freezing SOC
// at the pre-cutoff resting anchor whenever BMS Charge-FET Cutoff is active.
type LFPTracker struct {
	mu sync.Mutex

	nominalWh float64

	hasPrev bool
	prev    Telemetry

	restingSince     time.Time
	restingSamples   []voltSample
	lowDropStreak    int
	chargeFlowStreak int

	hasAnchor     bool
	anchorSOC     int
	anchorV       float64
	anchorAt      time.Time
	anchorDay     string
	anchorWhToday int
	cumChargeWh   float64
	lastSOC       int

	bmsCutoff             bool
	bmsCutoffSince        time.Time
	bmsCutoffReason       string
	bmsCutoffDiodeV       float64
	openCircuitBoostSince time.Time
	lastOpenRailV         float64
	lastOpenRailAt        time.Time
	lastOpenRailStage     string
	realChargeTodayWh     float64
	lastDay               string
	lastWhToday           int
	floatHighSince        time.Time
}

// LFPTrackerState captures the durable resting anchor and BMS cutoff state so
// restarts across multi-day winter cutoffs preserve the original pre-cutoff
// resting voltage rather than re-anchoring on diode-dropped readings.
type LFPTrackerState struct {
	HasAnchor       bool      `json:"has_anchor"`
	AnchorSOC       int       `json:"anchor_soc"`
	AnchorV         float64   `json:"anchor_v"`
	AnchorAt        time.Time `json:"anchor_at,omitempty"`
	LastSOC         int       `json:"last_soc"`
	BMSCutoff       bool      `json:"bms_cutoff"`
	BMSCutoffSince  time.Time `json:"bms_cutoff_since,omitempty"`
	BMSCutoffReason string    `json:"bms_cutoff_reason,omitempty"`
	BMSCutoffDiodeV float64   `json:"bms_cutoff_diode_v,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// NewLFPTracker constructs a new tracker for a bank of nominalWh capacity
// (defaults to DefaultBankCapacityWh() = 2,176 Wh for the 170Ah 12.8V pack).
func NewLFPTracker(nominalWh float64) *LFPTracker {
	if nominalWh <= 0 {
		nominalWh = DefaultBankCapacityWh()
	}
	return &LFPTracker{nominalWh: nominalWh}
}

// SnapshotState returns a serialisable snapshot of durable anchor and BMS
// cutoff state for persistence in SQLite.
func (tr *LFPTracker) SnapshotState() LFPTrackerState {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	var upd time.Time
	if tr.hasPrev {
		upd = tr.prev.Timestamp
	}
	return LFPTrackerState{
		HasAnchor:       tr.hasAnchor,
		AnchorSOC:       tr.anchorSOC,
		AnchorV:         tr.anchorV,
		AnchorAt:        tr.anchorAt,
		LastSOC:         tr.lastSOC,
		BMSCutoff:       tr.bmsCutoff,
		BMSCutoffSince:  tr.bmsCutoffSince,
		BMSCutoffReason: tr.bmsCutoffReason,
		BMSCutoffDiodeV: tr.bmsCutoffDiodeV,
		UpdatedAt:       upd,
	}
}

// RestoreState hydrates the tracker from a persisted SQLite state snapshot
// before replaying newer telemetry records.
func (tr *LFPTracker) RestoreState(st LFPTrackerState) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.hasAnchor = st.HasAnchor
	tr.anchorSOC = st.AnchorSOC
	tr.anchorV = st.AnchorV
	tr.anchorAt = st.AnchorAt
	tr.lastSOC = st.LastSOC
	tr.bmsCutoff = st.BMSCutoff
	tr.bmsCutoffSince = st.BMSCutoffSince
	tr.bmsCutoffReason = st.BMSCutoffReason
	tr.bmsCutoffDiodeV = st.BMSCutoffDiodeV
}

// Observe ingests a single chronological telemetry snapshot, updates the
// tracker state, and annotates t with stabilised LiFePO4 SOC and BMS cutoff
// metadata. Non-LFP or invalid-voltage snapshots are left unmodified.
func (tr *LFPTracker) Observe(t *Telemetry) {
	if tr == nil || t == nil || !t.IsLFP() || t.BatteryVoltage <= 5.0 {
		return
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()

	ts := t.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}

	// Track daily Wh reset and incremental energy inflow in cottage local time
	// so UTC-deserialised samples never roll over early at 19:00 EST / 20:00 EDT.
	day := ts.In(lfpTorontoLoc).Format("2006-01-02")
	if tr.lastDay != "" && tr.lastDay != day {
		tr.realChargeTodayWh = 0
		tr.lastWhToday = 0
		tr.anchorDay = day
		tr.anchorWhToday = 0
	}
	if tr.lastDay == "" {
		tr.lastDay = day
		tr.anchorDay = day
		tr.anchorWhToday = t.PowerGenerationTodayWh
		tr.lastWhToday = t.PowerGenerationTodayWh
	}
	tr.lastDay = day

	// Guard against out-of-order / duplicate timestamps when computing dt.
	var rawDt, energyDt time.Duration
	if tr.hasPrev {
		rawDt = ts.Sub(tr.prev.Timestamp)
		if rawDt < 0 {
			rawDt = 0
		}
		energyDt = rawDt
		if energyDt > 15*time.Minute {
			// Cap integration across telemetry gaps (e.g. BLE reconnects or bucketed replay).
			energyDt = 15 * time.Minute
		}
	}

	// Accumulate real energy flowing into the battery.
	// Use both the Rover's cumulative daily Wh counter and trapezoidal power integration
	// so sub-1Wh trickles and 15-minute bucket replays stay accurate.
	var stepWh float64
	if t.PowerGenerationTodayWh > tr.lastWhToday {
		stepWh = float64(t.PowerGenerationTodayWh - tr.lastWhToday)
	}
	tr.lastWhToday = t.PowerGenerationTodayWh

	instW := math.Max(float64(t.PVPower), t.BatteryPower)
	if instW == 0 && t.BatteryCurrent > 0.05 {
		instW = t.BatteryVoltage * t.BatteryCurrent
	}
	if instW > 0 && energyDt > 0 {
		trapWh := instW * energyDt.Hours()
		if trapWh > stepWh {
			stepWh = trapWh
		}
	}

	isResting := isRestingSample(t)
	isActivelyFlowing := t.BatteryCurrent >= 0.15 || (t.PVPower >= 5 && t.BatteryVoltage < 14.0)
	isOpenCircuitBoost := isOpenCircuitBoostSample(t)

	// 1. Check BMS Charge-FET Cutoff exit conditions BEFORE new-cutoff detection.
	if tr.bmsCutoff {
		if isActivelyFlowing {
			tr.chargeFlowStreak++
		} else {
			tr.chargeFlowStreak = 0
		}

		cleared := false
		// (a) Real charging current resumed (2 consecutive polls, or 1 if rawDt >= 2 min in bucketed replay).
		if tr.chargeFlowStreak >= 2 || (isActivelyFlowing && rawDt >= 2*time.Minute) {
			cleared = true
		}
		// (b) Resting body-diode drop disappeared (voltage snapped back up >= 0.45V with no solar).
		// Require PV < 15V on both samples so daytime cloud dips transitioning through Deactivated
		// with active PV (e.g. 12.2V MPPT -> 13.0V Deactivated at 35.9V PV -> 14.1V Boost) do not
		// falsely clear and reset bms_cutoff_since.
		if !cleared && tr.hasPrev && isResting && isRestingSample(&tr.prev) &&
			t.PVVoltage < 15.0 && tr.prev.PVVoltage < 15.0 &&
			rawDt > 0 && rawDt <= cutoffStepMaxGap && (t.BatteryVoltage-tr.prev.BatteryVoltage) >= cutoffDiodeDropMinV {
			cleared = true
		}
		// (c) Safeguard: if terminal voltage falls well below the diode floor (< 11.8V or
		// >= 0.35V below initial diode floor while resting), it is a genuine deep discharge.
		if !cleared && isResting && (t.BatteryVoltage < 11.8 || (tr.bmsCutoffDiodeV > 0 && t.BatteryVoltage <= tr.bmsCutoffDiodeV-0.35)) {
			cleared = true
		}

		if cleared {
			tr.bmsCutoff = false
			tr.bmsCutoffSince = time.Time{}
			tr.bmsCutoffReason = ""
			tr.bmsCutoffDiodeV = 0
			tr.openCircuitBoostSince = time.Time{}
			tr.lastOpenRailV = 0
			tr.lastOpenRailAt = time.Time{}
			tr.lastOpenRailStage = ""
			tr.chargeFlowStreak = 0
			tr.restingSamples = tr.restingSamples[:0]
			tr.restingSince = time.Time{}
		}
	}

	// 2. Detect BMS Charge-FET Cutoff onset.
	if !tr.bmsCutoff {
		// Signature A: Sudden >= 0.45V nighttime/resting body-diode drop (e.g. 12.9V -> 12.3V in 15s)
		// while cold, with zero solar/charge current.
		if tr.hasPrev && isResting && rawDt > 0 && rawDt <= cutoffStepMaxGap {
			dv := tr.prev.BatteryVoltage - t.BatteryVoltage
			cold := hasTempContext(t) && t.BatteryTemperatureC <= cutoffColdTempMaxC
			if dv >= cutoffDiodeDropMinV && cold && t.BatteryVoltage >= 11.8 && t.BatteryVoltage <= 12.8 {
				tr.enterBMSCutoff(ts, t.BatteryVoltage,
					fmt.Sprintf("Cold BMS charge cutoff (−%.1fV body-diode drop to %.1fV)", dv, t.BatteryVoltage))
			}
		}

		// Signature B: Daytime open-circuit Boost mirage (>=13.9V at 0.00A / <=1W PV,
		// giving clean headroom below USER 14.2V Boost where live terminal sits at 14.1V).
		if !tr.bmsCutoff && isOpenCircuitBoost {
			if tr.openCircuitBoostSince.IsZero() {
				tr.openCircuitBoostSince = ts
			}
			heldEnough := ts.Sub(tr.openCircuitBoostSince) >= cutoffOpenBoostHoldDur || rawDt >= 2*time.Minute
			// Require either sudden jump from <13.5V at 0W OR sustained open-circuit Boost with <20Wh today.
			suddenJump := tr.hasPrev && tr.prev.BatteryVoltage < 13.5 && tr.prev.PVPower <= 1
			noRealCharge := tr.realChargeTodayWh < 20 && t.PowerGenerationTodayWh < 20
			if suddenJump || (heldEnough && noRealCharge) {
				tr.enterBMSCutoff(ts, 0,
					fmt.Sprintf("BMS charge cutoff active (open-circuit %.1fV Boost at 0W)", t.BatteryVoltage))
			}
		} else {
			tr.openCircuitBoostSince = time.Time{}
		}

		// Signature C: Collapse from recent open-circuit Boost (>=13.9V at 0W)
		// or USER-mode open-circuit Floating (>=13.3V at 0W, drop >=0.75V) down to
		// body-diode voltage (<=12.5V) within <=16 min as afternoon PV dims —
		// using a rolling peak window so two-step 30s falls (e.g. 14.3V -> 13.0V -> 12.3V)
		// are still caught cleanly.
		if !tr.bmsCutoff && !tr.lastOpenRailAt.IsZero() &&
			ts.Sub(tr.lastOpenRailAt) > 0 && ts.Sub(tr.lastOpenRailAt) <= cutoffCollapseWindow &&
			t.BatteryVoltage <= 12.5 && t.PVPower <= 1 && t.BatteryCurrent <= 0.05 {
			prevBoostCollapse := tr.lastOpenRailV >= cutoffOpenBoostMinV
			prevFloatCollapse := strings.EqualFold(tr.lastOpenRailStage, "Floating") &&
				tr.lastOpenRailV >= 13.3 && (tr.lastOpenRailV-t.BatteryVoltage) >= 0.75 &&
				tr.realChargeTodayWh < 20 && t.PowerGenerationTodayWh < 20
			if prevBoostCollapse || prevFloatCollapse {
				stage := tr.lastOpenRailStage
				if stage == "" {
					stage = "Boost"
				}
				tr.enterBMSCutoff(ts, t.BatteryVoltage,
					fmt.Sprintf("BMS charge cutoff active (%.1fV %s collapsed to %.1fV diode drop)", tr.lastOpenRailV, stage, t.BatteryVoltage))
			}
		}

		// Track recent open-circuit rail peak for Signature C; clear on real charging current.
		if isActivelyFlowing {
			tr.lastOpenRailV = 0
			tr.lastOpenRailAt = time.Time{}
			tr.lastOpenRailStage = ""
		} else if t.PVPower <= 1 && t.BatteryCurrent <= 0.05 &&
			(t.BatteryVoltage >= cutoffOpenBoostMinV || (strings.EqualFold(t.ChargingStatus, "Floating") && t.BatteryVoltage >= 13.3)) {
			tr.lastOpenRailV = t.BatteryVoltage
			tr.lastOpenRailAt = ts
			tr.lastOpenRailStage = t.ChargingStatus
		}
	} else {
		// Refresh cutoff reason and track diode floor when transitioning between daytime
		// open-circuit Boost/Floating (14.2–14.4V or 13.4V USER Float) and nighttime
		// body-diode drop (12.2–12.3V). Distinguish prolonged cutoffs (>24h) while the
		// external Rover RTS probe reads >= 4°C (insulated-cooler core hysteresis or
		// latched BMS Charge-FET) from fresh cold-weather trips.
		prolongedWarmRTS := !tr.bmsCutoffSince.IsZero() &&
			ts.Sub(tr.bmsCutoffSince) >= 24*time.Hour &&
			hasTempContext(t) && t.BatteryTemperatureC >= 4
		if isOpenCircuitBoost {
			if prolongedWarmRTS {
				tr.bmsCutoffReason = fmt.Sprintf("BMS Charge Cutoff (Cold Core Hysteresis / Possible Latch — open-circuit %.1fV Boost at 0W; ext RTS %d°C)", t.BatteryVoltage, t.BatteryTemperatureC)
			} else {
				tr.bmsCutoffReason = fmt.Sprintf("BMS charge cutoff active (open-circuit %.1fV Boost at 0W)", t.BatteryVoltage)
			}
		} else if isOpenCircuitFloatSample(t) {
			if prolongedWarmRTS {
				tr.bmsCutoffReason = fmt.Sprintf("BMS Charge Cutoff (Cold Core Hysteresis / Possible Latch — open-circuit %.1fV Floating at 0W; ext RTS %d°C)", t.BatteryVoltage, t.BatteryTemperatureC)
			} else {
				tr.bmsCutoffReason = fmt.Sprintf("BMS charge cutoff active (open-circuit %.1fV Floating at 0W)", t.BatteryVoltage)
			}
		} else if isResting && t.BatteryVoltage <= 12.8 {
			if tr.bmsCutoffDiodeV == 0 {
				tr.bmsCutoffDiodeV = t.BatteryVoltage
			}
			if prolongedWarmRTS {
				tr.bmsCutoffReason = fmt.Sprintf("BMS Charge Cutoff (Cold Core Hysteresis / Possible Latch — −%.1fV body-diode drop at %.1fV; ext RTS %d°C)",
					math.Max(0.4, tr.anchorV-t.BatteryVoltage), t.BatteryVoltage, t.BatteryTemperatureC)
			} else if tr.hasAnchor {
				tr.bmsCutoffReason = fmt.Sprintf("BMS charge cutoff (−%.1fV body-diode drop at %.1fV; pre-cutoff rest %.1fV)",
					math.Max(0.4, tr.anchorV-t.BatteryVoltage), t.BatteryVoltage, tr.anchorV)
			} else {
				tr.bmsCutoffReason = fmt.Sprintf("BMS charge cutoff (body-diode drop at %.1fV)", t.BatteryVoltage)
			}
		}
	}

	// Only count energy inflow when NOT in BMS cutoff.
	if !tr.bmsCutoff && stepWh > 0 {
		tr.realChargeTodayWh += stepWh
		tr.cumChargeWh += stepWh
	}

	// 3. Update resting OCV anchor or Wh-bounded charging SOC estimate.
	var (
		estSOC int
		source string
	)

	switch {
	case tr.bmsCutoff:
		// Freeze SOC at the last valid pre-cutoff resting anchor.
		if !tr.hasAnchor {
			// Cold-started directly inside BMS cutoff with no prior resting history:
			// if at nighttime diode voltage (~12.0–12.6V), add back ~0.6V body-diode drop;
			// if at daytime open-circuit Boost (14.3V), hold conservative unknown-mid/low estimate.
			inferredV := t.BatteryVoltage
			if isResting && inferredV <= 12.7 {
				inferredV += 0.6
			} else if isOpenCircuitBoost {
				inferredV = 12.9
			}
			tr.setAnchor(ts, inferredV, EstimateLFPSOC(inferredV), t.PowerGenerationTodayWh)
		}
		estSOC = tr.anchorSOC
		source = SOCSourceBMSCutoffHeld
		tr.lowDropStreak = 0
		tr.floatHighSince = time.Time{}

	case isResting:
		tr.floatHighSince = time.Time{}
		if tr.restingSince.IsZero() {
			tr.restingSince = ts
		}
		tr.appendRestingSample(ts, t.BatteryVoltage)
		medV := medianVoltage(tr.restingSamples)
		medSOC := EstimateLFPSOC(medV)

		if !tr.hasAnchor {
			// Seed immediately on first resting reading (e.g. startup at night).
			tr.setAnchor(ts, medV, medSOC, t.PowerGenerationTodayWh)
			estSOC = tr.anchorSOC
			source = SOCSourceRestingOCV
		} else {
			settled := ts.Sub(tr.restingSince) >= restingSettleDuration
			// Track sustained genuine discharge promptly (3 consecutive samples >= 0.2V below anchor)
			// so real heavy inverter drains aren't delayed by the 15-minute surface-charge timer.
			if t.BatteryVoltage <= tr.anchorV-0.2 {
				tr.lowDropStreak++
			} else {
				tr.lowDropStreak = 0
			}
			fastDischarge := tr.lowDropStreak >= 3 || (t.BatteryVoltage <= 12.0 && tr.lowDropStreak >= 2)

			if settled || fastDischarge {
				tr.setAnchor(ts, medV, medSOC, t.PowerGenerationTodayWh)
			} else if medSOC < tr.lastSOC && medV < tr.anchorV {
				// While settling down from daytime charging, don't hold above the resting curve.
				tr.setAnchor(ts, medV, medSOC, t.PowerGenerationTodayWh)
			}
			estSOC = tr.anchorSOC
			source = SOCSourceRestingOCV
		}

	default:
		// Active daylight / charging state (MPPT, Boost, Floating, Equalizing, or PV > 0).
		tr.restingSince = time.Time{}
		tr.restingSamples = tr.restingSamples[:0]
		tr.lowDropStreak = 0

		rawSOC := EstimateLFPSOC(t.BatteryVoltage)
		if !tr.hasAnchor {
			// Started mid-day with no prior resting anchor yet: avoid treating raw Boost
			// voltage as 100% unless genuinely floating/tapered after real harvest.
			initV := t.BatteryVoltage
			if initV > 13.3 && tr.realChargeTodayWh < 30 && strings.ToLower(t.ChargingStatus) != "floating" {
				// Apply conservative charging-voltage offset (-0.3V) until first resting anchor.
				initV -= 0.3
			}
			tr.setAnchor(ts, initV, EstimateLFPSOC(initV), t.PowerGenerationTodayWh)
		}

		// Compute Wh-bounded upward SOC ceiling from the resting anchor.
		whDelta := tr.cumChargeWh
		if t.PowerGenerationTodayWh > tr.anchorWhToday {
			if d := float64(t.PowerGenerationTodayWh - tr.anchorWhToday); d > whDelta {
				whDelta = d
			}
		}
		whGainPct := (whDelta / tr.nominalWh) * 100.0
		// Allow a modest +2% rounding allowance so small real harvest increments show cleanly,
		// while blocking 3–16W trickles (0–13 Wh = 1%) from jumping 15% -> 70%.
		maxSOC := tr.anchorSOC + int(math.Round(whGainPct))
		if whGainPct >= 0.5 {
			maxSOC += 1
		}
		if maxSOC > 100 {
			maxSOC = 100
		}

		// Genuine full-charge detection: Floating at >=13.35V (supporting USER mode
		// 13.4V Float) after real harvest/current, or sustained absorption >=13.8V
		// after real harvest >= 30 Wh confirms the bank actually reached full charge.
		isTrueFull := (strings.EqualFold(t.ChargingStatus, "Floating") && t.BatteryVoltage >= 13.35 && (tr.realChargeTodayWh >= 30 || t.BatteryCurrent > 0.05 || t.BatteryVoltage >= 13.5)) ||
			(t.BatteryVoltage >= 13.8 && tr.realChargeTodayWh >= 30 && t.BatteryCurrent > 0 && t.BatteryCurrent <= 1.5)
		if isTrueFull {
			if tr.floatHighSince.IsZero() {
				tr.floatHighSince = ts
			}
			if ts.Sub(tr.floatHighSince) >= 10*time.Minute || rawDt >= 5*time.Minute {
				maxSOC = 100
			}
		} else {
			tr.floatHighSince = time.Time{}
		}

		estSOC = rawSOC
		if estSOC > maxSOC {
			estSOC = maxSOC
		}
		// Don't drop below anchor while net charging power is entering the battery,
		// unless voltage genuinely dropped below the anchor under heavy inverter load.
		if estSOC < tr.anchorSOC && t.BatteryVoltage >= tr.anchorV-0.15 {
			estSOC = tr.anchorSOC
		}
		if estSOC < 0 {
			estSOC = 0
		}
		if estSOC > 100 {
			estSOC = 100
		}
		source = SOCSourceWhBoundedCharge
	}

	tr.lastSOC = estSOC
	prevCopy := *t
	prevCopy.Timestamp = ts
	tr.prev = prevCopy
	tr.hasPrev = true

	// Annotate the telemetry snapshot.
	socVal := estSOC
	t.BatteryLFPSOC = &socVal
	t.BatterySOCSource = source
	if t.BatteryCapacityAh <= 0 {
		t.BatteryCapacityAh = int(math.Round(tr.nominalWh / NominalPackVoltageV))
	}
	t.BMSChargeCutoff = tr.bmsCutoff
	if tr.bmsCutoff {
		t.BMSCutoffReason = tr.bmsCutoffReason
		if !tr.bmsCutoffSince.IsZero() {
			t.BMSCutoffSince = tr.bmsCutoffSince.UTC().Format(time.RFC3339)
		}
	} else {
		t.BMSCutoffReason = ""
		t.BMSCutoffSince = ""
	}
	if tr.hasAnchor {
		t.RestingAnchorV = math.Round(tr.anchorV*100) / 100
		t.RestingAnchorAt = tr.anchorAt.UTC().Format(time.RFC3339)
	}
}

func (tr *LFPTracker) enterBMSCutoff(ts time.Time, diodeV float64, reason string) {
	tr.bmsCutoff = true
	tr.bmsCutoffSince = ts
	tr.bmsCutoffReason = reason
	tr.bmsCutoffDiodeV = diodeV
	tr.chargeFlowStreak = 0
	// Ensure our resting anchor captures the pre-cutoff voltage if we had a valid previous reading.
	if !tr.hasAnchor && tr.hasPrev && tr.prev.BatteryVoltage >= 11.5 && tr.prev.BatteryVoltage <= 13.6 {
		tr.setAnchor(tr.prev.Timestamp, tr.prev.BatteryVoltage, EstimateLFPSOC(tr.prev.BatteryVoltage), tr.prev.PowerGenerationTodayWh)
	}
}

func (tr *LFPTracker) setAnchor(ts time.Time, v float64, soc int, whToday int) {
	tr.hasAnchor = true
	tr.anchorV = v
	tr.anchorSOC = soc
	tr.anchorAt = ts
	tr.anchorWhToday = whToday
	tr.cumChargeWh = 0
}

func (tr *LFPTracker) appendRestingSample(ts time.Time, v float64) {
	tr.restingSamples = append(tr.restingSamples, voltSample{ts: ts, v: v})
	cutoff := ts.Add(-restingMedianWindow)
	trim := 0
	for trim < len(tr.restingSamples)-1 && tr.restingSamples[trim].ts.Before(cutoff) {
		trim++
	}
	if trim > 0 {
		tr.restingSamples = append([]voltSample(nil), tr.restingSamples[trim:]...)
	}
	// Bound memory even under rapid sampling.
	if len(tr.restingSamples) > 240 {
		tr.restingSamples = tr.restingSamples[len(tr.restingSamples)-240:]
	}
}

func medianVoltage(samples []voltSample) float64 {
	if len(samples) == 0 {
		return 0
	}
	vals := make([]float64, len(samples))
	for i, s := range samples {
		vals[i] = s.v
	}
	sort.Float64s(vals)
	mid := len(vals) / 2
	if len(vals)%2 == 1 {
		return vals[mid]
	}
	return (vals[mid-1] + vals[mid]) / 2.0
}

func isRestingSample(t *Telemetry) bool {
	if t.PVPower > 1 || t.BatteryCurrent > 0.05 || t.BatteryPower > 1.0 {
		return false
	}
	cs := strings.ToLower(strings.TrimSpace(t.ChargingStatus))
	if cs == "" || cs == "deactivated" || cs == "standby" {
		return true
	}
	// Late afternoon / dawn when MPPT is technically active but PV < 13.5V and 0W.
	return t.PVVoltage < 13.5 && t.PVPower == 0
}

func isOpenCircuitBoostSample(t *Telemetry) bool {
	if t.BatteryVoltage < cutoffOpenBoostMinV {
		return false
	}
	if t.BatteryCurrent > 0.05 || t.PVPower > 1 {
		return false
	}
	cs := strings.ToLower(strings.TrimSpace(t.ChargingStatus))
	return (cs == "boost" || cs == "equalizing" || cs == "mppt") && t.PVVoltage >= 18.0
}

func isOpenCircuitFloatSample(t *Telemetry) bool {
	if t.BatteryVoltage < 13.2 || t.BatteryCurrent > 0.05 || t.PVPower > 1 || t.PVVoltage < 18.0 {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(t.ChargingStatus), "Floating")
}

var lfpTorontoLoc = func() *time.Location {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil || loc == nil {
		return time.UTC
	}
	return loc
}()

func hasTempContext(t *Telemetry) bool {
	return t.BatteryTemperatureC != 0 || t.ControllerTemperatureC != 0
}
