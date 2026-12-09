package renogy

import (
	"context"
	"fmt"
	"testing"

	"renology/modbus"
	"renology/models"
)

type fakeRoverTransport struct {
	regs             map[uint16]uint16
	failWriteReg     uint16
	ignoreWriteReg   uint16
	resetOnUserEnter bool
	writeLog         []uint16
}

func newLiveCottageFakeRover() *fakeRoverTransport {
	return &fakeRoverTransport{
		regs: map[uint16]uint16{
			0xE002: 100,    // Nominal capacity Ah
			0xE003: 0x0C0C, // 12V explicit, 12V recognised
			0xE004: 4,      // Lithium (LFP) factory LI preset
			0xE005: 160,    // OVD 16.0V
			0xE006: 155,    // Charge limit 15.5V
			0xE007: 144,    // Equalise 14.4V
			0xE008: 144,    // Boost 14.4V
			0xE009: 144,    // Float 14.4V
			0xE00A: 132,    // Boost return 13.2V
			0xE00B: 126,    // OD return 12.6V
			0xE00C: 120,    // Under-V warn 12.0V
			0xE00D: 111,    // OD 11.1V
			0xE00E: 106,    // OD limit 10.6V
			0xE00F: 0x640A,
			0xE010: 5,
			0xE011: 0, // Equalise duration 0m
			0xE012: 0, // Boost duration 0m
			0xE013: 0, // Equalise interval 0d
			0xE014: 0, // Temp comp 0
		},
	}
}

func (f *fakeRoverTransport) ReadExtendedProfile(_ context.Context) (*models.ControllerChargeProfile, error) {
	payload := make([]byte, 3+19*2+2)
	payload[0] = 0xFF
	payload[1] = 0x03
	payload[2] = 38
	for i := 0; i < 19; i++ {
		w := f.regs[uint16(0xE002+i)]
		payload[3+i*2] = byte(w >> 8)
		payload[4+i*2] = byte(w & 0xFF)
	}
	lo, hi := modbus.CRC16Modbus(payload[:len(payload)-2])
	payload[len(payload)-2] = lo
	payload[len(payload)-1] = hi
	return ParseExtendedControllerChargeProfile(payload)
}

func (f *fakeRoverTransport) checkMonotonic() error {
	// Simulate strict Renogy Rover firmware ordering rules on voltage registers.
	if f.regs[0xE005] < f.regs[0xE006] ||
		f.regs[0xE006] < f.regs[0xE007] ||
		f.regs[0xE007] < f.regs[0xE008] ||
		f.regs[0xE008] < f.regs[0xE009] ||
		f.regs[0xE009] <= f.regs[0xE00A] ||
		f.regs[0xE00A] <= f.regs[0xE00B] ||
		f.regs[0xE00B] <= f.regs[0xE00C] ||
		f.regs[0xE00C] <= f.regs[0xE00D] ||
		f.regs[0xE00D] <= f.regs[0xE00E] {
		return fmt.Errorf("modbus exception 0x03: voltage ordering violated")
	}
	return nil
}

func (f *fakeRoverTransport) WriteSingleRegister(_ context.Context, reg, val uint16) error {
	f.writeLog = append(f.writeLog, reg)
	if f.failWriteReg == reg {
		return fmt.Errorf("modbus exception 0x03 writing 0x%04X", reg)
	}
	if f.ignoreWriteReg == reg {
		return nil
	}
	prev := f.regs[reg]
	f.regs[reg] = val

	// Simulate firmware that loads lead-acid defaults (including TempComp=-3, Eq=120m/28d) when entering USER (0)!
	if reg == 0xE004 && (val == 0 || val == 5) && f.resetOnUserEnter {
		f.regs[0xE005] = 160
		f.regs[0xE006] = 150
		f.regs[0xE007] = 146
		f.regs[0xE008] = 144
		f.regs[0xE009] = 138
		f.regs[0xE011] = 120
		f.regs[0xE012] = 120
		f.regs[0xE013] = 28
		f.regs[0xE014] = 3 // -3 mV/°C/2V!
		return nil
	}
	if reg == 0xE004 && val == 4 {
		// Restore factory LI preset on rollback.
		f.regs[0xE011] = 0
		f.regs[0xE013] = 0
		f.regs[0xE014] = 0
		return nil
	}
	if reg >= 0xE005 && reg <= 0xE00E {
		if err := f.checkMonotonic(); err != nil {
			f.regs[reg] = prev
			return err
		}
	}
	return nil
}

