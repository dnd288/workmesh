package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeFakeWorkmeshSkills(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, slug := range BundledSkills {
		dir := filepath.Join(root, "skills", slug)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+slug+"\ndescription: test\n---\n# "+slug+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestApplyMergesAllHarnessConfigsSafely(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := makeFakeWorkmeshSkills(t)

	// Pre-populate existing MCP configs that MUST be preserved intact.
	_ = os.MkdirAll(filepath.Join(home, ".gemini", "config"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		[]byte(`{"mcpServers":{"mezon":{"url":"https://mezon.example/mcp"}}}`), 0o644)

	_ = os.WriteFile(filepath.Join(home, ".claude.json"),
		[]byte(`{"numStartups":42,"mcpServers":{"existing":{"type":"stdio","command":"echo"}}}`), 0o600)

	_ = os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".config", "opencode", "opencode.json"),
		[]byte(`{"$schema":"https://opencode.ai/config.json","model":"mezonllm/test","mcp":{"servers":{"other":{"type":"remote","url":"https://other.local/mcp"}}}}`), 0o644)

	_ = os.MkdirAll(filepath.Join(home, ".omp", "agent"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".omp", "agent", "mcp.json"),
		[]byte(`{"mcpServers":{"keep":{"command":"keep-cmd"}}}`), 0o644)

	_ = os.MkdirAll(filepath.Join(home, ".cursor"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".cursor", "mcp.json"),
		[]byte(`{"mcpServers":{"linear":{"url":"https://mcp.linear.app/mcp"}}}`), 0o644)

	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"),
		[]byte("model = \"gpt-5\"\n\n[mcp_servers.workmesh]\nurl = \"http://old:1234/mcp\"\n\n[mcp_servers.other]\nurl = \"https://other.example/mcp\"\n"), 0o600)

	harnesses := DetectHarnesses(home)
	plan := InstallPlan{
		HomeDir:      home,
		WorkmeshRoot: root,
		BinaryPath:   "/usr/local/bin/workmesh",
		Port:         3090,
		Transport:    "http",
		Harnesses:    harnesses, // all 7 harnesses!
		SkillsSrcDir: filepath.Join(root, "skills"),
	}

	res, err := Apply(plan)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if len(res.Actions) == 0 {
		t.Fatalf("expected setup actions recorded")
	}

	// 1. agy preserved mezon + added workmesh
	agyRaw, _ := os.ReadFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	var agyJSON map[string]any
	if err := json.Unmarshal(agyRaw, &agyJSON); err != nil {
		t.Fatal(err)
	}
	agyServers := agyJSON["mcpServers"].(map[string]any)
	if _, ok := agyServers["mezon"]; !ok {
		t.Fatalf("expected agy existing mezon MCP preserved")
	}
	if agyServers["workmesh"].(map[string]any)["url"] != "http://127.0.0.1:3090/mcp" {
		t.Fatalf("unexpected agy workmesh MCP: %v", agyServers["workmesh"])
	}

	// 2. claude preserved numStartups & existing MCP, mode stayed 0600
	claudePath := filepath.Join(home, ".claude.json")
	cInfo, _ := os.Stat(claudePath)
	if cInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected .claude.json permissions 0600 preserved, got %o", cInfo.Mode().Perm())
	}
	claudeRaw, _ := os.ReadFile(claudePath)
	var claudeJSON map[string]any
	_ = json.Unmarshal(claudeRaw, &claudeJSON)
	if claudeJSON["numStartups"].(float64) != 42 {
		t.Fatalf("expected claude numStartups preserved")
	}
	claudeServers := claudeJSON["mcpServers"].(map[string]any)
	if _, ok := claudeServers["existing"]; !ok {
		t.Fatalf("expected claude existing server preserved")
	}
	wmClaude := claudeServers["workmesh"].(map[string]any)
	if wmClaude["type"] != "http" || wmClaude["url"] != "http://127.0.0.1:3090/mcp" {
		t.Fatalf("unexpected claude workmesh entry: %v", wmClaude)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "agents", "workmesh-builder.md")); err != nil {
		t.Fatalf("expected claude agent installed: %v", err)
	}

	// 3. opencode v2 mcp.servers preserved other & model, added remote + oauth:false
	ocRaw, _ := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
	var ocJSON map[string]any
	_ = json.Unmarshal(ocRaw, &ocJSON)
	if ocJSON["model"] != "mezonllm/test" {
		t.Fatalf("expected opencode model preserved")
	}
	ocServers := ocJSON["mcp"].(map[string]any)["servers"].(map[string]any)
	if _, ok := ocServers["other"]; !ok {
		t.Fatalf("expected opencode other MCP preserved")
	}
	wmOC := ocServers["workmesh"].(map[string]any)
	if wmOC["type"] != "remote" || wmOC["oauth"] != false || wmOC["url"] != "http://127.0.0.1:3090/mcp" {
		t.Fatalf("unexpected opencode workmesh entry: %v", wmOC)
	}

	// 4. codex TOML updated idempotently, other section preserved
	codexRaw, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	codexText := string(codexRaw)
	if !strings.Contains(codexText, `url = "http://127.0.0.1:3090/mcp"`) ||
		strings.Contains(codexText, `http://old:1234`) ||
		!strings.Contains(codexText, `[mcp_servers.other]`) {
		t.Fatalf("unexpected codex config.toml:\n%s", codexText)
	}
	// Check idempotence in stdio mode too
	twice := upsertCodexTOML(codexText, "stdio", "", "/usr/local/bin/workmesh")
	thrice := upsertCodexTOML(twice, "stdio", "", "/usr/local/bin/workmesh")
	if twice != thrice {
		t.Fatalf("expected codex TOML upsert idempotent:\n%s\nVS\n%s", twice, thrice)
	}
	if !strings.Contains(twice, `args = ["mcp"]`) || !strings.Contains(twice, `[mcp_servers.other]`) {
		t.Fatalf("unexpected stdio codex TOML:\n%s", twice)
	}

	// 5. opencode stdio mode produces type=local & command array
	plan.Transport = "stdio"
	plan.Harnesses = harnesses[2:3] // opencode only
	if _, err := Apply(plan); err != nil {
		t.Fatalf("Apply stdio failed: %v", err)
	}
	ocRaw2, _ := os.ReadFile(filepath.Join(home, ".config", "opencode", "opencode.json"))
	_ = json.Unmarshal(ocRaw2, &ocJSON)
	wmOC2 := ocJSON["mcp"].(map[string]any)["servers"].(map[string]any)["workmesh"].(map[string]any)
	cmdSlice := wmOC2["command"].([]any)
	if wmOC2["type"] != "local" || len(cmdSlice) != 2 || cmdSlice[0] != "/usr/local/bin/workmesh" || cmdSlice[1] != "mcp" {
		t.Fatalf("unexpected opencode local stdio config: %v", wmOC2)
	}
}

