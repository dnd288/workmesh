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
		t.Fatalf("expected all YAML playbooks to validate cleanly, got: %v", err)
	}
	if len(list) < 3 {
		t.Fatalf("expected at least 3 built-in playbooks, got %d", len(list))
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

func TestDiscoverAndImportHostSkills(t *testing.T) {
	tmp := t.TempDir()
	hostDir1 := filepath.Join(tmp, "host1")
	hostDir2 := filepath.Join(tmp, "host2")
	linkedTarget := filepath.Join(tmp, "real-skill-target")
	_ = os.MkdirAll(filepath.Join(hostDir1, "presales-estimate"), 0o755)
	_ = os.MkdirAll(linkedTarget, 0o755)
	_ = os.MkdirAll(hostDir2, 0o755)

	_ = os.WriteFile(filepath.Join(hostDir1, "presales-estimate", "SKILL.md"),
		[]byte("---\nname: presales-estimate\ndescription: Presales estimation rules\n---\n# Presales\n"), 0o644)
	_ = os.WriteFile(filepath.Join(linkedTarget, "SKILL.md"),
		[]byte("---\nname: mello-board\ndescription: Symlinked skill\n---\n# Mello\n"), 0o644)
	if err := os.Symlink(linkedTarget, filepath.Join(hostDir2, "mello-board")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	discovered := DiscoverHostSkills(hostDir1, hostDir2)
	if len(discovered) != 2 {
		t.Fatalf("expected 2 discovered host skills (including symlink), got %d: %+v", len(discovered), discovered)
	}

	skillsDir := filepath.Join(tmp, "workmesh-skills")
	agentsDir := filepath.Join(tmp, "workmesh-agents")

	// Import shared skill by slug
	doc, err := ImportHostSkill(skillsDir, agentsDir, "", "", "presales-estimate", "", hostDir1, hostDir2)
	if err != nil || doc.Scope != "shared" || !fileExistsSimple(doc.Path) {
		t.Fatalf("ImportHostSkill shared failed: doc=%+v err=%v", doc, err)
	}

	// Import role-local symlinked skill
	docRole, err := ImportHostSkill(skillsDir, agentsDir, "project-deal-proposal", "ba", "mello-board", "", hostDir1, hostDir2)
	if err != nil || docRole.Scope != "role" || !fileExistsSimple(docRole.Path) {
		t.Fatalf("ImportHostSkill role failed: doc=%+v err=%v", docRole, err)
	}

	// Guard: reject sourcePath not pointing to SKILL.md
	badFile := filepath.Join(tmp, "secret.txt")
	_ = os.WriteFile(badFile, []byte("secret"), 0o644)
	if _, err := ImportHostSkill(skillsDir, agentsDir, "", "", "bad-secret", badFile); err == nil {
		t.Fatalf("expected rejection for non-SKILL.md file")
	}
}

func fileExistsSimple(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func TestPlaybookOrchestratorAndSharedContextFile(t *testing.T) {
	rp := config.RuntimeProfilesConfig{
		Profiles: map[string]config.ProfileConfig{
			"agy": {Executor: "agy"},
		},
	}
	pb := Playbook{
		ID:            "demo_pm",
		Name:          "Demo PM",
		WorkspaceMode: "scratch_ro",
		Orchestrator: config.OrchestratorConfig{
			Profile: "unknown_profile",
		},
		Roles: map[string]Role{
			"worker": {Label: "Worker", Profile: "agy"},
		},
		Stages: []Stage{
			{ID: "s1", Kind: "sequential", Role: "worker", Prompt: "hi"},
		},
	}
	if err := Validate(pb, rp); err == nil {
		t.Fatalf("expected error for unknown orchestrator profile")
	}
	pb.Orchestrator.Profile = "agy"
	if err := Validate(pb, rp); err != nil {
		t.Fatalf("expected valid playbook with orchestrator profile, got: %v", err)
	}

	agentsDir := t.TempDir()
	if got := LoadPlaybookSharedContext(agentsDir, pb.ID); got != "" {
		t.Fatalf("expected empty shared context before save, got %q", got)
	}
	want := "# Playbook Conventions\n- Always write clean Go tests."
	if err := SavePlaybookSharedContext(agentsDir, pb.ID, want); err != nil {
		t.Fatalf("save shared context: %v", err)
	}
	if got := LoadPlaybookSharedContext(agentsDir, pb.ID); got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestSupervisorStageValidation(t *testing.T) {
	rp := loadTestProfiles(t)
	base := Playbook{
		ID:            "sup-valid",
		Name:          "Supervisor Valid",
		WorkspaceMode: "git_worktree",
		Roles: map[string]Role{
			"lead":  {Label: "Tech Lead", Profile: "agy"},
			"coder": {Label: "Coder", Profile: "omp"},
		},
		Stages: []Stage{
			{
				ID:                 "lead_orch",
				Kind:               "supervisor",
				LeadRole:           "lead",
				AllowedWorkers:     []string{"coder"},
				MaxTurns:           5,
				MaxDelegations:     10,
				MaxParallelWorkers: 3,
				Prompt:             "Coordinate delivery.",
			},
			{ID: "hitl", Kind: "hitl_gate", DependsOn: []string{"lead_orch"}},
		},
	}
	if err := Validate(base, rp); err != nil {
		t.Fatalf("expected valid supervisor playbook, got: %v", err)
	}

	// Reject unknown lead_role
	badLead := base
	badLead.Stages = append([]Stage(nil), base.Stages...)
	badLead.Stages[0].LeadRole = "ghost"
	if err := Validate(badLead, rp); err == nil {
		t.Fatalf("expected error for unknown lead_role")
	}

	// Reject lead_role inside allowed_workers
	badSelf := base
	badSelf.Stages = append([]Stage(nil), base.Stages...)
	badSelf.Stages[0].AllowedWorkers = []string{"lead"}
	if err := Validate(badSelf, rp); err == nil {
		t.Fatalf("expected error for lead_role inside allowed_workers")
	}

	// Reject max_turns > MaxSupervisorTurns
	badTurns := base
	badTurns.Stages = append([]Stage(nil), base.Stages...)
	badTurns.Stages[0].MaxTurns = MaxSupervisorTurns + 1
	if err := Validate(badTurns, rp); err == nil {
		t.Fatalf("expected error when max_turns > %d", MaxSupervisorTurns)
	}

	// Reject max_delegations > MaxSupervisorDelegations
	badDel := base
	badDel.Stages = append([]Stage(nil), base.Stages...)
	badDel.Stages[0].MaxDelegations = MaxSupervisorDelegations + 1
	if err := Validate(badDel, rp); err == nil {
		t.Fatalf("expected error when max_delegations > %d", MaxSupervisorDelegations)
	}

	// Check IsDestructiveCommand
	if !IsDestructiveCommand("git push --force origin main") || !IsDestructiveCommand("rm -rf /") || IsDestructiveCommand("go test ./...") {
		t.Fatalf("IsDestructiveCommand guardrail mismatch")
	}

	// Valid lead_harness & decision_router
	validSup := base
	validSup.Stages = append([]Stage(nil), base.Stages...)
	validSup.Stages[0].LeadHarness = "native_go"
	validSup.Stages[0].DecisionRouter = &SupervisorDecisionRouterConfig{
		Provider:      "auto",
		MinConfidence: 0.85,
		FastCoderRole: "coder",
	}
	if err := Validate(validSup, rp); err != nil {
		t.Fatalf("expected valid lead_harness + decision_router, got: %v", err)
	}

	// Reject invalid lead_harness
	badHarness := validSup
	badHarness.Stages = append([]Stage(nil), validSup.Stages...)
	badHarness.Stages[0].LeadHarness = "magic_harness"
	if err := Validate(badHarness, rp); err == nil {
		t.Fatalf("expected error for invalid lead_harness")
	}

	// Reject out-of-range decision_router.min_confidence
	badConf := validSup
	badConf.Stages = append([]Stage(nil), validSup.Stages...)
	badConf.Stages[0].DecisionRouter = &SupervisorDecisionRouterConfig{MinConfidence: 0.2}
	if err := Validate(badConf, rp); err == nil {
		t.Fatalf("expected error for min_confidence=0.2")
	}

	// Reject fast_coder_role == lead_role or unknown role
	badFastCoder := validSup
	badFastCoder.Stages = append([]Stage(nil), validSup.Stages...)
	badFastCoder.Stages[0].DecisionRouter = &SupervisorDecisionRouterConfig{FastCoderRole: "lead"}
	if err := Validate(badFastCoder, rp); err == nil {
		t.Fatalf("expected error when fast_coder_role == lead_role")
	}
	badReviewer := validSup
	badReviewer.Stages = append([]Stage(nil), validSup.Stages...)
	badReviewer.Stages[0].DecisionRouter = &SupervisorDecisionRouterConfig{ReviewerRole: "ghost"}
	if err := Validate(badReviewer, rp); err == nil {
		t.Fatalf("expected error for unknown reviewer_role")
	}
}
