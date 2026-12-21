package advisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"renology/models"
)

const (
	// DefaultArgonModel is the fast, low-cost Gemini 4.0 Vertex AI model used
	// for routine hourly cottage energy advising.
	DefaultArgonModel = "gemini-4-argon"
	// DefaultNeonModel is the frontier Gemini 4.0 reasoning model used for the
	// daily morning strategic briefing and anomaly deep-dives.
	DefaultNeonModel = "gemini-4-neon"
	// DefaultVertexProject is the shared GCP Vertex AI billing project.
	DefaultVertexProject = "gca-gke-2025"
	// DefaultMaxNeonPerDay caps frontier gemini-4-neon calls in any rolling
	// 24-hour window (including across service restarts).
	DefaultMaxNeonPerDay = 3
	neonWindowDuration   = 24 * time.Hour

	// Baseline continuous draw estimate on the 12V cottage bank (Surface Go 2 +
	// Starlink/router/inverter idle draw) used for runway estimates when no
	// direct Rover load-port current is flowing.
	defaultBaselineDrawW = 14.0
)

// WeatherSnapshot holds the relevant Ecowitt HP3500Pro fields for advising.
type WeatherSnapshot struct {
	OutdoorTempC    *float64 `json:"outdoor_temp_c,omitempty"`
	IndoorTempC     *float64 `json:"indoor_temp_c,omitempty"`
	OutdoorHumidity *float64 `json:"outdoor_humidity_pct,omitempty"`
	SolarWM2        *float64 `json:"solar_wm2,omitempty"`
	RainRateMMHr    *float64 `json:"rain_rate_mm_hr,omitempty"`
	WindKMH         *float64 `json:"wind_kmh,omitempty"`
	Online          bool     `json:"online"`
}

// AdvisorInput bundles all live cottage sensor, forecast, and panel-scan state
// fed into the hourly Gemini 4.0 Energy Advisor.
type AdvisorInput struct {
	Now          time.Time                    `json:"now"`
	Telemetry    *models.Telemetry            `json:"telemetry,omitempty"`
	Weather      *WeatherSnapshot             `json:"weather,omitempty"`
	PanelScan    *models.PanelScanReport      `json:"panel_scan,omitempty"`
	Forecast     *models.SolarForecastSummary `json:"forecast,omitempty"`
	Recent24hWh  float64                      `json:"recent_24h_wh,omitempty"`
	RecentMinSOC int                          `json:"recent_min_soc,omitempty"`
	RecentMaxSOC int                          `json:"recent_max_soc,omitempty"`
}

// Engine invokes Vertex AI Gemini 4.0 (or deterministic offline fallback) to
// produce EnergyAdvisorReports with cost-aware model selection.
type Engine struct {
	projectID   string
	argonModel  string
	neonModel   string
	baseURL     string
	client      *http.Client
	forecastURL string
	loc         *time.Location

	mu                sync.Mutex
	statePath         string
	maxNeonPerDay     int
	lastBriefingDate  string
	lastNeonFaultCode uint32
	lastNeonFaultAt   time.Time
	lastNeonDayAnomAt time.Time
	neonCallTimes     []time.Time
}

type persistedAdvisorState struct {
	LastBriefingDate  string      `json:"last_briefing_date,omitempty"`
	LastNeonFaultCode uint32      `json:"last_neon_fault_code,omitempty"`
	LastNeonFaultAt   time.Time   `json:"last_neon_fault_at,omitempty"`
	LastNeonDayAnomAt time.Time   `json:"last_neon_day_anom_at,omitempty"`
	NeonCallTimes     []time.Time `json:"neon_call_times,omitempty"`
}

// SetStatePath configures a JSON file used to persist Neon dedup and rolling
// 24-hour rate-limit state across service restarts.
func (e *Engine) SetStatePath(path string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.statePath = strings.TrimSpace(path)
	e.loadStateLocked()
}

