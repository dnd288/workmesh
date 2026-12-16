package config

import (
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
	if _, ok := rp.Profiles["muse_coder"]; !ok {
		t.Fatalf("expected muse_coder profile")
	}
	if _, ok := rp.Evaluators["jev"]; !ok {
		t.Fatalf("expected jev evaluator")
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
