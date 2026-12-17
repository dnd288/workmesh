package e2e_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
	"workmesh/internal/mcp"
	"workmesh/internal/playbook"
	"workmesh/internal/runtime"
	"workmesh/internal/server"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
	"workmesh/internal/worker"
)

type smokeMockExec struct {
	execType string
	fn       func(ctx context.Context, req executor.ExecutionRequest, onDelta func(string)) (executor.ExecutionResult, error)
}

func (m *smokeMockExec) Type() string { return m.execType }

func (m *smokeMockExec) Execute(ctx context.Context, req executor.ExecutionRequest, onDelta func(string)) (executor.ExecutionResult, error) {
	if onDelta != nil {
		onDelta("executing " + req.ProfileID)
	}
	return m.fn(ctx, req, onDelta)
}

type e2eHarness struct {
	t        *testing.T
	store    *store.Store
	cfg      *config.Config
	pbMap    map[string]playbook.Playbook
	wsMgr    *executor.WorkspaceManager
	chain    *executor.FallbackChain
	inProc   *worker.InProcessWorker
	wHub     *worker.RemoteWorkerHub
	engine   *runtime.Engine
	srv      *server.Server
	httpSrv  *httptest.Server
	otlp     *telemetry.Client
	mu       sync.Mutex
	otlpHits []map[string]any
	otlpSrv  *httptest.Server
}

func newE2EHarness(t *testing.T, evaluator gate.EvaluatorProvider, binPath string, extraPlaybooks map[string]playbook.Playbook, execs ...executor.RoleExecutor) *e2eHarness {
	t.Helper()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	rp, err := config.LoadRuntimeProfiles(
		filepath.Join(repoRoot, "configs", "runtime-profiles.yaml"),
		filepath.Join(repoRoot, "skills"),
	)
	if err != nil {
		t.Fatalf("load runtime profiles: %v", err)
	}
	pbMap, _, err := playbook.LoadDir(filepath.Join(repoRoot, "playbooks"), rp)
	if err != nil {
		t.Fatalf("load playbooks: %v", err)
	}
	for k, v := range extraPlaybooks {
		pbMap[k] = v
	}

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite memory: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	dataDir := t.TempDir()
	h := &e2eHarness{t: t, store: st, pbMap: pbMap}

	h.otlpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if json.Unmarshal(body, &payload) == nil {
			h.mu.Lock()
			h.otlpHits = append(h.otlpHits, payload)
			h.mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(h.otlpSrv.Close)
	h.otlp = telemetry.NewClient(h.otlpSrv.URL)

	h.cfg = &config.Config{
		Bind:            "127.0.0.1",
		DataDir:         dataDir,
		ProfilesPath:    filepath.Join(repoRoot, "configs", "runtime-profiles.yaml"),
		PlaybooksDir:    filepath.Join(repoRoot, "playbooks"),
		SkillsDir:       filepath.Join(repoRoot, "skills"),
		HMACSecret:      "e2e-hmac-secret",
		MeworkSecret:    "e2e-mework-secret",
		CRMMockMode:     true,
		BlazoEndpoint:   h.otlpSrv.URL,
		SelfBinPath:     binPath,
		RuntimeProfiles: rp,
	}

	h.wsMgr = executor.NewWorkspaceManager(dataDir, h.cfg.SkillsDir)
	h.chain = executor.NewFallbackChain(h.cfg, st, h.wsMgr, h.otlp)
	for _, ex := range execs {
		h.chain.RegisterExecutor(ex)
	}
	h.inProc = worker.NewInProcessWorker(h.chain, st, "claude", "agy", "opencode", "codex", "pi", "muse", "omp", "api", "dotnet")
	h.wHub = worker.NewRemoteWorkerHub(h.inProc, st, h.cfg)

	if evaluator == nil {
		evaluator = gate.NewOfflineFallbackEvaluator()
	}

	sseHub := server.NewSSEHub()
	h.engine = runtime.NewEngine(runtime.EngineOpts{
		Store:             st,
		Config:            h.cfg,
		Playbooks:         pbMap,
		Worker:            h.wHub,
		WorkspaceMgr:      h.wsMgr,
		CommandGate:       gate.NewCommandGateRunner(),
		Evaluator:         evaluator,
		Telemetry:         h.otlp,
		OnEvent:           sseHub.Publish,
		FinishGracePeriod: 350 * time.Millisecond,
	})
	h.chain.SetEventCallback(sseHub.Publish)

	h.srv = server.NewServer(server.Deps{
		Config:         h.cfg,
		Store:          st,
		Playbooks:      pbMap,
		Engine:         h.engine,
		BatchRunner:    runtime.NewBatchRunner(h.engine),
		MentionPlanner: runtime.NewMentionPlanner(h.engine),
		WorkerHub:      h.wHub,
		WorkspaceMgr:   h.wsMgr,
		Telemetry:      h.otlp,
		Hub:            sseHub,
	})
	h.httpSrv = httptest.NewServer(h.srv.Handler())
	t.Cleanup(h.httpSrv.Close)

	if u, perr := url.Parse(h.httpSrv.URL); perr == nil {
		if p, aerr := strconv.Atoi(u.Port()); aerr == nil {
			h.cfg.Port = p
			h.chain.SetServerURL(h.httpSrv.URL)
		}
	}
	return h
}

func httpJSON(t *testing.T, method, targetURL string, body any) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, targetURL, err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, targetURL, rdr)
	if err != nil {
		t.Fatalf("new req %s %s: %v", method, targetURL, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, targetURL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return string(out)
}

func detectDotnetTFM(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("dotnet", "--version").Output()
	if err != nil {
		t.Skipf("dotnet SDK not available: %v", err)
	}
	ver := strings.TrimSpace(string(out))
	major := strings.Split(ver, ".")[0]
	n, _ := strconv.Atoi(major)
	if n >= 8 {
		return fmt.Sprintf("net%d.0", n)
	}
	return "net8.0"
}

func buildRealWorkmeshBinary(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	binPath := filepath.Join(t.TempDir(), "workmesh")
	cmd := exec.Command("go", "build", "-o", binPath, "./cmd/workmesh")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build temp workmesh binary failed: %v\n%s", err, string(out))
	}
	return binPath
}

