package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/debate"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
	"workmesh/internal/worker"
)

const defaultFinishGracePeriod = 15 * time.Second

// EngineOpts configures the playbook DAG runtime Engine.
type EngineOpts struct {
	Store             *store.Store
	Config            *config.Config
	Playbooks         map[string]playbook.Playbook
	Worker            worker.WorkerTransport
	WorkspaceMgr      *executor.WorkspaceManager
	CommandGate       *gate.CommandGateRunner
	Evaluator         gate.EvaluatorProvider
	FallbackEvaluator gate.EvaluatorProvider
	NamedEvaluators   map[string]gate.EvaluatorProvider
	Telemetry         *telemetry.Client
	Tracer            *telemetry.Tracer
	Extractor         *executor.OutputExtractor
	PMInvoker         PMInvoker
	LeadHTTPClient    *http.Client
	OnEvent           func(domain.SSEEvent)
	OnWaitingHITL     func(ctx context.Context, room domain.Room, summary string)
	FinishGracePeriod time.Duration
}

// RunOpts configures a StartRun invocation.
type RunOpts struct {
	TriggerKind   string
	TriggerPrompt string
	StageID       string
	Async         bool
}

// Engine executes playbook YAML DAGs purely from stage definitions and templates.
type Engine struct {
	store             *store.Store
	cfg               *config.Config
	playbooks         map[string]playbook.Playbook
	worker            worker.WorkerTransport
	wsMgr             *executor.WorkspaceManager
	cmdGate           *gate.CommandGateRunner
	evaluator         gate.EvaluatorProvider
	fallbackEvaluator gate.EvaluatorProvider
	namedEvaluators   map[string]gate.EvaluatorProvider
	otlp              *telemetry.Client
	tracer            *telemetry.Tracer
	extractor         *executor.OutputExtractor
	pmInvoker         PMInvoker
	leadHTTPClient    *http.Client
	onEvent           func(domain.SSEEvent)
	onWaitingHITL     func(ctx context.Context, room domain.Room, summary string)
	FinishGracePeriod time.Duration

	cfgMu             sync.RWMutex
	mu                sync.Mutex
	activeRuns        map[string]*activeRunState
	activeSupervisors map[string]*supervisorSession
}

// NewEngine constructs a DAG runtime Engine with sensible defaults.
func NewEngine(opts EngineOpts) *Engine {
	grace := opts.FinishGracePeriod
	if grace <= 0 {
		grace = defaultFinishGracePeriod
	}

	dataDir := "data"
	skillsDir := ""
	if opts.Config != nil {
		if strings.TrimSpace(opts.Config.DataDir) != "" {
			dataDir = opts.Config.DataDir
		}
		skillsDir = opts.Config.SkillsDir
	}

	wsMgr := opts.WorkspaceMgr
	if wsMgr == nil {
		wsMgr = executor.NewWorkspaceManager(dataDir, skillsDir)
	}

	cmdGate := opts.CommandGate
	if cmdGate == nil {
		cmdGate = gate.NewCommandGateRunner()
	}

	extractor := opts.Extractor
	if extractor == nil {
		var repairProf *config.ProfileConfig
		if opts.Config != nil {
			repairProf = pickRepairProfile(opts.Config)
		}
		extractor = executor.NewOutputExtractor(opts.Store, repairProf)
	}

	pbs := make(map[string]playbook.Playbook, len(opts.Playbooks))
	for k, v := range opts.Playbooks {
		pbs[k] = v
	}

	named := make(map[string]gate.EvaluatorProvider, len(opts.NamedEvaluators))
	for k, v := range opts.NamedEvaluators {
		named[k] = v
	}

	eng := &Engine{
		store:             opts.Store,
		cfg:               opts.Config,
		playbooks:         pbs,
		worker:            opts.Worker,
		wsMgr:             wsMgr,
		cmdGate:           cmdGate,
		evaluator:         opts.Evaluator,
		fallbackEvaluator: opts.FallbackEvaluator,
		namedEvaluators:   named,
		otlp:              opts.Telemetry,
		tracer:            opts.Tracer,
		extractor:         extractor,
		pmInvoker:         opts.PMInvoker,
		leadHTTPClient:    opts.LeadHTTPClient,
		onEvent:           opts.OnEvent,
		onWaitingHITL:     opts.OnWaitingHITL,
		FinishGracePeriod: grace,
		activeRuns:        make(map[string]*activeRunState),
		activeSupervisors: make(map[string]*supervisorSession),
	}
	if eng.tracer == nil && opts.Store != nil {
		eng.tracer = telemetry.NewTracer(telemetry.TracerOpts{
			Store:     opts.Store,
			TracesDir: filepath.Join(dataDir, "traces"),
			OTLP:      opts.Telemetry,
			Secrets:   opts.Config.CollectSecrets(),
			OnEvent:   eng.emitEvent,
		})
	} else if eng.tracer != nil && opts.OnEvent != nil {
		eng.tracer.SetEventSink(eng.emitEvent)
	}
	return eng
}

// Tracer returns the Engine's unified telemetry Tracer.
func (e *Engine) Tracer() *telemetry.Tracer {
	if e == nil {
		return nil
	}
	return e.tracer
}

// SetEventCallback updates the SSE event handler on the Engine.
func (e *Engine) SetEventCallback(fn func(domain.SSEEvent)) {
	e.mu.Lock()
	e.onEvent = fn
	e.mu.Unlock()
	if e.tracer != nil {
		e.tracer.SetEventSink(e.emitEvent)
	}
}

// SetWaitingHITLCallback updates the HITL waiting callback on the Engine.
func (e *Engine) SetWaitingHITLCallback(fn func(ctx context.Context, room domain.Room, summary string)) {
	e.mu.Lock()
	e.onWaitingHITL = fn
	e.mu.Unlock()
}

// UpdateRuntime hot-reloads runtime config, playbooks, and System 1 evaluators cleanly.
func (e *Engine) UpdateRuntime(cfg *config.Config, playbooks map[string]playbook.Playbook, primaryEval, fallbackEval gate.EvaluatorProvider) {
	if e == nil {
		return
	}
	e.cfgMu.Lock()
	defer e.cfgMu.Unlock()
	if cfg != nil {
		e.cfg = cfg
		_, _, named := gate.BuildEvaluatorRegistry(cfg)
		e.namedEvaluators = named
		if updater, ok := e.pmInvoker.(interface{ UpdateConfig(*config.Config) }); ok {
			updater.UpdateConfig(cfg)
		}
	}
	if playbooks != nil {
		pbs := make(map[string]playbook.Playbook, len(playbooks))
		for k, v := range playbooks {
			pbs[k] = v
		}
		e.playbooks = pbs
	}
	e.evaluator = primaryEval
	e.fallbackEvaluator = fallbackEval
}

func (e *Engine) snapshotConfig() *config.Config {
	e.cfgMu.RLock()
	defer e.cfgMu.RUnlock()
	return e.cfg
}

// GetPlaybook looks up a loaded playbook by ID.
func (e *Engine) GetPlaybook(id string) (playbook.Playbook, bool) {
	e.cfgMu.RLock()
	defer e.cfgMu.RUnlock()
	pb, ok := e.playbooks[id]
	return pb, ok
}

func (e *Engine) dataDir() string {
	cfg := e.snapshotConfig()
	if cfg != nil && strings.TrimSpace(cfg.DataDir) != "" {
		return cfg.DataDir
	}
	return "data"
}

func (e *Engine) emitEvent(ev domain.SSEEvent) {
	e.mu.Lock()
	fn := e.onEvent
	e.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func (e *Engine) notifyWaitingHITL(ctx context.Context, room domain.Room, summary string) {
	e.mu.Lock()
	fn := e.onWaitingHITL
	e.mu.Unlock()
	if fn != nil {
		fn(ctx, room, summary)
	}
}

type flowActionKind int

const (
	flowNext flowActionKind = iota
	flowBreakInnerLoop
	flowBreakOuterLoop
	flowRetryStage
	flowContinueInnerLoop
	flowContinueOuterLoop
	flowGotoStage
	flowEscalateHITL
	flowWaitingHITL
	flowEarlyFinish
)

type flowSignal struct {
	kind     flowActionKind
	targetID string
	feedback string
}

type execState struct {
	mu            sync.Mutex
	room          domain.Room
	playbook      playbook.Playbook
	run           domain.Run
	cursor        domain.ResumeCursor
	completedSet  map[string]bool
	branchSkipped map[string]bool
	stageOutputs  map[string]string
	artifacts     map[string]string
	gateCtx       map[string]string
	evidence      []domain.EvidenceItem
	validEvKeys   map[string]bool
	activeState   *activeRunState
	triggerPrompt string
	sharedCtx     *domain.SharedContextSnapshot
}

func newExecState(room domain.Room, pb playbook.Playbook, run domain.Run, active *activeRunState) *execState {
	completed := make(map[string]bool, len(run.ResumeCursor.CompletedNodes))
	for _, id := range run.ResumeCursor.CompletedNodes {
		completed[id] = true
	}
	return &execState{
		room:          room,
		playbook:      pb,
		run:           run,
		cursor:        run.ResumeCursor,
		completedSet:  completed,
		branchSkipped: make(map[string]bool),
		stageOutputs:  make(map[string]string),
		artifacts:     make(map[string]string),
		gateCtx:       make(map[string]string),
		validEvKeys:   make(map[string]bool),
		activeState:   active,
		triggerPrompt: run.TriggerPrompt,
	}
}

func (st *execState) getRoom() domain.Room {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.room
}

func (st *execState) setRoom(r domain.Room) {
	st.mu.Lock()
	st.room = r
	st.mu.Unlock()
}

func (st *execState) setSharedContext(sc *domain.SharedContextSnapshot) {
	st.mu.Lock()
	if sc == nil {
		st.sharedCtx = nil
	} else {
		cp := *sc
		st.sharedCtx = &cp
	}
	st.mu.Unlock()
}

func (st *execState) getSharedContext() *domain.SharedContextSnapshot {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.sharedCtx == nil {
		return nil
	}
	cp := *st.sharedCtx
	return &cp
}

func (st *execState) isNodeCompleted(stageID string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.completedSet[stageID]
}

func (st *execState) markNodeCompleted(stageID string) {
	if stageID == "" {
		return
	}
	st.mu.Lock()
	if !st.completedSet[stageID] {
		st.completedSet[stageID] = true
		st.cursor.CompletedNodes = append(st.cursor.CompletedNodes, stageID)
	}
	st.mu.Unlock()
}

func (st *execState) clearCompletedSubtree(stages []playbook.Stage) {
	toRemove := make(map[string]bool)
	var collect func(list []playbook.Stage)
	collect = func(list []playbook.Stage) {
		for _, s := range list {
			toRemove[s.ID] = true
			if len(s.Stages) > 0 {
				collect(s.Stages)
			}
		}
	}
	collect(stages)

	st.mu.Lock()
	for id := range toRemove {
		delete(st.completedSet, id)
	}
	filtered := make([]string, 0, len(st.cursor.CompletedNodes))
	for _, id := range st.cursor.CompletedNodes {
		if !toRemove[id] {
			filtered = append(filtered, id)
		}
	}
	st.cursor.CompletedNodes = filtered
	st.mu.Unlock()
}

func (st *execState) isBranchSkipped(stageID string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.branchSkipped[stageID]
}

func (st *execState) markBranchSkipped(stageID string) {
	st.mu.Lock()
	st.branchSkipped[stageID] = true
	st.mu.Unlock()
}

func (st *execState) snapshotTemplateVars() TemplateVars {
	st.mu.Lock()
	defer st.mu.Unlock()
	outputs := make(map[string]string, len(st.stageOutputs))
	for k, v := range st.stageOutputs {
		outputs[k] = v
	}
	arts := make(map[string]string, len(st.artifacts))
	for k, v := range st.artifacts {
		arts[k] = v
	}
	return TemplateVars{
		Room:         st.room,
		LoopOuter:    st.cursor.OuterLoop,
		LoopInner:    st.cursor.InnerLoop,
		LoopFeedback: st.cursor.LastFeedback,
		StageOutputs: outputs,
		Artifacts:    arts,
	}
}

func (st *execState) getOutputsCopy() map[string]string {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make(map[string]string, len(st.stageOutputs))
	for k, v := range st.stageOutputs {
		out[k] = v
	}
	return out
}

func (st *execState) getArtifactsCopy() map[string]string {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make(map[string]string, len(st.artifacts))
	for k, v := range st.artifacts {
		out[k] = v
	}
	return out
}

func (st *execState) getGateCtxCopy() map[string]string {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make(map[string]string, len(st.gateCtx))
	for k, v := range st.gateCtx {
		out[k] = v
	}
	return out
}

func (st *execState) snapshotCursor() domain.ResumeCursor {
	st.mu.Lock()
	defer st.mu.Unlock()
	cp := st.cursor
	cp.CompletedNodes = append([]string(nil), st.cursor.CompletedNodes...)
	return cp
}

// StartRun creates a new Run for roomID and executes the room's playbook DAG
// (synchronously when opts.Async is false, or asynchronously when opts.Async is true).
func (e *Engine) StartRun(ctx context.Context, roomID string, opts RunOpts) (domain.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e.store == nil {
		return domain.Run{}, fmt.Errorf("engine requires store")
	}
	room, err := e.store.GetRoom(ctx, roomID)
	if err != nil {
		return domain.Run{}, fmt.Errorf("load room %s: %w", roomID, err)
	}
	pb, ok := e.GetPlaybook(room.PlaybookID)
	if !ok {
		return domain.Run{}, fmt.Errorf("unknown playbook %q for room %s", room.PlaybookID, roomID)
	}

	triggerKind := strings.TrimSpace(opts.TriggerKind)
	if triggerKind == "" {
		if strings.TrimSpace(opts.StageID) != "" {
			triggerKind = domain.TriggerManualStage
		} else {
			triggerKind = domain.TriggerInitialDAG
		}
	}

	run := domain.Run{
		ID:            domain.NewID("run"),
		RoomID:        room.ID,
		TriggerKind:   triggerKind,
		TriggerPrompt: opts.TriggerPrompt,
		Status:        domain.RunRunning,
		ResumeCursor: domain.ResumeCursor{
			CompletedNodes: []string{},
		},
		StartedAt: domain.NowRFC3339(),
	}
	if err := e.store.CreateRun(ctx, &run); err != nil {
		return domain.Run{}, fmt.Errorf("create run: %w", err)
	}
	_ = e.store.UpdateRoomStatus(ctx, room.ID, domain.RoomRunning)
	room.Status = domain.RoomRunning

	e.emitEvent(domain.SSEEvent{
		Type:   "run.started",
		RoomID: room.ID,
		Payload: map[string]any{
			"runId":       run.ID,
			"triggerKind": run.TriggerKind,
			"playbookId":  pb.ID,
		},
	})

	parentCtx := ctx
	if opts.Async {
		parentCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(parentCtx)
	active := newActiveRunState(run.ID, room.ID, cancel)
	if room.WorktreePath != "" {
		active.addWorkDir(room.WorktreePath)
	}
	e.registerActiveRun(active)

	if opts.Async {
		go func() {
			defer e.unregisterActiveRun(run.ID)
			_, _ = e.executeRun(runCtx, room, pb, run, opts.StageID, false, active)
		}()
		return run, nil
	}

	defer e.unregisterActiveRun(run.ID)
	return e.executeRun(runCtx, room, pb, run, opts.StageID, false, active)
}

func (e *Engine) executeRun(
	ctx context.Context,
	room domain.Room,
	pb playbook.Playbook,
	run domain.Run,
	singleStageID string,
	isResume bool,
	active *activeRunState,
) (domain.Run, error) {
	runStart := time.Now().UTC()
	st := newExecState(room, pb, run, active)

	if evList, err := e.store.ListEvidence(ctx, room.ID); err == nil {
		st.evidence = evList
		for _, item := range evList {
			st.validEvKeys[item.EvKey] = true
		}
	}
	if arts, err := e.store.ListArtifacts(ctx, room.ID); err == nil {
		for _, a := range arts {
			st.artifacts[a.ArtifactKey] = a.ContentMD
		}
	}
	if isResume {
		e.restoreExecutionContext(ctx, st)
	}
	e.seedInitialSharedContext(ctx, st)

	var sig flowSignal
	var execErr error
	var finalRunErr error
	defer func() {
		e.emitRunSpan(context.Background(), st, runStart, finalRunErr)
		if e.tracer != nil {
			e.tracer.PruneAsync()
		}
	}()

	if strings.TrimSpace(singleStageID) != "" {
		stg, found := findStageByID(pb.Stages, singleStageID)
		if !found {
			execErr = fmt.Errorf("stage %q not found in playbook %q", singleStageID, pb.ID)
		} else {
			sig, execErr = e.executeStage(ctx, st, stg, 0)
		}
	} else {
		ordered := orderTopLevelStages(pb.Stages)
		sig, execErr = e.runTopLevelStages(ctx, st, ordered)
	}

	// Cancelled explicitly via CancelRun
	if active != nil && active.cancelled.Load() {
		st.run.Status = domain.RunCancelled
		finalRunErr = context.Canceled
		st.run.ResumeCursor = st.snapshotCursor()
		_ = e.saveResumeCursor(context.Background(), st.run.ID, domain.RunCancelled, st.run.ResumeCursor.StageID, st.run.ResumeCursor, true)
		return st.run, context.Canceled
	}

	// Graceful finish early
	if sig.kind == flowEarlyFinish || (active != nil && active.finishing.Load()) {
		st.run.Status = domain.RunInterrupted
		st.run.ResumeCursor = st.snapshotCursor()
		_ = e.saveResumeCursor(context.Background(), st.run.ID, domain.RunInterrupted, st.run.ResumeCursor.StageID, st.run.ResumeCursor, false)
		e.emitEvent(domain.SSEEvent{
			Type:   "run.interrupted",
			RoomID: room.ID,
			Payload: map[string]any{
				"runId":  st.run.ID,
				"reason": "finish_early",
			},
		})
		return st.run, nil
	}

	if execErr != nil {
		st.run.Status = domain.RunFailed
		finalRunErr = execErr
		st.run.ResumeCursor = st.snapshotCursor()
		_ = e.saveResumeCursor(context.Background(), st.run.ID, domain.RunFailed, st.run.ResumeCursor.StageID, st.run.ResumeCursor, true)
		_ = e.store.UpdateRoomStatus(context.Background(), room.ID, domain.RoomFailed)
		e.emitEvent(domain.SSEEvent{
			Type:   "run.failed",
			RoomID: room.ID,
			Payload: map[string]any{
				"runId": st.run.ID,
				"error": execErr.Error(),
			},
		})
		return st.run, execErr
	}

	if sig.kind == flowEscalateHITL {
		e.runPMStageUpdate(context.Background(), st, firstNonEmpty(sig.targetID, "escalated"), "hitl_escalate", sig.feedback, sig.feedback, true)
		e.enterWaitingHITL(context.Background(), st, sig.targetID, sig.feedback)
		return st.run, nil
	}
	if sig.kind == flowWaitingHITL {
		return st.run, nil
	}

	st.run.Status = domain.RunCompleted
	st.run.ResumeCursor = st.snapshotCursor()
	_ = e.saveResumeCursor(context.Background(), st.run.ID, domain.RunCompleted, st.run.ResumeCursor.StageID, st.run.ResumeCursor, true)

	if freshRoom, err := e.store.GetRoom(context.Background(), room.ID); err == nil {
		if freshRoom.Status != domain.RoomMerged && freshRoom.Status != domain.RoomApproved {
			_ = e.store.UpdateRoomStatus(context.Background(), room.ID, domain.RoomApproved)
		}
	}

	e.emitEvent(domain.SSEEvent{
		Type:   "run.completed",
		RoomID: room.ID,
		Payload: map[string]any{
			"runId": st.run.ID,
		},
	})
	return st.run, nil
}

func (e *Engine) runTopLevelStages(ctx context.Context, st *execState, stages []playbook.Stage) (flowSignal, error) {
	for idx := 0; idx < len(stages); idx++ {
		if err := ctx.Err(); err != nil {
			if st.activeState != nil && st.activeState.finishing.Load() {
				return flowSignal{kind: flowEarlyFinish}, nil
			}
			return flowSignal{}, err
		}
		if st.activeState != nil && st.activeState.finishing.Load() {
			return flowSignal{kind: flowEarlyFinish}, nil
		}

		stage := stages[idx]
		if st.isBranchSkipped(stage.ID) {
			if !st.isNodeCompleted(stage.ID) {
				_ = e.recordSkippedStage(ctx, st, stage, 0, 0, "skipped by decision_gate branch")
				st.markNodeCompleted(stage.ID)
				_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)
			}
			continue
		}

		if st.isNodeCompleted(stage.ID) {
			continue
		}

		whenOK, err := e.evalWhenCondition(stage, st.getRoom(), st.getOutputsCopy())
		if err != nil {
			return flowSignal{}, fmt.Errorf("stage %q when condition: %w", stage.ID, err)
		}
		if !whenOK {
			_ = e.recordSkippedStage(ctx, st, stage, 0, 0, "when condition evaluated false")
			st.markNodeCompleted(stage.ID)
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)
			continue
		}

		st.mu.Lock()
		st.cursor.StageID = stage.ID
		st.mu.Unlock()
		_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)

		sig, err := e.executeStage(ctx, st, stage, 0)
		if err != nil {
			return flowSignal{}, err
		}

		switch sig.kind {
		case flowEarlyFinish, flowEscalateHITL, flowWaitingHITL:
			return sig, nil
		case flowGotoStage:
			st.markNodeCompleted(stage.ID)
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)
			if targetIdx := indexOfStage(stages, sig.targetID); targetIdx > idx {
				// Let loop advance naturally, marking any intermediate unselected route targets via branchSkipped.
				// Any stage between idx and targetIdx that is NOT marked skipped runs normally if depended on,
				// or if decision_gate targeted a direct jump, we let branchSkipped handle unselected branches.
			}
		default:
			st.markNodeCompleted(stage.ID)
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)
		}
	}
	return flowSignal{kind: flowNext}, nil
}

