package advisor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"renology/models"
)

func TestFetchOpenMeteoForecast(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"hourly": {
				"time": ["2026-12-07T09:00","2026-12-07T10:00","2026-12-07T11:00","2026-12-07T12:00","2026-12-07T13:00","2026-12-07T14:00"],
				"temperature_2m": [-1.0, 0.5, 2.0, 3.0, 2.5, 1.0],
				"cloud_cover": [80, 60, 30, 20, 40, 70],
				"shortwave_radiation": [80, 180, 320, 360, 240, 110],
				"snowfall": [0.2, 0, 0, 0, 0, 0],
				"precipitation_probability": [40, 20, 10, 10, 15, 30]
			}
		}`))
	}))
	defer srv.Close()

	fc, err := FetchOpenMeteoForecast(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("FetchOpenMeteoForecast: %v", err)
	}
	if fc.Next24hMinTempC != -1.0 || fc.Next24hMaxTempC != 3.0 {
		t.Fatalf("unexpected temp range: min=%.1f max=%.1f", fc.Next24hMinTempC, fc.Next24hMaxTempC)
	}
	if fc.Next24hExpectedWh <= 0 || len(fc.Blocks) != 2 {
		t.Fatalf("unexpected harvest/blocks: wh=%.1f blocks=%d", fc.Next24hExpectedWh, len(fc.Blocks))
	}
	if !strings.Contains(fc.NextSunnyWindow, "10:00") {
		t.Fatalf("expected sunny window starting 10:00, got %q", fc.NextSunnyWindow)
	}
}

func TestEngineAdviseGeminiAndSafetyFloor(t *testing.T) {
	var seenModel, seenLevel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenModel = r.URL.Path
		var body struct {
			GenerationConfig struct {
				ThinkingConfig struct {
					ThinkingLevel string `json:"thinkingLevel"`
				} `json:"thinkingConfig"`
			} `json:"generationConfig"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenLevel = body.GenerationConfig.ThinkingConfig.ThinkingLevel

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{"content": {"parts": [{"text": "{\"power_mode\":\"SURPLUS\",\"confidence\":\"high\",\"est_runway_hours\":18.5,\"bms_unlock_estimate\":\"Likely ~14:00 ET\",\"expected_harvest_24h_wh\":90,\"headline\":\"BMS cold-locked at 20% LFP\",\"diagnosis\":\"Open-circuit 14.3V indicates BMS low-temp cutoff.\",\"anomaly_detected\":false,\"recommendations\":[\"Keep cameras in low-power cadence.\"],\"camera_policy\":{\"snapshot_interval_min\":10,\"allow_panorama\":true,\"allow_inspection\":true,\"allow_night_watch\":true,\"allow_bee_monitor\":true}}"}]}}],
			"usageMetadata": {"promptTokenCount": 900, "candidatesTokenCount": 110, "thoughtsTokenCount": 40}
		}`))
	}))
	defer srv.Close()

	loc, _ := time.LoadLocation("America/Toronto")
	eng := &Engine{
		projectID:  "gca-gke-2025",
		argonModel: DefaultArgonModel,
		neonModel:  DefaultNeonModel,
		baseURL:    srv.URL,
		client:     srv.Client(),
		loc:        loc,
	}

	soc20 := 20
	// 11:00 local -> routine hourly run -> gemini-4-argon LOW, AND SOC=20% safety floor must clamp SURPLUS -> CONSERVE!
	in := AdvisorInput{
		Now: time.Date(2026, 12, 7, 11, 0, 0, 0, loc),
		Telemetry: &models.Telemetry{
			BatteryLFPSOC:   &soc20,
			BMSChargeCutoff: true,
			BatteryVoltage:  14.3,
			PVVoltage:       41.3,
		},
		Forecast: &models.SolarForecastSummary{Next24hExpectedWh: 90},
	}

	rep := eng.Advise(context.Background(), in)
	if rep.Source != "gemini" || !strings.Contains(seenModel, "gemini-4-argon") || seenLevel != "LOW" {
		t.Fatalf("unexpected gemini route: source=%s model=%s level=%s", rep.Source, seenModel, seenLevel)
	}
	if rep.PowerMode != "CONSERVE" {
		t.Fatalf("hard safety floor failed to clamp SURPLUS at 20%% SOC: got %s", rep.PowerMode)
	}
	if rep.CameraPolicy.SnapshotIntervalMin != 30 || rep.CameraPolicy.AllowPanorama {
		t.Fatalf("expected CONSERVE camera policy, got %+v", rep.CameraPolicy)
	}
	if rep.PromptTokens != 900 || rep.OutputTokens != 110 || rep.ThoughtsTokens != 40 {
		t.Fatalf("unexpected token counts: %+v", rep)
	}

	// 07:05 local -> daily morning strategic briefing -> gemini-4-neon HIGH (once per day)!
	in.Now = time.Date(2026, 12, 7, 7, 5, 0, 0, loc)
	_ = eng.Advise(context.Background(), in)
	if !strings.Contains(seenModel, "gemini-4-neon") || seenLevel != "HIGH" {
		t.Fatalf("expected 07:00 briefing to use gemini-4-neon HIGH, got model=%s level=%s", seenModel, seenLevel)
	}
	// Second run in the same 07:xx hour must not re-invoke Neon HIGH.
	in.Now = time.Date(2026, 12, 7, 7, 45, 0, 0, loc)
	_ = eng.Advise(context.Background(), in)
	if !strings.Contains(seenModel, "gemini-4-argon") || seenLevel != "LOW" {
		t.Fatalf("expected duplicate 07:xx run to stay on gemini-4-argon LOW, got model=%s level=%s", seenModel, seenLevel)
	}

	// Persistent non-zero fault code must escalate to Neon HIGH only once per 24h, not hourly.
	in.Now = time.Date(2026, 12, 7, 13, 0, 0, 0, loc)
	in.Telemetry.FaultCode = 4
	_ = eng.Advise(context.Background(), in)
	if !strings.Contains(seenModel, "gemini-4-neon") || seenLevel != "HIGH" {
		t.Fatalf("expected first occurrence of FaultCode=4 to use gemini-4-neon HIGH, got model=%s level=%s", seenModel, seenLevel)
	}
	in.Now = time.Date(2026, 12, 7, 14, 0, 0, 0, loc)
	_ = eng.Advise(context.Background(), in)
	if !strings.Contains(seenModel, "gemini-4-argon") || seenLevel != "LOW" {
		t.Fatalf("expected persistent FaultCode=4 on next hour to use gemini-4-argon LOW, got model=%s level=%s", seenModel, seenLevel)
	}
}

func TestEngineNeonRolling24hCapPersistsAcrossRestarts(t *testing.T) {
	var seenModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenModel = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{"content": {"parts": [{"text": "{\"power_mode\":\"SURVIVAL\",\"confidence\":\"high\",\"est_runway_hours\":1.0,\"bms_unlock_estimate\":\"Locked\",\"expected_harvest_24h_wh\":0,\"headline\":\"Test\",\"diagnosis\":\"Test\",\"anomaly_detected\":true,\"recommendations\":[],\"camera_policy\":{\"snapshot_interval_min\":60,\"allow_panorama\":false,\"allow_inspection\":false,\"allow_night_watch\":false,\"allow_bee_monitor\":false}}"}]}}],
			"usageMetadata": {"promptTokenCount": 100, "candidatesTokenCount": 50, "thoughtsTokenCount": 10}
		}`))
	}))
	defer srv.Close()

	loc, _ := time.LoadLocation("America/Toronto")
	stateFile := filepath.Join(t.TempDir(), "advisor_state.json")
	newTestEngine := func() *Engine {
		e := &Engine{
			projectID:     "gca-gke-2025",
			argonModel:    DefaultArgonModel,
			neonModel:     DefaultNeonModel,
			baseURL:       srv.URL,
			client:        srv.Client(),
			loc:           loc,
			maxNeonPerDay: DefaultMaxNeonPerDay,
		}
		e.SetStatePath(stateFile)
		return e
	}

	soc5 := 5
	baseTime := time.Date(2026, 12, 20, 7, 10, 0, 0, loc)
	makeInput := func(ts time.Time, fault uint32) AdvisorInput {
		return AdvisorInput{
			Now: ts,
			Telemetry: &models.Telemetry{
				BatteryLFPSOC: &soc5,
				FaultCode:     fault,
			},
			Forecast: &models.SolarForecastSummary{},
		}
	}

	// 1st Neon call: 07:10 briefing.
	e1 := newTestEngine()
	_ = e1.Advise(context.Background(), makeInput(baseTime, 4))
	if !strings.Contains(seenModel, "gemini-4-neon") {
		t.Fatalf("expected 1st call (07:10 briefing) to use neon, got %s", seenModel)
	}

	// Simulate restart with same persistent FaultCode=4 -> must NOT re-fire Neon!
	e2 := newTestEngine()
	_ = e2.Advise(context.Background(), makeInput(baseTime.Add(30*time.Minute), 4))
	if !strings.Contains(seenModel, "gemini-4-argon") {
		t.Fatalf("expected restart with same fault to stay on argon, got %s", seenModel)
	}

	// 2nd and 3rd Neon calls on genuinely new fault codes.
	_ = e2.Advise(context.Background(), makeInput(baseTime.Add(time.Hour), 5))
	if !strings.Contains(seenModel, "gemini-4-neon") {
		t.Fatalf("expected 2nd call (new FaultCode=5) to use neon, got %s", seenModel)
	}
	_ = e2.Advise(context.Background(), makeInput(baseTime.Add(2*time.Hour), 6))
	if !strings.Contains(seenModel, "gemini-4-neon") {
		t.Fatalf("expected 3rd call (new FaultCode=6) to use neon, got %s", seenModel)
	}

	// 4th escalation across another restart within 24h -> hard cap must clamp to argon!
	e3 := newTestEngine()
	_ = e3.Advise(context.Background(), makeInput(baseTime.Add(3*time.Hour), 7))
	if !strings.Contains(seenModel, "gemini-4-argon") {
		t.Fatalf("expected 4th escalation within 24h to be capped to argon, got %s", seenModel)
	}

	// Once 24h has elapsed since the oldest call, Neon should be allowed again.
	_ = e3.Advise(context.Background(), makeInput(baseTime.Add(24*time.Hour+time.Minute), 7))
	if !strings.Contains(seenModel, "gemini-4-neon") {
		t.Fatalf("expected call after 24h window roll-off to allow neon, got %s", seenModel)
	}
}
