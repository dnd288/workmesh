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
	defaultPMMaxContextBytes = 16 * 1024
	defaultPMTimeout         = 25 * time.Second
	defaultPMAgyModel        = "gemini-4-hydrogen-low"
	pmMaxRawOutcomeChars     = 3600
	pmMaxTimelineEntries     = 18
)

var (
	pmPreferredAPIs = []string{"deepseek_api", "openai_api", "anthropic_api", "openrouter_api"}
	pmPreferredCLIs = []string{"agy", "opencode", "omp", "claude", "codex", "muse", "pi"}
)

// PMInvokeRequest describes a single fast-path synthesis/chat call for the @pm orchestrator.
type PMInvokeRequest struct {
	Playbook      playbook.Playbook
	Room          domain.Room
	ProfileID     string
	Profile       config.ProfileConfig
	ModelOverride string
	Prompt        string
	SystemPrompt  string
	Timeout       time.Duration
}

// PMInvokeResult captures the raw LLM text and metadata from a PM invocation.
type PMInvokeResult struct {
	RawOutput string
	ModelName string
	ProfileID string
	Executor  string
	CostUSD   float64
}

// PMInvoker abstracts LLM calls for the PM orchestrator so unit tests stay deterministic and fast.
type PMInvoker interface {
	Invoke(ctx context.Context, req PMInvokeRequest) (PMInvokeResult, error)
}

// DefaultPMInvoker runs PM synthesis using the Auto Fast-Path runner strategy (Direct API -> lightest CLI).
type DefaultPMInvoker struct {
	mu       sync.RWMutex
	cfg      *config.Config
	apiExec  *executor.DirectApiExecutor
	cliExecs map[string]executor.RoleExecutor
}

// NewDefaultPMInvoker constructs a production PMInvoker backed by DirectApiExecutor and CLIExecutors.
func NewDefaultPMInvoker(cfg *config.Config) *DefaultPMInvoker {
	selfBin := ""
	if cfg != nil {
		selfBin = cfg.SelfBinPath
	}
	return &DefaultPMInvoker{
		cfg:      cfg,
		apiExec:  executor.NewDirectApiExecutor(nil),
		cliExecs: executor.NewAllCLIExecutors(selfBin),
	}
}

// UpdateConfig hot-reloads configuration inside DefaultPMInvoker.
func (p *DefaultPMInvoker) UpdateConfig(cfg *config.Config) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.cfg = cfg
	p.mu.Unlock()
}

