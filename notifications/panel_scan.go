package notifications

import (
	"context"
	"fmt"
	"strings"

	"renology/models"
)

// PanelScanStore is an optional extension implemented by notification stores
// (Firestore, SQLite, Memory) to persist the latest solar-panel inspection
// report and zoomed JPEG close-up across restarts and Cloud Run scale-to-zero.
type PanelScanStore interface {
	GetPanelScan(ctx context.Context) (*models.PanelScanReport, error)
	SavePanelScan(ctx context.Context, report models.PanelScanReport) error
	GetPanelScanImage(ctx context.Context) ([]byte, error)
	SavePanelScanImage(ctx context.Context, jpg []byte) error
	GetSolarWindows(ctx context.Context) (*models.SolarWindowsResponse, error)
	SaveSolarWindows(ctx context.Context, w models.SolarWindowsResponse) error
}

// GetSolarWindows loads the persisted SolarWindowsResponse if supported.
func (e *Engine) GetSolarWindows(ctx context.Context) (*models.SolarWindowsResponse, error) {
	ps, ok := e.store.(PanelScanStore)
	if !ok {
		return nil, nil
	}
	return ps.GetSolarWindows(ctx)
}

// SaveSolarWindows persists the computed SolarWindowsResponse if supported.
func (e *Engine) SaveSolarWindows(ctx context.Context, w models.SolarWindowsResponse) error {
	ps, ok := e.store.(PanelScanStore)
	if !ok {
		return nil
	}
	return ps.SaveSolarWindows(ctx, w)
}

// GetPanelScan loads the latest persisted PanelScanReport if supported by the store.
func (e *Engine) GetPanelScan(ctx context.Context) (*models.PanelScanReport, error) {
	ps, ok := e.store.(PanelScanStore)
	if !ok {
		return nil, nil
	}
	return ps.GetPanelScan(ctx)
}

// SavePanelScan persists the latest PanelScanReport (and optional JPEG image).
func (e *Engine) SavePanelScan(ctx context.Context, report models.PanelScanReport, imgJPEG []byte) error {
	ps, ok := e.store.(PanelScanStore)
	if !ok {
		return nil
	}
	if len(imgJPEG) > 0 {
		if err := ps.SavePanelScanImage(ctx, imgJPEG); err != nil {
			return err
		}
		report.HasImage = true
	}
	return ps.SavePanelScan(ctx, report)
}

// GetPanelScanImage returns the latest persisted zoomed panel JPEG close-up.
func (e *Engine) GetPanelScanImage(ctx context.Context) ([]byte, error) {
	ps, ok := e.store.(PanelScanStore)
	if !ok {
		return nil, nil
	}
	return ps.GetPanelScanImage(ctx)
}

// EvaluatePanelScan checks a completed solar-panel visual scan report and
// dispatches a deduplicated Renology web + Chrome Push notification whenever
// snow, leaves, frost, or debris obstruct the array (or when a previous
// obstruction has cleared). Pure tree shade alone is recorded on the dashboard
// without paging the user as a physical blockage.
func (e *Engine) EvaluatePanelScan(ctx context.Context, prev *models.PanelScanReport, next models.PanelScanReport) *Notification {
	if strings.ToLower(strings.TrimSpace(next.State)) != "completed" {
		return nil
	}

	e.mu.Lock()
	cfg := e.cfg
	e.mu.Unlock()
	if !cfg.Enabled {
		return nil
	}

	cond := strings.ToLower(strings.TrimSpace(next.Condition))
	isPhysicalBlock := next.Obstructed && cond != "" && cond != "clear" && cond != "shaded"
	if isPhysicalBlock && next.Severity == "none" && next.CoveragePct < 15 {
		isPhysicalBlock = false
	}

	now := e.nowFunc().UTC()
	dateStr := next.Date
	if dateStr == "" {
		dateStr = now.In(e.loc).Format("2006-01-02")
	}

	wasObstructed := prev != nil && prev.Obstructed && prev.State == "completed" &&
		prev.Condition != "" && prev.Condition != "clear" && prev.Condition != "shaded"

	if isPhysicalBlock {
		// Deduplicate once per calendar day per condition across Cloud Run instances.
		claimKey := fmt.Sprintf("panel_obstruction_%s", cond)
		claimed, err := e.store.ClaimDailySolarEvent(ctx, dateStr, claimKey)
		if err == nil && !claimed {
			return nil
		}

		sev := SeverityWarning
		if next.Severity == "major" || next.CoveragePct >= 50 {
			sev = SeverityCritical
		}
		icon := panelConditionEmoji(cond)
		label := panelConditionLabel(cond)
		winLabel := panelWindowLabel(next.WindowType)

		body := fmt.Sprintf("%s covering ~%d%% of the 4×100W array during %s scan.", label, next.CoveragePct, winLabel)
		if strings.TrimSpace(next.Summary) != "" {
			body = fmt.Sprintf("%s (~%d%%, %s) · %s", label, next.CoveragePct, winLabel, strings.TrimSpace(next.Summary))
		}
		if next.SolarRadWM2 != nil {
			body += fmt.Sprintf(" (PV %.0fW · Sky %.0f W/m²)", next.PVPowerW, *next.SolarRadWM2)
		}

		n := e.emit(ctx, Notification{
			Timestamp: now,
			Category:  CategorySolar,
			Severity:  sev,
			RuleKey:   "panel_obstructed_" + cond,
			Title:     fmt.Sprintf("%s Solar Panels Blocked: %s (~%d%%)", icon, label, next.CoveragePct),
			Body:      body,
			URL:       "/?panel_scan=1",
			Tag:       "renology-panel-scan",
		})
		return &n
	}

	if wasObstructed && cfg.NotifyRecovery {
		claimed, err := e.store.ClaimDailySolarEvent(ctx, dateStr, "panel_obstruction_cleared")
		if err == nil && !claimed {
			return nil
		}
		body := fmt.Sprintf("Driveway camera scan confirms the 4×100W solar array is clear (%s).", strings.TrimSpace(next.Summary))
		if strings.TrimSpace(next.Summary) == "" {
			body = "Driveway camera scan confirms the 4×100W solar array is clear of snow and debris."
		}
		n := e.emit(ctx, Notification{
			Timestamp: now,
			Category:  CategorySolar,
			Severity:  SeverityRecovery,
			RuleKey:   "panel_cleared",
			Title:     "✅ Solar Panels Clear Again",
			Body:      body,
			URL:       "/?panel_scan=1",
			Tag:       "renology-panel-scan",
		})
		return &n
	}

	return nil
}

func panelConditionEmoji(cond string) string {
	switch cond {
	case "snow", "frost":
		return "❄️"
	case "leaves":
		return "🍂"
	case "debris":
		return "🪵"
	default:
		return "⚠️"
	}
}

func panelConditionLabel(cond string) string {
	switch cond {
	case "snow":
		return "Snow"
	case "frost":
		return "Frost/Ice"
	case "leaves":
		return "Leaves"
	case "debris":
		return "Debris/Branches"
	case "shaded":
		return "Tree Shade"
	default:
		return "Obstruction"
	}
}

func panelWindowLabel(wt string) string {
	switch wt {
	case "peak_sun":
		return "Peak-Sun"
	case "low_sun":
		return "Low-Sun Daylight"
	case "anomaly":
		return "Harvest Anomaly"
	case "manual":
		return "Manual"
	default:
		return "Daily"
	}
}
