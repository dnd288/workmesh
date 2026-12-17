package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/playbook"
)

// BundledSkills lists Workmesh skills installed into selected harnesses.
var BundledSkills = []string{
	"workmesh-brainstorm",
	"workmesh-architect",
	"workmesh-run",
}

// InstallPlan defines what setup will write or link on the local machine.
type InstallPlan struct {
	HomeDir       string
	WorkmeshRoot  string
	BinaryPath    string
	Port          int
	Transport     string // "http" | "stdio"
	Harnesses     []HarnessInfo
	RunnerIDs     []string
	SyncRunners   bool
	CopySkills    bool
	DryRun        bool
	ProfilesPath  string
	PlaybooksDir  string
	SkillsSrcDir  string
}

// ActionResult records one completed or planned setup operation.
type ActionResult struct {
	Target string
	Action string
	Detail string
	DryRun bool
}

// ApplyResult summarizes everything executed by Apply.
type ApplyResult struct {
	Actions      []ActionResult
	SyncReport   config.SyncRunnersReport
	ReboundRoles []playbook.ReboundRole
	Reloaded     bool
	ReloadNote   string
}

// MCPURL returns the HTTP Streamable MCP endpoint for the configured port.
func (p InstallPlan) MCPURL() string {
	port := p.Port
	if port <= 0 {
		port = 3090
	}
	return fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
}

// PreviewLines formats a concise human-readable summary of planned filesystem actions.
func (p InstallPlan) PreviewLines() []string {
	var lines []string
	seenSkillDirs := make(map[string]bool)
	for _, h := range p.Harnesses {
		if h.MCPConfigPath != "" {
			if p.Transport == "stdio" {
				lines = append(lines, fmt.Sprintf("MCP (%s): merge workmesh (stdio: %s mcp) -> %s", h.ID, p.BinaryPath, h.MCPConfigPath))
			} else {
				lines = append(lines, fmt.Sprintf("MCP (%s): merge workmesh (%s) -> %s", h.ID, p.MCPURL(), h.MCPConfigPath))
			}
		}
		if h.SkillsDir != "" && !seenSkillDirs[h.SkillsDir] {
			seenSkillDirs[h.SkillsDir] = true
			mode := "symlink"
			if p.CopySkills {
				mode = "copy"
			}
			lines = append(lines, fmt.Sprintf("Skills (%s): %s %s -> %s", h.ID, mode, strings.Join(BundledSkills, ", "), h.SkillsDir))
		}
		if h.AgentPath != "" {
			lines = append(lines, fmt.Sprintf("Agent (%s): write workmesh-builder -> %s", h.ID, h.AgentPath))
		}
	}
	if p.SyncRunners && len(p.RunnerIDs) > 0 && p.ProfilesPath != "" {
		lines = append(lines, fmt.Sprintf("Runners: sync [%s] -> %s", strings.Join(p.RunnerIDs, ", "), p.ProfilesPath))
	}
	return lines
}

