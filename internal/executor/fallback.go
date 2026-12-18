package executor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
	"workmesh/internal/store"
	"workmesh/internal/telemetry"
)

var defaultRetrySignals = []string{
	"429",
	"rate limit",
	"rate_limit",
	"quota",
	"too many requests",
	"5-hour",
	"weekly limit",
	"timeout",
}

// ChainRequest describes a stage/role execution across primary + fallback profiles.
type ChainRequest struct {
	Room                 domain.Room
	RunID                string
	StageExecID          string
	StageID              string
	RoleID               string
	RoleLabel            string
	RoleSoul             string
	RoleMemory           string
	Skills               []string
	RoleLocalSkillsDir   string
	InlineSkills         map[string]string
	SharedContextMD      string
	ProfileID            string
	ModelOverride        string
	Prompt               string
	SystemPrompt         string
	OutputSchema         string
	ChangeID             string
	RepoURL              string
	ForceIsolatedGitMeta bool
	Evidence             []domain.EvidenceItem
	Inputs               map[string]string
	ExtraContext         map[string]any
	WorkerID             string
	ServerURL            string
	Timeout              time.Duration
	Env                  map[string]string
	OnDelta              func(delta string)
	OnEvent              func(domain.SSEEvent)
}

// ChainResult captures the winning attempt (or final failure) and full attempt lineage.
type ChainResult struct {
	Attempt        domain.ExecutionAttempt
	AttemptID      string
	AttemptToken   string
	ProfileID      string
	Result         ExecutionResult
	Workspace      PreparedWorkspace
	AttemptHistory []domain.ExecutionAttempt
}

// FallbackChain orchestrates workspace prep, attempt token issuance, SQLite attempt persistence,
// OTLP span export, SSE fallback notifications, and automatic profile fallback.
type FallbackChain struct {
	cfgMu     sync.RWMutex
	cfg       *config.Config
	store     *store.Store
	wsMgr     *WorkspaceManager
	otlp      *telemetry.Client
	tracer    *telemetry.Tracer
	executors map[string]RoleExecutor
	serverURL string
	onEvent   func(domain.SSEEvent)
}

// UpdateConfig hot-reloads the config snapshot used by subsequent attempts.
func (fc *FallbackChain) UpdateConfig(cfg *config.Config) {
	if fc == nil || cfg == nil {
		return
	}
	fc.cfgMu.Lock()
	fc.cfg = cfg
	fc.cfgMu.Unlock()
}

func (fc *FallbackChain) snapshotConfig() *config.Config {
	if fc == nil {
		return nil
	}
	fc.cfgMu.RLock()
	defer fc.cfgMu.RUnlock()
	return fc.cfg
}

// NewFallbackChain builds a FallbackChain wired with all 7 CLI drivers + DirectApiExecutor.
func NewFallbackChain(cfg *config.Config, st *store.Store, wsMgr *WorkspaceManager, otlp *telemetry.Client) *FallbackChain {
	selfBin := ""
	if cfg != nil {
		selfBin = cfg.SelfBinPath
	}
	execs := NewAllCLIExecutors(selfBin)
	apiExec := NewDirectApiExecutor(nil)
	execs[apiExec.Type()] = apiExec

	return &FallbackChain{
		cfg:       cfg,
		store:     st,
		wsMgr:     wsMgr,
		otlp:      otlp,
		executors: execs,
	}
}

// RegisterExecutor overrides or registers a RoleExecutor by its Type() (primarily for tests/mocks).
func (fc *FallbackChain) RegisterExecutor(exec RoleExecutor) {
	if exec == nil {
		return
	}
	if fc.executors == nil {
		fc.executors = make(map[string]RoleExecutor)
	}
	fc.executors[strings.ToLower(strings.TrimSpace(exec.Type()))] = exec
}

// SetEventCallback configures a default SSE event emitter for attempt lifecycle events.
func (fc *FallbackChain) SetEventCallback(fn func(domain.SSEEvent)) {
	fc.onEvent = fn
}

// SetTracer wires the Unified Tracer so every attempt span records full KPIs and redacted payloads.
func (fc *FallbackChain) SetTracer(t *telemetry.Tracer) {
	fc.tracer = t
}

// SetServerURL sets the loopback server URL written into .workmesh/context.json.
func (fc *FallbackChain) SetServerURL(serverURL string) {
	fc.serverURL = strings.TrimSpace(serverURL)
}

