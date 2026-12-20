package storage

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"renology/models"
)

// Storage handles local persistence of Renogy telemetry records.
type Storage struct {
	mu                    sync.RWMutex
	historyMu             sync.Mutex // Serializes heavy GetHistory rebuilds without blocking Save/GetLatest
	outputDir             string
	dbPath                string
	db                    *sql.DB
	closed                bool
	jsonlPath             string
	latestPath            string
	csvPath               string
	csvHeaderSet          bool
	rfSurveyPath          string
	rfHeaderSet           bool
	cachedLatest          *models.Telemetry
	cachedHistory         *models.HistoryResponse
	cachedHistoryTime     time.Time
	cachedLongHistoryTime time.Time
	cachedDailyMap        map[string]models.DailySummaryRecord
	cachedLongPeaks       *models.PeriodPeaks
	lfpTracker            *models.LFPTracker
	lastSavedTrackerState models.LFPTrackerState
	lastSavedTrackerAt    time.Time
	lastLatestWriteAt     time.Time
	onSave                func(*models.Telemetry)
}

// NewStorage initializes storage files and SQLite database in the specified directory.
func NewStorage(dir string) (*Storage, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create storage dir: %w", err)
	}

	s := &Storage{
		outputDir:    dir,
		dbPath:       filepath.Join(dir, "renology.db"),
		jsonlPath:    filepath.Join(dir, "renology_telemetry.jsonl"),
		latestPath:   filepath.Join(dir, "latest_status.json"),
		csvPath:      filepath.Join(dir, "renology_history.csv"),
		rfSurveyPath: filepath.Join(dir, "rf_survey.csv"),
		lfpTracker:   models.NewLFPTracker(models.DefaultBankCapacityWh()),
	}

	// Initialize SQLite engine with WAL mode and tables
	if err := s.initDB(); err != nil {
		return nil, fmt.Errorf("failed to initialize sqlite database: %w", err)
	}

	// Warm up the stateful LiFePO4 tracker from the last 36h of SQLite history so
	// restarts preserve the pre-cutoff resting anchor and BMS cutoff state immediately.
	s.seedLFPTracker()

	// Check if CSV already has header
	if fi, err := os.Stat(s.csvPath); err == nil && fi.Size() > 0 {
		s.csvHeaderSet = true
	}
	if fi, err := os.Stat(s.rfSurveyPath); err == nil && fi.Size() > 0 {
		s.rfHeaderSet = true
	}

	return s, nil
}

// seedLFPTracker restores persisted tracker state (surviving multi-day BMS
// cutoffs across restarts) or scans up to 10 days of SQLite telemetry on first
// boot to reconstruct the true pre-cutoff resting anchor and BMS cutoff state.
func (s *Storage) seedLFPTracker() {
	if s.db == nil || s.lfpTracker == nil {
		return
	}
	now := time.Now()
	replayFrom := now.Add(-36 * time.Hour)
	usedPersisted := false

	if st, ok := s.loadTrackerStateSQL(); ok && !st.UpdatedAt.IsZero() && now.Sub(st.UpdatedAt) <= 30*24*time.Hour {
		s.lfpTracker.RestoreState(st)
		s.lastSavedTrackerState = st
		s.lastSavedTrackerAt = st.UpdatedAt
		replayFrom = st.UpdatedAt
		usedPersisted = true
	} else {
		// Cold start with no persisted tracker state yet: seed from 10-minute
		// sampled real rows over [now-10d, now-36h) first so multi-day BMS
		// cutoffs recover their original pre-cutoff resting voltage anchor.
		if older, err := s.queryTelemetrySeedSampled(now.Add(-10*24*time.Hour), replayFrom); err == nil {
			for i := range older {
				s.lfpTracker.Observe(&older[i])
			}
		}
	}

	records, err := s.queryTelemetryRange(replayFrom, now.Add(time.Minute))
	if err != nil {
		return
	}
	for i := range records {
		if usedPersisted && !records[i].Timestamp.After(replayFrom) {
			continue
		}
		s.lfpTracker.Observe(&records[i])
	}

	snap := s.lfpTracker.SnapshotState()
	if snap.HasAnchor || snap.BMSCutoff {
		_ = s.saveTrackerStateSQL(snap)
		s.lastSavedTrackerState = snap
		s.lastSavedTrackerAt = now
	}

	if len(records) > 0 {
		last := records[len(records)-1]
		s.cachedLatest = &last
		if last.BMSChargeCutoff && last.BatteryLFPSOC != nil {
			log.Printf("[Storage] Reconstructed active BMS Charge Cutoff (held ~%d%% from %.1fV rest; since %s; live %.1fV)",
				*last.BatteryLFPSOC, last.RestingAnchorV, last.BMSCutoffSince, last.BatteryVoltage)
		}
	}
}

