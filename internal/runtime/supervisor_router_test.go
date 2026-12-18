package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
)

type funcEvaluator struct {
	name string
	fn   func(ctx context.Context, req gate.EvalRequest) (gate.EvalResponse, error)
}

func (f *funcEvaluator) Name() string { return f.name }

func (f *funcEvaluator) Evaluate(ctx context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
	return f.fn(ctx, req)
}

func buildMockEvalResponse(providerName string, req gate.EvalRequest, answers map[string]gate.AnswerDetail) (gate.EvalResponse, error) {
	routeEnv, minConf := gate.BuildRouteEnv(req.Questions, answers)
	chosen, err := gate.EvaluateRoutes(req.Routes, routeEnv)
	if err != nil {
		return gate.EvalResponse{}, err
	}
	qBytes, _ := json.Marshal(req.Questions)
	aBytes, _ := json.Marshal(answers)
	return gate.EvalResponse{
		Provider:      providerName,
		Model:         providerName + "-test",
		StateTokensEst: 120,
		QuestionsJSON: string(qBytes),
		AnswersJSON:   string(aBytes),
		Answers:       answers,
		RouteEnv:      routeEnv,
		ChosenRoute:   chosen,
		MinConfidence: minConf,
		LatencyMs:     18,
	}, nil
}

func hasQuestionID(questions []playbook.DecisionQuestion, id string) bool {
	for _, q := range questions {
		if q.ID == id {
			return true
		}
	}
	return false
}

func boolPtr(v bool) *bool { return &v }

func newSupervisorRouterTestEngine(
	t *testing.T,
	eval gate.EvaluatorProvider,
	routerCfg *playbook.SupervisorDecisionRouterConfig,
	leadHarness string,
	extraProfiles map[string]config.ProfileConfig,
	httpClient *http.Client,
	onEvent func(domain.SSEEvent),
	handler func(ctx context.Context, req executor.ChainRequest, eng *Engine) (executor.ChainResult, error),
) (*Engine, *domain.Room, *scriptWorker) {
	t.Helper()
	st := openTestStore(t)
	profiles := map[string]config.ProfileConfig{
		"mock_lead":   {Executor: "mock", Model: "lead-model"},
		"mock_worker": {Executor: "mock", Model: "worker-model"},
	}
	for k, v := range extraProfiles {
		profiles[k] = v
	}
	cfg := &config.Config{
		DataDir: t.TempDir(),
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: profiles,
		},
	}

	pb := playbook.Playbook{
		ID:            "sup_router_test",
		Name:          "Supervisor Router Test",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles: map[string]playbook.Role{
			"lead":      {Label: "Tech Lead", Mention: "@lead", Profile: "mock_lead", CanWriteArtifacts: []string{"solution_report"}},
			"architect": {Label: "Architect", Mention: "@architect", Profile: "mock_worker"},
			"coder":     {Label: "Coder", Mention: "@coder", Profile: "mock_worker"},
			"reviewer":  {Label: "Reviewer", Mention: "@reviewer", Profile: "mock_worker"},
		},
		Stages: []playbook.Stage{
			{
				ID:                   "orch",
				Kind:                 "supervisor",
				LeadRole:             "lead",
				LeadHarness:          leadHarness,
				DecisionRouter:       routerCfg,
				AllowedWorkers:       []string{"architect", "coder", "reviewer"},
				MaxTurns:             5,
				MaxDelegations:       8,
				MaxParallelWorkers:   3,
				ProducesArtifact:     "solution_report",
				AutoHITLOnSynthesize: true,
				Prompt:               "Implement requested feature cleanly.",
			},
			{
				ID:        "hitl",
				Kind:      "hitl_gate",
				DependsOn: []string{"orch"},
			},
		},
	}

	var eng *Engine
	sw := &scriptWorker{
		handler: func(ctx context.Context, req executor.ChainRequest) (executor.ChainResult, error) {
			return handler(ctx, req, eng)
		},
	}
	eng = NewEngine(EngineOpts{
		Store:          st,
		Config:         cfg,
		Playbooks:      map[string]playbook.Playbook{"sup_router_test": pb},
		Worker:         sw,
		Evaluator:      eval,
		LeadHTTPClient: httpClient,
		OnEvent:        onEvent,
	})

	rm := &domain.Room{Title: "Router Test Room", PlaybookID: "sup_router_test", WorkspaceMode: domain.WorkspaceScratchRO}
	if err := st.CreateRoom(context.Background(), rm); err != nil {
		t.Fatal(err)
	}
	return eng, rm, sw
}

