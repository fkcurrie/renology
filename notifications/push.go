package notifications

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// PushSender abstracts webpush.SendNotificationWithContext for deterministic testing.
type PushSender func(ctx context.Context, message []byte, s *webpush.Subscription, options *webpush.Options) (*http.Response, error)

// SubscriptionID hashes a push endpoint URL into a stable 32-char document ID.
func SubscriptionID(endpoint string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(endpoint)))
	return hex.EncodeToString(sum[:16])
}

// EnsureVAPIDKeys loads the persisted VAPID keypair or generates and stores a
// fresh ECDSA P-256 pair on first use.
func EnsureVAPIDKeys(ctx context.Context, st Store, subject string) (*VAPIDKeys, error) {
	if keys, err := st.GetVAPIDKeys(ctx); err != nil {
		return nil, err
	} else if keys != nil && keys.PublicKey != "" && keys.PrivateKey != "" {
		return keys, nil
	}

	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return nil, fmt.Errorf("generate VAPID keys: %w", err)
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = DefaultVAPIDSubject
	}
	keys := VAPIDKeys{
		PublicKey:  pub,
		PrivateKey: priv,
		Subject:    subject,
		CreatedAt:  time.Now().UTC(),
	}
	if err := st.SaveVAPIDKeys(ctx, keys); err != nil {
		return nil, fmt.Errorf("persist VAPID keys: %w", err)
	}
	return &keys, nil
}

// BroadcastPush delivers an encrypted RFC 8291 Web Push message to all subscribed
// phones and browser clients, automatically pruning expired (404/410) endpoints.
func BroadcastPush(ctx context.Context, st Store, payload PushPayload, subject string, sender PushSender) (PushDeliveryResult, error) {
	subs, err := st.ListSubscriptions(ctx)
	if err != nil {
		return PushDeliveryResult{}, err
	}
	if len(subs) == 0 {
		return PushDeliveryResult{}, nil
	}
	return DeliverToSubscriptions(ctx, st, subs, payload, subject, sender)
}

// SendPushToEndpoint delivers a Web Push message strictly to the single subscription
// matching endpoint (used for per-device test notifications on public dashboards).
func SendPushToEndpoint(ctx context.Context, st Store, endpoint string, payload PushPayload, subject string, sender PushSender) (PushDeliveryResult, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return PushDeliveryResult{}, fmt.Errorf("missing subscription endpoint")
	}
	sub, err := st.GetSubscription(ctx, SubscriptionID(endpoint))
	if err != nil {
		return PushDeliveryResult{}, err
	}
	if sub == nil {
		return PushDeliveryResult{}, fmt.Errorf("subscription not registered on server")
	}
	return DeliverToSubscriptions(ctx, st, []PushSubscription{*sub}, payload, subject, sender)
}