// Invoke runs the PM prompt via explicit override or Auto Fast-Path runner selection.
func (p *DefaultPMInvoker) Invoke(ctx context.Context, req PMInvokeRequest) (PMInvokeResult, error) {
	if p == nil {
		return PMInvokeResult{}, fmt.Errorf("pm invoker is nil")
	}
	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	profileID := strings.TrimSpace(req.ProfileID)
	prof := req.Profile
	modelOverride := strings.TrimSpace(req.ModelOverride)

	if profileID == "" {
		resolvedID, resolvedProf, resolvedModel, ok := ResolvePMProfile(
			cfg,
			req.Playbook,
			defaultPMEnvLookup(cfg),
			defaultPMBinLookup,
		)
		if !ok {
			return PMInvokeResult{}, fmt.Errorf("no ready API or CLI runner available for @pm")
		}
		profileID = resolvedID
		prof = resolvedProf
		if modelOverride == "" {
			modelOverride = resolvedModel
		}
	}
	if modelOverride != "" {
		prof.Model = modelOverride
	}

	timeout := req.Timeout
	if timeout <= 0 {
		if req.Playbook.Orchestrator.TimeoutMs > 0 {
			timeout = time.Duration(req.Playbook.Orchestrator.TimeoutMs) * time.Millisecond
		} else if cfg != nil && cfg.RuntimeProfiles.Orchestrator.TimeoutMs > 0 {
			timeout = time.Duration(cfg.RuntimeProfiles.Orchestrator.TimeoutMs) * time.Millisecond
		} else {
			timeout = defaultPMTimeout
		}
	}

	tmpDir, err := os.MkdirTemp("", "workmesh-pm-*")
	if err != nil {
		return PMInvokeResult{}, fmt.Errorf("create pm temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	promptFile := filepath.Join(tmpDir, "PROMPT.md")
	_ = os.WriteFile(promptFile, []byte(req.Prompt), 0o644)

	execReq := executor.ExecutionRequest{
		RoomID:       req.Room.ID,
		StageID:      "pm_orchestrator",
		RoleID:       "pm",
		AttemptID:    domain.NewID("pm"),
		ProfileID:    profileID,
		Profile:      prof,
		WorkDir:      tmpDir,
		Prompt:       req.Prompt,
		PromptFile:   promptFile,
		SystemPrompt: req.SystemPrompt,
		Timeout:      timeout,
	}

	var execRes executor.ExecutionResult
	var execErr error
	if prof.Executor == "api" {
		execRes, execErr = p.apiExec.Execute(ctx, execReq, nil)
	} else {
		cliExec, ok := p.cliExecs[prof.Executor]
		if !ok {
			return PMInvokeResult{}, fmt.Errorf("unsupported PM executor %q", prof.Executor)
		}
		execRes, execErr = cliExec.Execute(ctx, execReq, nil)
	}

	if execErr != nil {
		return PMInvokeResult{}, execErr
	}
	if execRes.ExitCode != 0 {
		return PMInvokeResult{}, fmt.Errorf("pm runner %s exited with %d: %s", profileID, execRes.ExitCode, execRes.ErrorMessage)
	}

	modelName := strings.TrimSpace(execRes.ModelName)
	if modelName == "" {
		modelName = prof.Model
	}
	return PMInvokeResult{
		RawOutput: execRes.RawOutput,
		ModelName: modelName,
		ProfileID: profileID,
		Executor:  prof.Executor,
		CostUSD:   execRes.CostUSD,
	}, nil
}

func defaultPMEnvLookup(cfg *config.Config) func(string) string {
	return func(key string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		if cfg == nil {
			return ""
		}
		switch key {
		case "DEEPSEEK_API_KEY":
			return strings.TrimSpace(cfg.DeepSeekAPIKey)
		case "OPENAI_API_KEY":
			return strings.TrimSpace(cfg.OpenAIAPIKey)
		case "ANTHROPIC_API_KEY":
			return strings.TrimSpace(cfg.AnthropicAPIKey)
		case "OPENROUTER_API_KEY":
			return strings.TrimSpace(cfg.OpenRouterAPIKey)
		case "CUSTOM_OPENAI_API_KEY":
			return strings.TrimSpace(cfg.CustomOpenAIAPIKey)
		case "GEMINI_API_KEY":
			return strings.TrimSpace(cfg.GeminiAPIKey)
		case "TYPESAFE_JEV_API_KEY":
			return strings.TrimSpace(cfg.JevAPIKey)
		default:
			return ""
		}
	}
}

func defaultPMBinLookup(binName string) bool {
	return config.CheckBinary(binName, "", false, "").Available
}

// ResolvePMProfile picks the @pm runner using playbook/global overrides or Auto Fast-Path:
// ready Direct API runners (deepseek_api > openai_api > anthropic_api > openrouter_api > sorted API)
// followed by lightest ready CLI runners (agy > opencode > omp > claude > codex > muse > pi).
func ResolvePMProfile(
	cfg *config.Config,
	pb playbook.Playbook,
	envLookup func(string) string,
	binLookup func(string) bool,
) (profileID string, prof config.ProfileConfig, modelOverride string, ok bool) {
	if cfg == nil || len(cfg.RuntimeProfiles.Profiles) == 0 {
		return "", config.ProfileConfig{}, "", false
	}
	if envLookup == nil {
		envLookup = defaultPMEnvLookup(cfg)
	}
	if binLookup == nil {
		binLookup = defaultPMBinLookup
	}

	profiles := cfg.RuntimeProfiles.Profiles
	globalOrch := cfg.RuntimeProfiles.Orchestrator

	explicitProfile := strings.TrimSpace(pb.Orchestrator.Profile)
	if explicitProfile == "" {
		explicitProfile = strings.TrimSpace(globalOrch.Profile)
	}
	explicitModel := strings.TrimSpace(pb.Orchestrator.Model)
	if explicitModel == "" {
		explicitModel = strings.TrimSpace(globalOrch.Model)
	}

	finalize := func(id string, p config.ProfileConfig) (string, config.ProfileConfig, string, bool) {
		mod := explicitModel
		if mod == "" && strings.EqualFold(p.Executor, "agy") {
			mod = defaultPMAgyModel
		}
		return id, p, mod, true
	}

	if explicitProfile != "" {
		if p, exists := profiles[explicitProfile]; exists {
			return finalize(explicitProfile, p)
		}
	}

	isReady := func(p config.ProfileConfig) bool {
		if p.Executor == "api" {
			if strings.TrimSpace(p.BaseURL) == "" || strings.TrimSpace(p.Model) == "" {
				return false
			}
			if envKey := strings.TrimSpace(p.APIKeyEnv); envKey != "" {
				return strings.TrimSpace(envLookup(envKey)) != ""
			}
			return true
		}
		bin := strings.TrimSpace(p.Binary)
		if bin == "" {
			bin = p.Executor
		}
		return binLookup(bin)
	}

	// 1. Preferred Direct API profiles
	for _, cand := range pmPreferredAPIs {
		if p, exists := profiles[cand]; exists && p.Executor == "api" && isReady(p) {
			return finalize(cand, p)
		}
	}

	// 2. Any other ready Direct API profile (deterministic order)
	var apiIDs []string
	for id, p := range profiles {
		if p.Executor == "api" {
			apiIDs = append(apiIDs, id)
		}
	}
	sort.Strings(apiIDs)
	for _, id := range apiIDs {
		if p := profiles[id]; isReady(p) {
			return finalize(id, p)
		}
	}

	// 3. Lightest ready CLI profile in fixed preference order
	for _, cliType := range pmPreferredCLIs {
		if p, exists := profiles[cliType]; exists && p.Executor == cliType && isReady(p) {
			return finalize(cliType, p)
		}
		var matching []string
		for id, p := range profiles {
			if strings.EqualFold(p.Executor, cliType) && isReady(p) {
				matching = append(matching, id)
			}
		}
		sort.Strings(matching)
		if len(matching) > 0 {
			id := matching[0]
			return finalize(id, profiles[id])
		}
	}

	// 4. Any remaining ready profile
	var otherIDs []string
	for id := range profiles {
		otherIDs = append(otherIDs, id)
	}
	sort.Strings(otherIDs)
	for _, id := range otherIDs {
		if p := profiles[id]; isReady(p) {
			return finalize(id, p)
		}
	}
	return "", config.ProfileConfig{}, "", false
}

func isOrchestratorEnabled(cfg *config.Config, pb playbook.Playbook) bool {
	if pb.Orchestrator.Enabled != nil {
		return *pb.Orchestrator.Enabled
	}
	if pb.SharedContext != nil && pb.SharedContext.Enabled != nil {
		return *pb.SharedContext.Enabled
	}
	if cfg != nil && cfg.RuntimeProfiles.Orchestrator.Enabled != nil {
		return *cfg.RuntimeProfiles.Orchestrator.Enabled
	}
	return true
}

func effectiveMaxContextBytes(cfg *config.Config, pb playbook.Playbook) int {
	if pb.SharedContext != nil && pb.SharedContext.MaxBytes > 0 {
		return pb.SharedContext.MaxBytes
	}
	if pb.Orchestrator.MaxContextBytes > 0 {
		return pb.Orchestrator.MaxContextBytes
	}
	if cfg != nil && cfg.RuntimeProfiles.Orchestrator.MaxContextBytes > 0 {
		return cfg.RuntimeProfiles.Orchestrator.MaxContextBytes
	}
	return defaultPMMaxContextBytes
}

// RenderSharedContextMD renders full curated Shared Context markdown bounded to maxBytes.
func RenderSharedContextMD(data domain.SharedContextData, maxBytes int) string {
	return renderSharedContext(data, true, maxBytes)
}

// RenderNeutralReviewerContextMD renders a neutral unbiased Shared Context view for review_loop reviewers
// by stripping author Progress Timeline and Next Handoff narrative.
func RenderNeutralReviewerContextMD(data domain.SharedContextData, maxBytes int) string {
	neutral := data
	neutral.ProgressTimeline = nil
	neutral.NextHandoff = ""
	return renderSharedContext(neutral, false, maxBytes)
}

func renderSharedContext(data domain.SharedContextData, includeTimelineAndHandoff bool, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = defaultPMMaxContextBytes
	}
	work := data
	work.AgreedDecisions = append([]string(nil), data.AgreedDecisions...)
	work.ProgressTimeline = append([]string(nil), data.ProgressTimeline...)
	work.KeyFindings = append([]string(nil), data.KeyFindings...)
	work.NotesFromUsers = append([]string(nil), data.NotesFromUsers...)

	build := func(d domain.SharedContextData) string {
		var sb strings.Builder
		sb.WriteString("## Goal & Conventions\n")
		goal := strings.TrimSpace(d.GoalConventions)
		staticMD := strings.TrimSpace(d.PlaybookSharedMD)
		switch {
		case goal != "" && staticMD != "":
			sb.WriteString(goal)
			sb.WriteString("\n\n")
			sb.WriteString(staticMD)
		case goal != "":
			sb.WriteString(goal)
		case staticMD != "":
			sb.WriteString(staticMD)
		default:
			sb.WriteString("(none recorded yet)")
		}
		sb.WriteString("\n\n## Agreed Decisions & Constraints\n")
		hasDecision := false
		for _, item := range d.AgreedDecisions {
			if t := strings.TrimSpace(item); t != "" {
				fmt.Fprintf(&sb, "- %s\n", t)
				hasDecision = true
			}
		}
		for _, note := range d.NotesFromUsers {
			if t := strings.TrimSpace(note); t != "" {
				fmt.Fprintf(&sb, "- [User] %s\n", t)
				hasDecision = true
			}
		}
		if !hasDecision {
			sb.WriteString("- (none recorded yet)\n")
		}

		if includeTimelineAndHandoff {
			sb.WriteString("\n## Progress Timeline\n")
			if len(d.ProgressTimeline) == 0 {
				sb.WriteString("- (none yet)\n")
			} else {
				for _, line := range d.ProgressTimeline {
					if t := strings.TrimSpace(line); t != "" {
						fmt.Fprintf(&sb, "- %s\n", t)
					}
				}
			}
		}

		sb.WriteString("\n## Key Findings & Open Risks\n")
		if len(d.KeyFindings) == 0 {
			sb.WriteString("- (none)\n")
		} else {
			for _, f := range d.KeyFindings {
				if t := strings.TrimSpace(f); t != "" {
					fmt.Fprintf(&sb, "- %s\n", t)
				}
			}
		}

		if includeTimelineAndHandoff {
			sb.WriteString("\n## Next Handoff\n")
			if nh := strings.TrimSpace(d.NextHandoff); nh != "" {
				sb.WriteString(nh)
			} else {
				sb.WriteString("Ready for next DAG stage.")
			}
			sb.WriteString("\n\n_Full stage logs & raw evidence live under `inputs/raw/` and `evidence/` — inspect only if deeper detail is needed._\n")
		} else {
			sb.WriteString("\n_Neutral Reviewer View: author narrative and handoffs stripped. Inspect `inputs/target_artifact.md` and `evidence/` directly._\n")
		}
		return sb.String()
	}

	out := build(work)
	if len(out) <= maxBytes {
		return out
	}

	// 1. Trim oldest timeline entries first
	for len(out) > maxBytes && len(work.ProgressTimeline) > 2 {
		work.ProgressTimeline = work.ProgressTimeline[1:]
		out = build(work)
	}
	// 2. Trim oldest key findings
	for len(out) > maxBytes && len(work.KeyFindings) > 2 {
		work.KeyFindings = work.KeyFindings[1:]
		out = build(work)
	}
	// 3. Trim oldest user notes or agreed decisions if still oversized
	for len(out) > maxBytes && len(work.NotesFromUsers) > 1 {
		work.NotesFromUsers = work.NotesFromUsers[1:]
		out = build(work)
	}
	for len(out) > maxBytes && len(work.AgreedDecisions) > 2 {
		work.AgreedDecisions = work.AgreedDecisions[1:]
		out = build(work)
	}
	// 4. Trim PlaybookSharedMD / GoalConventions proportionally before hard cap
	if len(out) > maxBytes && len(work.PlaybookSharedMD) > 512 {
		work.PlaybookSharedMD = truncateRunesClean(work.PlaybookSharedMD, 512) + "\n..."
		out = build(work)
	}
	if len(out) > maxBytes {
		suffix := "\n… (truncated to context cap)\n"
		if maxBytes > len(suffix)+16 {
			out = truncateRunesClean(out, maxBytes-len(suffix)) + suffix
		} else {
			out = truncateRunesClean(out, maxBytes)
		}
	}
	return out
}

func truncateRunesClean(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	b := []byte(s)
	cut := maxBytes
	for cut > 0 && (b[cut]&0xC0) == 0x80 {
		cut--
	}
	return string(b[:cut])
}

func (e *Engine) ensurePMActor(ctx context.Context) (domain.Actor, error) {
	if existing, err := e.store.GetActorBySlug(ctx, "pm"); err == nil && existing.ID != "" {
		return existing, nil
	}
	a := domain.Actor{
		ID:          "act_pm_orchestrator",
		Kind:        domain.ActorAgent,
		Slug:        "pm",
		DisplayName: "PM Orchestrator",
	}
	if err := e.store.UpsertActor(ctx, a); err != nil {
		if existing, gerr := e.store.GetActorBySlug(ctx, "pm"); gerr == nil && existing.ID != "" {
			return existing, nil
		}
		return domain.Actor{}, err
	}
	return a, nil
}

func (e *Engine) seedInitialSharedContext(ctx context.Context, st *execState) {
	cfg := e.snapshotConfig()
	if !isOrchestratorEnabled(cfg, st.playbook) || e.store == nil {
		return
	}

	room := st.getRoom()
	if existing, err := e.store.GetLatestSharedContext(ctx, room.ID); err == nil && existing != nil {
		st.setSharedContext(existing)
		return
	}

	var data domain.SharedContextData
	data.GoalConventions = strings.TrimSpace(room.Title)
	if data.GoalConventions == "" {
		data.GoalConventions = fmt.Sprintf("Execute playbook %s", st.playbook.ID)
	}

	// Inherit Parent Shared Context for Batch Child Rooms
	if strings.TrimSpace(room.ParentRoomID) != "" {
		if parentSC, err := e.store.GetLatestSharedContext(ctx, room.ParentRoomID); err == nil && parentSC != nil {
			if strings.TrimSpace(parentSC.Data.GoalConventions) != "" {
				data.GoalConventions = strings.TrimSpace(parentSC.Data.GoalConventions) +
					fmt.Sprintf("\n\nChild Task: %s", firstNonEmpty(room.Title, room.ID))
			}
			data.AgreedDecisions = append(data.AgreedDecisions, parentSC.Data.AgreedDecisions...)
			data.KeyFindings = append(data.KeyFindings, parentSC.Data.KeyFindings...)
			data.NotesFromUsers = append(data.NotesFromUsers, parentSC.Data.NotesFromUsers...)
			data.ProgressTimeline = append(data.ProgressTimeline, fmt.Sprintf("[parent:%s] Inherited parent shared context v%d", room.ParentRoomID, parentSC.Version))
		}
	}

	// Merge static playbook SHARED.md and inline shared_context.initial_seed_md
	var staticParts []string
	if cfg != nil && strings.TrimSpace(cfg.AgentsDir) != "" {
		if fileMD := playbook.LoadPlaybookSharedContext(cfg.AgentsDir, st.playbook.ID); fileMD != "" {
			staticParts = append(staticParts, fileMD)
		}
	}
	if st.playbook.SharedContext != nil && strings.TrimSpace(st.playbook.SharedContext.InitialSeedMD) != "" {
		staticParts = append(staticParts, strings.TrimSpace(st.playbook.SharedContext.InitialSeedMD))
	}
	data.PlaybookSharedMD = strings.Join(staticParts, "\n\n")
	data.NextHandoff = "Begin initial DAG stage with room goal and constraints."

	maxBytes := effectiveMaxContextBytes(cfg, st.playbook)
	snap := domain.SharedContextSnapshot{
		RoomID:       room.ID,
		RunID:        st.run.ID,
		UpdatedBy:    "seed",
		TriggerStage: "seed",
		Summary:      "Seeded initial Shared Context",
		Data:         data,
		RenderedMD:   RenderSharedContextMD(data, maxBytes),
		NeutralMD:    RenderNeutralReviewerContextMD(data, maxBytes),
	}
	if err := e.store.SaveSharedContextNextVersion(ctx, &snap); err == nil {
		st.setSharedContext(&snap)
		e.emitEvent(domain.SSEEvent{Type: "context.updated", RoomID: room.ID, Payload: snap})
	}
}

type pmCuratedJSON struct {
	GoalConventions string   `json:"goalConventions"`
	AgreedDecisions []string `json:"agreedDecisions"`
	ProgressEntry   string   `json:"progressEntry"`
	KeyFindings     []string `json:"keyFindings"`
	NextHandoff     string   `json:"nextHandoff"`
	FeedSummary     string   `json:"feedSummary"`
	ReplyMD         string   `json:"replyMd"`
}

func (e *Engine) runPMStageUpdate(ctx context.Context, st *execState, stageID, stageKind, outcomeSummary, nextHint string, preHITL bool) {
	cfg := e.snapshotConfig()
	if st == nil || e.store == nil || !isOrchestratorEnabled(cfg, st.playbook) {
		return
	}

	pmStarted := time.Now().UTC()
	saveCtx := ctx
	if saveCtx == nil || saveCtx.Err() != nil {
		saveCtx = context.Background()
	}

	room := st.getRoom()
	latest, _ := e.store.GetLatestSharedContext(saveCtx, room.ID)
	var cur domain.SharedContextData
	if latest != nil {
		cur = latest.Data
	} else {
		cur.GoalConventions = firstNonEmpty(room.Title, st.playbook.ID)
	}

	findings, _ := e.store.ListFindings(saveCtx, room.ID)
	var openFindingLines []string
	for _, f := range findings {
		if f.Status == domain.FindingOpen || f.Status == domain.FindingNeedsHITL {
			openFindingLines = append(openFindingLines, fmt.Sprintf("[%s] %s", f.Severity, f.Title))
		}
	}

	trimmedOutcome := strings.TrimSpace(outcomeSummary)
	if len(trimmedOutcome) > pmMaxRawOutcomeChars {
		trimmedOutcome = truncateRunesClean(trimmedOutcome, pmMaxRawOutcomeChars) + "\n… (trimmed for PM digest)"
	}

	var updatedData domain.SharedContextData
	var feedSummary string
	updatedBy := "pm:deterministic"

	e.cfgMu.RLock()
	invoker := e.pmInvoker
	e.cfgMu.RUnlock()

	if invoker != nil {
		pmCtx, cancel := context.WithTimeout(saveCtx, defaultPMTimeout)
		invReq := PMInvokeRequest{
			Playbook: st.playbook,
			Room:     room,
			SystemPrompt: "You are @pm, the Workmesh DAG Project Manager & Context Curator. " +
				"Synthesize stage outputs into clean Shared Context JSON without altering workflow routing. Return ONLY valid JSON.",
			Prompt: buildPMStagePrompt(room, st.playbook, cur, stageID, stageKind, trimmedOutcome, nextHint, openFindingLines, preHITL),
		}
		res, err := invoker.Invoke(pmCtx, invReq)
		cancel()
		if err == nil {
			if parsed, ok := parsePMCuratedJSON(res.RawOutput); ok {
				updatedData = applyCuratedJSON(cur, parsed, stageID, preHITL)
				feedSummary = firstNonEmpty(parsed.FeedSummary, parsed.ReplyMD)
				if res.ProfileID != "" {
					updatedBy = "pm:" + res.ProfileID
				}
			}
		}
	}

	if feedSummary == "" {
		updatedData, feedSummary = buildDeterministicPMUpdate(cur, stageID, stageKind, trimmedOutcome, nextHint, openFindingLines, preHITL)
		updatedBy = "pm:deterministic"
	}

	maxBytes := effectiveMaxContextBytes(cfg, st.playbook)
	snap := domain.SharedContextSnapshot{
		RoomID:       room.ID,
		RunID:        st.run.ID,
		UpdatedBy:    updatedBy,
		TriggerStage: stageID,
		Summary:      compactOneLine(feedSummary, 220),
		Data:         updatedData,
		RenderedMD:   RenderSharedContextMD(updatedData, maxBytes),
		NeutralMD:    RenderNeutralReviewerContextMD(updatedData, maxBytes),
	}
	if err := e.store.SaveSharedContextNextVersion(saveCtx, &snap); err == nil {
		st.setSharedContext(&snap)
		e.emitEvent(domain.SSEEvent{Type: "context.updated", RoomID: room.ID, Payload: snap})
	}

	if e.tracer != nil {
		pmEnded := time.Now().UTC()
		e.tracer.RecordSpan(saveCtx, domain.TraceSpan{
			TraceID:      st.run.ID,
			RunID:        st.run.ID,
			RoomID:       room.ID,
			ParentSpanID: st.run.ID,
			SpanKind:     domain.SpanKindPMCurate,
			Name:         "pm.curate." + stageID,
			RoleID:       "pm",
			ProfileID:    updatedBy,
			Status:       domain.SpanStatusOK,
			StartedAt:    pmStarted.Format(time.RFC3339Nano),
			EndedAt:      pmEnded.Format(time.RFC3339Nano),
			DurationMs:   pmEnded.Sub(pmStarted).Milliseconds(),
			Attributes: map[string]any{
				"trigger_stage": stageID,
				"stage_kind":    stageKind,
				"pre_hitl":      preHITL,
				"deterministic": updatedBy == "pm:deterministic",
			},
		}, &domain.TracePayload{
			Output: feedSummary + "\n\n" + snap.RenderedMD,
		})
	}

	badge := "pm · context"
	if preHITL {
		badge = "pm · pre-hitl"
	}
	if pmActor, err := e.ensurePMActor(saveCtx); err == nil {
		msg := domain.RoomMessage{
			RoomID:      room.ID,
			RunID:       st.run.ID,
			MessageKind: domain.MsgKindPM,
			ActorID:     pmActor.ID,
			AuthorBadge: badge,
			SummaryMD:   feedSummary,
			CreatedVia:  "runtime",
		}
		if err := e.store.AddMessage(saveCtx, &msg); err == nil {
			e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: room.ID, Payload: msg})
		}
	}
}

