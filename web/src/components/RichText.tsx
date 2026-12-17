import React, { useMemo, useState } from "react";
import { AlertTriangle, Check, Copy, FileSearch } from "lucide-react";
import { copyToClipboard } from "../lib/clipboard";

interface RichTextProps {
  content: string;
  onCitationClick?: (evKey: string) => void;
  missingCites?: string[];
  className?: string;
  compact?: boolean;
}

type TableAlign = "left" | "center" | "right";

type MarkdownBlock =
  | { type: "heading"; level: 1 | 2 | 3 | 4; text: string }
  | { type: "hr" }
  | { type: "code"; lang: string; code: string }
  | { type: "blockquote"; lines: string[] }
  | { type: "table"; headers: string[]; aligns: TableAlign[]; rows: string[][] }
  | { type: "list"; items: ListItem[] }
  | { type: "paragraph"; text: string };

interface ListItem {
  indent: number;
  ordered: boolean;
  marker?: string;
  checked?: boolean;
  text: string;
}

const SAFE_URL_RE = /^(https?:\/\/|mailto:|#)/i;
const TABLE_SEP_RE = /^\s*\|?(?:\s*:?-{3,}:?\s*\|)+\s*(?:\s*:?-{3,}:?\s*)?\|?\s*$/;
const HR_RE = /^\s*([-*_])(?:\s*\1){2,}\s*$/;
const HEADING_RE = /^(#{1,4})\s+(.*)$/;
const FENCE_RE = /^(\s*)(`{3,}|~{3,})(.*)$/;
const TASK_RE = /^(\s*)[-*+]\s+\[([ xX])\]\s+(.*)$/;
const UL_RE = /^(\s*)[-*+]\s+(.*)$/;
const OL_RE = /^(\s*)(\d+\.)\s+(.*)$/;

function splitTableRow(line: string): string[] {
  let trimmed = line.trim();
  if (trimmed.startsWith("|")) trimmed = trimmed.slice(1);
  if (trimmed.endsWith("|") && !trimmed.endsWith("\\|")) trimmed = trimmed.slice(0, -1);

  const cells: string[] = [];
  let cur = "";
  let inCode = false;
  for (let i = 0; i < trimmed.length; i++) {
    const ch = trimmed[i]!;
    if (ch === "\\" && trimmed[i + 1] === "|") {
      cur += "|";
      i++;
      continue;
    }
    if (ch === "`") {
      inCode = !inCode;
      cur += ch;
      continue;
    }
    if (ch === "|" && !inCode) {
      cells.push(cur.trim());
      cur = "";
      continue;
    }
    cur += ch;
  }
  cells.push(cur.trim());
  return cells;
}

function parseTableAlignments(line: string): TableAlign[] {
  return splitTableRow(line).map((cell) => {
    const c = cell.trim();
    if (c.startsWith(":") && c.endsWith(":")) return "center";
    if (c.endsWith(":")) return "right";
    return "left";
  });
}

function isTableStart(lines: string[], idx: number): boolean {
  const cur = lines[idx];
  const next = lines[idx + 1];
  if (cur === undefined || next === undefined) return false;
  if (!cur.includes("|")) return false;
  return TABLE_SEP_RE.test(next);
}

function isBlockStarter(lines: string[], idx: number): boolean {
  const line = lines[idx];
  if (line === undefined) return false;
  const trimmed = line.trim();
  if (!trimmed) return true;
  if (FENCE_RE.test(line)) return true;
  if (HEADING_RE.test(trimmed)) return true;
  if (HR_RE.test(trimmed)) return true;
  if (trimmed.startsWith(">")) return true;
  if (TASK_RE.test(line) || UL_RE.test(line) || OL_RE.test(line)) return true;
  if (isTableStart(lines, idx)) return true;
  return false;
}

