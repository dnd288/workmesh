package config

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type SettingSpec struct {
	Key       string `json:"key"`
	Group     string `json:"group"` // providers | integrations
	Label     string `json:"label"`
	Hint      string `json:"hint"`
	IsSecret  bool   `json:"isSecret"`
	InputType string `json:"inputType"` // password | text | boolean
}

type SettingStatus struct {
	Key         string `json:"key"`
	Group       string `json:"group"`
	Label       string `json:"label"`
	Hint        string `json:"hint"`
	IsSecret    bool   `json:"isSecret"`
	InputType   string `json:"inputType"`
	IsSet       bool   `json:"isSet"`
	MaskedValue string `json:"maskedValue,omitempty"`
	Value       string `json:"value,omitempty"` // Only populated for non-secret settings (URLs, dirs, booleans)
}

var builtinSettingsSpecs = []SettingSpec{
	// LLM & Evaluator Providers
	{
		Key:       "TYPESAFE_JEV_API_KEY",
		Group:     "providers",
		Label:     "TypeSafe Jev API Key (System 1)",
		Hint:      "Used by System 1 decision_gate (noul/choice/score, ~$0.042/1M input)",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "GEMINI_API_KEY",
		Group:     "providers",
		Label:     "Google Gemini API Key (Gemini Decision / AI Studio)",
		Hint:      "Used by System 1 Gemini Decisions API (gemini-decision-2 / gemini-decision-1, $0.10/1M input, 0 output tokens)",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "DEEPSEEK_API_KEY",
		Group:     "providers",
		Label:     "DeepSeek API Key",
		Hint:      "Used by deepseek_api Direct API runner and System 1 LLM fallback",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "OPENAI_API_KEY",
		Group:     "providers",
		Label:     "OpenAI API Key",
		Hint:      "Used by OpenAI / OpenAI-compatible API profiles",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "ANTHROPIC_API_KEY",
		Group:     "providers",
		Label:     "Anthropic API Key",
		Hint:      "Used by Anthropic Direct API profiles (/v1/messages SSE)",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "OPENROUTER_API_KEY",
		Group:     "providers",
		Label:     "OpenRouter API Key",
		Hint:      "Used with https://openrouter.ai/api/v1 profiles",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "CUSTOM_OPENAI_API_KEY",
		Group:     "providers",
		Label:     "Custom / New-API / Local Key",
		Hint:      "Used by New-API, LiteLLM, vLLM, or Ollama OpenAI-compatible endpoints",
		IsSecret:  true,
		InputType: "password",
	},
	// External Integrations
	{
		Key:       "GITHUB_TOKEN",
		Group:     "integrations",
		Label:     "GitHub Personal Access Token",
		Hint:      "Fallback REST auth for GitHub Issues/PRs when gh CLI is not logged in",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "CRM_MOCK_MODE",
		Group:     "integrations",
		Label:     "CRM Mock Mode (Deals #42 & #43)",
		Hint:      "true = built-in mock deals & CVs; false = connect live WORKMESH_CRM_URL",
		IsSecret:  false,
		InputType: "boolean",
	},
	{
		Key:       "WORKMESH_CRM_URL",
		Group:     "integrations",
		Label:     "NCC CRM Base URL",
		Hint:      "Example: http://127.0.0.1:4000/api (leave blank for mock fixtures)",
		IsSecret:  false,
		InputType: "text",
	},
	{
		Key:       "CRM_API_TOKEN",
		Group:     "integrations",
		Label:     "NCC CRM Bearer Token",
		Hint:      "JWT Bearer token for ncc-crm-v2 read/write-back endpoints",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "WORKMESH_CV_DIR",
		Group:     "integrations",
		Label:     "Local / NAS CV Folder Path",
		Hint:      "Directory scanned by CvPoolAdapter (.md/.txt/.pdf/.docx/.doc)",
		IsSecret:  false,
		InputType: "text",
	},
	{
		Key:       "WORKMESH_MEWORK_URL",
		Group:     "integrations",
		Label:     "Mework Bridge URL",
		Hint:      "Example: http://wsl-host:8080 for Mezon DM HITL approval cards",
		IsSecret:  false,
		InputType: "text",
	},
	{
		Key:       "MEWORK_WEBHOOK_SECRET",
		Group:     "integrations",
		Label:     "Mework Webhook HMAC Secret",
		Hint:      "Shared secret for X-Workmesh-Signature HMAC-SHA256 verification",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "MELLO_BASE_URL",
		Group:     "integrations",
		Label:     "Mello Base URL (One-Way Export)",
		Hint:      "Optional Phase 3 one-way post-approval ticket export endpoint",
		IsSecret:  false,
		InputType: "text",
	},
	{
		Key:       "MELLO_API_KEY",
		Group:     "integrations",
		Label:     "Mello API Key",
		Hint:      "API key used by MelloSyncAdapter / mello-cli after Approve",
		IsSecret:  true,
		InputType: "password",
	},
	{
		Key:       "BLAZO_ENDPOINT",
		Group:     "integrations",
		Label:     "Blazo OTLP Trace Endpoint",
		Hint:      "OTLP/HTTP collector URL (e.g. http://127.0.0.1:4318)",
		IsSecret:  false,
		InputType: "text",
	},
}

