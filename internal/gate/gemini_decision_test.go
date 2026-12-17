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

	"workmesh/internal/config"
	"workmesh/internal/playbook"
)

func TestGeminiDecisionClientPrimitivesCostMathAndRouting(t *testing.T) {
	var capturedPath string
	var capturedKey string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		capturedKey = r.Header.Get("x-goog-api-key")

		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("decode gemini decision req: %v", err)
		}
		if req["model"] != "gemini-decision-2" {
			t.Fatalf("expected model=gemini-decision-2, got %v", req["model"])
		}
		if strings.TrimSpace(req["input"].(string)) == "" {
			t.Fatalf("expected non-empty input string")
		}
		qs := req["questions"].(map[string]any)
		rc := qs["root_cause"].(map[string]any)
		if rc["type"] != "choice" {
			t.Fatalf("expected root_cause type=choice")
		}
		if _, ok := rc["criteria"].(map[string]any); !ok {
			t.Fatalf("expected choice criteria map")
		}
		sar := qs["safe_auto_retry"].(map[string]any)
		if sar["type"] != "noul" {
			t.Fatalf("expected safe_auto_retry type=noul")
		}
		if _, exists := sar["criteria"]; exists {
			t.Fatalf("did not expect criteria on noul question")
		}
		rl := qs["risk_level"].(map[string]any)
		if rl["type"] != "score" {
			t.Fatalf("expected risk_level type=score")
		}
		if _, ok := rl["criteria"].([]any); !ok {
			t.Fatalf("expected score criteria array")
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "gemini-decision-2",
			"answers": {
				"root_cause": {
					"type": "choice",
					"choice": "code_bug",
					"probabilities": {"code_bug": 0.89, "spec_flaw": 0.08, "env_error": 0.03},
					"confidence": 0.89
				},
				"safe_auto_retry": {
					"type": "noul",
					"noul": 0.84,
					"confidence": 0.84
				},
				"risk_level": {
					"type": "score",
					"score": 1.15,
					"probabilities": [0.15, 0.72, 0.10, 0.03],
					"legend": ["low", "medium", "high", "critical"],
					"confidence": 0.78
				}
			},
			"usage": {
				"total_input_tokens": 500000,
				"total_output_tokens": 0
			}
		}`))
	}))
	defer srv.Close()

	client := NewGeminiDecisionClient(srv.URL, "gemini-test-key", "gemini-decision-2", 5*time.Second)
	client.AllowLongContext = false
	resp, err := client.Evaluate(context.Background(), sampleTriageRequest())
	if err != nil {
		t.Fatalf("GeminiDecisionClient.Evaluate error: %v", err)
	}

	if capturedPath != "/decisions" {
		t.Fatalf("expected POST /decisions, got %s", capturedPath)
	}
	if capturedKey != "gemini-test-key" {
		t.Fatalf("unexpected x-goog-api-key header: %q", capturedKey)
	}
	if resp.Provider != "gemini_decision" {
		t.Fatalf("expected provider=gemini_decision, got %s", resp.Provider)
	}
	if resp.ChosenRoute != "continue_inner_loop(implement_tdd)" {
		t.Fatalf("expected chosen route continue_inner_loop(implement_tdd), got %q", resp.ChosenRoute)
	}
	if math.Abs(resp.MinConfidence-0.78) > 1e-6 {
		t.Fatalf("expected min_confidence=0.78, got %v", resp.MinConfidence)
	}
	if math.Abs(resp.Answers["risk_level"].Probabilities["medium"]-0.72) > 1e-6 {
		t.Fatalf("expected score array probabilities mapped via legend, got %+v", resp.Answers["risk_level"].Probabilities)
	}
	// 500,000 * $0.10 / 1,000,000 = $0.05
	if resp.InputTokens != 500000 || math.Abs(resp.CostUSD-0.05) > 1e-9 {
		t.Fatalf("unexpected usage/cost: tokens=%d cost=%v", resp.InputTokens, resp.CostUSD)
	}
	if resp.LongContextUsed {
		t.Fatalf("expected LongContextUsed=false when disabled")
	}
}

func TestGeminiDecisionContextTrimming64kAnd262k(t *testing.T) {
	var sentInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Input string `json:"input"`
		}
		_ = json.Unmarshal(body, &req)
		sentInput = req.Input

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"answers": {"matches_canon": {"type": "noul", "noul": 0.91, "confidence": 0.91}},
			"usage": {"total_input_tokens": 1000000, "total_output_tokens": 0}
		}`))
	}))
	defer srv.Close()

	hugeState := "HEAD_CONTEXT\n" + strings.Repeat("middle line\n", 26000) + "\nFATAL_ERROR_TAIL"
	req := EvalRequest{
		State: hugeState,
		Questions: []playbook.DecisionQuestion{
			{ID: "matches_canon", Kind: "noul", Prompt: "Matches canon?"},
		},
		Routes: []playbook.DecisionRoute{
			{When: "matches_canon >= 0.85", Goto: "archive_and_merge"},
			{Default: "hitl_approval"},
		},
		AllowLongContext: false,
	}

	client := NewGeminiDecisionClient(srv.URL, "gemini-key", "gemini-decision-2", 5*time.Second)
	client.AllowLongContext = false

	resp, err := client.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatalf("standard evaluate error: %v", err)
	}
	if EstimateTokens(sentInput) > DefaultMaxStateTokens || resp.StateTokensEst > DefaultMaxStateTokens {
		t.Fatalf("expected trimmed <= %d tokens, got sent=%d est=%d", DefaultMaxStateTokens, EstimateTokens(sentInput), resp.StateTokensEst)
	}
	if !strings.HasPrefix(sentInput, "HEAD_CONTEXT") || !strings.HasSuffix(sentInput, "FATAL_ERROR_TAIL") {
		t.Fatalf("expected trimmed state to preserve head and tail")
	}

	// Native 262k long context window enabled
	req.AllowLongContext = true
	resp2, err := client.Evaluate(context.Background(), req)
	if err != nil {
		t.Fatalf("262k evaluate error: %v", err)
	}
	if !resp2.LongContextUsed || sentInput != hugeState {
		t.Fatalf("expected 80k-token input untrimmed under 262k ceiling")
	}
}

