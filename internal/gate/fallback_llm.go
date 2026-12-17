package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/playbook"
)

const (
	DefaultFallbackBaseURL = "https://api.deepseek.com/v1"
	DefaultFallbackModel   = "deepseek-chat"
	DefaultFallbackTimeout = 30 * time.Second
)

// FallbackLLMEvaluator evaluates decision gates via an OpenAI-compatible /chat/completions
// JSON-mode endpoint (e.g. deepseek_flash) when TypeSafe Jev is unavailable.
type FallbackLLMEvaluator struct {
	BaseURL           string
	APIKey            string
	Model             string
	Timeout           time.Duration
	MaxStateTokens    int
	MaxQuestionTokens int
	HTTPClient        *http.Client
}

// NewFallbackLLMEvaluator constructs an OpenAI-compatible JSON-mode evaluator.
func NewFallbackLLMEvaluator(baseURL, apiKey, model string, timeout time.Duration) *FallbackLLMEvaluator {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultFallbackBaseURL
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultFallbackModel
	}
	if timeout <= 0 {
		timeout = DefaultFallbackTimeout
	}
	return &FallbackLLMEvaluator{
		BaseURL:           strings.TrimRight(baseURL, "/"),
		APIKey:            strings.TrimSpace(apiKey),
		Model:             model,
		Timeout:           timeout,
		MaxStateTokens:    DefaultMaxStateTokens,
		MaxQuestionTokens: DefaultMaxQuestionTokens,
		HTTPClient:        &http.Client{},
	}
}

// NewFallbackLLMEvaluatorFromProfile constructs a FallbackLLMEvaluator from a RuntimeProfiles profile.
func NewFallbackLLMEvaluatorFromProfile(prof config.ProfileConfig, apiKey string) *FallbackLLMEvaluator {
	timeout := DefaultFallbackTimeout
	if prof.TimeoutSec > 0 {
		timeout = time.Duration(prof.TimeoutSec) * time.Second
	}
	return NewFallbackLLMEvaluator(prof.BaseURL, apiKey, prof.Model, timeout)
}

func (e *FallbackLLMEvaluator) Name() string {
	return "fallback_llm"
}

