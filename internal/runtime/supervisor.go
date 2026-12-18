package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"workmesh/internal/debate"
	"workmesh/internal/domain"
	"workmesh/internal/playbook"
)

const (
	defaultSupervisorTurns       = 4
	defaultSupervisorDelegations = 8
	defaultSupervisorParallel    = 4
	defaultSupervisorTimeout     = 15 * time.Minute
)

// SupervisorDelegateTask describes one worker delegation requested by the supervisor Lead.
type SupervisorDelegateTask struct {
	Role             string `json:"role"`
	Task             string `json:"task"`
	ProducesArtifact string `json:"producesArtifact,omitempty"`
	Artifact         string `json:"artifact,omitempty"`
	OutputSchema     string `json:"outputSchema,omitempty"`
}

// SupervisorDelegateRequest is the payload for `workmesh step delegate`.
type SupervisorDelegateRequest struct {
	Tasks []SupervisorDelegateTask `json:"tasks"`
}

// SupervisorDelegateOutcome summarizes one worker execution returned to the Lead.
type SupervisorDelegateOutcome struct {
	StageExecID string   `json:"stageExecId"`
	Role        string   `json:"role"`
	Task        string   `json:"task"`
	Status      string   `json:"status"`
	Profile     string   `json:"profile,omitempty"`
	Model       string   `json:"model,omitempty"`
	DurationMs  int64    `json:"durationMs"`
	Summary     string   `json:"summary"`
	ArtifactKey string   `json:"artifactKey,omitempty"`
	Citations   []string `json:"citations,omitempty"`
	Error       string   `json:"error,omitempty"`
}

// SupervisorDelegateResponse is returned to the Lead by `ExecuteSupervisorDelegate`.
type SupervisorDelegateResponse struct {
	Results              []SupervisorDelegateOutcome `json:"results"`
	RemainingDelegations int                         `json:"remainingDelegations"`
	PendingSteers        []string                    `json:"pendingSteers,omitempty"`
}

