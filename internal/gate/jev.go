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
	// DefaultJevBaseURL is TypeSafe Jev's System 1 base URL.
	DefaultJevBaseURL = "https://api.typesafe.ai/v1"
	// DefaultJevModel is the default TypeSafe Jev model name.
	DefaultJevModel = "jev-latest"
	// DefaultJevTimeout is the default request timeout for TypeSafe Jev calls.
	DefaultJevTimeout = 8 * time.Second
	// JevInputCostPerMillionUSD is TypeSafe Jev's input token price ($0.042 / 1M input tokens; output free).
	JevInputCostPerMillionUSD = 0.042
	// JevLongContextHeader unlocks TypeSafe Jev's 262k context window when explicitly enabled.
	JevLongContextHeader = "TypeSafe-Danger-Zone-Long-Context"
)

// JevClient calls TypeSafe Jev's POST /systemone endpoint for System 1 decision gates.
type JevClient struct {
	BaseURL           string
	APIKey            string
	Model             string
	Timeout           time.Duration
	MaxStateTokens    int
	MaxQuestionTokens int
	AllowLongContext  bool
	HTTPClient        *http.Client
}

// NewJevClient creates a JevClient targeting baseURL/systemone.
func NewJevClient(baseURL, apiKey, model string, timeout time.Duration) *JevClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultJevBaseURL
	}
	if strings.TrimSpace(model) == "" {
		model = DefaultJevModel
	}
	if timeout <= 0 {
		timeout = DefaultJevTimeout
	}
	return &JevClient{
		BaseURL:           strings.TrimRight(baseURL, "/"),
		APIKey:            strings.TrimSpace(apiKey),
		Model:             model,
		Timeout:           timeout,
		MaxStateTokens:    DefaultMaxStateTokens,
		MaxQuestionTokens: DefaultMaxQuestionTokens,
		HTTPClient:        &http.Client{},
	}
}

// NewJevClientFromConfig creates a JevClient from runtime-profiles.yaml evaluator settings.
func NewJevClientFromConfig(evCfg config.EvaluatorConfig, apiKey string) *JevClient {
	timeout := DefaultJevTimeout
	if evCfg.TimeoutMs > 0 {
		timeout = time.Duration(evCfg.TimeoutMs) * time.Millisecond
	}
	client := NewJevClient(evCfg.BaseURL, apiKey, evCfg.Model, timeout)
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

func (c *JevClient) Name() string {
	return "jev"
}

type jevQuestionPayload struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type jevRequestPayload struct {
	Model     string                        `json:"model"`
	State     string                        `json:"state"`
	Questions map[string]jevQuestionPayload `json:"questions"`
}

type jevAPIResponse struct {
	Model   string         `json:"model"`
	Results map[string]any `json:"results"`
	Answers map[string]any `json:"answers"`
	Usage   struct {
		InputTokens  int64 `json:"input_tokens"`
		PromptTokens int64 `json:"prompt_tokens"`
		TotalTokens  int64 `json:"total_tokens"`
	} `json:"usage"`
	InputTokens  int64 `json:"input_tokens"`
	PromptTokens int64 `json:"prompt_tokens"`
}

func (c *JevClient) Evaluate(ctx context.Context, req EvalRequest) (EvalResponse, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return EvalResponse{}, fmt.Errorf("missing TYPESAFE_JEV_API_KEY")
	}

	start := time.Now()
	allowLong := req.AllowLongContext || c.AllowLongContext
	effReq := req
	effReq.AllowLongContext = allowLong
	stateBudget, questionBudget := resolveTokenBudgets(effReq, c.MaxStateTokens, c.MaxQuestionTokens)
	trimmedState, stateTokensEst := TrimStateHeadTail(req.State, stateBudget)
	stateHash := domain.SHA256Hex(trimmedState)

	qMap := make(map[string]jevQuestionPayload, len(req.Questions))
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
		qMap[q.ID] = jevQuestionPayload{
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
		model = DefaultJevModel
	}

	payload := jevRequestPayload{
		Model:     model,
		State:     trimmedState,
		Questions: qMap,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return EvalResponse{}, fmt.Errorf("marshal jev request: %w", err)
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

	endpoint := strings.TrimRight(c.BaseURL, "/") + "/systemone"
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return EvalResponse{}, fmt.Errorf("build jev request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	if allowLong {
		httpReq.Header.Set(JevLongContextHeader, "true")
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}

	httpResp, err := httpClient.Do(httpReq)
	if err != nil {
		return EvalResponse{}, fmt.Errorf("jev request failed: %w", err)
	}
	defer httpResp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
	if err != nil {
		return EvalResponse{}, fmt.Errorf("read jev response: %w", err)
	}
	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return EvalResponse{}, fmt.Errorf("jev http %d: %s", httpResp.StatusCode, tailUTF8(strings.TrimSpace(string(respBytes)), 512))
	}

	var parsed jevAPIResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return EvalResponse{}, fmt.Errorf("decode jev response: %w", err)
	}

	rawAnswers := parsed.Results
	if len(rawAnswers) == 0 {
		rawAnswers = parsed.Answers
	}
	if len(rawAnswers) == 0 && len(req.Questions) > 0 {
		return EvalResponse{}, fmt.Errorf("jev response missing results/answers")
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

	inputTokens := parsed.Usage.InputTokens
	if inputTokens == 0 {
		inputTokens = parsed.Usage.PromptTokens
	}
	if inputTokens == 0 {
		inputTokens = parsed.InputTokens
	}
	if inputTokens == 0 {
		inputTokens = parsed.PromptTokens
	}

	respModel := strings.TrimSpace(parsed.Model)
	if respModel == "" {
		respModel = model
	}

	costUSD := float64(inputTokens) / 1_000_000.0 * JevInputCostPerMillionUSD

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