func TestBuildEvaluatorsPriorityAndFallbackChain(t *testing.T) {
	t.Setenv("TYPESAFE_JEV_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")

	var geminiCalls atomic.Int32
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := geminiCalls.Add(1)
		if n == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "gemini-decision-2",
			"answers": {"ok": {"type": "noul", "noul": 0.92, "confidence": 0.92}},
			"usage": {"total_input_tokens": 100}
		}`))
	}))
	defer geminiSrv.Close()

	var jevCalls atomic.Int32
	jevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := jevCalls.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "jev-latest",
			"results": {"ok": {"noul": 0.88, "confidence": 0.88}},
			"usage": {"input_tokens": 100}
		}`))
	}))
	defer jevSrv.Close()

	baseCfg := func(def string, jevKey, gemKey string) *config.Config {
		return &config.Config{
			JevAPIKey:    jevKey,
			GeminiAPIKey: gemKey,
			RuntimeProfiles: config.RuntimeProfilesConfig{
				DefaultEvaluator: def,
				Evaluators: map[string]config.EvaluatorConfig{
					"jev": {
						Kind:      "jev",
						BaseURL:   jevSrv.URL,
						Model:     "jev-latest",
						APIKeyEnv: "TYPESAFE_JEV_API_KEY",
					},
					"gemini_decision": {
						Kind:      "gemini_decision",
						BaseURL:   geminiSrv.URL,
						Model:     "gemini-decision-2",
						APIKeyEnv: "GEMINI_API_KEY",
					},
				},
			},
		}
	}

	req := EvalRequest{
		State: "check",
		Questions: []playbook.DecisionQuestion{
			{ID: "ok", Kind: "noul", Prompt: "ok?"},
		},
		Routes: []playbook.DecisionRoute{
			{When: "ok >= 0.80", Goto: "pass"},
			{Default: "escalate_hitl"},
		},
	}

	// 1. auto with only GEMINI_API_KEY selects gemini_decision primary
	p1, fb1, named1 := BuildEvaluatorRegistry(baseCfg("auto", "", "gem-key"))
	if p1.Name() != "gemini_decision" || named1["gemini_decision"] == nil {
		t.Fatalf("expected gemini_decision primary when only GEMINI_API_KEY set, got %s", p1.Name())
	}
	if fb1 == nil {
		t.Fatalf("expected offline fallback behind primary")
	}

	// 2. auto with both keys: jev primary -> jev 503 falls back to gemini_decision (call #1)
	p2, fb2, named2 := BuildEvaluatorRegistry(baseCfg("auto", "jev-key", "gem-key"))
	if p2.Name() != "jev" || len(named2) != 2 {
		t.Fatalf("expected jev primary in auto mode with both keys, got %s (named=%d)", p2.Name(), len(named2))
	}
	if _, err := p2.Evaluate(context.Background(), req); err == nil {
		t.Fatalf("expected jev call #1 to return 503")
	}
	resp2, err := fb2.Evaluate(context.Background(), req)
	if err != nil || resp2.Provider != "gemini_decision" {
		t.Fatalf("expected fallback to gemini_decision, got provider=%q err=%v", resp2.Provider, err)
	}

	// 3. default_evaluator="gemini_decision": gemini_decision primary -> 503 (call #2) falls back to jev (call #2)
	p3, fb3, _ := BuildEvaluatorRegistry(baseCfg("gemini_decision", "jev-key", "gem-key"))
	if p3.Name() != "gemini_decision" {
		t.Fatalf("expected gemini_decision primary when default_evaluator=gemini_decision, got %s", p3.Name())
	}
	if _, err := p3.Evaluate(context.Background(), req); err == nil {
		t.Fatalf("expected gemini call #2 to return 503")
	}
	resp3, err := fb3.Evaluate(context.Background(), req)
	if err != nil || resp3.Provider != "jev" {
		t.Fatalf("expected fallback to jev, got provider=%q err=%v", resp3.Provider, err)
	}
}
