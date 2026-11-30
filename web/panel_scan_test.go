package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"renology/models"
	"renology/notifications"
)

func TestPanelScanReportAndAlertFlow(t *testing.T) {
	mem := notifications.NewMemoryStore()
	eng := notifications.NewEngine(context.Background(), notifications.EngineConfig{
		Store:        mem,
		DashboardURL: "https://solar.sfle.ca",
	})
	srv, err := NewServer(ServerConfig{
		CloudRelay:         true,
		CloudToken:         "test-token-123",
		NotificationEngine: eng,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	// 1. Unauthorized POST rejected on Cloud Relay
	req := httptest.NewRequest(http.MethodPost, "/api/panel-scan/report", bytes.NewBufferString(`{}`))
	rec := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// 2. Authorized POST with snow obstruction + JPEG image persists and fires alert
	fakeJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xff, 0xd9}
	rad := 310.0
	upload := models.PanelScanUploadPayload{
		Report: models.PanelScanReport{
			State:              "completed",
			CameraID:           "1022433203",
			CameraName:         "Driveway",
			ScanID:             "scan-1",
			Date:               "2026-11-30",
			WindowType:         "peak_sun",
			ScannedAt:          time.Now().UTC(),
			Obstructed:         true,
			Condition:          "snow",
			CoveragePct:        65,
			Severity:           "major",
			Summary:            "Wet snow covering the lower half of all four panels.",
			AlignmentOffsetPct: 1.2,
			PVPowerW:           4,
			SolarRadWM2:        &rad,
		},
		ImageBase64: base64.StdEncoding.EncodeToString(fakeJPEG),
		Windows: &models.SolarWindowsResponse{
			PeakSunHour:   10,
			PeakSunTime:   "10:30",
			PeakSunSource: "history",
			LowSunHour:    14,
			LowSunTime:    "14:30",
			LowSunSource:  "history",
			ComputedAt:    time.Now().UTC(),
		},
	}
	raw, _ := json.Marshal(upload)
	req = httptest.NewRequest(http.MethodPost, "/api/panel-scan/report", bytes.NewReader(raw))
	req.Header.Set("X-Renology-Token", "test-token-123")
	rec = httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on report upload, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["alerted"] != true {
		t.Fatalf("expected alerted=true for snow obstruction, got %+v", resp)
	}

	// 3. GET /api/panel-scan returns saved report + windows + image_url
	req = httptest.NewRequest(http.MethodGet, "/api/panel-scan", nil)
	rec = httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/panel-scan status %d", rec.Code)
	}
	var statusResp struct {
		Latest  *models.PanelScanReport      `json:"latest"`
		Windows *models.SolarWindowsResponse `json:"windows"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("decode panel-scan: %v", err)
	}
	if statusResp.Latest == nil || statusResp.Latest.Condition != "snow" || !statusResp.Latest.HasImage || statusResp.Latest.ImageURL == "" {
		t.Fatalf("unexpected latest panel scan: %+v", statusResp.Latest)
	}
	if statusResp.Windows == nil || statusResp.Windows.PeakSunTime != "10:30" || statusResp.Windows.LowSunTime != "14:30" {
		t.Fatalf("unexpected windows: %+v", statusResp.Windows)
	}

	// 4. GET /api/panel-scan/image.jpg returns exact JPEG bytes
	req = httptest.NewRequest(http.MethodGet, "/api/panel-scan/image.jpg", nil)
	rec = httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), fakeJPEG) {
		t.Fatalf("unexpected image response: status=%d len=%d", rec.Code, rec.Body.Len())
	}

	// 5. Scanning lease update preserves previous completed image & condition
	exp := time.Now().Add(2 * time.Minute)
	scanStart := models.PanelScanUploadPayload{
		Report: models.PanelScanReport{
			State:          "scanning",
			CameraID:       "1022433203",
			CameraName:     "Driveway",
			LeaseHolder:    "renology-panel-scan",
			LeaseExpiresAt: &exp,
			WindowType:     "low_sun",
		},
	}
	raw, _ = json.Marshal(scanStart)
	req = httptest.NewRequest(http.MethodPost, "/api/panel-scan/report", bytes.NewReader(raw))
	req.Header.Set("X-Renology-Token", "test-token-123")
	rec = httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("scanning state upload failed: %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/panel-scan", nil)
	rec = httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(rec, req)
	_ = json.Unmarshal(rec.Body.Bytes(), &statusResp)
	if statusResp.Latest.State != "scanning" || !statusResp.Latest.HasImage || statusResp.Latest.Condition != "snow" {
		t.Fatalf("expected scanning state preserving previous image/condition, got %+v", statusResp.Latest)
	}

	// 6. Verify notification history contains the snow alert
	items, _ := mem.ListNotifications(context.Background(), 10)
	if len(items) != 1 || items[0].RuleKey != "panel_obstructed_snow" {
		t.Fatalf("expected 1 panel_obstructed_snow alert, got %+v", items)
	}
}