func (e *Engine) executeStage(ctx context.Context, st *execState, stage playbook.Stage, loopDepth int) (flowSignal, error) {
	var sig flowSignal
	var err error
	switch stage.Kind {
	case "sequential":
		sig, err = e.executeSequentialStage(ctx, st, stage)
	case "parallel":
		sig, err = e.executeParallelStage(ctx, st, stage)
	case "command_gate":
		sig, err = e.executeCommandGateStage(ctx, st, stage)
	case "decision_gate":
		sig, err = e.executeDecisionGateStage(ctx, st, stage)
	case "review_loop":
		sig, err = e.executeReviewLoopStage(ctx, st, stage)
	case "loop_group":
		return e.runLoopGroup(ctx, st, stage, loopDepth+1)
	case "supervisor":
		return e.executeSupervisorStage(ctx, st, stage)
	case "hitl_gate":
		return e.executeHitlGateStage(ctx, st, stage)
	default:
		return flowSignal{}, fmt.Errorf("unsupported stage kind %q (stage %q)", stage.Kind, stage.ID)
	}
	if err != nil {
		return sig, err
	}
	if sig.kind != flowEarlyFinish && sig.kind != flowWaitingHITL && sig.kind != flowEscalateHITL {
		st.mu.Lock()
		stageOut := st.stageOutputs[stage.ID]
		st.mu.Unlock()
		e.runPMStageUpdate(ctx, st, stage.ID, stage.Kind, stageOut, sig.feedback, false)
	}
	return sig, nil
}

func (e *Engine) executeSequentialStage(ctx context.Context, st *execState, stage playbook.Stage) (flowSignal, error) {
	outer, inner := st.loopIndices()
	actor, role, err := e.ensureRoleActor(ctx, st.playbook, stage.Role)
	if err != nil {
		return flowSignal{}, err
	}

	se := domain.StageExecution{
		ID:             domain.NewID("stx"),
		RunID:          st.run.ID,
		RoomID:         st.room.ID,
		StageID:        stage.ID,
		StageKind:      "sequential",
		OuterLoopIndex: outer,
		InnerLoopIndex: inner,
		RoleID:         stage.Role,
		ActorID:        actor.ID,
		Status:         domain.StageRunning,
		StartedAt:      domain.NowRFC3339(),
	}
	if err := e.store.CreateStageExecution(ctx, &se); err != nil {
		return flowSignal{}, fmt.Errorf("create stage execution %s: %w", stage.ID, err)
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "stage.started",
		RoomID: st.room.ID,
		Payload: map[string]any{
			"stageExecId": se.ID,
			"stageId":     stage.ID,
			"stageKind":   se.StageKind,
			"runId":       st.run.ID,
			"roleId":      stage.Role,
			"outerLoop":   outer,
			"innerLoop":   inner,
		},
	})

	vars := st.snapshotTemplateVars()
	renderedPrompt := RenderTemplate(stage.Prompt, vars)
	if vars.LoopFeedback != "" && !strings.Contains(stage.Prompt, "loop.feedback") {
		renderedPrompt += "\n\nPrevious Loop Feedback:\n" + vars.LoopFeedback
	}
	if strings.TrimSpace(st.triggerPrompt) != "" && !strings.Contains(renderedPrompt, st.triggerPrompt) {
		renderedPrompt += "\n\nTrigger Instruction:\n" + st.triggerPrompt
	}

	inputs := buildStageInputs(st.getArtifactsCopy(), st.getOutputsCopy(), st.getGateCtxCopy())
	chainRes, extracted, execErr := e.invokeRoleAttempt(ctx, st, se, stage.Role, actor, role, renderedPrompt, stage.OutputSchema, st.evidence, inputs)

	if st.activeState != nil && st.activeState.finishing.Load() {
		e.persistAttemptResults(ctx, st, se, stage.ID, stage.Role, actor, role, stage.ProducesArtifact, "", chainRes, extracted, domain.StageEarlyFinished)
		return flowSignal{kind: flowEarlyFinish}, nil
	}
	if execErr != nil {
		_ = e.store.FinishStageExecution(context.Background(), se.ID, domain.StageFailed, "", nil, nil)
		e.emitStageFinished(st.room.ID, se.ID, stage.ID, domain.StageFailed)
		return flowSignal{}, execErr
	}

	e.persistAttemptResults(ctx, st, se, stage.ID, stage.Role, actor, role, stage.ProducesArtifact, "", chainRes, extracted, domain.StageSucceeded)
	return flowSignal{kind: flowNext}, nil
}

func (e *Engine) executeParallelStage(ctx context.Context, st *execState, stage playbook.Stage) (flowSignal, error) {
	outer, inner := st.loopIndices()
	roomID := st.getRoom().ID
	n := len(stage.Tasks)
	if n == 0 {
		return flowSignal{kind: flowNext}, nil
	}

	type taskOutcome struct {
		roleID string
		output string
		err    error
	}
	outcomes := make([]taskOutcome, n)

	var wg sync.WaitGroup
	for i, task := range stage.Tasks {
		wg.Add(1)
		go func(idx int, t playbook.ParallelTask) {
			defer wg.Done()
			actor, role, err := e.ensureRoleActor(ctx, st.playbook, t.Role)
			if err != nil {
				outcomes[idx] = taskOutcome{roleID: t.Role, err: err}
				return
			}

			se := domain.StageExecution{
				ID:             domain.NewID("stx"),
				RunID:          st.run.ID,
				RoomID:         roomID,
				StageID:        stage.ID,
				StageKind:      "parallel_task",
				OuterLoopIndex: outer,
				InnerLoopIndex: inner,
				RoleID:         t.Role,
				ActorID:        actor.ID,
				Status:         domain.StageRunning,
				StartedAt:      domain.NowRFC3339(),
			}
			if err := e.store.CreateStageExecution(ctx, &se); err != nil {
				outcomes[idx] = taskOutcome{roleID: t.Role, err: fmt.Errorf("create parallel stage execution %s/%s: %w", stage.ID, t.Role, err)}
				return
			}
			e.emitEvent(domain.SSEEvent{
				Type:   "stage.started",
				RoomID: roomID,
				Payload: map[string]any{
					"stageExecId": se.ID,
					"stageId":     stage.ID,
					"stageKind":   se.StageKind,
					"runId":       st.run.ID,
					"roleId":      t.Role,
					"outerLoop":   outer,
					"innerLoop":   inner,
				},
			})

			vars := st.snapshotTemplateVars()
			renderedPrompt := RenderTemplate(t.Prompt, vars)
			if vars.LoopFeedback != "" && !strings.Contains(t.Prompt, "loop.feedback") {
				renderedPrompt += "\n\nPrevious Loop Feedback:\n" + vars.LoopFeedback
			}
			inputs := buildStageInputs(st.getArtifactsCopy(), st.getOutputsCopy(), st.getGateCtxCopy())
			chainRes, extracted, execErr := e.invokeRoleAttempt(ctx, st, se, t.Role, actor, role, renderedPrompt, t.OutputSchema, st.evidence, inputs)

			if st.activeState != nil && st.activeState.finishing.Load() {
				outText := e.persistAttemptResults(ctx, st, se, stage.ID, t.Role, actor, role, t.ProducesArtifact, "", chainRes, extracted, domain.StageEarlyFinished)
				outcomes[idx] = taskOutcome{roleID: t.Role, output: outText}
				return
			}
			if execErr != nil {
				_ = e.store.FinishStageExecution(context.Background(), se.ID, domain.StageFailed, "", nil, nil)
				e.emitStageFinished(roomID, se.ID, stage.ID, domain.StageFailed)
				outcomes[idx] = taskOutcome{roleID: t.Role, err: execErr}
				return
			}
			outText := e.persistAttemptResults(ctx, st, se, stage.ID, t.Role, actor, role, t.ProducesArtifact, "", chainRes, extracted, domain.StageSucceeded)
			outcomes[idx] = taskOutcome{roleID: t.Role, output: outText}
		}(i, task)
	}
	wg.Wait()

	if st.activeState != nil && st.activeState.finishing.Load() {
		return flowSignal{kind: flowEarlyFinish}, nil
	}

	var combined []string
	for _, out := range outcomes {
		if out.err != nil {
			return flowSignal{}, out.err
		}
		if out.output != "" {
			combined = append(combined, fmt.Sprintf("[%s]\n%s", out.roleID, out.output))
		}
	}
	st.mu.Lock()
	st.stageOutputs[stage.ID] = strings.Join(combined, "\n\n")
	st.mu.Unlock()
	return flowSignal{kind: flowNext}, nil
}

