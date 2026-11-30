package notifications

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"renology/models"
	"renology/storage"
)

const solarEventWindow = 90 * time.Minute

// dailyRollup accumulates live telemetry and weather extremes for the current
// America/Toronto calendar day to complement pushed HistoryResponse stats.
type dailyRollup struct {
	date            string
	hasTelemetry    bool
	minSOC          int
	maxSOC          int
	minBattV        float64
	maxBattV        float64
	maxPVPowerW     int
	maxPVVoltage    float64
	maxEnergyWh     int
	maxChargeAh     int
	maxConsumeWh    int
	maxDischargeAh  int
	maxCtrlTempC    int
	minBattTempC    int
	maxBattTempC    int
	hasTemps        bool
	peakSolarRadWM2 float64
}

// ParseWeatherContext extracts key weather station measurements from the raw
// map pushed by the edge host or returned by /api/weather.
func ParseWeatherContext(raw map[string]interface{}) *WeatherContext {
	if len(raw) == 0 {
		return nil
	}
	wc := &WeatherContext{}
	if status, ok := raw["status"].(string); ok {
		wc.Online = strings.EqualFold(strings.TrimSpace(status), "online")
	}

	m, _ := raw["measurements"].(map[string]interface{})
	if m == nil {
		m = raw
	}

	wc.OutdoorTempC = readFloatPtr(m, "outdoor_temperature_c", "outdoor_temp_c")
	wc.OutdoorHumidity = readFloatPtr(m, "outdoor_humidity_pct")
	wc.IndoorTempC = readFloatPtr(m, "indoor_temperature_c", "cabin_temp_c")
	wc.IndoorHumidity = readFloatPtr(m, "indoor_humidity_pct")
	wc.SolarRadWM2 = readFloatPtr(m, "solar_radiation_wm2", "solar_wm2")
	wc.DailyRainMM = readFloatPtr(m, "daily_rain_mm", "rain_today_mm")

	if wc.OutdoorTempC != nil || wc.IndoorTempC != nil || wc.SolarRadWM2 != nil {
		if _, hasStatus := raw["status"]; !hasStatus {
			wc.Online = true
		}
	}
	return wc
}

func readFloatPtr(m map[string]interface{}, keys ...string) *float64 {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch val := v.(type) {
		case float64:
			cp := val
			return &cp
		case int:
			cp := float64(val)
			return &cp
		case int64:
			cp := float64(val)
			return &cp
		case string:
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil {
				return &parsed
			}
		}
	}
	return nil
}

// UpdateContext feeds the latest telemetry, history, and weather snapshots into
// the notification engine so sunup, sundown, and end-of-day reports include
// complete daily solar and environmental statistics.
func (e *Engine) UpdateContext(t *models.Telemetry, hist *models.HistoryResponse, weather map[string]interface{}) {
	now := e.nowFunc().UTC()
	today := now.In(e.loc).Format("2006-01-02")

	e.mu.Lock()
	defer e.mu.Unlock()

	e.ensureRollupDateLocked(today)

	if t != nil && t.BatteryVoltage > 0.1 {
		cp := *t
		e.latestTelemetry = &cp
		e.updateRollupTelemetryLocked(t)
	}
	if hist != nil {
		e.latestHistory = hist
	}
	if wc := ParseWeatherContext(weather); wc != nil {
		e.latestWeather = wc
		if wc.SolarRadWM2 != nil && *wc.SolarRadWM2 > e.daily.peakSolarRadWM2 {
			e.daily.peakSolarRadWM2 = *wc.SolarRadWM2
		}
	}
}

func (e *Engine) ensureRollupDateLocked(today string) {
	if e.daily.date != today {
		e.daily = dailyRollup{date: today}
	}
}

