package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"workmesh/internal/adapter"
	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/export"
	"workmesh/internal/gate"
	"workmesh/internal/mcp"
	"workmesh/internal/playbook"
	"workmesh/internal/runtime"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
	"workmesh/internal/worker"
	"workmesh/web"
)

// Deps configures the Workmesh HTTP control-plane Server.
type Deps struct {
	Config         *config.Config
	Store          *store.Store
	Engine         *runtime.Engine
	BatchRunner    *runtime.BatchRunner
	MentionPlanner *runtime.MentionPlanner
	Chain          *executor.FallbackChain
	Hub            *SSEHub
	WorkerHub      *worker.RemoteWorkerHub
	Playbooks      map[string]playbook.Playbook
	WorkspaceMgr   *executor.WorkspaceManager
	LocalRepo      *adapter.LocalRepoAdapter
	GitHub         *adapter.GitHubAdapter
	CRM            *adapter.NccCrmAdapter
	CVPool         *adapter.CvPoolAdapter
	Mework         *adapter.MeworkAdapter
	Mello          *adapter.MelloSyncAdapter
	Normalizer     *adapter.DocNormalizer
	Exporter       *export.Exporter
	Telemetry      *telemetry.Client
	Tracer         *telemetry.Tracer
}

// Server serves Workmesh REST APIs, SSE streams, worker poll/result routes, and the embedded React SPA.
type Server struct {
	cfgMu          sync.RWMutex
	cfg            *config.Config
	store          *store.Store
	engine         *runtime.Engine
	batchRunner    *runtime.BatchRunner
	mentionPlanner *runtime.MentionPlanner
	chain          *executor.FallbackChain
	hub            *SSEHub
	workerHub      *worker.RemoteWorkerHub
	playbooks      map[string]playbook.Playbook
	playbookList   []playbook.Playbook
	wsMgr          *executor.WorkspaceManager
	localRepo      *adapter.LocalRepoAdapter
	github         *adapter.GitHubAdapter
	crm            *adapter.NccCrmAdapter
	cvPool         *adapter.CvPoolAdapter
	mework         *adapter.MeworkAdapter
	mello          *adapter.MelloSyncAdapter
	normalizer     *adapter.DocNormalizer
	exporter       *export.Exporter
	otlp           *telemetry.Client
	tracer         *telemetry.Tracer
	logger         *slog.Logger
	mcpServer      *mcp.Server
	mux            *http.ServeMux
	distFS         fs.FS

	addrMu      sync.RWMutex
	listenAddrs []string
}

