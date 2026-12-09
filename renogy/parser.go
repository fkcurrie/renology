package renogy

import (
	"encoding/binary"
	"fmt"
	"strings"

	"renology/models"
)

// ParseTemperature decodes a signed 8-bit temperature byte.
func ParseTemperature(raw byte) int {
	if (raw & 0x80) != 0 {
		return -int(raw & 0x7F)
	}
	return int(raw)
}

// ParseDeviceInfo parses registers 0x000C-0x0013 (model string).
func ParseDeviceInfo(payload []byte) (string, error) {
	// Standard Modbus response: [dev_id, func(3), byte_count, data..., crc_lo, crc_hi]
	if len(payload) < 5 {
		return "", fmt.Errorf("payload too short for device info: %d bytes", len(payload))
	}
	if payload[1] != 0x03 {
		return "", fmt.Errorf("unexpected function code: 0x%02X", payload[1])
	}
	byteCount := int(payload[2])
	if len(payload) < 3+byteCount+2 {
		return "", fmt.Errorf("incomplete payload: expected %d bytes, got %d", 3+byteCount+2, len(payload))
	}
	modelBytes := payload[3 : 3+byteCount]
	model := strings.TrimSpace(strings.Trim(string(modelBytes), "\x00"))
	return model, nil
}

// ParseSystemRatings parses register 0x000A (rated system voltage & charging current).
func ParseSystemRatings(payload []byte) (int, int, error) {
	if len(payload) < 7 {
		return 0, 0, fmt.Errorf("payload too short for ratings: %d bytes", len(payload))
	}
	if payload[1] != 0x03 {
		return 0, 0, fmt.Errorf("unexpected function code: 0x%02X", payload[1])
	}
	ratedVoltage := int(payload[3])
	ratedCurrent := int(payload[4])
	return ratedVoltage, ratedCurrent, nil
}

// ParseControllerTelemetry parses registers starting from 0x0100 (34 or 35 words).
func ParseControllerTelemetry(payload []byte, t *models.Telemetry) error {
	if len(payload) < 73 {
		return fmt.Errorf("payload too short for controller telemetry: %d bytes (expected >= 73)", len(payload))
	}
	if payload[1] != 0x03 {
		return fmt.Errorf("unexpected function code: 0x%02X", payload[1])
	}
	byteCount := int(payload[2])
	if byteCount < 68 {
		return fmt.Errorf("unexpected byte count: %d (expected >= 68)", byteCount)
	}
	expectedTotalLen := 3 + byteCount + 2
	if len(payload) < expectedTotalLen {
		return fmt.Errorf("truncated frame: expected %d bytes for byteCount %d, got %d", expectedTotalLen, byteCount, len(payload))
	}

	t.DeviceType = "Solar Charge Controller"
	t.DeviceID = payload[0]

	// Offset 3: Battery SOC (2 bytes)
	t.BatterySOC = int(binary.BigEndian.Uint16(payload[3:5]))

	// Offset 5: Battery Voltage (0.1 V)
	t.BatteryVoltage = float64(binary.BigEndian.Uint16(payload[5:7])) * 0.1
	t.BatteryVoltage = float64(int(t.BatteryVoltage*10+0.5)) / 10.0

	// Offset 7: Battery Charging Current (0.01 A)
	t.BatteryCurrent = float64(binary.BigEndian.Uint16(payload[7:9])) * 0.01
	t.BatteryCurrent = float64(int(t.BatteryCurrent*100+0.5)) / 100.0

	// Battery Power = V * I
	t.BatteryPower = float64(int(t.BatteryVoltage*t.BatteryCurrent*10+0.5)) / 10.0

	// Offset 9: Controller Temp, Offset 10: Battery Temp
	t.ControllerTemperatureC = ParseTemperature(payload[9])
	t.BatteryTemperatureC = ParseTemperature(payload[10])

	// Offset 11: Load Voltage (0.1 V)
	t.LoadVoltage = float64(int(float64(binary.BigEndian.Uint16(payload[11:13]))+0.5)) / 10.0

	// Offset 13: Load Current (0.01 A)
	t.LoadCurrent = float64(int(float64(binary.BigEndian.Uint16(payload[13:15]))+0.5)) / 100.0

	// Offset 15: Load Power (Watts)
	t.LoadPower = int(binary.BigEndian.Uint16(payload[15:17]))

	// Offset 17: PV Voltage (0.1 V)
	t.PVVoltage = float64(int(float64(binary.BigEndian.Uint16(payload[17:19]))+0.5)) / 10.0

	// Offset 19: PV Current (0.01 A)
	t.PVCurrent = float64(int(float64(binary.BigEndian.Uint16(payload[19:21]))+0.5)) / 100.0

	// Offset 21: PV Power (Watts)
	t.PVPower = int(binary.BigEndian.Uint16(payload[21:23]))

	// Offset 33: Max Charging Power Today (Watts)
	t.MaxChargingPowerToday = int(binary.BigEndian.Uint16(payload[33:35]))

	// Offset 35: Max Discharging Power Today (Watts)
	t.MaxDischargingPowerToday = int(binary.BigEndian.Uint16(payload[35:37]))

	// Offset 37: Charging Ah Today
	t.ChargingAmpHoursToday = int(binary.BigEndian.Uint16(payload[37:39]))

	// Offset 39: Discharging Ah Today
	t.DischargingAmpHoursToday = int(binary.BigEndian.Uint16(payload[39:41]))

	// Offset 41: Power Generation Today (Wh)
	t.PowerGenerationTodayWh = int(binary.BigEndian.Uint16(payload[41:43]))

	// Offset 43: Power Consumption Today (Wh)
	t.PowerConsumptionTodayWh = int(binary.BigEndian.Uint16(payload[43:45]))

	// Offset 59: Total Power Generated (kWh, uint32)
	totalKWh := binary.BigEndian.Uint32(payload[59:63])
	t.PowerGenerationTotalKWh = float64(totalKWh)

	// Offset 67: Load Status (bit 7)
	if (payload[67] >> 7) != 0 {
		t.LoadStatus = "On"
	} else {
		t.LoadStatus = "Off"
	}

	// Offset 68: Charging Status
	statusByte := payload[68]
	if status, ok := models.ChargingStatusText[statusByte]; ok {
		t.ChargingStatus = status
	} else {
		t.ChargingStatus = fmt.Sprintf("Unknown (0x%02X)", statusByte)
	}

	// Fault codes: Register 0x0121 (Word 33) and 0x0122 (Word 34)
	switch byteCount {
	case 70: // 35 words: registers 0x0121 and 0x0122 (4 bytes)
		t.FaultCode = binary.BigEndian.Uint32(payload[69:73])
		t.FaultDescriptions = DecodeFaultCode(t.FaultCode)
	case 68: // 34 words: low 16 bits in payload[69:71] (payload[71:73] is CRC)
		t.FaultCode = uint32(binary.BigEndian.Uint16(payload[69:71]))
		t.FaultDescriptions = DecodeFaultCode(t.FaultCode)
	default:
		if len(payload) >= 75 {
			t.FaultCode = binary.BigEndian.Uint32(payload[69:73])
			t.FaultDescriptions = DecodeFaultCode(t.FaultCode)
		}
	}

	return nil
}

