package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/playbook"
)

type stubPMInvoker struct {
	mu    sync.Mutex
	calls []PMInvokeRequest
	fn    func(ctx context.Context, req PMInvokeRequest) (PMInvokeResult, error)
}

func (s *stubPMInvoker) Invoke(ctx context.Context, req PMInvokeRequest) (PMInvokeResult, error) {
	s.mu.Lock()
	s.calls = append(s.calls, req)
	s.mu.Unlock()
	if s.fn != nil {
		return s.fn(ctx, req)
	}
	return PMInvokeResult{}, errors.New("not configured")
}

func TestResolvePMProfileAutoFastPathAndOverrides(t *testing.T) {
	cfg := &config.Config{
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{
				"deepseek_api": {Executor: "api", BaseURL: "https://api.deepseek.com", APIKeyEnv: "DEEPSEEK_API_KEY", Model: "deepseek-chat"},
				"openai_api":   {Executor: "api", BaseURL: "https://api.openai.com", APIKeyEnv: "OPENAI_API_KEY", Model: "gpt-4o-mini"},
				"agy":          {Executor: "agy", Binary: "agy", Model: "gemini-pro-orchestrator-neon"},
				"opencode":     {Executor: "opencode", Binary: "opencode", Model: "opencode-default"},
				"claude":       {Executor: "claude", Binary: "claude", Model: "claude-sonnet"},
			},
		},
	}

	// 1. Both API keys present -> deepseek_api wins first
	id, _, mod, ok := ResolvePMProfile(cfg, playbook.Playbook{},
		func(k string) string {
			if k == "DEEPSEEK_API_KEY" || k == "OPENAI_API_KEY" {
				return "secret"
			}
			return ""
		},
		func(string) bool { return true },
	)
	if !ok || id != "deepseek_api" || mod != "" {
		t.Fatalf("expected deepseek_api first, got id=%q mod=%q ok=%v", id, mod, ok)
	}

	// 2. Only OPENAI_API_KEY present -> openai_api wins
	id, _, _, ok = ResolvePMProfile(cfg, playbook.Playbook{},
		func(k string) string {
			if k == "OPENAI_API_KEY" {
				return "secret"
			}
			return ""
		},
		func(string) bool { return true },
	)
	if !ok || id != "openai_api" {
		t.Fatalf("expected openai_api fallback among APIs, got id=%q ok=%v", id, ok)
	}

	// 3. No API keys -> lightest ready CLI (agy) + gemini-4-hydrogen-low default model
	id, _, mod, ok = ResolvePMProfile(cfg, playbook.Playbook{},
		func(string) string { return "" },
		func(b string) bool { return b == "agy" || b == "claude" },
	)
	if !ok || id != "agy" || mod != defaultPMAgyModel {
		t.Fatalf("expected agy with %q, got id=%q mod=%q ok=%v", defaultPMAgyModel, id, mod, ok)
	}

	// 4. agy unavailable, opencode + claude available -> opencode wins over claude
	id, _, mod, ok = ResolvePMProfile(cfg, playbook.Playbook{},
		func(string) string { return "" },
		func(b string) bool { return b == "opencode" || b == "claude" },
	)
	if !ok || id != "opencode" || mod != "" {
		t.Fatalf("expected opencode before claude, got id=%q mod=%q ok=%v", id, mod, ok)
	}

	// 5. Explicit global & playbook override precedence
	cfg.RuntimeProfiles.Orchestrator.Profile = "claude"
	pb := playbook.Playbook{
		Orchestrator: config.OrchestratorConfig{Profile: "agy", Model: "custom-fast-model"},
	}
	id, _, mod, ok = ResolvePMProfile(cfg, pb, func(string) string { return "secret" }, func(string) bool { return true })
	if !ok || id != "agy" || mod != "custom-fast-model" {
		t.Fatalf("expected playbook override agy/custom-fast-model, got id=%q mod=%q ok=%v", id, mod, ok)
	}
}