function parseMarkdownBlocks(markdown: string): MarkdownBlock[] {
  const lines = markdown.replace(/\r\n/g, "\n").split("\n");
  const blocks: MarkdownBlock[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i]!;
    const trimmed = line.trim();

    if (!trimmed) {
      i++;
      continue;
    }

    // Fenced code block (``` or ~~~)
    const fenceMatch = line.match(FENCE_RE);
    if (fenceMatch) {
      const fence = fenceMatch[2]!;
      const fenceChar = fence[0]!;
      const lang = (fenceMatch[3] ?? "").trim();
      const codeLines: string[] = [];
      i++;
      while (i < lines.length) {
        const inner = lines[i]!;
        const closeRe = new RegExp(`^\\s*${fenceChar}{${fence.length},}\\s*$`);
        if (closeRe.test(inner)) {
          i++;
          break;
        }
        codeLines.push(inner);
        i++;
      }
      blocks.push({ type: "code", lang, code: codeLines.join("\n") });
      continue;
    }

    // Headings #..####
    const headingMatch = trimmed.match(HEADING_RE);
    if (headingMatch) {
      const level = headingMatch[1]!.length as 1 | 2 | 3 | 4;
      blocks.push({ type: "heading", level, text: (headingMatch[2] ?? "").trim() });
      i++;
      continue;
    }

    // Horizontal rule
    if (HR_RE.test(trimmed)) {
      blocks.push({ type: "hr" });
      i++;
      continue;
    }

    // GFM Table
    if (isTableStart(lines, i)) {
      const headers = splitTableRow(lines[i]!);
      const aligns = parseTableAlignments(lines[i + 1]!);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length) {
        const rowLine = lines[i]!;
        if (!rowLine.trim() || !rowLine.includes("|")) break;
        if (FENCE_RE.test(rowLine) || HEADING_RE.test(rowLine.trim())) break;
        rows.push(splitTableRow(rowLine));
        i++;
      }
      blocks.push({ type: "table", headers, aligns, rows });
      continue;
    }

    // Blockquote
    if (trimmed.startsWith(">")) {
      const quoteLines: string[] = [];
      while (i < lines.length) {
        const ql = lines[i]!.trim();
        if (!ql.startsWith(">")) break;
        quoteLines.push(ql.replace(/^>\s?/, ""));
        i++;
      }
      blocks.push({ type: "blockquote", lines: quoteLines });
      continue;
    }

    // Lists & Task checklists
    if (TASK_RE.test(line) || UL_RE.test(line) || OL_RE.test(line)) {
      const items: ListItem[] = [];
      while (i < lines.length) {
        const l = lines[i]!;
        const taskM = l.match(TASK_RE);
        if (taskM) {
          const spaces = (taskM[1] ?? "").replace(/\t/g, "  ").length;
          items.push({
            indent: Math.min(4, Math.floor(spaces / 2)),
            ordered: false,
            checked: (taskM[2] ?? "").toLowerCase() === "x",
            text: taskM[3] ?? "",
          });
          i++;
          continue;
        }
        const ulM = l.match(UL_RE);
        if (ulM) {
          const spaces = (ulM[1] ?? "").replace(/\t/g, "  ").length;
          items.push({
            indent: Math.min(4, Math.floor(spaces / 2)),
            ordered: false,
            text: ulM[2] ?? "",
          });
          i++;
          continue;
        }
        const olM = l.match(OL_RE);
        if (olM) {
          const spaces = (olM[1] ?? "").replace(/\t/g, "  ").length;
          items.push({
            indent: Math.min(4, Math.floor(spaces / 2)),
            ordered: true,
            marker: olM[2] ?? "1.",
            text: olM[3] ?? "",
          });
          i++;
          continue;
        }
        break;
      }
      blocks.push({ type: "list", items });
      continue;
    }

    // Paragraph (join contiguous non-block lines)
    const paraLines: string[] = [line];
    i++;
    while (i < lines.length && !isBlockStarter(lines, i)) {
      paraLines.push(lines[i]!);
      i++;
    }
    blocks.push({ type: "paragraph", text: paraLines.join("\n") });
  }

  return blocks;
}

