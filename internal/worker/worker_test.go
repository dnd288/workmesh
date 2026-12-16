package worker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/store"
)

type mockRoleExec struct {
	execType string
	calls    atomic.Int32
	fn       func(ctx context.Context, req executor.ExecutionRequest) (executor.ExecutionResult, error)
}

func (m *mockRoleExec) Type() string { return m.execType }
func (m *mockRoleExec) Execute(ctx context.Context, req executor.ExecutionRequest, onDelta func(string)) (executor.ExecutionResult, error) {
	m.calls.Add(1)
	if onDelta != nil {
		onDelta("delta ")
	}
	if m.fn != nil {
		return m.fn(ctx, req)
	}
	return executor.ExecutionResult{
		AttemptID:    req.AttemptID,
		ProfileID:    req.ProfileID,
		ExecutorType: m.execType,
		ModelName:    req.Profile.Model,
		ExitCode:     0,
		RawOutput:    "mock ok",
	}, nil
}

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestRemoteWorkerHubPollAndResultRoundTrip(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	cfg := &config.Config{
		DataDir:    t.TempDir(),
		HMACSecret: "test-worker-secret",
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{
				"claude_reviewer": {
					Executor: "claude",
					Model:    "sonnet",
				},
				"muse_coder": {
					Executor: "muse",
					Model:    "muse-v1",
				},
			},
		},
	}

	wsMgr := executor.NewWorkspaceManager(cfg.DataDir, "")
	localChain := executor.NewFallbackChain(cfg, st, wsMgr, nil)
	localExec := &mockRoleExec{execType: "muse"}
	localChain.RegisterExecutor(localExec)

	inProc := NewInProcessWorker(localChain, st, "muse", "local")
	workers := inProc.Health(ctx)
	var foundLocal bool
	for _, w := range workers {
		if w.ID == LocalInProcessWorkerID && w.Status == StatusOnline {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Fatalf("expected %s ONLINE in workers table, got %+v", LocalInProcessWorkerID, workers)
	}

	hub := NewRemoteWorkerHub(inProc, st, cfg)
	hub.SetRequireHMAC(true)

	mux := http.NewServeMux()
	hub.RegisterHTTPRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Seed room, evidence, artifact, stage execution so RemoteJob gets full payload
	room := domain.Room{
		ID:            "rm_remote_1",
		PlaybookID:    "project-deal-proposal",
		Title:         "Remote Test Room",
		Status:        domain.RoomRunning,
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, &room); err != nil {
		t.Fatalf("create room: %v", err)
	}
	if err := st.UpsertEvidence(ctx, &domain.EvidenceItem{
		RoomID:      room.ID,
		EvKey:       "ev:crm_deal",
		SourceKind:  "crm_deal",
		Title:       "CRM Deal",
		ContentText: "Budget: $50k",
	}); err != nil {
		t.Fatalf("upsert evidence: %v", err)
	}
	run := domain.Run{
		ID:          "run_remote_1",
		RoomID:      room.ID,
		TriggerKind: domain.TriggerInitialDAG,
		Status:      domain.RunRunning,
	}
	if err := st.CreateRun(ctx, &run); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := st.SaveArtifactNextVersion(ctx, &domain.Artifact{
		RoomID:          room.ID,
		RunID:           run.ID,
		ArtifactKey:     "proposal",
		Title:           "Proposal",
		ContentMD:       "# Proposal v1\nBudget [ev:crm_deal]",
		ProducedByActor: "act_sys_workmesh",
	}); err != nil {
		t.Fatalf("save artifact: %v", err)
	}
	se := domain.StageExecution{
		ID:        "stx_remote_1",
		RunID:     run.ID,
		RoomID:    room.ID,
		StageID:   "review_and_fix",
		StageKind: "review_loop",
		Status:    domain.StageRunning,
	}
	if err := st.CreateStageExecution(ctx, &se); err != nil {
		t.Fatalf("create stage execution: %v", err)
	}

	remoteClaude := &mockRoleExec{
		execType: "claude",
		fn: func(ctx context.Context, req executor.ExecutionRequest) (executor.ExecutionResult, error) {
			// Verify RemoteJob hydrated evidence & inputs inside local worker workspace
			evFile := filepath.Join(req.WorkDir, "evidence", "ev_crm_deal.md")
			if _, err := os.Stat(evFile); err != nil {
				t.Errorf("expected evidence file in remote workspace %s: %v", evFile, err)
			}
			artInput := filepath.Join(req.WorkDir, "inputs", "artifact_proposal.md")
			if _, err := os.Stat(artInput); err != nil {
				t.Errorf("expected artifact input in remote workspace %s: %v", artInput, err)
			}
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "claude",
				ModelName:    "claude-sonnet-4-5",
				ExitCode:     0,
				RawOutput:    "remote review complete [ev:crm_deal]",
				InputTokens:  120,
				OutputTokens: 35,
			}, nil
		},
	}

	agentDir := t.TempDir()
	agent := NewWorkerAgent(WorkerAgentConfig{
		ID:                "wkr_remote_claude",
		DisplayName:       "WSL Claude Worker",
		ServerURL:         srv.URL,
		Capabilities:      []string{"claude", "dotnet"},
		HMACSecret:        "test-worker-secret",
		DataDir:           agentDir,
		PollTimeout:       2 * time.Second,
		HeartbeatInterval: 200 * time.Millisecond,
		ChainFactory: func(c *config.Config, wm *executor.WorkspaceManager) *executor.FallbackChain {
			ch := executor.NewFallbackChain(c, nil, wm, nil)
			ch.RegisterExecutor(remoteClaude)
			return ch
		},
	})

	if err := agent.Register(ctx); err != nil {
		t.Fatalf("agent register: %v", err)
	}

	agentCtx, stopAgent := context.WithCancel(ctx)
	defer stopAgent()
	agentErrCh := make(chan error, 1)
	go func() {
		agentErrCh <- agent.Run(agentCtx)
	}()

	// Dispatch attempt requiring claude -> must route to remote agent over HTTP + HMAC
	res, err := hub.DispatchAttempt(ctx, executor.ChainRequest{
		Room:        room,
		RunID:       run.ID,
		StageExecID: se.ID,
		StageID:     se.StageID,
		RoleID:      "reviewer",
		ProfileID:   "claude_reviewer",
		Prompt:      "Audit proposal",
	})
	if err != nil {
		t.Fatalf("remote DispatchAttempt failed: %v", err)
	}
	if res.Result.RawOutput != "remote review complete [ev:crm_deal]" {
		t.Fatalf("unexpected remote output: %q", res.Result.RawOutput)
	}
	if res.Attempt.WorkerID != "wkr_remote_claude" {
		t.Fatalf("expected WorkerID wkr_remote_claude, got %q", res.Attempt.WorkerID)
	}
	if remoteClaude.calls.Load() != 1 {
		t.Fatalf("expected 1 remote execution, got %d", remoteClaude.calls.Load())
	}

	// Verify attempt was persisted in control-plane SQLite with remote worker ID
	atts, err := st.ListAttempts(ctx, room.ID)
	if err != nil {
		t.Fatalf("list attempts: %v", err)
	}
	if len(atts) != 1 || atts[0].WorkerID != "wkr_remote_claude" {
		t.Fatalf("expected persisted remote attempt, got %+v", atts)
	}

	// Unmatched capability (`muse`) must automatically fallback to InProcessWorker
	seLocal := domain.StageExecution{
		ID:        "stx_local_1",
		RunID:     run.ID,
		RoomID:    room.ID,
		StageID:   "implement_tdd",
		StageKind: "sequential",
		Status:    domain.StageRunning,
	}
	if err := st.CreateStageExecution(ctx, &seLocal); err != nil {
		t.Fatalf("create local stage execution: %v", err)
	}
	localRes, err := hub.DispatchAttempt(ctx, executor.ChainRequest{
		Room:        room,
		RunID:       run.ID,
		StageExecID: seLocal.ID,
		StageID:     "implement_tdd",
		RoleID:      "dotnet_dev",
		ProfileID:   "muse_coder",
		Prompt:      "Write domain logic",
	})
	if err != nil {
		t.Fatalf("local fallback DispatchAttempt failed: %v", err)
	}
	if localExec.calls.Load() != 1 {
		t.Fatalf("expected 1 in-process fallback call, got %d", localExec.calls.Load())
	}
	if localRes.Attempt.WorkerID != LocalInProcessWorkerID {
		t.Fatalf("expected local WorkerID %s, got %q", LocalInProcessWorkerID, localRes.Attempt.WorkerID)
	}

	// PreferLocal = true forces unlabeled jobs to InProcessWorker even when remote matches
	hub.SetPreferLocal(true)
	localClaude := &mockRoleExec{execType: "claude"}
	localChain.RegisterExecutor(localClaude)
	sePrefLocal := domain.StageExecution{
		ID:        "stx_local_2",
		RunID:     run.ID,
		RoomID:    room.ID,
		StageID:   "review_and_fix",
		StageKind: "review_loop",
		Status:    domain.StageRunning,
	}
	if err := st.CreateStageExecution(ctx, &sePrefLocal); err != nil {
		t.Fatalf("create prefer-local stage execution: %v", err)
	}
	_, err = hub.DispatchAttempt(ctx, executor.ChainRequest{
		Room:        room,
		RunID:       run.ID,
		StageExecID: sePrefLocal.ID,
		StageID:     sePrefLocal.StageID,
		RoleID:      "reviewer",
		ProfileID:   "claude_reviewer",
		Prompt:      "Local preferred",
	})
	if err != nil {
		t.Fatalf("preferLocal DispatchAttempt failed: %v", err)
	}
	if localClaude.calls.Load() != 1 || remoteClaude.calls.Load() != 1 {
		t.Fatalf("expected preferLocal to run locally (local=%d remote=%d)", localClaude.calls.Load(), remoteClaude.calls.Load())
	}

	stopAgent()
	<-agentErrCh
}

func TestWorkerHubHMACVerification(t *testing.T) {
	hub := NewRemoteWorkerHub(nil, nil, &config.Config{HMACSecret: "secret-123"})
	hub.SetRequireHMAC(true)

	mux := http.NewServeMux()
	hub.RegisterHTTPRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Unsigned request must be rejected with 401 when requireHMAC=true
	resp, err := http.Post(srv.URL+"/api/workers/register", "application/json", nil)
	if err != nil {
		t.Fatalf("post unsigned: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing HMAC, got %d", resp.StatusCode)
	}

	payload := []byte(`{"id":"wkr_x"}`)
	sig := SignHMAC("secret-123", payload)
	if !VerifyHMAC("secret-123", payload, sig) {
		t.Fatal("VerifyHMAC failed on valid signature")
	}
	if VerifyHMAC("wrong-secret", payload, sig) {
		t.Fatal("VerifyHMAC unexpectedly succeeded on wrong secret")
	}
}