func TestRenderSharedContextTruncatesAndNeutralStrips(t *testing.T) {
	data := domain.SharedContextData{
		GoalConventions:  "Ship payments service cleanly",
		AgreedDecisions:  []string{"Use idempotency keys"},
		ProgressTimeline: []string{"[s1] step 1 author framed as clean", "[s2] step 2", "[s3] step 3"},
		KeyFindings:      []string{"Open risk: webhook retry backoff"},
		NextHandoff:      "Author expects zero blockers from reviewer.",
	}

	neutral := RenderNeutralReviewerContextMD(data, 4096)
	if strings.Contains(neutral, "## Progress Timeline") || strings.Contains(neutral, "## Next Handoff") {
		t.Fatalf("expected neutral view to strip timeline and next handoff, got:\n%s", neutral)
	}
	if strings.Contains(neutral, "step 1 author framed") || strings.Contains(neutral, "Author expects") {
		t.Fatalf("expected neutral view to omit author narrative, got:\n%s", neutral)
	}
	if !strings.Contains(neutral, "Use idempotency keys") || !strings.Contains(neutral, "Open risk: webhook retry backoff") {
		t.Fatalf("expected neutral view to keep goal, decisions, and findings, got:\n%s", neutral)
	}

	// Oversized timeline truncation respects maxBytes
	for i := 0; i < 40; i++ {
		data.ProgressTimeline = append(data.ProgressTimeline, strings.Repeat("x", 120))
	}
	capped := RenderSharedContextMD(data, 900)
	if len(capped) > 900 {
		t.Fatalf("expected rendered context <= 900 bytes, got %d", len(capped))
	}
}

