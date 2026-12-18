package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workmesh/internal/domain"
)

type memSpanSink struct {
	mu    sync.Mutex
	spans []domain.TraceSpan
}

func (m *memSpanSink) InsertTraceSpan(_ context.Context, sp *domain.TraceSpan) error {
	m.mu.Lock()
	m.spans = append(m.spans, *sp)
	m.mu.Unlock()
	return nil
}

func TestRedactorAndCapUTF8(t *testing.T) {
	secret := "my_super_secret_token_987654"
	r := NewRedactor(secret)

	raw := "Authorization: Bearer abcdef1234567890\nkey=sk-proj-abc1234567890abcdef123\n" +
		"gkey=AIzaSyA12345678901234567890123456\nwm=wm_0123456789abcdef0123456789abcdef0123456789abcdef\n" +
		"lit=" + secret
	redacted := r.Redact(raw)
	for _, leak := range []string{"abcdef1234567890", "sk-proj-", "AIzaSyA", "wm_0123456789", secret} {
		if strings.Contains(redacted, leak) {
			t.Fatalf("expected %q to be redacted in:\n%s", leak, redacted)
		}
	}

	// Verify UTF-8 safe truncation on multi-byte Vietnamese text.
	vn := strings.Repeat("Tiếng Việt tối ưu hóa ", 300)
	capped, truncated := r.CapAndRedact(vn, 128)
	if !truncated || len(capped) > 128 || !strings.HasSuffix(capped, "[truncated]") {
		t.Fatalf("unexpected truncation len=%d truncated=%v", len(capped), truncated)
	}
}

func TestTraceFileStoreAppendReadTraversalAndPrune(t *testing.T) {
	dir := t.TempDir()
	r := NewRedactor("literal_secret_abcdef")
	fs := NewTraceFileStore(dir, r)

	ref, err := fs.AppendPayload(domain.TracePayload{
		SpanID: "spn_1",
		RunID:  "run_1",
		RoomID: "rm_1",
		Prompt: "Bearer tok123456789 and literal_secret_abcdef",
		Output: "done cleanly",
	})
	if err != nil {
		t.Fatalf("AppendPayload failed: %v", err)
	}
	if ref != "run_1#spn_1" {
		t.Fatalf("unexpected ref %q", ref)
	}

	got, err := fs.ReadPayload(ref)
	if err != nil {
		t.Fatalf("ReadPayload failed: %v", err)
	}
	if strings.Contains(got.Prompt, "tok123456789") || strings.Contains(got.Prompt, "literal_secret_abcdef") {
		t.Fatalf("expected secrets scrubbed in stored payload, got %q", got.Prompt)
	}

	// Path traversal MUST be rejected.
	if _, err := fs.ReadPayload("../etc/passwd#spn_1"); err == nil {
		t.Fatalf("expected traversal rejection")
	}
	if _, err := fs.ReadRunPayloads("../../secret"); err == nil {
		t.Fatalf("expected runId traversal rejection")
	}

	// Retention prune by maxFiles.
	for i := 0; i < 4; i++ {
		runID := "run_old_" + string(rune('a'+i))
		if _, err := fs.AppendPayload(domain.TracePayload{SpanID: "spn_x", RunID: runID, Prompt: "hi"}); err != nil {
			t.Fatal(err)
		}
		// Stagger mtime deterministically
		p := filepath.Join(dir, runID+".jsonl")
		ts := time.Now().Add(-time.Duration(10-i) * time.Minute)
		_ = os.Chtimes(p, ts, ts)
	}
	removed, err := fs.Prune(DefaultRetentionAge, 2)
	if err != nil || removed < 3 {
		t.Fatalf("expected prune removed >=3 files leaving 2 newest, got removed=%d err=%v", removed, err)
	}
}

