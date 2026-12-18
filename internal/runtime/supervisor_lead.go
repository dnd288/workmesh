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

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/executor"
	"workmesh/internal/playbook"
)

const (
	nativeLeadMaxReadLines = 250
	nativeLeadMaxReadBytes = 16 * 1024
)

var nativeLeadPreferredAPIProfiles = []string{
	"deepseek_api",
	"openai_api",
	"anthropic_api",
	"openrouter_api",
}

func resolveLeadProfileAPIKey(cfg *config.Config, prof config.ProfileConfig) string {
	if envName := strings.TrimSpace(prof.APIKeyEnv); envName != "" {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v
		}
	}
	if cfg == nil {
		return ""
	}
	switch strings.TrimSpace(prof.APIKeyEnv) {
	case "DEEPSEEK_API_KEY":
		return strings.TrimSpace(cfg.DeepSeekAPIKey)
	case "GEMINI_API_KEY", "GOOGLE_API_KEY":
		return strings.TrimSpace(cfg.GeminiAPIKey)
	case "OPENAI_API_KEY":
		return strings.TrimSpace(cfg.OpenAIAPIKey)
	case "ANTHROPIC_API_KEY":
		return strings.TrimSpace(cfg.AnthropicAPIKey)
	case "OPENROUTER_API_KEY":
		return strings.TrimSpace(cfg.OpenRouterAPIKey)
	case "CUSTOM_OPENAI_API_KEY":
		return strings.TrimSpace(cfg.CustomOpenAIAPIKey)
	default:
		return ""
	}
}

func isNativeAPIProfileReady(cfg *config.Config, prof config.ProfileConfig) (string, bool) {
	if !strings.EqualFold(strings.TrimSpace(prof.Executor), "api") {
		return "", false
	}
	if strings.TrimSpace(prof.BaseURL) == "" {
		return "", false
	}
	if key := resolveLeadProfileAPIKey(cfg, prof); key != "" {
		return key, true
	}
	baseLow := strings.ToLower(strings.TrimSpace(prof.BaseURL))
	if strings.TrimSpace(prof.APIKeyEnv) == "" && (strings.Contains(baseLow, "127.0.0.1") || strings.Contains(baseLow, "localhost")) {
		return "", true
	}
	return "", false
}

// resolveNativeLeadProfile decides whether @lead runs via Native Go Lead Harness (direct streaming API tool-loop)
// or falls back to the existing CLI turn loop.
func resolveNativeLeadProfile(
	cfg *config.Config,
	stage playbook.Stage,
	leadRole playbook.Role,
) (profileID string, prof config.ProfileConfig, apiKey string, ok bool) {
	mode := strings.ToLower(strings.TrimSpace(stage.LeadHarness))
	if mode == "cli" || cfg == nil {
		return "", config.ProfileConfig{}, "", false
	}

	profiles := cfg.RuntimeProfiles.Profiles
	if len(profiles) == 0 {
		return "", config.ProfileConfig{}, "", false
	}

	// 1. Direct match when leadRole.Profile is already an "api" runner.
	if rpID := strings.TrimSpace(leadRole.Profile); rpID != "" {
		if rp, exists := profiles[rpID]; exists {
			if key, ready := isNativeAPIProfileReady(cfg, rp); ready {
				if m := strings.TrimSpace(leadRole.Model); m != "" {
					rp.Model = m
				}
				return rpID, rp, key, true
			}
		}
	}

	// 2. When stage explicitly requests native_go, select the best configured & ready API profile cleanly
	// without leaking an incompatible CLI model name (such as agy's gemini-pro-orchestrator-neon).
	if mode == "native_go" {
		seen := make(map[string]bool)
		for _, prefID := range nativeLeadPreferredAPIProfiles {
			seen[prefID] = true
			if p, exists := profiles[prefID]; exists {
				if key, ready := isNativeAPIProfileReady(cfg, p); ready {
					return prefID, p, key, true
				}
			}
		}
		var extras []string
		for id := range profiles {
			if !seen[id] {
				extras = append(extras, id)
			}
		}
		sort.Strings(extras)
		for _, id := range extras {
			p := profiles[id]
			if key, ready := isNativeAPIProfileReady(cfg, p); ready {
				return id, p, key, true
			}
		}
	}

	return "", config.ProfileConfig{}, "", false
}

