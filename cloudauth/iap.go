package cloudauth

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/oauth2"
	"google.golang.org/api/idtoken"
	"google.golang.org/api/option"
)

// IAPTransport wraps an underlying http.RoundTripper and injects a Google-signed
// OIDC ID token (Authorization: Bearer <id_token>) solely on outbound requests
// targeting targetHost (the IAP-protected Cloud Run service). Requests to other
// hosts (such as http://127.0.0.1:8088 local weather) are passed through untouched.
type IAPTransport struct {
	Base        http.RoundTripper
	TokenSource oauth2.TokenSource
	TargetHost  string
}

// NewIAPTransport returns a RoundTripper that attaches cached OIDC ID tokens
// for iapAudience (the Google-managed IAP OAuth Client ID) on requests directed
// at cloudURL. When iapAudience is empty, it returns base unchanged.
func NewIAPTransport(ctx context.Context, cloudURL, iapAudience, saKeyFile string, base http.RoundTripper) (http.RoundTripper, error) {
	if base == nil {
		base = http.DefaultTransport
	}
	iapAudience = strings.TrimSpace(iapAudience)
	if iapAudience == "" {
		return base, nil
	}
	parsed, err := url.Parse(strings.TrimSpace(cloudURL))
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("cloudauth: invalid cloud URL %q", cloudURL)
	}
	var opts []option.ClientOption
	if keyPath := strings.TrimSpace(saKeyFile); keyPath != "" {
		opts = append(opts, option.WithCredentialsFile(keyPath))
	}
	ts, err := idtoken.NewTokenSource(ctx, iapAudience, opts...)
	if err != nil {
		return nil, fmt.Errorf("cloudauth: init OIDC token source for IAP: %w", err)
	}
	return &IAPTransport{
		Base:        base,
		TokenSource: oauth2.ReuseTokenSource(nil, ts),
		TargetHost:  parsed.Host,
	}, nil
}

// RoundTrip attaches an IAP OIDC Bearer token to requests matching TargetHost.
func (t *IAPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if t.TokenSource == nil || req.URL == nil || !strings.EqualFold(req.URL.Host, t.TargetHost) {
		return base.RoundTrip(req)
	}
	tok, err := t.TokenSource.Token()
	if err != nil {
		return nil, fmt.Errorf("cloudauth: fetch IAP OIDC token: %w", err)
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	return base.RoundTrip(cloned)
}