func TestUnifiedTracerFanOutSQLiteJSONLSSEAndOTLP(t *testing.T) {
	var otlpHits int
	var otlpBody []byte
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otlpHits++
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		otlpBody = buf.Bytes()
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	otlp := NewClient(srv.URL)
	sink := &memSpanSink{}
	var sseEvents []domain.SSEEvent
	var sseMu sync.Mutex

	var logBuf bytes.Buffer
	redactor := NewRedactor("super_secret_val_99")
	logger := NewOperationalLogger(&logBuf, redactor)

	tracer := NewTracer(TracerOpts{
		Store:     sink,
		TracesDir: t.TempDir(),
		OTLP:      otlp,
		Secrets:   []string{"super_secret_val_99"},
		Logger:    logger,
		OnEvent: func(ev domain.SSEEvent) {
			sseMu.Lock()
			sseEvents = append(sseEvents, ev)
			sseMu.Unlock()
		},
	})

	logger.Info("http.test", "secret", "super_secret_val_99")
	if strings.Contains(logBuf.String(), "super_secret_val_99") {
		t.Fatalf("expected operational slog output redacted, got %s", logBuf.String())
	}

	sp := tracer.RecordSpan(context.Background(), domain.TraceSpan{
		ID:                "spn_lead_1",
		RunID:             "run_abc",
		RoomID:            "rm_abc",
		SpanKind:          domain.SpanKindLeadRound,
		Name:              "lead.round.1",
		RoleID:            "lead",
		ProfileID:         "deepseek_api",
		ExecutorType:      "native_lead",
		ModelName:         "deepseek-chat",
		DurationMs:        420,
		TTFTMs:            95,
		InputTokens:       3000,
		CachedInputTokens: 2100,
		OutputTokens:      150,
		CostUSD:           0.0021,
	}, &domain.TracePayload{
		SystemPrompt: "System prompt",
		Prompt:       "Secret key sk-" + "abc1234567890abcdef12",
		Output:       "Final text",
	})

	if sp.PayloadRef == "" || len(sink.spans) != 1 {
		t.Fatalf("expected SQLite sink + PayloadRef populated, got ref=%q spans=%d", sp.PayloadRef, len(sink.spans))
	}
	sseMu.Lock()
	if len(sseEvents) != 1 || sseEvents[0].Type != "trace.span" {
		t.Fatalf("expected 1 SSE trace.span event, got %+v", sseEvents)
	}
	sseMu.Unlock()

	if err := otlp.Shutdown(context.Background()); err != nil {
		t.Fatalf("otlp shutdown: %v", err)
	}
	mu.Lock()
	if otlpHits == 0 || !strings.Contains(string(otlpBody), "gen_ai.usage.cache_read_input_tokens") {
		t.Fatalf("expected OTLP GenAI attributes forwarded, hits=%d body=%s", otlpHits, string(otlpBody))
	}
	mu.Unlock()
}

