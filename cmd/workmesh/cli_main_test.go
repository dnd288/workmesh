package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/server"
	"workmesh/internal/store"
)

func TestCLIValidateOpenSpec(t *testing.T) {
	tmp := t.TempDir()
	changeDir := filepath.Join(tmp, "openspec", "changes", "iss-2-progression")
	specsDir := filepath.Join(changeDir, "specs", "progression")
	if err := os.MkdirAll(specsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Missing files -> exit 1
	var out, errBuf bytes.Buffer
	code := runCLI([]string{"step", "validate-openspec", "--repo", tmp, "--change", "iss-2-progression"}, &out, &errBuf)
	if code == 0 {
		t.Fatalf("expected non-zero exit when openspec files missing")
	}

	// Write files WITHOUT ### [DECISION LOG] -> exit 1
	_ = os.WriteFile(filepath.Join(changeDir, "proposal.md"), []byte("# Proposal\nXP progression."), 0o644)
	_ = os.WriteFile(filepath.Join(changeDir, "tasks.md"), []byte("- [ ] Implement RealmCalculator"), 0o644)
	_ = os.WriteFile(filepath.Join(changeDir, "design.md"), []byte("# Design\nNo decision log yet."), 0o644)
	_ = os.WriteFile(filepath.Join(specsDir, "spec.md"), []byte("# Spec\nSHALL compute XP."), 0o644)

	out.Reset()
	errBuf.Reset()
	code = runCLI([]string{"step", "validate-openspec", "--repo", tmp, "--change", "iss-2-progression"}, &out, &errBuf)
	if code == 0 || !strings.Contains(errBuf.String(), "DECISION LOG") {
		t.Fatalf("expected failure for missing DECISION LOG, got code=%d stderr=%s", code, errBuf.String())
	}

	// Write design.md WITH ### [DECISION LOG] -> exit 0
	_ = os.WriteFile(filepath.Join(changeDir, "design.md"), []byte("# Design\n\n### [DECISION LOG]\n- XP base = 100.\n"), 0o644)
	out.Reset()
	errBuf.Reset()
	code = runCLI([]string{"step", "validate-openspec", "--repo", tmp, "--change", "iss-2-progression"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 on valid openspec, got code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "PASS") {
		t.Fatalf("expected PASS output, got %s", out.String())
	}

	// Empty specs/ -> exit 1
	_ = os.Remove(filepath.Join(specsDir, "spec.md"))
	out.Reset()
	errBuf.Reset()
	code = runCLI([]string{"step", "validate-openspec", "--repo", tmp, "--change", "iss-2-progression"}, &out, &errBuf)
	if code == 0 {
		t.Fatalf("expected exit 1 when specs/ is empty")
	}
}

func TestCLIAssertJSON(t *testing.T) {
	tmp := t.TempDir()
	kpiPath := filepath.Join(tmp, "kpi.json")
	_ = os.WriteFile(kpiPath, []byte(`{"win_rate_min": 0.44, "win_rate_max": 0.57, "overflow": false}`), 0o644)

	var out, errBuf bytes.Buffer
	code := runCLI([]string{
		"step", "assert-json",
		"--file", kpiPath,
		"--expr", "win_rate_min >= 0.38 && win_rate_max <= 0.62 && overflow == false",
	}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), `"ok":true`) {
		t.Fatalf("expected assert-json pass, got code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = runCLI([]string{
		"step", "assert-json",
		"--file", kpiPath,
		"--expr", "win_rate_min >= 0.50",
	}, &out, &errBuf)
	if code == 0 {
		t.Fatalf("expected assert-json fail exit 1, got 0")
	}
}

func TestCLIStepHTTPCommandsWithContextFile(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	room := domain.Room{ID: "rm_cli_1", PlaybookID: "project-deal-proposal", Title: "CLI Step Room", Status: domain.RoomRunning}
	_ = st.CreateRoom(ctx, &room)
	_ = st.UpsertEvidence(ctx, &domain.EvidenceItem{RoomID: room.ID, EvKey: "ev:crm_deal", SourceKind: "crm_deal", Title: "Deal", ContentText: "Budget $68k"})
	run := domain.Run{ID: "run_cli_1", RoomID: room.ID, TriggerKind: domain.TriggerInitialDAG, Status: domain.RunRunning}
	_ = st.CreateRun(ctx, &run)
	se := domain.StageExecution{ID: "stx_cli_1", RunID: run.ID, RoomID: room.ID, StageID: "review_and_fix", StageKind: "review_loop", RoleID: "reviewer", ActorID: "act_sys_workmesh", Status: domain.StageRunning}
	_ = st.CreateStageExecution(ctx, &se)

	rawTok := domain.NewSecretToken()
	ea := domain.ExecutionAttempt{
		ID: "att_cli_1", StageExecID: se.ID, RunID: run.ID, RoomID: room.ID, AttemptNumber: 1,
		ProfileID: "claude_reviewer", ExecutorType: "claude", ModelName: "sonnet",
		AttemptTokenHash: domain.SHA256Hex(rawTok), Status: domain.AttemptRunning,
	}
	_ = st.CreateAttempt(ctx, &ea)

	srv := server.NewServer(server.Deps{
		Config: &config.Config{Port: 0, Bind: "127.0.0.1", CRMMockMode: true},
		Store:  st,
	})
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	workDir := t.TempDir()
	ctxFilePath := filepath.Join(workDir, ".workmesh", "context.json")
	_ = os.MkdirAll(filepath.Dir(ctxFilePath), 0o755)
	ctxData, _ := json.Marshal(executor.AttemptContextFile{
		RoomID:       room.ID,
		RunID:        run.ID,
		StageExecID:  se.ID,
		AttemptID:    ea.ID,
		ServerURL:    httpSrv.URL,
		AttemptToken: rawTok,
		WorkDir:      workDir,
		ValidEvKeys:  []string{"ev:crm_deal"},
	})
	_ = os.WriteFile(ctxFilePath, ctxData, 0o644)
	t.Setenv("WORKMESH_CONTEXT_FILE", ctxFilePath)

	artFile := filepath.Join(workDir, "proposal.md")
	_ = os.WriteFile(artFile, []byte("# Proposal\nBacked by [ev:crm_deal]."), 0o644)

	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"step", "list-evidence"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "ev:crm_deal") {
		t.Fatalf("list-evidence failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"step", "write-artifact", "--key", "proposal", "--file", artFile, "--note", "Initial draft"}, &out, &errBuf); code != 0 {
		t.Fatalf("write-artifact failed: code=%d err=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"step", "add-finding", "--severity", "MUST_FIX", "--artifact", "proposal", "--evidence", "ev:crm_deal", "--title", "Missing SLA", "--critique", "Add SLA [ev:crm_deal]"}, &out, &errBuf); code != 0 {
		t.Fatalf("add-finding failed: code=%d err=%s", code, errBuf.String())
	}
	var findOut struct {
		Finding domain.DebateFinding `json:"finding"`
	}
	_ = json.Unmarshal(out.Bytes(), &findOut)
	if findOut.Finding.ID == "" {
		t.Fatalf("expected finding ID in output: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"step", "resolve-finding", "--id", findOut.Finding.ID, "--status", "FIXED", "--in-version", "2", "--note", "Added SLA"}, &out, &errBuf); code != 0 {
		t.Fatalf("resolve-finding failed: code=%d err=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"step", "post-message", "--summary", "Done reviewing @presales", "--mentions", "@presales"}, &out, &errBuf); code != 0 {
		t.Fatalf("post-message failed: code=%d err=%s", code, errBuf.String())
	}
}

func TestCLIStepSupervisorCommands(t *testing.T) {
	var sawDelegate, sawGate, sawSynth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok_sup" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/step/delegate"):
			sawDelegate = strings.Contains(string(body), `"coder"`) && strings.Contains(string(body), `"Write tests"`)
			_, _ = w.Write([]byte(`{"results":[{"role":"coder","status":"SUCCEEDED"}],"remainingDelegations":7}`))
		case strings.HasSuffix(r.URL.Path, "/step/run-gate"):
			sawGate = strings.Contains(string(body), `"go test ./..."`)
			_, _ = w.Write([]byte(`{"passed":true,"exitCode":0,"remainingDelegations":6}`))
		case strings.HasSuffix(r.URL.Path, "/step/synthesize"):
			sawSynth = strings.Contains(string(body), `"solution_report"`) && strings.Contains(string(body), `"hitl":true`)
			_, _ = w.Write([]byte(`{"synthesized":true,"hitl":true,"version":1}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("WORKMESH_SERVER_URL", srv.URL)
	t.Setenv("WORKMESH_ROOM_ID", "rm_sup")
	t.Setenv("WORKMESH_ATTEMPT_TOKEN", "tok_sup")
	t.Setenv("WORKMESH_ATTEMPT_ID", "att_sup")

	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"step", "delegate", "--role", "coder", "--task", "Write tests"}, &out, &errBuf); code != 0 || !sawDelegate {
		t.Fatalf("step delegate failed: code=%d saw=%v err=%s", code, sawDelegate, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"step", "run-gate", "--cmd", "go test ./..."}, &out, &errBuf); code != 0 || !sawGate {
		t.Fatalf("step run-gate failed: code=%d saw=%v err=%s", code, sawGate, errBuf.String())
	}

	sumFile := filepath.Join(t.TempDir(), "report.md")
	_ = os.WriteFile(sumFile, []byte("# Solution\nAll green."), 0o644)
	out.Reset()
	errBuf.Reset()
	if code := runCLI([]string{"step", "synthesize", "--summary", "All done", "--artifact", "solution_report", "--file", sumFile, "--hitl"}, &out, &errBuf); code != 0 || !sawSynth {
		t.Fatalf("step synthesize failed: code=%d saw=%v err=%s", code, sawSynth, errBuf.String())
	}
}

func TestCLIMergeWorktreeStandardAndIsolated(t *testing.T) {
	initRepo := func(t *testing.T) string {
		t.Helper()
		r := t.TempDir()
		run := func(args ...string) {
			cmd := exec.Command("git", append([]string{"-C", r}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, string(out))
			}
		}
		run("init", "-b", "main")
		run("config", "user.name", "Test")
		run("config", "user.email", "test@workmesh.local")
		_ = os.WriteFile(filepath.Join(r, "README.md"), []byte("# Base\n"), 0o644)
		run("add", ".")
		run("commit", "-m", "init")
		return r
	}

	for _, isolated := range []bool{false, true} {
		name := "standard"
		if isolated {
			name = "isolated"
		}
		t.Run(name, func(t *testing.T) {
			repo := initRepo(t)
			wm := executor.NewWorkspaceManager(t.TempDir(), "")
			ws, err := wm.Prepare(context.Background(), executor.WorkspacePrepOpts{
				Room: domain.Room{
					ID:            "rm_mw_" + name,
					WorkspaceMode: domain.WorkspaceGitWorktree,
					RepoPath:      repo,
					BaseBranch:    "main",
				},
				AttemptID:            "att_1",
				ChangeID:             "iss-9-" + name,
				ForceIsolatedGitMeta: isolated,
			})
			if err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(ws.WorktreePath, "Work.cs"), []byte("class Work {}\n"), 0o644)

			t.Setenv("WORKMESH_CONTEXT_FILE", ws.ContextFile)
			var out, errBuf bytes.Buffer
			args := []string{"step", "merge-worktree", "--repo", repo, "--change", "iss-9-" + name}
			if isolated {
				args = append(args, "--isolated")
			}
			if code := runCLI(args, &out, &errBuf); code != 0 {
				t.Fatalf("merge-worktree (%s) failed: code=%d err=%s", name, code, errBuf.String())
			}
			if _, err := os.Stat(filepath.Join(repo, "Work.cs")); err != nil {
				t.Fatalf("expected Work.cs merged into main (%s): %v", name, err)
			}
		})
	}
}

func TestCLIValidateDoctorExportAndVersion(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := runCLI([]string{"--version"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "workmesh ") {
		t.Fatalf("--version failed: code=%d out=%s", code, out.String())
	}

	root := filepath.Join("..", "..")
	out.Reset()
	errBuf.Reset()
	code := runCLI([]string{
		"validate",
		"--profiles", filepath.Join(root, "configs", "runtime-profiles.yaml"),
		"--playbooks", filepath.Join(root, "playbooks"),
		"--skills", filepath.Join(root, "skills"),
	}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "playbook(s) successfully.") || !strings.Contains(out.String(), "project-deal-proposal") {
		t.Fatalf("validate failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	dbPath := filepath.Join(t.TempDir(), "cli-test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_ = st.CreateRoom(ctx, &domain.Room{ID: "rm_exp", PlaybookID: "project-deal-proposal", Title: "Export Room", Status: domain.RoomApproved})
	_ = st.CreateRun(ctx, &domain.Run{ID: "run_exp", RoomID: "rm_exp", TriggerKind: domain.TriggerInitialDAG, Status: domain.RunCompleted})
	_ = st.SaveArtifactNextVersion(ctx, &domain.Artifact{
		RoomID: "rm_exp", RunID: "run_exp", ArtifactKey: "proposal", Title: "Proposal",
		ContentMD: "# Final Proposal\n\n## Scope\n\nApproved.", ProducedByActor: "act_sys_workmesh",
	})
	_ = st.Close()

	// Doctor
	out.Reset()
	errBuf.Reset()
	code = runCLI([]string{
		"doctor",
		"--db", dbPath,
		"--profiles", filepath.Join(root, "configs", "runtime-profiles.yaml"),
		"--playbooks", filepath.Join(root, "playbooks"),
		"--skills", filepath.Join(root, "skills"),
	}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "5 loaded") || !strings.Contains(out.String(), "validated") {
		t.Fatalf("doctor failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	// Export DOCX
	docxOut := filepath.Join(t.TempDir(), "proposal.docx")
	out.Reset()
	errBuf.Reset()
	code = runCLI([]string{
		"export", "--db", dbPath, "--room", "rm_exp", "--artifact", "proposal", "--format", "docx", "--out", docxOut,
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("export docx failed: code=%d err=%s", code, errBuf.String())
	}
	rawDocx, err := os.ReadFile(docxOut)
	if err != nil {
		t.Fatal(err)
	}
	if _, zerr := zip.NewReader(bytes.NewReader(rawDocx), int64(len(rawDocx))); zerr != nil {
		t.Fatalf("exported docx not valid zip: %v", zerr)
	}
}

func TestCLISetupPlainDryRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	in := strings.NewReader("\n\n\nn\n")
	code := runSetupWithIO([]string{"--plain", "--dry-run", "--root", root}, in, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), "[1/4]") || !strings.Contains(out.String(), "[4/4]") || !strings.Contains(out.String(), "Đã hủy") {
		t.Fatalf("unexpected setup TUI output:\n%s", out.String())
	}

	// Verify --yes --harnesses agy,universal installs cleanly into temp HOME
	out.Reset()
	errBuf.Reset()
	code = runSetupWithIO([]string{"--yes", "--harnesses", "agy,universal", "--sync-runners=false", "--root", root}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 on --yes install, got %d stderr=%s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini", "config", "mcp_config.json")); err != nil {
		t.Fatalf("expected agy mcp_config.json created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "workmesh-run", "SKILL.md")); err != nil {
		t.Fatalf("expected universal workmesh-run skill installed: %v", err)
	}
}
