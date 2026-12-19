package notifications

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"renology/models"
	"renology/renogy"
)

// EngineConfig configures the notification alert evaluation engine.
type EngineConfig struct {
	Store        Store
	DashboardURL string
	VAPIDSubject string
	Sender       PushSender       // Optional override for deterministic unit tests
	NowFunc      func() time.Time // Optional clock override for tests
	SyncPush     bool             // When true, Web Push runs synchronously (for deterministic tests)
}

// Engine evaluates Renology telemetry and edge heartbeats for power, battery,
// LiFePO4 freeze guard, controller fault, and BLE/camera link health alerts,
// persisting history for the web notification centre and broadcasting Web Push
// notifications to subscribed Chrome Apps and browsers.
type Engine struct {
	store        Store
	dashboardURL string
	vapidSubject string
	sender       PushSender
	nowFunc      func() time.Time
	syncPush     bool
	loc          *time.Location

	mu                     sync.Mutex
	cfg                    AlertConfig
	batteryState           int // 0=normal, 1=warning, 2=critical
	freezeState            int // 0=normal, 1=warning, 2=critical
	bmsCutoffActive        bool
	bmsCutoffWarmStallSent bool
	roverProfileWarnActive bool
	roverProfileWarnSig    string
	activeFaultCode        uint32
	bleOffline             bool
	cameraOffline          bool
	lastFreshTelemetryAt   time.Time
	lastCameraSeenAt       time.Time
	lastRuleFiredAt        map[string]time.Time
	latestTelemetry        *models.Telemetry
	latestHistory          *models.HistoryResponse
	latestWeather          *WeatherContext
	daily                  dailyRollup
	sunupSentDate          string
	sundownSentDate        string
	dailySummarySentDate   string
	harvestAnomalySince    time.Time
	harvestAnomalyActive   bool
	pushWG                 sync.WaitGroup
}

const minRuleRefireCooldown = 5 * time.Minute

// NewEngine creates an alert evaluation Engine and hydrates active alert state
// from the most recent persisted notifications so Cloud Run restarts never spam
// duplicate alerts.
func NewEngine(ctx context.Context, ec EngineConfig) *Engine {
	st := ec.Store
	if st == nil {
		st = NewMemoryStore()
	}
	dashURL := strings.TrimRight(strings.TrimSpace(ec.DashboardURL), "/")
	if dashURL == "" {
		dashURL = DefaultDashboardURL
	}
	subject := strings.TrimSpace(ec.VAPIDSubject)
	if subject == "" {
		subject = DefaultVAPIDSubject
	}
	nowFn := ec.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		loc = time.UTC
	}

	cfg, err := st.GetAlertConfig(ctx)
	if err != nil {
		cfg = DefaultAlertConfig()
	}

	e := &Engine{
		store:           st,
		dashboardURL:    dashURL,
		vapidSubject:    subject,
		sender:          ec.Sender,
		nowFunc:         nowFn,
		syncPush:        ec.SyncPush,
		loc:             loc,
		cfg:             cfg.Sanitize(),
		lastRuleFiredAt: make(map[string]time.Time),
	}
	e.hydrateStateFromStore(ctx)
	// Compact any pre-existing banked-up or expired alerts on startup.
	_ = e.PruneStaleNotifications(ctx)
	return e
}

