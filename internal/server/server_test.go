package server

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/adapter"
	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/export"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
	"workmesh/internal/runtime"
	"workmesh/internal/store"
	"workmesh/internal/worker"
)

type mockRoleExec struct {
	execType string
	calls    atomic.Int32
	fn       func(ctx context.Context, req executor.ExecutionRequest, onDelta func(string)) (executor.ExecutionResult, error)
}

func (m *mockRoleExec) Type() string { return m.execType }

func (m *mockRoleExec) Execute(ctx context.Context, req executor.ExecutionRequest, onDelta func(string)) (executor.ExecutionResult, error) {
	m.calls.Add(1)
	if m.fn != nil {
		return m.fn(ctx, req, onDelta)
	}
	if onDelta != nil {
		onDelta("mock delta")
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

type testEnv struct {
	srv      *Server
	httpSrv  *httptest.Server
	store    *store.Store
	cfg      *config.Config
	engine   *runtime.Engine
	hub      *SSEHub
	wHub     *worker.RemoteWorkerHub
	chain    *executor.FallbackChain
	pbMap    map[string]playbook.Playbook
}

func newTestEnv(t *testing.T, customExecs ...executor.RoleExecutor) *testEnv {
	t.Helper()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	dataDir := t.TempDir()
	cfg := &config.Config{
		Port:         3090,
		Bind:         "127.0.0.1",
		TailscaleIP:  "127.0.0.2",
		DataDir:      dataDir,
		HMACSecret:   "test-hmac-secret",
		MeworkSecret: "test-mework-secret",
		CRMMockMode:  true,
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Evaluators: map[string]config.EvaluatorConfig{
				"jev": {
					Model:           "jev-latest",
					FallbackProfile: "deepseek_api",
				},
			},
			PermissionPresets: map[string]config.PermissionPreset{
				"read_only_scratch": {Read: "auto", WriteWorktree: "deny", ExternalWrite: "deny", Destructive: "deny"},
				"worktree_coder":    {Read: "auto", WriteWorktree: "auto", ExternalWrite: "confirm", Destructive: "deny"},
			},
			Profiles: map[string]config.ProfileConfig{
				"deepseek_api": {Executor: "api", Model: "deepseek-chat", Permissions: "read_only_scratch", TimeoutSec: 60},
				"agy":          {Executor: "agy", Model: "gemini-pro", Permissions: "worktree_coder", TimeoutSec: 60},
				"claude": {
					Executor: "claude", Model: "sonnet", Permissions: "read_only_scratch", TimeoutSec: 60,
				},
				"codex":    {Executor: "codex", Model: "codex-v1", Permissions: "read_only_scratch", TimeoutSec: 60},
				"muse":     {Executor: "muse", Model: "muse-v1", Permissions: "worktree_coder", TimeoutSec: 60},
				"omp":      {Executor: "omp", Model: "omp-v1", Permissions: "worktree_coder", TimeoutSec: 60},
				"opencode": {Executor: "opencode", Model: "opencode-v1", Permissions: "read_only_scratch", TimeoutSec: 60},
			},
		},
	}

	pbDir := filepath.Join("..", "..", "playbooks")
	pbMap, _, err := playbook.LoadDir(pbDir, cfg.RuntimeProfiles)
	if err != nil {
		t.Fatalf("load playbooks from %s: %v", pbDir, err)
	}

	wsMgr := executor.NewWorkspaceManager(dataDir, "")
	chain := executor.NewFallbackChain(cfg, st, wsMgr, nil)
	for _, ex := range customExecs {
		chain.RegisterExecutor(ex)
	}

	inProc := worker.NewInProcessWorker(chain, st)
	wHub := worker.NewRemoteWorkerHub(inProc, st, cfg)
	hub := NewSSEHub()

	engine := runtime.NewEngine(runtime.EngineOpts{
		Store:             st,
		Config:            cfg,
		Playbooks:         pbMap,
		Worker:            wHub,
		WorkspaceMgr:      wsMgr,
		CommandGate:       gate.NewCommandGateRunner(),
		Evaluator:         gate.NewOfflineFallbackEvaluator(),
		FinishGracePeriod: 500 * time.Millisecond,
	})

	exp := export.NewExporter()
	exp.DisableLibreOffice = true

	srv := NewServer(Deps{
		Config:       cfg,
		Store:        st,
		Engine:       engine,
		Hub:          hub,
		WorkerHub:    wHub,
		Playbooks:    pbMap,
		WorkspaceMgr: wsMgr,
		Exporter:     exp,
	})

	httpSrv := httptest.NewServer(srv.Handler())
	t.Cleanup(httpSrv.Close)
	chain.SetServerURL(httpSrv.URL)

	return &testEnv{
		srv:     srv,
		httpSrv: httpSrv,
		store:   st,
		cfg:     cfg,
		engine:  engine,
		hub:     hub,
		wHub:    wHub,
		chain:   chain,
		pbMap:   pbMap,
	}
}

func doJSONReq(t *testing.T, method, urlStr string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, urlStr, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, urlStr, err)
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, rawResp
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@workmesh.local")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("# TDAH Canon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "docs", "source"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "source", "canon.md"), []byte("# Canon\n\n## Progression\n\nXP = Level * 100.\n\n## Combat\n\nCrit = 15%."), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial commit")
	return repo
}

func TestBootstrapMetadataAndSPA(t *testing.T) {
	env := newTestEnv(t)

	// /api/health
	resp, raw := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/health", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/health status=%d body=%s", resp.StatusCode, string(raw))
	}
	var hr config.HealthReport
	if err := json.Unmarshal(raw, &hr); err != nil {
		t.Fatal(err)
	}
	if hr.Status != "ok" || !hr.DBWritable || hr.ProfilesLoaded != 7 {
		t.Fatalf("unexpected health report: %+v", hr)
	}

	// /api/runtime-profiles
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/runtime-profiles", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"claude"`) {
		t.Fatalf("unexpected runtime-profiles: %d %s", resp.StatusCode, string(raw))
	}

	// /api/playbooks
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/playbooks", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/playbooks status=%d", resp.StatusCode)
	}
	var pbResp struct {
		Playbooks []playbook.Playbook `json:"playbooks"`
	}
	if err := json.Unmarshal(raw, &pbResp); err != nil {
		t.Fatal(err)
	}
	if len(pbResp.Playbooks) < 3 {
		t.Fatalf("expected at least 3 built-in playbooks, got %d", len(pbResp.Playbooks))
	}

	// /api/crm/deals
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/crm/deals", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/crm/deals status=%d body=%s", resp.StatusCode, string(raw))
	}
	var dealsResp struct {
		Deals []crmDealDTO `json:"deals"`
	}
	if err := json.Unmarshal(raw, &dealsResp); err != nil {
		t.Fatal(err)
	}
	if len(dealsResp.Deals) < 2 {
		t.Fatalf("expected mock CRM deals, got %d", len(dealsResp.Deals))
	}
	if dealsResp.Deals[0].Kind == "" || dealsResp.Deals[0].ValueUSD <= 0 || dealsResp.Deals[0].MezonChannelID == "" || dealsResp.Deals[0].Summary == "" {
		t.Fatalf("expected accurately mapped CRM deal fields, got %+v", dealsResp.Deals[0])
	}

	// SPA index.html fallback + /api 404
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/rooms/rm_123", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(string(raw)), "<!doctype html>") {
		t.Fatalf("expected SPA index.html on non-/api route, got %d: %s", resp.StatusCode, string(raw))
	}
	resp, _ = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/does-not-exist", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api route, got %d", resp.StatusCode)
	}
}