func buildPMStagePrompt(
	room domain.Room,
	pb playbook.Playbook,
	cur domain.SharedContextData,
	stageID, stageKind, trimmedOutcome, nextHint string,
	openFindings []string,
	preHITL bool,
) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Room: %s (%s)\nPlaybook: %s\nStage Finished: %s (kind=%s, preHITL=%t)\n\n",
		room.Title, room.ID, pb.ID, stageID, stageKind, preHITL)
	fmt.Fprintf(&sb, "Current Shared Context JSON:\n%s\n\n", mustJSONString(cur))
	if trimmedOutcome != "" {
		fmt.Fprintf(&sb, "Stage Outcome Excerpt:\n%s\n\n", trimmedOutcome)
	}
	if len(openFindings) > 0 {
		fmt.Fprintf(&sb, "Open Debate Findings:\n- %s\n\n", strings.Join(openFindings, "\n- "))
	}
	if nextHint != "" {
		fmt.Fprintf(&sb, "Routing / Feedback Hint:\n%s\n\n", nextHint)
	}
	sb.WriteString(`Respond with ONLY JSON matching:
{
  "goalConventions": "concise goal & conventions",
  "agreedDecisions": ["short bullet decision/constraint"],
  "progressEntry": "[stage_id] 1-line summary of what changed",
  "keyFindings": ["concise open risk or verified finding"],
  "nextHandoff": "1-2 sentences telling next agent or HITL reviewer what to focus on",
  "feedSummary": "3-5 short lines for humans summarizing progress and next step"
}`)
	return sb.String()
}

