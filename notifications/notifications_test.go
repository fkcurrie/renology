package notifications

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"renology/models"
	"renology/storage"
)

func TestSQLiteStorePersistenceAndPruning(t *testing.T) {
	dir, err := os.MkdirTemp("", "renology_notif_sqlite_*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dir)

	st, err := storage.NewStorage(dir)
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	defer st.Close()

	ns, err := NewSQLiteStore(st.DB())
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	ctx := context.Background()

	// 1. VAPID key generation & persistence
	k1, err := EnsureVAPIDKeys(ctx, ns, DefaultVAPIDSubject)
	if err != nil {
		t.Fatalf("EnsureVAPIDKeys: %v", err)
	}
	if k1.PublicKey == "" || k1.PrivateKey == "" {
		t.Fatalf("expected non-empty VAPID keys")
	}
	k2, err := EnsureVAPIDKeys(ctx, ns, DefaultVAPIDSubject)
	if err != nil || k2.PublicKey != k1.PublicKey {
		t.Fatalf("VAPID keys did not persist identically: %v", err)
	}

	// 2. Push subscription save / get / list / delete
	sub := PushSubscription{
		ID:          SubscriptionID("https://fcm.googleapis.com/fcm/send/test-1"),
		Endpoint:    "https://fcm.googleapis.com/fcm/send/test-1",
		P256DH:      "p256dh-key",
		Auth:        "auth-secret",
		DeviceLabel: "Android Chrome",
	}
	if err := ns.SaveSubscription(ctx, sub); err != nil {
		t.Fatalf("SaveSubscription: %v", err)
	}
	gotSub, err := ns.GetSubscription(ctx, sub.ID)
	if err != nil || gotSub == nil || gotSub.DeviceLabel != "Android Chrome" {
		t.Fatalf("GetSubscription mismatch: %+v, err=%v", gotSub, err)
	}
	subs, err := ns.ListSubscriptions(ctx)
	if err != nil || len(subs) != 1 {
		t.Fatalf("ListSubscriptions len=%d, err=%v", len(subs), err)
	}

	// 3. Notifications save / acknowledge / acknowledge all
	n1 := Notification{
		ID:        "ntf_1",
		Timestamp: time.Now().UTC().Add(-time.Minute),
		Category:  CategoryBattery,
		Severity:  SeverityWarning,
		RuleKey:   "battery_low",
		Title:     "Low Battery",
		Body:      "28%",
	}
	n2 := Notification{
		ID:        "ntf_2",
		Timestamp: time.Now().UTC(),
		Category:  CategoryFault,
		Severity:  SeverityCritical,
		RuleKey:   "fault_active",
		Title:     "Fault",
		Body:      "Over-Temp",
	}
	if err := ns.SaveNotification(ctx, n1); err != nil {
		t.Fatalf("SaveNotification n1: %v", err)
	}
	if err := ns.SaveNotification(ctx, n2); err != nil {
		t.Fatalf("SaveNotification n2: %v", err)
	}
	if err := ns.AcknowledgeNotification(ctx, n2.ID); err != nil {
		t.Fatalf("AcknowledgeNotification: %v", err)
	}
	list, err := ns.ListNotifications(ctx, 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListNotifications len=%d, err=%v", len(list), err)
	}
	if list[0].ID != "ntf_2" || !list[0].Acknowledged || list[1].Acknowledged {
		t.Fatalf("Unexpected notification ordering or ack state: %+v", list)
	}
	if err := ns.AcknowledgeAll(ctx); err != nil {
		t.Fatalf("AcknowledgeAll: %v", err)
	}
	list, _ = ns.ListNotifications(ctx, 10)
	for _, item := range list {
		if !item.Acknowledged {
			t.Errorf("Expected %s to be acknowledged", item.ID)
		}
	}

	// 4. AlertConfig persistence & sanitization
	cfg := DefaultAlertConfig()
	cfg.LowBatteryWarnPct = 35
	cfg.LowBatteryCritPct = 22
	if err := ns.SaveAlertConfig(ctx, cfg); err != nil {
		t.Fatalf("SaveAlertConfig: %v", err)
	}
	loadedCfg, err := ns.GetAlertConfig(ctx)
	if err != nil || loadedCfg.LowBatteryWarnPct != 35 || loadedCfg.LowBatteryCritPct != 22 {
		t.Fatalf("Unexpected AlertConfig: %+v, err=%v", loadedCfg, err)
	}

	// 5. Delete subscription
	if err := ns.DeleteSubscription(ctx, sub.ID); err != nil {
		t.Fatalf("DeleteSubscription: %v", err)
	}
	subs, _ = ns.ListSubscriptions(ctx)
	if len(subs) != 0 {
		t.Fatalf("Expected 0 subscriptions after delete, got %d", len(subs))
	}
}

func TestEngineTelemetryHysteresisAndPushDelivery(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStore()

	// Register one active phone and one expired phone (HTTP 410).
	activeEndpoint := "https://fcm.googleapis.com/fcm/send/phone-ok"
	goneEndpoint := "https://fcm.googleapis.com/fcm/send/phone-expired"
	_ = mem.SaveSubscription(ctx, PushSubscription{
		ID:          SubscriptionID(activeEndpoint),
		Endpoint:    activeEndpoint,
		P256DH:      "p256dh-ok",
		Auth:        "auth-ok",
		DeviceLabel: "Android Chrome",
	})
	_ = mem.SaveSubscription(ctx, PushSubscription{
		ID:          SubscriptionID(goneEndpoint),
		Endpoint:    goneEndpoint,
		P256DH:      "p256dh-gone",
		Auth:        "auth-gone",
		DeviceLabel: "Old Phone",
	})

	var (
		mu       sync.Mutex
		sentMsgs []PushPayload
	)
	fakeSender := func(_ context.Context, message []byte, s *webpush.Subscription, _ *webpush.Options) (*http.Response, error) {
		if s.Endpoint == goneEndpoint {
			return &http.Response{StatusCode: http.StatusGone, Body: io.NopCloser(strings.NewReader("gone"))}, nil
		}
		var p PushPayload
		_ = json.Unmarshal(message, &p)
		mu.Lock()
		sentMsgs = append(sentMsgs, p)
		mu.Unlock()
		return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}

	now := time.Date(2026, 11, 29, 18, 0, 0, 0, time.UTC)
	eng := NewEngine(ctx, EngineConfig{
		Store:        mem,
		DashboardURL: "https://solar.sfle.ca",
		Sender:       fakeSender,
		NowFunc:      func() time.Time { return now },
		SyncPush:     true,
	})

	baseTelem := func() *models.Telemetry {
		return &models.Telemetry{
			Timestamp:              now,
			MACAddress:             "60:98:66:F9:84:D6",
			BatterySOC:             85,
			BatteryVoltage:         13.3,
			BatteryTemperatureC:    18,
			ControllerTemperatureC: 22,
			ChargingStatus:         "MPPT",
			PVPower:                120,
		}
	}

	// Normal baseline -> no alerts
	if alerts := eng.EvaluateTelemetry(ctx, baseTelem()); len(alerts) != 0 {
		t.Fatalf("expected 0 baseline alerts, got %d", len(alerts))
	}

	// Drop to 28% -> battery_low warning + expired endpoint pruned
	tLow := baseTelem()
	tLow.BatterySOC = 28
	alerts := eng.EvaluateTelemetry(ctx, tLow)
	if len(alerts) != 1 || alerts[0].RuleKey != "battery_low" || alerts[0].Severity != SeverityWarning {
		t.Fatalf("expected battery_low warning, got %+v", alerts)
	}
	subs, _ := mem.ListSubscriptions(ctx)
	if len(subs) != 1 || subs[0].Endpoint != activeEndpoint {
		t.Fatalf("expected expired 410 subscription to be pruned, remaining: %+v", subs)
	}

	// Still 29% / 31% (inside 5% hysteresis band) -> no duplicate warning & no premature recovery
	now = now.Add(10 * time.Minute)
	tFlap := baseTelem()
	tFlap.BatterySOC = 31
	if alerts := eng.EvaluateTelemetry(ctx, tFlap); len(alerts) != 0 {
		t.Fatalf("expected 0 alerts inside hysteresis band, got %+v", alerts)
	}

	// Escalate to 18% -> immediate battery_critical
	now = now.Add(2 * time.Minute)
	tCrit := baseTelem()
	tCrit.BatterySOC = 18
	tCrit.BatteryVoltage = 12.1
	alerts = eng.EvaluateTelemetry(ctx, tCrit)
	if len(alerts) != 1 || alerts[0].RuleKey != "battery_critical" || alerts[0].Severity != SeverityCritical {
		t.Fatalf("expected battery_critical escalation, got %+v", alerts)
	}

	// Recover to 36% -> battery_recovered
	now = now.Add(10 * time.Minute)
	tRec := baseTelem()
	tRec.BatterySOC = 36
	alerts = eng.EvaluateTelemetry(ctx, tRec)
	if len(alerts) != 1 || alerts[0].RuleKey != "battery_recovered" || alerts[0].Severity != SeverityRecovery {
		t.Fatalf("expected battery_recovered, got %+v", alerts)
	}

	// Freeze critical (0°C while charging) + controller fault
	now = now.Add(10 * time.Minute)
	tFreeze := baseTelem()
	tFreeze.BatteryTemperatureC = 0
	tFreeze.FaultCode = 1 << 5 // Controller Over-Temperature
	alerts = eng.EvaluateTelemetry(ctx, tFreeze)
	if len(alerts) != 2 {
		t.Fatalf("expected 2 alerts (freeze_critical + fault_active), got %+v", alerts)
	}

	// Clear fault & warm battery to 5°C -> 2 recovery alerts
	now = now.Add(10 * time.Minute)
	tWarm := baseTelem()
	tWarm.BatteryTemperatureC = 5
	tWarm.FaultCode = 0
	alerts = eng.EvaluateTelemetry(ctx, tWarm)
	if len(alerts) != 2 {
		t.Fatalf("expected 2 recovery alerts, got %+v", alerts)
	}

	// BLE & Camera watchdogs
	eng.RecordCameraHeartbeat(ctx)
	now = now.Add(6 * time.Minute)
	wAlerts := eng.CheckWatchdogs(ctx)
	if len(wAlerts) != 2 {
		t.Fatalf("expected 2 watchdog alerts (ble_offline + camera_offline), got %+v", wAlerts)
	}

	// Fresh telemetry + camera heartbeat restore both links
	now = now.Add(2 * time.Minute)
	tBack := baseTelem()
	tBack.Timestamp = now
	if back := eng.EvaluateTelemetry(ctx, tBack); len(back) != 1 || back[0].RuleKey != "ble_restored" {
		t.Fatalf("expected ble_restored, got %+v", back)
	}
	eng.RecordCameraHeartbeat(ctx)

	mu.Lock()
	totalPushes := len(sentMsgs)
	mu.Unlock()
	if totalPushes < 9 {
		t.Fatalf("expected >= 9 push payloads dispatched to active device, got %d", totalPushes)
	}

	// Verify restart state hydration prevents duplicate battery_low push.
	now = now.Add(10 * time.Minute)
	tLow2 := baseTelem()
	tLow2.BatterySOC = 25
	_ = eng.EvaluateTelemetry(ctx, tLow2)

	restarted := NewEngine(ctx, EngineConfig{
		Store:        mem,
		DashboardURL: "https://solar.sfle.ca",
		Sender:       fakeSender,
		NowFunc:      func() time.Time { return now.Add(10 * time.Minute) },
		SyncPush:     true,
	})
	tLow3 := baseTelem()
	tLow3.Timestamp = now.Add(10 * time.Minute)
	tLow3.BatterySOC = 24
	if dup := restarted.EvaluateTelemetry(ctx, tLow3); len(dup) != 0 {
		t.Fatalf("expected restarted engine to suppress duplicate battery_low, got %+v", dup)
	}
}

func TestSendTestNotificationTargetsSingleEndpoint(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStore()
	ep1 := "https://fcm.googleapis.com/fcm/send/dev-1"
	ep2 := "https://fcm.googleapis.com/fcm/send/dev-2"
	_ = mem.SaveSubscription(ctx, PushSubscription{ID: SubscriptionID(ep1), Endpoint: ep1, P256DH: "k1", Auth: "a1", DeviceLabel: "Phone 1"})
	_ = mem.SaveSubscription(ctx, PushSubscription{ID: SubscriptionID(ep2), Endpoint: ep2, P256DH: "k2", Auth: "a2", DeviceLabel: "Phone 2"})

	var (
		mu           sync.Mutex
		hitEndpoints []string
	)
	eng := NewEngine(ctx, EngineConfig{
		Store: mem,
		Sender: func(_ context.Context, _ []byte, s *webpush.Subscription, _ *webpush.Options) (*http.Response, error) {
			mu.Lock()
			hitEndpoints = append(hitEndpoints, s.Endpoint)
			mu.Unlock()
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		},
		SyncPush: true,
	})

	_, res, err := eng.SendTestNotification(ctx, ep1, false)
	if err != nil {
		t.Fatalf("SendTestNotification: %v", err)
	}
	if res.Sent != 1 || res.Total != 1 {
		t.Fatalf("expected 1/1 push sent, got %+v", res)
	}
	if len(hitEndpoints) != 1 || hitEndpoints[0] != ep1 {
		t.Fatalf("expected test push strictly to ep1, got %v", hitEndpoints)
	}

	// Broadcast mode reaches all subscribed devices (e.g. both laptop and phone)
	hitEndpoints = nil
	_, bRes, err := eng.SendTestNotification(ctx, ep1, true)
	if err != nil || bRes.Sent != 2 || bRes.Total != 2 {
		t.Fatalf("expected 2/2 broadcast test push, got res=%+v err=%v", bRes, err)
	}
}

func TestParseDeviceLabel(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Chrome/131.0.0.0 Mobile Safari/537.36": "Android Chrome",
		"Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 Chrome/159.0.0.0 Safari/537.36":        "ChromeOS Chrome",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36":                 "Linux Chrome",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1":          "iOS Safari",
	}
	for ua, want := range cases {
		if got := ParseDeviceLabel(ua); got != want {
			t.Errorf("ParseDeviceLabel(%q) = %q, want %q", ua, got, want)
		}
	}
}

