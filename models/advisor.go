package models

import (
	"math"
	"strings"
	"time"
)

// AdvisorCameraPolicy provides bounded, fail-safe load-scaling guidance that
// companion cottage camera daemons (such as anran-beemonitor) can consume to
// match snapshot, panorama, and inspection cadence to the forecasted solar
// energy budget without weakening local hard safety floors.
type AdvisorCameraPolicy struct {
	SnapshotIntervalMin int  `json:"snapshot_interval_min"`
	AllowPanorama       bool `json:"allow_panorama"`
	AllowInspection     bool `json:"allow_inspection"`
	AllowNightWatch     bool `json:"allow_night_watch"`
	AllowBeeMonitor     bool `json:"allow_bee_monitor"`
}

// ForecastBlock summarises one 3-hour slice of the upcoming 48-hour Dorset, ON
// Open-Meteo solar and temperature forecast.
type ForecastBlock struct {
	StartLocal       string  `json:"start_local"`
	TempC            float64 `json:"temp_c"`
	CloudCoverPct    float64 `json:"cloud_cover_pct"`
	ShortwaveWM2     float64 `json:"shortwave_wm2"`
	SnowfallCM       float64 `json:"snowfall_cm"`
	PrecipProbPct    float64 `json:"precip_prob_pct"`
	ExpectedHarvestW float64 `json:"expected_harvest_w"`
}

// SolarForecastSummary aggregates 24h and 48h solar/temperature expectations
// for Dorset, Ontario (45.2414 N, 78.8944 W).
type SolarForecastSummary struct {
	FetchedAt         time.Time       `json:"fetched_at"`
	Source            string          `json:"source"`
	Location          string          `json:"location"`
	Next24hMinTempC   float64         `json:"next_24h_min_temp_c"`
	Next24hMaxTempC   float64         `json:"next_24h_max_temp_c"`
	Next24hAvgCloud   float64         `json:"next_24h_avg_cloud_pct"`
	Next24hPeakWM2    float64         `json:"next_24h_peak_wm2"`
	Next24hSnowCM     float64         `json:"next_24h_snowfall_cm"`
	Next24hExpectedWh float64         `json:"next_24h_expected_wh"`
	Next48hExpectedWh float64         `json:"next_48h_expected_wh"`
	NextSunnyWindow   string          `json:"next_sunny_window,omitempty"`
	Blocks            []ForecastBlock `json:"blocks,omitempty"`
}

// EnergyAdvisorReport is the hourly strategic energy briefing produced by
// Gemini 4.0 (with deterministic offline fallback) combining Rover 20A LFP
// telemetry, Ecowitt weather, Driveway panel scan, and 48h solar forecast.
type EnergyAdvisorReport struct {
	GeneratedAt       time.Time             `json:"generated_at"`
	NextRunAt         time.Time             `json:"next_run_at,omitempty"`
	PowerMode         string                `json:"power_mode"` // SURPLUS | NORMAL | CONSERVE | SURVIVAL
	Confidence        string                `json:"confidence"` // high | medium | low
	Model             string                `json:"model"`
	ThinkingLevel     string                `json:"thinking_level,omitempty"`
	PromptTokens      int                   `json:"prompt_tokens,omitempty"`
	OutputTokens      int                   `json:"output_tokens,omitempty"`
	ThoughtsTokens    int                   `json:"thoughts_tokens,omitempty"`
	DurationMs        int64                 `json:"duration_ms,omitempty"`
	EstRunwayHours    float64               `json:"est_runway_hours"`
	BMSUnlockEstimate string                `json:"bms_unlock_estimate,omitempty"`
	ExpectedHarvestWh float64               `json:"expected_harvest_24h_wh"`
	Headline          string                `json:"headline"`
	Diagnosis         string                `json:"diagnosis"`
	AnomalyDetected   bool                  `json:"anomaly_detected"`
	AnomalySummary    string                `json:"anomaly_summary,omitempty"`
	Recommendations   []string              `json:"recommendations"`
	CameraPolicy      AdvisorCameraPolicy   `json:"camera_policy"`
	ForecastSummary   *SolarForecastSummary `json:"forecast_summary,omitempty"`
	Source            string                `json:"source"` // "gemini" | "fallback"
}

