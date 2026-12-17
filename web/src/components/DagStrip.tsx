import React, { useMemo, useState } from "react";
import {
  ArrowRight,
  Bot,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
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
      exitCode:
        typeof obj.exitCode === "number"
          ? obj.exitCode
          : typeof obj.exit_code === "number"
          ? obj.exit_code
          : undefined,
      passed: typeof obj.passed === "boolean" ? obj.passed : undefined,
      durationMs:
        typeof obj.durationMs === "number"
          ? obj.durationMs
          : typeof obj.duration_ms === "number"
          ? obj.duration_ms
          : undefined,
      chosenRoute:
        typeof obj.chosenRoute === "string"
          ? obj.chosenRoute
          : typeof obj.chosen_route === "string"
          ? obj.chosen_route
          : undefined,
      minConfidence:
        typeof obj.minConfidence === "number"
          ? obj.minConfidence
          : typeof obj.min_confidence === "number"
          ? obj.min_confidence
          : undefined,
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
        cls: "border-[#46A758]/28 bg-[#46A758]/10 text-[#46A758]",
      };
    case "decision_gate":
      return {
        label: "SYS 1 · JEV",
        cls: "border-[#3291FF]/28 bg-[#3291FF]/10 text-[#3291FF]",
      };
    case "hitl_gate":
      return {
        label: "HITL",
        cls: "border-[#F5A623]/28 bg-[#F5A623]/10 text-[#F5A623]",
      };
    case "loop_group":
      return {
        label: "LOOP",
        cls: "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]",
      };
    case "supervisor":
      return {
        label: "LEAD · SUP",
        cls: "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]",
      };
    default:
      return {
        label: "SYS 2",
        cls: "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]",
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

  const execsByStageId = useMemo(() => {
    const map = new Map<string, StageExecution[]>();
    for (const ex of runExecutions) {
      const list = map.get(ex.stageId) ?? [];
      list.push(ex);
      map.set(ex.stageId, list);
    }
    return map;
  }, [runExecutions]);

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

  const [dagExpanded, setDagExpanded] = useState(false);

  const progressStats = useMemo(() => {
    if (flatStages.length === 0) return { pct: 0, done: 0, total: 0 };
    let score = 0;
    let done = 0;
    for (const { stage } of flatStages) {
      const stageExecs = execsByStageId.get(stage.id) ?? [];
      const latestExec = stageExecs[stageExecs.length - 1];
      const st =
        latestExec?.status ?? (activeRun?.currentStageId === stage.id ? "RUNNING" : "PENDING");
      if (st === "SUCCEEDED" || st === "EARLY_FINISHED" || st === "APPROVED") {
        score += 1;
        done += 1;
      } else if (st === "RUNNING" || st === "WAITING_HITL") {
        score += 0.5;
      }
    }
    return {
      pct: Math.min(100, Math.round((score / flatStages.length) * 100)),
      done,
      total: flatStages.length,
    };
  }, [flatStages, execsByStageId, activeRun?.currentStageId]);

  const progressPct = progressStats.pct;

  const runningExecs = useMemo(
    () => runExecutions.filter((ex) => ex.status === "RUNNING"),
    [runExecutions]
  );

  const statusLineText = useMemo(() => {
    const total = progressStats.total;
    const done = progressStats.done;
    if (activeRun?.status === "WAITING_HITL") {
      return total > 0 ? `Stage ${Math.min(done + 1, total)}/${total} · Waiting HITL approval` : "Waiting HITL approval";
    }
    if (runningExecs.length > 0) {
      const labels = runningExecs
        .map((e) => (e.roleId ? `@${e.roleId}` : e.stageId))
        .slice(0, 3)
        .join(", ");
      const more = runningExecs.length > 3 ? ` +${runningExecs.length - 3}` : "";
      return total > 0
        ? `Stage ${Math.min(done + 1, total)}/${total} · Running ${labels}${more}`
        : `Running ${labels}${more}`;
    }
    if (activeRun?.status === "FAILED") {
      return total > 0 ? `Failed at ${done}/${total} stages` : "Pipeline failed";
    }
    if (activeRun?.status === "COMPLETED" || (total > 0 && done === total)) {
      return total > 0 ? `Completed · ${done}/${total} stages` : "Completed";
    }
    if (activeRun) {
      return total > 0 ? `${activeRun.status} · ${done}/${total} stages` : activeRun.status;
    }
    return total > 0 ? `${total} stages ready` : "Pipeline idle";
  }, [activeRun, progressStats.done, progressStats.total, runningExecs]);

  const statusDotClass = useMemo(() => {
    if (runningExecs.length > 0 || activeRun?.status === "RUNNING") {
      return "bg-[#3291FF] animate-pulse";
    }
    if (activeRun?.status === "FAILED") return "bg-[#E5484D]";
    if (activeRun?.status === "WAITING_HITL") return "bg-[#F5A623]";
    if (activeRun?.status === "COMPLETED") return "bg-[#46A758]";
    return "bg-[var(--fg-tertiary)]";
  }, [activeRun?.status, runningExecs.length]);

  return (
    <section className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 sm:px-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-2">
          <span className={`h-2 w-2 shrink-0 rounded-full ${statusDotClass}`} />
          <span className="truncate text-[12px] font-medium text-[var(--fg-primary)]">
            {statusLineText}
          </span>
          {activeRun && (
            <span
              className={`rounded-full border px-2 py-0.5 font-mono text-[10px] font-medium ${statusPillClass(
                activeRun.status
              )}`}
            >
              {activeRun.status}
            </span>
          )}
          {activeRun &&
            (activeRun.resumeCursor?.outer_loop > 0 || activeRun.resumeCursor?.inner_loop > 0) && (
              <span className="inline-flex items-center gap-1 rounded-full border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 wm-tabular text-[10px] text-[var(--fg-secondary)]">
                <RefreshCw className="h-2.5 w-2.5" />
                O:{activeRun.resumeCursor.outer_loop} I:{activeRun.resumeCursor.inner_loop}
              </span>
            )}
        </div>

        <div className="flex items-center gap-2">
          {progressStats.total > 0 && (
            <div className="hidden items-center gap-2 sm:flex">
              <div className="h-1.5 w-20 overflow-hidden rounded-full bg-[var(--bg-inset)]">
                <div
                  className={`h-full transition-[width] duration-300 ${
                    activeRun?.status === "FAILED"
                      ? "bg-[#E5484D]"
                      : progressPct >= 100
                      ? "bg-[#46A758]"
                      : "bg-[#3291FF]"
                  }`}
                  style={{ width: `${progressPct}%` }}
                />
              </div>
              <span className="wm-tabular text-[10.5px] text-[var(--fg-tertiary)]">
                {progressPct}%
              </span>
            </div>
          )}
          {runs.length > 1 && (
            <div className="inline-flex items-center gap-0.5 overflow-x-auto rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-0.5">
              {runs.map((r, idx) => (
                <button
                  key={r.id}
                  type="button"
                  onClick={() => onSelectRunId(r.id)}
                  className={`rounded-[5px] px-2 py-0.5 wm-tabular text-[10.5px] font-medium transition-colors ${
                    activeRun?.id === r.id
                      ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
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
              className="inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 text-[11.5px] font-medium text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
              title="Trigger a new DAG run"
            >
              <Play className="h-2.5 w-2.5 text-[#46A758]" />
              <span>Run DAG</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => setDagExpanded((v) => !v)}
            className="inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 text-[11.5px] font-medium text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
            aria-expanded={dagExpanded}
            title={dagExpanded ? "Collapse pipeline graph" : "Show full DAG pipeline"}
          >
            {dagExpanded ? (
              <>
                <ChevronDown className="h-3 w-3" />
                <span>Hide DAG</span>
              </>
            ) : (
              <>
                <ChevronRight className="h-3 w-3" />
                <span>Show DAG</span>
              </>
            )}
          </button>
        </div>
      </div>

      {dagExpanded && (
      <div className="relative mt-2.5 flex items-stretch gap-2 overflow-x-auto pb-1">
        {flatStages.length > 1 && (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute left-6 right-6 top-5 z-0 hidden h-[2px] overflow-hidden bg-[var(--border-subtle)] md:block"
          >
            <div
              className="h-full bg-[#3291FF] transition-[width] duration-300"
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
                    : stageExecs.every(
                        (e) => e.status === "SUCCEEDED" || e.status === "EARLY_FINISHED"
                      )
                    ? "SUCCEEDED"
                    : latestExec?.status ?? "PENDING"
                  : latestExec?.status ?? (isCurrent ? "RUNNING" : "PENDING");
              const isSelected = !!latestExec && selectedStageExecId === latestExec.id;
              const tier = tierBadge(stage.kind);

              const latestAttempts =
                stage.kind === "parallel"
                  ? stageExecs.flatMap((se) => attemptsByStageExec.get(se.id) ?? [])
                  : latestExec
                  ? attemptsByStageExec.get(latestExec.id) ?? []
                  : [];
              const gateLog = latestExec ? gateByStageExec.get(latestExec.id) : undefined;
              const verdict = parseGateVerdict(latestExec?.gateVerdictJson);

              const executorChain = latestAttempts.map(
                (a) => a.executorType || a.profileId || a.modelName || "?"
              );
              const uniqueChain = executorChain.filter(
                (v, i, arr) => i === 0 || v !== arr[i - 1]
              );
              const hasFallback =
                latestAttempts.length > 1 || latestAttempts.some((a) => !!a.fallbackReason);

              const cmdExit =
                verdict.exitCode ?? latestAttempts[latestAttempts.length - 1]?.exitCode ?? undefined;

              const jevConf = gateLog?.minConfidence ?? verdict.minConfidence;
              const jevMs = gateLog?.latencyMs ?? verdict.durationMs;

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
                ? `${
                    playbook?.roles[stage.reviewerRole ?? ""]?.mention ||
                    `@${stage.reviewerRole}`
                  } ↔ ${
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
                    className={`group relative z-10 flex min-w-[172px] max-w-[232px] shrink-0 flex-col justify-between rounded-[6px] border p-2.5 text-left transition-colors ${
                      isSelected
                        ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)]"
                        : isCurrent || execStatus === "RUNNING"
                        ? "border-[#3291FF]/45 bg-[var(--bg-elevated)]"
                        : execStatus === "WAITING_HITL"
                        ? "border-[#F5A623]/40 bg-[var(--bg-elevated)]"
                        : execStatus === "FAILED"
                        ? "border-[#E5484D]/40 bg-[#E5484D]/5"
                        : "border-[var(--border-default)] bg-[var(--bg-inset)] hover:border-[var(--border-strong)]"
                    }`}
                  >
                    <div>
                      <div className="flex items-center justify-between gap-1">
                        <span
                          className={`inline-flex items-center gap-1 rounded-[5px] border px-1.5 py-0.5 font-mono text-[9.5px] font-medium ${tier.cls}`}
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
                          className={`rounded-full border px-1.5 py-0.5 font-mono text-[9px] font-medium ${statusPillClass(
                            execStatus
                          )}`}
                        >
                          {execStatus}
                        </span>
                      </div>

                      <div
                        className="mt-1.5 truncate text-[12px] font-semibold text-[var(--fg-primary)]"
                        title={stage.title || stage.id}
                      >
                        {stage.title || stage.id}
                      </div>

                      <div className="mt-0.5 flex flex-wrap items-center gap-1 font-mono text-[10px] text-[var(--fg-secondary)]">
                        <span className="truncate">{stage.id}</span>
                        {depth > 0 && parentLoopId && (
                          <span className="rounded-[4px] bg-[var(--bg-surface)] px-1 text-[9px] text-[var(--fg-tertiary)]">
                            in:{parentLoopId}
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="mt-2 flex flex-wrap items-center gap-1">
                      {latestExec &&
                        (latestExec.outerLoopIndex > 0 || latestExec.innerLoopIndex > 0) && (
                          <span className="rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-1 py-0.5 wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
                            L{latestExec.outerLoopIndex}.{latestExec.innerLoopIndex}
                          </span>
                        )}
                      {stageExecs.length > 1 && (
                        <span className="rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-1 py-0.5 wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
                          ×{stageExecs.length}
                        </span>
                      )}

                      {stage.kind === "command_gate" && (
                        <>
                          {cmdExit !== undefined ? (
                            <span
                              className={`inline-flex items-center gap-1 rounded-full border px-1.5 py-0.5 wm-tabular text-[9.5px] font-medium ${
                                cmdExit === 0
                                  ? "border-[#46A758]/28 bg-[#46A758]/10 text-[#46A758]"
                                  : "border-[#E5484D]/35 bg-[#E5484D]/12 text-[#E5484D]"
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
                            <span className="rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1 py-0.5 font-mono text-[9.5px] text-[var(--fg-tertiary)]">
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

                      {stage.kind === "decision_gate" && (
                        <>
                          {jevConf !== undefined ? (
                            <span
                              className={`inline-flex items-center gap-1 rounded-full border px-1.5 py-0.5 wm-tabular text-[9.5px] font-medium ${
                                jevConf >= 0.85
                                  ? "border-[#46A758]/28 bg-[#46A758]/10 text-[#46A758]"
                                  : jevConf >= 0.65
                                  ? "border-[#3291FF]/28 bg-[#3291FF]/10 text-[#3291FF]"
                                  : "border-[#F5A623]/28 bg-[#F5A623]/10 text-[#F5A623]"
                              }`}
                            >
                              {Math.round(jevConf * 100)}% conf
                            </span>
                          ) : (
                            <span className="rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1 py-0.5 font-mono text-[9.5px] text-[var(--fg-tertiary)]">
                              {gateLog?.provider || stage.provider || "system1"}
                            </span>
                          )}
                          {jevMs !== undefined && (
                            <span className="wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
                              {formatDurationMs(jevMs)}
                            </span>
                          )}
                          {(gateLog?.chosenRoute || verdict.chosenRoute) && (
                            <span className="truncate rounded-[4px] border border-[#3291FF]/28 bg-[#3291FF]/10 px-1 py-0.5 font-mono text-[9px] text-[#3291FF]">
                              → {gateLog?.chosenRoute || verdict.chosenRoute}
                            </span>
                          )}
                        </>
                      )}

                      {stage.kind !== "command_gate" &&
                        stage.kind !== "decision_gate" &&
                        stage.kind !== "hitl_gate" && (
                          <>
                            {(parallelMentions || singleMention) && (
                              <span className="truncate rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[9.5px] text-[var(--fg-primary)]">
                                {parallelMentions || singleMention}
                              </span>
                            )}
                            {stage.kind === "supervisor" &&
                              latestExec &&
                              (() => {
                                const children = childExecsByParent.get(latestExec.id) ?? [];
                                const dCount = children.filter(
                                  (c) => c.stageKind === "supervisor_delegate"
                                ).length;
                                const gCount = children.filter(
                                  (c) => c.stageKind === "supervisor_gate"
                                ).length;
                                const runCount = children.filter(
                                  (c) => c.status === "RUNNING"
                                ).length;
                                if (dCount === 0 && gCount === 0) return null;
                                return (
                                  <span className="rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-1.5 py-0.5 wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
                                    {dCount} tasks · {gCount} gates
                                    {runCount > 0 ? ` (${runCount} live)` : ""}
                                  </span>
                                );
                              })()}
                            {uniqueChain.length > 0 && (
                              <span
                                className={`inline-flex items-center gap-1 rounded-[4px] border px-1.5 py-0.5 font-mono text-[9.5px] font-medium ${
                                  hasFallback
                                    ? "border-[#F5A623]/28 bg-[#F5A623]/10 text-[#F5A623]"
                                    : "border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--fg-secondary)]"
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
                    className={`relative z-10 flex min-w-[160px] shrink-0 flex-col justify-between rounded-[6px] border p-2.5 text-left transition-colors ${
                      isSelected
                        ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)]"
                        : "border-[var(--border-default)] bg-[var(--bg-inset)] hover:border-[var(--border-strong)]"
                    }`}
                  >
                    <div>
                      <div className="flex items-center justify-between gap-1">
                        <span className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[9.5px] text-[var(--fg-secondary)]">
                          <GitBranch className="h-2.5 w-2.5" />
                          {ex.stageKind}
                        </span>
                        <span
                          className={`rounded-full border px-1.5 py-0.5 font-mono text-[9px] ${statusPillClass(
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
                        <span className="rounded-[4px] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[9.5px] text-[var(--fg-primary)]">
                          @{ex.roleId}
                        </span>
                      )}
                      {chain.length > 0 && (
                        <span className="rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[9.5px] text-[var(--fg-secondary)]">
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
      )}
    </section>
  );
};
