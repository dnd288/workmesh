package telemetry

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"workmesh/internal/domain"
)

// TraceSpanSink persists lightweight span indexes & KPIs (e.g., *store.Store).
type TraceSpanSink interface {
	InsertTraceSpan(ctx context.Context, sp *domain.TraceSpan) error
}

// TracerOpts configures the unified Tracer fan-out pipeline.
type TracerOpts struct {
	Store           TraceSpanSink
	TracesDir       string
	OTLP            *Client
	OnEvent         func(domain.SSEEvent)
	Secrets         []string
	Logger          *slog.Logger
	MaxPayloadBytes int
}

// Tracer fans out every span to: SQLite index + JSONL debug payload store + live SSE + optional OTLP.
type Tracer struct {
	store     TraceSpanSink
	fileStore *TraceFileStore
	otlp      *Client
	redactor  *Redactor
	logger    *slog.Logger

	eventMu sync.RWMutex
	onEvent func(domain.SSEEvent)

	lastPruneUnix atomic.Int64
}

// NewOperationalLogger returns a structured JSON slog.Logger whose string attributes are auto-redacted.
func NewOperationalLogger(w io.Writer, redactor *Redactor) *slog.Logger {
	if w == nil {
		w = os.Stderr
	}
	if redactor == nil {
		redactor = NewRedactor()
	}
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: slog.LevelInfo,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Value.Kind() == slog.KindString {
				return slog.String(a.Key, redactor.Redact(a.Value.String()))
			}
			return a
		},
	})
	return slog.New(h)
}

// NewTracer constructs a unified Tracer from opts.
func NewTracer(opts TracerOpts) *Tracer {
	redactor := NewRedactor(opts.Secrets...)
	var fs *TraceFileStore
	if strings.TrimSpace(opts.TracesDir) != "" {
		fs = NewTraceFileStore(opts.TracesDir, redactor)
		if opts.MaxPayloadBytes > 0 {
			fs.SetMaxPayloadBytes(opts.MaxPayloadBytes)
		}
	}
	logger := opts.Logger
	if logger == nil {
		logger = NewOperationalLogger(os.Stderr, redactor)
	}
	return &Tracer{
		store:     opts.Store,
		fileStore: fs,
		otlp:      opts.OTLP,
		redactor:  redactor,
		logger:    logger,
		onEvent:   opts.OnEvent,
	}
}

func (t *Tracer) SetEventSink(fn func(domain.SSEEvent)) {
	if t == nil {
		return
	}
	t.eventMu.Lock()
	t.onEvent = fn
	t.eventMu.Unlock()
}

func (t *Tracer) FileStore() *TraceFileStore {
	if t == nil {
		return nil
	}
	return t.fileStore
}

func (t *Tracer) Redactor() *Redactor {
	if t == nil {
		return NewRedactor()
	}
	return t.redactor
}

func (t *Tracer) Logger() *slog.Logger {
	if t == nil || t.logger == nil {
		return slog.Default()
	}
	return t.logger
}

func (t *Tracer) OTLP() *Client {
	if t == nil {
		return nil
	}
	return t.otlp
}

