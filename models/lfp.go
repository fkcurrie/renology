package models

import (
	"math"
	"strings"
)

// lfpOCVPoint maps resting/light-load 4S 12V LiFePO4 pack voltage to true
// remaining State of Charge (%). Because Renogy Rover controllers estimate SOC
// using a lead-acid-style voltage curve, a depleted 12.3V LiFePO4 pack (~10%
// true charge) is often misreported as ~60%.
type lfpOCVPoint struct {
	v   float64
	soc float64
}

var lfp4SCurve = []lfpOCVPoint{
	{11.50, 0},
	{12.00, 5},
	{12.30, 10},
	{12.50, 12},
	{12.80, 15},
	{12.90, 20},
	{13.00, 30},
	{13.10, 40},
	{13.20, 70},
	{13.30, 90},
	{13.40, 99},
	{13.60, 100},
}

// EstimateLFPSOC returns a piecewise-linear 4S 12V LiFePO4 State of Charge (%)
// estimate from pack voltage.
func EstimateLFPSOC(voltageV float64) int {
	if voltageV <= lfp4SCurve[0].v {
		return 0
	}
	last := lfp4SCurve[len(lfp4SCurve)-1]
	if voltageV >= last.v {
		return 100
	}
	for i := 1; i < len(lfp4SCurve); i++ {
		lo := lfp4SCurve[i-1]
		hi := lfp4SCurve[i]
		if voltageV <= hi.v {
			frac := (voltageV - lo.v) / (hi.v - lo.v)
			soc := lo.soc + frac*(hi.soc-lo.soc)
			return int(math.Round(soc))
		}
	}
	return 100
}

// DefaultBatteryCapacityAh is the configured cottage LiFePO4 battery bank rating
// (Renogy RNG-BATT-LFP-12-170: 12.8V 170Ah = 2,176 Wh).
const (
	DefaultBatteryCapacityAh = 170
	NominalPackVoltageV      = 12.8
)

var configuredBankCapacityAh = DefaultBatteryCapacityAh

// SetDefaultBankCapacityAh overrides the default bank capacity (in Ah) used by
// LFPTracker and telemetry annotations (e.g. from -battery-ah CLI flag).
func SetDefaultBankCapacityAh(ah int) {
	if ah > 0 {
		configuredBankCapacityAh = ah
	}
}

// DefaultBankCapacityAh returns the currently configured bank capacity in Ah.
func DefaultBankCapacityAh() int {
	if configuredBankCapacityAh <= 0 {
		return DefaultBatteryCapacityAh
	}
	return configuredBankCapacityAh
}

// DefaultBankCapacityWh returns the usable nominal energy (Wh) for the
// configured 12.8V LiFePO4 battery bank.
func DefaultBankCapacityWh() float64 {
	return float64(DefaultBankCapacityAh()) * NominalPackVoltageV
}

// IsLFP reports whether the telemetry record represents a Lithium (LiFePO4)
// battery bank, including Renogy Rover USER (code 0 / "User (Custom)" or code 5
// / "Custom") profiles configured for LiFePO4 without lead-acid equalisation.
func (t *Telemetry) IsLFP() bool {
	if t == nil {
		return false
	}
	bt := strings.ToLower(strings.TrimSpace(t.BatteryType))
	if strings.Contains(bt, "lithium") || strings.Contains(bt, "lfp") {
		return true
	}
	isUserProfile := strings.Contains(bt, "user") || strings.Contains(bt, "custom") ||
		(t.ControllerProfile != nil && (t.ControllerProfile.BatteryTypeCode == 0 || t.ControllerProfile.BatteryTypeCode == 5))
	if isUserProfile {
		if t.ControllerProfile == nil {
			return true
		}
		// Treat USER/Custom as LiFePO4 unless equalisation is explicitly enabled
		// for lead-acid maintenance.
		return t.ControllerProfile.EqualizeDurationMin == 0
	}
	return false
}

// EffectiveBatterySOC returns the stabilised LiFePO4 SOC estimate when
// populated by LFPTracker, falling back to the direct voltage curve for
// standalone Lithium (LFP) snapshots or controller-reported BatterySOC otherwise.
func (t *Telemetry) EffectiveBatterySOC() (int, bool) {
	if t == nil {
		return 0, false
	}
	if t.IsLFP() && t.BatteryVoltage > 5.0 {
		if t.BatteryLFPSOC != nil && t.BatterySOCSource != "" {
			return *t.BatteryLFPSOC, true
		}
		return EstimateLFPSOC(t.BatteryVoltage), true
	}
	return t.BatterySOC, false
}

// PopulateLFPSOC computes and attaches BatteryLFPSOC on the telemetry snapshot
// when the bank is Lithium (LFP) and has a real voltage reading. Existing
// tracker-stabilised estimates (BatterySOCSource != "") are preserved verbatim.
func (t *Telemetry) PopulateLFPSOC() {
	if t == nil {
		return
	}
	if t.BatteryLFPSOC != nil && t.BatterySOCSource != "" {
		return
	}
	if soc, ok := t.EffectiveBatterySOC(); ok {
		v := soc
		t.BatteryLFPSOC = &v
		if t.BatterySOCSource == "" {
			t.BatterySOCSource = SOCSourceLiveCurve
		}
	}
}
