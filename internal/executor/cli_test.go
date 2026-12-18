package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
)

func TestBuildCLIArgsAll7Harnesses(t *testing.T) {
	cases := []struct {
		name     string
		execType string
		req      ExecutionRequest
		want     []string
	}{
		{
			name:     "claude with model",
			execType: "claude",
			req: ExecutionRequest{
				Prompt:  "review proposal",
				Profile: config.ProfileConfig{Model: "sonnet"},
			},
			want: []string{"-p", "review proposal", "--dangerously-skip-permissions", "--model", "sonnet", "--output-format", "stream-json", "--verbose"},
		},
		{
			name:     "agy without model",
			execType: "agy",
			req: ExecutionRequest{
				Prompt: "design spec",
			},
			want: []string{"-p", "design spec", "--dangerously-skip-permissions", "--output-format", "stream-json"},
		},
		{
			name:     "opencode with model",
			execType: "opencode",
			req: ExecutionRequest{
				Prompt:  "match cv",
				Profile: config.ProfileConfig{Model: "openai/gpt-5"},
			},
			want: []string{"run", "--model", "openai/gpt-5", "--format", "json", "match cv"},
		},
		{
			name:     "codex with model",
			execType: "codex",
			req: ExecutionRequest{
				Prompt:  "audit diff",
				Profile: config.ProfileConfig{Model: "o3"},
			},
			want: []string{"exec", "--model", "o3", "--json", "audit diff"},
		},
		{
			name:     "pi with model",
			execType: "pi",
			req: ExecutionRequest{
				Prompt:  "summarize",
				Profile: config.ProfileConfig{Model: "sonnet"},
			},
			want: []string{"-p", "--mode", "json", "--model", "sonnet", "summarize"},
		},
		{
			name:     "muse default prompt file",
			execType: "muse",
			req: ExecutionRequest{
				Profile: config.ProfileConfig{Model: "meta-llama"},
			},
			want: []string{"exec", "--json", "--model", "meta-llama", "--prompt-file", ".workmesh/PROMPT.md"},
		},
		{
			name:     "omp with max-time model and output-schema",
			execType: "omp",
			req: ExecutionRequest{
				Prompt:       "run balance sim",
				OutputSchema: "schema.json",
				Profile: config.ProfileConfig{
					Model:   "sonnet",
					MaxTime: "25m",
				},
			},
			want: []string{"-p", "--mode", "json", "--no-title", "--max-time", "25m", "--model", "sonnet", "--output-schema", "schema.json", "run balance sim"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildCLIArgs(tc.execType, tc.req)
			if err != nil {
				t.Fatalf("BuildCLIArgs(%s) error: %v", tc.execType, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("BuildCLIArgs(%s)\ngot:  %#v\nwant: %#v", tc.execType, got, tc.want)
			}
		})
	}
}

func TestStreamParsersAll7CLIsAndFallback(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		p := NewStreamParser("claude")
		var deltas []string
		lines := []string{
			`{"type":"system","subtype":"init","model":"claude-sonnet-4-5"}`,
			`{"type":"assistant","message":{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"First check "}],"usage":{"input_tokens":100,"output_tokens":20}}}`,
			`{"type":"result","is_error":false,"result":"Final Claude verdict","total_cost_usd":0.015,"usage":{"input_tokens":150,"output_tokens":45}}`,
		}
		for _, l := range lines {
			if d := p.FeedLine(l); d != "" {
				deltas = append(deltas, d)
			}
		}
		res := p.Finalize()
		if res.RawOutput != "Final Claude verdict" {
			t.Fatalf("got RawOutput %q", res.RawOutput)
		}
		if res.InputTokens != 150 || res.OutputTokens != 45 || res.CostUSD != 0.015 || res.ModelName != "claude-sonnet-4-5" {
			t.Fatalf("unexpected metrics: %+v", res)
		}
		if len(deltas) != 1 || deltas[0] != "First check " {
			t.Fatalf("unexpected deltas: %#v", deltas)
		}
	})

	t.Run("agy", func(t *testing.T) {
		p := NewStreamParser("agy")
		var deltas []string
		lines := []string{
			`{"event":"init","conversation_id":"conv_1"}`,
			`{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"Hello ","state":"ACTIVE"}}`,
			`{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"World","state":"DONE","usage":{"input_tokens":40,"output_tokens":10}}}`,
			`{"event":"result","result":{"status":"SUCCESS","response":"Hello World","usage":{"input_tokens":40,"output_tokens":10}}}`,
		}
		for _, l := range lines {
			if d := p.FeedLine(l); d != "" {
				deltas = append(deltas, d)
			}
		}
		res := p.Finalize()
		if res.RawOutput != "Hello World" || res.InputTokens != 40 || res.OutputTokens != 10 {
			t.Fatalf("unexpected agy parsed: %+v", res)
		}
		if strings.Join(deltas, "") != "Hello World" {
			t.Fatalf("unexpected agy deltas: %#v", deltas)
		}
	})

	t.Run("opencode", func(t *testing.T) {
		p := NewStreamParser("opencode")
		lines := []string{
			`{"type":"step_start","part":{"type":"step-start"}}`,
			`{"type":"text","part":{"type":"text","text":"Matched 3 candidates"}}`,
			`{"type":"step_finish","part":{"cost":0.004,"tokens":{"input":90,"output":30,"cache":{"read":10,"write":0}}}}`,
		}
		for _, l := range lines {
			p.FeedLine(l)
		}
		res := p.Finalize()
		if res.RawOutput != "Matched 3 candidates" || res.InputTokens != 100 || res.OutputTokens != 30 || res.CostUSD != 0.004 {
			t.Fatalf("unexpected opencode parsed: %+v", res)
		}
	})

	t.Run("codex", func(t *testing.T) {
		p := NewStreamParser("codex")
		lines := []string{
			`{"type":"thread.started","thread_id":"th_1"}`,
			`{"type":"item.completed","item":{"id":"msg_1","type":"agent_message","text":"Code review LGTM"}}`,
			`{"type":"turn.completed","usage":{"input_tokens":200,"cached_input_tokens":25,"output_tokens":60}}`,
		}
		for _, l := range lines {
			p.FeedLine(l)
		}
		res := p.Finalize()
		if res.RawOutput != "Code review LGTM" || res.InputTokens != 225 || res.OutputTokens != 60 {
			t.Fatalf("unexpected codex parsed: %+v", res)
		}
	})

	t.Run("pi", func(t *testing.T) {
		p := NewStreamParser("pi")
		var deltas []string
		lines := []string{
			`{"type":"turn_start"}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Part 1 "}}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Part 2"}}`,
			`{"type":"message_end","message":{"role":"assistant","model":"pi-fast","content":[{"type":"text","text":"Part 1 Part 2"}],"usage":{"input":50,"output":25,"cost":{"total":0.002}}}}`,
		}
		for _, l := range lines {
			if d := p.FeedLine(l); d != "" {
				deltas = append(deltas, d)
			}
		}
		res := p.Finalize()
		if res.RawOutput != "Part 1 Part 2" || res.InputTokens != 50 || res.OutputTokens != 25 || res.CostUSD != 0.002 || res.ModelName != "pi-fast" {
			t.Fatalf("unexpected pi parsed: %+v", res)
		}
		if strings.Join(deltas, "") != "Part 1 Part 2" {
			t.Fatalf("unexpected pi deltas: %#v", deltas)
		}
	})

	t.Run("muse", func(t *testing.T) {
		p := NewStreamParser("muse")
		lines := []string{
			`{"payload_type":"run.output.delta","payload":{"kind":"run_output_delta","text":"Tests green"}}`,
			`{"payload_type":"run.usage","payload":{"kind":"run_usage","models":[{"model":"meta-opus","input_tokens":300,"cached_tokens":20,"output_tokens":80,"reasoning_tokens":10}]}}`,
			`{"payload_type":"run.terminal.completed","payload":{"kind":"run_terminal","terminal":"completed","text":"Tests green"}}`,
		}
		for _, l := range lines {
			p.FeedLine(l)
		}
		res := p.Finalize()
		if res.RawOutput != "Tests green" || res.InputTokens != 320 || res.OutputTokens != 90 || res.ModelName != "meta-opus" {
			t.Fatalf("unexpected muse parsed: %+v", res)
		}
	})

	t.Run("omp with yield output schema", func(t *testing.T) {
		p := NewStreamParser("omp")
		lines := []string{
			`{"type":"message_end","message":{"role":"assistant","model":"omp-sonnet","content":[{"type":"text","text":"Balance pass"}],"usage":{"input_tokens":75,"output_tokens":40}}}`,
			`{"type":"tool_execution_end","toolName":"yield","result":{"data":{"win_rate_min":0.45,"win_rate_max":0.55,"overflow":false}}}`,
		}
		for _, l := range lines {
			p.FeedLine(l)
		}
		res := p.Finalize()
		if res.RawOutput != "Balance pass" || res.InputTokens != 75 || res.OutputTokens != 40 {
			t.Fatalf("unexpected omp parsed: %+v", res)
		}
		if !strings.Contains(res.StructuredJSON, `"win_rate_min":0.45`) {
			t.Fatalf("expected structured yield JSON, got %q", res.StructuredJSON)
		}
	})

	t.Run("raw plain text fallback", func(t *testing.T) {
		p := NewStreamParser("claude")
		p.FeedLine("not json line 1")
		p.FeedLine("{bad json")
		res := p.Finalize()
		if res.RawOutput != "not json line 1\n{bad json" {
			t.Fatalf("expected raw plain line fallback, got %q", res.RawOutput)
		}
	})
}