func TestSolarScheduleSunupSundownAndDailySummary(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStore()
	loc, _ := time.LoadLocation("America/Toronto")

	// Start before sunrise on Nov 30, 2026 in Dorset, Ontario.
	day := time.Date(2026, 11, 30, 6, 0, 0, 0, loc)
	sun := storage.GetDorsetSunTimes(day)

	ep := "https://fcm.googleapis.com/fcm/send/solar-phone"
	_ = mem.SaveSubscription(ctx, PushSubscription{
		ID:          SubscriptionID(ep),
		Endpoint:    ep,
		P256DH:      "k",
		Auth:        "a",
		DeviceLabel: "Android Chrome",
	})

	var (
		mu       sync.Mutex
		sentPush []PushPayload
	)
	now := day
	eng := NewEngine(ctx, EngineConfig{
		Store:        mem,
		DashboardURL: "https://renology-952659886764.us-central1.run.app",
		NowFunc:      func() time.Time { return now },
		SyncPush:     true,
		Sender: func(_ context.Context, msg []byte, _ *webpush.Subscription, _ *webpush.Options) (*http.Response, error) {
			var p PushPayload
			_ = json.Unmarshal(msg, &p)
			mu.Lock()
			sentPush = append(sentPush, p)
			mu.Unlock()
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		},
	})

	weather := map[string]interface{}{
		"status": "online",
		"measurements": map[string]interface{}{
			"outdoor_temperature_c": -2.4,
			"indoor_temperature_c":  14.2,
			"daily_rain_mm":         1.2,
			"solar_radiation_wm2":   480.0,
		},
	}
	eng.UpdateContext(&models.Telemetry{
		Timestamp:               now,
		MACAddress:              "60:98:66:F9:84:D6",
		BatterySOC:              76,
		BatteryVoltage:          12.8,
		BatteryTemperatureC:     13,
		ControllerTemperatureC:  17,
		PVVoltage:               22.5,
		PVPower:                 0,
		PowerGenerationTodayWh:  0,
		PowerGenerationTotalKWh: 142.5,
	}, nil, weather)

	// 1. Before sunrise -> no solar alerts
	if alerts := eng.CheckSolarSchedule(ctx); len(alerts) != 0 {
		t.Fatalf("expected 0 solar alerts before sunrise, got %+v", alerts)
	}

	// 2. Just after sunrise -> sunup fires once
	now = sun.Sunrise.In(loc).Add(2 * time.Minute)
	alerts := eng.CheckSolarSchedule(ctx)
	if len(alerts) != 1 || alerts[0].RuleKey != "sunup" || alerts[0].Category != CategorySolar {
		t.Fatalf("expected sunup alert, got %+v", alerts)
	}
	if !strings.Contains(alerts[0].Body, "Outdoor -2.4°C") || !strings.Contains(alerts[0].Body, "Battery: 76%") {
		t.Errorf("sunup body missing expected context: %s", alerts[0].Body)
	}

	// Second tick in same window -> suppressed
	now = now.Add(5 * time.Minute)
	if dup := eng.CheckSolarSchedule(ctx); len(dup) != 0 {
		t.Fatalf("expected duplicate sunup suppressed, got %+v", dup)
	}

	// Simulate midday solar production + pushed HistoryResponse
	now = time.Date(2026, 11, 30, 12, 42, 0, 0, loc)
	hist := &models.HistoryResponse{
		Days7d: []models.DailySummary7d{
			{Date: "2026-11-30", EnergyWh: 465, PeakSolarWatts: 245, MaxPVVoltage: 41.8},
		},
		Points24h: []models.HistoryPoint24h{
			{Timestamp: time.Date(2026, 11, 30, 7, 0, 0, 0, loc), BatterySOC: 68, BatteryVoltage: 12.6, SolarIrradiance: 10},
			{Timestamp: time.Date(2026, 11, 30, 12, 45, 0, 0, loc), BatterySOC: 100, BatteryVoltage: 13.5, SolarIrradiance: 620},
		},
		Peaks: &models.PeriodPeaks{
			Today: models.PeakRecord{
				Voltage:           41.8,
				SolarPowerW:       245,
				SolarPowerTimeStr: "Today at 12:42 PM",
			},
		},
	}
	eng.UpdateContext(&models.Telemetry{
		Timestamp:               now,
		MACAddress:              "60:98:66:F9:84:D6",
		BatterySOC:              94,
		BatteryVoltage:          13.3,
		BatteryTemperatureC:     15,
		ControllerTemperatureC:  24,
		PVVoltage:               41.8,
		PVPower:                 245,
		MaxChargingPowerToday:   245,
		ChargingAmpHoursToday:   34,
		PowerGenerationTodayWh:  465,
		PowerGenerationTotalKWh: 143.0,
	}, hist, weather)

	// 3. Just after sunset -> sundown fires once
	now = sun.Sunset.In(loc).Add(3 * time.Minute)
	alerts = eng.CheckSolarSchedule(ctx)
	if len(alerts) != 1 || alerts[0].RuleKey != "sundown" {
		t.Fatalf("expected sundown alert, got %+v", alerts)
	}
	if !strings.Contains(alerts[0].Body, "465 Wh") || !strings.Contains(alerts[0].Body, "245W") {
		t.Errorf("sundown body missing harvest/peak stats: %s", alerts[0].Body)
	}

	// 4. End of day (9:00 PM ET) -> daily_summary fires once with full stats
	now = time.Date(2026, 11, 30, 21, 1, 0, 0, loc)
	alerts = eng.CheckSolarSchedule(ctx)
	if len(alerts) != 1 || alerts[0].RuleKey != "daily_summary" {
		t.Fatalf("expected daily_summary alert at 21:01 ET, got %+v", alerts)
	}
	for _, want := range []string{"465 Wh", "34 Ah", "245W at 12:42 PM", "41.8V max", "range 68%–100%", "143.0 kWh", "-2.4°C out", "14.2°C cabin", "1.2mm rain", "620 W/m² peak sun"} {
		if !strings.Contains(alerts[0].Body, want) {
			t.Errorf("daily_summary body missing %q:\n%s", want, alerts[0].Body)
		}
	}

	// 5. Restart hydration prevents re-sending daily_summary on same day
	restarted := NewEngine(ctx, EngineConfig{
		Store:        mem,
		DashboardURL: "https://renology-952659886764.us-central1.run.app",
		NowFunc:      func() time.Time { return time.Date(2026, 11, 30, 21, 15, 0, 0, loc) },
		SyncPush:     true,
	})
	if dup := restarted.CheckSolarSchedule(ctx); len(dup) != 0 {
		t.Fatalf("expected restarted engine not to double-fire daily_summary, got %+v", dup)
	}
	sched := restarted.GetSolarScheduleInfo()
	if !sched.SunupSentToday || !sched.SundownSentToday || !sched.SummarySentToday {
		t.Fatalf("expected all 3 solar flags hydrated as sent today, got %+v", sched)
	}

	// 6. Legacy AlertConfig migration defaults solar schedule toggles to enabled
	legacy := AlertConfig{Enabled: true, LowBatteryWarnPct: 30, LowBatteryCritPct: 20}
	migrated := legacy.Sanitize()
	if !migrated.SunupEnabled || !migrated.SundownEnabled || !migrated.DailySummaryEnabled || migrated.DailySummaryHour != 21 {
		t.Fatalf("legacy AlertConfig did not migrate solar defaults: %+v", migrated)
	}

	// 7. On-demand preview summary pushes cleanly
	prevN, prevRes, err := eng.SendDailySummaryNow(ctx, ep, false)
	if err != nil || prevRes.Sent != 1 || !strings.Contains(prevN.Title, "Daily Solar Summary") {
		t.Fatalf("SendDailySummaryNow failed: n=%+v res=%+v err=%v", prevN, prevRes, err)
	}

	mu.Lock()
	totalPushed := len(sentPush)
	mu.Unlock()
	if totalPushed != 4 {
		t.Fatalf("expected 4 push messages (sunup, sundown, daily_summary, on-demand), got %d", totalPushed)
	}

	// 8. Concurrent cold instances sharing one store only emit a daily event once
	sharedStore := NewMemoryStore()
	eodTime := time.Date(2026, 12, 1, 21, 2, 0, 0, loc)
	inst1 := NewEngine(ctx, EngineConfig{Store: sharedStore, NowFunc: func() time.Time { return eodTime }, SyncPush: true})
	inst2 := NewEngine(ctx, EngineConfig{Store: sharedStore, NowFunc: func() time.Time { return eodTime }, SyncPush: true})
	a1 := inst1.CheckSolarSchedule(ctx)
	a2 := inst2.CheckSolarSchedule(ctx)
	if len(a1)+len(a2) != 1 {
		t.Fatalf("expected exactly 1 daily_summary across two concurrent instances, got inst1=%d inst2=%d", len(a1), len(a2))
	}
}

