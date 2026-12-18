export type ActorKind = "human" | "agent" | "system";

export type RoomStatus =
  | "INTAKE"
  | "RUNNING"
  | "WAITING_HITL"
  | "APPROVED"
  | "MERGED"
  | "FAILED"
  | string;

export type WorkspaceMode = "scratch_ro" | "git_worktree" | string;

export type RunStatus =
  | "RUNNING"
  | "WAITING_HITL"
  | "FINISHING_EARLY"
  | "INTERRUPTED"
  | "COMPLETED"
  | "FAILED"
  | "CANCELLED"
  | string;

export type StageStatus =
  | "PENDING"
  | "RUNNING"
  | "SUCCEEDED"
  | "FAILED"
  | "SKIPPED"
  | "EARLY_FINISHED"
  | string;

export type AttemptStatus =
  | "RUNNING"
  | "SUCCEEDED"
  | "FAILED"
  | "TIMED_OUT"
  | "CANCELLED"
  | string;

export type FindingSeverity =
  | "HALLUCINATION"
  | "MUST_FIX"
  | "RISK"
  | "JUDGMENT_CALL"
  | string;

export type FindingStatus =
  | "OPEN"
  | "FIXED"
  | "REJECTED_WITH_REASON"
  | "NEEDS_HITL"
  | "RESOLVED_BY_HITL"
  | string;

export type HumanVerdict = "ACCEPTED" | "DISMISSED" | "OVERRIDDEN" | string;

export interface Actor {
  id: string;
  kind: ActorKind;
  slug: string;
  displayName: string;
  runtimeProfileId?: string;
  createdAt: string;
}

export interface Room {
  id: string;
  parentRoomId?: string;
  batchOrder: number;
  playbookId: string;
  title: string;
  status: RoomStatus;
  workspaceMode: WorkspaceMode;
  repoPath?: string;
  baseBranch?: string;
  branchName?: string;
  worktreePath?: string;
  isolatedGitMeta: boolean;
  externalRefType?: string;
  externalRefId?: string;
  mezonChannelId?: string;
  meworkJobId?: string;
  contextMeta: Record<string, unknown>;
  createdAt: string;
  updatedAt: string;
}

export interface EvidenceItem {
  id: string;
  roomId: string;
  evKey: string;
  sourceKind: string;
  title: string;
  sourceUrl?: string;
  contentText: string;
  sha256: string;
  metadata: Record<string, unknown>;
  createdAt: string;
}

export interface ResumeCursor {
  stage_id: string;
  outer_loop: number;
  inner_loop: number;
  completed_nodes: string[];
  last_feedback?: string;
  paused_at_hitl_id?: string;
  active_child_room?: string;
}

export interface Run {
  id: string;
  roomId: string;
  triggerKind: string;
  triggerPrompt?: string;
  status: RunStatus;
  currentStageId?: string;
  resumeCursor: ResumeCursor;
  startedAt: string;
  finishedAt?: string;
}

export interface StageExecution {
  id: string;
  runId: string;
  roomId: string;
  stageId: string;
  stageKind: string;
  parentStageExecId?: string;
  taskSummary?: string;
  outerLoopIndex: number;
  innerLoopIndex: number;
  roleId?: string;
  actorId?: string;
  status: StageStatus;
  gateVerdictJson?: string;
  citations: string[];
  missingCites: string[];
  startedAt: string;
  finishedAt?: string;
}

export interface ExecutionAttempt {
  id: string;
  stageExecId: string;
  runId: string;
  roomId: string;
  attemptNumber: number;
  profileId: string;
  executorType: string;
  modelName?: string;
  workerId: string;
  fallbackReason?: string;
  exitCode?: number | null;
  status: AttemptStatus;
  rawOutputText?: string;
  structuredJson?: string;
  durationMs: number;
  inputTokens: number;
  outputTokens: number;
  costUsd: number;
  errorMessage?: string;
  startedAt: string;
  finishedAt?: string;
}