func TestRoomsIntakeBatchAndMultipartEvidence(t *testing.T) {
	env := newTestEnv(t)
	repo := initTestGitRepo(t)

	// 1. Batch intake mimicking examples/tdah-intake.json (autoStart=false here to inspect normalized metadata)
	tdahPayload := map[string]any{
		"playbookId": "spec-driven-code-factory",
		"title":      "TDAH Batch",
		"sourceType": "local_repo",
		"repoPath":   repo,
		"baseBranch": "main",
		"autoStart":  false,
		"batchItems": []map[string]any{
			{
				"number":                   2,
				"slug":                     "character-progression",
				"title":                    "Frame 2: Progression",
				"domain":                   "progression",
				"needs_research":           true,
				"needs_heavy_data_extract": true,
				"needs_balance_sim":        false,
			},
			{
				"changeId":        "iss-3-combat-engine",
				"title":           "Frame 3: Combat",
				"needsResearch":   false,
				"needsBalanceSim": true,
			},
		},
	}

	resp, raw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms", tdahPayload, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create batch room status=%d body=%s", resp.StatusCode, string(raw))
	}
	var created struct {
		Room       domain.Room   `json:"room"`
		ChildRooms []domain.Room `json:"childRooms"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if len(created.ChildRooms) != 2 {
		t.Fatalf("expected 2 child rooms, got %d", len(created.ChildRooms))
	}
	item0, ok := created.ChildRooms[0].ContextMeta["item"].(map[string]any)
	if !ok {
		t.Fatalf("missing contextMeta.item on child 0: %+v", created.ChildRooms[0].ContextMeta)
	}
	if item0["change_id"] != "iss-2-character-progression" || item0["slug"] != "character-progression" || item0["domain"] != "progression" || item0["needs_research"] != true || item0["needs_heavy_data_extract"] != true {
		t.Fatalf("unexpected normalized item0: %+v", item0)
	}
	item1, _ := created.ChildRooms[1].ContextMeta["item"].(map[string]any)
	if item1["change_id"] != "iss-3-combat-engine" || item1["needs_balance_sim"] != true {
		t.Fatalf("unexpected normalized item1: %+v", item1)
	}

	// Verify child room received repo evidence
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+created.ChildRooms[0].ID, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get child room status=%d", resp.StatusCode)
	}
	var childDetail domain.RoomDetail
	if err := json.Unmarshal(raw, &childDetail); err != nil {
		t.Fatal(err)
	}
	if len(childDetail.Evidence) == 0 {
		t.Fatalf("expected inherited repo evidence on child room")
	}

	// 2. Multipart .md upload to /api/rooms/{id}/evidence
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("file", "notes.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("# Client Notes\n\n## Budget\n\nStrict cap $65k.\n\n## Timeline\n\n12 weeks."))
	_ = mw.WriteField("evKey", "ev:client_notes")
	_ = mw.WriteField("title", "Client Notes")
	_ = mw.Close()

	upReq, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/evidence", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	upBody, _ := io.ReadAll(upResp.Body)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("multipart upload failed %d: %s", upResp.StatusCode, string(upBody))
	}
	if !strings.Contains(string(upBody), `"ev:client_notes"`) || !strings.Contains(string(upBody), "Table of Contents") {
		t.Fatalf("expected normalized evidence with TOC, got %s", string(upBody))
	}

	// 3. Delete room cleanly
	resp, _ = doJSONReq(t, http.MethodDelete, env.httpSrv.URL+"/api/rooms/"+created.Room.ID, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete room failed: %d", resp.StatusCode)
	}
	resp, _ = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+created.Room.ID, nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", resp.StatusCode)
	}
}

func TestSSEStreamLiveAndKeepalive(t *testing.T) {
	env := newTestEnv(t)
	env.hub.SetKeepaliveInterval(40 * time.Millisecond)

	room := domain.Room{
		ID:            "rm_sse_1",
		PlaybookID:    "project-deal-proposal",
		Title:         "SSE Room",
		Status:        domain.RoomIntake,
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := env.store.CreateRoom(context.Background(), &room); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+room.ID+"/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE headers: %d %v", resp.StatusCode, resp.Header)
	}

	reader := bufio.NewReader(resp.Body)
	// Read initial ": connected"
	line, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ": connected") {
		t.Fatalf("expected initial connected comment, got %q err=%v", line, err)
	}

	// Publish live event
	env.hub.Publish(domain.SSEEvent{
		Type:   "message.created",
		RoomID: room.ID,
		Payload: map[string]any{
			"summaryMd": "Hello SSE",
		},
	})

	var sawEvent, sawData, sawPing bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !(sawEvent && sawData && sawPing) {
		ln, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE line failed: %v", err)
		}
		if strings.HasPrefix(ln, "event: message.created") {
			sawEvent = true
		}
		if strings.HasPrefix(ln, "data: ") && strings.Contains(ln, `"Hello SSE"`) {
			sawData = true
		}
		if strings.HasPrefix(ln, ": ping") {
			sawPing = true
		}
	}
	if !sawEvent || !sawData || !sawPing {
		t.Fatalf("SSE assertions failed: sawEvent=%v sawData=%v sawPing=%v", sawEvent, sawData, sawPing)
	}

	cancel()
	// Verify clean unsubscribe happens shortly after context cancel
	waitUntil := time.Now().Add(1 * time.Second)
	for time.Now().Before(waitUntil) && env.hub.SubscriberCount(room.ID) > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if cnt := env.hub.SubscriberCount(room.ID); cnt != 0 {
		t.Fatalf("expected 0 subscribers after disconnect, got %d", cnt)
	}
}

func TestStepScopedAuthCitationsAndLifecycle(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	rm1 := domain.Room{ID: "rm_step_1", PlaybookID: "project-deal-proposal", Title: "Step Room 1", Status: domain.RoomRunning}
	rm2 := domain.Room{ID: "rm_step_2", PlaybookID: "project-deal-proposal", Title: "Step Room 2", Status: domain.RoomRunning}
	if err := env.store.CreateRoom(ctx, &rm1); err != nil {
		t.Fatal(err)
	}
	if err := env.store.CreateRoom(ctx, &rm2); err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpsertEvidence(ctx, &domain.EvidenceItem{
		RoomID:      rm1.ID,
		EvKey:       "ev:crm_deal",
		SourceKind:  "crm_deal",
		Title:       "Deal 42",
		ContentText: "Budget $68k",
	}); err != nil {
		t.Fatal(err)
	}

	run := domain.Run{ID: "run_step_1", RoomID: rm1.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunRunning}
	if err := env.store.CreateRun(ctx, &run); err != nil {
		t.Fatal(err)
	}
	se := domain.StageExecution{ID: "stx_step_1", RunID: run.ID, RoomID: rm1.ID, StageID: "review_and_fix", StageKind: "review_loop", RoleID: "reviewer", ActorID: "act_sys_workmesh", Status: domain.StageRunning}
	if err := env.store.CreateStageExecution(ctx, &se); err != nil {
		t.Fatal(err)
	}

	rawTok := domain.NewSecretToken()
	ea := domain.ExecutionAttempt{
		ID:               "att_step_1",
		StageExecID:      se.ID,
		RunID:            run.ID,
		RoomID:           rm1.ID,
		AttemptNumber:    1,
		ProfileID:        "claude",
		ExecutorType:     "claude",
		ModelName:        "sonnet",
		AttemptTokenHash: domain.SHA256Hex(rawTok),
		Status:           domain.AttemptRunning,
	}
	if err := env.store.CreateAttempt(ctx, &ea); err != nil {
		t.Fatal(err)
	}

	// Missing token -> 401
	resp, _ := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm1.ID+"/step/evidence", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on missing Bearer token, got %d", resp.StatusCode)
	}

	// Cross-room token -> 403
	resp, _ = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+rm2.ID+"/step/message", map[string]any{"summary": "hi"}, map[string]string{
		"Authorization": "Bearer " + rawTok,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-room step write, got %d", resp.StatusCode)
	}

	// Valid step calls
	headers := map[string]string{"Authorization": "Bearer " + rawTok}
	resp, raw := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+rm1.ID+"/step/evidence", nil, headers)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "ev:crm_deal") {
		t.Fatalf("expected step evidence list, got %d %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+rm1.ID+"/step/artifact", map[string]any{
		"key":       "proposal",
		"title":     "Proposal",
		"contentMd": "# Proposal v1\nBudget [ev:crm_deal] and fake [ev:ghost]",
	}, headers)
	if resp.StatusCode != http.StatusCreated || !strings.Contains(string(raw), `"ev:ghost"`) {
		t.Fatalf("expected missing citation ev:ghost reported, got %d %s", resp.StatusCode, string(raw))
	}

	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+rm1.ID+"/step/finding", map[string]any{
		"severity":   "MUST_FIX",
		"artifact":   "proposal",
		"title":      "Check timeline",
		"critiqueMd": "Needs quote backing [ev:crm_deal]",
	}, headers)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("step finding failed: %d %s", resp.StatusCode, string(raw))
	}
	var findResp struct {
		Finding domain.DebateFinding `json:"finding"`
	}
	_ = json.Unmarshal(raw, &findResp)

	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+rm1.ID+"/step/resolve", map[string]any{
		"id":            findResp.Finding.ID,
		"status":        "FIXED",
		"resolvedInVer": 2,
		"note":          "Fixed",
	}, headers)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"FIXED"`) {
		t.Fatalf("step resolve failed: %d %s", resp.StatusCode, string(raw))
	}

	// Mark attempt SUCCEEDED -> token must be rejected with 403
	ea.Status = domain.AttemptSucceeded
	if err := env.store.FinishAttempt(ctx, &ea); err != nil {
		t.Fatal(err)
	}
	resp, _ = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+rm1.ID+"/step/message", map[string]any{"summary": "late write"}, headers)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 after attempt finished, got %d", resp.StatusCode)
	}
}