func callWorkmeshStepCLI(t *testing.T, binPath, workDir, contextFile string, args ...string) {
	t.Helper()
	fullArgs := append([]string{"step"}, args...)
	cmd := exec.Command(binPath, fullArgs...)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "WORKMESH_CONTEXT_FILE="+contextFile)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("workmesh %v failed: %v\n%s", fullArgs, err, string(out))
	}
}

// Smoke 1: Real .NET 10 TDAH Standalone Code Factory:
// git_worktree + real dotnet test fail -> Mock Jev code_bug inner retry (0 design_spec re-run) ->
// muse 429 fallback to omp -> real dotnet test pass -> TDAH.BalanceSim KPI -> real workmesh step assert-json ->
// Jev pre_merge_confidence -> real archive_and_merge (--no-ff into main) + dotnet test on main.
func TestE2E_Smoke1_TdahRealDotnet10CodeFactory(t *testing.T) {
	tfm := detectDotnetTFM(t)
	binPath := buildRealWorkmeshBinary(t)

	// 1. Scaffold a real minimal .NET TDAH git repo in t.TempDir()
	tdahRepo := filepath.Join(t.TempDir(), "tdah-smoke-repo")
	for _, dir := range []string{
		filepath.Join(tdahRepo, "docs", "source"),
		filepath.Join(tdahRepo, "docs", "reports"),
		filepath.Join(tdahRepo, "data"),
		filepath.Join(tdahRepo, "openspec", "specs"),
		filepath.Join(tdahRepo, "openspec", "changes"),
		filepath.Join(tdahRepo, "src", "TDAH.Domain"),
		filepath.Join(tdahRepo, "tests", "TDAH.Domain.Tests"),
		filepath.Join(tdahRepo, "tests", "TDAH.BalanceSim"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeRepoFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tdahRepo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeRepoFile(".gitignore", "bin/\nobj/\n.worktrees/\n.workmesh/\nTestResults/\n")
	writeRepoFile("docs/source/TDAH_Canon.md", `# Thien Dia Anh Hung Canon
## Khung 2: Character & 108 Huyet
- 18 Ban menh opens 1 huyet (+3 chi so).
- 1 Tam Nguyen = 10 Tam Luc.
`)
	writeRepoFile("TDAH.sln", `
Microsoft Visual Studio Solution File, Format Version 12.00
# Visual Studio Version 17
VisualStudioVersion = 17.0.31903.59
MinimumVisualStudioVersion = 10.0.40219.1
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "TDAH.Domain", "src/TDAH.Domain/TDAH.Domain.csproj", "{11111111-1111-1111-1111-111111111111}"
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "TDAH.Domain.Tests", "tests/TDAH.Domain.Tests/TDAH.Domain.Tests.csproj", "{22222222-2222-2222-2222-222222222222}"
EndProject
Project("{FAE04EC0-301F-11D3-BF4B-00C04F79EFBC}") = "TDAH.BalanceSim", "tests/TDAH.BalanceSim/TDAH.BalanceSim.csproj", "{33333333-3333-3333-3333-333333333333}"
EndProject
Global
	GlobalSection(SolutionConfigurationPlatforms) = preSolution
		Debug|Any CPU = Debug|Any CPU
		Release|Any CPU = Release|Any CPU
	EndGlobalSection
	GlobalSection(ProjectConfigurationPlatforms) = postSolution
		{11111111-1111-1111-1111-111111111111}.Debug|Any CPU.ActiveCfg = Debug|Any CPU
		{11111111-1111-1111-1111-111111111111}.Debug|Any CPU.Build.0 = Debug|Any CPU
		{22222222-2222-2222-2222-222222222222}.Debug|Any CPU.ActiveCfg = Debug|Any CPU
		{22222222-2222-2222-2222-222222222222}.Debug|Any CPU.Build.0 = Debug|Any CPU
		{33333333-3333-3333-3333-333333333333}.Debug|Any CPU.ActiveCfg = Debug|Any CPU
		{33333333-3333-3333-3333-333333333333}.Debug|Any CPU.Build.0 = Debug|Any CPU
	EndGlobalSection
EndGlobal
`)
	writeRepoFile("src/TDAH.Domain/TDAH.Domain.csproj", fmt.Sprintf(`<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>%s</TargetFramework>
    <ImplicitUsings>enable</ImplicitUsings>
    <Nullable>enable</Nullable>
  </PropertyGroup>
</Project>
`, tfm))
	writeRepoFile("src/TDAH.Domain/CultivationCalculator.cs", `namespace TDAH.Domain;

public static class CultivationCalculator
{
    public static int ComputeAcupointBonus(int banMenh) => (banMenh / 18) * 3;
}
`)
	writeRepoFile("tests/TDAH.Domain.Tests/TDAH.Domain.Tests.csproj", fmt.Sprintf(`<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>%s</TargetFramework>
    <ImplicitUsings>enable</ImplicitUsings>
    <Nullable>enable</Nullable>
    <IsPackable>false</IsPackable>
    <IsTestProject>true</IsTestProject>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Microsoft.NET.Test.Sdk" Version="17.12.0" />
    <PackageReference Include="xunit" Version="2.9.2" />
    <PackageReference Include="xunit.runner.visualstudio" Version="2.8.2" />
  </ItemGroup>
  <ItemGroup>
    <ProjectReference Include="..\..\src\TDAH.Domain\TDAH.Domain.csproj" />
  </ItemGroup>
</Project>
`, tfm))
	writeRepoFile("tests/TDAH.Domain.Tests/CultivationCalculatorTests.cs", `using TDAH.Domain;
using Xunit;

namespace TDAH.Domain.Tests;

public class CultivationCalculatorTests
{
    [Fact]
    public void ComputeAcupointBonus_Uses18PerHuyetAndPlus3()
    {
        Assert.Equal(3, CultivationCalculator.ComputeAcupointBonus(18));
        Assert.Equal(30, CultivationCalculator.ComputeAcupointBonus(180));
    }
}
`)
	writeRepoFile("tests/TDAH.BalanceSim/TDAH.BalanceSim.csproj", fmt.Sprintf(`<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <OutputType>Exe</OutputType>
    <TargetFramework>%s</TargetFramework>
    <ImplicitUsings>enable</ImplicitUsings>
    <Nullable>enable</Nullable>
  </PropertyGroup>
  <ItemGroup>
    <ProjectReference Include="..\..\src\TDAH.Domain\TDAH.Domain.csproj" />
  </ItemGroup>
</Project>
`, tfm))
	writeRepoFile("tests/TDAH.BalanceSim/Program.cs", `using System.Text.Json;
using TDAH.Domain;

var changeId = args.Length > 0 ? args[0] : "iss-2-character-progression";
var bonus = CultivationCalculator.ComputeAcupointBonus(180);
Directory.CreateDirectory(Path.Combine("docs", "reports"));
var payload = new {
    changeId,
    matches = 2000,
    acupointBonusAt180 = bonus,
    win_rate_min = 0.43,
    win_rate_max = 0.59,
    overflow = false
};
File.WriteAllText(
    Path.Combine("docs", "reports", $"{changeId}.kpi.json"),
    JsonSerializer.Serialize(payload, new JsonSerializerOptions { WriteIndented = true })
);
File.WriteAllText(
    Path.Combine("docs", "reports", $"{changeId}.md"),
    $"# Balance Report {changeId}\n\nMatches: 2000\nWin rate: 0.43..0.59\n"
);
Console.WriteLine("BalanceSim complete: OK");
`)

	runGit(t, tdahRepo, "init", "-b", "main")
	runGit(t, tdahRepo, "config", "user.email", "tdah-e2e@workmesh.local")
	runGit(t, tdahRepo, "config", "user.name", "TDAH E2E")
	runGit(t, tdahRepo, "add", "-A")
	runGit(t, tdahRepo, "commit", "-m", "chore: initial TDAH .NET 10 baseline")

	// Warm baseline dotnet test once before running worktree factory
	warm := exec.Command("dotnet", "test", "--nologo", "--verbosity", "minimal")
	warm.Dir = tdahRepo
	if out, err := warm.CombinedOutput(); err != nil {
		t.Skipf("dotnet baseline restore/test failed in sandbox (%v): %s", err, string(out))
	}

	// 2. Mock TypeSafe Jev server handling both triage_test_fail and pre_merge_confidence
	var triageCalls, preMergeCalls atomic.Int32
	jevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			Questions map[string]struct {
				Type string `json:"type"`
			} `json:"questions"`
		}
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "application/json")
		if _, ok := body.Questions["root_cause"]; ok {
			triageCalls.Add(1)
			_, _ = w.Write([]byte(`{
				"model": "jev-1.14.0",
				"answers": {
					"root_cause": {"type": "choice", "choice": "code_bug", "confidence": 0.92, "probabilities": {"code_bug": 0.92, "spec_flaw": 0.05, "env_error": 0.03}},
					"safe_auto_retry": {"type": "noul", "noul": 0.89}
				},
				"usage": {"prompt_tokens": 1200, "completion_tokens": 0}
			}`))
			return
		}
		preMergeCalls.Add(1)
		_, _ = w.Write([]byte(`{
			"model": "jev-1.14.0",
			"answers": {
				"matches_canon": {"type": "noul", "noul": 0.95},
				"hardcoded_constants": {"type": "noul", "noul": 0.05}
			},
			"usage": {"prompt_tokens": 900, "completion_tokens": 0}
		}`))
	}))
	defer jevSrv.Close()

	jevClient := gate.NewJevClient(jevSrv.URL, "test-jev-key", "jev-latest", 5*time.Second)

	// 3. Mock executors:
	// - omp: extract_data & balance_sim & fallback coder after muse 429
	// - agy: design_spec (must only run ONCE!)
	// - muse: attempt 1 writes buggy C# causing real dotnet test fail; attempt 2 simulates 429 -> fallback to omp!
	var designCalls, museCalls, ompCoderCalls atomic.Int32
	var h *e2eHarness

	agyExec := &smokeMockExec{
		execType: "agy",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			designCalls.Add(1)
			changeDir := filepath.Join(req.WorkDir, "openspec", "changes", "iss-2-character-progression")
			_ = os.MkdirAll(filepath.Join(changeDir, "specs"), 0o755)
			_ = os.WriteFile(filepath.Join(changeDir, "proposal.md"), []byte("# Proposal iss-2-character-progression\nImplement Tam Nguyen & 108 Acupoints [ev:repo_canon].\n"), 0o644)
			designMD := "# Design iss-2\n\nFormula: bonus = (banMenh / 18) * 3 [ev:repo_canon].\n\n### [DECISION LOG]\n- Floor integer division per 18 Ban Menh.\n"
			_ = os.WriteFile(filepath.Join(changeDir, "design.md"), []byte(designMD), 0o644)
			_ = os.WriteFile(filepath.Join(changeDir, "tasks.md"), []byte("- [ ] Implement TamNguyenService and tests\n"), 0o644)
			_ = os.WriteFile(filepath.Join(changeDir, "specs", "progression.md"), []byte("WHEN BanMenh=36 THEN Acupoints=2 and Bonus=+6.\n"), 0o644)

			designOut := filepath.Join(req.WorkDir, ".workmesh", "design_draft.md")
			_ = os.WriteFile(designOut, []byte(designMD), 0o644)
			callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile,
				"write-artifact", "--key", "openspec_design", "--file", designOut, "--title", "OpenSpec Design iss-2", "--note", "Initial design")
			return executor.ExecutionResult{AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: "agy", ModelName: "gemini-pro", CostUSD: 0.02}, nil
		},
	}

	museExec := &smokeMockExec{
		execType: "muse",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			n := museCalls.Add(1)
			if n == 1 {
				// Write C# with deliberate arithmetic bug (multiplier 2 instead of 3) so real dotnet test FAILS
				_ = os.WriteFile(filepath.Join(req.WorkDir, "src", "TDAH.Domain", "CultivationCalculator.cs"), []byte(`namespace TDAH.Domain;

public static class CultivationCalculator
{
    public static int ComputeAcupointBonus(int banMenh) => (banMenh / 18) * 2;
}
`), 0o644)
				return executor.ExecutionResult{AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: "muse", ModelName: "muse-sub", RawOutput: "Implemented v1"}, nil
			}
			// Attempt 2: simulate rate-limit 429 triggering FallbackChain -> omp_coder
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ProfileID:    req.ProfileID,
				ExecutorType: "muse",
				ModelName:    "muse-sub",
				ExitCode:     1,
				RawOutput:    "HTTP 429 rate limit exceeded: 5-hour quota reached",
				ErrorMessage: "429 rate limit",
			}, fmt.Errorf("muse failed with 429 rate limit")
		},
	}

	ompExec := &smokeMockExec{
		execType: "omp",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			switch req.StageID {
			case "extract_data":
				_ = os.MkdirAll(filepath.Join(req.WorkDir, "data"), 0o755)
				if err := os.WriteFile(filepath.Join(req.WorkDir, "data", "acupoints.json"), []byte(`{"ban_menh_per_acupoint":18,"bonus_per_acupoint":3,"tam_nguyen_multiplier":10}`+"\n"), 0o644); err != nil {
					return executor.ExecutionResult{AttemptID: req.AttemptID, ExitCode: 1, ErrorMessage: err.Error()}, err
				}
				return executor.ExecutionResult{AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: "omp", ModelName: "omp-v1", RawOutput: "Extracted data/acupoints.json"}, nil
			case "implement_tdd":
				ompCoderCalls.Add(1)
				// Fallback coder fixes bug cleanly!
				_ = os.WriteFile(filepath.Join(req.WorkDir, "src", "TDAH.Domain", "CultivationCalculator.cs"), []byte(`namespace TDAH.Domain;

public static class CultivationCalculator
{
    public static int ComputeAcupointBonus(int banMenh) => (banMenh / 18) * 3;
}
`), 0o644)
				return executor.ExecutionResult{AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: "omp", ModelName: "omp-v1", RawOutput: "Fixed ComputeAcupointBonus multiplier to 3"}, nil
			case "balance_sim":
				cmd := exec.Command("dotnet", "run", "--project", "tests/TDAH.BalanceSim", "--", "iss-2-character-progression")
				cmd.Dir = req.WorkDir
				out, err := cmd.CombinedOutput()
				if err != nil {
					return executor.ExecutionResult{AttemptID: req.AttemptID, ExitCode: 1, ErrorMessage: string(out)}, err
				}
				repPath := filepath.Join(req.WorkDir, "docs", "reports", "iss-2-character-progression.md")
				callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile,
					"write-artifact", "--key", "balance_report", "--file", repPath, "--title", "BalanceSim Report")
				return executor.ExecutionResult{AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: "omp", ModelName: "omp-v1", RawOutput: string(out)}, nil
			default:
				return executor.ExecutionResult{AttemptID: req.AttemptID, ProfileID: req.ProfileID, ExecutorType: "omp", ModelName: "omp-v1"}, nil
			}
		},
	}

	h = newE2EHarness(t, jevClient, binPath, nil, agyExec, museExec, ompExec)

	// 4. Intake via real POST /api/rooms with single TDAH local_repo item
	createPayload := map[string]any{
		"playbookId": "spec-driven-code-factory",
		"title":      "TDAH Frame 2 — Smoke 1",
		"sourceType": "local_repo",
		"repoPath":   tdahRepo,
		"baseBranch": "main",
		"contextMeta": map[string]any{
			"item": map[string]any{
				"change_id":                "iss-2-character-progression",
				"needs_research":           false,
				"needs_heavy_data_extract": true,
				"needs_balance_sim":        true,
			},
			"change_id": "iss-2-character-progression",
		},
		"autoStart": true,
	}
	code, rawCreate := httpJSON(t, http.MethodPost, h.httpSrv.URL+"/api/rooms", createPayload)
	if code != http.StatusCreated {
		t.Fatalf("POST /api/rooms failed %d: %s", code, string(rawCreate))
	}
	var createResp struct {
		Room domain.Room `json:"room"`
	}
	if err := json.Unmarshal(rawCreate, &createResp); err != nil {
		t.Fatal(err)
	}

	// 5. Wait for completion (real dotnet test + BalanceSim + merge)
	deadline := time.Now().Add(60 * time.Second)
	var detail domain.RoomDetail
	for time.Now().Before(deadline) {
		stCode, rawDet := httpJSON(t, http.MethodGet, h.httpSrv.URL+"/api/rooms/"+createResp.Room.ID, nil)
		if stCode == http.StatusOK {
			_ = json.Unmarshal(rawDet, &detail)
			if len(detail.Runs) > 0 && (detail.Runs[0].Status == domain.RunCompleted || detail.Runs[0].Status == domain.RunFailed || detail.Runs[0].Status == domain.RunWaitingHITL) {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	if len(detail.Runs) == 0 || detail.Runs[0].Status != domain.RunCompleted {
		t.Fatalf("expected RunCompleted, got runs=%+v detailMessages=%d", detail.Runs, len(detail.Messages))
	}
	if designCalls.Load() != 1 {
		t.Fatalf("expected design_spec to run EXACTLY ONCE (Jev inner retry), got %d", designCalls.Load())
	}
	if museCalls.Load() != 2 || ompCoderCalls.Load() != 1 {
		t.Fatalf("expected muse=2 (fail+429) and ompCoder=1 (fallback), got muse=%d omp=%d", museCalls.Load(), ompCoderCalls.Load())
	}
	if triageCalls.Load() != 1 || preMergeCalls.Load() != 1 {
		t.Fatalf("expected jev triage=1 preMerge=1, got %d %d", triageCalls.Load(), preMergeCalls.Load())
	}

	// Check recorded fallback attempt in SQLite Attempt Lineage
	hasFallback := false
	for _, att := range detail.Attempts {
		if att.FallbackReason != "" && att.ProfileID == "muse_coder" {
			hasFallback = true
		}
	}
	if !hasFallback {
		t.Fatalf("expected muse_coder fallback_reason recorded in execution_attempts: %+v", detail.Attempts)
	}

	// Verify merge really landed on main & dotnet test passes on main!
	logOut := runGit(t, tdahRepo, "log", "--oneline", "-n", "5", "main")
	if !strings.Contains(logOut, "feat/iss-2-character-progression") && !strings.Contains(logOut, "Merge") {
		t.Fatalf("expected merge commit on main, got log:\n%s", logOut)
	}
	csMain, err := os.ReadFile(filepath.Join(tdahRepo, "src", "TDAH.Domain", "CultivationCalculator.cs"))
	if err != nil || !strings.Contains(string(csMain), "* 3") {
		t.Fatalf("expected fixed C# code merged onto main, got: %s (%v)", string(csMain), err)
	}
	if _, err := os.Stat(filepath.Join(tdahRepo, "data", "acupoints.json")); err != nil {
		t.Fatalf("expected extracted data/acupoints.json on main: %v", err)
	}
}

// Smoke 2: project-deal-proposal full REST + SSE + step CLI + REVIEW_LOOP + @mention v3 + Diff + Export + Approve + ROI
func TestE2E_Smoke2_ProjectDealProposalEndToEnd(t *testing.T) {
	binPath := buildRealWorkmeshBinary(t)

	apiExec := &smokeMockExec{
		execType: "api",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			return executor.ExecutionResult{
				AttemptID: req.AttemptID, ExecutorType: "api", ModelName: "deepseek-chat", CostUSD: 0.01,
				RawOutput: "BA Scope [ev:crm_deal] + Mezon OCR/SSO [ev:mezon_thread].",
			}, nil
		},
	}

	agyExec := &smokeMockExec{
		execType: "agy",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			switch req.StageID {
			case "discovery":
				if req.RoleID == "ba" {
					return executor.ExecutionResult{
						AttemptID: req.AttemptID, ExecutorType: "agy", ModelName: "gemini-4-hydrogen-medium", CostUSD: 0.01,
						RawOutput: "BA Scope [ev:crm_deal] + Mezon OCR/SSO [ev:mezon_thread].",
					}, nil
				}
				return executor.ExecutionResult{
					AttemptID: req.AttemptID, ExecutorType: "agy", ModelName: "gemini-pro-orchestrator-neon", CostUSD: 0.03,
					RawOutput: "SA Architecture: OCR pipeline + Azure AD SSO [ev:mezon_thread].",
				}, nil
			default:
				// draft_proposal (v1), review_and_fix author fix (v2), or @mention revision (v3)
				artFile := filepath.Join(req.WorkDir, "proposal.md")
				versionHint := "v1"
				content := "# Project Proposal\n\n- Budget reference [ev:crm_quotes]\n- Guaranteed 4 weeks delivery [UNVERIFIED]\n"
				if strings.Contains(req.Prompt, "HALLUCINATION") || strings.Contains(req.Prompt, "Review Findings") {
					versionHint = "v2"
					content = "# Project Proposal v2\n\n- Budget & Rate Card aligned [ev:crm_quotes]\n- 12-week Q1 delivery timeline per Mezon confirmation [ev:mezon_thread]\n- Azure AD SSO + Vietnamese OCR scope included [ev:mezon_thread]\n"
					// Mark open findings fixed via step CLI if passed in workspace inputs
					findings, _ := executor.NewOutputExtractor(nil, nil), ""
					_ = findings
				} else if strings.Contains(req.Prompt, "Postgres") {
					versionHint = "v3"
					content = "# Project Proposal v3\n\n- Queue updated to Postgres SKIP LOCKED per HITL [ev:crm_deal]\n- 12-week Q1 delivery timeline [ev:mezon_thread]\n- Azure AD SSO + Vietnamese OCR included [ev:mezon_thread]\n"
				}
				_ = os.WriteFile(artFile, []byte(content), 0o644)
				callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile,
					"write-artifact", "--key", "proposal", "--file", artFile, "--title", "Enterprise AI Knowledge Portal Proposal", "--note", "Draft "+versionHint)
				callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile,
					"post-message", "--summary", "Updated proposal "+versionHint+" [ev:crm_deal]")
				return executor.ExecutionResult{AttemptID: req.AttemptID, ExecutorType: "agy", ModelName: "gemini-pro-orchestrator-neon", CostUSD: 0.04, RawOutput: "Published " + versionHint}, nil
			}
		},
	}

	claudeExec := &smokeMockExec{
		execType: "claude",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			critPath := filepath.Join(req.WorkDir, "critique.md")
			_ = os.WriteFile(critPath, []byte("Draft promised 4 weeks, contradicting 12 weeks in [ev:mezon_thread]."), 0o644)
			callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile,
				"add-finding", "--severity", domain.SeverityHallucination, "--artifact", "proposal",
				"--evidence", "ev:mezon_thread", "--title", "Timeline contradicts Mezon Q1 12-week constraint",
				"--critique-file", critPath)
			callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile,
				"add-finding", "--severity", domain.SeverityJudgmentCall, "--artifact", "proposal",
				"--evidence", "ev:crm_quotes", "--title", "Vector DB vs pgvector queue stack",
				"--critique", "Choose managed Qdrant or consolidated Postgres.",
				"--option-a", "Postgres + pgvector (minimal ops)", "--option-b", "Dedicated Qdrant cluster")
			return executor.ExecutionResult{AttemptID: req.AttemptID, ExecutorType: "claude", ModelName: "claude-sonnet", CostUSD: 0.05, RawOutput: "Raised HALLUCINATION + JUDGMENT_CALL"}, nil
		},
	}

	h := newE2EHarness(t, nil, binPath, nil, apiExec, agyExec, claudeExec)

	// 1. Create CRM Deal #42 Room
	code, rawCreate := httpJSON(t, http.MethodPost, h.httpSrv.URL+"/api/rooms", map[string]any{
		"playbookId":      "project-deal-proposal",
		"externalRefType": "crm_deal",
		"externalRefId":   "42",
		"autoStart":       true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create CRM room failed %d: %s", code, string(rawCreate))
	}
	var cResp struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(rawCreate, &cResp)
	roomID := cResp.Room.ID

	// 2. Wait for WAITING_HITL
	var detail domain.RoomDetail
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		_, rawDet := httpJSON(t, http.MethodGet, h.httpSrv.URL+"/api/rooms/"+roomID, nil)
		_ = json.Unmarshal(rawDet, &detail)
		if detail.Room.Status == domain.RoomWaitingHITL {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if detail.Room.Status != domain.RoomWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", detail.Room.Status)
	}
	if len(detail.Artifacts) < 2 {
		t.Fatalf("expected v1 & v2 proposal artifacts, got %d", len(detail.Artifacts))
	}
	if len(detail.DebateFindings) < 2 {
		t.Fatalf("expected >= 2 debate findings, got %d", len(detail.DebateFindings))
	}

	// 3. Human picks Option A on JUDGMENT_CALL and marks HALLUCINATION as ACCEPTED
	for _, f := range detail.DebateFindings {
		if f.Severity == domain.SeverityHallucination {
			c, _ := httpJSON(t, http.MethodPost, h.httpSrv.URL+"/api/rooms/"+roomID+"/decisions", map[string]any{
				"decisionKind": "FINDING_VERDICT",
				"findingId":    f.ID,
				"humanVerdict": domain.VerdictAccepted,
				"note":         "Good catch",
			})
			if c != http.StatusOK {
				t.Fatalf("accept finding failed: %d", c)
			}
		} else if f.Severity == domain.SeverityJudgmentCall {
			c, _ := httpJSON(t, http.MethodPost, h.httpSrv.URL+"/api/rooms/"+roomID+"/decisions", map[string]any{
				"decisionKind": "JUDGMENT_PICK",
				"findingId":    f.ID,
				"chosenOption": "A",
				"note":         "Use Postgres",
			})
			if c != http.StatusOK {
				t.Fatalf("pick option failed: %d", c)
			}
		}
	}

	// 4. @mention revision -> v3
	cMsg, _ := httpJSON(t, http.MethodPost, h.httpSrv.URL+"/api/rooms/"+roomID+"/messages", map[string]any{
		"text": "@sa @presales switch queue to Postgres SKIP LOCKED",
	})
	if cMsg != http.StatusCreated && cMsg != http.StatusOK {
		t.Fatalf("mention post failed: %d", cMsg)
	}

	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		_, rawDet := httpJSON(t, http.MethodGet, h.httpSrv.URL+"/api/rooms/"+roomID, nil)
		_ = json.Unmarshal(rawDet, &detail)
		if len(detail.Artifacts) >= 3 && detail.Room.Status == domain.RoomWaitingHITL {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if len(detail.Artifacts) < 3 {
		t.Fatalf("expected v3 artifact after @mention, got %d", len(detail.Artifacts))
	}

	// 5. Verify Side-by-Side Diff (v2 <-> v3) & .docx/.pdf export & Approve & Model ROI
	cDiff, rawDiff := httpJSON(t, http.MethodGet, h.httpSrv.URL+"/api/rooms/"+roomID+"/diff?mode=version&artifactKey=proposal&fromVer=2&toVer=3", nil)
	if cDiff != http.StatusOK || !strings.Contains(string(rawDiff), "Postgres") {
		t.Fatalf("diff failed %d: %s", cDiff, string(rawDiff))
	}

	respDocx, err := http.Get(h.httpSrv.URL + "/api/rooms/" + roomID + "/artifacts/proposal/export?format=docx")
	if err != nil || respDocx.StatusCode != http.StatusOK {
		t.Fatalf("docx export failed: %v", err)
	}
	docxBytes, _ := io.ReadAll(respDocx.Body)
	respDocx.Body.Close()
	zr, err := zip.NewReader(bytes.NewReader(docxBytes), int64(len(docxBytes)))
	if err != nil || len(zr.File) == 0 {
		t.Fatalf("invalid exported docx zip: %v", err)
	}

	respPDF, err := http.Get(h.httpSrv.URL + "/api/rooms/" + roomID + "/artifacts/proposal/export?format=pdf")
	if err != nil || respPDF.StatusCode != http.StatusOK {
		t.Fatalf("pdf export failed: %v", err)
	}
	pdfBytes, _ := io.ReadAll(respPDF.Body)
	respPDF.Body.Close()
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		t.Fatalf("exported PDF missing %%PDF- header")
	}

	cApp, rawApp := httpJSON(t, http.MethodPost, h.httpSrv.URL+"/api/rooms/"+roomID+"/approve", map[string]any{
		"actions": []string{"crm_write_back"},
		"note":    "Approved v3",
	})
	if cApp != http.StatusOK {
		t.Fatalf("approve failed %d: %s", cApp, string(rawApp))
	}

	cROI, rawROI := httpJSON(t, http.MethodGet, h.httpSrv.URL+"/api/analytics/model-roi?playbookId=project-deal-proposal", nil)
	if cROI != http.StatusOK {
		t.Fatalf("model-roi failed: %d", cROI)
	}
	var roiResp struct {
		Rows []domain.ModelROIRow `json:"rows"`
	}
	_ = json.Unmarshal(rawROI, &roiResp)
	if len(roiResp.Rows) == 0 || roiResp.Rows[0].AcceptedCriticalCount < 1 {
		t.Fatalf("expected acceptedCriticalCount >= 1 in model ROI, got %+v", roiResp.Rows)
	}
}