// NewServer constructs a fully wired Workmesh HTTP Server.
func NewServer(deps Deps) *Server {
	cfg := deps.Config
	if cfg == nil {
		cfg = &config.Config{
			Port:        3090,
			Bind:        "127.0.0.1",
			TailscaleIP: "",
			DataDir:     "data",
			CRMMockMode: true,
		}
	}
	hub := deps.Hub
	if hub == nil {
		hub = NewSSEHub()
	}
	norm := deps.Normalizer
	if norm == nil {
		norm = adapter.NewDocNormalizer()
	}
	localRepo := deps.LocalRepo
	if localRepo == nil {
		localRepo = adapter.NewLocalRepoAdapter(norm)
	}
	gh := deps.GitHub
	if gh == nil {
		gh = adapter.NewGitHubAdapterFromConfig(cfg)
	}
	crm := deps.CRM
	if crm == nil {
		crm = adapter.NewNccCrmAdapterFromConfig(cfg)
	}
	cvPool := deps.CVPool
	if cvPool == nil {
		cvPool = adapter.NewCvPoolAdapterFromConfig(cfg, norm)
	}
	mework := deps.Mework
	if mework == nil {
		mework = adapter.NewMeworkAdapterFromConfig(cfg)
	}
	mello := deps.Mello
	if mello == nil {
		mello = adapter.NewMelloSyncAdapterFromConfig(cfg)
	}
	exporter := deps.Exporter
	if exporter == nil {
		exporter = export.NewExporter()
	}
	wsMgr := deps.WorkspaceMgr
	if wsMgr == nil {
		wsMgr = executor.NewWorkspaceManager(cfg.DataDir, cfg.SkillsDir)
	}

	pbs := make(map[string]playbook.Playbook, len(deps.Playbooks))
	pbList := make([]playbook.Playbook, 0, len(deps.Playbooks))
	ids := make([]string, 0, len(deps.Playbooks))
	for id := range deps.Playbooks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		pb := deps.Playbooks[id]
		pbs[id] = pb
		pbList = append(pbList, pb)
	}

	batchRunner := deps.BatchRunner
	if batchRunner == nil && deps.Engine != nil {
		batchRunner = runtime.NewBatchRunner(deps.Engine)
	}
	mentionPlanner := deps.MentionPlanner
	if mentionPlanner == nil && deps.Engine != nil {
		mentionPlanner = runtime.NewMentionPlanner(deps.Engine)
	}

	var distFS fs.FS
	if sub, err := fs.Sub(web.DistFS, "dist"); err == nil {
		distFS = sub
	}

	var tracer *telemetry.Tracer = deps.Tracer
	if tracer == nil && deps.Engine != nil {
		tracer = deps.Engine.Tracer()
	}
	var opLogger *slog.Logger
	if tracer != nil {
		opLogger = tracer.Logger()
	} else {
		opLogger = telemetry.NewOperationalLogger(os.Stderr, nil)
	}

	s := &Server{
		cfg:            cfg,
		store:          deps.Store,
		engine:         deps.Engine,
		batchRunner:    batchRunner,
		mentionPlanner: mentionPlanner,
		chain:          deps.Chain,
		hub:            hub,
		workerHub:      deps.WorkerHub,
		playbooks:      pbs,
		playbookList:   pbList,
		wsMgr:          wsMgr,
		localRepo:      localRepo,
		github:         gh,
		crm:            crm,
		cvPool:         cvPool,
		mework:         mework,
		mello:          mello,
		normalizer:     norm,
		exporter:       exporter,
		otlp:           deps.Telemetry,
		tracer:         tracer,
		logger:         opLogger,
		mux:            http.NewServeMux(),
		distFS:         distFS,
	}
	if s.tracer != nil {
		s.tracer.SetEventSink(s.hub.Publish)
	}
	if s.chain != nil && s.tracer != nil {
		s.chain.SetTracer(s.tracer)
	}

	if s.engine != nil {
		s.engine.SetEventCallback(s.hub.Publish)
		s.engine.SetWaitingHITLCallback(func(ctx context.Context, room domain.Room, summary string) {
			cfg := s.snapshotConfig()
			_, _, _, _, meworkAdp, _ := s.snapshotAdapters()
			if meworkAdp == nil || !meworkAdp.IsConfigured() {
				return
			}
			pending := 0
			if findings, err := s.store.ListFindings(ctx, room.ID); err == nil {
				for _, f := range findings {
					if f.Status == domain.FindingOpen || f.Status == domain.FindingNeedsHITL {
						pending++
					}
				}
			}
			host := cfg.Bind
			if host == "" {
				host = "127.0.0.1"
			}
			if cfg.Tailscale && cfg.TailscaleIP != "" {
				host = cfg.TailscaleIP
			}
			uiURL := fmt.Sprintf("http://%s:%d/?room=%s", host, cfg.Port, room.ID)
			_ = meworkAdp.SendHITLWebhook(ctx, room, uiURL, pending, summary)
		})
	}

	dataDir := cfg.DataDir
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "data"
	}
	s.mcpServer = mcp.NewServerWithOptions(mcp.ServerOptions{
		Store:     deps.Store,
		TracesDir: filepath.Join(dataDir, "traces"),
		GetConfig: s.snapshotConfig,
		OnReload: func(_ context.Context) error {
			return s.ReloadRuntime(nil, nil)
		},
		OnCreateRoom: func(ctx context.Context, payload map[string]any) (any, error) {
			raw, err := json.Marshal(payload)
			if err != nil {
				return nil, err
			}
			var req createRoomIntake
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			room, children, run, _, err := s.createRoomFromIntake(ctx, req)
			if err != nil {
				return nil, err
			}
			resp := map[string]any{"room": room}
			if len(children) > 0 {
				resp["childRooms"] = children
			}
			if run != nil {
				resp["run"] = run
			}
			return resp, nil
		},
		OnStartRun: func(ctx context.Context, roomID, stageID, triggerPrompt string) (any, error) {
			run, _, err := s.startRoomRun(ctx, roomID, stageID, triggerPrompt)
			if err != nil {
				return nil, err
			}
			return map[string]any{"run": run}, nil
		},
		OnUpdateSharedContext: func(ctx context.Context, roomID, updatedBy, summary string, data domain.SharedContextData) (domain.SharedContextSnapshot, error) {
			if s.engine != nil {
				return s.engine.UpdateSharedContext(ctx, roomID, updatedBy, summary, data)
			}
			snap := domain.SharedContextSnapshot{
				RoomID:       roomID,
				UpdatedBy:    updatedBy,
				TriggerStage: "mcp_update",
				Summary:      summary,
				Data:         data,
				RenderedMD:   runtime.RenderSharedContextMD(data, 16*1024),
				NeutralMD:    runtime.RenderNeutralReviewerContextMD(data, 16*1024),
			}
			if err := s.store.SaveSharedContextNextVersion(ctx, &snap); err != nil {
				return domain.SharedContextSnapshot{}, err
			}
			s.hub.Publish(domain.SSEEvent{Type: "context.updated", RoomID: roomID, Payload: snap})
			return snap, nil
		},
		ListCLIModels: func(ctx context.Context, executor string) any {
			return s.listCLIModelCatalog(ctx, executor)
		},
	})

	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	m := s.mux

	// System, Settings & Metadata
	m.HandleFunc("GET /api/health", s.handleHealth)
	m.HandleFunc("GET /api/runtime-profiles", s.handleRuntimeProfiles)
	m.HandleFunc("GET /api/playbooks", s.handlePlaybooks)
	m.HandleFunc("GET /api/settings", s.handleGetSettings)
	m.HandleFunc("POST /api/settings/reload", s.handleReloadSettings)
	m.HandleFunc("POST /api/settings/sync-host-runners", s.handleSyncHostRunners)
	m.HandleFunc("PUT /api/settings/secrets", s.handleSaveSecrets)
	m.HandleFunc("PUT /api/settings/profiles", s.handleSaveProfiles)
	m.HandleFunc("PUT /api/settings/playbooks/{id}", s.handleUpsertPlaybook)
	m.HandleFunc("DELETE /api/settings/playbooks/{id}", s.handleDeletePlaybook)
	m.HandleFunc("PUT /api/settings/playbooks/{id}/roles", s.handleUpdatePlaybookRoles)
	m.HandleFunc("PUT /api/settings/playbooks/{id}/roles/{roleId}", s.handleUpsertPlaybookRole)
	m.HandleFunc("DELETE /api/settings/playbooks/{id}/roles/{roleId}", s.handleDeletePlaybookRole)
	m.HandleFunc("PUT /api/settings/skills/{slug}", s.handleSaveSkill)
	m.HandleFunc("POST /api/settings/skills/import-host", s.handleImportHostSkill)
	m.HandleFunc("DELETE /api/settings/skills/{slug}", s.handleDeleteSkill)
	m.HandleFunc("POST /api/settings/test", s.handleTestSetting)
	m.HandleFunc("GET /api/settings/cli-models", s.handleListCLIModels)
	m.HandleFunc("GET /api/crm/deals", s.handleCrmDeals)

	// Rooms & Runs
	m.HandleFunc("GET /api/rooms", s.handleListRooms)
	m.HandleFunc("POST /api/rooms", s.handleCreateRoom)
	m.HandleFunc("GET /api/rooms/{id}", s.handleGetRoom)
	m.HandleFunc("DELETE /api/rooms/{id}", s.handleDeleteRoom)
	m.HandleFunc("POST /api/rooms/{id}/evidence", s.handleAddEvidence)
	m.HandleFunc("POST /api/rooms/{id}/runs", s.handleStartRun)
	m.HandleFunc("POST /api/rooms/{id}/runs/{runId}/resume", s.handleResumeRun)
	m.HandleFunc("POST /api/rooms/{id}/runs/{runId}/finish-early", s.handleFinishRunEarly)
	m.HandleFunc("POST /api/rooms/{id}/runs/{runId}/cancel", s.handleCancelRun)
	m.HandleFunc("GET /api/rooms/{id}/attempts", s.handleListAttempts)
	m.HandleFunc("GET /api/rooms/{id}/runs/{runId}/trace", s.handleGetRunTrace)
	m.HandleFunc("GET /api/rooms/{id}/runs/{runId}/trace/payload", s.handleGetTracePayload)
	m.HandleFunc("GET /api/rooms/{id}/runs/{runId}/trace/analyze", s.handleAnalyzeRunTrace)
	m.HandleFunc("GET /api/rooms/{id}/runs/{runId}/trace/export", s.handleExportRunTrace)
	m.HandleFunc("GET /api/rooms/{id}/trace/compare", s.handleCompareRoomTraces)
	m.HandleFunc("GET /api/traces/compare", s.handleCompareTracesGlobal)

	// Debate, Diff, Export, Messages, Decisions & Approval
	m.HandleFunc("GET /api/rooms/{id}/diff", s.handleDiff)
	m.HandleFunc("GET /api/rooms/{id}/artifacts/{key}/export", s.handleExportArtifact)
	m.HandleFunc("GET /api/rooms/{id}/shared-context", s.handleGetSharedContext)
	m.HandleFunc("PUT /api/rooms/{id}/shared-context", s.handleUpdateSharedContext)
	m.HandleFunc("POST /api/rooms/{id}/messages", s.handlePostMessage)
	m.HandleFunc("POST /api/rooms/{id}/decisions", s.handlePostDecision)
	m.HandleFunc("POST /api/rooms/{id}/approve", s.handleApproveRoom)
	m.HandleFunc("GET /api/analytics/model-roi", s.handleModelROI)

	// Scoped `workmesh step` endpoints
	m.HandleFunc("POST /api/rooms/{id}/step/message", s.handleStepMessage)
	m.HandleFunc("POST /api/rooms/{id}/step/finding", s.handleStepFinding)
	m.HandleFunc("POST /api/rooms/{id}/step/artifact", s.handleStepArtifact)
	m.HandleFunc("POST /api/rooms/{id}/step/resolve", s.handleStepResolve)
	m.HandleFunc("GET /api/rooms/{id}/step/evidence", s.handleStepEvidence)
	m.HandleFunc("POST /api/rooms/{id}/step/delegate", s.handleStepDelegate)
	m.HandleFunc("POST /api/rooms/{id}/step/run-gate", s.handleStepRunGate)
	m.HandleFunc("POST /api/rooms/{id}/step/synthesize", s.handleStepSynthesize)

	// Webhooks & MCP Streamable HTTP
	m.HandleFunc("POST /api/webhooks/mework", s.handleMeworkWebhook)
	if s.mcpServer != nil {
		m.Handle("/mcp", s.mcpServer)
	}

	// SSE stream
	m.HandleFunc("GET /api/rooms/{id}/stream", s.handleRoomStream)

	// Worker hub routes
	if s.workerHub != nil {
		s.workerHub.RegisterHTTPRoutes(m)
		m.HandleFunc("GET /api/workers", s.workerHub.HandleList)
	} else {
		m.HandleFunc("GET /api/workers", s.handleFallbackWorkersList)
	}

	// SPA + API 404 fallback
	m.HandleFunc("/", s.handleSPAFallback)
}

