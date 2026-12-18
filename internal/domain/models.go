package domain

// Actor kinds
const (
	ActorHuman  = "human"
	ActorAgent  = "agent"
	ActorSystem = "system"
)

// Room statuses
const (
	RoomIntake      = "INTAKE"
	RoomRunning     = "RUNNING"
	RoomWaitingHITL = "WAITING_HITL"
	RoomApproved    = "APPROVED"
	RoomMerged      = "MERGED"
	RoomFailed      = "FAILED"
)

// Workspace modes
const (
	WorkspaceScratchRO   = "scratch_ro"
	WorkspaceGitWorktree = "git_worktree"
)

// Run trigger kinds & statuses
const (
	TriggerInitialDAG      = "INITIAL_DAG"
	TriggerMentionRevision = "MENTION_REVISION"
	TriggerManualStage     = "MANUAL_STAGE"
	TriggerBatchChild      = "BATCH_CHILD"
	TriggerResume          = "RESUME"

	RunRunning        = "RUNNING"
	RunWaitingHITL    = "WAITING_HITL"
	RunFinishingEarly = "FINISHING_EARLY"
	RunInterrupted    = "INTERRUPTED"
	RunCompleted      = "COMPLETED"
	RunFailed         = "FAILED"
	RunCancelled      = "CANCELLED"
)

// StageExecution statuses
const (
	StagePending       = "PENDING"
	StageRunning       = "RUNNING"
	StageSucceeded     = "SUCCEEDED"
	StageFailed        = "FAILED"
	StageSkipped       = "SKIPPED"
	StageEarlyFinished = "EARLY_FINISHED"
)

// ExecutionAttempt statuses
const (
	AttemptRunning   = "RUNNING"
	AttemptSucceeded = "SUCCEEDED"
	AttemptFailed    = "FAILED"
	AttemptTimedOut  = "TIMED_OUT"
	AttemptCancelled = "CANCELLED"
)

// DebateFinding severities, statuses & verdicts
const (
	SeverityHallucination = "HALLUCINATION"
	SeverityMustFix       = "MUST_FIX"
	SeverityRisk          = "RISK"
	SeverityJudgmentCall  = "JUDGMENT_CALL"

	FindingOpen               = "OPEN"
	FindingFixed              = "FIXED"
	FindingRejectedWithReason = "REJECTED_WITH_REASON"
	FindingNeedsHITL          = "NEEDS_HITL"
	FindingResolvedByHITL     = "RESOLVED_BY_HITL"

	VerdictAccepted   = "ACCEPTED"
	VerdictDismissed  = "DISMISSED"
	VerdictOverridden = "OVERRIDDEN"

	// RoomMessage kinds (Thread vs Worker vs Gate cards)
	MsgKindHuman        = "human"
	MsgKindSteer        = "steer"
	MsgKindLead         = "lead"
	MsgKindPM           = "pm"
	MsgKindWorkerReport = "worker_report"
	MsgKindGateResult   = "gate_result"
	MsgKindSystem       = "system"

	// Trace span kinds & statuses (Unified Tracer)
	SpanKindRun           = "run"
	SpanKindStage         = "stage"
	SpanKindLeadRound     = "lead_round"
	SpanKindLeadTool      = "lead_tool"
	SpanKindAttempt       = "attempt"
	SpanKindSystem0Gate   = "system0_gate"
	SpanKindSystem1Router = "system1_router"
	SpanKindPMCurate      = "pm_curate"
	SpanKindHumanSteer    = "human_steer"

	SpanStatusOK       = "OK"
	SpanStatusError    = "ERROR"
	SpanStatusFallback = "FALLBACK"
	SpanStatusSkipped  = "SKIPPED"
)

type Actor struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	Slug             string `json:"slug"`
	DisplayName      string `json:"displayName"`
	RuntimeProfileID string `json:"runtimeProfileId,omitempty"`
	CreatedAt        string `json:"createdAt"`
}

type Room struct {
	ID              string         `json:"id"`
	ParentRoomID    string         `json:"parentRoomId,omitempty"`
	BatchOrder      int            `json:"batchOrder"`
	PlaybookID      string         `json:"playbookId"`
	Title           string         `json:"title"`
	Status          string         `json:"status"`
	WorkspaceMode   string         `json:"workspaceMode"`
	RepoPath        string         `json:"repoPath,omitempty"`
	BaseBranch      string         `json:"baseBranch,omitempty"`
	BranchName      string         `json:"branchName,omitempty"`
	WorktreePath    string         `json:"worktreePath,omitempty"`
	IsolatedGitMeta bool           `json:"isolatedGitMeta"`
	ExternalRefType string         `json:"externalRefType,omitempty"`
	ExternalRefID   string         `json:"externalRefId,omitempty"`
	MezonChannelID  string         `json:"mezonChannelId,omitempty"`
	MeworkJobID     string         `json:"meworkJobId,omitempty"`
	ContextMetaJSON string         `json:"-"`
	ContextMeta     map[string]any `json:"contextMeta"`
	CreatedAt       string         `json:"createdAt"`
	UpdatedAt       string         `json:"updatedAt"`
}

