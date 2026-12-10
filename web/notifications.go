package web

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"renology/notifications"
)

func (s *Server) registerNotificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/notifications", s.handleNotificationsList)
	mux.HandleFunc("/api/notifications/ack", s.handleNotificationsAck)
	mux.HandleFunc("/api/notifications/config", s.handleNotificationsConfig)
	mux.HandleFunc("/api/notifications/daily-summary", s.handleDailySummaryNow)
	mux.HandleFunc("/api/notifications/push/vapid-public-key", s.handlePushVAPIDKey)
	mux.HandleFunc("/api/notifications/push/subscribe", s.handlePushSubscribe)
	mux.HandleFunc("/api/notifications/push/unsubscribe", s.handlePushUnsubscribe)
	mux.HandleFunc("/api/notifications/push/test", s.handlePushTest)
}

func writeNotificationJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// isAllowedNotificationMutationOrigin prevents cross-site POSTs while allowing
// direct loopback, solar.sfle.ca, *.run.app, and token-authenticated automation.
func (s *Server) isAllowedNotificationMutationOrigin(r *http.Request) bool {
	if s.config.CloudToken != "" {
		token := r.Header.Get("X-Renology-Token")
		if token == "" {
			token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.config.CloudToken)) == 1 {
			return true
		}
	}
	origin := r.Header.Get("Origin")
	referer := r.Header.Get("Referer")
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	if origin == "" && referer == "" {
		// Same-origin non-browser or unit test requests omit Origin/Referer.
		return true
	}
	return s.isValidDashboardOrigin(r, origin, referer)
}

func (s *Server) handleNotificationsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET method required"})
		return
	}
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	limit := notifications.MaxStoredAlerts
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			if n > notifications.MaxStoredAlerts {
				n = notifications.MaxStoredAlerts
			}
			limit = n
		}
	}

	items, err := s.notifier.ListRecentNotifications(r.Context(), limit)
	if err != nil {
		writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if items == nil {
		items = []notifications.Notification{}
	}

	unread := 0
	for _, n := range items {
		if !n.Acknowledged {
			unread++
		}
	}
	subs, _ := s.notifier.Store().ListSubscriptions(r.Context())

	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"notifications":    items,
		"unread_count":     unread,
		"config":           s.notifier.GetConfig(),
		"solar_schedule":   s.notifier.GetSolarScheduleInfo(),
		"storage_backend":  s.notifier.Store().BackendName(),
		"subscriber_count": len(subs),
	})
}