// DecodeFaultCode translates Renogy 32-bit fault code flags into descriptive strings.
func DecodeFaultCode(code uint32) []string {
	if code == 0 {
		return nil
	}
	var faults []string
	faultMap := map[uint]string{
		0:  "Battery Over-Discharge",
		1:  "Battery Over-Voltage",
		2:  "Battery Under-Voltage Warning",
		3:  "Load Short Circuit",
		4:  "Load Over-Current",
		5:  "Controller Over-Temperature",
		6:  "Battery Over-Temperature",
		7:  "PV Input Over-Power",
		8:  "PV Input Short Circuit",
		9:  "PV Input Over-Voltage",
		10: "PV Counter-Current",
		11: "PV Reverse Polarity",
		12: "Battery Reverse Polarity",
	}
	for bit, desc := range faultMap {
		if (code & (1 << bit)) != 0 {
			faults = append(faults, desc)
		}
	}
	return faults
}

// ParseBatteryType parses register 0xE004 response (1 word).
func ParseBatteryType(payload []byte, t *models.Telemetry) error {
	if len(payload) < 7 {
		return fmt.Errorf("payload too short for battery type: %d bytes", len(payload))
	}
	if payload[1] != 0x03 {
		return fmt.Errorf("unexpected function code: 0x%02X", payload[1])
	}
	rawType := binary.BigEndian.Uint16(payload[3:5])
	if bType, ok := models.BatteryTypeText[rawType]; ok {
		t.BatteryType = bType
	} else {
		t.BatteryType = fmt.Sprintf("Type %d", rawType)
	}
	return nil
}

// ParseSingleWord parses a 1-word Modbus Read Holding Registers response.
func ParseSingleWord(payload []byte) (uint16, error) {
	if len(payload) < 7 {
		return 0, fmt.Errorf("payload too short for single word: %d bytes", len(payload))
	}
	if payload[1] != 0x03 {
		return 0, fmt.Errorf("unexpected function code: 0x%02X", payload[1])
	}
	if payload[2] < 2 {
		return 0, fmt.Errorf("unexpected byte count for single word: %d", payload[2])
	}
	return binary.BigEndian.Uint16(payload[3:5]), nil
}

// ParseControllerChargeProfile parses read-only Renogy Rover configuration
// registers 0xE003–0xE012 (16 words = 32 data bytes, 37-byte Modbus RTU frame).
func ParseControllerChargeProfile(payload []byte) (*models.ControllerChargeProfile, error) {
	return parseChargeProfileWithOffset(payload, 0, false)
}