type EvidenceItem struct {
	ID           string         `json:"id"`
	RoomID       string         `json:"roomId"`
	EvKey        string         `json:"evKey"`
	SourceKind   string         `json:"sourceKind"`
	Title        string         `json:"title"`
	SourceURL    string         `json:"sourceUrl,omitempty"`
	ContentText  string         `json:"contentText"`
	SHA256       string         `json:"sha256"`
	MetadataJSON string         `json:"-"`
	Metadata     map[string]any `json:"metadata"`
	CreatedAt    string         `json:"createdAt"`
}

type ResumeCursor struct {
	StageID         string   `json:"stage_id"`
	OuterLoop       int      `json:"outer_loop"`
	InnerLoop       int      `json:"inner_loop"`
	CompletedNodes  []string `json:"completed_nodes"`
	LastFeedback    string   `json:"last_feedback,omitempty"`
	PausedAtHitlID  string   `json:"paused_at_hitl_id,omitempty"`
	ActiveChildRoom string   `json:"active_child_room,omitempty"`
}

type Run struct {
	ID               string       `json:"id"`
	RoomID           string       `json:"roomId"`
	TriggerKind      string       `json:"triggerKind"`
	TriggerPrompt    string       `json:"triggerPrompt,omitempty"`
	Status           string       `json:"status"`
	CurrentStageID   string       `json:"currentStageId,omitempty"`
	ResumeCursorJSON string       `json:"-"`
	ResumeCursor     ResumeCursor `json:"resumeCursor"`
	StartedAt        string       `json:"startedAt"`
	FinishedAt       string       `json:"finishedAt,omitempty"`
}

type StageExecution struct {
	ID               string   `json:"id"`
	RunID            string   `json:"runId"`
	RoomID           string   `json:"roomId"`
	StageID          string   `json:"stageId"`
	StageKind        string   `json:"stageKind"`
	OuterLoopIndex    int      `json:"outerLoopIndex"`
	InnerLoopIndex    int      `json:"innerLoopIndex"`
	ParentStageExecID string   `json:"parentStageExecId,omitempty"`
	TaskSummary       string   `json:"taskSummary,omitempty"`
	RoleID            string   `json:"roleId,omitempty"`
	ActorID          string   `json:"actorId,omitempty"`
	Status           string   `json:"status"`
	GateVerdictJSON  string   `json:"gateVerdictJson,omitempty"`
	CitationsJSON    string   `json:"-"`
	Citations        []string `json:"citations"`
	MissingCitesJSON string   `json:"-"`
	MissingCites     []string `json:"missingCites"`
	StartedAt        string   `json:"startedAt"`
	FinishedAt       string   `json:"finishedAt,omitempty"`
}

type ExecutionAttempt struct {
	ID               string  `json:"id"`
	StageExecID      string  `json:"stageExecId"`
	RunID            string  `json:"runId"`
	RoomID           string  `json:"roomId"`
	AttemptNumber    int     `json:"attemptNumber"`
	ProfileID        string  `json:"profileId"`
	ExecutorType     string  `json:"executorType"`
	ModelName        string  `json:"modelName,omitempty"`
	WorkerID         string  `json:"workerId"`
	FallbackReason   string  `json:"fallbackReason,omitempty"`
	AttemptTokenHash string  `json:"-"`
	ExitCode         *int    `json:"exitCode,omitempty"`
	Status           string  `json:"status"`
	RawOutputText    string  `json:"rawOutputText,omitempty"`
	StructuredJSON   string  `json:"structuredJson,omitempty"`
	DurationMs       int64   `json:"durationMs"`
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	CostUSD          float64 `json:"costUsd"`
	ErrorMessage     string  `json:"errorMessage,omitempty"`
	StartedAt        string  `json:"startedAt"`
	FinishedAt       string  `json:"finishedAt,omitempty"`
}

