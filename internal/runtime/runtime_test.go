package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/adapter"
	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
	"workmesh/internal/store"
	"workmesh/internal/worker"
)

func loadRealTestConfigAndPlaybooks(t *testing.T) (*config.Config, map[string]playbook.Playbook) {
	t.Helper()
	root := filepath.Clean(filepath.Join("..", ".."))
	profilesPath := filepath.Join(root, "configs", "runtime-profiles.yaml")
	skillsDir := filepath.Join(root, "skills")
	playbooksDir := filepath.Join(root, "playbooks")

	rp, err := config.LoadRuntimeProfiles(profilesPath, skillsDir)
	if err != nil {
		t.Fatalf("load runtime profiles: %v", err)
	}
	pbs, _, err := playbook.LoadDir(playbooksDir, rp)
	if err != nil {
		t.Fatalf("load playbooks: %v", err)
	}
	cfg := &config.Config{
		DataDir:         t.TempDir(),
		ProfilesPath:    profilesPath,
		PlaybooksDir:    playbooksDir,
		SkillsDir:       skillsDir,
		RuntimeProfiles: rp,
	}
	return cfg, pbs
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite memory: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type scriptWorker struct {
	mu      sync.Mutex
	calls   []executor.ChainRequest
	handler func(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error)
}

func (w *scriptWorker) DispatchAttempt(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
	w.mu.Lock()
	w.calls = append(w.calls, req)
	w.mu.Unlock()
	if req.OnDelta != nil {
		req.OnDelta("chunk ")
	}
	if w.handler != nil {
		return w.handler(ctx, req)
	}
	return executor.ChainResult{
		ProfileID: req.ProfileID,
		Result: executor.ExecutionResult{
			ProfileID:    req.ProfileID,
			ExecutorType: "mock",
			ModelName:    "mock-model",
			ExitCode:     0,
			RawOutput:    "ok",
		},
	}, nil
}

func (w *scriptWorker) Health(_ context.Context) []domain.Worker {
	return []domain.Worker{{ID: "mock", Status: "ONLINE"}}
}

func (w *scriptWorker) CallCountForRole(roleID string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	cnt := 0
	for _, c := range w.calls {
		if c.RoleID == roleID {
			cnt++
		}
	}
	return cnt
}

func (w *scriptWorker) CallsForStage(stageID string) []executor.ChainRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []executor.ChainRequest
	for _, c := range w.calls {
		if c.StageID == stageID {
			out = append(out, c)
		}
	}
	return out
}

type mockEvaluator struct {
	mu    sync.Mutex
	calls []gate.EvalRequest
	fn    func(ctx context.Context, req gate.EvalRequest) (gate.EvalResponse, error)
}

func (m *mockEvaluator) Name() string { return "jev" }
func (m *mockEvaluator) Evaluate(ctx context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
	m.mu.Lock()
	m.calls = append(m.calls, req)
	m.mu.Unlock()
	return m.fn(ctx, req)
}

func TestTemplateRenderingAndConditionEnv(t *testing.T) {
	room := domain.Room{
		ID:           "rm_1",
		PlaybookID:   "spec-driven-code-factory",
		Title:        "Frame 2",
		RepoPath:     "/repo",
		BranchName:   "feat/iss-2",
		WorktreePath: "/repo/.worktrees/iss-2",
		ContextMeta: map[string]any{
			"change_id": "iss-2",
			"item": map[string]any{
				"needs_research": true,
				"nested":         map[string]any{"tier": 3},
			},
		},
	}
	rendered := RenderTemplate(
		"WT={{room.worktree_path}} BR={{room.branch_name}} CH={{item.change_id}} T={{item.nested.tier}} O={{loop.outer}} I={{loop.inner}} FB={{loop.feedback}} ST={{stage.design_spec.output}} ART={{artifact.proposal}} MISS={{item.unknown_key}}",
		TemplateVars{
			Room:         room,
			LoopOuter:    1,
			LoopInner:    2,
			LoopFeedback: "fix math",
			StageOutputs: map[string]string{"design_spec": "spec ready"},
			Artifacts:    map[string]string{"proposal": "prop v1"},
		},
	)
	want := "WT=/repo/.worktrees/iss-2 BR=feat/iss-2 CH=iss-2 T=3 O=1 I=2 FB=fix math ST=spec ready ART=prop v1 MISS="
	if rendered != want {
		t.Fatalf("RenderTemplate mismatch\ngot:  %q\nwant: %q", rendered, want)
	}

	env := BuildConditionEnv(room, map[string]string{"research": "done"})
	ok, err := gate.EvaluateExpr("item.needs_research == true && item.change_id == 'iss-2' && room.branch_name == 'feat/iss-2'", env)
	if err != nil || !ok {
		t.Fatalf("expected true condition, got ok=%v err=%v", ok, err)
	}
	ok2, err := gate.EvaluateExpr("item.missing_flag == true", env)
	if err != nil || ok2 {
		t.Fatalf("expected false on missing flag, got ok=%v err=%v", ok2, err)
	}
}