func (e *Engine) loadStateLocked() {
	if e.statePath == "" {
		return
	}
	raw, err := os.ReadFile(e.statePath)
	if err != nil || len(raw) == 0 {
		return
	}
	var st persistedAdvisorState
	if err := json.Unmarshal(raw, &st); err != nil {
		return
	}
	e.lastBriefingDate = st.LastBriefingDate
	e.lastNeonFaultCode = st.LastNeonFaultCode
	e.lastNeonFaultAt = st.LastNeonFaultAt
	e.lastNeonDayAnomAt = st.LastNeonDayAnomAt
	e.neonCallTimes = st.NeonCallTimes
}

func (e *Engine) saveStateLocked() {
	if e.statePath == "" {
		return
	}
	st := persistedAdvisorState{
		LastBriefingDate:  e.lastBriefingDate,
		LastNeonFaultCode: e.lastNeonFaultCode,
		LastNeonFaultAt:   e.lastNeonFaultAt,
		LastNeonDayAnomAt: e.lastNeonDayAnomAt,
		NeonCallTimes:     e.neonCallTimes,
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.statePath), 0755)
	tmp := e.statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err == nil {
		_ = os.Rename(tmp, e.statePath)
	}
}

type quotaProjectTransport struct {
	base      http.RoundTripper
	projectID string
}

func (t *quotaProjectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if t.projectID != "" && clone.Header.Get("X-Goog-User-Project") == "" {
		clone.Header.Set("X-Goog-User-Project", t.projectID)
	}
	return t.base.RoundTrip(clone)
}

// NewEngine creates a Gemini 4.0 Energy Advisor engine. When Vertex AI
// credentials are unavailable, the engine still works via deterministic
// fallback rather than failing startup.
func NewEngine(ctx context.Context) *Engine {
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		loc = time.UTC
	}
	projectID := strings.TrimSpace(os.Getenv("RENOLOGY_VERTEX_PROJECT"))
	if projectID == "" {
		projectID = DefaultVertexProject
	}
	argonModel := strings.TrimSpace(os.Getenv("RENOLOGY_VISION_MODEL"))
	if argonModel == "" {
		argonModel = DefaultArgonModel
	}
	neonModel := strings.TrimSpace(os.Getenv("RENOLOGY_NEON_MODEL"))
	if neonModel == "" {
		neonModel = DefaultNeonModel
	}

	credsFile := strings.TrimSpace(os.Getenv("RENOLOGY_VERTEX_CREDENTIALS_FILE"))
	if credsFile == "" {
		if home, hErr := os.UserHomeDir(); hErr == nil {
			cand := filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
			if _, statErr := os.Stat(cand); statErr == nil {
				credsFile = cand
			}
		}
	}

	var hc *http.Client
	if credsFile != "" {
		if raw, rErr := os.ReadFile(credsFile); rErr == nil {
			if creds, cErr := google.CredentialsFromJSON(ctx, raw, "https://www.googleapis.com/auth/cloud-platform"); cErr == nil {
				hc = oauth2.NewClient(ctx, creds.TokenSource)
				base := hc.Transport
				if base == nil {
					base = http.DefaultTransport
				}
				hc.Transport = &quotaProjectTransport{base: base, projectID: projectID}
				hc.Timeout = 60 * time.Second
			}
		}
	}
	if hc == nil {
		if defHC, err := google.DefaultClient(ctx, "https://www.googleapis.com/auth/cloud-platform"); err == nil {
			defHC.Timeout = 60 * time.Second
			hc = defHC
		}
	}

	return &Engine{
		projectID:     projectID,
		argonModel:    argonModel,
		neonModel:     neonModel,
		client:        hc,
		loc:           loc,
		maxNeonPerDay: DefaultMaxNeonPerDay,
	}
}

// Enabled reports whether a Vertex AI HTTP client is configured.
func (e *Engine) Enabled() bool {
	return e != nil && e.client != nil && e.projectID != ""
}