func (e *Engine) updateRollupTelemetryLocked(t *models.Telemetry) {
	if t == nil || t.BatteryVoltage <= 0.1 {
		return
	}
	d := &e.daily
	if !d.hasTelemetry {
		d.hasTelemetry = true
		d.minSOC = t.BatterySOC
		d.maxSOC = t.BatterySOC
		d.minBattV = t.BatteryVoltage
		d.maxBattV = t.BatteryVoltage
	} else {
		if t.BatterySOC < d.minSOC {
			d.minSOC = t.BatterySOC
		}
		if t.BatterySOC > d.maxSOC {
			d.maxSOC = t.BatterySOC
		}
		if t.BatteryVoltage < d.minBattV {
			d.minBattV = t.BatteryVoltage
		}
		if t.BatteryVoltage > d.maxBattV {
			d.maxBattV = t.BatteryVoltage
		}
	}

	if t.PVPower > d.maxPVPowerW {
		d.maxPVPowerW = t.PVPower
	}
	if t.MaxChargingPowerToday > d.maxPVPowerW {
		d.maxPVPowerW = t.MaxChargingPowerToday
	}
	if t.PVVoltage > d.maxPVVoltage {
		d.maxPVVoltage = t.PVVoltage
	}
	if t.PowerGenerationTodayWh > d.maxEnergyWh {
		d.maxEnergyWh = t.PowerGenerationTodayWh
	}
	if t.ChargingAmpHoursToday > d.maxChargeAh {
		d.maxChargeAh = t.ChargingAmpHoursToday
	}
	if t.PowerConsumptionTodayWh > d.maxConsumeWh {
		d.maxConsumeWh = t.PowerConsumptionTodayWh
	}
	if t.DischargingAmpHoursToday > d.maxDischargeAh {
		d.maxDischargeAh = t.DischargingAmpHoursToday
	}

	hasTemp := t.BatteryTemperatureC != 0 || t.ControllerTemperatureC != 0 || t.MACAddress != ""
	if hasTemp {
		if !d.hasTemps {
			d.hasTemps = true
			d.maxCtrlTempC = t.ControllerTemperatureC
			d.minBattTempC = t.BatteryTemperatureC
			d.maxBattTempC = t.BatteryTemperatureC
		} else {
			if t.ControllerTemperatureC > d.maxCtrlTempC {
				d.maxCtrlTempC = t.ControllerTemperatureC
			}
			if t.BatteryTemperatureC < d.minBattTempC {
				d.minBattTempC = t.BatteryTemperatureC
			}
			if t.BatteryTemperatureC > d.maxBattTempC {
				d.maxBattTempC = t.BatteryTemperatureC
			}
		}
	}
}

// GetSolarScheduleInfo returns today's Dorset sunrise/sunset/end-of-day schedule
// and whether each daily alert has already been sent today.
func (e *Engine) GetSolarScheduleInfo() SolarScheduleInfo {
	now := e.nowFunc().UTC()
	nowLoc := now.In(e.loc)
	today := nowLoc.Format("2006-01-02")
	sun := storage.GetDorsetSunTimes(nowLoc)

	e.mu.Lock()
	cfg := e.cfg
	sunupSent := e.sunupSentDate == today
	sundownSent := e.sundownSentDate == today
	summarySent := e.dailySummarySentDate == today
	e.mu.Unlock()

	summaryAt := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), cfg.DailySummaryHour, 0, 0, 0, e.loc)
	return SolarScheduleInfo{
		Location:         sun.Location,
		Date:             today,
		SunriseTime:      sun.Sunrise.In(e.loc).Format("3:04 PM"),
		SunsetTime:       sun.Sunset.In(e.loc).Format("3:04 PM"),
		DayLength:        sun.DayLength,
		SummaryTime:      summaryAt.Format("3:04 PM"),
		SunupSentToday:   sunupSent,
		SundownSentToday: sundownSent,
		SummarySentToday: summarySent,
	}
}