const INLINE_TOKEN_RE =
  /(\[ev:[a-z0-9_.-]+\]|\[NEED_VERIFY\]|`[^`\n]+`|\[[^\]]+\]\([^)\s]+\)|\*\*\*[^*\n]+\*\*\*|\*\*[^*\n]+\*\*|~~[^~\n]+~~|\*[^*\n]+\*)/gi;

function renderInlineTokens(
  text: string,
  onCitationClick?: (evKey: string) => void,
  missingSet?: Set<string>,
  allowLinks = true
): React.ReactNode[] {
  const parts = text.split(INLINE_TOKEN_RE);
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
            isMissing ? `Unverified citation: ${evKey}` : `Inspect source evidence [${evKey}]`
          }
          className={`mx-0.5 inline-flex items-center gap-1 rounded-[5px] border px-1.5 py-0.5 font-mono text-[11px] font-medium transition-colors ${
            isMissing
              ? "border-[#E5484D]/35 bg-[#E5484D]/12 text-[#F59497] hover:bg-[#E5484D]/20"
              : "border-[#3291FF]/28 bg-[#3291FF]/10 text-[#3291FF] hover:border-[#3291FF]/55 hover:bg-[#3291FF]/18"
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
          className="mx-0.5 inline-flex items-center gap-1 rounded-full border border-[#F5A623]/28 bg-[#F5A623]/10 px-2 py-0.5 font-mono text-[10.5px] font-medium text-[#F5A623]"
        >
          [NEED_VERIFY]
        </span>
      );
    }

    if (part.startsWith("`") && part.endsWith("`") && part.length > 2) {
      return (
        <code
          key={idx}
          className="rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[11.5px] text-[#EDEDED]"
        >
          {part.slice(1, -1)}
        </code>
      );
    }

    if (allowLinks && part.startsWith("[")) {
      const linkM = part.match(/^\[([^\]]+)\]\(([^)\s]+)\)$/);
      if (linkM) {
        const label = linkM[1] ?? "";
        const href = (linkM[2] ?? "").trim();
        if (SAFE_URL_RE.test(href)) {
          return (
            <a
              key={idx}
              href={href}
              target={href.startsWith("#") ? undefined : "_blank"}
              rel={href.startsWith("#") ? undefined : "noreferrer"}
              onClick={(e) => e.stopPropagation()}
              className="text-[#3291FF] underline decoration-[#3291FF]/40 underline-offset-2 transition-colors hover:text-[#6CB0FF] hover:decoration-[#6CB0FF]"
            >
              {renderInlineTokens(label, onCitationClick, missingSet, false)}
            </a>
          );
        }
        return <React.Fragment key={idx}>{part}</React.Fragment>;
      }
    }

    if (part.startsWith("***") && part.endsWith("***") && part.length > 6) {
      return (
        <strong key={idx} className="font-semibold italic text-[var(--fg-primary)]">
          {part.slice(3, -3)}
        </strong>
      );
    }

    if (part.startsWith("**") && part.endsWith("**") && part.length > 4) {
      return (
        <strong key={idx} className="font-semibold text-[var(--fg-primary)]">
          {renderInlineTokens(part.slice(2, -2), onCitationClick, missingSet, allowLinks)}
        </strong>
      );
    }

    if (part.startsWith("~~") && part.endsWith("~~") && part.length > 4) {
      return (
        <del key={idx} className="text-[var(--fg-tertiary)] line-through">
          {renderInlineTokens(part.slice(2, -2), onCitationClick, missingSet, allowLinks)}
        </del>
      );
    }

    if (part.startsWith("*") && part.endsWith("*") && part.length > 2) {
      return (
        <em key={idx} className="italic text-[var(--fg-primary)]">
          {part.slice(1, -1)}
        </em>
      );
    }

    return <React.Fragment key={idx}>{part}</React.Fragment>;
  });
}

const CodeBlock: React.FC<{ lang: string; code: string }> = ({ lang, code }) => {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    const ok = await copyToClipboard(code);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    }
  };

  return (
    <div className="overflow-hidden rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)]">
      <div className="flex items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-1">
        <span className="font-mono text-[10.5px] font-medium uppercase tracking-[0.04em] text-[var(--fg-secondary)]">
          {lang || "code"}
        </span>
        <button
          type="button"
          onClick={() => void handleCopy()}
          className="inline-flex items-center gap-1 rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
          title="Copy code block"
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
      <pre className="overflow-x-auto p-3 font-mono text-[12px] leading-[1.6] text-[var(--fg-primary)]">
        {code}
      </pre>
    </div>
  );
};

