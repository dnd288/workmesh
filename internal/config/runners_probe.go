package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// RunnerStatus describes whether a runner harness binary exists AND is authenticated/configured on the current host.
type RunnerStatus struct {
	ProfileID     string `json:"profileId,omitempty"`
	Executor      string `json:"executor"`
	BinaryFound   bool   `json:"binaryFound"`
	BinaryPath    string `json:"binaryPath,omitempty"`
	Authenticated bool   `json:"authenticated"`
	Ready         bool   `json:"ready"`
	Reason        string `json:"reason"`
}

var supportedHostCLIExecutors = []string{"agy", "claude", "codex", "muse", "omp", "opencode", "pi"}

// CheckRunnerStatus checks both CLI binary presence and real local credentials/auth config on the current host.
func CheckRunnerStatus(profileID string, prof ProfileConfig) RunnerStatus {
	ex := strings.ToLower(strings.TrimSpace(prof.Executor))
	st := RunnerStatus{
		ProfileID: profileID,
		Executor:  ex,
	}

	if ex == "api" {
		st.BinaryFound = true
		st.BinaryPath = prof.BaseURL
		baseLow := strings.ToLower(strings.TrimSpace(prof.BaseURL))
		isLocal := strings.Contains(baseLow, "127.0.0.1") || strings.Contains(baseLow, "localhost")
		keyEnv := strings.TrimSpace(prof.APIKeyEnv)
		hasKey := keyEnv != "" && strings.TrimSpace(os.Getenv(keyEnv)) != ""
		switch {
		case hasKey:
			st.Authenticated = true
			st.Ready = true
			st.Reason = fmt.Sprintf("api ready (%s set)", keyEnv)
		case isLocal:
			st.Authenticated = true
			st.Ready = true
			st.Reason = "local API endpoint configured"
		default:
			st.Reason = fmt.Sprintf("api key %s unset", keyEnv)
		}
		return st
	}

	chk := CheckBinary(ex, prof.Binary, false, profileID)
	st.BinaryFound = chk.Available
	st.BinaryPath = chk.Path
	if !st.BinaryFound {
		st.Reason = fmt.Sprintf("binary %q not installed on host", ex)
		return st
	}

	home, _ := os.UserHomeDir()
	authOK, reason := probeCLIAuth(home, ex, prof)
	st.Authenticated = authOK
	st.Ready = st.BinaryFound && authOK
	st.Reason = reason
	return st
}

// DiscoverHostCLIs inspects all 7 supported CLI harnesses on the current machine.
func DiscoverHostCLIs() []RunnerStatus {
	out := make([]RunnerStatus, 0, len(supportedHostCLIExecutors))
	for _, ex := range supportedHostCLIExecutors {
		out = append(out, CheckRunnerStatus("", ProfileConfig{Executor: ex}))
	}
	return out
}

// EvaluateAllRunners returns live RunnerStatus keyed by profile ID.
func EvaluateAllRunners(rp RuntimeProfilesConfig) map[string]RunnerStatus {
	out := make(map[string]RunnerStatus, len(rp.Profiles))
	keys := make([]string, 0, len(rp.Profiles))
	for k := range rp.Profiles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out[k] = CheckRunnerStatus(k, rp.Profiles[k])
	}
	return out
}