func TestLFPVoltageAlertsAndSolarHarvestAnomaly(t *testing.T) {
	// 1. 4S LiFePO4 voltage-to-SOC curve spot checks.
	if got := models.EstimateLFPSOC(13.6); got != 100 {
		t.Fatalf("EstimateLFPSOC(13.6) = %d, want 100", got)
	}
	if got := models.EstimateLFPSOC(13.2); got != 70 {
		t.Fatalf("EstimateLFPSOC(13.2) = %d, want 70", got)
	}
	if got := models.EstimateLFPSOC(12.8); got != 15 {
		t.Fatalf("EstimateLFPSOC(12.8) = %d, want 15", got)
	}
	if got := models.EstimateLFPSOC(12.3); got != 10 {
		t.Fatalf("EstimateLFPSOC(12.3) = %d, want 10", got)
	}
	if got := models.EstimateLFPSOC(11.4); got != 0 {
		t.Fatalf("EstimateLFPSOC(11.4) = %d, want 0", got)
	}

	ctx := context.Background()
	mem := NewMemoryStore()
	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)
	eng := NewEngine(ctx, EngineConfig{
		Store:    mem,
		NowFunc:  func() time.Time { return now },
		SyncPush: true,
	})

	// 2. Voltage warning at 12.8V even when Rover reports inflated 75% SOC.
	tWarn := &models.Telemetry{
		Timestamp:           now,
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          75,
		BatteryVoltage:      12.8,
		BatteryTemperatureC: 17,
		PVPower:             5,
	}
	alerts := eng.EvaluateTelemetry(ctx, tWarn)
	if len(alerts) != 1 || alerts[0].RuleKey != "battery_low" || !strings.Contains(alerts[0].Body, "Rover 75%") {
		t.Fatalf("expected voltage-triggered battery_low with LFP detail, got %+v", alerts)
	}

	// 3. Voltage critical escalation at 12.3V with Rover still reporting 60%.
	now = now.Add(10 * time.Minute)
	tCrit := *tWarn
	tCrit.Timestamp = now
	tCrit.BatterySOC = 60
	tCrit.BatteryVoltage = 12.3
	alerts = eng.EvaluateTelemetry(ctx, &tCrit)
	if len(alerts) != 1 || alerts[0].RuleKey != "battery_critical" || alerts[0].Severity != SeverityCritical {
		t.Fatalf("expected battery_critical at 12.3V, got %+v", alerts)
	}

	// 4. 13.0V stays in alert state (requires >= 13.2V recovery).
	now = now.Add(10 * time.Minute)
	tMid := tCrit
	tMid.Timestamp = now
	tMid.BatterySOC = 85
	tMid.BatteryVoltage = 13.0
	if alerts := eng.EvaluateTelemetry(ctx, &tMid); len(alerts) != 0 {
		t.Fatalf("expected no recovery at 13.0V (<13.2V), got %+v", alerts)
	}

	// 5. Recharging to 13.25V triggers battery_recovered.
	now = now.Add(10 * time.Minute)
	tRec := tMid
	tRec.Timestamp = now
	tRec.BatteryVoltage = 13.25
	alerts = eng.EvaluateTelemetry(ctx, &tRec)
	if len(alerts) != 1 || alerts[0].RuleKey != "battery_recovered" {
		t.Fatalf("expected battery_recovered at 13.25V, got %+v", alerts)
	}

	// 6. Solar harvest anomaly: bright sun (>=250 W/m2) for 30+ min with <30W PV on non-full battery (<13.4V).
	eng.UpdateContext(&tMid, nil, map[string]interface{}{
		"status": "online",
		"measurements": map[string]interface{}{
			"solar_radiation_wm2": 420.0,
		},
	})
	now = now.Add(10 * time.Minute)
	tShaded := tRec
	tShaded.Timestamp = now
	tShaded.BatteryVoltage = 13.2
	tShaded.PVPower = 8
	if alerts := eng.EvaluateTelemetry(ctx, &tShaded); len(alerts) != 0 {
		t.Fatalf("should not fire harvest anomaly immediately at t=0, got %+v", alerts)
	}
	now = now.Add(31 * time.Minute)
	tShaded.Timestamp = now
	alerts = eng.EvaluateTelemetry(ctx, &tShaded)
	if len(alerts) != 1 || alerts[0].RuleKey != "solar_harvest_anomaly" {
		t.Fatalf("expected solar_harvest_anomaly after 31m of 420 W/m2 & 8W PV, got %+v", alerts)
	}

	// Recovery when PV jumps back to 120W.
	now = now.Add(10 * time.Minute)
	tClear := tShaded
	tClear.Timestamp = now
	tClear.PVPower = 120
	alerts = eng.EvaluateTelemetry(ctx, &tClear)
	if len(alerts) != 1 || alerts[0].RuleKey != "solar_harvest_restored" {
		t.Fatalf("expected solar_harvest_restored at 120W PV, got %+v", alerts)
	}
}

