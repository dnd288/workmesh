import React, { useEffect, useMemo, useRef, useState } from "react";
import { ArrowDown, Check, Copy, Maximize2, Minimize2, Terminal } from "lucide-react";
import { copyToClipboard } from "../lib/clipboard";

export interface LiveStdoutBoxProps {
  text: string;
  isStreaming?: boolean;
  title?: string;
  runnerLabel?: string;
  durationLabel?: string;
  defaultExpandedHeight?: boolean;
  emptyHint?: string;
}

const ANSI_OSC_RE = /\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g;
const ANSI_CSI_RE = /\x1b\[[0-9;?]*[ -/]*[@-~]/g;
const ANSI_CTRL_RE = /[\x00-\x08\x0b\x0c\x0e-\x1f]/g;

function stripAnsi(raw: string): string {
  return raw
    .replace(ANSI_OSC_RE, "")
    .replace(ANSI_CSI_RE, "")
    .replace(ANSI_CTRL_RE, "")
    .replace(/\r\n/g, "\n")
    .replace(/\r/g, "\n");
}

function lineClassName(line: string): string {
  const trimmed = line.trimStart();
  if (trimmed.startsWith("$ ")) {
    return "font-medium text-[#EDEDED]";
  }
  if (trimmed.startsWith("▸ ")) {
    return "text-[#6CB0FF]";
  }
  if (trimmed.startsWith("✓ ")) {
    return "text-[#7DD394]";
  }
  if (trimmed.startsWith("[stderr]") || trimmed.startsWith("[error]")) {
    return "text-[#F59497]";
  }
  return "text-[#D4D4D4]";
}

export const LiveStdoutBox: React.FC<LiveStdoutBoxProps> = ({
  text,
  isStreaming = false,
  title,
  runnerLabel,
  durationLabel,
  defaultExpandedHeight = false,
  emptyHint,
}) => {
  const [expandedHeight, setExpandedHeight] = useState(defaultExpandedHeight);
  const [pinnedToBottom, setPinnedToBottom] = useState(true);
  const [copied, setCopied] = useState(false);

  const scrollRef = useRef<HTMLDivElement | null>(null);

  const cleanedText = useMemo(() => stripAnsi(text || ""), [text]);
  const lines = useMemo(() => {
    if (!cleanedText) return [];
    const arr = cleanedText.split("\n");
    if (arr.length > 0 && arr[arr.length - 1] === "") {
      arr.pop();
    }
    return arr;
  }, [cleanedText]);

  useEffect(() => {
    if (!isStreaming || !pinnedToBottom) return;
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
  }, [cleanedText, isStreaming, pinnedToBottom]);

  const handleScroll = () => {
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    const nearBottom = distanceFromBottom <= 32;
    if (nearBottom !== pinnedToBottom) {
      setPinnedToBottom(nearBottom);
    }
  };

  const jumpToBottom = () => {
    setPinnedToBottom(true);
    const el = scrollRef.current;
    if (el) {
      el.scrollTop = el.scrollHeight;
    }
  };

  const handleCopy = async () => {
    if (!cleanedText) return;
    const ok = await copyToClipboard(cleanedText);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    }
  };

  return (
    <div className="overflow-hidden rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)]">
      {/* Terminal Header */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1.5">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <span
            className={`h-1.5 w-1.5 shrink-0 rounded-full ${
              isStreaming ? "animate-pulse bg-[#3291FF]" : "bg-[#46A758]"
            }`}
            aria-hidden="true"
          />
          <Terminal className="h-3 w-3 shrink-0 text-[var(--fg-secondary)]" />
          <span className="truncate font-mono text-[10.5px] font-medium text-[var(--fg-primary)]">
            {title || "stdout"}
          </span>
          {runnerLabel && (
            <span className="truncate rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.2 font-mono text-[9.5px] text-[var(--fg-secondary)]">
              {runnerLabel}
            </span>
          )}
          <span className="wm-tabular text-[10px] text-[var(--fg-tertiary)]">
            {lines.length} {lines.length === 1 ? "line" : "lines"}
          </span>
          {durationLabel && (
            <span className="wm-tabular text-[10px] text-[var(--fg-secondary)]">
              · {durationLabel}
            </span>
          )}
        </div>

        <div className="flex items-center gap-1">
          {isStreaming && !pinnedToBottom && (
            <button
              type="button"
              onClick={jumpToBottom}
              className="inline-flex items-center gap-1 rounded-[4px] border border-[#3291FF]/35 bg-[#3291FF]/12 px-1.5 py-0.5 font-mono text-[10px] font-medium text-[#3291FF] transition-colors hover:bg-[#3291FF]/20"
            >
              <ArrowDown className="h-2.5 w-2.5" />
              <span>Follow live</span>
            </button>
          )}

          <button
            type="button"
            onClick={() => setExpandedHeight((v) => !v)}
            className="inline-flex items-center gap-1 rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
            title={expandedHeight ? "Compact height" : "Expand terminal height"}
          >
            {expandedHeight ? (
              <>
                <Minimize2 className="h-2.5 w-2.5" />
                <span>Compact</span>
              </>
            ) : (
              <>
                <Maximize2 className="h-2.5 w-2.5" />
                <span>Expand</span>
              </>
            )}
          </button>

          <button
            type="button"
            disabled={!cleanedText}
            onClick={() => void handleCopy()}
            className="inline-flex items-center gap-1 rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)] disabled:opacity-40"
            title="Copy captured stdout"
          >
            {copied ? (
              <>
                <Check className="h-2.5 w-2.5 text-[#46A758]" />
                <span className="text-[#46A758]">Copied</span>
              </>
            ) : (
              <>
                <Copy className="h-2.5 w-2.5" />
                <span>Copy</span>
              </>
            )}
          </button>
        </div>
      </div>

      {/* Scrollable Terminal Body */}
      <div
        ref={scrollRef}
        onScroll={handleScroll}
        className={`overflow-x-auto overflow-y-auto px-3 py-2.5 font-mono text-[11.5px] leading-[1.55] ${
          expandedHeight ? "max-h-[540px]" : "max-h-[260px]"
        }`}
      >
        {lines.length === 0 ? (
          isStreaming ? (
            <div className="flex items-center gap-1.5 text-[var(--fg-secondary)]">
              <span>{emptyHint || "Waiting for stdout..."}</span>
              <span className="inline-block h-3.5 w-1.5 animate-pulse bg-[#3291FF]" />
            </div>
          ) : (
            <div className="text-[var(--fg-tertiary)]">
              {emptyHint || "No captured stdout output."}
            </div>
          )
        ) : (
          <div className="min-w-0">
            {lines.map((line, idx) => (
              <div
                key={idx}
                className={`whitespace-pre-wrap break-words ${lineClassName(line)}`}
              >
                {line.length > 0 ? line : "\u00A0"}
              </div>
            ))}
            {isStreaming && (
              <div className="mt-0.5 flex items-center gap-1 text-[var(--fg-tertiary)]">
                <span className="inline-block h-3.5 w-1.5 animate-pulse bg-[#3291FF]" />
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
};
