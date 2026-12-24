package web

import (
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"renology/advisor"
	"renology/camera"
	"renology/models"
	"renology/notifications"
	"renology/storage"
)

//go:embed static/*
var staticFiles embed.FS

// ServerConfig configures the embedded dashboard web server.
type ServerConfig struct {
	ListenAddr         string
	Storage            *storage.Storage
	Verbose            bool
	CloudRelay         bool                  // Running in cloud relay mode
	CloudURL           string                // Optional Cloud Run base URL for edge->cloud panel-scan forwarding
	CloudToken         string                // Authentication token for /api/telemetry/push and /api/panel-scan/report
	CloudTransport     http.RoundTripper     // Optional IAP-authenticated HTTP transport for edge->cloud forwarding
	FirestoreProject   string                // Optional GCP project ID for persistent Firestore notifications
	FirestoreDatabase  string                // Optional Firestore database ID (default "(default)")
	DashboardURL       string                // External base URL used in Web Push click targets
	VAPIDSubject       string                // VAPID contact URI (default mailto:frank@sfle.ca)
	NotificationEngine *notifications.Engine // Optional pre-built notification engine (useful for tests)
}

// Server serves the kiosk web UI and telemetry REST APIs.
type Server struct {
	config               ServerConfig
	httpServer           *http.Server
	mu                   sync.RWMutex
	cachedLatest         *models.Telemetry
	cachedWeather        []byte
	cachedHistory        *models.HistoryResponse
	cachedSolarWindows   *models.SolarWindowsResponse
	cachedPanelScan      *models.PanelScanReport
	cachedPanelScanImage []byte
	cachedAdvisor        *models.EnergyAdvisorReport
	lastAdvisorRun       time.Time
	lastAdvisorFaultCode uint32
	lastAdvisorSOC       int
	advisorEngine        *advisor.Engine
	cameraRelay          *camera.Relay
	eventStore           *camera.EventStore
	notifier             *notifications.Engine
	cloudLFPTracker      *models.LFPTracker
	lastTestPushAt       map[string]time.Time
	ticketSecret         []byte
}

// Notifier returns the server's notification and Web Push engine.
func (s *Server) Notifier() *notifications.Engine {
	return s.notifier
}

// CameraRelay returns the underlying camera streaming relay.
func (s *Server) CameraRelay() *camera.Relay {
	return s.cameraRelay
}

// EventStore returns the underlying camera event store.
func (s *Server) EventStore() *camera.EventStore {
	return s.eventStore
}