func (s *Server) handleNotificationsAck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST method required"})
		return
	}
	if !s.isAllowedNotificationMutationOrigin(r) {
		writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
		return
	}
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	var req struct {
		ID  string `json:"id"`
		All bool   `json:"all"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req); err != nil {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}

	if req.All {
		if err := s.notifier.Store().AcknowledgeAll(r.Context()); err != nil {
			writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	} else if strings.TrimSpace(req.ID) != "" {
		if err := s.notifier.Store().AcknowledgeNotification(r.Context(), strings.TrimSpace(req.ID)); err != nil {
			writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	} else {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "provide id or all=true"})
		return
	}

	items, _ := s.notifier.ListRecentNotifications(r.Context(), notifications.MaxStoredAlerts)
	unread := 0
	for _, n := range items {
		if !n.Acknowledged {
			unread++
		}
	}
	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"status":       "ok",
		"unread_count": unread,
	})
}

func (s *Server) handleNotificationsConfig(w http.ResponseWriter, r *http.Request) {
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeNotificationJSON(w, http.StatusOK, s.notifier.GetConfig())
		return
	case http.MethodPost:
		if !s.isAllowedNotificationMutationOrigin(r) {
			writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
			return
		}
		cur := s.notifier.GetConfig()
		var req struct {
			Enabled              *bool `json:"enabled"`
			LowBatteryWarnPct    *int  `json:"low_battery_warn_pct"`
			LowBatteryCritPct    *int  `json:"low_battery_crit_pct"`
			FreezeWarnTempC      *int  `json:"freeze_warn_temp_c"`
			FreezeCritTempC      *int  `json:"freeze_crit_temp_c"`
			LinkStaleSeconds     *int  `json:"link_stale_seconds"`
			CameraOfflineSeconds *int  `json:"camera_offline_seconds"`
			NotifyRecovery       *bool `json:"notify_recovery"`
			SunupEnabled         *bool `json:"sunup_enabled"`
			SundownEnabled       *bool `json:"sundown_enabled"`
			DailySummaryEnabled  *bool `json:"daily_summary_enabled"`
			DailySummaryHour     *int  `json:"daily_summary_hour"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req); err != nil {
			writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
			return
		}
		if req.Enabled != nil {
			cur.Enabled = *req.Enabled
		}
		if req.LowBatteryWarnPct != nil {
			cur.LowBatteryWarnPct = *req.LowBatteryWarnPct
		}
		if req.LowBatteryCritPct != nil {
			cur.LowBatteryCritPct = *req.LowBatteryCritPct
		}
		if req.FreezeWarnTempC != nil {
			cur.FreezeWarnTempC = *req.FreezeWarnTempC
		}
		if req.FreezeCritTempC != nil {
			cur.FreezeCritTempC = *req.FreezeCritTempC
		}
		if req.LinkStaleSeconds != nil {
			cur.LinkStaleSeconds = *req.LinkStaleSeconds
		}
		if req.CameraOfflineSeconds != nil {
			cur.CameraOfflineSeconds = *req.CameraOfflineSeconds
		}
		if req.NotifyRecovery != nil {
			cur.NotifyRecovery = *req.NotifyRecovery
		}
		if req.SunupEnabled != nil {
			cur.SunupEnabled = *req.SunupEnabled
		}
		if req.SundownEnabled != nil {
			cur.SundownEnabled = *req.SundownEnabled
		}
		if req.DailySummaryEnabled != nil {
			cur.DailySummaryEnabled = *req.DailySummaryEnabled
		}
		if req.DailySummaryHour != nil {
			cur.DailySummaryHour = *req.DailySummaryHour
		}
		cur.SolarScheduleConfigured = true
		updated, err := s.notifier.UpdateConfig(r.Context(), cur)
		if err != nil {
			writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeNotificationJSON(w, http.StatusOK, updated)
		return
	default:
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or POST required"})
	}
}

func (s *Server) handlePushVAPIDKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET method required"})
		return
	}
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	pubKey, err := s.notifier.EnsureVAPIDPublicKey(r.Context())
	if err != nil {
		writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	subs, _ := s.notifier.Store().ListSubscriptions(r.Context())
	type deviceInfo struct {
		ID          string    `json:"id"`
		DeviceLabel string    `json:"device_label"`
		UpdatedAt   time.Time `json:"updated_at"`
	}
	devices := make([]deviceInfo, 0, len(subs))
	for _, sub := range subs {
		devices = append(devices, deviceInfo{
			ID:          sub.ID,
			DeviceLabel: sub.DeviceLabel,
			UpdatedAt:   sub.UpdatedAt,
		})
	}
	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"public_key":       pubKey,
		"subscriber_count": len(subs),
		"devices":          devices,
		"storage_backend":  s.notifier.Store().BackendName(),
	})
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST method required"})
		return
	}
	if !s.isAllowedNotificationMutationOrigin(r) {
		writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
		return
	}
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	var req struct {
		Endpoint    string `json:"endpoint"`
		DeviceLabel string `json:"device_label"`
		Keys        struct {
			P256DH string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON subscription"})
		return
	}

	req.Endpoint = strings.TrimSpace(req.Endpoint)
	if !isValidPushEndpoint(req.Endpoint) || strings.TrimSpace(req.Keys.P256DH) == "" || strings.TrimSpace(req.Keys.Auth) == "" {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "valid HTTPS push endpoint and encryption keys are required"})
		return
	}

	if _, err := s.notifier.EnsureVAPIDPublicKey(r.Context()); err != nil {
		writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	label := strings.TrimSpace(req.DeviceLabel)
	if label == "" {
		label = notifications.ParseDeviceLabel(r.UserAgent())
	}
	if len(label) > 64 {
		label = label[:64]
	}

	sub := notifications.PushSubscription{
		ID:          notifications.SubscriptionID(req.Endpoint),
		Endpoint:    req.Endpoint,
		P256DH:      strings.TrimSpace(req.Keys.P256DH),
		Auth:        strings.TrimSpace(req.Keys.Auth),
		DeviceLabel: label,
	}
	if err := s.notifier.Store().SaveSubscription(r.Context(), sub); err != nil {
		writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	subs, _ := s.notifier.Store().ListSubscriptions(r.Context())
	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"subscribed":       true,
		"id":               sub.ID,
		"device_label":     sub.DeviceLabel,
		"subscriber_count": len(subs),
	})
}