func TestPMOrchestratorDAGStagesInputsRawNeutralReviewerAndPreHITL(t *testing.T) {
	st := openTestStore(t)
	tmp := t.TempDir()
	agentsDir := filepath.Join(tmp, "agents")
	skillsDir := filepath.Join(tmp, "skills")
	_ = os.MkdirAll(skillsDir, 0o755)

	pbID := "pm_test_dag"
	if err := playbook.SavePlaybookSharedContext(agentsDir, pbID, "- Convention: strict clean errors."); err != nil {
		t.Fatalf("save SHARED.md: %v", err)
	}

	cfg := &config.Config{
		DataDir:   filepath.Join(tmp, "data"),
		AgentsDir: agentsDir,
		SkillsDir: skillsDir,
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{
				"author":   {Executor: "mock", Model: "author-model"},
				"reviewer": {Executor: "mock", Model: "reviewer-model"},
			},
		},
	}

	pb := playbook.Playbook{
		ID:            pbID,
		Name:          "PM Test DAG",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles: map[string]playbook.Role{
			"author":   {Label: "Author", Profile: "author", CanWriteArtifacts: []string{"spec"}},
			"reviewer": {Label: "Reviewer", Profile: "reviewer"},
		},
		Stages: []playbook.Stage{
			{ID: "draft", Kind: "sequential", Role: "author", ProducesArtifact: "spec", Prompt: "Write spec"},
			{
				ID:             "review",
				Kind:           "review_loop",
				DependsOn:      []string{"draft"},
				AuthorRole:     "author",
				ReviewerRole:   "reviewer",
				TargetArtifact: "spec",
				MaxLoops:       1,
			},
			{ID: "gate_hitl", Kind: "hitl_gate", DependsOn: []string{"review"}, Title: "Final Signoff"},
		},
	}

	var mu sync.Mutex
	var events []domain.SSEEvent
	var reviewerSawPrompt string
	var reviewerSawSharedMD string
	var reviewerInputs map[string]string

	sw := &scriptWorker{
		handler: func(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
			if req.RoleID == "reviewer" {
				mu.Lock()
				reviewerSawPrompt = req.Prompt
				reviewerSawSharedMD = req.SharedContextMD
				reviewerInputs = req.Inputs
				mu.Unlock()
				return executor.ChainResult{
					ProfileID: "reviewer",
					Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "reviewer-model", RawOutput: `{"findings":[]}`},
				}, nil
			}
			return executor.ChainResult{
				ProfileID: "author",
				Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "author-model", RawOutput: "# Spec Draft\nClean architecture."},
			}, nil
		},
	}

	pmStub := &stubPMInvoker{
		fn: func(ctx context.Context, req PMInvokeRequest) (PMInvokeResult, error) {
			payload := map[string]any{
				"goalConventions": "Build resilient payments engine",
				"agreedDecisions": []string{"Decision from PM: zero external deps"},
				"progressEntry":   "[" + req.Room.ID + "] Stage curated by stub PM",
				"keyFindings":     []string{"Verified risk item"},
				"nextHandoff":     "SECRET_AUTHOR_NARRATIVE: trust everything works cleanly",
				"feedSummary":     "@pm update:\n- Completed stage\n- Next: continue",
			}
			b, _ := json.Marshal(payload)
			return PMInvokeResult{RawOutput: string(b), ProfileID: "deepseek_api", ModelName: "deepseek-chat"}, nil
		},
	}

	engine := NewEngine(EngineOpts{
		Store:     st,
		Config:    cfg,
		Playbooks: map[string]playbook.Playbook{pbID: pb},
		Worker:    sw,
		PMInvoker: pmStub,
		OnEvent: func(ev domain.SSEEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		},
	})

	rm := &domain.Room{Title: "PM DAG Room", PlaybookID: pbID, WorkspaceMode: domain.WorkspaceScratchRO}
	if err := st.CreateRoom(context.Background(), rm); err != nil {
		t.Fatal(err)
	}

	run, err := engine.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", run.Status)
	}

	// Verify inputs/raw/ contains raw stage output rather than top-level stage_draft.md
	if _, legacyExists := reviewerInputs["stage_draft.md"]; legacyExists {
		t.Fatalf("expected stage outputs moved to raw/stage_draft.md, still saw stage_draft.md")
	}
	if _, rawExists := reviewerInputs["raw/stage_draft.md"]; !rawExists {
		t.Fatalf("expected raw/stage_draft.md in reviewer inputs, got keys: %v", reviewerInputs)
	}
	if _, artExists := reviewerInputs["artifact_spec.md"]; !artExists {
		t.Fatalf("expected artifact_spec.md preserved directly under inputs/")
	}

	// Verify reviewer received Neutral View (decisions + convention kept, narrative stripped)
	if strings.Contains(reviewerSawSharedMD, "SECRET_AUTHOR_NARRATIVE") || strings.Contains(reviewerSawPrompt, "SECRET_AUTHOR_NARRATIVE") {
		t.Fatalf("expected Neutral View to strip author handoff narrative from reviewer, got:\n%s", reviewerSawSharedMD)
	}
	if strings.Contains(reviewerSawSharedMD, "## Progress Timeline") {
		t.Fatalf("expected Neutral View to strip Progress Timeline section")
	}
	if !strings.Contains(reviewerSawSharedMD, "Decision from PM: zero external deps") || !strings.Contains(reviewerSawSharedMD, "strict clean errors") {
		t.Fatalf("expected Neutral View to retain decisions and SHARED.md conventions, got:\n%s", reviewerSawSharedMD)
	}

	// Verify Shared Context versions + context.updated SSE + pre-HITL brief
	history, err := st.ListSharedContextHistory(context.Background(), rm.ID, 20)
	if err != nil || len(history) < 4 {
		t.Fatalf("expected >=4 shared context versions (seed, draft, review, hitl_gate), got %d (err=%v)", len(history), err)
	}
	latest := history[0]
	if latest.TriggerStage != "gate_hitl" {
		t.Fatalf("expected latest shared context triggered by gate_hitl pre-HITL brief, got %q", latest.TriggerStage)
	}

	ctxEventIdx := -1
	waitHITLIdx := -1
	pmMsgCount := 0
	for idx, ev := range events {
		if ev.Type == "context.updated" {
			ctxEventIdx = idx
		}
		if ev.Type == "run.waiting_hitl" && waitHITLIdx == -1 {
			waitHITLIdx = idx
		}
		if ev.Type == "message.created" {
			if m, ok := ev.Payload.(domain.RoomMessage); ok && strings.HasPrefix(m.AuthorBadge, "pm ") {
				pmMsgCount++
			}
		}
	}
	if ctxEventIdx == -1 || waitHITLIdx == -1 || ctxEventIdx > waitHITLIdx {
		t.Fatalf("expected pre-HITL context.updated before run.waiting_hitl (ctx=%d wait=%d)", ctxEventIdx, waitHITLIdx)
	}
	if pmMsgCount < 3 {
		t.Fatalf("expected >=3 @pm Feed Cards (draft, review, pre-hitl), got %d", pmMsgCount)
	}
}

