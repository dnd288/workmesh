package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"workmesh/internal/config"
	"workmesh/internal/setup"
)

func runSetup(args []string, stdout, stderr io.Writer) int {
	return runSetupWithIO(args, os.Stdin, stdout, stderr)
}

func runSetupWithIO(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(stderr)

	yesShort := fs.Bool("y", false, "Accept defaults without interactive prompts")
	yesLong := fs.Bool("yes", false, "Accept defaults without interactive prompts")
	dryRun := fs.Bool("dry-run", false, "Preview all changes without modifying any files")
	harnessesFlag := fs.String("harnesses", "", "Comma-separated harnesses to install (e.g. agy,universal,claude,opencode,omp,codex,cursor)")
	transportFlag := fs.String("transport", "http", "MCP transport: http or stdio")
	portFlag := fs.Int("port", 3090, "Workmesh HTTP/MCP server port")
	syncRunnersFlag := fs.Bool("sync-runners", true, "Sync host-ready runners into configs/runtime-profiles.yaml")
	copyFlag := fs.Bool("copy", false, "Copy SKILL.md files instead of symlinking")
	plainFlag := fs.Bool("plain", false, "Use plain numbered prompts instead of ANSI interactive TUI")
	rootFlag := fs.String("root", "", "Workmesh workspace root directory (auto-detected if omitted)")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	autoYes := *yesShort || *yesLong
	transport := strings.ToLower(strings.TrimSpace(*transportFlag))
	if transport != "http" && transport != "stdio" {
		fmt.Fprintf(stderr, "workmesh setup: invalid --transport %q (must be http or stdio)\n", *transportFlag)
		return 2
	}

	port := *portFlag
	if port <= 0 {
		port = 3090
	}

	root := resolveSetupRoot(*rootFlag)
	if root == "" {
		fmt.Fprintln(stderr, "workmesh setup: could not locate Workmesh repo root (pass --root /path/to/workmesh)")
		return 1
	}

	// Load repo secrets (.env and data/secrets.env) before scanning API runner readiness.
	config.LoadEnvFiles(false, filepath.Join(root, ".env"), filepath.Join(root, "data", "secrets.env"))

	homeDir, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		fmt.Fprintf(stderr, "workmesh setup: resolve home dir: %v\n", err)
		return 1
	}

	binPath := "workmesh"
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			binPath = resolved
		} else {
			binPath = exe
		}
	}

	harnesses := setup.DetectHarnesses(homeDir)
	candidates := config.DiscoverHostCandidates()

	ui := setup.NewPromptUI(stdin, stdout, *plainFlag)
	ui.RenderBanner(
		"Workmesh Setup — Vibe-Code Harness Kit",
		"Plug Skills + Agent + MCP into your CLI; Web UI is Display & HITL",
	)

	// Host detection overview table
	var hostRows []setup.HostRow
	for _, h := range harnesses {
		hostRows = append(hostRows, setup.HostRow{
			ID:            h.ID,
			Name:          h.Label,
			BinaryFound:   h.Detected,
			Authenticated: h.Ready,
			Ready:         h.Ready,
			Badge:         h.Badge,
			Reason:        h.Reason,
		})
	}
	ui.RenderHostTable(hostRows)

	// Parse optional --harnesses filter
	harnessOverride := map[string]bool{}
	hasHarnessOverride := strings.TrimSpace(*harnessesFlag) != ""
	if hasHarnessOverride {
		for _, tok := range strings.Split(*harnessesFlag, ",") {
			if id := strings.ToLower(strings.TrimSpace(tok)); id != "" {
				harnessOverride[id] = true
			}
		}
		for id := range harnessOverride {
			if !hasHarnessID(harnesses, id) {
				fmt.Fprintf(stderr, "workmesh setup: unknown harness %q (valid: agy, claude, opencode, omp, codex, cursor, universal)\n", id)
				return 2
			}
		}
	}

	var chosenHarnesses []setup.HarnessInfo
	var chosenRunnerIDs []string
	syncRunners := *syncRunnersFlag

	if autoYes {
		for _, h := range harnesses {
			if hasHarnessOverride {
				if harnessOverride[h.ID] {
					chosenHarnesses = append(chosenHarnesses, h)
				}
			} else if h.Preselect {
				chosenHarnesses = append(chosenHarnesses, h)
			}
		}
		if syncRunners {
			for _, c := range candidates {
				if c.Ready {
					chosenRunnerIDs = append(chosenRunnerIDs, c.ProfileID)
				}
			}
		}
	} else {
		// Step 1: Select Harnesses
		harnessOpts := make([]setup.Option, 0, len(harnesses))
		for _, h := range harnesses {
			checked := h.Preselect
			if hasHarnessOverride {
				checked = harnessOverride[h.ID]
			}
			harnessOpts = append(harnessOpts, setup.Option{
				ID:          h.ID,
				Label:       h.Label,
				Badge:       h.Badge,
				BadgeTone:   h.BadgeTone,
				Description: h.Description,
				Checked:     checked,
			})
		}
		selectedHarnessIDs, err := ui.MultiSelect(
			"[1/4] Bạn muốn cài Workmesh MCP + Skills + Agent vào những harness nào?",
			"Chỉ các harness sẵn sàng trên máy được tick sẵn; bạn có thể bật/tắt tùy ý.",
			harnessOpts,
		)
		if err != nil {
			if setup.IsErrCanceled(err) {
				fmt.Fprintln(stdout, "Đã hủy cài đặt — không có file nào bị thay đổi.")
				return 0
			}
			fmt.Fprintf(stderr, "workmesh setup: %v\n", err)
			return 1
		}
		chosenMap := map[string]bool{}
		for _, id := range selectedHarnessIDs {
			chosenMap[id] = true
		}
		for _, h := range harnesses {
			if chosenMap[h.ID] {
				chosenHarnesses = append(chosenHarnesses, h)
			}
		}

		// Step 2: Select Transport
		defaultTransportIdx := 0
		if transport == "stdio" {
			defaultTransportIdx = 1
		}
		chosenTransport, err := ui.SingleSelect(
			"[2/4] Chọn cách kết nối Workmesh MCP?",
			"",
			[]setup.Option{
				{
					ID:          "http",
					Label:       fmt.Sprintf("Streamable HTTP (http://127.0.0.1:%d/mcp)", port),
					Badge:       "Recommended",
					BadgeTone:   "ok",
					Description: "Tức thì hot-reload khi `workmesh serve` đang chạy",
				},
				{
					ID:          "stdio",
					Label:       "Stdio (`workmesh mcp`)",
					Badge:       "Offline",
					BadgeTone:   "dim",
					Description: "Tự spawn subprocess theo CLI, không cần bật daemon trước",
				},
			},
			defaultTransportIdx,
		)
		if err != nil {
			if setup.IsErrCanceled(err) {
				fmt.Fprintln(stdout, "Đã hủy cài đặt — không có file nào bị thay đổi.")
				return 0
			}
			fmt.Fprintf(stderr, "workmesh setup: %v\n", err)
			return 1
		}
		transport = chosenTransport

		// Step 3: Select Host Runners to sync
		if syncRunners {
			runnerOpts := make([]setup.Option, 0, len(candidates))
			for _, c := range candidates {
				badge := "NOT FOUND"
				tone := "dim"
				if c.Ready {
					badge = "READY"
					tone = "ok"
				} else if strings.HasSuffix(c.ProfileID, "_api") {
					badge = "KEY UNSET"
					tone = "dim"
				} else if c.BinaryFound {
					badge = "NOT LOGGED IN"
					tone = "warn"
				}
				runnerOpts = append(runnerOpts, setup.Option{
					ID:          c.ProfileID,
					Label:       c.ProfileID,
					Badge:       badge,
					BadgeTone:   tone,
					Description: c.Reason,
					Checked:     c.Ready,
				})
			}
			selectedRunners, err := ui.MultiSelect(
				"[3/4] Đồng bộ Runners sẵn sàng vào configs/runtime-profiles.yaml?",
				"Mỗi harness 1 runner chuẩn; bỏ chọn tất cả nếu muốn giữ nguyên file hiện tại.",
				runnerOpts,
			)
			if err != nil {
				if setup.IsErrCanceled(err) {
					fmt.Fprintln(stdout, "Đã hủy cài đặt — không có file nào bị thay đổi.")
					return 0
				}
				fmt.Fprintf(stderr, "workmesh setup: %v\n", err)
				return 1
			}
			chosenRunnerIDs = selectedRunners
			if len(chosenRunnerIDs) == 0 {
				syncRunners = false
			}
		}
	}

	if len(chosenHarnesses) == 0 && (!syncRunners || len(chosenRunnerIDs) == 0) {
		fmt.Fprintln(stdout, "Không có thay đổi nào được chọn. Thoát.")
		return 0
	}

	plan := setup.InstallPlan{
		HomeDir:      homeDir,
		WorkmeshRoot: root,
		BinaryPath:   binPath,
		Port:         port,
		Transport:    transport,
		Harnesses:    chosenHarnesses,
		RunnerIDs:    chosenRunnerIDs,
		SyncRunners:  syncRunners && len(chosenRunnerIDs) > 0,
		CopySkills:   *copyFlag,
		DryRun:       *dryRun,
		ProfilesPath: filepath.Join(root, "configs", "runtime-profiles.yaml"),
		PlaybooksDir: filepath.Join(root, "playbooks"),
		SkillsSrcDir: filepath.Join(root, "skills"),
	}

	// Step 4: Preview & Confirm
	fmt.Fprintln(stdout, "[4/4] Kế hoạch thay đổi:")
	for _, line := range plan.PreviewLines() {
		fmt.Fprintf(stdout, "  • %s\n", line)
	}
	fmt.Fprintln(stdout)

	if !autoYes {
		ok, err := ui.Confirm("Tiến hành cài đặt?", true)
		if err != nil || !ok {
			fmt.Fprintln(stdout, "Đã hủy cài đặt — không có file nào bị thay đổi.")
			return 0
		}
	}

	result, err := setup.Apply(plan)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh setup failed: %v\n", err)
		return 1
	}

	fmt.Fprintln(stdout, "Kết quả:")
	for _, act := range result.Actions {
		prefix := "✓"
		if act.DryRun {
			prefix = "[DRY-RUN]"
		}
		fmt.Fprintf(stdout, "  %s %-24s %s (%s)\n", prefix, act.Action, act.Target, act.Detail)
	}
	for _, rb := range result.ReboundRoles {
		fmt.Fprintf(stdout, "  ↻ Rebound %s.@%s: %s -> %s\n", rb.PlaybookID, rb.RoleID, rb.From, rb.To)
	}
	if result.Reloaded {
		fmt.Fprintf(stdout, "  ✓ Live Server: %s\n", result.ReloadNote)
	} else if result.ReloadNote != "" {
		fmt.Fprintf(stdout, "  • Live Server: %s\n", result.ReloadNote)
	}

	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Bước tiếp theo:")
	fmt.Fprintf(stdout, "  1. Khởi động / kiểm tra Web UI (Display & HITL): http://127.0.0.1:%d\n", port)
	fmt.Fprintf(stdout, "     (hoặc chạy `workmesh serve --tailscale --port %d`)\n", port)
	fmt.Fprintln(stdout, "  2. Chat để tạo/sửa Playbook, Agent & Skill trong harness bạn vừa cài:")
	fmt.Fprintln(stdout, "     - Antigravity: `agy --agent workmesh-builder`")
	fmt.Fprintln(stdout, "     - Claude/OpenCode/OMP/Codex: hỏi agent dùng skill `workmesh-brainstorm` hoặc `workmesh-run`")
	return 0
}

func resolveSetupRoot(explicitRoot string) string {
	candidates := []string{}
	if r := strings.TrimSpace(explicitRoot); r != "" {
		if abs, err := filepath.Abs(r); err == nil {
			candidates = append(candidates, abs)
		} else {
			candidates = append(candidates, r)
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, cwd)
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
			exe = resolved
		}
		candidates = append(candidates, filepath.Dir(exe))
	}

	for _, c := range candidates {
		if isWorkmeshRoot(c) {
			return c
		}
	}
	return ""
}

func isWorkmeshRoot(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	skillInfo, err := os.Stat(filepath.Join(dir, "skills", "workmesh-brainstorm", "SKILL.md"))
	return err == nil && !skillInfo.IsDir()
}

func hasHarnessID(list []setup.HarnessInfo, id string) bool {
	for _, h := range list {
		if h.ID == id {
			return true
		}
	}
	return false
}