// KnownSettingsSpecs returns built-in specs plus any custom api_key_env declared in runtime profiles
// and any extra non-empty keys persisted in data/secrets.env.
func KnownSettingsSpecs(cfg *Config) []SettingSpec {
	specs := make([]SettingSpec, 0, len(builtinSettingsSpecs)+4)
	seen := make(map[string]bool, len(builtinSettingsSpecs)+4)
	for _, s := range builtinSettingsSpecs {
		specs = append(specs, s)
		seen[s.Key] = true
	}

	var dynamicKeys []string
	if cfg != nil {
		for _, prof := range cfg.RuntimeProfiles.Profiles {
			k := strings.TrimSpace(prof.APIKeyEnv)
			if k != "" && !seen[k] {
				seen[k] = true
				dynamicKeys = append(dynamicKeys, k)
			}
		}
		for _, ev := range cfg.RuntimeProfiles.Evaluators {
			k := strings.TrimSpace(ev.APIKeyEnv)
			if k != "" && !seen[k] {
				seen[k] = true
				dynamicKeys = append(dynamicKeys, k)
			}
		}
		if cfg.SecretsPath != "" {
			if m, err := ParseEnvFile(cfg.SecretsPath); err == nil {
				for k := range m {
					if !seen[k] && isAllowedDynamicSettingKey(k) {
						seen[k] = true
						dynamicKeys = append(dynamicKeys, k)
					}
				}
			}
		}
	}
	sort.Strings(dynamicKeys)
	for _, k := range dynamicKeys {
		specs = append(specs, SettingSpec{
			Key:       k,
			Group:     "providers",
			Label:     k,
			Hint:      "Custom provider environment variable referenced by profile or secrets.env",
			IsSecret:  looksLikeSecretKey(k),
			InputType: inputTypeForKey(k),
		})
	}
	return specs
}

func BuildSettingsStatuses(cfg *Config) []SettingStatus {
	specs := KnownSettingsSpecs(cfg)
	out := make([]SettingStatus, 0, len(specs))
	for _, sp := range specs {
		val := strings.TrimSpace(os.Getenv(sp.Key))
		if sp.Key == "CRM_MOCK_MODE" && val == "" && cfg != nil {
			if cfg.CRMMockMode {
				val = "true"
			} else {
				val = "false"
			}
		}
		isSet := val != ""
		st := SettingStatus{
			Key:       sp.Key,
			Group:     sp.Group,
			Label:     sp.Label,
			Hint:      sp.Hint,
			IsSecret:  sp.IsSecret,
			InputType: sp.InputType,
			IsSet:     isSet,
		}
		if isSet {
			if sp.IsSecret {
				st.MaskedValue = MaskSecret(val)
			} else {
				st.Value = val
			}
		}
		out = append(out, st)
	}
	return out
}

func isAllowedDynamicSettingKey(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		if !((r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_') {
			return false
		}
	}
	return true
}

func looksLikeSecretKey(k string) bool {
	u := strings.ToUpper(k)
	return strings.Contains(u, "KEY") || strings.Contains(u, "TOKEN") || strings.Contains(u, "SECRET") || strings.Contains(u, "PASSWORD")
}

func inputTypeForKey(k string) string {
	if looksLikeSecretKey(k) {
		return "password"
	}
	return "text"
}

// MaskSecret masks a secret string while preserving small recognizable prefix/suffix hints.
func MaskSecret(val string) string {
	v := strings.TrimSpace(val)
	if v == "" {
		return ""
	}
	runes := []rune(v)
	if len(runes) <= 8 {
		return "••••"
	}
	return string(runes[:4]) + "…" + string(runes[len(runes)-4:])
}

// ParseEnvFile reads KEY=VALUE lines from an env file (ignoring comments & blank lines).
func ParseEnvFile(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	out := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if key != "" {
			out[key] = val
		}
	}
	return out, scanner.Err()
}

// LoadEnvFiles loads env files in order and calls os.Setenv cleanly.
// Later files in paths override earlier files; if overrideExisting is false,
// pre-existing process environment variables take precedence over files.
func LoadEnvFiles(overrideExisting bool, paths ...string) map[string]string {
	merged := make(map[string]string)
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		entries, err := ParseEnvFile(p)
		if err != nil {
			continue
		}
		for k, v := range entries {
			merged[k] = v
		}
	}
	for k, v := range merged {
		if !overrideExisting && strings.TrimSpace(os.Getenv(k)) != "" {
			continue
		}
		_ = os.Setenv(k, v)
	}
	return merged
}

// SaveSecretsFile merges updates (ignoring empty values), removes clearKeys,
// writes atomically with 0600 permissions, and updates process env immediately.
func SaveSecretsFile(path string, updates map[string]string, clearKeys []string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("secrets path cannot be empty")
	}
	existing, err := ParseEnvFile(path)
	if err != nil {
		return fmt.Errorf("read existing secrets %s: %w", path, err)
	}

	for _, k := range clearKeys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		delete(existing, k)
		_ = os.Unsetenv(k)
	}

	for k, v := range updates {
		k = strings.TrimSpace(k)
		if !isAllowedDynamicSettingKey(k) {
			return fmt.Errorf("invalid setting key %q (allowed: A-Z, 0-9, _)", k)
		}
		clean := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(v), "\r", ""), "\n", "")
		if clean == "" {
			continue
		}
		existing[k] = clean
		_ = os.Setenv(k, clean)
	}

	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("mkdir secrets dir: %w", err)
		}
	}

	keys := make([]string, 0, len(existing))
	for k := range existing {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf strings.Builder
	buf.WriteString("# Workmesh managed secrets & integration settings (mode 0600)\n")
	for _, k := range keys {
		val := strings.ReplaceAll(existing[k], `"`, `\"`)
		if strings.ContainsAny(val, " \t#\"'") {
			buf.WriteString(fmt.Sprintf("%s=\"%s\"\n", k, val))
		} else {
			buf.WriteString(fmt.Sprintf("%s=%s\n", k, val))
		}
	}

	tmp, err := os.CreateTemp(dir, ".secrets-*.env")
	if err != nil {
		return fmt.Errorf("create temp secrets file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.WriteString(buf.String()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename secrets file: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	cleanup = false
	return nil
}
