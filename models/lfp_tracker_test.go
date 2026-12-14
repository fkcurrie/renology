package models

import (
	"strings"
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

	// Real sunny harvest of 1,200 Wh (~55% of 2,176 Wh 170Ah bank) -> allows SOC to rise cleanly to 70%.
	sunny := &Telemetry{
		Timestamp:              base.Add(5 * time.Hour),
		BatteryType:            "Lithium (LFP)",
		BatterySOC:             100,
		BatteryVoltage:         13.25,
		BatteryCurrent:         12.0,
		BatteryPower:           159,
		PVVoltage:              38.0,
		PVPower:                165,
		PowerGenerationTodayWh: 1200,
		BatteryTemperatureC:    12,
		ChargingStatus:         "MPPT",
	}
	tr.Observe(sunny)
	if sunny.BatteryLFPSOC == nil || *sunny.BatteryLFPSOC < 68 {
		t.Fatalf("expected real 1,200 Wh harvest on 170Ah bank to advance SOC cleanly to >=68%%, got %v", sunny.BatteryLFPSOC)
	}
}

func TestLFPTrackerUserModeAndMultiDaySnapshotRestore(t *testing.T) {
	tr := NewLFPTracker(NominalBankWh)
	loc := time.FixedZone("EST", -5*3600)
	base := time.Date(2026, 12, 6, 5, 40, 0, 0, loc)

	zero := 0
	userProf := &ControllerChargeProfile{
		RecognizedVoltageV:  12,
		BatteryTypeCode:     5,
		BatteryType:         "Custom",
		OverVoltageV:        14.8,
		ChargingLimitV:      14.6,
		BoostV:              14.2,
		FloatV:              13.4,
		EqualizeDurationMin: 0,
		BoostDurationMin:    60,
		TempCompCoeff:       &zero,
	}
	if status, warns := userProf.EvaluateLFPHealth(); status != "optimal" || len(warns) != 0 {
		t.Fatalf("expected optimal USER LFP profile, got %s (%v)", status, warns)
	}

	// Rest at 12.9V (20%) under USER ("Custom") battery type.
	for i := 0; i < 4; i++ {
		s := &Telemetry{
			Timestamp:           base.Add(time.Duration(i*5) * time.Minute),
			MACAddress:          "60:98:66:F9:84:D6",
			BatteryType:         "Custom",
			ControllerProfile:   userProf,
			BatteryVoltage:      12.9,
			BatteryTemperatureC: 3,
			ChargingStatus:      "Deactivated",
		}
		if !s.IsLFP() {
			t.Fatalf("expected USER/Custom profile with EqualizeDuration=0 to be treated as LFP")
		}
		tr.Observe(s)
	}

	// BMS Charge-FET drops -0.6V to 12.3V -> cutoff starts.
	drop := &Telemetry{
		Timestamp:           base.Add(18 * time.Minute),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Custom",
		ControllerProfile:   userProf,
		BatteryVoltage:      12.3,
		BatteryTemperatureC: 3,
		ChargingStatus:      "Deactivated",
	}
	tr.Observe(drop)
	if !drop.BMSChargeCutoff || drop.BMSCutoffSince == "" {
		t.Fatalf("expected BMSChargeCutoff=true and BMSCutoffSince set, got %+v", drop)
	}

	// Simulate service restart 4 days later using persisted snapshot.
	snap := tr.SnapshotState()
	tr2 := NewLFPTracker(NominalBankWh)
	tr2.RestoreState(snap)

	// Nighttime 12.2V diode-dropped sample 4 days later MUST stay held at 20% (12.9V), NOT re-anchor to 12.2V (8%)!
	day4Night := &Telemetry{
		Timestamp:           base.Add(96 * time.Hour),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Custom",
		ControllerProfile:   userProf,
		BatteryVoltage:      12.2,
		BatteryTemperatureC: 4,
		ChargingStatus:      "Deactivated",
	}
	tr2.Observe(day4Night)
	if !day4Night.BMSChargeCutoff {
		t.Fatalf("expected BMS cutoff to survive 4-day restart restore")
	}
	if day4Night.BatteryLFPSOC == nil || *day4Night.BatteryLFPSOC != 20 {
		t.Fatalf("expected restored pre-cutoff anchor 20%% (12.9V), got %v (anchor %.1fV)", day4Night.BatteryLFPSOC, day4Night.RestingAnchorV)
	}

	// Daytime USER mode 13.4V Floating at 0W stays held in BMS cutoff.
	day4Float := &Telemetry{
		Timestamp:           base.Add(102 * time.Hour),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Custom",
		ControllerProfile:   userProf,
		BatteryVoltage:      13.4,
		PVVoltage:           41.0,
		PVPower:             0,
		BatteryTemperatureC: 5,
		ChargingStatus:      "Floating",
	}
	tr2.Observe(day4Float)
	if !day4Float.BMSChargeCutoff || *day4Float.BatteryLFPSOC != 20 {
		t.Fatalf("expected 13.4V open-circuit Floating at 0W to hold BMS cutoff at 20%%, got cutoff=%v soc=%v", day4Float.BMSChargeCutoff, day4Float.BatteryLFPSOC)
	}
}