func TestDagParallelAndReviewLoop(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	st := openTestStore(t)
	ctx := context.Background()

	room := domain.Room{
		ID:            "rm_deal_1",
		PlaybookID:    "project-deal-proposal",
		Title:         "Deal Proposal Test",
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, &room); err != nil {
		t.Fatalf("create room: %v", err)
	}
	for _, ev := range []domain.EvidenceItem{
		{RoomID: room.ID, EvKey: "ev:crm_deal", SourceKind: "crm_deal", Title: "Deal", ContentText: "Scope: Portal v2"},
		{RoomID: room.ID, EvKey: "ev:crm_quotes", SourceKind: "crm_quote", Title: "Quotes", ContentText: "Budget: $100k, 12 weeks"},
	} {
		if err := st.UpsertEvidence(ctx, &ev); err != nil {
			t.Fatalf("upsert evidence: %v", err)
		}
	}

	var reviewerCalls atomic.Int32
	var hitlCalled atomic.Bool
	var eventsMu sync.Mutex
	var events []string

	w := &scriptWorker{
		handler: func(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
			switch req.RoleID {
			case "ba":
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "api", ModelName: "deepseek-chat", RawOutput: "BA goals [ev:crm_deal]"},
				}, nil
			case "sa":
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "agy", ModelName: "gemini-pro-orchestrator-neon", RawOutput: "SA architecture [ev:crm_deal]"},
				}, nil
			case "presales":
				if req.StageID == "draft_proposal" {
					return executor.ChainResult{
						ProfileID: req.ProfileID,
						Result: executor.ExecutionResult{
							ExecutorType: "agy",
							ModelName:    "gemini-pro-orchestrator-neon",
							RawOutput:    "# Proposal v1\nBased on [ev:crm_deal] and fabricated [ev:fake_quote].",
						},
					}, nil
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "agy",
						ModelName:    "gemini-pro-orchestrator-neon",
						RawOutput:    "# Proposal v2\nFixed quote [ev:crm_quotes] and scope [ev:crm_deal].",
					},
				}, nil
			case "reviewer":
				if len(req.Evidence) < 2 {
					t.Errorf("reviewer expected raw evidence items, got %d", len(req.Evidence))
				}
				n := reviewerCalls.Add(1)
				if n == 1 {
					findingsPayload := map[string]any{
						"summary": "Found missing quote grounding [ev:crm_quotes]",
						"findings": []map[string]any{
							{
								"severity":      "MUST_FIX",
								"title":         "Quote reference missing",
								"critique_md":   "Proposal v1 fabricated [ev:fake_quote] instead of [ev:crm_quotes].",
								"evidence_keys": []string{"ev:crm_quotes"},
							},
						},
					}
					b, _ := json.Marshal(findingsPayload)
					return executor.ChainResult{
						ProfileID: req.ProfileID,
						Result: executor.ExecutionResult{
							ExecutorType:   "claude",
							ModelName:      "claude-sonnet-4-5",
							RawOutput:      "```json\n" + string(b) + "\n```",
							StructuredJSON: string(b),
						},
					}, nil
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "claude",
						ModelName:    "claude-sonnet-4-5",
						RawOutput:    "Verified v2 against [ev:crm_quotes] and [ev:crm_deal]. No blocking issues.",
					},
				}, nil
			}
			return executor.ChainResult{}, fmt.Errorf("unexpected role %q", req.RoleID)
		},
	}

	eval := &mockEvaluator{
		fn: func(ctx context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
			if !strings.Contains(req.State, "Proposal v1") || !strings.Contains(req.State, "Budget: $100k") {
				t.Errorf("expected proposal and evidence in decision_gate state, got:\n%s", req.State)
			}
			return gate.EvalResponse{
				Provider:      "jev",
				Model:         "jev-latest",
				StateHash:     "abc",
				ChosenRoute:   "review_and_fix",
				MinConfidence: 0.91,
				LatencyMs:     45,
			}, nil
		},
	}

	eng := NewEngine(EngineOpts{
		Store:     st,
		Config:    cfg,
		Playbooks: pbs,
		Worker:    w,
		Evaluator: eval,
		OnEvent: func(ev domain.SSEEvent) {
			eventsMu.Lock()
			events = append(events, ev.Type)
			eventsMu.Unlock()
		},
		OnWaitingHITL: func(_ context.Context, r domain.Room, _ string) {
			hitlCalled.Store(true)
		},
	})

	run, err := eng.StartRun(ctx, room.ID, RunOpts{})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL || !hitlCalled.Load() {
		t.Fatalf("expected WAITING_HITL + callback, got status=%s hitl=%v", run.Status, hitlCalled.Load())
	}

	detail, err := st.GetRoomDetail(ctx, room.ID)
	if err != nil {
		t.Fatalf("GetRoomDetail: %v", err)
	}

	// Verify artifacts v1 -> v2
	if len(detail.Artifacts) != 2 || detail.Artifacts[0].Version != 1 || detail.Artifacts[1].Version != 2 {
		t.Fatalf("expected proposal v1 -> v2, got %+v", detail.Artifacts)
	}

	// Verify finding resolved in v2 with models populated
	if len(detail.DebateFindings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(detail.DebateFindings))
	}
	f := detail.DebateFindings[0]
	if f.Status != domain.FindingFixed || f.ResolvedInVer == nil || *f.ResolvedInVer != 2 {
		t.Fatalf("expected FIXED in v2, got status=%s resolvedInVer=%v", f.Status, f.ResolvedInVer)
	}
	if f.RaisedByModel != "claude-sonnet-4-5" || f.TargetModel != "gemini-pro-orchestrator-neon" {
		t.Fatalf("expected models claude-sonnet-4-5 / gemini-pro-orchestrator-neon, got %q / %q", f.RaisedByModel, f.TargetModel)
	}

	// Verify citations checked on draft_proposal (valid ev:crm_deal + missing ev:fake_quote)
	var draftExec *domain.StageExecution
	for i := range detail.Executions {
		if detail.Executions[i].StageID == "draft_proposal" {
			draftExec = &detail.Executions[i]
			break
		}
	}
	if draftExec == nil {
		t.Fatal("missing draft_proposal execution")
	}
	if len(draftExec.Citations) != 1 || draftExec.Citations[0] != "ev:crm_deal" {
		t.Fatalf("expected valid citation [ev:crm_deal], got %v", draftExec.Citations)
	}
	if len(draftExec.MissingCites) != 1 || draftExec.MissingCites[0] != "ev:fake_quote" {
		t.Fatalf("expected missing citation [ev:fake_quote], got %v", draftExec.MissingCites)
	}
	if len(detail.DecisionGateLogs) != 1 || detail.DecisionGateLogs[0].ChosenRoute != "review_and_fix" {
		t.Fatalf("expected 1 decision gate log, got %+v", detail.DecisionGateLogs)
	}
}

