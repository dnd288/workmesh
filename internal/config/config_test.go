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
	for _, want := range []string{"agy", "claude", "codex", "deepseek_api", "muse", "omp", "opencode", "pi"} {
		if _, ok := rp.Profiles[want]; !ok {
			t.Fatalf("expected consolidated runner %q", want)
		}
	}
	for _, legacy := range []string{"agy_pro", "agy_flash", "agy_neon", "agy_carbon"} {
		if _, ok := rp.Profiles[legacy]; ok {
			t.Fatalf("did not expect duplicate agy runner %q after consolidation", legacy)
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
