package storage

import (
	"testing"
	"time"

	"renology/models"
)

func TestSelectPeakAndLowSunWindowsFromDiurnalProfile(t *testing.T) {
	loc, _ := time.LoadLocation("America/Toronto")
	nov30 := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	sun := GetDorsetSunTimes(nov30)

	// Mirrors the actual Dorset cottage late-November diurnal curve:
	// peak harvest at 10:00 (1.9W avg, 28W max), afternoon tree-shade cliff at 14:00 (0.0W despite 47 W/m2).
	hourly := []models.HourlySolarProfile{
		{Hour: 7, Days: 22, AvgPVW: 0.0, MaxPVW: 0, AvgSolarWM2: 2.5},
		{Hour: 8, Days: 22, AvgPVW: 0.2, MaxPVW: 22, AvgSolarWM2: 12.7},
		{Hour: 9, Days: 22, AvgPVW: 1.0, MaxPVW: 22, AvgSolarWM2: 25.3},
		{Hour: 10, Days: 22, AvgPVW: 1.9, MaxPVW: 28, AvgSolarWM2: 47.2},
		{Hour: 11, Days: 22, AvgPVW: 1.4, MaxPVW: 29, AvgSolarWM2: 64.7},
		{Hour: 12, Days: 22, AvgPVW: 1.1, MaxPVW: 25, AvgSolarWM2: 58.1},
		{Hour: 13, Days: 22, AvgPVW: 0.2, MaxPVW: 8, AvgSolarWM2: 56.5},
		{Hour: 14, Days: 21, AvgPVW: 0.0, MaxPVW: 0, AvgSolarWM2: 47.0},
		{Hour: 15, Days: 21, AvgPVW: 0.0, MaxPVW: 0, AvgSolarWM2: 23.1},
	}

	res := SelectPeakAndLowSunWindows(hourly, sun, nov30, 30)
	if res.PeakSunHour != 10 || res.PeakSunTime != "10:30" || res.PeakSunSource != "history" {
		t.Fatalf("expected peak sun 10:30 from history, got %+v", res)
	}
	if res.LowSunHour != 14 || res.LowSunTime != "14:30" || res.LowSunSource != "history" {
		t.Fatalf("expected low sun 14:30 (highest afternoon shade contrast), got %+v", res)
	}
}

func TestSelectPeakAndLowSunWindowsEmptyFallbackClampsDaylight(t *testing.T) {
	loc, _ := time.LoadLocation("America/Toronto")
	dec21 := time.Date(2026, 12, 21, 12, 0, 0, 0, loc)
	sun := GetDorsetSunTimes(dec21)

	res := SelectPeakAndLowSunWindows(nil, sun, dec21, 30)
	if res.PeakSunSource != "default" || res.LowSunSource != "default" {
		t.Fatalf("expected default sources on empty history, got %+v", res)
	}
	if res.PeakSunTime != "10:30" {
		t.Fatalf("expected default peak 10:30, got %s", res.PeakSunTime)
	}
	if res.LowSunTime == "" {
		t.Fatalf("expected non-empty clamped low sun time")
	}
}