// Execute runs the primary profile and falls back through profile.Fallback[] on non-zero exit
// or matching retry_on_signals, recording every attempt in SQLite and emitting SSE/OTLP events.
func (fc *FallbackChain) Execute(ctx context.Context, req ChainRequest) (ChainResult, error) {
	var out ChainResult
	cfg := fc.snapshotConfig()
	if cfg == nil {
		return out, fmt.Errorf("fallback chain requires config")
	}

	chain, err := fc.resolveChain(cfg, req.ProfileID)
	if err != nil {
		return out, err
	}

	emit := req.OnEvent
	if emit == nil {
		emit = fc.onEvent
	}
	serverURL := strings.TrimSpace(req.ServerURL)
	if serverURL == "" {
		serverURL = fc.serverURL
	}
	if serverURL == "" && cfg.Port > 0 {
		serverURL = fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	}

	workerID := strings.TrimSpace(req.WorkerID)
	if workerID == "" {
		workerID = "local"
	}

	room := req.Room
	var lastErr error

	for idx, profID := range chain {
		prof := cfg.RuntimeProfiles.Profiles[profID]
		// Only override Model on the primary runner (idx == 0) so fallbacks onto other harnesses keep their own default model.
		if idx == 0 && strings.TrimSpace(req.ModelOverride) != "" {
			prof.Model = strings.TrimSpace(req.ModelOverride)
		}
		attemptNum := idx + 1
		attemptID := domain.NewID("att")
		rawToken := domain.NewSecretToken()

		mergedSkills := mergeUniqueSkills(req.Skills, prof.Skills)
		var ws PreparedWorkspace
		if fc.wsMgr != nil {
			ws, err = fc.wsMgr.Prepare(ctx, WorkspacePrepOpts{
				Room:                 room,
				RunID:                req.RunID,
				StageExecID:          req.StageExecID,
				StageID:              req.StageID,
				RoleID:               req.RoleID,
				RoleLabel:            req.RoleLabel,
				RoleSoul:             req.RoleSoul,
				RoleMemory:           req.RoleMemory,
				ExecutorType:         prof.Executor,
				AttemptID:            attemptID,
				AttemptToken:         rawToken,
				ServerURL:            serverURL,
				ChangeID:             req.ChangeID,
				RepoURL:              req.RepoURL,
				ForceIsolatedGitMeta: req.ForceIsolatedGitMeta,
				Evidence:             req.Evidence,
				Inputs:               req.Inputs,
				Prompt:               req.Prompt,
				Skills:               mergedSkills,
				RoleLocalSkillsDir:   req.RoleLocalSkillsDir,
				InlineSkills:         req.InlineSkills,
				SharedContextMD:      req.SharedContextMD,
				OutputSchema:         req.OutputSchema,
				ExtraContext:         req.ExtraContext,
			})
			if err != nil {
				return out, fmt.Errorf("prepare workspace for attempt %s (%s): %w", attemptID, profID, err)
			}
			// Keep worktree metadata consistent across fallback attempts in the same room.
			if ws.Mode == domain.WorkspaceGitWorktree && ws.WorktreePath != "" {
				room.WorktreePath = ws.WorktreePath
				room.BranchName = ws.BranchName
				room.BaseBranch = ws.BaseBranch
				room.IsolatedGitMeta = ws.IsolatedGitMeta
				if fc.store != nil && room.ID != "" {
					_ = fc.store.UpdateRoomWorktree(ctx, room.ID, ws.BranchName, ws.WorktreePath, ws.IsolatedGitMeta)
				}
			}
		} else {
			ws.WorkDir = room.WorktreePath
		}

		ea := domain.ExecutionAttempt{
			ID:               attemptID,
			StageExecID:      req.StageExecID,
			RunID:            req.RunID,
			RoomID:           room.ID,
			AttemptNumber:    attemptNum,
			ProfileID:        profID,
			ExecutorType:     prof.Executor,
			ModelName:        prof.Model,
			WorkerID:         workerID,
			AttemptTokenHash: domain.SHA256Hex(rawToken),
			Status:           domain.AttemptRunning,
			StartedAt:        domain.NowRFC3339(),
		}
		if fc.store != nil {
			if err := fc.store.CreateAttempt(ctx, &ea); err != nil {
				return out, fmt.Errorf("create execution_attempt: %w", err)
			}
		}

		if emit != nil {
			emit(domain.SSEEvent{
				Type:   "attempt.started",
				RoomID: room.ID,
				Payload: map[string]any{
					"attemptId":     ea.ID,
					"stageExecId":   req.StageExecID,
					"runId":         req.RunID,
					"attemptNumber": attemptNum,
					"profileId":     profID,
					"executorType":  prof.Executor,
					"modelName":     prof.Model,
				},
			})
		}

		execImpl, ok := fc.executors[strings.ToLower(strings.TrimSpace(prof.Executor))]
		if !ok {
			execErr := fmt.Errorf("no RoleExecutor registered for %q", prof.Executor)
			ea.Status = domain.AttemptFailed
			ea.ErrorMessage = execErr.Error()
			ea.FinishedAt = domain.NowRFC3339()
			if fc.store != nil {
				_ = fc.store.FinishAttempt(detachedPersistCtx(ctx), &ea)
			}
			out.AttemptHistory = append(out.AttemptHistory, ea)
			return out, execErr
		}

		execEnv := make(map[string]string, len(req.Env)+5)
		for k, v := range req.Env {
			execEnv[k] = v
		}
		if room.ID != "" {
			execEnv["WORKMESH_ROOM_ID"] = room.ID
		}
		if req.RunID != "" {
			execEnv["WORKMESH_RUN_ID"] = req.RunID
		}
		execEnv["WORKMESH_ATTEMPT_ID"] = attemptID
		execEnv["WORKMESH_ATTEMPT_TOKEN"] = rawToken
		if serverURL != "" {
			execEnv["WORKMESH_SERVER_URL"] = serverURL
		}

		effPrompt := req.Prompt
		effSystemPrompt := req.SystemPrompt
		if strings.TrimSpace(req.RoleSoul) != "" || strings.TrimSpace(req.RoleMemory) != "" || len(ws.LoadedSkills) > 0 {
			if strings.EqualFold(prof.Executor, "api") {
				effSystemPrompt = composeAPISystemPrompt(req.SystemPrompt, req.RoleID, req.RoleLabel, req.RoleSoul, req.RoleMemory, ws.WorkmeshDir, ws.LoadedSkills)
			} else {
				effPrompt = composeAgentPrompt(req.RoleID, req.RoleLabel, prof.Executor, req.RoleSoul, req.RoleMemory, ws.LoadedSkills, req.Prompt)
				if ws.PromptFile != "" {
					_ = os.WriteFile(ws.PromptFile, []byte(effPrompt), 0o644)
				}
			}
		}

		execSkills := ws.LoadedSkills
		if len(execSkills) == 0 {
			execSkills = mergedSkills
		}

		execReq := ExecutionRequest{
			RoomID:        room.ID,
			RunID:         req.RunID,
			StageExecID:   req.StageExecID,
			StageID:       req.StageID,
			RoleID:        req.RoleID,
			AttemptID:     attemptID,
			AttemptNumber: attemptNum,
			ProfileID:     profID,
			Profile:       prof,
			WorkDir:       ws.WorkDir,
			Prompt:        effPrompt,
			PromptFile:    ws.PromptFile,
			ContextFile:   ws.ContextFile,
			OutputSchema:  req.OutputSchema,
			SystemPrompt:  effSystemPrompt,
			Timeout:       req.Timeout,
			Env:           execEnv,
			Skills:        execSkills,
		}

		attemptStart := time.Now().UTC()
		res, execErr := execImpl.Execute(ctx, execReq, req.OnDelta)
		attemptEnd := time.Now().UTC()

		exitCode := res.ExitCode
		ea.ExitCode = &exitCode
		if res.ModelName != "" {
			ea.ModelName = res.ModelName
		}
		ea.RawOutputText = res.RawOutput
		ea.StructuredJSON = res.StructuredJSON
		ea.DurationMs = res.DurationMs
		if ea.DurationMs == 0 {
			ea.DurationMs = attemptEnd.Sub(attemptStart).Milliseconds()
		}
		ea.InputTokens = res.InputTokens
		ea.OutputTokens = res.OutputTokens
		ea.CostUSD = res.CostUSD
		ea.ErrorMessage = res.ErrorMessage
		if ea.ErrorMessage == "" && execErr != nil {
			ea.ErrorMessage = execErr.Error()
		}
		ea.FinishedAt = domain.NowRFC3339()

		matchedSig := matchRetrySignal(prof, res, execErr)
		succeeded := execErr == nil && res.ExitCode == 0 && !res.TimedOut

		if succeeded {
			ea.Status = domain.AttemptSucceeded
			if fc.store != nil {
				if err := fc.store.FinishAttempt(detachedPersistCtx(ctx), &ea); err != nil {
					return out, fmt.Errorf("finish attempt: %w", err)
				}
			}
			fc.emitAttemptSpan(ctx, room.ID, req, execReq, ea, res, attemptStart, attemptEnd, nil)
			out.AttemptHistory = append(out.AttemptHistory, ea)
			out.Attempt = ea
			out.AttemptID = ea.ID
			out.AttemptToken = rawToken
			out.ProfileID = profID
			out.Result = res
			out.Workspace = ws
			return out, nil
		}

		switch {
		case res.TimedOut || errors.Is(ctx.Err(), context.DeadlineExceeded):
			ea.Status = domain.AttemptTimedOut
		case errors.Is(ctx.Err(), context.Canceled):
			ea.Status = domain.AttemptCancelled
		default:
			ea.Status = domain.AttemptFailed
		}

		if execErr == nil {
			execErr = fmt.Errorf("profile %s exited with status %d", profID, res.ExitCode)
		}
		lastErr = execErr

		hasNext := idx+1 < len(chain)
		parentDone := ctx.Err() != nil
		shouldFallback := hasNext && !parentDone && (res.ExitCode != 0 || res.TimedOut || execErr != nil || matchedSig != "")

		if shouldFallback {
			reason := buildFallbackReason(matchedSig, res, execErr)
			ea.FallbackReason = reason
			if fc.store != nil {
				if err := fc.store.FinishAttempt(detachedPersistCtx(ctx), &ea); err != nil {
					return out, fmt.Errorf("finish failed attempt: %w", err)
				}
			}
			fc.emitAttemptSpan(ctx, room.ID, req, execReq, ea, res, attemptStart, attemptEnd, execErr)
			out.AttemptHistory = append(out.AttemptHistory, ea)

			nextProfID := chain[idx+1]
			if emit != nil {
				emit(domain.SSEEvent{
					Type:   "attempt.fallback",
					RoomID: room.ID,
					Payload: map[string]any{
						"stageExecId":   req.StageExecID,
						"runId":         req.RunID,
						"fromAttemptId": ea.ID,
						"fromProfile":   profID,
						"toProfile":     nextProfID,
						"attemptNumber": attemptNum,
						"reason":        reason,
					},
				})
			}
			continue
		}

		if fc.store != nil {
			_ = fc.store.FinishAttempt(detachedPersistCtx(ctx), &ea)
		}
		fc.emitAttemptSpan(ctx, room.ID, req, execReq, ea, res, attemptStart, attemptEnd, execErr)
		out.AttemptHistory = append(out.AttemptHistory, ea)
		out.Attempt = ea
		out.AttemptID = ea.ID
		out.AttemptToken = rawToken
		out.ProfileID = profID
		out.Result = res
		out.Workspace = ws
		return out, execErr
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("all fallback profiles exhausted")
	}
	return out, lastErr
}

