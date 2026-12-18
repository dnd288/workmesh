package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"workmesh/internal/domain"
	"workmesh/internal/gate"
	"workmesh/internal/playbook"
)

type supervisorTriageOutcome struct {
	Evaluated   bool
	Delegated   bool
	ChosenRoute string
	Provider    string
	Confidence  float64
	Failed      bool
	Summary     string
	ContextNote string
}

type supervisorPostStepOutcome struct {
	Evaluated   bool
	ActionTaken string // "retry_coder" | "run_review" | "ready_synthesize" | "wake_lead"
	Provider    string
	Confidence  float64
	Synthesized bool
	Failed      bool
	Summary     string
	AdviceNote  string
}

func (e *Engine) resolveSupervisorRouter(stage playbook.Stage) (
	enabled bool,
	cfg playbook.SupervisorDecisionRouterConfig,
	primary gate.EvaluatorProvider,
	fallback gate.EvaluatorProvider,
) {
	if stage.DecisionRouter != nil {
		cfg = *stage.DecisionRouter
		if !cfg.IsEnabled() {
			return false, cfg, nil, nil
		}
	}
	primary, fallback = e.resolveEvaluatorsForStage(cfg.Provider)
	if primary == nil {
		return false, cfg, nil, nil
	}
	name := strings.ToLower(strings.TrimSpace(primary.Name()))
	if name == "offline_fallback" {
		return false, cfg, nil, nil
	}
	// When no explicit decision_router block exists on the supervisor stage, auto-enable only when
	// real System 1 providers (gemini_decision / jev) are active so mock tests without System 1 stay untouched.
	if stage.DecisionRouter == nil && name != "gemini_decision" && name != "jev" {
		return false, cfg, nil, nil
	}
	return true, cfg, primary, fallback
}

func resolveFastCoderRole(sess *supervisorSession, cfg playbook.SupervisorDecisionRouterConfig) string {
	if r := strings.TrimSpace(strings.TrimPrefix(cfg.FastCoderRole, "@")); r != "" {
		if sess.allowedWorkers[r] {
			return r
		}
		return ""
	}
	for _, cand := range []string{"coder", "dev", "engineer"} {
		if sess.allowedWorkers[cand] {
			return cand
		}
	}
	return ""
}

func resolveReviewerRole(sess *supervisorSession, cfg playbook.SupervisorDecisionRouterConfig) string {
	if r := strings.TrimSpace(strings.TrimPrefix(cfg.ReviewerRole, "@")); r != "" {
		if sess.allowedWorkers[r] {
			return r
		}
		return ""
	}
	for _, cand := range []string{"reviewer", "qa", "auditor"} {
		if sess.allowedWorkers[cand] {
			return cand
		}
	}
	return ""
}