// SupervisorGateRequest is the payload for `workmesh step run-gate`.
type SupervisorGateRequest struct {
	Cmd        string `json:"cmd"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
}

// SupervisorGateResponse is returned by `ExecuteSupervisorGate`.
type SupervisorGateResponse struct {
	StageExecID          string   `json:"stageExecId"`
	Cmd                  string   `json:"cmd"`
	Passed               bool     `json:"passed"`
	ExitCode             int      `json:"exitCode"`
	DurationMs           int64    `json:"durationMs"`
	StdoutTail           string   `json:"stdoutTail,omitempty"`
	StderrTail           string   `json:"stderrTail,omitempty"`
	RemainingDelegations int      `json:"remainingDelegations"`
	PendingSteers        []string `json:"pendingSteers,omitempty"`
}

// SupervisorSynthesizeRequest is the payload for `workmesh step synthesize`.
type SupervisorSynthesizeRequest struct {
	Summary     string `json:"summary"`
	ArtifactKey string `json:"artifactKey,omitempty"`
	Title       string `json:"title,omitempty"`
	ContentMD   string `json:"contentMd,omitempty"`
	HITL        bool   `json:"hitl,omitempty"`
}

// SupervisorSynthesizeResponse confirms synthesis completion (or System 1 audit feedback) to the Lead.
type SupervisorSynthesizeResponse struct {
	Synthesized   bool   `json:"synthesized"`
	HITL          bool   `json:"hitl"`
	AuditFlagged  bool   `json:"auditFlagged,omitempty"`
	AuditFeedback string `json:"auditFeedback,omitempty"`
	ArtifactKey   string `json:"artifactKey,omitempty"`
	Version       int    `json:"version,omitempty"`
	Summary       string `json:"summary"`
}

type supervisorSession struct {
	mu               sync.Mutex
	st               *execState
	stage            playbook.Stage
	leadActor        domain.Actor
	leadRole         playbook.Role
	allowedWorkers   map[string]bool
	currentTurn      int
	currentLeadSEID  string
	maxTurns         int
	maxDelegations   int
	usedDelegations  int
	maxParallel      int
	turnActions      map[int]int
	actionHistory    []string
	steerQueue       []string
	synthesized      bool
	requestHITL      bool
	finalSummary     string
	system1FastHops  int
	reviewerRan      bool
	preHITLAuditDone bool
	lastStepSummary  string
	lastStepFailed   bool
}

func newSupervisorSession(st *execState, stage playbook.Stage, leadActor domain.Actor, leadRole playbook.Role) *supervisorSession {
	maxTurns := stage.MaxTurns
	if maxTurns <= 0 {
		maxTurns = defaultSupervisorTurns
	}
	if maxTurns > playbook.MaxSupervisorTurns {
		maxTurns = playbook.MaxSupervisorTurns
	}

	maxDel := stage.MaxDelegations
	if maxDel <= 0 {
		maxDel = defaultSupervisorDelegations
	}
	if maxDel > playbook.MaxSupervisorDelegations {
		maxDel = playbook.MaxSupervisorDelegations
	}

	maxPar := stage.MaxParallelWorkers
	if maxPar <= 0 {
		maxPar = defaultSupervisorParallel
	}
	if maxPar > playbook.MaxSupervisorParallel {
		maxPar = playbook.MaxSupervisorParallel
	}

	allowed := make(map[string]bool)
	if len(stage.AllowedWorkers) > 0 {
		for _, w := range stage.AllowedWorkers {
			if w != "" && w != stage.LeadRole {
				allowed[w] = true
			}
		}
	} else {
		for roleID := range st.playbook.Roles {
			if roleID != stage.LeadRole {
				allowed[roleID] = true
			}
		}
	}

	return &supervisorSession{
		st:             st,
		stage:          stage,
		leadActor:      leadActor,
		leadRole:       leadRole,
		allowedWorkers: allowed,
		maxTurns:       maxTurns,
		maxDelegations: maxDel,
		maxParallel:    maxPar,
		turnActions:    make(map[int]int),
	}
}

func (s *supervisorSession) setCurrentTurn(turn int, leadSEID string) {
	s.mu.Lock()
	s.currentTurn = turn
	s.currentLeadSEID = leadSEID
	s.mu.Unlock()
}

func (s *supervisorSession) snapshotBudget() (turn, maxTurns, used, maxDel int, leadSEID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.currentTurn, s.maxTurns, s.usedDelegations, s.maxDelegations, s.currentLeadSEID
}

func (s *supervisorSession) actionsInTurn(turn int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnActions[turn]
}

func (s *supervisorSession) resetTurnActions(turn int) {
	s.mu.Lock()
	delete(s.turnActions, turn)
	s.mu.Unlock()
}

func (s *supervisorSession) reserveBudget(count int) (remaining int, err error) {
	if count <= 0 {
		count = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.synthesized {
		return s.maxDelegations - s.usedDelegations, fmt.Errorf("supervisor already synthesized final result")
	}
	if s.usedDelegations+count > s.maxDelegations {
		return s.maxDelegations - s.usedDelegations, fmt.Errorf("supervisor delegation budget exceeded (%d+%d > %d)", s.usedDelegations, count, s.maxDelegations)
	}
	s.usedDelegations += count
	s.turnActions[s.currentTurn] += count
	return s.maxDelegations - s.usedDelegations, nil
}

func (s *supervisorSession) recordHistory(line string) {
	t := strings.TrimSpace(line)
	if t == "" {
		return
	}
	s.mu.Lock()
	s.actionHistory = append(s.actionHistory, t)
	s.mu.Unlock()
}

func (s *supervisorSession) historySnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.actionHistory...)
}

func (s *supervisorSession) enqueueSteer(msg string) {
	t := strings.TrimSpace(msg)
	if t == "" {
		return
	}
	s.mu.Lock()
	s.steerQueue = append(s.steerQueue, t)
	s.actionHistory = append(s.actionHistory, "[HUMAN STEER] "+t)
	s.mu.Unlock()
}

func (s *supervisorSession) drainSteers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steerQueue) == 0 {
		return nil
	}
	out := append([]string(nil), s.steerQueue...)
	s.steerQueue = nil
	return out
}

func (s *supervisorSession) requeueSteers(steers []string) {
	if len(steers) == 0 {
		return
	}
	s.mu.Lock()
	s.steerQueue = append(append([]string(nil), steers...), s.steerQueue...)
	s.mu.Unlock()
}

func (s *supervisorSession) hasSteer() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.steerQueue) > 0
}

func (s *supervisorSession) markSynthesized(summary string, hitl bool) {
	s.mu.Lock()
	s.synthesized = true
	if strings.TrimSpace(summary) != "" {
		s.finalSummary = strings.TrimSpace(summary)
	}
	if hitl {
		s.requestHITL = true
	}
	s.turnActions[s.currentTurn]++
	s.mu.Unlock()
}

func (s *supervisorSession) isSynthesized() (bool, bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.synthesized, s.requestHITL, s.finalSummary
}

func (s *supervisorSession) recordTurnAction() {
	s.mu.Lock()
	s.turnActions[s.currentTurn]++
	s.mu.Unlock()
}

func (s *supervisorSession) reserveSystem1Hop(limit int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || s.system1FastHops >= limit {
		return false
	}
	s.system1FastHops++
	return true
}

func (s *supervisorSession) markReviewerRan() {
	s.mu.Lock()
	s.reviewerRan = true
	s.mu.Unlock()
}

func (s *supervisorSession) hasReviewerRan() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reviewerRan
}

func (s *supervisorSession) markPreHITLAuditDoneOnce() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.preHITLAuditDone {
		return true
	}
	s.preHITLAuditDone = true
	return false
}

func (s *supervisorSession) recordStepOutcome(summary string, failed bool) {
	s.mu.Lock()
	s.lastStepSummary = summary
	s.lastStepFailed = failed
	s.mu.Unlock()
}

func (s *supervisorSession) lastStepOutcome() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastStepSummary, s.lastStepFailed
}

func (e *Engine) registerSupervisor(roomID string, sess *supervisorSession) {
	e.mu.Lock()
	if e.activeSupervisors == nil {
		e.activeSupervisors = make(map[string]*supervisorSession)
	}
	e.activeSupervisors[roomID] = sess
	e.mu.Unlock()
}

func (e *Engine) unregisterSupervisor(roomID string, sess *supervisorSession) {
	e.mu.Lock()
	if cur, ok := e.activeSupervisors[roomID]; ok && cur == sess {
		delete(e.activeSupervisors, roomID)
	}
	e.mu.Unlock()
}

func (e *Engine) getSupervisor(roomID string) *supervisorSession {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.activeSupervisors[roomID]
}

// EnqueueSupervisorSteer pushes a live human steer instruction into an actively running supervisor stage.
func (e *Engine) EnqueueSupervisorSteer(roomID, text string) bool {
	if e == nil || strings.TrimSpace(roomID) == "" || strings.TrimSpace(text) == "" {
		return false
	}
	sess := e.getSupervisor(roomID)
	if sess == nil {
		return false
	}
	sess.enqueueSteer(text)
	if e.tracer != nil && sess.st != nil {
		_, _, _, _, activeLeadID := sess.snapshotBudget()
		e.tracer.RecordSpan(context.Background(), domain.TraceSpan{
			TraceID:      sess.st.run.ID,
			RunID:        sess.st.run.ID,
			RoomID:       roomID,
			ParentSpanID: firstNonEmpty(activeLeadID, sess.st.run.ID),
			StageExecID:  activeLeadID,
			SpanKind:     domain.SpanKindHumanSteer,
			Name:         "human.steer",
			RoleID:       "human",
			Status:       domain.SpanStatusOK,
		}, &domain.TracePayload{
			Prompt: strings.TrimSpace(text),
		})
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "supervisor.steered",
		RoomID: roomID,
		Payload: map[string]any{
			"roomId": roomID,
			"text":   strings.TrimSpace(text),
		},
	})
	return true
}

func (e *Engine) executeSupervisorStage(ctx context.Context, st *execState, stage playbook.Stage) (flowSignal, error) {
	outer, _ := st.loopIndices()
	leadActor, leadRole, err := e.ensureRoleActor(ctx, st.playbook, stage.LeadRole)
	if err != nil {
		return flowSignal{}, err
	}

	room := st.getRoom()
	sess := newSupervisorSession(st, stage, leadActor, leadRole)
	e.registerSupervisor(room.ID, sess)
	defer e.unregisterSupervisor(room.ID, sess)

	timeout := time.Duration(stage.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = defaultSupervisorTimeout
	}
	supCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	makeLeadSE := func(turn int) (domain.StageExecution, error) {
		se := domain.StageExecution{
			ID:             domain.NewID("stx"),
			RunID:          st.run.ID,
			RoomID:         room.ID,
			StageID:        stage.ID,
			StageKind:      "supervisor",
			OuterLoopIndex: outer,
			InnerLoopIndex: turn,
			RoleID:         stage.LeadRole,
			ActorID:        leadActor.ID,
			Status:         domain.StageRunning,
			StartedAt:      domain.NowRFC3339(),
		}
		if err := e.store.CreateStageExecution(supCtx, &se); err != nil {
			return domain.StageExecution{}, fmt.Errorf("create supervisor execution %s: %w", stage.ID, err)
		}
		sess.setCurrentTurn(turn, se.ID)
		e.emitEvent(domain.SSEEvent{
			Type:   "stage.started",
			RoomID: room.ID,
			Payload: map[string]any{
				"stageExecId": se.ID,
				"stageId":     stage.ID,
				"stageKind":   "supervisor",
				"runId":       st.run.ID,
				"roleId":      stage.LeadRole,
				"outerLoop":   outer,
				"innerLoop":   turn,
			},
		})
		return se, nil
	}

	var lastLeadText string
	var initialSE *domain.StageExecution
	var triageNote string

	// Create turn-1 StageExecution upfront when System 1 router or Native Go Lead may execute immediately.
	_, routerCfg, evalPrimary, _ := e.resolveSupervisorRouter(stage)
	natProfileID, natProf, natAPIKey, natOK := resolveNativeLeadProfile(e.snapshotConfig(), stage, leadRole)
	if (evalPrimary != nil && routerCfg.UseIntakeTriage()) || natOK {
		se, serr := makeLeadSE(1)
		if serr != nil {
			return flowSignal{}, serr
		}
		initialSE = &se

		if evalPrimary != nil && routerCfg.UseIntakeTriage() {
			triage, tOK := e.runSupervisorIntakeTriage(supCtx, st, sess, stage, *initialSE)
			if tOK {
				triageNote = triage.ContextNote
				if triage.Delegated {
					lastLeadText = triage.Summary
					stepSum, stepFail := triage.Summary, triage.Failed
					for {
						postRes, pOK := e.runSupervisorPostStepRoute(supCtx, st, sess, stage, *initialSE, stepSum, stepFail)
						if !pOK {
							break
						}
						if postRes.AdviceNote != "" {
							triageNote = strings.TrimSpace(triageNote + "\n" + postRes.AdviceNote)
						}
						if postRes.Synthesized {
							lastLeadText = postRes.Summary
							break
						}
						if postRes.ActionTaken == "wake_lead" || postRes.ActionTaken == "" {
							break
						}
						stepSum, stepFail = postRes.Summary, postRes.Failed
					}
					if done, _, _ := sess.isSynthesized(); done {
						validCites, missingCites := debate.ExtractAndValidateCitations(lastLeadText, st.validEvKeys)
						_ = e.store.FinishStageExecution(supCtx, initialSE.ID, domain.StageSucceeded, "", validCites, missingCites)
						e.emitStageFinished(room.ID, initialSE.ID, stage.ID, domain.StageSucceeded)
						e.runPMStageUpdate(supCtx, st, stage.ID, "supervisor", lastLeadText, "", false)
						initialSE = nil
					}
				}
			}
		}

		// Try System 2 Native Go Lead Harness (direct streaming API tool loop) before falling back to CLI loop.
		if done, _, _ := sess.isSynthesized(); !done && natOK && initialSE != nil {
			natText, ranAnyTool, natErr := e.executeSupervisorNativeLead(supCtx, st, sess, stage, *initialSE, natProfileID, natProf, natAPIKey, triageNote)
			if st.activeState != nil && st.activeState.finishing.Load() {
				_ = e.store.FinishStageExecution(context.Background(), initialSE.ID, domain.StageEarlyFinished, "", nil, nil)
				e.emitStageFinished(room.ID, initialSE.ID, stage.ID, domain.StageEarlyFinished)
				return flowSignal{kind: flowEarlyFinish}, nil
			}
			if natErr == nil {
				if strings.TrimSpace(natText) != "" {
					lastLeadText = strings.TrimSpace(natText)
				}
				if synDone, _, synSum := sess.isSynthesized(); !synDone {
					finalOut := firstNonEmpty(lastLeadText, fmt.Sprintf("Completed supervisor stage %s", stage.ID))
					msg := domain.RoomMessage{
						RoomID:      room.ID,
						RunID:       st.run.ID,
						StageExecID: initialSE.ID,
						MessageKind: domain.MsgKindLead,
						ActorID:     leadActor.ID,
						AuthorBadge: fmt.Sprintf("lead · native · %s", firstNonEmpty(natProf.Model, natProfileID)),
						SummaryMD:   finalOut,
						CreatedVia:  "runtime",
					}
					if e.store.AddMessage(supCtx, &msg) == nil {
						e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: room.ID, Payload: msg})
					}
					if stage.ProducesArtifact != "" {
						if _, exists := st.getArtifactsCopy()[stage.ProducesArtifact]; !exists && strings.TrimSpace(finalOut) != "" {
							_, _ = e.ExecuteSupervisorSynthesize(supCtx, *initialSE, SupervisorSynthesizeRequest{
								Summary:     compactOneLine(finalOut, 240),
								ArtifactKey: stage.ProducesArtifact,
								ContentMD:   finalOut,
								HITL:        stage.AutoHITLOnSynthesize,
							})
						}
					}
					if nowDone, _, _ := sess.isSynthesized(); !nowDone {
						sess.markSynthesized(finalOut, stage.AutoHITLOnSynthesize)
					}
				} else if strings.TrimSpace(synSum) != "" {
					lastLeadText = synSum
				}
				validCites, missingCites := debate.ExtractAndValidateCitations(lastLeadText, st.validEvKeys)
				_ = e.store.FinishStageExecution(supCtx, initialSE.ID, domain.StageSucceeded, "", validCites, missingCites)
				e.emitStageFinished(room.ID, initialSE.ID, stage.ID, domain.StageSucceeded)
				e.runPMStageUpdate(supCtx, st, stage.ID, "supervisor", lastLeadText, "", false)
				initialSE = nil
			} else if !ranAnyTool {
				// Fallback seamlessly to CLI turn loop on pre-tool API error.
				_ = e.store.FinishStageExecution(context.Background(), initialSE.ID, domain.StageFailed, "", nil, nil)
				e.emitStageFinished(room.ID, initialSE.ID, stage.ID, domain.StageFailed)
				e.emitEvent(domain.SSEEvent{
					Type:   "attempt.fallback",
					RoomID: room.ID,
					Payload: map[string]any{
						"stageExecId": initialSE.ID,
						"fromProfile": natProfileID,
						"toProfile":   leadRole.Profile,
						"reason":      "native_lead error -> fallback CLI loop: " + natErr.Error(),
					},
				})
				sess.recordHistory(fmt.Sprintf("[native_lead fallback -> CLI] %v", natErr))
				initialSE = nil
			} else {
				_ = e.store.FinishStageExecution(context.Background(), initialSE.ID, domain.StageFailed, "", nil, nil)
				e.emitStageFinished(room.ID, initialSE.ID, stage.ID, domain.StageFailed)
				return flowSignal{}, natErr
			}
		}
	}

	if done, _, _ := sess.isSynthesized(); !done {
		if strings.TrimSpace(triageNote) != "" {
			sess.recordHistory(triageNote)
		}
		for turn := 1; turn <= sess.maxTurns; turn++ {
			if err := supCtx.Err(); err != nil {
				if st.activeState != nil && st.activeState.finishing.Load() {
					return flowSignal{kind: flowEarlyFinish}, nil
				}
				return flowSignal{}, err
			}
			if st.activeState != nil && st.activeState.finishing.Load() {
				return flowSignal{kind: flowEarlyFinish}, nil
			}

			var leadSE domain.StageExecution
			if turn == 1 && initialSE != nil {
				leadSE = *initialSE
				initialSE = nil
			} else {
				var serr error
				leadSE, serr = makeLeadSE(turn)
				if serr != nil {
					return flowSignal{}, serr
				}
			}

			sess.resetTurnActions(turn)
			steers := sess.drainSteers()
			prompt := e.buildSupervisorTurnPrompt(st, sess, stage, turn, steers)
			inputs := buildStageInputs(st.getArtifactsCopy(), st.getOutputsCopy(), st.getGateCtxCopy())
			chainRes, extracted, execErr := e.invokeRoleAttempt(supCtx, st, leadSE, stage.LeadRole, leadActor, leadRole, prompt, "", st.evidence, inputs)

			if st.activeState != nil && st.activeState.finishing.Load() {
				_ = e.store.FinishStageExecution(context.Background(), leadSE.ID, domain.StageEarlyFinished, "", nil, nil)
				e.emitStageFinished(room.ID, leadSE.ID, stage.ID, domain.StageEarlyFinished)
				return flowSignal{kind: flowEarlyFinish}, nil
			}
			if execErr != nil {
				_ = e.store.FinishStageExecution(context.Background(), leadSE.ID, domain.StageFailed, "", nil, nil)
				e.emitStageFinished(room.ID, leadSE.ID, stage.ID, domain.StageFailed)
				return flowSignal{}, execErr
			}

			// Handle API-only or JSON-action Lead responses when the Lead didn't execute `workmesh step` directly.
			var fallbackThought string
			var postedActionMsg bool
			if sess.actionsInTurn(turn) == 0 {
				fallbackThought, postedActionMsg = e.tryExecuteSupervisorJSONAction(supCtx, leadSE, sess, stage, chainRes.Result.RawOutput)
			}

			turnSummary := firstNonEmpty(
				fallbackThought,
				extracted.Summary,
				strings.TrimSpace(chainRes.Result.RawOutput),
				fmt.Sprintf("Supervisor turn %d completed", turn),
			)
			lastLeadText = turnSummary

			if !postedActionMsg && len(extracted.StepMessages) == 0 {
				msg := domain.RoomMessage{
					RoomID:      room.ID,
					RunID:       st.run.ID,
					StageExecID: leadSE.ID,
					MessageKind: domain.MsgKindLead,
					ActorID:     leadActor.ID,
					AuthorBadge: fmt.Sprintf("lead · turn %d/%d", turn, sess.maxTurns),
					SummaryMD:   turnSummary,
					CreatedVia:  "runtime",
				}
				if err := e.store.AddMessage(supCtx, &msg); err == nil {
					e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: room.ID, Payload: msg})
				}
			}

			validCites, missingCites := debate.ExtractAndValidateCitations(turnSummary, st.validEvKeys)
			_ = e.store.FinishStageExecution(supCtx, leadSE.ID, domain.StageSucceeded, "", validCites, missingCites)
			e.emitStageFinished(room.ID, leadSE.ID, stage.ID, domain.StageSucceeded)

			// Sync curated Shared Context after each supervisor turn (non-fatal)
			e.runPMStageUpdate(supCtx, st, fmt.Sprintf("%s#t%d", stage.ID, turn), "supervisor", turnSummary, "", false)

			if done, _, _ := sess.isSynthesized(); done {
				break
			}
			// Between CLI turns: run System 1 fast-path post_step_route to retry coder / trigger review / finalize in <1s.
			if sess.actionsInTurn(turn) > 0 && !sess.hasSteer() {
				stepSum, stepFail := sess.lastStepOutcome()
				for strings.TrimSpace(stepSum) != "" && !sess.hasSteer() {
					postRes, pOK := e.runSupervisorPostStepRoute(supCtx, st, sess, stage, leadSE, stepSum, stepFail)
					if !pOK {
						break
					}
					if postRes.AdviceNote != "" {
						sess.recordHistory(postRes.AdviceNote)
					}
					if postRes.Synthesized {
						lastLeadText = postRes.Summary
						break
					}
					if postRes.ActionTaken == "wake_lead" || postRes.ActionTaken == "" {
						break
					}
					stepSum, stepFail = postRes.Summary, postRes.Failed
				}
				if done, _, _ := sess.isSynthesized(); done {
					break
				}
			}
			// If Lead produced no delegations/gates/synthesize and no live steer arrived, finish cleanly on its response.
			if sess.actionsInTurn(turn) == 0 && !sess.hasSteer() {
				sess.markSynthesized(turnSummary, stage.AutoHITLOnSynthesize)
				break
			}
			if turn == sess.maxTurns {
				// Budget cap reached: save best-effort artifact if configured and close gracefully.
				if stage.ProducesArtifact != "" {
					if _, exists := st.getArtifactsCopy()[stage.ProducesArtifact]; !exists && strings.TrimSpace(turnSummary) != "" {
						_, _ = e.ExecuteSupervisorSynthesize(supCtx, leadSE, SupervisorSynthesizeRequest{
							Summary:     turnSummary,
							ArtifactKey: stage.ProducesArtifact,
							ContentMD:   turnSummary,
							HITL:        stage.AutoHITLOnSynthesize,
						})
					}
				}
				if done, _, _ := sess.isSynthesized(); !done {
					sess.markSynthesized(turnSummary, stage.AutoHITLOnSynthesize)
				}
			}
		}
	}

	_, reqHITL, finalSum := sess.isSynthesized()
	outSummary := firstNonEmpty(finalSum, lastLeadText, fmt.Sprintf("Completed supervisor stage %s", stage.ID))
	st.mu.Lock()
	st.stageOutputs[stage.ID] = outSummary
	st.mu.Unlock()

	if reqHITL && !hasDownstreamHITLStage(st.playbook.Stages, stage.ID) {
		return flowSignal{kind: flowEscalateHITL, targetID: stage.ID, feedback: outSummary}, nil
	}
	return flowSignal{kind: flowNext}, nil
}

func hasDownstreamHITLStage(stages []playbook.Stage, curID string) bool {
	seenCur := false
	for _, s := range stages {
		if s.ID == curID {
			seenCur = true
			continue
		}
		if seenCur && s.Kind == "hitl_gate" {
			return true
		}
	}
	return false
}

func (e *Engine) buildSupervisorTurnPrompt(
	st *execState,
	sess *supervisorSession,
	stage playbook.Stage,
	turn int,
	steers []string,
) string {
	vars := st.snapshotTemplateVars()
	basePrompt := RenderTemplate(stage.Prompt, vars)
	if strings.TrimSpace(st.triggerPrompt) != "" && !strings.Contains(basePrompt, st.triggerPrompt) {
		basePrompt += "\n\nTrigger Instruction:\n" + st.triggerPrompt
	}

	_, maxTurns, usedDel, maxDel, _ := sess.snapshotBudget()
	remDel := maxDel - usedDel
	if remDel < 0 {
		remDel = 0
	}

	var workers []string
	for w := range sess.allowedWorkers {
		workers = append(workers, w)
	}
	sort.Strings(workers)

	var sb strings.Builder
	fmt.Fprintf(&sb, "## Bounded Tech Lead Orchestrator (Turn %d/%d · Remaining Delegations: %d/%d · Max Parallel: %d)\n\n",
		turn, maxTurns, remDel, maxDel, sess.maxParallel)
	if strings.TrimSpace(basePrompt) != "" {
		sb.WriteString("### Mission & Instructions\n")
		sb.WriteString(strings.TrimSpace(basePrompt))
		sb.WriteString("\n\n")
	}

	sb.WriteString("### Available Specialist Workers\n")
	for _, wID := range workers {
		r := st.playbook.Roles[wID]
		skillsStr := "none"
		if len(r.Skills) > 0 {
			skillsStr = strings.Join(r.Skills, ", ")
		}
		fmt.Fprintf(&sb, "- `%s` (%s · %s · skills: %s)\n", wID, firstNonEmpty(r.Label, wID), firstNonEmpty(r.Mention, "@"+wID), skillsStr)
	}
	sb.WriteString("\n")

	if hist := sess.historySnapshot(); len(hist) > 0 {
		sb.WriteString("### Prior Turn Activity\n")
		for _, item := range hist {
			fmt.Fprintf(&sb, "- %s\n", item)
		}
		sb.WriteString("\n")
	}

	if len(steers) > 0 {
		sb.WriteString("### LIVE HUMAN STEER INSTRUCTIONS (HIGH PRIORITY)\n")
		for _, s := range steers {
			fmt.Fprintf(&sb, "- **%s**\n", s)
		}
		sb.WriteString("\nAdapt your plan and next delegations immediately to satisfy these steer instructions.\n\n")
	}

	sb.WriteString("### Orchestration Commands (CLI Harness)\n")
	sb.WriteString("1. Delegate single task: `workmesh step delegate --role <worker_id> --task \"...\" [--artifact <key>]`\n")
	sb.WriteString("2. Parallel fan-out: `workmesh step delegate --tasks-json '[{\"role\":\"...\",\"task\":\"...\"}]'`\n")
	sb.WriteString("3. 0-token System 0 gate: `workmesh step run-gate --cmd \"go test ./...\"`\n")
	fmt.Fprintf(&sb, "4. Finalize cleanly: `workmesh step synthesize --summary \"...\" [--artifact %s --file <path>] --hitl`\n\n",
		firstNonEmpty(stage.ProducesArtifact, "solution_report"))
	sb.WriteString("*(Direct API runners without shell access may instead emit pure JSON: `{\"action\":\"delegate\",\"thought\":\"...\",\"tasks\":[{\"role\":\"...\",\"task\":\"...\"}]}` or `{\"action\":\"run_gate\",\"thought\":\"...\",\"cmd\":\"...\"}` or `{\"action\":\"synthesize\",\"thought\":\"...\",\"summary\":\"...\",\"contentMd\":\"...\",\"hitl\":true}`.)*\n")
	return sb.String()
}

