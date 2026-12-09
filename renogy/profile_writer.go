package renogy

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"renology/models"
)

// RoverModbusTransport abstracts the minimal read/write Modbus operations
// required to safely inspect, apply, verify, and roll back a Rover charge
// profile. *Client implements this interface over live BLE GATT.
type RoverModbusTransport interface {
	ReadExtendedProfile(ctx context.Context) (*models.ControllerChargeProfile, error)
	WriteSingleRegister(ctx context.Context, reg, val uint16) error
	WriteMultipleRegisters(ctx context.Context, startReg uint16, values []uint16) error
}

// RoverProfileTarget defines a validated custom LiFePO4 target profile for a
// Renogy Rover MPPT controller (0xE004–0xE014).
type RoverProfileTarget struct {
	Name                 string  `json:"name"`
	Description          string  `json:"description"`
	SystemVoltageV       int     `json:"system_voltage_v"`
	BatteryTypeCode      uint16  `json:"battery_type_code"`
	OverVoltageV         float64 `json:"over_voltage_v"`
	ChargingLimitV       float64 `json:"charging_limit_v"`
	EqualizeV            float64 `json:"equalize_v"`
	BoostV               float64 `json:"boost_v"`
	FloatV               float64 `json:"float_v"`
	BoostReturnV         float64 `json:"boost_return_v"`
	OverDischargeReturnV float64 `json:"over_discharge_return_v"`
	UnderVoltageWarnV    float64 `json:"under_voltage_warn_v"`
	OverDischargeV       float64 `json:"over_discharge_v"`
	OverDischargeLimitV  float64 `json:"over_discharge_limit_v"`
	EqualizeDurationMin  int     `json:"equalize_duration_min"`
	BoostDurationMin     int     `json:"boost_duration_min"`
	EqualizeIntervalDays int     `json:"equalize_interval_days"`
	TempCompCoeff        int     `json:"temp_comp_coeff"`
}

// RegisterWrite represents a single planned or executed Modbus 0x06 write.
type RegisterWrite struct {
	Register    uint16 `json:"register"`
	RegisterHex string `json:"register_hex"`
	Name        string `json:"name"`
	Before      string `json:"before"`
	After       string `json:"after"`
	RawValue    uint16 `json:"raw_value"`
}

// ProfileApplyResult captures the full before/after audit trail for a dry-run
// or live guarded Rover EEPROM profile update.
type ProfileApplyResult struct {
	DryRun        bool                            `json:"dry_run"`
	Target        RoverProfileTarget              `json:"target"`
	Before        *models.ControllerChargeProfile `json:"before"`
	After         *models.ControllerChargeProfile `json:"after,omitempty"`
	PlannedWrites []RegisterWrite                 `json:"planned_writes"`
	Executed      []RegisterWrite                 `json:"executed,omitempty"`
	Verified      bool                            `json:"verified"`
	RolledBack    bool                            `json:"rolled_back"`
	RollbackError string                          `json:"rollback_error,omitempty"`
}

// ConservativeLFP170Target returns the approved conservative longevity USER
// profile for the cottage Renogy 12V 170Ah LiFePO4 (RNG-BATT-LFP-12-170) pack.
func ConservativeLFP170Target() RoverProfileTarget {
	return RoverProfileTarget{
		Name:                 "lfp-170-conservative",
		Description:          "USER mode (0xE004=0) conservative longevity profile for Renogy 12V 170Ah LiFePO4 (Boost 14.2V/60m, Float 13.4V, OVD 14.8V, ChgLim 14.6V, Eq OFF, TempComp 0)",
		SystemVoltageV:       12,
		BatteryTypeCode:      0, // 0 = Self-customized / USER on SRNE/Renogy Rover
		OverVoltageV:         14.8,
		ChargingLimitV:       14.6,
		EqualizeV:            14.2,
		BoostV:               14.2,
		FloatV:               13.4,
		BoostReturnV:         13.2,
		OverDischargeReturnV: 12.6,
		UnderVoltageWarnV:    12.0,
		OverDischargeV:       11.5,
		OverDischargeLimitV:  10.8,
		EqualizeDurationMin:  0,
		BoostDurationMin:     60,
		EqualizeIntervalDays: 0,
		TempCompCoeff:        0,
	}
}

