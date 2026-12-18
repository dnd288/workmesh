package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/config"
)

func TestLeadHarnessOpenAIStreamingMultiRoundToolsAndSteer(t *testing.T) {
	var round atomic.Int32
	var seenSteerInRound2 atomic.Bool
	var seenToolRoleInRound2 atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Model    string           `json:"model"`
			Tools    []map[string]any `json:"tools"`
			Messages []map[string]any `json:"messages"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode openai payload: %v", err)
		}
		if len(payload.Tools) != 2 {
			t.Fatalf("expected 2 tools sent to model, got %d", len(payload.Tools))
		}

		cur := round.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		if cur == 1 {
			chunks := []string{
				`data: {"model":"gpt-lead","choices":[{"delta":{"reasoning_content":"Planning split."}}]}`,
				`data: {"choices":[{"delta":{"content":"Delegating build task."}}]}`,
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"del","arguments":"{\"role\":\"co"}}]}}]}`,
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"egate","arguments":"der\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":120,"completion_tokens":35}}`,
				`data: [DONE]`,
			}
			for _, line := range chunks {
				_, _ = fmt.Fprintln(w, line)
				_, _ = fmt.Fprintln(w)
				if flusher != nil {
					flusher.Flush()
				}
			}
			return
		}

		for _, m := range payload.Messages {
			if m["role"] == "tool" && m["tool_call_id"] == "call_1" {
				seenToolRoleInRound2.Store(true)
			}
			if s, ok := m["content"].(string); ok && strings.Contains(s, "Prioritize PostgreSQL") {
				seenSteerInRound2.Store(true)
			}
		}

		chunks := []string{
			`data: {"model":"gpt-lead","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_2","function":{"name":"synthesize","arguments":"{\"summary\":\"All done with PostgreSQL.\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":200,"completion_tokens":22}}`,
			`data: [DONE]`,
		}
		for _, line := range chunks {
			_, _ = fmt.Fprintln(w, line)
			_, _ = fmt.Fprintln(w)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	harness := NewLeadHarness(srv.Client())
	var streamed strings.Builder
	var steerInjected bool

	res, err := harness.Run(context.Background(), LeadHarnessRequest{
		ProfileID: "mock_lead_api",
		Profile: config.ProfileConfig{
			Executor: "api",
			Provider: "openai_compatible",
			BaseURL:  srv.URL,
			Model:    "gpt-lead",
		},
		SystemPrompt: "You are Tech Lead.",
		InitialUser:  "Build the feature.",
		Tools: []LeadToolSpec{
			{Name: "delegate", Description: "Delegate to worker"},
			{Name: "synthesize", Description: "Finalize solution"},
		},
		OnDelta: func(d string) {
			streamed.WriteString(d)
		},
		DrainSteers: func() []string {
			if !steerInjected {
				steerInjected = true
				return []string{"Prioritize PostgreSQL indexes"}
			}
			return nil
		},
		OnTool: func(_ context.Context, call LeadToolCall) (string, bool, error) {
			switch call.Name {
			case "delegate":
				return `{"ok":true,"worker":"coder"}`, false, nil
			case "synthesize":
				return `{"synthesized":true}`, true, nil
			default:
				return "", false, fmt.Errorf("unexpected tool %s", call.Name)
			}
		},
	})
	if err != nil {
		t.Fatalf("LeadHarness Run failed: %v", err)
	}
	if !seenToolRoleInRound2.Load() || !seenSteerInRound2.Load() {
		t.Fatalf("round 2 missing tool result (%v) or steer (%v)", seenToolRoleInRound2.Load(), seenSteerInRound2.Load())
	}
	if res.Rounds != 2 || res.ToolCallsCount != 2 || !res.StoppedEarly {
		t.Fatalf("unexpected result counts: %+v", res)
	}
	if res.InputTokens != 320 || res.OutputTokens != 57 {
		t.Fatalf("unexpected accumulated tokens: %+v", res)
	}
	outLog := streamed.String()
	if !strings.Contains(outLog, "[thinking]") || !strings.Contains(outLog, "▸ [tool] delegate") || !strings.Contains(outLog, "✓ [tool] synthesize") {
		t.Fatalf("expected live delta markers, got:\n%s", outLog)
	}
}

func TestLeadHarnessAnthropicStreamingToolUse(t *testing.T) {
	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode anthropic payload: %v", err)
		}
		if payload["system"] != "Lead System" {
			t.Fatalf("expected system prompt preserved, got %v", payload["system"])
		}

		cur := round.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if cur == 1 {
			// Include back-to-back duplicate message_start to verify deduplication.
			events := []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-lead\",\"usage\":{\"input_tokens\":50,\"cache_read_input_tokens\":25}}}\n",
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-lead\"}}\n",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"run_gate\"}}\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"cmd\\\":\\\"go \"}}\n",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"test\\\"}\"}}\n",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n",
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":18}}\n",
				"event: message_stop\ndata: {\"type\":\"message_stop\"}\n",
			}
			_, _ = fmt.Fprint(w, strings.Join(events, "\n"))
			return
		}

		// Verify round 2 carries grouped tool_result block inside user message.
		rawStr := string(body)
		if !strings.Contains(rawStr, `"tool_result"`) || !strings.Contains(rawStr, `"tu_1"`) {
			t.Fatalf("expected tool_result tu_1 in round 2 payload, got %s", rawStr)
		}
		events := []string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-lead\",\"usage\":{\"input_tokens\":90}}}\n",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Tests passed cleanly.\"}}\n",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":8}}\n",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n",
		}
		_, _ = fmt.Fprint(w, strings.Join(events, "\n"))
	}))
	defer srv.Close()

	harness := NewLeadHarness(srv.Client())
	res, err := harness.Run(context.Background(), LeadHarnessRequest{
		ProfileID: "claude_api",
		Profile: config.ProfileConfig{
			Executor: "api",
			Provider: "anthropic",
			BaseURL:  srv.URL,
			Model:    "claude-lead",
		},
		SystemPrompt: "Lead System",
		InitialUser:  "Run unit tests.",
		Tools:        []LeadToolSpec{{Name: "run_gate", Description: "Run gate"}},
		OnTool: func(_ context.Context, call LeadToolCall) (string, bool, error) {
			if call.Name != "run_gate" || !strings.Contains(call.Arguments, "go test") {
				t.Fatalf("unexpected tool call: %+v", call)
			}
			return `{"passed":true,"exitCode":0}`, false, nil
		},
	})
	if err != nil {
		t.Fatalf("Anthropic LeadHarness failed: %v", err)
	}
	if res.FinalText != "Tests passed cleanly." || res.Rounds != 2 || res.InputTokens != 165 || res.OutputTokens != 26 {
		t.Fatalf("unexpected anthropic result: %+v", res)
	}
}

func TestLeadHarnessMaxRoundsCapAndErrorPropagation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"model":"loop-m","choices":[{"message":{"content":"tick","tool_calls":[{"id":"c1","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	}))
	defer srv.Close()

	harness := NewLeadHarness(srv.Client())
	res, err := harness.Run(context.Background(), LeadHarnessRequest{
		ProfileID: "loop_api",
		Profile:   config.ProfileConfig{Executor: "api", Provider: "openai_compatible", BaseURL: srv.URL, Model: "loop-m"},
		MaxRounds: 2,
		Tools:     []LeadToolSpec{{Name: "read_file"}},
		OnTool: func(_ context.Context, _ LeadToolCall) (string, bool, error) {
			return "", false, fmt.Errorf("disk read error")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "exceeded max rounds (2)") {
		t.Fatalf("expected max rounds error, got: %v", err)
	}
	if res.Rounds != 2 || res.ToolCallsCount != 2 {
		t.Fatalf("expected 2 rounds & 2 tool calls, got %+v", res)
	}
}

func TestLeadHarnessSessionTimeoutDoesNotUseProfileTurnTimeout(t *testing.T) {
	// 1. Slow tool (250ms > TurnTimeout 120ms) succeeds cleanly when session Timeout (3s) allows it.
	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := round.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if cur == 1 {
			_, _ = fmt.Fprint(w, "data: {\"model\":\"fast-lead\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c_del\",\"function\":{\"name\":\"delegate\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":10}}\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"model\":\"fast-lead\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c_syn\",\"function\":{\"name\":\"synthesize\",\"arguments\":\"{\\\"summary\\\":\\\"done\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":10}}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	harness := NewLeadHarness(srv.Client())
	res, err := harness.Run(context.Background(), LeadHarnessRequest{
		ProfileID: "deepseek_api",
		Profile: config.ProfileConfig{
			Executor:   "api",
			Provider:   "openai_compatible",
			BaseURL:    srv.URL,
			Model:      "fast-lead",
			TimeoutSec: 1,
		},
		Tools: []LeadToolSpec{
			{Name: "delegate", Description: "Delegate"},
			{Name: "synthesize", Description: "Synthesize"},
		},
		MaxRounds:   10,
		Timeout:     3 * time.Second,
		TurnTimeout: 120 * time.Millisecond,
		OnTool: func(_ context.Context, call LeadToolCall) (string, bool, error) {
			if call.Name == "delegate" {
				time.Sleep(250 * time.Millisecond)
				return `{"ok":true}`, false, nil
			}
			return `{"synthesized":true}`, true, nil
		},
	})
	if err != nil {
		t.Fatalf("expected multi-round run with slow tool (> TurnTimeout) to succeed, got: %v", err)
	}
	if res.Rounds != 2 || !res.StoppedEarly {
		t.Fatalf("unexpected result: %+v", res)
	}

	// 2. A single HTTP turn exceeding TurnTimeout fails with context.DeadlineExceeded.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(400 * time.Millisecond):
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"model":"slow-m","choices":[{"message":{"content":"late"}}]}`)
		}
	}))
	defer slowSrv.Close()

	slowHarness := NewLeadHarness(slowSrv.Client())
	slowHarness.MaxStreamRetries = 0
	_, err = slowHarness.Run(context.Background(), LeadHarnessRequest{
		ProfileID:   "slow_api",
		Profile:     config.ProfileConfig{Executor: "api", Provider: "openai_compatible", BaseURL: slowSrv.URL, Model: "slow-m"},
		Timeout:     3 * time.Second,
		TurnTimeout: 80 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected per-turn context.DeadlineExceeded, got: %v", err)
	}

	// 3. MaxRounds > 16 (up to new hard cap 32) is honored without truncating at 16.
	loopSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"model":"loop-m","choices":[{"message":{"content":"step","tool_calls":[{"id":"c1","function":{"name":"read_file","arguments":"{}"}}]}}]}`)
	}))
	defer loopSrv.Close()

	loopHarness := NewLeadHarness(loopSrv.Client())
	loopRes, err := loopHarness.Run(context.Background(), LeadHarnessRequest{
		ProfileID: "loop_api",
		Profile:   config.ProfileConfig{Executor: "api", Provider: "openai_compatible", BaseURL: loopSrv.URL, Model: "loop-m"},
		MaxRounds: 20,
		Tools:     []LeadToolSpec{{Name: "read_file"}},
		OnTool: func(_ context.Context, _ LeadToolCall) (string, bool, error) {
			return `{"ok":true}`, false, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "exceeded max rounds (20)") || loopRes.Rounds != 20 {
		t.Fatalf("expected 20 rounds honored (>16), got rounds=%d err=%v", loopRes.Rounds, err)
	}
}
