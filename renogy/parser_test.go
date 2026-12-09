package renogy

import (
	"encoding/binary"
	"testing"
	"time"

	"renology/modbus"
	"renology/models"
)

func TestParseDeviceInfo(t *testing.T) {
	// Frame: [dev_id, 3, 16, "ROVER40A        ", crc_lo, crc_hi]
	data := []byte{0xFF, 0x03, 16}
	modelStr := []byte("RNG-CTRL-RVR40  ")
	data = append(data, modelStr...)
	lo, hi := modbus.CRC16Modbus(data)
	data = append(data, lo, hi)

	model, err := ParseDeviceInfo(data)
	if err != nil {
		t.Fatalf("ParseDeviceInfo error: %v", err)
	}
	if model != "RNG-CTRL-RVR40" {
		t.Fatalf("Model mismatch. Expected RNG-CTRL-RVR40, got '%s'", model)
	}
}

func TestParseSystemRatings(t *testing.T) {
	// Frame for 12V system, 40A controller: [0xFF, 0x03, 0x02, 12, 40, crc_lo, crc_hi]
	data := []byte{0xFF, 0x03, 0x02, 12, 40}
	lo, hi := modbus.CRC16Modbus(data)
	data = append(data, lo, hi)

	voltage, current, err := ParseSystemRatings(data)
	if err != nil {
		t.Fatalf("ParseSystemRatings error: %v", err)
	}
	if voltage != 12 {
		t.Errorf("Expected voltage 12V, got %dV", voltage)
	}
	if current != 40 {
		t.Errorf("Expected current 40A, got %dA", current)
	}
}

func TestParseBatteryType(t *testing.T) {
	// Reg 0xE004: 4 = Lithium (LFP)
	data := []byte{0xFF, 0x03, 0x02, 0x00, 0x04}
	lo, hi := modbus.CRC16Modbus(data)
	data = append(data, lo, hi)

	var telem models.Telemetry
	err := ParseBatteryType(data, &telem)
	if err != nil {
		t.Fatalf("ParseBatteryType error: %v", err)
	}
	if telem.BatteryType != "Lithium (LFP)" {
		t.Errorf("Expected 'Lithium (LFP)', got '%s'", telem.BatteryType)
	}
}

func TestParseControllerChargeProfile(t *testing.T) {
	// 16 words (0xE003..0xE012) for a 12V Auto Renogy Rover 20A set to Lithium (LFP).
	words := []uint16{
		0xFF0C, // 0xE003: Auto (0xFF), Recognized 12V (0x0C)
		4,      // 0xE004: Lithium (LFP)
		160,    // 0xE005: Over-voltage 16.0V
		155,    // 0xE006: Charging limit 15.5V
		144,    // 0xE007: Equalize 14.4V
		144,    // 0xE008: Boost 14.4V
		138,    // 0xE009: Float 13.8V
		132,    // 0xE00A: Boost return 13.2V
		126,    // 0xE00B: Over-discharge return 12.6V
		120,    // 0xE00C: Under-voltage warning 12.0V
		111,    // 0xE00D: Over-discharge 11.1V
		106,    // 0xE00E: Over-discharge limit 10.6V
		0x640A, // 0xE00F: EOC/EOD SOC
		5,      // 0xE010: Over-discharge delay (5s)
		0,      // 0xE011: Equalize time (0m)
		120,    // 0xE012: Boost duration (120m)
	}
	payload := make([]byte, 3+len(words)*2+2)
	payload[0] = 0xFF
	payload[1] = 0x03
	payload[2] = byte(len(words) * 2)
	for i, w := range words {
		payload[3+i*2] = byte(w >> 8)
		payload[4+i*2] = byte(w & 0xFF)
	}

	prof, err := ParseControllerChargeProfile(payload)
	if err != nil {
		t.Fatalf("ParseControllerChargeProfile failed: %v", err)
	}
	if prof.SystemVoltageSetting != "Auto" || prof.RecognizedVoltageV != 12 {
		t.Errorf("Unexpected system voltage: %+v", prof)
	}
	if prof.BatteryType != "Lithium (LFP)" || prof.BatteryTypeCode != 4 {
		t.Errorf("Unexpected battery type: %+v", prof)
	}
	if prof.BoostV != 14.4 || prof.FloatV != 13.8 || prof.OverDischargeV != 11.1 || prof.BoostDurationMin != 120 {
		t.Errorf("Unexpected charge setpoints: %+v", prof)
	}
}