type chatCompletionRequest struct {
	Model          string              `json:"model"`
	Messages       []chatMessage       `json:"messages"`
	Temperature    float64             `json:"temperature"`
	ResponseFormat *chatResponseFormat `json:"response_format,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponseFormat struct {
	Type string `json:"type"`
}

type chatCompletionResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		InputTokens      int64 `json:"input_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

func (e *FallbackLLMEvaluator) Evaluate(ctx context.Context, req EvalRequest) (EvalResponse, error) {
	if strings.TrimSpace(e.APIKey) == "" {
		return EvalResponse{}, fmt.Errorf("missing fallback LLM API key")
	}

	start := time.Now()
	// Fallback LLM stays capped at standard 64k state budget regardless of AllowLongContext.
	cappedReq := req
	cappedReq.AllowLongContext = false
	stateBudget, questionBudget := resolveTokenBudgets(cappedReq, e.MaxStateTokens, e.MaxQuestionTokens)
	trimmedState, stateTokensEst := TrimStateHeadTail(req.State, stateBudget)
	stateHash := domain.SHA256Hex(trimmedState)

	trimmedQuestions := make([]playbook.DecisionQuestion, len(req.Questions))
	for i, q := range req.Questions {
		trimmedQuestions[i] = q
		trimmedQuestions[i].Prompt, _ = TrimStateHeadTail(q.Prompt, questionBudget)
	}

	model := strings.TrimSpace(e.Model)
	if model == "" {
		model = DefaultFallbackModel
	}

	sysPrompt := "You are a strict System 1 decision-gate evaluator. Respond ONLY with a valid JSON object matching: " +
		`{"answers": {"<question_id>": {"value": <number_or_string>, "confidence": <0.0_to_1.0>, "probabilities": {<optional_map>}}}}. ` +
		"For kind=noul, value must be a float in [0.0, 1.0] representing probability of Yes. " +
		"For kind=choice, value must be one of the option keys. " +
		"For kind=score, value must be a float in [0.0, 1.0] or one of the scale levels."

	userPayload := map[string]any{
		"state":     trimmedState,
		"questions": trimmedQuestions,
	}
	userBytes, err := json.Marshal(userPayload)
	if err != nil {
		return EvalResponse{}, fmt.Errorf("marshal fallback prompt: %w", err)
	}

	chatReq := chatCompletionRequest{
		Model: model,
		Messages: []chatMessage{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: string(userBytes)},
		},
		Temperature:    0,
		ResponseFormat: &chatResponseFormat{Type: "json_object"},
	}
	bodyBytes, err := json.Marshal(chatReq)
	if err != nil {
		return EvalResponse{}, fmt.Errorf("marshal chat completions request: %w", err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if e.Timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, e.Timeout)
		defer cancel()
	}

	endpoint := strings.TrimRight(e.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return EvalResponse{}, fmt.Errorf("build fallback llm request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+e.APIKey)

	httpClient := e.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}

	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		return EvalResponse{}, fmt.Errorf("fallback llm request failed: %w", err)
	}
	defer httpResp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
	if err != nil {
		return EvalResponse{}, fmt.Errorf("read fallback llm response: %w", err)
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return EvalResponse{}, fmt.Errorf("fallback llm http %d: %s", httpResp.StatusCode, tailUTF8(strings.TrimSpace(string(respBytes)), 512))
	}

	var parsed chatCompletionResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return EvalResponse{}, fmt.Errorf("decode fallback llm response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return EvalResponse{}, fmt.Errorf("fallback llm returned no choices")
	}

	content := stripJSONCodeFence(parsed.Choices[0].Message.Content)
	var contentObj map[string]any
	if err := json.Unmarshal([]byte(content), &contentObj); err != nil {
		return EvalResponse{}, fmt.Errorf("parse fallback llm JSON content: %w", err)
	}

	rawAnswers := extractFallbackAnswers(contentObj)
	topConf, _ := extractFloatField(contentObj, "confidence")
	answers, err := DecodeAnswerMap(req.Questions, rawAnswers, topConf)
	if err != nil {
		return EvalResponse{}, err
	}

	routeEnv, minConf := BuildRouteEnv(req.Questions, answers)
	chosenRoute, err := EvaluateRoutes(req.Routes, routeEnv)
	if err != nil {
		return EvalResponse{}, err
	}

	inputTokens := parsed.Usage.PromptTokens
	if inputTokens == 0 {
		inputTokens = parsed.Usage.InputTokens
	}
	outputTokens := parsed.Usage.CompletionTokens
	costUSD := float64(inputTokens)/1_000_000.0*0.14 + float64(outputTokens)/1_000_000.0*0.28

	respModel := strings.TrimSpace(parsed.Model)
	if respModel == "" {
		respModel = model
	}

	return EvalResponse{
		Provider:        e.Name(),
		Model:           respModel,
		StateHash:       stateHash,
		StateTokensEst:  stateTokensEst,
		LongContextUsed: false,
		QuestionsJSON:   mustMarshalJSON(req.Questions, "[]"),
		AnswersJSON:     mustMarshalJSON(answers, "{}"),
		Answers:         answers,
		RouteEnv:        routeEnv,
		ChosenRoute:     chosenRoute,
		MinConfidence:   minConf,
		LatencyMs:       time.Since(start).Milliseconds(),
		InputTokens:     inputTokens,
		CostUSD:         costUSD,
	}, nil
}

func extractFallbackAnswers(obj map[string]any) map[string]any {
	for _, key := range []string{"answers", "results"} {
		if raw, ok := obj[key]; ok {
			if sub, sok := raw.(map[string]any); sok {
				return sub
			}
		}
	}
	return obj
}

func stripJSONCodeFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
			trimmed = trimmed[idx+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = trimmed[:end]
		}
	}
	return strings.TrimSpace(trimmed)
}

// OfflineFallbackEvaluator provides a safe offline fallback that never silently auto-merges,
// fixing min_confidence at 0.40 and always selecting the route's default (or "escalate_hitl").
type OfflineFallbackEvaluator struct{}

// NewOfflineFallbackEvaluator returns a safe offline fallback evaluator.
func NewOfflineFallbackEvaluator() *OfflineFallbackEvaluator {
	return &OfflineFallbackEvaluator{}
}

func (e *OfflineFallbackEvaluator) Name() string {
	return "offline_fallback"
}