func TestInstallAgentBreaksSymlinkWithoutMutatingRepo(t *testing.T) {
	home := t.TempDir()
	repo := makeFakeWorkmeshSkills(t)

	repoAgentDir := filepath.Join(repo, ".agents", "agents", "workmesh-builder")
	if err := os.MkdirAll(repoAgentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoAgentFile := filepath.Join(repoAgentDir, "agent.md")
	const originalRepoAgent = "---\nname: workmesh-builder\n---\nREPO ORIGINAL CONTENT\n"
	if err := os.WriteFile(repoAgentFile, []byte(originalRepoAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate legacy directory symlink ~/.gemini/config/agents/workmesh-builder -> repo
	agentsParent := filepath.Join(home, ".gemini", "config", "agents")
	if err := os.MkdirAll(agentsParent, 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkDir := filepath.Join(agentsParent, "workmesh-builder")
	if err := os.Symlink(repoAgentDir, symlinkDir); err != nil {
		t.Fatal(err)
	}

	harnesses := DetectHarnesses(home)
	var agy HarnessInfo
	for _, h := range harnesses {
		if h.ID == "agy" {
			agy = h
			break
		}
	}

	plan := InstallPlan{
		HomeDir:      home,
		WorkmeshRoot: repo,
		Port:         3090,
		Transport:    "http",
		Harnesses:    []HarnessInfo{agy},
		SkillsSrcDir: filepath.Join(repo, "skills"),
	}
	if _, err := Apply(plan); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	// Repo agent.md MUST remain untouched!
	gotRepo, _ := os.ReadFile(repoAgentFile)
	if string(gotRepo) != originalRepoAgent {
		t.Fatalf("symlink safety violated! repo agent.md mutated to:\n%s", string(gotRepo))
	}

	// Installed agent.md MUST be a regular file inside non-symlink dir
	pInfo, err := os.Lstat(symlinkDir)
	if err != nil {
		t.Fatal(err)
	}
	if pInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected legacy agent dir symlink broken, still symlink")
	}
	gotInstalled, _ := os.ReadFile(filepath.Join(symlinkDir, "agent.md"))
	if !strings.Contains(string(gotInstalled), filepath.Join(home, ".gemini", "config", "skills", "workmesh-brainstorm")) {
		t.Fatalf("expected portable skill path in installed agent.md, got:\n%s", string(gotInstalled))
	}
}

func TestApplyDryRunMakesZeroMutations(t *testing.T) {
	home := t.TempDir()
	root := makeFakeWorkmeshSkills(t)
	harnesses := DetectHarnesses(home)
	plan := InstallPlan{
		HomeDir:      home,
		WorkmeshRoot: root,
		Port:         3090,
		Transport:    "http",
		Harnesses:    harnesses[:2],
		DryRun:       true,
		SkillsSrcDir: filepath.Join(root, "skills"),
	}
	res, err := Apply(plan)
	if err != nil {
		t.Fatalf("dry-run Apply failed: %v", err)
	}
	if len(res.Actions) == 0 {
		t.Fatalf("expected planned dry-run actions")
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 0 {
		t.Fatalf("expected zero filesystem writes in dry-run, found: %+v", entries)
	}
}

func TestPromptUIPlainModeSequentialSteps(t *testing.T) {
	input := strings.NewReader("1,3\n2\nn\n")
	var out bytes.Buffer
	ui := NewPromptUI(input, &out, true)

	sel, err := ui.MultiSelect("Step 1", "", []Option{
		{ID: "agy", Label: "Antigravity", Checked: true},
		{ID: "claude", Label: "Claude"},
		{ID: "universal", Label: "Universal", Checked: true},
	})
	if err != nil {
		t.Fatalf("MultiSelect: %v", err)
	}
	if strings.Join(sel, ",") != "agy,universal" {
		t.Fatalf("expected agy,universal, got %v", sel)
	}

	tr, err := ui.SingleSelect("Step 2", "", []Option{
		{ID: "http", Label: "HTTP"},
		{ID: "stdio", Label: "Stdio"},
	}, 0)
	if err != nil {
		t.Fatalf("SingleSelect: %v", err)
	}
	if tr != "stdio" {
		t.Fatalf("expected stdio, got %q", tr)
	}

	ok, err := ui.Confirm("Proceed?", true)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if ok {
		t.Fatalf("expected false from 'n'")
	}
}