type supervisorJSONAction struct {
	Action      string                   `json:"action"`
	Thought     string                   `json:"thought"`
	Message     string                   `json:"message"`
	Tasks       []SupervisorDelegateTask `json:"tasks"`
	Role        string                   `json:"role"`
	Task        string                   `json:"task"`
	Cmd         string                   `json:"cmd"`
	Summary     string                   `json:"summary"`
	ArtifactKey string                   `json:"artifactKey"`
	ContentMD   string                   `json:"contentMd"`
	HITL        *bool                    `json:"hitl"`
}

func (e *Engine) tryExecuteSupervisorJSONAction(
	ctx context.Context,
	leadSE domain.StageExecution,
	sess *supervisorSession,
	stage playbook.Stage,
	rawOutput string,
) (thought string, posted bool) {
	act, ok := parseSupervisorJSONAction(rawOutput)
	if !ok {
		return "", false
	}
	thought = firstNonEmpty(act.Thought, act.Message, act.Summary)
	switch strings.ToLower(strings.TrimSpace(act.Action)) {
	case "delegate":
		tasks := act.Tasks
		if len(tasks) == 0 && act.Role != "" && act.Task != "" {
			tasks = []SupervisorDelegateTask{{Role: act.Role, Task: act.Task}}
		}
		if len(tasks) > 0 {
			res, err := e.ExecuteSupervisorDelegate(ctx, leadSE, SupervisorDelegateRequest{Tasks: tasks})
			if err != nil {
				thought = fmt.Sprintf("%s\n(Delegation rejected: %s)", thought, err.Error())
			} else {
				if len(res.PendingSteers) > 0 {
					sess.requeueSteers(res.PendingSteers)
				}
				if thought == "" {
					thought = fmt.Sprintf("Delegated %d task(s); %d delegation(s) remaining.", len(res.Results), res.RemainingDelegations)
				}
			}
		}
	case "run_gate", "run-gate":
		if strings.TrimSpace(act.Cmd) != "" {
			res, err := e.ExecuteSupervisorGate(ctx, leadSE, SupervisorGateRequest{Cmd: act.Cmd})
			if err != nil {
				thought = fmt.Sprintf("%s\n(Gate rejected: %s)", thought, err.Error())
			} else {
				if len(res.PendingSteers) > 0 {
					sess.requeueSteers(res.PendingSteers)
				}
				if thought == "" {
					thought = fmt.Sprintf("Ran System 0 gate `%s` -> exit %d.", res.Cmd, res.ExitCode)
				}
			}
		}
	case "synthesize":
		hitl := stage.AutoHITLOnSynthesize
		if act.HITL != nil {
			hitl = *act.HITL
		}
		res, err := e.ExecuteSupervisorSynthesize(ctx, leadSE, SupervisorSynthesizeRequest{
			Summary:     firstNonEmpty(act.Summary, thought, "Synthesized final solution"),
			ArtifactKey: firstNonEmpty(act.ArtifactKey, stage.ProducesArtifact),
			ContentMD:   act.ContentMD,
			HITL:        hitl,
		})
		if err == nil && res.Synthesized {
			posted = true
			thought = res.Summary
		} else if err == nil && res.AuditFlagged {
			sess.recordTurnAction()
			thought = res.AuditFeedback
		}
	}
	return strings.TrimSpace(thought), posted
}