func (s *Server) handlePushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST method required"})
		return
	}
	if !s.isAllowedNotificationMutationOrigin(r) {
		writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
		return
	}
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	var req struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	if ep := strings.TrimSpace(req.Endpoint); ep != "" {
		if err := s.notifier.Store().DeleteSubscription(r.Context(), notifications.SubscriptionID(ep)); err != nil {
			writeNotificationJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	subs, _ := s.notifier.Store().ListSubscriptions(r.Context())
	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"subscribed":       false,
		"subscriber_count": len(subs),
	})
}

func (s *Server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST method required"})
		return
	}
	if !s.isAllowedNotificationMutationOrigin(r) {
		writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
		return
	}
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	var req struct {
		Endpoint  string `json:"endpoint"`
		Broadcast bool   `json:"broadcast"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req)
	ep := strings.TrimSpace(req.Endpoint)

	// Per-target 3-second cooldown guards against accidental double-clicks or spam.
	rateKey := ep
	if req.Broadcast {
		rateKey = "broadcast-test"
	} else if rateKey == "" {
		rateKey = "web-only"
	}
	now := time.Now()
	s.mu.Lock()
	if s.lastTestPushAt == nil {
		s.lastTestPushAt = make(map[string]time.Time)
	}
	if prev, ok := s.lastTestPushAt[rateKey]; ok && now.Sub(prev) < 3*time.Second {
		s.mu.Unlock()
		writeNotificationJSON(w, http.StatusTooManyRequests, map[string]string{"error": "please wait a few seconds before sending another test alert"})
		return
	}
	s.lastTestPushAt[rateKey] = now
	s.mu.Unlock()

	notif, res, err := s.notifier.SendTestNotification(r.Context(), ep, req.Broadcast)
	if err != nil {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"status":       "ok",
		"notification": notif,
		"push":         res,
	})
}

func (s *Server) handleDailySummaryNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST method required"})
		return
	}
	if !s.isAllowedNotificationMutationOrigin(r) {
		writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
		return
	}
	if s.notifier == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications not initialized"})
		return
	}

	var req struct {
		Endpoint  string `json:"endpoint"`
		Broadcast bool   `json:"broadcast"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&req)
	ep := strings.TrimSpace(req.Endpoint)

	rateKey := "daily-summary:" + ep
	if req.Broadcast {
		rateKey = "daily-summary:broadcast"
	}
	now := time.Now()
	s.mu.Lock()
	if s.lastTestPushAt == nil {
		s.lastTestPushAt = make(map[string]time.Time)
	}
	if prev, ok := s.lastTestPushAt[rateKey]; ok && now.Sub(prev) < 5*time.Second {
		s.mu.Unlock()
		writeNotificationJSON(w, http.StatusTooManyRequests, map[string]string{"error": "please wait a few seconds before sending another daily summary"})
		return
	}
	s.lastTestPushAt[rateKey] = now
	s.mu.Unlock()

	notif, res, err := s.notifier.SendDailySummaryNow(r.Context(), ep, req.Broadcast)
	if err != nil {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"status":       "ok",
		"notification": notif,
		"push":         res,
	})
}

var allowedRenologyPushHosts = []string{
	"fcm.googleapis.com",
	"android.googleapis.com",
	"jmt17.google.com",
	".push.services.mozilla.com",
	".push.apple.com",
	".notify.windows.com",
	".webpush.opera.com",
}

func isValidPushEndpoint(raw string) bool {
	if raw == "" || len(raw) > 2048 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	for _, suf := range allowedRenologyPushHosts {
		if strings.HasPrefix(suf, ".") {
			if strings.HasSuffix(host, suf) && len(host) > len(suf) {
				return true
			}
		} else if host == suf {
			return true
		}
	}
	return false
}
