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
        cls: "border-emerald-500/40 bg-emerald-500/10 text-emerald-300",
      };
    case "decision_gate":
      return {
        label: "SYS 1 · JEV",
        cls: "border-violet-500/40 bg-violet-500/15 text-violet-300",
      };
    case "hitl_gate":
      return {
        label: "HITL",
        cls: "border-amber-500/40 bg-amber-500/15 text-amber-300",
      };
    case "loop_group":
      return {
        label: "LOOP",
        cls: "border-zinc-700 bg-zinc-800/80 text-zinc-300",
      };
    case "supervisor":
      return {
        label: "LEAD · SUP",
        cls: "border-indigo-500/50 bg-indigo-500/15 text-indigo-300",
      };
    default:
      return {
        label: "SYS 2",
        cls: "border-sky-500/40 bg-sky-500/10 text-sky-300",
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

  return (
    <section className="border-b border-zinc-800 bg-zinc-950/80 px-3 py-2.5">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="text-[11px] font-bold uppercase tracking-wider text-zinc-400">
            3-Tier DAG Pipeline
          </span>
          {activeRun && (
            <span
              className={`rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold ${statusPillClass(
                activeRun.status
              )}`}
            >
              {activeRun.triggerKind} · {activeRun.status}
            </span>
          )}
          {activeRun && (activeRun.resumeCursor?.outer_loop > 0 || activeRun.resumeCursor?.inner_loop > 0) && (
            <span className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
              <RefreshCw className="h-2.5 w-2.5 text-amber-400" />
              O:{activeRun.resumeCursor.outer_loop} I:{activeRun.resumeCursor.inner_loop}
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5">
          {runs.length > 1 && (
            <div className="flex items-center gap-1 overflow-x-auto">
              {runs.map((r, idx) => (
                <button
                  key={r.id}
                  type="button"
                  onClick={() => onSelectRunId(r.id)}
                  className={`rounded border px-1.5 py-0.5 font-mono text-[10px] transition-colors ${
                    activeRun?.id === r.id
                      ? "border-sky-500/50 bg-sky-500/15 text-sky-300"
                      : "border-zinc-800 bg-zinc-900 text-zinc-400 hover:text-zinc-200"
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
              className="inline-flex items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300 hover:bg-emerald-500/25"
              title="Trigger a new DAG run"
            >
              <Play className="h-2.5 w-2.5" />
              <span>Run DAG</span>
            </button>
          )}
        </div>
      </div>

      <div className="flex items-stretch gap-2 overflow-x-auto pb-1">
        {flatStages.length === 0 && extraExecs.length === 0 ? (
          <div className="py-2 text-xs text-zinc-500">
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
                    <div className="flex shrink-0 items-center text-zinc-700">
                      <ArrowRight className="h-3.5 w-3.5" />
                    </div>
                  )}
                  <button
                    type="button"
                    onClick={() => onSelectStageExec(latestExec, stage)}
                    className={`group flex min-w-[172px] max-w-[230px] shrink-0 flex-col justify-between rounded-md border p-2 text-left transition-all ${
                      isSelected
                        ? "border-sky-400 bg-sky-950/40 ring-1 ring-sky-400/40"
                        : isCurrent || execStatus === "RUNNING"
                        ? "border-sky-500/60 bg-zinc-900/90 shadow-[0_0_0_1px_rgba(56,189,248,0.2)]"
                        : execStatus === "FAILED"
                        ? "border-rose-500/50 bg-rose-950/20 hover:border-rose-400"
                        : execStatus === "SUCCEEDED" || execStatus === "EARLY_FINISHED"
                        ? "border-zinc-700/90 bg-zinc-900/70 hover:border-zinc-500"
                        : "border-zinc-800/80 bg-zinc-900/35 hover:border-zinc-700"
                    }`}
                  >
                    <div>
                      <div className="flex items-center justify-between gap-1">
                        <span
                          className={`inline-flex items-center gap-1 rounded border px-1 py-0.5 font-mono text-[9px] font-bold ${tier.cls}`}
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
                          className={`rounded border px-1 py-0.5 font-mono text-[9px] font-semibold ${statusPillClass(
                            execStatus
                          )}`}
                        >
                          {execStatus}
                        </span>
                      </div>

                      <div className="mt-1.5 truncate text-[11.5px] font-semibold text-zinc-100" title={stage.title || stage.id}>
                        {stage.title || stage.id}
                      </div>

                      <div className="mt-0.5 flex flex-wrap items-center gap-1 font-mono text-[10px] text-zinc-400">
                        <span className="truncate">{stage.id}</span>
                        {depth > 0 && parentLoopId && (
                          <span className="rounded bg-zinc-800 px-1 text-[9px] text-zinc-400">
                            in:{parentLoopId}
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="mt-2 flex flex-wrap items-center gap-1">
                      {/* Loop indices */}
                      {latestExec &&
                        (latestExec.outerLoopIndex > 0 || latestExec.innerLoopIndex > 0) && (
                          <span className="rounded border border-zinc-700 bg-zinc-950 px-1 py-0.5 font-mono text-[9.5px] text-amber-300">
                            L{latestExec.outerLoopIndex}.{latestExec.innerLoopIndex}
                          </span>
                        )}
                      {stageExecs.length > 1 && (
                        <span className="rounded border border-zinc-700 bg-zinc-950 px-1 py-0.5 font-mono text-[9.5px] text-zinc-400">
                          ×{stageExecs.length}
                        </span>
                      )}

                      {/* System 0 Command Gate exit badge */}
                      {stage.kind === "command_gate" && (
                        <>
                          {cmdExit !== undefined ? (
                            <span
                              className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${
                                cmdExit === 0
                                  ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300"
                                  : "border-rose-500/40 bg-rose-500/15 text-rose-300"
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
                            <span className="rounded border border-zinc-800 bg-zinc-950 px-1 py-0.5 font-mono text-[9.5px] text-zinc-500">
                              $0 cmd
                            </span>
                          )}
                          {verdict.durationMs !== undefined && (
                            <span className="font-mono text-[9.5px] text-zinc-500">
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
                              className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${
                                jevConf >= 0.85
                                  ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300"
                                  : jevConf >= 0.65
                                  ? "border-violet-500/40 bg-violet-500/15 text-violet-300"
                                  : "border-amber-500/40 bg-amber-500/15 text-amber-300"
                              }`}
                            >
                              {Math.round(jevConf * 100)}% conf
                            </span>
                          ) : (
                            <span className="rounded border border-zinc-800 bg-zinc-950 px-1 py-0.5 font-mono text-[9.5px] text-zinc-500">
                              {gateLog?.provider || stage.provider || "system1"}
                            </span>
                          )}
                          {jevMs !== undefined && (
                            <span className="font-mono text-[9.5px] text-zinc-400">
                              {formatDurationMs(jevMs)}
                            </span>
                          )}
                          {(gateLog?.chosenRoute || verdict.chosenRoute) && (
                            <span className="truncate rounded border border-violet-500/30 bg-violet-500/10 px-1 py-0.5 font-mono text-[9px] text-violet-200">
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
                              <span className="truncate rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 font-mono text-[9.5px] text-sky-300">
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
                                <span className="rounded border border-indigo-500/35 bg-indigo-500/10 px-1.5 py-0.5 font-mono text-[9.5px] text-indigo-200">
                                  {dCount} tasks · {gCount} gates{runCount > 0 ? ` (${runCount} live)` : ""}
                                </span>
                              );
                            })()}
                            {uniqueChain.length > 0 && (
                              <span
                                className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${
                                  hasFallback
                                    ? "border-amber-500/50 bg-amber-500/15 text-amber-300"
                                    : "border-zinc-700 bg-zinc-950 text-zinc-300"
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
                  <div className="flex shrink-0 items-center text-zinc-700">
                    <ArrowRight className="h-3.5 w-3.5" />
                  </div>
                  <button
                    type="button"
                    onClick={() => onSelectStageExec(ex, null)}
                    className={`flex min-w-[160px] shrink-0 flex-col justify-between rounded-md border p-2 text-left transition-all ${
                      isSelected
                        ? "border-sky-400 bg-sky-950/40"
                        : "border-zinc-800 bg-zinc-900/60 hover:border-zinc-700"
                    }`}
                  >
                    <div>
                      <div className="flex items-center justify-between gap-1">
                        <span className="inline-flex items-center gap-1 rounded border border-cyan-500/30 bg-cyan-500/10 px-1 py-0.5 font-mono text-[9px] text-cyan-300">
                          <GitBranch className="h-2.5 w-2.5" />
                          {ex.stageKind}
                        </span>
                        <span
                          className={`rounded border px-1 py-0.5 font-mono text-[9px] ${statusPillClass(
                            ex.status
                          )}`}
                        >
                          {ex.status}
                        </span>
                      </div>
                      <div className="mt-1.5 truncate text-[11.5px] font-semibold text-zinc-100">
                        {ex.stageId}
                      </div>
                    </div>
                    <div className="mt-2 flex flex-wrap gap-1">
                      {ex.roleId && (
                        <span className="rounded bg-zinc-950 px-1 py-0.5 font-mono text-[9.5px] text-sky-300">
                          @{ex.roleId}
                        </span>
                      )}
                      {chain.length > 0 && (
                        <span className="rounded border border-zinc-700 bg-zinc-950 px-1 py-0.5 font-mono text-[9.5px] text-zinc-300">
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
