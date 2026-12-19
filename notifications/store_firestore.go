package notifications

import (
	"context"
	"fmt"
	"sort"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"renology/models"
)

const (
	fsMetaCollection          = "renology_meta"
	fsVAPIDDocID              = "webpush_vapid"
	fsAlertConfigDocID        = "alert_config"
	fsPanelScanDocID          = "panel_scan"
	fsPanelScanImageDocID     = "panel_scan_image"
	fsSolarWindowsDocID       = "solar_windows"
	fsSubscriptionsCollection = "renology_push_subscriptions"
	fsNotificationsCollection = "renology_notifications"
	fsSolarClaimsCollection   = "renology_solar_claims"
)

// FirestoreStore persists Renology VAPID keys, Web Push subscriptions, alert
// configuration, and notification history in Cloud Firestore (Native Mode) so
// state survives Cloud Run scale-to-zero and container deployments.
type FirestoreStore struct {
	client *firestore.Client
}

// NewFirestoreStore opens a Firestore client for projectID (and optional databaseID).
func NewFirestoreStore(ctx context.Context, projectID, databaseID string) (*FirestoreStore, error) {
	var (
		client *firestore.Client
		err    error
	)
	if databaseID != "" && databaseID != "(default)" {
		client, err = firestore.NewClientWithDatabase(ctx, projectID, databaseID)
	} else {
		client, err = firestore.NewClient(ctx, projectID)
	}
	if err != nil {
		return nil, fmt.Errorf("init firestore client: %w", err)
	}
	return &FirestoreStore{client: client}, nil
}

func (s *FirestoreStore) BackendName() string { return "firestore" }

func (s *FirestoreStore) Close() error {
	if s.client != nil {
		return s.client.Close()
	}
	return nil
}

// Ping verifies Firestore connectivity and permissions with a single document read.
func (s *FirestoreStore) Ping(ctx context.Context) error {
	_, err := s.client.Collection(fsMetaCollection).Doc(fsVAPIDDocID).Get(ctx)
	if err != nil && status.Code(err) != codes.NotFound {
		return err
	}
	return nil
}

func (s *FirestoreStore) GetVAPIDKeys(ctx context.Context) (*VAPIDKeys, error) {
	snap, err := s.client.Collection(fsMetaCollection).Doc(fsVAPIDDocID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, err
	}
	var keys VAPIDKeys
	if err := snap.DataTo(&keys); err != nil {
		return nil, err
	}
	return &keys, nil
}

func (s *FirestoreStore) SaveVAPIDKeys(ctx context.Context, keys VAPIDKeys) error {
	_, err := s.client.Collection(fsMetaCollection).Doc(fsVAPIDDocID).Set(ctx, keys)
	return err
}

func (s *FirestoreStore) SaveSubscription(ctx context.Context, sub PushSubscription) error {
	now := time.Now().UTC()
	if existing, err := s.GetSubscription(ctx, sub.ID); err == nil && existing != nil && !existing.CreatedAt.IsZero() {
		sub.CreatedAt = existing.CreatedAt
	} else if sub.CreatedAt.IsZero() {
		sub.CreatedAt = now
	}
	sub.UpdatedAt = now
	_, err := s.client.Collection(fsSubscriptionsCollection).Doc(sub.ID).Set(ctx, sub)
	return err
}

func (s *FirestoreStore) GetSubscription(ctx context.Context, id string) (*PushSubscription, error) {
	snap, err := s.client.Collection(fsSubscriptionsCollection).Doc(id).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, err
	}
	var sub PushSubscription
	if err := snap.DataTo(&sub); err != nil {
		return nil, err
	}
	return &sub, nil
}