func TestAlertsDoNotBankUpAcrossDaysAndStateTransitions(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "renology_notif_nonbanking_*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dir)

	st, err := storage.NewStorage(dir)
	if err != nil {
		t.Fatalf("NewStorage: %v", err)
	}
	defer st.Close()

	sq, err := NewSQLiteStore(st.DB())
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	loc, _ := time.LoadLocation("America/Toronto")
	baseNow := time.Date(2026, 12, 5, 13, 0, 0, 0, loc)

	// 1. Seed a legacy banked-up SQLite backlog spanning 5 days (including date-stamped
	// solar tags, repeated BLE link flaps, and superseded battery warnings).
	legacyRows := []Notification{
		{ID: "old_sunup_d1", Timestamp: baseNow.Add(-96 * time.Hour), Category: CategorySolar, Severity: SeverityInfo, RuleKey: "sunup", Title: "Sunup Dec 1", Tag: "renology-sunup-2026-12-01"},
		{ID: "old_sundown_d1", Timestamp: baseNow.Add(-87 * time.Hour), Category: CategorySolar, Severity: SeverityInfo, RuleKey: "sundown", Title: "Sundown Dec 1", Tag: "renology-sundown-2026-12-01"},
		{ID: "old_summary_d4", Timestamp: baseNow.Add(-16 * time.Hour), Category: CategorySolar, Severity: SeverityInfo, RuleKey: "daily_summary", Title: "Daily Summary Dec 4", Tag: "renology-daily-summary-2026-12-04"},
		{ID: "today_sunup", Timestamp: baseNow.Add(-5 * time.Hour), Category: CategorySolar, Severity: SeverityInfo, RuleKey: "sunup", Title: "Sunup Dec 5", Tag: "renology-sunup-2026-12-05"},
		{ID: "old_batt_low", Timestamp: baseNow.Add(-10 * time.Hour), Category: CategoryBattery, Severity: SeverityWarning, RuleKey: "battery_low", Title: "Low Battery", Tag: "renology-battery-soc"},
		{ID: "today_batt_rec", Timestamp: baseNow.Add(-2 * time.Hour), Category: CategoryBattery, Severity: SeverityRecovery, RuleKey: "battery_recovered", Title: "Battery Recovered", Tag: "renology-battery-soc"},
		// Superseded warning (36h ago) behind an already-expired recovery (30h ago):
		// neither should resurface after compaction.
		{ID: "stale_ble_off", Timestamp: baseNow.Add(-36 * time.Hour), Category: CategoryLink, Severity: SeverityCritical, RuleKey: "ble_offline", Title: "BLE Offline", Tag: "renology-ble-link"},
		{ID: "stale_ble_rec", Timestamp: baseNow.Add(-30 * time.Hour), Category: CategoryLink, Severity: SeverityRecovery, RuleKey: "ble_restored", Title: "BLE Restored", Tag: "renology-ble-link"},
		// Active unrecovered critical fault from 30h ago stays visible (up to 48h).
		{ID: "active_fault", Timestamp: baseNow.Add(-30 * time.Hour), Category: CategoryFault, Severity: SeverityCritical, RuleKey: "fault_active", Title: "Controller Fault", Tag: "renology-controller-fault"},
	}
	for _, n := range legacyRows {
		_, execErr := st.DB().ExecContext(ctx,
			`INSERT INTO notifications (id, timestamp, category, severity, rule_key, title, body, url, tag, acknowledged, push_sent, push_total)
			 VALUES (?, ?, ?, ?, ?, ?, '', '/', ?, 0, 0, 0)`,
			n.ID, n.Timestamp.UTC().Format(time.RFC3339Nano), n.Category, n.Severity, n.RuleKey, n.Title, n.Tag,
		)
		if execErr != nil {
			t.Fatalf("seed legacy row %s: %v", n.ID, execErr)
		}
	}

	// 2. Booting Engine automatically prunes the legacy backlog down to the 3 active/latest slots.
	now := baseNow
	var (
		mu         sync.Mutex
		pushedTags []string
	)
	eng := NewEngine(ctx, EngineConfig{
		Store:    sq,
		NowFunc:  func() time.Time { return now },
		SyncPush: true,
		Sender: func(_ context.Context, msg []byte, _ *webpush.Subscription, _ *webpush.Options) (*http.Response, error) {
			var p PushPayload
			_ = json.Unmarshal(msg, &p)
			mu.Lock()
			pushedTags = append(pushedTags, p.Tag)
			mu.Unlock()
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		},
	})
	_ = sq.SaveSubscription(ctx, PushSubscription{
		ID:       SubscriptionID("https://fcm.googleapis.com/fcm/send/pixel-9"),
		Endpoint: "https://fcm.googleapis.com/fcm/send/pixel-9",
		P256DH:   "k",
		Auth:     "a",
	})

	items, err := eng.ListRecentNotifications(ctx, 50)
	if err != nil {
		t.Fatalf("ListRecentNotifications: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("expected legacy backlog compacted to 3 alerts (battery_recovered, sunup, active_fault), got %d: %+v", len(items), items)
	}
	if items[0].ID != "today_batt_rec" || items[1].ID != "today_sunup" || items[2].ID != "active_fault" {
		t.Fatalf("unexpected surviving compacted alerts: %+v", items)
	}

	// 3. Subsequent sundown & daily_summary replace the single solar slot using
	// the stable tag "renology-solar-daily" (never date-stamped).
	sun := storage.GetDorsetSunTimes(baseNow)
	now = sun.Sunset.In(loc).Add(2 * time.Minute)
	if alerts := eng.CheckSolarSchedule(ctx); len(alerts) != 1 || alerts[0].Tag != "renology-solar-daily" {
		t.Fatalf("expected sundown with stable tag renology-solar-daily, got %+v", alerts)
	}

	now = time.Date(2026, 12, 5, 21, 1, 0, 0, loc)
	if alerts := eng.CheckSolarSchedule(ctx); len(alerts) != 1 || alerts[0].Tag != "renology-solar-daily" {
		t.Fatalf("expected daily_summary with stable tag renology-solar-daily, got %+v", alerts)
	}

	// Repeated test notifications also replace a single stable "renology-test" slot.
	now = now.Add(time.Minute)
	if _, _, err := eng.SendTestNotification(ctx, "", true); err != nil {
		t.Fatalf("SendTestNotification 1: %v", err)
	}
	now = now.Add(time.Minute)
	if _, _, err := eng.SendTestNotification(ctx, "", true); err != nil {
		t.Fatalf("SendTestNotification 2: %v", err)
	}

	items, err = eng.ListRecentNotifications(ctx, 50)
	if err != nil {
		t.Fatalf("ListRecentNotifications after updates: %v", err)
	}
	solarCount, testCount := 0, 0
	for _, it := range items {
		switch CanonicalAlertSlot(it.Tag, it.RuleKey) {
		case "renology-solar-daily":
			solarCount++
			if it.RuleKey != "daily_summary" {
				t.Errorf("expected latest solar slot to be daily_summary, got %s", it.RuleKey)
			}
		case "renology-test":
			testCount++
		}
	}
	if solarCount != 1 || testCount != 1 {
		t.Fatalf("expected 1 solar slot and 1 test slot (no banking), got solar=%d test=%d items=%+v", solarCount, testCount, items)
	}

	// 4. Advance clock past 24h (routine) and 48h (active fault) -> idle list returns 0.
	now = now.Add(25 * time.Hour)
	items, err = eng.ListRecentNotifications(ctx, 50)
	if err != nil {
		t.Fatalf("ListRecentNotifications after expiry: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected all expired alerts pruned after 25h idle, got %d: %+v", len(items), items)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, tag := range pushedTags {
		if tag != "renology-solar-daily" && tag != "renology-test" {
			t.Errorf("unexpected non-stable push tag: %q", tag)
		}
	}
}

func TestBMSCutoffAlertSuppressionAndWhBoundedRecovery(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStore()
	now := time.Date(2026, 12, 6, 6, 0, 0, 0, time.UTC)
	eng := NewEngine(ctx, EngineConfig{
		Store:    mem,
		NowFunc:  func() time.Time { return now },
		SyncPush: true,
	})
	eng.UpdateContext(nil, nil, map[string]interface{}{
		"status": "online",
		"measurements": map[string]interface{}{
			"solar_radiation_wm2": 450.0,
		},
	})

	// 1. Active BMS Charge Cutoff at 12.3V body-diode drop -> emits bms_charge_cutoff
	// warning ONLY (MUST suppress false battery_critical and solar_harvest_anomaly!).
	heldSOC := 20
	cutoffTelem := &models.Telemetry{
		Timestamp:           now,
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          59,
		BatteryLFPSOC:       &heldSOC,
		BatterySOCSource:    models.SOCSourceBMSCutoffHeld,
		BMSChargeCutoff:     true,
		BMSCutoffReason:     "Cold BMS charge cutoff (−0.6V body-diode drop to 12.3V)",
		RestingAnchorV:      12.9,
		BatteryVoltage:      12.3,
		BatteryTemperatureC: 4,
		PVPower:             0,
		ChargingStatus:      "Deactivated",
	}
	alerts := eng.EvaluateTelemetry(ctx, cutoffTelem)
	if len(alerts) != 1 || alerts[0].RuleKey != "bms_charge_cutoff" {
		t.Fatalf("expected strictly 1 bms_charge_cutoff alert (suppressing false battery_critical), got %+v", alerts)
	}

	// 2. Even 45 min later in 450 W/m² bright sun with 0W PV, BMS cutoff suppresses harvest anomaly.
	now = now.Add(45 * time.Minute)
	cutoffDay := *cutoffTelem
	cutoffDay.Timestamp = now
	cutoffDay.BatteryVoltage = 14.3
	cutoffDay.BatterySOC = 100
	cutoffDay.ChargingStatus = "Boost"
	if dup := eng.EvaluateTelemetry(ctx, &cutoffDay); len(dup) != 0 {
		t.Fatalf("expected 0 alerts during ongoing BMS cutoff (no harvest anomaly / false recovery), got %+v", dup)
	}

	// 3. BMS cutoff clears when charging resumes -> emits bms_cutoff_cleared recovery.
	now = now.Add(15 * time.Minute)
	resumedSOC := 22
	resumed := &models.Telemetry{
		Timestamp:           now,
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          88,
		BatteryLFPSOC:       &resumedSOC,
		BatterySOCSource:    models.SOCSourceWhBoundedCharge,
		BMSChargeCutoff:     false,
		BatteryVoltage:      13.2,
		BatteryCurrent:      2.5,
		PVPower:             35,
		BatteryTemperatureC: 7,
		ChargingStatus:      "MPPT",
	}
	alerts = eng.EvaluateTelemetry(ctx, resumed)
	if len(alerts) != 1 || alerts[0].RuleKey != "bms_cutoff_cleared" {
		t.Fatalf("expected bms_cutoff_cleared recovery, got %+v", alerts)
	}

	// 4. Low battery warning at 12.8V resting -> daytime 4W trickle to 13.2V with Wh-bounded SOC=17%
	// MUST NOT flap "battery_recovered"!
	now = now.Add(15 * time.Minute)
	lowSOC := 15
	eng.EvaluateTelemetry(ctx, &models.Telemetry{
		Timestamp:           now,
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          84,
		BatteryLFPSOC:       &lowSOC,
		BatterySOCSource:    models.SOCSourceRestingOCV,
		BatteryVoltage:      12.8,
		BatteryTemperatureC: 7,
		ChargingStatus:      "Deactivated",
	})
	now = now.Add(15 * time.Minute)
	trickleSOC := 17
	if flap := eng.EvaluateTelemetry(ctx, &models.Telemetry{
		Timestamp:           now,
		MACAddress:          "60:98:66:F9:84:D6",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          100,
		BatteryLFPSOC:       &trickleSOC,
		BatterySOCSource:    models.SOCSourceWhBoundedCharge,
		BatteryVoltage:      13.2,
		PVPower:             4,
		BatteryTemperatureC: 8,
		ChargingStatus:      "MPPT",
	}); len(flap) != 0 {
		t.Fatalf("expected 4W daytime trickle (Wh-bounded SOC 17%%) NOT to flap battery_recovered, got %+v", flap)
	}
}

func TestEngineRoverProfileGuardAndWarmStallAlert(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) // 5:00 AM EST (before Dorset sunrise)
	eng := NewEngine(ctx, EngineConfig{
		Store:    NewMemoryStore(),
		NowFunc:  func() time.Time { return now },
		SyncPush: true,
	})

	// 1. Suboptimal factory LI profile + 75h BMS cutoff at +6°C probe -> emits both
	//    rover_profile_warning and bms_cutoff_warm_stall (non-banking tags).
	zero := 0
	soc := 20
	t1 := &models.Telemetry{
		Timestamp:           now,
		MACAddress:          "60:98:66:F9:84:D6",
		Model:               "RNG-CTRL-RVR20",
		BatteryType:         "Lithium (LFP)",
		BatterySOC:          100,
		BatteryLFPSOC:       &soc,
		BatterySOCSource:    models.SOCSourceBMSCutoffHeld,
		BMSChargeCutoff:     true,
		BMSCutoffSince:      now.Add(-75 * time.Hour).Format(time.RFC3339),
		RestingAnchorV:      12.9,
		BatteryVoltage:      14.3,
		BatteryTemperatureC: 6,
		ChargingStatus:      "Boost",
		ControllerProfile: &models.ControllerChargeProfile{
			RecognizedVoltageV: 12,
			BatteryTypeCode:    4,
			BatteryType:        "Lithium (LFP)",
			OverVoltageV:       16.0,
			ChargingLimitV:     15.5,
			BoostV:             14.4,
			FloatV:             14.4,
			TempCompCoeff:      &zero,
		},
	}
	// First tick fires onset bms_charge_cutoff + rover_profile_warning.
	a1 := eng.EvaluateTelemetry(ctx, t1)
	if len(a1) != 2 {
		t.Fatalf("expected 2 initial alerts (bms_charge_cutoff + rover_profile_warning), got %+v", a1)
	}

	// Second tick 10m later while still stalled >48h at 6°C -> fires single bms_cutoff_warm_stall (no duplicate profile warning).
	now = now.Add(10 * time.Minute)
	t2 := *t1
	t2.Timestamp = now
	a2 := eng.EvaluateTelemetry(ctx, &t2)
	if len(a2) != 1 || a2[0].RuleKey != "bms_cutoff_warm_stall" {
		t.Fatalf("expected single bms_cutoff_warm_stall alert, got %+v", a2)
	}

	// Third tick 10m later -> zero duplicate alerts.
	now = now.Add(10 * time.Minute)
	t3 := t2
	t3.Timestamp = now
	if dup := eng.EvaluateTelemetry(ctx, &t3); len(dup) != 0 {
		t.Fatalf("expected 0 duplicate alerts, got %+v", dup)
	}

	// Fourth tick: Rover switched to optimal USER profile -> emits rover_profile_optimal recovery!
	now = now.Add(10 * time.Minute)
	t4 := t3
	t4.Timestamp = now
	t4.BatteryType = "Custom"
	t4.ControllerProfile = &models.ControllerChargeProfile{
		RecognizedVoltageV:  12,
		BatteryTypeCode:     5,
		BatteryType:         "Custom",
		OverVoltageV:        14.8,
		ChargingLimitV:      14.6,
		BoostV:              14.2,
		FloatV:              13.4,
		EqualizeDurationMin: 0,
		BoostDurationMin:    60,
		TempCompCoeff:       &zero,
	}
	a4 := eng.EvaluateTelemetry(ctx, &t4)
	if len(a4) != 1 || a4[0].RuleKey != "rover_profile_optimal" {
		t.Fatalf("expected rover_profile_optimal recovery, got %+v", a4)
	}
}