// NewServer creates a new kiosk dashboard web server.
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}

	secret := make([]byte, 32)
	if cfg.CloudToken != "" {
		h := sha256.Sum256([]byte("renology-ticket-salt:" + cfg.CloudToken))
		copy(secret, h[:])
	} else {
		if _, err := rand.Read(secret); err != nil {
			return nil, fmt.Errorf("failed to generate ticket secret: %w", err)
		}
	}

	baseDir := "./data"
	if cfg.Storage != nil && cfg.Storage.OutputDir() != "" {
		baseDir = cfg.Storage.OutputDir()
	}
	eventStore := camera.NewEventStore(baseDir)
	relay := camera.NewRelay()
	relay.SetEventStore(eventStore)

	notifier := cfg.NotificationEngine
	if notifier == nil {
		opts := notifications.StoreOptions{
			FirestoreProject:  cfg.FirestoreProject,
			FirestoreDatabase: cfg.FirestoreDatabase,
		}
		if cfg.Storage != nil {
			opts.SQLiteDB = cfg.Storage.DB()
		}
		nStore := notifications.OpenStore(context.Background(), opts)
		notifier = notifications.NewEngine(context.Background(), notifications.EngineConfig{
			Store:        nStore,
			DashboardURL: cfg.DashboardURL,
			VAPIDSubject: cfg.VAPIDSubject,
		})
	}

	s := &Server{
		config:          cfg,
		cameraRelay:     relay,
		eventStore:      eventStore,
		notifier:        notifier,
		cloudLFPTracker: models.NewLFPTracker(models.NominalBankWh),
		lastTestPushAt:  make(map[string]time.Time),
		ticketSecret:    secret,
	}
	if !cfg.CloudRelay {
		s.advisorEngine = advisor.NewEngine(context.Background())
		dir := "./data"
		if cfg.Storage != nil && cfg.Storage.OutputDir() != "" {
			dir = cfg.Storage.OutputDir()
		}
		s.advisorEngine.SetStatePath(filepath.Join(dir, "advisor_state.json"))
	}
	s.loadCachedAdvisorFromDisk()

	// On edge hosts (BLE poller / simulator), evaluate telemetry alerts on every local save.
	if !cfg.CloudRelay && cfg.Storage != nil && s.notifier != nil {
		cfg.Storage.SetOnSave(func(t *models.Telemetry) {
			s.notifier.EvaluateTelemetry(context.Background(), t)
		})
	}

	mux := http.NewServeMux()

	// 1. API Endpoints
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/history", s.handleHistory)
	mux.HandleFunc("/api/history/recent", s.handleRecentHistory)
	mux.HandleFunc("/api/telemetry/push", s.handlePushTelemetry)
	mux.HandleFunc("/api/weather", s.handleWeather)
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/display", s.handleDisplay)
	s.registerNotificationRoutes(mux)
	s.registerPanelScanRoutes(mux)
	s.registerAdvisorRoutes(mux)

	// Camera streaming & event endpoints
	mux.HandleFunc("/api/camera/status", s.handleCameraStatus)
	mux.HandleFunc("/api/camera/wait-request", s.handleCameraWaitRequest)
	mux.HandleFunc("/api/camera/ingress", s.handleCameraIngress)
	mux.HandleFunc("/api/camera/ticket", s.handleCameraTicket)
	mux.HandleFunc("/api/camera/stream", s.handleCameraStream)
	mux.HandleFunc("/api/camera/events", s.handleCameraEvents)
	mux.HandleFunc("/api/camera/events/", s.handleCameraEventMedia)
	mux.HandleFunc("/api/camera/events/trigger", s.handleCameraEventTrigger)

	// 2. Embedded Static Assets
	staticSubFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, fmt.Errorf("embedded static fs error: %w", err)
	}

	fileServer := http.FileServer(http.FS(staticSubFS))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Set caching and MIME headers for PWA and static assets
		switch r.URL.Path {
		case "/manifest.json":
			w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			if origin := r.Header.Get("Origin"); origin != "" {
				if u, err := url.Parse(origin); err == nil && strings.EqualFold(u.Host, r.Host) {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Access-Control-Allow-Credentials", "true")
					w.Header().Set("Vary", "Origin")
				}
			}
		case "/sw.js":
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			w.Header().Set("Service-Worker-Allowed", "/")
		case "/icon-192.png", "/icon-512.png":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "public, max-age=86400")
		default:
			if strings.HasSuffix(r.URL.Path, ".css") {
				w.Header().Set("Content-Type", "text/css; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			} else if strings.HasSuffix(r.URL.Path, ".js") {
				w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			}
		}
		fileServer.ServeHTTP(w, r)
	})

	// Security middleware wrapping all incoming HTTP requests
	secureHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' blob: data:; manifest-src 'self'; worker-src 'self'; connect-src 'self' blob: http://localhost:* http://127.0.0.1:* https://*.run.app https://solar.sfle.ca")
		mux.ServeHTTP(w, r)
	})

	h2s := &http2.Server{
		MaxConcurrentStreams: 250,
	}
	h2Handler := h2c.NewHandler(secureHandler, h2s)

	s.httpServer = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           h2Handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 * 1024,
	}

	return s, nil
}

// Start runs the HTTP server. It blocks until ctx is canceled or an error occurs.
func (s *Server) Start(ctx context.Context) error {
	errChan := make(chan error, 1)

	if s.notifier != nil {
		go s.notifier.StartWatchdog(ctx)
	}
	if !s.config.CloudRelay && s.advisorEngine != nil {
		go s.startAdvisorLoop(ctx)
	}

	go func() {
		log.Printf("[Web] Renology Kiosk Dashboard listening on http://localhost%s (and LAN %s)", s.config.ListenAddr, s.config.ListenAddr)
		if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errChan <- err
		}
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		log.Printf("[Web] Shutting down kiosk web server...")
		err := s.httpServer.Shutdown(shutdownCtx)
		if s.notifier != nil {
			_ = s.notifier.Close()
		}
		return err
	case err := <-errChan:
		if s.notifier != nil {
			_ = s.notifier.Close()
		}
		return err
	}
}

