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
)

const (
	// DefaultGeminiDecisionBaseURL is Google's Gemini Decisions REST API base URL.
	DefaultGeminiDecisionBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	// DefaultGeminiDecisionModel is Google's latest System 1 Gemini Decision model.
	DefaultGeminiDecisionModel = "gemini-decision-2"
	// DefaultGeminiDecisionTimeout is the default request timeout for Gemini Decisions API calls.
	DefaultGeminiDecisionTimeout = 10 * time.Second
	// GeminiDecisionInputCostPerMillionUSD is Gemini Decision's input token price ($0.10 / 1M input tokens; output tokens are 0).
	GeminiDecisionInputCostPerMillionUSD = 0.10
)

// GeminiDecisionClient calls Google's POST /decisions endpoint for System 1 decision gates.
type GeminiDecisionClient struct {
	BaseURL           string
	APIKey            string
	Model             string
	Timeout           time.Duration
	MaxStateTokens    int
	MaxQuestionTokens int
	AllowLongContext  bool
	HTTPClient        *http.Client
}

// NewGeminiDecisionClient creates a GeminiDecisionClient targeting baseURL/decisions.
func NewGeminiDecisionClient(baseURL, apiKey, model string, timeout time.Duration) *GeminiDecisionClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultGeminiDecisionBaseURL
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultGeminiDecisionModel
	}
	if timeout <= 0 {
		timeout = DefaultGeminiDecisionTimeout
	}
	return &GeminiDecisionClient{
		BaseURL:           strings.TrimRight(baseURL, "/"),
		APIKey:            strings.TrimSpace(apiKey),
		Model:             model,
		Timeout:           timeout,
		MaxStateTokens:    DefaultMaxStateTokens,
		MaxQuestionTokens: DefaultMaxQuestionTokens,
		AllowLongContext:  true,
		HTTPClient:        &http.Client{},
	}
}

// NewGeminiDecisionClientFromConfig creates a GeminiDecisionClient from runtime-profiles.yaml evaluator settings.
func NewGeminiDecisionClientFromConfig(evCfg config.EvaluatorConfig, apiKey string) *GeminiDecisionClient {
	timeout := DefaultGeminiDecisionTimeout
	if evCfg.TimeoutMs > 0 {
		timeout = time.Duration(evCfg.TimeoutMs) * time.Millisecond
	}
	client := NewGeminiDecisionClient(evCfg.BaseURL, apiKey, evCfg.Model, timeout)
	client.AllowLongContext = evCfg.AllowLongContext262
	maxStateCap := DefaultMaxStateTokens
	if evCfg.AllowLongContext262 {
		maxStateCap = LongContextMaxStateTokens
	}
	if evCfg.MaxStateTokens > 0 && evCfg.MaxStateTokens <= maxStateCap {
		client.MaxStateTokens = evCfg.MaxStateTokens
	}
	if evCfg.MaxQuestionTokens > 0 && evCfg.MaxQuestionTokens <= DefaultMaxQuestionTokens {
		client.MaxQuestionTokens = evCfg.MaxQuestionTokens
	}
	return client
}

func (c *GeminiDecisionClient) Name() string {
	return "gemini_decision"
}

type geminiDecisionQuestionPayload struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type geminiDecisionRequestPayload struct {
	Model     string                                   `json:"model"`
	Input     string                                   `json:"input"`
	Questions map[string]geminiDecisionQuestionPayload `json:"questions"`
}

type geminiDecisionAPIResponse struct {
	Model   string         `json:"model"`
	Answers map[string]any `json:"answers"`
	Results map[string]any `json:"results"`
	Usage   struct {
		TotalInputTokens int64 `json:"total_input_tokens"`
		InputTokens      int64 `json:"input_tokens"`
		PromptTokens     int64 `json:"prompt_tokens"`
		PromptTokenCount int64 `json:"promptTokenCount"`
		TotalTokens      int64 `json:"total_tokens"`
	} `json:"usage"`
	TotalInputTokens int64 `json:"total_input_tokens"`
	InputTokens      int64 `json:"input_tokens"`
}