func TestControllerChargeProfileEvaluateLFPHealth(t *testing.T) {
	// Current factory LI preset on cottage Rover: Float=14.4V, ChgLim=15.5V, OVD=16.0V -> suboptimal.
	zero := 0
	liProf := &ControllerChargeProfile{
		RecognizedVoltageV: 12,
		BatteryTypeCode:    4,
		BatteryType:        "Lithium (LFP)",
		OverVoltageV:       16.0,
		ChargingLimitV:     15.5,
		BoostV:             14.4,
		FloatV:             14.4,
		TempCompCoeff:      &zero,
	}
	status, warns := liProf.EvaluateLFPHealth()
	if status != "suboptimal" || len(warns) != 3 {
		t.Fatalf("expected suboptimal with 3 warnings for factory LI preset, got %s (%v)", status, warns)
	}

	// Dangerous USER mode with Temp Comp = -3 mV/°C/2V -> critical!
	negThree := 3
	badUser := &ControllerChargeProfile{
		RecognizedVoltageV: 12,
		BatteryTypeCode:    5,
		BatteryType:        "Custom",
		OverVoltageV:       14.8,
		ChargingLimitV:     14.6,
		BoostV:             14.2,
		FloatV:             13.4,
		TempCompCoeff:      &negThree,
	}
	status, warns = badUser.EvaluateLFPHealth()
	if status != "critical" || len(warns) == 0 {
		t.Fatalf("expected critical health status when TempComp != 0, got %s (%v)", status, warns)
	}
}

func TestLFPTrackerUserBoost14_0AndTwoStepSunsetCollapse(t *testing.T) {
	// 1. USER 14.2V Boost dipping to 14.0V (0.1V below 14.1V) at 0W must still trip Signature B.
	tr1 := NewLFPTracker(NominalBankWh)
	base := time.Date(2026, 12, 9, 14, 50, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		s := &Telemetry{
			Timestamp:           base.Add(time.Duration(i*20) * time.Second),
			BatteryType:         "User (Custom)",
			BatteryVoltage:      14.0,
			PVVoltage:           40.0,
			PVPower:             0,
			BatteryTemperatureC: 5,
			ChargingStatus:      "Boost",
		}
		tr1.Observe(s)
		if i == 3 && !s.BMSChargeCutoff {
			t.Fatalf("expected 14.0V open-circuit USER Boost at 0W for 60s to detect BMS cutoff")
		}
	}

	// 2. Two-step 30-second sunset collapse (matching Dec 6 15:05:57 -> 15:06:12 -> 15:06:27:
	//    14.1V Boost -> 13.0V Boost -> 12.3V MPPT) must still trip Signature C.
	tr2 := NewLFPTracker(NominalBankWh)
	sunset := time.Date(2026, 12, 6, 15, 5, 57, 0, time.UTC)
	samples := []Telemetry{
		{Timestamp: sunset, BatteryType: "User (Custom)", BatteryVoltage: 14.1, PVVoltage: 27.0, PVPower: 0, ChargingStatus: "Boost", BatteryTemperatureC: 5},
		{Timestamp: sunset.Add(15 * time.Second), BatteryType: "User (Custom)", BatteryVoltage: 13.0, PVVoltage: 16.8, PVPower: 0, ChargingStatus: "Boost", BatteryTemperatureC: 5},
		{Timestamp: sunset.Add(30 * time.Second), BatteryType: "User (Custom)", BatteryVoltage: 12.3, PVVoltage: 12.0, PVPower: 0, ChargingStatus: "MPPT", BatteryTemperatureC: 5},
	}
	for i := range samples {
		tr2.Observe(&samples[i])
	}
	if !samples[2].BMSChargeCutoff {
		t.Fatalf("expected two-step 14.1V -> 13.0V -> 12.3V sunset collapse to trigger Signature C")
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

func TestLFPTrackerProlongedWarmRTSCutoffReason(t *testing.T) {
	tr := NewLFPTracker(NominalBankWh)
	base := time.Date(2026, 12, 6, 5, 50, 0, 0, time.UTC)

	// Establish resting anchor at 12.9V then trigger body-diode drop at 12.3V.
	tr.Observe(&Telemetry{
		Timestamp: base, MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)",
		BatteryVoltage: 12.9, BatteryTemperatureC: 4, ChargingStatus: "Deactivated",
	})
	tr.Observe(&Telemetry{
		Timestamp: base.Add(15 * time.Second), MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)",
		BatteryVoltage: 12.3, BatteryTemperatureC: 4, ChargingStatus: "Deactivated",
	})

	// 48h later while external RTS reads 5°C: nighttime diode drop and daytime Boost
	// must clarify Cold Core Hysteresis / Possible Latch instead of claiming fresh cold.
	night := &Telemetry{
		Timestamp: base.Add(48 * time.Hour), MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)",
		BatteryVoltage: 12.2, BatteryTemperatureC: 5, ChargingStatus: "Deactivated",
	}
	tr.Observe(night)
	if !night.BMSChargeCutoff || !strings.Contains(night.BMSCutoffReason, "Cold Core Hysteresis / Possible Latch") {
		t.Fatalf("expected prolonged warm-RTS night cutoff reason, got %q", night.BMSCutoffReason)
	}

	dayBoost := &Telemetry{
		Timestamp: base.Add(56 * time.Hour), MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)",
		BatteryVoltage: 14.1, PVVoltage: 42.0, PVPower: 0, BatteryTemperatureC: 6, ChargingStatus: "Boost",
	}
	tr.Observe(dayBoost)
	if !dayBoost.BMSChargeCutoff || !strings.Contains(dayBoost.BMSCutoffReason, "Cold Core Hysteresis / Possible Latch") {
		t.Fatalf("expected prolonged warm-RTS daytime Boost reason, got %q", dayBoost.BMSCutoffReason)
	}
}