func (e *Engine) executeCommandGateStage(ctx context.Context, st *execState, stage playbook.Stage) (flowSignal, error) {
	outer, inner := st.loopIndices()
	cmdActor, _ := e.ensureSystemActor(ctx, "cmd", "Command Gate (System 0)")

	se := domain.StageExecution{
		ID:             domain.NewID("stx"),
		RunID:          st.run.ID,
		RoomID:         st.room.ID,
		StageID:        stage.ID,
		StageKind:      "command_gate",
		OuterLoopIndex: outer,
		InnerLoopIndex: inner,
		ActorID:        cmdActor.ID,
		Status:         domain.StageRunning,
		StartedAt:      domain.NowRFC3339(),
	}
	if err := e.store.CreateStageExecution(ctx, &se); err != nil {
		return flowSignal{}, fmt.Errorf("create command_gate execution %s: %w", stage.ID, err)
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "stage.started",
		RoomID: st.room.ID,
		Payload: map[string]any{
			"stageExecId": se.ID,
			"stageId":     stage.ID,
			"stageKind":   se.StageKind,
			"runId":       st.run.ID,
			"outerLoop":   outer,
			"innerLoop":   inner,
		},
	})

	freshRoom, err := e.store.GetRoom(ctx, st.room.ID)
	if err == nil {
		st.setRoom(freshRoom)
	} else {
		freshRoom = st.getRoom()
	}

	vars := st.snapshotTemplateVars()
	cmdStr := RenderTemplate(stage.Cmd, vars)
	cwd := e.resolveCommandCWD(freshRoom)

	extraEnv := map[string]string{
		"WORKMESH_ROOM_ID": freshRoom.ID,
		"WORKMESH_RUN_ID":  st.run.ID,
	}
	cfg := e.snapshotConfig()
	if cfg != nil && strings.TrimSpace(cfg.SelfBinPath) != "" {
		binDir := filepath.Dir(cfg.SelfBinPath)
		if binDir != "" && binDir != "." {
			extraEnv["PATH"] = prependPathDir(os.Getenv("PATH"), binDir)
		}
	}
	if cfg != nil && cfg.Port > 0 {
		extraEnv["WORKMESH_SERVER_URL"] = fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	}
	if cwd != "" {
		ctxFile := filepath.Join(cwd, ".workmesh", "context.json")
		if _, err := os.Stat(ctxFile); err == nil {
			extraEnv["WORKMESH_CONTEXT_FILE"] = ctxFile
		}
	}

	timeout := time.Duration(stage.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}

	e.emitCommandGateDelta(freshRoom.ID, se.ID, st.run.ID, "$ "+cmdStr+"\n")
	res := e.cmdGate.RunStreaming(ctx, cmdStr, cwd, timeout, extraEnv, func(stream, line string) {
		chunk := line + "\n"
		if stream == "stderr" {
			chunk = "[stderr] " + line + "\n"
		}
		e.emitCommandGateDelta(freshRoom.ID, se.ID, st.run.ID, chunk)
	})
	passed := res.ExitCode == 0 && !res.TimedOut

	verdictPayload := map[string]any{
		"provider":   "cmd",
		"exitCode":   res.ExitCode,
		"passed":     passed,
		"durationMs": res.DurationMs,
		"timedOut":   res.TimedOut,
		"command":    cmdStr,
		"stdoutTail": res.StdoutTail,
		"stderrTail": res.StderrTail,
	}
	verdictBytes, _ := json.Marshal(verdictPayload)
	verdictJSON := string(verdictBytes)

	st.mu.Lock()
	st.gateCtx[stage.ID+".exit_code"] = strconv.Itoa(res.ExitCode)
	st.gateCtx[stage.ID+".stdout"] = res.Stdout
	st.gateCtx[stage.ID+".stdout_tail"] = res.StdoutTail
	st.gateCtx[stage.ID+".stderr"] = res.StderrTail
	if strings.TrimSpace(res.Stderr) != "" {
		st.gateCtx[stage.ID+".stderr"] = res.Stderr
	}
	st.gateCtx[stage.ID+".stderr_tail"] = res.StderrTail
	st.gateCtx["cmd.exit_code"] = strconv.Itoa(res.ExitCode)
	st.gateCtx["cmd.stdout_tail"] = res.StdoutTail
	st.gateCtx["cmd.stderr_tail"] = res.StderrTail
	if passed {
		st.stageOutputs[stage.ID] = res.StdoutTail
	} else {
		st.stageOutputs[stage.ID] = strings.TrimSpace(res.StderrTail + "\n" + res.StdoutTail)
	}
	st.mu.Unlock()

	msgSummary := fmt.Sprintf("`%s` -> exit `%d` (%dms)", cmdStr, res.ExitCode, res.DurationMs)
	if !passed && strings.TrimSpace(res.StderrTail) != "" {
		msgSummary += "\n```\n" + res.StderrTail + "\n```"
	} else if !passed && strings.TrimSpace(res.StdoutTail) != "" {
		msgSummary += "\n```\n" + res.StdoutTail + "\n```"
	}
	msg := domain.RoomMessage{
		RoomID:      freshRoom.ID,
		RunID:       st.run.ID,
		StageExecID: se.ID,
		MessageKind: domain.MsgKindGateResult,
		ActorID:     cmdActor.ID,
		AuthorBadge: fmt.Sprintf("cmd · exit %d", res.ExitCode),
		SummaryMD:   msgSummary,
		CreatedVia:  "runtime",
	}
	_ = e.store.AddMessage(context.Background(), &msg)
	e.emitEvent(domain.SSEEvent{
		Type:    "message.created",
		RoomID:  freshRoom.ID,
		Payload: msg,
	})

	execStatus := domain.StageSucceeded
	spanStatus := domain.SpanStatusOK
	spanErr := ""
	if !passed {
		execStatus = domain.StageFailed
		spanStatus = domain.SpanStatusError
		spanErr = firstNonEmpty(strings.TrimSpace(res.StderrTail), fmt.Sprintf("exit %d", res.ExitCode))
	}
	_ = e.store.FinishStageExecution(context.Background(), se.ID, execStatus, verdictJSON, nil, nil)
	if e.tracer != nil {
		e.tracer.RecordSpan(ctx, domain.TraceSpan{
			ID:           se.ID,
			TraceID:      st.run.ID,
			RunID:        st.run.ID,
			RoomID:       freshRoom.ID,
			ParentSpanID: st.run.ID,
			StageExecID:  se.ID,
			SpanKind:     domain.SpanKindSystem0Gate,
			Name:         "system0." + stage.ID,
			RoleID:       "cmd",
			ExecutorType: "command_gate",
			Status:       spanStatus,
			StartedAt:    se.StartedAt,
			DurationMs:   res.DurationMs,
			Attributes: map[string]any{
				"cmd":       cmdStr,
				"exit_code": res.ExitCode,
				"passed":    passed,
				"timed_out": res.TimedOut,
			},
			ErrorMessage: spanErr,
		}, &domain.TracePayload{
			Prompt: cmdStr,
			Output: res.Stdout,
			Stderr: res.Stderr,
		})
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "gate.evaluated",
		RoomID: freshRoom.ID,
		Payload: map[string]any{
			"stageExecId": se.ID,
			"stageId":     stage.ID,
			"provider":    "cmd",
			"exitCode":    res.ExitCode,
			"passed":      passed,
			"durationMs":  res.DurationMs,
		},
	})
	e.emitStageFinished(freshRoom.ID, se.ID, stage.ID, execStatus)

	if st.activeState != nil && st.activeState.finishing.Load() {
		return flowSignal{kind: flowEarlyFinish}, nil
	}

	if passed {
		sig := parseFlowAction(stage.OnPass, "")
		if sig.kind == flowNext {
			return flowSignal{kind: flowNext}, nil
		}
		return sig, nil
	}

	feedback := strings.TrimSpace(res.StderrTail)
	if feedback == "" {
		feedback = strings.TrimSpace(res.StdoutTail)
	}
	if feedback == "" {
		feedback = fmt.Sprintf("command_gate %s failed with exit code %d", stage.ID, res.ExitCode)
	}

	if strings.TrimSpace(stage.OnFail) == "" {
		return flowSignal{}, fmt.Errorf("command_gate %q failed (exit %d): %s", stage.ID, res.ExitCode, feedback)
	}
	return parseFlowAction(stage.OnFail, feedback), nil
}

func (e *Engine) executeDecisionGateStage(ctx context.Context, st *execState, stage playbook.Stage) (flowSignal, error) {
	outer, inner := st.loopIndices()
	provider, fallback := e.resolveEvaluatorsForStage(stage.Provider)
	actorSlug, actorName := "system1", "System 1 Decision Gate"
	if provider != nil {
		actorSlug, actorName = systemActorMeta(provider.Name())
	}
	gateActor, _ := e.ensureSystemActor(ctx, actorSlug, actorName)

	se := domain.StageExecution{
		ID:             domain.NewID("stx"),
		RunID:          st.run.ID,
		RoomID:         st.room.ID,
		StageID:        stage.ID,
		StageKind:      "decision_gate",
		OuterLoopIndex: outer,
		InnerLoopIndex: inner,
		ActorID:        gateActor.ID,
		Status:         domain.StageRunning,
		StartedAt:      domain.NowRFC3339(),
	}
	if err := e.store.CreateStageExecution(ctx, &se); err != nil {
		return flowSignal{}, fmt.Errorf("create decision_gate execution %s: %w", stage.ID, err)
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "stage.started",
		RoomID: st.room.ID,
		Payload: map[string]any{
			"stageExecId": se.ID,
			"stageId":     stage.ID,
			"stageKind":   se.StageKind,
			"runId":       st.run.ID,
			"outerLoop":   outer,
			"innerLoop":   inner,
		},
	})

	freshRoom, err := e.store.GetRoom(ctx, st.room.ID)
	if err == nil {
		st.setRoom(freshRoom)
	} else {
		freshRoom = st.getRoom()
	}

	stateText := e.buildDecisionState(ctx, st, freshRoom, stage)
	if provider == nil {
		_ = e.store.FinishStageExecution(context.Background(), se.ID, domain.StageFailed, "", nil, nil)
		e.emitStageFinished(freshRoom.ID, se.ID, stage.ID, domain.StageFailed)
		return flowSignal{}, fmt.Errorf("decision_gate %q requires an EvaluatorProvider", stage.ID)
	}

	evalReq := gate.EvalRequest{
		State:            stateText,
		Questions:        stage.Questions,
		Routes:           stage.Routes,
		AllowLongContext: stage.AllowLongContext,
	}
	evalResp, evalErr := provider.Evaluate(ctx, evalReq)
	if evalErr != nil && fallback != nil {
		if fbResp, fbErr := fallback.Evaluate(ctx, evalReq); fbErr == nil {
			evalResp = fbResp
			evalErr = nil
		}
	}
	if evalErr != nil {
		_ = e.store.FinishStageExecution(context.Background(), se.ID, domain.StageFailed, "", nil, nil)
		if e.tracer != nil {
			e.tracer.RecordSpan(ctx, domain.TraceSpan{
				ID:           se.ID,
				TraceID:      st.run.ID,
				RunID:        st.run.ID,
				RoomID:       freshRoom.ID,
				ParentSpanID: st.run.ID,
				StageExecID:  se.ID,
				SpanKind:     domain.SpanKindSystem1Router,
				Name:         "system1." + stage.ID,
				RoleID:       "system1",
				ModelName:    provider.Name(),
				Status:       domain.SpanStatusError,
				StartedAt:    se.StartedAt,
				ErrorMessage: evalErr.Error(),
			}, &domain.TracePayload{
				Prompt:    stateText,
				ErrorBody: evalErr.Error(),
			})
		}
		e.emitStageFinished(freshRoom.ID, se.ID, stage.ID, domain.StageFailed)
		return flowSignal{}, fmt.Errorf("decision_gate %q evaluation failed: %w", stage.ID, evalErr)
	}

	if strings.TrimSpace(evalResp.ChosenRoute) == "" && len(stage.Routes) > 0 {
		if route, rerr := gate.EvaluateRoutes(stage.Routes, evalResp.RouteEnv); rerr == nil {
			evalResp.ChosenRoute = route
		}
	}
	if evalResp.QuestionsJSON == "" {
		b, _ := json.Marshal(stage.Questions)
		evalResp.QuestionsJSON = string(b)
	}
	if evalResp.AnswersJSON == "" {
		b, _ := json.Marshal(evalResp.Answers)
		evalResp.AnswersJSON = string(b)
	}
	if evalResp.Provider == "" {
		evalResp.Provider = provider.Name()
	}

	logRow := domain.DecisionGateLog{
		ID:              domain.NewID("dgl"),
		StageExecID:     se.ID,
		RoomID:          freshRoom.ID,
		Provider:        evalResp.Provider,
		StateHash:       evalResp.StateHash,
		StateTokensEst:  evalResp.StateTokensEst,
		LongContextUsed: evalResp.LongContextUsed,
		QuestionsJSON:   evalResp.QuestionsJSON,
		AnswersJSON:     evalResp.AnswersJSON,
		ChosenRoute:     evalResp.ChosenRoute,
		MinConfidence:   evalResp.MinConfidence,
		LatencyMs:       evalResp.LatencyMs,
		InputTokens:     evalResp.InputTokens,
		CostUSD:         evalResp.CostUSD,
		CreatedAt:       domain.NowRFC3339(),
	}
	_ = e.store.InsertDecisionGateLog(context.Background(), &logRow)

	verdictBytes, _ := json.Marshal(map[string]any{
		"provider":      evalResp.Provider,
		"chosenRoute":   evalResp.ChosenRoute,
		"minConfidence": evalResp.MinConfidence,
		"durationMs":    evalResp.LatencyMs,
		"passed":        true,
	})
	verdictJSON := string(verdictBytes)

	feedback := formatDecisionFeedback(stage, evalResp)
	st.mu.Lock()
	st.stageOutputs[stage.ID] = feedback
	st.gateCtx[stage.ID+".chosen_route"] = evalResp.ChosenRoute
	st.gateCtx[stage.ID+".answers"] = evalResp.AnswersJSON
	st.mu.Unlock()

	msgActor := gateActor
	if respSlug, respName := systemActorMeta(evalResp.Provider); respSlug != actorSlug {
		if alt, aerr := e.ensureSystemActor(ctx, respSlug, respName); aerr == nil && alt.ID != "" {
			msgActor = alt
		}
	}

	msg := domain.RoomMessage{
		RoomID:      freshRoom.ID,
		RunID:       st.run.ID,
		StageExecID: se.ID,
		MessageKind: domain.MsgKindGateResult,
		ActorID:     msgActor.ID,
		AuthorBadge: fmt.Sprintf("%s · %.0f%% conf", evalResp.Provider, evalResp.MinConfidence*100),
		SummaryMD:   feedback,
		CreatedVia:  "runtime",
	}
	_ = e.store.AddMessage(context.Background(), &msg)
	e.emitEvent(domain.SSEEvent{
		Type:    "message.created",
		RoomID:  freshRoom.ID,
		Payload: msg,
	})

	_ = e.store.FinishStageExecution(context.Background(), se.ID, domain.StageSucceeded, verdictJSON, nil, nil)
	e.emitEvent(domain.SSEEvent{
		Type:   "gate.evaluated",
		RoomID: freshRoom.ID,
		Payload: map[string]any{
			"stageExecId":   se.ID,
			"stageId":       stage.ID,
			"provider":      evalResp.Provider,
			"chosenRoute":   evalResp.ChosenRoute,
			"minConfidence": evalResp.MinConfidence,
			"latencyMs":     evalResp.LatencyMs,
		},
	})
	e.emitStageFinished(freshRoom.ID, se.ID, stage.ID, domain.StageSucceeded)

	if e.tracer != nil {
		e.tracer.RecordSpan(ctx, domain.TraceSpan{
			ID:           se.ID,
			TraceID:      st.run.ID,
			RunID:        st.run.ID,
			RoomID:       freshRoom.ID,
			ParentSpanID: st.run.ID,
			StageExecID:  se.ID,
			SpanKind:     domain.SpanKindSystem1Router,
			Name:         "system1." + stage.ID,
			RoleID:       "system1",
			ProfileID:    evalResp.Provider,
			ExecutorType: "system1",
			ModelName:    firstNonEmpty(evalResp.Model, evalResp.Provider),
			Status:       domain.SpanStatusOK,
			StartedAt:    se.StartedAt,
			DurationMs:   evalResp.LatencyMs,
			InputTokens:  evalResp.InputTokens,
			CostUSD:      evalResp.CostUSD,
			Attributes: map[string]any{
				"provider":       evalResp.Provider,
				"chosen_route":   evalResp.ChosenRoute,
				"min_confidence": evalResp.MinConfidence,
				"long_context":   evalResp.LongContextUsed,
			},
		}, &domain.TracePayload{
			Prompt: stateText,
			Output: evalResp.AnswersJSON,
		})
	} else if e.otlp != nil && e.otlp.IsEnabled() {
		now := time.Now().UTC()
		e.otlp.EmitSpan(ctx, telemetry.Span{
			TraceID:      st.run.ID,
			SpanID:       se.ID,
			Name:         "gate." + stage.ID,
			StartTime:    now.Add(-time.Duration(evalResp.LatencyMs) * time.Millisecond),
			EndTime:      now,
			Attributes: map[string]any{
				"room.id":        freshRoom.ID,
				"provider":       evalResp.Provider,
				"chosen_route":   evalResp.ChosenRoute,
				"min_confidence": evalResp.MinConfidence,
				"cost_usd":       evalResp.CostUSD,
			},
		})
	}

	chosen := strings.TrimSpace(evalResp.ChosenRoute)
	if chosen == "" || chosen == "next" {
		return flowSignal{kind: flowNext}, nil
	}

	sig := parseFlowAction(chosen, feedback)
	if sig.kind == flowGotoStage {
		// Mark all other unselected sibling stage targets named in stage.Routes as skipped
		// so mutually exclusive downstream stages never fall through.
		for _, rt := range stage.Routes {
			for _, cand := range []string{strings.TrimSpace(rt.Goto), strings.TrimSpace(rt.Default)} {
				if cand == "" || cand == sig.targetID || isFlowActionKeyword(cand) {
					continue
				}
				st.markBranchSkipped(cand)
			}
		}
	}
	return sig, nil
}

