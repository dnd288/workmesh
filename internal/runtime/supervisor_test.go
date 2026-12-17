package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/playbook"
)

func newSupervisorTestEngine(t *testing.T, handler func(ctx context.Context, req executor.ChainRequest, eng *Engine) (executor.ChainResult, error)) (*Engine, *domain.Room) {
	t.Helper()
	st := openTestStore(t)
	cfg := &config.Config{
		DataDir: t.TempDir(),
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{
				"mock_lead":   {Executor: "mock", Model: "lead-model"},
				"mock_worker": {Executor: "mock", Model: "worker-model"},
			},
		},
	}
	pb := playbook.Playbook{
		ID:            "sup_test",
		Name:          "Supervisor Test",
		WorkspaceMode: domain.WorkspaceScratchRO,
		Roles: map[string]playbook.Role{
			"lead":      {Label: "Tech Lead", Mention: "@lead", Profile: "mock_lead", CanWriteArtifacts: []string{"solution_report"}},
			"architect": {Label: "Architect", Mention: "@architect", Profile: "mock_worker"},
			"coder":     {Label: "Coder", Mention: "@coder", Profile: "mock_worker"},
		},
		Stages: []playbook.Stage{
			{
				ID:                   "orch",
				Kind:                 "supervisor",
				LeadRole:             "lead",
				AllowedWorkers:       []string{"architect", "coder"},
				MaxTurns:             5,
				MaxDelegations:       6,
				MaxParallelWorkers:   2,
				ProducesArtifact:     "solution_report",
				AutoHITLOnSynthesize: true,
				Prompt:               "Coordinate build & review.",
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
		Store:     st,
		Config:    cfg,
		Playbooks: map[string]playbook.Playbook{"sup_test": pb},
		Worker:    sw,
	})

	rm := &domain.Room{Title: "Supervisor Room", PlaybookID: "sup_test", WorkspaceMode: domain.WorkspaceScratchRO}
	if err := st.CreateRoom(context.Background(), rm); err != nil {
		t.Fatal(err)
	}
	return eng, rm
}

func TestSupervisorJSONTurnsParallelDelegateGateSynthesizeAndSteer(t *testing.T) {
	var leadTurn atomic.Int32
	var workerSawParallel atomic.Int32

	eng, rm := newSupervisorTestEngine(t, func(ctx context.Context, req executor.ChainRequest, e *Engine) (executor.ChainResult, error) {
		if req.RoleID == "lead" {
			turn := leadTurn.Add(1)
			switch turn {
			case 1:
				// Inject live human steer right before returning turn 1 delegation so turn 2 receives it!
				if !e.EnqueueSupervisorSteer(req.Room.ID, "Switch cache layer to Redis Cluster") {
					t.Errorf("expected EnqueueSupervisorSteer true while supervisor active")
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "lead-model",
						RawOutput: `{"action":"delegate","thought":"Fan out design + coding in parallel.","tasks":[{"role":"architect","task":"Design API"},{"role":"coder","task":"Implement service"}]}`,
					},
				}, nil
			case 2:
				if !strings.Contains(req.Prompt, "Switch cache layer to Redis Cluster") {
					t.Errorf("expected Turn 2 prompt to contain live human steer, got:\n%s", req.Prompt)
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "lead-model",
						RawOutput: `{"action":"run_gate","thought":"Verify with deterministic 0-token gate.","cmd":"echo GATE_OK"}`,
					},
				}, nil
			default:
				if !strings.Contains(req.Prompt, "GATE_OK") && !strings.Contains(req.Prompt, "exit=0") {
					t.Errorf("expected Turn 3 prompt to reflect prior System 0 gate outcome, got:\n%s", req.Prompt)
				}
				return executor.ChainResult{
					ProfileID: req.ProfileID,
					Result: executor.ExecutionResult{
						ExecutorType: "mock", ModelName: "lead-model",
						RawOutput: `{"action":"synthesize","summary":"All parallel workers + gate passed with Redis Cluster.","contentMd":"# Final Solution\n- Redis Cluster verified.","hitl":true}`,
					},
				}, nil
			}
		}

		workerSawParallel.Add(1)
		time.Sleep(40 * time.Millisecond)
		return executor.ChainResult{
			ProfileID: req.ProfileID,
			Result: executor.ExecutionResult{
				ExecutorType: "mock", ModelName: "worker-model",
				RawOutput: fmt.Sprintf("Worker %s finished task cleanly.", req.RoleID),
			},
		}, nil
	})

	run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
	if err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	if run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected WAITING_HITL after synthesize + hitl_gate, got %s", run.Status)
	}
	if workerSawParallel.Load() != 2 {
		t.Fatalf("expected 2 parallel workers run, got %d", workerSawParallel.Load())
	}

	detail, err := eng.store.GetRoomDetail(context.Background(), rm.ID)
	if err != nil {
		t.Fatal(err)
	}
	var leadExecs, childWorkers, childGates int
	for _, se := range detail.Executions {
		switch se.StageKind {
		case "supervisor":
			leadExecs++
		case "supervisor_delegate":
			childWorkers++
			if se.ParentStageExecID == "" || se.TaskSummary == "" {
				t.Fatalf("expected child worker to link parentStageExecId and taskSummary: %+v", se)
			}
		case "supervisor_gate":
			childGates++
			if se.ParentStageExecID == "" || se.TaskSummary != "echo GATE_OK" {
				t.Fatalf("unexpected supervisor_gate record: %+v", se)
			}
		}
	}
	if leadExecs != 3 || childWorkers != 2 || childGates != 1 {
		t.Fatalf("unexpected executions count lead=%d workers=%d gates=%d", leadExecs, childWorkers, childGates)
	}

	var leadMsgs, workerMsgs, gateMsgs int
	for _, m := range detail.Messages {
		switch m.MessageKind {
		case domain.MsgKindLead:
			leadMsgs++
		case domain.MsgKindWorkerReport:
			if m.ParentStageExecID == "" {
				t.Fatalf("expected worker_report message to carry parentStageExecId: %+v", m)
			}
			workerMsgs++
		case domain.MsgKindGateResult:
			if m.ParentStageExecID == "" {
				t.Fatalf("expected gate_result message to carry parentStageExecId: %+v", m)
			}
			gateMsgs++
		}
	}
	if leadMsgs < 3 || workerMsgs != 2 || gateMsgs != 1 {
		t.Fatalf("unexpected message kinds lead=%d worker=%d gate=%d", leadMsgs, workerMsgs, gateMsgs)
	}

	art, err := eng.store.GetLatestArtifact(context.Background(), rm.ID, "solution_report")
	if err != nil || !strings.Contains(art.ContentMD, "Redis Cluster verified") {
		t.Fatalf("expected synthesized solution_report artifact, got %+v err=%v", art, err)
	}
}