// CheckSolarSchedule evaluates whether Dorset sunup, sundown, or the end-of-day
// daily stats notification is due now and dispatches each at most once per day.
func (e *Engine) CheckSolarSchedule(ctx context.Context) []Notification {
	now := e.nowFunc().UTC()
	nowLoc := now.In(e.loc)
	today := nowLoc.Format("2006-01-02")
	sun := storage.GetDorsetSunTimes(nowLoc)

	var pending []Notification

	e.mu.Lock()
	cfg := e.cfg
	if !cfg.Enabled {
		e.mu.Unlock()
		return nil
	}
	e.ensureRollupDateLocked(today)

	// 1. Sunup (astronomical sunrise in Dorset, Ontario)
	if cfg.SunupEnabled && e.sunupSentDate != today && !sun.Sunrise.IsZero() {
		sunrise := sun.Sunrise.In(e.loc)
		if !nowLoc.Before(sunrise) && nowLoc.Before(sunrise.Add(solarEventWindow)) {
			e.sunupSentDate = today
			pending = append(pending, e.buildSunupNotificationLocked(now, sun))
		}
	}

	// 2. Sundown (astronomical sunset in Dorset, Ontario)
	if cfg.SundownEnabled && e.sundownSentDate != today && !sun.Sunset.IsZero() {
		sunset := sun.Sunset.In(e.loc)
		if !nowLoc.Before(sunset) && nowLoc.Before(sunset.Add(solarEventWindow)) {
			e.sundownSentDate = today
			pending = append(pending, e.buildSundownNotificationLocked(now, sun))
		}
	}

	// 3. End-of-Day Daily Stats Summary
	if cfg.DailySummaryEnabled && e.dailySummarySentDate != today {
		summaryAt := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), cfg.DailySummaryHour, 0, 0, 0, e.loc)
		if !nowLoc.Before(summaryAt) && nowLoc.Before(summaryAt.Add(solarEventWindow)) {
			e.dailySummarySentDate = today
			pending = append(pending, e.buildDailySummaryNotificationLocked(now, sun))
		}
	}
	e.mu.Unlock()

	emitted := make([]Notification, 0, len(pending))
	for _, n := range pending {
		// Atomically claim the daily event in Firestore/SQLite so concurrent
		// Cloud Run instances starting together never double-send daily alerts.
		won, err := e.store.ClaimDailySolarEvent(ctx, today, n.RuleKey)
		if err != nil {
			// On transient store error, clear in-memory marker so next tick can retry.
			e.mu.Lock()
			switch n.RuleKey {
			case "sunup":
				if e.sunupSentDate == today {
					e.sunupSentDate = ""
				}
			case "sundown":
				if e.sundownSentDate == today {
					e.sundownSentDate = ""
				}
			case "daily_summary":
				if e.dailySummarySentDate == today {
					e.dailySummarySentDate = ""
				}
			}
			e.mu.Unlock()
			continue
		}
		if !won {
			continue
		}
		emitted = append(emitted, e.emit(ctx, n))
	}
	return emitted
}

// SendDailySummaryNow compiles today's full end-of-day stats notification on
// demand, saves it to the web notification centre, and delivers Web Push either
// across all subscribed devices (broadcast=true) or strictly to endpoint.
func (e *Engine) SendDailySummaryNow(ctx context.Context, endpoint string, broadcast bool) (Notification, PushDeliveryResult, error) {
	now := e.nowFunc().UTC()
	nowLoc := now.In(e.loc)
	today := nowLoc.Format("2006-01-02")
	sun := storage.GetDorsetSunTimes(nowLoc)

	e.mu.Lock()
	e.ensureRollupDateLocked(today)
	n := e.buildDailySummaryNotificationLocked(now, sun)
	e.mu.Unlock()

	n.ID = generateNotificationID(now, "daily-summary")
	n.RuleKey = "daily_summary_preview"
	n.Tag = fmt.Sprintf("renology-daily-preview-%d", now.Unix())

	var pushRes PushDeliveryResult
	payload := e.buildPushPayload(n)
	if broadcast {
		res, err := BroadcastPush(ctx, e.store, payload, e.vapidSubject, e.sender)
		if err != nil {
			return n, res, err
		}
		pushRes = res
		n.PushSent = res.Sent
		n.PushTotal = res.Total
	} else if strings.TrimSpace(endpoint) != "" {
		res, err := SendPushToEndpoint(ctx, e.store, endpoint, payload, e.vapidSubject, e.sender)
		if err != nil {
			return n, res, err
		}
		pushRes = res
		n.PushSent = res.Sent
		n.PushTotal = res.Total
	}

	if err := e.store.SaveNotification(ctx, n); err != nil {
		return n, pushRes, err
	}
	return n, pushRes, nil
}