func (s *FirestoreStore) DeleteSubscription(ctx context.Context, id string) error {
	_, err := s.client.Collection(fsSubscriptionsCollection).Doc(id).Delete(ctx)
	if err != nil && status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

func (s *FirestoreStore) ListSubscriptions(ctx context.Context) ([]PushSubscription, error) {
	iter := s.client.Collection(fsSubscriptionsCollection).Documents(ctx)
	defer iter.Stop()

	var out []PushSubscription
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var sub PushSubscription
		if err := doc.DataTo(&sub); err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

func (s *FirestoreStore) SaveNotification(ctx context.Context, n Notification) error {
	if n.Timestamp.IsZero() {
		n.Timestamp = time.Now().UTC()
	}
	if _, err := s.client.Collection(fsNotificationsCollection).Doc(n.ID).Set(ctx, n); err != nil {
		return err
	}
	// Replace superseded same-topic alerts and remove aged/overflow docs so
	// Firestore never banks up notifications over time.
	return s.pruneNotifications(ctx, n.Timestamp, n.ID)
}

func (s *FirestoreStore) ListNotifications(ctx context.Context, limit int) ([]Notification, error) {
	if limit <= 0 || limit > MaxStoredAlerts {
		limit = MaxStoredAlerts
	}
	iter := s.client.Collection(fsNotificationsCollection).
		OrderBy("timestamp", firestore.Desc).
		Limit(limit).
		Documents(ctx)
	defer iter.Stop()

	var out []Notification
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var n Notification
		if err := doc.DataTo(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *FirestoreStore) PruneNotifications(ctx context.Context, now time.Time) error {
	return s.pruneNotifications(ctx, now, "")
}

func (s *FirestoreStore) pruneNotifications(ctx context.Context, refNow time.Time, keepID string) error {
	iter := s.client.Collection(fsNotificationsCollection).
		OrderBy("timestamp", firestore.Desc).
		Limit(MaxStoredAlerts * 5).
		Documents(ctx)
	defer iter.Stop()

	var all []Notification
	refs := make(map[string]*firestore.DocumentRef)
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return err
		}
		var n Notification
		if err := doc.DataTo(&n); err != nil {
			continue
		}
		if n.ID == "" {
			n.ID = doc.Ref.ID
		}
		all = append(all, n)
		refs[n.ID] = doc.Ref
	}

	_, deleteIDs := CompactNotifications(all, refNow, keepID, MaxStoredAlerts)
	if len(deleteIDs) == 0 {
		return nil
	}

	bw := s.client.BulkWriter(ctx)
	var jobs []*firestore.BulkWriterJob
	for _, id := range deleteIDs {
		ref, ok := refs[id]
		if !ok {
			ref = s.client.Collection(fsNotificationsCollection).Doc(id)
		}
		job, err := bw.Delete(ref)
		if err != nil {
			bw.End()
			return err
		}
		jobs = append(jobs, job)
	}
	bw.End()
	for _, j := range jobs {
		if _, err := j.Results(); err != nil {
			return err
		}
	}
	return nil
}

func (s *FirestoreStore) AcknowledgeNotification(ctx context.Context, id string) error {
	_, err := s.client.Collection(fsNotificationsCollection).Doc(id).Update(ctx, []firestore.Update{
		{Path: "acknowledged", Value: true},
	})
	if err != nil && status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

func (s *FirestoreStore) AcknowledgeAll(ctx context.Context) error {
	iter := s.client.Collection(fsNotificationsCollection).
		Where("acknowledged", "==", false).
		Limit(MaxStoredAlerts).
		Documents(ctx)
	defer iter.Stop()

	bw := s.client.BulkWriter(ctx)
	var jobs []*firestore.BulkWriterJob
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			bw.End()
			return err
		}
		job, err := bw.Update(doc.Ref, []firestore.Update{{Path: "acknowledged", Value: true}})
		if err != nil {
			bw.End()
			return err
		}
		jobs = append(jobs, job)
	}
	bw.End()
	for _, j := range jobs {
		if _, err := j.Results(); err != nil {
			return err
		}
	}
	return nil
}

func (s *FirestoreStore) GetAlertConfig(ctx context.Context) (AlertConfig, error) {
	snap, err := s.client.Collection(fsMetaCollection).Doc(fsAlertConfigDocID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return DefaultAlertConfig(), nil
		}
		return DefaultAlertConfig(), err
	}
	var cfg AlertConfig
	if err := snap.DataTo(&cfg); err != nil {
		return DefaultAlertConfig(), err
	}
	return cfg.Sanitize(), nil
}

func (s *FirestoreStore) SaveAlertConfig(ctx context.Context, cfg AlertConfig) error {
	cfg = cfg.Sanitize()
	cfg.UpdatedAt = time.Now().UTC()
	_, err := s.client.Collection(fsMetaCollection).Doc(fsAlertConfigDocID).Set(ctx, cfg)
	return err
}

func (s *FirestoreStore) ClaimDailySolarEvent(ctx context.Context, date, eventType string) (bool, error) {
	docID := date + "_" + eventType
	_, err := s.client.Collection(fsSolarClaimsCollection).Doc(docID).Create(ctx, map[string]interface{}{
		"date":       date,
		"event_type": eventType,
		"claimed_at": time.Now().UTC(),
	})
	if err != nil {
		if status.Code(err) == codes.AlreadyExists {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *FirestoreStore) HasDailySolarEvent(ctx context.Context, date, eventType string) (bool, error) {
	docID := date + "_" + eventType
	_, err := s.client.Collection(fsSolarClaimsCollection).Doc(docID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *FirestoreStore) GetPanelScan(ctx context.Context) (*models.PanelScanReport, error) {
	snap, err := s.client.Collection(fsMetaCollection).Doc(fsPanelScanDocID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, err
	}
	var rep models.PanelScanReport
	if err := snap.DataTo(&rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

func (s *FirestoreStore) SavePanelScan(ctx context.Context, report models.PanelScanReport) error {
	report.UpdatedAt = time.Now().UTC()
	_, err := s.client.Collection(fsMetaCollection).Doc(fsPanelScanDocID).Set(ctx, report)
	return err
}

func (s *FirestoreStore) GetPanelScanImage(ctx context.Context) ([]byte, error) {
	snap, err := s.client.Collection(fsMetaCollection).Doc(fsPanelScanImageDocID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, err
	}
	var doc struct {
		JPEG []byte `firestore:"jpeg"`
	}
	if err := snap.DataTo(&doc); err != nil {
		return nil, err
	}
	return doc.JPEG, nil
}

func (s *FirestoreStore) SavePanelScanImage(ctx context.Context, jpg []byte) error {
	_, err := s.client.Collection(fsMetaCollection).Doc(fsPanelScanImageDocID).Set(ctx, map[string]interface{}{
		"jpeg":       jpg,
		"updated_at": time.Now().UTC(),
	})
	return err
}

func (s *FirestoreStore) GetSolarWindows(ctx context.Context) (*models.SolarWindowsResponse, error) {
	snap, err := s.client.Collection(fsMetaCollection).Doc(fsSolarWindowsDocID).Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, nil
		}
		return nil, err
	}
	var w models.SolarWindowsResponse
	if err := snap.DataTo(&w); err != nil {
		return nil, err
	}
	return &w, nil
}

func (s *FirestoreStore) SaveSolarWindows(ctx context.Context, w models.SolarWindowsResponse) error {
	_, err := s.client.Collection(fsMetaCollection).Doc(fsSolarWindowsDocID).Set(ctx, w)
	return err
}