func (e *Engine) executeReviewLoopStage(ctx context.Context, st *execState, stage playbook.Stage) (flowSignal, error) {
	maxLoops := stage.MaxLoops
	if maxLoops <= 0 {
		maxLoops = 1
	}
	if maxLoops > playbook.MaxAllowedLoops {
		maxLoops = playbook.MaxAllowedLoops
	}

	outer, _ := st.loopIndices()
	reviewerActor, reviewerRole, err := e.ensureRoleActor(ctx, st.playbook, stage.ReviewerRole)
	if err != nil {
		return flowSignal{}, err
	}
	authorActor, authorRole, err := e.ensureRoleActor(ctx, st.playbook, stage.AuthorRole)
	if err != nil {
		return flowSignal{}, err
	}

	targetModel := e.resolveTargetModel(ctx, st.room.ID, stage.AuthorRole, authorRole)

	var lastSummary string

	for loop := 0; loop <= maxLoops; loop++ {
		if err := ctx.Err(); err != nil {
			return flowSignal{}, err
		}

		revSE := domain.StageExecution{
			ID:             domain.NewID("stx"),
			RunID:          st.run.ID,
			RoomID:         st.room.ID,
			StageID:        stage.ID,
			StageKind:      "review_loop",
			OuterLoopIndex: outer,
			InnerLoopIndex: loop,
			RoleID:         stage.ReviewerRole,
			ActorID:        reviewerActor.ID,
			Status:         domain.StageRunning,
			StartedAt:      domain.NowRFC3339(),
		}
		if err := e.store.CreateStageExecution(ctx, &revSE); err != nil {
			return flowSignal{}, fmt.Errorf("create review_loop reviewer execution %s: %w", stage.ID, err)
		}
		e.emitEvent(domain.SSEEvent{
			Type:   "stage.started",
			RoomID: st.room.ID,
			Payload: map[string]any{
				"stageExecId": revSE.ID,
				"stageId":     stage.ID,
				"stageKind":   revSE.StageKind,
				"runId":       st.run.ID,
				"roleId":      stage.ReviewerRole,
				"outerLoop":   outer,
				"innerLoop":   loop,
			},
		})

		// Load latest target artifact
		var targetArt domain.Artifact
		if stage.TargetArtifact != "" {
			if art, aerr := e.store.GetLatestArtifact(ctx, st.room.ID, stage.TargetArtifact); aerr == nil {
				targetArt = art
				st.mu.Lock()
				st.artifacts[art.ArtifactKey] = art.ContentMD
				st.mu.Unlock()
			}
		}

		var evForReviewer []domain.EvidenceItem
		if stage.ReviewerReceivesRawEvidence {
			evForReviewer = st.evidence
		}
		inputs := buildStageInputs(st.getArtifactsCopy(), st.getOutputsCopy(), st.getGateCtxCopy())
		if targetArt.ArtifactKey != "" {
			inputs["target_artifact.md"] = targetArt.ContentMD
			inputs[targetArt.ArtifactKey+".md"] = targetArt.ContentMD
		}

		revPrompt := buildReviewerPrompt(stage, targetArt, st.getGateCtxCopy(), loop)
		revRes, revExt, revErr := e.invokeRoleAttempt(ctx, st, revSE, stage.ReviewerRole, reviewerActor, reviewerRole, revPrompt, "review_findings", evForReviewer, inputs)
		if st.activeState != nil && st.activeState.finishing.Load() {
			e.persistStepExtras(ctx, st, revSE, stage.ID, stage.ReviewerRole, reviewerActor, reviewerRole, revRes, revExt)
			_ = e.store.FinishStageExecution(context.Background(), revSE.ID, domain.StageEarlyFinished, "", nil, nil)
			e.emitStageFinished(st.room.ID, revSE.ID, stage.ID, domain.StageEarlyFinished)
			return flowSignal{kind: flowEarlyFinish}, nil
		}
		if revErr != nil {
			_ = e.store.FinishStageExecution(context.Background(), revSE.ID, domain.StageFailed, "", nil, nil)
			e.emitStageFinished(st.room.ID, revSE.ID, stage.ID, domain.StageFailed)
			return flowSignal{}, revErr
		}

		reviewerModel := e.resolveAttemptModel(revRes, reviewerRole)

		// Save extra_artifact if specified (e.g. interview_kit)
		if stage.ExtraArtifact != "" {
			hasStepExtra := false
			for _, a := range revExt.StepArtifacts {
				if a.ArtifactKey == stage.ExtraArtifact {
					hasStepExtra = true
					break
				}
			}
			if !hasStepExtra {
				if extraContent := extractExtraArtifactContent(stage.ExtraArtifact, revExt, revRes.Result.RawOutput); extraContent != "" {
					extraArt := domain.Artifact{
						RoomID:          st.room.ID,
						RunID:           st.run.ID,
						ArtifactKey:     stage.ExtraArtifact,
						Title:           humanTitle(stage.ExtraArtifact),
						Format:          "markdown",
						ContentMD:       extraContent,
						ProducedByActor: reviewerActor.ID,
						ChangeNote:      fmt.Sprintf("Generated by %s in %s", stage.ReviewerRole, stage.ID),
					}
					if err := e.store.SaveArtifactNextVersion(ctx, &extraArt); err == nil {
						st.mu.Lock()
						st.artifacts[extraArt.ArtifactKey] = extraArt.ContentMD
						st.mu.Unlock()
						e.emitEvent(domain.SSEEvent{Type: "artifact.created", RoomID: st.room.ID, Payload: extraArt})
					}
				}
			}
		}

		// Record reviewer message if not already recorded via `workmesh step`
		if len(revExt.StepMessages) == 0 {
			summary := firstNonEmpty(revExt.Summary, strings.TrimSpace(revRes.Result.RawOutput), fmt.Sprintf("Completed adversarial review loop %d", loop+1))
			lastSummary = summary
			msg := domain.RoomMessage{
				RoomID:      st.room.ID,
				RunID:       st.run.ID,
				StageExecID: revSE.ID,
				MessageKind: domain.MsgKindWorkerReport,
				ActorID:     reviewerActor.ID,
				AuthorBadge: buildAuthorBadge(reviewerRole, revRes),
				SummaryMD:   summary,
				CreatedVia:  "runtime",
			}
			_ = e.store.AddMessage(ctx, &msg)
			e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: st.room.ID, Payload: msg})
		} else {
			lastSummary = revExt.StepMessages[len(revExt.StepMessages)-1].SummaryMD
		}

		// Ensure `workmesh step` findings have raised_by_model / target_model populated,
		// OR parse findings from output JSON if none were inserted via step.
		findingsAdded := false
		if len(revExt.StepFindings) > 0 {
			findingsAdded = true
			for _, f := range revExt.StepFindings {
				e.backfillFindingModels(ctx, f.ID, reviewerModel, targetModel)
			}
		} else {
			parsedFindings := ParseFindingsFromOutput(revRes.Result.RawOutput, revExt)
			for _, pf := range parsedFindings {
				artKey := firstNonEmpty(pf.ArtifactKey, stage.TargetArtifact)
				artVer := targetArt.Version
				if artVer == 0 {
					artVer = 1
				}
				f := domain.DebateFinding{
					ID:              domain.NewID("fnd"),
					RoomID:          st.room.ID,
					RunID:           st.run.ID,
					ArtifactKey:     artKey,
					ArtifactVersion: artVer,
					RaisedByRole:    stage.ReviewerRole,
					RaisedByModel:   reviewerModel,
					TargetRole:      stage.AuthorRole,
					TargetModel:     targetModel,
					Severity:        pf.Severity,
					Title:           pf.Title,
					CritiqueMD:      pf.CritiqueMD,
					EvidenceKeys:    pf.EvidenceKeys,
					OptionALabel:    pf.OptionALabel,
					OptionBLabel:    pf.OptionBLabel,
					Status:          domain.FindingOpen,
				}
				if err := e.store.AddFinding(ctx, &f); err == nil {
					findingsAdded = true
				}
			}
		}
		if findingsAdded {
			e.emitEvent(domain.SSEEvent{
				Type:   "debate.updated",
				RoomID: st.room.ID,
				Payload: map[string]any{
					"runId":   st.run.ID,
					"stageId": stage.ID,
				},
			})
		}

		// Validate citations on reviewer text and finish reviewer StageExecution
		rvc, rmc := debate.ExtractAndValidateCitations(revRes.Result.RawOutput+" "+lastSummary, st.validEvKeys)
		_ = e.store.FinishStageExecution(ctx, revSE.ID, domain.StageSucceeded, "", rvc, rmc)
		e.emitStageFinished(st.room.ID, revSE.ID, stage.ID, domain.StageSucceeded)

		// Inspect open findings matching TriggerLoopOnSeverities
		roomFindings, err := e.store.ListFindings(ctx, st.room.ID)
		if err != nil {
			return flowSignal{}, err
		}
		blocking := filterOpenBlockingFindings(roomFindings, stage.TargetArtifact, stage.TriggerLoopOnSeverities)
		if len(blocking) == 0 {
			break
		}

		if loop < maxLoops {
			authSE := domain.StageExecution{
				ID:             domain.NewID("stx"),
				RunID:          st.run.ID,
				RoomID:         st.room.ID,
				StageID:        stage.ID,
				StageKind:      "review_loop",
				OuterLoopIndex: outer,
				InnerLoopIndex: loop,
				RoleID:         stage.AuthorRole,
				ActorID:        authorActor.ID,
				Status:         domain.StageRunning,
				StartedAt:      domain.NowRFC3339(),
			}
			if err := e.store.CreateStageExecution(ctx, &authSE); err != nil {
				return flowSignal{}, fmt.Errorf("create review_loop author execution %s: %w", stage.ID, err)
			}
			e.emitEvent(domain.SSEEvent{
				Type:   "stage.started",
				RoomID: st.room.ID,
				Payload: map[string]any{
					"stageExecId": authSE.ID,
					"stageId":     stage.ID,
					"stageKind":   authSE.StageKind,
					"runId":       st.run.ID,
					"roleId":      stage.AuthorRole,
					"outerLoop":   outer,
					"innerLoop":   loop,
				},
			})

			ledgerPrompt := debate.FormatFindingsPrompt(blocking)
			authorPrompt := buildAuthorFixPrompt(stage, targetArt, ledgerPrompt)
			authInputs := buildStageInputs(st.getArtifactsCopy(), st.getOutputsCopy(), st.getGateCtxCopy())
			authInputs["findings.md"] = ledgerPrompt

			authRes, authExt, authErr := e.invokeRoleAttempt(ctx, st, authSE, stage.AuthorRole, authorActor, authorRole, authorPrompt, "artifact_draft", st.evidence, authInputs)
			if st.activeState != nil && st.activeState.finishing.Load() {
				e.persistStepExtras(ctx, st, authSE, stage.ID, stage.AuthorRole, authorActor, authorRole, authRes, authExt)
				_ = e.store.FinishStageExecution(context.Background(), authSE.ID, domain.StageEarlyFinished, "", nil, nil)
				e.emitStageFinished(st.room.ID, authSE.ID, stage.ID, domain.StageEarlyFinished)
				return flowSignal{kind: flowEarlyFinish}, nil
			}
			if authErr != nil {
				_ = e.store.FinishStageExecution(context.Background(), authSE.ID, domain.StageFailed, "", nil, nil)
				e.emitStageFinished(st.room.ID, authSE.ID, stage.ID, domain.StageFailed)
				return flowSignal{}, authErr
			}

			// Check if author created next version of TargetArtifact via step or output
			newVer := targetArt.Version + 1
			var stepWroteTarget bool
			for _, a := range authExt.StepArtifacts {
				if a.ArtifactKey == stage.TargetArtifact {
					stepWroteTarget = true
					newVer = a.Version
					st.mu.Lock()
					st.artifacts[a.ArtifactKey] = a.ContentMD
					st.mu.Unlock()
					e.emitEvent(domain.SSEEvent{Type: "artifact.created", RoomID: st.room.ID, Payload: a})
				}
			}
			if !stepWroteTarget && stage.TargetArtifact != "" {
				content := extractArtifactContent(authExt, authRes.Result.RawOutput)
				if content != "" {
					gitSHA := e.maybeCommitWorktree(ctx, st, stage.ID, stage.AuthorRole, authRes.Workspace.WorkDir)
					newArt := domain.Artifact{
						RoomID:          st.room.ID,
						RunID:           st.run.ID,
						ArtifactKey:     stage.TargetArtifact,
						Title:           firstNonEmpty(targetArt.Title, humanTitle(stage.TargetArtifact)),
						Format:          "markdown",
						ContentMD:       content,
						GitSHA:          gitSHA,
						ProducedByActor: authorActor.ID,
						ChangeNote:      fmt.Sprintf("Resolved %d review finding(s) in loop %d", len(blocking), loop+1),
					}
					if err := e.store.SaveArtifactNextVersion(ctx, &newArt); err == nil {
						newVer = newArt.Version
						st.mu.Lock()
						st.artifacts[newArt.ArtifactKey] = newArt.ContentMD
						st.mu.Unlock()
						e.emitEvent(domain.SSEEvent{Type: "artifact.created", RoomID: st.room.ID, Payload: newArt})
					}
				}
			}

			if len(authExt.StepMessages) == 0 {
				authSummary := firstNonEmpty(authExt.Summary, strings.TrimSpace(authRes.Result.RawOutput), fmt.Sprintf("Revised %s to v%d", stage.TargetArtifact, newVer))
				lastSummary = authSummary
				msg := domain.RoomMessage{
					RoomID:      st.room.ID,
					RunID:       st.run.ID,
					StageExecID: authSE.ID,
					MessageKind: domain.MsgKindWorkerReport,
					ActorID:     authorActor.ID,
					AuthorBadge: buildAuthorBadge(authorRole, authRes),
					SummaryMD:   authSummary,
					CreatedVia:  "runtime",
				}
				_ = e.store.AddMessage(ctx, &msg)
				e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: st.room.ID, Payload: msg})
			}

			// Mark open blocking findings as FIXED in newVer (unless author already resolved them)
			latestFindings, _ := e.store.ListFindings(ctx, st.room.ID)
			resolvedMap := make(map[string]string, len(latestFindings))
			for _, lf := range latestFindings {
				resolvedMap[lf.ID] = lf.Status
			}
			for _, bf := range blocking {
				if curStatus := resolvedMap[bf.ID]; curStatus == domain.FindingOpen || curStatus == "" {
					verCopy := newVer
					_ = e.store.ResolveFinding(ctx, bf.ID, domain.FindingFixed, &verCopy, fmt.Sprintf("Fixed in v%d", newVer))
				}
			}
			e.emitEvent(domain.SSEEvent{
				Type:   "debate.updated",
				RoomID: st.room.ID,
				Payload: map[string]any{
					"runId":   st.run.ID,
					"stageId": stage.ID,
				},
			})

			avc, amc := debate.ExtractAndValidateCitations(authRes.Result.RawOutput+" "+st.getArtifactsCopy()[stage.TargetArtifact], st.validEvKeys)
			_ = e.store.FinishStageExecution(ctx, authSE.ID, domain.StageSucceeded, "", avc, amc)
			e.emitStageFinished(st.room.ID, authSE.ID, stage.ID, domain.StageSucceeded)
			continue
		}

		// Max loops exhausted and blocking findings still open -> mark NEEDS_HITL
		for _, bf := range blocking {
			_ = e.store.ResolveFinding(ctx, bf.ID, domain.FindingNeedsHITL, nil, "Escalated to HITL after max review loops")
		}
		e.emitEvent(domain.SSEEvent{
			Type:   "debate.updated",
			RoomID: st.room.ID,
			Payload: map[string]any{
				"runId":   st.run.ID,
				"stageId": stage.ID,
			},
		})
	}

	st.mu.Lock()
	st.stageOutputs[stage.ID] = lastSummary
	st.mu.Unlock()

	return flowSignal{kind: flowNext}, nil
}

