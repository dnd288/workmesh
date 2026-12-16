package gate

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/playbook"
)

func sampleTriageRequest() EvalRequest {
	return EvalRequest{
		State: "dotnet test failed\nTestFoo.cs(12): error CS1002: ; expected",
		Questions: []playbook.DecisionQuestion{
			{
				ID:     "root_cause",
				Kind:   "choice",
				Prompt: "Primary cause of dotnet test failure?",
				Options: map[string]string{
					"code_bug":  "C# compile or domain bug",
					"spec_flaw": "Design spec contradiction",
					"env_error": "SDK/tool missing",
				},
			},
			{
				ID:     "safe_auto_retry",
				Kind:   "noul",
				Prompt: "Is this clear for automated retry?",
			},
			{
				ID:     "risk_level",
				Kind:   "score",
				Prompt: "Severity level?",
				Scale:  []string{"low", "medium", "high", "critical"},
			},
		},
		Routes: []playbook.DecisionRoute{
			{
				When: "root_cause == 'code_bug' && min_confidence >= 0.70 && safe_auto_retry >= 0.65",
				Goto: "continue_inner_loop(implement_tdd)",
			},
			{
				When: "root_cause == 'spec_flaw' && min_confidence >= 0.70",
				Goto: "continue_outer_loop(design_spec)",
			},
			{
				Default: "escalate_hitl",
			},
		},
	}
}

func TestJevClientPrimitivesCostMathAndRouting(t *testing.T) {
	var capturedHeader string
	var capturedPath string
	var capturedAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		capturedAuth = r.Header.Get("Authorization")
		capturedHeader = r.Header.Get(JevLongContextHeader)

		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("decode jev req: %v", err)
		}
		qs := req["questions"].(map[string]any)
		if qs["root_cause"].(map[string]any)["type"] != "choice" {
			t.Fatalf("expected root_cause type=choice")
		}
		if qs["safe_auto_retry"].(map[string]any)["type"] != "noul" {
			t.Fatalf("expected safe_auto_retry type=noul")
		}
		if qs["risk_level"].(map[string]any)["type"] != "score" {
			t.Fatalf("expected risk_level type=score")
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "jev-latest",
			"results": {
				"root_cause": {
					"choice": "code_bug",
					"confidence": 0.88,
					"probabilities": {"code_bug": 0.88, "spec_flaw": 0.08, "env_error": 0.04}
				},
				"safe_auto_retry": {
					"probability": 0.82
				},
				"risk_level": {
					"score": 0.35,
					"confidence": 0.76,
					"probabilities": {"low": 0.15, "medium": 0.76, "high": 0.09, "critical": 0.0}
				}
			},
			"usage": {
				"prompt_tokens": 500000
			}
		}`))
	}))
	defer srv.Close()

	client := NewJevClient(srv.URL, "jev-test-key", "jev-latest", 5*time.Second)
	resp, err := client.Evaluate(context.Background(), sampleTriageRequest())
	if err != nil {
		t.Fatalf("JevClient.Evaluate error: %v", err)
	}

	if capturedPath != "/systemone" {
		t.Fatalf("expected POST /systemone, got %s", capturedPath)
	}
	if capturedAuth != "Bearer jev-test-key" {
		t.Fatalf("unexpected Authorization header: %q", capturedAuth)
	}
	if capturedHeader != "" {
		t.Fatalf("expected no long context header when AllowLongContext=false, got %q", capturedHeader)
	}
	if resp.Provider != "jev" {
		t.Fatalf("expected provider=jev, got %s", resp.Provider)
	}
	if resp.ChosenRoute != "continue_inner_loop(implement_tdd)" {
		t.Fatalf("expected chosen route continue_inner_loop(implement_tdd), got %q", resp.ChosenRoute)
	}
	if math.Abs(resp.MinConfidence-0.76) > 1e-6 {
		t.Fatalf("expected min_confidence=0.76, got %v", resp.MinConfidence)
	}
	// 500,000 * $0.042 / 1,000,000 = $0.021
	if resp.InputTokens != 500000 || math.Abs(resp.CostUSD-0.021) > 1e-9 {
		t.Fatalf("unexpected usage/cost: tokens=%d cost=%v", resp.InputTokens, resp.CostUSD)
	}
	if resp.LongContextUsed {
		t.Fatalf("expected LongContextUsed=false")
	}
}

func TestJevClientContextTrimming64kAndLongContext262k(t *testing.T) {
	var sentState string
	var sentQuestion string
	var gotLongHeader string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLongHeader = r.Header.Get(JevLongContextHeader)
		body, _ := io.ReadAll(r.Body)
		var req struct {
			State     string `json:"state"`
			Questions map[string]struct {
				Instructions string `json:"instructions"`
			} `json:"questions"`
		}
		_ = json.Unmarshal(body, &req)
		sentState = req.State
		sentQuestion = req.Questions["matches_canon"].Instructions

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"results": {
				"matches_canon": {"value": 0.90, "confidence": 0.90}
			},
			"usage": {"input_tokens": 1000000}
		}`))
	}))
	defer srv.Close()

	// 320KB state (~80k tokens) + 160KB question (~40k tokens)
	hugeState := "HEAD_CONTEXT\n" + strings.Repeat("middle line\n", 26000) + "\nFATAL_ERROR_TAIL"
	hugePrompt := "PROMPT_HEAD\n" + strings.Repeat("instruction detail\n", 8500) + "\nPROMPT_TAIL"

	req := EvalRequest{
		State: hugeState,
		Questions: []playbook.DecisionQuestion{
			{ID: "matches_canon", Kind: "noul", Prompt: hugePrompt},
		},
		Routes: []playbook.DecisionRoute{
			{When: "matches_canon >= 0.85", Goto: "archive_and_merge"},
			{Default: "hitl_approval"},
		},
		AllowLongContext: false,
	}

	client := NewJevClient(srv.URL, "jev-key", "", 5*time.Second)

	// 1. Standard mode: capped at 64k state, 32k question, NO long-context header
	resp, err := client.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatalf("standard evaluate error: %v", err)
	}
	if gotLongHeader != "" {
		t.Fatalf("expected empty %s header when AllowLongContext=false", JevLongContextHeader)
	}
	if EstimateTokens(sentState) > DefaultMaxStateTokens || resp.StateTokensEst > DefaultMaxStateTokens {
		t.Fatalf("expected state trimmed <= %d tokens, got sent=%d est=%d", DefaultMaxStateTokens, EstimateTokens(sentState), resp.StateTokensEst)
	}
	if !strings.HasPrefix(sentState, "HEAD_CONTEXT") || !strings.HasSuffix(sentState, "FATAL_ERROR_TAIL") {
		t.Fatalf("expected trimmed state to preserve head and error tail")
	}
	if EstimateTokens(sentQuestion) > DefaultMaxQuestionTokens {
		t.Fatalf("expected question trimmed <= %d tokens, got %d", DefaultMaxQuestionTokens, EstimateTokens(sentQuestion))
	}
	if math.Abs(resp.CostUSD-0.042) > 1e-9 {
		t.Fatalf("expected CostUSD=0.042 for 1M input_tokens, got %v", resp.CostUSD)
	}

	// 2. Long-context mode: sends header and preserves full 80k-token state (under 262k)
	req.AllowLongContext = true
	resp2, err := client.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatalf("long-context evaluate error: %v", err)
	}
	if gotLongHeader != "true" {
		t.Fatalf("expected %s=true, got %q", JevLongContextHeader, gotLongHeader)
	}
	if !resp2.LongContextUsed {
		t.Fatalf("expected LongContextUsed=true")
	}
	if sentState != hugeState {
		t.Fatalf("expected 80k-token state to pass untrimmed under 262k ceiling")
	}
}

