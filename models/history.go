package models

import "time"

// HistoryPoint24h represents a downsampled time-series point for the 24-hour solar power chart.
type HistoryPoint24h struct {
	Timestamp       time.Time `json:"timestamp"`
	TimeLabel       string    `json:"time_label"`                     // e.g. "08:15"
	SolarPowerW     int       `json:"solar_power_w"`                  // Solar Power Watts (PV Generation)
	BatteryPowerW   int       `json:"battery_power_w"`                // Battery Routing Watts (Vbat * Ibat)
	PVVoltage       float64   `json:"pv_voltage_v"`                   // Solar Panel Voltage
	BatterySOC      int       `json:"battery_soc"`                    // Calibrated Battery State of Charge %
	BatteryVoltage  float64   `json:"battery_voltage_v"`              // Battery Voltage
	BatteryTempC    *float64  `json:"battery_temp_c,omitempty"`       // External RTS / Battery temperature (°C)
	ControllerTempC *float64  `json:"controller_temp_c,omitempty"`    // Rover internal controller temperature (°C)
	IndoorTempC     *float64  `json:"indoor_temp_c,omitempty"`        // Cottage indoor temperature from EasyWeather (°C)
	OutdoorTempC    *float64  `json:"outdoor_temp_c,omitempty"`       // Outdoor temperature from EasyWeather (°C)
	BMSChargeCutoff bool      `json:"bms_charge_cutoff,omitempty"`    // True when LiFePO4 BMS Charge-FET Cutoff was active
	SolarIrradiance float64   `json:"solar_irradiance_wm2,omitempty"` // Local Weather Station Pyranometer (W/m²)
	SunPotentialW   int       `json:"sun_potential_w,omitempty"`      // Available Optical Sun Power on 400W Array (W)
}

// DailySummary7d represents a daily solar production record for the 7-day history chart.
type DailySummary7d struct {
	Date           string  `json:"date"`            // "2026-09-27"
	DayLabel       string  `json:"day_label"`       // e.g. "Mon", "Tue", "Today"
	PeakSolarWatts int     `json:"peak_solar_w"`    // Peak solar generation (Watts)
	EnergyWh       int     `json:"energy_wh"`       // Total daily energy generated (Wh)
	EnergyKWh      float64 `json:"energy_kwh"`      // Total daily energy generated (kWh)
	AvgBatterySOC  int     `json:"avg_battery_soc"` // Average battery SOC %
	MaxPVVoltage   float64 `json:"max_pv_v"`        // Max solar volts recorded
}

// DailySummaryRecord represents a daily solar production record across multiple timespans.
type DailySummaryRecord struct {
	Date           string  `json:"date"`            // "2026-09-27"
	DayLabel       string  `json:"day_label"`       // e.g. "Mon", "Sep 27"
	PeakSolarWatts int     `json:"peak_solar_w"`    // Peak solar generation (Watts)
	EnergyWh       int     `json:"energy_wh"`       // Total daily energy generated (Wh)
	EnergyKWh      float64 `json:"energy_kwh"`      // Total daily energy generated (kWh)
	AvgBatterySOC  int     `json:"avg_battery_soc"` // Average battery SOC %
	MaxPVVoltage   float64 `json:"max_pv_v"`        // Max solar volts recorded
}

// MonthlySummaryRecord represents an aggregated monthly production record for the 1-year view.
type MonthlySummaryRecord struct {
	MonthKey       string  `json:"month_key"`        // "2026-09"
	MonthLabel     string  `json:"month_label"`      // e.g. "Sep 2026"
	TotalEnergyWh  int     `json:"total_energy_wh"`  // Total generation in month (Wh)
	TotalEnergyKWh float64 `json:"total_energy_kwh"` // Total generation in month (kWh)
	PeakWatts      int     `json:"peak_watts"`       // Peak power observed in month (Watts)
	DaysCounted    int     `json:"days_counted"`     // Number of days in month
	DailyAvgWh     int     `json:"daily_avg_wh"`     // Daily average generation in Wh
}

// SunTimes encapsulates official astronomical sunrise and sunset data for a specific location.
type SunTimes struct {
	Location      string    `json:"location"`        // e.g. "Dorset, Ontario"
	Latitude      float64   `json:"latitude"`        // 45.2447
	Longitude     float64   `json:"longitude"`       // -78.8950
	Sunrise       time.Time `json:"sunrise"`         // Exact sunrise timestamp
	Sunset        time.Time `json:"sunset"`          // Exact sunset timestamp
	SolarNoon     time.Time `json:"solar_noon"`      // Exact solar noon timestamp
	SunriseTime   string    `json:"sunrise_time"`    // "07:11"
	SunsetTime    string    `json:"sunset_time"`     // "19:00"
	SolarNoonTime string    `json:"solar_noon_time"` // "13:05"
	DayLength     string    `json:"day_length"`      // e.g. "11h 49m"
	IsDaylight    bool      `json:"is_daylight"`     // true if current time is between sunrise and sunset
	Source        string    `json:"source"`          // "NOAA / NRC Canada Official Ephemeris"
}

