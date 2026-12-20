package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"renology/camera"
	"renology/models"
	"renology/notifications"
	"renology/storage"
)

func TestWebServerEndpoints(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "renology_web_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	store, err := storage.NewStorage(tempDir)
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}

	// Seed sample telemetry
	now := time.Now()
	sample := &models.Telemetry{
		Timestamp:              now,
		DeviceName:             "BT-TH-66F984D6",
		Model:                  "RNG-CTRL-RVR20",
		BatterySOC:             100,
		BatteryVoltage:         13.2,
		PVVoltage:              28.5,
		PVPower:                160,
		ChargingStatus:         "MPPT",
		BatteryType:            "Lithium (LFP)",
		RatedCurrentAmps:       20,
		RatedVoltageVolts:      24,
		PowerGenerationTodayWh: 420,
	}
	if err := store.Save(sample); err != nil {
		t.Fatalf("store.Save failed: %v", err)
	}

	server, err := NewServer(ServerConfig{
		ListenAddr: ":0",
		Storage:    store,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	// Test 1: GET / (index.html)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET / 200 OK, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "RENOLOGY") || !strings.Contains(body, "fuelGaugeCanvas") {
		t.Errorf("Index page missing expected HTML markers")
	}

	// Test 2: GET /style.css
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/style.css", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /style.css 200 OK, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/css") {
		t.Errorf("Expected Content-Type text/css, got %s", rec.Header().Get("Content-Type"))
	}

	// Test 3: GET /app.js
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/app.js", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /app.js 200 OK, got %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Errorf("Expected javascript content type, got %s", rec.Header().Get("Content-Type"))
	}

	// Test 4: GET /api/status
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/status", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/status 200 OK, got %d", rec.Code)
	}
	var telem models.Telemetry
	if err := json.Unmarshal(rec.Body.Bytes(), &telem); err != nil {
		t.Fatalf("Failed to parse /api/status JSON: %v", err)
	}
	if telem.BatterySOC != 100 {
		t.Errorf("Expected SOC 100, got %d", telem.BatterySOC)
	}
	if telem.Model != "RNG-CTRL-RVR20" {
		t.Errorf("Expected model RNG-CTRL-RVR20, got %s", telem.Model)
	}

	// Test 4b: GET /api/display
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/display", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/display 200 OK, got %d", rec.Code)
	}
	var dispResp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &dispResp); err != nil {
		t.Fatalf("Failed to parse /api/display JSON: %v", err)
	}
	if _, ok := dispResp["screen_asleep"]; !ok {
		t.Errorf("Expected screen_asleep in /api/display response")
	}

	// Test 5: GET /api/history
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/history", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/history 200 OK, got %d", rec.Code)
	}
	var hist models.HistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hist); err != nil {
		t.Fatalf("Failed to parse /api/history JSON: %v", err)
	}
	if len(hist.Points24h) != 96 {
		t.Errorf("Expected 96 24h points, got %d", len(hist.Points24h))
	}
	if len(hist.Days7d) != 7 {
		t.Errorf("Expected 7 days, got %d", len(hist.Days7d))
	}

	// Test 6: GET /api/health
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/health", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/health 200 OK, got %d", rec.Code)
	}

	// Test 7: GET /api/weather
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/weather", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/weather 200 OK, got %d", rec.Code)
	}
	var weatherMap map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &weatherMap); err != nil {
		t.Fatalf("Failed to parse /api/weather JSON: %v", err)
	}

	// Test 8: GET /api/history/recent?minutes=60
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/history/recent?minutes=60", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/history/recent 200 OK, got %d", rec.Code)
	}
	var recentResp models.RecentHistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &recentResp); err != nil {
		t.Fatalf("Failed to parse /api/history/recent JSON: %v", err)
	}
	if recentResp.TotalSamples != 1 {
		t.Errorf("Expected 1 sample in recent history, got %d", recentResp.TotalSamples)
	}
}

