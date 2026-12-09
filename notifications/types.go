package notifications

import (
	"context"
	"database/sql"
	"log"
	"sort"
	"strings"
	"time"
)

const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
	SeverityRecovery = "recovery"

	CategoryBattery = "battery"
	CategoryFreeze  = "freeze"
	CategoryFault   = "fault"
	CategoryLink    = "link"
	CategorySolar   = "solar"
	CategoryTest    = "test"

	DefaultVAPIDSubject = "mailto:frank@sfle.ca"
	DefaultDashboardURL = "https://solar.sfle.ca"

	// Alerts keep only the latest entry per logical topic within a rolling
	// recency window so notifications never bank up over days.
	MaxStoredAlerts   = 10
	MaxAlertAge       = 24 * time.Hour
	MaxActiveAlertAge = 48 * time.Hour
)

// Notification represents a single web-interface and/or Web Push alert event.
type Notification struct {
	ID           string    `json:"id" firestore:"id"`
	Timestamp    time.Time `json:"timestamp" firestore:"timestamp"`
	Category     string    `json:"category" firestore:"category"`
	Severity     string    `json:"severity" firestore:"severity"`
	RuleKey      string    `json:"rule_key" firestore:"rule_key"`
	Title        string    `json:"title" firestore:"title"`
	Body         string    `json:"body" firestore:"body"`
	URL          string    `json:"url,omitempty" firestore:"url,omitempty"`
	Tag          string    `json:"tag,omitempty" firestore:"tag,omitempty"`
	Acknowledged bool      `json:"acknowledged" firestore:"acknowledged"`
	PushSent     int       `json:"push_sent" firestore:"push_sent"`
	PushTotal    int       `json:"push_total" firestore:"push_total"`
}

// VAPIDKeys holds the ECDSA P-256 keypair used to sign RFC 8291 Web Push messages.
type VAPIDKeys struct {
	PublicKey  string    `json:"public_key" firestore:"public_key"`
	PrivateKey string    `json:"private_key" firestore:"private_key"`
	Subject    string    `json:"subject" firestore:"subject"`
	CreatedAt  time.Time `json:"created_at" firestore:"created_at"`
}

// PushSubscription represents a subscribed browser or installed Chrome App device.
type PushSubscription struct {
	ID          string    `json:"id" firestore:"id"`
	Endpoint    string    `json:"endpoint" firestore:"endpoint"`
	P256DH      string    `json:"p256dh" firestore:"p256dh"`
	Auth        string    `json:"auth" firestore:"auth"`
	DeviceLabel string    `json:"device_label" firestore:"device_label"`
	CreatedAt   time.Time `json:"created_at" firestore:"created_at"`
	UpdatedAt   time.Time `json:"updated_at" firestore:"updated_at"`
}

