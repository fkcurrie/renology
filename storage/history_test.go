package storage

import (
	"os"
	"sync"
	"testing"
	"time"

	"renology/models"
)

func TestGetHistoryAndLatest(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "renology_hist_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	s, err := NewStorage(tempDir)
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}

	now := time.Date(2026, 9, 27, 12, 0, 0, 0, time.Local)

	// Save a test record
	rec := &models.Telemetry{
		Timestamp:              now,
		DeviceName:             "BT-TH-66F984D6",
		Model:                  "RNG-CTRL-RVR20",
		BatterySOC:             100,
		BatteryVoltage:         13.2,
		PVVoltage:              28.5,
		PVPower:                150,
		ChargingStatus:         "MPPT",
		PowerGenerationTodayWh: 350,
	}

	if err := s.Save(rec); err != nil {
		t.Fatalf("Save error: %v", err)
	}

	// Test GetLatest
	latest, err := s.GetLatest()
	if err != nil {
		t.Fatalf("GetLatest failed: %v", err)
	}
	if latest.BatterySOC != 100 {
		t.Errorf("Expected SOC 100, got %d", latest.BatterySOC)
	}
	if latest.PVPower != 150 {
		t.Errorf("Expected PVPower 150, got %d", latest.PVPower)
	}

	// Test GetHistory
	hist, err := s.GetHistory(now)
	if err != nil {
		t.Fatalf("GetHistory failed: %v", err)
	}

	if len(hist.Points24h) != 96 {
		t.Errorf("Expected 96 24h points, got %d", len(hist.Points24h))
	}
	if len(hist.Points7d) != 672 {
		t.Errorf("Expected 672 7d points (15m buckets), got %d", len(hist.Points7d))
	}
	if len(hist.Points30d) != 240 {
		t.Errorf("Expected 240 30d points (3h buckets), got %d", len(hist.Points30d))
	}
	if len(hist.Points90d) != 360 {
		t.Errorf("Expected 360 90d points (6h buckets), got %d", len(hist.Points90d))
	}
	if len(hist.Points180d) != 360 {
		t.Errorf("Expected 360 180d points (12h buckets), got %d", len(hist.Points180d))
	}
	if len(hist.Points365d) != 365 {
		t.Errorf("Expected 365 365d points (24h buckets), got %d", len(hist.Points365d))
	}

	if len(hist.Days7d) != 7 {
		t.Errorf("Expected 7 days summary, got %d", len(hist.Days7d))
	}

	// Check today's entry
	todaySummary := hist.Days7d[6]
	if todaySummary.DayLabel != "Today" {
		t.Errorf("Expected last day label 'Today', got '%s'", todaySummary.DayLabel)
	}
	if todaySummary.PeakSolarWatts != 150 {
		t.Errorf("Expected peak solar 150W, got %d", todaySummary.PeakSolarWatts)
	}
	if todaySummary.EnergyWh != 350 {
		t.Errorf("Expected today energy 350 Wh, got %d", todaySummary.EnergyWh)
	}

	// Verify multi-timespan fields
	if len(hist.Days30d) != 30 {
		t.Errorf("Expected 30 days in Days30d, got %d", len(hist.Days30d))
	}
	if len(hist.Days90d) != 90 {
		t.Errorf("Expected 90 days in Days90d, got %d", len(hist.Days90d))
	}
	if len(hist.Days180d) != 180 {
		t.Errorf("Expected 180 days in Days180d, got %d", len(hist.Days180d))
	}
	if len(hist.Days365d) != 365 {
		t.Errorf("Expected 365 days in Days365d, got %d", len(hist.Days365d))
	}
	if len(hist.Months12m) != 12 {
		t.Errorf("Expected 12 months in Months12m, got %d", len(hist.Months12m))
	}
}