type DecisionGateLog struct {
	ID              string  `json:"id"`
	StageExecID     string  `json:"stageExecId"`
	RoomID          string  `json:"roomId"`
	Provider        string  `json:"provider"`
	StateHash       string  `json:"stateHash"`
	StateTokensEst  int64   `json:"stateTokensEst"`
	LongContextUsed bool    `json:"longContextUsed"`
	QuestionsJSON   string  `json:"questionsJson"`
	AnswersJSON     string  `json:"answersJson"`
	ChosenRoute     string  `json:"chosenRoute"`
	MinConfidence   float64 `json:"minConfidence"`
	LatencyMs       int64   `json:"latencyMs"`
	InputTokens     int64   `json:"inputTokens"`
	CostUSD         float64 `json:"costUsd"`
	CreatedAt       string  `json:"createdAt"`
}

type RoomMessage struct {
	ID           int64    `json:"id"`
	RoomID       string   `json:"roomId"`
	RunID             string   `json:"runId,omitempty"`
	StageExecID       string   `json:"stageExecId,omitempty"`
	ParentStageExecID string   `json:"parentStageExecId,omitempty"`
	MessageKind       string   `json:"messageKind,omitempty"`
	ActorID           string   `json:"actorId"`
	ActorSlug    string   `json:"actorSlug,omitempty"`
	ActorName    string   `json:"actorName,omitempty"`
	ActorKind    string   `json:"actorKind,omitempty"`
	AuthorBadge  string   `json:"authorBadge,omitempty"`
	SummaryMD    string   `json:"summaryMd"`
	MentionsJSON string   `json:"-"`
	Mentions     []string `json:"mentions"`
	CreatedVia   string   `json:"createdVia"`
	CreatedAt    string   `json:"createdAt"`
}

type Artifact struct {
	ID              string `json:"id"`
	RoomID          string `json:"roomId"`
	RunID           string `json:"runId"`
	ArtifactKey     string `json:"artifactKey"`
	Version         int    `json:"version"`
	Title           string `json:"title"`
	Format          string `json:"format"`
	ContentMD       string `json:"contentMd"`
	BaseEvKey       string `json:"baseEvKey,omitempty"`
	GitSHA          string `json:"gitSha,omitempty"`
	ProducedByActor string `json:"producedByActor"`
	ChangeNote      string `json:"changeNote,omitempty"`
	CreatedAt       string `json:"createdAt"`
}

type DebateFinding struct {
	ID               string   `json:"id"`
	RoomID           string   `json:"roomId"`
	RunID            string   `json:"runId"`
	ArtifactKey      string   `json:"artifactKey"`
	ArtifactVersion  int      `json:"artifactVersion"`
	RaisedByRole     string   `json:"raisedByRole"`
	RaisedByModel    string   `json:"raisedByModel,omitempty"`
	TargetRole       string   `json:"targetRole"`
	TargetModel      string   `json:"targetModel,omitempty"`
	Severity         string   `json:"severity"`
	Title            string   `json:"title"`
	CritiqueMD       string   `json:"critiqueMd"`
	EvidenceKeysJSON string   `json:"-"`
	EvidenceKeys     []string `json:"evidenceKeys"`
	OptionALabel     string   `json:"optionALabel,omitempty"`
	OptionBLabel     string   `json:"optionBLabel,omitempty"`
	Status           string   `json:"status"`
	HumanVerdict     string   `json:"humanVerdict,omitempty"`
	ResolutionNote   string   `json:"resolutionNote,omitempty"`
	ResolvedInVer    *int     `json:"resolvedInVer,omitempty"`
	CreatedAt        string   `json:"createdAt"`
	UpdatedAt        string   `json:"updatedAt"`
}

type HitlDecision struct {
	ID             int64  `json:"id"`
	RoomID         string `json:"roomId"`
	DecisionKind   string `json:"decisionKind"`
	FindingID      string `json:"findingId,omitempty"`
	ChosenOption   string `json:"chosenOption,omitempty"`
	Note           string `json:"note,omitempty"`
	SyncResultJSON string `json:"syncResultJson,omitempty"`
	CreatedAt      string `json:"createdAt"`
}

type Worker struct {
	ID               string   `json:"id"`
	DisplayName      string   `json:"displayName"`
	EndpointURL      string   `json:"endpointUrl,omitempty"`
	CapabilitiesJSON string   `json:"-"`
	Capabilities     []string `json:"capabilities"`
	Status           string   `json:"status"`
	LastHeartbeatAt  string   `json:"lastHeartbeatAt"`
}

