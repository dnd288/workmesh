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
    ? "border-[#00D4FF]/45 border-t-[#00D4FF] bg-[var(--bg-elevated)]"
    : isFailed
    ? "border-[#FF4757]/45 border-t-[#FF4757] bg-[#2D0B12]/35"
    : isGate && isSucceeded
    ? "border-[var(--border-default)] border-t-[#26DE81] bg-[var(--bg-surface)]"
    : "border-[var(--border-default)] border-t-[var(--border-strong)] bg-[var(--bg-surface)] hover:border-[var(--border-strong)]";

  return (
    <div className={`rounded-[4px] border border-t-2 transition-colors ${cardBorder}`}>
      {/* Header row (expand toggle + Inspect action as sibling buttons) */}
      <div className="flex items-center justify-between gap-2 px-3 py-2">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
          aria-expanded={expanded}
        >
          {expanded ? (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--fg-secondary)]" />
          ) : (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--fg-secondary)]" />
          )}

          <span
            className={`inline-flex shrink-0 items-center gap-1 rounded-[2px] border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${statusPillClass(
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
                ? "text-[#26DE81]"
                : isDecisionGate
                ? "text-[#00D4FF]"
                : "text-[#00D4FF]"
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
            <span className="hidden truncate text-[11px] text-[var(--fg-secondary)] sm:inline">
              {actorName}
            </span>
          )}

          {runnerLabel && (
            <span
              className="truncate rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[9.5px] text-[var(--fg-secondary)]"
              title={runnerLabel}
            >
              {runnerLabel}
            </span>
          )}

          {durationLabel && (
            <span className="ml-auto shrink-0 wm-tabular text-[10px] text-[#FFB800]">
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
            className="inline-flex shrink-0 items-center gap-1 rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[9.5px] text-[var(--fg-secondary)] transition-colors hover:border-[#00D4FF]/55 hover:text-[#00D4FF]"
            title="Inspect execution attempts & ROI"
          >
            <ExternalLink className="h-2.5 w-2.5" />
            <span>Inspect</span>
          </button>
        )}
      </div>

      {isRunning && (
        <div className="wm-activity-bar mx-3 mb-2">
          <div className="wm-activity-fill" />
        </div>
      )}

      {/* Collapsed 2-line preview */}
      {!expanded && (
        <div
          onClick={() => setExpanded(true)}
          className="cursor-pointer border-t border-[var(--border-subtle)] px-3 py-2"
        >
          {stageExec?.taskSummary && (
            <div className="mb-1 truncate text-[11px] text-[var(--fg-secondary)]" title={stageExec.taskSummary}>
              <span className="font-mono text-[var(--fg-tertiary)]">Task:</span> {stageExec.taskSummary}
            </div>
          )}

          {previewText ? (
            <p className="line-clamp-2 text-[12px] leading-relaxed text-[var(--fg-secondary)]">
              {previewText}
            </p>
          ) : isRunning ? (
            <p className="text-[11px] italic text-[#00D4FF]/85">
              Running worker turn…
            </p>
          ) : null}

          {citations.length > 0 && (
            <div className="mt-2 flex flex-wrap items-center gap-1 border-t border-[var(--border-subtle)] pt-1.5">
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
                    className="rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/10 px-1.5 py-0.5 font-mono text-[9.5px] text-[#00D4FF] hover:border-[#00D4FF] hover:bg-[#00D4FF]/20"
                  >
                    [{tag}]
                  </button>
                );
              })}
              {citations.length > 6 && (
                <span className="wm-tabular text-[9.5px] text-[var(--fg-tertiary)]">
                  +{citations.length - 6}
                </span>
              )}
            </div>
          )}
        </div>
      )}

      {/* Expanded detail view */}
      {expanded && (
        <div className="space-y-2 border-t border-[var(--border-subtle)] bg-[var(--bg-inset)] px-3 py-2.5">
          {stageExec?.taskSummary && (
            <div className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-[11px] text-[var(--fg-primary)]">
              <span className="font-mono text-[10px] uppercase tracking-[0.06em] text-[var(--fg-tertiary)]">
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
              compact
            />
          )}

          {streamingDelta?.text && (!message || isRunning) && (
            <pre className="max-h-56 overflow-y-auto whitespace-pre-wrap break-words rounded-[2px] border border-[#00D4FF]/35 bg-[var(--bg-default)] p-2.5 font-mono text-[11px] leading-relaxed text-[var(--fg-primary)]">
              {streamingDelta.text}
            </pre>
          )}

          {missingCites.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5 rounded-[2px] border border-[#FF4757]/42 bg-[#FF4757]/12 px-2 py-1 text-[10.5px] text-[#FF9CA5]">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[#FF4757]" />
              <span className="font-semibold">Missing-cite:</span>
              {missingCites.map((mc, i) => (
                <code
                  key={i}
                  className="rounded-[2px] bg-[var(--bg-default)] px-1 py-0.5 font-mono text-[9.5px] text-[#FF9CA5]"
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
