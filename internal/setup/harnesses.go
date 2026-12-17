package setup

import (
	"os"
	"path/filepath"

	"workmesh/internal/config"
)

// HarnessInfo describes one supported vibe-code coding harness and its detected local state.
type HarnessInfo struct {
	ID            string
	Label         string
	Description   string
	Detected      bool
	Ready         bool
	Badge         string
	BadgeTone     string // "ok" | "warn" | "dim"
	Reason        string
	MCPConfigPath string
	SkillsDir     string
	AgentPath     string
	Preselect     bool
}

// DetectHarnesses inspects the 7 supported coding harnesses relative to home.
func DetectHarnesses(home string) []HarnessInfo {
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	cliStatus := func(id string) config.RunnerStatus {
		return config.CheckRunnerStatus(id, config.DefaultProfileForExecutor(id))
	}

	badgeFromCLI := func(st config.RunnerStatus, extraDetected bool, fallbackLabel string) (detected, ready bool, badge, tone, reason string) {
		detected = st.BinaryFound || extraDetected
		ready = st.Ready
		reason = st.Reason
		switch {
		case st.Ready:
			badge = "READY"
			tone = "ok"
		case st.BinaryFound:
			badge = "NOT LOGGED IN"
			tone = "warn"
		case extraDetected:
			badge = "CONFIG DIR"
			tone = "warn"
			if reason == "" {
				reason = fallbackLabel + " config directory found"
			}
		default:
			badge = "NOT FOUND"
			tone = "dim"
		}
		return
	}

	agySt := cliStatus("agy")
	agyDet, agyReady, agyBadge, agyTone, agyReason := badgeFromCLI(
		agySt,
		dirExists(filepath.Join(home, ".gemini")),
		"Antigravity",
	)

	claudeSt := cliStatus("claude")
	claudeDet, claudeReady, claudeBadge, claudeTone, claudeReason := badgeFromCLI(
		claudeSt,
		fileExists(filepath.Join(home, ".claude.json")) || dirExists(filepath.Join(home, ".claude")),
		"Claude Code",
	)

	ocSt := cliStatus("opencode")
	ocDet, ocReady, ocBadge, ocTone, ocReason := badgeFromCLI(
		ocSt,
		dirExists(filepath.Join(home, ".config", "opencode")),
		"OpenCode",
	)

	ompSt := cliStatus("omp")
	ompDet, ompReady, ompBadge, ompTone, ompReason := badgeFromCLI(
		ompSt,
		dirExists(filepath.Join(home, ".omp", "agent")),
		"Oh My Pi",
	)

	codexSt := cliStatus("codex")
	codexDet, codexReady, codexBadge, codexTone, codexReason := badgeFromCLI(
		codexSt,
		dirExists(filepath.Join(home, ".codex")),
		"Codex",
	)

	cursorChk := config.CheckBinary("cursor", "", false, "cursor")
	cursorDir := dirExists(filepath.Join(home, ".cursor"))
	cursorDet := cursorChk.Available || cursorDir
	cursorBadge, cursorTone, cursorReason := "NOT FOUND", "dim", "binary or ~/.cursor not found"
	if cursorDet {
		cursorBadge = "DETECTED"
		cursorTone = "ok"
		if cursorChk.Path != "" {
			cursorReason = "detected (" + cursorChk.Path + ")"
		} else {
			cursorReason = "~/.cursor directory detected"
		}
	}

	return []HarnessInfo{
		{
			ID:            "agy",
			Label:         "Antigravity (agy)",
			Description:   "MCP + skills + workmesh-builder agent",
			Detected:      agyDet,
			Ready:         agyReady,
			Badge:         agyBadge,
			BadgeTone:     agyTone,
			Reason:        agyReason,
			MCPConfigPath: filepath.Join(home, ".gemini", "config", "mcp_config.json"),
			SkillsDir:     filepath.Join(home, ".gemini", "config", "skills"),
			AgentPath:     filepath.Join(home, ".gemini", "config", "agents", "workmesh-builder", "agent.md"),
			Preselect:     agyReady,
		},
		{
			ID:            "claude",
			Label:         "Claude Code (claude)",
			Description:   "MCP + skills + workmesh-builder subagent",
			Detected:      claudeDet,
			Ready:         claudeReady,
			Badge:         claudeBadge,
			BadgeTone:     claudeTone,
			Reason:        claudeReason,
			MCPConfigPath: filepath.Join(home, ".claude.json"),
			SkillsDir:     filepath.Join(home, ".claude", "skills"),
			AgentPath:     filepath.Join(home, ".claude", "agents", "workmesh-builder.md"),
			Preselect:     claudeReady,
		},
		{
			ID:            "opencode",
			Label:         "OpenCode (opencode)",
			Description:   "MCP (v2 mcp.servers) + skills",
			Detected:      ocDet,
			Ready:         ocReady,
			Badge:         ocBadge,
			BadgeTone:     ocTone,
			Reason:        ocReason,
			MCPConfigPath: filepath.Join(home, ".config", "opencode", "opencode.json"),
			SkillsDir:     filepath.Join(home, ".config", "opencode", "skills"),
			Preselect:     ocReady,
		},
		{
			ID:            "omp",
			Label:         "Oh My Pi (omp)",
			Description:   "MCP (~/.omp/agent/mcp.json) + skills",
			Detected:      ompDet,
			Ready:         ompReady,
			Badge:         ompBadge,
			BadgeTone:     ompTone,
			Reason:        ompReason,
			MCPConfigPath: filepath.Join(home, ".omp", "agent", "mcp.json"),
			SkillsDir:     filepath.Join(home, ".omp", "agent", "skills"),
			Preselect:     ompReady,
		},
		{
			ID:            "codex",
			Label:         "OpenAI Codex (codex)",
			Description:   "MCP (~/.codex/config.toml) + skills",
			Detected:      codexDet,
			Ready:         codexReady,
			Badge:         codexBadge,
			BadgeTone:     codexTone,
			Reason:        codexReason,
			MCPConfigPath: filepath.Join(home, ".codex", "config.toml"),
			SkillsDir:     filepath.Join(home, ".codex", "skills"),
			Preselect:     codexReady,
		},
		{
			ID:            "cursor",
			Label:         "Cursor IDE (cursor)",
			Description:   "MCP (~/.cursor/mcp.json) + shared skills",
			Detected:      cursorDet,
			Ready:         cursorDet,
			Badge:         cursorBadge,
			BadgeTone:     cursorTone,
			Reason:        cursorReason,
			MCPConfigPath: filepath.Join(home, ".cursor", "mcp.json"),
			SkillsDir:     filepath.Join(home, ".agents", "skills"),
			Preselect:     cursorDet,
		},
		{
			ID:          "universal",
			Label:       "Universal Skills (~/.agents/skills)",
			Description: "Shared by muse, pi, omp, codex, opencode",
			Detected:    true,
			Ready:       true,
			Badge:       "UNIVERSAL",
			BadgeTone:   "ok",
			Reason:      filepath.Join(home, ".agents", "skills"),
			SkillsDir:   filepath.Join(home, ".agents", "skills"),
			Preselect:   true,
		},
	}
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
