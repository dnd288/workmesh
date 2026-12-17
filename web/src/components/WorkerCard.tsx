import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  Bot,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Cpu,
  ExternalLink,
  FileText,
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
import { LiveStdoutBox } from "./LiveStdoutBox";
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

  const [expanded, setExpanded] = useState<boolean>(() => isRunning || isFailed);
  const [activeTab, setActiveTab] = useState<"summary" | "stdout">(() =>
    isRunning || isFailed || !message?.summaryMd ? "stdout" : "summary"
  );
  const userToggledRef = useRef(false);
  const prevStatusRef = useRef(status);

  useEffect(() => {
    const prev = prevStatusRef.current;
    if (prev !== status) {
      prevStatusRef.current = status;
      if (status === "RUNNING" || status === "FAILED" || status === "TIMED_OUT") {
        if (!userToggledRef.current) {
          setExpanded(true);
          setActiveTab("stdout");
        }
      } else if (prev === "RUNNING") {
        if (!userToggledRef.current) {
          setExpanded(false);
          setActiveTab(message?.summaryMd ? "summary" : "stdout");
        }
      }
    }
  }, [status, message?.summaryMd]);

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

  const stdoutText = useMemo(() => {
    const parts: string[] = [];
    if (streamingDelta?.text) {
      parts.push(streamingDelta.text);
    } else if (latestAttempt?.rawOutputText) {
      parts.push(latestAttempt.rawOutputText);
    }
    if (
      latestAttempt?.errorMessage &&
      !parts.some((p) => p.includes(latestAttempt.errorMessage!))
    ) {
      parts.push(`[error] ${latestAttempt.errorMessage}`);
    }
    return parts.join("\n").trim();
  }, [streamingDelta?.text, latestAttempt?.rawOutputText, latestAttempt?.errorMessage]);

  const hasSummary = Boolean(message?.summaryMd && message.summaryMd.trim().length > 0);
  const hasStdout = stdoutText.length > 0;

  const bodyText = message?.summaryMd || streamingDelta?.text || latestAttempt?.rawOutputText || "";
  const previewText = useMemo(() => summarizePreviewText(bodyText, 220), [bodyText]);
  const citations = useMemo(() => extractInlineCitations(bodyText), [bodyText]);
  const missingCites = stageExec?.missingCites ?? [];

  const cardBorder = isRunning
    ? "border-[#3291FF]/35 bg-[var(--bg-elevated)]"
    : isFailed
    ? "border-[#E5484D]/35 bg-[#E5484D]/5"
    : "border-[var(--border-default)] bg-[var(--bg-surface)] hover:border-[var(--border-strong)]";

  return (
    <div className={`rounded-[8px] border transition-colors ${cardBorder}`}>
      {/* Header row (expand toggle + Inspect action as sibling buttons) */}
      <div className="flex items-center justify-between gap-2 px-3 py-2">
        <button
          type="button"
          onClick={() => {
            userToggledRef.current = true;
            setExpanded((v) => {
              const next = !v;
              if (next && !hasSummary && (hasStdout || isRunning)) {
                setActiveTab("stdout");
              }
              return next;
            });
          }}
          className="flex min-w-0 flex-1 items-center gap-1.5 text-left"
          aria-expanded={expanded}
        >
          {expanded ? (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--fg-secondary)]" />
          ) : (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--fg-secondary)]" />
          )}

          <span
            className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-[9.5px] font-medium ${statusPillClass(
              status
            )}`}
          >
            {isRunning && <Loader2 className="h-2.5 w-2.5 animate-spin" />}
            {isSucceeded && <CheckCircle2 className="h-2.5 w-2.5" />}
            {isFailed && <XCircle className="h-2.5 w-2.5" />}
            <span>{status}</span>
          </span>

          <span
            className={`inline-flex shrink-0 items-center gap-1 font-mono text-[11px] font-semibold ${
              isCmdGate
                ? "text-[#46A758]"
                : isDecisionGate
                ? "text-[#3291FF]"
                : "text-[var(--fg-primary)]"
            }`}
          >
            {isCmdGate ? (
              <Terminal className="h-3 w-3" />
            ) : isDecisionGate ? (
              <Cpu className="h-3 w-3" />
            ) : (
              <Bot className="h-3 w-3 text-[var(--fg-secondary)]" />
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
              className="truncate rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]"
              title={runnerLabel}
            >
              {runnerLabel}
            </span>
          )}

          {durationLabel && (
            <span className="ml-auto shrink-0 wm-tabular text-[10.5px] text-[var(--fg-secondary)]">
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
            className="inline-flex shrink-0 items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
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
          onClick={() => {
            userToggledRef.current = true;
            setExpanded(true);
            setActiveTab(hasSummary && !isRunning ? "summary" : "stdout");
          }}
          className="cursor-pointer border-t border-[var(--border-subtle)] px-3 py-2"
        >
          {stageExec?.taskSummary && (
            <div
              className="mb-1 truncate text-[11.5px] text-[var(--fg-primary)]"
              title={stageExec.taskSummary}
            >
              <span className="font-mono text-[var(--fg-tertiary)]">Task:</span>{" "}
              {stageExec.taskSummary}
            </div>
          )}

          {previewText ? (
            <p className="line-clamp-2 text-[12px] leading-relaxed text-[var(--fg-secondary)]">
              {previewText}
            </p>
          ) : isRunning ? (
            <p className="text-[11px] italic text-[#3291FF]">Running worker turn…</p>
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
                    className="rounded-[5px] border border-[#3291FF]/28 bg-[#3291FF]/10 px-1.5 py-0.5 font-mono text-[9.5px] text-[#3291FF] hover:border-[#3291FF]/55 hover:bg-[#3291FF]/18"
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
            <div className="rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5 text-[11.5px] text-[var(--fg-primary)]">
              <span className="font-mono text-[10px] uppercase tracking-[0.04em] text-[var(--fg-tertiary)]">
                Task:{" "}
              </span>
              {stageExec.taskSummary}
            </div>
          )}

          {(hasSummary || hasStdout || isRunning) && (
            <div className="flex items-center justify-between gap-2">
              <div
                className="inline-flex items-center gap-0.5 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-0.5"
                role="tablist"
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={activeTab === "stdout"}
                  onClick={() => setActiveTab("stdout")}
                  className={`inline-flex items-center gap-1.5 rounded-[5px] px-2 py-0.5 font-mono text-[10.5px] font-medium transition-colors ${
                    activeTab === "stdout"
                      ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  }`}
                >
                  <Terminal className="h-2.5 w-2.5" />
                  <span>stdout</span>
                  {isRunning && (
                    <span className="h-1.5 w-1.5 rounded-full bg-[#3291FF] animate-pulse" />
                  )}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={activeTab === "summary"}
                  disabled={!hasSummary}
                  onClick={() => setActiveTab("summary")}
                  className={`inline-flex items-center gap-1.5 rounded-[5px] px-2 py-0.5 font-mono text-[10.5px] font-medium transition-colors disabled:opacity-40 ${
                    activeTab === "summary"
                      ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  }`}
                >
                  <FileText className="h-2.5 w-2.5" />
                  <span>Summary</span>
                </button>
              </div>
              {runnerLabel && (
                <span className="font-mono text-[10px] text-[var(--fg-tertiary)]">
                  {runnerLabel}
                </span>
              )}
            </div>
          )}

          {activeTab === "summary" && hasSummary ? (
            <RichText
              content={message!.summaryMd}
              onCitationClick={onCitationClick}
              missingCites={missingCites}
              compact
            />
          ) : (
            <LiveStdoutBox
              text={stdoutText}
              isStreaming={isRunning}
              title={`${roleBadgeLabel} · stdout`}
              runnerLabel={runnerLabel}
              durationLabel={durationLabel ?? undefined}
              defaultExpandedHeight={isRunning}
              emptyHint={
                isRunning
                  ? "Waiting for agent / gate stdout…"
                  : "No raw stdout lines were buffered for this step."
              }
            />
          )}

          {missingCites.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5 rounded-[6px] border border-[#E5484D]/35 bg-[#E5484D]/10 px-2.5 py-1 text-[10.5px] text-[#F59497]">
              <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-[#E5484D]" />
              <span className="font-semibold">Missing-cite:</span>
              {missingCites.map((mc, i) => (
                <code
                  key={i}
                  className="rounded-[4px] bg-[var(--bg-default)] px-1 py-0.5 font-mono text-[9.5px] text-[#F59497]"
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