func parsePMCuratedJSON(raw string) (pmCuratedJSON, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return pmCuratedJSON{}, false
	}
	var out pmCuratedJSON
	if json.Unmarshal([]byte(trimmed), &out) == nil && (out.ProgressEntry != "" || out.FeedSummary != "" || out.ReplyMD != "") {
		return out, true
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		if json.Unmarshal([]byte(trimmed[start:end+1]), &out) == nil && (out.ProgressEntry != "" || out.FeedSummary != "" || out.ReplyMD != "") {
			return out, true
		}
	}
	return pmCuratedJSON{}, false
}

func applyCuratedJSON(cur domain.SharedContextData, parsed pmCuratedJSON, stageID string, preHITL bool) domain.SharedContextData {
	next := cur
	if strings.TrimSpace(parsed.GoalConventions) != "" {
		next.GoalConventions = strings.TrimSpace(parsed.GoalConventions)
	}
	if len(parsed.AgreedDecisions) > 0 {
		next.AgreedDecisions = dedupeStringsClean(parsed.AgreedDecisions)
	}
	if entry := strings.TrimSpace(parsed.ProgressEntry); entry != "" {
		next.ProgressTimeline = appendBounded(next.ProgressTimeline, entry, pmMaxTimelineEntries)
	} else if preHITL {
		next.ProgressTimeline = appendBounded(next.ProgressTimeline, fmt.Sprintf("[%s] Prepared pre-HITL decision brief", stageID), pmMaxTimelineEntries)
	}
	if len(parsed.KeyFindings) > 0 {
		next.KeyFindings = dedupeStringsClean(parsed.KeyFindings)
	}
	if nh := strings.TrimSpace(parsed.NextHandoff); nh != "" {
		next.NextHandoff = nh
	}
	return next
}