func (fc *FallbackChain) resolveChain(cfg *config.Config, primary string) ([]string, error) {
	if _, ok := cfg.RuntimeProfiles.Profiles[primary]; !ok {
		return nil, fmt.Errorf("unknown runtime profile %q", primary)
	}
	visited := map[string]bool{}
	var order []string
	var walk func(id string)
	walk = func(id string) {
		if visited[id] {
			return
		}
		prof, ok := cfg.RuntimeProfiles.Profiles[id]
		if !ok {
			return
		}
		visited[id] = true
		order = append(order, id)
		for _, fb := range prof.Fallback {
			walk(fb)
		}
	}
	walk(primary)
	return order, nil
}

func detachedPersistCtx(ctx context.Context) context.Context {
	if ctx == nil || ctx.Err() != nil {
		return context.Background()
	}
	return ctx
}

func (fc *FallbackChain) emitAttemptSpan(
	ctx context.Context,
	roomID string,
	req ChainRequest,
	execReq ExecutionRequest,
	ea domain.ExecutionAttempt,
	res ExecutionResult,
	start, end time.Time,
	err error,
) {
	attrs := map[string]any{
		"attempt.number": ea.AttemptNumber,
	}
	if ea.ExitCode != nil {
		attrs["exit_code"] = *ea.ExitCode
	}
	if ea.FallbackReason != "" {
		attrs["fallback.reason"] = ea.FallbackReason
	}
	if res.TimedOut {
		attrs["timed_out"] = true
	}

	if fc.tracer != nil {
		status := domain.SpanStatusOK
		if ea.FallbackReason != "" {
			status = domain.SpanStatusFallback
			fc.tracer.Logger().Warn("attempt.fallback",
				"room_id", roomID,
				"run_id", req.RunID,
				"stage_id", req.StageID,
				"role_id", req.RoleID,
				"attempt_id", ea.ID,
				"profile_id", ea.ProfileID,
				"reason", ea.FallbackReason,
				"duration_ms", ea.DurationMs,
			)
		} else if err != nil {
			status = domain.SpanStatusError
			fc.tracer.Logger().Warn("attempt.failed",
				"room_id", roomID,
				"run_id", req.RunID,
				"stage_id", req.StageID,
				"role_id", req.RoleID,
				"attempt_id", ea.ID,
				"profile_id", ea.ProfileID,
				"error", err.Error(),
			)
		}
		errMsg := ea.ErrorMessage
		if errMsg == "" && err != nil {
			errMsg = err.Error()
		}
		fc.tracer.RecordSpan(ctx, domain.TraceSpan{
			ID:                ea.ID,
			TraceID:           req.RunID,
			RunID:             req.RunID,
			RoomID:            roomID,
			ParentSpanID:      firstNonEmptyStr(req.StageExecID, req.RunID),
			StageExecID:       req.StageExecID,
			AttemptID:         ea.ID,
			SpanKind:          domain.SpanKindAttempt,
			Name:              "attempt." + ea.ProfileID,
			RoleID:            req.RoleID,
			ProfileID:         ea.ProfileID,
			ExecutorType:      ea.ExecutorType,
			ModelName:         ea.ModelName,
			Status:            status,
			StartedAt:         start.UTC().Format(time.RFC3339Nano),
			EndedAt:           end.UTC().Format(time.RFC3339Nano),
			DurationMs:        ea.DurationMs,
			TTFTMs:            res.TTFTMs,
			ColdStartMs:       res.ColdStartMs,
			InputTokens:       ea.InputTokens,
			CachedInputTokens: res.CachedInputTokens,
			OutputTokens:      ea.OutputTokens,
			ReasoningTokens:   res.ReasoningTokens,
			CostUSD:           ea.CostUSD,
			Attributes:        attrs,
			ErrorMessage:      errMsg,
		}, &domain.TracePayload{
			SystemPrompt: execReq.SystemPrompt,
			Prompt:       execReq.Prompt,
			Output:       res.RawOutput,
			Stderr:       res.Stderr,
			ErrorBody:    errMsg,
		})
		return
	}

	if fc.otlp == nil || !fc.otlp.IsEnabled() {
		return
	}
	attrs["room.id"] = roomID
	attrs["run.id"] = req.RunID
	attrs["stage.id"] = req.StageID
	attrs["role.id"] = req.RoleID
	attrs["attempt.id"] = ea.ID
	attrs["profile.id"] = ea.ProfileID
	attrs["executor.type"] = ea.ExecutorType
	attrs["model.name"] = ea.ModelName
	attrs["usage.input_tokens"] = ea.InputTokens
	attrs["usage.output_tokens"] = ea.OutputTokens
	attrs["usage.cost_usd"] = ea.CostUSD
	fc.otlp.EmitSpan(ctx, telemetry.Span{
		TraceID:      req.RunID,
		SpanID:       ea.ID,
		ParentSpanID: req.StageExecID,
		Name:         "attempt." + ea.ProfileID,
		StartTime:    start,
		EndTime:      end,
		Attributes:   attrs,
		Err:          err,
	})
}

