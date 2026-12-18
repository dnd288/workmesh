package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
	"workmesh/internal/runtime"
	"workmesh/internal/server"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
	"workmesh/internal/worker"
)

func runServe(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh serve: load config: %v\n", err)
		return 1
	}

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	portFlag := fs.Int("port", cfg.Port, "HTTP listen port")
	bindFlag := fs.String("bind", cfg.Bind, "Explicit bind IP address (never 0.0.0.0)")
	tailscaleFlag := fs.Bool("tailscale", cfg.Tailscale, "Listen explicitly on both 127.0.0.1 and Tailscale IP")
	dbFlag := fs.String("db", cfg.DBPath, "SQLite database path")
	profilesFlag := fs.String("profiles", cfg.ProfilesPath, "Path to runtime-profiles.yaml")
	playbooksFlag := fs.String("playbooks", cfg.PlaybooksDir, "Path to playbooks directory")
	skillsFlag := fs.String("skills", cfg.SkillsDir, "Path to skills directory")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg.Port = *portFlag
	cfg.Bind = *bindFlag
	cfg.Tailscale = *tailscaleFlag
	cfg.DBPath = *dbFlag
	cfg.ProfilesPath = *profilesFlag
	cfg.PlaybooksDir = *playbooksFlag
	cfg.SkillsDir = *skillsFlag

	if cfg.ProfilesPath != "" {
		rp, err := config.LoadRuntimeProfiles(cfg.ProfilesPath, cfg.SkillsDir)
		if err != nil {
			fmt.Fprintf(stderr, "workmesh serve: load runtime profiles: %v\n", err)
			return 1
		}
		cfg.RuntimeProfiles = rp
	}

	pbMap, _, err := playbook.LoadDir(cfg.PlaybooksDir, cfg.RuntimeProfiles)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh serve: load playbooks from %s: %v\n", cfg.PlaybooksDir, err)
		return 1
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintf(stderr, "workmesh serve: open db %s: %v\n", cfg.DBPath, err)
		return 1
	}
	defer st.Close()

	if n, err := st.MarkStaleRunsInterrupted(context.Background()); err != nil {
		fmt.Fprintf(stderr, "workmesh serve: mark stale runs interrupted: %v\n", err)
		return 1
	} else if n > 0 {
		fmt.Fprintf(stdout, "[workmesh] Marked %d stale active run(s) as INTERRUPTED for resume.\n", n)
	}

	otlp := telemetry.NewClient(cfg.BlazoEndpoint)
	redactor := telemetry.NewRedactor(cfg.CollectSecrets()...)
	opLogger := telemetry.NewOperationalLogger(stderr, redactor)
	tracer := telemetry.NewTracer(telemetry.TracerOpts{
		Store:     st,
		TracesDir: filepath.Join(cfg.DataDir, "traces"),
		OTLP:      otlp,
		Secrets:   cfg.CollectSecrets(),
		Logger:    opLogger,
	})
	wsMgr := executor.NewWorkspaceManager(cfg.DataDir, cfg.SkillsDir)
	chain := executor.NewFallbackChain(cfg, st, wsMgr, otlp)
	chain.SetTracer(tracer)
	chain.SetServerURL(fmt.Sprintf("http://127.0.0.1:%d", cfg.Port))

	inProc := worker.NewInProcessWorker(chain, st)
	workerHub := worker.NewRemoteWorkerHub(inProc, st, cfg)
	primaryEval, fallbackEval, namedEvals := gate.BuildEvaluatorRegistry(cfg)

	engine := runtime.NewEngine(runtime.EngineOpts{
		Store:             st,
		Config:            cfg,
		Playbooks:         pbMap,
		Worker:            workerHub,
		WorkspaceMgr:      wsMgr,
		CommandGate:       gate.NewCommandGateRunner(),
		Evaluator:         primaryEval,
		FallbackEvaluator: fallbackEval,
		NamedEvaluators:   namedEvals,
		Telemetry:         otlp,
		Tracer:            tracer,
		PMInvoker:         runtime.NewDefaultPMInvoker(cfg),
	})

	srv := server.NewServer(server.Deps{
		Config:       cfg,
		Store:        st,
		Engine:       engine,
		Chain:        chain,
		WorkerHub:    workerHub,
		Playbooks:    pbMap,
		WorkspaceMgr: wsMgr,
		Telemetry:    otlp,
		Tracer:       tracer,
	})

	addrs, err := srv.ResolveBindAddresses()
	if err != nil {
		fmt.Fprintf(stderr, "workmesh serve: bind config error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "[workmesh] Loaded %d profiles and %d playbooks; db=%s\n", len(cfg.RuntimeProfiles.Profiles), len(pbMap), cfg.DBPath)
	for _, a := range addrs {
		fmt.Fprintf(stdout, "[workmesh] Listening on http://%s\n", a)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	serveErr := srv.Start(ctx)

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = otlp.Shutdown(shutCtx)

	if serveErr != nil {
		fmt.Fprintf(stderr, "workmesh serve: %v\n", serveErr)
		return 1
	}
	return 0
}
