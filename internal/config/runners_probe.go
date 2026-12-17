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

// DiscoverHostCandidates returns all 7 supported CLI harnesses (with ProfileID = executor)
// plus API runner candidates configured on the current host (always including deepseek_api).
func DiscoverHostCandidates() []RunnerStatus {
	out := make([]RunnerStatus, 0, len(supportedHostCLIExecutors)+4)
	for _, ex := range supportedHostCLIExecutors {
		prof := DefaultProfileForExecutor(ex)
		out = append(out, CheckRunnerStatus(ex, prof))
	}

	apiCandidates := []string{"deepseek_api", "openai_api", "anthropic_api", "openrouter_api"}
	for _, id := range apiCandidates {
		prof := DefaultProfileForExecutor(id)
		st := CheckRunnerStatus(id, prof)
		if id == "deepseek_api" || st.Ready {
			out = append(out, st)
		}
	}
	return out
}

// DefaultProfileForExecutor returns a clean, path-free default ProfileConfig for a standard runner ID.
func DefaultProfileForExecutor(id string) ProfileConfig {
	if prof, ok := KnownDefaultProfile(id); ok {
		return prof
	}
	return ProfileConfig{
		Executor:    strings.ToLower(strings.TrimSpace(id)),
		Permissions: "read_only_scratch",
		TimeoutSec:  600,
	}
}

// KnownDefaultProfile looks up a built-in default runner configuration by runner ID.
func KnownDefaultProfile(id string) (ProfileConfig, bool) {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "agy":
		return ProfileConfig{
			Executor:    "agy",
			Model:       "gemini-pro-orchestrator-neon",
			Permissions: "worktree_coder",
			TimeoutSec:  900,
		}, true
	case "claude":
		return ProfileConfig{
			Executor:    "claude",
			Permissions: "worktree_coder",
			TimeoutSec:  900,
		}, true
	case "codex":
		return ProfileConfig{
			Executor:    "codex",
			Permissions: "worktree_coder",
			TimeoutSec:  900,
		}, true
	case "muse":
		return ProfileConfig{
			Executor:       "muse",
			UnsetEnv:       []string{"META_API_KEY"},
			Permissions:    "worktree_coder",
			TimeoutSec:     1200,
			RetryOnSignals: []string{"429", "rate limit", "rate_limit", "quota", "too many requests", "5-hour", "weekly limit", "timeout"},
		}, true
	case "omp":
		return ProfileConfig{
			Executor:    "omp",
			Permissions: "worktree_coder",
			TimeoutSec:  1500,
			MaxTime:     "25m",
		}, true
	case "opencode":
		return ProfileConfig{
			Executor:    "opencode",
			Permissions: "read_only_scratch",
			TimeoutSec:  600,
		}, true
	case "pi":
		return ProfileConfig{
			Executor:    "pi",
			Permissions: "worktree_coder",
			TimeoutSec:  900,
		}, true
	case "deepseek_api":
		return ProfileConfig{
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "https://api.deepseek.com/v1",
			APIKeyEnv:   "DEEPSEEK_API_KEY",
			Model:       "deepseek-chat",
			Permissions: "read_only_scratch",
			TimeoutSec:  300,
		}, true
	case "openai_api":
		return ProfileConfig{
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "https://api.openai.com/v1",
			APIKeyEnv:   "OPENAI_API_KEY",
			Model:       "gpt-4.1",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		}, true
	case "anthropic_api":
		return ProfileConfig{
			Executor:    "api",
			Provider:    "anthropic",
			BaseURL:     "https://api.anthropic.com",
			APIKeyEnv:   "ANTHROPIC_API_KEY",
			Model:       "claude-sonnet-4-20250514",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		}, true
	case "openrouter_api":
		return ProfileConfig{
			Executor:    "api",
			Provider:    "openai_compatible",
			BaseURL:     "https://openrouter.ai/api/v1",
			APIKeyEnv:   "OPENROUTER_API_KEY",
			Model:       "anthropic/claude-sonnet-4",
			Permissions: "worktree_coder",
			TimeoutSec:  600,
		}, true
	default:
		return ProfileConfig{}, false
	}
}

