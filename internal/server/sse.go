package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"workmesh/internal/domain"
)

const defaultSSEKeepalive = 15 * time.Second

// SSEHub manages per-room Server-Sent Events subscriptions safely across goroutines.
type SSEHub struct {
	mu                sync.RWMutex
	subs              map[string]map[chan domain.SSEEvent]struct{}
	keepaliveInterval time.Duration
}

// NewSSEHub constructs an SSEHub with a 15-second keepalive heartbeat.
func NewSSEHub() *SSEHub {
	return &SSEHub{
		subs:              make(map[string]map[chan domain.SSEEvent]struct{}),
		keepaliveInterval: defaultSSEKeepalive,
	}
}

// SetKeepaliveInterval overrides the SSE ping interval (primarily for tests).
func (h *SSEHub) SetKeepaliveInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	h.mu.Lock()
	h.keepaliveInterval = d
	h.mu.Unlock()
}

// Subscribe registers a subscriber channel for roomID and returns an idempotent unsubscribe function.
func (h *SSEHub) Subscribe(roomID string) (<-chan domain.SSEEvent, func()) {
	ch := make(chan domain.SSEEvent, 64)

	h.mu.Lock()
	roomSubs, ok := h.subs[roomID]
	if !ok {
		roomSubs = make(map[chan domain.SSEEvent]struct{})
		h.subs[roomID] = roomSubs
	}
	roomSubs[ch] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			if cur, exists := h.subs[roomID]; exists {
				delete(cur, ch)
				if len(cur) == 0 {
					delete(h.subs, roomID)
				}
			}
			close(ch)
			h.mu.Unlock()
		})
	}
	return ch, unsub
}

// Publish broadcasts ev to all active subscribers for ev.RoomID without blocking.
func (h *SSEHub) Publish(ev domain.SSEEvent) {
	if h == nil || ev.RoomID == "" {
		return
	}
	h.mu.RLock()
	roomSubs := h.subs[ev.RoomID]
	for ch := range roomSubs {
		select {
		case ch <- ev:
		default:
		}
	}
	h.mu.RUnlock()
}

// SubscriberCount returns the number of active subscribers for roomID.
func (h *SSEHub) SubscriberCount(roomID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs[roomID])
}

func (s *Server) handleRoomStream(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	if roomID == "" {
		writeError(w, http.StatusBadRequest, "room id is required")
		return
	}
	if _, err := s.store.GetRoom(r.Context(), roomID); err != nil {
		writeStoreErr(w, err, "room")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ch, unsub := s.hub.Subscribe(roomID)
	defer unsub()

	s.hub.mu.RLock()
	pingInterval := s.hub.keepaliveInterval
	s.hub.mu.RUnlock()
	if pingInterval <= 0 {
		pingInterval = defaultSSEKeepalive
	}

	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			evName := ev.Type
			if evName == "" {
				evName = "message"
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evName, data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