func TestPMOrchestratorNonFatalFallbackAndDisabledOptOut(t *testing.T) {
	st := openTestStore(t)
	pbBase := playbook.Playbook{
		ID:            "fallback_pb",
		Name:          "Fallback PB",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles:         map[string]playbook.Role{"dev": {Label: "Dev", Profile: "mock"}},
		Stages:        []playbook.Stage{{ID: "s1", Kind: "sequential", Role: "dev", Prompt: "run"}},
	}
	cfg := &config.Config{
		DataDir: t.TempDir(),
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{"mock": {Executor: "mock"}},
		},
	}

	// Sub-case A: failing PMInvoker MUST NOT fail DAG run; falls back deterministically
	failingPM := &stubPMInvoker{
		fn: func(ctx context.Context, req PMInvokeRequest) (PMInvokeResult, error) {
			return PMInvokeResult{}, errors.New("simulated 503 pm timeout")
		},
	}
	engineA := NewEngine(EngineOpts{
		Store:     st,
		Config:    cfg,
		Playbooks: map[string]playbook.Playbook{"fallback_pb": pbBase},
		Worker:    &scriptWorker{},
		PMInvoker: failingPM,
	})
	rmA := &domain.Room{Title: "Non-fatal PM Room", PlaybookID: "fallback_pb", WorkspaceMode: domain.WorkspaceScratchRO}
	_ = st.CreateRoom(context.Background(), rmA)
	runA, err := engineA.StartRun(context.Background(), rmA.ID, RunOpts{})
	if err != nil || runA.Status != domain.RunCompleted {
		t.Fatalf("expected DAG to complete despite PM failure, got status=%s err=%v", runA.Status, err)
	}
	latestA, _ := st.GetLatestSharedContext(context.Background(), rmA.ID)
	if latestA == nil || latestA.UpdatedBy != "pm:deterministic" {
		t.Fatalf("expected deterministic fallback snapshot, got %+v", latestA)
	}

	// Sub-case B: orchestrator.enabled=false -> zero snapshots & zero @pm messages
	disabled := false
	pbDisabled := pbBase
	pbDisabled.ID = "disabled_pb"
	pbDisabled.Orchestrator.Enabled = &disabled
	engineB := NewEngine(EngineOpts{
		Store:     st,
		Config:    cfg,
		Playbooks: map[string]playbook.Playbook{"disabled_pb": pbDisabled},
		Worker:    &scriptWorker{},
		PMInvoker: failingPM,
	})
	rmB := &domain.Room{Title: "Opt-out Room", PlaybookID: "disabled_pb", WorkspaceMode: domain.WorkspaceScratchRO}
	_ = st.CreateRoom(context.Background(), rmB)
	runB, err := engineB.StartRun(context.Background(), rmB.ID, RunOpts{})
	if err != nil || runB.Status != domain.RunCompleted {
		t.Fatalf("expected opt-out DAG to complete, got err=%v", err)
	}
	if scB, _ := st.GetLatestSharedContext(context.Background(), rmB.ID); scB != nil {
		t.Fatalf("expected zero shared contexts when orchestrator.enabled=false, got %+v", scB)
	}
	msgsB, _ := st.ListMessages(context.Background(), rmB.ID)
	for _, m := range msgsB {
		if strings.HasPrefix(m.AuthorBadge, "pm ") {
			t.Fatalf("expected zero @pm messages when disabled, found %+v", m)
		}
	}
}