func (e *Engine) buildSunupNotificationLocked(now time.Time, sun *models.SunTimes) Notification {
	sunriseStr := sun.Sunrise.In(e.loc).Format("3:04 PM")
	sunsetStr := sun.Sunset.In(e.loc).Format("3:04 PM")

	parts := []string{
		fmt.Sprintf("Daylight: %s–%s (%s)", sunriseStr, sunsetStr, sun.DayLength),
	}
	if t := e.latestTelemetry; t != nil && t.BatteryVoltage > 0.1 {
		battPart := fmt.Sprintf("Battery: %d%% (%.1fV)", t.BatterySOC, t.BatteryVoltage)
		if t.PVVoltage > 1.0 {
			battPart += fmt.Sprintf(" · Array %.1fV", t.PVVoltage)
		}
		parts = append(parts, battPart)
	}
	if w := e.latestWeather; w != nil && w.Online {
		var wx []string
		if w.OutdoorTempC != nil {
			wx = append(wx, fmt.Sprintf("Outdoor %.1f°C", *w.OutdoorTempC))
		}
		if w.IndoorTempC != nil {
			wx = append(wx, fmt.Sprintf("Cabin %.1f°C", *w.IndoorTempC))
		}
		if len(wx) > 0 {
			parts = append(parts, strings.Join(wx, " · "))
		}
	}

	return Notification{
		Timestamp: now,
		Category:  CategorySolar,
		Severity:  SeverityInfo,
		RuleKey:   "sunup",
		Title:     fmt.Sprintf("🌅 Sunup in Dorset — %s", sunriseStr),
		Body:      strings.Join(parts, " | "),
		URL:       "/",
		Tag:       fmt.Sprintf("renology-sunup-%s", now.In(e.loc).Format("2006-01-02")),
	}
}

func (e *Engine) buildSundownNotificationLocked(now time.Time, sun *models.SunTimes) Notification {
	sunsetStr := sun.Sunset.In(e.loc).Format("3:04 PM")
	stats := e.compileDailyStatsLocked(now)

	parts := []string{
		fmt.Sprintf("After %s of daylight", sun.DayLength),
		fmt.Sprintf("Harvest: %d Wh (%.2f kWh)", stats.energyWh, float64(stats.energyWh)/1000.0),
	}
	if stats.peakPowerW > 0 {
		peakStr := fmt.Sprintf("Peak: %dW", stats.peakPowerW)
		if stats.maxPVVolts > 0 {
			peakStr += fmt.Sprintf(" (%.1fV max)", stats.maxPVVolts)
		}
		parts = append(parts, peakStr)
	}
	if stats.hasBattery {
		parts = append(parts, fmt.Sprintf("Battery: %d%% (%.1fV)", stats.endSOC, stats.endBattV))
	}

	return Notification{
		Timestamp: now,
		Category:  CategorySolar,
		Severity:  SeverityInfo,
		RuleKey:   "sundown",
		Title:     fmt.Sprintf("🌇 Sundown in Dorset — %s", sunsetStr),
		Body:      strings.Join(parts, " · "),
		URL:       "/",
		Tag:       fmt.Sprintf("renology-sundown-%s", now.In(e.loc).Format("2006-01-02")),
	}
}

type compiledDailyStats struct {
	energyWh      int
	chargeAh      int
	consumeWh     int
	peakPowerW    int
	peakPowerTime string
	maxPVVolts    float64
	hasBattery    bool
	endSOC        int
	endBattV      float64
	minSOC        int
	maxSOC        int
	hasSOCRange   bool
	battTempC     int
	ctrlMaxTempC  int
	hasTemps      bool
	lifetimeKWh   float64
	outdoorTempC  *float64
	indoorTempC   *float64
	dailyRainMM   *float64
	peakSolarWM2  float64
	weatherOnline bool
}