func (s *Server) handleFallbackWorkersList(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusOK, map[string]any{"workers": []domain.Worker{}})
		return
	}
	list, err := s.store.ListWorkers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workers": list})
}

// Handler returns the root http.Handler (suitable for httptest.Server).
func (s *Server) Handler() http.Handler {
	return s.withOperationalLogging(s.mux)
}

// Hub returns the server's per-room SSEHub.
func (s *Server) Hub() *SSEHub {
	return s.hub
}

// ListenAddrs returns the bound TCP addresses once Start has opened its listeners.
func (s *Server) ListenAddrs() []string {
	s.addrMu.RLock()
	defer s.addrMu.RUnlock()
	out := make([]string, len(s.listenAddrs))
	copy(out, s.listenAddrs)
	return out
}

func (s *Server) snapshotConfig() *config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

func (s *Server) getPlaybook(id string) (playbook.Playbook, bool) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	pb, ok := s.playbooks[id]
	return pb, ok
}

func (s *Server) snapshotPlaybooks() (map[string]playbook.Playbook, []playbook.Playbook) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	m := make(map[string]playbook.Playbook, len(s.playbooks))
	for k, v := range s.playbooks {
		m[k] = v
	}
	list := make([]playbook.Playbook, len(s.playbookList))
	copy(list, s.playbookList)
	return m, list
}