func TestCloudRelayPush(t *testing.T) {
	// Initialize server in Cloud Relay mode with a secret token
	server, err := NewServer(ServerConfig{
		ListenAddr: ":0",
		CloudRelay: true,
		CloudToken: "secret123",
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	pushPayload := models.CloudSyncPayload{
		Telemetry: &models.Telemetry{
			Timestamp:      time.Now(),
			DeviceName:     "BT-TH-66F984D6",
			Model:          "RNG-CTRL-RVR20",
			BatterySOC:     99,
			BatteryVoltage: 13.4,
			PVVoltage:      35.2,
			PVPower:        220,
			ChargingStatus: "MPPT",
		},
		Weather: map[string]interface{}{
			"outdoor_temp_c": 21.5,
			"solar_wm2":      650,
			"status":         "online",
		},
		History: &models.HistoryResponse{
			Points24h: []models.HistoryPoint24h{
				{TimeLabel: "12:00", SolarPowerW: 220, PVVoltage: 35.2},
			},
			Days7d: []models.DailySummary7d{
				{DayLabel: "Today", PeakSolarWatts: 220, EnergyWh: 1500},
			},
		},
		Timestamp: time.Now(),
	}
	bodyBytes, _ := json.Marshal(pushPayload)

	// 1. Test unauthorized push (wrong token)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/telemetry/push", strings.NewReader(string(bodyBytes)))
	req.Header.Set("X-Renology-Token", "wrong_token")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 Unauthorized, got %d", rec.Code)
	}

	// 2. Test authorized push (correct token) returns camera_action=idle when no viewer
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/telemetry/push", strings.NewReader(string(bodyBytes)))
	req.Header.Set("X-Renology-Token", "secret123")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}
	var pushResp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &pushResp); err != nil {
		t.Fatalf("Failed to parse push response JSON: %v", err)
	}
	if pushResp["camera_action"] != "idle" {
		t.Errorf("Expected camera_action=idle when no viewer, got %v", pushResp["camera_action"])
	}

	// 2b. Test authorized push returns camera_action=start when a viewer is registered
	sub, _ := server.CameraRelay().RegisterViewer()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/telemetry/push", strings.NewReader(string(bodyBytes)))
	req.Header.Set("X-Renology-Token", "secret123")
	server.httpServer.Handler.ServeHTTP(rec, req)
	server.CameraRelay().UnregisterViewer(sub)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK with viewer, got %d", rec.Code)
	}
	pushResp = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &pushResp); err != nil {
		t.Fatalf("Failed to parse push response JSON: %v", err)
	}
	if pushResp["camera_action"] != "start" {
		t.Errorf("Expected camera_action=start when viewer active, got %v", pushResp["camera_action"])
	}

	// 3. Test GET /api/status returns pushed telemetry
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/status", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/status 200 OK, got %d", rec.Code)
	}
	var status models.Telemetry
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("Failed to parse status JSON: %v", err)
	}
	if status.BatterySOC != 99 || status.PVPower != 220 {
		t.Errorf("Unexpected status data: SOC=%d PV=%d", status.BatterySOC, status.PVPower)
	}

	// 4. Test GET /api/weather returns pushed weather
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/weather", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/weather 200 OK, got %d", rec.Code)
	}
	var weather map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &weather); err != nil {
		t.Fatalf("Failed to parse weather JSON: %v", err)
	}
	if weather["outdoor_temp_c"] != 21.5 {
		t.Errorf("Unexpected weather temp: %v", weather["outdoor_temp_c"])
	}

	// 5. Test GET /api/history returns pushed history
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/history", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/history 200 OK, got %d", rec.Code)
	}
	var hist models.HistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hist); err != nil {
		t.Fatalf("Failed to parse history JSON: %v", err)
	}
	if len(hist.Points24h) != 1 || hist.Points24h[0].SolarPowerW != 220 {
		t.Errorf("Unexpected history response: %+v", hist)
	}

	// 6. Test Security Headers
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("Expected X-Content-Type-Options: nosniff, got %s", rec.Header().Get("X-Content-Type-Options"))
	}
	if rec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("Expected X-Frame-Options: SAMEORIGIN, got %s", rec.Header().Get("X-Frame-Options"))
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("Expected Content-Security-Policy, got %s", rec.Header().Get("Content-Security-Policy"))
	}

	// 7. Test ~750KB history push (plain + gzip) succeeds, while >4MiB is rejected
	var bigPts []models.HistoryPoint24h
	for i := 0; i < 2500; i++ {
		bt := 5.0
		ct := 7.0
		bigPts = append(bigPts, models.HistoryPoint24h{
			Timestamp:       time.Now().Add(-time.Duration(i) * time.Minute),
			TimeLabel:       "12:00",
			SolarPowerW:     120,
			BatteryVoltage:  13.2,
			BatteryTempC:    &bt,
			ControllerTempC: &ct,
		})
	}
	bigPushBytes, _ := json.Marshal(models.CloudSyncPayload{
		Telemetry: &models.Telemetry{Timestamp: time.Now(), BatterySOC: 80, BatteryVoltage: 13.2},
		History:   &models.HistoryResponse{Points24h5m: bigPts},
		Timestamp: time.Now(),
	})
	if len(bigPushBytes) <= 512*1024 {
		t.Fatalf("expected test history payload >512KB, got %d bytes", len(bigPushBytes))
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/telemetry/push", bytes.NewReader(bigPushBytes))
	req.Header.Set("X-Renology-Token", "secret123")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK for 750KB history push, got %d: %s", rec.Code, rec.Body.String())
	}

	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, _ = gzw.Write(bigPushBytes)
	_ = gzw.Close()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/telemetry/push", bytes.NewReader(gzBuf.Bytes()))
	req.Header.Set("X-Renology-Token", "secret123")
	req.Header.Set("Content-Encoding", "gzip")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK for gzipped history push, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. Test oversized payload rejection (>4MiB)
	hugePayload := strings.Repeat("A", 4*1024*1024+1024)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/telemetry/push", strings.NewReader(hugePayload))
	req.Header.Set("X-Renology-Token", "secret123")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("Expected 400 or 413 for oversized body, got %d", rec.Code)
	}
}