// DefaultCameraPolicyForMode returns safe, bounded camera load-scaling
// parameters for a canonical PowerMode.
func DefaultCameraPolicyForMode(mode string) AdvisorCameraPolicy {
	switch strings.ToUpper(strings.TrimSpace(mode)) {
	case "SURPLUS":
		return AdvisorCameraPolicy{
			SnapshotIntervalMin: 10,
			AllowPanorama:       true,
			AllowInspection:     true,
			AllowNightWatch:     true,
			AllowBeeMonitor:     true,
		}
	case "NORMAL":
		return AdvisorCameraPolicy{
			SnapshotIntervalMin: 15,
			AllowPanorama:       true,
			AllowInspection:     true,
			AllowNightWatch:     true,
			AllowBeeMonitor:     true,
		}
	case "CONSERVE":
		return AdvisorCameraPolicy{
			SnapshotIntervalMin: 30,
			AllowPanorama:       false,
			AllowInspection:     true,
			AllowNightWatch:     false,
			AllowBeeMonitor:     false,
		}
	default: // SURVIVAL
		return AdvisorCameraPolicy{
			SnapshotIntervalMin: 60,
			AllowPanorama:       false,
			AllowInspection:     false,
			AllowNightWatch:     false,
			AllowBeeMonitor:     false,
		}
	}
}

// NormalizeAdvisorReport canonicalises PowerMode, Confidence, numeric bounds,
// and safe CameraPolicy limits on any Gemini or fallback advisor output.
func NormalizeAdvisorReport(r *EnergyAdvisorReport) {
	if r == nil {
		return
	}
	mode := strings.ToUpper(strings.TrimSpace(r.PowerMode))
	switch mode {
	case "SURPLUS", "NORMAL", "CONSERVE", "SURVIVAL":
		r.PowerMode = mode
	default:
		r.PowerMode = "NORMAL"
	}

	conf := strings.ToLower(strings.TrimSpace(r.Confidence))
	switch conf {
	case "high", "medium", "low":
		r.Confidence = conf
	default:
		r.Confidence = "medium"
	}

	if math.IsNaN(r.EstRunwayHours) || math.IsInf(r.EstRunwayHours, 0) || r.EstRunwayHours < 0 {
		r.EstRunwayHours = 0
	}
	if r.EstRunwayHours > 720 {
		r.EstRunwayHours = 720
	}
	r.EstRunwayHours = math.Round(r.EstRunwayHours*10) / 10

	if math.IsNaN(r.ExpectedHarvestWh) || math.IsInf(r.ExpectedHarvestWh, 0) || r.ExpectedHarvestWh < 0 {
		r.ExpectedHarvestWh = 0
	}
	r.ExpectedHarvestWh = math.Round(r.ExpectedHarvestWh)

	r.Headline = strings.TrimSpace(r.Headline)
	r.Diagnosis = strings.TrimSpace(r.Diagnosis)
	r.BMSUnlockEstimate = strings.TrimSpace(r.BMSUnlockEstimate)
	r.AnomalySummary = strings.TrimSpace(r.AnomalySummary)

	cleanRecs := make([]string, 0, len(r.Recommendations))
	for _, rec := range r.Recommendations {
		rec = strings.TrimSpace(rec)
		if rec != "" && len(cleanRecs) < 4 {
			cleanRecs = append(cleanRecs, rec)
		}
	}
	r.Recommendations = cleanRecs

	// Clamp CameraPolicy safely against the selected PowerMode floor.
	defPol := DefaultCameraPolicyForMode(r.PowerMode)
	if r.CameraPolicy.SnapshotIntervalMin <= 0 {
		r.CameraPolicy = defPol
	} else {
		if r.CameraPolicy.SnapshotIntervalMin < 10 {
			r.CameraPolicy.SnapshotIntervalMin = 10
		}
		if r.CameraPolicy.SnapshotIntervalMin > 60 {
			r.CameraPolicy.SnapshotIntervalMin = 60
		}
		if r.PowerMode == "SURVIVAL" {
			r.CameraPolicy.AllowPanorama = false
			r.CameraPolicy.AllowInspection = false
			r.CameraPolicy.AllowNightWatch = false
			r.CameraPolicy.AllowBeeMonitor = false
			if r.CameraPolicy.SnapshotIntervalMin < 45 {
				r.CameraPolicy.SnapshotIntervalMin = 60
			}
		} else if r.PowerMode == "CONSERVE" {
			r.CameraPolicy.AllowPanorama = false
			r.CameraPolicy.AllowNightWatch = false
			r.CameraPolicy.AllowBeeMonitor = false
			if r.CameraPolicy.SnapshotIntervalMin < 20 {
				r.CameraPolicy.SnapshotIntervalMin = 30
			}
		}
	}
}
