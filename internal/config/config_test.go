package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateActualRuntimeProfiles(t *testing.T) {
	profilesPath := filepath.Join("..", "..", "configs", "runtime-profiles.yaml")
	skillsDir := filepath.Join("..", "..", "skills")

	rp, err := LoadRuntimeProfiles(profilesPath, skillsDir)
	if err != nil {
		t.Fatalf("expected runtime-profiles.yaml to validate cleanly, got error: %v", err)
	}
	if _, ok := rp.Profiles["muse"]; !ok {
		t.Fatalf("expected muse runner")
	}
	if rp.Profiles["agy"].Model != "gemini-pro-orchestrator-neon" {
		t.Fatalf("expected agy model gemini-pro-orchestrator-neon, got %q", rp.Profiles["agy"].Model)
	}
	for _, want := range []string{"agy", "deepseek_api", "muse", "omp", "opencode"} {
		if _, ok := rp.Profiles[want]; !ok {
			t.Fatalf("expected host-ready runner %q", want)
		}
	}
	for _, unready := range []string{"agy_pro", "agy_flash", "agy_neon", "agy_carbon", "claude", "codex", "pi"} {
		if _, ok := rp.Profiles[unready]; ok {
			t.Fatalf("did not expect unauthenticated/legacy runner %q in default runtime-profiles.yaml", unready)
		}
	}
	if _, ok := rp.Evaluators["jev"]; !ok {
		t.Fatalf("expected jev evaluator")
	}
	if _, ok := rp.Evaluators["gemini_decision"]; !ok {
		t.Fatalf("expected gemini_decision evaluator")
	}
}

func TestValidateDetectsCycleAndMissingFallback(t *testing.T) {
	badCycle := RuntimeProfilesConfig{
		PermissionPresets: map[string]PermissionPreset{"ro": {Read: "auto"}},
		Profiles: map[string]ProfileConfig{
			"a": {Executor: "api", Permissions: "ro", Fallback: []string{"b"}},
			"b": {Executor: "api", Permissions: "ro", Fallback: []string{"a"}},
		},
	}
	if err := ValidateRuntimeProfiles(badCycle, ""); err == nil {
		t.Fatalf("expected cycle error, got nil")
	}

	badMissing := RuntimeProfilesConfig{
		PermissionPresets: map[string]PermissionPreset{"ro": {Read: "auto"}},
		Profiles: map[string]ProfileConfig{
			"a": {Executor: "api", Permissions: "ro", Fallback: []string{"missing"}},
		},
	}
	if err := ValidateRuntimeProfiles(badMissing, ""); err == nil {
		t.Fatalf("expected missing fallback error, got nil")
	}
}

func TestSecretsSaveLoadMaskAndProfilesRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	secPath := filepath.Join(tmp, "secrets.env")
	t.Setenv("TEST_CUSTOM_SECRET_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")

	err := SaveSecretsFile(secPath, map[string]string{
		"DEEPSEEK_API_KEY":       "sk-1234567890abcdef",
		"TEST_CUSTOM_SECRET_KEY": "tok-abc-xyz",
	}, nil)
	if err != nil {
		t.Fatalf("SaveSecretsFile: %v", err)
	}

	info, err := os.Stat(secPath)
	if err != nil {
		t.Fatalf("stat secrets: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode on secrets.env, got %o", info.Mode().Perm())
	}

	if got := os.Getenv("DEEPSEEK_API_KEY"); got != "sk-1234567890abcdef" {
		t.Fatalf("expected env updated in-process, got %q", got)
	}
	if masked := MaskSecret("sk-1234567890abcdef"); masked != "sk-1…cdef" {
		t.Fatalf("unexpected mask: %q", masked)
	}
	if masked := MaskSecret("short"); masked != "••••" {
		t.Fatalf("unexpected short mask: %q", masked)
	}

	// Verify clear key removes it from file and env
	if err := SaveSecretsFile(secPath, map[string]string{}, []string{"DEEPSEEK_API_KEY"}); err != nil {
		t.Fatalf("SaveSecretsFile clear: %v", err)
	}
	if got := os.Getenv("DEEPSEEK_API_KEY"); got != "" {
		t.Fatalf("expected cleared env key, got %q", got)
	}
	parsed, err := ParseEnvFile(secPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := parsed["DEEPSEEK_API_KEY"]; exists {
		t.Fatalf("expected DEEPSEEK_API_KEY deleted from file")
	}
	if parsed["TEST_CUSTOM_SECRET_KEY"] != "tok-abc-xyz" {
		t.Fatalf("expected custom key kept, got %q", parsed["TEST_CUSTOM_SECRET_KEY"])
	}

	// Profiles atomic round-trip
	rpPath := filepath.Join(tmp, "runtime-profiles.yaml")
	rp := RuntimeProfilesConfig{
		Evaluators: map[string]EvaluatorConfig{
			"jev": {BaseURL: "https://api.typesafe.ai/v1", Model: "jev-latest", FallbackProfile: "openrouter_sonnet"},
		},
		PermissionPresets: map[string]PermissionPreset{
			"read_only_scratch": {Read: "auto", WriteWorktree: "deny", ExternalWrite: "deny", Destructive: "deny"},
		},
		Profiles: map[string]ProfileConfig{
			"openrouter_sonnet": {
				Executor:    "api",
				Provider:    "openai_compatible",
				BaseURL:     "https://openrouter.ai/api/v1",
				APIKeyEnv:   "OPENROUTER_API_KEY",
				Model:       "anthropic/claude-sonnet-4",
				Permissions: "read_only_scratch",
				TimeoutSec:  120,
			},
		},
	}
	if err := SaveRuntimeProfiles(rpPath, rp, ""); err != nil {
		t.Fatalf("SaveRuntimeProfiles: %v", err)
	}
	loaded, err := LoadRuntimeProfiles(rpPath, "")
	if err != nil {
		t.Fatalf("LoadRuntimeProfiles: %v", err)
	}
	if loaded.Profiles["openrouter_sonnet"].Model != "anthropic/claude-sonnet-4" {
		t.Fatalf("round-trip mismatch: %+v", loaded.Profiles["openrouter_sonnet"])
	}
}

