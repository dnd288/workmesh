package executor

import (
	"context"
	"time"

	"workmesh/internal/config"
	"workmesh/internal/domain"
)

// RoleExecutor executes a single agent attempt (CLI harness or Direct API).
type RoleExecutor interface {
	Type() string
	Execute(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error)
}

// ExecutionRequest carries everything needed to run a single execution attempt.
type ExecutionRequest struct {
	RoomID        string
	RunID         string
	StageExecID   string
	StageID       string
	RoleID        string
	AttemptID     string
	AttemptNumber int
	ProfileID     string
	Profile       config.ProfileConfig
	WorkDir       string
	Prompt        string
	PromptFile    string
	ContextFile   string
	OutputSchema  string
	SystemPrompt  string
	Timeout       time.Duration
	Env           map[string]string
	Skills        []string
	Metadata      map[string]any
}

// ExecutionResult captures output, usage, timing, and status of a single attempt.
type ExecutionResult struct {
	AttemptID      string
	ProfileID      string
	ExecutorType   string
	ModelName      string
	ExitCode       int
	RawOutput      string
	RawStream      string
	Stderr         string
	StructuredJSON    string
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
	ReasoningTokens   int64
	CostUSD           float64
	DurationMs        int64
	TTFTMs            int64
	ColdStartMs       int64
	TimedOut          bool
	ErrorMessage      string
}

// WorkspacePrepOpts configures isolated workspace creation for scratch_ro or git_worktree.
type WorkspacePrepOpts struct {
	Room                 domain.Room
	RunID                string
	StageExecID          string
	StageID              string
	RoleID               string
	RoleLabel            string
	RoleSoul             string
	RoleMemory           string
	ExecutorType         string
	AttemptID            string
	AttemptToken         string
	ServerURL            string
	ChangeID             string
	RepoURL              string
	ForceIsolatedGitMeta bool
	Evidence             []domain.EvidenceItem
	Inputs               map[string]string
	Prompt               string
	Skills               []string
	RoleLocalSkillsDir   string
	InlineSkills         map[string]string
	SharedContextMD      string
	OutputSchema         string
	ExtraContext         map[string]any
}

// PreparedWorkspace describes paths prepared on disk for an execution attempt.
type PreparedWorkspace struct {
	Mode            string
	WorkDir         string
	WorktreePath    string
	BranchName      string
	BaseBranch      string
	IsolatedGitMeta bool
	WorkmeshDir     string
	ContextFile     string
	PromptFile      string
	SoulFile          string
	MemoryFile        string
	SharedContextFile string
	EvidenceDir       string
	InputsDir       string
	SchemaFile      string
	ValidEvKeys     []string
	LoadedSkills    []string
}

// AttemptContextFile is serialized to .workmesh/context.json for `workmesh step` and agents.
type AttemptContextFile struct {
	RoomID       string         `json:"room_id"`
	RunID        string         `json:"run_id"`
	StageExecID  string         `json:"stage_exec_id,omitempty"`
	StageID      string         `json:"stage_id,omitempty"`
	RoleID       string         `json:"role_id,omitempty"`
	AttemptID    string         `json:"attempt_id"`
	ServerURL    string         `json:"server_url"`
	AttemptToken string         `json:"attempt_token"`
	WorkDir      string         `json:"work_dir"`
	EvidenceDir  string         `json:"evidence_dir"`
	InputsDir    string         `json:"inputs_dir,omitempty"`
	SoulFile          string         `json:"soul_file,omitempty"`
	MemoryFile        string         `json:"memory_file,omitempty"`
	SharedContextFile string         `json:"shared_context_file,omitempty"`
	ValidEvKeys       []string       `json:"valid_ev_keys"`
	LoadedSkills []string       `json:"loaded_skills,omitempty"`
	BranchName   string         `json:"branch_name,omitempty"`
	BaseBranch   string         `json:"base_branch,omitempty"`
	ChangeID     string         `json:"change_id,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
}

// ExtractRequest describes inputs for OutputExtractor.
type ExtractRequest struct {
	RoomID      string
	RunID       string
	StageExecID string
	AttemptID   string
	WorkDir     string
	RawOutput   string
	SchemaHint  string
	StartedAt   string
}

// ExtractedOutput holds structured results recovered from durable step writes or fallback extraction.
type ExtractedOutput struct {
	Source         string                 `json:"source"`
	StructuredJSON string                 `json:"structuredJson,omitempty"`
	Data           map[string]any         `json:"data,omitempty"`
	Summary        string                 `json:"summary,omitempty"`
	StepMessages   []domain.RoomMessage   `json:"stepMessages,omitempty"`
	StepArtifacts  []domain.Artifact      `json:"stepArtifacts,omitempty"`
	StepFindings   []domain.DebateFinding `json:"stepFindings,omitempty"`
	HasStepWrites  bool                   `json:"hasStepWrites"`
	Repaired       bool                   `json:"repaired,omitempty"`
}