func (e *OfflineFallbackEvaluator) Evaluate(_ context.Context, req EvalRequest) (EvalResponse, error) {
	const offlineConfidence = 0.40

	stateBudget, _ := resolveTokenBudgets(req, DefaultMaxStateTokens, DefaultMaxQuestionTokens)
	trimmedState, stateTokensEst := TrimStateHeadTail(req.State, stateBudget)
	stateHash := domain.SHA256Hex(trimmedState)

	answers := make(map[string]AnswerDetail, len(req.Questions))
	for _, q := range req.Questions {
		kind := strings.ToLower(strings.TrimSpace(q.Kind))
		if kind == "" {
			kind = "noul"
		}
		switch kind {
		case "choice":
			answers[q.ID] = AnswerDetail{
				Kind:       "choice",
				Value:      "unknown",
				Confidence: offlineConfidence,
			}
		case "score":
			answers[q.ID] = AnswerDetail{
				Kind:       "score",
				Value:      offlineConfidence,
				Confidence: offlineConfidence,
			}
		default:
			answers[q.ID] = AnswerDetail{
				Kind:       "noul",
				Value:      0.50,
				Confidence: offlineConfidence,
				Probabilities: map[string]float64{
					"yes": 0.50,
					"no":  0.50,
				},
			}
		}
	}

	routeEnv, _ := BuildRouteEnv(req.Questions, answers)
	routeEnv["min_confidence"] = offlineConfidence
	chosenRoute := lastDefaultRoute(req.Routes, "escalate_hitl")

	return EvalResponse{
		Provider:        e.Name(),
		Model:           "offline_fallback",
		StateHash:       stateHash,
		StateTokensEst:  stateTokensEst,
		LongContextUsed: false,
		QuestionsJSON:   mustMarshalJSON(req.Questions, "[]"),
		AnswersJSON:     mustMarshalJSON(answers, "{}"),
		Answers:         answers,
		RouteEnv:        routeEnv,
		ChosenRoute:     chosenRoute,
		MinConfidence:   offlineConfidence,
		LatencyMs:       0,
		InputTokens:     0,
		CostUSD:         0,
	}, nil
}

// ChainedEvaluator runs evaluators in fallback order (e.g. Jev -> FallbackLLM -> OfflineFallback).
type ChainedEvaluator struct {
	providers []EvaluatorProvider
}

// NewChainedEvaluator creates a ChainedEvaluator executing providers in order until one succeeds.
// Nil entries are ignored; if no providers are supplied, it defaults to OfflineFallbackEvaluator.
func NewChainedEvaluator(providers ...EvaluatorProvider) *ChainedEvaluator {
	var filtered []EvaluatorProvider
	for _, p := range providers {
		if p != nil {
			filtered = append(filtered, p)
		}
	}
	if len(filtered) == 0 {
		filtered = []EvaluatorProvider{NewOfflineFallbackEvaluator()}
	}
	return &ChainedEvaluator{providers: filtered}
}

func (c *ChainedEvaluator) Name() string {
	return "chained"
}

func (c *ChainedEvaluator) Evaluate(ctx context.Context, req EvalRequest) (EvalResponse, error) {
	var errs []string
	for _, p := range c.providers {
		resp, err := p.Evaluate(ctx, req)
		if err == nil {
			if len(errs) > 0 && resp.RawError == "" {
				resp.RawError = strings.Join(errs, "; ")
			}
			return resp, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", p.Name(), err))
	}
	return EvalResponse{}, fmt.Errorf("all evaluators failed: %s", strings.Join(errs, "; "))
}

// FilterEvaluator returns an EvaluatorProvider excluding any sub-provider matching excludeName.
func FilterEvaluator(p EvaluatorProvider, excludeName string) EvaluatorProvider {
	if p == nil || excludeName == "" {
		return p
	}
	if ch, ok := p.(*ChainedEvaluator); ok {
		var kept []EvaluatorProvider
		for _, sub := range ch.providers {
			if sub != nil && sub.Name() != excludeName {
				kept = append(kept, sub)
			}
		}
		if len(kept) == 0 {
			return nil
		}
		return NewChainedEvaluator(kept...)
	}
	if p.Name() == excludeName {
		return nil
	}
	return p
}