func TestParseExtendedControllerChargeProfile(t *testing.T) {
	// 19 words (0xE002..0xE014) for 12V USER mode with 170Ah, TempComp=0, Eq=0m/0d.
	words := []uint16{
		170,    // 0xE002: Nominal capacity 170Ah
		0x0C0C, // 0xE003: 12V explicit, 12V recognized
		5,      // 0xE004: Custom (USER)
		148,    // 0xE005: OVD 14.8V
		146,    // 0xE006: Charge limit 14.6V
		142,    // 0xE007: Equalize 14.2V
		142,    // 0xE008: Boost 14.2V
		134,    // 0xE009: Float 13.4V
		132,    // 0xE00A: Boost return 13.2V
		126,    // 0xE00B: OD return 12.6V
		120,    // 0xE00C: Under-V warn 12.0V
		115,    // 0xE00D: Over-discharge 11.5V
		108,    // 0xE00E: Over-discharge limit 10.8V
		0x640A, // 0xE00F: EOC/EOD SOC
		5,      // 0xE010: OD delay (5s)
		0,      // 0xE011: Equalize duration (0m)
		60,     // 0xE012: Boost duration (60m)
		0,      // 0xE013: Equalize interval (0d)
		0,      // 0xE014: Temp comp (0 mV/°C/2V)
	}
	payload := make([]byte, 3+len(words)*2+2)
	payload[0] = 0xFF
	payload[1] = 0x03
	payload[2] = byte(len(words) * 2)
	for i, w := range words {
		payload[3+i*2] = byte(w >> 8)
		payload[4+i*2] = byte(w & 0xFF)
	}
	lo, hi := modbus.CRC16Modbus(payload[:len(payload)-2])
	payload[len(payload)-2] = lo
	payload[len(payload)-1] = hi

	prof, err := ParseExtendedControllerChargeProfile(payload)
	if err != nil {
		t.Fatalf("ParseExtendedControllerChargeProfile failed: %v", err)
	}
	if prof.NominalCapacityAh != 170 || !prof.ExtendedProfileRead || prof.TempCompCoeff == nil || *prof.TempCompCoeff != 0 {
		t.Fatalf("unexpected extended profile metadata: %+v", prof)
	}
	if prof.HealthStatus != "optimal" || prof.BoostV != 14.2 || prof.FloatV != 13.4 || prof.BoostDurationMin != 60 {
		t.Fatalf("unexpected extended profile values: %+v", prof)
	}
}

func TestParseControllerTelemetry75Bytes(t *testing.T) {
	// Build a valid 75-byte controller response payload (35 words = 70 bytes data)
	payload := make([]byte, 75)
	payload[0] = 0xFF // Device ID
	payload[1] = 0x03 // Read Holding Registers
	payload[2] = 70   // Byte count (35 registers * 2)

	// Battery SOC = 98%
	binary.BigEndian.PutUint16(payload[3:5], 98)
	// Battery Voltage = 13.6V (136 * 0.1)
	binary.BigEndian.PutUint16(payload[5:7], 136)
	// Battery Current = 15.5A (1550 * 0.01)
	binary.BigEndian.PutUint16(payload[7:9], 1550)
	// Controller Temp = 28 C, Battery Temp = 22 C
	payload[9] = 28
	payload[10] = 22
	// PV Voltage = 36.2V (362 * 0.1)
	binary.BigEndian.PutUint16(payload[17:19], 362)
	// PV Current = 5.80A (580 * 0.01)
	binary.BigEndian.PutUint16(payload[19:21], 580)
	// PV Power = 210W
	binary.BigEndian.PutUint16(payload[21:23], 210)
	// Power Gen Today = 484 Wh
	binary.BigEndian.PutUint16(payload[41:43], 484)
	// Charging status: 2 = MPPT
	payload[68] = 2

	// Fault code in Registers 0x0121 & 0x0122 (offsets 69-72):
	// Bit 1 = Battery Over-Voltage (0x00000002)
	binary.BigEndian.PutUint32(payload[69:73], 0x00000002)

	// CRC at bytes 73 and 74
	lo, hi := modbus.CRC16Modbus(payload[:73])
	payload[73] = lo
	payload[74] = hi

	var telem models.Telemetry
	telem.Timestamp = time.Now()
	err := ParseControllerTelemetry(payload, &telem)
	if err != nil {
		t.Fatalf("ParseControllerTelemetry error: %v", err)
	}

	if telem.BatterySOC != 98 {
		t.Errorf("Expected SOC 98, got %d", telem.BatterySOC)
	}
	if telem.BatteryVoltage != 13.6 {
		t.Errorf("Expected Voltage 13.6, got %f", telem.BatteryVoltage)
	}
	if telem.BatteryCurrent != 15.5 {
		t.Errorf("Expected Current 15.5, got %f", telem.BatteryCurrent)
	}
	if telem.PVPower != 210 {
		t.Errorf("Expected PV Power 210, got %d", telem.PVPower)
	}
	if telem.ChargingStatus != "MPPT" {
		t.Errorf("Expected ChargingStatus MPPT, got %s", telem.ChargingStatus)
	}
	if telem.FaultCode != 2 {
		t.Errorf("Expected FaultCode 2, got %d", telem.FaultCode)
	}
	if len(telem.FaultDescriptions) != 1 || telem.FaultDescriptions[0] != "Battery Over-Voltage" {
		t.Errorf("Expected 'Battery Over-Voltage', got %v", telem.FaultDescriptions)
	}
}

