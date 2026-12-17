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
