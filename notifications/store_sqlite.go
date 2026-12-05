package notifications

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"renology/models"
)

const sqliteNotificationSchema = `
CREATE TABLE IF NOT EXISTS notification_kv (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS push_subscriptions (
    id TEXT PRIMARY KEY,
    endpoint TEXT NOT NULL,
    p256dh TEXT NOT NULL,
    auth TEXT NOT NULL,
    device_label TEXT,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS notifications (
    id TEXT PRIMARY KEY,
    timestamp DATETIME NOT NULL,
    category TEXT NOT NULL,
    severity TEXT NOT NULL,
    rule_key TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    url TEXT,
    tag TEXT,
    acknowledged BOOLEAN NOT NULL DEFAULT 0,
    push_sent INTEGER NOT NULL DEFAULT 0,
    push_total INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_notifications_ts ON notifications(timestamp DESC);

CREATE TABLE IF NOT EXISTS solar_event_claims (
    claim_key TEXT PRIMARY KEY,
    claimed_at DATETIME NOT NULL
);
`

const (
	kvVAPIDKey          = "webpush_vapid"
	kvAlertConfigKey    = "alert_config"
	kvPanelScanKey      = "panel_scan"
	kvPanelScanImageKey = "panel_scan_image_b64"
	kvSolarWindowsKey   = "solar_windows"
)

// SQLiteStore stores notifications, VAPID keys, and push subscriptions inside the shared renology.db.
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLiteStore creates notification tables on db and returns a SQLiteStore.
func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errors.New("nil sqlite db")
	}
	if _, err := db.Exec(sqliteNotificationSchema); err != nil {
		return nil, fmt.Errorf("init notification sqlite schema: %w", err)
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) BackendName() string { return "sqlite" }

// Close is a no-op because the underlying *sql.DB is owned by storage.Storage.
func (s *SQLiteStore) Close() error { return nil }