func TestCLIRealSubprocessUnsetEnvAndHygiene(t *testing.T) {
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "work")
	if err := os.MkdirAll(filepath.Join(workDir, ".workmesh"), 0o755); err != nil {
		t.Fatal(err)
	}
	promptFile := filepath.Join(workDir, ".workmesh", "PROMPT.md")
	if err := os.WriteFile(promptFile, []byte("Implement TDD test"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctxFile := filepath.Join(workDir, ".workmesh", "context.json")
	if err := os.WriteFile(ctxFile, []byte(`{"room_id":"rm_test"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	fakeMuse := filepath.Join(tmp, "fake-muse")
	script := `#!/bin/sh
set -eu
echo "{\"payload_type\":\"run.output.delta\",\"payload\":{\"kind\":\"run_output_delta\",\"text\":\"ARGS=$* META=${META_API_KEY:-UNSET} CRM=${CRM_API_TOKEN:-UNSET} HMAC=${WORKMESH_HMAC_SECRET:-UNSET} MEWORK=${MEWORK_WEBHOOK_SECRET:-UNSET} JEV=${TYPESAFE_JEV_API_KEY:-UNSET} GEMINI=${GEMINI_API_KEY:-UNSET} GOOGLE=${GOOGLE_API_KEY:-UNSET} MELLO=${MELLO_API_KEY:-UNSET} CTX=${WORKMESH_CONTEXT_FILE:-UNSET} PATH=${PATH}\"}}"
echo '{"payload_type":"run.terminal.completed","payload":{"kind":"run_terminal","terminal":"completed"}}'
`
	if err := os.WriteFile(fakeMuse, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("META_API_KEY", "should-be-removed-by-unset-env")
	t.Setenv("CRM_API_TOKEN", "secret-crm")
	t.Setenv("WORKMESH_HMAC_SECRET", "secret-hmac")
	t.Setenv("MEWORK_WEBHOOK_SECRET", "secret-mework")
	t.Setenv("TYPESAFE_JEV_API_KEY", "secret-jev")
	t.Setenv("GEMINI_API_KEY", "secret-gemini")
	t.Setenv("GOOGLE_API_KEY", "secret-google")
	t.Setenv("MELLO_API_KEY", "secret-mello")

	selfBin := filepath.Join(tmp, "custom-self-dir", "workmesh")
	cli := NewCLIExecutor("muse", selfBin)

	res, err := cli.Execute(context.Background(), ExecutionRequest{
		AttemptID: "att_1",
		ProfileID: "muse_coder",
		WorkDir:   workDir,
		Prompt:    "ignored because prompt-file",
		Profile: config.ProfileConfig{
			Executor:   "muse",
			Binary:     fakeMuse,
			UnsetEnv:   []string{"META_API_KEY"},
			TimeoutSec: 15,
		},
	}, nil)
	if err != nil {
		t.Fatalf("CLIExecutor.Execute failed: %v (stderr=%s)", err, res.Stderr)
	}

	checks := []string{
		"META=UNSET",
		"CRM=UNSET",
		"HMAC=UNSET",
		"MEWORK=UNSET",
		"JEV=UNSET",
		"GEMINI=UNSET",
		"GOOGLE=UNSET",
		"MELLO=UNSET",
		"CTX=" + ctxFile,
		"--prompt-file .workmesh/PROMPT.md",
		filepath.Join(tmp, "custom-self-dir"),
	}
	for _, want := range checks {
		if !strings.Contains(res.RawOutput, want) {
			t.Fatalf("expected %q in child output, got %q", want, res.RawOutput)
		}
	}
}

func TestCLIProcessGroupCleanupTimeout(t *testing.T) {
	tmp := t.TempDir()
	sleeper := filepath.Join(tmp, "hang-cli")
	script := `#!/bin/sh
sleep 30 &
wait
`
	if err := os.WriteFile(sleeper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cli := NewCLIExecutor("pi", "")
	cli.gracePeriod = 150 * time.Millisecond

	start := time.Now()
	res, err := cli.Execute(context.Background(), ExecutionRequest{
		AttemptID: "att_timeout",
		ProfileID: "pi_fast",
		WorkDir:   tmp,
		Prompt:    "hang",
		Timeout:   150 * time.Millisecond,
		Profile: config.ProfileConfig{
			Executor: "pi",
			Binary:   sleeper,
		},
	}, nil)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if !res.TimedOut || res.ExitCode != 124 {
		t.Fatalf("expected TimedOut=true and ExitCode=124, got %+v", res)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("process group cleanup took too long: %s", elapsed)
	}
}

func TestFallbackChainMuseToOmpOn429(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	tmp := t.TempDir()
	skillsDir := filepath.Join(tmp, "skills")
	if err := os.MkdirAll(filepath.Join(skillsDir, "openspec-tdd-worker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillsDir, "openspec-tdd-worker", "SKILL.md"), []byte("# TDD Skill"), 0o644); err != nil {
		t.Fatal(err)
	}

	repoDir := filepath.Join(tmp, "repo")
	initTestGitRepo(t, repoDir, true)

	rm := &domain.Room{
		PlaybookID:    "spec-driven-code-factory",
		Title:         "Iss #1",
		Status:        domain.RoomRunning,
		WorkspaceMode: domain.WorkspaceGitWorktree,
		RepoPath:      repoDir,
		BaseBranch:    "main",
	}
	if err := st.CreateRoom(ctx, rm); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{
		RoomID:      rm.ID,
		TriggerKind: domain.TriggerInitialDAG,
		Status:      domain.RunRunning,
	}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	se := &domain.StageExecution{
		RunID:     run.ID,
		RoomID:    rm.ID,
		StageID:   "implement_tdd",
		StageKind: "sequential",
		RoleID:    "dotnet_dev",
		ActorID:   "act_sys_workmesh",
		Status:    domain.StageRunning,
	}
	if err := st.CreateStageExecution(ctx, se); err != nil {
		t.Fatal(err)
	}

	var spanCount atomic.Int32
	otlpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		spanCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer otlpSrv.Close()

	otlp := telemetry.NewClient(otlpSrv.URL)
	wsMgr := NewWorkspaceManager(filepath.Join(tmp, "data"), skillsDir)
	cfg := &config.Config{
		Port: 3090,
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{
				"muse_coder": {
					Executor:       "muse",
					Model:          "meta-sonnet",
					UnsetEnv:       []string{"META_API_KEY"},
					RetryOnSignals: []string{"429", "rate limit", "quota", "too many requests", "5-hour", "weekly limit", "timeout"},
					Fallback:       []string{"omp_coder"},
					Skills:         []string{"openspec-tdd-worker"},
				},
				"omp_coder": {
					Executor: "omp",
					Model:    "omp-sonnet",
					MaxTime:  "25m",
					Skills:   []string{"openspec-tdd-worker"},
				},
			},
		},
	}

	fc := NewFallbackChain(cfg, st, wsMgr, otlp)
	fc.RegisterExecutor(&stubRoleExecutor{
		typ: "muse",
		fn: func(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error) {
			return ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "muse",
				ExitCode:     1,
				Stderr:       "HTTP 429 Too Many Requests: 5-hour quota exceeded",
				ErrorMessage: "429 Too Many Requests",
			}, fmt.Errorf("429 Too Many Requests")
		},
	})
	fc.RegisterExecutor(&stubRoleExecutor{
		typ: "omp",
		fn: func(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error) {
			if onDelta != nil {
				onDelta("fallback succeeded")
			}
			return ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "omp",
				ModelName:    "omp-sonnet",
				ExitCode:     0,
				RawOutput:    "fallback succeeded",
				InputTokens:  111,
				OutputTokens: 44,
				CostUSD:      0.01,
			}, nil
		},
	})

	var events []domain.SSEEvent
	var evMu sync.Mutex
	res, err := fc.Execute(ctx, ChainRequest{
		Room:        *rm,
		RunID:       run.ID,
		StageExecID: se.ID,
		StageID:     "implement_tdd",
		RoleID:      "dotnet_dev",
		ProfileID:   "muse_coder",
		ChangeID:    "iss-1",
		Prompt:      "Implement feature",
		OnEvent: func(ev domain.SSEEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("FallbackChain.Execute failed: %v", err)
	}
	if res.ProfileID != "omp_coder" || res.Result.RawOutput != "fallback succeeded" {
		t.Fatalf("expected omp_coder win, got %+v", res)
	}

	attempts, err := st.ListAttempts(ctx, rm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 {
		t.Fatalf("expected 2 execution_attempts rows, got %d", len(attempts))
	}
	if attempts[0].ProfileID != "muse_coder" || attempts[0].Status != domain.AttemptFailed || !strings.Contains(attempts[0].FallbackReason, "429") {
		t.Fatalf("unexpected failed attempt 1: %+v", attempts[0])
	}
	if attempts[1].ProfileID != "omp_coder" || attempts[1].Status != domain.AttemptSucceeded {
		t.Fatalf("unexpected winning attempt 2: %+v", attempts[1])
	}

	foundFallbackSSE := false
	for _, ev := range events {
		if ev.Type == "attempt.fallback" {
			payload, _ := ev.Payload.(map[string]any)
			if payload["fromProfile"] == "muse_coder" && payload["toProfile"] == "omp_coder" {
				foundFallbackSSE = true
			}
		}
	}
	if !foundFallbackSSE {
		t.Fatalf("expected attempt.fallback SSE event, got %+v", events)
	}

	shutCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = otlp.Shutdown(shutCtx)
	if spanCount.Load() == 0 {
		t.Fatalf("expected OTLP spans emitted for attempts")
	}
}

func TestWorkspaceScratchRO(t *testing.T) {
	tmp := t.TempDir()
	skillsDir := filepath.Join(tmp, "skills")
	if err := os.MkdirAll(filepath.Join(skillsDir, "citation-discipline"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillsDir, "citation-discipline", "SKILL.md"), []byte("# Cite"), 0o644); err != nil {
		t.Fatal(err)
	}

	wm := NewWorkspaceManager(filepath.Join(tmp, "data"), skillsDir)
	ws, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room: domain.Room{
			ID:            "rm_deal1",
			WorkspaceMode: domain.WorkspaceScratchRO,
		},
		RunID:        "run_1",
		AttemptID:    "att_1",
		AttemptToken: "wm_tok",
		ServerURL:    "http://127.0.0.1:3090",
		Evidence: []domain.EvidenceItem{
			{EvKey: "ev:crm_deal", SourceKind: "crm_deal", Title: "Deal 1", ContentText: "Budget $50k"},
		},
		Inputs: map[string]string{"ba.md": "Notes"},
		Prompt: "Draft proposal",
		Skills: []string{"citation-discipline"},
	})
	if err != nil {
		t.Fatal(err)
	}

	evFile := filepath.Join(ws.EvidenceDir, "ev_crm_deal.md")
	info, err := os.Stat(evFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o444 {
		t.Fatalf("expected 0444 perm on evidence file, got %v", info.Mode().Perm())
	}
	if err := os.WriteFile(evFile, []byte("tamper"), 0o644); err == nil {
		t.Fatalf("expected write to 0444 evidence file to fail")
	}

	if _, err := os.Stat(filepath.Join(ws.WorkmeshDir, "skills", "citation-discipline", "SKILL.md")); err != nil {
		t.Fatalf("expected copied SKILL.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.InputsDir, "ba.md")); err != nil {
		t.Fatalf("expected input file: %v", err)
	}

	rawCtx, err := os.ReadFile(ws.ContextFile)
	if err != nil {
		t.Fatal(err)
	}
	var ctxObj AttemptContextFile
	if err := json.Unmarshal(rawCtx, &ctxObj); err != nil {
		t.Fatal(err)
	}
	if ctxObj.AttemptToken != "wm_tok" || len(ctxObj.ValidEvKeys) != 1 || ctxObj.ValidEvKeys[0] != "ev:crm_deal" {
		t.Fatalf("unexpected context.json: %+v", ctxObj)
	}

	if err := wm.WriteFinishRequested(ws.WorkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(ws.WorkmeshDir, "FINISH_REQUESTED")); err != nil {
		t.Fatalf("expected FINISH_REQUESTED file: %v", err)
	}
}

func TestWorkspaceGitWorktreeWorkmeshExcludedAndMerge(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "unborn-repo")
	// Repo with NO commits yet -> Prepare must auto-create initial commit!
	initTestGitRepo(t, repoDir, false)

	wm := NewWorkspaceManager(filepath.Join(tmp, "data"), "")
	ws, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room: domain.Room{
			ID:            "rm_code1",
			WorkspaceMode: domain.WorkspaceGitWorktree,
			RepoPath:      repoDir,
			BaseBranch:    "main",
		},
		RunID:     "run_1",
		AttemptID: "att_1",
		ChangeID:  "iss-2-progression",
		Prompt:    "Implement progression",
	})
	if err != nil {
		t.Fatalf("Prepare git_worktree failed: %v", err)
	}
	if ws.IsolatedGitMeta {
		t.Fatalf("expected linked git worktree, got isolatedGitMeta=true")
	}
	if ws.BranchName != "feat/iss-2-progression" {
		t.Fatalf("unexpected branchName %q", ws.BranchName)
	}

	// Verify .workmesh/ is excluded from git status and git add -A
	statusOut, err := runGit(context.Background(), ws.WorktreePath, "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(statusOut, ".workmesh") {
		t.Fatalf(".workmesh should be ignored by .git/info/exclude, got status:\n%s", statusOut)
	}

	if err := os.WriteFile(filepath.Join(ws.WorktreePath, "Hero.cs"), []byte("public class Hero {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(context.Background(), ws.WorktreePath, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(context.Background(), ws.WorktreePath, "commit", "-m", "feat: add Hero"); err != nil {
		t.Fatal(err)
	}

	treeFiles, err := runGit(context.Background(), ws.WorktreePath, "ls-tree", "-r", "--name-only", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(treeFiles, ".workmesh") {
		t.Fatalf(".workmesh leaked into git commit:\n%s", treeFiles)
	}
	if !strings.Contains(treeFiles, "Hero.cs") {
		t.Fatalf("expected Hero.cs in commit, got:\n%s", treeFiles)
	}

	sha, err := wm.MergeWorktree(context.Background(), repoDir, ws.WorktreePath, "main", ws.BranchName, false)
	if err != nil {
		t.Fatalf("MergeWorktree failed: %v", err)
	}
	if sha == "" || sha != wm.GetWorktreeHeadSHA(repoDir) {
		t.Fatalf("unexpected merged SHA %q vs HEAD %q", sha, wm.GetWorktreeHeadSHA(repoDir))
	}
	if _, err := os.Stat(filepath.Join(repoDir, "Hero.cs")); err != nil {
		t.Fatalf("expected Hero.cs on main after merge: %v", err)
	}
}

func TestWorkspaceIsolatedGitMetaFallbackAndMerge(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	initTestGitRepo(t, repoDir, true)

	wm := NewWorkspaceManager(filepath.Join(tmp, "data"), "")

	// Case 1: ForceIsolatedGitMeta = true
	ws, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room: domain.Room{
			ID:            "rm_iso",
			WorkspaceMode: domain.WorkspaceGitWorktree,
			RepoPath:      repoDir,
			BaseBranch:    "main",
		},
		AttemptID:            "att_iso",
		ChangeID:             "iss-iso-1",
		ForceIsolatedGitMeta: true,
		Prompt:               "Isolated change",
	})
	if err != nil {
		t.Fatalf("Prepare isolated failed: %v", err)
	}
	if !ws.IsolatedGitMeta {
		t.Fatalf("expected IsolatedGitMeta=true")
	}
	gitInfo, err := os.Stat(filepath.Join(ws.WorktreePath, ".git"))
	if err != nil || !gitInfo.IsDir() {
		t.Fatalf("expected independent .git directory in isolated clone, got err=%v", err)
	}
	if err := os.WriteFile(filepath.Join(ws.WorktreePath, "Isolated.cs"), []byte("class Isolated {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(context.Background(), ws.WorktreePath, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(context.Background(), ws.WorktreePath, "commit", "-m", "feat: isolated commit"); err != nil {
		t.Fatal(err)
	}
	sha, err := wm.MergeWorktree(context.Background(), repoDir, ws.WorktreePath, "main", ws.BranchName, true)
	if err != nil {
		t.Fatalf("MergeWorktree isolated failed: %v", err)
	}
	if sha == "" {
		t.Fatalf("expected non-empty merge sha")
	}
	if _, err := os.Stat(filepath.Join(repoDir, "Isolated.cs")); err != nil {
		t.Fatalf("expected Isolated.cs on main after isolated merge: %v", err)
	}

	// Case 2: Automatic fallback when `git worktree add` fails (branch already checked out in repoDir).
	if _, err := runGit(context.Background(), repoDir, "checkout", "-b", "feat/already-checked-out"); err != nil {
		t.Fatal(err)
	}
	wsAuto, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room: domain.Room{
			ID:            "rm_auto_iso",
			WorkspaceMode: domain.WorkspaceGitWorktree,
			RepoPath:      repoDir,
			BaseBranch:    "main",
			BranchName:    "feat/already-checked-out",
		},
		AttemptID: "att_auto_iso",
		ChangeID:  "already-checked-out",
	})
	if err != nil {
		t.Fatalf("Prepare auto isolated fallback failed: %v", err)
	}
	if !wsAuto.IsolatedGitMeta {
		t.Fatalf("expected automatic fallback to IsolatedGitMeta=true when git worktree add fails")
	}
}

func TestWorkspaceBareRepoCache(t *testing.T) {
	tmp := t.TempDir()
	remoteSrc := filepath.Join(tmp, "remote-src")
	initTestGitRepo(t, remoteSrc, true)

	dataDir := filepath.Join(tmp, "data")
	wm := NewWorkspaceManager(dataDir, "")
	ws, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room: domain.Room{
			ID:            "rm_remote",
			WorkspaceMode: domain.WorkspaceGitWorktree,
			BaseBranch:    "main",
		},
		AttemptID: "att_remote",
		ChangeID:  "iss-remote-1",
		RepoURL:   "file://" + remoteSrc,
		Prompt:    "work from remote bare cache",
	})
	if err != nil {
		t.Fatalf("Prepare remote bare cache failed: %v", err)
	}
	bareEntries, err := os.ReadDir(filepath.Join(dataDir, "bare-repos"))
	if err != nil || len(bareEntries) == 0 {
		t.Fatalf("expected bare repo cache under data/bare-repos, err=%v entries=%d", err, len(bareEntries))
	}
	if ws.BranchName != "feat/iss-remote-1" {
		t.Fatalf("unexpected branch %q", ws.BranchName)
	}
	if _, err := os.Stat(filepath.Join(ws.WorktreePath, "README.md")); err != nil {
		t.Fatalf("expected README.md checked out from bare repo cache: %v", err)
	}
}

func TestDirectApiExecutorOpenAIAndAnthropicSSERetry(t *testing.T) {
	t.Run("openai_compatible SSE", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/chat/completions" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"model\":\"deepseek-chat\",\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n")
			fmt.Fprint(w, "data: {\"model\":\"deepseek-chat\",\"choices\":[{\"delta\":{\"content\":\"DeepSeek\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":5}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srv.Close()

		t.Setenv("TEST_OAI_KEY", "k123")
		execImpl := NewDirectApiExecutor(srv.Client())
		var streamed strings.Builder
		res, err := execImpl.Execute(context.Background(), ExecutionRequest{
			ProfileID: "deepseek_flash",
			Prompt:    "hi",
			Profile: config.ProfileConfig{
				Executor:  "api",
				Provider:  "openai_compatible",
				BaseURL:   srv.URL + "/v1",
				APIKeyEnv: "TEST_OAI_KEY",
				Model:     "deepseek-chat",
			},
		}, func(d string) { streamed.WriteString(d) })
		if err != nil {
			t.Fatalf("DirectApiExecutor openai error: %v", err)
		}
		if res.RawOutput != "Hello DeepSeek" || streamed.String() != "Hello DeepSeek" || res.InputTokens != 12 || res.OutputTokens != 5 {
			t.Fatalf("unexpected openai result: %+v", res)
		}
	})

	t.Run("anthropic SSE duplicate message_start and premature close retry", func(t *testing.T) {
		var reqNum atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/messages" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			n := reqNum.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				// Premature close without message_stop
				fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet\",\"usage\":{\"input_tokens\":10}}}\n\n")
				fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Partial\"}}\n\n")
				return
			}
			// Request 2 includes duplicate message_start back-to-back AND complete message_stop
			fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet\",\"usage\":{\"input_tokens\":25}}}\n\n")
			fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet\",\"usage\":{\"input_tokens\":25}}}\n\n")
			fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Clean final\"}}\n\n")
			fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":9}}\n\n")
			fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		}))
		defer srv.Close()

		t.Setenv("TEST_ANT_KEY", "a123")
		execImpl := NewDirectApiExecutor(srv.Client())
		execImpl.RetryBackoff = 10 * time.Millisecond

		res, err := execImpl.Execute(context.Background(), ExecutionRequest{
			ProfileID: "claude_api",
			Prompt:    "hi",
			Profile: config.ProfileConfig{
				Executor:  "api",
				Provider:  "anthropic",
				BaseURL:   srv.URL,
				APIKeyEnv: "TEST_ANT_KEY",
				Model:     "claude-sonnet",
			},
		}, nil)
		if err != nil {
			t.Fatalf("expected anthropic stream retry to succeed, got %v", err)
		}
		if reqNum.Load() != 2 {
			t.Fatalf("expected 2 requests (1 retry), got %d", reqNum.Load())
		}
		if res.RawOutput != "Clean final" || res.InputTokens != 25 || res.OutputTokens != 9 {
			t.Fatalf("unexpected anthropic result: %+v", res)
		}
	})
}

func TestOutputExtractorHierarchy(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	rm := &domain.Room{PlaybookID: "project-deal-proposal", Title: "Deal", Status: domain.RoomRunning}
	if err := st.CreateRoom(ctx, rm); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{RoomID: rm.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunRunning}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	se := &domain.StageExecution{RunID: run.ID, RoomID: rm.ID, StageID: "draft", StageKind: "sequential", ActorID: "act_sys_workmesh", Status: domain.StageRunning}
	if err := st.CreateStageExecution(ctx, se); err != nil {
		t.Fatal(err)
	}

	tmp := t.TempDir()
	wmDir := filepath.Join(tmp, ".workmesh")
	if err := os.MkdirAll(wmDir, 0o755); err != nil {
		t.Fatal(err)
	}

	ext := NewOutputExtractor(st, nil)

	// 4. Flash JSON repair
	ext.SetRepairFunc(func(ctx context.Context, rawText, schemaHint string) (string, error) {
		return `{"summary":"repaired","score":0.9}`, nil
	})
	out4, err := ext.Extract(ctx, ExtractRequest{WorkDir: tmp, RawOutput: "{broken json"})
	if err != nil || out4.Source != "flash_repair" || !out4.Repaired || out4.Summary != "repaired" {
		t.Fatalf("expected flash_repair, got %+v (err=%v)", out4, err)
	}

	// 3. Last fenced JSON block
	rawFenced := "First:\n```json\n{\"summary\":\"first\"}\n```\nSecond:\n```json\n{\"summary\":\"last_wins\",\"ok\":true}\n```"
	out3, err := ext.Extract(ctx, ExtractRequest{WorkDir: tmp, RawOutput: rawFenced})
	if err != nil || out3.Source != "fenced_json" || out3.Summary != "last_wins" {
		t.Fatalf("expected fenced_json last block, got %+v (err=%v)", out3, err)
	}

	// 2. .workmesh/output.json beats fenced JSON
	if err := os.WriteFile(filepath.Join(wmDir, "output.json"), []byte(`{"summary":"from_output_json"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out2, err := ext.Extract(ctx, ExtractRequest{WorkDir: tmp, RawOutput: rawFenced})
	if err != nil || out2.Source != "output_json" || out2.Summary != "from_output_json" {
		t.Fatalf("expected output_json, got %+v (err=%v)", out2, err)
	}

	// 1. Durable `workmesh step` SQLite rows beat everything
	if err := st.AddMessage(ctx, &domain.RoomMessage{
		RoomID:      rm.ID,
		RunID:       run.ID,
		StageExecID: se.ID,
		ActorID:     "act_sys_workmesh",
		SummaryMD:   "from_step_cli",
		CreatedVia:  "step",
	}); err != nil {
		t.Fatal(err)
	}
	out1, err := ext.Extract(ctx, ExtractRequest{
		RoomID:      rm.ID,
		RunID:       run.ID,
		StageExecID: se.ID,
		WorkDir:     tmp,
		RawOutput:   rawFenced,
	})
	if err != nil || out1.Source != "workmesh_step" || !out1.HasStepWrites || out1.Summary != "from_step_cli" {
		t.Fatalf("expected workmesh_step, got %+v (err=%v)", out1, err)
	}
}

type stubRoleExecutor struct {
	typ string
	fn  func(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error)
}

func (s *stubRoleExecutor) Type() string { return s.typ }
func (s *stubRoleExecutor) Execute(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error) {
	return s.fn(ctx, req, onDelta)
}

func initTestGitRepo(t *testing.T, dir string, withCommit bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@local")
	if withCommit {
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Test\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", "README.md")
		run("commit", "-m", "init")
	}
}

func TestWorkspaceMaterializesSoulMemoryAndNativeSkills(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	sharedSkillsDir := filepath.Join(tmp, "shared-skills")
	roleSkillsDir := filepath.Join(tmp, "role-skills")

	_ = os.MkdirAll(filepath.Join(sharedSkillsDir, "citation-discipline"), 0o755)
	_ = os.WriteFile(filepath.Join(sharedSkillsDir, "citation-discipline", "SKILL.md"), []byte("# Shared Citation"), 0o644)
	_ = os.MkdirAll(filepath.Join(sharedSkillsDir, "override-me"), 0o755)
	_ = os.WriteFile(filepath.Join(sharedSkillsDir, "override-me", "SKILL.md"), []byte("# Shared Old"), 0o644)

	_ = os.MkdirAll(filepath.Join(roleSkillsDir, "override-me"), 0o755)
	_ = os.WriteFile(filepath.Join(roleSkillsDir, "override-me", "SKILL.md"), []byte("# Role Local Override"), 0o644)
	_ = os.MkdirAll(filepath.Join(roleSkillsDir, "role-only"), 0o755)
	_ = os.WriteFile(filepath.Join(roleSkillsDir, "role-only", "SKILL.md"), []byte("# Role Specific"), 0o644)

	wm := NewWorkspaceManager(dataDir, sharedSkillsDir)

	// 1. scratch_ro: mirrors SOUL.md, MEMORY.md, AGENTS.md, .workmesh/skills, .agents/skills, .claude/skills
	ws1, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room:               domain.Room{ID: "rm_soul_1", WorkspaceMode: domain.WorkspaceScratchRO},
		RunID:              "run_1",
		StageExecID:        "stx_1",
		StageID:            "discovery",
		RoleID:             "sa",
		RoleLabel:          "Solution Architect",
		RoleSoul:           "# Soul SA\nKeep scopes crisp.",
		RoleMemory:         "## Lessons\nPrefer Postgres.",
		ExecutorType:       "agy",
		AttemptID:          "att_1",
		Skills:             []string{"citation-discipline", "override-me"},
		RoleLocalSkillsDir: roleSkillsDir,
	})
	if err != nil {
		t.Fatalf("Prepare scratch_ro failed: %v", err)
	}
	for _, mustFile := range []string{
		filepath.Join(ws1.WorkDir, "SOUL.md"),
		filepath.Join(ws1.WorkDir, "MEMORY.md"),
		filepath.Join(ws1.WorkDir, "AGENTS.md"),
		filepath.Join(ws1.WorkDir, ".agents", "skills", "citation-discipline", "SKILL.md"),
		filepath.Join(ws1.WorkDir, ".claude", "skills", "role-only", "SKILL.md"),
		filepath.Join(ws1.WorkmeshDir, "SOUL.md"),
		filepath.Join(ws1.WorkmeshDir, "MEMORY.md"),
	} {
		if _, err := os.Stat(mustFile); err != nil {
			t.Fatalf("expected materialized file %s: %v", mustFile, err)
		}
	}
	overridden, _ := os.ReadFile(filepath.Join(ws1.WorkDir, ".agents", "skills", "override-me", "SKILL.md"))
	if string(overridden) != "# Role Local Override" {
		t.Fatalf("expected role-local skill to override shared skill, got %q", string(overridden))
	}

	// 2. git_worktree: respects tracked skills and excludes injected ones from git status
	repoDir := filepath.Join(tmp, "repo")
	initTestGitRepo(t, repoDir, true)
	trackedSkillDir := filepath.Join(repoDir, ".agents", "skills", "override-me")
	_ = os.MkdirAll(trackedSkillDir, 0o755)
	_ = os.WriteFile(filepath.Join(trackedSkillDir, "SKILL.md"), []byte("TRACKED REPO SKILL"), 0o644)
	cmdAdd := exec.Command("git", "-C", repoDir, "add", ".")
	if out, err := cmdAdd.CombinedOutput(); err != nil {
		t.Fatalf("git add tracked skill: %v\n%s", err, string(out))
	}
	cmdCommit := exec.Command("git", "-C", repoDir, "commit", "-m", "add tracked skill")
	if out, err := cmdCommit.CombinedOutput(); err != nil {
		t.Fatalf("git commit tracked skill: %v\n%s", err, string(out))
	}

	ws2, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room:               domain.Room{ID: "rm_wt_1", WorkspaceMode: domain.WorkspaceGitWorktree, RepoPath: repoDir, BaseBranch: "main"},
		RunID:              "run_2",
		StageExecID:        "stx_2",
		StageID:            "implement_tdd",
		RoleID:             "dotnet_dev",
		RoleSoul:           "# Dev Soul",
		RoleMemory:         "# Dev Memory",
		ExecutorType:       "claude",
		AttemptID:          "att_2",
		ChangeID:           "iss-99",
		Skills:             []string{"citation-discipline", "override-me"},
		RoleLocalSkillsDir: roleSkillsDir,
	})
	if err != nil {
		t.Fatalf("Prepare git_worktree failed: %v", err)
	}
	trackedBytes, _ := os.ReadFile(filepath.Join(ws2.WorkDir, ".agents", "skills", "override-me", "SKILL.md"))
	if string(trackedBytes) != "TRACKED REPO SKILL" {
		t.Fatalf("expected existing tracked skill in worktree NOT to be overwritten, got %q", string(trackedBytes))
	}
	if _, err := os.Stat(filepath.Join(ws2.WorkDir, ".claude", "skills", "citation-discipline", "SKILL.md")); err != nil {
		t.Fatalf("expected claude skill injected for claude runner: %v", err)
	}
	statusCmd := exec.Command("git", "-C", ws2.WorkDir, "status", "--porcelain")
	statusOut, err := statusCmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(statusOut)) != "" {
		t.Fatalf("expected clean git status after skill injection, err=%v out=%q", err, string(statusOut))
	}
}

func TestFallbackChainModelOverridePrimaryOnly(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	tmp := t.TempDir()
	wsMgr := NewWorkspaceManager(filepath.Join(tmp, "data"), filepath.Join(tmp, "skills"))
	cfg := &config.Config{
		Port: 3090,
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{
				"agy": {
					Executor:       "agy",
					Model:          "gemini-pro-orchestrator-neon",
					RetryOnSignals: []string{"429", "rate limit"},
					Fallback:       []string{"omp"},
				},
				"omp": {
					Executor: "omp",
					Model:    "omp-default",
				},
			},
		},
	}

	rm := &domain.Room{
		PlaybookID:    "project-deal-proposal",
		Title:         "Model Override Room",
		Status:        domain.RoomRunning,
		WorkspaceMode: domain.WorkspaceScratchRO,
	}
	if err := st.CreateRoom(ctx, rm); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{
		RoomID:      rm.ID,
		TriggerKind: domain.TriggerInitialDAG,
		Status:      domain.RunRunning,
	}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	se := &domain.StageExecution{
		RunID:     run.ID,
		RoomID:    rm.ID,
		StageID:   "discovery",
		StageKind: "sequential",
		RoleID:    "ba",
		ActorID:   "act_sys_workmesh",
		Status:    domain.StageRunning,
	}
	if err := st.CreateStageExecution(ctx, se); err != nil {
		t.Fatal(err)
	}
	se2 := &domain.StageExecution{
		RunID:     run.ID,
		RoomID:    rm.ID,
		StageID:   "discovery_fallback",
		StageKind: "sequential",
		RoleID:    "ba",
		ActorID:   "act_sys_workmesh",
		Status:    domain.StageRunning,
	}
	if err := st.CreateStageExecution(ctx, se2); err != nil {
		t.Fatal(err)
	}

	// Sub-case 1: primary succeeds -> receives ModelOverride without mutating runner default
	var seenAgyModel string
	fc1 := NewFallbackChain(cfg, st, wsMgr, nil)
	fc1.RegisterExecutor(&stubRoleExecutor{
		typ: "agy",
		fn: func(ctx context.Context, req ExecutionRequest, _ func(string)) (ExecutionResult, error) {
			seenAgyModel = req.Profile.Model
			return ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "agy",
				ModelName:    req.Profile.Model,
				ExitCode:     0,
				RawOutput:    "ok",
			}, nil
		},
	})
	res1, err := fc1.Execute(ctx, ChainRequest{
		Room:          *rm,
		RunID:         run.ID,
		StageExecID:   se.ID,
		StageID:       "discovery",
		RoleID:        "ba",
		ProfileID:     "agy",
		ModelOverride: "gemini-4-carbon-high",
		Prompt:        "hi",
	})
	if err != nil {
		t.Fatalf("primary model override execute failed: %v", err)
	}
	if seenAgyModel != "gemini-4-carbon-high" || res1.Attempt.ModelName != "gemini-4-carbon-high" {
		t.Fatalf("expected overridden model gemini-4-carbon-high, got seen=%q attempt=%q", seenAgyModel, res1.Attempt.ModelName)
	}
	if cfg.RuntimeProfiles.Profiles["agy"].Model != "gemini-pro-orchestrator-neon" {
		t.Fatalf("runner default model mutated: %q", cfg.RuntimeProfiles.Profiles["agy"].Model)
	}

	// Sub-case 2: primary returns 429 -> fallback runner receives its OWN default model, NOT primary override
	var seenAgyFailModel, seenOmpFallbackModel string
	fc2 := NewFallbackChain(cfg, st, wsMgr, nil)
	fc2.RegisterExecutor(&stubRoleExecutor{
		typ: "agy",
		fn: func(ctx context.Context, req ExecutionRequest, _ func(string)) (ExecutionResult, error) {
			seenAgyFailModel = req.Profile.Model
			return ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "agy",
				ModelName:    req.Profile.Model,
				ExitCode:     1,
				Stderr:       "429 rate limit",
				ErrorMessage: "429",
			}, fmt.Errorf("429 rate limit")
		},
	})
	fc2.RegisterExecutor(&stubRoleExecutor{
		typ: "omp",
		fn: func(ctx context.Context, req ExecutionRequest, _ func(string)) (ExecutionResult, error) {
			seenOmpFallbackModel = req.Profile.Model
			return ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "omp",
				ModelName:    req.Profile.Model,
				ExitCode:     0,
				RawOutput:    "omp recovered",
			}, nil
		},
	})
	res2, err := fc2.Execute(ctx, ChainRequest{
		Room:          *rm,
		RunID:         run.ID,
		StageExecID:   se2.ID,
		StageID:       "discovery_fallback",
		RoleID:        "ba",
		ProfileID:     "agy",
		ModelOverride: "gemini-4-carbon-high",
		Prompt:        "hi",
	})
	if err != nil {
		t.Fatalf("fallback execute failed: %v", err)
	}
	if seenAgyFailModel != "gemini-4-carbon-high" {
		t.Fatalf("expected primary attempt to use override, got %q", seenAgyFailModel)
	}
	if seenOmpFallbackModel != "omp-default" || res2.Attempt.ModelName != "omp-default" {
		t.Fatalf("expected fallback runner to keep its own default model omp-default, got seen=%q attempt=%q", seenOmpFallbackModel, res2.Attempt.ModelName)
	}
}

func TestWorkspaceMaterializesSharedContextAndRawInputs(t *testing.T) {
	tmp := t.TempDir()
	wm := NewWorkspaceManager(filepath.Join(tmp, "data"), filepath.Join(tmp, "skills"))
	scContent := "# Goal & Conventions\nBuild clean Go service\n\n# Agreed Decisions & Constraints\n- WAL mode\n"

	ws, err := wm.Prepare(context.Background(), WorkspacePrepOpts{
		Room: domain.Room{
			ID:            "rm_shared_ws",
			PlaybookID:    "code_review",
			Title:         "Shared Context WS",
			WorkspaceMode: domain.WorkspaceScratchRO,
		},
		AttemptID:       "att_sc_1",
		StageID:         "design",
		RoleID:          "architect",
		RoleLabel:       "Architect",
		SharedContextMD: scContent,
		Inputs: map[string]string{
			"raw/stage_discover.md": "# Raw discover output",
			"raw/gate_lint.txt":     "lint clean",
		},
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	if ws.SharedContextFile == "" {
		t.Fatalf("expected SharedContextFile populated")
	}
	rawWorkmesh, err := os.ReadFile(filepath.Join(ws.WorkmeshDir, "SHARED_CONTEXT.md"))
	if err != nil || string(rawWorkmesh) != scContent {
		t.Fatalf("expected .workmesh/SHARED_CONTEXT.md mismatch: err=%v got=%q", err, string(rawWorkmesh))
	}
	rawRoot, err := os.ReadFile(filepath.Join(ws.WorkDir, "SHARED_CONTEXT.md"))
	if err != nil || string(rawRoot) != scContent {
		t.Fatalf("expected scratch root SHARED_CONTEXT.md mismatch: err=%v got=%q", err, string(rawRoot))
	}
	agentsRaw, err := os.ReadFile(filepath.Join(ws.WorkDir, "AGENTS.md"))
	if err != nil || !strings.Contains(string(agentsRaw), "SHARED_CONTEXT.md") || !strings.Contains(string(agentsRaw), "inputs/raw/") {
		t.Fatalf("expected AGENTS.md to reference SHARED_CONTEXT.md and inputs/raw/: %q", string(agentsRaw))
	}
	ctxRaw, err := os.ReadFile(ws.ContextFile)
	if err != nil || !strings.Contains(string(ctxRaw), "shared_context_file") {
		t.Fatalf("expected context.json to include shared_context_file: %q", string(ctxRaw))
	}
	if _, err := os.Stat(filepath.Join(ws.InputsDir, "raw", "stage_discover.md")); err != nil {
		t.Fatalf("expected inputs/raw/stage_discover.md on disk: %v", err)
	}
}

func TestCLIExecutorStreamsToolEventsAndStderr(t *testing.T) {
	tmp := t.TempDir()
	fakeOmp := filepath.Join(tmp, "fake-omp")
	script := `#!/bin/sh
echo '{"type":"tool_execution_start","toolName":"bash","args":{"command":"go test ./..."}}'
echo 'stderr diagnostic line' >&2
echo '{"type":"tool_execution_end","toolName":"bash","isError":false}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"All green"}}'
echo '{"type":"message_end","message":{"role":"assistant","model":"omp-sonnet","content":[{"type":"text","text":"All green"}]}}'
`
	if err := os.WriteFile(fakeOmp, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var chunks []string
	cli := NewCLIExecutor("omp", "")
	res, err := cli.Execute(context.Background(), ExecutionRequest{
		AttemptID: "att_live_stdout",
		ProfileID: "omp_coder",
		WorkDir:   tmp,
		Prompt:    "run test",
		Profile: config.ProfileConfig{
			Executor:   "omp",
			Binary:     fakeOmp,
			TimeoutSec: 15,
		},
	}, func(delta string) {
		mu.Lock()
		chunks = append(chunks, delta)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("Execute failed: %v (stderr=%s)", err, res.Stderr)
	}
	if res.RawOutput != "All green" {
		t.Fatalf("expected clean RawOutput 'All green', got %q", res.RawOutput)
	}
	if !strings.Contains(res.Stderr, "stderr diagnostic line") {
		t.Fatalf("expected stderr capture, got %q", res.Stderr)
	}
	joined := strings.Join(chunks, "")
	for _, want := range []string{"[bash]", "go test ./...", "[stderr] stderr diagnostic line", "done", "All green"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in live stream chunks, got:\n%s", want, joined)
		}
	}
}

func TestFallbackChainParentDeadlineSkipsFallbackAndPersistsFinish(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer st.Close()
	bgCtx := context.Background()

	tmp := t.TempDir()
	skillsDir := filepath.Join(tmp, "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(tmp, "repo")
	initTestGitRepo(t, repoDir, true)

	rm := &domain.Room{
		PlaybookID:    "spec-driven-code-factory",
		Title:         "Parent Deadline",
		Status:        domain.RoomRunning,
		WorkspaceMode: domain.WorkspaceGitWorktree,
		RepoPath:      repoDir,
		BaseBranch:    "main",
	}
	if err := st.CreateRoom(bgCtx, rm); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{
		RoomID:      rm.ID,
		TriggerKind: domain.TriggerInitialDAG,
		Status:      domain.RunRunning,
	}
	if err := st.CreateRun(bgCtx, run); err != nil {
		t.Fatal(err)
	}
	se := &domain.StageExecution{
		RunID:     run.ID,
		RoomID:    rm.ID,
		StageID:   "implement_tdd",
		StageKind: "supervisor",
		RoleID:    "tech_architect",
		ActorID:   "act_sys_workmesh",
		Status:    domain.StageRunning,
	}
	if err := st.CreateStageExecution(bgCtx, se); err != nil {
		t.Fatal(err)
	}

	wsMgr := NewWorkspaceManager(filepath.Join(tmp, "data"), skillsDir)
	cfg := &config.Config{
		Port: 3090,
		RuntimeProfiles: config.RuntimeProfilesConfig{
			Profiles: map[string]config.ProfileConfig{
				"primary_cli": {
					Executor:       "agy",
					Model:          "gemini-test",
					RetryOnSignals: []string{"timeout"},
					Fallback:       []string{"backup_cli"},
				},
				"backup_cli": {
					Executor: "omp",
					Model:    "omp-test",
				},
			},
		},
	}

	var backupCalled atomic.Bool
	fc := NewFallbackChain(cfg, st, wsMgr, nil)
	fc.RegisterExecutor(&stubRoleExecutor{
		typ: "agy",
		fn: func(ctx context.Context, req ExecutionRequest, _ func(string)) (ExecutionResult, error) {
			<-ctx.Done()
			return ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "agy",
				ExitCode:     1,
				Stderr:       "timeout: cancelled by parent deadline",
				ErrorMessage: ctx.Err().Error(),
			}, ctx.Err()
		},
	})
	fc.RegisterExecutor(&stubRoleExecutor{
		typ: "omp",
		fn: func(ctx context.Context, req ExecutionRequest, _ func(string)) (ExecutionResult, error) {
			backupCalled.Store(true)
			return ExecutionResult{AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: "omp"}, nil
		},
	})

	parentCtx, cancel := context.WithTimeout(bgCtx, 120*time.Millisecond)
	defer cancel()

	res, err := fc.Execute(parentCtx, ChainRequest{
		Room:        *rm,
		RunID:       run.ID,
		StageExecID: se.ID,
		StageID:     "implement_tdd",
		RoleID:      "tech_architect",
		ProfileID:   "primary_cli",
		ChangeID:    "dl-1",
		Prompt:      "Design architecture",
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if backupCalled.Load() {
		t.Fatalf("expected parent deadline to skip fallback profile")
	}
	if len(res.AttemptHistory) != 1 || res.Attempt.Status != domain.AttemptTimedOut {
		t.Fatalf("expected 1 TIMED_OUT attempt, got count=%d status=%s", len(res.AttemptHistory), res.Attempt.Status)
	}

	persisted, err := st.ListAttempts(bgCtx, rm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 1 || persisted[0].Status != domain.AttemptTimedOut || persisted[0].FinishedAt == "" {
		t.Fatalf("expected TIMED_OUT persisted in SQLite with FinishedAt, got %+v", persisted)
	}
}
