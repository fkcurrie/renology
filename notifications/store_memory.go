package notifications

import (
	"context"
	"sort"
	"sync"
	"time"

	"renology/models"
)

// MemoryStore is an in-memory Store used in unit tests and ephemeral environments.
type MemoryStore struct {
	mu             sync.RWMutex
	vapid          *VAPIDKeys
	subscriptions  map[string]PushSubscription
	notifications  []Notification
	config         AlertConfig
	solarClaims    map[string]bool
	panelScan      *models.PanelScanReport
	panelScanImage []byte
	solarWindows   *models.SolarWindowsResponse
}

// NewMemoryStore creates an empty thread-safe MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		subscriptions: make(map[string]PushSubscription),
		config:        DefaultAlertConfig(),
		solarClaims:   make(map[string]bool),
	}
}

func (m *MemoryStore) BackendName() string { return "memory" }
func (m *MemoryStore) Close() error        { return nil }

func (m *MemoryStore) GetVAPIDKeys(_ context.Context) (*VAPIDKeys, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.vapid == nil {
		return nil, nil
	}
	cp := *m.vapid
	return &cp, nil
}

func (m *MemoryStore) SaveVAPIDKeys(_ context.Context, keys VAPIDKeys) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := keys
	m.vapid = &cp
	return nil
}

func (m *MemoryStore) SaveSubscription(_ context.Context, sub PushSubscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if existing, ok := m.subscriptions[sub.ID]; ok && !existing.CreatedAt.IsZero() {
		sub.CreatedAt = existing.CreatedAt
	} else if sub.CreatedAt.IsZero() {
		sub.CreatedAt = now
	}
	sub.UpdatedAt = now
	m.subscriptions[sub.ID] = sub
	return nil
}

func (m *MemoryStore) GetSubscription(_ context.Context, id string) (*PushSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sub, ok := m.subscriptions[id]
	if !ok {
		return nil, nil
	}
	cp := sub
	return &cp, nil
}

func (m *MemoryStore) DeleteSubscription(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.subscriptions, id)
	return nil
}

func (m *MemoryStore) ListSubscriptions(_ context.Context) ([]PushSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PushSubscription, 0, len(m.subscriptions))
	for _, s := range m.subscriptions {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func (m *MemoryStore) SaveNotification(_ context.Context, n Notification) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n.Timestamp.IsZero() {
		n.Timestamp = time.Now().UTC()
	}
	replaced := false
	for i := range m.notifications {
		if m.notifications[i].ID == n.ID {
			m.notifications[i] = n
			replaced = true
			break
		}
	}
	if !replaced {
		m.notifications = append(m.notifications, n)
	}
	m.notifications, _ = CompactNotifications(m.notifications, n.Timestamp, n.ID, MaxStoredAlerts)
	return nil
}

func (m *MemoryStore) ListNotifications(_ context.Context, limit int) ([]Notification, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > MaxStoredAlerts {
		limit = MaxStoredAlerts
	}
	if limit > len(m.notifications) {
		limit = len(m.notifications)
	}
	out := make([]Notification, limit)
	copy(out, m.notifications[:limit])
	return out, nil
}

func (m *MemoryStore) PruneNotifications(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifications, _ = CompactNotifications(m.notifications, now, "", MaxStoredAlerts)
	return nil
}

func (m *MemoryStore) AcknowledgeNotification(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.notifications {
		if m.notifications[i].ID == id {
			m.notifications[i].Acknowledged = true
			return nil
		}
	}
	return nil
}

func (m *MemoryStore) AcknowledgeAll(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.notifications {
		m.notifications[i].Acknowledged = true
	}
	return nil
}

func (m *MemoryStore) GetAlertConfig(_ context.Context) (AlertConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config, nil
}

func (m *MemoryStore) SaveAlertConfig(_ context.Context, cfg AlertConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.config = cfg.Sanitize()
	m.config.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *MemoryStore) ClaimDailySolarEvent(_ context.Context, date, eventType string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := date + ":" + eventType
	if m.solarClaims[key] {
		return false, nil
	}
	m.solarClaims[key] = true
	return true, nil
}

func (m *MemoryStore) HasDailySolarEvent(_ context.Context, date, eventType string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.solarClaims[date+":"+eventType], nil
}

func (m *MemoryStore) GetPanelScan(_ context.Context) (*models.PanelScanReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.panelScan == nil {
		return nil, nil
	}
	cp := *m.panelScan
	return &cp, nil
}

func (m *MemoryStore) SavePanelScan(_ context.Context, report models.PanelScanReport) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	report.UpdatedAt = time.Now().UTC()
	cp := report
	m.panelScan = &cp
	return nil
}

func (m *MemoryStore) GetPanelScanImage(_ context.Context) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.panelScanImage) == 0 {
		return nil, nil
	}
	cp := make([]byte, len(m.panelScanImage))
	copy(cp, m.panelScanImage)
	return cp, nil
}

func (m *MemoryStore) SavePanelScanImage(_ context.Context, jpg []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(jpg))
	copy(cp, jpg)
	m.panelScanImage = cp
	return nil
}

func (m *MemoryStore) GetSolarWindows(_ context.Context) (*models.SolarWindowsResponse, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.solarWindows == nil {
		return nil, nil
	}
	cp := *m.solarWindows
	return &cp, nil
}

func (m *MemoryStore) SaveSolarWindows(_ context.Context, w models.SolarWindowsResponse) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := w
	m.solarWindows = &cp
	return nil
}