// Advise runs one strategic energy assessment using Gemini 4.0 (selecting
// gemini-4-neon HIGH for morning strategic briefings or detected anomalies,
// and gemini-4-argon MEDIUM for routine hourly runs), falling back gracefully
// to a deterministic assessment if Vertex AI is unreachable.
func (e *Engine) Advise(ctx context.Context, in AdvisorInput) models.EnergyAdvisorReport {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
		in.Now = now
	}
	if in.Forecast == nil {
		fCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		fc, err := FetchOpenMeteoForecast(fCtx, nil, e.forecastURL)
		cancel()
		if err == nil {
			in.Forecast = fc
		}
	}

	fallback := BuildDeterministicFallbackReport(in, e.loc)
	if !e.Enabled() {
		return fallback
	}

	useNeon := e.shouldUseNeon(in)
	model := e.argonModel
	thinkingLevel := "LOW"
	maxOut := 1024
	if useNeon {
		model = e.neonModel
		thinkingLevel = "HIGH"
		maxOut = 3072
	}

	prompt := buildAdvisorPrompt(in, e.loc)
	rep, err := e.callGemini(ctx, model, thinkingLevel, maxOut, prompt)
	if err != nil && useNeon && ctx.Err() == nil {
		// Graceful fallback from Neon HIGH -> Argon HIGH if Neon has a transient hiccup.
		rep, err = e.callGemini(ctx, e.argonModel, "HIGH", 2048, prompt)
	}
	if err != nil {
		return fallback
	}

	rep.GeneratedAt = now
	rep.NextRunAt = now.Add(time.Hour)
	rep.ForecastSummary = in.Forecast
	rep.Source = "gemini"
	models.NormalizeAdvisorReport(&rep)
	// Enforce deterministic safety guardrails so an LLM can never recommend
	// SURPLUS or NORMAL when LFP SOC is critically low.
	enforceHardSafetyFloors(&rep, in)
	return rep
}

func effectiveSOC(t *models.Telemetry) int {
	if t == nil {
		return 50
	}
	if t.BatteryLFPSOC != nil {
		return *t.BatteryLFPSOC
	}
	soc, _ := t.EffectiveBatterySOC()
	return soc
}

