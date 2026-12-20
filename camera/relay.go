package camera

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"
)

// RelayStatus holds current camera relay status information.
type RelayStatus struct {
	Available     bool      `json:"available"`
	Active        bool      `json:"active"`
	Viewers       int       `json:"viewers"`
	Resolution    string    `json:"resolution"`
	VideoSource   string    `json:"video_source"`
	BytesStreamed int64     `json:"bytes_streamed"`
	StreamUptime  float64   `json:"stream_uptime_sec"`
	LastActive    time.Time `json:"last_active"`
}

// ringFragment stores a single fMP4 fragment with capture timestamp in RAM.
type ringFragment struct {
	timestamp time.Time
	data      []byte
}

// Relay coordinates on-demand camera streaming between Edge and Browsers.
type Relay struct {
	mu            sync.RWMutex
	subscribers   map[chan []byte]struct{}
	initSegment   []byte
	hasInit       bool
	lastFragment  []byte
	ringBuffer    []ringFragment
	ringDuration  time.Duration // Default 60 seconds
	eventStore    *EventStore
	activeViewers int
	bytesStreamed int64
	streamStart   time.Time
	isStreaming   bool

	// Signal channels for on-demand edge trigger
	triggerChan chan struct{}
	stopChan    chan struct{}

	gracePeriod time.Duration
	graceTimer  *time.Timer
}

// NewRelay initializes a new camera streaming relay.
func NewRelay() *Relay {
	return &Relay{
		subscribers:  make(map[chan []byte]struct{}),
		triggerChan:  make(chan struct{}, 1),
		stopChan:     make(chan struct{}, 1),
		gracePeriod:  30 * time.Second,
		ringDuration: 60 * time.Second,
	}
}

// SetEventStore assigns the EventStore instance to the relay.
func (r *Relay) SetEventStore(es *EventStore) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.eventStore = es
}

// GetEventStore returns the attached EventStore.
func (r *Relay) GetEventStore() *EventStore {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.eventStore
}

// GetPreRoll compiles a valid standalone fragmented MP4 containing the last N seconds of footage.
func (r *Relay) GetPreRoll(duration time.Duration) ([]byte, float64) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if !r.hasInit || len(r.initSegment) == 0 || len(r.ringBuffer) == 0 {
		return nil, 0
	}

	cutoff := time.Now().Add(-duration)
	startIdx := 0
	for i, rf := range r.ringBuffer {
		if rf.timestamp.After(cutoff) {
			startIdx = i
			break
		}
	}

	frags := r.ringBuffer[startIdx:]
	if len(frags) == 0 {
		return nil, 0
	}

	totalSize := len(r.initSegment)
	for _, f := range frags {
		totalSize += len(f.data)
	}

	result := make([]byte, totalSize)
	copy(result, r.initSegment)
	offset := len(r.initSegment)
	for _, f := range frags {
		copy(result[offset:], f.data)
		offset += len(f.data)
	}

	actualDuration := time.Since(frags[0].timestamp).Seconds()
	return result, actualDuration
}

// TriggerEvent captures the rolling pre-roll and generates a new CameraEvent.
func (r *Relay) TriggerEvent(triggerType, title, summary string, preRollDuration time.Duration) (*CameraEvent, error) {
	if preRollDuration <= 0 {
		preRollDuration = 30 * time.Second
	}

	mp4Data, actualPreRoll := r.GetPreRoll(preRollDuration)
	if len(mp4Data) == 0 {
		return nil, fmt.Errorf("no video footage available in pre-roll buffer")
	}

	evt := CameraEvent{
		Timestamp:   time.Now(),
		TriggerType: triggerType,
		Title:       title,
		Summary:     summary,
		DurationSec: actualPreRoll,
		PreRollSec:  actualPreRoll,
		SizeBytes:   int64(len(mp4Data)),
	}

	if r.eventStore != nil {
		if err := r.eventStore.Save(evt, mp4Data); err != nil {
			return nil, fmt.Errorf("failed to save event to store: %w", err)
		}
		// Retrieve saved event with populated ID and URL
		savedList := r.eventStore.List(1, "")
		if len(savedList) > 0 {
			return &savedList[0], nil
		}
	}

	return &evt, nil
}

// GetStatus returns the current relay status.
func (r *Relay) GetStatus() RelayStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var uptime float64
	if r.isStreaming && !r.streamStart.IsZero() {
		uptime = time.Since(r.streamStart).Seconds()
	}

	return RelayStatus{
		Available:     true,
		Active:        r.isStreaming,
		Viewers:       r.activeViewers,
		Resolution:    "720p HD",
		VideoSource:   "Surface Go 2 / Intel VA-API H.264",
		BytesStreamed: r.bytesStreamed,
		StreamUptime:  uptime,
		LastActive:    r.streamStart,
	}
}

// HasActiveViewers reports whether at least one viewer is currently waiting or watching.
func (r *Relay) HasActiveViewers() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.activeViewers > 0
}