func TestSupervisorSystem1IntakeTriageFastCoderBypass(t *testing.T) {
	eval := &funcEvaluator{
		name: "gemini_decision",
		fn: func(_ context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
			switch {
			case hasQuestionID(req.Questions, "complexity"):
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"complexity": {Kind: "choice", Value: "simple_direct", Confidence: 0.95},
					"task_clear": {Kind: "noul", Value: 0.95, Confidence: 0.95},
				})
			case hasQuestionID(req.Questions, "next_action"):
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"goal_satisfied": {Kind: "noul", Value: 0.94, Confidence: 0.94},
					"next_action":    {Kind: "choice", Value: "ready_synthesize", Confidence: 0.94},
				})
			case hasQuestionID(req.Questions, "has_unverified_claim"):
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"has_unverified_claim": {Kind: "noul", Value: 0.05, Confidence: 0.95},
					"meets_requirements":   {Kind: "noul", Value: 0.95, Confidence: 0.95},
				})
			default:
				return gate.EvalResponse{}, fmt.Errorf("unexpected System 1 questions: %+v", req.Questions)
			}
		},
	}

	routerCfg := &playbook.SupervisorDecisionRouterConfig{
		Enabled:       boolPtr(true),
		MinConfidence: 0.85,
		IntakeTriage:  boolPtr(true),
		PostStepRoute: boolPtr(true),
		PreHITLAudit:  boolPtr(true),
	}

	eng, rm, sw := newSupervisorRouterTestEngine(t, eval, routerCfg, "cli", nil, nil, nil,
		func(_ context.Context, req executor.ChainRequest, _ *Engine) (executor.ChainResult, error) {
			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Result: executor.ExecutionResult{
					ExecutorType: "mock", ModelName: "worker-model",
					RawOutput: "Implemented helper function directly and all unit tests pass.",
				},
			}, nil
		},
	)

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", run.Status)
	}
	if got := sw.CallCountForRole("lead"); got != 0 {
		t.Fatalf("expected 0 lead LLM calls on System 1 fast_coder bypass, got %d", got)
	}
	if got := sw.CallCountForRole("coder"); got != 1 {
		t.Fatalf("expected 1 coder call, got %d", got)
	}

	detail, err := eng.store.GetRoomDetail(context.Background(), rm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.DecisionGateLogs) != 3 {
		t.Fatalf("expected 3 decision gate logs (intake_triage, post_step_route, pre_hitl_audit), got %d", len(detail.DecisionGateLogs))
	}
	art, err := eng.store.GetLatestArtifact(context.Background(), rm.ID, "solution_report")
	if err != nil || !strings.Contains(art.ContentMD, "unit tests pass") {
		t.Fatalf("expected solution_report artifact saved via fast-path, got %+v err=%v", art, err)
	}
}

