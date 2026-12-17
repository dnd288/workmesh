import React from "react";
import { AlertTriangle, FileSearch } from "lucide-react";

interface RichTextProps {
  content: string;
  onCitationClick?: (evKey: string) => void;
  missingCites?: string[];
  className?: string;
  compact?: boolean;
}

const TOKEN_RE = /(\[ev:[a-z0-9_.-]+\]|\[NEED_VERIFY\]|\*\*[^*]+\*\*|`[^`]+`)/gi;

function renderInlineTokens(
  text: string,
  onCitationClick?: (evKey: string) => void,
  missingSet?: Set<string>
): React.ReactNode[] {
  const parts = text.split(TOKEN_RE);
  return parts.map((part, idx) => {
    if (!part) return null;
    if (/^\[ev:[a-z0-9_.-]+\]$/i.test(part)) {
      const evKey = part.slice(1, -1);
      const isMissing = missingSet?.has(evKey.toLowerCase()) ?? false;
      return (
        <button
          key={idx}
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onCitationClick?.(evKey);
          }}
          title={
            isMissing
              ? `Unverified citation: ${evKey}`
              : `Inspect source evidence [${evKey}]`
          }
          className={`mx-0.5 inline-flex items-center gap-1 rounded-[2px] border px-1.5 py-0.5 font-mono text-[11px] font-medium transition-colors ${
            isMissing
              ? "border-[#FF4757]/45 bg-[#FF4757]/12 text-[#FF9CA5] hover:bg-[#FF4757]/20"
              : "border-[#00D4FF]/35 bg-[#00D4FF]/10 text-[#00D4FF] hover:border-[#00D4FF] hover:bg-[#00D4FF]/20"
          }`}
        >
          {isMissing ? (
            <AlertTriangle className="h-2.5 w-2.5 shrink-0" />
          ) : (
            <FileSearch className="h-2.5 w-2.5 shrink-0" />
          )}
          <span>{part}</span>
        </button>
      );
    }

    if (part === "[NEED_VERIFY]") {
      return (
        <span
          key={idx}
          className="mx-0.5 inline-flex items-center gap-1 rounded-[2px] border border-[#FF9F43]/40 bg-[#FF9F43]/12 px-1.5 py-0.5 font-mono text-[11px] font-semibold text-[#FF9F43]"
        >
          [NEED_VERIFY]
        </span>
      );
    }

    if (part.startsWith("**") && part.endsWith("**") && part.length > 4) {
      return (
        <strong key={idx} className="font-semibold text-[var(--fg-primary)]">
          {part.slice(2, -2)}
        </strong>
      );
    }

    if (part.startsWith("`") && part.endsWith("`") && part.length > 2) {
      return (
        <code
          key={idx}
          className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[11.5px] text-[#FFB800]"
        >
          {part.slice(1, -1)}
        </code>
      );
    }

    return <React.Fragment key={idx}>{part}</React.Fragment>;
  });
}

export const RichText: React.FC<RichTextProps> = ({
  content,
  onCitationClick,
  missingCites,
  className = "",
  compact = false,
}) => {
  const missingSet = React.useMemo(() => {
    const s = new Set<string>();
    for (const m of missingCites ?? []) {
      const clean = m.trim().replace(/^\[/, "").replace(/\]$/, "").toLowerCase();
      if (clean) s.add(clean.startsWith("ev:") ? clean : `ev:${clean}`);
    }
    return s;
  }, [missingCites]);

  if (!content) return null;

  const blocks = content.split(/(```[\s\S]*?```)/g);

  return (
    <div className={`space-y-1.5 text-[var(--fg-primary)] ${compact ? "text-xs leading-[1.55]" : "text-[13.5px] leading-[1.6]"} ${className}`}>
      {blocks.map((block, bIdx) => {
        if (!block) return null;
        if (block.startsWith("```") && block.endsWith("```")) {
          const inner = block.slice(3, -3);
          const firstNl = inner.indexOf("\n");
          const lang = firstNl > -1 ? inner.slice(0, firstNl).trim() : "";
          const code = firstNl > -1 ? inner.slice(firstNl + 1) : inner;
          return (
            <div
              key={bIdx}
              className="overflow-hidden rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-inset)]"
            >
              {lang && (
                <div className="border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-1 font-mono text-[10px] uppercase tracking-[0.06em] text-[var(--fg-secondary)]">
                  {lang}
                </div>
              )}
              <pre className="overflow-x-auto p-2.5 font-mono text-[11.5px] leading-5 text-[var(--fg-primary)]">
                {code}
              </pre>
            </div>
          );
        }

        const lines = block.split("\n");
        return (
          <div key={bIdx} className="space-y-1">
            {lines.map((line, lIdx) => {
              const trimmed = line.trim();
              if (!trimmed) {
                return <div key={lIdx} className="h-1" />;
              }
              if (trimmed.startsWith("### ")) {
                return (
                  <h4 key={lIdx} className="pt-1 font-semibold text-zinc-100 text-[13px]">
                    {renderInlineTokens(trimmed.slice(4), onCitationClick, missingSet)}
                  </h4>
                );
              }
              if (trimmed.startsWith("## ")) {
                return (
                  <h3 key={lIdx} className="pt-1.5 font-semibold text-zinc-50 text-sm border-b border-zinc-800/80 pb-0.5">
                    {renderInlineTokens(trimmed.slice(3), onCitationClick, missingSet)}
                  </h3>
                );
              }
              if (trimmed.startsWith("# ")) {
                return (
                  <h2 key={lIdx} className="pt-1.5 font-bold text-white text-base">
                    {renderInlineTokens(trimmed.slice(2), onCitationClick, missingSet)}
                  </h2>
                );
              }
              if (/^[-*]\s+/.test(trimmed)) {
                return (
                  <div key={lIdx} className="flex items-start gap-2 pl-1">
                    <span className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-zinc-500" />
                    <div className="min-w-0 flex-1">
                      {renderInlineTokens(trimmed.replace(/^[-*]\s+/, ""), onCitationClick, missingSet)}
                    </div>
                  </div>
                );
              }
              if (/^\d+\.\s+/.test(trimmed)) {
                const match = trimmed.match(/^(\d+\.)\s+(.*)$/);
                if (match) {
                  return (
                    <div key={lIdx} className="flex items-start gap-2 pl-1">
                      <span className="shrink-0 font-mono text-[11px] font-semibold text-zinc-400">
                        {match[1]}
                      </span>
                      <div className="min-w-0 flex-1">
                        {renderInlineTokens(match[2] ?? "", onCitationClick, missingSet)}
                      </div>
                    </div>
                  );
                }
              }
              return (
                <p key={lIdx} className="break-words">
                  {renderInlineTokens(line, onCitationClick, missingSet)}
                </p>
              );
            })}
          </div>
        );
      })}
    </div>
  );
};