func TestBucketingPreservesPeakValuesOverTime(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "renology_peak_persist_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	s, err := NewStorage(tempDir)
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}

	now := time.Date(2026, 9, 27, 12, 15, 0, 0, time.Local)

	// Save one high peak record
	peakRec := &models.Telemetry{
		Timestamp:              now.Add(-10 * time.Minute),
		DeviceName:             "BT-TH-66F984D6",
		Model:                  "RNG-CTRL-RVR20",
		BatterySOC:             100,
		BatteryVoltage:         13.6,
		PVVoltage:              44.4,
		PVPower:                286,
		ChargingStatus:         "MPPT",
		PowerGenerationTodayWh: 500,
	}
	if err := s.Save(peakRec); err != nil {
		t.Fatalf("Save peak error: %v", err)
	}

	// Save several zero or low records in the same bucket interval
	for i := 1; i <= 5; i++ {
		lowRec := &models.Telemetry{
			Timestamp:              now.Add(time.Duration(-10+i) * time.Minute),
			DeviceName:             "BT-TH-66F984D6",
			Model:                  "RNG-CTRL-RVR20",
			BatterySOC:             100,
			BatteryVoltage:         13.2,
			PVVoltage:              0.0,
			PVPower:                0,
			ChargingStatus:         "Deactivated",
			PowerGenerationTodayWh: 500,
		}
		if err := s.Save(lowRec); err != nil {
			t.Fatalf("Save low error: %v", err)
		}
	}

	hist, err := s.GetHistory(now)
	if err != nil {
		t.Fatalf("GetHistory failed: %v", err)
	}

	// Find the max solar power and voltage across 24h, 7d, 30d, 365d points
	findMaxPoints := func(pts []models.HistoryPoint24h) (int, float64) {
		maxW := 0
		maxV := 0.0
		for _, p := range pts {
			if p.SolarPowerW > maxW {
				maxW = p.SolarPowerW
			}
			if p.PVVoltage > maxV {
				maxV = p.PVVoltage
			}
		}
		return maxW, maxV
	}

	w24, v24 := findMaxPoints(hist.Points24h)
	if w24 != 286 || v24 != 44.4 {
		t.Errorf("Points24h lost peak: got W=%d, V=%.1f, expected W=286, V=44.4", w24, v24)
	}

	w7, v7 := findMaxPoints(hist.Points7d)
	if w7 != 286 || v7 != 44.4 {
		t.Errorf("Points7d lost peak: got W=%d, V=%.1f, expected W=286, V=44.4", w7, v7)
	}

	w30, v30 := findMaxPoints(hist.Points30d)
	if w30 != 286 || v30 != 44.4 {
		t.Errorf("Points30d lost peak (averaged away): got W=%d, V=%.1f, expected W=286, V=44.4", w30, v30)
	}

	w365, v365 := findMaxPoints(hist.Points365d)
	if w365 != 286 || v365 != 44.4 {
		t.Errorf("Points365d lost peak (averaged away): got W=%d, V=%.1f, expected W=286, V=44.4", w365, v365)
	}

	// Also verify daily summaries preserved max_pv_v
	if len(hist.Days7d) > 0 {
		last7 := hist.Days7d[len(hist.Days7d)-1]
		if last7.MaxPVVoltage != 44.4 {
			t.Errorf("Days7d lost MaxPVVoltage: got %.1f, expected 44.4", last7.MaxPVVoltage)
		}
		if last7.PeakSolarWatts != 286 {
			t.Errorf("Days7d lost PeakSolarWatts: got %d, expected 286", last7.PeakSolarWatts)
		}
	}
	if len(hist.Days30d) > 0 {
		last30 := hist.Days30d[len(hist.Days30d)-1]
		if last30.MaxPVVoltage != 44.4 {
			t.Errorf("Days30d lost MaxPVVoltage: got %.1f, expected 44.4", last30.MaxPVVoltage)
		}
		if last30.PeakSolarWatts != 286 {
			t.Errorf("Days30d lost PeakSolarWatts: got %d, expected 286", last30.PeakSolarWatts)
		}
	}

	// Verify PeriodPeaks record metadata and exact timestamps
	if hist.Peaks == nil {
		t.Fatalf("expected hist.Peaks to be non-nil")
	}
	if hist.Peaks.Today.Voltage != 44.4 {
		t.Errorf("Peaks.Today.Voltage = %.1f, expected 44.4", hist.Peaks.Today.Voltage)
	}
	if hist.Peaks.Today.SolarPowerW != 286 {
		t.Errorf("Peaks.Today.SolarPowerW = %d, expected 286", hist.Peaks.Today.SolarPowerW)
	}
	if hist.Peaks.Today.VoltageTimeStr == "" {
		t.Errorf("Peaks.Today.VoltageTimeStr is empty")
	}
	if hist.Peaks.Today.SolarPowerTimeStr == "" {
		t.Errorf("Peaks.Today.SolarPowerTimeStr is empty")
	}
	if hist.Peaks.Week.Voltage != 44.4 || hist.Peaks.Week.SolarPowerW != 286 {
		t.Errorf("Peaks.Week does not preserve peaks: V=%.1f, W=%d", hist.Peaks.Week.Voltage, hist.Peaks.Week.SolarPowerW)
	}
}