func (e *Engine) runLoopGroup(ctx context.Context, st *execState, group playbook.Stage, loopDepth int) (flowSignal, error) {
	maxLoops := group.MaxLoops
	if maxLoops <= 0 {
		maxLoops = 1
	}
	if maxLoops > playbook.MaxAllowedLoops {
		maxLoops = playbook.MaxAllowedLoops
	}

	iter := st.getLoopIndex(loopDepth)
	if iter < 0 {
		iter = 0
	}
	if iter >= maxLoops {
		return flowSignal{}, fmt.Errorf("loop_group %q exceeded max_loops=%d", group.ID, maxLoops)
	}

	for idx := 0; idx < len(group.Stages); {
		if err := ctx.Err(); err != nil {
			if st.activeState != nil && st.activeState.finishing.Load() {
				return flowSignal{kind: flowEarlyFinish}, nil
			}
			return flowSignal{}, err
		}
		if st.activeState != nil && st.activeState.finishing.Load() {
			return flowSignal{kind: flowEarlyFinish}, nil
		}

		stage := group.Stages[idx]
		if st.isBranchSkipped(stage.ID) {
			if !st.isNodeCompleted(stage.ID) {
				outer, inner := st.loopIndices()
				_ = e.recordSkippedStage(ctx, st, stage, outer, inner, "skipped by decision_gate branch")
				st.markNodeCompleted(stage.ID)
				_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)
			}
			idx++
			continue
		}

		if st.isNodeCompleted(stage.ID) {
			idx++
			continue
		}

		whenOK, err := e.evalWhenCondition(stage, st.getRoom(), st.getOutputsCopy())
		if err != nil {
			return flowSignal{}, fmt.Errorf("stage %q when condition: %w", stage.ID, err)
		}
		if !whenOK {
			outer, inner := st.loopIndices()
			_ = e.recordSkippedStage(ctx, st, stage, outer, inner, "when condition evaluated false")
			st.markNodeCompleted(stage.ID)
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)
			idx++
			continue
		}

		st.mu.Lock()
		st.cursor.StageID = stage.ID
		st.mu.Unlock()
		_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)

		sig, err := e.executeStage(ctx, st, stage, loopDepth)
		if err != nil {
			return flowSignal{}, err
		}

		switch sig.kind {
		case flowNext:
			st.markNodeCompleted(stage.ID)
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, stage.ID, st.snapshotCursor(), false)
			idx++

		case flowEarlyFinish, flowEscalateHITL, flowWaitingHITL:
			return sig, nil

		case flowBreakInnerLoop:
			if loopDepth >= 2 {
				st.markNodeCompleted(group.ID)
				st.setLoopIndex(loopDepth, 0)
				_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, group.ID, st.snapshotCursor(), false)
				return flowSignal{kind: flowNext}, nil
			}
			st.markNodeCompleted(group.ID)
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, group.ID, st.snapshotCursor(), false)
			return flowSignal{kind: flowNext}, nil

		case flowBreakOuterLoop:
			if loopDepth >= 2 {
				st.setLoopIndex(loopDepth, 0)
				return sig, nil
			}
			st.markNodeCompleted(group.ID)
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, group.ID, st.snapshotCursor(), false)
			return flowSignal{kind: flowNext}, nil

		case flowRetryStage:
			targetIdx := indexOfStage(group.Stages, sig.targetID)
			if targetIdx < 0 {
				if loopDepth >= 2 {
					st.setLoopIndex(loopDepth, 0)
					return sig, nil
				}
				return flowSignal{}, fmt.Errorf("loop_group %q: unknown retry_stage target %q", group.ID, sig.targetID)
			}
			iter++
			if iter >= maxLoops {
				return flowSignal{}, fmt.Errorf("loop_group %q exceeded max_loops=%d retrying %q", group.ID, maxLoops, sig.targetID)
			}
			st.setLoopIndex(loopDepth, iter)
			st.setLoopFeedback(sig.feedback)
			st.clearCompletedSubtree(group.Stages[targetIdx:])
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, sig.targetID, st.snapshotCursor(), false)
			idx = targetIdx

		case flowContinueInnerLoop:
			targetIdx := indexOfStage(group.Stages, sig.targetID)
			if targetIdx < 0 {
				if loopDepth >= 2 {
					st.setLoopIndex(loopDepth, 0)
					return sig, nil
				}
				return flowSignal{}, fmt.Errorf("loop_group %q: unknown continue_inner_loop target %q", group.ID, sig.targetID)
			}
			iter++
			if iter >= maxLoops {
				return flowSignal{}, fmt.Errorf("loop_group %q exceeded max_loops=%d continuing inner stage %q", group.ID, maxLoops, sig.targetID)
			}
			st.setLoopIndex(loopDepth, iter)
			st.setLoopFeedback(sig.feedback)
			st.clearCompletedSubtree(group.Stages[targetIdx:])
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, sig.targetID, st.snapshotCursor(), false)
			idx = targetIdx

		case flowContinueOuterLoop:
			if loopDepth >= 2 {
				st.setLoopIndex(loopDepth, 0)
				return sig, nil
			}
			targetIdx := indexOfStage(group.Stages, sig.targetID)
			if targetIdx < 0 {
				return flowSignal{}, fmt.Errorf("loop_group %q: unknown continue_outer_loop target %q", group.ID, sig.targetID)
			}
			iter++
			if iter >= maxLoops {
				return flowSignal{}, fmt.Errorf("loop_group %q exceeded max_loops=%d continuing outer stage %q", group.ID, maxLoops, sig.targetID)
			}
			st.setLoopIndex(1, iter)
			st.setLoopIndex(2, 0)
			st.setLoopFeedback(sig.feedback)
			st.clearCompletedSubtree(group.Stages[targetIdx:])
			_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, sig.targetID, st.snapshotCursor(), false)
			idx = targetIdx

		case flowGotoStage:
			if targetIdx := indexOfStage(group.Stages, sig.targetID); targetIdx > idx {
				st.markNodeCompleted(stage.ID)
				idx = targetIdx
			} else {
				st.markNodeCompleted(stage.ID)
				idx++
			}
		}
	}

	st.markNodeCompleted(group.ID)
	if loopDepth >= 2 {
		st.setLoopIndex(loopDepth, 0)
	}
	_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunRunning, group.ID, st.snapshotCursor(), false)
	return flowSignal{kind: flowNext}, nil
}

func (e *Engine) executeHitlGateStage(ctx context.Context, st *execState, stage playbook.Stage) (flowSignal, error) {
	outer, inner := st.loopIndices()
	wmActor, _ := e.ensureSystemActor(ctx, "workmesh", "Workmesh Runtime")

	se := domain.StageExecution{
		ID:             domain.NewID("stx"),
		RunID:          st.run.ID,
		RoomID:         st.room.ID,
		StageID:        stage.ID,
		StageKind:      "hitl_gate",
		OuterLoopIndex: outer,
		InnerLoopIndex: inner,
		ActorID:        wmActor.ID,
		Status:         domain.StageSucceeded,
		StartedAt:      domain.NowRFC3339(),
		FinishedAt:     domain.NowRFC3339(),
	}
	if err := e.store.CreateStageExecution(ctx, &se); err != nil {
		return flowSignal{}, fmt.Errorf("create hitl_gate execution %s: %w", stage.ID, err)
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "stage.started",
		RoomID: st.room.ID,
		Payload: map[string]any{
			"stageExecId": se.ID,
			"stageId":     stage.ID,
			"stageKind":   se.StageKind,
			"runId":       st.run.ID,
		},
	})
	e.emitStageFinished(st.room.ID, se.ID, stage.ID, domain.StageSucceeded)

	summary := fmt.Sprintf("Paused at HITL gate `%s` (%s) awaiting human approval.", stage.ID, firstNonEmpty(stage.Title, stage.ID))
	e.runPMStageUpdate(ctx, st, stage.ID, "hitl_gate", summary, summary, true)
	e.enterWaitingHITL(ctx, st, stage.ID, summary)
	return flowSignal{kind: flowWaitingHITL, targetID: stage.ID}, nil
}

func (e *Engine) enterWaitingHITL(ctx context.Context, st *execState, hitlStageID, summary string) {
	st.markNodeCompleted(hitlStageID)
	st.mu.Lock()
	st.cursor.StageID = hitlStageID
	st.cursor.PausedAtHitlID = hitlStageID
	st.run.Status = domain.RunWaitingHITL
	st.run.CurrentStageID = hitlStageID
	st.run.ResumeCursor = st.cursor
	st.mu.Unlock()

	_ = e.saveResumeCursor(ctx, st.run.ID, domain.RunWaitingHITL, hitlStageID, st.snapshotCursor(), false)
	_ = e.store.UpdateRoomStatus(ctx, st.room.ID, domain.RoomWaitingHITL)

	if strings.TrimSpace(summary) == "" {
		summary = fmt.Sprintf("Run %s paused at HITL gate %s awaiting human approval.", st.run.ID, hitlStageID)
	}
	if wmActor, err := e.ensureSystemActor(ctx, "workmesh", "Workmesh Runtime"); err == nil {
		msg := domain.RoomMessage{
			RoomID:      st.room.ID,
			RunID:       st.run.ID,
			MessageKind: domain.MsgKindSystem,
			ActorID:     wmActor.ID,
			AuthorBadge: "hitl_gate",
			SummaryMD:   summary,
			CreatedVia:  "runtime",
		}
		_ = e.store.AddMessage(ctx, &msg)
		e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: st.room.ID, Payload: msg})
	}

	freshRoom, err := e.store.GetRoom(ctx, st.room.ID)
	if err != nil {
		freshRoom = st.getRoom()
		freshRoom.Status = domain.RoomWaitingHITL
	}

	e.emitEvent(domain.SSEEvent{
		Type:   "run.waiting_hitl",
		RoomID: st.room.ID,
		Payload: map[string]any{
			"runId":   st.run.ID,
			"stageId": hitlStageID,
			"summary": summary,
		},
	})
	e.notifyWaitingHITL(ctx, freshRoom, summary)
}