export const RichText: React.FC<RichTextProps> = ({
  content,
  onCitationClick,
  missingCites,
  className = "",
  compact = false,
}) => {
  const missingSet = useMemo(() => {
    const s = new Set<string>();
    for (const m of missingCites ?? []) {
      const clean = m.trim().replace(/^\[/, "").replace(/\]$/, "").toLowerCase();
      if (clean) s.add(clean.startsWith("ev:") ? clean : `ev:${clean}`);
    }
    return s;
  }, [missingCites]);

  const blocks = useMemo(() => parseMarkdownBlocks(content || ""), [content]);

  if (!content) return null;

  return (
    <div
      className={`space-y-2.5 text-[var(--fg-primary)] ${
        compact ? "text-[12.5px] leading-[1.55]" : "text-[14px] leading-[1.65]"
      } ${className}`}
    >
      {blocks.map((block, bIdx) => {
        if (block.type === "code") {
          return <CodeBlock key={bIdx} lang={block.lang} code={block.code} />;
        }

        if (block.type === "hr") {
          return <hr key={bIdx} className="my-2 border-0 border-t border-[var(--border-subtle)]" />;
        }

        if (block.type === "heading") {
          const inline = renderInlineTokens(block.text, onCitationClick, missingSet);
          if (block.level === 1) {
            return (
              <h2
                key={bIdx}
                className="border-b border-[var(--border-subtle)] pb-1 pt-1.5 text-[17px] font-semibold tracking-[-0.02em] text-[var(--fg-primary)]"
              >
                {inline}
              </h2>
            );
          }
          if (block.level === 2) {
            return (
              <h3
                key={bIdx}
                className="border-b border-[var(--border-subtle)] pb-1 pt-1 text-[15px] font-semibold tracking-[-0.02em] text-[var(--fg-primary)]"
              >
                {inline}
              </h3>
            );
          }
          if (block.level === 3) {
            return (
              <h4
                key={bIdx}
                className="pt-1 text-[13.5px] font-semibold tracking-[-0.01em] text-[var(--fg-primary)]"
              >
                {inline}
              </h4>
            );
          }
          return (
            <h5
              key={bIdx}
              className="pt-0.5 font-mono text-[12px] font-semibold uppercase tracking-[0.03em] text-[var(--fg-secondary)]"
            >
              {inline}
            </h5>
          );
        }

        if (block.type === "blockquote") {
          return (
            <blockquote
              key={bIdx}
              className="rounded-r-[6px] border-l-2 border-[var(--border-strong)] bg-[var(--bg-surface)] px-3 py-2 text-[var(--fg-secondary)]"
            >
              <div className="space-y-1">
                {block.lines.map((ql, qIdx) =>
                  ql.trim() ? (
                    <p key={qIdx} className="break-words">
                      {renderInlineTokens(ql, onCitationClick, missingSet)}
                    </p>
                  ) : (
                    <div key={qIdx} className="h-1" />
                  )
                )}
              </div>
            </blockquote>
          );
        }

        if (block.type === "table") {
          const alignClass = (idx: number) => {
            const a = block.aligns[idx] ?? "left";
            return a === "center" ? "text-center" : a === "right" ? "text-right" : "text-left";
          };
          return (
            <div
              key={bIdx}
              className="overflow-x-auto rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)]"
            >
              <table className="w-full border-collapse text-[12.5px]">
                <thead className="border-b border-[var(--border-default)] bg-[var(--bg-surface)]">
                  <tr>
                    {block.headers.map((h, hIdx) => (
                      <th
                        key={hIdx}
                        className={`px-3 py-2 font-medium text-[var(--fg-primary)] ${alignClass(hIdx)}`}
                      >
                        {renderInlineTokens(h, onCitationClick, missingSet)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="divide-y divide-[var(--border-subtle)]">
                  {block.rows.map((row, rIdx) => (
                    <tr key={rIdx} className="transition-colors hover:bg-[var(--bg-surface)]/60">
                      {block.headers.map((_, cIdx) => (
                        <td
                          key={cIdx}
                          className={`px-3 py-1.5 text-[var(--fg-secondary)] ${alignClass(cIdx)}`}
                        >
                          {renderInlineTokens(row[cIdx] ?? "", onCitationClick, missingSet)}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        }

        if (block.type === "list") {
          return (
            <div key={bIdx} className="space-y-1">
              {block.items.map((item, idx) => (
                <div
                  key={idx}
                  className="flex items-start gap-2"
                  style={{ paddingLeft: `${item.indent * 16 + 2}px` }}
                >
                  {item.checked !== undefined ? (
                    <span
                      aria-label={item.checked ? "Checked" : "Unchecked"}
                      className={`mt-1 inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-[3px] border ${
                        item.checked
                          ? "border-[#46A758]/40 bg-[#46A758]/15 text-[#46A758]"
                          : "border-[var(--border-strong)] bg-[var(--bg-inset)]"
                      }`}
                    >
                      {item.checked && <Check className="h-2.5 w-2.5" />}
                    </span>
                  ) : item.ordered ? (
                    <span className="mt-[2px] min-w-[18px] shrink-0 font-mono text-[11.5px] font-medium text-[var(--fg-tertiary)] wm-tabular">
                      {item.marker}
                    </span>
                  ) : (
                    <span className="mt-[9px] h-1 w-1 shrink-0 rounded-full bg-[var(--fg-tertiary)]" />
                  )}
                  <div
                    className={`min-w-0 flex-1 break-words ${
                      item.checked ? "text-[var(--fg-secondary)] line-through" : ""
                    }`}
                  >
                    {renderInlineTokens(item.text, onCitationClick, missingSet)}
                  </div>
                </div>
              ))}
            </div>
          );
        }

        const pLines = block.text.split("\n");
        return (
          <p key={bIdx} className="break-words">
            {pLines.map((pl, pIdx) => (
              <React.Fragment key={pIdx}>
                {pIdx > 0 && <br />}
                {renderInlineTokens(pl, onCitationClick, missingSet)}
              </React.Fragment>
            ))}
          </p>
        );
      })}
    </div>
  );
};
