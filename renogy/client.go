package renogy

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"renology/modbus"
	"renology/models"
	"renology/storage"

	"tinygo.org/x/bluetooth"
)

const (
	UUIDServiceWrite = "0000ffd0-0000-1000-8000-00805f9b34fb"
	UUIDCharWrite    = "0000ffd1-0000-1000-8000-00805f9b34fb"
	UUIDServiceRead  = "0000fff0-0000-1000-8000-00805f9b34fb"
	UUIDCharNotify   = "0000fff1-0000-1000-8000-00805f9b34fb"
)

// ClientConfig holds configuration for the Renogy BLE client.
type ClientConfig struct {
	TargetMAC    string
	DeviceID     byte
	PollInterval time.Duration
	Storage      *storage.Storage
	Verbose      bool
}

// Client manages the BLE connection, Modbus requests, and polling loop.
type Client struct {
	config  ClientConfig
	adapter *bluetooth.Adapter

	mu                  sync.Mutex
	device              *bluetooth.Device
	writeChar           *bluetooth.DeviceCharacteristic
	notifyChar          *bluetooth.DeviceCharacteristic
	cachedModel         string
	cachedRatedVolt     int
	cachedRatedAmp      int
	cachedBatteryType   string
	cachedProfile       *models.ControllerChargeProfile
	staticInfoAttempted bool
	latestTelem         *models.Telemetry
	respChan            chan []byte
	chunkBuffer         []byte
	expectedLen         int
	isConnected         bool
}

const interFrameDelay = 100 * time.Millisecond

// NewClient initializes a new Renogy client.
func NewClient(cfg ClientConfig) *Client {
	if cfg.DeviceID == 0 {
		cfg.DeviceID = 0xFF // Default Renogy Modbus broadcast address
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 5 * time.Second
	}
	return &Client{
		config:      cfg,
		adapter:     bluetooth.DefaultAdapter,
		respChan:    make(chan []byte, 10),
		chunkBuffer: make([]byte, 0, 256),
	}
}