func parseSupervisorJSONAction(raw string) (supervisorJSONAction, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return supervisorJSONAction{}, false
	}
	tryParse := func(txt string) (supervisorJSONAction, bool) {
		var a supervisorJSONAction
		if json.Unmarshal([]byte(txt), &a) == nil {
			switch strings.ToLower(strings.TrimSpace(a.Action)) {
			case "delegate", "run_gate", "run-gate", "synthesize":
				return a, true
			}
		}
		return supervisorJSONAction{}, false
	}
	if a, ok := tryParse(trimmed); ok {
		return a, true
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		if a, ok := tryParse(trimmed[start : end+1]); ok {
			return a, true
		}
	}
	return supervisorJSONAction{}, false
}

// ExecuteSupervisorDelegate runs one or more worker tasks concurrently under parentSE.ID (bounded).
func (e *Engine) ExecuteSupervisorDelegate(
	ctx context.Context,
	parentSE domain.StageExecution,
	req SupervisorDelegateRequest,
) (SupervisorDelegateResponse, error) {
	if e == nil || e.store == nil {
		return SupervisorDelegateResponse{}, fmt.Errorf("engine store not initialized")
	}
	if parentSE.StageKind != "supervisor" {
		return SupervisorDelegateResponse{}, fmt.Errorf("delegate is only permitted inside a supervisor stage (got %q)", parentSE.StageKind)
	}
	sess := e.getSupervisor(parentSE.RoomID)
	if sess == nil {
		return SupervisorDelegateResponse{}, fmt.Errorf("no active supervisor session for room %s", parentSE.RoomID)
	}
	if len(req.Tasks) == 0 {
		return SupervisorDelegateResponse{}, fmt.Errorf("at least one delegation task is required")
	}
	for i := range req.Tasks {
		req.Tasks[i].Role = strings.TrimSpace(strings.TrimPrefix(req.Tasks[i].Role, "@"))
		req.Tasks[i].Task = strings.TrimSpace(req.Tasks[i].Task)
		if req.Tasks[i].Role == "" || req.Tasks[i].Task == "" {
			return SupervisorDelegateResponse{}, fmt.Errorf("task[%d] missing role or task", i)
		}
		if !sess.allowedWorkers[req.Tasks[i].Role] {
			return SupervisorDelegateResponse{}, fmt.Errorf("role %q is not in allowed_workers for supervisor stage %q", req.Tasks[i].Role, sess.stage.ID)
		}
	}

	remaining, err := sess.reserveBudget(len(req.Tasks))
	if err != nil {
		return SupervisorDelegateResponse{}, err
	}

	st := sess.st
	outer, _ := st.loopIndices()
	_, _, _, _, activeLeadID := sess.snapshotBudget()
	linkParentID := firstNonEmpty(parentSE.ID, activeLeadID)

	outcomes := make([]SupervisorDelegateOutcome, len(req.Tasks))
	sem := make(chan struct{}, sess.maxParallel)
	var wg sync.WaitGroup

	for i, task := range req.Tasks {
		wg.Add(1)
		go func(idx int, t SupervisorDelegateTask) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			startedAt := time.Now()
			actor, role, aerr := e.ensureRoleActor(ctx, st.playbook, t.Role)
			if aerr != nil {
				outcomes[idx] = SupervisorDelegateOutcome{
					Role:   t.Role,
					Task:   t.Task,
					Status: domain.StageFailed,
					Error:  aerr.Error(),
				}
				return
			}

			childSE := domain.StageExecution{
				ID:                domain.NewID("stx"),
				RunID:             st.run.ID,
				RoomID:            parentSE.RoomID,
				StageID:           sess.stage.ID,
				StageKind:         "supervisor_delegate",
				OuterLoopIndex:    outer,
				InnerLoopIndex:    sess.currentTurn,
				ParentStageExecID: linkParentID,
				TaskSummary:       t.Task,
				RoleID:            t.Role,
				ActorID:           actor.ID,
				Status:            domain.StageRunning,
				StartedAt:         domain.NowRFC3339(),
			}
			if cerr := e.store.CreateStageExecution(ctx, &childSE); cerr != nil {
				outcomes[idx] = SupervisorDelegateOutcome{
					Role:   t.Role,
					Task:   t.Task,
					Status: domain.StageFailed,
					Error:  cerr.Error(),
				}
				return
			}
			e.emitEvent(domain.SSEEvent{
				Type:   "stage.started",
				RoomID: parentSE.RoomID,
				Payload: map[string]any{
					"stageExecId":       childSE.ID,
					"parentStageExecId": linkParentID,
					"stageId":           sess.stage.ID,
					"stageKind":         childSE.StageKind,
					"runId":             st.run.ID,
					"roleId":            t.Role,
					"taskSummary":       t.Task,
				},
			})

			artKey := firstNonEmpty(t.ProducesArtifact, t.Artifact)
			inputs := buildStageInputs(st.getArtifactsCopy(), st.getOutputsCopy(), st.getGateCtxCopy())
			inputs["delegated_task.md"] = t.Task

			prompt := fmt.Sprintf("Delegated Task from Tech Lead (%s):\n%s\n", firstNonEmpty(sess.leadRole.Mention, "@"+sess.stage.LeadRole), t.Task)
			chainRes, extracted, execErr := e.invokeRoleAttempt(ctx, st, childSE, t.Role, actor, role, prompt, t.OutputSchema, st.evidence, inputs)
			durMs := time.Since(startedAt).Milliseconds()
			if chainRes.Result.DurationMs > 0 {
				durMs = chainRes.Result.DurationMs
			}

			if execErr != nil {
				_ = e.store.FinishStageExecution(context.Background(), childSE.ID, domain.StageFailed, "", nil, nil)
				e.emitStageFinished(parentSE.RoomID, childSE.ID, sess.stage.ID, domain.StageFailed)
				errMsg := domain.RoomMessage{
					RoomID:            parentSE.RoomID,
					RunID:             st.run.ID,
					StageExecID:       childSE.ID,
					ParentStageExecID: linkParentID,
					MessageKind:       domain.MsgKindWorkerReport,
					ActorID:           actor.ID,
					AuthorBadge:       buildAuthorBadge(role, chainRes),
					SummaryMD:         fmt.Sprintf("Worker `@%s` failed: %s", t.Role, execErr.Error()),
					CreatedVia:        "runtime",
				}
				if e.store.AddMessage(context.Background(), &errMsg) == nil {
					e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: parentSE.RoomID, Payload: errMsg})
				}
				outcomes[idx] = SupervisorDelegateOutcome{
					StageExecID: childSE.ID,
					Role:        t.Role,
					Task:        t.Task,
					Status:      domain.StageFailed,
					Profile:     chainRes.ProfileID,
					Model:       e.resolveAttemptModel(chainRes, role),
					DurationMs:  durMs,
					Error:       execErr.Error(),
				}
				sess.recordHistory(fmt.Sprintf("[delegate -> @%s FAILED] %s: %s", t.Role, compactOneLine(t.Task, 80), execErr.Error()))
				return
			}

			outText := e.persistAttemptResults(ctx, st, childSE, sess.stage.ID, t.Role, actor, role, artKey, "Delegated by "+sess.stage.LeadRole, chainRes, extracted, domain.StageSucceeded)
			validCites, _ := debate.ExtractAndValidateCitations(outText, st.validEvKeys)
			outcomes[idx] = SupervisorDelegateOutcome{
				StageExecID: childSE.ID,
				Role:        t.Role,
				Task:        t.Task,
				Status:      domain.StageSucceeded,
				Profile:     chainRes.ProfileID,
				Model:       e.resolveAttemptModel(chainRes, role),
				DurationMs:  durMs,
				Summary:     outText,
				ArtifactKey: artKey,
				Citations:   validCites,
			}
			sess.recordHistory(fmt.Sprintf("[delegate -> @%s OK] %s => %s", t.Role, compactOneLine(t.Task, 60), compactOneLine(outText, 140)))
		}(i, task)
	}
	wg.Wait()

	var anyFailed bool
	var sumParts []string
	_, routerCfg, _, _ := e.resolveSupervisorRouter(sess.stage)
	revRole := resolveReviewerRole(sess, routerCfg)
	for _, r := range outcomes {
		if r.Status != domain.StageSucceeded {
			anyFailed = true
		} else if revRole != "" && r.Role == revRole {
			sess.markReviewerRan()
		}
		sumParts = append(sumParts, fmt.Sprintf("@%s (%s): %s", r.Role, r.Status, firstNonEmpty(r.Summary, r.Error)))
	}
	sess.recordStepOutcome(strings.Join(sumParts, "\n"), anyFailed)

	return SupervisorDelegateResponse{
		Results:              outcomes,
		RemainingDelegations: remaining,
		PendingSteers:        sess.drainSteers(),
	}, nil
}

