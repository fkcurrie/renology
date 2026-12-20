package camera

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

// EdgeWorker runs on the Surface Go 2 edge host to manage on-demand streaming to Cloud Run.
type EdgeWorker struct {
	cloudURL    string
	cloudToken  string
	pipeline    *Pipeline
	transport   http.RoundTripper
	httpClient  *http.Client
	pushMode    bool
	triggerChan chan struct{}
	streaming   atomic.Bool
	streamFn    func(context.Context) error
}

// NewEdgeWorker creates a new edge streaming worker.
func NewEdgeWorker(cloudURL, token string, pipeline *Pipeline) *EdgeWorker {
	if pipeline == nil {
		pipeline = NewPipeline(PipelineConfig{
			Width:       1280,
			Height:      720,
			Framerate:   30,
			VideoSource: DetectAvailableSource(),
		})
	}

	w := &EdgeWorker{
		cloudURL:    strings.TrimRight(cloudURL, "/"),
		cloudToken:  token,
		pipeline:    pipeline,
		triggerChan: make(chan struct{}, 1),
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
	w.streamFn = w.streamToCloud
	return w
}

// SetPushTriggered switches the worker to passive push-triggered mode (signalled
// via Trigger() from POST /api/telemetry/push responses) instead of polling
// /api/camera/wait-request. This eliminates 24x7 Cloud Run vCPU billing.
func (w *EdgeWorker) SetPushTriggered(enabled bool) {
	w.pushMode = enabled
}

// Trigger signals the worker to start a streaming session if one is not already active.
func (w *EdgeWorker) Trigger() {
	if w.streaming.Load() {
		return
	}
	select {
	case w.triggerChan <- struct{}{}:
	default:
	}
}

// HasPendingTrigger reports whether a wake trigger is currently queued.
func (w *EdgeWorker) HasPendingTrigger() bool {
	return len(w.triggerChan) > 0
}

func (w *EdgeWorker) runStreamSession(ctx context.Context) {
	w.streaming.Store(true)
	log.Println("[Camera Edge] Live viewer connected on Cloud Run! Starting hardware camera capture...")
	if err := w.streamFn(ctx); err != nil {
		log.Printf("[Camera Edge] Streaming session ended: %v", err)
	}

	// Ensure pipeline is stopped and resources released
	if w.pipeline != nil {
		w.pipeline.Stop()
	}
	w.streaming.Store(false)

	// Drain any stale trigger queued while the stream was shutting down
	select {
	case <-w.triggerChan:
	default:
	}

	select {
	case <-ctx.Done():
	case <-time.After(1 * time.Second):
	}
}

// SetTransport configures a custom RoundTripper (e.g., Google Cloud IAP OIDC
// authentication) for both control polling and live fMP4 ingress streaming.
func (w *EdgeWorker) SetTransport(tr http.RoundTripper) {
	if tr == nil {
		return
	}
	w.transport = tr
	w.httpClient.Transport = tr
}

// Start begins the edge worker loop. It blocks until ctx is canceled.
func (w *EdgeWorker) Start(ctx context.Context) {
	if w.pushMode {
		log.Printf("[Camera Edge] Starting push-triggered camera worker -> %s (zero idle polling)", w.cloudURL)
		for {
			select {
			case <-ctx.Done():
				if w.pipeline != nil {
					w.pipeline.Stop()
				}
				return
			case <-w.triggerChan:
				w.runStreamSession(ctx)
			}
		}
	}

	log.Printf("[Camera Edge] Starting local on-demand camera worker -> %s", w.cloudURL)

	backoff := 1 * time.Second
	const minPollInterval = 5 * time.Second

	for {
		select {
		case <-ctx.Done():
			if w.pipeline != nil {
				w.pipeline.Stop()
			}
			return
		default:
		}

		attemptStart := time.Now()

		// 1. Poll endpoint to check if any viewer is waiting
		shouldStream, err := w.checkViewerWait(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[Camera Edge] Wait check note: %v (retry in %v)", err, backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 10*time.Second {
				backoff *= 2
			}
			continue
		}

		backoff = 1 * time.Second

		if !shouldStream {
			if elapsed := time.Since(attemptStart); elapsed < minPollInterval {
				select {
				case <-ctx.Done():
					return
				case <-time.After(minPollInterval - elapsed):
				}
			}
			continue
		}

		// 2. Viewer detected! Launch GStreamer hardware pipeline and stream to Cloud Run
		w.runStreamSession(ctx)
	}
}