func TestSupervisorSystem1PostStepRetryCoderWithoutWakingLead(t *testing.T) {
	var postStepCount atomic.Int32
	var coderCount atomic.Int32

	eval := &funcEvaluator{
		name: "gemini_decision",
		fn: func(_ context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
			if hasQuestionID(req.Questions, "next_action") {
				n := postStepCount.Add(1)
				if n == 1 {
					return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
						"goal_satisfied": {Kind: "noul", Value: 0.10, Confidence: 0.92},
						"next_action":    {Kind: "choice", Value: "retry_coder", Confidence: 0.92},
					})
				}
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"goal_satisfied": {Kind: "noul", Value: 0.95, Confidence: 0.95},
					"next_action":    {Kind: "choice", Value: "ready_synthesize", Confidence: 0.95},
				})
			}
			return gate.EvalResponse{}, fmt.Errorf("unexpected System 1 phase: %+v", req.Questions)
		},
	}

	routerCfg := &playbook.SupervisorDecisionRouterConfig{
		Enabled:       boolPtr(true),
		MinConfidence: 0.85,
		IntakeTriage:  boolPtr(false),
		PostStepRoute: boolPtr(true),
		PreHITLAudit:  boolPtr(false),
	}

	eng, rm, sw := newSupervisorRouterTestEngine(t, eval, routerCfg, "cli", nil, nil, nil,
		func(_ context.Context, req executor.ChainRequest, _ *Engine) (executor.ChainResult, error) {
			if req.RoleID == "lead" {
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "lead-model",
						RawOutput: `{"action":"delegate","thought":"Have coder implement parser.","tasks":[{"role":"coder","task":"Implement parser","producesArtifact":"solution_report"}]}`,
					},
				}, nil
			}
			if req.RoleID == "coder" {
				c := coderCount.Add(1)
				if c == 1 {
					return executor.ChainResult{ProfileID: req.ProfileID}, fmt.Errorf("compile error: undefined symbol foo")
				}
				if !strings.Contains(req.Prompt, "undefined symbol foo") {
					t.Errorf("expected System 1 retry prompt to include previous failure, got:\n%s", req.Prompt)
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "worker-model",
						RawOutput: "Fixed undefined symbol foo and tests pass.",
					},
				}, nil
			}
			return executor.ChainResult{}, fmt.Errorf("unexpected role %s", req.RoleID)
		},
	)

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", run.Status)
	}
	if got := sw.CallCountForRole("coder"); got != 2 {
		t.Fatalf("expected 2 coder executions (initial fail + System 1 retry), got %d", got)
	}
	if got := sw.CallCountForRole("lead"); got != 1 {
		t.Fatalf("expected @lead invoked only once (never woken for retry), got %d", got)
	}
	if postStepCount.Load() != 2 {
		t.Fatalf("expected 2 post_step_route evaluations, got %d", postStepCount.Load())
	}
}

func TestSupervisorSystem1LiveSteerAlwaysWakesLead(t *testing.T) {
	var postStepCalls atomic.Int32
	var leadSawSteer atomic.Bool

	eval := &funcEvaluator{
		name: "gemini_decision",
		fn: func(_ context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
			if hasQuestionID(req.Questions, "complexity") {
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"complexity": {Kind: "choice", Value: "simple_direct", Confidence: 0.95},
					"task_clear": {Kind: "noul", Value: 0.95, Confidence: 0.95},
				})
			}
			if hasQuestionID(req.Questions, "next_action") {
				postStepCalls.Add(1)
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"goal_satisfied": {Kind: "noul", Value: 0.95, Confidence: 0.95},
					"next_action":    {Kind: "choice", Value: "ready_synthesize", Confidence: 0.95},
				})
			}
			return gate.EvalResponse{}, fmt.Errorf("unexpected phase")
		},
	}

	routerCfg := &playbook.SupervisorDecisionRouterConfig{
		Enabled:       boolPtr(true),
		MinConfidence: 0.85,
		IntakeTriage:  boolPtr(true),
		PostStepRoute: boolPtr(true),
		PreHITLAudit:  boolPtr(false),
	}

	eng, rm, sw := newSupervisorRouterTestEngine(t, eval, routerCfg, "cli", nil, nil, nil,
		func(_ context.Context, req executor.ChainRequest, e *Engine) (executor.ChainResult, error) {
			if req.RoleID == "coder" {
				if !e.EnqueueSupervisorSteer(req.Room.ID, "Use gRPC instead of REST") {
					t.Errorf("expected EnqueueSupervisorSteer true while fast_coder active")
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "worker-model",
						RawOutput: "Built initial REST handler.",
					},
				}, nil
			}
			if req.RoleID == "lead" {
				if strings.Contains(req.Prompt, "Use gRPC instead of REST") {
					leadSawSteer.Store(true)
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "lead-model",
						RawOutput: `{"action":"synthesize","summary":"Applied steer: switched to gRPC.","contentMd":"# gRPC Solution","hitl":true}`,
					},
				}, nil
			}
			return executor.ChainResult{}, fmt.Errorf("unexpected role %s", req.RoleID)
		},
	)

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", run.Status)
	}
	if postStepCalls.Load() != 0 {
		t.Fatalf("expected 0 post_step_route evaluations when Live Steer pending, got %d", postStepCalls.Load())
	}
	if got := sw.CallCountForRole("lead"); got != 1 {
		t.Fatalf("expected @lead woken once to handle Live Steer, got %d", got)
	}
	if !leadSawSteer.Load() {
		t.Fatalf("expected @lead prompt to include mid-worker Live Steer text")
	}
}