func (e *Engine) shouldUseNeon(in AdvisorInput) bool {
	loc := e.loc
	if loc == nil {
		loc = time.UTC
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	local := now.In(loc)
	todayKey := local.Format("2006-01-02")

	e.mu.Lock()
	defer e.mu.Unlock()

	maxNeon := e.maxNeonPerDay
	if maxNeon <= 0 {
		maxNeon = DefaultMaxNeonPerDay
	}
	cutoff := now.Add(-neonWindowDuration)
	kept := e.neonCallTimes[:0]
	for _, ts := range e.neonCallTimes {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	e.neonCallTimes = kept
	if len(e.neonCallTimes) >= maxNeon {
		return false
	}

	grant := func() bool {
		e.neonCallTimes = append(e.neonCallTimes, now)
		e.saveStateLocked()
		return true
	}

	// 1. Once-daily morning strategic briefing at 07:00–07:59 local time.
	if local.Hour() == 7 && e.lastBriefingDate != todayKey {
		e.lastBriefingDate = todayKey
		if in.Telemetry != nil && in.Telemetry.FaultCode != 0 {
			e.lastNeonFaultCode = in.Telemetry.FaultCode
			e.lastNeonFaultAt = now
		}
		return grant()
	}
	if in.Telemetry != nil {
		// 2. Escalate to Neon HIGH only on a newly appearing fault code (or once per 24h
		//    while the same fault persists) to avoid hourly Neon loops during winter cutoffs.
		if in.Telemetry.FaultCode != 0 {
			if in.Telemetry.FaultCode != e.lastNeonFaultCode || now.Sub(e.lastNeonFaultAt) >= 24*time.Hour {
				e.lastNeonFaultCode = in.Telemetry.FaultCode
				e.lastNeonFaultAt = now
				return grant()
			}
		} else if e.lastNeonFaultCode != 0 {
			e.lastNeonFaultCode = 0
			e.saveStateLocked()
		}
		// 3. High daylight irradiance (>= 200 W/m2) with near-zero PV and no cold BMS cutoff -> suspect snow/fault
		//    (rate-limited to at most once every 6 hours).
		if in.Weather != nil && in.Weather.SolarWM2 != nil && *in.Weather.SolarWM2 >= 200 &&
			in.Telemetry.PVPower < 10 && !in.Telemetry.BMSChargeCutoff &&
			effectiveSOC(in.Telemetry) < 92 && now.Sub(e.lastNeonDayAnomAt) >= 6*time.Hour {
			e.lastNeonDayAnomAt = now
			return grant()
		}
	}
	return false
}

func enforceHardSafetyFloors(rep *models.EnergyAdvisorReport, in AdvisorInput) {
	if in.Telemetry == nil {
		return
	}
	soc := effectiveSOC(in.Telemetry)
	if soc <= 15 {
		rep.PowerMode = "SURVIVAL"
		rep.CameraPolicy = models.DefaultCameraPolicyForMode("SURVIVAL")
	} else if soc <= 25 && (rep.PowerMode == "SURPLUS" || rep.PowerMode == "NORMAL") {
		rep.PowerMode = "CONSERVE"
		rep.CameraPolicy = models.DefaultCameraPolicyForMode("CONSERVE")
	}
}

func buildAdvisorPrompt(in AdvisorInput, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	compact, _ := json.Marshal(in)
	return fmt.Sprintf(`You are the hourly off-grid solar energy strategist for an Ontario cottage in Dorset, ON (current local time: %s).

Hardware profile:
- Battery: 170Ah 12V LiFePO4 (Renogy RNG-BATT-LFP-12-170, ~2,176 Wh usable, 15%% hard reserve floor = ~326 Wh reserved). LFP cells MUST NOT charge below 0°C; when BMS charge cutoff trips at <=0°C, Rover terminal voltage floats to ~14.2-14.4V Boost (or 13.4V USER Float) at 0W (open circuit) while PV panels float at ~40-46V open-circuit (Voc) until the 21 kg internal cell stack warms back above BMS release hysteresis (~+5°C to +10°C).
- Solar array: 4x100W monocrystalline in 2S2P (400W nominal, clipped to ~260W max output by the Renogy Rover 20A MPPT controller RNG-CTRL-RVR20).
- Continuous cottage draw: ~12-18W baseline (Surface Go 2 + Starlink/router/inverter idle) plus optional ANRAN solar/Wi-Fi camera workloads.
- Controllable software workloads (via camera_policy): ANRAN snapshot cadence (10-60 min), daily panoramas, daily cottage inspection, overnight night watch, continuous bee monitoring. Hard electrical limits are enforced locally; your job is strategic forecasting, anomaly diagnosis, and load scaling.

Live telemetry, weather, panel scan, and 48-hour Dorset forecast JSON:
%s

Respond with strict JSON only (British English in all prose fields):
{
  "power_mode": "SURPLUS|NORMAL|CONSERVE|SURVIVAL",
  "confidence": "high|medium|low",
  "est_runway_hours": 0.0,
  "bms_unlock_estimate": "Concise estimate of when BMS cold cutoff will clear, or 'Unlocked — charging normal'",
  "expected_harvest_24h_wh": 0,
  "headline": "One crisp headline (<85 chars) summarising mode and key driver",
  "diagnosis": "1-2 concise sentences correlating PV voltage/power, LFP SOC, BMS cutoff, indoor/outdoor temperature, panel scan snow, and upcoming 48h forecast.",
  "anomaly_detected": false,
  "anomaly_summary": "",
  "recommendations": ["2 to 3 short, specific operational actions"],
  "camera_policy": {
    "snapshot_interval_min": 15,
    "allow_panorama": true,
    "allow_inspection": true,
    "allow_night_watch": true,
    "allow_bee_monitor": true
  }
}

Rules:
- Power mode guidelines:
  * SURPLUS: LFP >= 75%% and good solar harvest expected (>= 200 Wh next 24h) without BMS cutoff.
  * NORMAL: LFP >= 40%% and stable charging/forecast.
  * CONSERVE: LFP 16-39%%, OR BMS charge cutoff active with limited sun, OR < 100 Wh expected over next 24h with LFP < 60%%.
  * SURVIVAL: LFP <= 15%%, OR LFP <= 25%% with prolonged overcast/sub-zero forecast (>36h without meaningful charge).
- Set anomaly_detected=true ONLY for genuine abnormalities (e.g. bright sun >=200 W/m2 + warm battery >6°C + SOC <90%% yet 0W PV -> likely snow cover or wiring issue, or Rover fault_code != 0). Do NOT flag normal night-time 0W, heavy overcast, or normal sub-zero BMS cold-temp protection as a fault anomaly.`,
		in.Now.In(loc).Format("Mon 2006-01-02 15:04 MST"),
		string(compact),
	)
}

func (e *Engine) callGemini(ctx context.Context, model, thinkingLevel string, maxOut int, prompt string) (models.EnergyAdvisorReport, error) {
	start := time.Now()
	genCfg := map[string]any{
		"responseMimeType": "application/json",
		"maxOutputTokens":  maxOut,
		"temperature":      0.1,
	}
	if thinkingLevel == "LOW" || thinkingLevel == "MEDIUM" || thinkingLevel == "HIGH" {
		genCfg["thinkingConfig"] = map[string]any{"thinkingLevel": thinkingLevel}
	}
	reqBody := map[string]any{
		"contents": []map[string]any{{
			"role":  "user",
			"parts": []map[string]any{{"text": prompt}},
		}},
		"generationConfig": genCfg,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return models.EnergyAdvisorReport{}, err
	}

	baseURL := e.baseURL
	if baseURL == "" {
		baseURL = "https://aiplatform.googleapis.com"
	}
	endpoint := fmt.Sprintf("%s/v1/projects/%s/locations/global/publishers/google/models/%s:generateContent",
		strings.TrimRight(baseURL, "/"), e.projectID, model)

	attemptTimeout := 28 * time.Second
	if thinkingLevel == "HIGH" || strings.Contains(strings.ToLower(model), "neon") {
		attemptTimeout = 45 * time.Second
	}

	var (
		statusCode int
		body       []byte
	)
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return models.EnergyAdvisorReport{}, ctx.Err()
			case <-time.After(1500 * time.Millisecond):
			}
		}
		attCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		req, reqErr := http.NewRequestWithContext(attCtx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if reqErr != nil {
			cancel()
			return models.EnergyAdvisorReport{}, reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := e.client.Do(req)
		if doErr != nil {
			cancel()
			if attempt == 0 && ctx.Err() == nil {
				continue
			}
			return models.EnergyAdvisorReport{}, doErr
		}
		statusCode = resp.StatusCode
		body, err = io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		resp.Body.Close()
		cancel()
		if err != nil {
			if attempt == 0 && ctx.Err() == nil {
				continue
			}
			return models.EnergyAdvisorReport{}, err
		}
		if (statusCode == http.StatusTooManyRequests || statusCode == http.StatusServiceUnavailable) && attempt == 0 && ctx.Err() == nil {
			continue
		}
		break
	}
	if statusCode < 200 || statusCode >= 300 {
		return models.EnergyAdvisorReport{}, fmt.Errorf("Vertex AI HTTP %d: %s", statusCode, strings.TrimSpace(string(body)))
	}

	var apiResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		UsageMetadata struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
			ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return models.EnergyAdvisorReport{}, err
	}
	if len(apiResp.Candidates) == 0 || len(apiResp.Candidates[0].Content.Parts) == 0 {
		return models.EnergyAdvisorReport{}, errors.New("Vertex AI returned empty candidates")
	}
	txt := strings.TrimSpace(apiResp.Candidates[0].Content.Parts[0].Text)
	txt = strings.TrimPrefix(txt, "```json")
	txt = strings.TrimPrefix(txt, "```")
	txt = strings.TrimSuffix(txt, "```")
	txt = strings.TrimSpace(txt)

	var out models.EnergyAdvisorReport
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		return models.EnergyAdvisorReport{}, fmt.Errorf("parse advisor JSON: %w (%s)", err, txt)
	}
	out.Model = model
	out.ThinkingLevel = thinkingLevel
	out.PromptTokens = apiResp.UsageMetadata.PromptTokenCount
	out.OutputTokens = apiResp.UsageMetadata.CandidatesTokenCount
	out.ThoughtsTokens = apiResp.UsageMetadata.ThoughtsTokenCount
	out.DurationMs = time.Since(start).Milliseconds()
	return out, nil
}