func buildNativeLeadTools(allowedWorkers []string, producesArtifact string) []executor.LeadToolSpec {
	workerHint := strings.Join(allowedWorkers, ", ")
	if workerHint == "" {
		workerHint = "configured allowed workers"
	}
	artHint := firstNonEmpty(producesArtifact, "solution_report")

	return []executor.LeadToolSpec{
		{
			Name:        "delegate",
			Description: "Delegate one or more focused subtasks (running in parallel if multiple) to specialist workers (" + workerHint + ").",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tasks": map[string]any{
						"type":        "array",
						"description": "Parallel worker tasks to execute.",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"role":              map[string]any{"type": "string", "description": "Allowed worker role ID (e.g. coder, architect, reviewer)."},
								"task":              map[string]any{"type": "string", "description": "Specific, self-contained task instruction for the worker."},
								"produces_artifact": map[string]any{"type": "string", "description": "Optional artifact key for worker output."},
							},
							"required": []string{"role", "task"},
						},
					},
					"role":              map[string]any{"type": "string", "description": "Single-task shorthand: target role ID."},
					"task":              map[string]any{"type": "string", "description": "Single-task shorthand: task instruction."},
					"produces_artifact": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "run_gate",
			Description: "Run a fast 0-token System 0 shell verification command (tests, build, lint, validator) inside the room workspace.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"cmd":         map[string]any{"type": "string", "description": "Shell command to run (e.g. 'go test ./...' or 'dotnet test')."},
					"timeout_sec": map[string]any{"type": "integer", "description": "Optional command timeout in seconds (default 180)."},
				},
				"required": []string{"cmd"},
			},
		},
		{
			Name:        "read_evidence",
			Description: "List attached room [ev:...] evidence items or read the raw content of a specific evidence item.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"ev_key": map[string]any{"type": "string", "description": "Optional evidence key (e.g. 'ev:manual_brief'). Omit to list all available evidence items."},
				},
			},
		},
		{
			Name:        "read_file",
			Description: "Safely inspect a file or directory inside the room repository/worktree workspace (sandboxed; capped at 250 lines).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":       map[string]any{"type": "string", "description": "Relative path from workspace root (e.g. 'go.mod' or 'internal/server/sse.go')."},
					"start_line": map[string]any{"type": "integer", "description": "1-based start line (default 1)."},
					"end_line":   map[string]any{"type": "integer", "description": "1-based end line (capped to start_line + 249)."},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "synthesize",
			Description: "Finalize the supervisor stage cleanly, publish the synthesized summary + optional Markdown artifact (" + artHint + "), and trigger System 1 Pre-HITL Audit / HITL gate.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"summary":      map[string]any{"type": "string", "description": "Concise final synthesis summary citing verified [ev:...] keys or tool outputs."},
					"artifact_key": map[string]any{"type": "string", "description": "Target artifact key (defaults to " + artHint + ")."},
					"title":        map[string]any{"type": "string", "description": "Optional artifact title."},
					"content_md":   map[string]any{"type": "string", "description": "Full Markdown report content for HITL review/export."},
					"hitl":         map[string]any{"type": "boolean", "description": "Whether to escalate for human HITL approval (default true)."},
				},
				"required": []string{"summary"},
			},
		},
	}
}

func readSandboxedWorkspaceFile(room domain.Room, relPath string, startLine, endLine int) (string, error) {
	root := strings.TrimSpace(firstNonEmpty(room.WorktreePath, room.RepoPath))
	if root == "" {
		return "", fmt.Errorf("no workspace or repository directory attached to this room")
	}
	cleanRel := strings.TrimSpace(relPath)
	if cleanRel == "" {
		cleanRel = "."
	}
	if filepath.IsAbs(cleanRel) {
		return "", fmt.Errorf("path must be relative to workspace root: %q", relPath)
	}

	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		rootReal, err = filepath.Abs(root)
		if err != nil {
			return "", fmt.Errorf("resolve workspace root: %w", err)
		}
	}

	joined := filepath.Join(rootReal, filepath.Clean(cleanRel))
	relCheck, err := filepath.Rel(rootReal, joined)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes workspace root: %q", relPath)
	}

	targetReal, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", fmt.Errorf("stat %q: %w", relPath, err)
	}
	realRel, err := filepath.Rel(rootReal, targetReal)
	if err != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("symlink path escapes workspace root: %q", relPath)
	}

	info, err := os.Stat(targetReal)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		entries, derr := os.ReadDir(targetReal)
		if derr != nil {
			return "", derr
		}
		var out []string
		for i, ent := range entries {
			if i >= 80 {
				out = append(out, fmt.Sprintf("... (+%d more entries)", len(entries)-80))
				break
			}
			suffix := ""
			if ent.IsDir() {
				suffix = "/"
			}
			out = append(out, ent.Name()+suffix)
		}
		return fmt.Sprintf("Directory %s:\n%s", cleanRel, strings.Join(out, "\n")), nil
	}

	raw, err := os.ReadFile(targetReal)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine < startLine {
		endLine = startLine + nativeLeadMaxReadLines - 1
	}
	if endLine-startLine+1 > nativeLeadMaxReadLines {
		endLine = startLine + nativeLeadMaxReadLines - 1
	}
	if startLine > len(lines) {
		return fmt.Sprintf("File %s has %d line(s) (requested start_line=%d).", cleanRel, len(lines), startLine), nil
	}
	if endLine > len(lines) {
		endLine = len(lines)
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "File: %s (lines %d-%d of %d)\n", cleanRel, startLine, endLine, len(lines))
	for ln := startLine; ln <= endLine; ln++ {
		lineText := lines[ln-1]
		if sb.Len()+len(lineText)+16 > nativeLeadMaxReadBytes {
			sb.WriteString("... [truncated at 16KB limit]\n")
			break
		}
		fmt.Fprintf(&sb, "%d: %s\n", ln, lineText)
	}
	return sb.String(), nil
}