func TestCameraEndpoints(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "renology_camera_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	store, err := storage.NewStorage(tempDir)
	if err != nil {
		t.Fatalf("NewStorage failed: %v", err)
	}

	server, err := NewServer(ServerConfig{
		ListenAddr: ":0",
		CloudToken: "cam-secret-456",
		CloudRelay: true,
		Storage:    store,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	// 1. Test GET /api/camera/status
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/camera/status", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Expected GET /api/camera/status 200 OK, got %d", rec.Code)
	}
	var camStatus map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &camStatus); err != nil {
		t.Fatalf("Failed to parse camera status JSON: %v", err)
	}
	if camStatus["available"] != true {
		t.Errorf("Expected available=true in camera status")
	}
	if camStatus["is_cloud_relay"] != true {
		t.Errorf("Expected is_cloud_relay=true")
	}

	// 2. Test POST /api/camera/ingress without token (should be 401 Unauthorized)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/camera/ingress", strings.NewReader("fake fmp4 data"))
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 Unauthorized without token, got %d", rec.Code)
	}

	// 3. Test POST /api/camera/ingress with invalid token (should be 401)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/camera/ingress", strings.NewReader("fake fmp4 data"))
	req.Header.Set("X-Renology-Token", "wrong-token")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 Unauthorized with wrong token, got %d", rec.Code)
	}

	// 4. Test GET /api/camera/wait-request without token (should be 401)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/wait-request", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("Expected 401 Unauthorized for wait-request without token, got %d", rec.Code)
	}

	// 4b. Cost regression guard: authorized GET /api/camera/wait-request MUST return
	//     immediately (204 No Content in < 200ms) and never hold a 25s Cloud Run long-poll.
	startWait := time.Now()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/wait-request", nil)
	req.Header.Set("X-Renology-Token", "cam-secret-456")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("Expected 204 No Content for wait-request with no viewer, got %d", rec.Code)
	}
	if elapsed := time.Since(startWait); elapsed > 200*time.Millisecond {
		t.Fatalf("Cost regression: /api/camera/wait-request blocked for %v (must be non-blocking)", elapsed)
	}

	// 4c. Authorized GET /api/camera/wait-request returns 200 {"action":"start"} when viewer active
	sub, _ := server.CameraRelay().RegisterViewer()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/wait-request", nil)
	req.Header.Set("X-Renology-Token", "cam-secret-456")
	server.httpServer.Handler.ServeHTTP(rec, req)
	server.CameraRelay().UnregisterViewer(sub)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK for wait-request with active viewer, got %d", rec.Code)
	}
	var waitResp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &waitResp); err != nil {
		t.Fatalf("Failed to parse wait-request JSON: %v", err)
	}
	if waitResp["action"] != "start" {
		t.Errorf("Expected action=start, got %q", waitResp["action"])
	}

	// 5. Test direct GET /api/camera/stream without ticket (should be 403 Forbidden)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/stream", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Expected 403 Forbidden for direct stream without ticket, got %d", rec.Code)
	}

	// 6. Test POST /api/camera/ticket from unauthorized origin (should be 403 Forbidden)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/camera/ticket", nil)
	req.Header.Set("Origin", "https://malicious-site.example.com")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Expected 403 Forbidden for ticket request from untrusted origin, got %d", rec.Code)
	}

	// 7. Test POST /api/camera/ticket from valid dashboard origin (should be 200 OK with ticket)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/camera/ticket", nil)
	req.Header.Set("Origin", "https://solar.sfle.ca")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK for valid dashboard origin ticket, got %d", rec.Code)
	}
	var ticketResp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &ticketResp); err != nil {
		t.Fatalf("Failed to parse ticket JSON: %v", err)
	}
	ticketStr, ok := ticketResp["ticket"].(string)
	if !ok || ticketStr == "" {
		t.Fatalf("Expected non-empty ticket string, got %v", ticketResp["ticket"])
	}

	// 8. Test GET /api/camera/stream with tampered ticket (should be 403 Forbidden)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/stream?ticket=123456.abcdef.invalidhash", nil)
	req.Header.Set("Origin", "https://solar.sfle.ca")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Expected 403 Forbidden for tampered ticket, got %d", rec.Code)
	}

	// 9. Test edge server mode (CloudRelay=false): ticket request should be rejected with 403
	edgeServer, err := NewServer(ServerConfig{
		ListenAddr: ":0",
		CloudRelay: false,
	})
	if err != nil {
		t.Fatalf("NewServer edge failed: %v", err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/camera/ticket", nil)
	req.Header.Set("Origin", "http://localhost:8080")
	edgeServer.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Expected 403 Forbidden for ticket request on edge host, got %d", rec.Code)
	}

	// 10. Test GET /api/camera/events (empty initially)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/events", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK for /api/camera/events, got %d", rec.Code)
	}
	var eventsResp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &eventsResp); err != nil {
		t.Fatalf("Failed to parse events JSON: %v", err)
	}
	if eventsResp["count"] != float64(0) {
		t.Errorf("Expected 0 events initially, got %v", eventsResp["count"])
	}

	// 11. Test event saving and retrieval via EventStore
	testEvt := camera.CameraEvent{
		TriggerType: "sound",
		Title:       "Test Sound Spike",
		DurationSec: 30,
		PreRollSec:  20,
	}
	if err := server.EventStore().Save(testEvt, []byte("fake_mp4_bytes")); err != nil {
		t.Fatalf("Failed to save event to store: %v", err)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/events", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK for events list after save, got %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &eventsResp)
	if eventsResp["count"] != float64(1) {
		t.Errorf("Expected 1 event after save, got %v", eventsResp["count"])
	}

	eventsList := eventsResp["events"].([]interface{})
	firstEvt := eventsList[0].(map[string]interface{})
	evtID := firstEvt["id"].(string)

	// 12. Test GET /api/camera/events/{id}.mp4
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/camera/events/"+evtID+".mp4", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK for event media, got %d", rec.Code)
	}
	if rec.Body.String() != "fake_mp4_bytes" {
		t.Errorf("Expected fake_mp4_bytes, got %s", rec.Body.String())
	}
}