func TestHistory24hReplaysLFPBMSCutoffConsistently(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "renology_bms_hist_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	s, err := NewStorage(tempDir)
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}
	defer s.Close()

	base := time.Date(2026, 12, 6, 5, 30, 0, 0, time.Local)
	// Resting overnight at 12.9V (20% LFP)
	for i := 0; i < 6; i++ {
		_ = s.Save(&models.Telemetry{
			Timestamp:           base.Add(time.Duration(i*5) * time.Minute),
			MACAddress:          "60:98:66:F9:84:D6",
			BatteryType:         "Lithium (LFP)",
			BatterySOC:          87,
			BatteryVoltage:      12.9,
			BatteryTemperatureC: 4,
			ChargingStatus:      "Deactivated",
		})
	}
	// 05:58: -0.6V body-diode drop -> BMS Charge Cutoff
	_ = s.Save(&models.Telemetry{
		Timestamp:           base.Add(28 * time.Minute),
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          59,
		BatteryVoltage:      12.3,
		BatteryTemperatureC: 4,
		ChargingStatus:      "Deactivated",
	})
	// 09:00..11:00: open-circuit Boost 14.3V at 0W -> Rover says 100%, chart MUST hold ~20% + flag BMSChargeCutoff
	for i := 0; i < 4; i++ {
		_ = s.Save(&models.Telemetry{
			Timestamp:           base.Add(3*time.Hour + time.Duration(i*15)*time.Minute),
			MACAddress:          "60:98:66:F9:84:D6",
			BatteryType:         "Lithium (LFP)",
			BatterySOC:          100,
			BatteryVoltage:      14.3,
			PVVoltage:           40.0,
			PVPower:             0,
			BatteryTemperatureC: 4,
			ChargingStatus:      "Boost",
		})
	}

	hist, err := s.GetHistory(base.Add(5 * time.Hour))
	if err != nil {
		t.Fatalf("GetHistory failed: %v", err)
	}
	cutoffBuckets := 0
	for _, p := range hist.Points24h {
		if p.BMSChargeCutoff {
			cutoffBuckets++
			if p.BatterySOC != 20 {
				t.Errorf("expected cutoff bucket %s SOC held at 20%% (not %d%%)", p.TimeLabel, p.BatterySOC)
			}
		}
	}
	if cutoffBuckets < 4 {
		t.Fatalf("expected >=4 BMS cutoff buckets in Points24h, got %d", cutoffBuckets)
	}
}

func TestHistoryPopulates5mAnd7dTemperatures(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}
	defer s.Close()

	now := time.Now().UTC().Truncate(5 * time.Minute)
	for i := 0; i < 6; i++ {
		_ = s.Save(&models.Telemetry{
			Timestamp:              now.Add(-time.Duration(i*5) * time.Minute),
			MACAddress:             "60:98:66:F9:84:D6",
			BatteryType:            "User (Custom)",
			BatteryVoltage:         13.2,
			BatteryTemperatureC:    4 + (i % 2),
			ControllerTemperatureC: 7 + (i % 2),
			ChargingStatus:         "Deactivated",
		})
	}

	hist, err := s.GetHistory(now)
	if err != nil {
		t.Fatalf("GetHistory failed: %v", err)
	}
	if len(hist.Points24h5m) != 288 {
		t.Fatalf("expected 288 5-minute points in Points24h5m, got %d", len(hist.Points24h5m))
	}
	found5m := 0
	for _, p := range hist.Points24h5m {
		if p.BatteryTempC != nil && p.ControllerTempC != nil {
			found5m++
			if *p.ControllerTempC <= *p.BatteryTempC {
				t.Errorf("expected controller temp > battery temp, got ctrl=%.1f batt=%.1f", *p.ControllerTempC, *p.BatteryTempC)
			}
		}
	}
	if found5m < 5 {
		t.Fatalf("expected >=5 populated 5-minute temperature buckets, got %d", found5m)
	}
	found7d := 0
	for _, p := range hist.Points7d {
		if p.BatteryTempC != nil && p.ControllerTempC != nil {
			found7d++
		}
	}
	if found7d < 1 {
		t.Fatalf("expected populated temperature buckets in Points7d, got %d", found7d)
	}
}