func (e *Engine) compileDailyStatsLocked(now time.Time) compiledDailyStats {
	today := now.In(e.loc).Format("2006-01-02")
	var s compiledDailyStats

	// 1. Seed from in-memory daily tracker
	if e.daily.date == today && e.daily.hasTelemetry {
		s.energyWh = e.daily.maxEnergyWh
		s.chargeAh = e.daily.maxChargeAh
		s.consumeWh = e.daily.maxConsumeWh
		s.peakPowerW = e.daily.maxPVPowerW
		s.maxPVVolts = e.daily.maxPVVoltage
		s.minSOC = e.daily.minSOC
		s.maxSOC = e.daily.maxSOC
		s.hasSOCRange = true
		if e.daily.hasTemps {
			s.hasTemps = true
			s.ctrlMaxTempC = e.daily.maxCtrlTempC
		}
		s.peakSolarWM2 = e.daily.peakSolarRadWM2
	}

	// 2. Merge latest live telemetry snapshot
	if t := e.latestTelemetry; t != nil && t.BatteryVoltage > 0.1 {
		s.hasBattery = true
		s.endSOC = t.BatterySOC
		s.endBattV = t.BatteryVoltage
		s.lifetimeKWh = t.PowerGenerationTotalKWh
		if t.PowerGenerationTodayWh > s.energyWh {
			s.energyWh = t.PowerGenerationTodayWh
		}
		if t.ChargingAmpHoursToday > s.chargeAh {
			s.chargeAh = t.ChargingAmpHoursToday
		}
		if t.PowerConsumptionTodayWh > s.consumeWh {
			s.consumeWh = t.PowerConsumptionTodayWh
		}
		if t.MaxChargingPowerToday > s.peakPowerW {
			s.peakPowerW = t.MaxChargingPowerToday
		}
		if t.PVPower > s.peakPowerW {
			s.peakPowerW = t.PVPower
		}
		if t.PVVoltage > s.maxPVVolts {
			s.maxPVVolts = t.PVVoltage
		}
		if t.BatteryTemperatureC != 0 || t.ControllerTemperatureC != 0 || t.MACAddress != "" {
			s.hasTemps = true
			s.battTempC = t.BatteryTemperatureC
			if t.ControllerTemperatureC > s.ctrlMaxTempC {
				s.ctrlMaxTempC = t.ControllerTemperatureC
			}
		}
		if !s.hasSOCRange {
			s.minSOC = t.BatterySOC
			s.maxSOC = t.BatterySOC
			s.hasSOCRange = true
		}
	}

	// 3. Merge pushed HistoryResponse (covers full calendar day even across Cloud Run restarts)
	if h := e.latestHistory; h != nil {
		if h.Peaks != nil {
			if h.Peaks.Today.SolarPowerW > s.peakPowerW {
				s.peakPowerW = h.Peaks.Today.SolarPowerW
			}
			if h.Peaks.Today.SolarPowerTimeStr != "" {
				s.peakPowerTime = strings.TrimPrefix(h.Peaks.Today.SolarPowerTimeStr, "Today at ")
			}
			if h.Peaks.Today.Voltage > s.maxPVVolts {
				s.maxPVVolts = h.Peaks.Today.Voltage
			}
		}
		for _, day := range h.Days7d {
			if day.Date == today {
				if day.EnergyWh > s.energyWh {
					s.energyWh = day.EnergyWh
				}
				if day.PeakSolarWatts > s.peakPowerW {
					s.peakPowerW = day.PeakSolarWatts
				}
				if day.MaxPVVoltage > s.maxPVVolts {
					s.maxPVVolts = day.MaxPVVoltage
				}
				break
			}
		}
		for _, pt := range h.Points24h {
			if pt.Timestamp.IsZero() || pt.Timestamp.In(e.loc).Format("2006-01-02") != today {
				continue
			}
			if pt.BatteryVoltage > 0.1 {
				if !s.hasSOCRange {
					s.minSOC = pt.BatterySOC
					s.maxSOC = pt.BatterySOC
					s.hasSOCRange = true
				} else {
					if pt.BatterySOC < s.minSOC {
						s.minSOC = pt.BatterySOC
					}
					if pt.BatterySOC > s.maxSOC {
						s.maxSOC = pt.BatterySOC
					}
				}
			}
			if pt.SolarIrradiance > s.peakSolarWM2 {
				s.peakSolarWM2 = pt.SolarIrradiance
			}
		}
	}

	// 4. Merge latest EasyWeather station snapshot
	if w := e.latestWeather; w != nil && w.Online {
		s.weatherOnline = true
		s.outdoorTempC = w.OutdoorTempC
		s.indoorTempC = w.IndoorTempC
		s.dailyRainMM = w.DailyRainMM
		if w.SolarRadWM2 != nil && *w.SolarRadWM2 > s.peakSolarWM2 {
			s.peakSolarWM2 = *w.SolarRadWM2
		}
	}

	return s
}

