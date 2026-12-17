import React, { useMemo, useState } from "react";
import {
  AlertTriangle,
  Bot,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Cpu,
  ExternalLink,
  Loader2,
  Terminal,
  XCircle,
} from "lucide-react";
import {
  extractInlineCitations,
  formatDurationMs,
  formatEvTag,
  statusPillClass,
  summarizePreviewText,
} from "../lib/format";
import type {
  ExecutionAttempt,
  RoomMessage,
  StageExecution,
  StreamingDeltaEntry,
} from "../types";
import { RichText } from "./RichText";

export interface WorkerCardProps {
  stageExec?: StageExecution;
  message?: RoomMessage;
  latestAttempt?: ExecutionAttempt;
  streamingDelta?: StreamingDeltaEntry;
  nowMs: number;
  onCitationClick: (evKey: string) => void;
  onInspect?: (stageExecId: string) => void;
  actorName?: string;
  actorSlug?: string;
}

export const WorkerCard: React.FC<WorkerCardProps> = ({
  stageExec,
  message,
  latestAttempt,
  streamingDelta,
  nowMs,
  onCitationClick,
  onInspect,
  actorName,
  actorSlug,
}) => {
  const [expanded, setExpanded] = useState(false);

  const effectiveKind = stageExec?.stageKind || message?.messageKind || "";
  const slug =
    stageExec?.roleId ||
    actorSlug ||
    message?.actorSlug ||
    streamingDelta?.actorSlug ||
    "worker";

  const isCmdGate =
    effectiveKind === "supervisor_gate" ||
    effectiveKind === "command_gate" ||
    slug === "cmd";
  const isDecisionGate =
    effectiveKind === "decision_gate" ||
    slug === "jev" ||
    slug === "gemini_decision";
  const isGate = isCmdGate || isDecisionGate || effectiveKind === "gate_result";

  const status =
    stageExec?.status || (streamingDelta && !message ? "RUNNING" : "SUCCEEDED");
  const isRunning = status === "RUNNING";
  const isFailed = status === "FAILED" || status === "TIMED_OUT";
  const isSucceeded = status === "SUCCEEDED" || status === "EARLY_FINISHED";

  const durationLabel = useMemo(() => {
    if (stageExec?.startedAt) {
      const startMs = Date.parse(stageExec.startedAt);
      if (!Number.isNaN(startMs)) {
        if (isRunning) {
          return formatDurationMs(Math.max(0, nowMs - startMs));
        }
        if (stageExec.finishedAt) {
          const endMs = Date.parse(stageExec.finishedAt);
          if (!Number.isNaN(endMs)) {
            return formatDurationMs(Math.max(0, endMs - startMs));
          }
        }
      }
    }
    if (latestAttempt && latestAttempt.durationMs > 0) {
      return formatDurationMs(latestAttempt.durationMs);
    }
    return null;
  }, [stageExec?.startedAt, stageExec?.finishedAt, isRunning, nowMs, latestAttempt]);

  const runnerLabel = useMemo(() => {
    if (latestAttempt) {
      const exec = latestAttempt.executorType || latestAttempt.profileId;
      if (latestAttempt.modelName && exec) {
        return `${exec} · ${latestAttempt.modelName}`;
      }
      return latestAttempt.modelName || exec;
    }
    if (streamingDelta?.modelName && streamingDelta?.profileId) {
      return `${streamingDelta.profileId} · ${streamingDelta.modelName}`;
    }
    return streamingDelta?.modelName || streamingDelta?.profileId || message?.authorBadge;
  }, [latestAttempt, streamingDelta, message?.authorBadge]);

  const roleBadgeLabel = isCmdGate
    ? "SYS 0 · Gate"
    : isDecisionGate
    ? "SYS 1 · Gate"
    : `@${slug.replace(/^@/, "")}`;

  const bodyText = message?.summaryMd || streamingDelta?.text || "";
  const previewText = useMemo(() => summarizePreviewText(bodyText, 220), [bodyText]);
  const citations = useMemo(() => extractInlineCitations(bodyText), [bodyText]);
  const missingCites = stageExec?.missingCites ?? [];

  const cardBorder = isRunning
    ? "border-sky-500/50 bg-sky-950/15"
    : isFailed
    ? "border-rose-500/40 bg-rose-950/15"
    : isGate
    ? "border-emerald-500/30 bg-zinc-900/70"
    : "border-zinc-800 bg-zinc-900/65 hover:border-zinc-700";

  return (
    <div className={`rounded-md border transition-colors ${cardBorder}`}>
      {/* Header row (expand toggle + Inspect action as sibling buttons) */}
      <div className="flex items-center justify-between gap-2 px-2.5 py-2">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
          aria-expanded={expanded}
        >
          {expanded ? (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-zinc-400" />
          ) : (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-zinc-400" />
          )}

          <span
            className={`inline-flex shrink-0 items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${statusPillClass(
              status
            )}`}
          >
            {isRunning && <Loader2 className="h-2.5 w-2.5 animate-spin" />}
            {isSucceeded && <CheckCircle2 className="h-2.5 w-2.5" />}
            {isFailed && <XCircle className="h-2.5 w-2.5" />}
            <span>{status}</span>
          </span>

          <span
            className={`inline-flex shrink-0 items-center gap-1 font-mono text-[11px] font-bold ${
              isCmdGate
                ? "text-emerald-300"
                : isDecisionGate
                ? "text-violet-300"
                : "text-sky-300"
            }`}
          >
            {isCmdGate ? (
              <Terminal className="h-3 w-3" />
            ) : isDecisionGate ? (
              <Cpu className="h-3 w-3" />
            ) : (
              <Bot className="h-3 w-3" />
            )}
            <span>{roleBadgeLabel}</span>
          </span>

          {actorName && !isGate && (
            <span className="hidden truncate text-[11px] text-zinc-400 sm:inline">
              {actorName}
            </span>
          )}

          {runnerLabel && (
            <span
              className="truncate rounded border border-zinc-700/80 bg-zinc-950 px-1.5 py-0.5 font-mono text-[9.5px] text-zinc-300"
              title={runnerLabel}
            >
              {runnerLabel}
            </span>
          )}

          {durationLabel && (
            <span className="ml-auto shrink-0 font-mono text-[10px] text-zinc-400">
              {durationLabel}
            </span>
          )}
        </button>

        {stageExec && onInspect && (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onInspect(stageExec.id);
            }}
            className="inline-flex shrink-0 items-center gap-1 rounded border border-zinc-700/80 bg-zinc-950 px-1.5 py-0.5 font-mono text-[9.5px] text-zinc-300 transition-colors hover:border-sky-500/50 hover:text-sky-200"
            title="Inspect execution attempts & ROI"
          >
            <ExternalLink className="h-2.5 w-2.5" />
            <span>Inspect</span>
          </button>
        )}
      </div>

      {/* Collapsed 2-line preview */}
      {!expanded && (
        <div
          onClick={() => setExpanded(true)}
          className="cursor-pointer border-t border-zinc-800/70 px-2.5 py-1.5"
        >
          {stageExec?.taskSummary && (
            <div className="mb-0.5 truncate text-[10.5px] text-zinc-400" title={stageExec.taskSummary}>
              <span className="font-mono text-zinc-500">Task:</span> {stageExec.taskSummary}
            </div>
          )}

          {previewText ? (
            <p className="line-clamp-2 text-[11px] leading-relaxed text-zinc-300">
              {previewText}
            </p>
          ) : isRunning ? (
            <p className="text-[11px] italic text-sky-300/80">
              Running worker turn…
            </p>
          ) : null}

          {citations.length > 0 && (
            <div className="mt-1.5 flex flex-wrap items-center gap-1">
              {citations.slice(0, 6).map((evKey) => {
                const tag = formatEvTag(evKey);
                return (
                  <button
                    key={evKey}
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      onCitationClick(evKey);
                    }}
                    className="rounded border border-cyan-500/35 bg-cyan-500/10 px-1.5 py-0.5 font-mono text-[9.5px] text-cyan-300 hover:border-cyan-400 hover:bg-cyan-500/20"
                  >
                    [{tag}]
                  </button>
                );
              })}
              {citations.length > 6 && (
                <span className="font-mono text-[9.5px] text-zinc-500">
                  +{citations.length - 6}
                </span>
              )}
            </div>
          )}
        </div>
      )}

      {/* Expanded detail view */}
      {expanded && (
        <div className="space-y-2 border-t border-zinc-800/80 px-3 py-2.5">
          {stageExec?.taskSummary && (
            <div className="rounded border border-zinc-800 bg-zinc-950/70 px-2 py-1 text-[11px] text-zinc-300">
              <span className="font-mono text-[10px] uppercase tracking-wider text-zinc-500">
                Task:{" "}
              </span>
              {stageExec.taskSummary}
            </div>
          )}

          {message?.summaryMd && (
            <RichText
              content={message.summaryMd}
              onCitationClick={onCitationClick}
              missingCites={missingCites}
            />
          )}

          {streamingDelta?.text && (!message || isRunning) && (
            <pre className="max-h-56 overflow-y-auto whitespace-pre-wrap break-words rounded border border-sky-500/30 bg-zinc-950/80 p-2 font-mono text-[11px] leading-relaxed text-zinc-200">
              {streamingDelta.text}
            </pre>
          )}

          {missingCites.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5 rounded border border-rose-500/40 bg-rose-500/10 px-2 py-1 text-[10.5px] text-rose-300">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
              <span className="font-semibold">Missing-cite:</span>
              {missingCites.map((mc, i) => (
                <code
                  key={i}
                  className="rounded bg-rose-950/80 px-1 py-0.5 font-mono text-[9.5px] text-rose-200"
                >
                  [{mc}]
                </code>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
};