func TestChainedEvaluatorFallback503ToLLMToOffline(t *testing.T) {
	req := EvalRequest{
		State: "dotnet test failed with compile error",
		Questions: []playbook.DecisionQuestion{
			{ID: "matches_canon", Kind: "noul", Prompt: "Matches canon?"},
		},
		Routes: []playbook.DecisionRoute{
			{When: "matches_canon >= 0.85", Goto: "archive_and_merge"},
			{Default: "hitl_approval"},
		},
	}

	// 1. Jev returns 503 -> FallbackLLMEvaluator succeeds via /chat/completions
	var jevCalls atomic.Int32
	jev503 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jevCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("service unavailable"))
	}))
	defer jev503.Close()

	llmOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Fatalf("expected /chat/completions, got %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "deepseek-chat",
			"choices": [{"message": {"content": "{\"answers\": {\"matches_canon\": {\"value\": 0.92, \"confidence\": 0.92}}}"}}],
			"usage": {"prompt_tokens": 1200, "completion_tokens": 45}
		}`))
	}))
	defer llmOK.Close()

	chain1 := NewChainedEvaluator(
		NewJevClient(jev503.URL, "jev-key", "", 2*time.Second),
		NewFallbackLLMEvaluator(llmOK.URL, "ds-key", "deepseek-chat", 5*time.Second),
		NewOfflineFallbackEvaluator(),
	)
	resp1, err := chain1.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatalf("chain1 failed: %v", err)
	}
	if jevCalls.Load() != 1 {
		t.Fatalf("expected 1 jev attempt, got %d", jevCalls.Load())
	}
	if resp1.Provider != "fallback_llm" {
		t.Fatalf("expected provider=fallback_llm, got %s", resp1.Provider)
	}
	if resp1.ChosenRoute != "archive_and_merge" {
		t.Fatalf("expected fallback_llm route archive_and_merge, got %s", resp1.ChosenRoute)
	}
	if !strings.Contains(resp1.RawError, "503") {
		t.Fatalf("expected RawError to record Jev 503, got %q", resp1.RawError)
	}

	// 2. Jev returns 503 AND FallbackLLM returns 503 (or missing keys) -> OfflineFallbackEvaluator
	llm503 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer llm503.Close()

	chain2 := NewChainedEvaluator(
		NewJevClient(jev503.URL, "jev-key", "", 2*time.Second),
		NewFallbackLLMEvaluator(llm503.URL, "ds-key", "deepseek-chat", 2*time.Second),
		NewOfflineFallbackEvaluator(),
	)
	resp2, err := chain2.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatalf("chain2 offline fallback failed: %v", err)
	}
	if resp2.Provider != "offline_fallback" {
		t.Fatalf("expected provider=offline_fallback, got %s", resp2.Provider)
	}
	if math.Abs(resp2.MinConfidence-0.40) > 1e-9 {
		t.Fatalf("expected offline min_confidence=0.40, got %v", resp2.MinConfidence)
	}
	if resp2.ChosenRoute != "hitl_approval" {
		t.Fatalf("expected safe default route hitl_approval (never auto-merge), got %q", resp2.ChosenRoute)
	}

	// 3. Missing API keys + no default route -> picks "escalate_hitl"
	chain3 := NewChainedEvaluator(
		NewJevClient(jev503.URL, "", "", 2*time.Second),
		NewFallbackLLMEvaluator(llm503.URL, "", "deepseek-chat", 2*time.Second),
		NewOfflineFallbackEvaluator(),
	)
	noDefaultReq := EvalRequest{
		State:     "some state",
		Questions: []playbook.DecisionQuestion{{ID: "q1", Kind: "noul", Prompt: "ok?"}},
		Routes:    []playbook.DecisionRoute{{When: "q1 >= 0.8", Goto: "auto_merge"}},
	}
	resp3, err := chain3.Evaluate(context.Background(), noDefaultReq)
	if err != nil {
		t.Fatalf("chain3 failed: %v", err)
	}
	if resp3.ChosenRoute != "escalate_hitl" {
		t.Fatalf("expected escalate_hitl when no default route defined, got %q", resp3.ChosenRoute)
	}

	// 4. Jev slow/timeout -> FallbackLLMEvaluator
	jevSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(250 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer jevSlow.Close()

	chainTimeout := NewChainedEvaluator(
		NewJevClient(jevSlow.URL, "jev-key", "", 50*time.Millisecond),
		NewFallbackLLMEvaluator(llmOK.URL, "ds-key", "deepseek-chat", 2*time.Second),
		NewOfflineFallbackEvaluator(),
	)
	respTimeout, err := chainTimeout.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatalf("chainTimeout failed: %v", err)
	}
	if respTimeout.Provider != "fallback_llm" {
		t.Fatalf("expected fallback_llm after jev timeout, got %s", respTimeout.Provider)
	}

	// 5. Route branching: spec_flaw and low-confidence default
	jevBranch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		state := payload["state"].(string)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(state, "SPEC_CONFLICT") {
			_, _ = w.Write([]byte(`{
				"results": {
					"root_cause": {"choice": "spec_flaw", "confidence": 0.85},
					"safe_auto_retry": {"probability": 0.20},
					"risk_level": {"score": 0.8, "confidence": 0.80}
				},
				"usage": {"prompt_tokens": 1000}
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"results": {
				"root_cause": {"choice": "code_bug", "confidence": 0.55},
				"safe_auto_retry": {"probability": 0.90},
				"risk_level": {"score": 0.5, "confidence": 0.60}
			},
			"usage": {"prompt_tokens": 1000}
		}`))
	}))
	defer jevBranch.Close()

	branchClient := NewJevClient(jevBranch.URL, "jev-key", "", 2*time.Second)
	triageSpec := sampleTriageRequest()
	triageSpec.State = "SPEC_CONFLICT in design.md"
	specResp, err := branchClient.Evaluate(context.Background(), triageSpec)
	if err != nil {
		t.Fatalf("specResp error: %v", err)
	}
	if specResp.ChosenRoute != "continue_outer_loop(design_spec)" {
		t.Fatalf("expected continue_outer_loop(design_spec), got %q", specResp.ChosenRoute)
	}

	triageLowConf := sampleTriageRequest()
	triageLowConf.State = "AMBIGUOUS"
	lowResp, err := branchClient.Evaluate(context.Background(), triageLowConf)
	if err != nil {
		t.Fatalf("lowResp error: %v", err)
	}
	if lowResp.ChosenRoute != "escalate_hitl" {
		t.Fatalf("expected escalate_hitl on low min_confidence, got %q", lowResp.ChosenRoute)
	}
}