// PushPayload is the JSON payload delivered to the Service Worker (web/static/sw.js).
type PushPayload struct {
	ID        string    `json:"id,omitempty"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	URL       string    `json:"url"`
	Icon      string    `json:"icon,omitempty"`
	Badge     string    `json:"badge,omitempty"`
	Tag       string    `json:"tag,omitempty"`
	Category  string    `json:"category,omitempty"`
	Severity  string    `json:"severity,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// PushDeliveryResult summarises a Web Push send attempt across one or more devices.
type PushDeliveryResult struct {
	Total   int `json:"total"`
	Sent    int `json:"sent"`
	Removed int `json:"removed"`
	Failed  int `json:"failed"`
}

// AlertConfig defines thresholds and toggle settings for power, battery, freeze,
// fault, link health, and daily solar schedule alerts.
type AlertConfig struct {
	Enabled                 bool      `json:"enabled" firestore:"enabled"`
	LowBatteryWarnPct       int       `json:"low_battery_warn_pct" firestore:"low_battery_warn_pct"`
	LowBatteryCritPct       int       `json:"low_battery_crit_pct" firestore:"low_battery_crit_pct"`
	LowBatteryWarnV         float64   `json:"low_battery_warn_v" firestore:"low_battery_warn_v"`
	LowBatteryCritV         float64   `json:"low_battery_crit_v" firestore:"low_battery_crit_v"`
	BatteryRecoveryV        float64   `json:"battery_recovery_v" firestore:"battery_recovery_v"`
	FreezeWarnTempC         int       `json:"freeze_warn_temp_c" firestore:"freeze_warn_temp_c"`
	FreezeCritTempC         int       `json:"freeze_crit_temp_c" firestore:"freeze_crit_temp_c"`
	LinkStaleSeconds        int       `json:"link_stale_seconds" firestore:"link_stale_seconds"`
	CameraOfflineSeconds    int       `json:"camera_offline_seconds" firestore:"camera_offline_seconds"`
	NotifyRecovery          bool      `json:"notify_recovery" firestore:"notify_recovery"`
	SunupEnabled            bool      `json:"sunup_enabled" firestore:"sunup_enabled"`
	SundownEnabled          bool      `json:"sundown_enabled" firestore:"sundown_enabled"`
	DailySummaryEnabled     bool      `json:"daily_summary_enabled" firestore:"daily_summary_enabled"`
	DailySummaryHour        int       `json:"daily_summary_hour" firestore:"daily_summary_hour"`
	SolarScheduleConfigured bool      `json:"solar_schedule_configured,omitempty" firestore:"solar_schedule_configured,omitempty"`
	UpdatedAt               time.Time `json:"updated_at,omitempty" firestore:"updated_at,omitempty"`
}

// SolarScheduleInfo describes today's astronomical sunup/sundown and end-of-day
// summary schedule for Dorset, Ontario along with delivery status.
type SolarScheduleInfo struct {
	Location         string `json:"location"`
	Date             string `json:"date"`
	SunriseTime      string `json:"sunrise_time"`
	SunsetTime       string `json:"sunset_time"`
	DayLength        string `json:"day_length"`
	SummaryTime      string `json:"summary_time"`
	SunupSentToday   bool   `json:"sunup_sent_today"`
	SundownSentToday bool   `json:"sundown_sent_today"`
	SummarySentToday bool   `json:"summary_sent_today"`
}

// WeatherContext captures live EasyWeather readings used to enrich sunup,
// sundown, and end-of-day summary notifications.
type WeatherContext struct {
	Online          bool
	OutdoorTempC    *float64
	OutdoorHumidity *float64
	IndoorTempC     *float64
	IndoorHumidity  *float64
	SolarRadWM2     *float64
	DailyRainMM     *float64
}

// DefaultAlertConfig returns conservative defaults tuned for a 170Ah LiFePO4 off-grid bank.
func DefaultAlertConfig() AlertConfig {
	return AlertConfig{
		Enabled:                 true,
		LowBatteryWarnPct:       30,
		LowBatteryCritPct:       20,
		LowBatteryWarnV:         12.8,
		LowBatteryCritV:         12.4,
		BatteryRecoveryV:        13.2,
		FreezeWarnTempC:         2,
		FreezeCritTempC:         0,
		LinkStaleSeconds:        180, // 3 minutes
		CameraOfflineSeconds:    300, // 5 minutes
		NotifyRecovery:          true,
		SunupEnabled:            true,
		SundownEnabled:          true,
		DailySummaryEnabled:     true,
		DailySummaryHour:        21, // 9:00 PM America/Toronto
		SolarScheduleConfigured: true,
	}
}

// Sanitize clamps AlertConfig thresholds into safe operational bounds.
func (c AlertConfig) Sanitize() AlertConfig {
	def := DefaultAlertConfig()
	if !c.SolarScheduleConfigured && c.DailySummaryHour == 0 {
		// Upgrade legacy stored configs created before solar schedule alerts existed.
		c.SunupEnabled = def.SunupEnabled
		c.SundownEnabled = def.SundownEnabled
		c.DailySummaryEnabled = def.DailySummaryEnabled
		c.DailySummaryHour = def.DailySummaryHour
		c.SolarScheduleConfigured = true
	}
	if c.LowBatteryWarnPct < 10 || c.LowBatteryWarnPct > 80 {
		c.LowBatteryWarnPct = def.LowBatteryWarnPct
	}
	if c.LowBatteryCritPct < 5 || c.LowBatteryCritPct > 70 {
		c.LowBatteryCritPct = def.LowBatteryCritPct
	}
	if c.LowBatteryCritPct >= c.LowBatteryWarnPct {
		c.LowBatteryCritPct = c.LowBatteryWarnPct - 5
		if c.LowBatteryCritPct < 5 {
			c.LowBatteryCritPct = 5
		}
	}
	if c.LowBatteryWarnV < 11.8 || c.LowBatteryWarnV > 13.4 {
		c.LowBatteryWarnV = def.LowBatteryWarnV
	}
	if c.LowBatteryCritV < 11.0 || c.LowBatteryCritV > 13.1 {
		c.LowBatteryCritV = def.LowBatteryCritV
	}
	if c.LowBatteryCritV >= c.LowBatteryWarnV {
		c.LowBatteryCritV = c.LowBatteryWarnV - 0.3
	}
	if c.BatteryRecoveryV <= c.LowBatteryWarnV || c.BatteryRecoveryV > 14.2 {
		c.BatteryRecoveryV = def.BatteryRecoveryV
		if c.BatteryRecoveryV <= c.LowBatteryWarnV {
			c.BatteryRecoveryV = c.LowBatteryWarnV + 0.4
		}
	}
	if c.FreezeWarnTempC < -10 || c.FreezeWarnTempC > 15 {
		c.FreezeWarnTempC = def.FreezeWarnTempC
	}
	if c.FreezeCritTempC < -20 || c.FreezeCritTempC > 10 {
		c.FreezeCritTempC = def.FreezeCritTempC
	}
	if c.FreezeCritTempC > c.FreezeWarnTempC {
		c.FreezeCritTempC = c.FreezeWarnTempC
	}
	if c.LinkStaleSeconds < 60 || c.LinkStaleSeconds > 3600 {
		c.LinkStaleSeconds = def.LinkStaleSeconds
	}
	if c.CameraOfflineSeconds < 90 || c.CameraOfflineSeconds > 7200 {
		c.CameraOfflineSeconds = def.CameraOfflineSeconds
	}
	if c.DailySummaryHour < 17 || c.DailySummaryHour > 23 {
		c.DailySummaryHour = def.DailySummaryHour
	}
	c.SolarScheduleConfigured = true
	return c
}

// Store persists VAPID keys, Web Push subscriptions, notification history, and alert config.
type Store interface {
	GetVAPIDKeys(ctx context.Context) (*VAPIDKeys, error)
	SaveVAPIDKeys(ctx context.Context, keys VAPIDKeys) error

	SaveSubscription(ctx context.Context, sub PushSubscription) error
	GetSubscription(ctx context.Context, id string) (*PushSubscription, error)
	DeleteSubscription(ctx context.Context, id string) error
	ListSubscriptions(ctx context.Context) ([]PushSubscription, error)

	SaveNotification(ctx context.Context, n Notification) error
	ListNotifications(ctx context.Context, limit int) ([]Notification, error)
	PruneNotifications(ctx context.Context, now time.Time) error
	AcknowledgeNotification(ctx context.Context, id string) error
	AcknowledgeAll(ctx context.Context) error

	GetAlertConfig(ctx context.Context) (AlertConfig, error)
	SaveAlertConfig(ctx context.Context, cfg AlertConfig) error

	// ClaimDailySolarEvent atomically claims a once-per-day solar event
	// (e.g. "2026-11-30", "sunup") across concurrent Cloud Run instances.
	// Returns true only for the single winner that should dispatch the alert.
	ClaimDailySolarEvent(ctx context.Context, date, eventType string) (bool, error)

	// HasDailySolarEvent reports whether a daily solar event was already claimed
	// for date so restart hydration stays accurate even after newer solar alerts
	// replace earlier ones in the notifications feed.
	HasDailySolarEvent(ctx context.Context, date, eventType string) (bool, error)

	BackendName() string
	Close() error
}

// CanonicalAlertSlot maps a notification's tag and rule key onto a stable
// replacement slot so newer alerts for the same topic supersede older ones
// instead of banking up over time. Legacy date- or timestamp-suffixed tags are
// normalised onto their canonical slot so pre-existing backlogs compact cleanly.
func CanonicalAlertSlot(tag, ruleKey string) string {
	rk := strings.TrimSpace(ruleKey)
	t := strings.TrimSpace(tag)

	switch rk {
	case "sunup", "sundown", "daily_summary", "daily_summary_preview":
		return "renology-solar-daily"
	case "test_alert":
		return "renology-test"
	}

	switch {
	case strings.HasPrefix(t, "renology-sunup-"),
		strings.HasPrefix(t, "renology-sundown-"),
		strings.HasPrefix(t, "renology-daily-summary-"),
		strings.HasPrefix(t, "renology-daily-preview-"):
		return "renology-solar-daily"
	case strings.HasPrefix(t, "renology-test-"):
		return "renology-test"
	}

	if t != "" {
		return t
	}
	if rk != "" {
		return "rule:" + rk
	}
	return "renology-alert"
}

// IsNotificationExpired reports whether n has aged past Renology's rolling
// recency window relative to now. Routine/recovery alerts age out after 24h;
// active warning/critical alerts stay visible for up to 48h unless superseded
// earlier by a recovery or newer status in the same slot.
func IsNotificationExpired(n Notification, now time.Time) bool {
	if now.IsZero() || n.Timestamp.IsZero() {
		return false
	}
	age := now.Sub(n.Timestamp)
	if age <= 0 {
		return false
	}
	limit := MaxAlertAge
	if n.Severity == SeverityWarning || n.Severity == SeverityCritical {
		limit = MaxActiveAlertAge
	}
	return age > limit
}

// CompactNotifications deduplicates alerts to at most one latest notification
// per canonical topic slot, drops entries older than the rolling recency window,
// and caps the surviving list at maxKeep (default MaxStoredAlerts). When keepID
// is non-empty, it wins timestamp ties within the same slot.
func CompactNotifications(items []Notification, now time.Time, keepID string, maxKeep int) ([]Notification, []string) {
	if len(items) == 0 {
		return nil, nil
	}
	if maxKeep <= 0 || maxKeep > MaxStoredAlerts {
		maxKeep = MaxStoredAlerts
	}

	sorted := make([]Notification, len(items))
	copy(sorted, items)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].Timestamp.Equal(sorted[j].Timestamp) {
			return sorted[i].Timestamp.After(sorted[j].Timestamp)
		}
		if keepID != "" {
			if sorted[i].ID == keepID && sorted[j].ID != keepID {
				return true
			}
			if sorted[j].ID == keepID && sorted[i].ID != keepID {
				return false
			}
		}
		return sorted[i].ID > sorted[j].ID
	})

	refNow := now
	if !sorted[0].Timestamp.IsZero() && sorted[0].Timestamp.After(refNow) {
		refNow = sorted[0].Timestamp
	}

	seenSlots := make(map[string]bool, len(sorted))
	kept := make([]Notification, 0, min(len(sorted), maxKeep))
	var deleteIDs []string

	for _, n := range sorted {
		slot := CanonicalAlertSlot(n.Tag, n.RuleKey)
		if seenSlots[slot] {
			deleteIDs = append(deleteIDs, n.ID)
			continue
		}
		// Mark the slot seen before checking expiry so an older superseded warning
		// can never resurface after a newer recovery alert ages out.
		seenSlots[slot] = true
		if IsNotificationExpired(n, refNow) || len(kept) >= maxKeep {
			deleteIDs = append(deleteIDs, n.ID)
			continue
		}
		kept = append(kept, n)
	}
	return kept, deleteIDs
}