// ProfilePresetByName resolves a named preset for CLI usage.
func ProfilePresetByName(name string) (RoverProfileTarget, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "lfp-170-conservative", "lfp170", "conservative":
		return ConservativeLFP170Target(), nil
	default:
		return RoverProfileTarget{}, fmt.Errorf("unknown rover profile preset %q (supported: lfp-170-conservative)", name)
	}
}

// Validate enforces strict LiFePO4 electrical bounds and Renogy Rover hardware
// monotonic register ordering invariants before any EEPROM write is allowed.
func (t RoverProfileTarget) Validate() error {
	if t.SystemVoltageV != 12 {
		return fmt.Errorf("only 12V targets are supported by guarded writer (got %dV)", t.SystemVoltageV)
	}
	if t.BatteryTypeCode != 0 && t.BatteryTypeCode != 5 {
		return fmt.Errorf("target battery type must be USER (0 or 5), got %d", t.BatteryTypeCode)
	}
	if t.TempCompCoeff != 0 {
		return fmt.Errorf("temp compensation MUST be 0 mV/°C/2V for LiFePO4 (got %d)", t.TempCompCoeff)
	}
	if t.EqualizeDurationMin != 0 || t.EqualizeIntervalDays != 0 {
		return fmt.Errorf("equalisation MUST be disabled (0m / 0d) for LiFePO4 (got %dm / %dd)", t.EqualizeDurationMin, t.EqualizeIntervalDays)
	}
	if t.BoostDurationMin < 10 || t.BoostDurationMin > 180 {
		return fmt.Errorf("boost duration %d min out of safe LFP range (10–180 min)", t.BoostDurationMin)
	}
	// LFP hard safety ceilings
	if t.OverVoltageV < 14.6 || t.OverVoltageV > 15.2 {
		return fmt.Errorf("over-voltage disconnect %.1fV out of safe LFP range (14.6–15.2V)", t.OverVoltageV)
	}
	if t.ChargingLimitV < 14.2 || t.ChargingLimitV > 14.6 {
		return fmt.Errorf("charging limit %.1fV out of safe 170Ah LFP range (14.2–14.6V)", t.ChargingLimitV)
	}
	if t.BoostV < 13.8 || t.BoostV > 14.4 {
		return fmt.Errorf("boost voltage %.1fV out of safe LFP range (13.8–14.4V)", t.BoostV)
	}
	if t.FloatV < 13.2 || t.FloatV > 13.6 {
		return fmt.Errorf("float voltage %.1fV out of safe LFP range (13.2–13.6V)", t.FloatV)
	}
	if t.OverDischargeLimitV < 10.4 {
		return fmt.Errorf("over-discharge limit %.1fV too close to 10.0V BMS sleep cutoff", t.OverDischargeLimitV)
	}

	// Rover monotonic ordering invariants (required by SRNE/Renogy firmware):
	// OVD >= ChargeLimit >= Equalize >= Boost >= Float > BoostReturn > ODReturn > UnderV > OD > ODLimit
	if t.OverVoltageV < t.ChargingLimitV {
		return fmt.Errorf("OVD (%.1fV) must be >= ChargingLimit (%.1fV)", t.OverVoltageV, t.ChargingLimitV)
	}
	if t.ChargingLimitV < t.EqualizeV {
		return fmt.Errorf("ChargingLimit (%.1fV) must be >= Equalize (%.1fV)", t.ChargingLimitV, t.EqualizeV)
	}
	if t.EqualizeV < t.BoostV {
		return fmt.Errorf("Equalize (%.1fV) must be >= Boost (%.1fV)", t.EqualizeV, t.BoostV)
	}
	if t.BoostV < t.FloatV {
		return fmt.Errorf("Boost (%.1fV) must be >= Float (%.1fV)", t.BoostV, t.FloatV)
	}
	if t.FloatV <= t.BoostReturnV {
		return fmt.Errorf("Float (%.1fV) must be > BoostReturn (%.1fV)", t.FloatV, t.BoostReturnV)
	}
	if t.BoostReturnV <= t.OverDischargeReturnV {
		return fmt.Errorf("BoostReturn (%.1fV) must be > OverDischargeReturn (%.1fV)", t.BoostReturnV, t.OverDischargeReturnV)
	}
	if t.OverDischargeReturnV <= t.UnderVoltageWarnV {
		return fmt.Errorf("OverDischargeReturn (%.1fV) must be > UnderVoltageWarn (%.1fV)", t.OverDischargeReturnV, t.UnderVoltageWarnV)
	}
	if t.UnderVoltageWarnV <= t.OverDischargeV {
		return fmt.Errorf("UnderVoltageWarn (%.1fV) must be > OverDischarge (%.1fV)", t.UnderVoltageWarnV, t.OverDischargeV)
	}
	if t.OverDischargeV <= t.OverDischargeLimitV {
		return fmt.Errorf("OverDischarge (%.1fV) must be > OverDischargeLimit (%.1fV)", t.OverDischargeV, t.OverDischargeLimitV)
	}
	return nil
}