func TestMentionRevisionDiffExportDecisionsROIAndApproveSync(t *testing.T) {
	mockAgy := &mockRoleExec{
		execType: "agy",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "agy",
				ModelName:    "gemini-pro",
				ExitCode:     0,
				RawOutput:    "# Proposal v2\nUpdated budget cap $68,000 USD [ev:crm_deal]\nAdded WBS milestone [ev:crm_quotes].",
			}, nil
		},
	}

	env := newTestEnv(t, mockAgy)

	// 1. Create CRM Deal room (Deal #42) via POST /api/rooms
	resp, raw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms", map[string]any{
		"playbookId":      "project-deal-proposal",
		"title":           "Deal #42 Proposal",
		"externalRefType": "ncc_crm_deal",
		"externalRefId":   "42",
		"autoStart":       false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create CRM room failed: %d %s", resp.StatusCode, string(raw))
	}
	var createRes struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(raw, &createRes)
	roomID := createRes.Room.ID

	// Seed v1 artifact + run + attempt + findings for ROI & diff
	ctx := context.Background()
	run1 := domain.Run{ID: "run_seed_1", RoomID: roomID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunWaitingHITL}
	_ = env.store.CreateRun(ctx, &run1)
	seRev := domain.StageExecution{ID: "stx_rev_1", RunID: run1.ID, RoomID: roomID, StageID: "review_and_fix", StageKind: "review_loop", RoleID: "reviewer", Status: domain.StageSucceeded}
	_ = env.store.CreateStageExecution(ctx, &seRev)
	_ = env.store.CreateAttempt(ctx, &domain.ExecutionAttempt{
		ID: "att_rev_1", StageExecID: seRev.ID, RunID: run1.ID, RoomID: roomID, AttemptNumber: 1,
		ProfileID: "claude", ExecutorType: "claude", ModelName: "sonnet",
		Status: domain.AttemptSucceeded, CostUSD: 0.10,
	})
	_ = env.store.SaveArtifactNextVersion(ctx, &domain.Artifact{
		RoomID:          roomID,
		RunID:           run1.ID,
		ArtifactKey:     "proposal",
		Title:           "Project Proposal",
		ContentMD:       "# Proposal v1\nInitial draft [ev:crm_deal].",
		BaseEvKey:       "ev:crm_deal",
		ProducedByActor: "act_sys_workmesh",
	})
	f1 := domain.DebateFinding{
		RoomID: roomID, RunID: run1.ID, ArtifactKey: "proposal", ArtifactVersion: 1,
		RaisedByRole: "reviewer", RaisedByModel: "sonnet", TargetRole: "presales", TargetModel: "gemini-pro",
		Severity: domain.SeverityMustFix, Title: "Missing WBS milestone", CritiqueMD: "Add WBS [ev:crm_quotes]",
	}
	f2 := domain.DebateFinding{
		RoomID: roomID, RunID: run1.ID, ArtifactKey: "proposal", ArtifactVersion: 1,
		RaisedByRole: "reviewer", RaisedByModel: "sonnet", TargetRole: "presales", TargetModel: "gemini-pro",
		Severity: domain.SeverityJudgmentCall, Title: "Hosting choice", CritiqueMD: "Choose cloud option",
		OptionALabel: "AWS ECS", OptionBLabel: "Bare-metal",
	}
	_ = env.store.AddFinding(ctx, &f1)
	_ = env.store.AddFinding(ctx, &f2)

	// 2. @mention revision v1 -> v2
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+roomID+"/messages", map[string]any{
		"text": "@presales Please add WBS milestone and cap budget.",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("@mention message failed: %d %s", resp.StatusCode, string(raw))
	}
	var msgRes struct {
		Run *domain.Run `json:"run"`
	}
	_ = json.Unmarshal(raw, &msgRes)
	if msgRes.Run == nil || msgRes.Run.TriggerKind != domain.TriggerMentionRevision || msgRes.Run.Status != domain.RunWaitingHITL {
		t.Fatalf("expected MENTION_REVISION run WAITING_HITL, got %+v", msgRes.Run)
	}

	// 3. Side-by-side /diff v1 -> v2 (checking nullable leftLine/rightLine!)
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+roomID+"/diff?mode=version&artifactKey=proposal&fromVer=1&toVer=2", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/diff version failed: %d %s", resp.StatusCode, string(raw))
	}
	var diffOut DiffResponse
	if err := json.Unmarshal(raw, &diffOut); err != nil {
		t.Fatal(err)
	}
	if diffOut.OldLabel != "proposal v1" || diffOut.NewLabel != "proposal v2" || diffOut.AddedLines == 0 || len(diffOut.Rows) == 0 {
		t.Fatalf("unexpected diff response: %+v", diffOut)
	}
	sawNullLeftLine := false
	for _, row := range diffOut.Rows {
		if row.Type == "insert" && row.LeftLine == nil && row.RightLine != nil {
			sawNullLeftLine = true
		}
	}
	if !sawNullLeftLine {
		t.Fatalf("expected nullable leftLine=null on inserted diff row, got %+v", diffOut.Rows)
	}

	// Evidence diff mode
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+roomID+"/diff?mode=evidence&artifactKey=proposal", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "ev:crm_deal") {
		t.Fatalf("/diff evidence failed: %d %s", resp.StatusCode, string(raw))
	}

	// 4. Decisions (Accept + Option A) & Model ROI (JSON & CSV)
	resp, _ = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+roomID+"/decisions", map[string]any{
		"decisionKind": "FINDING_VERDICT",
		"findingId":    f1.ID,
		"humanVerdict": "ACCEPTED",
		"note":         "Valid catch",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("decision accept failed: %d", resp.StatusCode)
	}
	resp, _ = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+roomID+"/decisions", map[string]any{
		"decisionKind": "JUDGMENT_PICK",
		"findingId":    f2.ID,
		"chosenOption": "A",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("decision option A failed: %d", resp.StatusCode)
	}

	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/analytics/model-roi?playbookId=project-deal-proposal", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"acceptedCriticalCount":1`) {
		t.Fatalf("model-roi JSON failed: %d %s", resp.StatusCode, string(raw))
	}
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/analytics/model-roi?format=csv", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/csv") || !strings.Contains(string(raw), "reviewer_model,author_model") {
		t.Fatalf("model-roi CSV failed: %d ct=%s body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), string(raw))
	}

	// 5. Export DOCX (valid ZIP) & PDF (%PDF-)
	resp, docxBytes := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+roomID+"/artifacts/proposal/export?format=docx", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export docx failed: %d", resp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(docxBytes), int64(len(docxBytes)))
	if err != nil || len(zr.File) < 4 {
		t.Fatalf("exported docx is not valid ZIP: err=%v files=%d", err, len(zr.File))
	}

	resp, pdfBytes := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+roomID+"/artifacts/proposal/export?format=pdf", nil, nil)
	if resp.StatusCode != http.StatusOK || !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("export pdf failed: %d prefix=%q", resp.StatusCode, string(pdfBytes[:min(8, len(pdfBytes))]))
	}

	// 6. Approve gate + NccCrmAdapter mock write-back
	// Before approve, VerifyApproval must reject!
	if err := adapter.VerifyApproval(ctx, env.store, roomID); err == nil {
		t.Fatalf("expected VerifyApproval to fail before /approve")
	}
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+roomID+"/approve", map[string]any{
		"actions": []string{"crm_write_back"},
		"note":    "Looks great, sync to CRM",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/approve failed: %d %s", resp.StatusCode, string(raw))
	}
	var appRes struct {
		Room        domain.Room            `json:"room"`
		Decision    domain.HitlDecision    `json:"decision"`
		SyncResults []adapter.ActionResult `json:"syncResults"`
	}
	_ = json.Unmarshal(raw, &appRes)
	if appRes.Room.Status != domain.RoomApproved || appRes.Decision.DecisionKind != "APPROVE_SYNC" {
		t.Fatalf("unexpected approve response: %+v", appRes)
	}
	if len(appRes.SyncResults) != 1 || !appRes.SyncResults[0].Success || appRes.SyncResults[0].ActionKind != "crm_write_back" {
		t.Fatalf("expected successful crm_write_back syncResult, got %+v", appRes.SyncResults)
	}
}