// BuildDeterministicFallbackReport produces a reliable local energy assessment
// whenever Vertex AI or internet access is unavailable.
func BuildDeterministicFallbackReport(in AdvisorInput, loc *time.Location) models.EnergyAdvisorReport {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	soc := 50
	bmsCutoff := false
	pvW := 0
	if in.Telemetry != nil {
		soc = effectiveSOC(in.Telemetry)
		bmsCutoff = in.Telemetry.BMSChargeCutoff
		pvW = in.Telemetry.PVPower
	}
	exp24Wh := 0.0
	if in.Forecast != nil {
		exp24Wh = in.Forecast.Next24hExpectedWh
	}

	mode := "NORMAL"
	if soc <= 15 || (soc <= 22 && exp24Wh < 80) {
		mode = "SURVIVAL"
	} else if soc < 40 || bmsCutoff || (soc < 60 && exp24Wh < 120) {
		mode = "CONSERVE"
	} else if soc >= 75 && exp24Wh >= 200 && !bmsCutoff {
		mode = "SURPLUS"
	}

	usableWh := math.Max(0, float64(soc-15)/100.0*models.NominalBankWh)
	runwayH := usableWh / defaultBaselineDrawW

	bmsMsg := "Unlocked — charging normal"
	if bmsCutoff {
		bmsMsg = "BMS cold-temp charge cutoff active; awaiting internal cell warmth (~3–5°C)"
	}

	headline := fmt.Sprintf("%s · LFP %d%% · PV %d W", mode, soc, pvW)
	if bmsCutoff {
		headline = fmt.Sprintf("%s · BMS cold-locked at %d%% LFP", mode, soc)
	}
	diag := fmt.Sprintf("Deterministic offline assessment: LFP bank at %d%% (~%.0f Wh above 15%% reserve), PV %d W, forecasted 24h harvest ~%.0f Wh.",
		soc, usableWh, pvW, exp24Wh)

	recs := []string{
		fmt.Sprintf("Camera cadence set to %s policy (snapshots every %d min).", mode, models.DefaultCameraPolicyForMode(mode).SnapshotIntervalMin),
	}
	if bmsCutoff {
		recs = append(recs, "Charge gate is safely held open by the LFP BMS until cells warm above freezing; no hardware fault indicated.")
	}

	rep := models.EnergyAdvisorReport{
		GeneratedAt:       now,
		NextRunAt:         now.Add(time.Hour),
		PowerMode:         mode,
		Confidence:        "medium",
		Model:             "deterministic-fallback",
		EstRunwayHours:    runwayH,
		BMSUnlockEstimate: bmsMsg,
		ExpectedHarvestWh: exp24Wh,
		Headline:          headline,
		Diagnosis:         diag,
		Recommendations:   recs,
		CameraPolicy:      models.DefaultCameraPolicyForMode(mode),
		ForecastSummary:   in.Forecast,
		Source:            "fallback",
	}
	models.NormalizeAdvisorReport(&rep)
	return rep
}
