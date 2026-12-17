import React, { useMemo } from "react";
import {
  ArrowRight,
  Bot,
  CheckCircle2,
  Cpu,
  Gauge,
  GitBranch,
  Play,
  RefreshCw,
  ShieldCheck,
  Terminal,
  XCircle,
} from "lucide-react";
import { flattenPlaybookStages, formatDurationMs, statusPillClass } from "../lib/format";
import type {
  DecisionGateLog,
  ExecutionAttempt,
  Playbook,
  PlaybookStage,
  Run,
  StageExecution,
} from "../types";

interface DagStripProps {
  playbook?: Playbook;
  runs: Run[];
  selectedRunId: string | null;
  onSelectRunId: (runId: string) => void;
  executions: StageExecution[];
  attempts: ExecutionAttempt[];
  decisionGateLogs: DecisionGateLog[];
  selectedStageExecId: string | null;
  onSelectStageExec: (exec: StageExecution | null, stage: PlaybookStage | null) => void;
  onStartRun?: () => void;
}

interface ParsedGateVerdict {
  exitCode?: number;
  passed?: boolean;
  durationMs?: number;
  chosenRoute?: string;
  minConfidence?: number;
  provider?: string;
}

function parseGateVerdict(raw?: string): ParsedGateVerdict {
  if (!raw) return {};
  try {
    const obj = JSON.parse(raw) as Record<string, unknown>;
    return {
      exitCode: typeof obj.exitCode === "number" ? obj.exitCode : typeof obj.exit_code === "number" ? obj.exit_code : undefined,
      passed: typeof obj.passed === "boolean" ? obj.passed : undefined,
      durationMs: typeof obj.durationMs === "number" ? obj.durationMs : typeof obj.duration_ms === "number" ? obj.duration_ms : undefined,
      chosenRoute: typeof obj.chosenRoute === "string" ? obj.chosenRoute : typeof obj.chosen_route === "string" ? obj.chosen_route : undefined,
      minConfidence: typeof obj.minConfidence === "number" ? obj.minConfidence : typeof obj.min_confidence === "number" ? obj.min_confidence : undefined,
      provider: typeof obj.provider === "string" ? obj.provider : undefined,
    };
  } catch {
    return {};
  }
}

function tierBadge(kind: string): { label: string; cls: string } {
  switch (kind) {
    case "command_gate":
      return {
        label: "SYS 0",
        cls: "border-[#26DE81]/34 bg-[#26DE81]/10 text-[#26DE81]",
      };
    case "decision_gate":
      return {
        label: "SYS 1 · JEV",
        cls: "border-[#00D4FF]/35 bg-[#00D4FF]/10 text-[#00D4FF]",
      };
    case "hitl_gate":
      return {
        label: "HITL",
        cls: "border-[#FF9F43]/38 bg-[#FF9F43]/12 text-[#FF9F43]",
      };
    case "loop_group":
      return {
        label: "LOOP",
        cls: "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]",
      };
    case "supervisor":
      return {
        label: "LEAD · SUP",
        cls: "border-[#00D4FF]/45 bg-[#00D4FF]/12 text-[#00D4FF]",
      };
    default:
      return {
        label: "SYS 2",
        cls: "border-[#FFB800]/36 bg-[#FFB800]/10 text-[#FFB800]",
      };
  }
}