func trackerStateChanged(a, b models.LFPTrackerState) bool {
	return a.HasAnchor != b.HasAnchor ||
		a.AnchorSOC != b.AnchorSOC ||
		a.AnchorV != b.AnchorV ||
		!a.AnchorAt.Equal(b.AnchorAt) ||
		a.BMSCutoff != b.BMSCutoff ||
		!a.BMSCutoffSince.Equal(b.BMSCutoffSince)
}

// Close gracefully closes the SQLite database connection and checkpoints WAL.
func (s *Storage) Close() error {
	// Acquire historyMu before mu so any in-flight GetHistory completes before closing SQLite.
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.db != nil {
		_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
		return s.db.Close()
	}
	return nil
}

// Save records a new telemetry reading to SQLite, updates latest_status.json, appends to JSONL, and appends to CSV.
func (s *Storage) Save(t *models.Telemetry) error {
	if t.Timestamp.IsZero() {
		t.Timestamp = time.Now()
	}

	s.mu.Lock()

	// Run stateful resting-anchored / BMS-cutoff-aware LFP SOC tracking before
	// updating caches, latest_status.json, and alert callbacks.
	if s.lfpTracker != nil && t.BatterySOCSource == "" {
		s.lfpTracker.Observe(t)
		snap := s.lfpTracker.SnapshotState()
		if (snap.HasAnchor || snap.BMSCutoff) &&
			(trackerStateChanged(snap, s.lastSavedTrackerState) || time.Since(s.lastSavedTrackerAt) >= 15*time.Minute) {
			if err := s.saveTrackerStateSQL(snap); err == nil {
				s.lastSavedTrackerState = snap
				s.lastSavedTrackerAt = time.Now()
			}
		}
	}

	// Update fast in-memory latest telemetry snapshot
	s.cachedLatest = t

	// 1. Insert into indexed SQLite database
	if err := s.insertTelemetrySQL(t); err != nil {
		log.Printf("[Storage] SQLite insert error: %v", err)
	}

	// 2. Append to JSON Lines
	jsonData, err := json.Marshal(t)
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("marshal telemetry error: %w", err)
	}

	f, err := os.OpenFile(s.jsonlPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("open jsonl error: %w", err)
	}
	if _, err := f.Write(append(jsonData, '\n')); err != nil {
		f.Close()
		s.mu.Unlock()
		return fmt.Errorf("write jsonl error: %w", err)
	}
	f.Close()

	// 3. Atomically update latest_status.json (throttled to at most once/min to cut NVMe rename wear).
	if s.lastLatestWriteAt.IsZero() || time.Since(s.lastLatestWriteAt) >= time.Minute {
		prettyJSON, err := json.MarshalIndent(t, "", "  ")
		if err == nil {
			tmpLatest := s.latestPath + ".tmp"
			if err := os.WriteFile(tmpLatest, prettyJSON, 0600); err == nil {
				if os.Rename(tmpLatest, s.latestPath) == nil {
					s.lastLatestWriteAt = time.Now()
				}
			}
		}
	}

	// 4. Append to CSV
	csvFile, err := os.OpenFile(s.csvPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		writer := csv.NewWriter(csvFile)
		if !s.csvHeaderSet {
			_ = writer.Write([]string{
				"timestamp", "device_name", "mac_address", "model", "battery_type",
				"rated_voltage_v", "rated_current_a",
				"battery_soc", "battery_v", "battery_a", "battery_w",
				"controller_temp_c", "battery_temp_c", "charging_status",
				"pv_v", "pv_a", "pv_w",
				"load_status", "load_v", "load_a", "load_w",
				"power_gen_today_wh", "power_gen_total_kwh", "fault_code",
			})
			s.csvHeaderSet = true
		}
		_ = writer.Write([]string{
			t.Timestamp.Format(time.RFC3339),
			t.DeviceName,
			t.MACAddress,
			t.Model,
			t.BatteryType,
			fmt.Sprintf("%d", t.RatedVoltageVolts),
			fmt.Sprintf("%d", t.RatedCurrentAmps),
			fmt.Sprintf("%d", t.BatterySOC),
			fmt.Sprintf("%.2f", t.BatteryVoltage),
			fmt.Sprintf("%.2f", t.BatteryCurrent),
			fmt.Sprintf("%.1f", t.BatteryPower),
			fmt.Sprintf("%d", t.ControllerTemperatureC),
			fmt.Sprintf("%d", t.BatteryTemperatureC),
			t.ChargingStatus,
			fmt.Sprintf("%.2f", t.PVVoltage),
			fmt.Sprintf("%.2f", t.PVCurrent),
			fmt.Sprintf("%d", t.PVPower),
			t.LoadStatus,
			fmt.Sprintf("%.2f", t.LoadVoltage),
			fmt.Sprintf("%.2f", t.LoadCurrent),
			fmt.Sprintf("%d", t.LoadPower),
			fmt.Sprintf("%d", t.PowerGenerationTodayWh),
			fmt.Sprintf("%.2f", t.PowerGenerationTotalKWh),
			fmt.Sprintf("%d", t.FaultCode),
		})
		writer.Flush()
		csvFile.Close()
	}

	onSave := s.onSave
	s.mu.Unlock()

	if onSave != nil {
		onSave(t)
	}

	return nil
}