export interface DecisionGateLog {
  id: string;
  stageExecId: string;
  roomId: string;
  provider: string;
  stateHash: string;
  stateTokensEst: number;
  longContextUsed: boolean;
  questionsJson: string;
  answersJson: string;
  chosenRoute: string;
  minConfidence: number;
  latencyMs: number;
  inputTokens: number;
  costUsd: number;
  createdAt: string;
}

export type MessageKind =
  | "human"
  | "steer"
  | "lead"
  | "pm"
  | "worker_report"
  | "gate_result"
  | "system"
  | string;

export interface RoomMessage {
  id: number;
  roomId: string;
  runId?: string;
  stageExecId?: string;
  parentStageExecId?: string;
  messageKind?: MessageKind;
  actorId: string;
  actorSlug?: string;
  actorName?: string;
  actorKind?: ActorKind;
  authorBadge?: string;
  summaryMd: string;
  mentions: string[];
  createdVia: string;
  createdAt: string;
}

export interface Artifact {
  id: string;
  roomId: string;
  runId: string;
  artifactKey: string;
  version: number;
  title: string;
  format: string;
  contentMd: string;
  baseEvKey?: string;
  gitSha?: string;
  producedByActor: string;
  changeNote?: string;
  createdAt: string;
}

export interface DebateFinding {
  id: string;
  roomId: string;
  runId: string;
  artifactKey: string;
  artifactVersion: number;
  raisedByRole: string;
  raisedByModel?: string;
  targetRole: string;
  targetModel?: string;
  severity: FindingSeverity;
  title: string;
  critiqueMd: string;
  evidenceKeys: string[];
  optionALabel?: string;
  optionBLabel?: string;
  status: FindingStatus;
  humanVerdict?: HumanVerdict;
  resolutionNote?: string;
  resolvedInVer?: number | null;
  createdAt: string;
  updatedAt: string;
}

export interface HitlDecision {
  id: number;
  roomId: string;
  decisionKind: string;
  findingId?: string;
  chosenOption?: string;
  note?: string;
  syncResultJson?: string;
  createdAt: string;
}

export interface SharedContextData {
  goalConventions: string;
  agreedDecisions: string[];
  progressTimeline: string[];
  keyFindings: string[];
  nextHandoff: string;
  playbookSharedMd?: string;
  notesFromUsers?: string[];
}

export interface SharedContextSnapshot {
  id: string;
  roomId: string;
  runId?: string;
  version: number;
  updatedBy: string;
  triggerStage?: string;
  summary: string;
  data: SharedContextData;
  renderedMd: string;
  neutralMd: string;
  createdAt: string;
}

export interface Worker {
  id: string;
  displayName: string;
  endpointUrl?: string;
  capabilities: string[];
  status: string;
  lastHeartbeatAt: string;
}

export interface ModelROIRow {
  reviewerModel: string;
  authorModel: string;
  totalFindings: number;
  acceptedCriticalCount: number;
  frictionRejectedCount: number;
  frictionRate: number;
  reviewerCostUsd: number;
  acceptedCriticalPerUsd: number;
}

export interface RoomDetail {
  room: Room;
  childRooms: Room[];
  actors: Actor[];
  evidence: EvidenceItem[];
  runs: Run[];
  executions: StageExecution[];
  attempts: ExecutionAttempt[];
  decisionGateLogs: DecisionGateLog[];
  messages: RoomMessage[];
  artifacts: Artifact[];
  debateFindings: DebateFinding[];
  hitlDecisions: HitlDecision[];
  sharedContext?: SharedContextSnapshot | null;
  sharedContextHistory?: SharedContextSnapshot[];
}

export interface ToolCheck {
  name: string;
  required: boolean;
  available: boolean;
  path?: string;
  note?: string;
}

export interface HealthReport {
  status: string;
  tools: ToolCheck[];
  envFlags: Record<string, boolean>;
  tailscaleIp?: string;
  dbWritable: boolean;
  profilesLoaded: number;
}