func TestPWAAssetsAndHeaders(t *testing.T) {
	server, err := NewServer(ServerConfig{
		ListenAddr: ":0",
		CloudRelay: true,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	// 1. Index page links manifest and install button
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	html := rec.Body.String()
	for _, marker := range []string{`rel="manifest"`, `/manifest.json`, `id="installAppBtn"`, `apple-touch-icon`} {
		if !strings.Contains(html, marker) {
			t.Errorf("GET / HTML missing PWA marker %q", marker)
		}
	}

	// 2. Manifest JSON is valid, standalone, and includes separate any + maskable 192 & 512 PNG icons
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/manifest.json", nil)
	req.Host = "renology-952659886764.us-central1.run.app"
	req.Header.Set("Origin", "https://renology-952659886764.us-central1.run.app")
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /manifest.json status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/manifest+json") {
		t.Errorf("manifest Content-Type = %q, want application/manifest+json", ct)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("manifest Access-Control-Allow-Credentials = %q, want true for same-origin", got)
	}
	var manifest struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		StartURL string `json:"start_url"`
		Display  string `json:"display"`
		Icons    []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Type    string `json:"type"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("Failed to parse manifest.json: %v", err)
	}
	if manifest.ID != "/" || manifest.StartURL != "/" || manifest.Display != "standalone" {
		t.Errorf("Unexpected manifest metadata: %+v", manifest)
	}
	if len(manifest.Icons) < 4 {
		t.Errorf("Expected at least 4 icon entries (192/512 any+maskable), got %d", len(manifest.Icons))
	}

	// 3. Service worker has Service-Worker-Allowed and no-cache headers
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/sw.js", nil)
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sw.js status = %d, want 200", rec.Code)
	}
	if swa := rec.Header().Get("Service-Worker-Allowed"); swa != "/" {
		t.Errorf("sw.js Service-Worker-Allowed = %q, want /", swa)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Errorf("sw.js Content-Type = %q, want javascript", rec.Header().Get("Content-Type"))
	}

	// 4. PNG icons exist and begin with the PNG magic header
	pngMagic := "\x89PNG\r\n\x1a\n"
	for _, path := range []string{"/icon-192.png", "/icon-512.png"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest("GET", path, nil)
		server.httpServer.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
			t.Errorf("%s Content-Type = %q, want image/png", path, ct)
		}
		if !strings.HasPrefix(rec.Body.String(), pngMagic) {
			t.Errorf("%s does not start with valid PNG header", path)
		}
	}
}

func TestNotificationAndWebPushEndpoints(t *testing.T) {
	memStore := notifications.NewMemoryStore()

	var (
		mu         sync.Mutex
		dispatched []string
	)
	loc, _ := time.LoadLocation("America/Toronto")
	fixedMidday := time.Date(2026, 11, 29, 14, 0, 0, 0, loc)
	eng := notifications.NewEngine(context.Background(), notifications.EngineConfig{
		Store:        memStore,
		DashboardURL: "https://solar.sfle.ca",
		NowFunc:      func() time.Time { return fixedMidday },
		SyncPush:     true,
		Sender: func(_ context.Context, _ []byte, s *webpush.Subscription, _ *webpush.Options) (*http.Response, error) {
			mu.Lock()
			dispatched = append(dispatched, s.Endpoint)
			mu.Unlock()
			return &http.Response{
				StatusCode: http.StatusCreated,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		},
	})

	server, err := NewServer(ServerConfig{
		ListenAddr:         ":0",
		CloudRelay:         true,
		CloudToken:         "tok-secret",
		NotificationEngine: eng,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	// 1. UI markers & Service Worker Web Push handlers
	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	html := rec.Body.String()
	for _, marker := range []string{`id="alertsBtn"`, `id="alertsModal"`, `id="toastStack"`, `notifications.js`} {
		if !strings.Contains(html, marker) {
			t.Errorf("GET / missing notification UI marker %q", marker)
		}
	}

	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/sw.js", nil))
	sw := rec.Body.String()
	for _, marker := range []string{`addEventListener('push'`, `addEventListener('notificationclick'`, `showNotification`, `RENOLOGY_PUSH`, `getNotifications`, `RENOLOGY_CLEAR_PUSH_TRAY`} {
		if !strings.Contains(sw, marker) {
			t.Errorf("GET /sw.js missing push marker %q", marker)
		}
	}

	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/notifications.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("GET /notifications.js failed: status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 2. VAPID public key auto-generation
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/notifications/push/vapid-public-key", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET vapid key status=%d", rec.Code)
	}
	var vapidResp struct {
		PublicKey       string `json:"public_key"`
		SubscriberCount int    `json:"subscriber_count"`
		StorageBackend  string `json:"storage_backend"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &vapidResp); err != nil {
		t.Fatalf("decode vapid response: %v", err)
	}
	if vapidResp.PublicKey == "" || vapidResp.StorageBackend != "memory" {
		t.Fatalf("unexpected vapid response: %+v", vapidResp)
	}

	// 3. Reject cross-site subscribe & non-HTTPS endpoint
	badOriginReq := httptest.NewRequest("POST", "/api/notifications/push/subscribe", strings.NewReader(`{"endpoint":"https://fcm.googleapis.com/fcm/send/a","keys":{"p256dh":"k","auth":"a"}}`))
	badOriginReq.Header.Set("Origin", "https://evil.example.com")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, badOriginReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site origin, got %d", rec.Code)
	}

	badEpReq := httptest.NewRequest("POST", "/api/notifications/push/subscribe", strings.NewReader(`{"endpoint":"javascript:alert(1)","keys":{"p256dh":"k","auth":"a"}}`))
	badEpReq.Header.Set("Origin", "https://solar.sfle.ca")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, badEpReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid endpoint, got %d", rec.Code)
	}

	// 4. Subscribe an Android Chrome App device
	phoneEndpoint := "https://fcm.googleapis.com/fcm/send/android-pixel-1"
	subReq := httptest.NewRequest("POST", "/api/notifications/push/subscribe", strings.NewReader(
		`{"endpoint":"`+phoneEndpoint+`","keys":{"p256dh":"p256dh-val","auth":"auth-val"}}`,
	))
	subReq.Header.Set("Origin", "https://solar.sfle.ca")
	subReq.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Chrome/131.0.0.0 Mobile Safari/537.36")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, subReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscribe status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Push low-battery + controller fault telemetry -> triggers web alerts + Web Push
	pushPayload := models.CloudSyncPayload{
		Telemetry: &models.Telemetry{
			Timestamp:              time.Now(),
			MACAddress:             "60:98:66:F9:84:D6",
			BatterySOC:             24,
			BatteryVoltage:         12.6,
			BatteryTemperatureC:    15,
			ControllerTemperatureC: 25,
			ChargingStatus:         "MPPT",
			PVPower:                18,
			FaultCode:              1 << 5,
		},
		Timestamp: time.Now(),
	}
	rawPush, _ := json.Marshal(pushPayload)
	tReq := httptest.NewRequest("POST", "/api/telemetry/push", strings.NewReader(string(rawPush)))
	tReq.Header.Set("X-Renology-Token", "tok-secret")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, tReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("telemetry push status=%d", rec.Code)
	}

	// 6. GET /api/notifications returns both alerts unread
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/notifications", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/notifications status=%d", rec.Code)
	}
	var listResp struct {
		Notifications   []notifications.Notification `json:"notifications"`
		UnreadCount     int                          `json:"unread_count"`
		SubscriberCount int                          `json:"subscriber_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode notifications list: %v", err)
	}
	if listResp.UnreadCount != 2 || len(listResp.Notifications) != 2 || listResp.SubscriberCount != 1 {
		t.Fatalf("unexpected notifications list: %+v", listResp)
	}

	mu.Lock()
	pushedCount := len(dispatched)
	mu.Unlock()
	if pushedCount != 2 {
		t.Fatalf("expected 2 Web Push dispatches, got %d", pushedCount)
	}

	// 7. Acknowledge all notifications
	ackReq := httptest.NewRequest("POST", "/api/notifications/ack", strings.NewReader(`{"all":true}`))
	ackReq.Header.Set("Origin", "https://solar.sfle.ca")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, ackReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("ack status=%d", rec.Code)
	}
	var ackResp struct {
		UnreadCount int `json:"unread_count"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ackResp)
	if ackResp.UnreadCount != 0 {
		t.Fatalf("expected unread_count=0 after ack all, got %d", ackResp.UnreadCount)
	}

	// 8. Update alert config (including solar schedule)
	cfgReq := httptest.NewRequest("POST", "/api/notifications/config", strings.NewReader(`{"low_battery_warn_pct":35,"low_battery_crit_pct":22,"sunup_enabled":true,"sundown_enabled":true,"daily_summary_enabled":true,"daily_summary_hour":20}`))
	cfgReq.Header.Set("Origin", "https://solar.sfle.ca")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, cfgReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("config update status=%d", rec.Code)
	}
	var cfgResp notifications.AlertConfig
	_ = json.Unmarshal(rec.Body.Bytes(), &cfgResp)
	if cfgResp.LowBatteryWarnPct != 35 || cfgResp.LowBatteryCritPct != 22 || cfgResp.DailySummaryHour != 20 {
		t.Fatalf("unexpected updated config: %+v", cfgResp)
	}

	// 8b. On-demand Daily Stats summary endpoint & solar_schedule metadata
	sumReq := httptest.NewRequest("POST", "/api/notifications/daily-summary", strings.NewReader(`{"endpoint":"`+phoneEndpoint+`"}`))
	sumReq.Header.Set("Origin", "https://solar.sfle.ca")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, sumReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("daily-summary status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Daily Solar Summary") {
		t.Errorf("daily-summary response missing expected title: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/notifications", nil))
	if !strings.Contains(rec.Body.String(), `"solar_schedule"`) || !strings.Contains(rec.Body.String(), `"summary_time":"8:00 PM"`) {
		t.Errorf("GET /api/notifications missing updated solar_schedule: %s", rec.Body.String())
	}

	// 9. Per-device test push & cooldown
	testReq := httptest.NewRequest("POST", "/api/notifications/push/test", strings.NewReader(`{"endpoint":"`+phoneEndpoint+`"}`))
	testReq.Header.Set("Origin", "https://solar.sfle.ca")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, testReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("test push status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Immediate second call hits 429 cooldown
	testReq2 := httptest.NewRequest("POST", "/api/notifications/push/test", strings.NewReader(`{"endpoint":"`+phoneEndpoint+`"}`))
	testReq2.Header.Set("Origin", "https://solar.sfle.ca")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, testReq2)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on immediate repeat test push, got %d", rec.Code)
	}

	// 10. Unsubscribe
	unsubReq := httptest.NewRequest("POST", "/api/notifications/push/unsubscribe", strings.NewReader(`{"endpoint":"`+phoneEndpoint+`"}`))
	unsubReq.Header.Set("Origin", "https://solar.sfle.ca")
	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, unsubReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("unsubscribe status=%d", rec.Code)
	}
}

