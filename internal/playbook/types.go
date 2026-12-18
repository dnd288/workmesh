package playbook

import "workmesh/internal/config"

type SharedContextConfig struct {
	Enabled        *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	MaxBytes       int    `yaml:"max_bytes,omitempty" json:"maxBytes,omitempty"`
	InitialSeedMD  string `yaml:"initial_seed_md,omitempty" json:"initialSeedMd,omitempty"`
	InjectRawHints *bool  `yaml:"inject_raw_hints,omitempty" json:"injectRawHints,omitempty"`
}

func (c *SharedContextConfig) IsEnabled() bool {
	return c == nil || c.Enabled == nil || *c.Enabled
}

type Playbook struct {
	ID              string                    `yaml:"id" json:"id"`
	Name            string                    `yaml:"name" json:"name"`
	WorkspaceMode   string                    `yaml:"workspace_mode" json:"workspaceMode"`
	EvidenceProfile string                    `yaml:"evidence_profile,omitempty" json:"evidenceProfile,omitempty"`
	Orchestrator    config.OrchestratorConfig `yaml:"orchestrator,omitempty" json:"orchestrator,omitempty"`
	SharedContext   *SharedContextConfig      `yaml:"shared_context,omitempty" json:"sharedContext,omitempty"`
	Batch           *BatchConfig              `yaml:"batch,omitempty" json:"batch,omitempty"`
	Roles           map[string]Role           `yaml:"roles" json:"roles"`
	Stages          []Stage                   `yaml:"stages" json:"stages"`
}

type BatchConfig struct {
	Mode          string `yaml:"mode" json:"mode"`
	IntakeAdapter string `yaml:"intake_adapter" json:"intakeAdapter"`
}

type Role struct {
	Label             string   `yaml:"label" json:"label"`
	Mention           string   `yaml:"mention" json:"mention"`
	Profile           string   `yaml:"profile" json:"profile"`
	Model             string   `yaml:"model,omitempty" json:"model,omitempty"`
	Skills            []string `yaml:"skills,omitempty" json:"skills,omitempty"`
	CanWriteArtifacts []string `yaml:"can_write_artifacts,omitempty" json:"canWriteArtifacts,omitempty"`
}

type ParallelTask struct {
	Role             string `yaml:"role" json:"role"`
	ProducesArtifact string `yaml:"produces_artifact,omitempty" json:"producesArtifact,omitempty"`
	OutputSchema     string `yaml:"output_schema,omitempty" json:"outputSchema,omitempty"`
	Prompt           string `yaml:"prompt" json:"prompt"`
}

type DecisionQuestion struct {
	ID      string            `yaml:"id" json:"id"`
	Kind    string            `yaml:"kind" json:"kind"` // noul | choice | score
	Prompt  string            `yaml:"prompt" json:"prompt"`
	Options map[string]string `yaml:"options,omitempty" json:"options,omitempty"` // for choice
	Scale   []string          `yaml:"scale,omitempty" json:"scale,omitempty"`     // for score
}

type DecisionRoute struct {
	When    string `yaml:"when,omitempty" json:"when,omitempty"`
	Goto    string `yaml:"goto,omitempty" json:"goto,omitempty"`
	Default string `yaml:"default,omitempty" json:"default,omitempty"`
}