// ExecuteSupervisorGate runs a 0-token System 0 shell command gate on behalf of an active supervisor.
func (e *Engine) ExecuteSupervisorGate(
	ctx context.Context,
	parentSE domain.StageExecution,
	req SupervisorGateRequest,
) (SupervisorGateResponse, error) {
	if e == nil || e.store == nil {
		return SupervisorGateResponse{}, fmt.Errorf("engine store not initialized")
	}
	if parentSE.StageKind != "supervisor" {
		return SupervisorGateResponse{}, fmt.Errorf("run-gate is only permitted inside a supervisor stage (got %q)", parentSE.StageKind)
	}
	cmdStr := strings.TrimSpace(req.Cmd)
	if cmdStr == "" {
		return SupervisorGateResponse{}, fmt.Errorf("cmd is required")
	}
	if playbook.IsDestructiveCommand(cmdStr) {
		return SupervisorGateResponse{}, fmt.Errorf("command violates destructive guardrail: %q", cmdStr)
	}

	sess := e.getSupervisor(parentSE.RoomID)
	if sess == nil {
		return SupervisorGateResponse{}, fmt.Errorf("no active supervisor session for room %s", parentSE.RoomID)
	}
	remaining, err := sess.reserveBudget(1)
	if err != nil {
		return SupervisorGateResponse{}, err
	}

	st := sess.st
	outer, _ := st.loopIndices()
	_, _, _, _, activeLeadID := sess.snapshotBudget()
	linkParentID := firstNonEmpty(parentSE.ID, activeLeadID)

	cmdActor, _ := e.ensureSystemActor(ctx, "cmd", "Command Gate (System 0)")
	gateSE := domain.StageExecution{
		ID:                domain.NewID("stx"),
		RunID:             st.run.ID,
		RoomID:            parentSE.RoomID,
		StageID:           sess.stage.ID,
		StageKind:         "supervisor_gate",
		OuterLoopIndex:    outer,
		InnerLoopIndex:    sess.currentTurn,
		ParentStageExecID: linkParentID,
		TaskSummary:       cmdStr,
		ActorID:           cmdActor.ID,
		Status:            domain.StageRunning,
		StartedAt:         domain.NowRFC3339(),
	}
	if err := e.store.CreateStageExecution(ctx, &gateSE); err != nil {
		return SupervisorGateResponse{}, fmt.Errorf("create supervisor gate execution: %w", err)
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "stage.started",
		RoomID: parentSE.RoomID,
		Payload: map[string]any{
			"stageExecId":       gateSE.ID,
			"parentStageExecId": linkParentID,
			"stageId":           sess.stage.ID,
			"stageKind":         gateSE.StageKind,
			"runId":             st.run.ID,
			"taskSummary":       cmdStr,
		},
	})

	freshRoom, err := e.store.GetRoom(ctx, parentSE.RoomID)
	if err != nil {
		freshRoom = st.getRoom()
	}
	cwd := e.resolveCommandCWD(freshRoom)
	extraEnv := map[string]string{
		"WORKMESH_ROOM_ID": freshRoom.ID,
		"WORKMESH_RUN_ID":  st.run.ID,
	}
	if cfg := e.snapshotConfig(); cfg != nil && cfg.Port > 0 {
		extraEnv["WORKMESH_SERVER_URL"] = fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	}
	if cfg := e.snapshotConfig(); cfg != nil && strings.TrimSpace(cfg.SelfBinPath) != "" {
		binDir := filepath.Dir(cfg.SelfBinPath)
		if binDir != "" && binDir != "." {
			extraEnv["PATH"] = prependPathDir(os.Getenv("PATH"), binDir)
		}
	}

	timeout := time.Duration(req.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	e.emitCommandGateDelta(freshRoom.ID, gateSE.ID, st.run.ID, "$ "+cmdStr+"\n")
	res := e.cmdGate.RunStreaming(ctx, cmdStr, cwd, timeout, extraEnv, func(stream, line string) {
		chunk := line + "\n"
		if stream == "stderr" {
			chunk = "[stderr] " + line + "\n"
		}
		e.emitCommandGateDelta(freshRoom.ID, gateSE.ID, st.run.ID, chunk)
	})
	passed := res.ExitCode == 0 && !res.TimedOut

	verdictBytes, _ := json.Marshal(map[string]any{
		"provider":   "cmd",
		"exitCode":   res.ExitCode,
		"passed":     passed,
		"durationMs": res.DurationMs,
		"timedOut":   res.TimedOut,
		"command":    cmdStr,
		"stdoutTail": res.StdoutTail,
		"stderrTail": res.StderrTail,
	})
	verdictJSON := string(verdictBytes)

	execStatus := domain.StageSucceeded
	spanStatus := domain.SpanStatusOK
	spanErr := ""
	if !passed {
		execStatus = domain.StageFailed
		spanStatus = domain.SpanStatusError
		spanErr = firstNonEmpty(strings.TrimSpace(res.StderrTail), fmt.Sprintf("exit %d", res.ExitCode))
	}
	_ = e.store.FinishStageExecution(context.Background(), gateSE.ID, execStatus, verdictJSON, nil, nil)
	if e.tracer != nil {
		e.tracer.RecordSpan(ctx, domain.TraceSpan{
			ID:           gateSE.ID,
			TraceID:      st.run.ID,
			RunID:        st.run.ID,
			RoomID:       freshRoom.ID,
			ParentSpanID: linkParentID,
			StageExecID:  gateSE.ID,
			SpanKind:     domain.SpanKindSystem0Gate,
			Name:         "system0.run_gate",
			RoleID:       sess.stage.LeadRole,
			ExecutorType: "command_gate",
			Status:       spanStatus,
			StartedAt:    gateSE.StartedAt,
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

	msgSummary := fmt.Sprintf("`%s` -> exit `%d` (%dms)", cmdStr, res.ExitCode, res.DurationMs)
	if !passed && strings.TrimSpace(res.StderrTail) != "" {
		msgSummary += "\n```\n" + res.StderrTail + "\n```"
	} else if strings.TrimSpace(res.StdoutTail) != "" {
		msgSummary += "\n```\n" + res.StdoutTail + "\n```"
	}
	msg := domain.RoomMessage{
		RoomID:            freshRoom.ID,
		RunID:             st.run.ID,
		StageExecID:       gateSE.ID,
		ParentStageExecID: linkParentID,
		MessageKind:       domain.MsgKindGateResult,
		ActorID:           cmdActor.ID,
		AuthorBadge:       fmt.Sprintf("cmd · exit %d", res.ExitCode),
		SummaryMD:         msgSummary,
		CreatedVia:        "runtime",
	}
	if err := e.store.AddMessage(context.Background(), &msg); err == nil {
		e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: freshRoom.ID, Payload: msg})
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "gate.evaluated",
		RoomID: freshRoom.ID,
		Payload: map[string]any{
			"stageExecId": gateSE.ID,
			"stageId":     sess.stage.ID,
			"provider":    "cmd",
			"exitCode":    res.ExitCode,
			"passed":      passed,
			"durationMs":  res.DurationMs,
		},
	})
	e.emitStageFinished(freshRoom.ID, gateSE.ID, sess.stage.ID, execStatus)

	st.mu.Lock()
	st.gateCtx[sess.stage.ID+".cmd.exit_code"] = fmt.Sprintf("%d", res.ExitCode)
	st.gateCtx[sess.stage.ID+".cmd.stdout_tail"] = res.StdoutTail
	st.gateCtx[sess.stage.ID+".cmd.stderr_tail"] = res.StderrTail
	st.mu.Unlock()

	gateSummary := fmt.Sprintf("Command `%s` exited %d (%dms).\nStdout:\n%s\nStderr:\n%s", cmdStr, res.ExitCode, res.DurationMs, res.StdoutTail, res.StderrTail)
	sess.recordStepOutcome(gateSummary, !passed)
	sess.recordHistory(fmt.Sprintf("[run-gate `%s`] exit=%d (%dms)", cmdStr, res.ExitCode, res.DurationMs))
	return SupervisorGateResponse{
		StageExecID:          gateSE.ID,
		Cmd:                  cmdStr,
		Passed:               passed,
		ExitCode:             res.ExitCode,
		DurationMs:           res.DurationMs,
		StdoutTail:           res.StdoutTail,
		StderrTail:           res.StderrTail,
		RemainingDelegations: remaining,
		PendingSteers:        sess.drainSteers(),
	}, nil
}