// handleStatus returns the current telemetry snapshot as JSON.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	s.mu.RLock()
	cached := s.cachedLatest
	s.mu.RUnlock()

	if cached != nil {
		cp := *cached
		if cached.ControllerProfile != nil {
			profCopy := *cached.ControllerProfile
			cp.ControllerProfile = &profCopy
		}
		cp.PopulateLFPSOC()
		_ = json.NewEncoder(w).Encode(&cp)
		return
	}

	if s.config.Storage == nil {
		http.Error(w, `{"error":"storage not initialized"}`, http.StatusInternalServerError)
		return
	}

	latest, err := s.config.Storage.GetLatest()
	if err != nil {
		// Return 503 until the first real BLE telemetry sample arrives so downstream
		// consumers (e.g. Anran) never mistake a standby 0% SOC placeholder for empty.
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "initializing",
			"device_name":     "Searching for Renogy Controller...",
			"charging_status": "Standby",
		})
		return
	}
	latest.PopulateLFPSOC()

	_ = json.NewEncoder(w).Encode(latest)
}

// handleHistory returns 24-hour and 7-day historical telemetry.
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	s.mu.RLock()
	cachedHistory := s.cachedHistory
	s.mu.RUnlock()

	if cachedHistory != nil {
		_ = json.NewEncoder(w).Encode(cachedHistory)
		return
	}

	if s.config.Storage == nil {
		http.Error(w, `{"error":"storage not initialized"}`, http.StatusInternalServerError)
		return
	}

	history, err := s.config.Storage.GetHistory(time.Now())
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"failed to generate history: %s"}`, err), http.StatusInternalServerError)
		return
	}

	_ = json.NewEncoder(w).Encode(history)
}

// handleRecentHistory returns telemetry aggregates and minute points for the last N minutes.
func (s *Server) handleRecentHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	if s.config.Storage == nil {
		http.Error(w, `{"error":"storage not initialized"}`, http.StatusInternalServerError)
		return
	}

	minutes := 60
	if mStr := r.URL.Query().Get("minutes"); mStr != "" {
		if m, err := strconv.Atoi(mStr); err == nil && m > 0 {
			if m > 1440 {
				m = 1440
			}
			minutes = m
		}
	}

	summary, _, err := s.config.Storage.GetRecentTelemetry(minutes, time.Now())
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"failed to query recent history: %s"}`, err), http.StatusInternalServerError)
		return
	}

	_ = json.NewEncoder(w).Encode(summary)
}

// handleHealth returns a basic health status check.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	resp := map[string]string{
		"status": "ok",
		"time":   time.Now().Format(time.RFC3339),
	}
	if user := extractIAPUserEmail(r); user != "" {
		resp["user"] = user
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// extractIAPUserEmail returns the authenticated user's email injected by Google
// Cloud IAP (checking X-Goog-Authenticated-User-Email first and falling back to
// the email claim inside X-Goog-IAP-JWT-Assertion for native Cloud Run --iap).
func extractIAPUserEmail(r *http.Request) string {
	if raw := strings.TrimSpace(r.Header.Get("X-Goog-Authenticated-User-Email")); raw != "" {
		if idx := strings.LastIndex(raw, ":"); idx >= 0 {
			raw = raw[idx+1:]
		}
		if strings.Contains(raw, "@") {
			return strings.TrimSpace(raw)
		}
	}
	if jwtStr := strings.TrimSpace(r.Header.Get("X-Goog-IAP-JWT-Assertion")); jwtStr != "" {
		parts := strings.Split(jwtStr, ".")
		if len(parts) >= 2 {
			if decoded, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
				var claims struct {
					Email string `json:"email"`
				}
				if json.Unmarshal(decoded, &claims) == nil && strings.Contains(claims.Email, "@") {
					return strings.TrimSpace(claims.Email)
				}
			}
		}
	}
	return ""
}

// handleWeather proxies telemetry from the local weather station HTTP server (port 8088),
// or returns cached weather data when running in cloud relay mode.

