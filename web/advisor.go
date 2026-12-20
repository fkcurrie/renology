package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"renology/advisor"
	"renology/models"
)

const (
	advisorInterval          = 60 * time.Minute
	advisorOvernightInterval = 4 * time.Hour
	advisorMinRunGap         = 45 * time.Second
	advisorMaxReportSize     = 64 * 1024
)

func (s *Server) registerAdvisorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/advisor", s.handleAdvisorGet)
	mux.HandleFunc("/api/advisor/run", s.handleAdvisorRun)
	mux.HandleFunc("/api/advisor/report", s.handleAdvisorReportPush)
}

func (s *Server) advisorDiskPath() string {
	dir := "./data"
	if s.config.Storage != nil && s.config.Storage.OutputDir() != "" {
		dir = s.config.Storage.OutputDir()
	}
	return filepath.Join(dir, "latest_advisor.json")
}

func (s *Server) loadCachedAdvisorFromDisk() {
	raw, err := os.ReadFile(s.advisorDiskPath())
	if err != nil || len(raw) == 0 {
		return
	}
	var rep models.EnergyAdvisorReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return
	}
	models.NormalizeAdvisorReport(&rep)
	s.mu.Lock()
	s.cachedAdvisor = &rep
	s.mu.Unlock()
}

func (s *Server) saveAdvisorToDisk(rep models.EnergyAdvisorReport) {
	path := s.advisorDiskPath()
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0755)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err == nil {
		_ = os.Rename(tmp, path)
	}
}

// startAdvisorLoop runs on edge hosts (!CloudRelay) to generate an hourly
// Gemini 4.0 energy forecast, Power Mode, BMS unlock estimate, and camera
// load-scaling policy, then syncs the report to the Cloud Relay.
func (s *Server) startAdvisorLoop(ctx context.Context) {
	if s.config.CloudRelay || s.advisorEngine == nil {
		return
	}
	// Initial delay lets BLE telemetry & local weather settle after boot.
	select {
	case <-ctx.Done():
		return
	case <-time.After(18 * time.Second):
	}
	s.runAdvisorCycle(ctx, "startup")

	ticker := time.NewTicker(advisorInterval)
	defer ticker.Stop()
	loc, locErr := time.LoadLocation("America/Toronto")
	if locErr != nil {
		loc = time.Local
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.shouldSkipOvernightAdvisorTick(loc) {
				continue
			}
			s.runAdvisorCycle(ctx, "hourly")
		}
	}
}

// shouldSkipOvernightAdvisorTick stretches overnight (21:00–06:59 local) Vertex AI
// advisor cadence to every 4 hours when battery SOC and fault code have not changed,
// cutting idle overnight token spend while still waking immediately on new faults or drops.
func (s *Server) shouldSkipOvernightAdvisorTick(loc *time.Location) bool {
	hour := time.Now().In(loc).Hour()
	if hour >= 7 && hour < 21 {
		return false
	}
	s.mu.RLock()
	lastRun := s.lastAdvisorRun
	lastFault := s.lastAdvisorFaultCode
	lastSOC := s.lastAdvisorSOC
	latest := s.cachedLatest
	s.mu.RUnlock()

	if lastRun.IsZero() || time.Since(lastRun) >= advisorOvernightInterval {
		return false
	}
	if latest != nil {
		if latest.FaultCode != 0 && latest.FaultCode != lastFault {
			return false
		}
		soc, _ := latest.EffectiveBatterySOC()
		diff := soc - lastSOC
		if diff < 0 {
			diff = -diff
		}
		if diff >= 5 {
			return false
		}
	}
	return true
}

func (s *Server) collectAdvisorInput(ctx context.Context) advisor.AdvisorInput {
	in := advisor.AdvisorInput{
		Now: time.Now().UTC(),
	}

	// 1. Live Rover telemetry
	s.mu.RLock()
	cachedTel := s.cachedLatest
	s.mu.RUnlock()
	if cachedTel != nil {
		cp := *cachedTel
		cp.PopulateLFPSOC()
		in.Telemetry = &cp
	} else if s.config.Storage != nil {
		if latest, err := s.config.Storage.GetLatest(); err == nil && latest != nil {
			latest.PopulateLFPSOC()
			in.Telemetry = latest
		}
	}

	// 2. Local Ecowitt HP3500Pro weather
	if wSnap := s.fetchLocalWeatherForAdvisor(ctx); wSnap != nil {
		in.Weather = wSnap
	}

	// 3. Latest Driveway Panel Scan
	if ps := s.loadLatestPanelScan(ctx); ps != nil {
		in.PanelScan = ps
	}

	// 4. Rolling 24h harvest & SOC extremes from SQLite history
	if s.config.Storage != nil {
		if hist, err := s.config.Storage.GetHistory(time.Now()); err == nil && hist != nil {
			if len(hist.Days7d) > 0 {
				latestDay := hist.Days7d[len(hist.Days7d)-1]
				in.Recent24hWh = float64(latestDay.EnergyWh)
			}
			if len(hist.Points24h) > 0 {
				minSOC, maxSOC := hist.Points24h[0].BatterySOC, hist.Points24h[0].BatterySOC
				for _, pt := range hist.Points24h {
					if pt.BatterySOC < minSOC {
						minSOC = pt.BatterySOC
					}
					if pt.BatterySOC > maxSOC {
						maxSOC = pt.BatterySOC
					}
				}
				in.RecentMinSOC = minSOC
				in.RecentMaxSOC = maxSOC
			}
		}
	}

	return in
}