// hydrateStateFromStore restores active alert states from recent notifications
// and daily solar claims so restarts do not duplicate already-active warnings
// or lose track of today's solar schedule when newer alerts supersede older ones.
func (e *Engine) hydrateStateFromStore(ctx context.Context) {
	items, err := e.store.ListNotifications(ctx, MaxStoredAlerts)
	if err == nil && len(items) > 0 {
		seenCat := make(map[string]bool)
		seenCam := false
		seenBLE := false

		// items are newest-first.
		for _, n := range items {
			if _, ok := e.lastRuleFiredAt[n.RuleKey]; !ok {
				e.lastRuleFiredAt[n.RuleKey] = n.Timestamp
			}
			switch n.Category {
			case CategoryBattery:
				if !seenCat[CategoryBattery] {
					seenCat[CategoryBattery] = true
					switch n.RuleKey {
					case "battery_critical":
						e.batteryState = 2
					case "battery_low":
						e.batteryState = 1
					}
				}
			case CategoryFreeze:
				if !seenCat[CategoryFreeze] {
					seenCat[CategoryFreeze] = true
					switch n.RuleKey {
					case "freeze_critical":
						e.freezeState = 2
					case "freeze_warning":
						e.freezeState = 1
					case "bms_charge_cutoff":
						e.bmsCutoffActive = true
					case "bms_cutoff_warm_stall":
						e.bmsCutoffActive = true
						e.bmsCutoffWarmStallSent = true
					}
				}
			case CategoryFault:
				if n.RuleKey == "rover_profile_warning" && !e.roverProfileWarnActive {
					e.roverProfileWarnActive = true
					e.roverProfileWarnSig = n.Body
				}
			case CategoryLink:
				if !seenBLE && (n.RuleKey == "ble_offline" || n.RuleKey == "ble_restored") {
					seenBLE = true
					e.bleOffline = (n.RuleKey == "ble_offline")
				}
				if !seenCam && (n.RuleKey == "camera_offline" || n.RuleKey == "camera_restored") {
					seenCam = true
					e.cameraOffline = (n.RuleKey == "camera_offline")
				}
			case CategorySolar:
				day := n.Timestamp.In(e.loc).Format("2006-01-02")
				switch n.RuleKey {
				case "sunup":
					if e.sunupSentDate == "" {
						e.sunupSentDate = day
					}
				case "sundown":
					if e.sundownSentDate == "" {
						e.sundownSentDate = day
					}
				case "daily_summary":
					if e.dailySummarySentDate == "" {
						e.dailySummarySentDate = day
					}
				}
			}
		}
	}

	// Restore today's solar dispatch flags directly from solar_event_claims so
	// GetSolarScheduleInfo stays accurate even when sundown/summary replaced sunup.
	today := e.nowFunc().UTC().In(e.loc).Format("2006-01-02")
	if e.sunupSentDate != today {
		if ok, err := e.store.HasDailySolarEvent(ctx, today, "sunup"); err == nil && ok {
			e.sunupSentDate = today
		}
	}
	if e.sundownSentDate != today {
		if ok, err := e.store.HasDailySolarEvent(ctx, today, "sundown"); err == nil && ok {
			e.sundownSentDate = today
		}
	}
	if e.dailySummarySentDate != today {
		if ok, err := e.store.HasDailySolarEvent(ctx, today, "daily_summary"); err == nil && ok {
			e.dailySummarySentDate = today
		}
	}
}

// PruneStaleNotifications compacts stored alerts to the latest entry per topic
// within the rolling recency window.
func (e *Engine) PruneStaleNotifications(ctx context.Context) error {
	return e.store.PruneNotifications(ctx, e.nowFunc().UTC())
}

// ListRecentNotifications returns only the non-expired latest alert per topic
// (capped at limit / MaxStoredAlerts) and prunes any newly expired records in
// the background so idle alerts never linger past their recency window.
func (e *Engine) ListRecentNotifications(ctx context.Context, limit int) ([]Notification, error) {
	if limit <= 0 || limit > MaxStoredAlerts {
		limit = MaxStoredAlerts
	}
	items, err := e.store.ListNotifications(ctx, MaxStoredAlerts)
	if err != nil {
		return nil, err
	}
	now := e.nowFunc().UTC()
	kept, deleteIDs := CompactNotifications(items, now, "", limit)
	if len(deleteIDs) > 0 {
		if e.syncPush {
			_ = e.store.PruneNotifications(ctx, now)
		} else {
			go func(ref time.Time) {
				pruneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = e.store.PruneNotifications(pruneCtx, ref)
			}(now)
		}
	}
	if kept == nil {
		return []Notification{}, nil
	}
	return kept, nil
}

// Store returns the underlying notification Store.
func (e *Engine) Store() Store { return e.store }

// Close waits briefly for in-flight Web Push deliveries and closes the Store.
func (e *Engine) Close() error {
	e.WaitForPendingPushes()
	return e.store.Close()
}

// WaitForPendingPushes blocks until any background Web Push goroutines finish.
func (e *Engine) WaitForPendingPushes() {
	e.pushWG.Wait()
}

// GetConfig returns the active alert configuration.
func (e *Engine) GetConfig() AlertConfig {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

// UpdateConfig validates, persists, and activates a new AlertConfig.
func (e *Engine) UpdateConfig(ctx context.Context, cfg AlertConfig) (AlertConfig, error) {
	cfg = cfg.Sanitize()
	if err := e.store.SaveAlertConfig(ctx, cfg); err != nil {
		return cfg, err
	}
	e.mu.Lock()
	e.cfg = cfg
	e.mu.Unlock()
	return cfg, nil
}

// EnsureVAPIDPublicKey returns the VAPID public key (generating one if needed).
func (e *Engine) EnsureVAPIDPublicKey(ctx context.Context) (string, error) {
	keys, err := EnsureVAPIDKeys(ctx, e.store, e.vapidSubject)
	if err != nil {
		return "", err
	}
	return keys.PublicKey, nil
}

// StartWatchdog runs a periodic 30-second health loop that raises link-offline
// alerts when BLE telemetry or the Cottage Camera edge worker stops checking in,
// checks daily solar schedule events, and periodically prunes expired alerts.
func (e *Engine) StartWatchdog(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	pruneTicker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	defer pruneTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.CheckWatchdogs(ctx)
			e.CheckSolarSchedule(ctx)
		case <-pruneTicker.C:
			_ = e.PruneStaleNotifications(ctx)
		}
	}
}

