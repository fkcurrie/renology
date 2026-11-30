package storage

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"

	"renology/models"
)

const (
	defaultSolarWindowLookbackDays = 30
	defaultPeakSunHour             = 10
	defaultLowSunHour              = 14
)

// ComputeSolarWindows computes today's dynamically learned peak-sun and low-sun
// daylight reference windows from the rolling lookbackDays of SQLite telemetry
// and weather readings, bounded strictly inside Dorset's astronomical daylight.
func ComputeSolarWindows(db *sql.DB, now time.Time, lookbackDays int) *models.SolarWindowsResponse {
	if now.IsZero() {
		now = time.Now()
	}
	if lookbackDays <= 0 || lookbackDays > 180 {
		lookbackDays = defaultSolarWindowLookbackDays
	}

	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		loc = time.FixedZone("EST", -5*3600)
	}
	localNow := now.In(loc)
	sun := GetDorsetSunTimes(localNow)

	var hourly []models.HourlySolarProfile
	if db != nil {
		hourly = queryDiurnalSolarProfile(db, localNow, lookbackDays)
	}

	resp := SelectPeakAndLowSunWindows(hourly, sun, localNow, lookbackDays)
	resp.ComputedAt = now.UTC()
	return resp
}

func queryDiurnalSolarProfile(db *sql.DB, localNow time.Time, lookbackDays int) []models.HourlySolarProfile {
	cutoff := localNow.AddDate(0, 0, -lookbackDays).Format("2006-01-02")

	byHour := make(map[int]*models.HourlySolarProfile)

	rows, err := db.Query(`
		SELECT CAST(substr(timestamp, 12, 2) AS INTEGER) AS hr,
		       COUNT(DISTINCT substr(timestamp, 1, 10)) AS days,
		       AVG(pv_w) AS avg_pvw,
		       MAX(pv_w) AS max_pvw,
		       AVG(pv_v) AS avg_pvv
		FROM telemetry
		WHERE timestamp >= ?
		  AND CAST(substr(timestamp, 12, 2) AS INTEGER) BETWEEN 5 AND 21
		GROUP BY hr
		ORDER BY hr`, cutoff)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var hr, days int
			var avgW, maxW, avgV sql.NullFloat64
			if err := rows.Scan(&hr, &days, &avgW, &maxW, &avgV); err != nil {
				continue
			}
			byHour[hr] = &models.HourlySolarProfile{
				Hour:   hr,
				Days:   days,
				AvgPVW: round1(avgW.Float64),
				MaxPVW: round1(maxW.Float64),
				AvgPVV: round1(avgV.Float64),
			}
		}
	}

	wRows, err := db.Query(`
		SELECT CAST(substr(timestamp, 12, 2) AS INTEGER) AS hr,
		       AVG(solar_radiation_wm2) AS avg_rad,
		       MAX(solar_radiation_wm2) AS max_rad
		FROM weather_telemetry
		WHERE timestamp >= ?
		  AND CAST(substr(timestamp, 12, 2) AS INTEGER) BETWEEN 5 AND 21
		GROUP BY hr
		ORDER BY hr`, cutoff)
	if err == nil {
		defer wRows.Close()
		for wRows.Next() {
			var hr int
			var avgRad, maxRad sql.NullFloat64
			if err := wRows.Scan(&hr, &avgRad, &maxRad); err != nil {
				continue
			}
			p, ok := byHour[hr]
			if !ok {
				p = &models.HourlySolarProfile{Hour: hr}
				byHour[hr] = p
			}
			p.AvgSolarWM2 = round1(avgRad.Float64)
			p.MaxSolarWM2 = round1(maxRad.Float64)
		}
	}

	out := make([]models.HourlySolarProfile, 0, len(byHour))
	for _, p := range byHour {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hour < out[j].Hour })
	return out
}