// SyncRunnersReport summarizes changes performed by SyncRuntimeProfiles.
type SyncRunnersReport struct {
	Added   []string `json:"added"`
	Kept    []string `json:"kept"`
	Removed []string `json:"removed"`
	Active  []string `json:"active"`
}

var runnerTopoOrder = []string{
	"opencode",
	"muse",
	"agy",
	"claude",
	"codex",
	"omp",
	"pi",
	"deepseek_api",
	"openai_api",
	"anthropic_api",
	"openrouter_api",
}

// SyncRuntimeProfiles updates runtime-profiles runner definitions to match selectedIDs while
// preserving existing per-runner customizations, ensuring strictly acyclic fallback chains,
// and keeping System 1 evaluators & permission presets valid.
func SyncRuntimeProfiles(existing RuntimeProfilesConfig, selectedIDs []string, removeUnselected bool) (RuntimeProfilesConfig, SyncRunnersReport, error) {
	var report SyncRunnersReport
	next := RuntimeProfilesConfig{
		DefaultEvaluator:  strings.TrimSpace(existing.DefaultEvaluator),
		Orchestrator:      existing.Orchestrator,
		Evaluators:        make(map[string]EvaluatorConfig, len(existing.Evaluators)),
		PermissionPresets: make(map[string]PermissionPreset, len(existing.PermissionPresets)),
		Profiles:          make(map[string]ProfileConfig, len(existing.Profiles)),
	}
	if next.DefaultEvaluator == "" {
		next.DefaultEvaluator = "auto"
	}
	for k, v := range existing.Evaluators {
		next.Evaluators[k] = v
	}
	if len(next.Evaluators) == 0 {
		next.Evaluators["gemini_decision"] = EvaluatorConfig{
			Kind:                "gemini_decision",
			BaseURL:             "https://generativelanguage.googleapis.com/v1beta",
			Model:               "gemini-decision-2",
			APIKeyEnv:           "GEMINI_API_KEY",
			TimeoutMs:           10000,
			MaxStateTokens:      64000,
			MaxQuestionTokens:   32000,
			AllowLongContext262: true,
			FallbackProfile:     "deepseek_api",
		}
		next.Evaluators["jev"] = EvaluatorConfig{
			Kind:                "jev",
			BaseURL:             "https://api.typesafe.ai/v1",
			Model:               "jev-latest",
			APIKeyEnv:           "TYPESAFE_JEV_API_KEY",
			TimeoutMs:           8000,
			MaxStateTokens:      64000,
			MaxQuestionTokens:   32000,
			AllowLongContext262: false,
			FallbackProfile:     "deepseek_api",
		}
	}
	for k, v := range existing.PermissionPresets {
		next.PermissionPresets[k] = v
	}
	if _, ok := next.PermissionPresets["read_only_scratch"]; !ok {
		next.PermissionPresets["read_only_scratch"] = PermissionPreset{
			Read:          "auto",
			WriteWorktree: "deny",
			ExternalWrite: "deny",
			Destructive:   "deny",
		}
	}
	if _, ok := next.PermissionPresets["worktree_coder"]; !ok {
		next.PermissionPresets["worktree_coder"] = PermissionPreset{
			Read:          "auto",
			WriteWorktree: "auto",
			ExternalWrite: "confirm",
			Destructive:   "deny",
		}
	}

	selectedSet := make(map[string]bool, len(selectedIDs))
	cleanSelected := make([]string, 0, len(selectedIDs))
	for _, raw := range selectedIDs {
		id := strings.TrimSpace(raw)
		if id == "" || selectedSet[id] {
			continue
		}
		selectedSet[id] = true
		cleanSelected = append(cleanSelected, id)
	}

	// Copy existing profiles first unless we're pruning unselected profiles (and have replacements).
	if !removeUnselected || len(cleanSelected) == 0 {
		for k, prof := range existing.Profiles {
			next.Profiles[k] = cloneProfileConfig(prof)
			if selectedSet[k] {
				report.Kept = append(report.Kept, k)
			}
		}
	} else {
		for k := range existing.Profiles {
			if !selectedSet[k] {
				report.Removed = append(report.Removed, k)
			}
		}
	}

	for _, id := range cleanSelected {
		if prof, exists := existing.Profiles[id]; exists {
			if removeUnselected {
				next.Profiles[id] = cloneProfileConfig(prof)
				report.Kept = append(report.Kept, id)
			}
			continue
		}
		def, ok := KnownDefaultProfile(id)
		if !ok {
			return RuntimeProfilesConfig{}, report, fmt.Errorf("unknown runner %q", id)
		}
		next.Profiles[id] = def
		report.Added = append(report.Added, id)
	}

	if len(next.Profiles) == 0 {
		return RuntimeProfilesConfig{}, report, fmt.Errorf("cannot sync runners: resulting profiles would be empty")
	}

	// Build strictly acyclic fallback chains following runnerTopoOrder.
	topoRank := make(map[string]int, len(runnerTopoOrder))
	activeTopo := make([]string, 0, len(next.Profiles))
	for idx, id := range runnerTopoOrder {
		topoRank[id] = idx
		if _, ok := next.Profiles[id]; ok {
			activeTopo = append(activeTopo, id)
		}
	}

	for i, id := range activeTopo {
		prof := next.Profiles[id]
		var fb []string
		for j := i + 1; j < len(activeTopo) && len(fb) < 2; j++ {
			fb = append(fb, activeTopo[j])
		}
		prof.Fallback = fb
		next.Profiles[id] = prof
	}

	// Sanitize custom (non-topoOrder) profiles so none reference removed profiles or form cycles.
	for id, prof := range next.Profiles {
		if _, inTopo := topoRank[id]; inTopo {
			continue
		}
		var cleanFB []string
		for _, target := range prof.Fallback {
			if target == id {
				continue
			}
			if _, ok := next.Profiles[target]; ok {
				cleanFB = append(cleanFB, target)
			}
		}
		if len(cleanFB) == 0 && len(activeTopo) > 0 {
			cleanFB = []string{activeTopo[len(activeTopo)-1]}
		}
		prof.Fallback = cleanFB
		next.Profiles[id] = prof
	}

	// Repair evaluator fallback_profile references.
	var evalFallback string
	if _, ok := next.Profiles["deepseek_api"]; ok {
		evalFallback = "deepseek_api"
	} else {
		for i := len(activeTopo) - 1; i >= 0; i-- {
			if next.Profiles[activeTopo[i]].Executor == "api" {
				evalFallback = activeTopo[i]
				break
			}
		}
		if evalFallback == "" && len(activeTopo) > 0 {
			evalFallback = activeTopo[len(activeTopo)-1]
		}
	}
	if evalFallback == "" {
		for k := range next.Profiles {
			evalFallback = k
			break
		}
	}
	for k, ev := range next.Evaluators {
		if ev.FallbackProfile != "" {
			if _, ok := next.Profiles[ev.FallbackProfile]; !ok {
				ev.FallbackProfile = evalFallback
				next.Evaluators[k] = ev
			}
		}
	}
	if p := strings.TrimSpace(next.Orchestrator.Profile); p != "" {
		if _, ok := next.Profiles[p]; !ok {
			next.Orchestrator.Profile = ""
		}
	}

	if err := ValidateRuntimeProfiles(next, ""); err != nil {
		return RuntimeProfilesConfig{}, report, err
	}

	for id := range next.Profiles {
		report.Active = append(report.Active, id)
	}
	sort.Strings(report.Added)
	sort.Strings(report.Kept)
	sort.Strings(report.Removed)
	sort.Strings(report.Active)
	return next, report, nil
}

func cloneProfileConfig(p ProfileConfig) ProfileConfig {
	out := p
	if p.UnsetEnv != nil {
		out.UnsetEnv = append([]string(nil), p.UnsetEnv...)
	}
	if p.RetryOnSignals != nil {
		out.RetryOnSignals = append([]string(nil), p.RetryOnSignals...)
	}
	if p.Fallback != nil {
		out.Fallback = append([]string(nil), p.Fallback...)
	}
	if p.Skills != nil {
		out.Skills = append([]string(nil), p.Skills...)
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