// RecordRFMeasurement appends an RF advertisement and connection attempt log entry to SQLite and CSV.
func (s *Storage) RecordRFMeasurement(t time.Time, mac, name string, rssi int, connected bool, errStr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if t.IsZero() {
		t = time.Now()
	}

	// 1. Insert into SQLite rf_survey table
	_ = s.insertRFMeasurementSQL(t, mac, name, rssi, connected, errStr)

	f, err := os.OpenFile(s.rfSurveyPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("open rf_survey.csv error: %w", err)
	}
	defer f.Close()

	writer := csv.NewWriter(f)
	if !s.rfHeaderSet {
		_ = writer.Write([]string{
			"timestamp", "mac_address", "device_name", "rssi_dbm", "connected", "error_detail",
		})
		s.rfHeaderSet = true
	}

	connStr := "false"
	if connected {
		connStr = "true"
	}

	_ = writer.Write([]string{
		t.Format(time.RFC3339),
		mac,
		name,
		fmt.Sprintf("%d", rssi),
		connStr,
		errStr,
	})
	writer.Flush()
	return nil
}

// OutputDir returns the base output directory for data storage.
func (s *Storage) OutputDir() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.outputDir
}

// DB returns the underlying SQLite database handle for sibling packages (e.g. notifications).
func (s *Storage) DB() *sql.DB {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db
}

// SetOnSave registers a callback invoked after each telemetry record is saved.
func (s *Storage) SetOnSave(fn func(*models.Telemetry)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onSave = fn
}