func (e *Engine) buildDailySummaryNotificationLocked(now time.Time, sun *models.SunTimes) Notification {
	nowLoc := now.In(e.loc)
	dateLabel := nowLoc.Format("Mon, Jan 2")
	stats := e.compileDailyStatsLocked(now)

	var lines []string

	// Line 1: Solar harvest & peak production
	harvestStr := fmt.Sprintf("Harvest: %d Wh (%.2f kWh", stats.energyWh, float64(stats.energyWh)/1000.0)
	if stats.chargeAh > 0 {
		harvestStr += fmt.Sprintf(" · %d Ah", stats.chargeAh)
	}
	harvestStr += ")"
	if stats.consumeWh > 0 {
		harvestStr += fmt.Sprintf(" · Used: %d Wh", stats.consumeWh)
	}

	peakStr := fmt.Sprintf("Peak: %dW", stats.peakPowerW)
	if stats.peakPowerTime != "" && stats.peakPowerW > 0 {
		peakStr += fmt.Sprintf(" at %s", stats.peakPowerTime)
	}
	if stats.maxPVVolts > 0 {
		peakStr += fmt.Sprintf(" (%.1fV max)", stats.maxPVVolts)
	}
	lines = append(lines, harvestStr+" | "+peakStr)

	// Line 2: Battery state, daily range, temps & lifetime total
	var line2 []string
	if stats.hasBattery {
		battStr := fmt.Sprintf("Battery: %d%% (%.1fV", stats.endSOC, stats.endBattV)
		if stats.hasSOCRange && (stats.minSOC != stats.endSOC || stats.maxSOC != stats.endSOC) {
			battStr += fmt.Sprintf(" · range %d%%–%d%%", stats.minSOC, stats.maxSOC)
		}
		if stats.hasTemps {
			battStr += fmt.Sprintf(" · %d°C", stats.battTempC)
		}
		battStr += ")"
		line2 = append(line2, battStr)
	}
	if stats.hasTemps && stats.ctrlMaxTempC > 0 {
		line2 = append(line2, fmt.Sprintf("Ctrl max: %d°C", stats.ctrlMaxTempC))
	}
	if stats.lifetimeKWh > 0 {
		line2 = append(line2, fmt.Sprintf("Lifetime: %.1f kWh", stats.lifetimeKWh))
	}
	if len(line2) > 0 {
		lines = append(lines, strings.Join(line2, " | "))
	}

	// Line 3: Daylight window & cottage weather
	var line3 []string
	line3 = append(line3, fmt.Sprintf("Daylight: %s–%s (%s)",
		sun.Sunrise.In(e.loc).Format("3:04 PM"),
		sun.Sunset.In(e.loc).Format("3:04 PM"),
		sun.DayLength,
	))
	if stats.weatherOnline {
		var wx []string
		if stats.outdoorTempC != nil {
			wx = append(wx, fmt.Sprintf("%.1f°C out", *stats.outdoorTempC))
		}
		if stats.indoorTempC != nil {
			wx = append(wx, fmt.Sprintf("%.1f°C cabin", *stats.indoorTempC))
		}
		if stats.dailyRainMM != nil {
			wx = append(wx, fmt.Sprintf("%.1fmm rain", *stats.dailyRainMM))
		}
		if stats.peakSolarWM2 > 0 {
			wx = append(wx, fmt.Sprintf("%.0f W/m² peak sun", stats.peakSolarWM2))
		}
		if len(wx) > 0 {
			line3 = append(line3, "Weather: "+strings.Join(wx, " · "))
		}
	}
	lines = append(lines, strings.Join(line3, " | "))

	return Notification{
		Timestamp: now,
		Category:  CategorySolar,
		Severity:  SeverityInfo,
		RuleKey:   "daily_summary",
		Title:     fmt.Sprintf("📊 Daily Solar Summary — %s", dateLabel),
		Body:      strings.Join(lines, "\n"),
		URL:       "/",
		Tag:       fmt.Sprintf("renology-daily-summary-%s", nowLoc.Format("2006-01-02")),
	}
}