// RecordCameraHeartbeat marks the Cottage Camera edge worker as alive.
func (e *Engine) RecordCameraHeartbeat(ctx context.Context) {
	now := e.nowFunc().UTC()

	e.mu.Lock()
	e.lastCameraSeenAt = now
	wasOffline := e.cameraOffline
	cfg := e.cfg
	if wasOffline {
		e.cameraOffline = false
	}
	e.mu.Unlock()

	if wasOffline && cfg.Enabled && cfg.NotifyRecovery {
		e.emit(ctx, Notification{
			Timestamp: now,
			Category:  CategoryLink,
			Severity:  SeverityRecovery,
			RuleKey:   "camera_restored",
			Title:     "📹 Cottage Camera Online",
			Body:      fmt.Sprintf("Edge camera link restored at %s. Live view is available again.", now.In(e.loc).Format("3:04 PM")),
			URL:       "/",
			Tag:       "renology-camera-link",
		})
	}
}

// EvaluateTelemetry inspects a live or pushed telemetry snapshot and emits any
// newly triggered power, battery, freeze, fault, or BLE link-recovery alerts.
func (e *Engine) EvaluateTelemetry(ctx context.Context, t *models.Telemetry) []Notification {
	if t == nil {
		return nil
	}
	// Ignore placeholder standby records with no real battery voltage.
	if t.BatteryVoltage <= 0.1 {
		return nil
	}

	now := e.nowFunc().UTC()
	today := now.In(e.loc).Format("2006-01-02")
	var pending []Notification

	e.mu.Lock()
	cp := *t
	e.latestTelemetry = &cp
	e.ensureRollupDateLocked(today)
	e.updateRollupTelemetryLocked(t)

	cfg := e.cfg
	if !cfg.Enabled {
		e.mu.Unlock()
		return nil
	}

	// Track BLE / telemetry freshness using the sample's own timestamp so
	// repeated pushes of a frozen cached snapshot still detect BLE drops.
	sampleTS := t.Timestamp
	if sampleTS.IsZero() {
		sampleTS = now
	}
	if sampleTS.After(e.lastFreshTelemetryAt) {
		e.lastFreshTelemetryAt = sampleTS
	}
	staleDur := time.Duration(cfg.LinkStaleSeconds) * time.Second
	if e.bleOffline && now.Sub(sampleTS) < staleDur {
		e.bleOffline = false
		if cfg.NotifyRecovery {
			pending = append(pending, Notification{
				Timestamp: now,
				Category:  CategoryLink,
				Severity:  SeverityRecovery,
				RuleKey:   "ble_restored",
				Title:     "✅ BLE Solar Link Restored",
				Body:      fmt.Sprintf("Live Renogy telemetry resumed at %s (Battery %d%% · %.2fV · Solar %dW).", now.In(e.loc).Format("3:04 PM"), t.BatterySOC, t.BatteryVoltage, t.PVPower),
				URL:       "/",
				Tag:       "renology-ble-link",
			})
		}
	}

	// 0. BMS Charge-FET Cutoff transition & warm-stall hint (e.g. cold internal
	// LiFePO4 BMS locking out charging, causing −0.6V body-diode drop at rest
	// and open-circuit Boost/Floating at 0W in daylight).
	if t.BatteryVoltage > 5.0 && t.IsLFP() {
		if t.BMSChargeCutoff {
			if !e.bmsCutoffActive && e.canFireLocked("bms_charge_cutoff", now) {
				e.bmsCutoffActive = true
				e.lastRuleFiredAt["bms_charge_cutoff"] = now
				effSOC, _ := t.EffectiveBatterySOC()
				reason := fallbackStr(t.BMSCutoffReason, "Internal LiFePO4 BMS opened its Charge MOSFET")
				body := fmt.Sprintf("%s. Holding estimated reserve at ~%d%% (pre-cutoff rest %.1fV; live terminal %.2fV · probe %d°C). Charging will resume automatically once cells warm up.",
					reason, effSOC, t.RestingAnchorV, t.BatteryVoltage, t.BatteryTemperatureC)
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryFreeze,
					Severity:  SeverityWarning,
					RuleKey:   "bms_charge_cutoff",
					Title:     fmt.Sprintf("❄️ BMS Charge Cutoff Active (~%d%% Held)", effSOC),
					Body:      body,
					URL:       "/",
					Tag:       "renology-freeze-guard",
				})
			} else if !e.bmsCutoffWarmStallSent && t.BMSCutoffSince != "" && t.BatteryTemperatureC >= 5 && e.canFireLocked("bms_cutoff_warm_stall", now) {
				if sinceTS, err := time.Parse(time.RFC3339, t.BMSCutoffSince); err == nil {
					if dur := now.Sub(sinceTS); dur >= 48*time.Hour {
						e.bmsCutoffActive = true
						e.bmsCutoffWarmStallSent = true
						e.lastRuleFiredAt["bms_cutoff_warm_stall"] = now
						effSOC, _ := t.EffectiveBatterySOC()
						durLabel := formatCutoffDuration(dur)
						pending = append(pending, Notification{
							Timestamp: now,
							Category:  CategoryFreeze,
							Severity:  SeverityWarning,
							RuleKey:   "bms_cutoff_warm_stall",
							Title:     fmt.Sprintf("⚠️ BMS Lockout Stalled (%s at %d°C)", durLabel, t.BatteryTemperatureC),
							Body:      fmt.Sprintf("170Ah LiFePO4 BMS has refused charge for %s despite battery probe reading %d°C (~%d%% held from %.1fV rest). Core cells may still be warming (21 kg thermal mass) or the BMS may need an on-site warm-up and disconnect reset.", durLabel, t.BatteryTemperatureC, effSOC, t.RestingAnchorV),
							URL:       "/",
							Tag:       "renology-freeze-guard",
						})
					}
				}
			}
		} else if e.bmsCutoffActive {
			e.bmsCutoffActive = false
			e.bmsCutoffWarmStallSent = false
			if cfg.NotifyRecovery && e.canFireLocked("bms_cutoff_cleared", now) {
				e.lastRuleFiredAt["bms_cutoff_cleared"] = now
				effSOC, _ := t.EffectiveBatterySOC()
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryFreeze,
					Severity:  SeverityRecovery,
					RuleKey:   "bms_cutoff_cleared",
					Title:     fmt.Sprintf("🛡️ BMS Charging Resumed (%.2fV)", t.BatteryVoltage),
					Body:      fmt.Sprintf("LiFePO4 BMS Charge MOSFET re-closed at %.2fV (~%d%% LFP · Solar %dW · Battery %d°C).", t.BatteryVoltage, effSOC, t.PVPower, t.BatteryTemperatureC),
					URL:       "/",
					Tag:       "renology-freeze-guard",
				})
			}
		}
	}

	// 0b. Rover LFP Controller Profile Health Guard (0xE002–0xE014):
	// Single non-banking warning if unsafe Temp Comp, Equalisation, or high Float is detected.
	if t.ControllerProfile != nil && t.IsLFP() {
		profCopy := *t.ControllerProfile
		status, warns := profCopy.EvaluateLFPHealth()
		if len(warns) > 0 {
			body := fmt.Sprintf("Rover %s (%s): %s.", fallbackStr(t.Model, "MPPT"), profCopy.BatteryType, strings.Join(warns, "; "))
			if (!e.roverProfileWarnActive || e.roverProfileWarnSig != body) && e.canFireLocked("rover_profile_warning", now) {
				e.roverProfileWarnActive = true
				e.roverProfileWarnSig = body
				e.lastRuleFiredAt["rover_profile_warning"] = now
				sev := SeverityWarning
				title := "⚠️ Rover LFP Profile Suboptimal"
				if status == "critical" {
					sev = SeverityCritical
					title = "🚨 Unsafe Rover LFP Configuration"
				}
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryFault,
					Severity:  sev,
					RuleKey:   "rover_profile_warning",
					Title:     title,
					Body:      body,
					URL:       "/",
					Tag:       "renology-rover-profile",
				})
			}
		} else if e.roverProfileWarnActive {
			e.roverProfileWarnActive = false
			e.roverProfileWarnSig = ""
			if cfg.NotifyRecovery && e.canFireLocked("rover_profile_optimal", now) {
				e.lastRuleFiredAt["rover_profile_optimal"] = now
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryFault,
					Severity:  SeverityRecovery,
					RuleKey:   "rover_profile_optimal",
					Title:     "🛡️ Rover LFP Profile Optimal",
					Body:      fmt.Sprintf("Rover %s (%s · Boost %.1fV/%dm · Float %.1fV · TempComp 0) verified safe for 170Ah LiFePO4.", fallbackStr(t.Model, "MPPT"), profCopy.BatteryType, profCopy.BoostV, profCopy.BoostDurationMin, profCopy.FloatV),
					URL:       "/",
					Tag:       "renology-rover-profile",
				})
			}
		}
	}

	// 1. Battery Low / Critical (triggers on EITHER true LiFePO4 pack voltage OR
	// controller SoC, with voltage + SoC recovery hysteresis so Rover's inflated
	// lead-acid % curve never masks a depleted LiFePO4 bank).
	// Suppressed while BMS Charge-FET Cutoff is active so −0.6V body-diode drops
	// and open-circuit 14.3V Boost rails never trigger false battery alerts.
	if t.BatteryVoltage > 5.0 && !t.BMSChargeCutoff {
		effSOC, isLFP := t.EffectiveBatterySOC()
		socLabel := fmt.Sprintf("%d%%", t.BatterySOC)
		if isLFP {
			socLabel = fmt.Sprintf("~%d%% LFP (Rover %d%%)", effSOC, t.BatterySOC)
		}
		// Voltage thresholds are primary for LiFePO4; keep Pct checks against Rover's
		// calibrated 0-100% scale so 12.8V (~15% LFP) warns instead of jumping straight
		// to critical, and 13.2V (~22% LFP) doesn't spuriously fire battery_low.
		isCrit := t.BatterySOC <= cfg.LowBatteryCritPct || (cfg.LowBatteryCritV > 0 && t.BatteryVoltage <= cfg.LowBatteryCritV)
		isWarn := t.BatterySOC <= cfg.LowBatteryWarnPct || (cfg.LowBatteryWarnV > 0 && t.BatteryVoltage <= cfg.LowBatteryWarnV)
		isRecovered := t.BatterySOC >= cfg.LowBatteryWarnPct+5 && (cfg.BatteryRecoveryV <= 0 || t.BatteryVoltage >= cfg.BatteryRecoveryV)
		// During active daytime charging tracked by LFPTracker, prevent small
		// 3–16W surface-charge voltage bumps (12.8V -> 13.2V) from flapping
		// "Battery Recovered" unless real Wh-bounded SOC actually recovered.
		if isLFP && t.BatterySOCSource == models.SOCSourceWhBoundedCharge {
			isRecovered = isRecovered && effSOC >= cfg.LowBatteryWarnPct+5
		}
		switch {
		case isCrit:
			if e.batteryState < 2 && e.canFireLocked("battery_critical", now) {
				e.batteryState = 2
				e.lastRuleFiredAt["battery_critical"] = now
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryBattery,
					Severity:  SeverityCritical,
					RuleKey:   "battery_critical",
					Title:     fmt.Sprintf("🪫 Critical Battery: %.2fV (%d%%)", t.BatteryVoltage, effSOC),
					Body:      fmt.Sprintf("170Ah LiFePO4 bank is critically low (%.2fV · %s · Solar %dW). Risk of BMS cutoff — reduce load immediately.", t.BatteryVoltage, socLabel, t.PVPower),
					URL:       "/",
					Tag:       "renology-battery-soc",
				})
			}
		case isWarn:
			if e.batteryState == 0 && e.canFireLocked("battery_low", now) {
				e.batteryState = 1
				e.lastRuleFiredAt["battery_low"] = now
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryBattery,
					Severity:  SeverityWarning,
					RuleKey:   "battery_low",
					Title:     fmt.Sprintf("🔋 Low Battery Warning: %.2fV (%d%%)", t.BatteryVoltage, effSOC),
					Body:      fmt.Sprintf("170Ah LiFePO4 bank dropped to %.2fV (%s · Solar %dW · %s).", t.BatteryVoltage, socLabel, t.PVPower, fallbackStr(t.ChargingStatus, "Standby")),
					URL:       "/",
					Tag:       "renology-battery-soc",
				})
			}
		case e.batteryState > 0 && isRecovered:
			e.batteryState = 0
			if cfg.NotifyRecovery && e.canFireLocked("battery_recovered", now) {
				e.lastRuleFiredAt["battery_recovered"] = now
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryBattery,
					Severity:  SeverityRecovery,
					RuleKey:   "battery_recovered",
					Title:     fmt.Sprintf("✅ Battery Recovered: %.2fV (%d%%)", t.BatteryVoltage, effSOC),
					Body:      fmt.Sprintf("170Ah LiFePO4 bank recharged to %.2fV (%s · Solar %dW).", t.BatteryVoltage, socLabel, t.PVPower),
					URL:       "/",
					Tag:       "renology-battery-soc",
				})
			}
		}
	}

	// 1b. Solar Harvest Anomaly: bright sun at the weather station (>= 250 W/m²)
	// sustained for >= 30 min while the series-wired array produces < 30W on a
	// non-full battery (< 13.4V) indicates wet leaves, snow, or winter shading.
	// Suppressed during BMS Charge Cutoff because 0W is caused by the cold BMS.
	if e.latestWeather != nil && e.latestWeather.Online && e.latestWeather.SolarRadWM2 != nil && !t.BMSChargeCutoff {
		rad := *e.latestWeather.SolarRadWM2
		if rad >= 250.0 && t.PVPower < 30 && t.BatteryVoltage > 5.0 && t.BatteryVoltage < 13.4 {
			if e.harvestAnomalySince.IsZero() {
				e.harvestAnomalySince = now
			}
			if !e.harvestAnomalyActive && now.Sub(e.harvestAnomalySince) >= 30*time.Minute && e.canFireLocked("solar_harvest_anomaly", now) {
				e.harvestAnomalyActive = true
				e.lastRuleFiredAt["solar_harvest_anomaly"] = now
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategorySolar,
					Severity:  SeverityWarning,
					RuleKey:   "solar_harvest_anomaly",
					Title:     fmt.Sprintf("🌥️ Low Solar Harvest: %dW in %.0f W/m² Sun", t.PVPower, rad),
					Body:      fmt.Sprintf("Weather station reports %.0f W/m² sunshine for 30+ min, but the solar array is only producing %dW (battery %.2fV). Check the series-wired panels for snow, wet leaves, or tree shading.", rad, t.PVPower, t.BatteryVoltage),
					URL:       "/",
					Tag:       "renology-harvest-anomaly",
				})
			}
		} else if rad < 150.0 || t.PVPower >= 40 || t.BatteryVoltage >= 13.4 {
			e.harvestAnomalySince = time.Time{}
			if e.harvestAnomalyActive {
				e.harvestAnomalyActive = false
				if cfg.NotifyRecovery && t.PVPower >= 40 && e.canFireLocked("solar_harvest_restored", now) {
					e.lastRuleFiredAt["solar_harvest_restored"] = now
					pending = append(pending, Notification{
						Timestamp: now,
						Category:  CategorySolar,
						Severity:  SeverityRecovery,
						RuleKey:   "solar_harvest_restored",
						Title:     fmt.Sprintf("☀️ Solar Harvest Restored: %dW", t.PVPower),
						Body:      fmt.Sprintf("Solar array output recovered to %dW (%.0f W/m² irradiance · battery %.2fV).", t.PVPower, rad, t.BatteryVoltage),
						URL:       "/",
						Tag:       "renology-harvest-anomaly",
					})
				}
			}
		}
	}

	// 2. LiFePO4 Freeze Guard with 2°C recovery hysteresis.
	// Require populated non-zero temperature telemetry so unattached/zeroed RTS
	// probes on real BLE frames do not falsely trigger critical 0°C freeze alarms.
	hasTempTelemetry := t.BatteryTemperatureC != 0 || t.ControllerTemperatureC != 0
	if hasTempTelemetry && t.BatteryVoltage > 5.0 {
		battTemp := t.BatteryTemperatureC
		activelyCharging := t.PVPower > 5 || t.BatteryCurrent > 0.2
		switch {
		case battTemp <= cfg.FreezeCritTempC:
			if e.freezeState < 2 && e.canFireLocked("freeze_critical", now) {
				e.freezeState = 2
				e.lastRuleFiredAt["freeze_critical"] = now
				body := fmt.Sprintf("Battery sensor reads %d°C (controller %d°C). Below safe 0°C LiFePO4 charging threshold.", battTemp, t.ControllerTemperatureC)
				if activelyCharging {
					body = fmt.Sprintf("Battery sensor reads %d°C while charging (%dW / %.1fA) — verify LiFePO4 low-temp cutoff immediately!", battTemp, t.PVPower, t.BatteryCurrent)
				}
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryFreeze,
					Severity:  SeverityCritical,
					RuleKey:   "freeze_critical",
					Title:     fmt.Sprintf("❄️ LiFePO4 Freeze Alert: %d°C", battTemp),
					Body:      body,
					URL:       "/",
					Tag:       "renology-freeze-guard",
				})
			}
		case battTemp <= cfg.FreezeWarnTempC:
			if e.freezeState == 0 && e.canFireLocked("freeze_warning", now) {
				e.freezeState = 1
				e.lastRuleFiredAt["freeze_warning"] = now
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryFreeze,
					Severity:  SeverityWarning,
					RuleKey:   "freeze_warning",
					Title:     fmt.Sprintf("🧊 Freeze Guard Warning: %d°C", battTemp),
					Body:      fmt.Sprintf("Battery temperature dropped to %d°C (controller %d°C), approaching 0°C LiFePO4 charging cutoff.", battTemp, t.ControllerTemperatureC),
					URL:       "/",
					Tag:       "renology-freeze-guard",
				})
			}
		case e.freezeState > 0 && battTemp >= cfg.FreezeWarnTempC+2:
			e.freezeState = 0
			if cfg.NotifyRecovery && e.canFireLocked("freeze_recovered", now) {
				e.lastRuleFiredAt["freeze_recovered"] = now
				pending = append(pending, Notification{
					Timestamp: now,
					Category:  CategoryFreeze,
					Severity:  SeverityRecovery,
					RuleKey:   "freeze_recovered",
					Title:     fmt.Sprintf("🛡️ Battery Freeze Safe: %d°C", battTemp),
					Body:      fmt.Sprintf("Battery temperature warmed back to %d°C (controller %d°C). Safe for normal LiFePO4 charging.", battTemp, t.ControllerTemperatureC),
					URL:       "/",
					Tag:       "renology-freeze-guard",
				})
			}
		}
	}

	// 3. Renogy Controller Fault Codes.
	if t.FaultCode != 0 {
		if t.FaultCode != e.activeFaultCode {
			e.activeFaultCode = t.FaultCode
			descs := t.FaultDescriptions
			if len(descs) == 0 {
				descs = renogy.DecodeFaultCode(t.FaultCode)
			}
			descText := fmt.Sprintf("Fault code 0x%X", t.FaultCode)
			if len(descs) > 0 {
				descText = strings.Join(descs, ", ")
			}
			pending = append(pending, Notification{
				Timestamp: now,
				Category:  CategoryFault,
				Severity:  SeverityCritical,
				RuleKey:   "fault_active",
				Title:     fmt.Sprintf("⚠️ Controller Fault (0x%X)", t.FaultCode),
				Body:      fmt.Sprintf("%s · Battery %d%% (%.2fV) · Controller %d°C.", descText, t.BatterySOC, t.BatteryVoltage, t.ControllerTemperatureC),
				URL:       "/",
				Tag:       "renology-controller-fault",
			})
		}
	} else if e.activeFaultCode != 0 {
		prevCode := e.activeFaultCode
		e.activeFaultCode = 0
		if cfg.NotifyRecovery {
			pending = append(pending, Notification{
				Timestamp: now,
				Category:  CategoryFault,
				Severity:  SeverityRecovery,
				RuleKey:   "fault_cleared",
				Title:     "✅ Controller Fault Cleared",
				Body:      fmt.Sprintf("Previous fault (0x%X) cleared. Controller healthy (%d%% · %.2fV).", prevCode, t.BatterySOC, t.BatteryVoltage),
				URL:       "/",
				Tag:       "renology-controller-fault",
			})
		}
	}
	e.mu.Unlock()

	emitted := make([]Notification, 0, len(pending))
	for _, n := range pending {
		emitted = append(emitted, e.emit(ctx, n))
	}
	if solarAlerts := e.CheckSolarSchedule(ctx); len(solarAlerts) > 0 {
		emitted = append(emitted, solarAlerts...)
	}
	return emitted
}

