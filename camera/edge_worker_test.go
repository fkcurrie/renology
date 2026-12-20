package camera

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestEdgeWorkerPushTriggeredZeroIdlePolling(t *testing.T) {
	var waitRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/camera/wait-request" {
			waitRequests.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	w := NewEdgeWorker(srv.URL, "tok", &Pipeline{})
	w.SetPushTriggered(true)

	streamStarted := make(chan struct{}, 1)
	w.streamFn = func(ctx context.Context) error {
		select {
		case streamStarted <- struct{}{}:
		default:
		}
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Start(ctx)
	}()

	// Wait briefly while idle: push-triggered mode must make zero /api/camera/wait-request calls.
	time.Sleep(150 * time.Millisecond)
	if got := waitRequests.Load(); got != 0 {
		cancel()
		<-done
		t.Fatalf("expected 0 /api/camera/wait-request calls in push-triggered mode, got %d", got)
	}

	// Triggering via telemetry push response must launch the stream session immediately.
	w.Trigger()
	select {
	case <-streamStarted:
	case <-time.After(2 * time.Second):
		cancel()
		<-done
		t.Fatalf("expected Trigger() to start streaming session promptly")
	}

	cancel()
	<-done
}