func buildDeterministicPMUpdate(
	cur domain.SharedContextData,
	stageID, stageKind, trimmedOutcome, nextHint string,
	openFindings []string,
	preHITL bool,
) (domain.SharedContextData, string) {
	next := cur
	if strings.TrimSpace(next.GoalConventions) == "" {
		next.GoalConventions = "Active Workmesh DAG execution"
	}
	digest := compactOneLine(firstNonEmpty(trimmedOutcome, nextHint, fmt.Sprintf("%s completed", stageKind)), 140)
	entry := fmt.Sprintf("[%s · %s] %s", stageID, stageKind, digest)
	next.ProgressTimeline = appendBounded(next.ProgressTimeline, entry, pmMaxTimelineEntries)

	var retained []string
	for _, existing := range next.KeyFindings {
		if HasFindingSeverityPrefix(existing) {
			continue
		}
		retained = append(retained, existing)
	}
	for i, fl := range openFindings {
		if i >= 5 {
			break
		}
		retained = append(retained, fl)
	}
	next.KeyFindings = dedupeStringsClean(retained)

	if preHITL {
		next.NextHandoff = fmt.Sprintf("Human HITL review at `%s`: review latest artifact & %d open finding(s), then Approve or message `@role`/`@pm`.", stageID, len(openFindings))
	} else if strings.TrimSpace(nextHint) != "" {
		next.NextHandoff = compactOneLine(nextHint, 200)
	} else {
		next.NextHandoff = fmt.Sprintf("Proceed to downstream stage after `%s`.", stageID)
	}

	var feed strings.Builder
	if preHITL {
		fmt.Fprintf(&feed, "**@pm Pre-HITL Brief (`%s`)**\n", stageID)
		fmt.Fprintf(&feed, "- **Completed:** %d timeline step(s) | **Open Risks:** %d\n", len(next.ProgressTimeline), len(openFindings))
		if len(next.AgreedDecisions) > 0 {
			fmt.Fprintf(&feed, "- **Decisions:** %s\n", strings.Join(limitSlice(next.AgreedDecisions, 3), "; "))
		}
		fmt.Fprintf(&feed, "- **Action:** %s", next.NextHandoff)
	} else {
		fmt.Fprintf(&feed, "**@pm Update (`%s` · `%s`)**\n", stageID, stageKind)
		fmt.Fprintf(&feed, "- **Outcome:** %s\n", digest)
		if len(openFindings) > 0 {
			fmt.Fprintf(&feed, "- **Open Findings:** %d\n", len(openFindings))
		}
		fmt.Fprintf(&feed, "- **Handoff:** %s", next.NextHandoff)
	}
	return next, feed.String()
}