func (e *Engine) invokeRoleAttempt(
	ctx context.Context,
	st *execState,
	se domain.StageExecution,
	roleID string,
	actor domain.Actor,
	role playbook.Role,
	prompt string,
	outputSchema string,
	evidence []domain.EvidenceItem,
	inputs map[string]string,
) (executor.ChainResult, executor.ExtractedOutput, error) {
	if e.worker == nil {
		return executor.ChainResult{}, executor.ExtractedOutput{}, fmt.Errorf("engine has no WorkerTransport configured")
	}

	freshRoom, err := e.store.GetRoom(ctx, st.room.ID)
	if err == nil {
		st.setRoom(freshRoom)
	} else {
		freshRoom = st.getRoom()
	}

	outer, inner := st.loopIndices()
	attemptStart := domain.NowRFC3339()
	vars := st.snapshotTemplateVars()
	changeID := ""
	if s, ok := vars.Item["change_id"].(string); ok {
		changeID = strings.TrimSpace(s)
	}
	if changeID == "" {
		if s, ok := vars.Item["changeId"].(string); ok {
			changeID = strings.TrimSpace(s)
		}
	}

	cfg := e.snapshotConfig()
	serverURL := ""
	if cfg != nil && cfg.Port > 0 {
		serverURL = fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	}

	var timeout time.Duration
	agentsDir := ""
	skillsDir := ""
	if cfg != nil {
		if prof, ok := cfg.RuntimeProfiles.Profiles[role.Profile]; ok && prof.TimeoutSec > 0 {
			timeout = time.Duration(prof.TimeoutSec) * time.Second
		}
		agentsDir = strings.TrimSpace(cfg.AgentsDir)
		skillsDir = strings.TrimSpace(cfg.SkillsDir)
	}

	persona := playbook.LoadRolePersona(agentsDir, st.playbook.ID, roleID, role)
	mergedSkillSlugs := append([]string(nil), role.Skills...)
	mergedSkillSlugs = append(mergedSkillSlugs, persona.LocalSkills...)
	inlineSkills := loadInlineSkillsMap(persona.SkillsDir, skillsDir, mergedSkillSlugs)

	var sharedContextMD string
	effectivePrompt := prompt
	if isOrchestratorEnabled(cfg, st.playbook) {
		var scSnap *domain.SharedContextSnapshot
		if e.store != nil {
			scSnap, _ = e.store.GetLatestSharedContext(ctx, freshRoom.ID)
		}
		if scSnap == nil {
			scSnap = st.getSharedContext()
		}
		if scSnap != nil {
			useNeutral := se.StageKind == "review_loop" && outputSchema == "review_findings"
			if useNeutral {
				sharedContextMD = scSnap.NeutralMD
			} else {
				sharedContextMD = scSnap.RenderedMD
			}
			if strings.TrimSpace(sharedContextMD) != "" && !strings.Contains(effectivePrompt, "Curated Shared Context") {
				effectivePrompt += "\n\n## Curated Shared Context (`.workmesh/SHARED_CONTEXT.md`)\n" + sharedContextMD
			}
		}
	}

	effectiveModel := strings.TrimSpace(role.Model)
	if effectiveModel == "" && cfg != nil {
		if prof, ok := cfg.RuntimeProfiles.Profiles[role.Profile]; ok {
			effectiveModel = strings.TrimSpace(prof.Model)
		}
	}

	req := executor.ChainRequest{
		Room:               freshRoom,
		RunID:              st.run.ID,
		StageExecID:        se.ID,
		StageID:            se.StageID,
		RoleID:             roleID,
		RoleLabel:          role.Label,
		RoleSoul:           persona.SoulMD,
		RoleMemory:         persona.MemoryMD,
		Skills:             role.Skills,
		RoleLocalSkillsDir: persona.SkillsDir,
		InlineSkills:       inlineSkills,
		SharedContextMD:    sharedContextMD,
		ProfileID:          role.Profile,
		ModelOverride:      strings.TrimSpace(role.Model),
		ChangeID:     changeID,
		Prompt:       effectivePrompt,
		OutputSchema: outputSchema,
		Evidence:     evidence,
		Inputs:       inputs,
		ServerURL:    serverURL,
		Timeout:      timeout,
		ExtraContext: map[string]any{
			"outer_loop": outer,
			"inner_loop": inner,
		},
		OnDelta: func(delta string) {
			if delta == "" {
				return
			}
			payload := map[string]any{
				"delta":       delta,
				"stageExecId": se.ID,
				"runId":       st.run.ID,
				"roleId":      roleID,
				"actorSlug":   actor.Slug,
				"profileId":   role.Profile,
			}
			if effectiveModel != "" {
				payload["modelName"] = effectiveModel
			}
			e.emitEvent(domain.SSEEvent{
				Type:    "agent.delta",
				RoomID:  freshRoom.ID,
				Payload: payload,
			})
		},
		OnEvent: func(ev domain.SSEEvent) {
			if ev.Type == "attempt.started" && st.activeState != nil {
				if payload, ok := ev.Payload.(map[string]any); ok {
					if attID, ok := payload["attemptId"].(string); ok && attID != "" {
						if freshRoom.WorkspaceMode == domain.WorkspaceGitWorktree {
							if r, err := e.store.GetRoom(context.Background(), freshRoom.ID); err == nil && r.WorktreePath != "" {
								st.activeState.addWorkDir(r.WorktreePath)
							}
						} else {
							wsDir := filepath.Join(e.dataDir(), "workspaces", safeWorkspaceSeg(freshRoom.ID, "room"), safeWorkspaceSeg(attID, ""))
							st.activeState.addWorkDir(wsDir)
						}
					}
				}
			}
			e.emitEvent(ev)
		},
	}

	chainRes, dispatchErr := e.worker.DispatchAttempt(ctx, req)

	if dispatchErr == nil && chainRes.Result.ExitCode == 0 && agentsDir != "" {
		syncBackRoleMemory(agentsDir, st.playbook.ID, roleID, persona.MemoryMD, chainRes.Workspace)
	}

	if st.activeState != nil && chainRes.Workspace.WorkDir != "" {
		st.activeState.addWorkDir(chainRes.Workspace.WorkDir)
	}
	if updatedRoom, err := e.store.GetRoom(context.Background(), freshRoom.ID); err == nil {
		st.setRoom(updatedRoom)
		if st.activeState != nil && updatedRoom.WorktreePath != "" {
			st.activeState.addWorkDir(updatedRoom.WorktreePath)
		}
	}

	var extracted executor.ExtractedOutput
	if e.extractor != nil {
		extractCtx := ctx
		if extractCtx == nil || extractCtx.Err() != nil {
			extractCtx = context.Background()
		}
		if ext, eerr := e.extractor.Extract(extractCtx, executor.ExtractRequest{
			RoomID:      freshRoom.ID,
			RunID:       st.run.ID,
			StageExecID: se.ID,
			AttemptID:   chainRes.AttemptID,
			WorkDir:     chainRes.Workspace.WorkDir,
			RawOutput:   chainRes.Result.RawOutput,
			SchemaHint:  outputSchema,
			StartedAt:   attemptStart,
		}); eerr == nil {
			extracted = ext
		}
	}

	return chainRes, extracted, dispatchErr
}

func (e *Engine) persistAttemptResults(
	ctx context.Context,
	st *execState,
	se domain.StageExecution,
	stageID string,
	roleID string,
	actor domain.Actor,
	role playbook.Role,
	producesArtifact string,
	changeNote string,
	chainRes executor.ChainResult,
	extracted executor.ExtractedOutput,
	stageStatus string,
) string {
	saveCtx := ctx
	if saveCtx == nil || saveCtx.Err() != nil {
		saveCtx = context.Background()
	}
	roomSnapshot := st.getRoom()
	roomID := roomSnapshot.ID

	var combinedText strings.Builder
	combinedText.WriteString(chainRes.Result.RawOutput)

	// Record any artifacts created via `workmesh step write-artifact`
	stepWroteTarget := false
	for _, a := range extracted.StepArtifacts {
		st.mu.Lock()
		st.artifacts[a.ArtifactKey] = a.ContentMD
		st.mu.Unlock()
		combinedText.WriteByte('\n')
		combinedText.WriteString(a.ContentMD)
		if a.ArtifactKey == producesArtifact {
			stepWroteTarget = true
		}
		e.emitEvent(domain.SSEEvent{Type: "artifact.created", RoomID: roomID, Payload: a})
	}

	if producesArtifact != "" && !stepWroteTarget {
		content := extractArtifactContent(extracted, chainRes.Result.RawOutput)
		if content != "" {
			gitSHA := e.maybeCommitWorktree(saveCtx, st, stageID, roleID, chainRes.Workspace.WorkDir)
			art := domain.Artifact{
				RoomID:          roomID,
				RunID:           st.run.ID,
				ArtifactKey:     producesArtifact,
				Title:           humanTitle(producesArtifact),
				Format:          "markdown",
				ContentMD:       content,
				GitSHA:          gitSHA,
				ProducedByActor: actor.ID,
				ChangeNote:      firstNonEmpty(changeNote, fmt.Sprintf("Produced at stage %s by %s", stageID, roleID)),
			}
			if err := e.store.SaveArtifactNextVersion(saveCtx, &art); err == nil {
				st.mu.Lock()
				st.artifacts[art.ArtifactKey] = art.ContentMD
				st.mu.Unlock()
				combinedText.WriteByte('\n')
				combinedText.WriteString(art.ContentMD)
				e.emitEvent(domain.SSEEvent{Type: "artifact.created", RoomID: roomID, Payload: art})
			}
		}
	} else if roomSnapshot.WorkspaceMode == domain.WorkspaceGitWorktree && stageStatus == domain.StageSucceeded {
		_ = e.maybeCommitWorktree(saveCtx, st, stageID, roleID, chainRes.Workspace.WorkDir)
	}

	// Ensure message exists
	var outputSummary string
	if len(extracted.StepMessages) > 0 {
		lastMsg := extracted.StepMessages[len(extracted.StepMessages)-1]
		outputSummary = lastMsg.SummaryMD
		for _, m := range extracted.StepMessages {
			combinedText.WriteByte('\n')
			combinedText.WriteString(m.SummaryMD)
		}
	} else {
		outputSummary = firstNonEmpty(extracted.Summary, strings.TrimSpace(chainRes.Result.RawOutput), fmt.Sprintf("Completed stage %s", stageID))
		msgKind := domain.MsgKindWorkerReport
		if strings.EqualFold(se.StageKind, "supervisor") {
			msgKind = domain.MsgKindLead
		}
		msg := domain.RoomMessage{
			RoomID:            roomID,
			RunID:             st.run.ID,
			StageExecID:       se.ID,
			ParentStageExecID: se.ParentStageExecID,
			MessageKind:       msgKind,
			ActorID:           actor.ID,
			AuthorBadge:       buildAuthorBadge(role, chainRes),
			SummaryMD:         outputSummary,
			CreatedVia:        "runtime",
		}
		if err := e.store.AddMessage(saveCtx, &msg); err == nil {
			e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: roomID, Payload: msg})
		}
		combinedText.WriteByte('\n')
		combinedText.WriteString(outputSummary)
	}

	st.mu.Lock()
	st.stageOutputs[stageID] = outputSummary
	if roleID != "" {
		st.stageOutputs[stageID+"."+roleID] = outputSummary
	}
	st.mu.Unlock()

	validCites, missingCites := debate.ExtractAndValidateCitations(combinedText.String(), st.validEvKeys)
	_ = e.store.FinishStageExecution(saveCtx, se.ID, stageStatus, "", validCites, missingCites)
	e.emitStageFinished(roomID, se.ID, stageID, stageStatus)
	return outputSummary
}

func (e *Engine) persistStepExtras(
	ctx context.Context,
	st *execState,
	se domain.StageExecution,
	stageID, roleID string,
	actor domain.Actor,
	role playbook.Role,
	chainRes executor.ChainResult,
	extracted executor.ExtractedOutput,
) {
	if len(extracted.StepMessages) == 0 && len(extracted.StepArtifacts) == 0 && len(extracted.StepFindings) == 0 {
		return
	}
	roomID := st.getRoom().ID
	for _, a := range extracted.StepArtifacts {
		st.mu.Lock()
		st.artifacts[a.ArtifactKey] = a.ContentMD
		st.mu.Unlock()
		e.emitEvent(domain.SSEEvent{Type: "artifact.created", RoomID: roomID, Payload: a})
	}
	if len(extracted.StepMessages) > 0 {
		st.mu.Lock()
		st.stageOutputs[stageID] = extracted.StepMessages[len(extracted.StepMessages)-1].SummaryMD
		st.mu.Unlock()
	}
	if len(extracted.StepFindings) > 0 {
		e.emitEvent(domain.SSEEvent{Type: "debate.updated", RoomID: roomID, Payload: map[string]any{"runId": st.run.ID, "stageId": stageID}})
	}
}

func (e *Engine) maybeCommitWorktree(ctx context.Context, st *execState, stageID, roleID, workDir string) string {
	room := st.getRoom()
	if room.WorkspaceMode != domain.WorkspaceGitWorktree {
		return ""
	}
	dir := firstNonEmpty(workDir, room.WorktreePath)
	if dir == "" {
		return ""
	}
	sha, _ := e.FinishWorktreeAttempt(ctx, dir, fmt.Sprintf("workmesh: %s (%s)", stageID, roleID))
	return sha
}

// FinishWorktreeAttempt stages and commits any dirty changes in workDir (excluding .workmesh/)
// and returns the current HEAD git commit SHA.
func (e *Engine) FinishWorktreeAttempt(ctx context.Context, workDir, commitMsg string) (string, error) {
	workDir = strings.TrimSpace(workDir)
	if workDir == "" {
		return "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if out, err := runGitCmd(ctx, workDir, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		return "", nil
	}
	_ = ensureWorkmeshExcluded(ctx, workDir)
	_ = ensureGitAuthorIdentity(ctx, workDir)

	if status, err := runGitCmd(ctx, workDir, "status", "--porcelain"); err == nil && strings.TrimSpace(status) != "" {
		if _, err := runGitCmd(ctx, workDir, "add", "-A"); err != nil {
			return "", fmt.Errorf("git add in worktree %s: %w", workDir, err)
		}
		if strings.TrimSpace(commitMsg) == "" {
			commitMsg = "workmesh: stage checkpoint"
		}
		// Commit only if staged changes actually exist (after .workmesh/ exclusion).
		if _, diffErr := runGitCmd(ctx, workDir, "diff", "--cached", "--quiet"); diffErr != nil {
			if _, err := runGitCmd(ctx, workDir, "commit", "-m", commitMsg); err != nil {
				return "", fmt.Errorf("git commit in worktree %s: %w", workDir, err)
			}
		}
	}
	sha, err := runGitCmd(ctx, workDir, "rev-parse", "HEAD")
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(sha), nil
}

// GitDiffStat computes `git diff --stat` between room.BaseBranch and the room worktree's HEAD/working tree.
func GitDiffStat(ctx context.Context, room domain.Room) (string, error) {
	return computeGitDiff(ctx, room, true)
}

// GitDiffSummary computes a compact stat + unified diff summary for decision_gate state_from.
func GitDiffSummary(ctx context.Context, room domain.Room) (string, error) {
	return computeGitDiff(ctx, room, false)
}

