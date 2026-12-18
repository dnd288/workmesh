package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"workmesh/internal/config"
)

const (
	defaultLeadHarnessMaxRounds = 8
	hardCapLeadHarnessMaxRounds = 32
)

// LeadToolSpec defines a single native JSON-schema tool exposed to the Go Lead Harness.
type LeadToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// LeadToolCall captures a single tool invocation requested by the Lead LLM.
type LeadToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// LeadMessage stores one conversation turn inside the Lead Harness in-memory transcript.
type LeadMessage struct {
	Role       string         `json:"role"` // "user" | "assistant" | "tool"
	Content    string         `json:"content,omitempty"`
	ToolCalls  []LeadToolCall `json:"toolCalls,omitempty"`
	ToolCallID string         `json:"toolCallId,omitempty"`
	ToolName   string         `json:"toolName,omitempty"`
}

// LeadToolHandler executes one tool call and optionally stops the loop (e.g. after synthesize).
type LeadToolHandler func(ctx context.Context, call LeadToolCall) (resultJSON string, stopLoop bool, err error)

// LeadRoundTelemetry captures timing, tokens, cache hit, and prompt/output debug info for one LLM round.
type LeadRoundTelemetry struct {
	Round             int
	ModelName         string
	StartedAt         time.Time
	EndedAt           time.Time
	DurationMs        int64
	TTFTMs            int64
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
	ReasoningTokens   int64
	ToolCallsCount    int
	FinishReason      string
	HTTPStatus        int
	LatestPrompt      string
	ResponseText      string
	ErrorBody         string
	Err               error
}

// LeadToolTelemetry captures timing and redacted debug inputs/outputs for one tool invocation inside LeadHarness.
type LeadToolTelemetry struct {
	Round      int
	CallID     string
	ToolName   string
	StartedAt  time.Time
	EndedAt    time.Time
	DurationMs int64
	Args       string
	Output     string
	Err        error
}

// LeadHarnessRequest configures a multi-round native Go tool-calling orchestration run.
type LeadHarnessRequest struct {
	ProfileID       string
	Profile         config.ProfileConfig
	APIKey          string
	SystemPrompt    string
	InitialUser     string
	Tools           []LeadToolSpec
	MaxRounds       int
	Timeout         time.Duration
	TurnTimeout     time.Duration
	OnDelta         func(string)
	OnTool          LeadToolHandler
	OnRoundComplete func(LeadRoundTelemetry)
	OnToolComplete  func(LeadToolTelemetry)
	DrainSteers     func() []string
	ShouldStop      func() bool
}

// LeadHarnessResult summarizes telemetry, transcript, and final text of a Lead Harness run.
type LeadHarnessResult struct {
	ModelName         string
	FinalText         string
	Rounds            int
	ToolCallsCount    int
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
	ReasoningTokens   int64
	FirstRoundTTFTMs  int64
	CostUSD           float64
	DurationMs        int64
	StoppedEarly      bool
	Transcript        []LeadMessage
}

type leadTurnOutput struct {
	ModelName         string
	Text              string
	ToolCalls         []LeadToolCall
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
	ReasoningTokens   int64
	TTFTMs            int64
	FinishReason      string
	HTTPStatus        int
	ErrorBody         string
}

// LeadHarness executes a lightweight native Go tool-calling loop directly over
// OpenAI-compatible (/chat/completions) and Anthropic (/v1/messages) streaming SSE APIs,
// keeping the conversation transcript in memory for prompt-cache efficiency and instant steer injection.
type LeadHarness struct {
	httpClient       *http.Client
	RetryBackoff     time.Duration
	MaxStreamRetries int
}

// NewLeadHarness constructs a LeadHarness with optional custom http.Client.
func NewLeadHarness(httpClient *http.Client) *LeadHarness {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &LeadHarness{
		httpClient:       httpClient,
		RetryBackoff:     150 * time.Millisecond,
		MaxStreamRetries: 2,
	}
}