// RecordSpan normalizes, scrubs secrets, stores payload -> SQLite index -> SSE -> optional OTLP.
func (t *Tracer) RecordSpan(ctx context.Context, sp domain.TraceSpan, payload *domain.TracePayload) domain.TraceSpan {
	if t == nil {
		return sp
	}
	now := time.Now().UTC()
	if strings.TrimSpace(sp.ID) == "" {
		sp.ID = domain.NewID("spn")
	}
	if strings.TrimSpace(sp.TraceID) == "" {
		sp.TraceID = sp.RunID
	}

	var startT, endT time.Time
	if strings.TrimSpace(sp.StartedAt) != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, sp.StartedAt); err == nil {
			startT = parsed
		}
	}
	if strings.TrimSpace(sp.EndedAt) != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, sp.EndedAt); err == nil {
			endT = parsed
		}
	}
	if startT.IsZero() && !endT.IsZero() && sp.DurationMs > 0 {
		startT = endT.Add(-time.Duration(sp.DurationMs) * time.Millisecond)
	}
	if startT.IsZero() && sp.DurationMs > 0 {
		endT = now
		startT = endT.Add(-time.Duration(sp.DurationMs) * time.Millisecond)
	}
	if startT.IsZero() {
		startT = now
	}
	if endT.IsZero() || endT.Before(startT) {
		if sp.DurationMs > 0 {
			endT = startT.Add(time.Duration(sp.DurationMs) * time.Millisecond)
		} else {
			endT = startT
		}
	}
	sp.StartedAt = startT.UTC().Format(time.RFC3339Nano)
	sp.EndedAt = endT.UTC().Format(time.RFC3339Nano)
	if sp.DurationMs <= 0 {
		sp.DurationMs = endT.Sub(startT).Milliseconds()
		if sp.DurationMs < 0 {
			sp.DurationMs = 0
		}
	}

	if sp.ErrorMessage != "" {
		sp.ErrorMessage = t.redactor.Redact(sp.ErrorMessage)
	}
	if strings.TrimSpace(sp.Status) == "" {
		if sp.ErrorMessage != "" {
			sp.Status = domain.SpanStatusError
		} else {
			sp.Status = domain.SpanStatusOK
		}
	}
	if len(sp.Attributes) > 0 {
		clean := make(map[string]any, len(sp.Attributes))
		for k, v := range sp.Attributes {
			if s, ok := v.(string); ok {
				clean[k] = t.redactor.Redact(s)
			} else {
				clean[k] = v
			}
		}
		sp.Attributes = clean
	}

	if payload != nil && t.fileStore != nil && sp.RunID != "" {
		p := *payload
		p.SpanID = sp.ID
		p.RunID = sp.RunID
		p.RoomID = sp.RoomID
		p.SpanKind = sp.SpanKind
		p.Name = sp.Name
		p.Timestamp = sp.EndedAt
		if ref, err := t.fileStore.AppendPayload(p); err == nil && ref != "" {
			sp.PayloadRef = ref
		} else if err != nil && t.logger != nil {
			t.logger.Warn("trace.payload.write_failed", "run_id", sp.RunID, "span_id", sp.ID, "error", err.Error())
		}
	}

	dbCtx := ctx
	if dbCtx == nil || dbCtx.Err() != nil {
		dbCtx = context.Background()
	}
	if t.store != nil && sp.RunID != "" && sp.RoomID != "" {
		if err := t.store.InsertTraceSpan(dbCtx, &sp); err != nil && t.logger != nil {
			t.logger.Warn("trace.span.insert_failed", "run_id", sp.RunID, "span_id", sp.ID, "error", err.Error())
		}
	}

	t.eventMu.RLock()
	emit := t.onEvent
	t.eventMu.RUnlock()
	if emit != nil && sp.RoomID != "" {
		emit(domain.SSEEvent{
			Type:    "trace.span",
			RoomID:  sp.RoomID,
			Payload: sp,
		})
	}

	if t.otlp != nil && t.otlp.IsEnabled() {
		attrs := map[string]any{
			"workmesh.room_id":       sp.RoomID,
			"workmesh.run_id":        sp.RunID,
			"workmesh.span_kind":     sp.SpanKind,
			"workmesh.role_id":       sp.RoleID,
			"workmesh.profile_id":    sp.ProfileID,
			"workmesh.stage_exec_id": sp.StageExecID,
			"workmesh.attempt_id":    sp.AttemptID,
			"workmesh.ttft_ms":       sp.TTFTMs,
			"workmesh.cold_start_ms": sp.ColdStartMs,
			"workmesh.cost_usd":      sp.CostUSD,
		}
		if sp.ExecutorType != "" {
			attrs["gen_ai.system"] = sp.ExecutorType
		}
		if sp.ModelName != "" {
			attrs["gen_ai.request.model"] = sp.ModelName
		}
		if sp.InputTokens > 0 {
			attrs["gen_ai.usage.input_tokens"] = sp.InputTokens
		}
		if sp.CachedInputTokens > 0 {
			attrs["gen_ai.usage.cache_read_input_tokens"] = sp.CachedInputTokens
		}
		if sp.OutputTokens > 0 {
			attrs["gen_ai.usage.output_tokens"] = sp.OutputTokens
		}
		for k, v := range sp.Attributes {
			attrs["workmesh.attr."+k] = v
		}
		var spanErr error
		if sp.Status == domain.SpanStatusError && sp.ErrorMessage != "" {
			spanErr = &spanErrMsg{msg: sp.ErrorMessage}
		}
		t.otlp.EmitSpan(dbCtx, Span{
			TraceID:      sp.TraceID,
			SpanID:       sp.ID,
			ParentSpanID: sp.ParentSpanID,
			Name:         sp.Name,
			StartTime:    startT,
			EndTime:      endT,
			Attributes:   attrs,
			Err:          spanErr,
		})
	}

	return sp
}

type spanErrMsg struct{ msg string }

func (e *spanErrMsg) Error() string { return e.msg }

// PruneAsync trims old JSONL files at most once every 10 minutes without blocking callers.
func (t *Tracer) PruneAsync() {
	if t == nil || t.fileStore == nil {
		return
	}
	nowUnix := time.Now().Unix()
	prev := t.lastPruneUnix.Load()
	if nowUnix-prev < 600 {
		return
	}
	if !t.lastPruneUnix.CompareAndSwap(prev, nowUnix) {
		return
	}
	go func() {
		if removed, err := t.fileStore.Prune(DefaultRetentionAge, DefaultMaxTraceFiles); err != nil && t.logger != nil {
			t.logger.Warn("trace.prune_failed", "error", err.Error())
		} else if removed > 0 && t.logger != nil {
			t.logger.Info("trace.pruned", "removed_files", removed)
		}
	}()
}
