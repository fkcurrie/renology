package cloudauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"golang.org/x/oauth2"
)

func TestIAPTransportScopedToTargetHost(t *testing.T) {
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

	u, _ := url.Parse(cloudSrv.URL)
	tr := &IAPTransport{
		Base:        http.DefaultTransport,
		TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fake-oidc-jwt"}),
		TargetHost:  u.Host,
	}
	client := &http.Client{Transport: tr}

	// Request to Cloud Run host gets OIDC Bearer token alongside X-Renology-Token.
	req, _ := http.NewRequest(http.MethodPost, cloudSrv.URL+"/api/telemetry/push", nil)
	req.Header.Set("X-Renology-Token", "edge-sync-secret")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("cloud request failed: %v", err)
	}
	resp.Body.Close()
	if gotCloudAuth != "Bearer fake-oidc-jwt" {
		t.Fatalf("cloud Authorization = %q, want Bearer fake-oidc-jwt", gotCloudAuth)
	}
	if gotCloudToken != "edge-sync-secret" {
		t.Fatalf("cloud X-Renology-Token = %q, want edge-sync-secret", gotCloudToken)
	}

	// Request to a different host (e.g. local weather station) must NOT receive the OIDC token.
	resp2, err := client.Get(localSrv.URL + "/api/weather/current")
	if err != nil {
		t.Fatalf("local request failed: %v", err)
	}
	resp2.Body.Close()
	if gotLocalAuth != "" {
		t.Fatalf("local Authorization = %q, want empty", gotLocalAuth)
	}

	// Empty audience returns base transport untouched.
	plain, err := NewIAPTransport(context.Background(), cloudSrv.URL, "", "", http.DefaultTransport)
	if err != nil || plain != http.DefaultTransport {
		t.Fatalf("expected plain transport when audience is empty, got %T err=%v", plain, err)
	}
}
