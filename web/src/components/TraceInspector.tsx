import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  AlertTriangle,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  GitCompare,
  Loader2,
  Maximize2,
  Minimize2,
  RefreshCw,
  Terminal,
  X,
  Zap,
} from "lucide-react";
import { AttemptsRoiDrawer } from "./AttemptsRoiDrawer";
import { api } from "../lib/api";
import { copyToClipboard } from "../lib/clipboard";
import {
  formatDurationMs,
  formatTokens,
  formatUsd,
  statusPillClass,
} from "../lib/format";
import type {
  ExecutionAttempt,
  Playbook,
  Run,
  StageExecution,
  TraceAnalysis,
  TraceComparison,
  TracePayload,
  TraceSpan,
  Worker,
} from "../types";

interface TraceInspectorProps {
  roomId: string;
  roomPlaybookId: string;
  runs: Run[];
  selectedRunId: string | null;
  onSelectRunId: (runId: string) => void;
  playbooks: Playbook[];
  executions: StageExecution[];
  attempts: ExecutionAttempt[];
  workers: Worker[];
  selectedStageExecId: string | null;
  onClearStageFilter: () => void;
  onRefreshWorkers?: () => void;
  liveSpansByRun: Record<string, TraceSpan[]>;
}

type TraceSubTab = "waterfall" | "bottlenecks" | "attempts";
type PayloadTab = "overview" | "prompt" | "tool" | "output";

interface SpanTreeNode {
  span: TraceSpan;
  depth: number;
  hasChildren: boolean;
}

function spanKindBadgeClass(kind: string): string {
  switch (kind) {
    case "run":
      return "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-primary)]";
    case "stage":
      return "border-[var(--border-subtle)] bg-[var(--bg-elevated)] text-[var(--fg-secondary)]";
    case "lead_round":
      return "border-[#3291FF]/35 bg-[#3291FF]/12 text-[#74B5FF]";
    case "lead_tool":
      return "border-[#3291FF]/25 bg-[#3291FF]/8 text-[#A2CEFF]";
    case "system0_gate":
      return "border-[#46A758]/35 bg-[#46A758]/12 text-[#7DD394]";
    case "system1_router":
      return "border-[#F5A623]/35 bg-[#F5A623]/12 text-[#F7C266]";
    case "human_steer":
      return "border-white/30 bg-white/10 text-white";
    case "pm_curate":
      return "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]";
    default:
      return "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]";
  }
}

function spanBarColor(status: string, kind: string): string {
  if (status === "ERROR") return "#E5484D";
  if (status === "FALLBACK") return "#F5A623";
  if (status === "SKIPPED") return "#52525B";
  switch (kind) {
    case "system0_gate":
      return "#46A758";
    case "system1_router":
      return "#F5A623";
    case "lead_round":
    case "lead_tool":
      return "#3291FF";
    default:
      return "#60A5FA";
  }
}