func (s *SQLiteStore) GetVAPIDKeys(ctx context.Context) (*VAPIDKeys, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM notification_kv WHERE key = ?`, kvVAPIDKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys VAPIDKeys
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil, err
	}
	return &keys, nil
}

func (s *SQLiteStore) SaveVAPIDKeys(ctx context.Context, keys VAPIDKeys) error {
	raw, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO notification_kv (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		kvVAPIDKey, string(raw), time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *SQLiteStore) SaveSubscription(ctx context.Context, sub PushSubscription) error {
	now := time.Now().UTC()
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = now
	}
	sub.UpdatedAt = now
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO push_subscriptions (id, endpoint, p256dh, auth, device_label, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   endpoint = excluded.endpoint,
		   p256dh = excluded.p256dh,
		   auth = excluded.auth,
		   device_label = excluded.device_label,
		   updated_at = excluded.updated_at`,
		sub.ID, sub.Endpoint, sub.P256DH, sub.Auth, sub.DeviceLabel,
		sub.CreatedAt.Format(time.RFC3339Nano), sub.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (s *SQLiteStore) GetSubscription(ctx context.Context, id string) (*PushSubscription, error) {
	var (
		sub        PushSubscription
		createdStr string
		updatedStr string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, endpoint, p256dh, auth, COALESCE(device_label, ''), created_at, updated_at
		 FROM push_subscriptions WHERE id = ?`, id,
	).Scan(&sub.ID, &sub.Endpoint, &sub.P256DH, &sub.Auth, &sub.DeviceLabel, &createdStr, &updatedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sub.CreatedAt = parseSQLiteTime(createdStr)
	sub.UpdatedAt = parseSQLiteTime(updatedStr)
	return &sub, nil
}

func (s *SQLiteStore) DeleteSubscription(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) ListSubscriptions(ctx context.Context) ([]PushSubscription, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, endpoint, p256dh, auth, COALESCE(device_label, ''), created_at, updated_at
		 FROM push_subscriptions ORDER BY updated_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PushSubscription
	for rows.Next() {
		var (
			sub        PushSubscription
			createdStr string
			updatedStr string
		)
		if err := rows.Scan(&sub.ID, &sub.Endpoint, &sub.P256DH, &sub.Auth, &sub.DeviceLabel, &createdStr, &updatedStr); err != nil {
			return nil, err
		}
		sub.CreatedAt = parseSQLiteTime(createdStr)
		sub.UpdatedAt = parseSQLiteTime(updatedStr)
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) SaveNotification(ctx context.Context, n Notification) error {
	if n.Timestamp.IsZero() {
		n.Timestamp = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO notifications (id, timestamp, category, severity, rule_key, title, body, url, tag, acknowledged, push_sent, push_total)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   timestamp = excluded.timestamp,
		   category = excluded.category,
		   severity = excluded.severity,
		   rule_key = excluded.rule_key,
		   title = excluded.title,
		   body = excluded.body,
		   url = excluded.url,
		   tag = excluded.tag,
		   acknowledged = excluded.acknowledged,
		   push_sent = excluded.push_sent,
		   push_total = excluded.push_total`,
		n.ID, n.Timestamp.UTC().Format(time.RFC3339Nano), n.Category, n.Severity, n.RuleKey,
		n.Title, n.Body, n.URL, n.Tag, n.Acknowledged, n.PushSent, n.PushTotal,
	)
	if err != nil {
		return err
	}

	// Replace superseded topic alerts and prune aged/overflow rows for eMMC longevity.
	return s.pruneNotifications(ctx, n.Timestamp, n.ID)
}

func (s *SQLiteStore) ListNotifications(ctx context.Context, limit int) ([]Notification, error) {
	if limit <= 0 || limit > MaxStoredAlerts {
		limit = MaxStoredAlerts
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, timestamp, category, severity, rule_key, title, body,
		        COALESCE(url, ''), COALESCE(tag, ''), acknowledged, push_sent, push_total
		 FROM notifications ORDER BY timestamp DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Notification
	for rows.Next() {
		var (
			n     Notification
			tsStr string
		)
		if err := rows.Scan(
			&n.ID, &tsStr, &n.Category, &n.Severity, &n.RuleKey,
			&n.Title, &n.Body, &n.URL, &n.Tag, &n.Acknowledged, &n.PushSent, &n.PushTotal,
		); err != nil {
			return nil, err
		}
		n.Timestamp = parseSQLiteTime(tsStr)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) PruneNotifications(ctx context.Context, now time.Time) error {
	return s.pruneNotifications(ctx, now, "")
}

func (s *SQLiteStore) pruneNotifications(ctx context.Context, refNow time.Time, keepID string) error {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, timestamp, category, severity, rule_key, title, body,
		        COALESCE(url, ''), COALESCE(tag, ''), acknowledged, push_sent, push_total
		 FROM notifications ORDER BY timestamp DESC`,
	)
	if err != nil {
		return err
	}

	var all []Notification
	for rows.Next() {
		var (
			n     Notification
			tsStr string
		)
		if err := rows.Scan(
			&n.ID, &tsStr, &n.Category, &n.Severity, &n.RuleKey,
			&n.Title, &n.Body, &n.URL, &n.Tag, &n.Acknowledged, &n.PushSent, &n.PushTotal,
		); err != nil {
			rows.Close()
			return err
		}
		n.Timestamp = parseSQLiteTime(tsStr)
		all = append(all, n)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	_, deleteIDs := CompactNotifications(all, refNow, keepID, MaxStoredAlerts)
	if len(deleteIDs) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `DELETE FROM notifications WHERE id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, id := range deleteIDs {
		if _, err := stmt.ExecContext(ctx, id); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = stmt.Close()
	return tx.Commit()
}

func (s *SQLiteStore) AcknowledgeNotification(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notifications SET acknowledged = 1 WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) AcknowledgeAll(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notifications SET acknowledged = 1 WHERE acknowledged = 0`)
	return err
}

func (s *SQLiteStore) GetAlertConfig(ctx context.Context) (AlertConfig, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM notification_kv WHERE key = ?`, kvAlertConfigKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultAlertConfig(), nil
	}
	if err != nil {
		return DefaultAlertConfig(), err
	}
	var cfg AlertConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultAlertConfig(), nil
	}
	return cfg.Sanitize(), nil
}

func (s *SQLiteStore) SaveAlertConfig(ctx context.Context, cfg AlertConfig) error {
	cfg = cfg.Sanitize()
	cfg.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO notification_kv (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		kvAlertConfigKey, string(raw), cfg.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (s *SQLiteStore) ClaimDailySolarEvent(ctx context.Context, date, eventType string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO solar_event_claims (claim_key, claimed_at) VALUES (?, ?)`,
		date+":"+eventType, time.Now().UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func (s *SQLiteStore) HasDailySolarEvent(ctx context.Context, date, eventType string) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM solar_event_claims WHERE claim_key = ?`,
		date+":"+eventType,
	).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteStore) GetPanelScan(ctx context.Context) (*models.PanelScanReport, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM notification_kv WHERE key = ?`, kvPanelScanKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rep models.PanelScanReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

func (s *SQLiteStore) SavePanelScan(ctx context.Context, report models.PanelScanReport) error {
	report.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO notification_kv (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		kvPanelScanKey, string(raw), report.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (s *SQLiteStore) GetPanelScanImage(ctx context.Context) ([]byte, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM notification_kv WHERE key = ?`, kvPanelScanImageKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(raw)
}

func (s *SQLiteStore) SavePanelScanImage(ctx context.Context, jpg []byte) error {
	b64 := base64.StdEncoding.EncodeToString(jpg)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO notification_kv (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		kvPanelScanImageKey, b64, time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (s *SQLiteStore) GetSolarWindows(ctx context.Context) (*models.SolarWindowsResponse, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM notification_kv WHERE key = ?`, kvSolarWindowsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var w models.SolarWindowsResponse
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		return nil, err
	}
	return &w, nil
}

func (s *SQLiteStore) SaveSolarWindows(ctx context.Context, w models.SolarWindowsResponse) error {
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO notification_kv (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		kvSolarWindowsKey, string(raw), time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

func parseSQLiteTime(raw string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return time.Time{}
}
