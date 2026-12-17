package gate

import (
	"os"
	"sort"
	"strings"

	"workmesh/internal/config"
)

// ResolveEvaluatorKind normalizes the evaluator provider kind ("jev" or "gemini_decision").
func ResolveEvaluatorKind(name string, ev config.EvaluatorConfig) string {
	switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
	case "gemini_decision":
		return "gemini_decision"
	case "jev":
		return "jev"
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(name)), "gemini") {
		return "gemini_decision"
	}
	return "jev"
}

// ResolveEvaluatorAPIKey resolves the secret API key for an evaluator from env or Config.
func ResolveEvaluatorAPIKey(cfg *config.Config, name string, ev config.EvaluatorConfig) string {
	if kEnv := strings.TrimSpace(ev.APIKeyEnv); kEnv != "" {
		if v := strings.TrimSpace(os.Getenv(kEnv)); v != "" {
			return v
		}
	}
	kind := ResolveEvaluatorKind(name, ev)
	switch kind {
	case "gemini_decision":
		if v := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); v != "" {
			return v
		}
		if v := strings.TrimSpace(os.Getenv("GOOGLE_API_KEY")); v != "" {
			return v
		}
		if cfg != nil {
			if v := strings.TrimSpace(cfg.GeminiAPIKey); v != "" {
				return v
			}
		}
	default:
		if v := strings.TrimSpace(os.Getenv("TYPESAFE_JEV_API_KEY")); v != "" {
			return v
		}
		if cfg != nil {
			if v := strings.TrimSpace(cfg.JevAPIKey); v != "" {
				return v
			}
		}
	}
	return ""
}

// BuildEvaluatorFromConfig constructs an EvaluatorProvider instance from EvaluatorConfig + key.
func BuildEvaluatorFromConfig(name string, ev config.EvaluatorConfig, apiKey string) EvaluatorProvider {
	if ResolveEvaluatorKind(name, ev) == "gemini_decision" {
		return NewGeminiDecisionClientFromConfig(ev, apiKey)
	}
	return NewJevClientFromConfig(ev, apiKey)
}

func resolveProfileAPIKey(cfg *config.Config, prof config.ProfileConfig) string {
	if kEnv := strings.TrimSpace(prof.APIKeyEnv); kEnv != "" {
		if v := strings.TrimSpace(os.Getenv(kEnv)); v != "" {
			return v
		}
	}
	if cfg == nil {
		return ""
	}
	switch strings.TrimSpace(prof.APIKeyEnv) {
	case "DEEPSEEK_API_KEY":
		return strings.TrimSpace(cfg.DeepSeekAPIKey)
	case "GEMINI_API_KEY", "GOOGLE_API_KEY":
		return strings.TrimSpace(cfg.GeminiAPIKey)
	case "OPENAI_API_KEY":
		return strings.TrimSpace(cfg.OpenAIAPIKey)
	case "OPENROUTER_API_KEY":
		return strings.TrimSpace(cfg.OpenRouterAPIKey)
	case "CUSTOM_OPENAI_API_KEY":
		return strings.TrimSpace(cfg.CustomOpenAIAPIKey)
	default:
		return ""
	}
}

// BuildEvaluatorRegistry constructs ordered System 1 evaluators + fallback chain + named map.
func BuildEvaluatorRegistry(cfg *config.Config) (EvaluatorProvider, EvaluatorProvider, map[string]EvaluatorProvider) {
	named := make(map[string]EvaluatorProvider)
	offline := NewOfflineFallbackEvaluator()
	if cfg == nil {
		return offline, nil, named
	}

	evMap := cfg.RuntimeProfiles.Evaluators
	for name, ev := range evMap {
		if key := ResolveEvaluatorAPIKey(cfg, name, ev); key != "" {
			named[name] = BuildEvaluatorFromConfig(name, ev, key)
		}
	}

	// Build priority order respecting default_evaluator ("auto" prefers jev then gemini_decision).
	pref := strings.TrimSpace(cfg.RuntimeProfiles.DefaultEvaluator)
	seen := make(map[string]bool, len(evMap)+2)
	var order []string
	addOrder := func(id string) {
		if id == "" || seen[id] {
			return
		}
		if _, exists := evMap[id]; exists {
			seen[id] = true
			order = append(order, id)
		}
	}

	if pref != "" && !strings.EqualFold(pref, "auto") {
		addOrder(pref)
		if pref != "gemini_decision" {
			addOrder("gemini_decision")
		}
		if pref != "jev" {
			addOrder("jev")
		}
	} else {
		addOrder("jev")
		addOrder("gemini_decision")
	}

	var extraNames []string
	for name := range evMap {
		if !seen[name] {
			extraNames = append(extraNames, name)
		}
	}
	sort.Strings(extraNames)
	for _, name := range extraNames {
		addOrder(name)
	}

	var chainList []EvaluatorProvider
	for _, id := range order {
		if evProv, ok := named[id]; ok && evProv != nil {
			chainList = append(chainList, evProv)
		}
	}

	// Attach FallbackLLMEvaluator from the highest-priority configured evaluator with a valid fallback_profile.
	for _, id := range order {
		evCfg := evMap[id]
		if evCfg.FallbackProfile == "" {
			continue
		}
		prof, exists := cfg.RuntimeProfiles.Profiles[evCfg.FallbackProfile]
		if !exists {
			continue
		}
		if apiKey := resolveProfileAPIKey(cfg, prof); apiKey != "" {
			chainList = append(chainList, NewFallbackLLMEvaluatorFromProfile(prof, apiKey))
			break
		}
	}

	chainList = append(chainList, offline)
	primary := chainList[0]
	var fallback EvaluatorProvider
	if len(chainList) > 1 {
		fallback = NewChainedEvaluator(chainList[1:]...)
	}
	return primary, fallback, named
}

// BuildEvaluators constructs primary and fallback System 1 EvaluatorProviders from Config.
func BuildEvaluators(cfg *config.Config) (EvaluatorProvider, EvaluatorProvider) {
	primary, fallback, _ := BuildEvaluatorRegistry(cfg)
	return primary, fallback
}
