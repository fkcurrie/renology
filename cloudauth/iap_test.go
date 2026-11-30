package cloudauth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func makeTestSAKeyJSON(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	b, _ := json.Marshal(map[string]string{
		"client_email":   "renology-edge-sa@solaria-solar.iam.gserviceaccount.com",
		"private_key":    pemStr,
		"private_key_id": "test-kid-123",
	})
	return b
}

func TestIAPTransportSelfSignedJWTScopedToEndpoint(t *testing.T) {
	var gotCloudAuth, gotCloudToken string
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCloudAuth = r.Header.Get("Authorization")
		gotCloudToken = r.Header.Get("X-Renology-Token")
		w.WriteHeader(http.StatusOK)
	}))
	defer cloudSrv.Close()

	var gotLocalAuth string
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLocalAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer localSrv.Close()

	tr, err := NewIAPTransportFromKeyJSON(cloudSrv.URL, makeTestSAKeyJSON(t), http.DefaultTransport)
	if err != nil {
		t.Fatalf("NewIAPTransportFromKeyJSON: %v", err)
	}
	client := &http.Client{Transport: tr}

	// Cloud Run request gets RS256 self-signed JWT with aud = exact endpoint URL (no query).
	req, _ := http.NewRequest(http.MethodPost, cloudSrv.URL+"/api/telemetry/push?foo=bar", nil)
	req.Header.Set("X-Renology-Token", "edge-sync-secret")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("cloud request failed: %v", err)
	}
	resp.Body.Close()
	if !strings.HasPrefix(gotCloudAuth, "Bearer ") {
		t.Fatalf("expected Bearer JWT, got %q", gotCloudAuth)
	}
	if gotCloudToken != "edge-sync-secret" {
		t.Fatalf("X-Renology-Token = %q, want edge-sync-secret", gotCloudToken)
	}
	parts := strings.Split(strings.TrimPrefix(gotCloudAuth, "Bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode JWT payload: %v", err)
	}
	var claims map[string]any
	_ = json.Unmarshal(payloadJSON, &claims)
	wantAud := cloudSrv.URL + "/api/telemetry/push"
	if claims["aud"] != wantAud {
		t.Fatalf("JWT aud = %v, want %q", claims["aud"], wantAud)
	}
	if claims["iss"] != "renology-edge-sa@solaria-solar.iam.gserviceaccount.com" {
		t.Fatalf("JWT iss = %v", claims["iss"])
	}

	// Local weather request must NOT receive the IAP JWT.
	resp2, err := client.Get(localSrv.URL + "/api/weather/current")
	if err != nil {
		t.Fatalf("local request failed: %v", err)
	}
	resp2.Body.Close()
	if gotLocalAuth != "" {
		t.Fatalf("local Authorization = %q, want empty", gotLocalAuth)
	}

	// Empty key path returns base transport untouched.
	plain, err := NewIAPTransportFromKeyFile(cloudSrv.URL, "", http.DefaultTransport)
	if err != nil || plain != http.DefaultTransport {
		t.Fatalf("expected plain transport when key path is empty, got %T err=%v", plain, err)
	}
}