func probeCLIAuth(home, ex string, prof ProfileConfig) (bool, string) {
	switch ex {
	case "agy":
		for _, rel := range []string{
			filepath.Join(".gemini", "antigravity-cli", "antigravity-oauth-token"),
			filepath.Join(".gemini", "antigravity-cli", "credentials.json"),
		} {
			if nonEmptyFile(filepath.Join(home, rel)) {
				return true, fmt.Sprintf("authenticated (~/%s)", rel)
			}
		}
		return false, "not logged in (~/.gemini/antigravity-cli/antigravity-oauth-token missing)"

	case "claude":
		if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" || strings.TrimSpace(os.Getenv("ANTHROPIC_AUTH_TOKEN")) != "" {
			return true, "authenticated (ANTHROPIC_* env set)"
		}
		claudeDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
		if claudeDir == "" {
			claudeDir = filepath.Join(home, ".claude")
		}
		if hasClaudeSettingsEnvKey(filepath.Join(claudeDir, "settings.json")) {
			return true, "authenticated (claude settings.json token set)"
		}
		if hasClaudeOAuthToken(filepath.Join(claudeDir, ".credentials.json")) {
			return true, "authenticated (claude OAuth token set)"
		}
		return false, "not logged in (~/.claude/.credentials.json token empty; no ANTHROPIC_API_KEY)"

	case "codex":
		if strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) != "" {
			return true, "authenticated (OPENAI_API_KEY env set)"
		}
		codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
		if codexHome == "" {
			codexHome = filepath.Join(home, ".codex")
		}
		authPath := filepath.Join(codexHome, "auth.json")
		if hasNonEmptyJSONAuth(authPath) {
			return true, "authenticated (codex auth.json present)"
		}
		return false, "not logged in (~/.codex/auth.json missing; no OPENAI_API_KEY)"

	case "muse":
		museAuth := filepath.Join(home, ".config", "muse", "auth.json")
		if hasJSONMapEntry(museAuth, "providers") {
			return true, "authenticated (~/.config/muse/auth.json providers configured)"
		}
		unsetMeta := false
		for _, k := range prof.UnsetEnv {
			if strings.TrimSpace(k) == "META_API_KEY" {
				unsetMeta = true
				break
			}
		}
		if !unsetMeta && strings.TrimSpace(os.Getenv("META_API_KEY")) != "" {
			return true, "authenticated (META_API_KEY env set)"
		}
		return false, "not logged in (~/.config/muse/auth.json missing)"

	case "omp":
		for _, name := range []string{"models.yml", "config.yml"} {
			if nonEmptyFile(filepath.Join(home, ".omp", "agent", name)) {
				return true, fmt.Sprintf("configured (~/.omp/agent/%s)", name)
			}
		}
		if hasNonEmptyJSONMap(filepath.Join(home, ".omp", "agent", "auth.json")) {
			return true, "authenticated (~/.omp/agent/auth.json)"
		}
		return false, "not configured (~/.omp/agent/{models.yml,config.yml} missing)"

	case "opencode":
		if hasNonEmptyJSONMap(filepath.Join(home, ".local", "share", "opencode", "auth.json")) {
			return true, "authenticated (~/.local/share/opencode/auth.json)"
		}
		if hasJSONMapEntry(filepath.Join(home, ".config", "opencode", "opencode.json"), "provider") {
			return true, "configured (~/.config/opencode/opencode.json provider)"
		}
		return false, "not configured (~/.config/opencode/opencode.json provider & auth.json missing)"

	case "pi":
		if hasNonEmptyJSONMap(filepath.Join(home, ".pi", "agent", "auth.json")) {
			return true, "authenticated (~/.pi/agent/auth.json)"
		}
		if hasNonEmptyJSONMap(filepath.Join(home, ".pi", "agent", "models-store.json")) {
			return true, "configured (~/.pi/agent/models-store.json)"
		}
		return false, "not configured (~/.pi/agent/auth.json empty)"

	default:
		return true, "cli binary present"
	}
}

func nonEmptyFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

func hasNonEmptyJSONMap(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return len(m) > 0
}

func hasJSONMapEntry(path, key string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	sub, ok := m[key].(map[string]any)
	return ok && len(sub) > 0
}

func hasNonEmptyJSONAuth(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	for k, v := range m {
		if v == nil {
			continue
		}
		switch tv := v.(type) {
		case string:
			if strings.TrimSpace(tv) != "" && k != "auth_mode" {
				return true
			}
		case map[string]any:
			if len(tv) > 0 {
				return true
			}
		}
	}
	return false
}

func hasClaudeSettingsEnvKey(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var m struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return strings.TrimSpace(m.Env["ANTHROPIC_API_KEY"]) != "" || strings.TrimSpace(m.Env["ANTHROPIC_AUTH_TOKEN"]) != ""
}

func hasClaudeOAuthToken(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var m struct {
		ClaudeOAuth struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
		} `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return strings.TrimSpace(m.ClaudeOAuth.AccessToken) != "" || strings.TrimSpace(m.ClaudeOAuth.RefreshToken) != ""
}