func matchRetrySignal(prof config.ProfileConfig, res ExecutionResult, execErr error) string {
	signals := prof.RetryOnSignals
	if len(signals) == 0 {
		signals = defaultRetrySignals
	}

	var haystack strings.Builder
	haystack.WriteString(res.ErrorMessage)
	haystack.WriteByte('\n')
	haystack.WriteString(res.Stderr)
	haystack.WriteByte('\n')
	haystack.WriteString(res.RawOutput)
	haystack.WriteByte('\n')
	haystack.WriteString(res.RawStream)
	if execErr != nil {
		haystack.WriteByte('\n')
		haystack.WriteString(execErr.Error())
	}
	lower := strings.ToLower(haystack.String())

	for _, sig := range signals {
		s := strings.TrimSpace(strings.ToLower(sig))
		if s != "" && strings.Contains(lower, s) {
			return sig
		}
	}
	if res.TimedOut || res.ExitCode == 124 {
		return "timeout"
	}
	return ""
}

func buildFallbackReason(matchedSig string, res ExecutionResult, execErr error) string {
	if matchedSig != "" {
		if res.ExitCode != 0 {
			return fmt.Sprintf("signal %q (exit %d)", matchedSig, res.ExitCode)
		}
		return fmt.Sprintf("signal %q", matchedSig)
	}
	if res.TimedOut {
		return "timeout"
	}
	if res.ErrorMessage != "" {
		return fmt.Sprintf("exit %d: %s", res.ExitCode, res.ErrorMessage)
	}
	if execErr != nil {
		return fmt.Sprintf("exit %d: %s", res.ExitCode, execErr.Error())
	}
	return fmt.Sprintf("exit %d", res.ExitCode)
}