// DeliverToSubscriptions dispatches payload concurrently to the supplied subscriptions.
func DeliverToSubscriptions(ctx context.Context, st Store, subs []PushSubscription, payload PushPayload, subject string, sender PushSender) (PushDeliveryResult, error) {
	if len(subs) == 0 {
		return PushDeliveryResult{}, nil
	}
	if sender == nil {
		sender = webpush.SendNotificationWithContext
	}

	keys, err := EnsureVAPIDKeys(ctx, st, subject)
	if err != nil {
		return PushDeliveryResult{}, err
	}

	if payload.Icon == "" {
		payload.Icon = "/icon-192.png"
	}
	if payload.Badge == "" {
		payload.Badge = "/icon-192.png"
	}
	if payload.URL == "" {
		payload.URL = "/"
	}
	if payload.Timestamp.IsZero() {
		payload.Timestamp = time.Now().UTC()
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return PushDeliveryResult{}, err
	}

	subEmail := keys.Subject
	if subEmail == "" {
		subEmail = DefaultVAPIDSubject
	}
	// webpush-go prepends "mailto:" internally when Subscriber has no scheme.
	subEmail = strings.TrimPrefix(subEmail, "mailto:")

	// Always use high urgency (matching Android FCM high-priority wake behaviour)
	// so Doze / Adaptive Battery never delays or suppresses phone notifications.
	urgency := webpush.UrgencyHigh

	httpClient := newSafePushHTTPClient(15 * time.Second)

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		res = PushDeliveryResult{Total: len(subs)}
	)
	for _, sub := range subs {
		wg.Add(1)
		go func(s PushSubscription) {
			defer wg.Done()
			wpSub := &webpush.Subscription{
				Endpoint: s.Endpoint,
				Keys: webpush.Keys{
					P256dh: s.P256DH,
					Auth:   s.Auth,
				},
			}
			resp, err := sender(ctx, raw, wpSub, &webpush.Options{
				Subscriber:      subEmail,
				VAPIDPublicKey:  keys.PublicKey,
				VAPIDPrivateKey: keys.PrivateKey,
				TTL:             3600,
				Urgency:         urgency,
				HTTPClient:      httpClient,
			})
			if resp != nil && resp.Body != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
			}
			if err != nil {
				log.Printf("[Notifications] Web Push send error (%s): %v", s.DeviceLabel, err)
				mu.Lock()
				res.Failed++
				mu.Unlock()
				return
			}
			if resp == nil {
				mu.Lock()
				res.Failed++
				mu.Unlock()
				return
			}
			switch {
			case resp.StatusCode >= 200 && resp.StatusCode < 300:
				mu.Lock()
				res.Sent++
				mu.Unlock()
			case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
				log.Printf("[Notifications] Pruning expired Web Push subscription (%s, HTTP %d)", s.DeviceLabel, resp.StatusCode)
				pruneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = st.DeleteSubscription(pruneCtx, s.ID)
				cancel()
				mu.Lock()
				res.Removed++
				mu.Unlock()
			default:
				log.Printf("[Notifications] Web Push rejected (%s, HTTP %d)", s.DeviceLabel, resp.StatusCode)
				mu.Lock()
				res.Failed++
				mu.Unlock()
			}
		}(sub)
	}
	wg.Wait()
	return res, nil
}

func newSafePushHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			var allowed []net.IP
			for _, ipAddr := range ips {
				addr, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok {
					return nil, fmt.Errorf("invalid IP resolved for %s", host)
				}
				addr = addr.Unmap()
				if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
					return nil, fmt.Errorf("blocked push delivery to private/local IP %s", addr.String())
				}
				allowed = append(allowed, ipAddr.IP)
			}
			if len(allowed) == 0 {
				return nil, fmt.Errorf("no routable IP resolved for %s", host)
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(allowed[0].String(), port))
		},
		TLSHandshakeTimeout: 8 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ParseDeviceLabel derives a concise human-readable label (e.g. "Android Chrome")
// from an HTTP User-Agent string.
func ParseDeviceLabel(ua string) string {
	l := strings.ToLower(ua)
	osName := "Browser"
	switch {
	case strings.Contains(l, "android"):
		osName = "Android"
	case strings.Contains(l, "iphone") || strings.Contains(l, "ipad"):
		osName = "iOS"
	case strings.Contains(l, "cros"):
		osName = "ChromeOS"
	case strings.Contains(l, "mac os x") || strings.Contains(l, "macintosh"):
		osName = "macOS"
	case strings.Contains(l, "windows"):
		osName = "Windows"
	case strings.Contains(l, "linux"):
		osName = "Linux"
	}

	browser := ""
	switch {
	case strings.Contains(l, "edg/"):
		browser = "Edge"
	case strings.Contains(l, "chrome/") || strings.Contains(l, "crios/"):
		browser = "Chrome"
	case strings.Contains(l, "firefox/"):
		browser = "Firefox"
	case strings.Contains(l, "safari/"):
		browser = "Safari"
	}
	if browser == "" {
		return osName
	}
	return osName + " " + browser
}