func TestNestedLoopGroupInnerVsOuterRetry(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	// Clone spec-driven-code-factory with simple local echo command gates so tests run deterministically without dotnet/openspec.
	basePB := pbs["spec-driven-code-factory"]

	buildTestFactoryPlaybook := func(t *testing.T, flagFile string) playbook.Playbook {
		pb := basePB
		pb.ID = "test-nested-factory"
		pb.WorkspaceMode = domain.WorkspaceScratchRO
		// Replace commands with deterministic shell checks driven by flagFile
		var rewrite func([]playbook.Stage) []playbook.Stage
		rewrite = func(in []playbook.Stage) []playbook.Stage {
			out := make([]playbook.Stage, len(in))
			for i, s := range in {
				out[i] = s
				switch s.ID {
				case "gate_openspec":
					out[i].Cmd = "echo openspec ok"
				case "gate_dotnet_test":
					out[i].Cmd = fmt.Sprintf("test -f %q", flagFile)
				case "archive_and_merge":
					out[i].Cmd = "echo merged ok"
				}
				if len(s.Stages) > 0 {
					out[i].Stages = rewrite(s.Stages)
				}
			}
			return out
		}
		pb.Stages = rewrite(basePB.Stages)
		return pb
	}

	t.Run("code_bug retries inner loop only without re-running design_spec", func(t *testing.T) {
		st := openTestStore(t)
		ctx := context.Background()
		passFlag := filepath.Join(t.TempDir(), "tests_pass")
		pb := buildTestFactoryPlaybook(t, passFlag)

		room := domain.Room{
			ID:            "rm_inner_1",
			PlaybookID:    pb.ID,
			Title:         "Inner Retry Test",
			WorkspaceMode: domain.WorkspaceScratchRO,
			ContextMeta:   map[string]any{"change_id": "iss-2", "needs_research": false, "needs_heavy_data_extract": false, "needs_balance_sim": false},
		}
		if err := st.CreateRoom(ctx, &room); err != nil {
			t.Fatalf("create room: %v", err)
		}

		var implCalls atomic.Int32
		w := &scriptWorker{
			handler: func(_ context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
				if req.StageID == "implement_tdd" {
					if implCalls.Add(1) == 2 {
						// Second attempt fixes the code bug so gate_dotnet_test passes!
						_ = os.WriteFile(passFlag, []byte("ok"), 0o644)
					}
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "m", RawOutput: req.StageID + " ok"},
				}, nil
			},
		}

		eval := &mockEvaluator{
			fn: func(_ context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
				for _, q := range req.Questions {
					if q.ID == "root_cause" {
						ans := map[string]gate.AnswerDetail{
							"root_cause":      {Kind: "choice", Value: "code_bug", Confidence: 0.92},
							"safe_auto_retry": {Kind: "noul", Value: 0.90, Confidence: 0.90},
						}
						env, minConf := gate.BuildRouteEnv(req.Questions, ans)
						route, _ := gate.EvaluateRoutes(req.Routes, env)
						return gate.EvalResponse{Provider: "jev", ChosenRoute: route, MinConfidence: minConf, RouteEnv: env, Answers: ans}, nil
					}
				}
				return gate.EvalResponse{Provider: "jev", ChosenRoute: "archive_and_merge", MinConfidence: 0.95}, nil
			},
		}

		eng := NewEngine(EngineOpts{
			Store:     st,
			Config:    cfg,
			Playbooks: map[string]playbook.Playbook{pb.ID: pb},
			Worker:    w,
			Evaluator: eval,
		})
		run, err := eng.StartRun(ctx, room.ID, RunOpts{})
		if err != nil {
			t.Fatalf("StartRun failed: %v", err)
		}
		if run.Status != domain.RunCompleted {
			t.Fatalf("expected COMPLETED, got %s", run.Status)
		}
		if got := len(w.CallsForStage("design_spec")); got != 1 {
			t.Fatalf("expected design_spec to run ONCE on code_bug inner retry, got %d", got)
		}
		if got := len(w.CallsForStage("implement_tdd")); got != 2 {
			t.Fatalf("expected implement_tdd to run TWICE, got %d", got)
		}
	})

	t.Run("spec_flaw retries outer loop and re-runs design_spec", func(t *testing.T) {
		st := openTestStore(t)
		ctx := context.Background()
		passFlag := filepath.Join(t.TempDir(), "tests_pass_outer")
		pb := buildTestFactoryPlaybook(t, passFlag)

		room := domain.Room{
			ID:            "rm_outer_1",
			PlaybookID:    pb.ID,
			Title:         "Outer Retry Test",
			WorkspaceMode: domain.WorkspaceScratchRO,
			ContextMeta:   map[string]any{"change_id": "iss-3", "needs_research": false, "needs_heavy_data_extract": false, "needs_balance_sim": false},
		}
		if err := st.CreateRoom(ctx, &room); err != nil {
			t.Fatalf("create room: %v", err)
		}

		var designCalls atomic.Int32
		w := &scriptWorker{
			handler: func(_ context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
				if req.StageID == "design_spec" {
					n := designCalls.Add(1)
					if n == 2 && !strings.Contains(req.Prompt, "root_cause: spec_flaw") {
						t.Errorf("expected outer loop feedback in design_spec prompt, got %q", req.Prompt)
					}
				}
				if req.StageID == "implement_tdd" && designCalls.Load() >= 2 {
					_ = os.WriteFile(passFlag, []byte("ok"), 0o644)
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "m", RawOutput: req.StageID + " ok"},
				}, nil
			},
		}

		eval := &mockEvaluator{
			fn: func(_ context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
				for _, q := range req.Questions {
					if q.ID == "root_cause" {
						ans := map[string]gate.AnswerDetail{
							"root_cause":      {Kind: "choice", Value: "spec_flaw", Confidence: 0.88},
							"safe_auto_retry": {Kind: "noul", Value: 0.85, Confidence: 0.88},
						}
						env, minConf := gate.BuildRouteEnv(req.Questions, ans)
						route, _ := gate.EvaluateRoutes(req.Routes, env)
						return gate.EvalResponse{Provider: "jev", ChosenRoute: route, MinConfidence: minConf, RouteEnv: env, Answers: ans}, nil
					}
				}
				return gate.EvalResponse{Provider: "jev", ChosenRoute: "archive_and_merge", MinConfidence: 0.95}, nil
			},
		}

		eng := NewEngine(EngineOpts{
			Store:     st,
			Config:    cfg,
			Playbooks: map[string]playbook.Playbook{pb.ID: pb},
			Worker:    w,
			Evaluator: eval,
		})
		run, err := eng.StartRun(ctx, room.ID, RunOpts{})
		if err != nil {
			t.Fatalf("StartRun failed: %v", err)
		}
		if run.Status != domain.RunCompleted {
			t.Fatalf("expected COMPLETED, got %s", run.Status)
		}
		if got := len(w.CallsForStage("design_spec")); got != 2 {
			t.Fatalf("expected design_spec to re-run TWICE on spec_flaw outer retry, got %d", got)
		}
		if got := len(w.CallsForStage("implement_tdd")); got != 2 {
			t.Fatalf("expected implement_tdd to run TWICE, got %d", got)
		}
	})
}