func (e *Engine) evalSupervisorSystem1(
	ctx context.Context,
	st *execState,
	sess *supervisorSession,
	parentSE domain.StageExecution,
	phase string,
	primary, fallback gate.EvaluatorProvider,
	stateText string,
	questions []playbook.DecisionQuestion,
	routes []playbook.DecisionRoute,
	allowLongCtx bool,
) (gate.EvalResponse, bool) {
	if primary == nil || st == nil || sess == nil {
		return gate.EvalResponse{}, false
	}
	subCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	freshRoom := st.getRoom()
	outer, _ := st.loopIndices()
	actorSlug, actorName := systemActorMeta(primary.Name())
	gateActor, _ := e.ensureSystemActor(subCtx, actorSlug, actorName)

	gateSE := domain.StageExecution{
		ID:                domain.NewID("stx"),
		RunID:             st.run.ID,
		RoomID:            freshRoom.ID,
		StageID:           sess.stage.ID,
		StageKind:         "decision_gate",
		OuterLoopIndex:    outer,
		InnerLoopIndex:    sess.currentTurn,
		ParentStageExecID: parentSE.ID,
		TaskSummary:       "System 1 · " + phase,
		ActorID:           gateActor.ID,
		Status:            domain.StageRunning,
		StartedAt:         domain.NowRFC3339(),
	}
	if err := e.store.CreateStageExecution(subCtx, &gateSE); err != nil {
		return gate.EvalResponse{}, false
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "stage.started",
		RoomID: freshRoom.ID,
		Payload: map[string]any{
			"stageExecId":       gateSE.ID,
			"parentStageExecId": parentSE.ID,
			"stageId":           sess.stage.ID,
			"stageKind":         gateSE.StageKind,
			"runId":             st.run.ID,
			"taskSummary":       gateSE.TaskSummary,
		},
	})

	evalReq := gate.EvalRequest{
		State:            stateText,
		Questions:        questions,
		Routes:           routes,
		AllowLongContext: allowLongCtx,
	}
	evalResp, evalErr := primary.Evaluate(subCtx, evalReq)
	if evalErr != nil && fallback != nil {
		if fbResp, fbErr := fallback.Evaluate(subCtx, evalReq); fbErr == nil {
			evalResp = fbResp
			evalErr = nil
		}
	}
	if evalErr != nil {
		_ = e.store.FinishStageExecution(context.Background(), gateSE.ID, domain.StageFailed, "", nil, nil)
		if e.tracer != nil {
			e.tracer.RecordSpan(ctx, domain.TraceSpan{
				ID:           gateSE.ID,
				TraceID:      st.run.ID,
				RunID:        st.run.ID,
				RoomID:       freshRoom.ID,
				ParentSpanID: parentSE.ID,
				StageExecID:  gateSE.ID,
				SpanKind:     domain.SpanKindSystem1Router,
				Name:         "system1." + phase,
				RoleID:       "system1",
				ModelName:    primary.Name(),
				Status:       domain.SpanStatusError,
				StartedAt:    gateSE.StartedAt,
				ErrorMessage: evalErr.Error(),
				Attributes: map[string]any{
					"phase": phase,
				},
			}, &domain.TracePayload{
				Prompt:    stateText,
				ErrorBody: evalErr.Error(),
			})
		}
		e.emitStageFinished(freshRoom.ID, gateSE.ID, sess.stage.ID, domain.StageFailed)
		sess.recordHistory(fmt.Sprintf("[system1:%s error] %v (non-fatal fallback)", phase, evalErr))
		return gate.EvalResponse{}, false
	}

	if strings.TrimSpace(evalResp.ChosenRoute) == "" && len(routes) > 0 {
		if route, rerr := gate.EvaluateRoutes(routes, evalResp.RouteEnv); rerr == nil {
			evalResp.ChosenRoute = route
		}
	}
	if evalResp.QuestionsJSON == "" {
		b, _ := json.Marshal(questions)
		evalResp.QuestionsJSON = string(b)
	}
	if evalResp.AnswersJSON == "" {
		b, _ := json.Marshal(evalResp.Answers)
		evalResp.AnswersJSON = string(b)
	}
	if evalResp.Provider == "" {
		evalResp.Provider = primary.Name()
	}

	logRow := domain.DecisionGateLog{
		ID:              domain.NewID("dgl"),
		StageExecID:     gateSE.ID,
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
		"phase":         phase,
		"chosenRoute":   evalResp.ChosenRoute,
		"minConfidence": evalResp.MinConfidence,
		"durationMs":    evalResp.LatencyMs,
		"passed":        true,
	})
	_ = e.store.FinishStageExecution(context.Background(), gateSE.ID, domain.StageSucceeded, string(verdictBytes), nil, nil)

	msgActor := gateActor
	if respSlug, respName := systemActorMeta(evalResp.Provider); respSlug != actorSlug {
		if alt, aerr := e.ensureSystemActor(subCtx, respSlug, respName); aerr == nil && alt.ID != "" {
			msgActor = alt
		}
	}

	summaryMD := fmt.Sprintf(
		"**System 1 (%s · `%s`)** → route **`%s`** (min conf `%.0f%%`, `%dms`)",
		phase, evalResp.Provider, evalResp.ChosenRoute, evalResp.MinConfidence*100, evalResp.LatencyMs,
	)
	msg := domain.RoomMessage{
		RoomID:            freshRoom.ID,
		RunID:             st.run.ID,
		StageExecID:       gateSE.ID,
		ParentStageExecID: parentSE.ID,
		MessageKind:       domain.MsgKindGateResult,
		ActorID:           msgActor.ID,
		AuthorBadge:       fmt.Sprintf("%s · %s · %.0f%%", evalResp.Provider, phase, evalResp.MinConfidence*100),
		SummaryMD:         summaryMD,
		CreatedVia:        "runtime",
	}
	if err := e.store.AddMessage(context.Background(), &msg); err == nil {
		e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: freshRoom.ID, Payload: msg})
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "gate.evaluated",
		RoomID: freshRoom.ID,
		Payload: map[string]any{
			"stageExecId":   gateSE.ID,
			"stageId":       sess.stage.ID,
			"phase":         phase,
			"provider":      evalResp.Provider,
			"chosenRoute":   evalResp.ChosenRoute,
			"minConfidence": evalResp.MinConfidence,
			"latencyMs":     evalResp.LatencyMs,
		},
	})
	e.emitStageFinished(freshRoom.ID, gateSE.ID, sess.stage.ID, domain.StageSucceeded)

	if e.tracer != nil {
		e.tracer.RecordSpan(ctx, domain.TraceSpan{
			ID:           gateSE.ID,
			TraceID:      st.run.ID,
			RunID:        st.run.ID,
			RoomID:       freshRoom.ID,
			ParentSpanID: parentSE.ID,
			StageExecID:  gateSE.ID,
			SpanKind:     domain.SpanKindSystem1Router,
			Name:         "system1." + phase,
			RoleID:       "system1",
			ProfileID:    evalResp.Provider,
			ExecutorType: "system1",
			ModelName:    firstNonEmpty(evalResp.Model, evalResp.Provider),
			Status:       domain.SpanStatusOK,
			StartedAt:    gateSE.StartedAt,
			DurationMs:   evalResp.LatencyMs,
			InputTokens:  evalResp.InputTokens,
			CostUSD:      evalResp.CostUSD,
			Attributes: map[string]any{
				"phase":          phase,
				"provider":       evalResp.Provider,
				"chosen_route":   evalResp.ChosenRoute,
				"min_confidence": evalResp.MinConfidence,
				"long_context":   evalResp.LongContextUsed,
			},
		}, &domain.TracePayload{
			Prompt: stateText,
			Output: evalResp.AnswersJSON,
		})
	}

	sess.recordHistory(fmt.Sprintf("[system1:%s] route=%s conf=%.2f (%s)", phase, evalResp.ChosenRoute, evalResp.MinConfidence, evalResp.Provider))
	return evalResp, true
}

