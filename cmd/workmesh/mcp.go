package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"workmesh/internal/config"
	"workmesh/internal/mcp"
	"workmesh/internal/store"
)

func runMCP(args []string, stdout io.Writer, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh mcp: load config: %v\n", err)
		return 1
	}

	if len(args) > 0 && strings.TrimSpace(args[0]) == "config" {
		return printMCPConfigSnippets(cfg, stdout)
	}

	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rootFlag := fs.String("root", "", "Workmesh workspace root directory (auto-detected from CWD or binary location)")
	dbFlag := fs.String("db", cfg.DBPath, "SQLite database path")
	profilesFlag := fs.String("profiles", cfg.ProfilesPath, "Path to runtime-profiles.yaml")
	playbooksFlag := fs.String("playbooks", cfg.PlaybooksDir, "Path to playbooks/ directory")
	skillsFlag := fs.String("skills", cfg.SkillsDir, "Path to skills/ directory")
	agentsFlag := fs.String("agents", cfg.AgentsDir, "Path to agents/ directory")

	defaultServerURL := strings.TrimSpace(os.Getenv("WORKMESH_SERVER_URL"))
	if defaultServerURL == "" {
		port := cfg.Port
		if port <= 0 {
			port = 3090
		}
		defaultServerURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	}
	serverFlag := fs.String("server", defaultServerURL, "Running Workmesh HTTP base URL for hot-reload & room launch forwarding")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	root := resolveWorkmeshRoot(*rootFlag)
	dbPath := *dbFlag
	profilesPath := *profilesFlag
	playbooksDir := *playbooksFlag
	skillsDir := *skillsFlag
	agentsDir := *agentsFlag

	if root != "" {
		if !visited["db"] && strings.TrimSpace(os.Getenv("WORKMESH_DB_PATH")) == "" {
			dbPath = filepath.Join(root, "data", "workmesh.db")
		}
		if !visited["profiles"] && strings.TrimSpace(os.Getenv("WORKMESH_PROFILES_PATH")) == "" {
			profilesPath = filepath.Join(root, "configs", "runtime-profiles.yaml")
		}
		if !visited["playbooks"] && strings.TrimSpace(os.Getenv("WORKMESH_PLAYBOOKS_DIR")) == "" {
			playbooksDir = filepath.Join(root, "playbooks")
		}
		if !visited["skills"] && strings.TrimSpace(os.Getenv("WORKMESH_SKILLS_DIR")) == "" {
			skillsDir = filepath.Join(root, "skills")
		}
		if !visited["agents"] && strings.TrimSpace(os.Getenv("WORKMESH_AGENTS_DIR")) == "" {
			agentsDir = filepath.Join(root, "agents")
		}
	}

	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh mcp: open db %s: %v\n", dbPath, err)
		return 1
	}
	defer st.Close()

	srv := mcp.NewServerWithOptions(mcp.ServerOptions{
		Store:        st,
		ProfilesPath: profilesPath,
		PlaybooksDir: playbooksDir,
		SkillsDir:    skillsDir,
		AgentsDir:    agentsDir,
		TracesDir:    filepath.Join(filepath.Dir(dbPath), "traces"),
		ServerURL:    strings.TrimSpace(*serverFlag),
	})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := srv.ServeStdio(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "workmesh mcp: %v\n", err)
		return 1
	}
	return 0
}

func resolveWorkmeshRoot(explicitRoot string) string {
	if r := strings.TrimSpace(explicitRoot); r != "" {
		if abs, err := filepath.Abs(r); err == nil {
			return abs
		}
		return r
	}
	if cwd, err := os.Getwd(); err == nil {
		if fileExists(filepath.Join(cwd, "configs", "runtime-profiles.yaml")) {
			return cwd
		}
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			exe = resolved
		}
		exeDir := filepath.Dir(exe)
		if fileExists(filepath.Join(exeDir, "configs", "runtime-profiles.yaml")) {
			return exeDir
		}
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func printMCPConfigSnippets(cfg *config.Config, stdout io.Writer) int {
	port := 3090
	if cfg != nil && cfg.Port > 0 {
		port = cfg.Port
	}
	binPath := "workmesh"
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			binPath = resolved
		} else {
			binPath = exe
		}
	}

	httpSnippet, _ := json.MarshalIndent(map[string]any{
		"mcpServers": map[string]any{
			"workmesh": map[string]any{
				"url": fmt.Sprintf("http://127.0.0.1:%d/mcp", port),
			},
		},
	}, "", "  ")
	stdioSnippet, _ := json.MarshalIndent(map[string]any{
		"mcpServers": map[string]any{
			"workmesh": map[string]any{
				"type":    "stdio",
				"command": binPath,
				"args":    []string{"mcp"},
			},
		},
	}, "", "  ")

	fmt.Fprintln(stdout, "# Workmesh Studio & Orchestration MCP Configuration")
	fmt.Fprintln(stdout, "# Option 1 (Recommended — Streamable HTTP on running `workmesh serve`, instant hot-reload):")
	if cfg != nil && cfg.TailscaleIP != "" {
		fmt.Fprintf(stdout, "# Tailscale URL also available: http://%s:%d/mcp\n", cfg.TailscaleIP, port)
	}
	fmt.Fprintln(stdout, string(httpSnippet))
	fmt.Fprintln(stdout, "\n# Option 2 (Stdio fallback — auto-detects repo root from binary path):")
	fmt.Fprintln(stdout, string(stdioSnippet))
	return 0
}