// SelectPeakAndLowSunWindows chooses two daylight scan reference times:
//   - PeakSun: the daylight hour when panels historically harvest the highest
//     average solar watts (tie-broken by peak watts then irradiance).
//   - LowSun: a distinct daylight hour (>= 2h away from PeakSun, safely inside
//     sunrise+60m..sunset-60m) where daylight/sky light is present yet panel
//     harvest drops lowest (identifying tree-shade / pre-dusk windows).
func SelectPeakAndLowSunWindows(hourly []models.HourlySolarProfile, sun *models.SunTimes, localNow time.Time, lookbackDays int) *models.SolarWindowsResponse {
	if sun == nil {
		sun = GetDorsetSunTimes(localNow)
	}
	resp := &models.SolarWindowsResponse{
		Location:      sun.Location,
		Date:          localNow.Format("2006-01-02"),
		LookbackDays:  lookbackDays,
		SunriseTime:   sun.SunriseTime,
		SunsetTime:    sun.SunsetTime,
		DayLength:     sun.DayLength,
		PeakSunHour:   defaultPeakSunHour,
		PeakSunTime:   fmt.Sprintf("%02d:30", defaultPeakSunHour),
		PeakSunSource: "default",
		LowSunHour:    defaultLowSunHour,
		LowSunTime:    fmt.Sprintf("%02d:30", defaultLowSunHour),
		LowSunSource:  "default",
		Hourly:        hourly,
	}

	// Safe daylight bounds: at least 60 minutes after sunrise and 60 minutes
	// before sunset so the camera always inspects panels in crisp natural light.
	minScanMin := sun.Sunrise.Hour()*60 + sun.Sunrise.Minute() + 60
	maxScanMin := sun.Sunset.Hour()*60 + sun.Sunset.Minute() - 60
	if maxScanMin <= minScanMin+60 {
		minScanMin = 9 * 60
		maxScanMin = 15 * 60
	}

	// Filter hourly profiles to daylight hours whose :30 midpoint sits within bounds.
	var daylight []models.HourlySolarProfile
	for _, h := range hourly {
		midMin := h.Hour*60 + 30
		if midMin >= minScanMin && midMin <= maxScanMin {
			daylight = append(daylight, h)
		}
	}

	// 1. Choose Peak-Sun hour from rolling history when we have real harvest signal.
	bestIdx := -1
	for i, h := range daylight {
		if h.Days < 2 || (h.AvgPVW <= 0 && h.MaxPVW <= 0 && h.AvgSolarWM2 <= 0) {
			continue
		}
		if bestIdx == -1 {
			bestIdx = i
			continue
		}
		cur := daylight[bestIdx]
		if h.AvgPVW > cur.AvgPVW+0.05 ||
			(math.Abs(h.AvgPVW-cur.AvgPVW) <= 0.05 && h.MaxPVW > cur.MaxPVW) ||
			(math.Abs(h.AvgPVW-cur.AvgPVW) <= 0.05 && h.MaxPVW == cur.MaxPVW && h.AvgSolarWM2 > cur.AvgSolarWM2) {
			bestIdx = i
		}
	}

	if bestIdx >= 0 {
		p := daylight[bestIdx]
		resp.PeakSunHour = p.Hour
		resp.PeakSunTime = clampHourToDaylight(p.Hour, 30, minScanMin, maxScanMin)
		resp.PeakSunAvgW = p.AvgPVW
		resp.PeakSunMaxW = p.MaxPVW
		resp.PeakSunSource = "history"
	} else {
		resp.PeakSunTime = clampHourToDaylight(defaultPeakSunHour, 30, minScanMin, maxScanMin)
	}

	// 2. Choose Low-Sun daylight reference hour (>= 2h from PeakSunHour).
	// Prefer afternoon hours (> PeakSunHour) where open sky still has daylight
	// irradiance (>= 10 W/m2) or >= 2 days of telemetry, picking the hour with
	// the lowest average PV harvest (and strongest sky-vs-panel shade contrast).
	lowIdx := -1
	lowScore := math.MaxFloat64
	for i, h := range daylight {
		if absInt(h.Hour-resp.PeakSunHour) < 2 {
			continue
		}
		if h.Days < 2 && h.AvgSolarWM2 <= 0 {
			continue
		}
		// Score favours lowest AvgPVW; tiny tie-break rewards afternoon hours
		// with measurable outdoor irradiance (true tree-shade contrast over dawn).
		score := h.AvgPVW * 10.0
		if h.Hour < resp.PeakSunHour {
			score += 2.0
		}
		if h.AvgSolarWM2 >= 15.0 {
			score -= math.Min(1.5, h.AvgSolarWM2/40.0)
		}
		if score < lowScore {
			lowScore = score
			lowIdx = i
		}
	}

	if lowIdx >= 0 {
		l := daylight[lowIdx]
		resp.LowSunHour = l.Hour
		resp.LowSunTime = clampHourToDaylight(l.Hour, 30, minScanMin, maxScanMin)
		resp.LowSunAvgW = l.AvgPVW
		resp.LowSunAvgRad = l.AvgSolarWM2
		resp.LowSunSource = "history"
	} else {
		// Fall back cleanly inside daylight bounds (e.g., 14:30 or sunset-60m in December)
		fallbackMin := defaultLowSunHour*60 + 30
		if fallbackMin > maxScanMin {
			fallbackMin = maxScanMin
		}
		if fallbackMin < minScanMin {
			fallbackMin = minScanMin
		}
		resp.LowSunHour = fallbackMin / 60
		resp.LowSunTime = fmt.Sprintf("%02d:%02d", fallbackMin/60, fallbackMin%60)
	}

	return resp
}

func clampHourToDaylight(hour, minute, minMin, maxMin int) string {
	total := hour*60 + minute
	if total < minMin {
		total = minMin
	}
	if total > maxMin {
		total = maxMin
	}
	return fmt.Sprintf("%02d:%02d", total/60, total%60)
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