// handleDisplay returns the physical screen power status (screen asleep or awake) on the edge host.
func (s *Server) handleDisplay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	asleep := false

	// 1. Check flag file maintained by surface-motion-wake daemon
	if _, err := os.Stat("/run/user/1000/screen_asleep"); err == nil {
		asleep = true
	}

	// 2. Direct DRM DPMS query fallback
	if !asleep {
		if data, err := os.ReadFile("/sys/class/drm/card1-eDP-1/dpms"); err == nil {
			if strings.TrimSpace(strings.ToLower(string(data))) == "off" {
				asleep = true
			}
		}
	}

	// 3. Backlight brightness query fallback
	if !asleep {
		if data, err := os.ReadFile("/sys/class/backlight/intel_backlight/actual_brightness"); err == nil {
			if strings.TrimSpace(string(data)) == "0" {
				asleep = true
			}
		}
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"screen_asleep": asleep,
		"time":          time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handleWeather(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	s.mu.RLock()
	cached := s.cachedWeather
	s.mu.RUnlock()

	// If running in cloud relay mode and we have cached weather, serve it immediately
	if s.config.CloudRelay && cached != nil {
		w.WriteHeader(http.StatusOK)
		w.Write(cached)
		return
	}

	client := http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	resp, err := client.Get("http://127.0.0.1:8088/api/weather/current")
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		// If local weather service unreachable/non-200 but we have cached weather, serve cached
		if cached != nil {
			w.WriteHeader(http.StatusOK)
			w.Write(cached)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"offline","error":"weather service unreachable","measurements":{}}`))
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"error","error":"failed to read weather response","measurements":{}}`))
		return
	}

	w.WriteHeader(resp.StatusCode)
	w.Write(body)
}