func (e *Engine) runSupervisorIntakeTriage(
	ctx context.Context,
	st *execState,
	sess *supervisorSession,
	stage playbook.Stage,
	parentSE domain.StageExecution,
) (supervisorTriageOutcome, bool) {
	enabled, cfg, primary, fallback := e.resolveSupervisorRouter(stage)
	if !enabled || !cfg.UseIntakeTriage() || sess.hasSteer() {
		return supervisorTriageOutcome{}, false
	}
	if done, _, _ := sess.isSynthesized(); done {
		return supervisorTriageOutcome{}, false
	}
	fastCoderRole := resolveFastCoderRole(sess, cfg)
	if fastCoderRole == "" {
		return supervisorTriageOutcome{}, false
	}
	_, _, usedDel, maxDel, _ := sess.snapshotBudget()
	if usedDel >= maxDel {
		return supervisorTriageOutcome{}, false
	}

	room := st.getRoom()
	vars := st.snapshotTemplateVars()
	brief := strings.TrimSpace(RenderTemplate(stage.Prompt, vars))
	if tp := strings.TrimSpace(st.triggerPrompt); tp != "" && !strings.Contains(brief, tp) {
		brief += "\n\nTrigger Instruction:\n" + tp
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Room Title: %s\nWorkspace Mode: %s\n", room.Title, room.WorkspaceMode)
	fmt.Fprintf(&sb, "Fast Coder Role: @%s\n\nMission Brief:\n%s\n\n", fastCoderRole, brief)
	if len(st.evidence) > 0 {
		sb.WriteString("Attached Evidence Keys:\n")
		for _, ev := range st.evidence {
			fmt.Fprintf(&sb, "- [%s] %s (%d chars)\n", ev.EvKey, ev.Title, len(ev.ContentText))
		}
	}

	minConf := cfg.EffectiveMinConfidence()
	questions := []playbook.DecisionQuestion{
		{
			ID:     "complexity",
			Kind:   "choice",
			Prompt: "Can a single specialist coder execute this task directly without multi-role decomposition?",
			Options: map[string]string{
				"simple_direct":   "Localized implementation/bugfix with clear requirements executable directly by @" + fastCoderRole,
				"needs_lead_plan": "Complex feature, architecture trade-off, ambiguous scope, or multi-role workflow needing Tech Lead planning",
			},
		},
		{
			ID:     "task_clear",
			Kind:   "noul",
			Prompt: "Are the acceptance criteria and scope clear enough for direct execution without Tech Lead planning?",
		},
	}
	routes := []playbook.DecisionRoute{
		{
			When: fmt.Sprintf("complexity == 'simple_direct' && task_clear >= %.2f && min_confidence >= %.2f", minConf, minConf),
			Goto: "fast_coder",
		},
		{Default: "lead_plan"},
	}

	evalResp, ok := e.evalSupervisorSystem1(
		ctx, st, sess, parentSE,
		"intake_triage", primary, fallback,
		sb.String(), questions, routes, cfg.AllowLongCtx262,
	)
	if !ok {
		return supervisorTriageOutcome{}, false
	}

	out := supervisorTriageOutcome{
		Evaluated:   true,
		ChosenRoute: evalResp.ChosenRoute,
		Provider:    evalResp.Provider,
		Confidence:  evalResp.MinConfidence,
	}

	if strings.EqualFold(strings.TrimSpace(evalResp.ChosenRoute), "fast_coder") && evalResp.MinConfidence >= minConf {
		delRes, err := e.ExecuteSupervisorDelegate(ctx, parentSE, SupervisorDelegateRequest{
			Tasks: []SupervisorDelegateTask{{
				Role:             fastCoderRole,
				Task:             brief,
				ProducesArtifact: stage.ProducesArtifact,
			}},
		})
		if err != nil {
			out.ContextNote = fmt.Sprintf("System 1 Intake Triage picked fast_coder (%s @ %.0f%%), but delegation failed: %v", evalResp.Provider, evalResp.MinConfidence*100, err)
			return out, true
		}
		if len(delRes.PendingSteers) > 0 {
			sess.requeueSteers(delRes.PendingSteers)
		}
		if len(delRes.Results) > 0 {
			r := delRes.Results[0]
			out.Delegated = true
			out.Failed = r.Status != domain.StageSucceeded
			out.Summary = firstNonEmpty(r.Summary, r.Error)
			out.ContextNote = fmt.Sprintf(
				"System 1 Intake Triage (%s @ %.0f%%) directly executed fast-path worker @%s (status=%s):\n%s",
				evalResp.Provider, evalResp.MinConfidence*100, fastCoderRole, r.Status,
				compactOneLine(out.Summary, 400),
			)
		}
		return out, true
	}

	out.ContextNote = fmt.Sprintf(
		"System 1 Intake Triage (%s @ %.0f%%) routed to Lead Planning (`%s`).",
		evalResp.Provider, evalResp.MinConfidence*100, evalResp.ChosenRoute,
	)
	return out, true
}

func (e *Engine) runSupervisorPostStepRoute(
	ctx context.Context,
	st *execState,
	sess *supervisorSession,
	stage playbook.Stage,
	parentSE domain.StageExecution,
	lastStepSummary string,
	lastStepFailed bool,
) (supervisorPostStepOutcome, bool) {
	enabled, cfg, primary, fallback := e.resolveSupervisorRouter(stage)
	if !enabled || !cfg.UsePostStepRoute() || sess.hasSteer() {
		return supervisorPostStepOutcome{}, false
	}
	if done, _, _ := sess.isSynthesized(); done {
		return supervisorPostStepOutcome{}, false
	}
	if !sess.reserveSystem1Hop(2) {
		return supervisorPostStepOutcome{
			Evaluated:   false,
			ActionTaken: "wake_lead",
			AdviceNote:  "System 1 hop limit reached; escalating to @lead.",
		}, false
	}

	fastCoderRole := resolveFastCoderRole(sess, cfg)
	reviewerRole := resolveReviewerRole(sess, cfg)
	_, _, usedDel, maxDel, _ := sess.snapshotBudget()
	remDel := maxDel - usedDel

	artifacts := st.getArtifactsCopy()
	var artKeys []string
	for k := range artifacts {
		artKeys = append(artKeys, k)
	}
	hist := sess.historySnapshot()

	var sb strings.Builder
	fmt.Fprintf(&sb, "Mission: %s\n", compactOneLine(firstNonEmpty(st.triggerPrompt, stage.Prompt, st.getRoom().Title), 600))
	fmt.Fprintf(&sb, "Last Step Failed: %t\nRemaining Delegations: %d\nReviewer Already Ran: %t\nArtifacts: %v\n\n",
		lastStepFailed, remDel, sess.hasReviewerRan(), artKeys)
	if len(hist) > 0 {
		sb.WriteString("Recent Activity:\n")
		for _, h := range hist {
			fmt.Fprintf(&sb, "- %s\n", h)
		}
		sb.WriteString("\n")
	}
	fmt.Fprintf(&sb, "Latest Output:\n%s\n", compactOneLine(lastStepSummary, 2400))

	minConf := cfg.EffectiveMinConfidence()
	questions := []playbook.DecisionQuestion{
		{
			ID:     "goal_satisfied",
			Kind:   "noul",
			Prompt: "Have the latest worker/gate outputs satisfied the mission requirements with no unresolved failures?",
		},
		{
			ID:     "next_action",
			Kind:   "choice",
			Prompt: "Choose the optimal next orchestration action:",
			Options: map[string]string{
				"ready_synthesize": "Goal is satisfied and ready to synthesize/audit for HITL.",
				"retry_coder":      "Latest worker or test gate failed due to a localized implementation bug; retry coder directly.",
				"run_review":       "Implementation succeeded and should be checked once by reviewer before finalizing.",
				"wake_lead":        "Complex failure, ambiguity, or architecture judgment needed; wake Tech Lead.",
			},
		},
	}
	routes := []playbook.DecisionRoute{
		{
			When: fmt.Sprintf("goal_satisfied >= %.2f && next_action == 'ready_synthesize' && min_confidence >= %.2f", minConf, minConf),
			Goto: "ready_synthesize",
		},
		{
			When: fmt.Sprintf("next_action == 'retry_coder' && min_confidence >= %.2f", minConf),
			Goto: "retry_coder",
		},
		{
			When: fmt.Sprintf("next_action == 'run_review' && min_confidence >= %.2f", minConf),
			Goto: "run_review",
		},
		{Default: "wake_lead"},
	}

	evalResp, ok := e.evalSupervisorSystem1(
		ctx, st, sess, parentSE,
		"post_step_route", primary, fallback,
		sb.String(), questions, routes, cfg.AllowLongCtx262,
	)
	if !ok {
		return supervisorPostStepOutcome{}, false
	}

	chosen := strings.ToLower(strings.TrimSpace(evalResp.ChosenRoute))
	out := supervisorPostStepOutcome{
		Evaluated:   true,
		ActionTaken: chosen,
		Provider:    evalResp.Provider,
		Confidence:  evalResp.MinConfidence,
	}

	if evalResp.MinConfidence < minConf {
		out.ActionTaken = "wake_lead"
		out.AdviceNote = fmt.Sprintf("System 1 confidence %.0f%% < threshold %.0f%%; waking @lead.", evalResp.MinConfidence*100, minConf*100)
		return out, true
	}

	switch chosen {
	case "retry_coder":
		if lastStepFailed && fastCoderRole != "" && remDel > 0 {
			delRes, derr := e.ExecuteSupervisorDelegate(ctx, parentSE, SupervisorDelegateRequest{
				Tasks: []SupervisorDelegateTask{{
					Role:             fastCoderRole,
					Task:             "System 1 Fast Retry: Fix the previous failure reported below:\n\n" + lastStepSummary,
					ProducesArtifact: stage.ProducesArtifact,
				}},
			})
			if derr == nil && len(delRes.Results) > 0 {
				if len(delRes.PendingSteers) > 0 {
					sess.requeueSteers(delRes.PendingSteers)
				}
				r := delRes.Results[0]
				out.Failed = r.Status != domain.StageSucceeded
				out.Summary = firstNonEmpty(r.Summary, r.Error)
				out.AdviceNote = fmt.Sprintf("System 1 fast-routed failure retry to @%s (status=%s).", fastCoderRole, r.Status)
				return out, true
			}
		}
		out.ActionTaken = "wake_lead"
		out.AdviceNote = "System 1 suggested retry_coder but precondition unavailable; waking @lead."

	case "run_review":
		if !sess.hasReviewerRan() && reviewerRole != "" && remDel > 0 {
			delRes, derr := e.ExecuteSupervisorDelegate(ctx, parentSE, SupervisorDelegateRequest{
				Tasks: []SupervisorDelegateTask{{
					Role: reviewerRole,
					Task: "System 1 Fast Review: Adversarially verify the latest implementation/artifact and flag any gaps or unverified claims.\n\nLatest Output:\n" + lastStepSummary,
				}},
			})
			if derr == nil && len(delRes.Results) > 0 {
				if len(delRes.PendingSteers) > 0 {
					sess.requeueSteers(delRes.PendingSteers)
				}
				r := delRes.Results[0]
				out.Failed = r.Status != domain.StageSucceeded
				out.Summary = firstNonEmpty(r.Summary, r.Error)
				out.AdviceNote = fmt.Sprintf("System 1 fast-routed adversarial check to @%s (status=%s).", reviewerRole, r.Status)
				return out, true
			}
		}
		out.ActionTaken = "wake_lead"
		out.AdviceNote = "System 1 suggested run_review; waking @lead."

	case "ready_synthesize":
		_, hasTargetArt := artifacts[stage.ProducesArtifact]
		canAutoSynthesize := strings.TrimSpace(lastStepSummary) != "" &&
			(strings.TrimSpace(stage.ProducesArtifact) == "" || hasTargetArt)
		if canAutoSynthesize {
			content := artifacts[stage.ProducesArtifact]
			if content == "" {
				content = lastStepSummary
			}
			synRes, serr := e.ExecuteSupervisorSynthesize(ctx, parentSE, SupervisorSynthesizeRequest{
				Summary:     compactOneLine(lastStepSummary, 240),
				ArtifactKey: stage.ProducesArtifact,
				ContentMD:   content,
				HITL:        stage.AutoHITLOnSynthesize,
			})
			if serr == nil && synRes.Synthesized {
				out.Synthesized = true
				out.Summary = synRes.Summary
				out.AdviceNote = "System 1 verified readiness and finalized synthesis for HITL."
				return out, true
			}
			if synRes.AuditFlagged {
				out.ActionTaken = "wake_lead"
				out.AdviceNote = "System 1 Pre-HITL Audit flagged gaps: " + synRes.AuditFeedback
				return out, true
			}
		}
		out.ActionTaken = "wake_lead"
		out.AdviceNote = fmt.Sprintf("System 1 (%s @ %.0f%%) reports ready_synthesize; waking @lead to write final synthesis.", evalResp.Provider, evalResp.MinConfidence*100)
	default:
		out.ActionTaken = "wake_lead"
		out.AdviceNote = fmt.Sprintf("System 1 (%s @ %.0f%%) routed to @lead (`%s`).", evalResp.Provider, evalResp.MinConfidence*100, evalResp.ChosenRoute)
	}
	return out, true
}

func (e *Engine) runSupervisorPreHITLAudit(
	ctx context.Context,
	st *execState,
	sess *supervisorSession,
	stage playbook.Stage,
	parentSE domain.StageExecution,
	req SupervisorSynthesizeRequest,
) (flagged bool, feedback string) {
	enabled, cfg, primary, fallback := e.resolveSupervisorRouter(stage)
	if !enabled || !cfg.UsePreHITLAudit() {
		return false, ""
	}
	if sess.markPreHITLAuditDoneOnce() {
		return false, ""
	}

	room := st.getRoom()
	var sb strings.Builder
	fmt.Fprintf(&sb, "Mission Prompt:\n%s\n\n", compactOneLine(firstNonEmpty(st.triggerPrompt, stage.Prompt, room.Title), 1200))
	fmt.Fprintf(&sb, "Proposed Synthesis Summary:\n%s\n\n", req.Summary)
	if strings.TrimSpace(req.ContentMD) != "" {
		fmt.Fprintf(&sb, "Proposed Artifact Content:\n%s\n\n", req.ContentMD)
	}
	if hist := sess.historySnapshot(); len(hist) > 0 {
		sb.WriteString("Observed Supervisor Activity:\n")
		for _, h := range hist {
			fmt.Fprintf(&sb, "- %s\n", h)
		}
		sb.WriteString("\n")
	}
	if len(st.evidence) > 0 {
		sb.WriteString("Room Evidence Items:\n")
		for _, ev := range st.evidence {
			fmt.Fprintf(&sb, "- [%s] %s: %s\n", ev.EvKey, ev.Title, compactOneLine(ev.ContentText, 400))
		}
		sb.WriteString("\n")
	}
	if room.WorkspaceMode == domain.WorkspaceGitWorktree {
		if diffStr, derr := GitDiffSummary(ctx, room); derr == nil && strings.TrimSpace(diffStr) != "" {
			fmt.Fprintf(&sb, "Git Worktree Diff:\n%s\n", diffStr)
		}
	}

	minConf := cfg.EffectiveMinConfidence()
	questions := []playbook.DecisionQuestion{
		{
			ID:     "has_unverified_claim",
			Kind:   "noul",
			Prompt: "Does the synthesis state unverified claims, missing test confirmations, or broken citations outside observed evidence?",
		},
		{
			ID:     "meets_requirements",
			Kind:   "noul",
			Prompt: "Does the synthesized output fulfill all explicit mission requirements and human steer instructions?",
		},
	}
	routes := []playbook.DecisionRoute{
		{
			When: fmt.Sprintf("(has_unverified_claim >= %.2f || meets_requirements < %.2f) && min_confidence >= %.2f", minConf, minConf, minConf),
			Goto: "flag_review",
		},
		{Default: "approve_hitl"},
	}

	evalResp, ok := e.evalSupervisorSystem1(
		ctx, st, sess, parentSE,
		"pre_hitl_audit", primary, fallback,
		sb.String(), questions, routes, cfg.AllowLongCtx262,
	)
	if !ok {
		return false, ""
	}

	if strings.EqualFold(strings.TrimSpace(evalResp.ChosenRoute), "flag_review") && evalResp.MinConfidence >= minConf {
		feedback = fmt.Sprintf(
			"System 1 Pre-HITL Audit (%s @ %.0f%% conf) flagged potential unverified claims or incomplete requirements. Please verify citations/tests or clarify gaps before re-calling synthesize.",
			evalResp.Provider, evalResp.MinConfidence*100,
		)
		artKey := firstNonEmpty(strings.TrimSpace(req.ArtifactKey), stage.ProducesArtifact, "synthesis")
		finding := domain.DebateFinding{
			RoomID:          room.ID,
			RunID:           st.run.ID,
			ArtifactKey:     artKey,
			ArtifactVersion: 1,
			RaisedByRole:    evalResp.Provider,
			TargetRole:      stage.LeadRole,
			Severity:        domain.SeverityRisk,
			Title:           "System 1 Pre-HITL Audit Flagged Unverified Claims / Gap",
			CritiqueMD:      feedback,
			Status:          domain.FindingOpen,
		}
		if e.store != nil && e.store.AddFinding(context.Background(), &finding) == nil {
			e.emitEvent(domain.SSEEvent{
				Type:    "debate.updated",
				RoomID:  room.ID,
				Payload: finding,
			})
		}
		sess.recordHistory("[system1:pre_hitl_audit FLAGGED] " + feedback)
		return true, feedback
	}

	sess.recordHistory(fmt.Sprintf("[system1:pre_hitl_audit PASS] conf=%.2f (%s)", evalResp.MinConfidence, evalResp.Provider))
	return false, ""
}