func TestDecisionGateExclusiveBranchSkip(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	basePB := pbs["spec-driven-code-factory"]

	// Trim down to pre_merge_confidence -> archive_and_merge | hitl_approval while keeping real playbook route structure
	pb := playbook.Playbook{
		ID:            "exclusive-branch-pb",
		Name:          "Exclusive Branch Test",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles:         basePB.Roles,
		Stages: []playbook.Stage{
			basePB.Stages[3], // pre_merge_confidence
			{
				ID:        "archive_and_merge",
				Kind:      "command_gate",
				Title:     basePB.Stages[4].Title,
				DependsOn: basePB.Stages[4].DependsOn,
				Cmd:       "echo archive_merged",
			},
			basePB.Stages[5], // hitl_approval
		},
	}

	runCase := func(t *testing.T, chosenRoute string, wantRunStatus string, wantArchiveStatus string, wantHitlStatus string) {
		t.Helper()
		st := openTestStore(t)
		ctx := context.Background()
		room := domain.Room{
			ID:            "rm_branch_" + chosenRoute,
			PlaybookID:    pb.ID,
			Title:         "Branch " + chosenRoute,
			WorkspaceMode: domain.WorkspaceScratchRO,
		}
		if err := st.CreateRoom(ctx, &room); err != nil {
			t.Fatalf("create room: %v", err)
		}

		eval := &mockEvaluator{
			fn: func(_ context.Context, _ gate.EvalRequest) (gate.EvalResponse, error) {
				return gate.EvalResponse{Provider: "jev", ChosenRoute: chosenRoute, MinConfidence: 0.94}, nil
			},
		}
		eng := NewEngine(EngineOpts{
			Store:     st,
			Config:    cfg,
			Playbooks: map[string]playbook.Playbook{pb.ID: pb},
			Worker:    &scriptWorker{},
			Evaluator: eval,
		})
		run, err := eng.StartRun(ctx, room.ID, RunOpts{})
		if err != nil {
			t.Fatalf("StartRun(%s): %v", chosenRoute, err)
		}
		if run.Status != wantRunStatus {
			t.Fatalf("route %s: expected run status %s, got %s", chosenRoute, wantRunStatus, run.Status)
		}
		execs, _ := st.ListStageExecutions(ctx, room.ID)
		statusByStage := map[string]string{}
		for _, se := range execs {
			statusByStage[se.StageID] = se.Status
		}
		if statusByStage["archive_and_merge"] != wantArchiveStatus {
			t.Fatalf("route %s: archive_and_merge status=%q want=%q", chosenRoute, statusByStage["archive_and_merge"], wantArchiveStatus)
		}
		if statusByStage["hitl_approval"] != wantHitlStatus {
			t.Fatalf("route %s: hitl_approval status=%q want=%q", chosenRoute, statusByStage["hitl_approval"], wantHitlStatus)
		}
	}

	t.Run("choose archive_and_merge skips hitl_approval", func(t *testing.T) {
		runCase(t, "archive_and_merge", domain.RunCompleted, domain.StageSucceeded, domain.StageSkipped)
	})
	t.Run("choose hitl_approval skips archive_and_merge", func(t *testing.T) {
		runCase(t, "hitl_approval", domain.RunWaitingHITL, domain.StageSkipped, domain.StageSucceeded)
	})
}

func TestMentionPlannerRunsOnlyTaggedRoles(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	st := openTestStore(t)
	ctx := context.Background()

	room := domain.Room{
		ID:            "rm_mention_1",
		PlaybookID:    "project-deal-proposal",
		Title:         "Mention Revision Room",
		Status:        domain.RoomWaitingHITL,
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, &room); err != nil {
		t.Fatalf("create room: %v", err)
	}
	_ = st.UpsertEvidence(ctx, &domain.EvidenceItem{
		RoomID:      room.ID,
		EvKey:       "ev:crm_deal",
		SourceKind:  "crm_deal",
		Title:       "Deal",
		ContentText: "8-week delivery",
	})
	if err := st.SaveArtifactNextVersion(ctx, &domain.Artifact{
		RoomID:          room.ID,
		RunID:           "run_init",
		ArtifactKey:     "proposal",
		Title:           "Proposal",
		ContentMD:       "Proposal v1 content",
		ProducedByActor: "act_sys_workmesh",
	}); err != nil {
		t.Fatalf("save v1: %v", err)
	}

	var order []string
	var mu sync.Mutex
	w := &scriptWorker{
		handler: func(_ context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
			mu.Lock()
			order = append(order, req.RoleID)
			mu.Unlock()
			if req.RoleID == "sa" {
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "agy", ModelName: "gemini-pro", RawOutput: "SA architecture revision [ev:crm_deal]"},
				}, nil
			}
			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Result:    executor.ExecutionResult{ExecutorType: "agy", ModelName: "gemini-pro", RawOutput: "Proposal v2 updated with SA architecture [ev:crm_deal]"},
			}, nil
		},
	}

	var hitlSummary string
	eng := NewEngine(EngineOpts{
		Store:     st,
		Config:    cfg,
		Playbooks: pbs,
		Worker:    w,
		OnWaitingHITL: func(_ context.Context, _ domain.Room, summary string) {
			hitlSummary = summary
		},
	})
	planner := NewMentionPlanner(eng)

	// Tag roles in reverse order (@presales @sa) to verify playbook order execution (sa -> presales)
	run, err := planner.RunMentionRevision(ctx, room.ID, "@presales @sa Please tighten timeline to 8 weeks")
	if err != nil {
		t.Fatalf("RunMentionRevision failed: %v", err)
	}
	if run.TriggerKind != domain.TriggerMentionRevision || run.Status != domain.RunWaitingHITL {
		t.Fatalf("unexpected mention run: %+v", run)
	}
	if len(order) != 2 || order[0] != "sa" || order[1] != "presales" {
		t.Fatalf("expected playbook role order [sa, presales], got %v", order)
	}
	if w.CallCountForRole("ba") != 0 || w.CallCountForRole("reviewer") != 0 {
		t.Fatalf("expected ba and reviewer to be skipped, got ba=%d reviewer=%d",
			w.CallCountForRole("ba"), w.CallCountForRole("reviewer"))
	}

	latest, err := st.GetLatestArtifact(ctx, room.ID, "proposal")
	if err != nil || latest.Version != 2 {
		t.Fatalf("expected proposal v2, got v%d (err=%v)", latest.Version, err)
	}
	if !strings.Contains(hitlSummary, "Verified diff") {
		t.Fatalf("expected AutoVerifyDiffOnMention diff summary in HITL summary, got %q", hitlSummary)
	}
	updatedRoom, _ := st.GetRoom(ctx, room.ID)
	if updatedRoom.Status != domain.RoomWaitingHITL {
		t.Fatalf("expected room returned to WAITING_HITL, got %s", updatedRoom.Status)
	}
}