// CheckWatchdogs checks whether BLE telemetry or the Cottage Camera edge link
// has gone stale beyond configured thresholds.
func (e *Engine) CheckWatchdogs(ctx context.Context) []Notification {
	now := e.nowFunc().UTC()
	var pending []Notification

	e.mu.Lock()
	cfg := e.cfg
	if !cfg.Enabled {
		e.mu.Unlock()
		return nil
	}

	staleDur := time.Duration(cfg.LinkStaleSeconds) * time.Second
	if !e.lastFreshTelemetryAt.IsZero() && !e.bleOffline && now.Sub(e.lastFreshTelemetryAt) >= staleDur {
		e.bleOffline = true
		age := now.Sub(e.lastFreshTelemetryAt).Round(time.Second)
		pending = append(pending, Notification{
			Timestamp: now,
			Category:  CategoryLink,
			Severity:  SeverityCritical,
			RuleKey:   "ble_offline",
			Title:     "📡 BLE Solar Link Offline",
			Body:      fmt.Sprintf("No fresh Renogy telemetry for %s (last reading %s). Check Surface Go 2 or BT-1 module.", formatShortDuration(age), e.lastFreshTelemetryAt.In(e.loc).Format("3:04 PM")),
			URL:       "/",
			Tag:       "renology-ble-link",
		})
	}

	camDur := time.Duration(cfg.CameraOfflineSeconds) * time.Second
	if !e.lastCameraSeenAt.IsZero() && !e.cameraOffline && now.Sub(e.lastCameraSeenAt) >= camDur {
		e.cameraOffline = true
		age := now.Sub(e.lastCameraSeenAt).Round(time.Second)
		pending = append(pending, Notification{
			Timestamp: now,
			Category:  CategoryLink,
			Severity:  SeverityWarning,
			RuleKey:   "camera_offline",
			Title:     "📹 Cottage Camera Offline",
			Body:      fmt.Sprintf("Edge camera worker has not checked in for %s (last heartbeat %s).", formatShortDuration(age), e.lastCameraSeenAt.In(e.loc).Format("3:04 PM")),
			URL:       "/",
			Tag:       "renology-camera-link",
		})
	}
	e.mu.Unlock()

	emitted := make([]Notification, 0, len(pending))
	for _, n := range pending {
		emitted = append(emitted, e.emit(ctx, n))
	}
	return emitted
}

