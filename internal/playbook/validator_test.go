package playbook

import (
	"os"
	"path/filepath"
	"testing"

	"workmesh/internal/config"
)

func loadTestProfiles(t *testing.T) config.RuntimeProfilesConfig {
	t.Helper()
	rp, err := config.LoadRuntimeProfiles(
		filepath.Join("..", "..", "configs", "runtime-profiles.yaml"),
		filepath.Join("..", "..", "skills"),
	)
	if err != nil {
		t.Fatalf("load profiles: %v", err)
	}
	return rp
}

func TestLoadAndValidateAllPlaybooks(t *testing.T) {
	rp := loadTestProfiles(t)
	byID, list, err := LoadDir(filepath.Join("..", "..", "playbooks"), rp)
	if err != nil {
		t.Fatalf("expected all 3 YAML playbooks to validate cleanly, got: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 playbooks, got %d", len(list))
	}
	for _, id := range []string{"project-deal-proposal", "resource-cv-enrich", "spec-driven-code-factory"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("missing playbook %s", id)
		}
	}
}

func TestValidatorRejectsCyclesMaxLoopsAndUnknownProfile(t *testing.T) {
	rp := loadTestProfiles(t)

	// 1. Cycle in depends_on
	pbCycle := Playbook{
		ID:            "bad-cycle",
		WorkspaceMode: "scratch_ro",
		Roles:         map[string]Role{"ba": {Profile: "deepseek_api"}},
		Stages: []Stage{
			{ID: "a", Kind: "sequential", Role: "ba", DependsOn: []string{"b"}},
			{ID: "b", Kind: "sequential", Role: "ba", DependsOn: []string{"a"}},
		},
	}
	if err := Validate(pbCycle, rp); err == nil {
		t.Fatalf("expected cycle error, got nil")
	}

	// 2. max_loops > 3
	pbLoops := Playbook{
		ID:            "bad-loops",
		WorkspaceMode: "scratch_ro",
		Roles:         map[string]Role{"ba": {Profile: "deepseek_api"}},
		Stages: []Stage{
			{ID: "r", Kind: "review_loop", MaxLoops: 4, ReviewerRole: "ba", AuthorRole: "ba"},
		},
	}
	if err := Validate(pbLoops, rp); err == nil {
		t.Fatalf("expected max_loops > 3 rejection, got nil")
	}

	// 3. Unknown profile
	pbProfile := Playbook{
		ID:            "bad-profile",
		WorkspaceMode: "scratch_ro",
		Roles:         map[string]Role{"ba": {Profile: "nonexistent"}},
		Stages:        []Stage{{ID: "s1", Kind: "sequential", Role: "ba"}},
	}
	if err := Validate(pbProfile, rp); err == nil {
		t.Fatalf("expected unknown profile error, got nil")
	}
}

func TestSaveFileAndFindPlaybookPath(t *testing.T) {
	rp := loadTestProfiles(t)
	tmp := t.TempDir()

	pb := Playbook{
		ID:            "custom-test-pb",
		Name:          "Custom Test PB",
		WorkspaceMode: "scratch_ro",
		Roles: map[string]Role{
			"ba": {Label: "BA", Mention: "@ba", Profile: "agy", Model: "gemini-4-carbon-high"},
		},
		Stages: []Stage{
			{ID: "step1", Kind: "sequential", Role: "ba", Prompt: "Analyze"},
		},
	}
	target := filepath.Join(tmp, "custom.yaml")
	if err := SaveFile(target, pb, rp); err != nil {
		t.Fatalf("SaveFile: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("expected file on disk: %v", err)
	}

	found, err := FindPlaybookPath(tmp, "custom-test-pb")
	if err != nil || found != target {
		t.Fatalf("FindPlaybookPath got (%q, %v), want %q", found, err, target)
	}

	loaded, err := LoadFile(found, rp)
	if err != nil || loaded.ID != pb.ID || loaded.Roles["ba"].Model != "gemini-4-carbon-high" {
		t.Fatalf("LoadFile after SaveFile failed: err=%v loaded=%+v", err, loaded)
	}
}