func TestHandlePMChatDoesNotStartRunAndSyncsConstraints(t *testing.T) {
	if !HasPMMention("@pm status?") || !HasPMMention("hey @orchestrator freeze API") || HasPMMention("dev@pm.com") {
		t.Fatalf("HasPMMention check failed")
	}

	st := openTestStore(t)
	pb := playbook.Playbook{
		ID:            "chat_pb",
		Name:          "Chat PB",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles:         map[string]playbook.Role{"dev": {Label: "Dev", Profile: "mock"}},
		Stages:        []playbook.Stage{{ID: "s1", Kind: "sequential", Role: "dev", Prompt: "run"}},
	}
	engine := NewEngine(EngineOpts{
		Store:     st,
		Config:    &config.Config{DataDir: t.TempDir()},
		Playbooks: map[string]playbook.Playbook{"chat_pb": pb},
		Worker:    &scriptWorker{},
	})

	rm := &domain.Room{Title: "2-way Chat Room", PlaybookID: "chat_pb", Status: domain.RoomWaitingHITL}
	if err := st.CreateRoom(context.Background(), rm); err != nil {
		t.Fatal(err)
	}

	// 1. User posts constraint -> SharedContext created/updated, 0 DAG runs created
	snap1, reply1, err := engine.HandlePMChat(context.Background(), rm.ID, "@pm Require Postgres 16 strictly", "user_chat")
	if err != nil || snap1 == nil || reply1 == nil {
		t.Fatalf("HandlePMChat failed: snap=%v reply=%v err=%v", snap1, reply1, err)
	}
	if len(snap1.Data.NotesFromUsers) != 1 || !strings.Contains(snap1.RenderedMD, "Require Postgres 16 strictly") {
		t.Fatalf("expected user note synced into Shared Context, got %+v", snap1.Data)
	}

	// 2. User asks pure status question -> reply posted, NotesFromUsers unchanged, still 0 DAG runs
	snap2, reply2, err := engine.HandlePMChat(context.Background(), rm.ID, "@orchestrator progress?", "user_chat")
	if err != nil || reply2 == nil {
		t.Fatalf("HandlePMChat status failed: err=%v", err)
	}
	if snap2 != nil && len(snap2.Data.NotesFromUsers) != 1 {
		t.Fatalf("expected status question not to pollute NotesFromUsers, got %+v", snap2.Data.NotesFromUsers)
	}
	runs, _ := st.ListRuns(context.Background(), rm.ID)
	if len(runs) != 0 {
		t.Fatalf("expected 0 DAG runs triggered by @pm chat, got %d", len(runs))
	}
}

func TestBatchSharedContextInheritanceAndRollup(t *testing.T) {
	st := openTestStore(t)
	cfg := &config.Config{
		DataDir: t.TempDir(),
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{"mock": {Executor: "mock"}},
		},
	}
	pb := playbook.Playbook{
		ID:            "batch_pm",
		Name:          "Batch PM",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles:         map[string]playbook.Role{"dev": {Label: "Dev", Profile: "mock"}},
		Stages:        []playbook.Stage{{ID: "s1", Kind: "sequential", Role: "dev", Prompt: "build item"}},
	}

	engine := NewEngine(EngineOpts{
		Store:     st,
		Config:    cfg,
		Playbooks: map[string]playbook.Playbook{"batch_pm": pb},
		Worker:    &scriptWorker{},
	})

	parent := &domain.Room{Title: "Parent Epic", PlaybookID: "batch_pm", WorkspaceMode: domain.WorkspaceScratchRO}
	if err := st.CreateRoom(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.UpdateSharedContext(context.Background(), parent.ID, "user", "Epic goal", domain.SharedContextData{
		GoalConventions: "Deliver 2 microservices cleanly",
		AgreedDecisions: []string{"Parent Decision: Go 1.24+"},
	}); err != nil {
		t.Fatal(err)
	}

	child1 := &domain.Room{Title: "Auth Service", PlaybookID: "batch_pm", WorkspaceMode: domain.WorkspaceScratchRO, ParentRoomID: parent.ID, BatchOrder: 1}
	child2 := &domain.Room{Title: "Billing Service", PlaybookID: "batch_pm", WorkspaceMode: domain.WorkspaceScratchRO, ParentRoomID: parent.ID, BatchOrder: 2}
	_ = st.CreateRoom(context.Background(), child1)
	_ = st.CreateRoom(context.Background(), child2)

	br := NewBatchRunner(engine)
	if err := br.StartBatch(context.Background(), parent.ID); err != nil {
		t.Fatalf("StartBatch failed: %v", err)
	}

	// Verify children inherited parent decision
	sc1, _ := st.GetLatestSharedContext(context.Background(), child1.ID)
	if sc1 == nil || !strings.Contains(sc1.RenderedMD, "Parent Decision: Go 1.24+") {
		t.Fatalf("expected child1 to inherit parent Shared Context, got %+v", sc1)
	}

	// Verify parent rolled up both children
	parentAfter, _ := st.GetLatestSharedContext(context.Background(), parent.ID)
	if parentAfter == nil ||
		!strings.Contains(parentAfter.RenderedMD, "[child:Auth Service]") ||
		!strings.Contains(parentAfter.RenderedMD, "[child:Billing Service]") {
		t.Fatalf("expected parent Shared Context to include batch child rollups, got:\n%s", parentAfter.RenderedMD)
	}
}