func TestResumeCursorCrashRecovery(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	basePB := pbs["project-deal-proposal"]
	pb := playbook.Playbook{
		ID:            "resume-two-stage",
		Name:          "Resume Two Stage",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles:         basePB.Roles,
		Stages: []playbook.Stage{
			{
				ID:               "stage1",
				Kind:             "sequential",
				Role:             "ba",
				ProducesArtifact: "notes",
				Prompt:           "Stage 1",
			},
			{
				ID:        "stage2",
				Kind:      "sequential",
				DependsOn: []string{"stage1"},
				Role:      "presales",
				Prompt:    "Use stage1: {{stage.stage1.output}}",
			},
		},
	}

	st := openTestStore(t)
	ctx := context.Background()
	room := domain.Room{
		ID:            "rm_resume_1",
		PlaybookID:    pb.ID,
		Title:         "Crash Resume Test",
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, &room); err != nil {
		t.Fatalf("create room: %v", err)
	}

	var eng *Engine
	var runID string
	var stage1Calls, stage2Calls atomic.Int32
	stage2Started := make(chan struct{}, 1)

	w := &scriptWorker{
		handler: func(cctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
			if req.StageID == "stage1" {
				stage1Calls.Add(1)
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "api", RawOutput: "stage1 durable output"},
				}, nil
			}
			n := stage2Calls.Add(1)
			if n == 1 {
				select {
				case stage2Started <- struct{}{}:
				default:
				}
				<-cctx.Done()
				return executor.ChainResult{}, cctx.Err()
			}
			if !strings.Contains(req.Prompt, "stage1 durable output") {
				t.Errorf("expected stage1 output restored in stage2 prompt, got %q", req.Prompt)
			}
			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Result:    executor.ExecutionResult{ExecutorType: "agy", RawOutput: "stage2 resumed ok"},
			}, nil
		},
	}

	eng = NewEngine(EngineOpts{
		Store:     st,
		Config:    cfg,
		Playbooks: map[string]playbook.Playbook{pb.ID: pb},
		Worker:    w,
	})

	initialRun, err := eng.StartRun(ctx, room.ID, RunOpts{Async: true})
	if err != nil {
		t.Fatalf("StartRun async: %v", err)
	}
	runID = initialRun.ID

	select {
	case <-stage2Started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stage2 to start")
	}

	// Simulate crash/cancel mid-run during stage2
	if err := eng.CancelRun(ctx, runID); err != nil {
		t.Fatalf("CancelRun: %v", err)
	}

	interrupted, err := st.GetRun(ctx, runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if len(interrupted.ResumeCursor.CompletedNodes) != 1 || interrupted.ResumeCursor.CompletedNodes[0] != "stage1" {
		t.Fatalf("expected CompletedNodes=[stage1], got %+v", interrupted.ResumeCursor)
	}

	resumed, err := eng.ResumeRun(ctx, room.ID, runID)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if resumed.Status != domain.RunCompleted {
		t.Fatalf("expected COMPLETED after resume, got %s", resumed.Status)
	}
	if stage1Calls.Load() != 1 {
		t.Fatalf("expected stage1 skipped on resume (1 call total), got %d", stage1Calls.Load())
	}
	if stage2Calls.Load() != 2 {
		t.Fatalf("expected stage2 executed twice (1 crashed + 1 resumed), got %d", stage2Calls.Load())
	}
}