func (e *Engine) handleReadEvidenceTool(st *execState, rawArgs string) (string, error) {
	var args struct {
		EvKey      string `json:"ev_key"`
		EvKeyCamel string `json:"evKey"`
	}
	_ = json.Unmarshal([]byte(rawArgs), &args)
	target := strings.TrimSpace(firstNonEmpty(args.EvKey, args.EvKeyCamel))

	if target == "" {
		type evSummary struct {
			EvKey      string `json:"evKey"`
			Title      string `json:"title"`
			SourceKind string `json:"sourceKind"`
			Chars      int    `json:"chars"`
		}
		items := make([]evSummary, 0, len(st.evidence))
		for _, ev := range st.evidence {
			items = append(items, evSummary{
				EvKey:      ev.EvKey,
				Title:      ev.Title,
				SourceKind: ev.SourceKind,
				Chars:      len(ev.ContentText),
			})
		}
		b, _ := json.Marshal(map[string]any{"count": len(items), "items": items})
		return string(b), nil
	}

	norm := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(target, "["), "ev:"))
	norm = strings.TrimSuffix(norm, "]")
	for _, ev := range st.evidence {
		evNorm := strings.ToLower(strings.TrimPrefix(ev.EvKey, "ev:"))
		if strings.EqualFold(ev.EvKey, target) || evNorm == norm {
			txt := ev.ContentText
			if len(txt) > nativeLeadMaxReadBytes {
				txt = txt[:nativeLeadMaxReadBytes] + "\n... [truncated at 16KB]"
			}
			b, _ := json.Marshal(map[string]any{
				"evKey":      ev.EvKey,
				"title":      ev.Title,
				"sourceKind": ev.SourceKind,
				"content":    txt,
			})
			return string(b), nil
		}
	}
	return "", fmt.Errorf("evidence key %q not found in room", target)
}