func TestCheckRunnerStatusAuthDetection(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("META_API_KEY", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")

	makeBin := func(name string) string {
		p := filepath.Join(binDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. codex binary present, no ~/.codex/auth.json -> Ready=false
	codexSt := CheckRunnerStatus("codex", ProfileConfig{Executor: "codex", Binary: makeBin("codex")})
	if !codexSt.BinaryFound || codexSt.Authenticated || codexSt.Ready {
		t.Fatalf("expected unauthenticated codex Ready=false, got %+v", codexSt)
	}

	// 2. claude binary present, empty accessToken/refreshToken -> Ready=false
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"),
		[]byte(`{"claudeAiOauth":{"accessToken":"","refreshToken":""}}`), 0o600)
	claudeSt := CheckRunnerStatus("claude", ProfileConfig{Executor: "claude", Binary: makeBin("claude")})
	if !claudeSt.BinaryFound || claudeSt.Authenticated || claudeSt.Ready {
		t.Fatalf("expected empty-token claude Ready=false, got %+v", claudeSt)
	}

	// 3. pi binary present, empty {} auth.json -> Ready=false
	_ = os.MkdirAll(filepath.Join(home, ".pi", "agent"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".pi", "agent", "auth.json"), []byte(`{}`), 0o600)
	piSt := CheckRunnerStatus("pi", ProfileConfig{Executor: "pi", Binary: makeBin("pi")})
	if !piSt.BinaryFound || piSt.Authenticated || piSt.Ready {
		t.Fatalf("expected empty pi Ready=false, got %+v", piSt)
	}

	// 4. agy binary present + non-empty antigravity-oauth-token -> Ready=true
	_ = os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token"), []byte("tok"), 0o600)
	agySt := CheckRunnerStatus("agy", ProfileConfig{Executor: "agy", Binary: makeBin("agy")})
	if !agySt.BinaryFound || !agySt.Authenticated || !agySt.Ready {
		t.Fatalf("expected authenticated agy Ready=true, got %+v", agySt)
	}

	// 5. muse binary present + providers: {meta: {...}} -> Ready=true
	_ = os.MkdirAll(filepath.Join(home, ".config", "muse"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".config", "muse", "auth.json"),
		[]byte(`{"schema_version":1,"providers":{"meta":{"token":"abc"}}}`), 0o600)
	museSt := CheckRunnerStatus("muse", ProfileConfig{Executor: "muse", Binary: makeBin("muse"), UnsetEnv: []string{"META_API_KEY"}})
	if !museSt.BinaryFound || !museSt.Authenticated || !museSt.Ready {
		t.Fatalf("expected authenticated muse Ready=true, got %+v", museSt)
	}
}

func TestSyncRuntimeProfilesAcyclicAndPreservesCustomizations(t *testing.T) {
	existing := RuntimeProfilesConfig{
		Evaluators: map[string]EvaluatorConfig{
			"gemini_decision": {
				Kind:            "gemini_decision",
				BaseURL:         "https://generativelanguage.googleapis.com/v1beta",
				Model:           "gemini-decision-2",
				APIKeyEnv:       "GEMINI_API_KEY",
				FallbackProfile: "codex", // will become missing after removal -> must repair!
			},
		},
		PermissionPresets: map[string]PermissionPreset{
			"read_only_scratch": {Read: "auto", WriteWorktree: "deny", ExternalWrite: "deny", Destructive: "deny"},
			"worktree_coder":    {Read: "auto", WriteWorktree: "auto", ExternalWrite: "confirm", Destructive: "deny"},
		},
		Profiles: map[string]ProfileConfig{
			"agy": {
				Executor:    "agy",
				Model:       "custom-user-model",
				Permissions: "worktree_coder",
				TimeoutSec:  1234,
				Skills:      []string{"custom-skill"},
				Fallback:    []string{"omp"},
			},
			"omp": {
				Executor:    "omp",
				Permissions: "worktree_coder",
				TimeoutSec:  1500,
				Fallback:    []string{"agy"}, // old cycle in existing -> must be rebuilt acyclic!
			},
			"codex": {
				Executor:    "codex",
				Permissions: "worktree_coder",
				TimeoutSec:  900,
			},
		},
	}

	next, report, err := SyncRuntimeProfiles(existing, []string{"agy", "omp", "muse", "deepseek_api"}, true)
	if err != nil {
		t.Fatalf("SyncRuntimeProfiles failed: %v", err)
	}
	if next.Profiles["agy"].Model != "custom-user-model" || next.Profiles["agy"].TimeoutSec != 1234 {
		t.Fatalf("expected custom agy settings preserved, got %+v", next.Profiles["agy"])
	}
	if _, ok := next.Profiles["codex"]; ok {
		t.Fatalf("expected unselected codex removed")
	}
	if _, ok := next.Profiles["muse"]; !ok {
		t.Fatalf("expected muse added")
	}
	if _, ok := next.Profiles["deepseek_api"]; !ok {
		t.Fatalf("expected deepseek_api added")
	}
	if next.Evaluators["gemini_decision"].FallbackProfile != "deepseek_api" {
		t.Fatalf("expected evaluator fallback repaired to deepseek_api, got %q", next.Evaluators["gemini_decision"].FallbackProfile)
	}
	if len(report.Added) != 2 || len(report.Kept) != 2 || len(report.Removed) != 1 || report.Removed[0] != "codex" {
		t.Fatalf("unexpected sync report: %+v", report)
	}
	if err := ValidateRuntimeProfiles(next, ""); err != nil {
		t.Fatalf("synced profiles must validate cleanly: %v", err)
	}
}

func TestOrchestratorConfigValidationAndSync(t *testing.T) {
	disabled := false
	rp := RuntimeProfilesConfig{
		DefaultEvaluator: "auto",
		Orchestrator: OrchestratorConfig{
			Enabled:         &disabled,
			Profile:         "codex",
			Model:           "gpt-5-mini",
			MaxContextBytes: 12000,
		},
		Profiles: map[string]ProfileConfig{
			"agy":   {Executor: "agy"},
			"codex": {Executor: "codex"},
		},
	}
	if rp.Orchestrator.IsEnabled() {
		t.Fatalf("expected disabled orchestrator when Enabled=false")
	}
	if !(OrchestratorConfig{}).IsEnabled() {
		t.Fatalf("expected zero-value OrchestratorConfig to default enabled")
	}
	if err := ValidateRuntimeProfiles(rp, ""); err != nil {
		t.Fatalf("expected valid orchestrator profile: %v", err)
	}

	bad := rp
	bad.Orchestrator.Profile = "nonexistent"
	if err := ValidateRuntimeProfiles(bad, ""); err == nil {
		t.Fatalf("expected error for missing orchestrator profile")
	}

	synced, _, err := SyncRuntimeProfiles(rp, []string{"agy"}, true)
	if err != nil {
		t.Fatalf("SyncRuntimeProfiles failed: %v", err)
	}
	if synced.Orchestrator.Profile != "" {
		t.Fatalf("expected removed orchestrator profile cleared to Auto Fast-Path, got %q", synced.Orchestrator.Profile)
	}
	if synced.Orchestrator.MaxContextBytes != 12000 || synced.Orchestrator.IsEnabled() {
		t.Fatalf("expected orchestrator settings preserved on sync: %+v", synced.Orchestrator)
	}
}