func TestParseControllerTelemetry34Words(t *testing.T) {
	// Build a valid 73-byte controller response payload (34 words = 68 bytes data)
	payload := make([]byte, 73)
	payload[0] = 0xFF // Device ID
	payload[1] = 0x03 // Read Holding Registers
	payload[2] = 68   // Byte count

	binary.BigEndian.PutUint16(payload[3:5], 95)
	binary.BigEndian.PutUint16(payload[5:7], 136)
	binary.BigEndian.PutUint16(payload[7:9], 1542)
	payload[9] = 28
	payload[10] = 22
	binary.BigEndian.PutUint16(payload[17:19], 362)
	binary.BigEndian.PutUint16(payload[19:21], 580)
	binary.BigEndian.PutUint16(payload[21:23], 210)
	payload[68] = 2

	var telem models.Telemetry
	telem.Timestamp = time.Now()
	err := ParseControllerTelemetry(payload, &telem)
	if err != nil {
		t.Fatalf("ParseControllerTelemetry error: %v", err)
	}

	if telem.BatterySOC != 95 {
		t.Errorf("Expected SOC 95, got %d", telem.BatterySOC)
	}
	if telem.ChargingStatus != "MPPT" {
		t.Errorf("Expected ChargingStatus MPPT, got %s", telem.ChargingStatus)
	}
}

func TestParserValidationEdgeCases(t *testing.T) {
	// 1. ParseDeviceInfo with bad function code
	badFunc := []byte{0xFF, 0x01, 16, 'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J', 'K', 'L', 'M', 'N', 'O', 'P', 0x00, 0x00}
	if _, err := ParseDeviceInfo(badFunc); err == nil {
		t.Errorf("Expected error for bad function code in ParseDeviceInfo, got nil")
	}

	// 2. ParseDeviceInfo with truncated frame
	shortInfo := []byte{0xFF, 0x03, 16, 'A', 'B'}
	if _, err := ParseDeviceInfo(shortInfo); err == nil {
		t.Errorf("Expected error for truncated ParseDeviceInfo, got nil")
	}

	// 3. ParseSystemRatings with bad function code
	badRatingsFunc := []byte{0xFF, 0x04, 0x02, 12, 40, 0x00, 0x00}
	if _, _, err := ParseSystemRatings(badRatingsFunc); err == nil {
		t.Errorf("Expected error for bad function code in ParseSystemRatings, got nil")
	}

	// 4. ParseControllerTelemetry with truncated frame
	var telem models.Telemetry
	shortTelem := make([]byte, 50)
	shortTelem[0] = 0xFF
	shortTelem[1] = 0x03
	shortTelem[2] = 70
	if err := ParseControllerTelemetry(shortTelem, &telem); err == nil {
		t.Errorf("Expected error for truncated controller telemetry frame, got nil")
	}

	// 5. ParseControllerTelemetry with bad function code
	badTelemFunc := make([]byte, 75)
	badTelemFunc[0] = 0xFF
	badTelemFunc[1] = 0x83 // Exception code
	badTelemFunc[2] = 70
	if err := ParseControllerTelemetry(badTelemFunc, &telem); err == nil {
		t.Errorf("Expected error for exception function code in ParseControllerTelemetry, got nil")
	}

	// 6. Unknown battery type
	unkBatt := []byte{0xFF, 0x03, 0x02, 0x00, 0x99, 0x00, 0x00}
	if err := ParseBatteryType(unkBatt, &telem); err != nil {
		t.Fatalf("ParseBatteryType failed on unknown type: %v", err)
	}
	if telem.BatteryType != "Type 153" {
		t.Errorf("Expected 'Type 153', got '%s'", telem.BatteryType)
	}

	// 7. DecodeFaultCode multi-bit check
	faults := DecodeFaultCode(0x00000005) // Bit 0 (Battery Over-Discharge) and Bit 2 (Battery Under-Voltage Warning)
	if len(faults) != 2 {
		t.Fatalf("Expected 2 fault descriptions, got %d (%v)", len(faults), faults)
	}
}