func TestApproveLocalMergeSetsMergedAndGitDiff(t *testing.T) {
	env := newTestEnv(t)
	repo := initTestGitRepo(t)
	wtParent := t.TempDir()
	wtPath := filepath.Join(wtParent, "wt-feat")

	ctx := context.Background()
	if _, err := env.srv.localRepo.SetupWorktree(ctx, repo, wtPath, "main", "feat/iss-1-test", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "Feature.cs"), []byte("public class Feature {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	room := domain.Room{
		ID:            "rm_merge_1",
		PlaybookID:    "spec-driven-code-factory",
		Title:         "Merge Test",
		Status:        domain.RoomWaitingHITL,
		WorkspaceMode: domain.WorkspaceGitWorktree,
		RepoPath:      repo,
		BaseBranch:    "main",
		BranchName:    "feat/iss-1-test",
		WorktreePath:  wtPath,
	}
	if err := env.store.CreateRoom(ctx, &room); err != nil {
		t.Fatal(err)
	}

	// Git diff endpoint
	resp, raw := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+room.ID+"/diff?mode=git", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Feature.cs") {
		t.Fatalf("/diff?mode=git failed: %d %s", resp.StatusCode, string(raw))
	}

	// Approve with local_merge
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+room.ID+"/approve", map[string]any{
		"actions": []string{"local_merge"},
		"note":    "Ship it",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approve local_merge failed: %d %s", resp.StatusCode, string(raw))
	}
	if !strings.Contains(string(raw), `"MERGED"`) {
		t.Fatalf("expected MERGED room status after local_merge, got %s", string(raw))
	}
	if _, err := os.Stat(filepath.Join(repo, "Feature.cs")); err != nil {
		t.Fatalf("expected Feature.cs merged into main: %v", err)
	}
}