func TestGracefulFinishWritesFlagAndPersistsStep(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	basePB := pbs["project-deal-proposal"]
	pb := playbook.Playbook{
		ID:            "graceful-pb",
		Name:          "Graceful Finish Test",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles:         basePB.Roles,
		Stages: []playbook.Stage{
			{
				ID:     "long_stage",
				Kind:   "sequential",
				Role:   "presales",
				Prompt: "Write proposal",
			},
			{
				ID:        "second_stage",
				Kind:      "sequential",
				DependsOn: []string{"long_stage"},
				Role:      "ba",
				Prompt:    "Should not start after finish early",
			},
		},
	}

	st := openTestStore(t)
	ctx := context.Background()
	room := domain.Room{
		ID:            "rm_graceful_1",
		PlaybookID:    pb.ID,
		Title:         "Graceful Finish Room",
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, &room); err != nil {
		t.Fatalf("create room: %v", err)
	}
	_ = st.UpsertActor(ctx, domain.Actor{
		ID:          "act_role_presales",
		Kind:        domain.ActorAgent,
		Slug:        "presales",
		DisplayName: "Presales",
		CreatedAt:   domain.NowRFC3339(),
	})

	wsMgr := executor.NewWorkspaceManager(cfg.DataDir, cfg.SkillsDir)
	attemptDirReady := make(chan string, 1)

	w := &scriptWorker{
		handler: func(cctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
			attemptID := "att_graceful_1"
			ws, err := wsMgr.Prepare(cctx, executor.WorkspacePrepOpts{
				Room:        req.Room,
				RunID:       req.RunID,
				StageExecID: req.StageExecID,
				StageID:     req.StageID,
				RoleID:      req.RoleID,
				AttemptID:   attemptID,
			})
			if err != nil {
				return executor.ChainResult{}, err
			}
			if req.OnEvent != nil {
				req.OnEvent(domain.SSEEvent{
					Type:   "attempt.started",
					RoomID: req.Room.ID,
					Payload: map[string]any{
						"attemptId":   attemptID,
						"stageExecId": req.StageExecID,
						"runId":       req.RunID,
					},
				})
			}
			attemptDirReady <- ws.WorkDir

			flagPath := filepath.Join(ws.WorkDir, ".workmesh", "FINISH_REQUESTED")
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(flagPath); err == nil {
					// Simulate `workmesh step` persisting durable partial state before exit
					_ = st.AddMessage(context.Background(), &domain.RoomMessage{
						RoomID:      req.Room.ID,
						RunID:       req.RunID,
						StageExecID: req.StageExecID,
						ActorID:     "act_role_presales",
						SummaryMD:   "Flushed partial progress via workmesh step",
						CreatedVia:  "workmesh_step",
					})
					_ = st.SaveArtifactNextVersion(context.Background(), &domain.Artifact{
						RoomID:          req.Room.ID,
						RunID:           req.RunID,
						ArtifactKey:     "proposal",
						Title:           "Partial Proposal",
						ContentMD:       "# Partial Proposal Draft",
						ProducedByActor: "act_role_presales",
					})
					return executor.ChainResult{
						AttemptID: attemptID,
						ProfileID: req.ProfileID,
						Workspace: ws,
						Result:    executor.ExecutionResult{ExecutorType: "agy", ExitCode: 0, RawOutput: "gracefully flushed"},
					}, nil
				}
				select {
				case <-cctx.Done():
					return executor.ChainResult{AttemptID: attemptID, Workspace: ws}, cctx.Err()
				case <-time.After(15 * time.Millisecond):
				}
			}
			return executor.ChainResult{}, fmt.Errorf("FINISH_REQUESTED never written")
		},
	}

	eng := NewEngine(EngineOpts{
		Store:             st,
		Config:            cfg,
		Playbooks:         map[string]playbook.Playbook{pb.ID: pb},
		Worker:            w,
		WorkspaceMgr:      wsMgr,
		FinishGracePeriod: 2 * time.Second,
	})

	run, err := eng.StartRun(ctx, room.ID, RunOpts{Async: true})
	if err != nil {
		t.Fatalf("StartRun async: %v", err)
	}

	var workDir string
	select {
	case workDir = <-attemptDirReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attempt workspace")
	}

	if err := eng.RequestFinish(ctx, room.ID, run.ID); err != nil {
		t.Fatalf("RequestFinish: %v", err)
	}

	// Verify FINISH_REQUESTED marker was created
	if _, err := os.Stat(filepath.Join(workDir, ".workmesh", "FINISH_REQUESTED")); err != nil {
		t.Fatalf("expected FINISH_REQUESTED marker in %s: %v", workDir, err)
	}

	// Wait for run to finish gracefully
	deadline := time.Now().Add(3 * time.Second)
	var finalRun domain.Run
	for time.Now().Before(deadline) {
		finalRun, _ = st.GetRun(ctx, run.ID)
		if finalRun.Status == domain.RunInterrupted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if finalRun.Status != domain.RunInterrupted {
		t.Fatalf("expected INTERRUPTED after graceful finish-early, got %s", finalRun.Status)
	}

	detail, _ := st.GetRoomDetail(ctx, room.ID)
	if len(detail.Artifacts) != 1 || detail.Artifacts[0].ContentMD != "# Partial Proposal Draft" {
		t.Fatalf("expected persisted partial artifact, got %+v", detail.Artifacts)
	}
	if len(detail.Executions) != 1 || detail.Executions[0].Status != domain.StageEarlyFinished {
		t.Fatalf("expected 1 EARLY_FINISHED stage (second_stage never started), got %+v", detail.Executions)
	}
}