func decVToRaw(v float64) uint16 {
	return uint16(math.Round(v * 10.0))
}

func sameV(a, b float64) bool {
	return math.Abs(a-b) < 0.05
}

type voltRegSpec struct {
	reg     uint16
	name    string
	curV    float64
	targetV float64
}

// PlanVoltageWrites computes a monotonic-safe ordering of single-register (0x06)
// voltage writes between current and target so Rover firmware ordering checks
// never reject an intermediate state with Modbus Exception 0x03.
func PlanVoltageWrites(cur *models.ControllerChargeProfile, t RoverProfileTarget) []RegisterWrite {
	specs := []voltRegSpec{
		{0xE005, "Over-Voltage Disconnect", cur.OverVoltageV, t.OverVoltageV},
		{0xE006, "Charging Limit Voltage", cur.ChargingLimitV, t.ChargingLimitV},
		{0xE007, "Equalisation Voltage", cur.EqualizeV, t.EqualizeV},
		{0xE008, "Boost Voltage", cur.BoostV, t.BoostV},
		{0xE009, "Float Voltage", cur.FloatV, t.FloatV},
		{0xE00A, "Boost Return Voltage", cur.BoostReturnV, t.BoostReturnV},
		{0xE00B, "Over-Discharge Return", cur.OverDischargeReturnV, t.OverDischargeReturnV},
		{0xE00C, "Under-Voltage Warning", cur.UnderVoltageWarnV, t.UnderVoltageWarnV},
		{0xE00D, "Over-Discharge Voltage", cur.OverDischargeV, t.OverDischargeV},
		{0xE00E, "Over-Discharge Limit", cur.OverDischargeLimitV, t.OverDischargeLimitV},
	}

	var writes []RegisterWrite
	// Pass 1: Lowered registers in DESCENDING address order (0xE00E -> 0xE005),
	// so smaller thresholds move down before larger thresholds drop towards them.
	for i := len(specs) - 1; i >= 0; i-- {
		s := specs[i]
		if !sameV(s.curV, s.targetV) && s.targetV < s.curV {
			writes = append(writes, RegisterWrite{
				Register:    s.reg,
				RegisterHex: fmt.Sprintf("0x%04X", s.reg),
				Name:        s.name,
				Before:      fmt.Sprintf("%.1fV", s.curV),
				After:       fmt.Sprintf("%.1fV", s.targetV),
				RawValue:    decVToRaw(s.targetV),
			})
		}
	}
	// Pass 2: Raised registers in ASCENDING address order (0xE005 -> 0xE00E),
	// so larger thresholds move up before smaller thresholds rise towards them.
	for i := 0; i < len(specs); i++ {
		s := specs[i]
		if !sameV(s.curV, s.targetV) && s.targetV > s.curV {
			writes = append(writes, RegisterWrite{
				Register:    s.reg,
				RegisterHex: fmt.Sprintf("0x%04X", s.reg),
				Name:        s.name,
				Before:      fmt.Sprintf("%.1fV", s.curV),
				After:       fmt.Sprintf("%.1fV", s.targetV),
				RawValue:    decVToRaw(s.targetV),
			})
		}
	}
	return writes
}