func TestMeworkWebhookHMACAndActions(t *testing.T) {
	env := newTestEnv(t)

	// Missing signature -> 401
	dealPayload, _ := json.Marshal(map[string]any{
		"event":     "deal.created",
		"dealId":    "42",
		"dealType":  "project",
		"autoStart": false,
	})
	resp, _ := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/webhooks/mework", json.RawMessage(dealPayload), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on missing signature, got %d", resp.StatusCode)
	}

	// Bad signature -> 403
	req, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/api/webhooks/mework", bytes.NewReader(dealPayload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Workmesh-Signature", "sha256=deadbeef")
	badResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on bad HMAC signature, got %d", badResp.StatusCode)
	}

	// Valid deal.created -> 201
	req2, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/api/webhooks/mework", bytes.NewReader(dealPayload))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Workmesh-Signature", adapter.SignHMAC(env.cfg.MeworkSecret, dealPayload))
	goodResp, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	goodBody, _ := io.ReadAll(goodResp.Body)
	goodResp.Body.Close()
	if goodResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on valid deal.created webhook, got %d: %s", goodResp.StatusCode, string(goodBody))
	}
	var whRes struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(goodBody, &whRes)
	if whRes.Room.ID == "" || whRes.Room.ExternalRefID != "42" {
		t.Fatalf("unexpected deal.created room: %+v", whRes.Room)
	}

	// Valid workmesh_rework -> 200
	reworkPayload, _ := json.Marshal(map[string]any{
		"event":  "approval.action",
		"action": "workmesh_rework",
		"roomId": whRes.Room.ID,
		"note":   "Please clarify timeline",
	})
	req3, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/api/webhooks/mework", bytes.NewReader(reworkPayload))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Workmesh-Signature", adapter.SignHMAC(env.cfg.MeworkSecret, reworkPayload))
	rwResp, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	rwResp.Body.Close()
	if rwResp.StatusCode != http.StatusOK {
		t.Fatalf("workmesh_rework failed: %d", rwResp.StatusCode)
	}

	// Valid workmesh_approve -> 200 + APPROVE_SYNC
	appPayload, _ := json.Marshal(map[string]any{
		"event":      "approval.action",
		"action":     "workmesh_approve",
		"roomId":     whRes.Room.ID,
		"approvedBy": "mezon_user_1",
	})
	req4, _ := http.NewRequest(http.MethodPost, env.httpSrv.URL+"/api/webhooks/mework", bytes.NewReader(appPayload))
	req4.Header.Set("Content-Type", "application/json")
	req4.Header.Set("X-Workmesh-Signature", adapter.SignHMAC(env.cfg.MeworkSecret, appPayload))
	apResp, err := http.DefaultClient.Do(req4)
	if err != nil {
		t.Fatal(err)
	}
	apBody, _ := io.ReadAll(apResp.Body)
	apResp.Body.Close()
	if apResp.StatusCode != http.StatusOK || !strings.Contains(string(apBody), `"APPROVED"`) {
		t.Fatalf("workmesh_approve failed: %d %s", apResp.StatusCode, string(apBody))
	}
}