func (c *GeminiDecisionClient) Evaluate(ctx context.Context, req EvalRequest) (EvalResponse, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return EvalResponse{}, fmt.Errorf("missing GEMINI_API_KEY")
	}

	start := time.Now()
	allowLong := req.AllowLongContext || c.AllowLongContext
	effReq := req
	effReq.AllowLongContext = allowLong
	stateBudget, questionBudget := resolveTokenBudgets(effReq, c.MaxStateTokens, c.MaxQuestionTokens)
	trimmedState, stateTokensEst := TrimStateHeadTail(req.State, stateBudget)
	stateHash := domain.SHA256Hex(trimmedState)

	qMap := make(map[string]geminiDecisionQuestionPayload, len(req.Questions))
	for _, q := range req.Questions {
		kind := strings.ToLower(strings.TrimSpace(q.Kind))
		if kind == "" {
			kind = "noul"
		}
		instructions, _ := TrimStateHeadTail(q.Prompt, questionBudget)
		var criteria any
		switch kind {
		case "choice":
			if len(q.Options) > 0 {
				criteria = q.Options
			}
		case "score":
			if len(q.Scale) > 0 {
				criteria = q.Scale
			}
		}
		qMap[q.ID] = geminiDecisionQuestionPayload{
			Type:         kind,
			Instructions: instructions,
			Criteria:     criteria,
		}
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.Model
	}
	if model == "" {
		model = DefaultGeminiDecisionModel
	}

	payload := geminiDecisionRequestPayload{
		Model:     model,
		Input:     trimmedState,
		Questions: qMap,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return EvalResponse{}, fmt.Errorf("marshal gemini decision request: %w", err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if c.Timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}

	endpoint := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if endpoint == "" {
		endpoint = DefaultGeminiDecisionBaseURL
	}
	if !strings.HasSuffix(endpoint, "/decisions") {
		endpoint += "/decisions"
	}

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return EvalResponse{}, fmt.Errorf("build gemini decision request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-key", c.APIKey)

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}

	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		return EvalResponse{}, fmt.Errorf("gemini decision request failed: %w", err)
	}
	defer httpResp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
	if err != nil {
		return EvalResponse{}, fmt.Errorf("read gemini decision response: %w", err)
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return EvalResponse{}, fmt.Errorf("gemini decision http %d: %s", httpResp.StatusCode, tailUTF8(strings.TrimSpace(string(respBytes)), 512))
	}

	var parsed geminiDecisionAPIResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return EvalResponse{}, fmt.Errorf("decode gemini decision response: %w", err)
	}

	rawAnswers := parsed.Answers
	if len(rawAnswers) == 0 {
		rawAnswers = parsed.Results
	}
	if len(rawAnswers) == 0 && len(req.Questions) > 0 {
		return EvalResponse{}, fmt.Errorf("gemini decision response missing answers/results")
	}

	answers, err := DecodeAnswerMap(req.Questions, rawAnswers, 0)
	if err != nil {
		return EvalResponse{}, err
	}

	routeEnv, minConf := BuildRouteEnv(req.Questions, answers)
	chosenRoute, err := EvaluateRoutes(req.Routes, routeEnv)
	if err != nil {
		return EvalResponse{}, err
	}

	inputTokens := parsed.Usage.TotalInputTokens
	if inputTokens == 0 {
		inputTokens = parsed.Usage.InputTokens
	}
	if inputTokens == 0 {
		inputTokens = parsed.Usage.PromptTokens
	}
	if inputTokens == 0 {
		inputTokens = parsed.Usage.PromptTokenCount
	}
	if inputTokens == 0 {
		inputTokens = parsed.TotalInputTokens
	}
	if inputTokens == 0 {
		inputTokens = parsed.InputTokens
	}

	respModel := strings.TrimSpace(parsed.Model)
	if respModel == "" {
		respModel = model
	}

	costUSD := float64(inputTokens) / 1_000_000.0 * GeminiDecisionInputCostPerMillionUSD

	return EvalResponse{
		Provider:        c.Name(),
		Model:           respModel,
		StateHash:       stateHash,
		StateTokensEst:  stateTokensEst,
		LongContextUsed: allowLong,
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