func TestSupervisorSystem1PreHITLAuditFlagsAndAllowsRetry(t *testing.T) {
	var auditCalls atomic.Int32
	var leadTurn atomic.Int32
	var turn2SawFeedback atomic.Bool

	eval := &funcEvaluator{
		name: "gemini_decision",
		fn: func(_ context.Context, req gate.EvalRequest) (gate.EvalResponse, error) {
			if hasQuestionID(req.Questions, "has_unverified_claim") {
				auditCalls.Add(1)
				return buildMockEvalResponse("gemini_decision", req, map[string]gate.AnswerDetail{
					"has_unverified_claim": {Kind: "noul", Value: 0.93, Confidence: 0.93},
					"meets_requirements":   {Kind: "noul", Value: 0.40, Confidence: 0.93},
				})
			}
			return gate.EvalResponse{}, fmt.Errorf("unexpected phase")
		},
	}

	routerCfg := &playbook.SupervisorDecisionRouterConfig{
		Enabled:       boolPtr(true),
		MinConfidence: 0.85,
		IntakeTriage:  boolPtr(false),
		PostStepRoute: boolPtr(false),
		PreHITLAudit:  boolPtr(true),
	}

	eng, rm, _ := newSupervisorRouterTestEngine(t, eval, routerCfg, "cli", nil, nil, nil,
		func(_ context.Context, req executor.ChainRequest, _ *Engine) (executor.ChainResult, error) {
			if req.RoleID != "lead" {
				return executor.ChainResult{}, fmt.Errorf("unexpected worker role %s", req.RoleID)
			}
			tNum := leadTurn.Add(1)
			if tNum == 1 {
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "lead-model",
						RawOutput: `{"action":"synthesize","summary":"Done (no tests cited)","contentMd":"# Draft","hitl":true}`,
					},
				}, nil
			}
			if strings.Contains(req.Prompt, "pre_hitl_audit FLAGGED") {
				turn2SawFeedback.Store(true)
			}
			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Result: executor.ExecutionResult{
					ExecutorType: "mock", ModelName: "lead-model",
					RawOutput: `{"action":"synthesize","summary":"Verified with tests","contentMd":"# Final","hitl":true}`,
				},
			}, nil
		},
	)

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL on 2nd synthesize retry, got %s", run.Status)
	}
	if auditCalls.Load() != 1 {
		t.Fatalf("expected one-shot pre_hitl_audit (1 call), got %d", auditCalls.Load())
	}
	if leadTurn.Load() != 2 || !turn2SawFeedback.Load() {
		t.Fatalf("expected leadTurn=2 seeing audit feedback, got turns=%d sawFeedback=%v", leadTurn.Load(), turn2SawFeedback.Load())
	}

	detail, err := eng.store.GetRoomDetail(context.Background(), rm.ID)
	if err != nil {
		t.Fatal(err)
	}
	var riskFindings int
	for _, f := range detail.DebateFindings {
		if f.Severity == domain.SeverityRisk && strings.Contains(f.Title, "Pre-HITL Audit") {
			riskFindings++
		}
	}
	if riskFindings != 1 {
		t.Fatalf("expected 1 System 1 Pre-HITL Audit Risk finding created, got %d (%+v)", riskFindings, detail.DebateFindings)
	}
	art, err := eng.store.GetLatestArtifact(context.Background(), rm.ID, "solution_report")
	if err != nil || !strings.Contains(art.ContentMD, "# Final") {
		t.Fatalf("expected final solution_report artifact after audit retry, got %+v err=%v", art, err)
	}
}