func TestWorkerAgentPollAndResultOverHTTP(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	remoteClaude := &mockRoleExec{
		execType: "claude",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "claude",
				ModelName:    "claude-sonnet-remote",
				ExitCode:     0,
				RawOutput:    "Remote audit completed [ev:crm_deal]",
				InputTokens:  100,
				OutputTokens: 25,
			}, nil
		},
	}

	agent := worker.NewWorkerAgent(worker.WorkerAgentConfig{
		ID:                "wkr_http_test",
		DisplayName:       "Test Remote Worker",
		ServerURL:         env.httpSrv.URL,
		Capabilities:      []string{"claude", "dotnet"},
		HMACSecret:        env.cfg.HMACSecret,
		DataDir:           t.TempDir(),
		PollTimeout:       2 * time.Second,
		HeartbeatInterval: 200 * time.Millisecond,
		ChainFactory: func(c *config.Config, wm *executor.WorkspaceManager) *executor.FallbackChain {
			ch := executor.NewFallbackChain(c, nil, wm, nil)
			ch.RegisterExecutor(remoteClaude)
			return ch
		},
	})

	if err := agent.Register(ctx); err != nil {
		t.Fatalf("agent.Register failed: %v", err)
	}

	// Verify GET /api/workers lists our registered worker
	resp, raw := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/workers", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"wkr_http_test"`) {
		t.Fatalf("GET /api/workers missing registered worker: %d %s", resp.StatusCode, string(raw))
	}

	agentCtx, stopAgent := context.WithCancel(ctx)
	defer stopAgent()
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- agent.Run(agentCtx)
	}()

	room := domain.Room{ID: "rm_wkr_1", PlaybookID: "project-deal-proposal", Title: "Remote Worker Room", Status: domain.RoomRunning}
	_ = env.store.CreateRoom(ctx, &room)
	_ = env.store.UpsertEvidence(ctx, &domain.EvidenceItem{RoomID: room.ID, EvKey: "ev:crm_deal", SourceKind: "crm_deal", Title: "Deal", ContentText: "Data"})
	run := domain.Run{ID: "run_wkr_1", RoomID: room.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunRunning}
	_ = env.store.CreateRun(ctx, &run)
	se := domain.StageExecution{ID: "stx_wkr_1", RunID: run.ID, RoomID: room.ID, StageID: "review_and_fix", StageKind: "review_loop", Status: domain.StageRunning}
	_ = env.store.CreateStageExecution(ctx, &se)

	res, err := env.wHub.DispatchAttempt(ctx, executor.ChainRequest{
		Room:        room,
		RunID:       run.ID,
		StageExecID: se.ID,
		StageID:     se.StageID,
		RoleID:      "reviewer",
		ProfileID:   "claude",
		Prompt:      "Audit over HTTP",
	})
	if err != nil {
		t.Fatalf("DispatchAttempt via HTTP worker failed: %v", err)
	}
	if res.Attempt.WorkerID != "wkr_http_test" || res.Result.RawOutput != "Remote audit completed [ev:crm_deal]" {
		t.Fatalf("unexpected remote worker result: %+v", res)
	}
	if remoteClaude.calls.Load() != 1 {
		t.Fatalf("expected 1 remote execution, got %d", remoteClaude.calls.Load())
	}

	// Verify /api/rooms/{id}/attempts returns the persisted remote attempt
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+room.ID+"/attempts", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"wkr_http_test"`) {
		t.Fatalf("expected remote attempt in /attempts, got %d %s", resp.StatusCode, string(raw))
	}

	stopAgent()
	<-agentDone
}

func TestDualExplicitBindAndTailscaleDedup(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 1. Refuse wildcard 0.0.0.0
	srvWild := NewServer(Deps{
		Config: &config.Config{Port: 0, Bind: "0.0.0.0"},
		Store:  st,
	})
	if _, err := srvWild.ResolveBindAddresses(); err == nil {
		t.Fatalf("expected error on wildcard 0.0.0.0 bind")
	}

	// 2. Deduplicate when Bind == TailscaleIP
	srvDedup := NewServer(Deps{
		Config: &config.Config{Port: 3090, Bind: "100.64.0.10", Tailscale: true, TailscaleIP: "100.64.0.10"},
		Store:  st,
	})
	addrs, err := srvDedup.ResolveBindAddresses()
	if err != nil {
		t.Fatal(err)
	}
	if len(addrs) != 2 || addrs[0] != "127.0.0.1:3090" || addrs[1] != "100.64.0.10:3090" {
		t.Fatalf("expected deduplicated [127.0.0.1:3090 100.64.0.10:3090], got %v", addrs)
	}

	// 3. Start dual explicit listeners on 127.0.0.1:0 and 127.0.0.2:0
	srvDual := NewServer(Deps{
		Config: &config.Config{Port: 0, Bind: "127.0.0.1", Tailscale: true, TailscaleIP: "127.0.0.2"},
		Store:  st,
	})
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srvDual.Start(ctx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	var bound []string
	for time.Now().Before(deadline) {
		bound = srvDual.ListenAddrs()
		if len(bound) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(bound) != 2 {
		cancel()
		t.Fatalf("expected 2 bound listeners, got %v (err=%v)", bound, <-errCh)
	}

	// Both bound listeners must serve /api/playbooks cleanly
	for _, addr := range bound {
		resp, err := http.Get("http://" + addr + "/api/playbooks")
		if err != nil {
			cancel()
			t.Fatalf("GET http://%s/api/playbooks failed: %v", addr, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			cancel()
			t.Fatalf("expected 200 on %s, got %d", addr, resp.StatusCode)
		}
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Start shutdown error: %v", err)
	}
	_ = sql.ErrNoRows
}

func TestResourceCVEnrichIntakeAndRunLifecycle(t *testing.T) {
	startedCh := make(chan struct{}, 2)
	releaseCh := make(chan struct{})

	mockFast := func(execType string) *mockRoleExec {
		return &mockRoleExec{
			execType: execType,
			fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
				if req.StageID == "profile_requirements" {
					select {
					case startedCh <- struct{}{}:
					default:
					}
					select {
					case <-releaseCh:
					case <-ctx.Done():
						return executor.ExecutionResult{
							AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: execType,
							ExitCode: 0, RawOutput: "flushed partial [ev:crm_deal]",
						}, nil
					}
				}
				return executor.ExecutionResult{
					AttemptID:    req.AttemptID,
					ProfileID:    req.ProfileID,
					ExecutorType: execType,
					ModelName:    req.Profile.Model,
					ExitCode:     0,
					RawOutput:    `{"summary":"ok [ev:crm_deal]","content_md":"# Enriched [ev:cv_nguyen_minh_tuan]","findings":[]}`,
				}, nil
			},
		}
	}

	env := newTestEnv(t, mockFast("agy"), mockFast("opencode"), mockFast("omp"))

	// 1. Create resource-cv-enrich room (Deal #43) -> collects CRM + CvPool evidence
	resp, raw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms", map[string]any{
		"playbookId":      "resource-cv-enrich",
		"title":           "Resource Deal 43",
		"externalRefType": "ncc_crm_deal",
		"externalRefId":   "43",
		"autoStart":       false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create resource room failed: %d %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(raw, &created)

	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+created.Room.ID, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get detail failed: %d", resp.StatusCode)
	}
	if !strings.Contains(string(raw), `"ev:crm_resource_requests"`) || !strings.Contains(string(raw), `"ev:cv_nguyen_minh_tuan"`) {
		t.Fatalf("expected both CRM and CvPool evidence items, got: %s", string(raw))
	}

	// 2. Start run async -> finish-early -> resume -> WAITING_HITL
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/runs", map[string]any{}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start run failed: %d %s", resp.StatusCode, string(raw))
	}
	var startRes struct {
		Run domain.Run `json:"run"`
	}
	_ = json.Unmarshal(raw, &startRes)

	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for profile_requirements stage to start")
	}

	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/runs/"+startRes.Run.ID+"/finish-early", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("finish-early failed: %d %s", resp.StatusCode, string(raw))
	}

	// Wait for run to transition to INTERRUPTED
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r, err := env.store.GetRun(context.Background(), startRes.Run.ID)
		if err == nil && r.Status == domain.RunInterrupted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	r, _ := env.store.GetRun(context.Background(), startRes.Run.ID)
	if r.Status != domain.RunInterrupted {
		t.Fatalf("expected run INTERRUPTED after finish-early, got %s", r.Status)
	}

	close(releaseCh)
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/runs/"+startRes.Run.ID+"/resume", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume failed: %d %s", resp.StatusCode, string(raw))
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, err := env.store.GetRun(context.Background(), startRes.Run.ID)
		if err == nil && r.Status == domain.RunWaitingHITL {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	r, _ = env.store.GetRun(context.Background(), startRes.Run.ID)
	if r.Status != domain.RunWaitingHITL {
		t.Fatalf("expected resumed run to reach WAITING_HITL, got %s", r.Status)
	}

	// 3. Test cancel on a newly started run
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/runs", map[string]any{}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start second run failed: %d", resp.StatusCode)
	}
	var start2 struct {
		Run domain.Run `json:"run"`
	}
	_ = json.Unmarshal(raw, &start2)
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/runs/"+start2.Run.ID+"/cancel", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"CANCELLED"`) {
		t.Fatalf("cancel run failed: %d %s", resp.StatusCode, string(raw))
	}
}