func (s *Server) snapshotAdapters() (
	*adapter.LocalRepoAdapter,
	*adapter.GitHubAdapter,
	*adapter.NccCrmAdapter,
	*adapter.CvPoolAdapter,
	*adapter.MeworkAdapter,
	*adapter.MelloSyncAdapter,
) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.localRepo, s.github, s.crm, s.cvPool, s.mework, s.mello
}

// ReloadRuntime refreshes env vars, adapters, FallbackChain, and Engine evaluators/playbooks atomically.
func (s *Server) ReloadRuntime(updatedRP *config.RuntimeProfilesConfig, updatedPB *playbook.Playbook) error {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	var cfgCopy config.Config
	if s.cfg != nil {
		cfgCopy = *s.cfg
	}
	cfgCopy.RefreshFromEnv()
	if updatedRP != nil {
		cfgCopy.RuntimeProfiles = *updatedRP
	} else if cfgCopy.ProfilesPath != "" {
		if _, err := os.Stat(cfgCopy.ProfilesPath); err == nil {
			rp, err := config.LoadRuntimeProfiles(cfgCopy.ProfilesPath, cfgCopy.SkillsDir)
			if err != nil {
				return err
			}
			cfgCopy.RuntimeProfiles = rp
		}
	}

	nextPBs := make(map[string]playbook.Playbook, len(s.playbooks))
	for k, v := range s.playbooks {
		nextPBs[k] = v
	}
	if cfgCopy.PlaybooksDir != "" {
		if _, err := os.Stat(cfgCopy.PlaybooksDir); err == nil {
			loaded, _, err := playbook.LoadDir(cfgCopy.PlaybooksDir, cfgCopy.RuntimeProfiles)
			if err == nil {
				nextPBs = loaded
			}
		}
	}
	if updatedPB != nil {
		nextPBs[updatedPB.ID] = *updatedPB
	}

	ids := make([]string, 0, len(nextPBs))
	for id := range nextPBs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	nextList := make([]playbook.Playbook, 0, len(ids))
	for _, id := range ids {
		nextList = append(nextList, nextPBs[id])
	}

	s.cfg = &cfgCopy
	s.playbooks = nextPBs
	s.playbookList = nextList
	s.github = adapter.NewGitHubAdapterFromConfig(&cfgCopy)
	s.crm = adapter.NewNccCrmAdapterFromConfig(&cfgCopy)
	s.cvPool = adapter.NewCvPoolAdapterFromConfig(&cfgCopy, s.normalizer)
	s.mework = adapter.NewMeworkAdapterFromConfig(&cfgCopy)
	s.mello = adapter.NewMelloSyncAdapterFromConfig(&cfgCopy)

	if s.chain != nil {
		s.chain.UpdateConfig(&cfgCopy)
	}
	if s.engine != nil {
		primaryEval, fallbackEval := gate.BuildEvaluators(&cfgCopy)
		s.engine.UpdateRuntime(&cfgCopy, nextPBs, primaryEval, fallbackEval)
	}
	return nil
}