// Apply executes plan safely (or simulates all operations if plan.DryRun is true).
func Apply(plan InstallPlan) (ApplyResult, error) {
	var res ApplyResult
	if plan.Port <= 0 {
		plan.Port = 3090
	}
	if plan.Transport == "" {
		plan.Transport = "http"
	}
	if plan.BinaryPath == "" {
		plan.BinaryPath = "workmesh"
	}
	skillsSrcDir := plan.SkillsSrcDir
	if skillsSrcDir == "" && plan.WorkmeshRoot != "" {
		skillsSrcDir = filepath.Join(plan.WorkmeshRoot, "skills")
	}

	seenSkillDirs := make(map[string]bool)
	for _, h := range plan.Harnesses {
		if h.MCPConfigPath != "" {
			act, err := configureHarnessMCP(h, plan)
			if err != nil {
				return res, err
			}
			res.Actions = append(res.Actions, act)
		}

		if h.SkillsDir != "" && !seenSkillDirs[h.SkillsDir] {
			seenSkillDirs[h.SkillsDir] = true
			if skillsSrcDir == "" {
				return res, fmt.Errorf("cannot locate Workmesh skills source directory (use --root)")
			}
			for _, slug := range BundledSkills {
				act, err := installSkill(skillsSrcDir, h.SkillsDir, slug, plan.CopySkills, plan.DryRun)
				if err != nil {
					return res, err
				}
				res.Actions = append(res.Actions, act)
			}
		}

		if h.AgentPath != "" {
			var content string
			switch h.ID {
			case "agy":
				skillDirs := make([]string, 0, len(BundledSkills))
				for _, slug := range BundledSkills {
					skillDirs = append(skillDirs, filepath.Join(h.SkillsDir, slug))
				}
				content = RenderAgyBuilderAgent(skillDirs)
			case "claude":
				content = RenderClaudeBuilderAgent()
			}
			if content != "" {
				act, err := installAgentFile(h.AgentPath, content, plan.DryRun)
				if err != nil {
					return res, err
				}
				res.Actions = append(res.Actions, act)
			}
		}
	}

	if plan.SyncRunners && len(plan.RunnerIDs) > 0 && plan.ProfilesPath != "" {
		var existing config.RuntimeProfilesConfig
		if _, err := os.Stat(plan.ProfilesPath); err == nil {
			loaded, err := config.LoadRuntimeProfiles(plan.ProfilesPath, "")
			if err != nil {
				return res, fmt.Errorf("load existing %s: %w", plan.ProfilesPath, err)
			}
			existing = loaded
		}
		synced, report, err := config.SyncRuntimeProfiles(existing, plan.RunnerIDs, true)
		if err != nil {
			return res, err
		}
		res.SyncReport = report
		if !plan.DryRun {
			if err := config.SaveRuntimeProfiles(plan.ProfilesPath, synced, ""); err != nil {
				return res, err
			}
			if plan.PlaybooksDir != "" {
				rebound, err := playbook.RebindOrphanedRoles(plan.PlaybooksDir, synced)
				if err != nil {
					return res, err
				}
				res.ReboundRoles = rebound
			}
			res.Reloaded, res.ReloadNote = bestEffortReload(plan.Port)
		}
		res.Actions = append(res.Actions, ActionResult{
			Target: plan.ProfilesPath,
			Action: "Sync Runners",
			Detail: fmt.Sprintf("active=[%s] added=[%s] removed=[%s]",
				strings.Join(report.Active, ", "),
				strings.Join(report.Added, ", "),
				strings.Join(report.Removed, ", "),
			),
			DryRun: plan.DryRun,
		})
	}

	return res, nil
}

