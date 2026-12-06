package models

import (
	"testing"
	"time"
)

func TestLFPTrackerColdBMSCutoffFullDayReplay(t *testing.T) {
	tr := NewLFPTracker(NominalBankWh)
	loc := time.FixedZone("EST", -5*3600)
	base := time.Date(2026, 12, 6, 5, 40, 0, 0, loc)

	// 1. Resting overnight at 12.9V (~20% LFP) while cold (4°C probe).
	for i := 0; i < 18; i++ {
		s := &Telemetry{
			Timestamp:           base.Add(time.Duration(i) * time.Minute),
			MACAddress:          "60:98:66:F9:84:D6",
			BatteryType:         "Lithium (LFP)",
			BatterySOC:          87,
			BatteryVoltage:      12.9,
			BatteryTemperatureC: 4,
			ChargingStatus:      "Deactivated",
		}
		tr.Observe(s)
		if s.BMSChargeCutoff {
			t.Fatalf("unexpected BMS cutoff during normal overnight rest at sample %d", i)
		}
		if s.BatteryLFPSOC == nil || *s.BatteryLFPSOC != 20 {
			t.Fatalf("expected ~20%% resting OCV, got %v", s.BatteryLFPSOC)
		}
	}

	// 2. 05:58:28 AM: sudden -0.6V body-diode drop (12.9V -> 12.3V in 15s) -> BMS Charge Cutoff!
	diodeDrop := &Telemetry{
		Timestamp:           base.Add(18*time.Minute + 15*time.Second),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          59,
		BatteryVoltage:      12.3,
		BatteryTemperatureC: 4,
		ChargingStatus:      "Deactivated",
	}
	tr.Observe(diodeDrop)
	if !diodeDrop.BMSChargeCutoff {
		t.Fatalf("expected BMSChargeCutoff=true on sudden -0.6V cold body-diode drop")
	}
	if diodeDrop.BatteryLFPSOC == nil || *diodeDrop.BatteryLFPSOC != 20 {
		t.Fatalf("expected SOC held at 20%% during body-diode drop, got %v", diodeDrop.BatteryLFPSOC)
	}
	if diodeDrop.BatterySOCSource != SOCSourceBMSCutoffHeld {
		t.Fatalf("expected source %q, got %q", SOCSourceBMSCutoffHeld, diodeDrop.BatterySOCSource)
	}

	// 3. 08:01:48 AM -> 15:05 PM: open-circuit Boost at 14.3V with 0W / 0A -> MUST stay held at 20%, NOT jump to 100%!
	boostStart := time.Date(2026, 12, 6, 8, 2, 0, 0, loc)
	for i := 0; i < 6; i++ {
		s := &Telemetry{
			Timestamp:           boostStart.Add(time.Duration(i) * time.Hour),
			MACAddress:          "60:98:66:F9:84:D6",
			BatteryType:         "Lithium (LFP)",
			BatterySOC:          100,
			BatteryVoltage:      14.3,
			BatteryCurrent:      0,
			PVVoltage:           42.0,
			PVPower:             0,
			BatteryTemperatureC: 4,
			ChargingStatus:      "Boost",
		}
		tr.Observe(s)
		if !s.BMSChargeCutoff {
			t.Fatalf("expected BMSChargeCutoff=true during 14.3V 0W Boost at hour +%d", i)
		}
		if s.BatteryLFPSOC == nil || *s.BatteryLFPSOC != 20 {
			t.Fatalf("expected SOC held at 20%% (not 100%%) during open-circuit Boost, got %v", s.BatteryLFPSOC)
		}
	}

	// 4. 15:06:27 PM: PV dims and rail collapses back 14.3V -> 12.3V -> MUST stay held at 20%, NOT plunge to 10%!
	collapse := &Telemetry{
		Timestamp:           time.Date(2026, 12, 6, 15, 6, 30, 0, loc),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          60,
		BatteryVoltage:      12.3,
		PVVoltage:           12.0,
		PVPower:             0,
		BatteryTemperatureC: 4,
		ChargingStatus:      "MPPT",
	}
	tr.Observe(collapse)
	if !collapse.BMSChargeCutoff {
		t.Fatalf("expected BMSChargeCutoff=true to persist after afternoon Boost collapse to 12.3V")
	}
	if collapse.BatteryLFPSOC == nil || *collapse.BatteryLFPSOC != 20 {
		t.Fatalf("expected SOC held at 20%% after collapse, got %v", collapse.BatteryLFPSOC)
	}

	// 5. Next warm morning: cells warm up and real charging current flows (3.5A / 48W at 13.3V) -> BMS cutoff clears!
	warmStart := time.Date(2026, 12, 7, 10, 0, 0, 0, loc)
	for i := 0; i < 2; i++ {
		s := &Telemetry{
			Timestamp:              warmStart.Add(time.Duration(i*15) * time.Second),
			MACAddress:             "60:98:66:F9:84:D6",
			BatteryType:            "Lithium (LFP)",
			BatterySOC:             95,
			BatteryVoltage:         13.3,
			BatteryCurrent:         3.5,
			BatteryPower:           46.5,
			PVVoltage:              36.0,
			PVPower:                48,
			PowerGenerationTodayWh: 10 + i*2,
			BatteryTemperatureC:    7,
			ChargingStatus:         "MPPT",
		}
		tr.Observe(s)
		if i == 1 && s.BMSChargeCutoff {
			t.Fatalf("expected BMSChargeCutoff to clear once real charging current resumed")
		}
	}
}