// PlanWrites returns the complete ordered set of register writes for dry-run
// preview and audit logging.
func PlanWrites(cur *models.ControllerChargeProfile, t RoverProfileTarget) []RegisterWrite {
	var plan []RegisterWrite

	// 1. Switch Battery Type to USER (0) first so custom registers unlock.
	if cur.BatteryTypeCode != t.BatteryTypeCode {
		plan = append(plan, RegisterWrite{
			Register:    0xE004,
			RegisterHex: "0xE004",
			Name:        "Battery Type",
			Before:      fmt.Sprintf("%d (%s)", cur.BatteryTypeCode, cur.BatteryType),
			After:       fmt.Sprintf("%d (User / Custom)", t.BatteryTypeCode),
			RawValue:    t.BatteryTypeCode,
		})
	}

	// 2. Immediately enforce LiFePO4 safety zeros (Temp Comp = 0, Equalise = 0m/0d).
	tcBefore := "unknown"
	if cur.TempCompCoeff != nil {
		tcBefore = fmt.Sprintf("-%d mV/°C/2V", *cur.TempCompCoeff)
		if *cur.TempCompCoeff == 0 {
			tcBefore = "0 (OFF)"
		}
	}
	plan = append(plan,
		RegisterWrite{
			Register:    0xE014,
			RegisterHex: "0xE014",
			Name:        "Temp Compensation Coeff",
			Before:      tcBefore,
			After:       "0 (OFF)",
			RawValue:    uint16(t.TempCompCoeff),
		},
		RegisterWrite{
			Register:    0xE011,
			RegisterHex: "0xE011",
			Name:        "Equalisation Duration",
			Before:      fmt.Sprintf("%d min", cur.EqualizeDurationMin),
			After:       fmt.Sprintf("%d min (OFF)", t.EqualizeDurationMin),
			RawValue:    uint16(t.EqualizeDurationMin),
		},
		RegisterWrite{
			Register:    0xE013,
			RegisterHex: "0xE013",
			Name:        "Equalisation Interval",
			Before:      fmt.Sprintf("%d days", cur.EqualizeIntervalDays),
			After:       fmt.Sprintf("%d days (OFF)", t.EqualizeIntervalDays),
			RawValue:    uint16(t.EqualizeIntervalDays),
		},
	)

	// 3. Monotonic-safe voltage setpoints.
	plan = append(plan, PlanVoltageWrites(cur, t)...)

	// 4. Boost duration.
	if cur.BoostDurationMin != t.BoostDurationMin {
		plan = append(plan, RegisterWrite{
			Register:    0xE012,
			RegisterHex: "0xE012",
			Name:        "Boost Duration",
			Before:      fmt.Sprintf("%d min", cur.BoostDurationMin),
			After:       fmt.Sprintf("%d min", t.BoostDurationMin),
			RawValue:    uint16(t.BoostDurationMin),
		})
	}
	return plan
}

// VerifyProfile checks that a read-back Rover profile matches target exactly
// and satisfies every LiFePO4 safety invariant.
func VerifyProfile(got *models.ControllerChargeProfile, t RoverProfileTarget) error {
	if got == nil {
		return fmt.Errorf("read-back profile is nil")
	}
	if !got.ExtendedProfileRead || got.TempCompCoeff == nil {
		return fmt.Errorf("extended register 0xE014 (Temp Comp) could not be verified on read-back")
	}
	if *got.TempCompCoeff != t.TempCompCoeff {
		return fmt.Errorf("Temp Comp mismatch: got %d, want %d", *got.TempCompCoeff, t.TempCompCoeff)
	}
	if got.EqualizeDurationMin != t.EqualizeDurationMin {
		return fmt.Errorf("Equalise Duration mismatch: got %dm, want %dm", got.EqualizeDurationMin, t.EqualizeDurationMin)
	}
	if got.EqualizeIntervalDays != t.EqualizeIntervalDays {
		return fmt.Errorf("Equalise Interval mismatch: got %dd, want %dd", got.EqualizeIntervalDays, t.EqualizeIntervalDays)
	}
	if got.BatteryTypeCode != t.BatteryTypeCode {
		return fmt.Errorf("Battery Type mismatch: got %d (%s), want %d", got.BatteryTypeCode, got.BatteryType, t.BatteryTypeCode)
	}
	checks := []struct {
		name string
		got  float64
		want float64
	}{
		{"OverVoltageV", got.OverVoltageV, t.OverVoltageV},
		{"ChargingLimitV", got.ChargingLimitV, t.ChargingLimitV},
		{"EqualizeV", got.EqualizeV, t.EqualizeV},
		{"BoostV", got.BoostV, t.BoostV},
		{"FloatV", got.FloatV, t.FloatV},
		{"BoostReturnV", got.BoostReturnV, t.BoostReturnV},
		{"OverDischargeReturnV", got.OverDischargeReturnV, t.OverDischargeReturnV},
		{"UnderVoltageWarnV", got.UnderVoltageWarnV, t.UnderVoltageWarnV},
		{"OverDischargeV", got.OverDischargeV, t.OverDischargeV},
		{"OverDischargeLimitV", got.OverDischargeLimitV, t.OverDischargeLimitV},
	}
	for _, c := range checks {
		if !sameV(c.got, c.want) {
			return fmt.Errorf("%s mismatch: got %.1fV, want %.1fV", c.name, c.got, c.want)
		}
	}
	if got.BoostDurationMin != t.BoostDurationMin {
		return fmt.Errorf("BoostDurationMin mismatch: got %dm, want %dm", got.BoostDurationMin, t.BoostDurationMin)
	}
	return nil
}