export const TraceInspector: React.FC<TraceInspectorProps> = ({
  roomId,
  roomPlaybookId,
  runs,
  selectedRunId,
  onSelectRunId,
  playbooks,
  executions,
  attempts,
  workers,
  selectedStageExecId,
  onClearStageFilter,
  onRefreshWorkers,
  liveSpansByRun,
}) => {
  const [subTab, setSubTab] = useState<TraceSubTab>("waterfall");
  const [fullscreen, setFullscreen] = useState(false);

  const effectiveRunId = useMemo(() => {
    if (selectedRunId && runs.some((r) => r.id === selectedRunId)) {
      return selectedRunId;
    }
    return runs[runs.length - 1]?.id ?? "";
  }, [runs, selectedRunId]);

  const [fetchedRun, setFetchedRun] = useState<Run | null>(null);
  const [fetchedSpans, setFetchedSpans] = useState<TraceSpan[]>([]);
  const [analysis, setAnalysis] = useState<TraceAnalysis | null>(null);
  const [traceLoading, setTraceLoading] = useState(false);
  const [traceError, setTraceError] = useState<string | null>(null);

  const [collapsedSpanIds, setCollapsedSpanIds] = useState<Record<string, boolean>>({});
  const [selectedSpan, setSelectedSpan] = useState<TraceSpan | null>(null);
  const [payloadTab, setPayloadTab] = useState<PayloadTab>("overview");
  const [payloadData, setPayloadData] = useState<TracePayload | null>(null);
  const [payloadLoading, setPayloadLoading] = useState(false);
  const [payloadError, setPayloadError] = useState<string | null>(null);
  const [copiedPayload, setCopiedPayload] = useState(false);

  const [compareRunId, setCompareRunId] = useState<string>("");
  const [comparison, setComparison] = useState<TraceComparison | null>(null);
  const [compareLoading, setCompareLoading] = useState(false);

  const activeRunObj = useMemo(
    () => runs.find((r) => r.id === effectiveRunId) ?? fetchedRun,
    [runs, effectiveRunId, fetchedRun]
  );

  const loadTrace = useCallback(async (runId: string) => {
    if (!roomId || !runId) {
      setFetchedSpans([]);
      setAnalysis(null);
      return;
    }
    setTraceLoading(true);
    setTraceError(null);
    try {
      const res = await api.getRunTrace(roomId, runId);
      setFetchedRun(res.run);
      setFetchedSpans(res.spans ?? []);
      setAnalysis(res.analysis ?? null);
    } catch (err) {
      setTraceError(err instanceof Error ? err.message : "Failed to load run trace");
    } finally {
      setTraceLoading(false);
    }
  }, [roomId]);

  useEffect(() => {
    setSelectedSpan(null);
    setPayloadData(null);
    void loadTrace(effectiveRunId);
  }, [effectiveRunId, activeRunObj?.status, runs.length, loadTrace]);

  useEffect(() => {
    if (!fullscreen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFullscreen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [fullscreen]);

  useEffect(() => {
    if (!compareRunId || !effectiveRunId || compareRunId === effectiveRunId) {
      setComparison(null);
      return;
    }
    let cancelled = false;
    setCompareLoading(true);
    api
      .compareRunTraces(roomId, compareRunId, effectiveRunId)
      .then((res) => {
        if (!cancelled) setComparison(res.comparison);
      })
      .catch(() => {
        if (!cancelled) setComparison(null);
      })
      .finally(() => {
        if (!cancelled) setCompareLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [roomId, compareRunId, effectiveRunId]);

  // Merge SSE live spans cleanly with fetched snapshot
  const mergedSpans = useMemo(() => {
    const map = new Map<string, TraceSpan>();
    for (const sp of fetchedSpans) map.set(sp.id, sp);
    for (const lsp of liveSpansByRun[effectiveRunId] ?? []) {
      map.set(lsp.id, lsp);
    }
    const list = Array.from(map.values());
    list.sort((a, b) => {
      const ta = Date.parse(a.startedAt) || 0;
      const tb = Date.parse(b.startedAt) || 0;
      if (ta !== tb) return ta - tb;
      return a.id.localeCompare(b.id);
    });
    return list;
  }, [fetchedSpans, liveSpansByRun, effectiveRunId]);

  const visibleSpans = useMemo(() => {
    if (!selectedStageExecId) return mergedSpans;
    const directIds = new Set<string>();
    for (const sp of mergedSpans) {
      if (sp.stageExecId === selectedStageExecId || sp.id === selectedStageExecId) {
        directIds.add(sp.id);
      }
    }
    // Include children of matched spans (e.g., attempt -> lead_round -> lead_tool)
    let changed = true;
    while (changed) {
      changed = false;
      for (const sp of mergedSpans) {
        if (!directIds.has(sp.id) && sp.parentSpanId && directIds.has(sp.parentSpanId)) {
          directIds.add(sp.id);
          changed = true;
        }
      }
    }
    const out = mergedSpans.filter((sp) => directIds.has(sp.id) || sp.spanKind === "run");
    return out.length > 0 ? out : mergedSpans;
  }, [mergedSpans, selectedStageExecId]);

  const timelineBounds = useMemo(() => {
    let minMs = Number.POSITIVE_INFINITY;
    let maxMs = 0;
    for (const sp of visibleSpans) {
      const s = Date.parse(sp.startedAt);
      const e = Date.parse(sp.endedAt);
      if (!Number.isNaN(s) && s < minMs) minMs = s;
      if (!Number.isNaN(e) && e > maxMs) maxMs = e;
      if (!Number.isNaN(s) && s + sp.durationMs > maxMs) maxMs = s + sp.durationMs;
    }
    if (!Number.isFinite(minMs)) minMs = 0;
    const spanTotal = Math.max(1, maxMs - minMs);
    return { minMs, spanTotal };
  }, [visibleSpans]);

  const treeNodes = useMemo((): SpanTreeNode[] => {
    const idSet = new Set(visibleSpans.map((s) => s.id));
    const childMap = new Map<string, TraceSpan[]>();
    const roots: TraceSpan[] = [];
    for (const sp of visibleSpans) {
      if (!sp.parentSpanId || !idSet.has(sp.parentSpanId)) {
        roots.push(sp);
      } else {
        const arr = childMap.get(sp.parentSpanId) ?? [];
        arr.push(sp);
        childMap.set(sp.parentSpanId, arr);
      }
    }
    const out: SpanTreeNode[] = [];
    const walk = (sp: TraceSpan, depth: number) => {
      const kids = childMap.get(sp.id) ?? [];
      out.push({ span: sp, depth, hasChildren: kids.length > 0 });
      if (!collapsedSpanIds[sp.id]) {
        for (const k of kids) walk(k, depth + 1);
      }
    };
    for (const r of roots) walk(r, 0);
    return out;
  }, [visibleSpans, collapsedSpanIds]);

  const openSpanInspector = async (sp: TraceSpan) => {
    setSelectedSpan(sp);
    setPayloadData(null);
    setPayloadError(null);
    if (!sp.payloadRef) return;
    setPayloadLoading(true);
    try {
      const res = await api.getTracePayload(roomId, sp.runId, sp.payloadRef);
      setPayloadData(res.payload);
      if (res.payload.errorBody || res.payload.stderr) {
        setPayloadTab("output");
      } else if (res.payload.toolArgs || res.payload.toolOutput) {
        setPayloadTab("tool");
      } else if (res.payload.prompt || res.payload.systemPrompt) {
        setPayloadTab("prompt");
      } else {
        setPayloadTab("overview");
      }
    } catch (err) {
      setPayloadError(err instanceof Error ? err.message : "Failed to load payload");
    } finally {
      setPayloadLoading(false);
    }
  };

  const jumpToSpanById = (spanId: string) => {
    const match = mergedSpans.find((s) => s.id === spanId);
    setSubTab("waterfall");
    if (match) {
      void openSpanInspector(match);
    }
  };

  const kpis = analysis?.kpis;
  const bottlenecks = analysis?.bottlenecks ?? [];
  const otherRuns = useMemo(() => runs.filter((r) => r.id !== effectiveRunId), [runs, effectiveRunId]);

  const renderPayloadDetail = () => {
    if (!selectedSpan) return null;
    const copyText =
      payloadTab === "prompt"
        ? [payloadData?.systemPrompt, payloadData?.prompt].filter(Boolean).join("\n\n---\n\n")
        : payloadTab === "tool"
        ? [payloadData?.toolArgs, payloadData?.toolOutput].filter(Boolean).join("\n\n---\n\n")
        : [payloadData?.output, payloadData?.stderr, payloadData?.errorBody, selectedSpan.errorMessage]
            .filter(Boolean)
            .join("\n\n---\n\n");

    return (
      <div className="flex flex-col border-t border-[var(--border-subtle)] bg-[#050505]">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-3 py-1.5">
          <div className="flex items-center gap-2 min-w-0">
            <Terminal className="h-3.5 w-3.5 shrink-0 text-[#3291FF]" />
            <span className="truncate font-mono text-[11px] font-semibold text-[var(--fg-primary)]">
              {selectedSpan.name}
            </span>
            <span className={`rounded-full border px-1.5 py-0.2 font-mono text-[9.5px] ${statusPillClass(selectedSpan.status)}`}>
              {selectedSpan.status}
            </span>
            {payloadData?.truncated && (
              <span className="rounded border border-[#F5A623]/30 bg-[#F5A623]/10 px-1 font-mono text-[9.5px] text-[#F5A623]">
                64KB cap
              </span>
            )}
          </div>
          <div className="flex items-center gap-1.5">
            {copyText && (
              <button
                type="button"
                onClick={async () => {
                  const ok = await copyToClipboard(copyText);
                  if (ok) {
                    setCopiedPayload(true);
                    setTimeout(() => setCopiedPayload(false), 1200);
                  }
                }}
                className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-2 py-0.5 text-[10px] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
              >
                {copiedPayload ? <Check className="h-3 w-3 text-[#46A758]" /> : <Copy className="h-3 w-3" />}
                {copiedPayload ? "Copied" : "Copy"}
              </button>
            )}
            <button
              type="button"
              onClick={() => setSelectedSpan(null)}
              className="rounded-[5px] p-0.5 text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
              title="Close inspector"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>

        <div className="flex items-center gap-1 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
          {(
            [
              { id: "overview", label: "Overview" },
              { id: "prompt", label: "Prompt" },
              { id: "tool", label: "Tool I/O" },
              { id: "output", label: "Output / Err" },
            ] as const
          ).map((t) => (
            <button
              key={t.id}
              type="button"
              onClick={() => setPayloadTab(t.id)}
              className={`rounded-[5px] px-2 py-0.5 text-[10.5px] font-medium transition-colors ${
                payloadTab === t.id
                  ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                  : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>

        <div className="max-h-60 overflow-y-auto p-2.5 text-[11px]">
          {payloadLoading && (
            <div className="flex items-center gap-2 text-[var(--fg-secondary)]">
              <Loader2 className="h-3.5 w-3.5 animate-spin" /> Loading redacted debug payload…
            </div>
          )}
          {payloadError && (
            <div className="rounded border border-[#E5484D]/35 bg-[#E5484D]/10 px-2 py-1 font-mono text-[10.5px] text-[#F59497]">
              {payloadError}
            </div>
          )}

          {payloadTab === "overview" && (
            <div className="grid grid-cols-2 gap-1.5 font-mono text-[10.5px]">
              <div><span className="text-[var(--fg-tertiary)]">Span ID:</span> {selectedSpan.id}</div>
              <div><span className="text-[var(--fg-tertiary)]">Kind:</span> {selectedSpan.spanKind}</div>
              <div><span className="text-[var(--fg-tertiary)]">Role / Profile:</span> {selectedSpan.roleId || "—"} · {selectedSpan.profileId || selectedSpan.executorType || "—"}</div>
              <div><span className="text-[var(--fg-tertiary)]">Model:</span> {selectedSpan.modelName || "—"}</div>
              <div><span className="text-[var(--fg-tertiary)]">Duration:</span> {formatDurationMs(selectedSpan.durationMs)}</div>
              <div><span className="text-[var(--fg-tertiary)]">TTFT / ColdStart:</span> {selectedSpan.ttftMs ?? 0}ms / {selectedSpan.coldStartMs ?? 0}ms</div>
              <div><span className="text-[var(--fg-tertiary)]">Tokens (in/cache/out):</span> {selectedSpan.inputTokens ?? 0} / {selectedSpan.cachedInputTokens ?? 0} / {selectedSpan.outputTokens ?? 0}</div>
              <div><span className="text-[var(--fg-tertiary)]">Cost:</span> {formatUsd(selectedSpan.costUsd)}</div>
              {selectedSpan.attributes && Object.keys(selectedSpan.attributes).length > 0 && (
                <pre className="col-span-2 mt-1 max-h-28 overflow-auto rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 text-[10px] text-[var(--fg-secondary)]">
                  {JSON.stringify(selectedSpan.attributes, null, 2)}
                </pre>
              )}
            </div>
          )}

          {payloadTab === "prompt" && (
            <div className="space-y-2">
              {!payloadData?.systemPrompt && !payloadData?.prompt ? (
                <div className="text-[var(--fg-tertiary)]">No prompt payload recorded on this span.</div>
              ) : (
                <>
                  {payloadData?.systemPrompt && (
                    <div>
                      <div className="mb-1 font-mono text-[9.5px] uppercase text-[var(--fg-tertiary)]">System Prompt</div>
                      <pre className="whitespace-pre-wrap break-words rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 font-mono text-[10.5px] text-[var(--fg-secondary)]">
                        {payloadData.systemPrompt}
                      </pre>
                    </div>
                  )}
                  {payloadData?.prompt && (
                    <div>
                      <div className="mb-1 font-mono text-[9.5px] uppercase text-[var(--fg-tertiary)]">Prompt / Input</div>
                      <pre className="whitespace-pre-wrap break-words rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 font-mono text-[10.5px] text-[var(--fg-primary)]">
                        {payloadData.prompt}
                      </pre>
                    </div>
                  )}
                </>
              )}
            </div>
          )}

          {payloadTab === "tool" && (
            <div className="space-y-2">
              {!payloadData?.toolArgs && !payloadData?.toolOutput ? (
                <div className="text-[var(--fg-tertiary)]">No tool I/O recorded on this span.</div>
              ) : (
                <>
                  {payloadData?.toolArgs && (
                    <div>
                      <div className="mb-1 font-mono text-[9.5px] uppercase text-[var(--fg-tertiary)]">Tool Arguments</div>
                      <pre className="whitespace-pre-wrap break-words rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 font-mono text-[10.5px] text-[var(--fg-primary)]">
                        {payloadData.toolArgs}
                      </pre>
                    </div>
                  )}
                  {payloadData?.toolOutput && (
                    <div>
                      <div className="mb-1 font-mono text-[9.5px] uppercase text-[var(--fg-tertiary)]">Tool Result</div>
                      <pre className="whitespace-pre-wrap break-words rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 font-mono text-[10.5px] text-[var(--fg-secondary)]">
                        {payloadData.toolOutput}
                      </pre>
                    </div>
                  )}
                </>
              )}
            </div>
          )}

          {payloadTab === "output" && (
            <div className="space-y-2">
              {(payloadData?.errorBody || selectedSpan.errorMessage) && (
                <div>
                  <div className="mb-1 font-mono text-[9.5px] uppercase text-[#F59497]">
                    Error {payloadData?.httpStatus ? `(HTTP ${payloadData.httpStatus})` : ""}
                  </div>
                  <pre className="whitespace-pre-wrap break-words rounded border border-[#E5484D]/35 bg-[#E5484D]/10 p-2 font-mono text-[10.5px] text-[#F59497]">
                    {payloadData?.errorBody || selectedSpan.errorMessage}
                  </pre>
                </div>
              )}
              {payloadData?.stderr && (
                <div>
                  <div className="mb-1 font-mono text-[9.5px] uppercase text-[#F5A623]">Stderr</div>
                  <pre className="whitespace-pre-wrap break-words rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 font-mono text-[10.5px] text-[#F7C266]">
                    {payloadData.stderr}
                  </pre>
                </div>
              )}
              {payloadData?.output ? (
                <div>
                  <div className="mb-1 font-mono text-[9.5px] uppercase text-[var(--fg-tertiary)]">Output</div>
                  <pre className="whitespace-pre-wrap break-words rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 font-mono text-[10.5px] text-[var(--fg-primary)]">
                    {payloadData.output}
                  </pre>
                </div>
              ) : (
                !payloadData?.errorBody && !selectedSpan.errorMessage && !payloadData?.stderr && (
                  <div className="text-[var(--fg-tertiary)]">No text output recorded on this span.</div>
                )
              )}
            </div>
          )}
        </div>
      </div>
    );
  };

  const innerContent = (
    <div className="flex h-full flex-col bg-[var(--bg-surface)] text-[var(--fg-primary)]">
      {/* Toolbar */}
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-3 py-2">
        <div className="flex flex-wrap items-center gap-1.5">
          <select
            value={effectiveRunId}
            onChange={(e) => onSelectRunId(e.target.value)}
            disabled={runs.length === 0}
            className="h-7 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 font-mono text-[10.5px] text-[var(--fg-primary)] outline-none"
          >
            {runs.length === 0 ? (
              <option value="">No runs</option>
            ) : (
              [...runs].reverse().map((r, idx) => (
                <option key={r.id} value={r.id}>
                  Run #{runs.length - idx} · {r.status}
                </option>
              ))
            )}
          </select>

          {otherRuns.length > 0 && (
            <div className="inline-flex items-center gap-1 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 h-7">
              <GitCompare className="h-3 w-3 text-[var(--fg-tertiary)]" />
              <select
                value={compareRunId}
                onChange={(e) => {
                  setCompareRunId(e.target.value);
                  if (e.target.value) setSubTab("bottlenecks");
                }}
                className="bg-transparent font-mono text-[10px] text-[var(--fg-secondary)] outline-none"
                title="Compare baseline run against selected run"
              >
                <option value="">Compare run…</option>
                {otherRuns.map((r) => (
                  <option key={r.id} value={r.id}>
                    vs {r.id.slice(0, 12)} ({r.status})
                  </option>
                ))}
              </select>
            </div>
          )}
        </div>

        <div className="flex items-center gap-1">
          {effectiveRunId && (
            <>
              {(["json", "jsonl", "chrome"] as const).map((fmt) => (
                <a
                  key={fmt}
                  href={api.exportRunTraceUrl(roomId, effectiveRunId, fmt)}
                  download
                  className="inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2 font-mono text-[10px] text-[var(--fg-secondary)] hover:border-[var(--border-default)] hover:text-[var(--fg-primary)]"
                  title={`Download ${fmt.toUpperCase()} trace`}
                >
                  <Download className="h-2.5 w-2.5" />
                  {fmt}
                </a>
              ))}
            </>
          )}
          <button
            type="button"
            onClick={() => void loadTrace(effectiveRunId)}
            disabled={traceLoading || !effectiveRunId}
            className="inline-flex h-7 w-7 items-center justify-center rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)] disabled:opacity-40"
            title="Refresh trace"
          >
            <RefreshCw className={`h-3 w-3 ${traceLoading ? "animate-spin" : ""}`} />
          </button>
          <button
            type="button"
            onClick={() => setFullscreen((f) => !f)}
            className="inline-flex h-7 w-7 items-center justify-center rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
            title={fullscreen ? "Exit fullscreen" : "Expand fullscreen"}
          >
            {fullscreen ? <Minimize2 className="h-3.5 w-3.5" /> : <Maximize2 className="h-3.5 w-3.5" />}
          </button>
        </div>
      </div>

      {/* KPI Summary Strip */}
      {kpis && (
        <div className="grid shrink-0 grid-cols-3 sm:grid-cols-6 gap-1.5 border-b border-[var(--border-subtle)] bg-[var(--bg-canvas)] px-3 py-2">
          <div className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
            <div className="text-[9.5px] text-[var(--fg-tertiary)]">Wall Time</div>
            <div className="wm-tabular font-mono text-[11px] font-semibold">
              {formatDurationMs(kpis.wallTimeMs)}
              {kpis.parallelSpeedup > 1.1 && (
                <span className="ml-1 text-[9.5px] text-[#46A758]">{kpis.parallelSpeedup.toFixed(1)}x</span>
              )}
            </div>
          </div>
          <div className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
            <div className="text-[9.5px] text-[var(--fg-tertiary)]">Avg TTFT</div>
            <div className="wm-tabular font-mono text-[11px] font-semibold">
              {kpis.avgTtftMs > 0 ? `${Math.round(kpis.avgTtftMs)}ms` : "—"}
            </div>
          </div>
          <div className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
            <div className="text-[9.5px] text-[var(--fg-tertiary)]">CLI Cold</div>
            <div className={`wm-tabular font-mono text-[11px] font-semibold ${kpis.coldStartPct >= 0.4 ? "text-[#F5A623]" : ""}`}>
              {kpis.totalColdStartMs > 0 ? `${Math.round(kpis.coldStartPct * 100)}%` : "0%"}
            </div>
          </div>
          <div className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
            <div className="text-[9.5px] text-[var(--fg-tertiary)]">Cache Hit</div>
            <div className={`wm-tabular font-mono text-[11px] font-semibold ${kpis.cacheHitRate >= 0.5 ? "text-[#46A758]" : ""}`}>
              {kpis.totalInputTokens > 0 ? `${(kpis.cacheHitRate * 100).toFixed(0)}%` : "—"}
            </div>
          </div>
          <div className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
            <div className="text-[9.5px] text-[var(--fg-tertiary)]">Tokens</div>
            <div className="wm-tabular font-mono text-[11px] font-semibold">
              {formatTokens(kpis.totalInputTokens)} / {formatTokens(kpis.totalOutputTokens)}
            </div>
          </div>
          <div className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
            <div className="text-[9.5px] text-[var(--fg-tertiary)]">Cost · Sys0/1</div>
            <div className="wm-tabular font-mono text-[11px] font-semibold">
              {formatUsd(kpis.totalCostUsd)} · {kpis.system0GateCount}/{kpis.system1FastHops}
            </div>
          </div>
        </div>
      )}

      {/* Sub-Tabs */}
      <div className="flex shrink-0 items-center justify-between border-b border-[var(--border-subtle)] px-3 py-1.5">
        <div className="inline-flex rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-0.5">
          {(
            [
              { id: "waterfall", label: "Waterfall", count: visibleSpans.length },
              {
                id: "bottlenecks",
                label: "Bottlenecks",
                count: bottlenecks.filter((b) => b.severity !== "info").length,
              },
              { id: "attempts", label: "Attempts & ROI", count: attempts.length },
            ] as const
          ).map((t) => (
            <button
              key={t.id}
              type="button"
              onClick={() => setSubTab(t.id)}
              className={`inline-flex items-center gap-1.5 rounded-[5px] px-2.5 py-1 text-[11px] font-medium transition-colors ${
                subTab === t.id
                  ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                  : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
              }`}
            >
              <span>{t.label}</span>
              <span className="rounded-full bg-[var(--bg-canvas)] px-1.5 py-0.2 wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
                {t.count}
              </span>
            </button>
          ))}
        </div>

        {selectedStageExecId && (
          <button
            type="button"
            onClick={onClearStageFilter}
            className="rounded-[5px] border border-[#3291FF]/40 bg-[#3291FF]/12 px-2 py-0.5 font-mono text-[10px] text-[#74B5FF] hover:bg-[#3291FF]/20"
          >
            Filtered stage · Show all
          </button>
        )}
      </div>

      {/* Main Content */}
      <div className="min-h-0 flex-1 overflow-hidden">
        {subTab === "waterfall" && (
          <div className="flex h-full flex-col">
            <div className="min-h-0 flex-1 overflow-y-auto p-2.5 space-y-1">
              {traceError && (
                <div className="rounded border border-[#E5484D]/35 bg-[#E5484D]/10 px-2.5 py-1.5 text-xs text-[#F59497]">
                  {traceError}
                </div>
              )}
              {treeNodes.length === 0 ? (
                <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-6 text-center text-xs text-[var(--fg-tertiary)]">
                  {traceLoading ? "Loading trace spans…" : "No trace spans recorded for this run yet."}
                </div>
              ) : (
                treeNodes.map(({ span, depth, hasChildren }) => {
                  const sMs = Date.parse(span.startedAt);
                  const offsetPct = !Number.isNaN(sMs)
                    ? Math.max(0, Math.min(98, ((sMs - timelineBounds.minMs) / timelineBounds.spanTotal) * 100))
                    : 0;
                  const widthPct = Math.max(
                    1.5,
                    Math.min(100 - offsetPct, ((span.durationMs || 10) / timelineBounds.spanTotal) * 100)
                  );
                  const coldPct =
                    span.durationMs > 0 && (span.coldStartMs ?? 0) > 0
                      ? Math.min(100, ((span.coldStartMs ?? 0) / span.durationMs) * 100)
                      : 0;
                  const isSel = selectedSpan?.id === span.id;

                  return (
                    <div
                      key={span.id}
                      onClick={() => void openSpanInspector(span)}
                      className={`group cursor-pointer rounded-[6px] border px-2 py-1.5 transition-colors ${
                        isSel
                          ? "border-[#3291FF]/55 bg-[#3291FF]/10"
                          : "border-[var(--border-subtle)] bg-[var(--bg-canvas)] hover:border-[var(--border-default)] hover:bg-[var(--bg-elevated)]"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div
                          className="flex min-w-0 items-center gap-1.5"
                          style={{ paddingLeft: `${Math.min(depth, 5) * 14}px` }}
                        >
                          {hasChildren ? (
                            <button
                              type="button"
                              onClick={(ev) => {
                                ev.stopPropagation();
                                setCollapsedSpanIds((prev) => ({ ...prev, [span.id]: !prev[span.id] }));
                              }}
                              className="shrink-0 text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
                            >
                              {collapsedSpanIds[span.id] ? (
                                <ChevronRight className="h-3 w-3" />
                              ) : (
                                <ChevronDown className="h-3 w-3" />
                              )}
                            </button>
                          ) : (
                            <span className="w-3 shrink-0" />
                          )}
                          <span className={`shrink-0 rounded border px-1 py-0.2 font-mono text-[9px] uppercase ${spanKindBadgeClass(span.spanKind)}`}>
                            {span.spanKind}
                          </span>
                          <span className="truncate font-mono text-[11px] font-medium text-[var(--fg-primary)]">
                            {span.name}
                          </span>
                          {span.roleId && (
                            <span className="shrink-0 font-mono text-[10px] text-[var(--fg-tertiary)]">
                              @{span.roleId}
                            </span>
                          )}
                          {span.errorMessage && (
                            <AlertTriangle className="h-3 w-3 shrink-0 text-[#E5484D]" />
                          )}
                        </div>

                        <div className="flex shrink-0 items-center gap-2 font-mono text-[10px] wm-tabular text-[var(--fg-secondary)]">
                          {(span.cachedInputTokens ?? 0) > 0 && (
                            <span className="text-[#46A758]" title="Cached input tokens">
                              ⚡{formatTokens(span.cachedInputTokens)}
                            </span>
                          )}
                          {((span.inputTokens ?? 0) > 0 || (span.outputTokens ?? 0) > 0) && (
                            <span>
                              {formatTokens(span.inputTokens)}/{formatTokens(span.outputTokens)}
                            </span>
                          )}
                          {(span.costUsd ?? 0) > 0 && <span>{formatUsd(span.costUsd)}</span>}
                          <span className="font-semibold text-[var(--fg-primary)]">
                            {formatDurationMs(span.durationMs)}
                          </span>
                        </div>
                      </div>

                      {/* Waterfall proportional bar */}
                      <div className="relative mt-1 h-1.5 w-full overflow-hidden rounded-full bg-[var(--bg-inset)]">
                        <div
                          className="absolute top-0 bottom-0 flex overflow-hidden rounded-full"
                          style={{ left: `${offsetPct}%`, width: `${widthPct}%` }}
                        >
                          {coldPct > 0 && (
                            <div
                              style={{ width: `${coldPct}%`, backgroundColor: "#F5A623" }}
                              title={`Cold-start: ${span.coldStartMs}ms`}
                            />
                          )}
                          <div
                            className="flex-1"
                            style={{ backgroundColor: spanBarColor(span.status, span.spanKind) }}
                          />
                        </div>
                      </div>
                    </div>
                  );
                })
              )}
            </div>
            {renderPayloadDetail()}
          </div>
        )}

        {subTab === "bottlenecks" && (
          <div className="h-full overflow-y-auto p-3 space-y-3">
            {compareLoading && (
              <div className="flex items-center gap-2 text-xs text-[var(--fg-secondary)]">
                <Loader2 className="h-3.5 w-3.5 animate-spin" /> Comparing runs…
              </div>
            )}

            {comparison && (
              <div className="rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-canvas)] p-3 space-y-2.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <GitCompare className="h-3.5 w-3.5 text-[#3291FF]" />
                    <span className="text-xs font-semibold">Run Comparison</span>
                  </div>
                  <span className={`rounded-full border px-2 py-0.5 font-mono text-[10px] uppercase ${
                    comparison.verdict === "improved"
                      ? "border-[#46A758]/35 bg-[#46A758]/12 text-[#7DD394]"
                      : comparison.verdict === "regressed"
                      ? "border-[#E5484D]/35 bg-[#E5484D]/12 text-[#F59497]"
                      : "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]"
                  }`}>
                    {comparison.verdict}
                  </span>
                </div>
                <ul className="space-y-1 text-[11px] text-[var(--fg-secondary)]">
                  {comparison.highlights.map((h, i) => (
                    <li key={i}>• {h}</li>
                  ))}
                </ul>
                <div className="grid grid-cols-2 sm:grid-cols-4 gap-1.5 font-mono text-[10px]">
                  {[
                    { label: "Wall", d: comparison.wallTimeMs, fmt: (v: number) => `${Math.round(v)}ms` },
                    { label: "TTFT", d: comparison.avgTtftMs, fmt: (v: number) => `${Math.round(v)}ms` },
                    { label: "Cache %", d: comparison.cacheHitRate, fmt: (v: number) => `${v.toFixed(1)}%` },
                    { label: "Cost", d: comparison.costUsd, fmt: (v: number) => formatUsd(v) },
                  ].map((m) => (
                    <div key={m.label} className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 py-1">
                      <div className="text-[var(--fg-tertiary)]">{m.label}</div>
                      <div>{m.fmt(m.d.before)} → {m.fmt(m.d.after)}</div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            <div className="space-y-2">
              <div className="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-[var(--fg-secondary)]">
                <Zap className="h-3.5 w-3.5 text-[#F5A623]" />
                0-Token Bottleneck Analyzer ({bottlenecks.length})
              </div>
              {bottlenecks.length === 0 ? (
                <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-4 text-xs text-[var(--fg-tertiary)]">
                  No efficiency bottlenecks flagged on this run.
                </div>
              ) : (
                bottlenecks.map((b, idx) => (
                  <div
                    key={`${b.code}-${idx}`}
                    className={`rounded-[8px] border p-2.5 space-y-1.5 ${
                      b.severity === "high"
                        ? "border-[#E5484D]/35 bg-[#E5484D]/8"
                        : b.severity === "medium"
                        ? "border-[#F5A623]/35 bg-[#F5A623]/8"
                        : "border-[#3291FF]/30 bg-[#3291FF]/8"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-semibold text-[var(--fg-primary)]">{b.title}</span>
                      <span className="rounded border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.2 font-mono text-[9.5px] uppercase text-[var(--fg-secondary)]">
                        {b.severity} · {b.code}
                      </span>
                    </div>
                    <p className="text-[11px] text-[var(--fg-secondary)]">{b.detail}</p>
                    <p className="text-[11px] text-[var(--fg-primary)]">
                      <span className="font-mono text-[10px] text-[#7DD394]">OPTIMIZE:</span> {b.suggestion}
                    </p>
                    {b.spanIds && b.spanIds.length > 0 && (
                      <div className="flex flex-wrap gap-1 pt-0.5">
                        {b.spanIds.slice(0, 6).map((sid) => (
                          <button
                            key={sid}
                            type="button"
                            onClick={() => jumpToSpanById(sid)}
                            className="rounded border border-[var(--border-default)] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[9.5px] text-[#74B5FF] hover:bg-[var(--bg-surface-active)]"
                          >
                            {sid} →
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                ))
              )}
            </div>

            {analysis && (analysis.byRole.length > 0 || analysis.byKind.length > 0) && (
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                {[
                  { title: "By Role", rows: analysis.byRole },
                  { title: "By Tier / Kind", rows: analysis.byKind },
                ].map((tbl) => (
                  <div key={tbl.title} className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2">
                    <div className="mb-1.5 flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--fg-secondary)]">
                      <Activity className="h-3 w-3" /> {tbl.title}
                    </div>
                    <div className="space-y-1 font-mono text-[10px]">
                      {tbl.rows.map((r) => (
                        <div key={r.key} className="flex items-center justify-between gap-2 border-b border-[var(--border-subtle)]/50 pb-1 last:border-none last:pb-0">
                          <span className="truncate text-[var(--fg-primary)]">{r.key} ({r.count})</span>
                          <span className="shrink-0 wm-tabular text-[var(--fg-secondary)]">
                            {formatDurationMs(r.durationMs)} · {formatTokens(r.inputTokens + r.outputTokens)} · {formatUsd(r.costUsd)}
                          </span>
                        </div>
                      ))}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}

        {subTab === "attempts" && (
          <AttemptsRoiDrawer
            roomPlaybookId={roomPlaybookId}
            playbooks={playbooks}
            executions={executions}
            attempts={attempts}
            workers={workers}
            selectedStageExecId={selectedStageExecId}
            onClearStageFilter={onClearStageFilter}
            onRefreshWorkers={onRefreshWorkers}
          />
        )}
      </div>
    </div>
  );

  if (fullscreen) {
    return (
      <div className="fixed inset-4 z-50 overflow-hidden rounded-[10px] border border-[var(--border-default)] bg-[var(--bg-surface)] shadow-2xl">
        {innerContent}
      </div>
    );
  }

  return innerContent;
};