func (f *fakeRoverTransport) WriteMultipleRegisters(_ context.Context, startReg uint16, values []uint16) error {
	for i, val := range values {
		reg := startReg + uint16(i)
		f.writeLog = append(f.writeLog, reg)
		if f.failWriteReg == reg {
			return fmt.Errorf("modbus exception 0x03 on 0x10 at 0x%04X", reg)
		}
		if f.ignoreWriteReg == reg {
			continue
		}
		f.regs[reg] = val
	}
	return f.checkMonotonic()
}

func TestApplyRoverProfileDryRunMakesZeroWrites(t *testing.T) {
	fake := newLiveCottageFakeRover()
	res, err := ApplyRoverProfile(context.Background(), fake, ConservativeLFP170Target(), true, 0)
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !res.DryRun || len(fake.writeLog) != 0 || len(res.Executed) != 0 {
		t.Fatalf("dry-run must execute zero writes, got writeLog=%v", fake.writeLog)
	}
	if len(res.PlannedWrites) < 8 {
		t.Fatalf("expected planned writes for LI -> USER transition, got %d", len(res.PlannedWrites))
	}
}

func TestApplyRoverProfileLiveMonotonicAndUserResetRecovery(t *testing.T) {
	fake := newLiveCottageFakeRover()
	fake.resetOnUserEnter = true

	res, err := ApplyRoverProfile(context.Background(), fake, ConservativeLFP170Target(), false, 0)
	if err != nil {
		t.Fatalf("ApplyRoverProfile failed: %v", err)
	}
	if !res.Verified || res.RolledBack {
		t.Fatalf("expected verified without rollback, got verified=%v rolledBack=%v", res.Verified, res.RolledBack)
	}
	if res.After.HealthStatus != "optimal" {
		t.Fatalf("expected optimal health status after USER apply, got %s (%v)", res.After.HealthStatus, res.After.HealthWarnings)
	}
	if res.After.TempCompCoeff == nil || *res.After.TempCompCoeff != 0 {
		t.Fatalf("expected TempComp=0, got %v", res.After.TempCompCoeff)
	}
	if res.After.BoostV != 14.2 || res.After.FloatV != 13.4 || res.After.BoostDurationMin != 60 {
		t.Fatalf("unexpected final profile: %+v", res.After)
	}
}

func TestApplyRoverProfileRollsBackToLIWhenTempCompCannotBeZeroed(t *testing.T) {
	fake := newLiveCottageFakeRover()
	fake.resetOnUserEnter = true
	fake.ignoreWriteReg = 0xE014 // Simulate stubborn firmware that silently ignores 0xE014=0 (leaving -3 mV!)

	res, err := ApplyRoverProfile(context.Background(), fake, ConservativeLFP170Target(), false, 0)
	if err == nil {
		t.Fatalf("expected error when TempComp fails to read back as 0")
	}
	if res == nil || !res.RolledBack || res.Verified {
		t.Fatalf("expected automatic rollback to LI, got %+v", res)
	}
	if fake.regs[0xE004] != 4 {
		t.Fatalf("expected controller rolled back to LI (4), got %d", fake.regs[0xE004])
	}
}

func TestHandleIncomingChunkWriteSingle0x06(t *testing.T) {
	c := NewClient(ClientConfig{DeviceID: 0xFF})
	// Build a valid 8-byte Modbus 0x06 echo frame: [FF, 06, E0, 14, 00, 00, CRCLo, CRCHi]
	frame := modbus.BuildWriteSingleRequest(0xFF, 0xE014, 0)
	// Deliver split across two BLE notification chunks.
	c.handleIncomingChunk(frame[:3])
	c.handleIncomingChunk(frame[3:])

	select {
	case got := <-c.respChan:
		if len(got) != 8 || got[1] != 0x06 || !modbus.ValidateCRC(got) {
			t.Fatalf("unexpected reassembled 0x06 frame: %X", got)
		}
	default:
		t.Fatalf("expected 8-byte 0x06 frame to be reassembled cleanly")
	}
}