export interface EvaluatorConfig {
  kind?: "jev" | "gemini_decision" | string;
  baseUrl: string;
  model: string;
  apiKeyEnv: string;
  timeoutMs: number;
  maxStateTokens: number;
  maxQuestionTokens: number;
  allowLongContext262k: boolean;
  fallbackProfile: string;
}

export interface PermissionPreset {
  read: string;
  writeWorktree: string;
  externalWrite: string;
  destructive: string;
}

export interface ProfileConfig {
  executor: string;
  provider?: string;
  baseUrl?: string;
  apiKeyEnv?: string;
  model?: string;
  binary?: string;
  unsetEnv?: string[];
  permissions: string;
  timeoutSec: number;
  maxTime?: string;
  retryOnSignals?: string[];
  fallback?: string[];
  skills?: string[];
}

export interface RuntimeProfilesResponse {
  defaultEvaluator?: string;
  evaluators: Record<string, EvaluatorConfig>;
  permissionPresets: Record<string, PermissionPreset>;
  profiles: Record<string, ProfileConfig>;
}

export interface PlaybookBatchConfig {
  mode: string;
  intakeAdapter: string;
}

export interface PlaybookRole {
  label: string;
  mention: string;
  profile: string;
  model?: string;
  skills?: string[];
  canWriteArtifacts?: string[];
}

export interface ParallelTask {
  role: string;
  producesArtifact?: string;
  outputSchema?: string;
  prompt: string;
}

export interface DecisionQuestion {
  id: string;
  kind: string;
  prompt: string;
  options?: Record<string, string>;
  scale?: string[];
}

export interface DecisionRoute {
  when?: string;
  goto?: string;
  default?: string;
}

export interface PlaybookStage {
  id: string;
  kind:
    | "parallel"
    | "sequential"
    | "command_gate"
    | "decision_gate"
    | "review_loop"
    | "loop_group"
    | "hitl_gate"
    | "supervisor"
    | string;
  title?: string;
  dependsOn?: string[];
  when?: string;
  tasks?: ParallelTask[];
  role?: string;
  producesArtifact?: string;
  outputSchema?: string;
  prompt?: string;
  cmd?: string;
  onPass?: string;
  onFail?: string;
  timeoutSec?: number;
  provider?: string;
  stateFrom?: string[];
  allowLongContext?: boolean;
  questions?: DecisionQuestion[];
  routes?: DecisionRoute[];
  maxLoops?: number;
  reviewerRole?: string;
  authorRole?: string;
  targetArtifact?: string;
  extraArtifact?: string;
  reviewerReceivesRawEvidence?: boolean;
  triggerLoopOnSeverities?: string[];
  stages?: PlaybookStage[];
  autoVerifyDiffOnMention?: boolean;
  requiresExplicitApprovalFor?: string[];
  leadRole?: string;
  leadHarness?: string;
  allowedWorkers?: string[];
  maxTurns?: number;
  maxDelegations?: number;
  maxParallelWorkers?: number;
  autoHitlOnSynthesize?: boolean;
  decisionRouter?: SupervisorDecisionRouterConfig;
}

export interface SupervisorDecisionRouterConfig {
  enabled?: boolean;
  provider?: string;
  minConfidence?: number;
  intakeTriage?: boolean;
  postStepRoute?: boolean;
  preHitlAudit?: boolean;
  allowLongContext?: boolean;
  fastCoderRole?: string;
  reviewerRole?: string;
}

export interface Playbook {
  id: string;
  name: string;
  workspaceMode: string;
  evidenceProfile?: string;
  batch?: PlaybookBatchConfig;
  roles: Record<string, PlaybookRole>;
  stages: PlaybookStage[];
}

export interface CrmDeal {
  id: string;
  title: string;
  kind: string;
  clientName: string;
  stage: string;
  valueUsd: number;
  currency: string;
  mezonChannelId: string;
  summary: string;
}

