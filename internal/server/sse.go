package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"workmesh/internal/domain"
)

const (
	defaultSSEKeepalive = 15 * time.Second
	sseSubBufferSize    = 256
	maxLiveBufferBytes  = 64 * 1024
)

type liveStreamBuf struct {
	key         string
	stageExecId string
	attemptId   string
	actorSlug   string
	profileId   string
	modelName   string
	text        strings.Builder
	updatedAt   int64
}

// SSEHub manages per-room Server-Sent Events subscriptions safely across goroutines
// and caches bounded in-flight agent/gate stdout buffers for reconnect replay.
type SSEHub struct {
	mu                sync.Mutex
	subs              map[string]map[chan domain.SSEEvent]struct{}
	liveBuffers       map[string]map[string]*liveStreamBuf
	keepaliveInterval time.Duration
}

// NewSSEHub constructs an SSEHub with a 15-second keepalive heartbeat.
func NewSSEHub() *SSEHub {
	return &SSEHub{
		subs:              make(map[string]map[chan domain.SSEEvent]struct{}),
		liveBuffers:       make(map[string]map[string]*liveStreamBuf),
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
	ch, _, unsub := h.SubscribeWithReplay(roomID)
	return ch, unsub
}

// SubscribeWithReplay atomically registers a subscriber channel for roomID and snapshots
// any in-flight agent/gate stdout buffers so late-connecting clients see earlier stdout.
func (h *SSEHub) SubscribeWithReplay(roomID string) (<-chan domain.SSEEvent, []domain.SSEEvent, func()) {
	ch := make(chan domain.SSEEvent, sseSubBufferSize)

	h.mu.Lock()
	roomSubs, ok := h.subs[roomID]
	if !ok {
		roomSubs = make(map[chan domain.SSEEvent]struct{})
		h.subs[roomID] = roomSubs
	}
	roomSubs[ch] = struct{}{}

	var replay []domain.SSEEvent
	if roomBufs := h.liveBuffers[roomID]; len(roomBufs) > 0 {
		entries := make([]*liveStreamBuf, 0, len(roomBufs))
		for _, b := range roomBufs {
			if b.text.Len() > 0 {
				entries = append(entries, b)
			}
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].updatedAt == entries[j].updatedAt {
				return entries[i].key < entries[j].key
			}
			return entries[i].updatedAt < entries[j].updatedAt
		})
		replay = make([]domain.SSEEvent, 0, len(entries))
		for _, b := range entries {
			payload := map[string]any{
				"delta":     b.text.String(),
				"actorSlug": b.actorSlug,
				"replay":    true,
			}
			if b.stageExecId != "" {
				payload["stageExecId"] = b.stageExecId
			}
			if b.attemptId != "" {
				payload["attemptId"] = b.attemptId
			}
			if b.profileId != "" {
				payload["profileId"] = b.profileId
			}
			if b.modelName != "" {
				payload["modelName"] = b.modelName
			}
			replay = append(replay, domain.SSEEvent{
				Type:    "agent.delta",
				RoomID:  roomID,
				Payload: payload,
			})
		}
	}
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
	return ch, replay, unsub
}

// Publish broadcasts ev to all active subscribers for ev.RoomID without blocking,
// while updating the per-room in-flight stdout replay ring buffer.
func (h *SSEHub) Publish(ev domain.SSEEvent) {
	if h == nil || ev.RoomID == "" {
		return
	}
	h.mu.Lock()
	h.updateLiveBufferLocked(ev)
	roomSubs := h.subs[ev.RoomID]
	for ch := range roomSubs {
		select {
		case ch <- ev:
		default:
		}
	}
	h.mu.Unlock()
}

func (h *SSEHub) updateLiveBufferLocked(ev domain.SSEEvent) {
	switch ev.Type {
	case "agent.delta":
		payload, ok := ev.Payload.(map[string]any)
		if !ok {
			return
		}
		delta := payloadStr(payload, "delta", "text", "chunk")
		if delta == "" {
			return
		}
		stageExecId := payloadStr(payload, "stageExecId")
		attemptId := payloadStr(payload, "attemptId")
		roleId := payloadStr(payload, "roleId")
		actorSlug := payloadStr(payload, "actorSlug", "roleId")
		if actorSlug == "" {
			actorSlug = "agent"
		}
		streamKey := attemptId
		if streamKey == "" {
			streamKey = stageExecId
		}
		if streamKey == "" {
			streamKey = roleId
		}
		if streamKey == "" {
			streamKey = actorSlug
		}
		if streamKey == "" {
			streamKey = "live"
		}

		roomBufs := h.liveBuffers[ev.RoomID]
		if roomBufs == nil {
			roomBufs = make(map[string]*liveStreamBuf)
			h.liveBuffers[ev.RoomID] = roomBufs
		}
		buf := roomBufs[streamKey]
		if buf == nil {
			buf = &liveStreamBuf{key: streamKey}
			roomBufs[streamKey] = buf
		}
		if stageExecId != "" {
			buf.stageExecId = stageExecId
		}
		if attemptId != "" {
			buf.attemptId = attemptId
		}
		buf.actorSlug = actorSlug
		if p := payloadStr(payload, "profileId"); p != "" {
			buf.profileId = p
		}
		if m := payloadStr(payload, "modelName"); m != "" {
			buf.modelName = m
		}
		buf.updatedAt = time.Now().UnixNano()
		buf.text.WriteString(delta)

		if buf.text.Len() > maxLiveBufferBytes {
			trimmed := tailValidUTF8(buf.text.String(), maxLiveBufferBytes)
			buf.text.Reset()
			buf.text.WriteString(trimmed)
		}

	case "stage.finished":
		if payload, ok := ev.Payload.(map[string]any); ok {
			stageExecId := payloadStr(payload, "stageExecId")
			if stageExecId != "" {
				if roomBufs := h.liveBuffers[ev.RoomID]; roomBufs != nil {
					for k, b := range roomBufs {
						if b.stageExecId == stageExecId {
							delete(roomBufs, k)
						}
					}
					if len(roomBufs) == 0 {
						delete(h.liveBuffers, ev.RoomID)
					}
				}
			}
		}

	case "run.completed", "run.failed", "run.waiting_hitl":
		delete(h.liveBuffers, ev.RoomID)
	}
}

func payloadStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func tailValidUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// SubscriberCount returns the number of active subscribers for roomID.
func (h *SSEHub) SubscriberCount(roomID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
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

	ch, replay, unsub := s.hub.SubscribeWithReplay(roomID)
	defer unsub()

	for _, ev := range replay {
		data, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data); err != nil {
			return
		}
	}
	if len(replay) > 0 {
		flusher.Flush()
	}

	s.hub.mu.Lock()
	pingInterval := s.hub.keepaliveInterval
	s.hub.mu.Unlock()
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
