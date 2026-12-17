package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"workmesh/internal/playbook"
)

const (
	// DefaultMaxStateTokens is the standard state context budget per request.
	DefaultMaxStateTokens = 64000
	// LongContextMaxStateTokens is the extended budget when AllowLongContext is explicitly enabled.
	LongContextMaxStateTokens = 262000
	// DefaultMaxQuestionTokens is the maximum instruction budget per question.
	DefaultMaxQuestionTokens = 32000
)

// EvaluatorProvider implements System 1 decision-gate evaluation.
type EvaluatorProvider interface {
	Name() string
	Evaluate(ctx context.Context, req EvalRequest) (EvalResponse, error)
}

// EvalRequest encapsulates state, questions, and routing rules for a decision gate.
type EvalRequest struct {
	State             string                      `json:"state"`
	Questions         []playbook.DecisionQuestion `json:"questions"`
	Routes            []playbook.DecisionRoute    `json:"routes"`
	AllowLongContext  bool                        `json:"allowLongContext"`
	Model             string                      `json:"model,omitempty"`
	MaxStateTokens    int                         `json:"maxStateTokens,omitempty"`
	MaxQuestionTokens int                         `json:"maxQuestionTokens,omitempty"`
}

// AnswerDetail captures a single normalized decision-gate answer.
type AnswerDetail struct {
	Kind          string             `json:"kind"`
	Value         any                `json:"value"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

// EvalResponse captures the full System 1 evaluation outcome and cost/telemetry metadata.
type EvalResponse struct {
	Provider        string                  `json:"provider"`
	Model           string                  `json:"model"`
	StateHash       string                  `json:"stateHash"`
	StateTokensEst  int64                   `json:"stateTokensEst"`
	LongContextUsed bool                    `json:"longContextUsed"`
	QuestionsJSON   string                  `json:"questionsJson"`
	AnswersJSON     string                  `json:"answersJson"`
	Answers         map[string]AnswerDetail `json:"answers"`
	RouteEnv        map[string]any          `json:"routeEnv"`
	ChosenRoute     string                  `json:"chosenRoute"`
	MinConfidence   float64                 `json:"minConfidence"`
	LatencyMs       int64                   `json:"latencyMs"`
	InputTokens     int64                   `json:"inputTokens"`
	CostUSD         float64                 `json:"costUsd"`
	RawError        string                  `json:"rawError,omitempty"`
}

const truncationMarker = "\n\n... [TRUNCATED BY WORKMESH CONTEXT TRIMMER] ...\n\n"

// EstimateTokens provides a deterministic ~4-bytes/token estimate.
func EstimateTokens(s string) int64 {
	if len(s) == 0 {
		return 0
	}
	return int64((len(s) + 3) / 4)
}

// TrimStateHeadTail keeps text under maxTokens while preserving both the leading context
// and the trailing error/tail block.
func TrimStateHeadTail(s string, maxTokens int) (string, int64) {
	if maxTokens <= 0 {
		maxTokens = DefaultMaxStateTokens
	}
	est := EstimateTokens(s)
	if est <= int64(maxTokens) {
		return s, est
	}

	maxBytes := maxTokens * 4
	if maxBytes <= len(truncationMarker)+16 {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		out := s[:cut]
		return out, EstimateTokens(out)
	}

	budget := maxBytes - len(truncationMarker)
	headBytes := (budget * 2) / 5
	tailBytes := budget - headBytes

	if headBytes > len(s) {
		headBytes = len(s)
	}
	for headBytes > 0 && headBytes < len(s) && !utf8.RuneStart(s[headBytes]) {
		headBytes--
	}

	tailStart := len(s) - tailBytes
	if tailStart < headBytes {
		tailStart = headBytes
	}
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}

	out := s[:headBytes] + truncationMarker + s[tailStart:]
	return out, EstimateTokens(out)
}

func resolveTokenBudgets(req EvalRequest, defaultStateMax, defaultQuestionMax int) (stateMax int, questionMax int) {
	if defaultStateMax <= 0 {
		defaultStateMax = DefaultMaxStateTokens
	}
	if defaultQuestionMax <= 0 {
		defaultQuestionMax = DefaultMaxQuestionTokens
	}

	if req.AllowLongContext {
		stateMax = LongContextMaxStateTokens
		if req.MaxStateTokens > DefaultMaxStateTokens && req.MaxStateTokens <= LongContextMaxStateTokens {
			stateMax = req.MaxStateTokens
		}
	} else {
		stateMax = defaultStateMax
		if req.MaxStateTokens > 0 {
			stateMax = req.MaxStateTokens
		}
		if stateMax > DefaultMaxStateTokens {
			stateMax = DefaultMaxStateTokens
		}
	}

	questionMax = defaultQuestionMax
	if req.MaxQuestionTokens > 0 {
		questionMax = req.MaxQuestionTokens
	}
	if questionMax > DefaultMaxQuestionTokens {
		questionMax = DefaultMaxQuestionTokens
	}
	return stateMax, questionMax
}

// BuildRouteEnv constructs the expression evaluation environment binding each question ID,
// `<id>_confidence`, and `min_confidence`.
func BuildRouteEnv(questions []playbook.DecisionQuestion, answers map[string]AnswerDetail) (map[string]any, float64) {
	env := make(map[string]any, len(questions)*2+1)
	minConf := 1.0
	hasAny := false

	for _, q := range questions {
		ans, ok := answers[q.ID]
		if !ok {
			continue
		}
		env[q.ID] = ans.Value
		env[q.ID+"_confidence"] = ans.Confidence
		if !hasAny || ans.Confidence < minConf {
			minConf = ans.Confidence
			hasAny = true
		}
	}
	if !hasAny && len(answers) > 0 {
		keys := make([]string, 0, len(answers))
		for k := range answers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			ans := answers[k]
			env[k] = ans.Value
			env[k+"_confidence"] = ans.Confidence
			if !hasAny || ans.Confidence < minConf {
				minConf = ans.Confidence
				hasAny = true
			}
		}
	}
	if !hasAny {
		minConf = 0
	}
	env["min_confidence"] = minConf
	return env, minConf
}

// EvaluateRoutes evaluates routes in order via EvaluateExpr; first matching `When` wins `Goto`,
// otherwise the last `Default` route is returned.
func EvaluateRoutes(routes []playbook.DecisionRoute, env map[string]any) (string, error) {
	lastDefault := ""
	for _, rt := range routes {
		if strings.TrimSpace(rt.Default) != "" {
			lastDefault = strings.TrimSpace(rt.Default)
		}
	}
	for _, rt := range routes {
		cond := strings.TrimSpace(rt.When)
		if cond == "" {
			continue
		}
		matched, err := EvaluateExpr(cond, env)
		if err != nil {
			return "", fmt.Errorf("evaluate route %q: %w", cond, err)
		}
		if matched {
			return strings.TrimSpace(rt.Goto), nil
		}
	}
	return lastDefault, nil
}

func lastDefaultRoute(routes []playbook.DecisionRoute, fallback string) string {
	chosen := ""
	for _, rt := range routes {
		if strings.TrimSpace(rt.Default) != "" {
			chosen = strings.TrimSpace(rt.Default)
		}
	}
	if chosen == "" {
		return fallback
	}
	return chosen
}

// DecodeAnswerMap normalizes raw provider answer payloads against req.Questions.
func DecodeAnswerMap(questions []playbook.DecisionQuestion, rawAnswers map[string]any, fallbackConf float64) (map[string]AnswerDetail, error) {
	out := make(map[string]AnswerDetail, len(questions))
	for _, q := range questions {
		raw, ok := rawAnswers[q.ID]
		if !ok {
			return nil, fmt.Errorf("missing answer for question %q", q.ID)
		}
		detail, err := decodeSingleAnswer(q, raw, fallbackConf)
		if err != nil {
			return nil, fmt.Errorf("decode answer for question %q: %w", q.ID, err)
		}
		out[q.ID] = detail
	}
	return out, nil
}

func decodeSingleAnswer(q playbook.DecisionQuestion, raw any, fallbackConf float64) (AnswerDetail, error) {
	kind := strings.ToLower(strings.TrimSpace(q.Kind))
	if kind == "" {
		kind = "noul"
	}

	switch v := raw.(type) {
	case float64:
		return buildScalarAnswer(kind, v, fallbackConf), nil
	case bool:
		if kind == "noul" {
			p := 0.0
			if v {
				p = 1.0
			}
			return buildScalarAnswer("noul", p, fallbackConf), nil
		}
		return AnswerDetail{Kind: kind, Value: v, Confidence: pickFallbackConf(fallbackConf, 1.0)}, nil
	case string:
		return AnswerDetail{Kind: kind, Value: v, Confidence: pickFallbackConf(fallbackConf, 1.0)}, nil
	case map[string]any:
		return decodeMapAnswer(q, kind, v, fallbackConf)
	default:
		return AnswerDetail{}, fmt.Errorf("unsupported answer type %T", raw)
	}
}

func buildScalarAnswer(kind string, val float64, fallbackConf float64) AnswerDetail {
	if kind == "noul" {
		p := clamp01(val)
		conf := math.Max(p, 1.0-p)
		if fallbackConf > 0 {
			conf = fallbackConf
		}
		return AnswerDetail{
			Kind:       "noul",
			Value:      p,
			Confidence: conf,
			Probabilities: map[string]float64{
				"yes": p,
				"no":  1.0 - p,
			},
		}
	}
	return AnswerDetail{
		Kind:       kind,
		Value:      val,
		Confidence: pickFallbackConf(fallbackConf, 1.0),
	}
}

func decodeMapAnswer(q playbook.DecisionQuestion, kind string, m map[string]any, fallbackConf float64) (AnswerDetail, error) {
	probs := extractProbabilities(q, m)
	explicitConf, hasConf := extractFloatField(m, "confidence")

	switch kind {
	case "noul":
		p, ok := extractNoulValue(m, probs)
		if !ok {
			return AnswerDetail{}, fmt.Errorf("missing numeric noul value")
		}
		p = clamp01(p)
		conf := explicitConf
		if !hasConf {
			if fallbackConf > 0 {
				conf = fallbackConf
			} else {
				conf = math.Max(p, 1.0-p)
			}
		}
		if len(probs) == 0 {
			probs = map[string]float64{"yes": p, "no": 1.0 - p}
		}
		return AnswerDetail{
			Kind:          "noul",
			Value:         p,
			Confidence:    clamp01(conf),
			Probabilities: probs,
		}, nil

	case "choice":
		choiceVal, ok := extractStringField(m, "choice", "value", "answer", "selected", "winner")
		if !ok && len(probs) > 0 {
			choiceVal, _ = argmaxProb(probs)
			ok = choiceVal != ""
		}
		if !ok {
			return AnswerDetail{}, fmt.Errorf("missing choice value")
		}
		conf := explicitConf
		if !hasConf {
			if cp, pok := probs[choiceVal]; pok {
				conf = cp
			} else if len(probs) > 0 {
				_, conf = argmaxProb(probs)
			} else {
				conf = pickFallbackConf(fallbackConf, 1.0)
			}
		}
		return AnswerDetail{
			Kind:          "choice",
			Value:         choiceVal,
			Confidence:    clamp01(conf),
			Probabilities: probs,
		}, nil

	case "score":
		var val any
		if rawVal, exists := m["value"]; exists && rawVal != nil {
			val = rawVal
		} else if rawScore, exists := m["score"]; exists && rawScore != nil {
			val = rawScore
		} else if sc, ok := extractFloatField(m, "weighted_score"); ok {
			val = sc
		} else if lbl, ok := extractStringField(m, "label", "level", "selected"); ok {
			val = lbl
		} else if len(probs) > 0 {
			bestKey, _ := argmaxProb(probs)
			val = bestKey
		} else {
			return AnswerDetail{}, fmt.Errorf("missing score value")
		}
		conf := explicitConf
		if !hasConf {
			if len(probs) > 0 {
				_, conf = argmaxProb(probs)
			} else {
				conf = pickFallbackConf(fallbackConf, 1.0)
			}
		}
		return AnswerDetail{
			Kind:          "score",
			Value:         val,
			Confidence:    clamp01(conf),
			Probabilities: probs,
		}, nil

	default:
		return AnswerDetail{}, fmt.Errorf("unsupported question kind %q", kind)
	}
}

func extractProbabilities(q playbook.DecisionQuestion, m map[string]any) map[string]float64 {
	for _, key := range []string{"probabilities", "probs"} {
		raw, ok := m[key]
		if !ok || raw == nil {
			continue
		}
		switch pv := raw.(type) {
		case map[string]any:
			out := make(map[string]float64, len(pv))
			for k, v := range pv {
				if f, ok := toFloat64(v); ok {
					out[k] = f
				}
			}
			if len(out) > 0 {
				return out
			}
		case []any:
			legendRaw, _ := m["legend"].([]any)
			out := make(map[string]float64, len(pv))
			for i, v := range pv {
				f, ok := toFloat64(v)
				if !ok {
					continue
				}
				label := ""
				if i < len(legendRaw) {
					if s, sok := legendRaw[i].(string); sok {
						label = strings.TrimSpace(s)
					}
				}
				if label == "" && i < len(q.Scale) {
					label = strings.TrimSpace(q.Scale[i])
				}
				if label == "" {
					label = strconv.Itoa(i)
				}
				out[label] = f
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return nil
}

func extractNoulValue(m map[string]any, probs map[string]float64) (float64, bool) {
	if raw, ok := m["value"]; ok && raw != nil {
		if b, isBool := raw.(bool); isBool {
			if b {
				return 1.0, true
			}
			return 0.0, true
		}
		if f, fok := toFloat64(raw); fok {
			return f, true
		}
	}
	if f, ok := extractFloatField(m, "noul", "probability", "p", "score", "yes"); ok {
		return f, true
	}
	if probs != nil {
		if p, ok := probs["yes"]; ok {
			return p, true
		}
		if p, ok := probs["true"]; ok {
			return p, true
		}
	}
	return 0, false
}

func extractFloatField(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		if raw, ok := m[k]; ok && raw != nil {
			if f, fok := toFloat64(raw); fok {
				return f, true
			}
		}
	}
	return 0, false
}

func extractStringField(m map[string]any, keys ...string) (string, bool) {
	for _, k := range keys {
		if raw, ok := m[k]; ok && raw != nil {
			if s, sok := raw.(string); sok && strings.TrimSpace(s) != "" {
				return s, true
			}
		}
	}
	return "", false
}

func argmaxProb(probs map[string]float64) (string, float64) {
	if len(probs) == 0 {
		return "", 0
	}
	keys := make([]string, 0, len(probs))
	for k := range probs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	bestKey := keys[0]
	bestVal := probs[bestKey]
	for _, k := range keys[1:] {
		if probs[k] > bestVal {
			bestKey = k
			bestVal = probs[k]
		}
	}
	return bestKey, bestVal
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func pickFallbackConf(preferred, def float64) float64 {
	if preferred > 0 {
		return clamp01(preferred)
	}
	return clamp01(def)
}

func mustMarshalJSON(v any, empty string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return empty
	}
	return string(b)
}