func configureHarnessMCP(h HarnessInfo, plan InstallPlan) (ActionResult, error) {
	act := ActionResult{
		Target: h.MCPConfigPath,
		Action: fmt.Sprintf("MCP (%s)", h.ID),
		DryRun: plan.DryRun,
	}

	if h.ID == "codex" {
		existingBytes, err := os.ReadFile(h.MCPConfigPath)
		if err != nil && !os.IsNotExist(err) {
			return act, fmt.Errorf("read %s: %w", h.MCPConfigPath, err)
		}
		updated := upsertCodexTOML(string(existingBytes), plan.Transport, plan.MCPURL(), plan.BinaryPath)
		act.Detail = "updated [mcp_servers.workmesh]"
		if plan.DryRun {
			return act, nil
		}
		mode := existingFileMode(h.MCPConfigPath, 0o600)
		if err := atomicWriteFile(h.MCPConfigPath, []byte(updated), mode); err != nil {
			return act, err
		}
		return act, nil
	}

	root, mode, err := readJSONMap(h.MCPConfigPath)
	if err != nil {
		return act, err
	}

	switch h.ID {
	case "opencode":
		if _, hasSchema := root["$schema"]; !hasSchema && len(root) == 0 {
			root["$schema"] = "https://opencode.ai/config.json"
		}
		mcpMap := ensureNestedMap(root, "mcp")
		serversMap := ensureNestedMap(mcpMap, "servers")
		if plan.Transport == "stdio" {
			serversMap["workmesh"] = map[string]any{
				"type":    "local",
				"command": []string{plan.BinaryPath, "mcp"},
			}
		} else {
			serversMap["workmesh"] = map[string]any{
				"type":  "remote",
				"url":   plan.MCPURL(),
				"oauth": false,
			}
		}
		act.Detail = "merged mcp.servers.workmesh"

	case "claude":
		servers := ensureNestedMap(root, "mcpServers")
		if plan.Transport == "stdio" {
			servers["workmesh"] = map[string]any{
				"type":    "stdio",
				"command": plan.BinaryPath,
				"args":    []string{"mcp"},
			}
		} else {
			servers["workmesh"] = map[string]any{
				"type": "http",
				"url":  plan.MCPURL(),
			}
		}
		act.Detail = "merged mcpServers.workmesh"

	default: // agy, omp, cursor
		servers := ensureNestedMap(root, "mcpServers")
		if plan.Transport == "stdio" {
			servers["workmesh"] = map[string]any{
				"command": plan.BinaryPath,
				"args":    []string{"mcp"},
			}
		} else {
			servers["workmesh"] = map[string]any{
				"url": plan.MCPURL(),
			}
		}
		act.Detail = "merged mcpServers.workmesh"
	}

	if plan.DryRun {
		return act, nil
	}
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return act, fmt.Errorf("marshal %s: %w", h.MCPConfigPath, err)
	}
	encoded = append(encoded, '\n')
	if err := atomicWriteFile(h.MCPConfigPath, encoded, mode); err != nil {
		return act, err
	}
	return act, nil
}

func installSkill(skillsSrcDir, destSkillsDir, slug string, copyMode, dryRun bool) (ActionResult, error) {
	srcDir := filepath.Join(skillsSrcDir, slug)
	srcSkillFile := filepath.Join(srcDir, "SKILL.md")
	if !fileExists(srcSkillFile) {
		return ActionResult{}, fmt.Errorf("bundled skill source missing: %s", srcSkillFile)
	}
	destDir := filepath.Join(destSkillsDir, slug)
	modeLabel := "symlink"
	if copyMode {
		modeLabel = "copy"
	}
	act := ActionResult{
		Target: destDir,
		Action: "Skill " + slug,
		Detail: fmt.Sprintf("%s <- %s", modeLabel, srcDir),
		DryRun: dryRun,
	}
	if dryRun {
		return act, nil
	}

	if err := os.MkdirAll(destSkillsDir, 0o755); err != nil {
		return act, fmt.Errorf("mkdir skills dir %s: %w", destSkillsDir, err)
	}

	info, lerr := os.Lstat(destDir)
	if !copyMode {
		if lerr == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				if target, rerr := os.Readlink(destDir); rerr == nil && target == srcDir {
					act.Detail = fmt.Sprintf("symlink up-to-date -> %s", srcDir)
					return act, nil
				}
				if err := os.Remove(destDir); err != nil {
					return act, fmt.Errorf("remove stale skill symlink %s: %w", destDir, err)
				}
			} else {
				if err := os.RemoveAll(destDir); err != nil {
					return act, fmt.Errorf("replace skill dir %s: %w", destDir, err)
				}
			}
		}
		if err := os.Symlink(srcDir, destDir); err != nil {
			return act, fmt.Errorf("symlink skill %s -> %s: %w", destDir, srcDir, err)
		}
		return act, nil
	}

	// Copy mode: break symlink first so source SKILL.md is NEVER overwritten through symlink.
	if lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(destDir); err != nil {
			return act, fmt.Errorf("remove skill symlink %s: %w", destDir, err)
		}
	}
	raw, err := os.ReadFile(srcSkillFile)
	if err != nil {
		return act, fmt.Errorf("read skill %s: %w", srcSkillFile, err)
	}
	destFile := filepath.Join(destDir, "SKILL.md")
	if err := atomicWriteFile(destFile, raw, 0o644); err != nil {
		return act, err
	}
	return act, nil
}