// Run executes the multi-round streaming tool-calling loop until final assistant text, stop signal, or max rounds.
func (h *LeadHarness) Run(ctx context.Context, req LeadHarnessRequest) (LeadHarnessResult, error) {
	started := time.Now()
	res := LeadHarnessResult{ModelName: strings.TrimSpace(req.Profile.Model)}

	execCtx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	} else if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
	}

	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		if envName := strings.TrimSpace(req.Profile.APIKeyEnv); envName != "" {
			apiKey = strings.TrimSpace(os.Getenv(envName))
			if apiKey == "" {
				res.DurationMs = time.Since(started).Milliseconds()
				return res, fmt.Errorf("missing API key in env %s", envName)
			}
		}
	}

	baseURL := strings.TrimSpace(req.Profile.BaseURL)
	if baseURL == "" {
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("profile %q missing base_url for native lead harness", req.ProfileID)
	}

	provider := strings.ToLower(strings.TrimSpace(req.Profile.Provider))
	if provider == "" {
		if strings.Contains(strings.ToLower(baseURL), "anthropic") {
			provider = "anthropic"
		} else {
			provider = "openai_compatible"
		}
	}
	switch provider {
	case "anthropic", "openai", "openai_compatible":
	default:
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("unsupported native lead provider %q", provider)
	}

	maxRounds := req.MaxRounds
	if maxRounds <= 0 {
		maxRounds = defaultLeadHarnessMaxRounds
	}
	if maxRounds > hardCapLeadHarnessMaxRounds {
		maxRounds = hardCapLeadHarnessMaxRounds
	}

	messages := []LeadMessage{{Role: "user", Content: req.InitialUser}}
	var lastText string

	for round := 1; round <= maxRounds; round++ {
		if req.ShouldStop != nil && req.ShouldStop() {
			res.StoppedEarly = true
			res.FinalText = strings.TrimSpace(lastText)
			res.Transcript = messages
			res.DurationMs = time.Since(started).Milliseconds()
			return res, nil
		}

		if round > 1 && req.DrainSteers != nil {
			if steers := req.DrainSteers(); len(steers) > 0 {
				var sb strings.Builder
				sb.WriteString("[LIVE HUMAN STEER — HIGH PRIORITY]\n")
				for _, s := range steers {
					fmt.Fprintf(&sb, "- %s\n", strings.TrimSpace(s))
				}
				sb.WriteString("\nIncorporate these instructions immediately into your next action or final synthesis.")
				messages = append(messages, LeadMessage{Role: "user", Content: sb.String()})
				if req.OnDelta != nil {
					req.OnDelta("\n[steer] Injected live human steer into @lead\n")
				}
			}
		}

		roundStart := time.Now().UTC()
		latestPrompt := ""
		if len(messages) > 0 {
			last := messages[len(messages)-1]
			latestPrompt = last.Content
		}
		turnOut, err := h.callTurnWithRetry(execCtx, provider, baseURL, apiKey, req, messages)
		roundEnd := time.Now().UTC()

		if req.OnRoundComplete != nil {
			req.OnRoundComplete(LeadRoundTelemetry{
				Round:             round,
				ModelName:         turnOut.ModelName,
				StartedAt:         roundStart,
				EndedAt:           roundEnd,
				DurationMs:        roundEnd.Sub(roundStart).Milliseconds(),
				TTFTMs:            turnOut.TTFTMs,
				InputTokens:       turnOut.InputTokens,
				CachedInputTokens: turnOut.CachedInputTokens,
				OutputTokens:      turnOut.OutputTokens,
				ReasoningTokens:   turnOut.ReasoningTokens,
				ToolCallsCount:    len(turnOut.ToolCalls),
				FinishReason:      turnOut.FinishReason,
				HTTPStatus:        turnOut.HTTPStatus,
				LatestPrompt:      latestPrompt,
				ResponseText:      turnOut.Text,
				ErrorBody:         turnOut.ErrorBody,
				Err:               err,
			})
		}
		if err != nil {
			res.Transcript = messages
			res.DurationMs = time.Since(started).Milliseconds()
			return res, err
		}

		res.Rounds = round
		if turnOut.ModelName != "" {
			res.ModelName = turnOut.ModelName
		}
		if round == 1 && turnOut.TTFTMs > 0 {
			res.FirstRoundTTFTMs = turnOut.TTFTMs
		}
		res.InputTokens += turnOut.InputTokens
		res.CachedInputTokens += turnOut.CachedInputTokens
		res.OutputTokens += turnOut.OutputTokens
		res.ReasoningTokens += turnOut.ReasoningTokens
		if strings.TrimSpace(turnOut.Text) != "" {
			lastText = strings.TrimSpace(turnOut.Text)
		}

		if len(turnOut.ToolCalls) == 0 {
			messages = append(messages, LeadMessage{Role: "assistant", Content: turnOut.Text})
			res.FinalText = strings.TrimSpace(lastText)
			res.Transcript = messages
			res.DurationMs = time.Since(started).Milliseconds()
			return res, nil
		}

		messages = append(messages, LeadMessage{
			Role:      "assistant",
			Content:   turnOut.Text,
			ToolCalls: turnOut.ToolCalls,
		})

		if req.OnTool == nil {
			res.Transcript = messages
			res.DurationMs = time.Since(started).Milliseconds()
			return res, fmt.Errorf("native lead harness received tool calls without OnTool handler")
		}

		stopRequested := false
		for idx, tc := range turnOut.ToolCalls {
			if strings.TrimSpace(tc.ID) == "" {
				tc.ID = fmt.Sprintf("call_r%d_%d", round, idx+1)
				turnOut.ToolCalls[idx].ID = tc.ID
			}
			res.ToolCallsCount++
			if req.OnDelta != nil {
				req.OnDelta(fmt.Sprintf("\n▸ [tool] %s(%s)\n", tc.Name, compactToolArgsPreview(tc.Arguments, 180)))
			}

			tStart := time.Now().UTC()
			toolOut, stopLoop, toolErr := req.OnTool(execCtx, tc)
			tEnd := time.Now().UTC()
			tMs := tEnd.Sub(tStart).Milliseconds()

			if req.OnToolComplete != nil {
				req.OnToolComplete(LeadToolTelemetry{
					Round:      round,
					CallID:     tc.ID,
					ToolName:   tc.Name,
					StartedAt:  tStart,
					EndedAt:    tEnd,
					DurationMs: tMs,
					Args:       tc.Arguments,
					Output:     toolOut,
					Err:        toolErr,
				})
			}

			if toolErr != nil {
				if execCtx.Err() != nil {
					res.Transcript = messages
					res.DurationMs = time.Since(started).Milliseconds()
					return res, execCtx.Err()
				}
				if req.OnDelta != nil {
					req.OnDelta(fmt.Sprintf("[error] %s (%dms): %v\n", tc.Name, tMs, toolErr))
				}
				errPayload, _ := json.Marshal(map[string]any{"ok": false, "error": toolErr.Error()})
				toolOut = string(errPayload)
			} else if req.OnDelta != nil {
				req.OnDelta(fmt.Sprintf("✓ [tool] %s (%dms)\n", tc.Name, tMs))
			}

			messages = append(messages, LeadMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				ToolName:   tc.Name,
				Content:    toolOut,
			})

			if stopLoop || (req.ShouldStop != nil && req.ShouldStop()) {
				stopRequested = true
			}
		}

		if stopRequested {
			res.StoppedEarly = true
			res.FinalText = strings.TrimSpace(lastText)
			res.Transcript = messages
			res.DurationMs = time.Since(started).Milliseconds()
			return res, nil
		}
	}

	res.FinalText = strings.TrimSpace(lastText)
	res.Transcript = messages
	res.DurationMs = time.Since(started).Milliseconds()
	return res, fmt.Errorf("native lead harness exceeded max rounds (%d)", maxRounds)
}