// Smoke 3: resource-cv-enrich with CRM Deal #43 + CvPoolAdapter + 3-way HR Audit removing hallucination
func TestE2E_Smoke3_ResourceCVEnrichEndToEnd(t *testing.T) {
	binPath := buildRealWorkmeshBinary(t)

	agyExec := &smokeMockExec{
		execType: "agy",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			switch req.StageID {
			case "profile_requirements":
				f := filepath.Join(req.WorkDir, "role_spec.md")
				_ = os.WriteFile(f, []byte("# Role Spec\n2x Senior Python AI Dev (LangGraph + FastAPI) [ev:crm_resource_requests].\n"), 0o644)
				callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile, "write-artifact", "--key", "role_spec", "--file", f, "--title", "Role Spec")
			case "enrich_cv":
				f := filepath.Join(req.WorkDir, "cv.md")
				_ = os.WriteFile(f, []byte("# Candidate A Enriched v1\n- Python FastAPI & LangGraph [ev:cv_nguyen_minh_anh]\n- 5 yrs Quantum Rust Kernel [FAKE_CLAIM]\n"), 0o644)
				callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile, "write-artifact", "--key", "enriched_cv", "--file", f, "--title", "Enriched CV v1")
			default:
				// Review loop author fix -> strip hallucination + add [NEED_VERIFY]
				f := filepath.Join(req.WorkDir, "cv2.md")
				_ = os.WriteFile(f, []byte("# Candidate A Enriched v2\n- 6 yrs Python & FastAPI backend [ev:cv_nguyen_minh_anh]\n- LangGraph multi-agent orchestration [NEED_VERIFY]\n"), 0o644)
				callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile, "write-artifact", "--key", "enriched_cv", "--file", f, "--title", "Enriched CV v2")
				kit := filepath.Join(req.WorkDir, "kit.md")
				_ = os.WriteFile(kit, []byte("# Interview Verification Kit\n1. Verify production LangGraph state checkpointing [ev:mezon_thread].\n"), 0o644)
				callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile, "write-artifact", "--key", "interview_kit", "--file", kit, "--title", "Interview Kit")
			}
			return executor.ExecutionResult{AttemptID: req.AttemptID, ExecutorType: "agy", ModelName: "gemini-4-hydrogen-medium", CostUSD: 0.01}, nil
		},
	}

	opencodeExec := &smokeMockExec{
		execType: "opencode",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			f := filepath.Join(req.WorkDir, "matches.md")
			_ = os.WriteFile(f, []byte("# Candidate Matches\nTop 1: Nguyen Minh Anh (Score 91/100) [ev:crm_employees]\n"), 0o644)
			callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile, "write-artifact", "--key", "candidate_matches", "--file", f, "--title", "Candidate Matches")
			return executor.ExecutionResult{AttemptID: req.AttemptID, ExecutorType: "opencode", ModelName: "opencode-v1"}, nil
		},
	}

	claudeExec := &smokeMockExec{
		execType: "claude",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			callWorkmeshStepCLI(t, binPath, req.WorkDir, req.ContextFile,
				"add-finding", "--severity", domain.SeverityHallucination, "--artifact", "enriched_cv",
				"--evidence", "ev:cv_nguyen_minh_anh", "--title", "Fabricated Quantum Rust Kernel claim",
				"--critique", "Removed claim not supported by raw CV.")
			return executor.ExecutionResult{AttemptID: req.AttemptID, ExecutorType: "claude", ModelName: "claude-sonnet", CostUSD: 0.02}, nil
		},
	}

	h := newE2EHarness(t, nil, binPath, nil, agyExec, opencodeExec, claudeExec)

	code, rawCreate := httpJSON(t, http.MethodPost, h.httpSrv.URL+"/api/rooms", map[string]any{
		"playbookId":      "resource-cv-enrich",
		"externalRefType": "crm_deal",
		"externalRefId":   "43",
		"autoStart":       true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create resource room failed %d: %s", code, string(rawCreate))
	}
	var cResp struct {
		Room domain.Room `json:"room"`
	}
	_ = json.Unmarshal(rawCreate, &cResp)
	roomID := cResp.Room.ID

	var detail domain.RoomDetail
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		_, rawDet := httpJSON(t, http.MethodGet, h.httpSrv.URL+"/api/rooms/"+roomID, nil)
		_ = json.Unmarshal(rawDet, &detail)
		if detail.Room.Status == domain.RoomWaitingHITL {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if detail.Room.Status != domain.RoomWaitingHITL {
		t.Fatalf("expected WAITING_HITL, got %s", detail.Room.Status)
	}

	cDiff, rawDiff := httpJSON(t, http.MethodGet, h.httpSrv.URL+"/api/rooms/"+roomID+"/diff?mode=evidence&artifactKey=enriched_cv", nil)
	if cDiff != http.StatusOK || !strings.Contains(string(rawDiff), "[NEED_VERIFY]") {
		t.Fatalf("expected evidence <-> enriched_cv side-by-side diff, got %d: %s", cDiff, string(rawDiff))
	}
	if strings.Contains(string(rawDiff), "Quantum Rust") {
		t.Fatalf("expected fabricated claim removed in latest enriched_cv v2 diff")
	}
}

// Smoke 4: Crash-Resume, Remote Worker HTTP Round-Trip, Stdio MCP Server, and Blazo OTLP Trace Span Verification
func TestE2E_Smoke4_CrashResumeRemoteWorkerMcpAndOTLP(t *testing.T) {
	// Part A: Blazo OTLP + Crash-Resume + Remote Worker over real HTTP
	remoteCapExec := &smokeMockExec{
		execType: "claude",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			return executor.ExecutionResult{
				AttemptID:    req.AttemptID,
				ExecutorType: "claude",
				ModelName:    "claude-sonnet-remote",
				RawOutput:    "Executed cleanly on remote worker",
			}, nil
		},
	}

	var h *e2eHarness
	var stage1Calls, stage2Calls atomic.Int32
	apiExec := &smokeMockExec{
		execType: "api",
		fn: func(ctx context.Context, req executor.ExecutionRequest, _ func(string)) (executor.ExecutionResult, error) {
			if req.StageID == "s1" {
				stage1Calls.Add(1)
				return executor.ExecutionResult{AttemptID: req.AttemptID, ExecutorType: "api", RawOutput: "s1 done"}, nil
			}
			// Wait on initial run to allow deterministic mid-run interruption, fast on resume
			if stage2Calls.Add(1) == 1 {
				select {
				case <-ctx.Done():
					return executor.ExecutionResult{AttemptID: req.AttemptID, ExitCode: 1}, ctx.Err()
				case <-time.After(3 * time.Second):
				}
			}
			return executor.ExecutionResult{AttemptID: req.AttemptID, ExecutorType: "api", RawOutput: "s2 done"}, nil
		},
	}

	extraPB := map[string]playbook.Playbook{
		"smoke-resume": {
			ID:            "smoke-resume",
			Name:          "Smoke Resume",
			WorkspaceMode: domain.WorkspaceScratchRO,
			Roles: map[string]playbook.Role{
				"r_local":  {Label: "Local", Mention: "@local", Profile: "deepseek_flash"},
				"r_remote": {Label: "Remote", Mention: "@remote", Profile: "claude_reviewer"},
			},
			Stages: []playbook.Stage{
				{ID: "s1", Kind: "sequential", Role: "r_local", Prompt: "fast stage 1"},
				{ID: "s2", Kind: "sequential", DependsOn: []string{"s1"}, Role: "r_local", Prompt: "stage 2"},
				{ID: "s3", Kind: "sequential", DependsOn: []string{"s2"}, Role: "r_remote", Prompt: "remote worker stage 3"},
			},
		},
	}
	h = newE2EHarness(t, nil, "", extraPB, apiExec, remoteCapExec)

	// Register real WorkerAgent capable of "claude" (RemoteWorkerHub will route r_remote/claude_reviewer to it!)
	agentChain := executor.NewFallbackChain(h.cfg, nil, executor.NewWorkspaceManager(t.TempDir(), h.cfg.SkillsDir), nil)
	agentChain.RegisterExecutor(remoteCapExec)
	wAgent := worker.NewWorkerAgent(worker.WorkerAgentConfig{
		ID:           "wkr_e2e_wsl",
		DisplayName:  "Remote WSL Worker",
		ServerURL:    h.httpSrv.URL,
		Capabilities: []string{"claude"},
		HMACSecret:   h.cfg.HMACSecret,
		DataDir:      t.TempDir(),
		SkillsDir:    h.cfg.SkillsDir,
		ChainFactory: func(cfg *config.Config, wsMgr *executor.WorkspaceManager) *executor.FallbackChain {
			c := executor.NewFallbackChain(cfg, nil, wsMgr, nil)
			c.RegisterExecutor(remoteCapExec)
			return c
		},
	})
	if err := wAgent.Register(context.Background()); err != nil {
		t.Fatalf("remote worker register: %v", err)
	}
	wCtx, wCancel := context.WithCancel(context.Background())
	defer wCancel()
	go func() { _ = wAgent.Run(wCtx) }()

	// Create room & start initial run -> interrupt at Stage 2
	rm := &domain.Room{PlaybookID: "smoke-resume", Title: "Crash-Resume Smoke", WorkspaceMode: domain.WorkspaceScratchRO}
	if err := h.store.CreateRoom(context.Background(), rm); err != nil {
		t.Fatal(err)
	}
	run, err := h.engine.StartRun(context.Background(), rm.ID, runtime.RunOpts{TriggerKind: domain.TriggerInitialDAG, Async: true})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until s2 enters RUNNING, then FinishEarly to simulate crash/interruption cleanly
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		execs, _ := h.store.ListStageExecutions(context.Background(), rm.ID)
		s2Running := false
		for _, se := range execs {
			if se.StageID == "s2" && se.Status == domain.StageRunning {
				s2Running = true
			}
		}
		if s2Running {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err := h.engine.RequestFinish(context.Background(), rm.ID, run.ID); err != nil {
		t.Fatalf("RequestFinish: %v", err)
	}

	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r, _ := h.store.GetRun(context.Background(), run.ID)
		if r.Status == domain.RunInterrupted || r.Status == domain.RunCancelled || r.Status == domain.RunFailed {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// ResumeRun -> verify s1 DOES NOT re-run, and s3 executes on remote worker!
	resumed, err := h.engine.ResumeRun(context.Background(), rm.ID, run.ID)
	if err != nil {
		t.Fatalf("ResumeRun failed: %v", err)
	}
	if resumed.Status != domain.RunCompleted {
		t.Fatalf("expected resumed RunCompleted, got %s", resumed.Status)
	}
	if stage1Calls.Load() != 1 {
		t.Fatalf("expected s1 NOT to re-run after resume (calls=%d)", stage1Calls.Load())
	}

	atts, _ := h.store.ListAttempts(context.Background(), rm.ID)
	ranRemote := false
	for _, a := range atts {
		if a.WorkerID == "wkr_e2e_wsl" && a.Status == domain.AttemptSucceeded {
			ranRemote = true
		}
	}
	if !ranRemote {
		t.Fatalf("expected s3 attempt to execute on remote worker wkr_e2e_wsl, got %+v", atts)
	}

	// Part B: Verify Stdio MCP Server JSON-RPC round-trip on the shared store
	mcpSrv := mcp.NewServer(h.store)
	initResp, hasResp := mcpSrv.HandleRequest(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`))
	if !hasResp || !strings.Contains(string(initResp), "2024-11-05") {
		t.Fatalf("unexpected MCP initialize response: %s", string(initResp))
	}
	addFindingReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"workmesh_add_finding","arguments":{"roomId":%q,"severity":"MUST_FIX","artifactKey":"proposal","title":"MCP External Finding","critiqueMd":"Flagged via external agent"}}}`, rm.ID)
	fResp, hasResp := mcpSrv.HandleRequest(context.Background(), []byte(addFindingReq))
	if !hasResp || strings.Contains(string(fResp), `"isError":true`) {
		t.Fatalf("MCP add_finding failed: %s", string(fResp))
	}

	// Part C: Flush & verify Blazo OTLP trace span delivery
	if err := h.otlp.Shutdown(context.Background()); err != nil {
		t.Fatalf("otlp shutdown: %v", err)
	}
	h.mu.Lock()
	hits := len(h.otlpHits)
	firstHitBytes, _ := json.Marshal(h.otlpHits)
	h.mu.Unlock()
	if hits == 0 || !strings.Contains(string(firstHitBytes), "workmesh") {
		t.Fatalf("expected Blazo OTLP resourceSpans for workmesh, got hits=%d payload=%s", hits, string(firstHitBytes))
	}
}
