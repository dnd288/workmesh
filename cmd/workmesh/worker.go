package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/worker"
)

func runWorker(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh worker: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	serverFlag := fs.String("server", strings.TrimSpace(os.Getenv("WORKMESH_SERVER_URL")), "Workmesh control-plane server URL (required)")
	idFlag := fs.String("id", "", "Worker ID (defaults to wkr_<hostname>)")
	nameFlag := fs.String("name", "", "Worker display name")
	capsFlag := fs.String("capabilities", "claude,agy,opencode,codex,pi,muse,omp", "Comma-separated worker capabilities")
	secretFlag := fs.String("secret", cfg.HMACSecret, "HMAC-SHA256 shared secret")
	dataDirFlag := fs.String("data-dir", "", "Worker scratch/worktree data directory")
	skillsDirFlag := fs.String("skills-dir", cfg.SkillsDir, "Skills directory")
	pollFlag := fs.Duration("poll-timeout", 15*time.Second, "Long-poll timeout")
	hbFlag := fs.Duration("heartbeat", 15*time.Second, "Heartbeat interval")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	serverURL := strings.TrimSpace(*serverFlag)
	if serverURL == "" {
		fmt.Fprintln(stderr, "workmesh worker: --server <url> is required")
		return 2
	}

	var caps []string
	for _, c := range strings.Split(*capsFlag, ",") {
		c = strings.TrimSpace(c)
		if c != "" {
			caps = append(caps, c)
		}
	}

	agent := worker.NewWorkerAgent(worker.WorkerAgentConfig{
		ID:                strings.TrimSpace(*idFlag),
		DisplayName:       strings.TrimSpace(*nameFlag),
		ServerURL:         serverURL,
		Capabilities:      caps,
		HMACSecret:        strings.TrimSpace(*secretFlag),
		DataDir:           strings.TrimSpace(*dataDirFlag),
		SkillsDir:         strings.TrimSpace(*skillsDirFlag),
		SelfBinPath:       cfg.SelfBinPath,
		PollTimeout:       *pollFlag,
		HeartbeatInterval: *hbFlag,
	})

	fmt.Fprintf(stdout, "[workmesh worker] id=%s server=%s capabilities=%v\n", agent.ID(), serverURL, caps)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := agent.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "workmesh worker: %v\n", err)
		return 1
	}
	return 0
}
