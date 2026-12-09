package storage

import (
	"testing"
	"time"

	"renology/models"
)

func TestStoragePersistsMultiDayBMSCutoffAnchorAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s1, err := NewStorage(dir)
	if err != nil {
		t.Fatalf("NewStorage(1) failed: %v", err)
	}

	base := time.Now().UTC().Add(-96 * time.Hour).Truncate(time.Minute)
	// Day 1 05:40: resting overnight at 12.9V (~20% LFP).
	for i := 0; i < 4; i++ {
		if err := s1.Save(&models.Telemetry{
			Timestamp:           base.Add(time.Duration(i*5) * time.Minute),
			MACAddress:          "60:98:66:F9:84:D6",
			BatteryType:         "Lithium (LFP)",
			BatterySOC:          87,
			BatteryVoltage:      12.9,
			BatteryTemperatureC: 4,
			ChargingStatus:      "Deactivated",
		}); err != nil {
			t.Fatalf("Save rest sample failed: %v", err)
		}
	}
	// Sudden -0.6V body-diode drop -> BMS Charge Cutoff starts (anchor held at 12.9V / 20%).
	if err := s1.Save(&models.Telemetry{
		Timestamp:           base.Add(18 * time.Minute),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          59,
		BatteryVoltage:      12.3,
		BatteryTemperatureC: 4,
		ChargingStatus:      "Deactivated",
	}); err != nil {
		t.Fatalf("Save drop sample failed: %v", err)
	}
	// Simulate 4 days of ongoing cutoff, saving a fresh diode-dropped night sample now.
	nowNight := time.Now().UTC().Add(-5 * time.Minute)
	if err := s1.Save(&models.Telemetry{
		Timestamp:           nowNight,
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          58,
		BatteryVoltage:      12.2,
		BatteryTemperatureC: 4,
		ChargingStatus:      "Deactivated",
	}); err != nil {
		t.Fatalf("Save day-4 night sample failed: %v", err)
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("Close(1) failed: %v", err)
	}

	// Restart Storage (new instance) -> MUST restore 12.9V / 20% anchor and NOT drift to 12.2V / 8%!
	s2, err := NewStorage(dir)
	if err != nil {
		t.Fatalf("NewStorage(2) failed: %v", err)
	}
	defer s2.Close()

	live := &models.Telemetry{
		Timestamp:           time.Now().UTC(),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          100,
		BatteryVoltage:      14.3,
		PVVoltage:           42.0,
		PVPower:             0,
		BatteryTemperatureC: 5,
		ChargingStatus:      "Boost",
	}
	if err := s2.Save(live); err != nil {
		t.Fatalf("Save after restart failed: %v", err)
	}
	if !live.BMSChargeCutoff {
		t.Fatalf("expected BMSChargeCutoff=true after restart")
	}
	if live.BatteryLFPSOC == nil || *live.BatteryLFPSOC != 20 {
		t.Fatalf("expected restored 20%% pre-cutoff anchor (not 8%%), got %v (anchor %.1fV)", live.BatteryLFPSOC, live.RestingAnchorV)
	}
	if live.BMSCutoffSince == "" {
		t.Fatalf("expected BMSCutoffSince preserved across restart")
	}
}