func TestBatchRunnerSequentialMergeInheritance(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	basePB := pbs["spec-driven-code-factory"]

	// Initialize a real temporary git repo with main branch
	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Tester")
	runGit("config", "user.email", "tester@local")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Base Repo\n"), 0o644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	runGit("add", "README.md")
	runGit("commit", "-m", "init main")

	pb := playbook.Playbook{
		ID:            "batch-worktree-pb",
		Name:          "Batch Worktree Inheritance",
		WorkspaceMode: domain.WorkspaceGitWorktree,
		Batch:         basePB.Batch,
		Roles:         basePB.Roles,
		Stages: []playbook.Stage{
			{
				ID:     "implement_child",
				Kind:   "sequential",
				Role:   "dotnet_dev",
				Prompt: "Implement {{item.change_id}} in {{room.worktree_path}}",
			},
			{
				ID:        "hitl_approval",
				Kind:      "hitl_gate",
				DependsOn: []string{"implement_child"},
			},
		},
	}

	st := openTestStore(t)
	ctx := context.Background()

	parent := domain.Room{
		ID:            "rm_batch_parent",
		PlaybookID:    pb.ID,
		Title:         "Batch Parent",
		WorkspaceMode: domain.WorkspaceGitWorktree,
		RepoPath:      repoDir,
		BaseBranch:    "main",
	}
	child1 := domain.Room{
		ID:            "rm_batch_child1",
		ParentRoomID:  parent.ID,
		BatchOrder:    1,
		PlaybookID:    pb.ID,
		Title:         "Child 1",
		WorkspaceMode: domain.WorkspaceGitWorktree,
		RepoPath:      repoDir,
		BaseBranch:    "main",
		BranchName:    "feat/child-1",
		ContextMeta:   map[string]any{"change_id": "child-1"},
	}
	child2 := domain.Room{
		ID:            "rm_batch_child2",
		ParentRoomID:  parent.ID,
		BatchOrder:    2,
		PlaybookID:    pb.ID,
		Title:         "Child 2",
		WorkspaceMode: domain.WorkspaceGitWorktree,
		RepoPath:      repoDir,
		BaseBranch:    "main",
		BranchName:    "feat/child-2",
		ContextMeta:   map[string]any{"change_id": "child-2"},
	}
	for _, r := range []*domain.Room{&parent, &child1, &child2} {
		if err := st.CreateRoom(ctx, r); err != nil {
			t.Fatalf("create room %s: %v", r.ID, err)
		}
	}

	wsMgr := executor.NewWorkspaceManager(cfg.DataDir, cfg.SkillsDir)
	localRepo := adapter.NewLocalRepoAdapter(nil)

	var child2SawChild1File atomic.Bool
	w := &scriptWorker{
		handler: func(cctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
			ws, err := wsMgr.Prepare(cctx, executor.WorkspacePrepOpts{
				Room:      req.Room,
				RunID:     req.RunID,
				StageID:   req.StageID,
				RoleID:    req.RoleID,
				AttemptID: domain.NewID("att"),
			})
			if err != nil {
				return executor.ChainResult{}, err
			}
			if err := st.UpdateRoomWorktree(cctx, req.Room.ID, ws.BranchName, ws.WorktreePath, ws.IsolatedGitMeta); err != nil {
				return executor.ChainResult{}, err
			}

			if req.Room.ID == child1.ID {
				if err := os.WriteFile(filepath.Join(ws.WorkDir, "child1_lore.txt"), []byte("from child 1\n"), 0o644); err != nil {
					return executor.ChainResult{}, err
				}
			} else if req.Room.ID == child2.ID {
				if raw, err := os.ReadFile(filepath.Join(ws.WorkDir, "child1_lore.txt")); err == nil && strings.Contains(string(raw), "from child 1") {
					child2SawChild1File.Store(true)
				}
				if err := os.WriteFile(filepath.Join(ws.WorkDir, "child2_feature.txt"), []byte("from child 2\n"), 0o644); err != nil {
					return executor.ChainResult{}, err
				}
			}

			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Workspace: ws,
				Result:    executor.ExecutionResult{ExecutorType: "muse", RawOutput: "committed in " + ws.WorkDir},
			}, nil
		},
	}

	eng := NewEngine(EngineOpts{
		Store:        st,
		Config:       cfg,
		Playbooks:    map[string]playbook.Playbook{pb.ID: pb},
		Worker:       w,
		WorkspaceMgr: wsMgr,
	})
	batch := NewBatchRunner(eng)
	batch.SetPollInterval(20 * time.Millisecond)
	batch.SetOnChildHITL(func(cctx context.Context, child domain.Room) error {
		// Approve & merge --no-ff into main before child i+1 starts!
		_ = st.AddHitlDecision(cctx, &domain.HitlDecision{
			RoomID:       child.ID,
			DecisionKind: "APPROVE_SYNC",
			Note:         "Batch auto-approve in test",
		})
		if _, err := localRepo.MergeApproved(cctx, st, child, true); err != nil {
			return err
		}
		return st.UpdateRoomStatus(cctx, child.ID, domain.RoomMerged)
	})

	if err := batch.StartBatch(ctx, parent.ID); err != nil {
		t.Fatalf("StartBatch failed: %v", err)
	}

	if !child2SawChild1File.Load() {
		t.Fatal("expected Child 2's worktree to inherit Child 1's merged file from main")
	}

	// Verify main branch in repoDir now contains BOTH child1_lore.txt and child2_feature.txt
	for _, fname := range []string{"child1_lore.txt", "child2_feature.txt"} {
		if _, err := os.Stat(filepath.Join(repoDir, fname)); err != nil {
			t.Fatalf("expected merged file %s on main in %s: %v", fname, repoDir, err)
		}
	}
	parentReloaded, _ := st.GetRoom(ctx, parent.ID)
	if parentReloaded.Status != domain.RoomMerged {
		t.Fatalf("expected parent batch room MERGED, got %s", parentReloaded.Status)
	}
}

type mockExecDriver struct {
	execType string
	fn       func(ctx context.Context, req executor.ExecutionRequest) (executor.ExecutionResult, error)
}

func (m *mockExecDriver) Type() string { return m.execType }
func (m *mockExecDriver) Execute(ctx context.Context, req executor.ExecutionRequest, onDelta func(string)) (executor.ExecutionResult, error) {
	if onDelta != nil {
		onDelta("stream ")
	}
	return m.fn(ctx, req)
}

func TestInProcessFallbackChainWithReviewLoopAndROI(t *testing.T) {
	cfg, pbs := loadRealTestConfigAndPlaybooks(t)
	st := openTestStore(t)
	ctx := context.Background()

	room := domain.Room{
		ID:            "rm_real_chain_1",
		PlaybookID:    "project-deal-proposal",
		Title:         "InProcess FallbackChain + ReviewLoop",
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, &room); err != nil {
		t.Fatalf("create room: %v", err)
	}
	_ = st.UpsertEvidence(ctx, &domain.EvidenceItem{
		RoomID:      room.ID,
		EvKey:       "ev:crm_deal",
		SourceKind:  "crm_deal",
		Title:       "Deal",
		ContentText: "Fixed price $40k",
	})

	wsMgr := executor.NewWorkspaceManager(cfg.DataDir, cfg.SkillsDir)
	chain := executor.NewFallbackChain(cfg, st, wsMgr, nil)

	var revCalls atomic.Int32
	chain.RegisterExecutor(&mockExecDriver{
		execType: "api",
		fn: func(_ context.Context, req executor.ExecutionRequest) (executor.ExecutionResult, error) {
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "api",
				ModelName:    "deepseek-chat",
				RawOutput:    "BA analysis [ev:crm_deal]",
			}, nil
		},
	})
	chain.RegisterExecutor(&mockExecDriver{
		execType: "agy",
		fn: func(_ context.Context, req executor.ExecutionRequest) (executor.ExecutionResult, error) {
			out := "Draft v1 [ev:crm_deal]"
			if req.StageID == "review_and_fix" {
				out = "Fixed Draft v2 [ev:crm_deal]"
			}
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "agy",
				ModelName:    "gemini-pro",
				RawOutput:    out,
			}, nil
		},
	})
	chain.RegisterExecutor(&mockExecDriver{
		execType: "claude",
		fn: func(_ context.Context, req executor.ExecutionRequest) (executor.ExecutionResult, error) {
			if revCalls.Add(1) == 1 {
				return executor.ExecutionResult{
					AttemptID:    req.AttemptID,
					ProfileID:    req.ProfileID,
					ExecutorType: "claude",
					ModelName:    "sonnet",
					CostUSD:      0.05,
					RawOutput:    `{"summary":"Found gap","findings":[{"severity":"MUST_FIX","title":"Fix price detail","critique_md":"Clarify [ev:crm_deal]"}]}`,
				}, nil
			}
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "claude",
				ModelName:    "sonnet",
				CostUSD:      0.02,
				RawOutput:    "All clear [ev:crm_deal]",
			}, nil
		},
	})

	inProc := worker.NewInProcessWorker(chain, st)
	eval := &mockEvaluator{
		fn: func(_ context.Context, _ gate.EvalRequest) (gate.EvalResponse, error) {
			return gate.EvalResponse{Provider: "jev", ChosenRoute: "review_and_fix", MinConfidence: 0.90}, nil
		},
	}

	eng := NewEngine(EngineOpts{
		Store:        st,
		Config:       cfg,
		Playbooks:    pbs,
		Worker:       inProc,
		WorkspaceMgr: wsMgr,
		Evaluator:    eval,
	})

	run, err := eng.StartRun(ctx, room.ID, RunOpts{})
	if err != nil {
		t.Fatalf("StartRun with InProcessWorker failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", run.Status)
	}

	roi, err := st.QueryModelROI(ctx, room.PlaybookID)
	if err != nil {
		t.Fatalf("QueryModelROI: %v", err)
	}
	if len(roi) == 0 || roi[0].ReviewerModel != "sonnet" || roi[0].AuthorModel != "gemini-pro" {
		t.Fatalf("unexpected ROI matrix rows: %+v", roi)
	}
}