func (h *LeadHarness) callTurnWithRetry(
	ctx context.Context,
	provider, baseURL, apiKey string,
	req LeadHarnessRequest,
	messages []LeadMessage,
) (leadTurnOutput, error) {
	maxRetries := h.MaxStreamRetries
	if maxRetries < 0 {
		maxRetries = 0
	}

	turnTimeout := req.TurnTimeout
	if turnTimeout <= 0 && req.Profile.TimeoutSec > 0 {
		turnTimeout = time.Duration(req.Profile.TimeoutSec) * time.Second
	}
	if turnTimeout <= 0 {
		turnTimeout = 5 * time.Minute
	}

	var out leadTurnOutput
	var err error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff := h.RetryBackoff * time.Duration(attempt)
			if backoff > 0 {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return leadTurnOutput{}, ctx.Err()
				case <-timer.C:
				}
			}
		}

		turnCtx, turnCancel := context.WithTimeout(ctx, turnTimeout)
		if provider == "anthropic" {
			out, err = h.streamAnthropicTurn(turnCtx, baseURL, apiKey, req, messages)
		} else {
			out, err = h.streamOpenAITurn(turnCtx, baseURL, apiKey, req, messages)
		}
		turnCancel()
		if err == nil {
			return out, nil
		}
		if errors.Is(err, errPrematureStream) && attempt < maxRetries && ctx.Err() == nil {
			continue
		}
		return out, err
	}
	return out, err
}

