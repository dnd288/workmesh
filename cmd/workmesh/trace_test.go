package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workmesh/internal/domain"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
)

func TestCLITraceWaterfallAnalyzeComparePayloadAndExport(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "workmesh.db")
	tracesDir := filepath.Join(tmp, "traces")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rm := &domain.Room{Title: "CLI Trace Room", PlaybookID: "lead-team-supervisor"}
	if err := st.CreateRoom(ctx, rm); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Add(-15 * time.Second)
	r1 := &domain.Run{ID: "run_cli_1", RoomID: rm.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunCompleted, StartedAt: t0.Format(time.RFC3339Nano)}
	r2 := &domain.Run{ID: "run_cli_2", RoomID: rm.ID, TriggerKind: domain.TriggerManualStage, Status: domain.RunCompleted, StartedAt: t0.Add(5 * time.Second).Format(time.RFC3339Nano)}
	_ = st.CreateRun(ctx, r1)
	_ = st.CreateRun(ctx, r2)

	tr := telemetry.NewTracer(telemetry.TracerOpts{Store: st, TracesDir: tracesDir})
	tr.RecordSpan(ctx, domain.TraceSpan{
		ID: r1.ID, RunID: r1.ID, RoomID: rm.ID, SpanKind: domain.SpanKindRun, Name: "run.sup", DurationMs: 4000,
	}, nil)
	tr.RecordSpan(ctx, domain.TraceSpan{
		ID: "spn_c1", RunID: r1.ID, RoomID: rm.ID, ParentSpanID: r1.ID, SpanKind: domain.SpanKindAttempt, Name: "attempt.agy", RoleID: "coder", DurationMs: 3000, ColdStartMs: 1800, InputTokens: 2200,
	}, &domain.TracePayload{Prompt: "hello sk-" + "abc1234567890abcdef12", Output: "world"})
	tr.RecordSpan(ctx, domain.TraceSpan{
		ID: r2.ID, RunID: r2.ID, RoomID: rm.ID, SpanKind: domain.SpanKindRun, Name: "run.sup", DurationMs: 1000,
	}, nil)
	_ = st.Close()

	// 1. Room auto-latest + waterfall + bottlenecks
	var out, errBuf bytes.Buffer
	rc := runCLI([]string{"trace", "--db", dbPath, "--traces-dir", tracesDir, "--room", rm.ID, "--analyze"}, &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "run_cli_2") {
		t.Fatalf("cli trace --room failed rc=%d out=%s err=%s", rc, out.String(), errBuf.String())
	}

	// 2. Explicit run + payload
	out.Reset()
	errBuf.Reset()
	rc = runCLI([]string{"trace", "--db", dbPath, "--traces-dir", tracesDir, "--payload", "spn_c1", r1.ID}, &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "REDACTED_API_KEY") {
		t.Fatalf("cli trace --payload failed rc=%d out=%s err=%s", rc, out.String(), errBuf.String())
	}

	// 3. Compare runA vs runB
	out.Reset()
	errBuf.Reset()
	rc = runCLI([]string{"trace", "--db", dbPath, "--traces-dir", tracesDir, "--compare", r2.ID, r1.ID}, &out, &errBuf)
	if rc != 0 || !strings.Contains(out.String(), "IMPROVED") {
		t.Fatalf("cli trace --compare failed rc=%d out=%s err=%s", rc, out.String(), errBuf.String())
	}

	// 4. Chrome trace export to file
	chromeOut := filepath.Join(tmp, "chrome.json")
	out.Reset()
	errBuf.Reset()
	rc = runCLI([]string{"trace", "--db", dbPath, "--traces-dir", tracesDir, "--export", "chrome", "-o", chromeOut, r1.ID}, &out, &errBuf)
	if rc != 0 {
		t.Fatalf("cli trace --export chrome failed rc=%d err=%s", rc, errBuf.String())
	}
	b, _ := os.ReadFile(chromeOut)
	if !strings.Contains(string(b), "traceEvents") {
		t.Fatalf("expected valid chrome trace file, got %s", string(b))
	}
}