func TestRolePersonaInjectionAndMemorySyncBack(t *testing.T) {
	cfg, _ := loadRealTestConfigAndPlaybooks(t)
	cfg.AgentsDir = filepath.Join(t.TempDir(), "agents")

	pb := playbook.Playbook{
		ID:            "persona-sync-pb",
		Name:          "Persona Sync Playbook",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles: map[string]playbook.Role{
			"scout": {
				Label:   "Architecture Scout",
				Mention: "@scout",
				Profile: "agy",
				Model:   "gemini-4-carbon-high",
				Skills:  []string{"citation-discipline"},
			},
		},
		Stages: []playbook.Stage{
			{
				ID:               "scout_stage",
				Kind:             "sequential",
				Role:             "scout",
				ProducesArtifact: "scout_note",
				Prompt:           "Inspect scope carefully.",
			},
		},
	}

	if err := playbook.SaveRolePersona(cfg.AgentsDir, pb.ID, "scout",
		"# Scout Soul\nVerify every dependency.",
		"## Initial Memory\nPrior constraint X.",
	); err != nil {
		t.Fatalf("SaveRolePersona: %v", err)
	}
	if err := playbook.SaveRoleLocalSkill(cfg.AgentsDir, pb.ID, "scout", "role-checklist",
		"---\nname: role-checklist\ndescription: Local scout rule\n---\nAlways check latency.",
	); err != nil {
		t.Fatalf("SaveRoleLocalSkill: %v", err)
	}

	st := openTestStore(t)
	ctx := context.Background()
	rm := &domain.Room{
		PlaybookID:    pb.ID,
		Title:         "Persona Room",
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, rm); err != nil {
		t.Fatal(err)
	}

	wsMgr := executor.NewWorkspaceManager(cfg.DataDir, cfg.SkillsDir)
	chain := executor.NewFallbackChain(cfg, st, wsMgr, nil)

	var seenPrompt string
	var seenModel string
	var hadSkillFile bool
	chain.RegisterExecutor(&mockExecDriver{
		execType: "agy",
		fn: func(_ context.Context, req executor.ExecutionRequest) (executor.ExecutionResult, error) {
			seenPrompt = req.Prompt
			seenModel = req.Profile.Model
			if _, err := os.Stat(filepath.Join(req.WorkDir, ".agents", "skills", "role-checklist", "SKILL.md")); err == nil {
				hadSkillFile = true
			}
			// Simulate agent updating .workmesh/MEMORY.md with a newly learned lesson
			_ = os.WriteFile(filepath.Join(req.WorkDir, ".workmesh", "MEMORY.md"),
				[]byte("## Initial Memory\nPrior constraint X.\n\n## New Lesson\nClient requires SSE streaming."), 0o644)
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "agy",
				ModelName:    req.Profile.Model,
				RawOutput:    "Scout summary ready.",
			}, nil
		},
	})

	eng := NewEngine(EngineOpts{
		Store:        st,
		Config:       cfg,
		Playbooks:    map[string]playbook.Playbook{pb.ID: pb},
		Worker:       worker.NewInProcessWorker(chain, st),
		WorkspaceMgr: wsMgr,
	})

	run, err := eng.StartRun(ctx, rm.ID, RunOpts{})
	if err != nil || run.Status != domain.RunCompleted {
		t.Fatalf("StartRun failed: status=%v err=%v", run.Status, err)
	}
	if seenModel != "gemini-4-carbon-high" {
		t.Fatalf("expected role model override gemini-4-carbon-high, got %q", seenModel)
	}
	attempts, err := st.ListAttempts(ctx, rm.ID)
	if err != nil || len(attempts) == 0 || attempts[0].ModelName != "gemini-4-carbon-high" {
		t.Fatalf("expected persisted attempt model gemini-4-carbon-high, err=%v attempts=%+v", err, attempts)
	}
	if !strings.Contains(seenPrompt, "Verify every dependency.") || !strings.Contains(seenPrompt, "Prior constraint X.") || !strings.Contains(seenPrompt, "role-checklist") {
		t.Fatalf("expected SOUL, MEMORY, and loaded skill injected into prompt, got:\n%s", seenPrompt)
	}
	if !hadSkillFile {
		t.Fatalf("expected role-local skill materialized into .agents/skills/role-checklist/SKILL.md")
	}

	persistedMem, err := os.ReadFile(filepath.Join(cfg.AgentsDir, pb.ID, "scout", "MEMORY.md"))
	if err != nil || !strings.Contains(string(persistedMem), "Client requires SSE streaming.") {
		t.Fatalf("expected MEMORY.md synced back to agents dir, err=%v got=%q", err, string(persistedMem))
	}
}