// SendTestNotification creates a test notification entry in the web centre and
// delivers Web Push either to a single endpoint (when endpoint is non-empty and
// broadcast is false) or across all subscribed devices (when broadcast is true).
func (e *Engine) SendTestNotification(ctx context.Context, endpoint string, broadcast bool) (Notification, PushDeliveryResult, error) {
	now := e.nowFunc().UTC()
	n := Notification{
		ID:        generateNotificationID(now, "test"),
		Timestamp: now,
		Category:  CategoryTest,
		Severity:  SeverityInfo,
		RuleKey:   "test_alert",
		Title:     "⚡ Renology Alerts Active!",
		Body:      fmt.Sprintf("Web & Chrome App push alerts verified at %s. You'll be notified on sunup, sundown, daily stats, low battery, freeze guard, faults, and link loss.", now.In(e.loc).Format("3:04 PM")),
		URL:       "/",
		Tag:       "renology-test",
	}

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

func (e *Engine) canFireLocked(ruleKey string, now time.Time) bool {
	if last, ok := e.lastRuleFiredAt[ruleKey]; ok && now.Sub(last) < minRuleRefireCooldown {
		return false
	}
	return true
}

func (e *Engine) emit(ctx context.Context, n Notification) Notification {
	if n.Timestamp.IsZero() {
		n.Timestamp = e.nowFunc().UTC()
	}
	if n.ID == "" {
		n.ID = generateNotificationID(n.Timestamp, n.RuleKey)
	}
	if n.URL == "" {
		n.URL = "/"
	}
	if err := e.store.SaveNotification(ctx, n); err != nil {
		log.Printf("[Notifications] Failed to save notification %s: %v", n.ID, err)
	}

	payload := e.buildPushPayload(n)
	dispatch := func() {
		pushCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := BroadcastPush(pushCtx, e.store, payload, e.vapidSubject, e.sender)
		if err != nil {
			log.Printf("[Notifications] Web Push broadcast error (%s): %v", n.RuleKey, err)
			return
		}
		if res.Total > 0 {
			n.PushSent = res.Sent
			n.PushTotal = res.Total
			_ = e.store.SaveNotification(pushCtx, n)
			log.Printf("[Notifications] Dispatched %s (%s) -> push %d/%d", n.RuleKey, n.Severity, res.Sent, res.Total)
		}
	}

	if e.syncPush {
		dispatch()
	} else {
		e.pushWG.Add(1)
		go func() {
			defer e.pushWG.Done()
			dispatch()
		}()
	}

	return n
}

func (e *Engine) buildPushPayload(n Notification) PushPayload {
	targetURL := n.URL
	if targetURL == "" || targetURL == "/" {
		targetURL = e.dashboardURL + "/?alerts=1"
	} else if strings.HasPrefix(targetURL, "/") {
		targetURL = e.dashboardURL + targetURL
	}
	return PushPayload{
		ID:        n.ID,
		Title:     n.Title,
		Body:      n.Body,
		URL:       targetURL,
		Icon:      "/icon-192.png",
		Badge:     "/icon-192.png",
		Tag:       n.Tag,
		Category:  n.Category,
		Severity:  n.Severity,
		Timestamp: n.Timestamp,
	}
}

func generateNotificationID(t time.Time, ruleKey string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	cleanRule := strings.ReplaceAll(strings.TrimSpace(ruleKey), "_", "-")
	if cleanRule == "" {
		cleanRule = "alert"
	}
	return fmt.Sprintf("ntf_%s_%s_%s", t.UTC().Format("20060102T150405"), cleanRule, hex.EncodeToString(b))
}

func formatShortDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	mins := int(d.Minutes())
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	hrs := mins / 60
	rem := mins % 60
	if rem == 0 {
		return fmt.Sprintf("%dh", hrs)
	}
	return fmt.Sprintf("%dh %dm", hrs, rem)
}

func formatCutoffDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	hrs := int(d.Hours())
	if hrs < 24 {
		return fmt.Sprintf("%dh", hrs)
	}
	days := hrs / 24
	remH := hrs % 24
	if remH == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd %dh", days, remH)
}

func fallbackStr(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