// handlePushTelemetry ingests live telemetry and weather pushed from the edge Surface Go 2.
func (s *Server) handlePushTelemetry(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"POST method required"}`, http.StatusMethodNotAllowed)
		return
	}

	// Validate authorization token if configured or in CloudRelay mode
	if s.config.CloudToken != "" || s.config.CloudRelay {
		token := r.Header.Get("X-Renology-Token")
		if token == "" {
			authHeader := r.Header.Get("Authorization")
			token = strings.TrimPrefix(authHeader, "Bearer ")
		}
		if s.config.CloudToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.config.CloudToken)) != 1 {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
	}

	// Bound request body to 4MiB (accommodates 5m + 365d multi-sensor history
	// snapshots while still protecting against memory exhaustion DoS).
	const maxTelemetryPushBytes = 4 * 1024 * 1024
	r.Body = http.MaxBytesReader(w, r.Body, maxTelemetryPushBytes)

	var bodyReader io.Reader = r.Body
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"invalid gzip: %s"}`, err), http.StatusBadRequest)
			return
		}
		defer gz.Close()
		bodyReader = io.LimitReader(gz, maxTelemetryPushBytes+1)
	}

	rawBody, err := io.ReadAll(bodyReader)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, `{"error":"payload too large"}`, http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, fmt.Sprintf(`{"error":"read body failed: %s"}`, err), http.StatusBadRequest)
		return
	}
	if len(rawBody) > maxTelemetryPushBytes {
		http.Error(w, `{"error":"decoded payload too large"}`, http.StatusRequestEntityTooLarge)
		return
	}

	var payload models.CloudSyncPayload
	if err := json.Unmarshal(rawBody, &payload); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"invalid json: %s"}`, err), http.StatusBadRequest)
		return
	}

	// If an older edge client pushed raw telemetry without tracker metadata,
	// run the Cloud Run fallback tracker so the dashboard & alerts stay protected.
	if payload.Telemetry != nil && payload.Telemetry.BatterySOCSource == "" && s.cloudLFPTracker != nil {
		s.cloudLFPTracker.Observe(payload.Telemetry)
	}

	s.mu.Lock()
	if payload.Telemetry != nil {
		s.cachedLatest = payload.Telemetry
	}
	if payload.Weather != nil {
		if wBytes, err := json.Marshal(payload.Weather); err == nil {
			s.cachedWeather = wBytes
		}
	}
	if payload.History != nil {
		s.cachedHistory = payload.History
	}
	s.mu.Unlock()

	// If storage engine is active, persist the telemetry record to SQLite
	if s.config.Storage != nil && payload.Telemetry != nil {
		_ = s.config.Storage.Save(payload.Telemetry)
	}

	// Evaluate power, battery, freeze, fault, link-recovery, and solar schedule alerts
	if s.notifier != nil {
		s.notifier.RecordCameraHeartbeat(r.Context())
		s.notifier.UpdateContext(payload.Telemetry, payload.History, payload.Weather)
		if payload.Telemetry != nil {
			s.notifier.EvaluateTelemetry(r.Context(), payload.Telemetry)
		}
	}

	cameraAction := "idle"
	if s.cameraRelay != nil && s.cameraRelay.HasActiveViewers() {
		cameraAction = "start"
	}

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":        "ok",
		"received_at":   time.Now().Format(time.RFC3339),
		"camera_action": cameraAction,
	})
}

// handleCameraStatus returns the current status of the camera relay and viewer count.
func (s *Server) handleCameraStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	status := s.cameraRelay.GetStatus()
	resp := map[string]interface{}{
		"available":         status.Available,
		"active":            status.Active,
		"viewers":           status.Viewers,
		"resolution":        status.Resolution,
		"video_source":      status.VideoSource,
		"bytes_streamed":    status.BytesStreamed,
		"stream_uptime_sec": status.StreamUptime,
		"is_cloud_relay":    s.config.CloudRelay,
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// requireCloudTokenAuth validates the configured CloudToken via constant-time
// comparison. In CloudRelay mode it always fails closed if CloudToken is empty.
func (s *Server) requireCloudTokenAuth(r *http.Request) bool {
	if s.config.CloudToken == "" {
		return !s.config.CloudRelay
	}
	token := r.Header.Get("X-Renology-Token")
	if token == "" {
		authHeader := r.Header.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimPrefix(authHeader, "Bearer ")
		}
	}
	return token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.config.CloudToken)) == 1
}

// isValidDashboardOrigin verifies that a request originates from this exact
// dashboard host, solar.sfle.ca, configured DashboardURL, or local loopback
// (never a blanket *.run.app wildcard).
func (s *Server) isValidDashboardOrigin(r *http.Request, originHeader, refererHeader string) bool {
	rawURL := originHeader
	if rawURL == "" {
		rawURL = refererHeader
	}
	if rawURL == "" {
		return false
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}

	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" {
		return false
	}

	// Allow local development and Surface Go 2 kiosk loopback
	if hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1" {
		return true
	}

	// Allow custom domain
	if hostname == "solar.sfle.ca" {
		return true
	}

	// Allow exact match against the current request Host (handles the deployed
	// Cloud Run URL without trusting arbitrary third-party *.run.app origins).
	if r != nil && r.Host != "" {
		reqHost := r.Host
		if u, err := url.Parse("https://" + reqHost); err == nil && strings.EqualFold(hostname, u.Hostname()) {
			return true
		}
	}

	// Allow explicitly configured DashboardURL host.
	if s.config.DashboardURL != "" {
		if u, err := url.Parse(s.config.DashboardURL); err == nil && u.Hostname() != "" && strings.EqualFold(hostname, u.Hostname()) {
			return true
		}
	}

	return false
}

// generateCameraTicket mints an ephemeral HMAC-SHA256 signed ticket valid for 60 seconds.
func (s *Server) generateCameraTicket() (string, int64) {
	now := time.Now().Unix()
	nonceBytes := make([]byte, 16)
	_, _ = rand.Read(nonceBytes)
	nonce := hex.EncodeToString(nonceBytes)

	payload := fmt.Sprintf("%d:%s", now, nonce)
	mac := hmac.New(sha256.New, s.ticketSecret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))

	ticket := fmt.Sprintf("%d.%s.%s", now, nonce, sig)
	return ticket, 60
}

// validateCameraTicket checks that the ticket has a valid HMAC signature and has not expired.
func (s *Server) validateCameraTicket(ticket string) bool {
	parts := strings.Split(ticket, ".")
	if len(parts) != 3 {
		return false
	}

	ts, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return false
	}

	now := time.Now().Unix()
	// Ticket must be within 60 seconds old (allow up to 5s future drift)
	if now-ts > 60 || ts-now > 5 {
		return false
	}

	payload := fmt.Sprintf("%d:%s", ts, parts[1])
	mac := hmac.New(sha256.New, s.ticketSecret)
	mac.Write([]byte(payload))
	expectedSig := hex.EncodeToString(mac.Sum(nil))

	return subtle.ConstantTimeCompare([]byte(expectedSig), []byte(parts[2])) == 1
}

// handleCameraTicket mints a secure, ephemeral session ticket for the Cloud Run dashboard.
func (s *Server) handleCameraTicket(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")

	// Camera stream is restricted strictly to Cloud Run relay
	if !s.config.CloudRelay {
		http.Error(w, `{"error":"Camera stream is only accessible via the Cloud Run dashboard"}`, http.StatusForbidden)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"POST method required"}`, http.StatusMethodNotAllowed)
		return
	}

	// Validate Origin / Referer from Cloud Run dashboard
	origin := r.Header.Get("Origin")
	referer := r.Header.Get("Referer")
	if !s.isValidDashboardOrigin(r, origin, referer) {
		http.Error(w, `{"error":"Unauthorized request origin. Tickets are only issued from the Cloud Run dashboard"}`, http.StatusForbidden)
		return
	}

	// Optional Cottage Cam Key protection via RENOLOGY_CAM_KEY environment variable
	expectedCamKey := os.Getenv("RENOLOGY_CAM_KEY")
	if expectedCamKey != "" {
		var reqBody struct {
			Key string `json:"key"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&reqBody)
		if reqBody.Key == "" || subtle.ConstantTimeCompare([]byte(reqBody.Key), []byte(expectedCamKey)) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":        "Valid Cottage Cam key required",
				"key_required": true,
			})
			return
		}
	}

	ticket, expiresIn := s.generateCameraTicket()
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"ticket":     ticket,
		"expires_in": expiresIn,
	})
}

// handleCameraWaitRequest performs an immediate, non-blocking check for active
// viewers. Long-polling (25s) is permanently disabled so Cloud Run request-based
// billing is never pinned at 100% vCPU utilisation; edge workers instead wake
// via camera_action returned in POST /api/telemetry/push responses.
func (s *Server) handleCameraWaitRequest(w http.ResponseWriter, r *http.Request) {
	if !s.requireCloudTokenAuth(r) {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}

	if s.notifier != nil {
		s.notifier.RecordCameraHeartbeat(r.Context())
	}

	shouldStream := s.cameraRelay.WaitForStreamRequest(r.Context(), 0)
	if shouldStream {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"action": "start"})
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleCameraIngress receives the live fMP4 byte stream from the Edge host.
func (s *Server) handleCameraIngress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"POST method required"}`, http.StatusMethodNotAllowed)
		return
	}

	if !s.requireCloudTokenAuth(r) {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}

	if s.notifier != nil {
		s.notifier.RecordCameraHeartbeat(r.Context())
	}

	// Disable read and write deadlines for long-lived media ingestion
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	if err := s.cameraRelay.HandleIngress(r.Context(), r.Body); err != nil {
		log.Printf("[Web] Camera ingress error: %v", err)
	}

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "completed"})
}