// StoreOptions configures how OpenStore picks Firestore vs SQLite vs Memory.
type StoreOptions struct {
	FirestoreProject  string
	FirestoreDatabase string
	SQLiteDB          *sql.DB
}

// OpenStore selects Cloud Firestore when FirestoreProject is configured and
// reachable, falling back cleanly to local SQLite (renology.db) or in-memory storage.
func OpenStore(ctx context.Context, opts StoreOptions) Store {
	project := strings.TrimSpace(opts.FirestoreProject)
	if project != "" {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		fs, err := NewFirestoreStore(probeCtx, project, strings.TrimSpace(opts.FirestoreDatabase))
		if err == nil {
			if pingErr := fs.Ping(probeCtx); pingErr == nil {
				cancel()
				log.Printf("[Notifications] Using Cloud Firestore persistence (project=%s)", project)
				return fs
			} else {
				_ = fs.Close()
				log.Printf("[Notifications] Firestore unavailable for project %s (%v); falling back to local storage", project, pingErr)
			}
		} else {
			log.Printf("[Notifications] Firestore init failed for project %s (%v); falling back to local storage", project, err)
		}
		cancel()
	}

	if opts.SQLiteDB != nil {
		sq, err := NewSQLiteStore(opts.SQLiteDB)
		if err == nil {
			log.Printf("[Notifications] Using local SQLite persistence")
			return sq
		}
		log.Printf("[Notifications] SQLite store init failed (%v); falling back to memory store", err)
	}

	return NewMemoryStore()
}