func TestSupervisorNativeGoLeadHarnessEndToEndWithMockAPI(t *testing.T) {
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("line1\nline2\nline3\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var round atomic.Int32
	var round2Verified atomic.Bool
	var round3Verified atomic.Bool
	var round4Verified atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode openai payload: %v", err)
		}

		cur := round.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		emitChunks := func(lines []string) {
			for _, ln := range lines {
				_, _ = fmt.Fprintln(w, ln)
				_, _ = fmt.Fprintln(w)
				if flusher != nil {
					flusher.Flush()
				}
			}
		}

		switch cur {
		case 1:
			emitChunks([]string{
				`data: {"model":"mock-lead-v1","choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"read_file","arguments":"{\"path\":\"hello.txt\",\"start_line\":1,\"end_line\":2}"}}]}}]}`,
				`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c2","function":{"name":"read_file","arguments":"{\"path\":\"../etc/passwd\"}"}}]}}]}`,
				`data: {"choices":[{"delta":{"tool_calls":[{"index":2,"id":"c3","function":{"name":"read_evidence","arguments":"{\"ev_key\":\"ev:spec_brief\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":100,"completion_tokens":30}}`,
				`data: [DONE]`,
			})
		case 2:
			allMsgs := string(body)
			if strings.Contains(allMsgs, "line1") && strings.Contains(allMsgs, "line2") && !strings.Contains(allMsgs, "line3") &&
				strings.Contains(allMsgs, "escapes workspace root") &&
				strings.Contains(allMsgs, "Use PostgreSQL + Redis") {
				round2Verified.Store(true)
			}
			argsJSON, _ := json.Marshal(map[string]any{
				"tasks": []map[string]any{
					{"role": "architect", "task": "Draft architecture"},
					{"role": "coder", "task": "Code implementation"},
				},
			})
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{
					"delta": map[string]any{
						"tool_calls": []map[string]any{{
							"index": 0, "id": "c4",
							"function": map[string]any{"name": "delegate", "arguments": string(argsJSON)},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			})
			emitChunks([]string{"data: " + string(chunk), `data: [DONE]`})
		case 3:
			allMsgs := string(body)
			if strings.Contains(allMsgs, "Architect finished design") &&
				strings.Contains(allMsgs, "Coder finished build") &&
				strings.Contains(allMsgs, "Include rollback notes") {
				round3Verified.Store(true)
			}
			emitChunks([]string{
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c5","function":{"name":"run_gate","arguments":"{\"cmd\":\"echo NATIVE_GATE_OK\"}"}}]},"finish_reason":"tool_calls"}]}`,
				`data: [DONE]`,
			})
		default:
			allMsgs := string(body)
			if strings.Contains(allMsgs, "NATIVE_GATE_OK") {
				round4Verified.Store(true)
			}
			synArgs, _ := json.Marshal(map[string]any{
				"summary":      "Completed natively",
				"artifact_key": "solution_report",
				"content_md":   "# Native Report\n- Rollback notes included.",
				"hitl":         true,
			})
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{
					"delta": map[string]any{
						"tool_calls": []map[string]any{{
							"index": 0, "id": "c6",
							"function": map[string]any{"name": "synthesize", "arguments": string(synArgs)},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			})
			emitChunks([]string{"data: " + string(chunk), `data: [DONE]`})
		}
	}))
	defer srv.Close()

	routerCfg := &playbook.SupervisorDecisionRouterConfig{
		Enabled:       boolPtr(false),
	}
	extraProfiles := map[string]config.ProfileConfig{
		"deepseek_api": {
			Executor: "api",
			Provider: "openai_compatible",
			BaseURL:  srv.URL,
			Model:    "mock-lead-v1",
		},
	}

	var steerOnce sync.Once
	eng, rm, sw := newSupervisorRouterTestEngine(t, nil, routerCfg, "native_go", extraProfiles, srv.Client(), nil,
		func(_ context.Context, req executor.ChainRequest, e *Engine) (executor.ChainResult, error) {
			if req.RoleID == "architect" {
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "worker-model", RawOutput: "Architect finished design."},
				}, nil
			}
			if req.RoleID == "coder" {
				steerOnce.Do(func() {
					_ = e.EnqueueSupervisorSteer(req.Room.ID, "Include rollback notes")
				})
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "worker-model", RawOutput: "Coder finished build."},
				}, nil
			}
			return executor.ChainResult{}, fmt.Errorf("unexpected CLI call for %s", req.RoleID)
		},
	)

	rm = &domain.Room{
		Title:         "Native Lead Room",
		PlaybookID:    "sup_router_test",
		WorkspaceMode: domain.WorkspaceScratchRO,
		RepoPath:      wsDir,
	}
	if err := eng.store.CreateRoom(context.Background(), rm); err != nil {
		t.Fatal(err)
	}
	if err := eng.store.UpsertEvidence(context.Background(), &domain.EvidenceItem{
		RoomID:      rm.ID,
		EvKey:       "ev:spec_brief",
		SourceKind:  "manual",
		Title:       "Architecture Spec",
		ContentText: "Use PostgreSQL + Redis for queue durability.",
	}); err != nil {
		t.Fatal(err)
	}

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", run.Status)
	}
	if !round2Verified.Load() || !round3Verified.Load() || !round4Verified.Load() {
		t.Fatalf("round checks failed: r2=%v r3=%v r4=%v", round2Verified.Load(), round3Verified.Load(), round4Verified.Load())
	}
	if got := sw.CallCountForRole("architect"); got != 1 {
		t.Fatalf("expected 1 architect call, got %d", got)
	}
	if got := sw.CallCountForRole("coder"); got != 1 {
		t.Fatalf("expected 1 coder call, got %d", got)
	}

	detail, err := eng.store.GetRoomDetail(context.Background(), rm.ID)
	if err != nil {
		t.Fatal(err)
	}
	var nativeAttemptFound bool
	for _, a := range detail.Attempts {
		if a.ExecutorType == "native_lead" && a.Status == domain.AttemptSucceeded {
			nativeAttemptFound = true
			break
		}
	}
	if !nativeAttemptFound {
		t.Fatalf("expected succeeded execution_attempt with executor_type=native_lead, got %+v", detail.Attempts)
	}
	var gateFound bool
	for _, se := range detail.Executions {
		if se.StageKind == "supervisor_gate" && se.TaskSummary == "echo NATIVE_GATE_OK" && se.Status == domain.StageSucceeded {
			gateFound = true
		}
	}
	if !gateFound {
		t.Fatalf("expected succeeded System 0 supervisor_gate execution")
	}
	art, err := eng.store.GetLatestArtifact(context.Background(), rm.ID, "solution_report")
	if err != nil || !strings.Contains(art.ContentMD, "Rollback notes included.") {
		t.Fatalf("expected solution_report with rollback notes, got %+v err=%v", art, err)
	}
}

func TestSupervisorNativeGoLeadFallbackToCLIOnAPIFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"upstream outage"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()

	var eventsMu sync.Mutex
	var fallbackEvents []domain.SSEEvent

	routerCfg := &playbook.SupervisorDecisionRouterConfig{Enabled: boolPtr(false)}
	extraProfiles := map[string]config.ProfileConfig{
		"deepseek_api": {
			Executor: "api",
			Provider: "openai_compatible",
			BaseURL:  srv.URL,
			Model:    "ds-outage",
		},
	}

	eng, rm, sw := newSupervisorRouterTestEngine(
		t, nil, routerCfg, "native_go", extraProfiles, srv.Client(),
		func(ev domain.SSEEvent) {
			if ev.Type == "attempt.fallback" {
				eventsMu.Lock()
				fallbackEvents = append(fallbackEvents, ev)
				eventsMu.Unlock()
			}
		},
		func(_ context.Context, req executor.ChainRequest, _ *Engine) (executor.ChainResult, error) {
			if req.RoleID != "lead" {
				return executor.ChainResult{}, fmt.Errorf("unexpected worker call %s", req.RoleID)
			}
			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Result: executor.ExecutionResult{
					ExecutorType: "mock", ModelName: "lead-model",
					RawOutput: `{"action":"synthesize","summary":"CLI fallback succeeded","contentMd":"# Fallback Report","hitl":true}`,
				},
			}, nil
		},
	)

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL after CLI fallback, got %s", run.Status)
	}
	if got := sw.CallCountForRole("lead"); got != 1 {
		t.Fatalf("expected CLI fallback to invoke @lead once, got %d", got)
	}

	eventsMu.Lock()
	fbCount := len(fallbackEvents)
	var fromProf string
	if fbCount > 0 {
		if m, ok := fallbackEvents[0].Payload.(map[string]any); ok {
			fromProf, _ = m["fromProfile"].(string)
		}
	}
	eventsMu.Unlock()
	if fbCount != 1 || fromProf != "deepseek_api" {
		t.Fatalf("expected 1 attempt.fallback event from deepseek_api, got count=%d fromProfile=%q", fbCount, fromProf)
	}

	art, err := eng.store.GetLatestArtifact(context.Background(), rm.ID, "solution_report")
	if err != nil || !strings.Contains(art.ContentMD, "# Fallback Report") {
		t.Fatalf("expected fallback solution_report saved, got %+v err=%v", art, err)
	}
}