func TestLFPTrackerWhBoundedPreventsDaytimeTrickleSwing(t *testing.T) {
	tr := NewLFPTracker(NominalBankWh)
	base := time.Date(2026, 12, 5, 7, 0, 0, 0, time.UTC)

	// Resting overnight at 12.8V -> 15% LFP anchor.
	for i := 0; i < 4; i++ {
		s := &Telemetry{
			Timestamp:           base.Add(time.Duration(i*5) * time.Minute),
			BatteryType:         "Lithium (LFP)",
			BatterySOC:          85,
			BatteryVoltage:      12.8,
			BatteryTemperatureC: 7,
			ChargingStatus:      "Deactivated",
		}
		tr.Observe(s)
	}

	// Midday 4W trickle bumps terminal voltage to 13.2V (raw OCV curve would jump to 70%!),
	// but only 12 Wh (~1% of 1,280 Wh) was harvested.
	trickle := &Telemetry{
		Timestamp:              base.Add(4 * time.Hour),
		BatteryType:            "Lithium (LFP)",
		BatterySOC:             100,
		BatteryVoltage:         13.2,
		BatteryCurrent:         0.3,
		PVVoltage:              40.0,
		PVPower:                4,
		PowerGenerationTodayWh: 12,
		BatteryTemperatureC:    8,
		ChargingStatus:         "MPPT",
	}
	tr.Observe(trickle)
	if trickle.BMSChargeCutoff {
		t.Fatalf("did not expect BMS cutoff on normal 4W trickle")
	}
	if trickle.BatterySOCSource != SOCSourceWhBoundedCharge {
		t.Fatalf("expected source %q, got %q", SOCSourceWhBoundedCharge, trickle.BatterySOCSource)
	}
	if trickle.BatteryLFPSOC == nil || *trickle.BatteryLFPSOC > 20 {
		t.Fatalf("expected Wh-bounded SOC to stay near 15–18%% on 12 Wh trickle (not 70%%!), got %v", trickle.BatteryLFPSOC)
	}

	// Real sunny harvest of 700 Wh (~55% of 1,280 Wh) -> allows SOC to rise cleanly to 70%.
	sunny := &Telemetry{
		Timestamp:              base.Add(5 * time.Hour),
		BatteryType:            "Lithium (LFP)",
		BatterySOC:             100,
		BatteryVoltage:         13.25,
		BatteryCurrent:         12.0,
		BatteryPower:           159,
		PVVoltage:              38.0,
		PVPower:                165,
		PowerGenerationTodayWh: 700,
		BatteryTemperatureC:    12,
		ChargingStatus:         "MPPT",
	}
	tr.Observe(sunny)
	if sunny.BatteryLFPSOC == nil || *sunny.BatteryLFPSOC < 68 {
		t.Fatalf("expected real 700 Wh harvest to advance SOC cleanly to >=68%%, got %v", sunny.BatteryLFPSOC)
	}
}

func TestLFPTrackerTracksGenuineHeavyDischargeWithoutFalseCutoff(t *testing.T) {
	tr := NewLFPTracker(NominalBankWh)
	base := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)

	// Gradual overnight discharge (like Nov 30 -> Dec 1): 12.6V down to 11.4V at 16°C cabin temp.
	volts := []float64{12.6, 12.4, 12.2, 12.0, 11.8, 11.6, 11.4}
	for i, v := range volts {
		s := &Telemetry{
			Timestamp:           base.Add(time.Duration(i) * time.Hour),
			MACAddress:          "60:98:66:F9:84:D6",
			BatteryType:         "Lithium (LFP)",
			BatterySOC:          60 - i*10,
			BatteryVoltage:      v,
			BatteryTemperatureC: 16,
			ChargingStatus:      "Deactivated",
		}
		tr.Observe(s)
		if s.BMSChargeCutoff {
			t.Fatalf("did not expect false BMS cutoff during gradual warm discharge at %.1fV", v)
		}
		if i == len(volts)-1 && (s.BatteryLFPSOC == nil || *s.BatteryLFPSOC != 0) {
			t.Fatalf("expected 0%% SOC at 11.4V, got %v", s.BatteryLFPSOC)
		}
	}
}
