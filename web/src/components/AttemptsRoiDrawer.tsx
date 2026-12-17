import React, { useEffect, useMemo, useState } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  ChevronDown,
  ChevronRight,
  Cpu,
  Download,
  Loader2,
  RefreshCw,
  Server,
  TrendingUp,
} from "lucide-react";
import { api } from "../lib/api";
import {
  formatDurationMs,
  formatRelativeTime,
  formatTokens,
  formatUsd,
  statusPillClass,
} from "../lib/format";
import type {
  ExecutionAttempt,
  ModelROIRow,
  Playbook,
  StageExecution,
  Worker,
} from "../types";

interface AttemptsRoiDrawerProps {
  roomPlaybookId: string;
  playbooks: Playbook[];
  executions: StageExecution[];
  attempts: ExecutionAttempt[];
  workers: Worker[];
  selectedStageExecId: string | null;
  onClearStageFilter: () => void;
  onRefreshWorkers?: () => void;
}

export const AttemptsRoiDrawer: React.FC<AttemptsRoiDrawerProps> = ({
  roomPlaybookId,
  playbooks,
  executions,
  attempts,
  workers,
  selectedStageExecId,
  onClearStageFilter,
  onRefreshWorkers,
}) => {
  const [expandedAttemptIds, setExpandedAttemptIds] = useState<Record<string, boolean>>({});
  const [roiPlaybookFilter, setRoiPlaybookFilter] = useState<string>("");
  const [roiRows, setRoiRows] = useState<ModelROIRow[]>([]);
  const [roiLoading, setRoiLoading] = useState(false);
  const [roiError, setRoiError] = useState<string | null>(null);

  const execById = useMemo(() => {
    const m = new Map<string, StageExecution>();
    for (const ex of executions) m.set(ex.id, ex);
    return m;
  }, [executions]);

  const filteredAttempts = useMemo(() => {
    const list = selectedStageExecId
      ? attempts.filter((a) => a.stageExecId === selectedStageExecId)
      : attempts;
    return list;
  }, [attempts, selectedStageExecId]);

  // Group attempts by stageExecId preserving chronological order
  const groupedAttempts = useMemo(() => {
    const groups: { stageExecId: string; exec?: StageExecution; items: ExecutionAttempt[] }[] = [];
    const byExec = new Map<string, ExecutionAttempt[]>();
    for (const a of filteredAttempts) {
      let arr = byExec.get(a.stageExecId);
      if (!arr) {
        arr = [];
        byExec.set(a.stageExecId, arr);
        groups.push({ stageExecId: a.stageExecId, exec: execById.get(a.stageExecId), items: arr });
      }
      arr.push(a);
    }
    for (const g of groups) {
      g.items.sort((a, b) => a.attemptNumber - b.attemptNumber);
    }
    return groups;
  }, [filteredAttempts, execById]);

  const loadRoi = async (pbFilter: string) => {
    setRoiLoading(true);
    setRoiError(null);
    try {
      const res = await api.getModelRoi(pbFilter || undefined);
      setRoiRows(res.rows ?? []);
    } catch (err) {
      setRoiError(err instanceof Error ? err.message : "Failed to load Model ROI");
    } finally {
      setRoiLoading(false);
    }
  };

  useEffect(() => {
    void loadRoi(roiPlaybookFilter);
  }, [roiPlaybookFilter, attempts.length]);

  const maxRoiPerUsd = useMemo(
    () => Math.max(1, ...roiRows.map((r) => r.acceptedCriticalPerUsd || 0)),
    [roiRows]
  );

  const totalRoomCost = useMemo(
    () => attempts.reduce((acc, a) => acc + (a.costUsd || 0), 0),
    [attempts]
  );

  return (
    <div className="flex h-full flex-col overflow-y-auto">
      {/* Section 1: Execution Attempt Lineage */}
      <div className="border-b border-zinc-800 p-3 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <Activity className="h-3.5 w-3.5 text-sky-400" />
            <h3 className="text-xs font-bold uppercase tracking-wider text-zinc-200">
              Execution Attempt Lineage
            </h3>
            <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
              {filteredAttempts.length}
            </span>
          </div>

          <div className="flex items-center gap-2">
            <span className="wm-tabular text-[11px] font-semibold text-[var(--fg-primary)]">
              Room Spend: {formatUsd(totalRoomCost)}
            </span>
            {selectedStageExecId && (
              <button
                type="button"
                onClick={onClearStageFilter}
                className="rounded border border-sky-500/40 bg-sky-500/15 px-1.5 py-0.5 font-mono text-[10px] text-sky-300 hover:bg-sky-500/25"
              >
                Show all stages
              </button>
            )}
          </div>
        </div>

        {groupedAttempts.length === 0 ? (
          <div className="rounded border border-zinc-800/80 bg-zinc-900/40 p-3 text-center text-xs text-zinc-500">
            No execution attempts recorded for this selection yet.
          </div>
        ) : (
          <div className="space-y-2.5">
            {groupedAttempts.map(({ stageExecId, exec, items }) => {
              const hasFallback = items.length > 1 || items.some((a) => !!a.fallbackReason);
              return (
                <div
                  key={stageExecId}
                  className="rounded-md border border-zinc-800 bg-zinc-900/50 p-2.5 space-y-2"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 font-mono text-[11px]">
                      <span className="font-bold text-zinc-100">
                        {exec?.stageId || stageExecId}
                      </span>
                      {exec?.roleId && (
                        <span className="text-sky-300">@{exec.roleId}</span>
                      )}
                      {exec && (exec.outerLoopIndex > 0 || exec.innerLoopIndex > 0) && (
                        <span className="rounded bg-zinc-950 px-1 py-0.5 text-[10px] text-amber-300">
                          L{exec.outerLoopIndex}.{exec.innerLoopIndex}
                        </span>
                      )}
                    </div>
                    {hasFallback && (
                      <span className="inline-flex items-center gap-1 rounded-full border border-[#F5A623]/28 bg-[#F5A623]/10 px-2 py-0.5 font-mono text-[10px] font-medium text-[#F5A623]">
                        <AlertTriangle className="h-2.5 w-2.5" />
                        <span>
                          {items.map((a) => a.executorType || a.profileId).join(" -> ")}
                        </span>
                      </span>
                    )}
                  </div>

                  <div className="space-y-1.5">
                    {items.map((att, idx) => {
                      const isExpanded = expandedAttemptIds[att.id] ?? false;
                      return (
                        <div key={att.id}>
                          {idx > 0 && (
                            <div className="my-1 flex items-center gap-1 pl-2 font-mono text-[10px] text-amber-300">
                              <ArrowRight className="h-3 w-3" />
                              <span>
                                Fallback triggered
                                {items[idx - 1]?.fallbackReason
                                  ? `: ${items[idx - 1]?.fallbackReason}`
                                  : att.fallbackReason
                                  ? `: ${att.fallbackReason}`
                                  : ""}
                              </span>
                            </div>
                          )}

                          <div className="rounded border border-zinc-800 bg-zinc-950/75">
                            <button
                              type="button"
                              onClick={() =>
                                setExpandedAttemptIds((prev) => ({
                                  ...prev,
                                  [att.id]: !isExpanded,
                                }))
                              }
                              className="flex w-full flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 text-left"
                            >
                              <div className="flex flex-wrap items-center gap-1.5">
                                {isExpanded ? (
                                  <ChevronDown className="h-3 w-3 text-zinc-400" />
                                ) : (
                                  <ChevronRight className="h-3 w-3 text-zinc-400" />
                                )}
                                <span className="font-mono text-[10.5px] font-bold text-zinc-300">
                                  #{att.attemptNumber}
                                </span>
                                <span className="rounded border border-zinc-700 bg-zinc-900 px-1.5 py-0.5 font-mono text-[10px] text-sky-300">
                                  {att.profileId}
                                </span>
                                <span className="font-mono text-[10px] text-zinc-400">
                                  {att.executorType}
                                  {att.modelName ? `/${att.modelName}` : ""}
                                </span>
                                {att.fallbackReason && (
                                  <span className="rounded border border-amber-500/40 bg-amber-500/15 px-1.5 py-0.5 font-mono text-[9.5px] text-amber-300">
                                    {att.fallbackReason}
                                  </span>
                                )}
                              </div>

                              <div className="flex flex-wrap items-center gap-2 font-mono text-[10px]">
                                {att.exitCode !== undefined && att.exitCode !== null && (
                                  <span className="text-zinc-400">exit {att.exitCode}</span>
                                )}
                                <span className="text-zinc-300">
                                  {formatDurationMs(att.durationMs)}
                                </span>
                                <span className="text-zinc-400">
                                  {formatTokens(att.inputTokens)}/{formatTokens(att.outputTokens)} tok
                                </span>
                                <span className="text-emerald-300">{formatUsd(att.costUsd)}</span>
                                <span
                                  className={`rounded border px-1 py-0.5 text-[9.5px] font-semibold ${statusPillClass(
                                    att.status
                                  )}`}
                                >
                                  {att.status}
                                </span>
                              </div>
                            </button>

                            {isExpanded && (
                              <div className="border-t border-zinc-800/80 p-2.5 space-y-2 text-[11px]">
                                <div className="flex flex-wrap items-center gap-3 font-mono text-[10px] text-zinc-400">
                                  <span>worker: {att.workerId}</span>
                                  <span>id: {att.id}</span>
                                  {att.fallbackReason && (
                                    <span className="text-amber-300">
                                      reason: {att.fallbackReason}
                                    </span>
                                  )}
                                </div>
                                {att.errorMessage && (
                                  <div className="rounded border border-rose-500/40 bg-rose-500/10 p-2 font-mono text-[11px] text-rose-300">
                                    {att.errorMessage}
                                  </div>
                                )}
                                {att.structuredJson && (
                                  <div>
                                    <div className="mb-1 font-mono text-[10px] uppercase text-zinc-500">
                                      Structured Output
                                    </div>
                                    <pre className="max-h-36 overflow-auto rounded border border-zinc-800 bg-zinc-900 p-2 font-mono text-[10.5px] text-zinc-200">
                                      {att.structuredJson}
                                    </pre>
                                  </div>
                                )}
                                {att.rawOutputText && (
                                  <div>
                                    <div className="mb-1 font-mono text-[10px] uppercase text-zinc-500">
                                      Raw Output Tail
                                    </div>
                                    <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded border border-zinc-800 bg-zinc-900 p-2 font-mono text-[10.5px] text-zinc-300">
                                      {att.rawOutputText}
                                    </pre>
                                  </div>
                                )}
                              </div>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Section 2: Model Friction & ROI Matrix */}
      <div className="border-b border-zinc-800 p-3 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <TrendingUp className="h-3.5 w-3.5 text-emerald-400" />
            <h3 className="text-xs font-bold uppercase tracking-wider text-zinc-200">
              Model Friction &amp; ROI Matrix
            </h3>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <select
              value={roiPlaybookFilter}
              onChange={(e) => setRoiPlaybookFilter(e.target.value)}
              className="rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[10.5px] text-zinc-200 focus:border-sky-500 focus:outline-none"
            >
              <option value="">All Playbooks</option>
              {playbooks.map((pb) => (
                <option key={pb.id} value={pb.id}>
                  {pb.id}
                </option>
              ))}
              {roomPlaybookId && !playbooks.some((p) => p.id === roomPlaybookId) && (
                <option value={roomPlaybookId}>{roomPlaybookId}</option>
              )}
            </select>

            <button
              type="button"
              onClick={() => void loadRoi(roiPlaybookFilter)}
              disabled={roiLoading}
              className="rounded border border-zinc-700 bg-zinc-950 p-1 text-zinc-400 hover:text-zinc-100"
              title="Refresh ROI"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${roiLoading ? "animate-spin" : ""}`} />
            </button>

            <a
              href={api.modelRoiCsvUrl(roiPlaybookFilter || undefined)}
              download
              className="inline-flex items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-1 font-mono text-[10.5px] font-semibold text-emerald-300 hover:bg-emerald-500/25"
            >
              <Download className="h-3 w-3" />
              <span>CSV</span>
            </a>
          </div>
        </div>

        {roiError && (
          <div className="rounded border border-rose-500/40 bg-rose-500/10 p-2 text-xs text-rose-300">
            {roiError}
          </div>
        )}

        {roiLoading && roiRows.length === 0 ? (
          <div className="flex items-center justify-center py-6 text-xs text-zinc-400">
            <Loader2 className="mr-2 h-4 w-4 animate-spin" /> Loading Model ROI...
          </div>
        ) : roiRows.length === 0 ? (
          <div className="rounded border border-zinc-800/80 bg-zinc-900/40 p-3 text-center text-xs text-zinc-500">
            No cross-model review findings scored yet. Accept/Dismiss findings in Debate Matrix to populate ROI.
          </div>
        ) : (
          <div className="space-y-2">
            {/* Compact Table */}
            <div className="overflow-x-auto rounded border border-zinc-800 bg-zinc-950">
              <table className="w-full text-left font-mono text-[10.5px]">
                <thead className="border-b border-zinc-800 bg-zinc-900/80 text-zinc-400">
                  <tr>
                    <th className="px-2 py-1.5">Reviewer → Author</th>
                    <th className="px-2 py-1.5 text-right">Find</th>
                    <th className="px-2 py-1.5 text-right">Crit OK</th>
                    <th className="px-2 py-1.5 text-right">Friction</th>
                    <th className="px-2 py-1.5 text-right">Spend</th>
                    <th className="px-2 py-1.5 text-right">Crit/$</th>
                  </tr>
                </thead>
                <tbody>
                  {roiRows.map((row, idx) => {
                    const roiWidth = Math.min(
                      100,
                      Math.round(((row.acceptedCriticalPerUsd || 0) / maxRoiPerUsd) * 100)
                    );
                    const fricPct = Math.round((row.frictionRate || 0) * 100);
                    return (
                      <tr
                        key={`${row.reviewerModel}-${row.authorModel}-${idx}`}
                        className="border-b border-zinc-900 last:border-b-0 hover:bg-zinc-900/40"
                      >
                        <td className="px-2 py-1.5">
                          <div className="font-semibold text-zinc-100">
                            <span className="text-sky-300">{row.reviewerModel}</span>
                            <span className="mx-1 text-zinc-500">→</span>
                            <span className="text-amber-300">{row.authorModel}</span>
                          </div>
                          <div className="mt-1 h-1 w-full overflow-hidden rounded-full bg-zinc-800">
                            <div
                              className="h-full rounded-full bg-emerald-400"
                              style={{ width: `${Math.max(4, roiWidth)}%` }}
                            />
                          </div>
                        </td>
                        <td className="px-2 py-1.5 text-right text-zinc-300">
                          {row.totalFindings}
                        </td>
                        <td className="px-2 py-1.5 text-right font-semibold text-emerald-300">
                          {row.acceptedCriticalCount}
                        </td>
                        <td className="px-2 py-1.5 text-right">
                          <span
                            className={
                              fricPct > 35
                                ? "text-rose-300"
                                : fricPct > 15
                                ? "text-amber-300"
                                : "text-zinc-300"
                            }
                          >
                            {fricPct}%
                          </span>
                          <span className="ml-1 text-zinc-500">({row.frictionRejectedCount})</span>
                        </td>
                        <td className="px-2 py-1.5 text-right wm-tabular text-[var(--fg-secondary)]">
                          {formatUsd(row.reviewerCostUsd)}
                        </td>
                        <td className="px-2 py-1.5 text-right wm-tabular font-semibold text-[#46A758]">
                          {row.acceptedCriticalPerUsd.toFixed(1)}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>
        )}
      </div>

      {/* Section 3: Active Workers */}
      <div className="p-3 space-y-2">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-1.5">
            <Server className="h-3.5 w-3.5 text-zinc-400" />
            <h3 className="text-xs font-bold uppercase tracking-wider text-zinc-200">
              Active Workers
            </h3>
            <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
              {workers.length}
            </span>
          </div>
          {onRefreshWorkers && (
            <button
              type="button"
              onClick={onRefreshWorkers}
              className="rounded border border-zinc-800 bg-zinc-900 p-1 text-zinc-400 hover:text-zinc-100"
              title="Refresh workers"
            >
              <RefreshCw className="h-3 w-3" />
            </button>
          )}
        </div>

        {workers.length === 0 ? (
          <div className="rounded border border-zinc-800/80 bg-zinc-900/40 p-3 text-xs text-zinc-500">
            Running with local InProcessWorker pool (no remote Tailscale workers registered).
          </div>
        ) : (
          <div className="space-y-1.5">
            {workers.map((w) => (
              <div
                key={w.id}
                className="flex flex-wrap items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-900/50 px-2.5 py-2"
              >
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <Cpu className="h-3 w-3 text-sky-400" />
                    <span className="text-xs font-semibold text-zinc-100">{w.displayName}</span>
                    <span className="font-mono text-[10px] text-zinc-500">({w.id})</span>
                  </div>
                  {w.endpointUrl && (
                    <div className="mt-0.5 font-mono text-[10px] text-zinc-400">
                      {w.endpointUrl}
                    </div>
                  )}
                  {w.capabilities && w.capabilities.length > 0 && (
                    <div className="mt-1 flex flex-wrap gap-1">
                      {w.capabilities.map((cap) => (
                        <span
                          key={cap}
                          className="rounded border border-zinc-700 bg-zinc-950 px-1 py-0.5 font-mono text-[9.5px] text-zinc-300"
                        >
                          {cap}
                        </span>
                      ))}
                    </div>
                  )}
                </div>

                <div className="flex flex-col items-end gap-1">
                  <span
                    className={`rounded border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${statusPillClass(
                      w.status
                    )}`}
                  >
                    {w.status}
                  </span>
                  <span className="font-mono text-[10px] text-zinc-500">
                    {formatRelativeTime(w.lastHeartbeatAt)}
                  </span>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};