func installAgentFile(destAgentPath, content string, dryRun bool) (ActionResult, error) {
	act := ActionResult{
		Target: destAgentPath,
		Action: "Agent workmesh-builder",
		Detail: "installed portable agent template",
		DryRun: dryRun,
	}
	if dryRun {
		return act, nil
	}

	// CRITICAL SAFETY: if parent dir (e.g. ~/.gemini/config/agents/workmesh-builder) is a symlink
	// pointing into a repo, break the symlink first before writing so repo agent.md is untouched!
	parent := filepath.Dir(destAgentPath)
	if pInfo, err := os.Lstat(parent); err == nil && pInfo.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(parent); err != nil {
			return act, fmt.Errorf("unlink legacy agent symlink %s: %w", parent, err)
		}
	}
	if fInfo, err := os.Lstat(destAgentPath); err == nil && fInfo.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(destAgentPath); err != nil {
			return act, fmt.Errorf("unlink agent file symlink %s: %w", destAgentPath, err)
		}
	}

	if err := atomicWriteFile(destAgentPath, []byte(content), 0o644); err != nil {
		return act, err
	}
	return act, nil
}

func readJSONMap(path string) (map[string]any, fs.FileMode, error) {
	mode := existingFileMode(path, 0o644)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, mode, nil
		}
		return nil, mode, fmt.Errorf("read %s: %w", path, err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, mode, nil
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, mode, fmt.Errorf("refusing to overwrite invalid JSON in %s: %w", path, err)
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, mode, nil
}

func ensureNestedMap(parent map[string]any, key string) map[string]any {
	if existing, ok := parent[key].(map[string]any); ok && existing != nil {
		return existing
	}
	m := map[string]any{}
	parent[key] = m
	return m
}

func upsertCodexTOML(existing, transport, mcpURL, binPath string) string {
	var blockLines []string
	blockLines = append(blockLines, "[mcp_servers.workmesh]")
	if transport == "stdio" {
		blockLines = append(blockLines, fmt.Sprintf("command = %s", strconv.Quote(binPath)))
		blockLines = append(blockLines, `args = ["mcp"]`)
	} else {
		blockLines = append(blockLines, fmt.Sprintf("url = %s", strconv.Quote(mcpURL)))
	}

	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		return strings.Join(blockLines, "\n") + "\n"
	}

	lines := strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
	var out []string
	replaced := false
	inSection := false

	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if inSection {
			if strings.HasPrefix(trim, "[") {
				inSection = false
				if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
					out = append(out, "")
				}
				out = append(out, line)
			}
			continue
		}
		if trim == "[mcp_servers.workmesh]" {
			inSection = true
			replaced = true
			out = append(out, blockLines...)
			continue
		}
		out = append(out, line)
	}

	if !replaced {
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		out = append(out, blockLines...)
	}

	return strings.Join(out, "\n") + "\n"
}

func existingFileMode(path string, def fs.FileMode) fs.FileMode {
	if info, err := os.Stat(path); err == nil {
		return info.Mode().Perm()
	}
	return def
}

func atomicWriteFile(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".workmesh-setup-*")
	if err != nil {
		return fmt.Errorf("create temp in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func bestEffortReload(port int) (bool, string) {
	url := fmt.Sprintf("http://127.0.0.1:%d/api/settings/reload", port)
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Post(url, "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		return false, "daemon not running (will apply on next `workmesh serve`)"
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, fmt.Sprintf("reloaded live daemon at 127.0.0.1:%d", port)
	}
	return false, fmt.Sprintf("reload endpoint returned HTTP %d", resp.StatusCode)
}

// IsErrCanceled checks if err is ErrCanceled.
func IsErrCanceled(err error) bool {
	return errors.Is(err, ErrCanceled)
}