// handleCameraStream serves the live fragmented MP4 stream to web browsers via HTTP chunked transfer.
// Strictly available ONLY via the Cloud Run dashboard with an ephemeral ticket.
func (s *Server) handleCameraStream(w http.ResponseWriter, r *http.Request) {
	// Strictly prohibit direct streaming on Edge host
	if !s.config.CloudRelay {
		http.Error(w, `{"error":"Camera stream is only accessible via the Cloud Run dashboard"}`, http.StatusForbidden)
		return
	}

	// Validate ephemeral ticket
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" || !s.validateCameraTicket(ticket) {
		http.Error(w, `{"error":"Forbidden: invalid or expired camera ticket. Access must originate from the Cloud Run dashboard"}`, http.StatusForbidden)
		return
	}

	// Validate origin or referer if provided
	origin := r.Header.Get("Origin")
	referer := r.Header.Get("Referer")
	if (origin != "" || referer != "") && !s.isValidDashboardOrigin(r, origin, referer) {
		http.Error(w, `{"error":"Forbidden: invalid dashboard origin"}`, http.StatusForbidden)
		return
	}

	// Disable write timeout for continuous streaming
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	s.cameraRelay.ServeHTTPStream(w, r)
}

// handleCameraEvents handles listing recent recorded events (GET) and uploading events from Edge (POST).
func (s *Server) handleCameraEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodGet {
		filterType := r.URL.Query().Get("type")
		events := s.eventStore.List(50, filterType)
		if events == nil {
			events = []camera.CameraEvent{}
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"events": events,
			"count":  len(events),
		})
		return
	}

	if r.Method == http.MethodPost {
		// Handle event upload from Edge host (always fail closed in CloudRelay mode)
		if !s.requireCloudTokenAuth(r) {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}

		// Bound total multipart upload to 55MB to prevent disk/memory exhaustion DoS
		r.Body = http.MaxBytesReader(w, r.Body, 55*1024*1024)
		err := r.ParseMultipartForm(16 * 1024 * 1024)
		if err != nil {
			writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to parse multipart upload"})
			return
		}

		file, _, err := r.FormFile("video")
		if err != nil {
			http.Error(w, `{"error":"missing video file"}`, http.StatusBadRequest)
			return
		}
		defer file.Close()

		videoBytes, err := io.ReadAll(io.LimitReader(file, 50*1024*1024+1))
		if err != nil {
			http.Error(w, `{"error":"failed to read video file"}`, http.StatusInternalServerError)
			return
		}
		if len(videoBytes) > 50*1024*1024 {
			http.Error(w, `{"error":"video exceeds 50MB limit"}`, http.StatusRequestEntityTooLarge)
			return
		}

		var durationSec, preRollSec float64
		_, _ = fmt.Sscanf(r.FormValue("duration_sec"), "%f", &durationSec)
		_, _ = fmt.Sscanf(r.FormValue("pre_roll_sec"), "%f", &preRollSec)

		evt := camera.CameraEvent{
			ID:          r.FormValue("id"),
			TriggerType: r.FormValue("trigger_type"),
			Title:       r.FormValue("title"),
			Summary:     r.FormValue("summary"),
			DurationSec: durationSec,
			PreRollSec:  preRollSec,
			Timestamp:   time.Now(),
		}
		if tStr := r.FormValue("timestamp"); tStr != "" {
			if parsed, err := time.Parse(time.RFC3339, tStr); err == nil {
				evt.Timestamp = parsed
			}
		}

		if err := s.eventStore.Save(evt, videoBytes); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"failed to save event: %v"}`, err), http.StatusInternalServerError)
			return
		}

		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "created",
			"id":     evt.ID,
		})
		return
	}

	http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
}

// handleCameraEventMedia serves recorded event MP4 video files with range requests.
func (s *Server) handleCameraEventMedia(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/camera/events/")
	id := strings.TrimSuffix(path, ".mp4")

	if id == "" {
		http.NotFound(w, r)
		return
	}

	_, filePath, err := s.eventStore.Get(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, filePath)
}

// handleCameraEventTrigger generates an event snippet from the live pre-roll buffer on demand.
func (s *Server) handleCameraEventTrigger(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"POST method required"}`, http.StatusMethodNotAllowed)
		return
	}
	if !s.isAllowedNotificationMutationOrigin(r) {
		writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
		return
	}

	var reqBody struct {
		Type       string  `json:"type"`
		Title      string  `json:"title"`
		Summary    string  `json:"summary"`
		PreRollSec float64 `json:"pre_roll_sec"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&reqBody)

	if reqBody.Type == "" {
		reqBody.Type = "manual"
	}
	if reqBody.Title == "" {
		if reqBody.Type == "sound" {
			reqBody.Title = "Sound Spike Detected"
		} else if reqBody.Type == "motion" {
			reqBody.Title = "Approach Motion Detected"
		} else {
			reqBody.Title = "Manual On-Demand Capture"
		}
	}
	if reqBody.PreRollSec <= 0 {
		reqBody.PreRollSec = 30
	}

	evt, err := s.cameraRelay.TriggerEvent(reqBody.Type, reqBody.Title, reqBody.Summary, time.Duration(reqBody.PreRollSec)*time.Second)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": err.Error(),
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(evt)
}