func TestSupervisorDirectRPCBoundsGuardrailsAndBudgetCap(t *testing.T) {
	eng, rm := newSupervisorTestEngine(t, func(ctx context.Context, req executor.ChainRequest, e *Engine) (executor.ChainResult, error) {
		if req.RoleID == "lead" {
			execs, _ := e.store.ListStageExecutions(ctx, req.Room.ID)
			var curSE domain.StageExecution
			for i := len(execs) - 1; i >= 0; i-- {
				if execs[i].StageKind == "supervisor" {
					curSE = execs[i]
					break
				}
			}

			// 1. Disallowed worker rejected
			if _, err := e.ExecuteSupervisorDelegate(ctx, curSE, SupervisorDelegateRequest{
				Tasks: []SupervisorDelegateTask{{Role: "lead", Task: "self delegate"}},
			}); err == nil {
				t.Errorf("expected error delegating to non-allowed role")
			}

			// 2. Destructive shell command blocked in run-gate
			if _, err := e.ExecuteSupervisorGate(ctx, curSE, SupervisorGateRequest{Cmd: "git push --force origin main"}); err == nil {
				t.Errorf("expected destructive command rejected")
			}

			// 3. Always try 3 delegations per turn -> maxDelegations=6 will block once exhausted
			delRes, derr := e.ExecuteSupervisorDelegate(ctx, curSE, SupervisorDelegateRequest{
				Tasks: []SupervisorDelegateTask{
					{Role: "architect", Task: "Task A"},
					{Role: "coder", Task: "Task B"},
					{Role: "architect", Task: "Task C"},
				},
			})
			if derr == nil && delRes.Results[0].Status != domain.StageSucceeded {
				t.Errorf("unexpected failed delegation: %+v", delRes)
			}
			return executor.ChainResult{
				ProfileID: req.ProfileID,
				Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "lead-model", RawOutput: "Looping lead"},
			}, nil
		}

		return executor.ChainResult{
			ProfileID: req.ProfileID,
			Result:    executor.ExecutionResult{ExecutorType: "mock", ModelName: "worker-model", RawOutput: "ok"},
		}, nil
	})

	// Force loop to exhaust maxTurns=5 via direct maxTurns cap test (no synthesize called; delegations exceed after turn 2)
	pb, _ := eng.GetPlaybook("sup_test")
	pb.Stages[0].MaxTurns = 3
	eng.UpdateRuntime(nil, map[string]playbook.Playbook{"sup_test": pb}, nil, nil)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		run, err := eng.StartRun(context.Background(), rm.ID, RunOpts{TriggerKind: domain.TriggerInitialDAG})
		if err != nil {
			t.Errorf("expected bounded termination without infinite loop, got err=%v", err)
		}
		if run.Status != domain.RunWaitingHITL && run.Status != domain.RunCompleted {
			t.Errorf("unexpected final run status: %s", run.Status)
		}
	}()
	wg.Wait()

	execs, _ := eng.store.ListStageExecutions(context.Background(), rm.ID)
	supCount := 0
	delCount := 0
	for _, se := range execs {
		if se.StageKind == "supervisor" {
			supCount++
		}
		if se.StageKind == "supervisor_delegate" {
			delCount++
		}
	}
	if supCount > 3 || delCount != 6 {
		t.Fatalf("expected supervisor <= 3 turns and exactly 6 capped delegations, got sup=%d del=%d", supCount, delCount)
	}
	var rawOut map[string]any
	_ = rawOut
	_ = json.Unmarshal([]byte("{}"), &rawOut)
}