func computeGitDiff(ctx context.Context, room domain.Room, statOnly bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	workDir := strings.TrimSpace(firstNonEmpty(room.WorktreePath, room.RepoPath))
	if workDir == "" {
		return "", fmt.Errorf("worktreePath or repoPath is required for git diff")
	}
	baseBranch := strings.TrimSpace(room.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}

	baseRef := baseBranch
	if room.IsolatedGitMeta && strings.TrimSpace(room.RepoPath) != "" {
		if sha, err := runGitCmd(ctx, room.RepoPath, "rev-parse", "--verify", baseBranch); err == nil {
			sha = strings.TrimSpace(sha)
			if _, err := runGitCmd(ctx, workDir, "cat-file", "-e", sha+"^{commit}"); err != nil {
				_, _ = runGitCmd(ctx, workDir, "fetch", "--no-tags", room.RepoPath, baseBranch)
			}
			if _, err := runGitCmd(ctx, workDir, "cat-file", "-e", sha+"^{commit}"); err == nil {
				baseRef = sha
			}
		}
	} else if _, err := runGitCmd(ctx, workDir, "rev-parse", "--verify", baseRef); err != nil {
		if _, err2 := runGitCmd(ctx, workDir, "rev-parse", "--verify", "HEAD~1"); err2 == nil {
			baseRef = "HEAD~1"
		} else {
			baseRef = "HEAD"
		}
	}

	var sections []string
	args := []string{"diff"}
	if statOnly {
		args = append(args, "--stat")
	} else {
		args = append(args, "--stat", "--patch")
	}

	committed, err := runGitCmd(ctx, workDir, append(args, baseRef+"...HEAD")...)
	if err != nil {
		committed, err = runGitCmd(ctx, workDir, append(args, baseRef+"..HEAD")...)
		if err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(committed) != "" {
		sections = append(sections, strings.TrimSpace(committed))
	}

	uncommitted, err := runGitCmd(ctx, workDir, append(args, "HEAD")...)
	if err == nil && strings.TrimSpace(uncommitted) != "" {
		sections = append(sections, "Uncommitted:\n"+strings.TrimSpace(uncommitted))
	}
	if untracked, err := runGitCmd(ctx, workDir, "ls-files", "--others", "--exclude-standard"); err == nil {
		var files []string
		for _, l := range strings.Split(strings.TrimSpace(untracked), "\n") {
			l = strings.TrimSpace(l)
			if l != "" && l != ".workmesh" && !strings.HasPrefix(l, ".workmesh/") {
				files = append(files, l)
			}
		}
		if len(files) > 0 {
			sections = append(sections, "Untracked files:\n"+strings.Join(files, "\n"))
		}
	}

	combined := strings.TrimSpace(strings.Join(sections, "\n\n"))
	const maxSummaryBytes = 32 * 1024
	if !statOnly && len(combined) > maxSummaryBytes {
		combined = combined[:maxSummaryBytes] + "\n... [diff truncated] ..."
	}
	return combined, nil
}

func (e *Engine) buildDecisionState(ctx context.Context, st *execState, room domain.Room, stage playbook.Stage) string {
	if len(stage.StateFrom) == 0 {
		outs := st.getOutputsCopy()
		var parts []string
		for k, v := range outs {
			parts = append(parts, fmt.Sprintf("### %s\n%s", k, v))
		}
		sort.Strings(parts)
		return strings.Join(parts, "\n\n")
	}

	arts := st.getArtifactsCopy()
	gateCtx := st.getGateCtxCopy()
	outs := st.getOutputsCopy()

	var sections []string
	for _, spec := range stage.StateFrom {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		switch {
		case strings.HasPrefix(spec, "artifacts."):
			key := strings.TrimPrefix(spec, "artifacts.")
			content := arts[key]
			if content == "" && e.store != nil {
				if a, err := e.store.GetLatestArtifact(ctx, room.ID, key); err == nil {
					content = a.ContentMD
				}
			}
			sections = append(sections, fmt.Sprintf("### Artifact: %s\n%s", key, content))

		case strings.HasPrefix(spec, "evidence."):
			key := strings.TrimPrefix(spec, "evidence.")
			var matched []string
			for _, ev := range st.evidence {
				if ev.EvKey == key || ev.EvKey == "ev:"+key || strings.TrimPrefix(ev.EvKey, "ev:") == key {
					matched = append(matched, fmt.Sprintf("#### %s (%s)\n%s", ev.Title, ev.EvKey, ev.ContentText))
				}
			}
			sections = append(sections, fmt.Sprintf("### Evidence: %s\n%s", key, strings.Join(matched, "\n\n")))

		case spec == "git.diff_stat":
			diffStat, err := GitDiffStat(ctx, room)
			if err != nil {
				diffStat = fmt.Sprintf("(git diff stat unavailable: %v)", err)
			}
			sections = append(sections, fmt.Sprintf("### git.diff_stat\n%s", diffStat))

		case spec == "git.diff_summary":
			diffSum, err := GitDiffSummary(ctx, room)
			if err != nil {
				diffSum = fmt.Sprintf("(git diff summary unavailable: %v)", err)
			}
			sections = append(sections, fmt.Sprintf("### git.diff_summary\n%s", diffSum))

		default:
			if val, ok := gateCtx[spec]; ok {
				sections = append(sections, fmt.Sprintf("### %s\n%s", spec, val))
			} else if val, ok := outs[spec]; ok {
				sections = append(sections, fmt.Sprintf("### %s\n%s", spec, val))
			}
		}
	}
	return strings.Join(sections, "\n\n")
}

func pickRepairProfile(cfg *config.Config) *config.ProfileConfig {
	if cfg == nil {
		return nil
	}
	evMap := cfg.RuntimeProfiles.Evaluators
	order := make([]string, 0, len(evMap)+3)
	if def := strings.TrimSpace(cfg.RuntimeProfiles.DefaultEvaluator); def != "" && !strings.EqualFold(def, "auto") {
		order = append(order, def)
	}
	order = append(order, "jev", "gemini_decision")
	var extra []string
	for k := range evMap {
		if k != "jev" && k != "gemini_decision" && k != cfg.RuntimeProfiles.DefaultEvaluator {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	order = append(order, extra...)
	for _, id := range order {
		if ev, ok := evMap[id]; ok && ev.FallbackProfile != "" {
			if p, exists := cfg.RuntimeProfiles.Profiles[ev.FallbackProfile]; exists {
				cp := p
				return &cp
			}
		}
	}
	return nil
}

func systemActorMeta(providerName string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(providerName)) {
	case "gemini_decision":
		return "gemini_decision", "Gemini Decision (System 1)"
	case "jev":
		return "jev", "TypeSafe Jev (System 1)"
	case "fallback_llm":
		return "system1_llm", "System 1 LLM Fallback"
	case "offline_fallback":
		return "system1_offline", "System 1 Offline Fallback"
	default:
		return "system1", "System 1 Decision Gate"
	}
}

func (e *Engine) resolveEvaluators() (gate.EvaluatorProvider, gate.EvaluatorProvider) {
	return e.resolveEvaluatorsForStage("")
}

func (e *Engine) resolveEvaluatorsForStage(stageProvider string) (gate.EvaluatorProvider, gate.EvaluatorProvider) {
	e.cfgMu.RLock()
	primary := e.evaluator
	fallback := e.fallbackEvaluator
	cfg := e.cfg
	named := e.namedEvaluators
	e.cfgMu.RUnlock()

	if primary == nil && cfg != nil {
		p, fb, n := gate.BuildEvaluatorRegistry(cfg)
		primary = p
		if fallback == nil {
			fallback = fb
		}
		if len(named) == 0 {
			named = n
		}
	}

	sp := strings.ToLower(strings.TrimSpace(stageProvider))
	if sp != "" && sp != "auto" && sp != "system1" {
		if specific, ok := named[sp]; ok && specific != nil {
			var alts []gate.EvaluatorProvider
			if primary != nil && primary.Name() != specific.Name() {
				alts = append(alts, primary)
			}
			if cleanedFb := gate.FilterEvaluator(fallback, specific.Name()); cleanedFb != nil {
				alts = append(alts, cleanedFb)
			}
			if len(alts) > 0 {
				return specific, gate.NewChainedEvaluator(alts...)
			}
			return specific, nil
		}
	}
	return primary, fallback
}

func (e *Engine) ensureRoleActor(ctx context.Context, pb playbook.Playbook, roleID string) (domain.Actor, playbook.Role, error) {
	role, ok := pb.Roles[roleID]
	if !ok {
		return domain.Actor{}, playbook.Role{}, fmt.Errorf("unknown role %q in playbook %q", roleID, pb.ID)
	}
	slug := strings.TrimPrefix(strings.TrimSpace(role.Mention), "@")
	if slug == "" {
		slug = roleID
	}
	actorID := "act_role_" + safeWorkspaceSeg(slug, roleID)
	if existing, err := e.store.GetActorBySlug(ctx, slug); err == nil && existing.ID != "" {
		actorID = existing.ID
	}
	actor := domain.Actor{
		ID:               actorID,
		Kind:             domain.ActorAgent,
		Slug:             slug,
		DisplayName:      firstNonEmpty(role.Label, roleID),
		RuntimeProfileID: role.Profile,
		CreatedAt:        domain.NowRFC3339(),
	}
	if err := e.store.UpsertActor(ctx, actor); err != nil {
		return domain.Actor{}, role, fmt.Errorf("upsert actor %s: %w", slug, err)
	}
	if refreshed, err := e.store.GetActorBySlug(ctx, slug); err == nil {
		actor = refreshed
	}
	return actor, role, nil
}

func (e *Engine) ensureSystemActor(ctx context.Context, slug, displayName string) (domain.Actor, error) {
	if existing, err := e.store.GetActorBySlug(ctx, slug); err == nil && existing.ID != "" {
		return existing, nil
	}
	actor := domain.Actor{
		ID:          "act_sys_" + safeWorkspaceSeg(slug, "system"),
		Kind:        domain.ActorSystem,
		Slug:        slug,
		DisplayName: displayName,
		CreatedAt:   domain.NowRFC3339(),
	}
	if err := e.store.UpsertActor(ctx, actor); err != nil {
		return actor, err
	}
	return actor, nil
}

func (e *Engine) recordSkippedStage(ctx context.Context, st *execState, stage playbook.Stage, outer, inner int, reason string) error {
	se := domain.StageExecution{
		ID:             domain.NewID("stx"),
		RunID:          st.run.ID,
		RoomID:         st.room.ID,
		StageID:        stage.ID,
		StageKind:      stage.Kind,
		OuterLoopIndex: outer,
		InnerLoopIndex: inner,
		Status:         domain.StageSkipped,
		GateVerdictJSON: mustMarshalJSON(map[string]any{
			"skipped": true,
			"reason":  reason,
		}),
		StartedAt:  domain.NowRFC3339(),
		FinishedAt: domain.NowRFC3339(),
	}
	if err := e.store.CreateStageExecution(ctx, &se); err != nil {
		return err
	}
	e.emitStageFinished(st.room.ID, se.ID, stage.ID, domain.StageSkipped)
	return nil
}

func (e *Engine) emitStageFinished(roomID, stageExecID, stageID, status string) {
	if e.tracer != nil && e.store != nil && stageExecID != "" {
		if se, err := e.store.GetStageExecution(context.Background(), stageExecID); err == nil {
			skipWrapper := status != domain.StageSkipped && (se.StageKind == "command_gate" || se.StageKind == "supervisor_gate" || se.StageKind == "decision_gate")
			if !skipWrapper {
				spStatus := domain.SpanStatusOK
				switch status {
				case domain.StageFailed:
					spStatus = domain.SpanStatusError
				case domain.StageSkipped:
					spStatus = domain.SpanStatusSkipped
				}
				ended := firstNonEmpty(se.FinishedAt, domain.NowRFC3339())
				e.tracer.RecordSpan(context.Background(), domain.TraceSpan{
					ID:           se.ID,
					TraceID:      se.RunID,
					RunID:        se.RunID,
					RoomID:       se.RoomID,
					ParentSpanID: firstNonEmpty(se.ParentStageExecID, se.RunID),
					StageExecID:  se.ID,
					SpanKind:     domain.SpanKindStage,
					Name:         se.StageKind + "." + se.StageID,
					RoleID:       se.RoleID,
					Status:       spStatus,
					StartedAt:    se.StartedAt,
					EndedAt:      ended,
					Attributes: map[string]any{
						"stage_id":   se.StageID,
						"stage_kind": se.StageKind,
						"outer_loop": se.OuterLoopIndex,
						"inner_loop": se.InnerLoopIndex,
						"status":     status,
					},
				}, nil)
			}
		}
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "stage.finished",
		RoomID: roomID,
		Payload: map[string]any{
			"stageExecId": stageExecID,
			"stageId":     stageID,
			"status":      status,
		},
	})
}

func (e *Engine) emitRunSpan(ctx context.Context, st *execState, start time.Time, err error) {
	end := time.Now().UTC()
	if e.tracer != nil {
		status := domain.SpanStatusOK
		errMsg := ""
		if err != nil {
			status = domain.SpanStatusError
			errMsg = err.Error()
		} else if st.run.Status == domain.RunFailed {
			status = domain.SpanStatusError
		}
		e.tracer.RecordSpan(ctx, domain.TraceSpan{
			ID:           st.run.ID,
			TraceID:      st.run.ID,
			RunID:        st.run.ID,
			RoomID:       st.room.ID,
			SpanKind:     domain.SpanKindRun,
			Name:         "run." + st.playbook.ID,
			Status:       status,
			StartedAt:    start.UTC().Format(time.RFC3339Nano),
			EndedAt:      end.Format(time.RFC3339Nano),
			DurationMs:   end.Sub(start).Milliseconds(),
			ErrorMessage: errMsg,
			Attributes: map[string]any{
				"playbook_id":  st.playbook.ID,
				"trigger_kind": st.run.TriggerKind,
				"run_status":   st.run.Status,
			},
		}, nil)
		return
	}
	if e.otlp == nil || !e.otlp.IsEnabled() {
		return
	}
	e.otlp.EmitSpan(ctx, telemetry.Span{
		TraceID:   st.run.ID,
		SpanID:    st.run.ID,
		Name:      "run." + st.playbook.ID,
		StartTime: start,
		EndTime:   end,
		Attributes: map[string]any{
			"room.id":      st.room.ID,
			"run.id":       st.run.ID,
			"playbook.id":  st.playbook.ID,
			"trigger.kind": st.run.TriggerKind,
		},
		Err: err,
	})
}

func (e *Engine) evalWhenCondition(stage playbook.Stage, room domain.Room, outputs map[string]string) (bool, error) {
	cond := strings.TrimSpace(stage.When)
	if cond == "" {
		return true, nil
	}
	env := BuildConditionEnv(room, outputs)
	return gate.EvaluateExpr(cond, env)
}

func (e *Engine) resolveCommandCWD(room domain.Room) string {
	if room.WorkspaceMode == domain.WorkspaceGitWorktree {
		if strings.TrimSpace(room.WorktreePath) != "" {
			return room.WorktreePath
		}
		if strings.TrimSpace(room.RepoPath) != "" {
			return room.RepoPath
		}
	}
	dir := filepath.Join(e.dataDir(), "workspaces", safeWorkspaceSeg(room.ID, "room"))
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (e *Engine) resolveAttemptModel(res executor.ChainResult, role playbook.Role) string {
	if strings.TrimSpace(res.Attempt.ModelName) != "" {
		return res.Attempt.ModelName
	}
	if strings.TrimSpace(res.Result.ModelName) != "" {
		return res.Result.ModelName
	}
	if cfg := e.snapshotConfig(); cfg != nil {
		if prof, ok := cfg.RuntimeProfiles.Profiles[role.Profile]; ok {
			return firstNonEmpty(role.Model, prof.Model, prof.Executor, role.Profile)
		}
	}
	return firstNonEmpty(role.Model, role.Profile)
}

func (e *Engine) resolveTargetModel(ctx context.Context, roomID, authorRoleID string, authorRole playbook.Role) string {
	if e.store != nil {
		execs, err1 := e.store.ListStageExecutions(ctx, roomID)
		atts, err2 := e.store.ListAttempts(ctx, roomID)
		if err1 == nil && err2 == nil {
			roleExecIDs := make(map[string]bool)
			for _, se := range execs {
				if se.RoleID == authorRoleID {
					roleExecIDs[se.ID] = true
				}
			}
			for i := len(atts) - 1; i >= 0; i-- {
				a := atts[i]
				if roleExecIDs[a.StageExecID] && a.Status == domain.AttemptSucceeded {
					if m := firstNonEmpty(a.ModelName, a.ExecutorType, a.ProfileID); m != "" {
						return m
					}
				}
			}
		}
	}
	if cfg := e.snapshotConfig(); cfg != nil {
		if prof, ok := cfg.RuntimeProfiles.Profiles[authorRole.Profile]; ok {
			return firstNonEmpty(authorRole.Model, prof.Model, prof.Executor, authorRole.Profile)
		}
	}
	return firstNonEmpty(authorRole.Model, authorRole.Profile)
}

func (e *Engine) backfillFindingModels(ctx context.Context, findingID, raisedByModel, targetModel string) {
	if e.store == nil || findingID == "" {
		return
	}
	_, _ = e.store.DB().ExecContext(ctx, `
		UPDATE debate_findings
		SET raised_by_model = COALESCE(NULLIF(raised_by_model, ''), ?),
		    target_model = COALESCE(NULLIF(target_model, ''), ?)
		WHERE id = ?`, raisedByModel, targetModel, findingID)
}

func (st *execState) loopIndices() (int, int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.cursor.OuterLoop, st.cursor.InnerLoop
}

func (st *execState) getLoopIndex(depth int) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	if depth == 1 {
		return st.cursor.OuterLoop
	}
	return st.cursor.InnerLoop
}

func (st *execState) setLoopIndex(depth, val int) {
	st.mu.Lock()
	if depth == 1 {
		st.cursor.OuterLoop = val
	} else {
		st.cursor.InnerLoop = val
	}
	st.mu.Unlock()
}

func (st *execState) setInnerLoop(val int) {
	st.mu.Lock()
	st.cursor.InnerLoop = val
	st.mu.Unlock()
}

func (st *execState) setLoopFeedback(fb string) {
	st.mu.Lock()
	st.cursor.LastFeedback = fb
	st.mu.Unlock()
}

// ParsedFinding represents a structured finding parsed from reviewer raw/JSON output.
type ParsedFinding struct {
	Severity     string   `json:"severity"`
	ArtifactKey  string   `json:"artifact_key,omitempty"`
	Title        string   `json:"title"`
	CritiqueMD   string   `json:"critique_md"`
	EvidenceKeys []string `json:"evidence_keys,omitempty"`
	OptionALabel string   `json:"option_a_label,omitempty"`
	OptionBLabel string   `json:"option_b_label,omitempty"`
}

// ParseFindingsFromOutput extracts structured debate findings from ExtractedOutput or raw JSON output.
func ParseFindingsFromOutput(rawOutput string, extracted executor.ExtractedOutput) []ParsedFinding {
	var rawList []any
	if extracted.Data != nil {
		if arr, ok := extracted.Data["findings"].([]any); ok {
			rawList = arr
		}
	}
	if len(rawList) == 0 && extracted.StructuredJSON != "" {
		rawList = decodeFindingsJSON(extracted.StructuredJSON)
	}
	if len(rawList) == 0 && strings.TrimSpace(rawOutput) != "" {
		rawList = decodeFindingsJSON(rawOutput)
	}
	if len(rawList) == 0 {
		return nil
	}

	out := make([]ParsedFinding, 0, len(rawList))
	for _, item := range rawList {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		sev := strings.ToUpper(strings.TrimSpace(strField(m, "severity")))
		if sev == "" {
			sev = domain.SeverityMustFix
		}
		title := firstNonEmpty(strField(m, "title"), strField(m, "summary"), strField(m, "issue"))
		critique := firstNonEmpty(
			strField(m, "critique_md"),
			strField(m, "critiqueMd"),
			strField(m, "critique"),
			strField(m, "description"),
			strField(m, "detail"),
			strField(m, "body"),
			title,
		)
		if title == "" && critique == "" {
			continue
		}
		if title == "" {
			title = critique
		}
		evKeys := extractStringSliceField(m, "evidence_keys", "evidenceKeys", "evidence")
		if len(evKeys) == 0 {
			evKeys = debate.ExtractCitations(title + " " + critique)
		}
		optA := firstNonEmpty(strField(m, "option_a_label"), strField(m, "optionALabel"), strField(m, "option_a"), strField(m, "optionA"))
		optB := firstNonEmpty(strField(m, "option_b_label"), strField(m, "optionBLabel"), strField(m, "option_b"), strField(m, "optionB"))
		artKey := firstNonEmpty(strField(m, "artifact_key"), strField(m, "artifactKey"))

		out = append(out, ParsedFinding{
			Severity:     sev,
			ArtifactKey:  artKey,
			Title:        title,
			CritiqueMD:   critique,
			EvidenceKeys: evKeys,
			OptionALabel: optA,
			OptionBLabel: optB,
		})
	}
	return out
}

func decodeFindingsJSON(raw string) []any {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var obj map[string]any
	if json.Unmarshal([]byte(trimmed), &obj) == nil {
		if arr, ok := obj["findings"].([]any); ok {
			return arr
		}
	}
	var arr []any
	if json.Unmarshal([]byte(trimmed), &arr) == nil {
		return arr
	}
	// Fallback: try fenced JSON block
	start := strings.LastIndex(trimmed, "```")
	if start > 0 {
		prev := strings.LastIndex(trimmed[:start], "```")
		if prev >= 0 {
			block := strings.TrimSpace(trimmed[prev+3 : start])
			block = strings.TrimPrefix(block, "json")
			block = strings.TrimPrefix(block, "JSON")
			block = strings.TrimSpace(block)
			if json.Unmarshal([]byte(block), &obj) == nil {
				if arr, ok := obj["findings"].([]any); ok {
					return arr
				}
			}
			if json.Unmarshal([]byte(block), &arr) == nil {
				return arr
			}
		}
	}
	return nil
}

func filterOpenBlockingFindings(findings []domain.DebateFinding, targetArtifact string, severities []string) []domain.DebateFinding {
	sevSet := make(map[string]bool, len(severities))
	if len(severities) == 0 {
		sevSet[domain.SeverityHallucination] = true
		sevSet[domain.SeverityMustFix] = true
	} else {
		for _, s := range severities {
			norm := strings.ToUpper(strings.TrimSpace(s))
			if norm != "" {
				sevSet[norm] = true
			}
		}
	}

	var out []domain.DebateFinding
	for _, f := range findings {
		if targetArtifact != "" && f.ArtifactKey != "" && f.ArtifactKey != targetArtifact {
			continue
		}
		if !debate.HasOpenBlockingFindings([]domain.DebateFinding{f}, severities) {
			continue
		}
		if sevSet[strings.ToUpper(strings.TrimSpace(f.Severity))] {
			out = append(out, f)
		}
	}
	return out
}

func buildStageInputs(artifacts, outputs, gateCtx map[string]string) map[string]string {
	inputs := make(map[string]string, len(artifacts)+len(outputs)+len(gateCtx))
	for k, v := range artifacts {
		inputs["artifact_"+k+".md"] = v
	}
	for k, v := range outputs {
		inputs["raw/stage_"+k+".md"] = v
	}
	for k, v := range gateCtx {
		inputs["raw/gate_"+k+".txt"] = v
	}
	return inputs
}

func buildReviewerPrompt(stage playbook.Stage, art domain.Artifact, gateCtx map[string]string, loop int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Perform an adversarial audit (iteration %d) on artifact `%s` (v%d).\n", loop+1, stage.TargetArtifact, art.Version)
	if stage.ReviewerReceivesRawEvidence {
		sb.WriteString("Compare every factual claim, constant, and assumption against the Raw Evidence Pack (`evidence/`).\n")
	}
	if art.ContentMD != "" {
		fmt.Fprintf(&sb, "\n### Target Artifact (`%s` v%d)\n%s\n", art.ArtifactKey, art.Version, art.ContentMD)
	}
	if len(gateCtx) > 0 {
		sb.WriteString("\n### Prior Gate Context\n")
		keys := make([]string, 0, len(gateCtx))
		for k := range gateCtx {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&sb, "- %s: %s\n", k, gateCtx[k])
		}
	}
	if stage.ExtraArtifact != "" {
		fmt.Fprintf(&sb, "\nAlso generate `%s` based on the audit.\n", stage.ExtraArtifact)
	}
	sb.WriteString("\nRecord any HALLUCINATION, MUST_FIX, RISK, or JUDGMENT_CALL findings via `workmesh step add-finding` or `.workmesh/output.json` (`{\"summary\":..., \"findings\":[...]}`).\n")
	return sb.String()
}