func TestLFPTrackerMiddayCloudDipDoesNotResetBMSCutoffSince(t *testing.T) {
	tr := NewLFPTracker(NominalBankWh)
	base := time.Date(2026, 12, 6, 5, 50, 0, 0, time.UTC)

	// Enter BMS cutoff on Dec 6 via resting body-diode drop.
	tr.Observe(&Telemetry{
		Timestamp: base, MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)",
		BatteryVoltage: 12.9, BatteryTemperatureC: 4, ChargingStatus: "Deactivated",
	})
	onset := base.Add(15 * time.Second)
	tr.Observe(&Telemetry{
		Timestamp: onset, MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)",
		BatteryVoltage: 12.3, BatteryTemperatureC: 4, ChargingStatus: "Deactivated",
	})
	expectedSince := onset.UTC().Format(time.RFC3339)

	// Reproduce Dec 13 13:21-13:23 cloud dip: 14.1V Boost -> 12.2V MPPT (PV 12.4V)
	// -> 13.0V Deactivated (PV 35.9V) -> 14.1V Boost (PV 42.3V), all at 0W / 0A.
	midday := time.Date(2026, 12, 13, 18, 21, 54, 0, time.UTC)
	seq := []Telemetry{
		{Timestamp: midday, MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)", BatteryVoltage: 14.1, PVVoltage: 41.2, PVPower: 0, BatteryTemperatureC: 5, ChargingStatus: "Boost"},
		{Timestamp: midday.Add(15 * time.Second), MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)", BatteryVoltage: 12.2, PVVoltage: 12.4, PVPower: 0, BatteryTemperatureC: 5, ChargingStatus: "MPPT"},
		{Timestamp: midday.Add(30 * time.Second), MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)", BatteryVoltage: 13.0, PVVoltage: 35.9, PVPower: 0, BatteryTemperatureC: 5, ChargingStatus: "Deactivated"},
		{Timestamp: midday.Add(45 * time.Second), MACAddress: "60:98:66:F9:84:D6", BatteryType: "User (Custom)", BatteryVoltage: 14.1, PVVoltage: 42.3, PVPower: 0, BatteryTemperatureC: 5, ChargingStatus: "Boost"},
	}
	for i := range seq {
		tr.Observe(&seq[i])
		if !seq[i].BMSChargeCutoff {
			t.Fatalf("sample %d unexpectedly cleared BMS cutoff during midday cloud dip", i)
		}
		if seq[i].BMSCutoffSince != expectedSince {
			t.Fatalf("sample %d reset BMSCutoffSince: got %q, want %q", i, seq[i].BMSCutoffSince, expectedSince)
		}
	}
}