// WaitForStreamRequest checks whether at least one viewer is waiting for the camera.
// When timeout <= 0, it returns immediately without holding an HTTP request open.
func (r *Relay) WaitForStreamRequest(ctx context.Context, timeout time.Duration) bool {
	if r.HasActiveViewers() {
		return true
	}
	if timeout <= 0 {
		return false
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	case <-r.triggerChan:
		return true
	}
}

// RegisterViewer increments active viewer count and triggers stream start if needed.
func (r *Relay) RegisterViewer() (chan []byte, []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Cancel grace timer if running
	if r.graceTimer != nil {
		r.graceTimer.Stop()
		r.graceTimer = nil
	}

	r.activeViewers++
	sub := make(chan []byte, 32)
	r.subscribers[sub] = struct{}{}

	// Signal trigger channel if viewers transition from 0 -> 1
	if r.activeViewers == 1 {
		select {
		case r.triggerChan <- struct{}{}:
		default:
		}
	}

	// Prepare initial burst: initSegment + lastFragment (if available)
	var initBurst []byte
	if r.hasInit && len(r.initSegment) > 0 {
		burstLen := len(r.initSegment) + len(r.lastFragment)
		initBurst = make([]byte, burstLen)
		copy(initBurst, r.initSegment)
		if len(r.lastFragment) > 0 {
			copy(initBurst[len(r.initSegment):], r.lastFragment)
		}
	}

	return sub, initBurst
}

// UnregisterViewer decrements active viewer count and triggers stop grace timer if 0.
func (r *Relay) UnregisterViewer(sub chan []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, ok := r.subscribers[sub]; ok {
		delete(r.subscribers, sub)
		close(sub)
	}

	if r.activeViewers > 0 {
		r.activeViewers--
	}

	// When active viewers hit 0, start countdown before stopping edge stream
	if r.activeViewers == 0 {
		if r.graceTimer != nil {
			r.graceTimer.Stop()
		}
		r.graceTimer = time.AfterFunc(r.gracePeriod, func() {
			r.mu.Lock()
			viewers := r.activeViewers
			r.mu.Unlock()
			if viewers == 0 {
				log.Printf("[Camera Relay] 0 viewers for %v. Signalling stream stop.", r.gracePeriod)
				select {
				case r.stopChan <- struct{}{}:
				default:
				}
			}
		})
	}
}

// readBox reads a single complete ISO BMFF box from reader.
func readBox(r io.Reader) (string, []byte, error) {
	var header [8]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return "", nil, err
	}
	boxSize := binary.BigEndian.Uint32(header[0:4])
	boxType := string(header[4:8])

	if boxSize < 8 {
		return "", nil, fmt.Errorf("invalid box size %d for box %s", boxSize, boxType)
	}

	// Safety cap: single box cannot exceed 20MB
	if boxSize > 20*1024*1024 {
		return "", nil, fmt.Errorf("box size %d exceeds safety limit for box %s", boxSize, boxType)
	}

	boxData := make([]byte, boxSize)
	copy(boxData[:8], header[:])
	payloadSize := int(boxSize) - 8

	if payloadSize > 0 {
		if _, err := io.ReadFull(r, boxData[8:]); err != nil {
			return "", nil, fmt.Errorf("failed to read payload for box %s (%d bytes): %w", boxType, payloadSize, err)
		}
	}

	return boxType, boxData, nil
}