// ResolveBindAddresses returns the explicit host:port addresses that Start will bind.
// It never permits wildcard 0.0.0.0/:: and deduplicates addresses in --tailscale mode.
func (s *Server) ResolveBindAddresses() ([]string, error) {
	cfg := s.snapshotConfig()
	port := cfg.Port
	if port < 0 {
		return nil, fmt.Errorf("invalid port %d", port)
	}
	portStr := strconv.Itoa(port)

	bind := strings.TrimSpace(cfg.Bind)
	if bind == "" {
		bind = "127.0.0.1"
	}
	if bind == "0.0.0.0" || bind == "::" || bind == "[::]" {
		return nil, fmt.Errorf("wildcard bind %q is forbidden; bind explicitly or use --tailscale", bind)
	}

	if !cfg.Tailscale {
		return []string{net.JoinHostPort(bind, portStr)}, nil
	}

	seen := make(map[string]bool)
	var hosts []string
	addHost := func(h string) error {
		h = strings.TrimSpace(h)
		if h == "" {
			return nil
		}
		if h == "0.0.0.0" || h == "::" || h == "[::]" {
			return fmt.Errorf("wildcard bind %q is forbidden in --tailscale mode", h)
		}
		if !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
		return nil
	}

	if err := addHost("127.0.0.1"); err != nil {
		return nil, err
	}
	if err := addHost(bind); err != nil {
		return nil, err
	}
	tsIP := strings.TrimSpace(cfg.TailscaleIP)
	if tsIP == "" {
		tsIP = config.DetectTailscaleIP()
	}
	if err := addHost(tsIP); err != nil {
		return nil, err
	}

	addrs := make([]string, 0, len(hosts))
	for _, h := range hosts {
		addrs = append(addrs, net.JoinHostPort(h, portStr))
	}
	return addrs, nil
}