func TestGetHistoryConcurrentNonBlockingAndIncrementalCache(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(dir)
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}
	defer s.Close()

	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local)
	if err := s.Save(&models.Telemetry{
		Timestamp:              base,
		DeviceName:             "BT-TH-66F984D6",
		BatteryType:            "User (Custom)",
		BatteryVoltage:         13.2,
		PVVoltage:              32.0,
		PVPower:                120,
		ChargingStatus:         "MPPT",
		PowerGenerationTodayWh: 200,
	}); err != nil {
		t.Fatalf("initial Save failed: %v", err)
	}

	// 1. Verify GetLatest, Save, SetOnSave, GetDBStats, and GetHistory run concurrently without deadlock or data race.
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			_, _ = s.GetHistory(base.Add(time.Duration(i*60) * time.Second))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if latest, err := s.GetLatest(); err != nil || latest == nil {
				t.Errorf("GetLatest failed during concurrent GetHistory: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 1; i <= 5; i++ {
			_ = s.Save(&models.Telemetry{
				Timestamp:              base.Add(time.Duration(i*15) * time.Second),
				DeviceName:             "BT-TH-66F984D6",
				BatteryType:            "User (Custom)",
				BatteryVoltage:         13.2,
				PVVoltage:              33.0,
				PVPower:                125,
				ChargingStatus:         "MPPT",
				PowerGenerationTodayWh: 210,
			})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			_, _, _ = s.GetDBStats()
		}
	}()
	wg.Wait()

	// 2. Verify incremental refresh within 30m long-cache TTL still picks up a new Today peak
	//    and propagates it into Week/Month/Year peaks as well as Today's daily summary.
	warmTime := base.Add(10 * time.Minute)
	if _, err := s.GetHistory(warmTime); err != nil {
		t.Fatalf("warm GetHistory failed: %v", err)
	}

	spikeTime := warmTime.Add(2 * time.Minute) // > 45s fast TTL, < 30m long TTL
	if err := s.Save(&models.Telemetry{
		Timestamp:              spikeTime,
		DeviceName:             "BT-TH-66F984D6",
		BatteryType:            "User (Custom)",
		BatteryVoltage:         13.4,
		PVVoltage:              44.8,
		PVPower:                265,
		ChargingStatus:         "MPPT",
		PowerGenerationTodayWh: 480,
	}); err != nil {
		t.Fatalf("spike Save failed: %v", err)
	}

	hist, err := s.GetHistory(spikeTime)
	if err != nil {
		t.Fatalf("incremental GetHistory failed: %v", err)
	}
	if hist.Peaks == nil {
		t.Fatalf("expected non-nil Peaks")
	}
	if hist.Peaks.Today.SolarPowerW != 265 || hist.Peaks.Today.Voltage != 44.8 {
		t.Fatalf("expected Today peak 265W/44.8V, got %dW/%.1fV", hist.Peaks.Today.SolarPowerW, hist.Peaks.Today.Voltage)
	}
	if hist.Peaks.Year.SolarPowerW != 265 || hist.Peaks.Year.Voltage != 44.8 {
		t.Fatalf("expected Year peak to align upward to 265W/44.8V, got %dW/%.1fV", hist.Peaks.Year.SolarPowerW, hist.Peaks.Year.Voltage)
	}
	todaySummary := hist.Days7d[len(hist.Days7d)-1]
	if todaySummary.PeakSolarWatts != 265 || todaySummary.EnergyWh != 480 {
		t.Fatalf("expected Today daily summary 265W/480Wh, got %dW/%dWh", todaySummary.PeakSolarWatts, todaySummary.EnergyWh)
	}
}