// UpdateSharedContext explicitly saves a curated Shared Context snapshot and broadcasts context.updated.
func (e *Engine) UpdateSharedContext(
	ctx context.Context,
	roomID, updatedBy, summary string,
	data domain.SharedContextData,
) (domain.SharedContextSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.store == nil {
		return domain.SharedContextSnapshot{}, fmt.Errorf("engine store not initialized")
	}
	room, err := e.store.GetRoom(ctx, roomID)
	if err != nil {
		return domain.SharedContextSnapshot{}, err
	}
	pb, _ := e.GetPlaybook(room.PlaybookID)
	maxBytes := effectiveMaxContextBytes(e.snapshotConfig(), pb)

	if strings.TrimSpace(updatedBy) == "" {
		updatedBy = "user"
	}
	if strings.TrimSpace(summary) == "" {
		summary = "Shared Context updated"
	}
	snap := domain.SharedContextSnapshot{
		RoomID:       roomID,
		UpdatedBy:    updatedBy,
		TriggerStage: "manual_update",
		Summary:      summary,
		Data:         data,
		RenderedMD:   RenderSharedContextMD(data, maxBytes),
		NeutralMD:    RenderNeutralReviewerContextMD(data, maxBytes),
	}
	if err := e.store.SaveSharedContextNextVersion(ctx, &snap); err != nil {
		return domain.SharedContextSnapshot{}, err
	}
	e.emitEvent(domain.SSEEvent{Type: "context.updated", RoomID: roomID, Payload: snap})
	return snap, nil
}

