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
	"strings"
	"time"
)

var errPrematureStream = errors.New("premature SSE stream termination")

// DirectApiExecutor invokes OpenAI-compatible (/chat/completions) and Anthropic
// (/v1/messages) streaming SSE APIs directly using net/http.
type DirectApiExecutor struct {
	httpClient       *http.Client
	RetryBackoff     time.Duration
	MaxStreamRetries int
}

// NewDirectApiExecutor constructs a DirectApiExecutor with optional custom http.Client.
func NewDirectApiExecutor(httpClient *http.Client) *DirectApiExecutor {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &DirectApiExecutor{
		httpClient:       httpClient,
		RetryBackoff:     150 * time.Millisecond,
		MaxStreamRetries: 2,
	}
}

// Type returns "api".
func (d *DirectApiExecutor) Type() string {
	return "api"
}

// Execute runs a streaming completion request against openai_compatible or anthropic endpoints.
func (d *DirectApiExecutor) Execute(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error) {
	started := time.Now()
	res := ExecutionResult{
		AttemptID:    req.AttemptID,
		ProfileID:    req.ProfileID,
		ExecutorType: d.Type(),
		ModelName:    req.Profile.Model,
	}

	timeout := req.Timeout
	if timeout <= 0 && req.Profile.TimeoutSec > 0 {
		timeout = time.Duration(req.Profile.TimeoutSec) * time.Second
	}
	execCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	apiKey := ""
	if envName := strings.TrimSpace(req.Profile.APIKeyEnv); envName != "" {
		apiKey = strings.TrimSpace(os.Getenv(envName))
		if apiKey == "" {
			err := fmt.Errorf("missing API key in env %s", envName)
			res.ExitCode = 1
			res.ErrorMessage = err.Error()
			res.DurationMs = time.Since(started).Milliseconds()
			return res, err
		}
	}

	baseURL := strings.TrimSpace(req.Profile.BaseURL)
	if baseURL == "" {
		err := fmt.Errorf("profile %q missing base_url for api executor", req.ProfileID)
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		res.DurationMs = time.Since(started).Milliseconds()
		return res, err
	}

	provider := strings.ToLower(strings.TrimSpace(req.Profile.Provider))
	if provider == "" {
		if strings.Contains(strings.ToLower(baseURL), "anthropic") {
			provider = "anthropic"
		} else {
			provider = "openai_compatible"
		}
	}

	maxRetries := d.MaxStreamRetries
	if maxRetries < 0 {
		maxRetries = 0
	}

	var attemptRes ExecutionResult
	var attemptErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff := d.RetryBackoff * time.Duration(attempt)
			if backoff > 0 {
				timer := time.NewTimer(backoff)
				select {
				case <-execCtx.Done():
					timer.Stop()
					res.ExitCode = 124
					res.TimedOut = errors.Is(execCtx.Err(), context.DeadlineExceeded)
					res.ErrorMessage = execCtx.Err().Error()
					res.DurationMs = time.Since(started).Milliseconds()
					return res, execCtx.Err()
				case <-timer.C:
				}
			}
		}

		switch provider {
		case "anthropic":
			attemptRes, attemptErr = d.executeAnthropic(execCtx, baseURL, apiKey, req, onDelta)
		case "openai", "openai_compatible":
			attemptRes, attemptErr = d.executeOpenAICompatible(execCtx, baseURL, apiKey, req, onDelta)
		default:
			attemptErr = fmt.Errorf("unsupported direct api provider %q", provider)
			attemptRes.ExitCode = 1
			attemptRes.ErrorMessage = attemptErr.Error()
		}

		attemptRes.AttemptID = req.AttemptID
		attemptRes.ProfileID = req.ProfileID
		attemptRes.ExecutorType = d.Type()
		if attemptRes.ModelName == "" {
			attemptRes.ModelName = req.Profile.Model
		}
		attemptRes.DurationMs = time.Since(started).Milliseconds()

		if attemptErr == nil {
			return attemptRes, nil
		}
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			attemptRes.TimedOut = true
			attemptRes.ExitCode = 124
			return attemptRes, attemptErr
		}
		if errors.Is(attemptErr, errPrematureStream) && attempt < maxRetries && execCtx.Err() == nil {
			continue
		}
		return attemptRes, attemptErr
	}

	return attemptRes, attemptErr
}