// ParseExtendedControllerChargeProfile parses Renogy Rover configuration
// registers 0xE002–0xE014 (19 words = 38 data bytes, 43-byte Modbus RTU frame),
// capturing Nominal Capacity (0xE002), Equalise Duration (0xE011), Boost
// Duration (0xE012), Equalise Interval (0xE013), and Temp Compensation (0xE014).
func ParseExtendedControllerChargeProfile(payload []byte) (*models.ControllerChargeProfile, error) {
	return parseChargeProfileWithOffset(payload, 1, true)
}

func parseChargeProfileWithOffset(payload []byte, startOffsetWords int, extended bool) (*models.ControllerChargeProfile, error) {
	if len(payload) < 5 {
		return nil, fmt.Errorf("payload too short for charge profile: %d bytes", len(payload))
	}
	if payload[1] != 0x03 {
		return nil, fmt.Errorf("unexpected function code: 0x%02X", payload[1])
	}
	byteCount := int(payload[2])
	minBytes := (12 + startOffsetWords) * 2
	if byteCount < minBytes {
		return nil, fmt.Errorf("unexpected charge profile byte count: %d (expected >= %d)", byteCount, minBytes)
	}
	if len(payload) < 3+byteCount+2 {
		return nil, fmt.Errorf("truncated charge profile frame: expected %d bytes, got %d", 3+byteCount+2, len(payload))
	}

	word := func(idx int) uint16 {
		off := 3 + idx*2
		if off+2 > 3+byteCount {
			return 0
		}
		return binary.BigEndian.Uint16(payload[off : off+2])
	}
	hasWord := func(idx int) bool {
		return 3+(idx+1)*2 <= 3+byteCount
	}

	// Base index for 0xE003 (0 for 0xE003-start reads, 1 for 0xE002-start reads).
	base := startOffsetWords

	// 0xE003: high byte = system voltage setting (0xFF=Auto, 12/24/36/48), low byte = recognized voltage.
	sysWordOff := 3 + base*2
	sysSettingByte := payload[sysWordOff]
	recognizedV := int(payload[sysWordOff+1])
	sysSetting := "Auto"
	switch sysSettingByte {
	case 0xFF, 0:
		sysSetting = "Auto"
	default:
		sysSetting = fmt.Sprintf("%dV", sysSettingByte)
	}
	if recognizedV == 0 {
		recognizedV = 12
	}

	// Renogy stores 0xE005–0xE00E in 0.1V units (often 12V-referenced on 24V systems).
	scale := 1.0
	boostRaw := word(base + 5) // 0xE008
	if recognizedV >= 24 && boostRaw > 0 && boostRaw < 200 {
		scale = float64(recognizedV) / 12.0
	}
	decV := func(rel int) float64 {
		raw := word(base + rel)
		if raw == 0 {
			return 0
		}
		v := float64(raw) * 0.1 * scale
		return float64(int(v*10+0.5)) / 10.0
	}

	bCode := word(base + 1) // 0xE004
	bType := fmt.Sprintf("Type %d", bCode)
	if text, ok := models.BatteryTypeText[bCode]; ok {
		bType = text
	}

	prof := &models.ControllerChargeProfile{
		SystemVoltageSetting: sysSetting,
		RecognizedVoltageV:   recognizedV,
		BatteryTypeCode:      bCode,
		BatteryType:          bType,
		OverVoltageV:         decV(2),  // 0xE005
		ChargingLimitV:       decV(3),  // 0xE006
		EqualizeV:            decV(4),  // 0xE007
		BoostV:               decV(5),  // 0xE008
		FloatV:               decV(6),  // 0xE009
		BoostReturnV:         decV(7),  // 0xE00A
		OverDischargeReturnV: decV(8),  // 0xE00B
		UnderVoltageWarnV:    decV(9),  // 0xE00C
		OverDischargeV:       decV(10), // 0xE00D
		OverDischargeLimitV:  decV(11), // 0xE00E
	}
	if extended && hasWord(0) {
		prof.NominalCapacityAh = int(word(0)) // 0xE002
	}
	if hasWord(base + 12) {
		prof.RawE00F = word(base + 12) // 0xE00F
	}
	if hasWord(base + 13) {
		prof.RawE010 = word(base + 13) // 0xE010
	}
	if hasWord(base + 14) {
		prof.EqualizeDurationMin = int(word(base + 14)) // 0xE011
	}
	if hasWord(base + 15) {
		prof.BoostDurationMin = int(word(base + 15)) // 0xE012
	}
	if hasWord(base + 16) {
		prof.EqualizeIntervalDays = int(word(base + 16)) // 0xE013
	}
	if hasWord(base + 17) {
		tc := int(word(base + 17)) // 0xE014
		prof.TempCompCoeff = &tc
		prof.ExtendedProfileRead = true
	}
	prof.EvaluateLFPHealth()
	return prof, nil
}
