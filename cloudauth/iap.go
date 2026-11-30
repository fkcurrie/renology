package cloudauth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type serviceAccountKey struct {
	ClientEmail  string `json:"client_email"`
	PrivateKey   string `json:"private_key"`
	PrivateKeyID string `json:"private_key_id"`
}

type cachedJWT struct {
	token  string
	expiry time.Time
}

// IAPTransport wraps an underlying http.RoundTripper and attaches a locally
// RS256-signed Service Account JWT (Authorization: Bearer <jwt>) with aud set
// to the exact requested endpoint URL (https://<host><path>) as required by
// Google Cloud IAP on Cloud Run. Requests to any other host (e.g. local
// 127.0.0.1:8088 weather) are passed through untouched.
type IAPTransport struct {
	Base         http.RoundTripper
	TargetHost   string
	ClientEmail  string
	PrivateKeyID string
	PrivateKey   *rsa.PrivateKey

	mu    sync.Mutex
	cache map[string]cachedJWT
}

// NewIAPTransportFromKeyFile loads a GCP Service Account JSON key and returns
// an http.RoundTripper that authenticates requests to cloudURL through native
// Google Cloud IAP using self-signed RS256 JWTs (zero external OAuth network
// roundtrips). When saKeyFile is empty, returns base unchanged.
func NewIAPTransportFromKeyFile(cloudURL, saKeyFile string, base http.RoundTripper) (http.RoundTripper, error) {
	if base == nil {
		base = http.DefaultTransport
	}
	saKeyFile = strings.TrimSpace(saKeyFile)
	if saKeyFile == "" {
		return base, nil
	}
	raw, err := os.ReadFile(saKeyFile)
	if err != nil {
		return nil, fmt.Errorf("cloudauth: read service account key: %w", err)
	}
	return NewIAPTransportFromKeyJSON(cloudURL, raw, base)
}

// NewIAPTransportFromKeyJSON parses GCP Service Account JSON bytes into an IAPTransport.
func NewIAPTransportFromKeyJSON(cloudURL string, keyJSON []byte, base http.RoundTripper) (http.RoundTripper, error) {
	if base == nil {
		base = http.DefaultTransport
	}
	parsed, err := url.Parse(strings.TrimSpace(cloudURL))
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("cloudauth: invalid cloud URL %q", cloudURL)
	}
	var sa serviceAccountKey
	if err := json.Unmarshal(keyJSON, &sa); err != nil {
		return nil, fmt.Errorf("cloudauth: parse service account JSON: %w", err)
	}
	if sa.ClientEmail == "" || sa.PrivateKey == "" || sa.PrivateKeyID == "" {
		return nil, errors.New("cloudauth: service account JSON missing client_email, private_key, or private_key_id")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, errors.New("cloudauth: invalid PEM block in service account private_key")
	}
	var rsaKey *rsa.PrivateKey
	if pkcs8, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		k, ok := pkcs8.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("cloudauth: service account key is not RSA")
		}
		rsaKey = k
	} else if pkcs1, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
		rsaKey = pkcs1
	} else {
		return nil, fmt.Errorf("cloudauth: parse RSA private key: %w", err)
	}

	return &IAPTransport{
		Base:         base,
		TargetHost:   parsed.Host,
		ClientEmail:  sa.ClientEmail,
		PrivateKeyID: sa.PrivateKeyID,
		PrivateKey:   rsaKey,
		cache:        make(map[string]cachedJWT),
	}, nil
}

// RoundTrip attaches an endpoint-scoped self-signed IAP JWT on requests to TargetHost.
func (t *IAPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	if t.PrivateKey == nil || req.URL == nil || !strings.EqualFold(req.URL.Host, t.TargetHost) {
		return base.RoundTrip(req)
	}
	audience := req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
	jwtStr, err := t.signedJWTForAudience(audience, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	cloned := req.Clone(req.Context())
	cloned.Header.Set("Authorization", "Bearer "+jwtStr)
	return base.RoundTrip(cloned)
}

func (t *IAPTransport) signedJWTForAudience(audience string, now time.Time) (string, error) {
	t.mu.Lock()
	if t.cache == nil {
		t.cache = make(map[string]cachedJWT)
	}
	if c, ok := t.cache[audience]; ok && now.Add(45*time.Second).Before(c.expiry) {
		t.mu.Unlock()
		return c.token, nil
	}
	t.mu.Unlock()

	exp := now.Add(5 * time.Minute)
	hdrBytes, _ := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": t.PrivateKeyID,
	})
	clmBytes, _ := json.Marshal(map[string]any{
		"iss": t.ClientEmail,
		"sub": t.ClientEmail,
		"aud": audience,
		"iat": now.Unix(),
		"exp": exp.Unix(),
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(clmBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, t.PrivateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("cloudauth: sign IAP JWT: %w", err)
	}
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	t.mu.Lock()
	t.cache[audience] = cachedJWT{token: token, expiry: exp}
	t.mu.Unlock()
	return token, nil
}