func TestHealthIAPUserIdentity(t *testing.T) {
	server, err := NewServer(ServerConfig{
		ListenAddr: ":0",
		CloudRelay: true,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	// 1. Standard X-Goog-Authenticated-User-Email header.
	req := httptest.NewRequest("GET", "/api/health", nil)
	req.Header.Set("X-Goog-Authenticated-User-Email", "accounts.google.com:frank@sfle.ca")
	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"user":"frank@sfle.ca"`) {
		t.Fatalf("expected frank@sfle.ca in /api/health, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Native Cloud Run --iap X-Goog-IAP-JWT-Assertion fallback.
	req2 := httptest.NewRequest("GET", "/api/health", nil)
	// Base64url({"email":"family@sfle.ca"}) = eyJlbWFpbCI6ImZhbWlseUBzZmxlLmNhIn0
	req2.Header.Set("X-Goog-IAP-JWT-Assertion", "eyJhbGciOiJFUzI1NiJ9.eyJlbWFpbCI6ImZhbWlseUBzZmxlLmNhIn0.sig")
	rec2 := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"user":"family@sfle.ca"`) {
		t.Fatalf("expected family@sfle.ca from JWT assertion, got %d %s", rec2.Code, rec2.Body.String())
	}
}

func TestPowerFlowAssets(t *testing.T) {
	server, err := NewServer(ServerConfig{
		ListenAddr: ":0",
		CloudRelay: true,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}

	rec := httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	html := rec.Body.String()
	for _, marker := range []string{`id="powerFlowSection"`, `id="powerFlowSvg"`, `id="pfVerdictBadge"`, `id="pfBattFillRect"`, `powerflow.js`} {
		if !strings.Contains(html, marker) {
			t.Errorf("GET / missing power-flow marker %q", marker)
		}
	}

	rec = httptest.NewRecorder()
	server.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/powerflow.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /powerflow.js status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("GET /powerflow.js Content-Type = %q, want javascript", ct)
	}
	js := rec.Body.String()
	for _, marker := range []string{"RenologyPowerFlow", "classifyPowerFlow"} {
		if !strings.Contains(js, marker) {
			t.Errorf("GET /powerflow.js missing %q", marker)
		}
	}
}