func TestTdahIntakeJSONCompatibility(t *testing.T) {
	env := newTestEnv(t)
	repo := initTestGitRepo(t)

	rawExample, err := os.ReadFile(filepath.Join("..", "..", "examples", "tdah-intake.json"))
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(rawExample, &payload); err != nil {
		t.Fatal(err)
	}
	payload["repoPath"] = repo
	payload["autoStart"] = false

	resp, raw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms", payload, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("examples/tdah-intake.json POST failed: %d %s", resp.StatusCode, string(raw))
	}
	var res struct {
		Room       domain.Room   `json:"room"`
		ChildRooms []domain.Room `json:"childRooms"`
	}
	_ = json.Unmarshal(raw, &res)
	if len(res.ChildRooms) != 7 {
		t.Fatalf("expected 7 TDAH child rooms, got %d", len(res.ChildRooms))
	}
	firstItem := res.ChildRooms[0].ContextMeta["item"].(map[string]any)
	if firstItem["change_id"] != "iss-2-character-progression" || firstItem["domain"] != "progression" {
		t.Fatalf("unexpected first TDAH child item metadata: %+v", firstItem)
	}
	lastItem := res.ChildRooms[6].ContextMeta["item"].(map[string]any)
	if lastItem["change_id"] != "iss-7-endgame" || lastItem["needs_balance_sim"] != true {
		t.Fatalf("unexpected last TDAH child item metadata: %+v", lastItem)
	}
}

func TestSharedContextHTTPAndPMChatEndpoints(t *testing.T) {
	env := newTestEnv(t)

	resp, raw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms", map[string]any{
		"playbookId": "project-deal-proposal",
		"title":      "SharedCtx HTTP Room",
		"sourceType": "manual",
		"prompt":     "Analyze enterprise CRM portal",
		"autoStart":  false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create room failed: %d %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(raw, &created)

	// 1. PUT /api/rooms/{id}/shared-context
	resp, raw = doJSONReq(t, http.MethodPut, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/shared-context", map[string]any{
		"summary":         "Initial customer brief",
		"goalConventions": "Deliver clean architecture",
		"addDecision":     "Use Go + SQLite",
	}, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Use Go + SQLite") {
		t.Fatalf("PUT shared-context failed: %d %s", resp.StatusCode, string(raw))
	}

	// 2. GET /api/rooms/{id}/shared-context
	resp, raw = doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/shared-context", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "Deliver clean architecture") {
		t.Fatalf("GET shared-context failed: %d %s", resp.StatusCode, string(raw))
	}

	// 3. POST /api/rooms/{id}/messages with @pm triggers pmReply & updates shared context without starting a run
	resp, raw = doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+created.Room.ID+"/messages", map[string]any{
		"text": "@pm Add hard constraint: zero downtime migration",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST @pm message failed: %d %s", resp.StatusCode, string(raw))
	}
	var msgResp map[string]any
	_ = json.Unmarshal(raw, &msgResp)
	if msgResp["pmReply"] == nil || msgResp["sharedContext"] == nil || msgResp["run"] != nil {
		t.Fatalf("expected pmReply & sharedContext with zero DAG runs, got: %s", string(raw))
	}
}

func TestSupervisorStepEndpointsAndLiveSteer(t *testing.T) {
	var env *testEnv
	var leadTurn atomic.Int32
	var workerSaw403 atomic.Bool

	agyExec := &mockRoleExec{
		execType: "agy",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			if req.RoleID != "lead" {
				return executor.ExecutionResult{ExecutorType: "agy", ModelName: "gemini-4-neon-high", RawOutput: "architect ok"}, nil
			}
			// Read live server URL & attempt token from .workmesh/context.json
			ctxRaw, err := os.ReadFile(req.ContextFile)
			if err != nil {
				return executor.ExecutionResult{}, err
			}
			var cf struct {
				RoomID       string `json:"room_id"`
				ServerURL    string `json:"server_url"`
				AttemptToken string `json:"attempt_token"`
			}
			_ = json.Unmarshal(ctxRaw, &cf)

			turn := leadTurn.Add(1)
			hdr := map[string]string{"Authorization": "Bearer " + cf.AttemptToken}
			switch turn {
			case 1:
				// 1. Live steer while supervisor is active
				cSteer, steerRaw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+cf.RoomID+"/messages", map[string]any{
					"text": "Please include latency benchmark",
				}, nil)
				if cSteer.StatusCode != http.StatusCreated || !strings.Contains(string(steerRaw), `"steered":true`) {
					t.Errorf("expected live steer true, got %d: %s", cSteer.StatusCode, string(steerRaw))
				}
				// 2. Delegate parallel workers via /step/delegate (using httptest URL via Room + Bearer token)
				cDel, delRaw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+cf.RoomID+"/step/delegate", map[string]any{
					"tasks": []map[string]any{
						{"role": "architect", "task": "Design API"},
						{"role": "coder", "task": "Implement code"},
					},
				}, hdr)
				if cDel.StatusCode != http.StatusOK || !strings.Contains(string(delRaw), `"SUCCEEDED"`) {
					t.Errorf("step delegate failed %d: %s", cDel.StatusCode, string(delRaw))
				}
				return executor.ExecutionResult{ExecutorType: "agy", ModelName: "gemini-pro", RawOutput: "Turn 1 delegated."}, nil
			default:
				if !strings.Contains(req.Prompt, "Please include latency benchmark") {
					t.Errorf("expected live steer in turn 2 prompt, got:\n%s", req.Prompt)
				}
				cGate, gateRaw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+cf.RoomID+"/step/run-gate", map[string]any{
					"cmd": "echo GATE_PASS",
				}, hdr)
				if cGate.StatusCode != http.StatusOK || !strings.Contains(string(gateRaw), `"passed":true`) {
					t.Errorf("step run-gate failed %d: %s", cGate.StatusCode, string(gateRaw))
				}
				cSyn, synRaw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+cf.RoomID+"/step/synthesize", map[string]any{
					"summary":     "Team solved with benchmark.",
					"artifactKey": "solution_report",
					"contentMd":   "# Final Solution\nBenchmark OK.",
					"hitl":        true,
				}, hdr)
				if cSyn.StatusCode != http.StatusOK || !strings.Contains(string(synRaw), `"synthesized":true`) {
					t.Errorf("step synthesize failed %d: %s", cSyn.StatusCode, string(synRaw))
				}
				return executor.ExecutionResult{ExecutorType: "agy", ModelName: "gemini-pro", RawOutput: "Synthesized"}, nil
			}
		},
	}

	ompExec := &mockRoleExec{
		execType: "omp",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			ctxRaw, _ := os.ReadFile(req.ContextFile)
			var cf struct {
				RoomID       string `json:"room_id"`
				AttemptToken string `json:"attempt_token"`
			}
			_ = json.Unmarshal(ctxRaw, &cf)
			// Verify non-supervisor worker attempt token gets HTTP 403 on /step/delegate
			c, _ := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms/"+cf.RoomID+"/step/delegate", map[string]any{
				"tasks": []map[string]any{{"role": "architect", "task": "forbidden"}},
			}, map[string]string{"Authorization": "Bearer " + cf.AttemptToken})
			if c.StatusCode == http.StatusForbidden {
				workerSaw403.Store(true)
			}
			return executor.ExecutionResult{ExecutorType: "omp", ModelName: "omp-coder", RawOutput: "coder implemented benchmark"}, nil
		},
	}
	opencodeExec := &mockRoleExec{execType: "opencode"}

	env = newTestEnv(t, agyExec, ompExec, opencodeExec)
	repo := initTestGitRepo(t)

	resp, raw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms", map[string]any{
		"playbookId": "lead-team-supervisor",
		"title":      "Supervisor Live Room",
		"sourceType": "local_repo",
		"repoPath":   repo,
		"prompt":     "Implement feature with latency benchmark",
		"autoStart":  true,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create lead-team-supervisor room failed: %d %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(raw, &created)

	deadline := time.Now().Add(15 * time.Second)
	var detail domain.RoomDetail
	for time.Now().Before(deadline) {
		_, detRaw := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+created.Room.ID, nil, nil)
		_ = json.Unmarshal(detRaw, &detail)
		if detail.Room.Status == domain.RoomWaitingHITL {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if detail.Room.Status != domain.RoomWaitingHITL {
		t.Fatalf("expected WAITING_HITL after supervisor + hitl_gate, got %s", detail.Room.Status)
	}
	if !workerSaw403.Load() {
		t.Fatalf("expected worker attempt token to receive 403 Forbidden on /step/delegate")
	}

	var hasSteerMsg bool
	for _, m := range detail.Messages {
		if m.MessageKind == domain.MsgKindSteer && m.AuthorBadge == "STEER" {
			hasSteerMsg = true
		}
	}
	if !hasSteerMsg {
		t.Fatalf("expected MessageKind=steer stored in RoomMessages, got: %+v", detail.Messages)
	}
}