export interface DiffRow {
  type: string;
  leftLine: number | null;
  rightLine: number | null;
  leftText: string;
  rightText: string;
}

export interface DiffResponse {
  oldLabel: string;
  newLabel: string;
  oldText: string;
  newText: string;
  unifiedPatch: string;
  addedLines: number;
  removedLines: number;
  rows: DiffRow[];
}

export interface BatchIntakeItem {
  changeId: string;
  title: string;
  summary?: string;
  needsResearch?: boolean;
  needsHeavyDataExtract?: boolean;
  needsBalanceSim?: boolean;
}

export interface CreateRoomPayload {
  playbookId: string;
  title: string;
  externalRefType: string;
  externalRefId?: string;
  repoPath?: string;
  baseBranch?: string;
  mezonChannelId?: string;
  description?: string;
  briefEvKey?: string;
  prompt?: string;
  docPaths?: string[];
  batchItems?: BatchIntakeItem[];
  autoStart?: boolean;
}

export interface CreateRoomResponse {
  room: Room;
  childRooms?: Room[];
  run?: Run;
}

export type SSEEventName =
  | "run.started"
  | "stage.started"
  | "stage.finished"
  | "attempt.started"
  | "attempt.fallback"
  | "agent.delta"
  | "gate.evaluated"
  | "message.created"
  | "artifact.created"
  | "debate.updated"
  | "context.updated"
  | "supervisor.steered"
  | "trace.span"
  | "run.waiting_hitl"
  | "run.failed"
  | "run.completed";

export interface StreamingDeltaEntry {
  key: string;
  stageExecId?: string;
  attemptId?: string;
  actorSlug: string;
  profileId?: string;
  modelName?: string;
  text: string;
  updatedAt: number;
}

export interface SettingStatus {
  key: string;
  group: "providers" | "integrations" | string;
  label: string;
  hint: string;
  isSecret: boolean;
  inputType: "password" | "text" | "boolean" | string;
  isSet: boolean;
  maskedValue?: string;
  value?: string;
}

export interface ProviderPreset {
  key: string;
  profileId: string;
  label: string;
  executor: string;
  provider?: string;
  baseUrl?: string;
  apiKeyEnv?: string;
  model?: string;
  permissions: string;
  timeoutSec: number;
}

export interface RolePersona {
  playbookId: string;
  roleId: string;
  label: string;
  mention: string;
  profile: string;
  model?: string;
  skills?: string[];
  localSkills?: string[];
  canWriteArtifacts?: string[];
  soulMd: string;
  memoryMd: string;
  soulPath?: string;
  memoryPath?: string;
  skillsDir?: string;
}

export interface SkillDoc {
  slug: string;
  name: string;
  description: string;
  content: string;
  path?: string;
  scope: "shared" | "role" | "host" | string;
  source?: string;
}

export interface CLIModelOption {
  id: string;
  label: string;
}

export interface RunnerStatus {
  profileId?: string;
  executor: string;
  binaryFound: boolean;
  binaryPath?: string;
  authenticated: boolean;
  ready: boolean;
  reason: string;
}

export interface SettingsResponse {
  settings: SettingStatus[];
  runtimeProfiles: RuntimeProfilesResponse;
  runnerStatus?: Record<string, RunnerStatus>;
  detectedHostCLIs?: RunnerStatus[];
  playbooks: Playbook[];
  providerPresets: ProviderPreset[];
  cliModelCatalog?: Record<string, CLIModelOption[]>;
  skillsCatalog?: SkillDoc[];
  hostSkills?: SkillDoc[];
  playbookPersonas?: Record<string, Record<string, RolePersona>>;
  agentsDir?: string;
  secretsPath: string;
  profilesPath: string;
  mcpUrl?: string;
  tailscaleMcpUrl?: string;
  health?: HealthReport;
}