func (h *LeadHarness) streamOpenAITurn(
	ctx context.Context,
	baseURL, apiKey string,
	req LeadHarnessRequest,
	messages []LeadMessage,
) (leadTurnOutput, error) {
	out := leadTurnOutput{ModelName: req.Profile.Model}

	endpoint := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	wireMsgs := make([]map[string]any, 0, len(messages)+1)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		wireMsgs = append(wireMsgs, map[string]any{"role": "system", "content": req.SystemPrompt})
	}
	for _, m := range messages {
		switch m.Role {
		case "assistant":
			msg := map[string]any{"role": "assistant"}
			if m.Content != "" {
				msg["content"] = m.Content
			} else if len(m.ToolCalls) > 0 {
				msg["content"] = nil
			}
			if len(m.ToolCalls) > 0 {
				tcs := make([]map[string]any, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					args := strings.TrimSpace(tc.Arguments)
					if args == "" {
						args = "{}"
					}
					tcs = append(tcs, map[string]any{
						"id":   tc.ID,
						"type": "function",
						"function": map[string]any{
							"name":      tc.Name,
							"arguments": args,
						},
					})
				}
				msg["tool_calls"] = tcs
			}
			wireMsgs = append(wireMsgs, msg)
		case "tool":
			wireMsgs = append(wireMsgs, map[string]any{
				"role":         "tool",
				"tool_call_id": m.ToolCallID,
				"content":      m.Content,
			})
		default:
			wireMsgs = append(wireMsgs, map[string]any{
				"role":    m.Role,
				"content": m.Content,
			})
		}
	}

	payload := map[string]any{
		"model":          req.Profile.Model,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"messages":       wireMsgs,
	}
	if len(req.Tools) > 0 {
		wireTools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			wireTools = append(wireTools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  params,
				},
			})
		}
		payload["tools"] = wireTools
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return out, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return out, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	reqStarted := time.Now()
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		errText := strings.TrimSpace(string(errBody))
		out.HTTPStatus = resp.StatusCode
		out.ErrorBody = errText
		return out, fmt.Errorf("HTTP %d: %s", resp.StatusCode, errText)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		parsedOut, perr := parseOpenAILeadNonStream(resp.Body, out, req.OnDelta)
		parsedOut.TTFTMs = time.Since(reqStarted).Milliseconds()
		return parsedOut, perr
	}

	type accTool struct {
		id   string
		name string
		args strings.Builder
	}
	toolMap := make(map[int]*accTool)

	var textBuf strings.Builder
	sawDone := false
	sawFinish := false
	reasoningStarted := false
	recordedTTFT := false

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" || strings.HasPrefix(trimmed, ":") || !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if data == "[DONE]" {
			sawDone = true
			break
		}

		var chunk struct {
			Model string `json:"model"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				Message struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens         int64 `json:"prompt_tokens"`
				CompletionTokens     int64 `json:"completion_tokens"`
				PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
				PromptTokensDetails  *struct {
					CachedTokens int64 `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails *struct {
					ReasoningTokens int64 `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			out.ErrorBody = chunk.Error.Message
			return out, errors.New(chunk.Error.Message)
		}
		if chunk.Model != "" {
			out.ModelName = chunk.Model
		}
		if chunk.Usage != nil {
			if chunk.Usage.PromptTokens > 0 {
				out.InputTokens = chunk.Usage.PromptTokens
			}
			if chunk.Usage.CompletionTokens > 0 {
				out.OutputTokens = chunk.Usage.CompletionTokens
			}
			if chunk.Usage.PromptCacheHitTokens > out.CachedInputTokens {
				out.CachedInputTokens = chunk.Usage.PromptCacheHitTokens
			}
			if chunk.Usage.PromptTokensDetails != nil && chunk.Usage.PromptTokensDetails.CachedTokens > out.CachedInputTokens {
				out.CachedInputTokens = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			if chunk.Usage.CompletionTokensDetails != nil && chunk.Usage.CompletionTokensDetails.ReasoningTokens > out.ReasoningTokens {
				out.ReasoningTokens = chunk.Usage.CompletionTokensDetails.ReasoningTokens
			}
		}

		for _, ch := range chunk.Choices {
			if ch.FinishReason != "" {
				sawFinish = true
				out.FinishReason = ch.FinishReason
			}
			if ch.Delta.ReasoningContent != "" && req.OnDelta != nil {
				if !recordedTTFT {
					recordedTTFT = true
					out.TTFTMs = time.Since(reqStarted).Milliseconds()
				}
				if !reasoningStarted {
					reasoningStarted = true
					req.OnDelta("[thinking] ")
				}
				req.OnDelta(ch.Delta.ReasoningContent)
			}
			deltaTxt := ch.Delta.Content
			if deltaTxt == "" {
				deltaTxt = ch.Message.Content
			}
			if deltaTxt != "" {
				if !recordedTTFT {
					recordedTTFT = true
					out.TTFTMs = time.Since(reqStarted).Milliseconds()
				}
				if reasoningStarted && req.OnDelta != nil {
					reasoningStarted = false
					req.OnDelta("\n")
				}
				textBuf.WriteString(deltaTxt)
				if req.OnDelta != nil {
					req.OnDelta(deltaTxt)
				}
			}

			for _, dtc := range ch.Delta.ToolCalls {
				if !recordedTTFT {
					recordedTTFT = true
					out.TTFTMs = time.Since(reqStarted).Milliseconds()
				}
				acc := toolMap[dtc.Index]
				if acc == nil {
					acc = &accTool{}
					toolMap[dtc.Index] = acc
				}
				if dtc.ID != "" {
					acc.id = dtc.ID
				}
				if dtc.Function.Name != "" {
					acc.name += dtc.Function.Name
				}
				if dtc.Function.Arguments != "" {
					acc.args.WriteString(dtc.Function.Arguments)
				}
			}

			for i, mtc := range ch.Message.ToolCalls {
				acc := toolMap[i]
				if acc == nil {
					acc = &accTool{}
					toolMap[i] = acc
				}
				if mtc.ID != "" && acc.id == "" {
					acc.id = mtc.ID
				}
				if mtc.Function.Name != "" && acc.name == "" {
					acc.name = mtc.Function.Name
				}
				if mtc.Function.Arguments != "" && acc.args.Len() == 0 {
					acc.args.WriteString(mtc.Function.Arguments)
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		out.Text = textBuf.String()
		return out, fmt.Errorf("%w: %v", errPrematureStream, err)
	}
	if !sawDone && !sawFinish {
		out.Text = textBuf.String()
		return out, fmt.Errorf("%w: openai_compatible SSE stream closed before [DONE]", errPrematureStream)
	}

	out.Text = textBuf.String()
	if len(toolMap) > 0 {
		indices := make([]int, 0, len(toolMap))
		for idx := range toolMap {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		out.ToolCalls = make([]LeadToolCall, 0, len(indices))
		for _, idx := range indices {
			acc := toolMap[idx]
			if strings.TrimSpace(acc.name) == "" {
				continue
			}
			out.ToolCalls = append(out.ToolCalls, LeadToolCall{
				ID:        acc.id,
				Name:      acc.name,
				Arguments: acc.args.String(),
			})
		}
	}
	return out, nil
}

func parseOpenAILeadNonStream(r io.Reader, out leadTurnOutput, onDelta func(string)) (leadTurnOutput, error) {
	body, err := io.ReadAll(io.LimitReader(r, 8*1024*1024))
	if err != nil {
		return out, err
	}
	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens         int64 `json:"prompt_tokens"`
			CompletionTokens     int64 `json:"completion_tokens"`
			PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"`
			PromptTokensDetails  *struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails *struct {
				ReasoningTokens int64 `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return out, err
	}
	if parsed.Model != "" {
		out.ModelName = parsed.Model
	}
	if parsed.Usage != nil {
		out.InputTokens = parsed.Usage.PromptTokens
		out.OutputTokens = parsed.Usage.CompletionTokens
		if parsed.Usage.PromptCacheHitTokens > out.CachedInputTokens {
			out.CachedInputTokens = parsed.Usage.PromptCacheHitTokens
		}
		if parsed.Usage.PromptTokensDetails != nil && parsed.Usage.PromptTokensDetails.CachedTokens > out.CachedInputTokens {
			out.CachedInputTokens = parsed.Usage.PromptTokensDetails.CachedTokens
		}
		if parsed.Usage.CompletionTokensDetails != nil && parsed.Usage.CompletionTokensDetails.ReasoningTokens > out.ReasoningTokens {
			out.ReasoningTokens = parsed.Usage.CompletionTokensDetails.ReasoningTokens
		}
	}
	if len(parsed.Choices) > 0 {
		m := parsed.Choices[0].Message
		out.Text = m.Content
		if out.Text != "" && onDelta != nil {
			onDelta(out.Text)
		}
		for _, tc := range m.ToolCalls {
			if strings.TrimSpace(tc.Function.Name) == "" {
				continue
			}
			out.ToolCalls = append(out.ToolCalls, LeadToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			})
		}
	}
	return out, nil
}

func (h *LeadHarness) streamAnthropicTurn(
	ctx context.Context,
	baseURL, apiKey string,
	req LeadHarnessRequest,
	messages []LeadMessage,
) (leadTurnOutput, error) {
	out := leadTurnOutput{ModelName: req.Profile.Model}

	endpoint := strings.TrimRight(baseURL, "/")
	switch {
	case strings.HasSuffix(endpoint, "/v1/messages"):
	case strings.HasSuffix(endpoint, "/v1"):
		endpoint += "/messages"
	default:
		endpoint += "/v1/messages"
	}

	wireMsgs := make([]map[string]any, 0, len(messages))
	for i := 0; i < len(messages); i++ {
		m := messages[i]
		switch m.Role {
		case "assistant":
			blocks := make([]map[string]any, 0, 1+len(m.ToolCalls))
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				var inputObj any = map[string]any{}
				if strings.TrimSpace(tc.Arguments) != "" {
					var parsed any
					if json.Unmarshal([]byte(tc.Arguments), &parsed) == nil {
						if obj, ok := parsed.(map[string]any); ok {
							inputObj = obj
						}
					}
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Name,
					"input": inputObj,
				})
			}
			wireMsgs = append(wireMsgs, map[string]any{"role": "assistant", "content": blocks})
		case "tool":
			// Anthropic groups consecutive tool_result blocks under one user message.
			var blocks []map[string]any
			for i < len(messages) && messages[i].Role == "tool" {
				tm := messages[i]
				blocks = append(blocks, map[string]any{
					"type":        "tool_result",
					"tool_use_id": tm.ToolCallID,
					"content":     tm.Content,
				})
				i++
			}
			i--
			wireMsgs = append(wireMsgs, map[string]any{"role": "user", "content": blocks})
		default:
			wireMsgs = append(wireMsgs, map[string]any{"role": "user", "content": m.Content})
		}
	}

	payload := map[string]any{
		"model":      req.Profile.Model,
		"max_tokens": 8192,
		"stream":     true,
		"messages":   wireMsgs,
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		payload["system"] = req.SystemPrompt
	}
	if len(req.Tools) > 0 {
		wireTools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := t.Parameters
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			wireTools = append(wireTools, map[string]any{
				"name":         t.Name,
				"description":  t.Description,
				"input_schema": schema,
			})
		}
		payload["tools"] = wireTools
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return out, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return out, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if apiKey != "" {
		httpReq.Header.Set("x-api-key", apiKey)
	}

	reqStarted := time.Now()
	resp, err := h.httpClient.Do(httpReq)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		errText := strings.TrimSpace(string(errBody))
		out.HTTPStatus = resp.StatusCode
		out.ErrorBody = errText
		return out, fmt.Errorf("HTTP %d: %s", resp.StatusCode, errText)
	}

	type accTool struct {
		id   string
		name string
		args strings.Builder
	}
	toolMap := make(map[int]*accTool)

	var (
		textBuf          strings.Builder
		currentEvent     string
		seenMessageStart bool
		sawMessageStop   bool
		thinkingStarted  bool
		recordedTTFT     bool
	)

	processEvent := func(evName, dataJSON string) error {
		if dataJSON == "" {
			return nil
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(dataJSON), &ev); err != nil {
			return nil
		}
		if evName == "" {
			evName = asStr(ev["type"])
		}

		switch evName {
		case "message_start":
			if seenMessageStart && !sawMessageStop {
				if textBuf.Len() > 0 || len(toolMap) > 0 {
					return fmt.Errorf("%w: duplicate message_start after partial content", errPrematureStream)
				}
				return nil
			}
			seenMessageStart = true
			if msg := asMap(ev["message"]); msg != nil {
				if m := asStr(msg["model"]); m != "" {
					out.ModelName = m
				}
				if usage := asMap(msg["usage"]); usage != nil {
					cacheRead := asInt64(usage["cache_read_input_tokens"])
					out.CachedInputTokens = cacheRead
					out.InputTokens = asInt64(usage["input_tokens"]) +
						cacheRead +
						asInt64(usage["cache_creation_input_tokens"])
				}
			}

		case "content_block_start":
			idx := int(asInt64(ev["index"]))
			if cb := asMap(ev["content_block"]); cb != nil && asStr(cb["type"]) == "tool_use" {
				if !recordedTTFT {
					recordedTTFT = true
					out.TTFTMs = time.Since(reqStarted).Milliseconds()
				}
				toolMap[idx] = &accTool{
					id:   asStr(cb["id"]),
					name: asStr(cb["name"]),
				}
			}

		case "content_block_delta":
			idx := int(asInt64(ev["index"]))
			if delta := asMap(ev["delta"]); delta != nil {
				dType := asStr(delta["type"])
				switch dType {
				case "text_delta":
					if txt := asStr(delta["text"]); txt != "" {
						if !recordedTTFT {
							recordedTTFT = true
							out.TTFTMs = time.Since(reqStarted).Milliseconds()
						}
						if thinkingStarted && req.OnDelta != nil {
							thinkingStarted = false
							req.OnDelta("\n")
						}
						textBuf.WriteString(txt)
						if req.OnDelta != nil {
							req.OnDelta(txt)
						}
					}
				case "thinking_delta":
					if th := asStr(delta["thinking"]); th != "" && req.OnDelta != nil {
						if !recordedTTFT {
							recordedTTFT = true
							out.TTFTMs = time.Since(reqStarted).Milliseconds()
						}
						if !thinkingStarted {
							thinkingStarted = true
							req.OnDelta("[thinking] ")
						}
						req.OnDelta(th)
					}
				case "input_json_delta":
					if pj := asStr(delta["partial_json"]); pj != "" {
						if acc := toolMap[idx]; acc != nil {
							acc.args.WriteString(pj)
						}
					}
				default:
					if txt := asStr(delta["text"]); txt != "" {
						textBuf.WriteString(txt)
						if req.OnDelta != nil {
							req.OnDelta(txt)
						}
					}
				}
			}

		case "message_delta":
			if delta := asMap(ev["delta"]); delta != nil {
				if sr := asStr(delta["stop_reason"]); sr != "" {
					out.FinishReason = sr
				}
			}
			if usage := asMap(ev["usage"]); usage != nil {
				if ot := asInt64(usage["output_tokens"]); ot > 0 {
					out.OutputTokens = ot
				}
			}

		case "message_stop":
			sawMessageStop = true

		case "error":
			msg := extractErrorString(ev)
			if msg == "" {
				msg = "anthropic SSE error event"
			}
			return errors.New(msg)
		}
		return nil
	}

	var dataLines []string
	flushEvent := func() error {
		if len(dataLines) == 0 {
			currentEvent = ""
			return nil
		}
		joined := strings.Join(dataLines, "\n")
		evName := currentEvent
		currentEvent = ""
		dataLines = dataLines[:0]
		return processEvent(evName, joined)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == "" {
			if err := flushEvent(); err != nil {
				out.Text = textBuf.String()
				return out, err
			}
			continue
		}
		if strings.HasPrefix(trimmed, ":") {
			continue
		}
		if strings.HasPrefix(trimmed, "event:") {
			if len(dataLines) > 0 {
				if err := flushEvent(); err != nil {
					out.Text = textBuf.String()
					return out, err
				}
			}
			currentEvent = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
			continue
		}
		if strings.HasPrefix(trimmed, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		}
	}

	if err := flushEvent(); err != nil {
		out.Text = textBuf.String()
		return out, err
	}
	if err := scanner.Err(); err != nil {
		out.Text = textBuf.String()
		return out, fmt.Errorf("%w: %v", errPrematureStream, err)
	}
	if !sawMessageStop {
		out.Text = textBuf.String()
		return out, fmt.Errorf("%w: anthropic SSE stream closed before message_stop", errPrematureStream)
	}

	out.Text = textBuf.String()
	if len(toolMap) > 0 {
		indices := make([]int, 0, len(toolMap))
		for idx := range toolMap {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		out.ToolCalls = make([]LeadToolCall, 0, len(indices))
		for _, idx := range indices {
			acc := toolMap[idx]
			if strings.TrimSpace(acc.name) == "" {
				continue
			}
			args := strings.TrimSpace(acc.args.String())
			if args == "" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, LeadToolCall{
				ID:        acc.id,
				Name:      acc.name,
				Arguments: args,
			})
		}
	}
	return out, nil
}

func compactToolArgsPreview(raw string, maxLen int) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if maxLen <= 0 {
		maxLen = 140
	}
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}