// Start runs the main polling engine until context is canceled.
func (c *Client) Start(ctx context.Context) error {
	if err := c.adapter.Enable(); err != nil {
		return fmt.Errorf("failed to enable bluetooth adapter: %w", err)
	}

	backoff := 2 * time.Second
	const maxBackoff = 15 * time.Second

	for {
		select {
		case <-ctx.Done():
			c.Disconnect()
			return nil
		default:
		}

		log.Printf("[Renogy] Scanning for device %s...", c.config.TargetMAC)
		scanResult, err := c.scanForDevice(ctx, 10*time.Second)
		if err != nil {
			log.Printf("[Renogy] Scan issue: %v. Retrying in %v...", err, backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return nil
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		log.Printf("[Renogy] Found device: %s [%s] (RSSI: %d dBm)",
			scanResult.LocalName(), scanResult.Address.String(), scanResult.RSSI)

		if scanResult.RSSI < -95 {
			log.Printf("[Renogy] Note: Signal (%d dBm) is near or below CC2541 hardware receiver threshold (-94 dBm). If connection aborts, bring receiver closer or verify phone app is closed.", scanResult.RSSI)
		}

		// Wait briefly after scanning to let BlueZ and radio settle
		time.Sleep(400 * time.Millisecond)

		err = c.connectAndSetup(scanResult.Address)
		if err != nil {
			if c.config.Storage != nil {
				_ = c.config.Storage.RecordRFMeasurement(time.Now(), scanResult.Address.String(), strings.TrimSpace(scanResult.LocalName()), int(scanResult.RSSI), false, err.Error())
			}
			log.Printf("[Renogy] Connection failed (RSSI: %d dBm): %v. Retrying in %v...", scanResult.RSSI, err, backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return nil
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		// Successfully connected!
		deviceName := strings.TrimSpace(scanResult.LocalName())
		if c.config.Storage != nil {
			_ = c.config.Storage.RecordRFMeasurement(time.Now(), scanResult.Address.String(), deviceName, int(scanResult.RSSI), true, "")
		}
		backoff = 2 * time.Second
		log.Printf("*******************************************************************************")
		log.Printf("[Renogy] >>> CONNECTION ESTABLISHED at RSSI %d dBm! <<<", scanResult.RSSI)
		log.Printf("[Renogy] Starting 5-second Modbus telemetry polling loop...")
		log.Printf("*******************************************************************************")

		if err := c.pollLoop(ctx, deviceName, scanResult.Address.String(), int(scanResult.RSSI)); err != nil {
			log.Printf("[Renogy] Polling ended: %v. Reconnecting...", err)
			c.Disconnect()
		}
	}
}

// scanForDevice looks for the target device by MAC address or Renogy name prefix.
func (c *Client) scanForDevice(ctx context.Context, timeout time.Duration) (bluetooth.ScanResult, error) {
	foundChan := make(chan bluetooth.ScanResult, 1)
	scanErrChan := make(chan error, 1)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	// BlueZ adapter.Scan() is synchronous and blocking; run it in a worker goroutine
	go func() {
		err := c.adapter.Scan(func(ad *bluetooth.Adapter, result bluetooth.ScanResult) {
			mac := result.Address.String()
			// Match TargetMAC strictly when configured so we never attach to a neighbour's BT-TH-* dongle.
			match := false
			if c.config.TargetMAC != "" {
				match = strings.EqualFold(mac, c.config.TargetMAC)
			} else {
				match = strings.HasPrefix(result.LocalName(), "BT-TH-")
			}
			if match {
				_ = ad.StopScan()
				select {
				case foundChan <- result:
				default:
				}
			}
		})
		if err != nil {
			select {
			case scanErrChan <- err:
			default:
			}
		}
	}()

	select {
	case res := <-foundChan:
		_ = c.adapter.StopScan()
		return res, nil
	case err := <-scanErrChan:
		return bluetooth.ScanResult{}, fmt.Errorf("adapter scan error: %w", err)
	case <-timer.C:
		_ = c.adapter.StopScan()
		return bluetooth.ScanResult{}, fmt.Errorf("timeout waiting for device advertisement")
	case <-ctx.Done():
		_ = c.adapter.StopScan()
		return bluetooth.ScanResult{}, ctx.Err()
	}
}

// connectAndSetup connects to the peripheral, discovers services, and sets up GATT.
func (c *Client) connectAndSetup(addr bluetooth.Address) error {
	var device bluetooth.Device
	var err error
	for attempt := 1; attempt <= 2; attempt++ {
		device, err = c.adapter.Connect(addr, bluetooth.ConnectionParams{})
		if err == nil {
			break
		}
		if attempt < 2 {
			time.Sleep(600 * time.Millisecond)
		}
	}
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}

	services, err := device.DiscoverServices(nil)
	if err != nil {
		_ = device.Disconnect()
		return fmt.Errorf("discover services: %w", err)
	}

	var writeFound, notifyFound bool
	var writeChar, notifyChar bluetooth.DeviceCharacteristic

	for _, s := range services {
		sUUID := strings.ToLower(s.UUID().String())
		chars, err := s.DiscoverCharacteristics(nil)
		if err != nil {
			continue
		}

		for _, ch := range chars {
			cUUID := strings.ToLower(ch.UUID().String())
			// Write characteristic: must be 0000ffd1 under 0000ffd0
			if sUUID == UUIDServiceWrite && (cUUID == UUIDCharWrite || strings.HasPrefix(cUUID, "0000ffd1")) {
				writeChar = ch
				writeFound = true
				if c.config.Verbose {
					log.Printf("[Renogy] Found Write characteristic: %s in service %s", cUUID, sUUID)
				}
			}
			// Notify characteristic: must be 0000fff1 under 0000fff0
			if sUUID == UUIDServiceRead && (cUUID == UUIDCharNotify || strings.HasPrefix(cUUID, "0000fff1")) {
				notifyChar = ch
				notifyFound = true
				if c.config.Verbose {
					log.Printf("[Renogy] Found Notify characteristic: %s in service %s", cUUID, sUUID)
				}
			}
		}
	}

	if !writeFound || !notifyFound {
		_ = device.Disconnect()
		return fmt.Errorf("missing required characteristics (writeFound=%v, notifyFound=%v)", writeFound, notifyFound)
	}

	// Enable notifications on RX characteristic
	err = notifyChar.EnableNotifications(func(buf []byte) {
		c.handleIncomingChunk(buf)
	})
	if err != nil {
		_ = device.Disconnect()
		return fmt.Errorf("enable notifications: %w", err)
	}

	// Commit state under short-lived lock
	c.mu.Lock()
	c.device = &device
	c.writeChar = &writeChar
	c.notifyChar = &notifyChar
	c.chunkBuffer = c.chunkBuffer[:0]
	c.expectedLen = 0
	c.isConnected = true
	c.mu.Unlock()

	return nil
}

// handleIncomingChunk reassembles incoming BLE notification chunks into full Modbus frames.
func (c *Client) handleIncomingChunk(chunk []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(chunk) == 0 {
		return
	}

	if c.config.Verbose {
		log.Printf("[Renogy] RX Chunk (%d bytes): %X", len(chunk), chunk)
	}

	// Memory guard: reset buffer if corrupted garbage exceeds 512 bytes
	if len(c.chunkBuffer) > 512 {
		c.chunkBuffer = c.chunkBuffer[:0]
		c.expectedLen = 0
	}

	c.chunkBuffer = append(c.chunkBuffer, chunk...)

	// Scan buffer for DeviceID preamble to discard any framing garbage or noise via in-place shift
	startIdx := 0
	for startIdx < len(c.chunkBuffer) && c.chunkBuffer[startIdx] != c.config.DeviceID {
		startIdx++
	}
	if startIdx > 0 {
		copy(c.chunkBuffer, c.chunkBuffer[startIdx:])
		c.chunkBuffer = c.chunkBuffer[:len(c.chunkBuffer)-startIdx]
	}

	if len(c.chunkBuffer) >= 3 && c.expectedLen == 0 {
		funcCode := c.chunkBuffer[1]
		if (funcCode & 0x80) != 0 {
			// Modbus Exception Response: [DeviceID, FuncCode|0x80, ExceptionCode, CRCLo, CRCHi] (5 bytes)
			c.expectedLen = 5
		} else if funcCode == 0x06 || funcCode == 0x10 {
			// Modbus Write Single (0x06) or Write Multiple (0x10) confirmation is always 8 bytes:
			// [DeviceID, FuncCode, RegHi, RegLo, ValOrQtyHi, ValOrQtyLo, CRCLo, CRCHi]
			c.expectedLen = 8
		} else {
			// Normal Modbus RTU Read Response: [DeviceID, FuncCode, ByteCount, Data..., CRCLo, CRCHi]
			byteCount := int(c.chunkBuffer[2])
			if byteCount > 250 { // Cap to valid Modbus RTU payload
				c.chunkBuffer = c.chunkBuffer[:0]
				c.expectedLen = 0
				return
			}
			c.expectedLen = byteCount + 5
		}
	}

	if c.expectedLen > 0 && len(c.chunkBuffer) >= c.expectedLen {
		frame := make([]byte, c.expectedLen)
		copy(frame, c.chunkBuffer[:c.expectedLen])

		rem := len(c.chunkBuffer) - c.expectedLen
		if rem > 0 {
			copy(c.chunkBuffer, c.chunkBuffer[c.expectedLen:])
			c.chunkBuffer = c.chunkBuffer[:rem]
		} else {
			c.chunkBuffer = c.chunkBuffer[:0]
		}
		c.expectedLen = 0

		select {
		case c.respChan <- frame:
		default:
			log.Printf("[Renogy] Warning: response channel full, dropping frame")
		}
	}
}

// sendModbusQuery sends a Modbus read request and waits for the reassembled response.
func (c *Client) sendModbusQuery(ctx context.Context, startReg, numRegs uint16, timeout time.Duration) ([]byte, error) {
	// Respect hardware inter-frame pacing gap (t3.5 silence) while honouring ctx cancellation.
	select {
	case <-time.After(interFrameDelay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	req := modbus.BuildReadRequest(c.config.DeviceID, startReg, numRegs)

	// Flush stale responses and reset reassembly buffer atomically under c.mu.
	c.mu.Lock()
	for len(c.respChan) > 0 {
		<-c.respChan
	}
	c.chunkBuffer = c.chunkBuffer[:0]
	c.expectedLen = 0
	writeChar := c.writeChar
	c.mu.Unlock()

	if writeChar == nil {
		return nil, fmt.Errorf("write characteristic not available")
	}

	if c.config.Verbose {
		log.Printf("[Renogy] TX Request: %X", req)
	}

	_, err := writeChar.WriteWithoutResponse(req)
	if err != nil {
		return nil, fmt.Errorf("write characteristic: %w", err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case resp := <-c.respChan:
		if !modbus.ValidateCRC(resp) {
			return nil, fmt.Errorf("CRC mismatch in received frame (%X)", resp)
		}
		if c.config.Verbose {
			log.Printf("[Renogy] RX Response: %X", resp)
		}
		return resp, nil
	case <-timer.C:
		return nil, fmt.Errorf("timed out waiting for response")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// sendModbusWriteSingle sends a Modbus Write Single Register (0x06) frame and
// verifies the 8-byte echo confirmation and CRC.
func (c *Client) sendModbusWriteSingle(ctx context.Context, reg, val uint16, timeout time.Duration) error {
	// Respect hardware inter-frame pacing gap (t3.5 silence) before sending
	time.Sleep(interFrameDelay)

	req := modbus.BuildWriteSingleRequest(c.config.DeviceID, reg, val)

	// Flush any stale responses
	for len(c.respChan) > 0 {
		<-c.respChan
	}
	c.mu.Lock()
	c.chunkBuffer = c.chunkBuffer[:0]
	c.expectedLen = 0
	writeChar := c.writeChar
	c.mu.Unlock()

	if writeChar == nil {
		return fmt.Errorf("write characteristic not available")
	}

	if c.config.Verbose {
		log.Printf("[Renogy] TX WriteSingle 0x%04X=%d: %X", reg, val, req)
	}

	_, err := writeChar.WriteWithoutResponse(req)
	if err != nil {
		return fmt.Errorf("write characteristic: %w", err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case resp := <-c.respChan:
		if !modbus.ValidateCRC(resp) {
			return fmt.Errorf("CRC mismatch in write response (%X)", resp)
		}
		if c.config.Verbose {
			log.Printf("[Renogy] RX WriteSingle Response: %X", resp)
		}
		if len(resp) == 5 && (resp[1]&0x80) != 0 {
			return fmt.Errorf("modbus exception 0x%02X writing register 0x%04X=%d", resp[2], reg, val)
		}
		if len(resp) < 8 || resp[1] != 0x06 {
			return fmt.Errorf("unexpected write response frame (%X)", resp)
		}
		echoReg := uint16(resp[2])<<8 | uint16(resp[3])
		echoVal := uint16(resp[4])<<8 | uint16(resp[5])
		if echoReg != reg || echoVal != val {
			return fmt.Errorf("write echo mismatch: sent 0x%04X=%d, got 0x%04X=%d", reg, val, echoReg, echoVal)
		}
		return nil
	case <-timer.C:
		return fmt.Errorf("timed out waiting for write response on 0x%04X", reg)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ConnectOnce enables Bluetooth, scans for the configured target device, and
// opens a single BLE GATT session for one-shot inspection or configuration
// commands. Caller must defer c.Disconnect().
func (c *Client) ConnectOnce(ctx context.Context) (string, string, int, error) {
	if err := c.adapter.Enable(); err != nil {
		return "", "", 0, fmt.Errorf("failed to enable bluetooth adapter: %w", err)
	}
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		scanResult, err := c.scanForDevice(ctx, 12*time.Second)
		if err != nil {
			lastErr = fmt.Errorf("scan attempt %d: %w", attempt, err)
			time.Sleep(1 * time.Second)
			continue
		}
		time.Sleep(400 * time.Millisecond)
		if err := c.connectAndSetup(scanResult.Address); err != nil {
			lastErr = fmt.Errorf("connect attempt %d (RSSI %d dBm): %w", attempt, scanResult.RSSI, err)
			time.Sleep(1500 * time.Millisecond)
			continue
		}
		return strings.TrimSpace(scanResult.LocalName()), scanResult.Address.String(), int(scanResult.RSSI), nil
	}
	return "", "", 0, lastErr
}

// ReadExtendedProfile reads the Rover's 0xE002–0xE014 configuration registers
// (with safe multi-query fallback if the controller rejects the 19-word block).
func (c *Client) ReadExtendedProfile(ctx context.Context) (*models.ControllerChargeProfile, error) {
	// Primary: 19-word contiguous block 0xE002..0xE014.
	if resp, err := c.sendModbusQuery(ctx, 0xE002, 19, 2500*time.Millisecond); err == nil {
		if prof, err := ParseExtendedControllerChargeProfile(resp); err == nil && prof != nil {
			return prof, nil
		}
	}

	// Fallback: 16-word core block 0xE003..0xE012 plus individual reads for 0xE002, 0xE013, 0xE014.
	resp, err := c.sendModbusQuery(ctx, 0xE003, 16, 2500*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("read 0xE003-0xE012: %w", err)
	}
	prof, err := ParseControllerChargeProfile(resp)
	if err != nil {
		return nil, err
	}
	if capResp, err := c.sendModbusQuery(ctx, 0xE002, 1, 2*time.Second); err == nil {
		if w, err := ParseSingleWord(capResp); err == nil {
			prof.NominalCapacityAh = int(w)
		}
	}
	if eqResp, err := c.sendModbusQuery(ctx, 0xE013, 1, 2*time.Second); err == nil {
		if w, err := ParseSingleWord(eqResp); err == nil {
			prof.EqualizeIntervalDays = int(w)
		}
	}
	if tcResp, err := c.sendModbusQuery(ctx, 0xE014, 1, 2*time.Second); err == nil {
		if w, err := ParseSingleWord(tcResp); err == nil {
			tc := int(w)
			prof.TempCompCoeff = &tc
			prof.ExtendedProfileRead = true
		}
	}
	prof.EvaluateLFPHealth()
	return prof, nil
}

// WriteSingleRegister implements RoverModbusTransport for guarded profile updates.
func (c *Client) WriteSingleRegister(ctx context.Context, reg, val uint16) error {
	return c.sendModbusWriteSingle(ctx, reg, val, 2500*time.Millisecond)
}

// WriteMultipleRegisters sends a Modbus Function 0x10 (Write Multiple Registers)
// frame chunked into <=20-byte BLE GATT packets and verifies the 8-byte echo.
func (c *Client) WriteMultipleRegisters(ctx context.Context, startReg uint16, values []uint16) error {
	if len(values) == 0 {
		return fmt.Errorf("empty register write slice")
	}
	time.Sleep(interFrameDelay)
	req := modbus.BuildWriteMultipleRequest(c.config.DeviceID, startReg, values)

	for len(c.respChan) > 0 {
		<-c.respChan
	}
	c.mu.Lock()
	c.chunkBuffer = c.chunkBuffer[:0]
	c.expectedLen = 0
	writeChar := c.writeChar
	c.mu.Unlock()

	if writeChar == nil {
		return fmt.Errorf("write characteristic not available")
	}
	if c.config.Verbose {
		log.Printf("[Renogy] TX WriteMultiple 0x%04X (%d regs): %X", startReg, len(values), req)
	}

	// BT-1 default ATT MTU payload is 20 bytes; split long 0x10 frames cleanly.
	const maxChunk = 20
	for off := 0; off < len(req); off += maxChunk {
		end := off + maxChunk
		if end > len(req) {
			end = len(req)
		}
		if _, err := writeChar.WriteWithoutResponse(req[off:end]); err != nil {
			return fmt.Errorf("write characteristic chunk [%d:%d]: %w", off, end, err)
		}
		if end < len(req) {
			time.Sleep(25 * time.Millisecond)
		}
	}

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()

	select {
	case resp := <-c.respChan:
		if !modbus.ValidateCRC(resp) {
			return fmt.Errorf("CRC mismatch in 0x10 write response (%X)", resp)
		}
		if c.config.Verbose {
			log.Printf("[Renogy] RX WriteMultiple Response: %X", resp)
		}
		if len(resp) == 5 && (resp[1]&0x80) != 0 {
			return fmt.Errorf("modbus exception 0x%02X on 0x10 write at 0x%04X (%d regs)", resp[2], startReg, len(values))
		}
		if len(resp) < 8 || resp[1] != 0x10 {
			return fmt.Errorf("unexpected 0x10 write response frame (%X)", resp)
		}
		echoStart := uint16(resp[2])<<8 | uint16(resp[3])
		echoQty := uint16(resp[4])<<8 | uint16(resp[5])
		if echoStart != startReg || int(echoQty) != len(values) {
			return fmt.Errorf("0x10 echo mismatch: sent 0x%04X x%d, got 0x%04X x%d", startReg, len(values), echoStart, echoQty)
		}
		return nil
	case <-timer.C:
		return fmt.Errorf("timed out waiting for 0x10 write response on 0x%04X", startReg)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pollLoop performs periodic polling every PollInterval with tolerance for transient errors.
func (c *Client) pollLoop(ctx context.Context, deviceName, mac string, rssi int) error {
	ticker := time.NewTicker(c.config.PollInterval)
	defer ticker.Stop()

	// Initial query immediately upon connection
	if err := c.pollOnce(ctx, deviceName, mac, rssi); err != nil {
		log.Printf("[Renogy] Warning: initial poll failed: %v", err)
	}

	consecutiveFailures := 0
	const maxConsecutiveFailures = 3

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := c.pollOnce(ctx, deviceName, mac, rssi); err != nil {
				errMsg := err.Error()
				if strings.Contains(errMsg, "Not connected") || strings.Contains(errMsg, "doesn't exist") {
					log.Printf("[Renogy] BLE link dropped (%v); reconnecting immediately...", err)
					return fmt.Errorf("BLE link lost: %w", err)
				}
				consecutiveFailures++
				log.Printf("[Renogy] Poll failure (%d/%d): %v", consecutiveFailures, maxConsecutiveFailures, err)
				if consecutiveFailures >= maxConsecutiveFailures {
					return fmt.Errorf("exceeded %d consecutive poll failures: %w", maxConsecutiveFailures, err)
				}
			} else {
				consecutiveFailures = 0
			}
		}
	}
}

// pollOnce executes one polling cycle: queries device info (if needed) and live telemetry.
func (c *Client) pollOnce(ctx context.Context, deviceName, mac string, rssi int) error {
	now := time.Now()
	telem := &models.Telemetry{
		Timestamp:  now,
		DeviceName: deviceName,
		MACAddress: mac,
		RSSI:       rssi,
	}

	// 1. Query Live Controller Telemetry FIRST (Register 256, 35 words = 70 bytes data, 75 bytes frame)
	// so fringe-RSSI or brown-out reconnects always capture live battery/PV readings before any
	// one-time static register queries can drop the BLE link.
	resp, err := c.sendModbusQuery(ctx, 256, 35, 3*time.Second)
	if err != nil {
		// Fallback to 34 words if older controller firmware rejects 35 words
		resp, err = c.sendModbusQuery(ctx, 256, 34, 3*time.Second)
		if err != nil {
			return fmt.Errorf("failed to read operational data: %w", err)
		}
	}

	if err := ParseControllerTelemetry(resp, telem); err != nil {
		return fmt.Errorf("failed to parse telemetry: %w", err)
	}

	// Attach any already-cached hardware metadata before persisting live telemetry immediately.
	telem.Model = c.cachedModel
	telem.RatedVoltageVolts = c.cachedRatedVolt
	telem.RatedCurrentAmps = c.cachedRatedAmp
	telem.BatteryType = c.cachedBatteryType
	if c.cachedProfile != nil {
		cp := *c.cachedProfile
		telem.ControllerProfile = &cp
	}

	// 2. Save live telemetry immediately so a disconnect during static discovery never drops this record.
	if c.config.Storage != nil {
		if err := c.config.Storage.Save(telem); err != nil {
			log.Printf("[Renogy] Storage save error: %v", err)
		}
	}

	c.mu.Lock()
	c.latestTelem = telem
	c.mu.Unlock()

	// 3. One-time hardware detection after live telemetry is safely stored.
	// Guard with staticInfoAttempted so a fringe-RSSI failure doesn't hammer
	// registers 10/12/0xE002-0xE014 on every 15s poll, and keep cached metadata across reconnects.
	// Only update c.cached* here (never mutate the already-published telem pointer).
	if !c.staticInfoAttempted && (c.cachedModel == "" || c.cachedProfile == nil || c.cachedRatedAmp == 0) {
		c.staticInfoAttempted = true
		// Register 10 (0x000A): System Ratings (1 word)
		if resp, err := c.sendModbusQuery(ctx, 10, 1, 2*time.Second); err == nil {
			if v, a, err := ParseSystemRatings(resp); err == nil {
				c.cachedRatedVolt = v
				c.cachedRatedAmp = a
				log.Printf("[Renogy] Hardware Ratings: %dV system, %dA rated charging current", v, a)
			}
		}

		// Register 12 (0x000C): Product Model (8 words)
		if resp, err := c.sendModbusQuery(ctx, 12, 8, 2*time.Second); err == nil {
			if model, err := ParseDeviceInfo(resp); err == nil && model != "" {
				c.cachedModel = model
				log.Printf("[Renogy] Device Model: %s", model)
			}
		}

		// Registers 0xE002–0xE014: Read-only extended charge profile & battery type.
		if prof, err := c.ReadExtendedProfile(ctx); err == nil && prof != nil {
			c.cachedProfile = prof
			c.cachedBatteryType = prof.BatteryType
			tcStr := "unread"
			if prof.TempCompCoeff != nil {
				tcStr = fmt.Sprintf("-%dmV", *prof.TempCompCoeff)
				if *prof.TempCompCoeff == 0 {
					tcStr = "0mV (OFF)"
				}
			}
			log.Printf("[Renogy] Charge Profile (0xE002–0xE014): %s | Cap=%dAh | Sys=%s (%dV) | OVD=%.1fV | ChgLim=%.1fV | Boost=%.1fV (%dm) | Float=%.1fV | Eq=%dm/%dd | TempComp=%s | Health=%s",
				prof.BatteryType, prof.NominalCapacityAh, prof.SystemVoltageSetting, prof.RecognizedVoltageV,
				prof.OverVoltageV, prof.ChargingLimitV, prof.BoostV, prof.BoostDurationMin, prof.FloatV,
				prof.EqualizeDurationMin, prof.EqualizeIntervalDays, tcStr, prof.HealthStatus)
		}
		// Fallback to single-word 0xE004 if controller rejected the profile block.
		if c.cachedBatteryType == "" {
			if resp, err := c.sendModbusQuery(ctx, 57348, 1, 2*time.Second); err == nil {
				var tmp models.Telemetry
				if err := ParseBatteryType(resp, &tmp); err == nil && tmp.BatteryType != "" {
					c.cachedBatteryType = tmp.BatteryType
					log.Printf("[Renogy] Battery Chemistry Profile: %s", tmp.BatteryType)
				}
			}
		}
	}

	// 4. Output summary to stdout using a copy so published telem stays immutable.
	summary := *telem
	summary.Model = c.cachedModel
	summary.RatedVoltageVolts = c.cachedRatedVolt
	summary.RatedCurrentAmps = c.cachedRatedAmp
	summary.BatteryType = c.cachedBatteryType
	c.printTelemetrySummary(&summary)
	return nil
}

// printTelemetrySummary prints a concise, human-readable status line.
func (c *Client) printTelemetrySummary(t *models.Telemetry) {
	bType := ""
	if t.BatteryType != "" {
		bType = fmt.Sprintf(" [%s]", t.BatteryType)
	}
	ratings := ""
	if t.RatedCurrentAmps > 0 {
		ratings = fmt.Sprintf(" (%dA)", t.RatedCurrentAmps)
	}
	fmt.Printf("[%s] %s%s%s | Batt: %d%% %.1fV %.2fA (%.1fW) | PV: %.1fV %.2fA (%dW) | State: %s | Today: %d Wh\n",
		t.Timestamp.Format("15:04:05"),
		t.Model,
		ratings,
		bType,
		t.BatterySOC,
		t.BatteryVoltage,
		t.BatteryCurrent,
		t.BatteryPower,
		t.PVVoltage,
		t.PVCurrent,
		t.PVPower,
		t.ChargingStatus,
		t.PowerGenerationTodayWh,
	)
}

// Disconnect cleanly disconnects the BLE device.
func (c *Client) Disconnect() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.notifyChar != nil {
		_ = c.notifyChar.EnableNotifications(nil)
		c.notifyChar = nil
	}

	if c.device != nil {
		_ = c.device.Disconnect()
		c.device = nil
	}

	c.writeChar = nil
	c.isConnected = false
	if c.cachedModel == "" || c.cachedProfile == nil || c.cachedRatedAmp == 0 {
		c.staticInfoAttempted = false
	}
	c.chunkBuffer = c.chunkBuffer[:0]
	c.expectedLen = 0

	// Drain any pending responses
	for len(c.respChan) > 0 {
		<-c.respChan
	}
}

// LatestTelemetry returns the most recently received telemetry snapshot.
func (c *Client) LatestTelemetry() *models.Telemetry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latestTelem
}