// HandleIngress processes the live fMP4 byte stream from Edge.
func (r *Relay) HandleIngress(ctx context.Context, reader io.Reader) error {
	r.mu.Lock()
	r.isStreaming = true
	r.streamStart = time.Now()
	r.bytesStreamed = 0
	r.hasInit = false
	r.initSegment = nil
	r.lastFragment = nil
	r.ringBuffer = nil
	r.mu.Unlock()

	defer func() {
		r.mu.Lock()
		r.isStreaming = false
		for sub := range r.subscribers {
			close(sub)
			delete(r.subscribers, sub)
		}
		r.mu.Unlock()
		log.Println("[Camera Relay] Ingress stream completed.")
	}()

	log.Println("[Camera Relay] Ingress stream connected. Reading box-aligned fMP4 stream...")

	var initBuf []byte
	var currentMoof []byte

	// Background worker to monitor stopChan or context and unblock readBox by
	// closing reader if it implements io.Closer (e.g. http.Request.Body).
	stopDone := make(chan struct{})
	defer close(stopDone)
	go func() {
		select {
		case <-ctx.Done():
			if cl, ok := reader.(io.Closer); ok {
				_ = cl.Close()
			}
		case <-r.stopChan:
			log.Println("[Camera Relay] Stopping ingress stream due to inactivity.")
			if cl, ok := reader.(io.Closer); ok {
				_ = cl.Close()
			}
		case <-stopDone:
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.stopChan:
			return nil
		default:
		}

		boxType, boxData, err := readBox(reader)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("ingress read error: %w", err)
		}

		r.mu.Lock()
		r.bytesStreamed += int64(len(boxData))

		const (
			maxInitBufBytes = 2 * 1024 * 1024
			maxMoofBufBytes = 4 * 1024 * 1024
		)
		switch boxType {
		case "ftyp":
			if len(initBuf)+len(boxData) > maxInitBufBytes {
				r.mu.Unlock()
				return fmt.Errorf("fMP4 init segment exceeded %d bytes", maxInitBufBytes)
			}
			initBuf = append(initBuf, boxData...)
		case "moov":
			if len(initBuf)+len(boxData) > maxInitBufBytes {
				r.mu.Unlock()
				return fmt.Errorf("fMP4 init segment exceeded %d bytes", maxInitBufBytes)
			}
			initBuf = append(initBuf, boxData...)
			r.initSegment = make([]byte, len(initBuf))
			copy(r.initSegment, initBuf)
			r.hasInit = true
			log.Printf("[Camera Relay] Captured fMP4 init segment (%d bytes). Ready for browsers.", len(r.initSegment))

			// Deliver initSegment immediately to any subscribers waiting before hasInit
			for sub := range r.subscribers {
				initCopy := make([]byte, len(r.initSegment))
				copy(initCopy, r.initSegment)
				select {
				case sub <- initCopy:
				default:
				}
			}

		case "moof":
			if len(boxData) > maxMoofBufBytes {
				r.mu.Unlock()
				return fmt.Errorf("fMP4 moof exceeded %d bytes", maxMoofBufBytes)
			}
			currentMoof = boxData

		case "mdat":
			if len(currentMoof) > 0 {
				fragment := make([]byte, len(currentMoof)+len(boxData))
				copy(fragment, currentMoof)
				copy(fragment[len(currentMoof):], boxData)
				currentMoof = nil

				now := time.Now()
				// Cache last fragment for instant playback on new viewer joins
				r.lastFragment = fragment

				// Append to rolling circular buffer in RAM
				r.ringBuffer = append(r.ringBuffer, ringFragment{
					timestamp: now,
					data:      fragment,
				})

				// Prune fragments older than ringDuration and compact backing array
				// so evicted byte slices are eligible for GC immediately.
				cutoff := now.Add(-r.ringDuration)
				startIdx := 0
				for startIdx < len(r.ringBuffer) && r.ringBuffer[startIdx].timestamp.Before(cutoff) {
					startIdx++
				}
				if startIdx > 0 {
					remaining := len(r.ringBuffer) - startIdx
					copy(r.ringBuffer, r.ringBuffer[startIdx:])
					clear(r.ringBuffer[remaining:])
					r.ringBuffer = r.ringBuffer[:remaining]
				}

				// Broadcast complete fragment to all active subscribers
				for sub := range r.subscribers {
					select {
					case sub <- fragment:
					default:
						// Subscriber channel full, drop fragment to keep real-time latency
					}
				}
			}

		default:
			if !r.hasInit {
				if len(initBuf)+len(boxData) > maxInitBufBytes {
					r.mu.Unlock()
					return fmt.Errorf("fMP4 init segment exceeded %d bytes", maxInitBufBytes)
				}
				initBuf = append(initBuf, boxData...)
			} else if len(currentMoof) > 0 {
				if len(currentMoof)+len(boxData) > maxMoofBufBytes {
					r.mu.Unlock()
					return fmt.Errorf("fMP4 moof exceeded %d bytes", maxMoofBufBytes)
				}
				currentMoof = append(currentMoof, boxData...)
			}
		}
		r.mu.Unlock()
	}
}

// ServeHTTPStream streams live fMP4 chunks to a browser client using HTTP chunked transfer.
func (r *Relay) ServeHTTPStream(w http.ResponseWriter, req *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported by HTTP server", http.StatusInternalServerError)
		return
	}

	sub, initBurst := r.RegisterViewer()
	defer r.UnregisterViewer(sub)

	// Set streaming headers
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable nginx / proxy buffering
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// If init burst was already sniffed, send it immediately so decoder starts with video instantly
	if len(initBurst) > 0 {
		if _, err := w.Write(initBurst); err != nil {
			return
		}
		flusher.Flush()
	}

	ctx := req.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case fragment, ok := <-sub:
			if !ok {
				return
			}
			if _, err := w.Write(fragment); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// extractFMP4Init scans byte buffer for ftyp followed by moov boxes.
// In ISO BMFF, each box has: [uint32 length] [4-byte type] [payload].
func extractFMP4Init(data []byte) ([]byte, bool) {
	if len(data) < 8 {
		return nil, false
	}

	var offset int
	hasFtyp := false
	hasMoov := false
	var initEnd int

	for offset+8 <= len(data) {
		boxSize := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		boxType := string(data[offset+4 : offset+8])

		if boxSize < 8 {
			break
		}
		if offset+boxSize > len(data) {
			break // Incomplete box in buffer
		}

		if boxType == "ftyp" {
			hasFtyp = true
		} else if boxType == "moov" {
			hasMoov = true
			initEnd = offset + boxSize
			break
		} else if boxType == "moof" {
			// Hit the first media fragment box without seeing moov
			break
		}

		offset += boxSize
	}

	if hasFtyp && hasMoov && initEnd > 0 {
		initBytes := make([]byte, initEnd)
		copy(initBytes, data[:initEnd])
		return initBytes, true
	}

	return nil, false
}