func buildAuthorFixPrompt(stage playbook.Stage, art domain.Artifact, ledgerPrompt string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Revise artifact `%s` (currently v%d) to resolve all blocking review findings below.\n", stage.TargetArtifact, art.Version)
	sb.WriteString("Cite verified evidence keys using `[ev:...]` and do not fabricate unverified claims.\n\n")
	sb.WriteString(ledgerPrompt)
	if art.ContentMD != "" {
		fmt.Fprintf(&sb, "\n\n### Current Artifact Content\n%s\n", art.ContentMD)
	}
	return sb.String()
}

func extractArtifactContent(ext executor.ExtractedOutput, rawOutput string) string {
	if ext.Data != nil {
		for _, k := range []string{"content_md", "contentMd", "artifact", "body", "markdown", "content"} {
			if s, ok := ext.Data[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	if strings.TrimSpace(rawOutput) != "" {
		return strings.TrimSpace(rawOutput)
	}
	return strings.TrimSpace(ext.Summary)
}

func extractExtraArtifactContent(key string, ext executor.ExtractedOutput, rawOutput string) string {
	if ext.Data != nil {
		for _, k := range []string{key, "extra_artifact", "extraArtifact"} {
			if s, ok := ext.Data[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func buildAuthorBadge(role playbook.Role, res executor.ChainResult) string {
	execType := firstNonEmpty(res.Result.ExecutorType, res.Attempt.ExecutorType, role.Profile)
	if len(res.AttemptHistory) > 1 {
		primary := res.AttemptHistory[0].ExecutorType
		if primary != "" && primary != execType {
			return fmt.Sprintf("%s (fallback: %s)", primary, execType)
		}
	}
	return execType
}

func formatDecisionFeedback(stage playbook.Stage, resp gate.EvalResponse) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("Decision gate `%s` -> route `%s` (confidence %.2f)", stage.ID, resp.ChosenRoute, resp.MinConfidence))
	for _, q := range stage.Questions {
		if ans, ok := resp.Answers[q.ID]; ok {
			parts = append(parts, fmt.Sprintf("- %s: %v (conf %.2f)", q.ID, ans.Value, ans.Confidence))
		}
	}
	return strings.Join(parts, "\n")
}

func parseFlowAction(raw, feedback string) flowSignal {
	s := strings.TrimSpace(raw)
	switch {
	case s == "", s == "next":
		return flowSignal{kind: flowNext, feedback: feedback}
	case s == "break_inner_loop":
		return flowSignal{kind: flowBreakInnerLoop, feedback: feedback}
	case s == "break_outer_loop":
		return flowSignal{kind: flowBreakOuterLoop, feedback: feedback}
	case s == "escalate_hitl":
		return flowSignal{kind: flowEscalateHITL, feedback: feedback}
	case strings.HasPrefix(s, "retry_stage(") && strings.HasSuffix(s, ")"):
		target := strings.TrimSpace(s[len("retry_stage(") : len(s)-1])
		return flowSignal{kind: flowRetryStage, targetID: target, feedback: feedback}
	case strings.HasPrefix(s, "continue_inner_loop(") && strings.HasSuffix(s, ")"):
		target := strings.TrimSpace(s[len("continue_inner_loop(") : len(s)-1])
		return flowSignal{kind: flowContinueInnerLoop, targetID: target, feedback: feedback}
	case strings.HasPrefix(s, "continue_outer_loop(") && strings.HasSuffix(s, ")"):
		target := strings.TrimSpace(s[len("continue_outer_loop(") : len(s)-1])
		return flowSignal{kind: flowContinueOuterLoop, targetID: target, feedback: feedback}
	default:
		return flowSignal{kind: flowGotoStage, targetID: s, feedback: feedback}
	}
}

func isFlowActionKeyword(raw string) bool {
	sig := parseFlowAction(raw, "")
	return sig.kind != flowGotoStage
}

func loadInlineSkillsMap(roleSkillsDir, sharedSkillsDir string, slugs []string) map[string]string {
	if len(slugs) == 0 {
		return nil
	}
	out := make(map[string]string, len(slugs))
	for _, sk := range slugs {
		slug := strings.TrimSpace(sk)
		if slug == "" || playbook.ValidateSlug(slug) != nil {
			continue
		}
		if _, exists := out[slug]; exists {
			continue
		}
		if roleSkillsDir != "" {
			if raw, err := os.ReadFile(filepath.Join(roleSkillsDir, slug, "SKILL.md")); err == nil {
				out[slug] = string(raw)
				continue
			}
		}
		if sharedSkillsDir != "" {
			if raw, err := os.ReadFile(filepath.Join(sharedSkillsDir, slug, "SKILL.md")); err == nil {
				out[slug] = string(raw)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func syncBackRoleMemory(agentsDir, playbookID, roleID, initialMemory string, ws executor.PreparedWorkspace) {
	var candidates []string
	if strings.TrimSpace(ws.MemoryFile) != "" {
		candidates = append(candidates, ws.MemoryFile)
	}
	if ws.Mode == domain.WorkspaceScratchRO && strings.TrimSpace(ws.WorkDir) != "" {
		candidates = append(candidates, filepath.Join(ws.WorkDir, "MEMORY.md"))
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		updated := string(raw)
		if strings.TrimSpace(updated) != "" && updated != initialMemory {
			_ = playbook.SaveRoleMemory(agentsDir, playbookID, roleID, updated)
			return
		}
	}
}

func orderTopLevelStages(stages []playbook.Stage) []playbook.Stage {
	if len(stages) <= 1 {
		return stages
	}
	pos := make(map[string]int, len(stages))
	byID := make(map[string]playbook.Stage, len(stages))
	inDegree := make(map[string]int, len(stages))
	dependents := make(map[string][]string, len(stages))
	for i, s := range stages {
		pos[s.ID] = i
		byID[s.ID] = s
		inDegree[s.ID] = 0
	}
	for _, s := range stages {
		for _, dep := range s.DependsOn {
			if _, ok := byID[dep]; ok {
				inDegree[s.ID]++
				dependents[dep] = append(dependents[dep], s.ID)
			}
		}
	}

	var ready []string
	for _, s := range stages {
		if inDegree[s.ID] == 0 {
			ready = append(ready, s.ID)
		}
	}
	sort.Slice(ready, func(i, j int) bool { return pos[ready[i]] < pos[ready[j]] })

	ordered := make([]playbook.Stage, 0, len(stages))
	for len(ready) > 0 {
		cur := ready[0]
		ready = ready[1:]
		ordered = append(ordered, byID[cur])
		for _, dep := range dependents[cur] {
			inDegree[dep]--
			if inDegree[dep] == 0 {
				ready = append(ready, dep)
			}
		}
		sort.Slice(ready, func(i, j int) bool { return pos[ready[i]] < pos[ready[j]] })
	}

	if len(ordered) != len(stages) {
		return stages
	}
	return ordered
}

func findStageByID(stages []playbook.Stage, id string) (playbook.Stage, bool) {
	for _, s := range stages {
		if s.ID == id {
			return s, true
		}
		if len(s.Stages) > 0 {
			if sub, ok := findStageByID(s.Stages, id); ok {
				return sub, true
			}
		}
	}
	return playbook.Stage{}, false
}

func indexOfStage(stages []playbook.Stage, id string) int {
	for i, s := range stages {
		if s.ID == id {
			return i
		}
	}
	return -1
}

func prependPathDir(curPath, dir string) string {
	if curPath == "" {
		return dir
	}
	parts := strings.Split(curPath, string(os.PathListSeparator))
	for _, p := range parts {
		if p == dir {
			return curPath
		}
	}
	return dir + string(os.PathListSeparator) + curPath
}

func runGitCmd(ctx context.Context, dir string, args ...string) (string, error) {
	fullArgs := make([]string, 0, len(args)+2)
	if dir != "" {
		fullArgs = append(fullArgs, "-C", dir)
	}
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, msg)
	}
	return stdout.String(), nil
}

func ensureWorkmeshExcluded(ctx context.Context, worktreeDir string) error {
	commonDir, err := runGitCmd(ctx, worktreeDir, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	commonDir = strings.TrimSpace(commonDir)
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(worktreeDir, commonDir)
	}
	excludePath := filepath.Join(commonDir, "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	raw, _ := os.ReadFile(excludePath)
	if strings.Contains(string(raw), ".workmesh/") {
		return nil
	}
	prefix := ""
	if len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n")) {
		prefix = "\n"
	}
	return os.WriteFile(excludePath, append(raw, []byte(prefix+".workmesh/\n")...), 0o644)
}

func ensureGitAuthorIdentity(ctx context.Context, dir string) error {
	if name, err := runGitCmd(ctx, dir, "config", "user.name"); err != nil || strings.TrimSpace(name) == "" {
		_, _ = runGitCmd(ctx, dir, "config", "user.name", "Workmesh")
	}
	if email, err := runGitCmd(ctx, dir, "config", "user.email"); err != nil || strings.TrimSpace(email) == "" {
		_, _ = runGitCmd(ctx, dir, "config", "user.email", "workmesh@local")
	}
	return nil
}

func strField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return s
	}
	return fmt.Sprint(v)
}

func extractStringSliceField(m map[string]any, keys ...string) []string {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok || raw == nil {
			continue
		}
		switch arr := raw.(type) {
		case []string:
			return arr
		case []any:
			out := make([]string, 0, len(arr))
			for _, item := range arr {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			return out
		case string:
			var out []string
			for _, part := range strings.Split(arr, ",") {
				if p := strings.TrimSpace(part); p != "" {
					out = append(out, p)
				}
			}
			return out
		}
	}
	return nil
}

func mergeUniqueStrings(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, s := range base {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func mustMarshalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func (e *Engine) emitCommandGateDelta(roomID, stageExecID, runID, chunk string) {
	if chunk == "" {
		return
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "agent.delta",
		RoomID: roomID,
		Payload: map[string]any{
			"delta":       chunk,
			"stageExecId": stageExecID,
			"runId":       runID,
			"roleId":      "cmd",
			"actorSlug":   "cmd",
			"profileId":   "system0",
		},
	})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func humanTitle(key string) string {
	s := strings.ReplaceAll(strings.TrimSpace(key), "_", " ")
	s = strings.ReplaceAll(s, "-", " ")
	if s == "" {
		return "Artifact"
	}
	parts := strings.Fields(s)
	for i, p := range parts {
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}