func TestAnalyzerBottlenecksCompareAndChromeTrace(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	runA := domain.Run{
		ID:         "run_a",
		RoomID:     "rm_1",
		Status:     domain.RunCompleted,
		StartedAt:  t0.Format(time.RFC3339Nano),
		FinishedAt: t0.Add(10 * time.Second).Format(time.RFC3339Nano),
	}

	// Simulate native_lead parent attempt + child rounds (should NOT double-count tokens!) + CLI cold start + System 0 gate.
	spansA := []domain.TraceSpan{
		{ID: "run_a", RunID: "run_a", RoomID: "rm_1", SpanKind: domain.SpanKindRun, Name: "run.sup", Status: domain.SpanStatusOK, StartedAt: t0.Format(time.RFC3339Nano), EndedAt: t0.Add(10 * time.Second).Format(time.RFC3339Nano), DurationMs: 10000},
		{ID: "att_lead", RunID: "run_a", RoomID: "rm_1", ParentSpanID: "run_a", AttemptID: "att_lead", SpanKind: domain.SpanKindAttempt, Name: "native_lead.lead", RoleID: "lead", ExecutorType: "native_lead", Status: domain.SpanStatusOK, StartedAt: t0.Format(time.RFC3339Nano), EndedAt: t0.Add(4 * time.Second).Format(time.RFC3339Nano), DurationMs: 4000, InputTokens: 9000, CachedInputTokens: 600, CostUSD: 0.05},
		{ID: "rnd_1", RunID: "run_a", RoomID: "rm_1", ParentSpanID: "att_lead", AttemptID: "att_lead", SpanKind: domain.SpanKindLeadRound, Name: "lead.round.1", RoleID: "lead", ExecutorType: "native_lead", Status: domain.SpanStatusOK, DurationMs: 1500, TTFTMs: 200, InputTokens: 3000, CachedInputTokens: 200, CostUSD: 0.01},
		{ID: "rnd_2", RunID: "run_a", RoomID: "rm_1", ParentSpanID: "att_lead", AttemptID: "att_lead", SpanKind: domain.SpanKindLeadRound, Name: "lead.round.2", RoleID: "lead", ExecutorType: "native_lead", Status: domain.SpanStatusOK, DurationMs: 2500, TTFTMs: 300, InputTokens: 7500, CachedInputTokens: 400, CostUSD: 0.04},
		{ID: "att_cli_fail", RunID: "run_a", RoomID: "rm_1", ParentSpanID: "run_a", SpanKind: domain.SpanKindAttempt, Name: "agy.architect", RoleID: "architect", ExecutorType: "agy", Status: domain.SpanStatusFallback, StartedAt: t0.Add(4 * time.Second).Format(time.RFC3339Nano), EndedAt: t0.Add(10 * time.Second).Format(time.RFC3339Nano), DurationMs: 6000, ColdStartMs: 4500, TTFTMs: 4600, InputTokens: 2000, CostUSD: 0.02},
		{ID: "sys0_1", RunID: "run_a", RoomID: "rm_1", ParentSpanID: "run_a", SpanKind: domain.SpanKindSystem0Gate, Name: "system0.go_test", Status: domain.SpanStatusOK, DurationMs: 500},
	}

	anA := AnalyzeRunTrace(runA, "lead-team-supervisor", spansA)
	// Tokens must be 3000 + 7500 + 2000 = 12500 (NOT double-counting att_lead's 9000!).
	if anA.KPIs.TotalInputTokens != 12500 {
		t.Fatalf("expected non-double-counted TotalInputTokens=12500, got %d", anA.KPIs.TotalInputTokens)
	}
	if anA.KPIs.RetryCount != 1 || anA.KPIs.FallbackCount != 1 || anA.KPIs.System0GateCount != 1 {
		t.Fatalf("unexpected KPIs: %+v", anA.KPIs)
	}

	codes := map[string]bool{}
	for _, b := range anA.Bottlenecks {
		codes[b.Code] = true
	}
	for _, want := range []string{"HIGH_CLI_COLD_START", "LOW_PROMPT_CACHE_HIT", "TOKEN_SPIKE_BLOAT", "RETRY_FALLBACK_WASTE", "SLOW_CRITICAL_SPAN", "SYSTEM01_SAVINGS"} {
		if !codes[want] {
			t.Fatalf("expected bottleneck %s detected, got %+v", want, anA.Bottlenecks)
		}
	}

	// Run B improved: faster, higher cache hit, cheaper, 0 errors.
	runB := domain.Run{
		ID:         "run_b",
		RoomID:     "rm_1",
		Status:     domain.RunCompleted,
		StartedAt:  t0.Format(time.RFC3339Nano),
		FinishedAt: t0.Add(4 * time.Second).Format(time.RFC3339Nano),
	}
	spansB := []domain.TraceSpan{
		{ID: "run_b", RunID: "run_b", RoomID: "rm_1", SpanKind: domain.SpanKindRun, Name: "run.sup", Status: domain.SpanStatusOK, DurationMs: 4000},
		{ID: "rnd_b1", RunID: "run_b", RoomID: "rm_1", ParentSpanID: "run_b", SpanKind: domain.SpanKindLeadRound, Name: "lead.round.1", RoleID: "lead", Status: domain.SpanStatusOK, DurationMs: 2000, TTFTMs: 100, InputTokens: 5000, CachedInputTokens: 4000, CostUSD: 0.01},
	}
	anB := AnalyzeRunTrace(runB, "lead-team-supervisor", spansB)
	cmp := CompareRunTraces(anA, anB)
	if cmp.Verdict != "improved" || cmp.WallTimeMs.Delta >= 0 || cmp.CostUSD.Delta >= 0 {
		t.Fatalf("expected improved comparison verdict, got %+v", cmp)
	}

	chromeBytes, err := ExportChromeTrace(runA, spansA)
	if err != nil {
		t.Fatalf("ExportChromeTrace failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(chromeBytes, &parsed); err != nil || parsed["traceEvents"] == nil {
		t.Fatalf("invalid chrome trace JSON: %v %s", err, string(chromeBytes))
	}
}