// Start binds explicit listener(s) and serves until ctx is cancelled, shutting down gracefully.
func (s *Server) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	addrs, err := s.ResolveBindAddresses()
	if err != nil {
		return err
	}

	listeners := make([]net.Listener, 0, len(addrs))
	boundAddrs := make([]string, 0, len(addrs))
	for _, addr := range addrs {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			for _, openLn := range listeners {
				_ = openLn.Close()
			}
			return fmt.Errorf("listen on %s: %w", addr, err)
		}
		listeners = append(listeners, ln)
		boundAddrs = append(boundAddrs, ln.Addr().String())
	}

	s.addrMu.Lock()
	s.listenAddrs = boundAddrs
	s.addrMu.Unlock()

	httpSrv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// WriteTimeout intentionally 0 for long-lived SSE streams.
	}

	errCh := make(chan error, len(listeners))
	var wg sync.WaitGroup
	for _, ln := range listeners {
		wg.Add(1)
		go func(l net.Listener) {
			defer wg.Done()
			if err := httpSrv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("serve %s: %w", l.Addr().String(), err)
			}
		}(ln)
	}

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-errCh:
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
	wg.Wait()

	return serveErr
}

func (s *Server) handleSPAFallback(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		writeError(w, http.StatusNotFound, "API endpoint not found")
		return
	}
	if s.distFS == nil {
		writeError(w, http.StatusNotFound, "frontend bundle not available")
		return
	}

	clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if clean != "" && clean != "." {
		if f, err := s.distFS.Open(clean); err == nil {
			stat, serr := f.Stat()
			if serr == nil && !stat.IsDir() {
				if rs, ok := f.(io.ReadSeeker); ok {
					defer f.Close()
					if ct := mime.TypeByExtension(filepath.Ext(clean)); ct != "" {
						w.Header().Set("Content-Type", ct)
					}
					if strings.HasPrefix(clean, "assets/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					} else {
						w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
					}
					http.ServeContent(w, r, stat.Name(), stat.ModTime(), rs)
					return
				}
			}
			_ = f.Close()
		}
	}

	serveIndexHTML(w, s.distFS)
}

func serveIndexHTML(w http.ResponseWriter, distFS fs.FS) {
	f, err := distFS.Open("index.html")
	if err != nil {
		writeError(w, http.StatusNotFound, "index.html not found")
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func writeStoreErr(w http.ResponseWriter, err error, entity string) {
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("%s not found", entity))
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

func decodeJSONBody(r *http.Request, dst any, allowEmpty bool) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("empty request body")
	}
	return json.Unmarshal([]byte(trimmed), dst)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