func (d *DirectApiExecutor) executeOpenAICompatible(
	ctx context.Context,
	baseURL, apiKey string,
	req ExecutionRequest,
	onDelta func(string),
) (ExecutionResult, error) {
	reqStarted := time.Now()
	res := ExecutionResult{ModelName: req.Profile.Model}

	endpoint := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	messages := make([]map[string]string, 0, 2)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		messages = append(messages, map[string]string{"role": "system", "content": req.SystemPrompt})
	}
	messages = append(messages, map[string]string{"role": "user", "content": req.Prompt})

	payload := map[string]any{
		"model":          req.Profile.Model,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
		"messages":       messages,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
		res.ExitCode = 1
		res.ErrorMessage = msg
		res.RawOutput = msg
		return res, errors.New(msg)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "text/event-stream") {
		outRes, jerr := parseOpenAINonStreamJSON(resp.Body, res, onDelta)
		outRes.TTFTMs = time.Since(reqStarted).Milliseconds()
		return outRes, jerr
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var textBuf strings.Builder
	var rawStream strings.Builder
	sawDone := false
	sawFinish := false
	recordedTTFT := false

	for scanner.Scan() {
		line := scanner.Text()
		rawStream.WriteString(line)
		rawStream.WriteByte('\n')

		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ":") {
			continue
		}
		if !strings.HasPrefix(trimmed, "data:") {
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
					Content string `json:"content"`
				} `json:"delta"`
				Message struct {
					Content string `json:"content"`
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
			res.ExitCode = 1
			res.ErrorMessage = chunk.Error.Message
			res.RawStream = rawStream.String()
			return res, errors.New(chunk.Error.Message)
		}
		if chunk.Model != "" {
			res.ModelName = chunk.Model
		}
		if chunk.Usage != nil {
			if chunk.Usage.PromptTokens > 0 {
				res.InputTokens = chunk.Usage.PromptTokens
			}
			if chunk.Usage.CompletionTokens > 0 {
				res.OutputTokens = chunk.Usage.CompletionTokens
			}
			if chunk.Usage.PromptCacheHitTokens > res.CachedInputTokens {
				res.CachedInputTokens = chunk.Usage.PromptCacheHitTokens
			}
			if chunk.Usage.PromptTokensDetails != nil && chunk.Usage.PromptTokensDetails.CachedTokens > res.CachedInputTokens {
				res.CachedInputTokens = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			if chunk.Usage.CompletionTokensDetails != nil && chunk.Usage.CompletionTokensDetails.ReasoningTokens > res.ReasoningTokens {
				res.ReasoningTokens = chunk.Usage.CompletionTokensDetails.ReasoningTokens
			}
		}
		for _, ch := range chunk.Choices {
			if ch.FinishReason != "" {
				sawFinish = true
			}
			delta := ch.Delta.Content
			if delta == "" {
				delta = ch.Message.Content
			}
			if delta != "" {
				if !recordedTTFT {
					recordedTTFT = true
					res.TTFTMs = time.Since(reqStarted).Milliseconds()
				}
				textBuf.WriteString(delta)
				if onDelta != nil {
					onDelta(delta)
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		res.ExitCode = 1
		res.RawOutput = textBuf.String()
		res.RawStream = rawStream.String()
		res.ErrorMessage = err.Error()
		return res, fmt.Errorf("%w: %v", errPrematureStream, err)
	}

	res.RawOutput = textBuf.String()
	res.RawStream = rawStream.String()

	if !sawDone && !sawFinish {
		res.ExitCode = 1
		res.ErrorMessage = "openai_compatible SSE stream closed before [DONE]"
		return res, errPrematureStream
	}
	return res, nil
}

func parseOpenAINonStreamJSON(r io.Reader, res ExecutionResult, onDelta func(string)) (ExecutionResult, error) {
	body, err := io.ReadAll(io.LimitReader(r, 8*1024*1024))
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}
	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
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
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}
	if parsed.Model != "" {
		res.ModelName = parsed.Model
	}
	if len(parsed.Choices) > 0 {
		res.RawOutput = parsed.Choices[0].Message.Content
		if res.RawOutput != "" && onDelta != nil {
			onDelta(res.RawOutput)
		}
	}
	if parsed.Usage != nil {
		res.InputTokens = parsed.Usage.PromptTokens
		res.OutputTokens = parsed.Usage.CompletionTokens
		if parsed.Usage.PromptCacheHitTokens > res.CachedInputTokens {
			res.CachedInputTokens = parsed.Usage.PromptCacheHitTokens
		}
		if parsed.Usage.PromptTokensDetails != nil && parsed.Usage.PromptTokensDetails.CachedTokens > res.CachedInputTokens {
			res.CachedInputTokens = parsed.Usage.PromptTokensDetails.CachedTokens
		}
		if parsed.Usage.CompletionTokensDetails != nil && parsed.Usage.CompletionTokensDetails.ReasoningTokens > res.ReasoningTokens {
			res.ReasoningTokens = parsed.Usage.CompletionTokensDetails.ReasoningTokens
		}
	}
	res.RawStream = string(body)
	return res, nil
}

func (d *DirectApiExecutor) executeAnthropic(
	ctx context.Context,
	baseURL, apiKey string,
	req ExecutionRequest,
	onDelta func(string),
) (ExecutionResult, error) {
	reqStarted := time.Now()
	res := ExecutionResult{ModelName: req.Profile.Model}

	endpoint := strings.TrimRight(baseURL, "/")
	switch {
	case strings.HasSuffix(endpoint, "/v1/messages"):
	case strings.HasSuffix(endpoint, "/v1"):
		endpoint += "/messages"
	default:
		endpoint += "/v1/messages"
	}

	payload := map[string]any{
		"model":      req.Profile.Model,
		"max_tokens": 8192,
		"stream":     true,
		"messages": []map[string]string{
			{"role": "user", "content": req.Prompt},
		},
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		payload["system"] = req.SystemPrompt
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if apiKey != "" {
		httpReq.Header.Set("x-api-key", apiKey)
	}

	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		res.ExitCode = 1
		res.ErrorMessage = err.Error()
		return res, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
		res.ExitCode = 1
		res.ErrorMessage = msg
		res.RawOutput = msg
		return res, errors.New(msg)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var (
		textBuf          strings.Builder
		rawStream        strings.Builder
		currentEvent     string
		seenMessageStart bool
		sawMessageStop   bool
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
				if textBuf.Len() > 0 {
					// Duplicate message_start mid-stream after partial content: trigger clean stream retry.
					return fmt.Errorf("%w: duplicate message_start after partial content", errPrematureStream)
				}
				// Back-to-back duplicate message_start before deltas: deduplicate cleanly.
				return nil
			}
			seenMessageStart = true
			if msg := asMap(ev["message"]); msg != nil {
				if m := asStr(msg["model"]); m != "" {
					res.ModelName = m
				}
				if usage := asMap(msg["usage"]); usage != nil {
					cacheRead := asInt64(usage["cache_read_input_tokens"])
					res.CachedInputTokens = cacheRead
					res.InputTokens = asInt64(usage["input_tokens"]) +
						cacheRead +
						asInt64(usage["cache_creation_input_tokens"])
				}
			}

		case "content_block_delta":
			if delta := asMap(ev["delta"]); delta != nil {
				if asStr(delta["type"]) == "text_delta" || asStr(delta["text"]) != "" {
					txt := asStr(delta["text"])
					if txt != "" {
						if res.TTFTMs == 0 {
							res.TTFTMs = time.Since(reqStarted).Milliseconds()
						}
						textBuf.WriteString(txt)
						if onDelta != nil {
							onDelta(txt)
						}
					}
				}
			}

		case "message_delta":
			if usage := asMap(ev["usage"]); usage != nil {
				if out := asInt64(usage["output_tokens"]); out > 0 {
					res.OutputTokens = out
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

	for scanner.Scan() {
		line := scanner.Text()
		rawStream.WriteString(line)
		rawStream.WriteByte('\n')

		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if err := flushEvent(); err != nil {
				res.ExitCode = 1
				res.RawOutput = textBuf.String()
				res.RawStream = rawStream.String()
				res.ErrorMessage = err.Error()
				return res, err
			}
			continue
		}
		if strings.HasPrefix(trimmed, ":") {
			continue
		}
		if strings.HasPrefix(trimmed, "event:") {
			if len(dataLines) > 0 {
				if err := flushEvent(); err != nil {
					res.ExitCode = 1
					res.RawOutput = textBuf.String()
					res.RawStream = rawStream.String()
					res.ErrorMessage = err.Error()
					return res, err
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
		res.ExitCode = 1
		res.RawOutput = textBuf.String()
		res.RawStream = rawStream.String()
		res.ErrorMessage = err.Error()
		return res, err
	}
	if err := scanner.Err(); err != nil {
		res.ExitCode = 1
		res.RawOutput = textBuf.String()
		res.RawStream = rawStream.String()
		res.ErrorMessage = err.Error()
		return res, fmt.Errorf("%w: %v", errPrematureStream, err)
	}

	res.RawOutput = textBuf.String()
	res.RawStream = rawStream.String()

	if !sawMessageStop {
		res.ExitCode = 1
		res.ErrorMessage = "anthropic SSE stream closed before message_stop"
		return res, errPrematureStream
	}
	return res, nil
}