func (w *EdgeWorker) checkViewerWait(ctx context.Context) (bool, error) {
	waitURL := fmt.Sprintf("%s/api/camera/wait-request", w.cloudURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, waitURL, nil)
	if err != nil {
		return false, err
	}

	if w.cloudToken != "" {
		req.Header.Set("X-Renology-Token", w.cloudToken)
	}

	resp, err := w.httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		var actionResp struct {
			Action string `json:"action"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&actionResp); err == nil {
			return actionResp.Action == "start", nil
		}
	} else if resp.StatusCode == http.StatusNoContent {
		// Timeout without viewer; loop again
		return false, nil
	}

	return false, nil
}

func (w *EdgeWorker) prepareCameraHardware() bool {
	// If the display is asleep, surface-motion-wake.service holds the OV5693 camera sensor.
	// Wake the display via DPMS to signal surface-motion-wake to release the sensor immediately.
	asleepFlag := "/run/user/1000/screen_asleep"
	wasAsleep := false
	if _, err := os.Stat(asleepFlag); err == nil {
		wasAsleep = true
	} else if data, err := os.ReadFile("/sys/class/drm/card1-eDP-1/dpms"); err == nil && strings.TrimSpace(string(data)) == "Off" {
		wasAsleep = true
	}

	cmd := exec.Command("xset", "-display", ":0", "dpms", "force", "on")
	if err := cmd.Run(); err != nil {
		log.Printf("[Camera Edge] Note: xset display wake: %v", err)
	}

	if wasAsleep {
		log.Println("[Camera Edge] Display was asleep. Woke display; pausing 1.2s for motion-wake to release camera sensor...")
		time.Sleep(1200 * time.Millisecond)
	} else {
		// Safety pause to allow any transient X11 / sensor state to settle
		time.Sleep(200 * time.Millisecond)
	}

	return wasAsleep
}

func (w *EdgeWorker) startScreenIllumination() {
	scriptPath := "/home/fcurrie/Projects/renology/scripts/screen_illuminator.py"
	if _, err := os.Stat(scriptPath); err != nil {
		return
	}
	cmd := exec.Command("python3", scriptPath, "auto")
	cmd.Env = append(os.Environ(), "DISPLAY=:0", "XAUTHORITY=/home/fcurrie/.Xauthority")
	if err := cmd.Start(); err != nil {
		log.Printf("[Camera Edge] Note: screen illuminator start: %v", err)
	} else {
		log.Printf("[Camera Edge] Screen illuminator spawned (PID %d)", cmd.Process.Pid)
	}
}

func (w *EdgeWorker) stopScreenIllumination() {
	scriptPath := "/home/fcurrie/Projects/renology/scripts/screen_illuminator.py"
	if _, err := os.Stat(scriptPath); err != nil {
		return
	}
	cmd := exec.Command("python3", scriptPath, "stop")
	cmd.Env = append(os.Environ(), "DISPLAY=:0", "XAUTHORITY=/home/fcurrie/.Xauthority")
	out, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("[Camera Edge] Note: screen illuminator stop error: %v (%s)", err, strings.TrimSpace(string(out)))
	} else {
		log.Printf("[Camera Edge] Screen illuminator stopped: %s", strings.TrimSpace(string(out)))
	}
}

func (w *EdgeWorker) streamToCloud(ctx context.Context) error {
	// 1. If room is dark, activate screen illumination as bright white softbox
	w.startScreenIllumination()
	defer w.stopScreenIllumination()

	// 2. Ensure camera hardware is free and screen is awake
	wasAsleep := w.prepareCameraHardware()
	defer func() {
		if wasAsleep {
			log.Println("[Camera Edge] Display was asleep before stream; ensuring DPMS sleep restored...")
			_ = exec.Command("xset", "-display", ":0", "dpms", "force", "off").Run()
		}
	}()

	// Ensure video source is refreshed to the best available physical camera now that screen is awake
	src := DetectAvailableSource()
	w.pipeline.SetVideoSource(src)

	stdout, err := w.pipeline.Start(ctx)
	if err != nil && src != SourceTest {
		log.Printf("[Camera Edge] Primary camera start failed (%v); falling back to diagnostic test pattern", err)
		w.pipeline.SetVideoSource(SourceTest)
		stdout, err = w.pipeline.Start(ctx)
	}
	if err != nil {
		return fmt.Errorf("pipeline start error: %w", err)
	}
	defer w.pipeline.Stop()

	// Keep display awake during active streaming so motion-wake doesn't try to reclaim camera
	keepAwakeCtx, cancelKeepAwake := context.WithCancel(ctx)
	defer cancelKeepAwake()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-keepAwakeCtx.Done():
				return
			case <-ticker.C:
				_ = exec.Command("xset", "-display", ":0", "dpms", "force", "on").Run()
			}
		}
	}()

	ingressURL := fmt.Sprintf("%s/api/camera/ingress", w.cloudURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ingressURL, stdout)
	if err != nil {
		return fmt.Errorf("failed to create ingress request: %w", err)
	}

	req.Header.Set("Content-Type", "video/mp4")
	if w.cloudToken != "" {
		req.Header.Set("X-Renology-Token", w.cloudToken)
	}

	// Use streaming HTTP client without aggressive timeout
	streamClient := &http.Client{
		Timeout:   0, // Keep connection open as long as streaming persists
		Transport: w.transport,
	}

	log.Printf("[Camera Edge] Piping fMP4 stream to %s...", ingressURL)
	resp, err := streamClient.Do(req)
	if err != nil {
		return fmt.Errorf("ingress post error: %w", err)
	}
	defer resp.Body.Close()

	// Drain response body
	_, _ = io.Copy(io.Discard, resp.Body)
	log.Printf("[Camera Edge] Cloud ingress closed with status %s", resp.Status)
	return nil
}