func TestCreateRoomSeparatedTitleAndMarkdownDescription(t *testing.T) {
	env := newTestEnv(t)

	mdDesc := "## Scope\n\n- Zero downtime migration\n- Verify rollback\n\n| Check | Gate |\n| --- | --- |\n| Unit tests | SYS 0 |"
	resp, raw := doJSONReq(t, http.MethodPost, env.httpSrv.URL+"/api/rooms", map[string]any{
		"playbookId":      "project-deal-proposal",
		"title":           "Separated Task Title",
		"description":     mdDesc,
		"externalRefType": "manual",
		"briefEvKey":      "ev:custom_brief",
		"autoStart":       false,
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create room failed: %d %s", resp.StatusCode, string(raw))
	}
	var created struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(raw, &created)
	if created.Room.Title != "Separated Task Title" {
		t.Fatalf("expected room title Separated Task Title, got %q", created.Room.Title)
	}
	if got := created.Room.ContextMeta["description"]; got != mdDesc {
		t.Fatalf("expected contextMeta.description to match markdown description, got %v", got)
	}
	if got := created.Room.ContextMeta["prompt"]; got != mdDesc {
		t.Fatalf("expected contextMeta.prompt to stay populated for compatibility, got %v", got)
	}

	dResp, dRaw := doJSONReq(t, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+created.Room.ID, nil, nil)
	if dResp.StatusCode != http.StatusOK {
		t.Fatalf("get room detail failed: %d %s", dResp.StatusCode, string(dRaw))
	}
	var detail domain.RoomDetail
	_ = json.Unmarshal(dRaw, &detail)
	if len(detail.Evidence) != 1 {
		t.Fatalf("expected 1 evidence item for manual brief, got %d (%+v)", len(detail.Evidence), detail.Evidence)
	}
	if detail.Evidence[0].EvKey != "ev:custom_brief" || detail.Evidence[0].ContentText != mdDesc {
		t.Fatalf("unexpected evidence item: %+v", detail.Evidence[0])
	}
	if len(detail.Messages) != 1 {
		t.Fatalf("expected 1 opening human chat message, got %d (%+v)", len(detail.Messages), detail.Messages)
	}
	if detail.Messages[0].MessageKind != domain.MsgKindHuman || detail.Messages[0].CreatedVia != "intake_chat" || detail.Messages[0].SummaryMD != mdDesc {
		t.Fatalf("unexpected opening human chat message: %+v", detail.Messages[0])
	}
}

func TestSSEHubLiveStdoutReplayOnReconnect(t *testing.T) {
	env := newTestEnv(t)
	room := domain.Room{
		ID:            "rm_sse_replay",
		PlaybookID:    "project-deal-proposal",
		Title:         "Replay Room",
		Status:        domain.RoomRunning,
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := env.store.CreateRoom(context.Background(), &room); err != nil {
		t.Fatal(err)
	}

	// Publish in-flight stdout BEFORE client connects
	env.hub.Publish(domain.SSEEvent{
		Type:   "agent.delta",
		RoomID: room.ID,
		Payload: map[string]any{
			"delta":       "$ go test ./...\n",
			"stageExecId": "se_1",
			"actorSlug":   "cmd",
			"profileId":   "system0",
		},
	})
	env.hub.Publish(domain.SSEEvent{
		Type:   "agent.delta",
		RoomID: room.ID,
		Payload: map[string]any{
			"delta":       "ok workmesh/internal/gate\n",
			"stageExecId": "se_1",
			"actorSlug":   "cmd",
			"profileId":   "system0",
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, env.httpSrv.URL+"/api/rooms/"+room.ID+"/stream", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	var collected strings.Builder
	var sawDeltaEvent, sawGateOutput bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !(sawDeltaEvent && sawGateOutput) {
		ln, readErr := reader.ReadString('\n')
		if readErr != nil {
			t.Fatalf("read replayed SSE line failed: %v (collected=%q)", readErr, collected.String())
		}
		collected.WriteString(ln)
		if strings.HasPrefix(ln, "event: agent.delta") {
			sawDeltaEvent = true
		}
		if strings.Contains(ln, "ok workmesh/internal/gate") && strings.Contains(ln, "$ go test ./...") {
			sawGateOutput = true
		}
	}
	if !sawDeltaEvent || !sawGateOutput {
		t.Fatalf("expected replayed stdout on late SSE join, got:\n%s", collected.String())
	}

	// Clearing after run.completed stops replay for subsequent connects
	env.hub.Publish(domain.SSEEvent{Type: "run.completed", RoomID: room.ID, Payload: map[string]any{"status": "COMPLETED"}})
	_, replayAfterDone, unsub := env.hub.SubscribeWithReplay(room.ID)
	defer unsub()
	if len(replayAfterDone) != 0 {
		t.Fatalf("expected empty replay after run.completed, got %d items", len(replayAfterDone))
	}
}