export interface SyncHostRunnersResponse extends SettingsResponse {
  syncedRunners?: string[];
  added?: string[];
  kept?: string[];
  removed?: string[];
  reboundRoles?: Array<{
    playbookId: string;
    roleId: string;
    from: string;
    to: string;
  }>;
}

export interface TestConnectionResponse {
  ok: boolean;
  target: string;
  profileId?: string;
  latencyMs: number;
  model?: string;
  detail?: string;
  message: string;
}

export interface TraceSpan {
  id: string;
  traceId: string;
  runId: string;
  roomId: string;
  parentSpanId?: string;
  stageExecId?: string;
  attemptId?: string;
  spanKind: string;
  name: string;
  roleId?: string;
  profileId?: string;
  executorType?: string;
  modelName?: string;
  status: string;
  startedAt: string;
  endedAt: string;
  durationMs: number;
  ttftMs?: number;
  coldStartMs?: number;
  inputTokens?: number;
  cachedInputTokens?: number;
  outputTokens?: number;
  reasoningTokens?: number;
  costUsd?: number;
  attributes?: Record<string, unknown>;
  payloadRef?: string;
  errorMessage?: string;
}

export interface TracePayload {
  ref: string;
  spanId: string;
  runId: string;
  roomId: string;
  spanKind: string;
  name: string;
  timestamp: string;
  systemPrompt?: string;
  prompt?: string;
  toolArgs?: string;
  toolOutput?: string;
  output?: string;
  stderr?: string;
  httpStatus?: number;
  errorBody?: string;
  truncated?: boolean;
  extra?: Record<string, unknown>;
}

export interface TraceKPIs {
  wallTimeMs: number;
  sumSpanDurationMs: number;
  parallelSpeedup: number;
  avgTtftMs: number;
  maxTtftMs: number;
  totalColdStartMs: number;
  coldStartPct: number;
  totalInputTokens: number;
  totalCachedInputTokens: number;
  cacheHitRate: number;
  totalOutputTokens: number;
  totalReasoningTokens: number;
  totalCostUsd: number;
  retryCount: number;
  fallbackCount: number;
  wasteDurationMs: number;
  wasteCostUsd: number;
  system0GateCount: number;
  system1FastHops: number;
  leadRoundsCount: number;
  toolCallsCount: number;
  errorSpanCount: number;
  spanCount: number;
}

export interface TraceBreakdownRow {
  key: string;
  count: number;
  durationMs: number;
  inputTokens: number;
  cachedInputTokens: number;
  outputTokens: number;
  costUsd: number;
  errorCount: number;
}

export interface TraceBottleneck {
  code: string;
  severity: "high" | "medium" | "info" | string;
  title: string;
  detail: string;
  suggestion: string;
  spanIds?: string[];
  impactMs?: number;
  impactUsd?: number;
}

export interface TraceAnalysis {
  runId: string;
  roomId: string;
  playbookId?: string;
  runStatus?: string;
  kpis: TraceKPIs;
  bottlenecks: TraceBottleneck[];
  byKind: TraceBreakdownRow[];
  byRole: TraceBreakdownRow[];
}

export interface TraceMetricDelta {
  before: number;
  after: number;
  delta: number;
  deltaPct: number;
}

export interface TraceComparison {
  runA: TraceAnalysis;
  runB: TraceAnalysis;
  wallTimeMs: TraceMetricDelta;
  avgTtftMs: TraceMetricDelta;
  coldStartMs: TraceMetricDelta;
  cacheHitRate: TraceMetricDelta;
  inputTokens: TraceMetricDelta;
  outputTokens: TraceMetricDelta;
  costUsd: TraceMetricDelta;
  retryCount: TraceMetricDelta;
  errorSpans: TraceMetricDelta;
  verdict: "improved" | "regressed" | "mixed" | "neutral" | string;
  highlights: string[];
}

export interface RunTraceResponse {
  run: Run;
  spans: TraceSpan[];
  analysis: TraceAnalysis;
}