func (e *Engine) buildNativeLeadPrompts(
	ctx context.Context,
	st *execState,
	sess *supervisorSession,
	stage playbook.Stage,
	leadRole playbook.Role,
	triageNote string,
) (sysPrompt string, userPrompt string) {
	cfg := e.snapshotConfig()
	agentsDir := ""
	skillsDir := ""
	if cfg != nil {
		agentsDir = strings.TrimSpace(cfg.AgentsDir)
		skillsDir = strings.TrimSpace(cfg.SkillsDir)
	}
	persona := playbook.LoadRolePersona(agentsDir, st.playbook.ID, stage.LeadRole, leadRole)
	mergedSlugs := append([]string(nil), leadRole.Skills...)
	mergedSlugs = append(mergedSlugs, persona.LocalSkills...)
	inlineSkills := loadInlineSkillsMap(persona.SkillsDir, skillsDir, mergedSlugs)

	var sys strings.Builder
	sys.WriteString("You are the Bounded Tech Lead Orchestrator operating via native Workmesh tool calls.\n")
	sys.WriteString("Follow the Citation & Anti-Hallucination Discipline: cite ONLY verified [ev:...] keys or observed file/tool output.\n\n")
	if strings.TrimSpace(persona.SoulMD) != "" {
		sys.WriteString("## Role Persona (SOUL.md)\n")
		sys.WriteString(strings.TrimSpace(persona.SoulMD))
		sys.WriteString("\n\n")
	}
	if strings.TrimSpace(persona.MemoryMD) != "" {
		sys.WriteString("## Role Memory (MEMORY.md)\n")
		sys.WriteString(strings.TrimSpace(persona.MemoryMD))
		sys.WriteString("\n\n")
	}
	for slug, body := range inlineSkills {
		fmt.Fprintf(&sys, "## Skill (%s)\n%s\n\n", slug, compactOneLine(body, 2200))
	}

	var workers []string
	for w := range sess.allowedWorkers {
		workers = append(workers, w)
	}
	sort.Strings(workers)
	sys.WriteString("## Available Specialist Workers\n")
	for _, wID := range workers {
		r := st.playbook.Roles[wID]
		skillsStr := "none"
		if len(r.Skills) > 0 {
			skillsStr = strings.Join(r.Skills, ", ")
		}
		fmt.Fprintf(&sys, "- `%s` (%s · %s · profile: %s · skills: %s)\n",
			wID, firstNonEmpty(r.Label, wID), firstNonEmpty(r.Mention, "@"+wID), r.Profile, skillsStr)
	}
	_, _, usedDel, maxDel, _ := sess.snapshotBudget()
	fmt.Fprintf(&sys, "\nOrchestration Budget: max_parallel=%d, remaining_delegations=%d/%d.\n",
		sess.maxParallel, maxDel-usedDel, maxDel)
	sys.WriteString("Use `delegate`, `run_gate`, `read_evidence`, `read_file`, and call `synthesize` cleanly when done.\n")

	var usr strings.Builder
	vars := st.snapshotTemplateVars()
	mission := strings.TrimSpace(RenderTemplate(stage.Prompt, vars))
	if tp := strings.TrimSpace(st.triggerPrompt); tp != "" && !strings.Contains(mission, tp) {
		mission += "\n\nTrigger Instruction:\n" + tp
	}
	room := st.getRoom()
	fmt.Fprintf(&usr, "## War-Room: %s (%s)\n\n### Mission\n%s\n\n", room.Title, room.WorkspaceMode, mission)

	if isOrchestratorEnabled(cfg, st.playbook) && e.store != nil {
		if scSnap, err := e.store.GetLatestSharedContext(ctx, room.ID); err == nil && scSnap != nil && strings.TrimSpace(scSnap.RenderedMD) != "" {
			fmt.Fprintf(&usr, "### Curated Shared Context\n%s\n\n", scSnap.RenderedMD)
		}
	}
	if len(st.evidence) > 0 {
		usr.WriteString("### Available Evidence Keys (use `read_evidence` to inspect full text)\n")
		for _, ev := range st.evidence {
			fmt.Fprintf(&usr, "- `[%s]` %s (%d chars)\n", ev.EvKey, ev.Title, len(ev.ContentText))
		}
		usr.WriteString("\n")
	}
	if strings.TrimSpace(triageNote) != "" {
		fmt.Fprintf(&usr, "### Prior System 1 Activity\n%s\n\n", triageNote)
	}
	if steers := sess.drainSteers(); len(steers) > 0 {
		usr.WriteString("### LIVE HUMAN STEER INSTRUCTIONS (HIGH PRIORITY)\n")
		for _, s := range steers {
			fmt.Fprintf(&usr, "- %s\n", s)
		}
		usr.WriteString("\n")
	}
	return sys.String(), usr.String()
}