type SupervisorDecisionRouterConfig struct {
	Enabled         *bool   `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Provider        string  `yaml:"provider,omitempty" json:"provider,omitempty"`                 // "", "auto", "gemini_decision", "jev"
	MinConfidence   float64 `yaml:"min_confidence,omitempty" json:"minConfidence,omitempty"`      // default 0.85
	IntakeTriage    *bool   `yaml:"intake_triage,omitempty" json:"intakeTriage,omitempty"`        // default true
	PostStepRoute   *bool   `yaml:"post_step_route,omitempty" json:"postStepRoute,omitempty"`     // default true
	PreHITLAudit    *bool   `yaml:"pre_hitl_audit,omitempty" json:"preHitlAudit,omitempty"`       // default true
	AllowLongCtx262 bool    `yaml:"allow_long_context,omitempty" json:"allowLongContext,omitempty"`
	FastCoderRole   string  `yaml:"fast_coder_role,omitempty" json:"fastCoderRole,omitempty"`
	ReviewerRole    string  `yaml:"reviewer_role,omitempty" json:"reviewerRole,omitempty"`
}

func (c *SupervisorDecisionRouterConfig) IsEnabled() bool {
	return c == nil || c.Enabled == nil || *c.Enabled
}

func (c *SupervisorDecisionRouterConfig) UseIntakeTriage() bool {
	return c == nil || c.IntakeTriage == nil || *c.IntakeTriage
}

func (c *SupervisorDecisionRouterConfig) UsePostStepRoute() bool {
	return c == nil || c.PostStepRoute == nil || *c.PostStepRoute
}

func (c *SupervisorDecisionRouterConfig) UsePreHITLAudit() bool {
	return c == nil || c.PreHITLAudit == nil || *c.PreHITLAudit
}

func (c *SupervisorDecisionRouterConfig) EffectiveMinConfidence() float64 {
	if c == nil || c.MinConfidence <= 0 {
		return 0.85
	}
	return c.MinConfidence
}

type Stage struct {
	ID        string   `yaml:"id" json:"id"`
	Kind      string   `yaml:"kind" json:"kind"` // parallel | sequential | command_gate | decision_gate | review_loop | loop_group | hitl_gate
	Title     string   `yaml:"title,omitempty" json:"title,omitempty"`
	DependsOn []string `yaml:"depends_on,omitempty" json:"dependsOn,omitempty"`
	When      string   `yaml:"when,omitempty" json:"when,omitempty"`

	// parallel
	Tasks []ParallelTask `yaml:"tasks,omitempty" json:"tasks,omitempty"`

	// sequential
	Role             string `yaml:"role,omitempty" json:"role,omitempty"`
	ProducesArtifact string `yaml:"produces_artifact,omitempty" json:"producesArtifact,omitempty"`
	OutputSchema     string `yaml:"output_schema,omitempty" json:"outputSchema,omitempty"`
	Prompt           string `yaml:"prompt,omitempty" json:"prompt,omitempty"`

	// command_gate
	Cmd        string `yaml:"cmd,omitempty" json:"cmd,omitempty"`
	OnPass     string `yaml:"on_pass,omitempty" json:"onPass,omitempty"`
	OnFail     string `yaml:"on_fail,omitempty" json:"onFail,omitempty"`
	TimeoutSec int    `yaml:"timeout_sec,omitempty" json:"timeoutSec,omitempty"`

	// decision_gate
	Provider         string             `yaml:"provider,omitempty" json:"provider,omitempty"`
	StateFrom        []string           `yaml:"state_from,omitempty" json:"stateFrom,omitempty"`
	AllowLongContext bool               `yaml:"allow_long_context,omitempty" json:"allowLongContext,omitempty"`
	Questions        []DecisionQuestion `yaml:"questions,omitempty" json:"questions,omitempty"`
	Routes           []DecisionRoute    `yaml:"routes,omitempty" json:"routes,omitempty"`

	// review_loop
	MaxLoops                   int      `yaml:"max_loops,omitempty" json:"maxLoops,omitempty"`
	ReviewerRole               string   `yaml:"reviewer_role,omitempty" json:"reviewerRole,omitempty"`
	AuthorRole                 string   `yaml:"author_role,omitempty" json:"authorRole,omitempty"`
	TargetArtifact             string   `yaml:"target_artifact,omitempty" json:"targetArtifact,omitempty"`
	ExtraArtifact              string   `yaml:"extra_artifact,omitempty" json:"extraArtifact,omitempty"`
	ReviewerReceivesRawEvidence bool    `yaml:"reviewer_receives_raw_evidence,omitempty" json:"reviewerReceivesRawEvidence,omitempty"`
	TriggerLoopOnSeverities    []string `yaml:"trigger_loop_on_severities,omitempty" json:"triggerLoopOnSeverities,omitempty"`

	// loop_group
	Stages []Stage `yaml:"stages,omitempty" json:"stages,omitempty"`

	// supervisor (Bounded Orchestrator)
	LeadRole             string                          `yaml:"lead_role,omitempty" json:"leadRole,omitempty"`
	LeadHarness          string                          `yaml:"lead_harness,omitempty" json:"leadHarness,omitempty"` // "" | "auto" | "native_go" | "cli"
	DecisionRouter       *SupervisorDecisionRouterConfig `yaml:"decision_router,omitempty" json:"decisionRouter,omitempty"`
	AllowedWorkers       []string                        `yaml:"allowed_workers,omitempty" json:"allowedWorkers,omitempty"`
	MaxTurns             int                             `yaml:"max_turns,omitempty" json:"maxTurns,omitempty"`
	MaxDelegations       int                             `yaml:"max_delegations,omitempty" json:"maxDelegations,omitempty"`
	MaxParallelWorkers   int                             `yaml:"max_parallel_workers,omitempty" json:"maxParallelWorkers,omitempty"`
	AutoHITLOnSynthesize bool                            `yaml:"auto_hitl_on_synthesize,omitempty" json:"autoHitlOnSynthesize,omitempty"`

	// hitl_gate
	AutoVerifyDiffOnMention     bool     `yaml:"auto_verify_diff_on_mention,omitempty" json:"autoVerifyDiffOnMention,omitempty"`
	RequiresExplicitApprovalFor []string `yaml:"requires_explicit_approval_for,omitempty" json:"requiresExplicitApprovalFor,omitempty"`
}
