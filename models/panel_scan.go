package models

import "time"

// HourlySolarProfile aggregates historical solar generation and irradiance for a
// single local clock hour (0..23) in Dorset, Ontario.
type HourlySolarProfile struct {
	Hour        int     `json:"hour"`
	Days        int     `json:"days"`
	AvgPVW      float64 `json:"avg_pv_w"`
	MaxPVW      float64 `json:"max_pv_w"`
	AvgPVV      float64 `json:"avg_pv_v"`
	AvgSolarWM2 float64 `json:"avg_solar_wm2"`
	MaxSolarWM2 float64 `json:"max_solar_wm2"`
}

// SolarWindowsResponse describes today's dynamically learned daylight peak-sun
// and low-sun reference scan windows derived from rolling historical telemetry.
type SolarWindowsResponse struct {
	Location      string               `json:"location"`
	Date          string               `json:"date"`
	LookbackDays  int                  `json:"lookback_days"`
	SunriseTime   string               `json:"sunrise_time"`
	SunsetTime    string               `json:"sunset_time"`
	DayLength     string               `json:"day_length"`
	PeakSunHour   int                  `json:"peak_sun_hour"`
	PeakSunTime   string               `json:"peak_sun_time"`
	PeakSunAvgW   float64              `json:"peak_sun_avg_w"`
	PeakSunMaxW   float64              `json:"peak_sun_max_w"`
	PeakSunSource string               `json:"peak_sun_source"`
	LowSunHour    int                  `json:"low_sun_hour"`
	LowSunTime    string               `json:"low_sun_time"`
	LowSunAvgW    float64              `json:"low_sun_avg_w"`
	LowSunAvgRad  float64              `json:"low_sun_avg_wm2"`
	LowSunSource  string               `json:"low_sun_source"`
	Hourly        []HourlySolarProfile `json:"hourly,omitempty"`
	ComputedAt    time.Time            `json:"computed_at"`
}

// PanelScanReport captures both live camera-lease progress ("scanning") and the
// latest completed Gemini 4.0 Vision solar-panel obstruction inspection.
type PanelScanReport struct {
	State              string     `json:"state" firestore:"state"` // idle, scanning, completed, error
	CameraID           string     `json:"camera_id,omitempty" firestore:"camera_id,omitempty"`
	CameraName         string     `json:"camera_name,omitempty" firestore:"camera_name,omitempty"`
	LeaseHolder        string     `json:"lease_holder,omitempty" firestore:"lease_holder,omitempty"`
	LeaseExpiresAt     *time.Time `json:"lease_expires_at,omitempty" firestore:"lease_expires_at,omitempty"`
	ScanID             string     `json:"scan_id,omitempty" firestore:"scan_id,omitempty"`
	Date               string     `json:"date,omitempty" firestore:"date,omitempty"`
	WindowType         string     `json:"window_type,omitempty" firestore:"window_type,omitempty"` // peak_sun, low_sun, anomaly, manual
	ScannedAt          time.Time  `json:"scanned_at,omitempty" firestore:"scanned_at,omitempty"`
	Obstructed         bool       `json:"obstructed" firestore:"obstructed"`
	Condition          string     `json:"condition,omitempty" firestore:"condition,omitempty"` // clear, snow, leaves, frost, debris, shaded, unknown
	CoveragePct        int        `json:"coverage_pct" firestore:"coverage_pct"`
	ShadedPct          int        `json:"shaded_pct" firestore:"shaded_pct"`
	SunlitPct          int        `json:"sunlit_pct" firestore:"sunlit_pct"`
	Severity           string     `json:"severity,omitempty" firestore:"severity,omitempty"` // none, minor, major
	Summary            string     `json:"summary,omitempty" firestore:"summary,omitempty"`
	Model              string     `json:"model,omitempty" firestore:"model,omitempty"`
	AlignmentOffsetPct float64    `json:"alignment_offset_pct" firestore:"alignment_offset_pct"`
	CameraBatteryPct   *int       `json:"camera_battery_pct,omitempty" firestore:"camera_battery_pct,omitempty"`
	PVPowerW           float64    `json:"pv_power_w" firestore:"pv_power_w"`
	SolarRadWM2        *float64   `json:"solar_rad_wm2,omitempty" firestore:"solar_rad_wm2,omitempty"`
	OutdoorTempC       *float64   `json:"outdoor_temp_c,omitempty" firestore:"outdoor_temp_c,omitempty"`
	HasImage           bool       `json:"has_image" firestore:"has_image"`
	ImageURL           string     `json:"image_url,omitempty" firestore:"-"`
	Error              string     `json:"error,omitempty" firestore:"error,omitempty"`
	UpdatedAt          time.Time  `json:"updated_at,omitempty" firestore:"updated_at,omitempty"`
}

// PanelScanUploadPayload is POSTed by anran-beemonitor (and relayed from edge
// Renology to Cloud Run) to report scan start, completion, photo, and windows.
type PanelScanUploadPayload struct {
	Report      PanelScanReport       `json:"report"`
	ImageBase64 string                `json:"image_base64,omitempty"`
	Windows     *SolarWindowsResponse `json:"windows,omitempty"`
}
