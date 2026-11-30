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

	var hitEndpoints []string
	eng := NewEngine(ctx, EngineConfig{
		Store: mem,
		Sender: func(_ context.Context, _ []byte, s *webpush.Subscription, _ *webpush.Options) (*http.Response, error) {
			hitEndpoints = append(hitEndpoints, s.Endpoint)
			return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		},
		SyncPush: true,
	})

	_, res, err := eng.SendTestNotification(ctx, ep1)
	if err != nil {
		t.Fatalf("SendTestNotification: %v", err)
	}
	if res.Sent != 1 || res.Total != 1 {
		t.Fatalf("expected 1/1 push sent, got %+v", res)
	}
	if len(hitEndpoints) != 1 || hitEndpoints[0] != ep1 {
		t.Fatalf("expected test push strictly to ep1, got %v", hitEndpoints)
	}
}

func TestParseDeviceLabel(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Chrome/131.0.0.0 Mobile Safari/537.36": "Android Chrome",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36":                 "Linux Chrome",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1":          "iOS Safari",
	}
	for ua, want := range cases {
		if got := ParseDeviceLabel(ua); got != want {
			t.Errorf("ParseDeviceLabel(%q) = %q, want %q", ua, got, want)
		}
	}
}
