package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"renology/camera"
)

func TestRenologySecurityHardening(t *testing.T) {
	// 1. Event ID path traversal is rejected / replaced with safe server ID.
	if camera.IsSafeEventID("../../etc/cron.d/pwn") || camera.IsSafeEventID("a/b") || camera.IsSafeEventID("") {
		t.Fatal("unsafe event ID accepted")
	}
	if !camera.IsSafeEventID("evt_20261209_120000_motion_a1b2c3") {
		t.Fatal("valid event ID rejected")
	}
	es := camera.NewEventStore(t.TempDir())
	if err := es.Save(camera.CameraEvent{ID: "../../escape", TriggerType: "manual"}, []byte("mp4")); err != nil {
		t.Fatalf("Save with unsafe ID should safely regenerate ID: %v", err)
	}
	if _, _, err := es.Get("../../escape"); err == nil {
		t.Fatal("expected Get with traversal ID to fail")
	}

	// 2. CloudRelay mode fails closed when CloudToken is empty across ALL ingest endpoints.
	srv, err := NewServer(ServerConfig{
		CloudRelay: true,
		CloudToken: "",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	for _, tc := range []struct {
		name string
		fn   http.HandlerFunc
		meth string
		path string
	}{
		{"panel_scan_report", srv.handlePanelScanReport, http.MethodPost, "/api/panel-scan/report"},
		{"advisor_report", srv.handleAdvisorReportPush, http.MethodPost, "/api/advisor/report"},
		{"camera_wait", srv.handleCameraWaitRequest, http.MethodGet, "/api/camera/wait-request"},
		{"camera_ingress", srv.handleCameraIngress, http.MethodPost, "/api/camera/ingress"},
		{"camera_events_post", srv.handleCameraEvents, http.MethodPost, "/api/camera/events"},
	} {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(tc.meth, tc.path, bytes.NewBufferString(`{}`))
		tc.fn(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s failed open in CloudRelay mode without CloudToken: status=%d", tc.name, rr.Code)
		}
	}

	// 3. Blanket third-party *.run.app origin is rejected; exact r.Host and solar.sfle.ca allowed.
	reqEvil := httptest.NewRequest(http.MethodPost, "/api/camera/ticket", nil)
	reqEvil.Host = "renology-952659886764.us-central1.run.app"
	if srv.isValidDashboardOrigin(reqEvil, "https://attacker-evil.run.app", "") {
		t.Fatal("third-party *.run.app origin must be rejected")
	}
	if !srv.isValidDashboardOrigin(reqEvil, "https://renology-952659886764.us-central1.run.app", "") {
		t.Fatal("exact matching r.Host should be allowed")
	}
	if !srv.isValidDashboardOrigin(reqEvil, "https://solar.sfle.ca", "") {
		t.Fatal("solar.sfle.ca should be allowed")
	}

	// 4. Web Push SSRF endpoints (localhost, raw IP, arbitrary HTTPS) are rejected.
	for _, bad := range []string{
		"http://127.0.0.1:8088/api/weather/current",
		"http://localhost:8080/api/status",
		"https://169.254.169.254/computeMetadata/v1/",
		"https://evil.example.com/push",
	} {
		if isValidPushEndpoint(bad) {
			t.Fatalf("expected SSRF push endpoint %q to be rejected", bad)
		}
	}
	if !isValidPushEndpoint("https://fcm.googleapis.com/fcm/send/abc123") {
		t.Fatal("expected valid FCM push endpoint to be accepted")
	}
	if !isValidPushEndpoint("https://jmt17.google.com/fcm/send/abc123") {
		t.Fatal("expected valid Chrome jmt17.google.com push endpoint to be accepted")
	}
}