// ExecuteSupervisorSynthesize records the Lead's final synthesis artifact/summary and completes the supervisor loop.
func (e *Engine) ExecuteSupervisorSynthesize(
	ctx context.Context,
	parentSE domain.StageExecution,
	req SupervisorSynthesizeRequest,
) (SupervisorSynthesizeResponse, error) {
	if e == nil || e.store == nil {
		return SupervisorSynthesizeResponse{}, fmt.Errorf("engine store not initialized")
	}
	if parentSE.StageKind != "supervisor" {
		return SupervisorSynthesizeResponse{}, fmt.Errorf("synthesize is only permitted inside a supervisor stage (got %q)", parentSE.StageKind)
	}
	sess := e.getSupervisor(parentSE.RoomID)
	if sess == nil {
		return SupervisorSynthesizeResponse{}, fmt.Errorf("no active supervisor session for room %s", parentSE.RoomID)
	}

	st := sess.st
	summary := strings.TrimSpace(req.Summary)
	if summary == "" {
		summary = firstNonEmpty(strings.TrimSpace(req.ContentMD), "Tech Lead synthesized stage results.")
	}
	artKey := firstNonEmpty(strings.TrimSpace(req.ArtifactKey), sess.stage.ProducesArtifact)
	contentMD := strings.TrimSpace(req.ContentMD)
	if contentMD == "" && artKey != "" {
		contentMD = summary
	}

	// System 1 Pre-HITL Audit (one-shot per supervisor session so retries always pass cleanly).
	if flagged, fb := e.runSupervisorPreHITLAudit(ctx, st, sess, sess.stage, parentSE, req); flagged {
		return SupervisorSynthesizeResponse{
			Synthesized:   false,
			HITL:          false,
			AuditFlagged:  true,
			AuditFeedback: fb,
			ArtifactKey:   artKey,
			Summary:       summary,
		}, nil
	}

	var version int
	if artKey != "" && contentMD != "" {
		gitSHA := ""
		freshRoom, err := e.store.GetRoom(ctx, parentSE.RoomID)
		if err == nil && freshRoom.WorktreePath != "" {
			gitSHA = e.maybeCommitWorktree(ctx, st, sess.stage.ID, sess.stage.LeadRole, freshRoom.WorktreePath)
		}
		art := domain.Artifact{
			RoomID:          parentSE.RoomID,
			RunID:           st.run.ID,
			ArtifactKey:     artKey,
			Title:           firstNonEmpty(strings.TrimSpace(req.Title), humanTitle(artKey)),
			Format:          "markdown",
			ContentMD:       contentMD,
			GitSHA:          gitSHA,
			ProducedByActor: sess.leadActor.ID,
			ChangeNote:      "Synthesized by Tech Lead (" + sess.stage.LeadRole + ")",
		}
		if err := e.store.SaveArtifactNextVersion(ctx, &art); err == nil {
			version = art.Version
			st.mu.Lock()
			st.artifacts[art.ArtifactKey] = art.ContentMD
			st.mu.Unlock()
			e.emitEvent(domain.SSEEvent{Type: "artifact.created", RoomID: parentSE.RoomID, Payload: art})
		}
	}

	msg := domain.RoomMessage{
		RoomID:      parentSE.RoomID,
		RunID:       st.run.ID,
		StageExecID: parentSE.ID,
		MessageKind: domain.MsgKindLead,
		ActorID:     sess.leadActor.ID,
		AuthorBadge: "lead · synthesize",
		SummaryMD:   summary,
		CreatedVia:  "runtime",
	}
	if err := e.store.AddMessage(ctx, &msg); err == nil {
		e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: parentSE.RoomID, Payload: msg})
	}

	hitl := req.HITL || sess.stage.AutoHITLOnSynthesize
	sess.markSynthesized(summary, hitl)
	sess.recordHistory(fmt.Sprintf("[synthesize hitl=%t] %s", hitl, compactOneLine(summary, 120)))

	return SupervisorSynthesizeResponse{
		Synthesized: true,
		HITL:        hitl,
		ArtifactKey: artKey,
		Version:     version,
		Summary:     summary,
	}, nil
}
