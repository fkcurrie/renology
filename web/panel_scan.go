package web

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"renology/models"
	"renology/storage"
)

const (
	maxPanelScanBodyBytes  = 900 * 1024
	maxPanelScanImageBytes = 600 * 1024
)

func (s *Server) registerPanelScanRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/solar/windows", s.handleSolarWindows)
	mux.HandleFunc("/api/panel-scan", s.handlePanelScanStatus)
	mux.HandleFunc("/api/panel-scan/image.jpg", s.handlePanelScanImage)
	mux.HandleFunc("/api/panel-scan/report", s.handlePanelScanReport)
}

func (s *Server) computeOrLoadSolarWindows(ctx context.Context, lookbackDays int) *models.SolarWindowsResponse {
	now := time.Now()

	// On edge hosts with local SQLite telemetry, compute directly from rolling history.
	if !s.config.CloudRelay && s.config.Storage != nil && s.config.Storage.DB() != nil {
		w := storage.ComputeSolarWindows(s.config.Storage.DB(), now, lookbackDays)
		s.mu.Lock()
		s.cachedSolarWindows = w
		s.mu.Unlock()
		return w
	}

	// On Cloud Relay, prefer cached/persisted edge-computed windows when fresh.
	s.mu.RLock()
	cached := s.cachedSolarWindows
	s.mu.RUnlock()
	if cached != nil && time.Since(cached.ComputedAt) < 12*time.Hour {
		return cached
	}
	if s.notifier != nil {
		if saved, err := s.notifier.GetSolarWindows(ctx); err == nil && saved != nil {
			s.mu.Lock()
			s.cachedSolarWindows = saved
			s.mu.Unlock()
			return saved
		}
	}

	// Safe NOAA Dorset fallback when no edge history has synced yet.
	return storage.ComputeSolarWindows(nil, now, lookbackDays)
}

func (s *Server) loadLatestPanelScan(ctx context.Context) *models.PanelScanReport {
	s.mu.RLock()
	cached := s.cachedPanelScan
	s.mu.RUnlock()
	if cached != nil {
		cp := *cached
		return &cp
	}
	if s.notifier != nil {
		if saved, err := s.notifier.GetPanelScan(ctx); err == nil && saved != nil {
			s.mu.Lock()
			s.cachedPanelScan = saved
			s.mu.Unlock()
			cp := *saved
			return &cp
		}
	}
	return nil
}

func (s *Server) handleSolarWindows(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	days := 30
	if raw := r.URL.Query().Get("days"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 3 && n <= 180 {
			days = n
		}
	}
	win := s.computeOrLoadSolarWindows(r.Context(), days)
	writeNotificationJSON(w, http.StatusOK, win)
}

func (s *Server) handlePanelScanStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	win := s.computeOrLoadSolarWindows(r.Context(), 30)
	latest := s.loadLatestPanelScan(r.Context())
	if latest != nil {
		// Automatically expire stale "scanning" state if the lease window elapsed.
		if latest.State == "scanning" && latest.LeaseExpiresAt != nil && time.Now().After(*latest.LeaseExpiresAt) {
			latest.State = "idle"
			latest.LeaseHolder = ""
		}
		if latest.HasImage {
			ts := latest.ScannedAt.Unix()
			if ts <= 0 {
				ts = latest.UpdatedAt.Unix()
			}
			latest.ImageURL = fmt.Sprintf("/api/panel-scan/image.jpg?t=%d", ts)
		}
	}
	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"latest":  latest,
		"windows": win,
	})
}

func (s *Server) handlePanelScanImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	s.mu.RLock()
	img := s.cachedPanelScanImage
	s.mu.RUnlock()
	if len(img) == 0 && s.notifier != nil {
		if loaded, err := s.notifier.GetPanelScanImage(r.Context()); err == nil && len(loaded) > 0 {
			img = loaded
			s.mu.Lock()
			s.cachedPanelScanImage = loaded
			s.mu.Unlock()
		}
	}
	if len(img) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(img)
}

func (s *Server) authorizePanelScanReport(r *http.Request) bool {
	if s.config.CloudToken != "" {
		token := r.Header.Get("X-Renology-Token")
		if token == "" {
			token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.config.CloudToken)) == 1 {
			return true
		}
		// On Cloud Relay, always require valid CloudToken.
		if s.config.CloudRelay {
			return false
		}
	}
	// On local edge Surface Go 2, allow direct loopback callers (anran-beemonitor).
	remote := r.RemoteAddr
	return strings.HasPrefix(remote, "127.0.0.1:") ||
		strings.HasPrefix(remote, "[::1]:") ||
		remote == "127.0.0.1" ||
		remote == "::1" ||
		s.config.CloudToken == ""
}