// ApplyRoverProfile inspects the live Rover 0xE002–0xE014 registers and, when
// dryRun is false, executes the guarded USER-mode profile update with post-write
// read-back verification and automatic rollback to LI (code 4) on any failure.
func ApplyRoverProfile(ctx context.Context, transport RoverModbusTransport, target RoverProfileTarget, dryRun bool, settleDelay time.Duration) (*ProfileApplyResult, error) {
	if err := target.Validate(); err != nil {
		return nil, fmt.Errorf("invalid target profile: %w", err)
	}
	before, err := transport.ReadExtendedProfile(ctx)
	if err != nil {
		return nil, fmt.Errorf("read current 0xE002–0xE014 profile: %w", err)
	}
	if !before.ExtendedProfileRead || before.TempCompCoeff == nil {
		return nil, fmt.Errorf("refusing to proceed: controller did not return register 0xE014 (Temp Comp); cannot guarantee safe USER mode with RTS attached")
	}
	if before.RecognizedVoltageV != target.SystemVoltageV {
		return nil, fmt.Errorf("system voltage mismatch: controller recognised %dV, target is %dV", before.RecognizedVoltageV, target.SystemVoltageV)
	}

	plan := PlanWrites(before, target)
	res := &ProfileApplyResult{
		DryRun:        dryRun,
		Target:        target,
		Before:        before,
		PlannedWrites: plan,
	}
	if dryRun {
		return res, nil
	}

	rollbackToLI := func(cause error) (*ProfileApplyResult, error) {
		res.RolledBack = true
		if rbErr := transport.WriteSingleRegister(ctx, 0xE004, 4); rbErr != nil {
			res.RollbackError = fmt.Sprintf("failed writing 0xE004=4 (LI): %v", rbErr)
			return res, fmt.Errorf("profile apply failed (%v) AND automatic LI rollback failed: %v", cause, rbErr)
		}
		if settleDelay > 0 {
			time.Sleep(settleDelay)
		}
		if afterRB, rbReadErr := transport.ReadExtendedProfile(ctx); rbReadErr == nil {
			res.After = afterRB
		} else {
			res.RollbackError = fmt.Sprintf("rollback write succeeded but read-back failed: %v", rbReadErr)
		}
		return res, fmt.Errorf("profile apply failed and automatically rolled back to LI (code 4): %w", cause)
	}

	execWrite := func(w RegisterWrite) error {
		if err := transport.WriteSingleRegister(ctx, w.Register, w.RawValue); err != nil {
			return fmt.Errorf("write %s (%s=%s): %w", w.RegisterHex, w.Name, w.After, err)
		}
		res.Executed = append(res.Executed, w)
		if settleDelay > 0 {
			time.Sleep(settleDelay)
		}
		return nil
	}

	// Step 1: Enter USER mode (0xE004 = 0) if not already there.
	if before.BatteryTypeCode != target.BatteryTypeCode {
		if err := execWrite(RegisterWrite{
			Register:    0xE004,
			RegisterHex: "0xE004",
			Name:        "Battery Type",
			Before:      fmt.Sprintf("%d (%s)", before.BatteryTypeCode, before.BatteryType),
			After:       fmt.Sprintf("%d (User / Custom)", target.BatteryTypeCode),
			RawValue:    target.BatteryTypeCode,
		}); err != nil {
			// Failed before leaving original preset; no rollback needed.
			return res, err
		}
	}

	// Step 2: Immediately write LiFePO4 safety zeros (Temp Comp = 0, Equalise = 0m / 0d).
	safetyZeros := []RegisterWrite{
		{Register: 0xE014, RegisterHex: "0xE014", Name: "Temp Compensation Coeff", After: "0 (OFF)", RawValue: uint16(target.TempCompCoeff)},
		{Register: 0xE011, RegisterHex: "0xE011", Name: "Equalisation Duration", After: "0 min (OFF)", RawValue: uint16(target.EqualizeDurationMin)},
		{Register: 0xE013, RegisterHex: "0xE013", Name: "Equalisation Interval", After: "0 days (OFF)", RawValue: uint16(target.EqualizeIntervalDays)},
	}
	for _, w := range safetyZeros {
		if err := execWrite(w); err != nil {
			return rollbackToLI(err)
		}
	}

	// Step 3: Re-read post-USER registers so voltage transition ordering matches
	// whatever defaults the Rover firmware loaded upon switching to USER.
	postUser, err := transport.ReadExtendedProfile(ctx)
	if err != nil {
		return rollbackToLI(fmt.Errorf("post-USER read-back failed: %w", err))
	}

	// Step 4: Apply monotonic-safe voltage setpoints and Boost duration via 0x06.
	for _, w := range PlanVoltageWrites(postUser, target) {
		if err := execWrite(w); err != nil {
			return rollbackToLI(err)
		}
	}
	if postUser.BoostDurationMin != target.BoostDurationMin {
		if err := execWrite(RegisterWrite{
			Register:    0xE012,
			RegisterHex: "0xE012",
			Name:        "Boost Duration",
			Before:      fmt.Sprintf("%d min", postUser.BoostDurationMin),
			After:       fmt.Sprintf("%d min", target.BoostDurationMin),
			RawValue:    uint16(target.BoostDurationMin),
		}); err != nil {
			return rollbackToLI(err)
		}
	}

	// Step 5: Settle, read back full 0xE002–0xE014 block, and verify every register.
	// If single-register 0x06 writes didn't commit on this firmware, try one
	// atomic Function 0x10 (Write Multiple Registers 0xE004..0xE014) block write
	// preserving 0xE00F/0xE010 before falling back to automatic LI rollback.
	if settleDelay > 0 {
		time.Sleep(settleDelay)
	}
	after, err := transport.ReadExtendedProfile(ctx)
	if err != nil {
		return rollbackToLI(fmt.Errorf("final verification read-back failed: %w", err))
	}
	if verifyErr := VerifyProfile(after, target); verifyErr != nil {
		rawE00F := postUser.RawE00F
		if rawE00F == 0 {
			rawE00F = before.RawE00F
		}
		if rawE00F == 0 {
			rawE00F = 0x6432
		}
		rawE010 := postUser.RawE010
		if rawE010 == 0 {
			rawE010 = before.RawE010
		}
		if rawE010 == 0 {
			rawE010 = 5
		}
		block := []uint16{
			target.BatteryTypeCode,                 // 0xE004
			decVToRaw(target.OverVoltageV),         // 0xE005
			decVToRaw(target.ChargingLimitV),       // 0xE006
			decVToRaw(target.EqualizeV),            // 0xE007
			decVToRaw(target.BoostV),               // 0xE008
			decVToRaw(target.FloatV),               // 0xE009
			decVToRaw(target.BoostReturnV),         // 0xE00A
			decVToRaw(target.OverDischargeReturnV), // 0xE00B
			decVToRaw(target.UnderVoltageWarnV),    // 0xE00C
			decVToRaw(target.OverDischargeV),       // 0xE00D
			decVToRaw(target.OverDischargeLimitV),  // 0xE00E
			rawE00F,                                // 0xE00F (preserved)
			rawE010,                                // 0xE010 (preserved)
			uint16(target.EqualizeDurationMin),     // 0xE011
			uint16(target.BoostDurationMin),        // 0xE012
			uint16(target.EqualizeIntervalDays),    // 0xE013
			uint16(target.TempCompCoeff),           // 0xE014
		}
		if multiErr := transport.WriteMultipleRegisters(ctx, 0xE004, block); multiErr != nil {
			return rollbackToLI(fmt.Errorf("0x06 verification failed (%v) and 0x10 fallback failed: %w", verifyErr, multiErr))
		}
		if settleDelay > 0 {
			time.Sleep(settleDelay)
		}
		after, err = transport.ReadExtendedProfile(ctx)
		if err != nil {
			return rollbackToLI(fmt.Errorf("post-0x10 verification read-back failed: %w", err))
		}
		if err := VerifyProfile(after, target); err != nil {
			return rollbackToLI(fmt.Errorf("final verification failed after 0x10 write: %w", err))
		}
	}
	res.After = after
	res.Verified = true
	return res, nil
}