// PeakRecord details the exact timestamp, voltage, watts, and battery context when a record was established.
type PeakRecord struct {
	Voltage           float64    `json:"voltage"`
	VoltageTime       *time.Time `json:"voltage_time,omitempty"`
	VoltageTimeStr    string     `json:"voltage_time_str,omitempty"`
	SolarPowerW       int        `json:"solar_power_w"`
	SolarPowerTime    *time.Time `json:"solar_power_time,omitempty"`
	SolarPowerTimeStr string     `json:"solar_power_time_str,omitempty"`
	BatterySOC        int        `json:"battery_soc,omitempty"`
	BatteryVoltage    float64    `json:"battery_voltage_v,omitempty"`
	ChargingStatus    string     `json:"charging_status,omitempty"`
}

// PeriodPeaks encapsulates the records for Today, Week, Month, Quarter, Half Year, and Whole Year.
type PeriodPeaks struct {
	Today    PeakRecord `json:"today"`
	Week     PeakRecord `json:"week"`
	Month    PeakRecord `json:"month"`
	Quarter  PeakRecord `json:"quarter"`
	HalfYear PeakRecord `json:"halfyear"`
	Year     PeakRecord `json:"year"`
}

// HistoryResponse encapsulates both 24-hour and multi-timespan historical telemetry data.
type HistoryResponse struct {
	Points24h   []HistoryPoint24h      `json:"points_24h"`
	Points24h5m []HistoryPoint24h      `json:"points_24h_5m,omitempty"`
	Points7d    []HistoryPoint24h      `json:"points_7d"`
	Points30d   []HistoryPoint24h      `json:"points_30d"`
	Points90d   []HistoryPoint24h      `json:"points_90d"`
	Points180d  []HistoryPoint24h      `json:"points_180d"`
	Points365d  []HistoryPoint24h      `json:"points_365d"`
	Days7d      []DailySummary7d       `json:"days_7d"`
	Days30d     []DailySummaryRecord   `json:"days_30d"`
	Days90d     []DailySummaryRecord   `json:"days_90d"`
	Days180d    []DailySummaryRecord   `json:"days_180d"`
	Days365d    []DailySummaryRecord   `json:"days_365d"`
	Months12m   []MonthlySummaryRecord `json:"months_12m"`
	SunTimes    *SunTimes              `json:"sun_times,omitempty"`
	Peaks       *PeriodPeaks           `json:"peaks,omitempty"`
}

// RecentMinutePoint represents an aggregated 1-minute point in a recent telemetry report.
type RecentMinutePoint struct {
	Timestamp      time.Time `json:"timestamp"`
	TimeLabel      string    `json:"time_label"`        // e.g. "11:45"
	PVVoltage      float64   `json:"pv_voltage_v"`      // Average Solar Panel Voltage
	SolarPowerW    int       `json:"solar_power_w"`     // Average Solar Power (Watts)
	PeakSolarW     int       `json:"peak_solar_w"`      // Peak Solar Power in minute
	BatterySOC     int       `json:"battery_soc"`       // Battery SOC %
	BatteryVoltage float64   `json:"battery_voltage_v"` // Battery Voltage
	BatteryCurrent float64   `json:"battery_current_a"` // Net Battery Current
	TodayYieldWh   int       `json:"today_yield_wh"`    // Today's cumulative generation
	Mode           string    `json:"mode"`              // e.g. "Float / Standby", "Active MPPT"
}

// RecentHistoryResponse represents telemetry data and aggregates for a recent time window (e.g. last 60 minutes).
type RecentHistoryResponse struct {
	WindowMinutes  int                 `json:"window_minutes"`
	StartTime      time.Time           `json:"start_time"`
	EndTime        time.Time           `json:"end_time"`
	TotalSamples   int                 `json:"total_samples"`
	BatterySOC     int                 `json:"battery_soc"`
	AvgBatteryV    float64             `json:"avg_battery_v"`
	AvgPVVoltage   float64             `json:"avg_pv_v"`
	MinPVVoltage   float64             `json:"min_pv_v"`
	MaxPVVoltage   float64             `json:"max_pv_v"`
	AvgSolarWatts  float64             `json:"avg_solar_w"`
	PeakSolarWatts int                 `json:"peak_solar_w"`
	TodayYieldWh   int                 `json:"today_yield_wh"`
	StatusSummary  string              `json:"status_summary"`
	MinutePoints   []RecentMinutePoint `json:"minute_points"`
}