func (e *Engine) executeSupervisorNativeLead(
	ctx context.Context,
	st *execState,
	sess *supervisorSession,
	stage playbook.Stage,
	leadSE domain.StageExecution,
	profileID string,
	prof config.ProfileConfig,
	apiKey string,
	triageNote string,
) (finalText string, ranAnyTool bool, err error) {
	freshRoom := st.getRoom()
	rawToken := domain.NewID("att_tok")
	ea := domain.ExecutionAttempt{
		ID:               domain.NewID("att"),
		StageExecID:      leadSE.ID,
		RunID:            st.run.ID,
		RoomID:           freshRoom.ID,
		AttemptNumber:    1,
		ProfileID:        profileID,
		ExecutorType:     "native_lead",
		ModelName:        prof.Model,
		WorkerID:         "local-native-lead",
		AttemptTokenHash: domain.SHA256Hex(rawToken),
		Status:           domain.AttemptRunning,
		StartedAt:        domain.NowRFC3339(),
	}
	if e.store != nil {
		if cerr := e.store.CreateAttempt(ctx, &ea); cerr != nil {
			return "", false, fmt.Errorf("create native lead attempt: %w", cerr)
		}
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "attempt.started",
		RoomID: freshRoom.ID,
		Payload: map[string]any{
			"attemptId":     ea.ID,
			"stageExecId":   leadSE.ID,
			"runId":         st.run.ID,
			"attemptNumber": 1,
			"profileId":     profileID,
			"executorType":  "native_lead",
			"modelName":     prof.Model,
		},
	})

	sysPrompt, userPrompt := e.buildNativeLeadPrompts(ctx, st, sess, stage, sess.leadRole, triageNote)
	var workers []string
	for w := range sess.allowedWorkers {
		workers = append(workers, w)
	}
	sort.Strings(workers)
	tools := buildNativeLeadTools(workers, stage.ProducesArtifact)

	harness := executor.NewLeadHarness(e.leadHTTPClient)
	maxRounds := sess.maxTurns*2 + 6
	if maxRounds < 10 {
		maxRounds = 10
	}
	if maxRounds > 32 {
		maxRounds = 32
	}

	routerEnabled, routerCfg, _, _ := e.resolveSupervisorRouter(stage)

	sessionTimeout := time.Duration(stage.TimeoutSec) * time.Second
	if sessionTimeout <= 0 {
		sessionTimeout = defaultSupervisorTimeout
	}
	var turnTimeout time.Duration
	if prof.TimeoutSec > 0 {
		turnTimeout = time.Duration(prof.TimeoutSec) * time.Second
	}

	var traceMu sync.Mutex
	roundSpanIDs := make(map[int]string)

	started := time.Now()
	res, runErr := harness.Run(ctx, executor.LeadHarnessRequest{
		ProfileID:    profileID,
		Profile:      prof,
		APIKey:       apiKey,
		SystemPrompt: sysPrompt,
		InitialUser:  userPrompt,
		Tools:        tools,
		MaxRounds:    maxRounds,
		Timeout:      sessionTimeout,
		TurnTimeout:  turnTimeout,
		OnRoundComplete: func(rt executor.LeadRoundTelemetry) {
			if e.tracer == nil {
				return
			}
			spID := domain.NewID("spn")
			traceMu.Lock()
			roundSpanIDs[rt.Round] = spID
			traceMu.Unlock()

			stStr := domain.SpanStatusOK
			errMsg := ""
			if rt.Err != nil {
				stStr = domain.SpanStatusError
				errMsg = rt.Err.Error()
			}
			sysP := ""
			if rt.Round == 1 {
				sysP = sysPrompt
			}
			e.tracer.RecordSpan(ctx, domain.TraceSpan{
				ID:                spID,
				TraceID:           st.run.ID,
				RunID:             st.run.ID,
				RoomID:            freshRoom.ID,
				ParentSpanID:      ea.ID,
				StageExecID:       leadSE.ID,
				AttemptID:         ea.ID,
				SpanKind:          domain.SpanKindLeadRound,
				Name:              fmt.Sprintf("lead.round.%d", rt.Round),
				RoleID:            stage.LeadRole,
				ProfileID:         profileID,
				ExecutorType:      "native_lead",
				ModelName:         firstNonEmpty(rt.ModelName, prof.Model),
				Status:            stStr,
				StartedAt:         rt.StartedAt.UTC().Format(time.RFC3339Nano),
				EndedAt:           rt.EndedAt.UTC().Format(time.RFC3339Nano),
				DurationMs:        rt.DurationMs,
				TTFTMs:            rt.TTFTMs,
				InputTokens:       rt.InputTokens,
				CachedInputTokens: rt.CachedInputTokens,
				OutputTokens:      rt.OutputTokens,
				ReasoningTokens:   rt.ReasoningTokens,
				Attributes: map[string]any{
					"round":            rt.Round,
					"finish_reason":    rt.FinishReason,
					"tool_calls_count": rt.ToolCallsCount,
					"http_status":      rt.HTTPStatus,
				},
				ErrorMessage: errMsg,
			}, &domain.TracePayload{
				SystemPrompt: sysP,
				Prompt:       rt.LatestPrompt,
				Output:       rt.ResponseText,
				HTTPStatus:   rt.HTTPStatus,
				ErrorBody:    firstNonEmpty(rt.ErrorBody, errMsg),
			})
		},
		OnToolComplete: func(tt executor.LeadToolTelemetry) {
			if e.tracer == nil {
				return
			}
			traceMu.Lock()
			parentID := firstNonEmpty(roundSpanIDs[tt.Round], ea.ID)
			traceMu.Unlock()

			stStr := domain.SpanStatusOK
			errMsg := ""
			if tt.Err != nil {
				stStr = domain.SpanStatusError
				errMsg = tt.Err.Error()
			}
			e.tracer.RecordSpan(ctx, domain.TraceSpan{
				TraceID:      st.run.ID,
				RunID:        st.run.ID,
				RoomID:       freshRoom.ID,
				ParentSpanID: parentID,
				StageExecID:  leadSE.ID,
				AttemptID:    ea.ID,
				SpanKind:     domain.SpanKindLeadTool,
				Name:         "lead.tool." + tt.ToolName,
				RoleID:       stage.LeadRole,
				ProfileID:    profileID,
				ExecutorType: "native_lead",
				ModelName:    prof.Model,
				Status:       stStr,
				StartedAt:    tt.StartedAt.UTC().Format(time.RFC3339Nano),
				EndedAt:      tt.EndedAt.UTC().Format(time.RFC3339Nano),
				DurationMs:   tt.DurationMs,
				Attributes: map[string]any{
					"round":     tt.Round,
					"call_id":   tt.CallID,
					"tool_name": tt.ToolName,
				},
				ErrorMessage: errMsg,
			}, &domain.TracePayload{
				ToolArgs:   tt.Args,
				ToolOutput: tt.Output,
				ErrorBody:  errMsg,
			})
		},
		OnDelta: func(delta string) {
			if delta == "" {
				return
			}
			e.emitEvent(domain.SSEEvent{
				Type:   "agent.delta",
				RoomID: freshRoom.ID,
				Payload: map[string]any{
					"delta":       delta,
					"attemptId":   ea.ID,
					"stageExecId": leadSE.ID,
					"runId":       st.run.ID,
					"roleId":      stage.LeadRole,
					"actorSlug":   sess.leadActor.Slug,
					"profileId":   profileID,
					"modelName":   prof.Model,
				},
			})
		},
		DrainSteers: sess.drainSteers,
		ShouldStop: func() bool {
			if st.activeState != nil && st.activeState.finishing.Load() {
				return true
			}
			done, _, _ := sess.isSynthesized()
			return done
		},
		OnTool: func(toolCtx context.Context, call executor.LeadToolCall) (string, bool, error) {
			switch strings.ToLower(strings.TrimSpace(call.Name)) {
			case "delegate":
				var args struct {
					Tasks             []SupervisorDelegateTask `json:"tasks"`
					Role              string                   `json:"role"`
					Task              string                   `json:"task"`
					ProducesArtifact  string                   `json:"producesArtifact"`
					ProducesArtSnake  string                   `json:"produces_artifact"`
				}
				if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
					return "", false, fmt.Errorf("invalid delegate args: %w", err)
				}
				// Also support snake_case produces_artifact on array items.
				if strings.Contains(call.Arguments, "produces_artifact") && len(args.Tasks) > 0 {
					var rawItems struct {
						Tasks []struct {
							ProducesArtifactSnake string `json:"produces_artifact"`
						} `json:"tasks"`
					}
					if json.Unmarshal([]byte(call.Arguments), &rawItems) == nil {
						for i := range args.Tasks {
							if i < len(rawItems.Tasks) && args.Tasks[i].ProducesArtifact == "" {
								args.Tasks[i].ProducesArtifact = rawItems.Tasks[i].ProducesArtifactSnake
							}
						}
					}
				}
				tasks := args.Tasks
				if len(tasks) == 0 && strings.TrimSpace(args.Role) != "" && strings.TrimSpace(args.Task) != "" {
					tasks = []SupervisorDelegateTask{{
						Role:             args.Role,
						Task:             args.Task,
						ProducesArtifact: firstNonEmpty(args.ProducesArtifact, args.ProducesArtSnake),
					}}
				}
				delRes, derr := e.ExecuteSupervisorDelegate(toolCtx, leadSE, SupervisorDelegateRequest{Tasks: tasks})
				if derr != nil {
					return "", false, derr
				}
				outMap := map[string]any{
					"results":              delRes.Results,
					"remainingDelegations": delRes.RemainingDelegations,
					"pendingSteers":        delRes.PendingSteers,
				}
				if routerEnabled && routerCfg.UsePostStepRoute() {
					var anyFailed bool
					var sumParts []string
					for _, r := range delRes.Results {
						if r.Status != domain.StageSucceeded {
							anyFailed = true
						}
						sumParts = append(sumParts, fmt.Sprintf("@%s (%s): %s", r.Role, r.Status, compactOneLine(firstNonEmpty(r.Summary, r.Error), 500)))
					}
					if anyFailed {
						outMap["system1_advisory"] = "One or more worker tasks failed; inspect errors or call delegate/run_gate to resolve."
					} else if len(sumParts) > 0 {
						outMap["system1_advisory"] = "Workers completed cleanly; run verification gate (`run_gate`) or `synthesize`."
					}
				}
				b, _ := json.Marshal(outMap)
				return string(b), false, nil

			case "run_gate", "run-gate":
				var args struct {
					Cmd        string `json:"cmd"`
					TimeoutSec int    `json:"timeoutSec"`
					TimeoutSn  int    `json:"timeout_sec"`
				}
				if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
					return "", false, fmt.Errorf("invalid run_gate args: %w", err)
				}
				tSec := args.TimeoutSec
				if tSec <= 0 {
					tSec = args.TimeoutSn
				}
				gateRes, gerr := e.ExecuteSupervisorGate(toolCtx, leadSE, SupervisorGateRequest{
					Cmd:        args.Cmd,
					TimeoutSec: tSec,
				})
				if gerr != nil {
					return "", false, gerr
				}
				outMap := map[string]any{
					"stageExecId":          gateRes.StageExecID,
					"cmd":                  gateRes.Cmd,
					"passed":               gateRes.Passed,
					"exitCode":             gateRes.ExitCode,
					"durationMs":           gateRes.DurationMs,
					"stdoutTail":           gateRes.StdoutTail,
					"stderrTail":           gateRes.StderrTail,
					"remainingDelegations": gateRes.RemainingDelegations,
					"pendingSteers":        gateRes.PendingSteers,
				}
				if !gateRes.Passed && routerEnabled && routerCfg.UsePostStepRoute() {
					_, cfg, primary, fallback := e.resolveSupervisorRouter(stage)
					if primary != nil {
						questions := []playbook.DecisionQuestion{
							{
								ID:     "failure_cause",
								Kind:   "choice",
								Prompt: "Classify this System 0 command gate failure cause:",
								Options: map[string]string{
									"code_bug": "Localized code/syntax/test assertion failure fixable by coder",
									"spec_gap": "Requirement mismatch, missing dependency, or environment/architecture gap",
								},
							},
						}
						routes := []playbook.DecisionRoute{
							{When: "failure_cause == 'code_bug'", Goto: "retry_coder"},
							{Default: "replan"},
						}
						if evalResp, ok := e.evalSupervisorSystem1(
							toolCtx, st, sess, leadSE, "gate_failure_advisory", primary, fallback,
							fmt.Sprintf("Command: %s\nExit: %d\nStderr:\n%s\nStdout:\n%s", gateRes.Cmd, gateRes.ExitCode, gateRes.StderrTail, gateRes.StdoutTail),
							questions, routes, cfg.AllowLongCtx262,
						); ok {
							outMap["system1_advisory"] = fmt.Sprintf("System 1 (%s @ %.0f%%): route=%s", evalResp.Provider, evalResp.MinConfidence*100, evalResp.ChosenRoute)
						}
					}
				}
				b, _ := json.Marshal(outMap)
				return string(b), false, nil

			case "read_evidence":
				evJSON, eerr := e.handleReadEvidenceTool(st, call.Arguments)
				return evJSON, false, eerr

			case "read_file":
				var args struct {
					Path       string `json:"path"`
					StartLine  int    `json:"startLine"`
					StartSnake int    `json:"start_line"`
					EndLine    int    `json:"endLine"`
					EndSnake   int    `json:"end_line"`
				}
				if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
					return "", false, fmt.Errorf("invalid read_file args: %w", err)
				}
				sLn := args.StartLine
				if sLn <= 0 {
					sLn = args.StartSnake
				}
				eLn := args.EndLine
				if eLn <= 0 {
					eLn = args.EndSnake
				}
				curRoom := st.getRoom()
				content, rerr := readSandboxedWorkspaceFile(curRoom, args.Path, sLn, eLn)
				if rerr != nil {
					return "", false, rerr
				}
				return content, false, nil

			case "synthesize":
				var args struct {
					Summary     string `json:"summary"`
					ArtifactKey string `json:"artifactKey"`
					ArtSnake    string `json:"artifact_key"`
					Title       string `json:"title"`
					ContentMD   string `json:"contentMd"`
					ContentSn   string `json:"content_md"`
					HITL        *bool  `json:"hitl"`
				}
				if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
					return "", false, fmt.Errorf("invalid synthesize args: %w", err)
				}
				hitl := stage.AutoHITLOnSynthesize
				if args.HITL != nil {
					hitl = *args.HITL
				}
				synRes, serr := e.ExecuteSupervisorSynthesize(toolCtx, leadSE, SupervisorSynthesizeRequest{
					Summary:     firstNonEmpty(args.Summary, "Tech Lead synthesized stage results."),
					ArtifactKey: firstNonEmpty(args.ArtifactKey, args.ArtSnake, stage.ProducesArtifact),
					Title:       args.Title,
					ContentMD:   firstNonEmpty(args.ContentMD, args.ContentSn),
					HITL:        hitl,
				})
				if serr != nil {
					return "", false, serr
				}
				b, _ := json.Marshal(synRes)
				return string(b), synRes.Synthesized, nil

			default:
				return "", false, fmt.Errorf("unknown native lead tool %q", call.Name)
			}
		},
	})

	durMs := res.DurationMs
	if durMs <= 0 {
		durMs = time.Since(started).Milliseconds()
	}
	if res.ModelName != "" {
		ea.ModelName = res.ModelName
	}
	ea.DurationMs = durMs
	ea.InputTokens = res.InputTokens
	ea.OutputTokens = res.OutputTokens
	ea.CostUSD = res.CostUSD
	ea.RawOutputText = res.FinalText
	ea.FinishedAt = domain.NowRFC3339()

	if runErr != nil {
		code := 1
		ea.ExitCode = &code
		ea.Status = domain.AttemptFailed
		ea.ErrorMessage = runErr.Error()
		if e.tracer != nil {
			e.tracer.RecordSpan(ctx, domain.TraceSpan{
				ID:                ea.ID,
				TraceID:           st.run.ID,
				RunID:             st.run.ID,
				RoomID:            freshRoom.ID,
				ParentSpanID:      leadSE.ID,
				StageExecID:       leadSE.ID,
				AttemptID:         ea.ID,
				SpanKind:          domain.SpanKindAttempt,
				Name:              "attempt." + profileID,
				RoleID:            stage.LeadRole,
				ProfileID:         profileID,
				ExecutorType:      "native_lead",
				ModelName:         ea.ModelName,
				Status:            domain.SpanStatusError,
				StartedAt:         ea.StartedAt,
				EndedAt:           ea.FinishedAt,
				DurationMs:        ea.DurationMs,
				TTFTMs:            res.FirstRoundTTFTMs,
				InputTokens:       ea.InputTokens,
				CachedInputTokens: res.CachedInputTokens,
				OutputTokens:      ea.OutputTokens,
				ReasoningTokens:   res.ReasoningTokens,
				CostUSD:           ea.CostUSD,
				ErrorMessage:      ea.ErrorMessage,
			}, &domain.TracePayload{
				SystemPrompt: sysPrompt,
				Prompt:       userPrompt,
				Output:       res.FinalText,
				ErrorBody:    ea.ErrorMessage,
			})
		}
		if e.store != nil {
			_ = e.store.FinishAttempt(context.Background(), &ea)
		}
		e.emitEvent(domain.SSEEvent{
			Type:   "attempt.finished",
			RoomID: freshRoom.ID,
			Payload: map[string]any{
				"attemptId":    ea.ID,
				"stageExecId":  leadSE.ID,
				"status":       ea.Status,
				"executorType": "native_lead",
				"error":        ea.ErrorMessage,
			},
		})
		return res.FinalText, res.ToolCallsCount > 0, runErr
	}

	code := 0
	ea.ExitCode = &code
	ea.Status = domain.AttemptSucceeded
	if e.tracer != nil {
		e.tracer.RecordSpan(ctx, domain.TraceSpan{
			ID:                ea.ID,
			TraceID:           st.run.ID,
			RunID:             st.run.ID,
			RoomID:            freshRoom.ID,
			ParentSpanID:      leadSE.ID,
			StageExecID:       leadSE.ID,
			AttemptID:         ea.ID,
			SpanKind:          domain.SpanKindAttempt,
			Name:              "attempt." + profileID,
			RoleID:            stage.LeadRole,
			ProfileID:         profileID,
			ExecutorType:      "native_lead",
			ModelName:         ea.ModelName,
			Status:            domain.SpanStatusOK,
			StartedAt:         ea.StartedAt,
			EndedAt:           ea.FinishedAt,
			DurationMs:        ea.DurationMs,
			TTFTMs:            res.FirstRoundTTFTMs,
			InputTokens:       ea.InputTokens,
			CachedInputTokens: res.CachedInputTokens,
			OutputTokens:      ea.OutputTokens,
			ReasoningTokens:   res.ReasoningTokens,
			CostUSD:           ea.CostUSD,
			Attributes: map[string]any{
				"rounds":           res.Rounds,
				"tool_calls_count": res.ToolCallsCount,
			},
		}, &domain.TracePayload{
			SystemPrompt: sysPrompt,
			Prompt:       userPrompt,
			Output:       res.FinalText,
		})
	}
	if e.store != nil {
		_ = e.store.FinishAttempt(context.Background(), &ea)
	}
	e.emitEvent(domain.SSEEvent{
		Type:   "attempt.finished",
		RoomID: freshRoom.ID,
		Payload: map[string]any{
			"attemptId":    ea.ID,
			"stageExecId":  leadSE.ID,
			"status":       ea.Status,
			"executorType": "native_lead",
			"modelName":    ea.ModelName,
			"durationMs":   ea.DurationMs,
		},
	})

	return res.FinalText, res.ToolCallsCount > 0, nil
}