func (s *Server) handlePanelScanReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	if !s.authorizePanelScanReport(r) {
		writeNotificationJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	var payload models.PanelScanUploadPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, maxPanelScanBodyBytes)).Decode(&payload); err != nil {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}

	rep := payload.Report
	if rep.State == "" {
		rep.State = "completed"
	}
	rep.UpdatedAt = time.Now().UTC()

	var imgBytes []byte
	if strings.TrimSpace(payload.ImageBase64) != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.ImageBase64))
		if err != nil {
			writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid image_base64"})
			return
		}
		if len(decoded) > maxPanelScanImageBytes {
			writeNotificationJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "image exceeds 600KB limit"})
			return
		}
		imgBytes = decoded
		rep.HasImage = true
	}

	prev := s.loadLatestPanelScan(r.Context())
	// When starting a new scan ("scanning"), preserve the previous completed
	// inspection fields so the dashboard keeps showing the last photo/verdict
	// alongside the active camera-lease banner until the new photo lands.
	if rep.State == "scanning" && prev != nil && prev.State == "completed" {
		merged := *prev
		merged.State = "scanning"
		merged.CameraID = rep.CameraID
		merged.CameraName = rep.CameraName
		merged.LeaseHolder = rep.LeaseHolder
		merged.LeaseExpiresAt = rep.LeaseExpiresAt
		if rep.WindowType != "" {
			merged.WindowType = rep.WindowType
		}
		merged.UpdatedAt = rep.UpdatedAt
		rep = merged
	} else if !rep.HasImage && prev != nil && prev.HasImage && rep.State == "error" {
		rep.HasImage = true
	}

	// Attach freshly computed edge solar windows when running on edge so Cloud Run stays in sync.
	if payload.Windows == nil && !s.config.CloudRelay && s.config.Storage != nil && s.config.Storage.DB() != nil {
		payload.Windows = storage.ComputeSolarWindows(s.config.Storage.DB(), time.Now(), 30)
	}

	if s.notifier != nil {
		if err := s.notifier.SavePanelScan(r.Context(), rep, imgBytes); err != nil {
			log.Printf("[PanelScan] Save warning: %v", err)
		}
		if payload.Windows != nil {
			_ = s.notifier.SaveSolarWindows(r.Context(), *payload.Windows)
		}
	}

	s.mu.Lock()
	repCopy := rep
	s.cachedPanelScan = &repCopy
	if len(imgBytes) > 0 {
		s.cachedPanelScanImage = imgBytes
	}
	if payload.Windows != nil {
		wCopy := *payload.Windows
		s.cachedSolarWindows = &wCopy
	}
	s.mu.Unlock()

	// Evaluate obstruction / recovery notification & Chrome Web Push on Cloud Relay
	// (or on standalone edge when no CloudURL relay is configured to avoid duplicate pushes).
	var alerted bool
	if s.notifier != nil && rep.State == "completed" && (s.config.CloudRelay || s.config.CloudURL == "") {
		if n := s.notifier.EvaluatePanelScan(r.Context(), prev, rep); n != nil {
			alerted = true
		}
	}

	// On edge host, forward panel scan report + zoomed photo + windows to Cloud Run.
	if !s.config.CloudRelay && s.config.CloudURL != "" {
		fwdPayload := payload
		fwdPayload.Report = rep
		go s.forwardPanelScanToCloud(fwdPayload)
	}

	log.Printf("[PanelScan] Updated state=%s window=%s condition=%s obstructed=%v coverage=%d%% alerted=%v",
		rep.State, rep.WindowType, rep.Condition, rep.Obstructed, rep.CoveragePct, alerted)

	writeNotificationJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "ok",
		"state":   rep.State,
		"alerted": alerted,
	})
}

func (s *Server) forwardPanelScanToCloud(payload models.PanelScanUploadPayload) {
	base := strings.TrimRight(s.config.CloudURL, "/")
	if base == "" {
		return
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: s.config.CloudTransport,
	}
	url := base + "/api/panel-scan/report"
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			cancel()
			return
		}
		req.Header.Set("Content-Type", "application/json")
		if s.config.CloudToken != "" {
			req.Header.Set("X-Renology-Token", s.config.CloudToken)
		}
		resp, err := client.Do(req)
		cancel()
		if err != nil {
			log.Printf("[PanelScan] Cloud relay forward attempt %d failed: %v", attempt+1, err)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return
		}
		log.Printf("[PanelScan] Cloud relay forward attempt %d returned HTTP %d", attempt+1, resp.StatusCode)
	}
}
