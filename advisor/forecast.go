package advisor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"renology/models"
)

const (
	// Cottage coordinates: Dorset, Ontario (Muskoka / Haliburton Highlands).
	defaultLatitude  = 45.2414
	defaultLongitude = -78.8944

	// Nominal cottage PV array rating (4x100W 2S2P = 400W rated, ~0.65 real
	// winter derating factor for angle, wiring, MPPT efficiency, and tree shade,
	// capped at Rover 20A's ~260W max 12V MPPT output).
	nominalArrayWatts = 400.0
	maxMPPTOutputW    = 260.0
	effectiveYieldFac = 0.65
)

// FetchOpenMeteoForecast fetches a 48-hour hourly solar irradiance, cloud
// cover, temperature, and snowfall forecast for Dorset, Ontario.
func FetchOpenMeteoForecast(ctx context.Context, client *http.Client, baseURL string) (*models.SolarForecastSummary, error) {
	if client == nil {
		client = &http.Client{Timeout: 12 * time.Second}
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = fmt.Sprintf(
			"https://api.open-meteo.com/v1/forecast?latitude=%.4f&longitude=%.4f&hourly=temperature_2m,cloud_cover,shortwave_radiation,snowfall,precipitation_probability&forecast_hours=48&timezone=America%%2FToronto",
			defaultLatitude, defaultLongitude,
		)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("open-meteo HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload struct {
		Hourly struct {
			Time          []string  `json:"time"`
			Temperature2m []float64 `json:"temperature_2m"`
			CloudCover    []float64 `json:"cloud_cover"`
			ShortwaveRad  []float64 `json:"shortwave_radiation"`
			Snowfall      []float64 `json:"snowfall"`
			PrecipProb    []float64 `json:"precipitation_probability"`
		} `json:"hourly"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode open-meteo forecast: %w", err)
	}

	n := len(payload.Hourly.Time)
	if n == 0 {
		return nil, fmt.Errorf("open-meteo returned empty hourly series")
	}

	getAt := func(s []float64, idx int) float64 {
		if idx >= 0 && idx < len(s) {
			return s[idx]
		}
		return 0
	}

	summary := &models.SolarForecastSummary{
		FetchedAt:       time.Now().UTC(),
		Source:          "open-meteo",
		Location:        "Dorset, ON",
		Next24hMinTempC: math.MaxFloat64,
		Next24hMaxTempC: -math.MaxFloat64,
	}

	limit24 := 24
	if n < limit24 {
		limit24 = n
	}
	limit48 := 48
	if n < limit48 {
		limit48 = n
	}

	var cloudSum24 float64
	sunnyStart := ""
	sunnyEnd := ""

	for i := 0; i < limit48; i++ {
		temp := getAt(payload.Hourly.Temperature2m, i)
		cloud := getAt(payload.Hourly.CloudCover, i)
		sw := getAt(payload.Hourly.ShortwaveRad, i)
		snow := getAt(payload.Hourly.Snowfall, i)

		// Hourly expected array harvest in Wh (shortwave W/m2 / 1000 STC * 400W * 0.65, capped at 260W Rover 20A limit).
		wh := (sw / 1000.0) * nominalArrayWatts * effectiveYieldFac
		if wh > maxMPPTOutputW {
			wh = maxMPPTOutputW
		}
		if wh < 0 {
			wh = 0
		}
		summary.Next48hExpectedWh += wh

		if i < limit24 {
			if temp < summary.Next24hMinTempC {
				summary.Next24hMinTempC = temp
			}
			if temp > summary.Next24hMaxTempC {
				summary.Next24hMaxTempC = temp
			}
			cloudSum24 += cloud
			if sw > summary.Next24hPeakWM2 {
				summary.Next24hPeakWM2 = sw
			}
			summary.Next24hSnowCM += snow
			summary.Next24hExpectedWh += wh
		}

		// Identify the first useful solar charging window (>= 150 W/m2).
		if sw >= 150 {
			if sunnyStart == "" {
				sunnyStart = payload.Hourly.Time[i]
				sunnyEnd = payload.Hourly.Time[i]
			} else if sunnyEnd != "" {
				sunnyEnd = payload.Hourly.Time[i]
			}
		} else if sunnyStart != "" && summary.NextSunnyWindow == "" {
			summary.NextSunnyWindow = formatSunnyWindow(sunnyStart, sunnyEnd)
		}
	}
	if sunnyStart != "" && summary.NextSunnyWindow == "" {
		summary.NextSunnyWindow = formatSunnyWindow(sunnyStart, sunnyEnd)
	}
	if summary.NextSunnyWindow == "" {
		summary.NextSunnyWindow = "None >= 150 W/m² in next 48h"
	}

	if limit24 > 0 {
		summary.Next24hAvgCloud = math.Round(cloudSum24 / float64(limit24))
	} else {
		summary.Next24hMinTempC = 0
		summary.Next24hMaxTempC = 0
	}
	summary.Next24hMinTempC = math.Round(summary.Next24hMinTempC*10) / 10
	summary.Next24hMaxTempC = math.Round(summary.Next24hMaxTempC*10) / 10
	summary.Next24hPeakWM2 = math.Round(summary.Next24hPeakWM2)
	summary.Next24hSnowCM = math.Round(summary.Next24hSnowCM*10) / 10
	summary.Next24hExpectedWh = math.Round(summary.Next24hExpectedWh)
	summary.Next48hExpectedWh = math.Round(summary.Next48hExpectedWh)

	// Compress into 3-hour blocks (up to 16 blocks = 48h) so prompts stay tiny.
	for i := 0; i < limit48; i += 3 {
		end := i + 3
		if end > limit48 {
			end = limit48
		}
		cnt := float64(end - i)
		var sumT, sumC, sumSW, sumSnow, sumPP float64
		for j := i; j < end; j++ {
			sumT += getAt(payload.Hourly.Temperature2m, j)
			sumC += getAt(payload.Hourly.CloudCover, j)
			sumSW += getAt(payload.Hourly.ShortwaveRad, j)
			sumSnow += getAt(payload.Hourly.Snowfall, j)
			sumPP += getAt(payload.Hourly.PrecipProb, j)
		}
		avgSW := sumSW / cnt
		summary.Blocks = append(summary.Blocks, models.ForecastBlock{
			StartLocal:       payload.Hourly.Time[i],
			TempC:            math.Round((sumT/cnt)*10) / 10,
			CloudCoverPct:    math.Round(sumC / cnt),
			ShortwaveWM2:     math.Round(avgSW),
			SnowfallCM:       math.Round(sumSnow*10) / 10,
			PrecipProbPct:    math.Round(sumPP / cnt),
			ExpectedHarvestW: math.Round((avgSW / 1000.0) * nominalArrayWatts * effectiveYieldFac),
		})
	}
	return summary, nil
}

func formatSunnyWindow(startISO, endISO string) string {
	// Open-Meteo local timestamps look like "2026-12-08T10:00".
	parse := func(s string) (time.Time, bool) {
		t, err := time.Parse("2006-01-02T15:04", s)
		return t, err == nil
	}
	st, ok1 := parse(startISO)
	en, ok2 := parse(endISO)
	if !ok1 || !ok2 {
		return startISO
	}
	en = en.Add(time.Hour)
	return fmt.Sprintf("%s %s–%s", st.Format("Mon"), st.Format("15:04"), en.Format("15:04"))
}
