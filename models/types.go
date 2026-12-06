package models

import "time"

// ChargingStatusText maps Renogy charging status code to human readable text.
var ChargingStatusText = map[byte]string{
	0: "Deactivated",
	1: "Activated",
	2: "MPPT",
	3: "Equalizing",
	4: "Boost",
	5: "Floating",
	6: "Current Limiting",
	8: "Alternator Direct",
}

// BatteryTypeText maps battery type code to human readable text.
var BatteryTypeText = map[uint16]string{
	1: "Open (Flooded)",
	2: "Sealed (AGM)",
	3: "Gel",
	4: "Lithium (LFP)",
	5: "Custom",
}

// ControllerChargeProfile holds read-only Renogy Rover EEPROM charge-profile
// registers (0xE003–0xE012) verified once on BLE connect.
type ControllerChargeProfile struct {
	SystemVoltageSetting string  `json:"system_voltage_setting"`            // "Auto", "12V", "24V", etc.
	RecognizedVoltageV   int     `json:"recognized_voltage_v"`              // 12 or 24
	BatteryTypeCode      uint16  `json:"battery_type_code"`                 // 1=Open, 2=Sealed, 3=Gel, 4=Lithium, 5=Custom
	BatteryType          string  `json:"battery_type"`                      // e.g. "Lithium (LFP)"
	OverVoltageV         float64 `json:"over_voltage_v,omitempty"`          // 0xE005
	ChargingLimitV       float64 `json:"charging_limit_v,omitempty"`        // 0xE006
	EqualizeV            float64 `json:"equalize_v,omitempty"`              // 0xE007
	BoostV               float64 `json:"boost_v,omitempty"`                 // 0xE008
	FloatV               float64 `json:"float_v,omitempty"`                 // 0xE009
	BoostReturnV         float64 `json:"boost_return_v,omitempty"`          // 0xE00A
	OverDischargeReturnV float64 `json:"over_discharge_return_v,omitempty"` // 0xE00B
	UnderVoltageWarnV    float64 `json:"under_voltage_warn_v,omitempty"`    // 0xE00C
	OverDischargeV       float64 `json:"over_discharge_v,omitempty"`        // 0xE00D
	OverDischargeLimitV  float64 `json:"over_discharge_limit_v,omitempty"`  // 0xE00E
	BoostDurationMin     int     `json:"boost_duration_min,omitempty"`      // 0xE012
}

// Telemetry represents a decoded snapshot of Renogy device data.
type Telemetry struct {
	Timestamp  time.Time `json:"timestamp"`
	MACAddress string    `json:"mac_address"`
	DeviceName string    `json:"device_name"`
	Model      string    `json:"model,omitempty"`
	DeviceID   byte      `json:"device_id"`
	DeviceType string    `json:"device_type"`
	RSSI       int       `json:"rssi,omitempty"`

	// Real-time metrics
	BatterySOC             int                      `json:"battery_soc_percent"`               // Controller-reported % (0-100)
	BatteryLFPSOC          *int                     `json:"battery_lfp_soc_percent,omitempty"` // Stabilised 4S LiFePO4 SOC estimate (0-100)
	BatterySOCSource       string                   `json:"battery_soc_source,omitempty"`      // "resting_ocv", "wh_bounded_charge", "bms_cutoff_held", "live_lfp_curve"
	BMSChargeCutoff        bool                     `json:"bms_charge_cutoff,omitempty"`       // True when internal BMS Charge MOSFET is open
	BMSCutoffReason        string                   `json:"bms_cutoff_reason,omitempty"`       // Human-readable BMS cutoff explanation
	RestingAnchorV         float64                  `json:"resting_anchor_v,omitempty"`        // Last settled resting pack voltage (V)
	RestingAnchorAt        string                   `json:"resting_anchor_at,omitempty"`       // RFC3339 timestamp of resting anchor
	ControllerProfile      *ControllerChargeProfile `json:"controller_profile,omitempty"`      // Read-only Rover 0xE003-0xE012 setpoints
	BatteryVoltage         float64                  `json:"battery_voltage_v"`                 // Volts
	BatteryCurrent         float64                  `json:"battery_current_a"`                 // Amps
	BatteryPower           float64                  `json:"battery_power_w"`                   // Calculated Watts
	ControllerTemperatureC int                      `json:"controller_temp_c"`                 // °C
	BatteryTemperatureC    int                      `json:"battery_temp_c"`                    // °C
	ChargingStatus         string                   `json:"charging_status"`                   // e.g. "MPPT", "Floating", etc.
	BatteryType            string                   `json:"battery_type,omitempty"`            // e.g. "Lithium (LFP)"
	RatedVoltageVolts      int                      `json:"rated_voltage_v,omitempty"`
	RatedCurrentAmps       int                      `json:"rated_current_a,omitempty"`

	// Solar PV metrics
	PVVoltage float64 `json:"pv_voltage_v"` // Volts
	PVCurrent float64 `json:"pv_current_a"` // Amps
	PVPower   int     `json:"pv_power_w"`   // Watts

	// Load metrics
	LoadStatus  string  `json:"load_status"`    // "On" / "Off"
	LoadVoltage float64 `json:"load_voltage_v"` // Volts
	LoadCurrent float64 `json:"load_current_a"` // Amps
	LoadPower   int     `json:"load_power_w"`   // Watts

	// Historical & Daily Stats
	MaxChargingPowerToday    int     `json:"max_charging_power_today_w"`
	MaxDischargingPowerToday int     `json:"max_discharging_power_today_w"`
	ChargingAmpHoursToday    int     `json:"charging_ah_today"`
	DischargingAmpHoursToday int     `json:"discharging_ah_today"`
	PowerGenerationTodayWh   int     `json:"power_generation_today_wh"`
	PowerConsumptionTodayWh  int     `json:"power_consumption_today_wh"`
	PowerGenerationTotalKWh  float64 `json:"power_generation_total_kwh"`

	// Alternator / DC Charger specific
	AlternatorVoltage float64 `json:"alternator_voltage_v,omitempty"`
	AlternatorCurrent float64 `json:"alternator_current_a,omitempty"`
	AlternatorPower   int     `json:"alternator_power_w,omitempty"`

	// Faults & Alarms
	FaultCode         uint32   `json:"fault_code"`
	FaultDescriptions []string `json:"fault_descriptions,omitempty"`
}

// CloudSyncPayload represents the complete live snapshot pushed from edge to cloud.
type CloudSyncPayload struct {
	Telemetry *Telemetry             `json:"telemetry"`
	Weather   map[string]interface{} `json:"weather,omitempty"`
	History   *HistoryResponse       `json:"history,omitempty"`
	Timestamp time.Time              `json:"timestamp"`
}