func mergeUniqueSkills(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	var out []string
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			k := strings.TrimSpace(item)
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func composeAgentPrompt(roleID, roleLabel, execType, soulMD, memoryMD string, loadedSkills []string, taskPrompt string) string {
	var sb strings.Builder
	title := strings.TrimSpace(roleLabel)
	if title == "" {
		title = roleID
	}
	if title != "" {
		fmt.Fprintf(&sb, "# Agent Role: %s (@%s)\n\n", title, roleID)
	}
	if strings.TrimSpace(soulMD) != "" {
		sb.WriteString("## Role Soul & Guardrails\n")
		sb.WriteString(strings.TrimSpace(soulMD))
		sb.WriteString("\n\n")
	}
	if strings.TrimSpace(memoryMD) != "" || strings.TrimSpace(soulMD) != "" {
		sb.WriteString("## Persistent Role Memory (.workmesh/MEMORY.md)\n")
		if strings.TrimSpace(memoryMD) != "" {
			sb.WriteString(strings.TrimSpace(memoryMD))
			sb.WriteString("\n")
		} else {
			sb.WriteString("(Empty — record durable lessons in .workmesh/MEMORY.md)\n")
		}
		sb.WriteString("\n")
	}
	if len(loadedSkills) > 0 {
		sb.WriteString("## Loaded Skills\n")
		for _, sk := range loadedSkills {
			if strings.EqualFold(execType, "claude") {
				fmt.Fprintf(&sb, "- `%s`: `.claude/skills/%s/SKILL.md` (mirror: `.agents/skills/%s/SKILL.md`)\n", sk, sk, sk)
			} else {
				fmt.Fprintf(&sb, "- `%s`: `.agents/skills/%s/SKILL.md` (mirror: `.workmesh/skills/%s/SKILL.md`)\n", sk, sk, sk)
			}
		}
		sb.WriteString("\n")
	}
	sb.WriteString("## Stage Task\n")
	sb.WriteString(taskPrompt)
	return sb.String()
}

func composeAPISystemPrompt(baseSys, roleID, roleLabel, soulMD, memoryMD, workmeshDir string, loadedSkills []string) string {
	var sb strings.Builder
	if strings.TrimSpace(baseSys) != "" {
		sb.WriteString(strings.TrimSpace(baseSys))
		sb.WriteString("\n\n")
	}
	title := strings.TrimSpace(roleLabel)
	if title == "" {
		title = roleID
	}
	if title != "" {
		fmt.Fprintf(&sb, "# Agent Role: %s (@%s)\n\n", title, roleID)
	}
	if strings.TrimSpace(soulMD) != "" {
		sb.WriteString("## Role Soul & Guardrails\n")
		sb.WriteString(strings.TrimSpace(soulMD))
		sb.WriteString("\n\n")
	}
	if strings.TrimSpace(memoryMD) != "" {
		sb.WriteString("## Persistent Role Memory\n")
		sb.WriteString(strings.TrimSpace(memoryMD))
		sb.WriteString("\n\n")
	}
	if len(loadedSkills) > 0 && strings.TrimSpace(workmeshDir) != "" {
		sb.WriteString("## Loaded Skills\n")
		for _, sk := range loadedSkills {
			raw, err := os.ReadFile(filepath.Join(workmeshDir, "skills", sk, "SKILL.md"))
			if err == nil && strings.TrimSpace(string(raw)) != "" {
				fmt.Fprintf(&sb, "### Skill: %s\n%s\n\n", sk, strings.TrimSpace(string(raw)))
			}
		}
	}
	return strings.TrimSpace(sb.String())
}