export const DagStrip: React.FC<DagStripProps> = ({
  playbook,
  runs,
  selectedRunId,
  onSelectRunId,
  executions,
  attempts,
  decisionGateLogs,
  selectedStageExecId,
  onSelectStageExec,
  onStartRun,
}) => {
  const activeRun = useMemo(
    () => runs.find((r) => r.id === selectedRunId) ?? runs[runs.length - 1],
    [runs, selectedRunId]
  );

  const runExecutions = useMemo(() => {
    if (!activeRun) return executions;
    return executions.filter((ex) => ex.runId === activeRun.id);
  }, [executions, activeRun]);

  const attemptsByStageExec = useMemo(() => {
    const map = new Map<string, ExecutionAttempt[]>();
    for (const a of attempts) {
      const list = map.get(a.stageExecId) ?? [];
      list.push(a);
      map.set(a.stageExecId, list);
    }
    for (const [, list] of map) {
      list.sort((a, b) => a.attemptNumber - b.attemptNumber);
    }
    return map;
  }, [attempts]);

  const gateByStageExec = useMemo(() => {
    const map = new Map<string, DecisionGateLog>();
    for (const g of decisionGateLogs) {
      map.set(g.stageExecId, g);
    }
    return map;
  }, [decisionGateLogs]);

  const flatStages = useMemo(() => {
    if (!playbook) return [];
    return flattenPlaybookStages(playbook.stages).filter((n) => n.stage.kind !== "loop_group");
  }, [playbook]);

  // Index latest execution(s) per stageId
  const execsByStageId = useMemo(() => {
    const map = new Map<string, StageExecution[]>();
    for (const ex of runExecutions) {
      const list = map.get(ex.stageId) ?? [];
      list.push(ex);
      map.set(ex.stageId, list);
    }
    return map;
  }, [runExecutions]);

  // Extra ad-hoc stage executions (e.g. mention revisions not matching a playbook stage directly)
  // Supervisor delegated children & gates are folded under their parent supervisor card.
  const knownStageIds = useMemo(() => new Set(flatStages.map((n) => n.stage.id)), [flatStages]);
  const extraExecs = useMemo(
    () =>
      runExecutions.filter(
        (ex) => !knownStageIds.has(ex.stageId) && !ex.parentStageExecId
      ),
    [runExecutions, knownStageIds]
  );

  const childExecsByParent = useMemo(() => {
    const map = new Map<string, StageExecution[]>();
    for (const ex of runExecutions) {
      if (!ex.parentStageExecId) continue;
      const list = map.get(ex.parentStageExecId) ?? [];
      list.push(ex);
      map.set(ex.parentStageExecId, list);
    }
    return map;
  }, [runExecutions]);

  const progressPct = useMemo(() => {
    if (flatStages.length === 0) return 0;
    let score = 0;
    for (const { stage } of flatStages) {
      const stageExecs = execsByStageId.get(stage.id) ?? [];
      const latestExec = stageExecs[stageExecs.length - 1];
      const st = latestExec?.status ?? (activeRun?.currentStageId === stage.id ? "RUNNING" : "PENDING");
      if (st === "SUCCEEDED" || st === "EARLY_FINISHED" || st === "APPROVED") {
        score += 1;
      } else if (st === "RUNNING" || st === "WAITING_HITL") {
        score += 0.5;
      }
    }
    return Math.min(100, Math.round((score / flatStages.length) * 100));
  }, [flatStages, execsByStageId, activeRun?.currentStageId]);

  return (
    <section className="border-b border-[var(--border-default)] bg-[var(--bg-elevated)] px-5 py-2.5">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
            3-Tier DAG Telemetry
          </span>
          {activeRun && (
            <span
              className={`rounded-[2px] border px-1.5 py-0.5 font-mono text-[10px] font-semibold ${statusPillClass(
                activeRun.status
              )}`}
            >
              {activeRun.triggerKind} · {activeRun.status}
            </span>
          )}
          {activeRun && (activeRun.resumeCursor?.outer_loop > 0 || activeRun.resumeCursor?.inner_loop > 0) && (
            <span className="inline-flex items-center gap-1 rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 wm-tabular text-[10px] text-[#FFB800]">
              <RefreshCw className="h-2.5 w-2.5" />
              O:{activeRun.resumeCursor.outer_loop} I:{activeRun.resumeCursor.inner_loop}
            </span>
          )}
        </div>

        <div className="flex items-center gap-2">
          {runs.length > 1 && (
            <div className="inline-flex items-center gap-0.5 overflow-x-auto rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-0.5">
              {runs.map((r, idx) => (
                <button
                  key={r.id}
                  type="button"
                  onClick={() => onSelectRunId(r.id)}
                  className={`rounded-[2px] border px-2 py-0.5 wm-tabular text-[10px] font-semibold transition-colors ${
                    activeRun?.id === r.id
                      ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[#FFB800]"
                      : "border-transparent text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  }`}
                >
                  Run #{idx + 1}
                </button>
              ))}
            </div>
          )}
          {onStartRun && (
            <button
              type="button"
              onClick={onStartRun}
              className="inline-flex items-center gap-1 rounded-[2px] border border-[#26DE81]/38 bg-[#26DE81]/12 px-2.5 py-1 font-mono text-[10.5px] font-semibold text-[#26DE81] transition-colors hover:bg-[#26DE81]/22"
              title="Trigger a new DAG run"
            >
              <Play className="h-2.5 w-2.5" />
              <span>Run DAG</span>
            </button>
          )}
        </div>
      </div>

      <div className="relative flex items-stretch gap-2 overflow-x-auto pb-1">
        {flatStages.length > 1 && (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute left-6 right-6 top-5 z-0 hidden h-[2px] overflow-hidden bg-[var(--border-default)] md:block"
          >
            <div
              className="h-full bg-[#00D4FF] shadow-[0_0_8px_#00D4FF] transition-[width] duration-300"
              style={{ width: `${progressPct}%` }}
            />
          </div>
        )}
        {flatStages.length === 0 && extraExecs.length === 0 ? (
          <div className="py-2 text-xs text-[var(--fg-tertiary)]">
            No stages loaded for this playbook yet.
          </div>
        ) : (
          <>
            {flatStages.map(({ stage, depth, parentLoopId }, idx) => {
              const stageExecs = execsByStageId.get(stage.id) ?? [];
              const latestExec = stageExecs[stageExecs.length - 1] ?? null;
              const isCurrent = activeRun?.currentStageId === stage.id;
              const execStatus =
                stage.kind === "parallel" && stageExecs.length > 0
                  ? stageExecs.some((e) => e.status === "RUNNING")
                    ? "RUNNING"
                    : stageExecs.some((e) => e.status === "FAILED")
                    ? "FAILED"
                    : stageExecs.every((e) => e.status === "SUCCEEDED" || e.status === "EARLY_FINISHED")
                    ? "SUCCEEDED"
                    : latestExec?.status ?? "PENDING"
                  : latestExec?.status ?? (isCurrent ? "RUNNING" : "PENDING");
              const isSelected = !!latestExec && selectedStageExecId === latestExec.id;
              const tier = tierBadge(stage.kind);

              // Aggregate attempts across latest execution (or all execs for parallel tasks)
              const latestAttempts =
                stage.kind === "parallel"
                  ? stageExecs.flatMap((se) => attemptsByStageExec.get(se.id) ?? [])
                  : latestExec
                  ? attemptsByStageExec.get(latestExec.id) ?? []
                  : [];
              const gateLog = latestExec ? gateByStageExec.get(latestExec.id) : undefined;
              const verdict = parseGateVerdict(latestExec?.gateVerdictJson);

              // Build fallback chain pill (e.g., muse -> omp)
              const executorChain = latestAttempts.map(
                (a) => a.executorType || a.profileId || a.modelName || "?"
              );
              const uniqueChain = executorChain.filter(
                (v, i, arr) => i === 0 || v !== arr[i - 1]
              );
              const hasFallback =
                latestAttempts.length > 1 ||
                latestAttempts.some((a) => !!a.fallbackReason);

              // Command gate exit code
              const cmdExit =
                verdict.exitCode ??
                latestAttempts[latestAttempts.length - 1]?.exitCode ??
                undefined;

              // Jev confidence + latency
              const jevConf = gateLog?.minConfidence ?? verdict.minConfidence;
              const jevMs = gateLog?.latencyMs ?? verdict.durationMs;

              // Parallel roles summary
              const parallelMentions =
                stage.kind === "parallel" && stage.tasks
                  ? stage.tasks
                      .map((t) => playbook?.roles[t.role]?.mention || `@${t.role}`)
                      .join(" ‖ ")
                  : null;

              const leadOrSingleRole = stage.role || stage.leadRole;
              const singleMention = leadOrSingleRole
                ? playbook?.roles[leadOrSingleRole]?.mention || `@${leadOrSingleRole}`
                : stage.kind === "review_loop"
                ? `${playbook?.roles[stage.reviewerRole ?? ""]?.mention || `@${stage.reviewerRole}`} ↔ ${
                    playbook?.roles[stage.authorRole ?? ""]?.mention || `@${stage.authorRole}`
                  }`
                : null;

              return (
                <React.Fragment key={stage.id}>
                  {idx > 0 && (
                    <div className="relative z-10 flex shrink-0 items-center text-[var(--fg-tertiary)]">
                      <ArrowRight className="h-3.5 w-3.5" />
                    </div>
                  )}
                  <button
                    type="button"
                    onClick={() => onSelectStageExec(latestExec, stage)}
                    className={`group relative z-10 flex min-w-[172px] max-w-[232px] shrink-0 flex-col justify-between rounded-[2px] border border-t-2 p-2 text-left transition-colors ${
                      isSelected
                        ? "border-[#00D4FF] border-t-[#00D4FF] bg-[var(--bg-surface-active)]"
                        : isCurrent || execStatus === "RUNNING"
                        ? "border-[var(--border-strong)] border-t-[#00D4FF] bg-[var(--bg-surface)]"
                        : execStatus === "WAITING_HITL"
                        ? "border-[#FF9F43]/45 border-t-[#FF9F43] bg-[var(--bg-surface)]"
                        : execStatus === "FAILED"
                        ? "border-[#FF4757]/45 border-t-[#FF4757] bg-[#2D0B12]/35 hover:border-[#FF4757]"
                        : execStatus === "SUCCEEDED" || execStatus === "EARLY_FINISHED"
                        ? "border-[var(--border-default)] border-t-[#26DE81] bg-[var(--bg-surface)] hover:border-[var(--border-strong)]"
                        : "border-[var(--border-subtle)] border-t-[var(--border-default)] bg-[var(--bg-surface)] hover:border-[var(--border-default)]"
                    }`}
                  >
                    <div>
                      <div className="flex items-center justify-between gap-1">
                        <span
                          className={`inline-flex items-center gap-1 rounded-[2px] border px-1 py-0.5 font-mono text-[9px] font-bold ${tier.cls}`}
                        >
                          {stage.kind === "command_gate" && <Terminal className="h-2.5 w-2.5" />}
                          {stage.kind === "decision_gate" && <Gauge className="h-2.5 w-2.5" />}
                          {stage.kind === "hitl_gate" && <ShieldCheck className="h-2.5 w-2.5" />}
                          {stage.kind !== "command_gate" &&
                            stage.kind !== "decision_gate" &&
                            stage.kind !== "hitl_gate" && <Bot className="h-2.5 w-2.5" />}
                          {tier.label}
                        </span>

                        <span
                          className={`rounded-[2px] border px-1 py-0.5 font-mono text-[9px] font-semibold ${statusPillClass(
                            execStatus
                          )}`}
                        >
                          {execStatus}
                        </span>
                      </div>

                      <div className="mt-1.5 truncate text-[12px] font-semibold text-[var(--fg-primary)]" title={stage.title || stage.id}>
                        {stage.title || stage.id}
                      </div>

                      <div className="mt-0.5 flex flex-wrap items-center gap-1 font-mono text-[10px] text-[var(--fg-secondary)]">
                        <span className="truncate">{stage.id}</span>
                        {depth > 0 && parentLoopId && (
                          <span className="rounded-[2px] bg-[var(--bg-inset)] px-1 text-[9px] text-[var(--fg-tertiary)]">
                            in:{parentLoopId}
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="mt-2 flex flex-wrap items-center gap-1">
                      {/* Loop indices */}
                      {latestExec &&
                        (latestExec.outerLoopIndex > 0 || latestExec.innerLoopIndex > 0) && (
                          <span className="rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1 py-0.5 wm-tabular text-[9.5px] text-[#FFB800]">
                            L{latestExec.outerLoopIndex}.{latestExec.innerLoopIndex}
                          </span>
                        )}
                      {stageExecs.length > 1 && (
                        <span className="rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1 py-0.5 wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
                          ×{stageExecs.length}
                        </span>
                      )}

                      {/* System 0 Command Gate exit badge */}
                      {stage.kind === "command_gate" && (
                        <>
                          {cmdExit !== undefined ? (
                            <span
                              className={`inline-flex items-center gap-1 rounded-[2px] border px-1.5 py-0.5 wm-tabular text-[9.5px] font-semibold ${
                                cmdExit === 0
                                  ? "border-[#26DE81]/34 bg-[#26DE81]/12 text-[#26DE81]"
                                  : "border-[#FF4757]/42 bg-[#FF4757]/13 text-[#FF4757]"
                              }`}
                            >
                              {cmdExit === 0 ? (
                                <CheckCircle2 className="h-2.5 w-2.5" />
                              ) : (
                                <XCircle className="h-2.5 w-2.5" />
                              )}
                              exit {cmdExit}
                            </span>
                          ) : (
                            <span className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1 py-0.5 font-mono text-[9.5px] text-[var(--fg-tertiary)]">
                              $0 cmd
                            </span>
                          )}
                          {verdict.durationMs !== undefined && (
                            <span className="wm-tabular text-[9.5px] text-[var(--fg-tertiary)]">
                              {formatDurationMs(verdict.durationMs)}
                            </span>
                          )}
                        </>
                      )}

                      {/* System 1 Jev confidence % + ms badge */}
                      {stage.kind === "decision_gate" && (
                        <>
                          {jevConf !== undefined ? (
                            <span
                              className={`inline-flex items-center gap-1 rounded-[2px] border px-1.5 py-0.5 wm-tabular text-[9.5px] font-semibold ${
                                jevConf >= 0.85
                                  ? "border-[#26DE81]/34 bg-[#26DE81]/12 text-[#26DE81]"
                                  : jevConf >= 0.65
                                  ? "border-[#00D4FF]/35 bg-[#00D4FF]/12 text-[#00D4FF]"
                                  : "border-[#FF9F43]/38 bg-[#FF9F43]/12 text-[#FF9F43]"
                              }`}
                            >
                              {Math.round(jevConf * 100)}% conf
                            </span>
                          ) : (
                            <span className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1 py-0.5 font-mono text-[9.5px] text-[var(--fg-tertiary)]">
                              {gateLog?.provider || stage.provider || "system1"}
                            </span>
                          )}
                          {jevMs !== undefined && (
                            <span className="wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
                              {formatDurationMs(jevMs)}
                            </span>
                          )}
                          {(gateLog?.chosenRoute || verdict.chosenRoute) && (
                            <span className="truncate rounded-[2px] border border-[#00D4FF]/30 bg-[#00D4FF]/10 px-1 py-0.5 font-mono text-[9px] text-[#00D4FF]">
                              → {gateLog?.chosenRoute || verdict.chosenRoute}
                            </span>
                          )}
                        </>
                      )}

                      {/* System 2 Agent + fallback badge (e.g. muse -> omp) */}
                      {stage.kind !== "command_gate" &&
                        stage.kind !== "decision_gate" &&
                        stage.kind !== "hitl_gate" && (
                          <>
                            {(parallelMentions || singleMention) && (
                              <span className="truncate rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[9.5px] text-[#00D4FF]">
                                {parallelMentions || singleMention}
                              </span>
                            )}
                            {stage.kind === "supervisor" && latestExec && (() => {
                              const children = childExecsByParent.get(latestExec.id) ?? [];
                              const dCount = children.filter((c) => c.stageKind === "supervisor_delegate").length;
                              const gCount = children.filter((c) => c.stageKind === "supervisor_gate").length;
                              const runCount = children.filter((c) => c.status === "RUNNING").length;
                              if (dCount === 0 && gCount === 0) return null;
                              return (
                                <span className="rounded-[2px] border border-[#FFB800]/35 bg-[#FFB800]/10 px-1.5 py-0.5 wm-tabular text-[9.5px] text-[#FFB800]">
                                  {dCount} tasks · {gCount} gates{runCount > 0 ? ` (${runCount} live)` : ""}
                                </span>
                              );
                            })()}
                            {uniqueChain.length > 0 && (
                              <span
                                className={`inline-flex items-center gap-1 rounded-[2px] border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${
                                  hasFallback
                                    ? "border-[#FF9F43]/40 bg-[#FF9F43]/12 text-[#FF9F43]"
                                    : "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]"
                                }`}
                                title={
                                  hasFallback
                                    ? `Fallback chain triggered: ${uniqueChain.join(" -> ")}`
                                    : `Executor: ${uniqueChain.join(", ")}`
                                }
                              >
                                <Cpu className="h-2.5 w-2.5" />
                                <span>{uniqueChain.join(" -> ")}</span>
                              </span>
                            )}
                          </>
                        )}
                    </div>
                  </button>
                </React.Fragment>
              );
            })}

            {extraExecs.map((ex) => {
              const exAttempts = attemptsByStageExec.get(ex.id) ?? [];
              const chain = exAttempts
                .map((a) => a.executorType || a.profileId)
                .filter((v, i, arr) => i === 0 || v !== arr[i - 1]);
              const isSelected = selectedStageExecId === ex.id;
              return (
                <React.Fragment key={ex.id}>
                  <div className="relative z-10 flex shrink-0 items-center text-[var(--fg-tertiary)]">
                    <ArrowRight className="h-3.5 w-3.5" />
                  </div>
                  <button
                    type="button"
                    onClick={() => onSelectStageExec(ex, null)}
                    className={`relative z-10 flex min-w-[160px] shrink-0 flex-col justify-between rounded-[2px] border border-t-2 p-2 text-left transition-colors ${
                      isSelected
                        ? "border-[#00D4FF] border-t-[#00D4FF] bg-[var(--bg-surface-active)]"
                        : "border-[var(--border-default)] border-t-[var(--border-strong)] bg-[var(--bg-surface)] hover:border-[var(--border-strong)]"
                    }`}
                  >
                    <div>
                      <div className="flex items-center justify-between gap-1">
                        <span className="inline-flex items-center gap-1 rounded-[2px] border border-[#00D4FF]/30 bg-[#00D4FF]/10 px-1 py-0.5 font-mono text-[9px] text-[#00D4FF]">
                          <GitBranch className="h-2.5 w-2.5" />
                          {ex.stageKind}
                        </span>
                        <span
                          className={`rounded-[2px] border px-1 py-0.5 font-mono text-[9px] ${statusPillClass(
                            ex.status
                          )}`}
                        >
                          {ex.status}
                        </span>
                      </div>
                      <div className="mt-1.5 truncate text-[12px] font-semibold text-[var(--fg-primary)]">
                        {ex.stageId}
                      </div>
                    </div>
                    <div className="mt-2 flex flex-wrap gap-1">
                      {ex.roleId && (
                        <span className="rounded-[2px] bg-[var(--bg-inset)] px-1 py-0.5 font-mono text-[9.5px] text-[#00D4FF]">
                          @{ex.roleId}
                        </span>
                      )}
                      {chain.length > 0 && (
                        <span className="rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1 py-0.5 font-mono text-[9.5px] text-[var(--fg-secondary)]">
                          {chain.join(" -> ")}
                        </span>
                      )}
                    </div>
                  </button>
                </React.Fragment>
              );
            })}
          </>
        )}
      </div>
    </section>
  );
};