type ModelROIRow struct {
	ReviewerModel           string  `json:"reviewerModel"`
	AuthorModel             string  `json:"authorModel"`
	TotalFindings           int     `json:"totalFindings"`
	AcceptedCriticalCount   int     `json:"acceptedCriticalCount"`
	FrictionRejectedCount   int     `json:"frictionRejectedCount"`
	FrictionRate            float64 `json:"frictionRate"`
	ReviewerCostUSD         float64 `json:"reviewerCostUsd"`
	AcceptedCriticalPerUSD  float64 `json:"acceptedCriticalPerUsd"`
}

type SharedContextData struct {
	GoalConventions  string   `json:"goalConventions"`
	AgreedDecisions  []string `json:"agreedDecisions"`
	ProgressTimeline []string `json:"progressTimeline"`
	KeyFindings      []string `json:"keyFindings"`
	NextHandoff      string   `json:"nextHandoff"`
	PlaybookSharedMD string   `json:"playbookSharedMd,omitempty"`
	NotesFromUsers   []string `json:"notesFromUsers,omitempty"`
}

type SharedContextSnapshot struct {
	ID           string            `json:"id"`
	RoomID       string            `json:"roomId"`
	RunID        string            `json:"runId,omitempty"`
	Version      int               `json:"version"`
	UpdatedBy    string            `json:"updatedBy"`
	TriggerStage string            `json:"triggerStage,omitempty"`
	Summary      string            `json:"summary"`
	Data         SharedContextData `json:"data"`
	RenderedMD   string            `json:"renderedMd"`
	NeutralMD    string            `json:"neutralMd"`
	CreatedAt    string            `json:"createdAt"`
}

type RoomDetail struct {
	Room                 Room                    `json:"room"`
	ChildRooms           []Room                  `json:"childRooms"`
	Actors               []Actor                 `json:"actors"`
	Evidence             []EvidenceItem          `json:"evidence"`
	Runs                 []Run                   `json:"runs"`
	Executions           []StageExecution        `json:"executions"`
	Attempts             []ExecutionAttempt      `json:"attempts"`
	DecisionGateLogs     []DecisionGateLog       `json:"decisionGateLogs"`
	Messages             []RoomMessage           `json:"messages"`
	Artifacts            []Artifact              `json:"artifacts"`
	DebateFindings       []DebateFinding         `json:"debateFindings"`
	HitlDecisions        []HitlDecision          `json:"hitlDecisions"`
	SharedContext        *SharedContextSnapshot  `json:"sharedContext,omitempty"`
	SharedContextHistory []SharedContextSnapshot `json:"sharedContextHistory"`
}

type SSEEvent struct {
	Type    string `json:"type"`
	RoomID  string `json:"roomId"`
	Payload any    `json:"payload"`
}

type TraceSpan struct {
	ID                string         `json:"id"`
	TraceID           string         `json:"traceId"`
	RunID             string         `json:"runId"`
	RoomID            string         `json:"roomId"`
	ParentSpanID      string         `json:"parentSpanId,omitempty"`
	StageExecID       string         `json:"stageExecId,omitempty"`
	AttemptID         string         `json:"attemptId,omitempty"`
	SpanKind          string         `json:"spanKind"`
	Name              string         `json:"name"`
	RoleID            string         `json:"roleId,omitempty"`
	ProfileID         string         `json:"profileId,omitempty"`
	ExecutorType      string         `json:"executorType,omitempty"`
	ModelName         string         `json:"modelName,omitempty"`
	Status            string         `json:"status"`
	StartedAt         string         `json:"startedAt"`
	EndedAt           string         `json:"endedAt"`
	DurationMs        int64          `json:"durationMs"`
	TTFTMs            int64          `json:"ttftMs,omitempty"`
	ColdStartMs       int64          `json:"coldStartMs,omitempty"`
	InputTokens       int64          `json:"inputTokens,omitempty"`
	CachedInputTokens int64          `json:"cachedInputTokens,omitempty"`
	OutputTokens      int64          `json:"outputTokens,omitempty"`
	ReasoningTokens   int64          `json:"reasoningTokens,omitempty"`
	CostUSD           float64        `json:"costUsd,omitempty"`
	AttributesJSON    string         `json:"-"`
	Attributes        map[string]any `json:"attributes,omitempty"`
	PayloadRef        string         `json:"payloadRef,omitempty"`
	ErrorMessage      string         `json:"errorMessage,omitempty"`
}

