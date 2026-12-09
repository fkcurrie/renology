package modbus

import (
	"bytes"
	"testing"
)

func TestBuildReadRequest(t *testing.T) {
	// Standard Renogy live operational data request (Register 256, 34 words)
	// Expected from verified Renogy BT trace: [255, 3, 1, 0, 0, 34, 209, 241]
	req := BuildReadRequest(0xFF, 256, 34)
	expected := []byte{255, 3, 1, 0, 0, 34, 209, 241}

	if !bytes.Equal(req, expected) {
		t.Fatalf("BuildReadRequest mismatch. Got %v, expected %v", req, expected)
	}

	if !ValidateCRC(req) {
		t.Fatalf("ValidateCRC failed on generated frame")
	}
}

func TestBuildReadRequestDeviceInfo(t *testing.T) {
	// Device info request (Register 12, 8 words)
	req := BuildReadRequest(0xFF, 12, 8)
	if !ValidateCRC(req) {
		t.Fatalf("ValidateCRC failed on device info request")
	}
}

func TestBuildWriteSingleRequest(t *testing.T) {
	// Write Single Register 0xE014 (Temp Comp) = 0
	req := BuildWriteSingleRequest(0xFF, 0xE014, 0)
	if len(req) != 8 {
		t.Fatalf("expected 8-byte write frame, got %d", len(req))
	}
	if req[0] != 0xFF || req[1] != 0x06 || req[2] != 0xE0 || req[3] != 0x14 || req[4] != 0x00 || req[5] != 0x00 {
		t.Fatalf("unexpected write frame payload: %X", req)
	}
	if !ValidateCRC(req) {
		t.Fatalf("ValidateCRC failed on BuildWriteSingleRequest frame")
	}
}

func TestBuildWriteMultipleRequest(t *testing.T) {
	req := BuildWriteMultipleRequest(0xFF, 0xE005, []uint16{148, 146, 142})
	if len(req) != 7+6+2 {
		t.Fatalf("expected 15-byte 0x10 frame, got %d", len(req))
	}
	if req[0] != 0xFF || req[1] != 0x10 || req[2] != 0xE0 || req[3] != 0x05 || req[5] != 3 || req[6] != 6 {
		t.Fatalf("unexpected 0x10 header: %X", req[:7])
	}
	if !ValidateCRC(req) {
		t.Fatalf("ValidateCRC failed on BuildWriteMultipleRequest frame")
	}
}

func TestValidateCRCEdgeCases(t *testing.T) {
	// 1. Empty and short frames
	if ValidateCRC(nil) {
		t.Errorf("ValidateCRC(nil) expected false, got true")
	}
	if ValidateCRC([]byte{}) {
		t.Errorf("ValidateCRC([]) expected false, got true")
	}
	if ValidateCRC([]byte{0xFF, 0x03, 0x00, 0x0A}) {
		t.Errorf("ValidateCRC(4 bytes) expected false, got true")
	}

	// 2. Corrupted CRC
	corrupt := []byte{255, 3, 1, 0, 0, 34, 0x00, 0x00}
	if ValidateCRC(corrupt) {
		t.Errorf("ValidateCRC on corrupt frame expected false, got true")
	}

	// 3. Known Renogy telemetry response tail (valid CRC)
	validFrame := []byte{
		0xFF, 0x03, 0x46,
		0x00, 0x64, 0x05, 0x28, 0x00, 0x00, 0x00, 0x18,
		0x00, 0x1A, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00,
	}
	lo, hi := CRC16Modbus(validFrame)
	validFrame = append(validFrame, lo, hi)

	if !ValidateCRC(validFrame) {
		t.Errorf("ValidateCRC on dynamically calculated frame expected true, got false")
	}
}
