package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"workmesh/internal/domain"
)

func TestTraceEndpointsPayloadGuardAnalyzeCompareAndExports(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	rm := &domain.Room{Title: "Trace Server Room", PlaybookID: "lead-team-supervisor"}
	if err := env.store.CreateRoom(ctx, rm); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC().Add(-20 * time.Second)
	runA := &domain.Run{ID: "run_srv_a", RoomID: rm.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunCompleted, StartedAt: t0.Format(time.RFC3339Nano)}
	runB := &domain.Run{ID: "run_srv_b", RoomID: rm.ID, TriggerKind: domain.TriggerManualStage, Status: domain.RunCompleted, StartedAt: t0.Add(10 * time.Second).Format(time.RFC3339Nano)}
	if err := env.store.CreateRun(ctx, runA); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CreateRun(ctx, runB); err != nil {
		t.Fatal(err)
	}

	tracer := env.engine.Tracer()
	spA := tracer.RecordSpan(ctx, domain.TraceSpan{
		ID:          "spn_a_1",
		RunID:       runA.ID,
		RoomID:      rm.ID,
		SpanKind:    domain.SpanKindAttempt,
		Name:        "attempt.agy",
		RoleID:      "coder",
		DurationMs:  5000,
		ColdStartMs: 2500,
		InputTokens: 3000,
		CostUSD:     0.02,
	}, &domain.TracePayload{
		Prompt: "Run A prompt with sk-" + "abc1234567890abcdef123",
		Output: "Run A output",
	})
	_ = tracer.RecordSpan(ctx, domain.TraceSpan{
		ID:                "spn_b_1",
		RunID:             runB.ID,
		RoomID:            rm.ID,
		SpanKind:          domain.SpanKindLeadRound,
		Name:              "lead.round.1",
		RoleID:            "lead",
		DurationMs:        1200,
		TTFTMs:            80,
		InputTokens:       2000,
		CachedInputTokens: 1600,
		CostUSD:           0.004,
	}, &domain.TracePayload{
		Prompt: "Run B prompt",
		Output: "Run B output",
	})

	// 1. Fetch latest trace
	resp, raw := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm.ID+"/runs/latest/trace", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET latest trace failed: %d %s", resp.StatusCode, string(raw))
	}
	var traceBody struct {
		Run      domain.Run          `json:"run"`
		Spans    []domain.TraceSpan  `json:"spans"`
		Analysis domain.TraceAnalysis `json:"analysis"`
	}
	if err := json.Unmarshal(raw, &traceBody); err != nil || traceBody.Run.ID != runB.ID || len(traceBody.Spans) != 1 {
		t.Fatalf("unexpected latest trace body: %+v err=%v", traceBody, err)
	}

	// 2. Payload fetch + redaction + cross-run 403 guard
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm.ID+"/runs/"+runA.ID+"/trace/payload?ref="+url.QueryEscape(spA.PayloadRef), nil, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), "sk-abc123") || !strings.Contains(string(raw), "Run A output") {
		t.Fatalf("unexpected payload response %d: %s", resp.StatusCode, string(raw))
	}
	// Cross-run access MUST be blocked!
	resp, _ = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm.ID+"/runs/"+runB.ID+"/trace/payload?ref="+url.QueryEscape(spA.PayloadRef), nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-run payload ref, got %d", resp.StatusCode)
	}

	// 3. Analyze & Compare endpoints
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm.ID+"/runs/"+runA.ID+"/trace/analyze", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "HIGH_CLI_COLD_START") {
		t.Fatalf("expected HIGH_CLI_COLD_START in analyze output %d: %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm.ID+"/trace/compare?runA="+runA.ID+"&runB="+runB.ID, nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"verdict":"improved"`) {
		t.Fatalf("expected improved verdict in compare %d: %s", resp.StatusCode, string(raw))
	}

	// 4. Exports: json, jsonl, chrome
	for _, fmtName := range []string{"json", "jsonl", "chrome"} {
		r, body := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm.ID+"/runs/"+runA.ID+"/trace/export?format="+fmtName, nil, nil)
		if r.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("export format=%s failed %d: %s", fmtName, r.StatusCode, string(body))
		}
		if fmtName == "chrome" && !strings.Contains(string(body), "traceEvents") {
			t.Fatalf("expected traceEvents in chrome export: %s", string(body))
		}
	}
}