func (s *Server) fetchLocalWeatherForAdvisor(ctx context.Context) *advisor.WeatherSnapshot {
	var raw []byte
	if !s.config.CloudRelay {
		wCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		req, err := http.NewRequestWithContext(wCtx, http.MethodGet, "http://127.0.0.1:8088/api/weather/current", nil)
		if err == nil {
			hc := &http.Client{Timeout: 3 * time.Second}
			if resp, rErr := hc.Do(req); rErr == nil {
				raw, _ = io.ReadAll(io.LimitReader(resp.Body, 64*1024))
				resp.Body.Close()
			}
		}
		cancel()
	}
	if len(raw) == 0 {
		s.mu.RLock()
		raw = append([]byte(nil), s.cachedWeather...)
		s.mu.RUnlock()
	}
	if len(raw) == 0 {
		return nil
	}
	var parsed struct {
		Status       string `json:"status"`
		Measurements struct {
			OutdoorTempC *float64 `json:"outdoor_temperature_c"`
			IndoorTempC  *float64 `json:"indoor_temperature_c"`
			OutdoorHum   *float64 `json:"outdoor_humidity_pct"`
			SolarWM2     *float64 `json:"solar_radiation_wm2"`
			RainRateMMHr *float64 `json:"rain_rate_mm_hr"`
			WindKMH      *float64 `json:"wind_speed_kmh"`
		} `json:"measurements"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	return &advisor.WeatherSnapshot{
		OutdoorTempC:    parsed.Measurements.OutdoorTempC,
		IndoorTempC:     parsed.Measurements.IndoorTempC,
		OutdoorHumidity: parsed.Measurements.OutdoorHum,
		SolarWM2:        parsed.Measurements.SolarWM2,
		RainRateMMHr:    parsed.Measurements.RainRateMMHr,
		WindKMH:         parsed.Measurements.WindKMH,
		Online:          strings.EqualFold(parsed.Status, "online"),
	}
}

func (s *Server) runAdvisorCycle(ctx context.Context, trigger string) models.EnergyAdvisorReport {
	in := s.collectAdvisorInput(ctx)
	runCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()

	rep := s.advisorEngine.Advise(runCtx, in)
	s.mu.Lock()
	cp := rep
	s.cachedAdvisor = &cp
	s.lastAdvisorRun = time.Now()
	if in.Telemetry != nil {
		s.lastAdvisorFaultCode = in.Telemetry.FaultCode
		soc, _ := in.Telemetry.EffectiveBatterySOC()
		s.lastAdvisorSOC = soc
	}
	s.mu.Unlock()

	s.saveAdvisorToDisk(rep)
	if !s.config.CloudRelay && s.config.CloudURL != "" {
		go s.forwardAdvisorToCloud(rep)
	}

	log.Printf("[Advisor] trigger=%s source=%s model=%s level=%s mode=%s runway=%.1fh harvest24h=%.0fWh anomaly=%v dur=%dms headline=%q",
		trigger, rep.Source, rep.Model, rep.ThinkingLevel, rep.PowerMode, rep.EstRunwayHours, rep.ExpectedHarvestWh, rep.AnomalyDetected, rep.DurationMs, rep.Headline)
	return rep
}

func (s *Server) handleAdvisorGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET required"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	s.mu.RLock()
	cached := s.cachedAdvisor
	s.mu.RUnlock()
	if cached != nil {
		_ = json.NewEncoder(w).Encode(cached)
		return
	}

	// Serve deterministic fallback immediately if first hourly run is still pending.
	in := s.collectAdvisorInput(r.Context())
	rep := advisor.BuildDeterministicFallbackReport(in, nil)
	_ = json.NewEncoder(w).Encode(&rep)
}

func (s *Server) handleAdvisorRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	if !s.isAllowedNotificationMutationOrigin(r) {
		writeNotificationJSON(w, http.StatusForbidden, map[string]string{"error": "unauthorized origin"})
		return
	}
	if s.config.CloudRelay || s.advisorEngine == nil {
		writeNotificationJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "manual advisor refresh runs on the cottage edge host; hourly reports sync automatically"})
		return
	}
	s.mu.RLock()
	sinceLast := time.Since(s.lastAdvisorRun)
	cached := s.cachedAdvisor
	s.mu.RUnlock()
	if sinceLast < advisorMinRunGap && cached != nil {
		writeNotificationJSON(w, http.StatusOK, cached)
		return
	}

	rep := s.runAdvisorCycle(r.Context(), "manual")
	writeNotificationJSON(w, http.StatusOK, rep)
}

func (s *Server) handleAdvisorReportPush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeNotificationJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	if !s.authorizePanelScanReport(r) {
		writeNotificationJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var rep models.EnergyAdvisorReport
	if err := json.NewDecoder(io.LimitReader(r.Body, advisorMaxReportSize)).Decode(&rep); err != nil {
		writeNotificationJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid advisor JSON"})
		return
	}
	models.NormalizeAdvisorReport(&rep)
	s.mu.Lock()
	cp := rep
	s.cachedAdvisor = &cp
	s.mu.Unlock()
	s.saveAdvisorToDisk(rep)
	writeNotificationJSON(w, http.StatusOK, map[string]string{"status": "ok", "power_mode": rep.PowerMode})
}

func (s *Server) forwardAdvisorToCloud(rep models.EnergyAdvisorReport) {
	base := strings.TrimRight(s.config.CloudURL, "/")
	if base == "" {
		return
	}
	body, err := json.Marshal(rep)
	if err != nil {
		return
	}
	client := &http.Client{
		Timeout:   15 * time.Second,
		Transport: s.config.CloudTransport,
	}
	endpoint := base + "/api/advisor/report"
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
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
			log.Printf("[Advisor] Cloud relay forward attempt %d failed: %v", attempt+1, err)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return
		}
		log.Printf("[Advisor] Cloud relay forward attempt %d returned HTTP %d", attempt+1, resp.StatusCode)
	}
}