// HandlePMChat processes a 2-way `@pm` / `@orchestrator` message cleanly without starting or restarting any DAG run.
func (e *Engine) HandlePMChat(ctx context.Context, roomID, userText, source string) (*domain.SharedContextSnapshot, *domain.RoomMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.store == nil {
		return nil, nil, fmt.Errorf("engine store not initialized")
	}
	room, err := e.store.GetRoom(ctx, roomID)
	if err != nil {
		return nil, nil, err
	}
	pb, _ := e.GetPlaybook(room.PlaybookID)
	cfg := e.snapshotConfig()

	latest, _ := e.store.GetLatestSharedContext(ctx, roomID)
	var cur domain.SharedContextData
	if latest != nil {
		cur = latest.Data
	} else {
		cur.GoalConventions = firstNonEmpty(room.Title, room.PlaybookID)
		if cfg != nil && cfg.AgentsDir != "" {
			cur.PlaybookSharedMD = playbook.LoadPlaybookSharedContext(cfg.AgentsDir, room.PlaybookID)
		}
	}

	cleanedMsg := stripLeadingPMToken(userText)
	if cleanedMsg == "" {
		cleanedMsg = strings.TrimSpace(userText)
	}
	findings, _ := e.store.ListFindings(ctx, roomID)
	openCount := 0
	for _, f := range findings {
		if f.Status == domain.FindingOpen || f.Status == domain.FindingNeedsHITL {
			openCount++
		}
	}

	var replyText string
	nextData := cur
	contextChanged := latest == nil
	updatedBy := "pm:chat"

	e.cfgMu.RLock()
	invoker := e.pmInvoker
	e.cfgMu.RUnlock()

	if invoker != nil {
		pmCtx, cancel := context.WithTimeout(ctx, defaultPMTimeout)
		chatPrompt := fmt.Sprintf(
			"Room: %s (%s)\nStatus: %s | Open Findings: %d\nCurrent Shared Context:\n%s\n\nUser wrote to @pm:\n%s\n\n"+
				"Reply with ONLY JSON: {\"goalConventions\":\"...\",\"agreedDecisions\":[...],\"progressEntry\":\"\",\"keyFindings\":[...],\"nextHandoff\":\"...\",\"replyMd\":\"3-5 line answer to the user\"}",
			room.Title, room.ID, room.Status, openCount, mustJSONString(cur), cleanedMsg,
		)
		res, invErr := invoker.Invoke(pmCtx, PMInvokeRequest{
			Playbook:     pb,
			Room:         room,
			SystemPrompt: "You are @pm. Answer status questions concisely or incorporate user constraints into Shared Context. Never claim stages ran unless timeline shows them. Return JSON only.",
			Prompt:       chatPrompt,
		})
		cancel()
		if invErr == nil {
			if parsed, ok := parsePMCuratedJSON(res.RawOutput); ok {
				replyText = firstNonEmpty(parsed.ReplyMD, parsed.FeedSummary)
				applied := applyCuratedJSON(cur, parsed, "pm_chat", false)
				if mustJSONString(applied) != mustJSONString(cur) {
					nextData = applied
					contextChanged = true
				}
				if res.ProfileID != "" {
					updatedBy = "pm:" + res.ProfileID
				}
			}
		}
	}

	if replyText == "" {
		isPureQuestion := looksLikePMStatusQuery(cleanedMsg)
		if !isPureQuestion && cleanedMsg != "" {
			nextData.NotesFromUsers = dedupeStringsClean(append(nextData.NotesFromUsers, cleanedMsg))
			nextData.ProgressTimeline = appendBounded(nextData.ProgressTimeline, fmt.Sprintf("[user->@pm] %s", compactOneLine(cleanedMsg, 120)), pmMaxTimelineEntries)
			contextChanged = true
		}

		var sb strings.Builder
		if !isPureQuestion && cleanedMsg != "" {
			fmt.Fprintf(&sb, "**@pm Noted & Synced to Shared Context**\n")
			fmt.Fprintf(&sb, "- **Constraint/Note:** %s\n", compactOneLine(cleanedMsg, 180))
		} else {
			fmt.Fprintf(&sb, "**@pm Status Brief (`%s`)**\n", room.Status)
		}
		fmt.Fprintf(&sb, "- **Timeline:** %d step(s) recorded | **Open Findings:** %d\n", len(nextData.ProgressTimeline), openCount)
		if nh := strings.TrimSpace(nextData.NextHandoff); nh != "" {
			fmt.Fprintf(&sb, "- **Next Handoff:** %s", nh)
		}
		replyText = sb.String()
	}

	var savedSnap *domain.SharedContextSnapshot
	if contextChanged {
		maxBytes := effectiveMaxContextBytes(cfg, pb)
		snap := domain.SharedContextSnapshot{
			RoomID:       roomID,
			UpdatedBy:    updatedBy,
			TriggerStage: firstNonEmpty(source, "pm_chat"),
			Summary:      compactOneLine(replyText, 220),
			Data:         nextData,
			RenderedMD:   RenderSharedContextMD(nextData, maxBytes),
			NeutralMD:    RenderNeutralReviewerContextMD(nextData, maxBytes),
		}
		if err := e.store.SaveSharedContextNextVersion(ctx, &snap); err == nil {
			savedSnap = &snap
			e.emitEvent(domain.SSEEvent{Type: "context.updated", RoomID: roomID, Payload: snap})
		}
	} else {
		savedSnap = latest
	}

	pmActor, err := e.ensurePMActor(ctx)
	if err != nil {
		return savedSnap, nil, err
	}
	msg := domain.RoomMessage{
		RoomID:      roomID,
		MessageKind: domain.MsgKindPM,
		ActorID:     pmActor.ID,
		AuthorBadge: "pm · chat",
		SummaryMD:   replyText,
		CreatedVia:  "runtime",
	}
	if err := e.store.AddMessage(ctx, &msg); err != nil {
		return savedSnap, nil, err
	}
	e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: roomID, Payload: msg})
	return savedSnap, &msg, nil
}