type TracePayload struct {
	Ref          string         `json:"ref"`
	SpanID       string         `json:"spanId"`
	RunID        string         `json:"runId"`
	RoomID       string         `json:"roomId"`
	SpanKind     string         `json:"spanKind"`
	Name         string         `json:"name"`
	Timestamp    string         `json:"timestamp"`
	SystemPrompt string         `json:"systemPrompt,omitempty"`
	Prompt       string         `json:"prompt,omitempty"`
	ToolArgs     string         `json:"toolArgs,omitempty"`
	ToolOutput   string         `json:"toolOutput,omitempty"`
	Output       string         `json:"output,omitempty"`
	Stderr       string         `json:"stderr,omitempty"`
	HTTPStatus   int            `json:"httpStatus,omitempty"`
	ErrorBody    string         `json:"errorBody,omitempty"`
	Truncated    bool           `json:"truncated,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
}

type TraceKPIs struct {
	WallTimeMs             int64   `json:"wallTimeMs"`
	SumSpanDurationMs      int64   `json:"sumSpanDurationMs"`
	ParallelSpeedup        float64 `json:"parallelSpeedup"`
	AvgTTFTMs              float64 `json:"avgTtftMs"`
	MaxTTFTMs              int64   `json:"maxTtftMs"`
	TotalColdStartMs       int64   `json:"totalColdStartMs"`
	ColdStartPct           float64 `json:"coldStartPct"`
	TotalInputTokens       int64   `json:"totalInputTokens"`
	TotalCachedInputTokens int64   `json:"totalCachedInputTokens"`
	CacheHitRate           float64 `json:"cacheHitRate"`
	TotalOutputTokens      int64   `json:"totalOutputTokens"`
	TotalReasoningTokens   int64   `json:"totalReasoningTokens"`
	TotalCostUSD           float64 `json:"totalCostUsd"`
	RetryCount             int     `json:"retryCount"`
	FallbackCount          int     `json:"fallbackCount"`
	WasteDurationMs        int64   `json:"wasteDurationMs"`
	WasteCostUSD           float64 `json:"wasteCostUsd"`
	System0GateCount       int     `json:"system0GateCount"`
	System1FastHops        int     `json:"system1FastHops"`
	LeadRoundsCount        int     `json:"leadRoundsCount"`
	ToolCallsCount         int     `json:"toolCallsCount"`
	ErrorSpanCount         int     `json:"errorSpanCount"`
	SpanCount              int     `json:"spanCount"`
}

type TraceBreakdownRow struct {
	Key               string  `json:"key"`
	Count             int     `json:"count"`
	DurationMs        int64   `json:"durationMs"`
	InputTokens       int64   `json:"inputTokens"`
	CachedInputTokens int64   `json:"cachedInputTokens"`
	OutputTokens      int64   `json:"outputTokens"`
	CostUSD           float64 `json:"costUsd"`
	ErrorCount        int     `json:"errorCount"`
}

type TraceBottleneck struct {
	Code       string   `json:"code"`
	Severity   string   `json:"severity"` // "high" | "medium" | "info"
	Title      string   `json:"title"`
	Detail     string   `json:"detail"`
	Suggestion string   `json:"suggestion"`
	SpanIDs    []string `json:"spanIds,omitempty"`
	ImpactMs   int64    `json:"impactMs,omitempty"`
	ImpactUSD  float64  `json:"impactUsd,omitempty"`
}

type TraceAnalysis struct {
	RunID       string              `json:"runId"`
	RoomID      string              `json:"roomId"`
	PlaybookID  string              `json:"playbookId,omitempty"`
	RunStatus   string              `json:"runStatus,omitempty"`
	KPIs        TraceKPIs           `json:"kpis"`
	Bottlenecks []TraceBottleneck   `json:"bottlenecks"`
	ByKind      []TraceBreakdownRow `json:"byKind"`
	ByRole      []TraceBreakdownRow `json:"byRole"`
}

type TraceMetricDelta struct {
	Before   float64 `json:"before"`
	After    float64 `json:"after"`
	Delta    float64 `json:"delta"`
	DeltaPct float64 `json:"deltaPct"`
}

type TraceComparison struct {
	RunA         TraceAnalysis    `json:"runA"`
	RunB         TraceAnalysis    `json:"runB"`
	WallTimeMs   TraceMetricDelta `json:"wallTimeMs"`
	AvgTTFTMs    TraceMetricDelta `json:"avgTtftMs"`
	ColdStartMs  TraceMetricDelta `json:"coldStartMs"`
	CacheHitRate TraceMetricDelta `json:"cacheHitRate"`
	InputTokens  TraceMetricDelta `json:"inputTokens"`
	OutputTokens TraceMetricDelta `json:"outputTokens"`
	CostUSD      TraceMetricDelta `json:"costUsd"`
	RetryCount   TraceMetricDelta `json:"retryCount"`
	ErrorSpans   TraceMetricDelta `json:"errorSpans"`
	Verdict      string           `json:"verdict"`
	Highlights   []string         `json:"highlights"`
}
