package gate

import (
	"os"
	"strings"

	"workmesh/internal/config"
)

// BuildEvaluators constructs primary and fallback System 1 EvaluatorProviders from Config.
// Priority: Jev (if API key set) -> Fallback LLM (e.g. deepseek_flash if key set) -> OfflineSafeFallback.
func BuildEvaluators(cfg *config.Config) (EvaluatorProvider, EvaluatorProvider) {
	var jevClient EvaluatorProvider
	var fbLLM EvaluatorProvider

	if cfg != nil {
		if evCfg, ok := cfg.RuntimeProfiles.Evaluators["jev"]; ok {
			jevKey := strings.TrimSpace(os.Getenv(evCfg.APIKeyEnv))
			if jevKey == "" {
				jevKey = strings.TrimSpace(cfg.JevAPIKey)
			}
			if jevKey != "" {
				jevClient = NewJevClientFromConfig(evCfg, jevKey)
			}
			if evCfg.FallbackProfile != "" {
				if prof, exists := cfg.RuntimeProfiles.Profiles[evCfg.FallbackProfile]; exists {
					apiKey := strings.TrimSpace(os.Getenv(prof.APIKeyEnv))
					if apiKey == "" && prof.APIKeyEnv == "DEEPSEEK_API_KEY" {
						apiKey = strings.TrimSpace(cfg.DeepSeekAPIKey)
					}
					if apiKey != "" {
						fbLLM = NewFallbackLLMEvaluatorFromProfile(prof, apiKey)
					}
				}
			}
		}
	}

	offline := NewOfflineFallbackEvaluator()
	if jevClient != nil {
		return jevClient, NewChainedEvaluator(fbLLM, offline)
	}
	if fbLLM != nil {
		return fbLLM, offline
	}
	return offline, nil
}