// RollupChildToParentContext folds key decisions, findings, and timeline outcomes from a completed
// batch child room back into the parent room's Shared Context (non-fatal).
func (e *Engine) RollupChildToParentContext(ctx context.Context, parentRoomID, childRoomID string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if e == nil || e.store == nil || parentRoomID == "" || childRoomID == "" {
		return
	}
	parentRoom, err := e.store.GetRoom(ctx, parentRoomID)
	if err != nil {
		return
	}
	pb, _ := e.GetPlaybook(parentRoom.PlaybookID)
	cfg := e.snapshotConfig()
	if !isOrchestratorEnabled(cfg, pb) {
		return
	}
	childRoom, err := e.store.GetRoom(ctx, childRoomID)
	if err != nil {
		return
	}

	parentLatest, _ := e.store.GetLatestSharedContext(ctx, parentRoomID)
	var parentData domain.SharedContextData
	if parentLatest != nil {
		parentData = parentLatest.Data
	} else {
		parentData.GoalConventions = firstNonEmpty(parentRoom.Title, parentRoom.PlaybookID)
	}

	childLatest, _ := e.store.GetLatestSharedContext(ctx, childRoomID)
	childLabel := firstNonEmpty(childRoom.Title, childRoom.ID)
	if childLatest != nil {
		parentData.AgreedDecisions = dedupeStringsClean(append(parentData.AgreedDecisions, childLatest.Data.AgreedDecisions...))
		parentData.KeyFindings = dedupeStringsClean(append(parentData.KeyFindings, childLatest.Data.KeyFindings...))
		rollupSummary := firstNonEmpty(childLatest.Summary, childLatest.Data.NextHandoff, "completed")
		parentData.ProgressTimeline = appendBounded(
			parentData.ProgressTimeline,
			fmt.Sprintf("[child:%s] %s", childLabel, compactOneLine(rollupSummary, 140)),
			pmMaxTimelineEntries,
		)
	} else {
		parentData.ProgressTimeline = appendBounded(
			parentData.ProgressTimeline,
			fmt.Sprintf("[child:%s] Status %s", childLabel, childRoom.Status),
			pmMaxTimelineEntries,
		)
	}
	parentData.NextHandoff = fmt.Sprintf("Rolled up batch item `%s`; continue remaining batch items.", childLabel)

	maxBytes := effectiveMaxContextBytes(cfg, pb)
	snap := domain.SharedContextSnapshot{
		RoomID:       parentRoomID,
		UpdatedBy:    "pm:batch-rollup",
		TriggerStage: "batch_rollup:" + childRoomID,
		Summary:      fmt.Sprintf("Rolled up child %s", childLabel),
		Data:         parentData,
		RenderedMD:   RenderSharedContextMD(parentData, maxBytes),
		NeutralMD:    RenderNeutralReviewerContextMD(parentData, maxBytes),
	}
	if err := e.store.SaveSharedContextNextVersion(ctx, &snap); err == nil {
		e.emitEvent(domain.SSEEvent{Type: "context.updated", RoomID: parentRoomID, Payload: snap})
	}

	if pmActor, err := e.ensurePMActor(ctx); err == nil {
		msg := domain.RoomMessage{
			RoomID:      parentRoomID,
			MessageKind: domain.MsgKindPM,
			ActorID:     pmActor.ID,
			AuthorBadge: "pm · batch-rollup",
			SummaryMD: fmt.Sprintf("**@pm Batch Rollup (`%s`)**\n- **Status:** %s\n- **Summary:** %s",
				childLabel, childRoom.Status, compactOneLine(snap.Summary, 160)),
			CreatedVia: "runtime",
		}
		if err := e.store.AddMessage(ctx, &msg); err == nil {
			e.emitEvent(domain.SSEEvent{Type: "message.created", RoomID: parentRoomID, Payload: msg})
		}
	}
}

func stripLeadingPMToken(text string) string {
	trimmed := strings.TrimSpace(text)
	for _, tok := range []string{"@orchestrator", "@pm", "@ORCHESTRATOR", "@PM"} {
		if strings.HasPrefix(trimmed, tok) {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, tok))
			rest = strings.TrimLeft(rest, ":,- ")
			return strings.TrimSpace(rest)
		}
	}
	return trimmed
}

func looksLikePMStatusQuery(text string) bool {
	low := strings.ToLower(strings.TrimSpace(text))
	if low == "" {
		return true
	}
	if strings.HasSuffix(low, "?") {
		return true
	}
	for _, kw := range []string{"status", "progress", "update", "tiến độ", "tới đâu", "xong chưa", "gì rồi"} {
		if strings.Contains(low, kw) && len(low) < 80 {
			return true
		}
	}
	return false
}

func compactOneLine(s string, maxLen int) string {
	fields := strings.Fields(s)
	joined := strings.Join(fields, " ")
	if maxLen > 0 && len(joined) > maxLen {
		return truncateRunesClean(joined, maxLen) + "..."
	}
	return joined
}

func appendBounded(list []string, item string, max int) []string {
	t := strings.TrimSpace(item)
	if t == "" {
		return list
	}
	out := append(list, t)
	if max > 0 && len(out) > max {
		out = out[len(out)-max:]
	}
	return out
}

func dedupeStringsClean(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func limitSlice(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	return in[len(in)-n:]
}

// HasFindingSeverityPrefix checks whether a SharedContext finding bullet starts with an auto-extracted finding severity tag.
func HasFindingSeverityPrefix(s string) bool {
	trimmed := strings.TrimSpace(s)
	for _, pfx := range []string{
		"[" + domain.SeverityHallucination + "]",
		"[" + domain.SeverityMustFix + "]",
		"[" + domain.SeverityRisk + "]",
		"[" + domain.SeverityJudgmentCall + "]",
		"[NOTE]",
	} {
		if strings.HasPrefix(trimmed, pfx) {
			return true
		}
	}
	return false
}

func mustJSONString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
