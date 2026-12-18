package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
	"workmesh/internal/telemetry"
)

func TestRuntimeFullSpanTreeAndRedactedPayloads(t *testing.T) {
	secretLiteral := "secret_literal_value_778899"
	var round atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := round.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		emit := func(lines []string) {
			for _, ln := range lines {
				_, _ = fmt.Fprintln(w, ln)
				_, _ = fmt.Fprintln(w)
				if flusher != nil {
					flusher.Flush()
				}
			}
		}

		if cur == 1 {
			argsJSON, _ := json.Marshal(map[string]any{
				"role": "coder",
				"task": "Build widget with Bearer abcdef1234567890 and " + secretLiteral,
			})
			chunk, _ := json.Marshal(map[string]any{
				"model": "ds-trace-v1",
				"choices": []map[string]any{{
					"delta": map[string]any{
						"tool_calls": []map[string]any{{
							"index": 0, "id": "tc_1",
							"function": map[string]any{"name": "delegate", "arguments": string(argsJSON)},
						}},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{
					"prompt_tokens":           2200,
					"completion_tokens":       40,
					"prompt_cache_hit_tokens": 1100,
				},
			})
			emit([]string{"data: " + string(chunk), `data: [DONE]`})
			return
		}

		if cur == 2 {
			emit([]string{
				`data: {"model":"ds-trace-v1","choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc_2","function":{"name":"run_gate","arguments":"{\"cmd\":\"echo TRACE_GATE_PASS\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2500,"completion_tokens":25,"prompt_cache_hit_tokens":2000}}`,
				`data: [DONE]`,
			})
			return
		}

		synChunk, _ := json.Marshal(map[string]any{
			"model": "ds-trace-v1",
			"choices": []map[string]any{{
				"delta": map[string]any{
					"tool_calls": []map[string]any{{
						"index": 0, "id": "tc_3",
						"function": map[string]any{"name": "synthesize", "arguments": `{"summary":"All traced cleanly","artifact_key":"solution_report","content_md":"# Trace Verified","hitl":true}`},
					}},
				},
				"finish_reason": "tool_calls",
			}},
			"usage": map[string]any{
				"prompt_tokens":           2800,
				"completion_tokens":       35,
				"prompt_cache_hit_tokens": 2300,
			},
		})
		emit([]string{"data: " + string(synChunk), `data: [DONE]`})
	}))
	defer srv.Close()

	eval := &funcEvaluator{
		name: "gemini_decision",
		fn: func(_ context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
			switch {
			case hasQuestionID(req.Questions, "complexity"):
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"complexity": {Kind: "choice", Value: "needs_lead_plan", Confidence: 0.90},
					"task_clear": {Kind: "noul", Value: 0.50, Confidence: 0.90},
				})
			case hasQuestionID(req.Questions, "has_unverified_claim"):
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"has_unverified_claim": {Kind: "noul", Value: 0.05, Confidence: 0.95},
					"meets_requirements":   {Kind: "noul", Value: 0.95, Confidence: 0.95},
				})
			default:
				return gate.EvalResponse{}, fmt.Errorf("unexpected sys1 questions")
			}
		},
	}

	routerCfg := &playbook.SupervisorDecisionRouterConfig{
		Enabled:       boolPtr(true),
		MinConfidence: 0.85,
		IntakeTriage:  boolPtr(true),
		PostStepRoute: boolPtr(false),
		PreHITLAudit:  boolPtr(true),
	}
	extraProfiles := map[string]config.ProfileConfig{
		"deepseek_api": {
			Executor: "api",
			Provider: "openai_compatible",
			BaseURL:  srv.URL,
			Model:    "ds-trace-v1",
		},
	}

	var sseMu sync.Mutex
	var traceSSECount int

	eng, rm, _ := newSupervisorRouterTestEngine(t, eval, routerCfg, "native_go", extraProfiles, srv.Client(),
		func(ev domain.SSEEvent) {
			if ev.Type == "trace.span" {
				sseMu.Lock()
				traceSSECount++
				sseMu.Unlock()
			}
		},
		func(_ context.Context, req executor.ChainRequest, e *Engine) (executor.ChainResult, error) {
			_ = e.EnqueueSupervisorSteer(req.Room.ID, "Check edge case with "+secretLiteral)
			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Result: executor.ExecutionResult{
					ExecutorType: "mock", ModelName: "worker-model",
					RawOutput: "Worker completed widget",
				},
			}, nil
		},
	)

	// Re-configure engine tracer with explicit secret literal for test verification.
	eng.cfgMu.Lock()
	eng.cfg.CustomOpenAIAPIKey = secretLiteral
	eng.cfgMu.Unlock()
	eng.tracer = telemetry.NewTracer(telemetry.TracerOpts{
		Store:     eng.store,
		TracesDir: t.TempDir() + "/traces",
		Secrets:   []string{secretLiteral},
		OnEvent:   eng.emitEvent,
	})

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", run.Status)
	}

	spans, err := eng.store.ListTraceSpansByRun(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}

	kindCounts := map[string]int{}
	byID := map[string]domain.TraceSpan{}
	for _, sp := range spans {
		kindCounts[sp.SpanKind]++
		byID[sp.ID] = sp
	}

	for _, wantKind := range []string{
		domain.SpanKindRun,
		domain.SpanKindStage,
		domain.SpanKindAttempt,
		domain.SpanKindLeadRound,
		domain.SpanKindLeadTool,
		domain.SpanKindSystem0Gate,
		domain.SpanKindSystem1Router,
		domain.SpanKindHumanSteer,
		domain.SpanKindPMCurate,
	} {
		if kindCounts[wantKind] == 0 {
			t.Fatalf("expected at least 1 span of kind %q, got counts=%+v", wantKind, kindCounts)
		}
	}

	// Verify every non-root span points to an existing parent inside the same run trace.
	for _, sp := range spans {
		if sp.SpanKind == domain.SpanKindRun {
			continue
		}
		if _, ok := byID[sp.ParentSpanID]; !ok {
			t.Fatalf("orphan span %s (%s) references missing parent %q", sp.ID, sp.SpanKind, sp.ParentSpanID)
		}
	}

	sseMu.Lock()
	sseN := traceSSECount
	sseMu.Unlock()
	if sseN < len(spans) {
		t.Fatalf("expected SSE trace.span emitted for spans (%d < %d)", sseN, len(spans))
	}

	// Verify JSONL payload redaction across all recorded spans.
	payloads, err := eng.Tracer().FileStore().ReadRunPayloads(run.ID)
	if err != nil || len(payloads) == 0 {
		t.Fatalf("expected non-empty JSONL payloads, got %d err=%v", len(payloads), err)
	}
	for _, p := range payloads {
		joined := p.Prompt + p.ToolArgs + p.Output + p.SystemPrompt
		if strings.Contains(joined, secretLiteral) || strings.Contains(joined, "abcdef1234567890") {
			t.Fatalf("secret leaked in payload %s: %s", p.SpanID, joined)
		}
	}

	// Verify 0-token Analyzer counts cached & input tokens across rounds without double-counting native_lead attempt.
	analysis := telemetry.AnalyzeRunTrace(run, "sup_router_test", spans)
	if analysis.KPIs.TotalInputTokens != 7500 || analysis.KPIs.TotalCachedInputTokens != 5400 {
		t.Fatalf("unexpected token aggregation (expected in=7500 cached=5400): %+v", analysis.KPIs)
	}
	if analysis.KPIs.System0GateCount != 1 || analysis.KPIs.System1FastHops != 2 || analysis.KPIs.LeadRoundsCount != 3 || analysis.KPIs.ToolCallsCount != 3 {
		t.Fatalf("unexpected runtime KPIs: %+v", analysis.KPIs)
	}
}
