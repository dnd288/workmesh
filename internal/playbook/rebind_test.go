package playbook

import (
	"os"
	"path/filepath"
	"testing"

	"workmesh/internal/config"
)

func TestRebindOrphanedRoles(t *testing.T) {
	dir := t.TempDir()
	rawPB := `id: demo-review
name: Demo Review
workspace_mode: scratch_ro
roles:
  author:
    label: Author
    mention: "@author"
    profile: codex
    model: gpt-5-codex
  reviewer:
    label: Reviewer
    mention: "@reviewer"
    profile: claude
    model: claude-sonnet-4
stages:
  - id: draft
    kind: sequential
    role: author
    prompt: Draft proposal
  - id: review
    kind: review_loop
    depends_on: [draft]
    max_loops: 2
    reviewer_role: reviewer
    author_role: author
    target_artifact: proposal
`
	pbPath := filepath.Join(dir, "demo-review.yaml")
	if err := os.WriteFile(pbPath, []byte(rawPB), 0o644); err != nil {
		t.Fatal(err)
	}

	rp := config.RuntimeProfilesConfig{
		PermissionPresets: map[string]config.PermissionPreset{
			"worktree_coder": {Read: "auto", WriteWorktree: "auto", ExternalWrite: "confirm", Destructive: "deny"},
		},
		Profiles: map[string]config.ProfileConfig{
			"agy": {Executor: "agy", Permissions: "worktree_coder", TimeoutSec: 900},
			"omp": {Executor: "omp", Permissions: "worktree_coder", TimeoutSec: 1500},
		},
	}

	rebound, err := RebindOrphanedRoles(dir, rp)
	if err != nil {
		t.Fatalf("RebindOrphanedRoles: %v", err)
	}
	if len(rebound) != 2 {
		t.Fatalf("expected 2 rebound roles, got %d (%+v)", len(rebound), rebound)
	}

	loaded, err := LoadFile(pbPath, rp)
	if err != nil {
		t.Fatalf("rebound playbook failed validation: %v", err)
	}
	if loaded.Roles["author"].Profile != "agy" {
		t.Fatalf("expected author rebound to agy, got %q", loaded.Roles["author"].Profile)
	}
	if loaded.Roles["author"].Model != "" {
		t.Fatalf("expected author harness-specific model cleared, got %q", loaded.Roles["author"].Model)
	}
	if loaded.Roles["reviewer"].Profile != "omp" {
		t.Fatalf("expected reviewer rebound to distinct second runner omp, got %q", loaded.Roles["reviewer"].Profile)
	}
	if loaded.Roles["reviewer"].Model != "" {
		t.Fatalf("expected reviewer harness-specific model cleared, got %q", loaded.Roles["reviewer"].Model)
	}
}
