import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Database,
  ExternalLink,
  FileText,
  Gauge,
  Loader2,
  MessageSquare,
  Plus,
  Search,
  Upload,
  X,
} from "lucide-react";
import { api } from "../lib/api";
import { copyToClipboard } from "../lib/clipboard";
import {
  formatDurationMs,
  formatEvTag,
  formatTimeShort,
  formatTokens,
  formatUsd,
  matchesEvKey,
} from "../lib/format";
import type { DecisionGateLog, EvidenceItem, SharedContextSnapshot } from "../types";
import { RichText } from "./RichText";

interface EvidenceContextProps {
  roomId: string;
  evidence: EvidenceItem[];
  decisionGateLogs: DecisionGateLog[];
  sharedContext?: SharedContextSnapshot | null;
  sharedContextHistory?: SharedContextSnapshot[];
  onCitationClick?: (evKey: string) => void;
  onAskPM?: () => void;
  highlightedEvKey: string | null;
  selectedStageExecId: string | null;
  onClearHighlight: () => void;
  onEvidenceAdded: () => void;
}

const RAW_CODE_EXT_RE =
  /\.(json|yaml|yml|csv|diff|patch|go|ts|tsx|js|jsx|py|cs|sql|sh|bash|toml|xml|log)$/i;

function shouldDefaultRawEvidence(ev: EvidenceItem): boolean {
  const titleLower = (ev.title || "").trim().toLowerCase();
  const keyLower = (ev.evKey || "").trim().toLowerCase();
  if (RAW_CODE_EXT_RE.test(titleLower) || RAW_CODE_EXT_RE.test(keyLower)) {
    return true;
  }
  const trimmed = (ev.contentText || "").trim();
  if (
    (trimmed.startsWith("{") && trimmed.endsWith("}")) ||
    (trimmed.startsWith("[") && trimmed.endsWith("]"))
  ) {
    try {
      JSON.parse(trimmed);
      return true;
    } catch {
      // plain Markdown / checklist text
    }
  }
  return false;
}

interface ParsedQuestion {
  id: string;
  kind: string;
  prompt: string;
  options?: Record<string, string>;
  scale?: string[];
}

interface NormalizedBar {
  label: string;
  prob: number;
  selected?: boolean;
}

interface NormalizedGateQuestion {
  id: string;
  kind: string;
  prompt: string;
  summaryValue?: string;
  confidence?: number;
  bars: NormalizedBar[];
}

function safeJsonParse(raw: string): unknown {
  if (!raw || !raw.trim()) return null;
  try {
    return JSON.parse(raw);
  } catch {
    return null;
  }
}

function normalizeGateQuestions(
  questionsRaw: string,
  answersRaw: string
): NormalizedGateQuestion[] {
  const qParsed = safeJsonParse(questionsRaw);
  const aParsed = safeJsonParse(answersRaw);

  const questions: ParsedQuestion[] = Array.isArray(qParsed)
    ? qParsed.map((item: Record<string, unknown>, idx) => ({
        id: String(item.id ?? `q_${idx}`),
        kind: String(item.kind ?? item.type ?? "noul"),
        prompt: String(item.prompt ?? item.id ?? `Question ${idx + 1}`),
        options:
          item.options && typeof item.options === "object"
            ? (item.options as Record<string, string>)
            : undefined,
        scale: Array.isArray(item.scale) ? item.scale.map(String) : undefined,
      }))
    : [];

  // Normalize answers into a map by question ID or index
  const answerMap = new Map<string, Record<string, unknown>>();
  const answerList: Record<string, unknown>[] = [];

  if (Array.isArray(aParsed)) {
    for (const item of aParsed) {
      if (item && typeof item === "object") {
        const rec = item as Record<string, unknown>;
        answerList.push(rec);
        const qid = rec.questionId ?? rec.question_id ?? rec.id;
        if (typeof qid === "string" && qid) {
          answerMap.set(qid, rec);
        }
      }
    }
  } else if (aParsed && typeof aParsed === "object") {
    const obj = aParsed as Record<string, unknown>;
    if (Array.isArray(obj.answers)) {
      for (const item of obj.answers) {
        if (item && typeof item === "object") {
          const rec = item as Record<string, unknown>;
          answerList.push(rec);
          const qid = rec.questionId ?? rec.question_id ?? rec.id;
          if (typeof qid === "string" && qid) answerMap.set(qid, rec);
        }
      }
    } else {
      for (const [k, v] of Object.entries(obj)) {
        if (v && typeof v === "object" && !Array.isArray(v)) {
          answerMap.set(k, v as Record<string, unknown>);
        } else {
          answerMap.set(k, { value: v });
        }
      }
    }
  }

  // Fallback if questionsJson was empty but answers exist
  const effectiveQuestions: ParsedQuestion[] =
    questions.length > 0
      ? questions
      : Array.from(answerMap.keys()).map((k) => ({
          id: k,
          kind: "choice",
          prompt: k,
        }));

  return effectiveQuestions.map((q, idx) => {
    const ans = answerMap.get(q.id) ?? answerList[idx] ?? {};
    const bars: NormalizedBar[] = [];
    let confidence =
      typeof ans.confidence === "number"
        ? ans.confidence
        : typeof ans.probability === "number"
        ? ans.probability
        : undefined;
    let summaryValue: string | undefined;

    const probMapRaw =
      (ans.probabilities as Record<string, unknown> | undefined) ??
      (ans.distribution as Record<string, unknown> | undefined) ??
      (ans.probs as Record<string, unknown> | undefined) ??
      (ans.scores as Record<string, unknown> | undefined);

    const chosen =
      ans.choice ?? ans.selected ?? ans.winner ?? ans.answer ?? ans.value ?? ans.label;

    if (q.kind === "noul") {
      const pYes =
        typeof ans.probability === "number"
          ? ans.probability
          : typeof ans.value === "number"
          ? ans.value
          : typeof ans.score === "number"
          ? ans.score
          : typeof ans.yes === "number"
          ? ans.yes
          : typeof probMapRaw?.yes === "number"
          ? (probMapRaw.yes as number)
          : undefined;

      if (pYes !== undefined) {
        const clamped = Math.max(0, Math.min(1, pYes));
        bars.push({ label: "YES (True)", prob: clamped, selected: clamped >= 0.5 });
        bars.push({ label: "NO (False)", prob: 1 - clamped, selected: clamped < 0.5 });
        if (confidence === undefined) {
          confidence = Math.max(clamped, 1 - clamped);
        }
        summaryValue = `${Math.round(clamped * 100)}% YES`;
      }
    } else if (probMapRaw && typeof probMapRaw === "object") {
      const entries = Object.entries(probMapRaw)
        .filter(([, v]) => typeof v === "number")
        .map(([k, v]) => ({
          label: q.options?.[k] ? `${k} — ${q.options[k]}` : k,
          rawKey: k,
          prob: Math.max(0, Math.min(1, v as number)),
        }));
      if (q.kind === "choice") {
        entries.sort((a, b) => b.prob - a.prob);
      }
      for (const e of entries) {
        bars.push({
          label: e.label,
          prob: e.prob,
          selected: chosen !== undefined && String(chosen) === e.rawKey,
        });
      }
      if (chosen !== undefined) summaryValue = String(chosen);
    } else if (Array.isArray(q.scale) && q.scale.length > 0) {
      for (const lvl of q.scale) {
        const isChosen = chosen !== undefined && String(chosen) === lvl;
        bars.push({
          label: lvl,
          prob: isChosen ? confidence ?? 1 : 0,
          selected: isChosen,
        });
      }
      if (chosen !== undefined) summaryValue = String(chosen);
    } else if (q.options) {
      for (const [k, desc] of Object.entries(q.options)) {
        const isChosen = chosen !== undefined && String(chosen) === k;
        bars.push({
          label: `${k} — ${desc}`,
          prob: isChosen ? confidence ?? 1 : 0,
          selected: isChosen,
        });
      }
      if (chosen !== undefined) summaryValue = String(chosen);
    } else if (chosen !== undefined) {
      summaryValue = String(chosen);
      if (typeof chosen === "number" && chosen >= 0 && chosen <= 1) {
        bars.push({ label: q.id, prob: chosen, selected: true });
      }
    }

    return {
      id: q.id,
      kind: q.kind,
      prompt: q.prompt,
      summaryValue,
      confidence,
      bars,
    };
  });
}

export const EvidenceContext: React.FC<EvidenceContextProps> = ({
  roomId,
  evidence,
  decisionGateLogs,
  sharedContext,
  sharedContextHistory = [],
  onCitationClick,
  onAskPM,
  highlightedEvKey,
  selectedStageExecId,
  onClearHighlight,
  onEvidenceAdded,
}) => {
  const [search, setSearch] = useState("");
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});
  const [viewModeByEvId, setViewModeByEvId] = useState<Record<string, "rendered" | "raw">>({});
  const [pmViewMode, setPmViewMode] = useState<"rendered" | "structured">("rendered");
  const [copiedId, setCopiedId] = useState<string | null>(null);

  // Add evidence inline form
  const [addOpen, setAddOpen] = useState(false);
  const [addMode, setAddMode] = useState<"file" | "note">("file");
  const [newEvKey, setNewEvKey] = useState("");
  const [newTitle, setNewTitle] = useState("");
  const [newContent, setNewContent] = useState("");
  const [newFile, setNewFile] = useState<File | null>(null);
  const [uploading, setUploading] = useState(false);
  const [uploadError, setUploadError] = useState<string | null>(null);

  const itemRefs = useRef<Record<string, HTMLDivElement | null>>({});

  // Scroll & expand highlighted evidence item when triggered from Feed/DebateMatrix
  useEffect(() => {
    if (!highlightedEvKey) return;
    const target = evidence.find((ev) => matchesEvKey(ev.evKey, highlightedEvKey));
    if (target) {
      setExpandedIds((prev) => ({ ...prev, [target.id]: true }));
      requestAnimationFrame(() => {
        itemRefs.current[target.id]?.scrollIntoView({
          behavior: "smooth",
          block: "nearest",
        });
      });
    }
  }, [highlightedEvKey, evidence]);

  const filteredEvidence = useMemo(() => {
    if (!search.trim()) return evidence;
    const q = search.trim().toLowerCase();
    return evidence.filter(
      (ev) =>
        ev.evKey.toLowerCase().includes(q) ||
        ev.title.toLowerCase().includes(q) ||
        ev.sourceKind.toLowerCase().includes(q) ||
        ev.contentText.toLowerCase().includes(q)
    );
  }, [evidence, search]);

  const handleCopyEvidence = async (ev: EvidenceItem) => {
    const ok = await copyToClipboard(ev.contentText);
    if (ok) {
      setCopiedId(ev.id);
      setTimeout(() => setCopiedId((cur) => (cur === ev.id ? null : cur)), 1500);
    }
  };

  const handleAddSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setUploadError(null);
    setUploading(true);
    try {
      if (addMode === "file") {
        if (!newFile) {
          setUploadError("Please select a file to upload.");
          setUploading(false);
          return;
        }
        const fallbackKey = `ev:${newFile.name
          .replace(/\.[^.]+$/, "")
          .toLowerCase()
          .replace(/[^a-z0-9_-]+/g, "_")}`;
        await api.uploadEvidenceFile(
          roomId,
          newFile,
          newEvKey.trim() || fallbackKey,
          newTitle.trim() || newFile.name
        );
      } else {
        if (!newEvKey.trim() || !newContent.trim()) {
          setUploadError("Evidence key and content text are required.");
          setUploading(false);
          return;
        }
        await api.addEvidenceJson(roomId, {
          evKey: newEvKey.trim(),
          title: newTitle.trim() || newEvKey.trim(),
          contentText: newContent,
          sourceKind: "user_note",
        });
      }
      setNewEvKey("");
      setNewTitle("");
      setNewContent("");
      setNewFile(null);
      setAddOpen(false);
      onEvidenceAdded();
    } catch (err) {
      setUploadError(err instanceof Error ? err.message : "Failed to add evidence");
    } finally {
      setUploading(false);
    }
  };

  return (
    <div className="flex h-full flex-col overflow-y-auto">
      {/* Section 0: PM Shared Context (@pm) */}
      <div className="space-y-2.5 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <Bot className="h-3.5 w-3.5 text-[#F5A623]" />
            <h3 className="font-mono text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--fg-primary)]">
              PM Shared Context (@pm)
            </h3>
            {sharedContext && (
              <span className="rounded-full border border-[#F5A623]/28 bg-[#F5A623]/10 px-2 py-0.5 wm-tabular text-[10px] text-[#F5A623]">
                v{sharedContext.version}
              </span>
            )}
            {sharedContext?.updatedBy && (
              <span className="rounded-[5px] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]">
                {sharedContext.updatedBy}
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {sharedContext?.renderedMd && (
              <div
                className="inline-flex rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-0.5 font-mono text-[10px]"
                role="group"
                aria-label="Shared context display mode"
              >
                <button
                  type="button"
                  onClick={() => setPmViewMode("rendered")}
                  className={`rounded-[4px] px-1.5 py-0.5 transition-colors ${
                    pmViewMode === "rendered"
                      ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  }`}
                >
                  Rendered
                </button>
                <button
                  type="button"
                  onClick={() => setPmViewMode("structured")}
                  className={`rounded-[4px] px-1.5 py-0.5 transition-colors ${
                    pmViewMode === "structured"
                      ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  }`}
                >
                  Structured
                </button>
              </div>
            )}
            {sharedContext?.renderedMd && (
              <button
                type="button"
                onClick={() => {
                  void copyToClipboard(sharedContext.renderedMd);
                  setCopiedId("shared_context_md");
                  window.setTimeout(() => setCopiedId(null), 1500);
                }}
                className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 text-[11px] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
                title="Copy full SHARED_CONTEXT.md"
              >
                {copiedId === "shared_context_md" ? (
                  <Check className="h-3 w-3 text-[#46A758]" />
                ) : (
                  <Copy className="h-3 w-3" />
                )}
                <span>Copy MD</span>
              </button>
            )}
            {onAskPM && (
              <button
                type="button"
                onClick={onAskPM}
                className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 text-[11px] font-medium text-[var(--fg-primary)] hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
              >
                <MessageSquare className="h-3 w-3 text-[#3291FF]" />
                <span>Ask / Update @pm</span>
              </button>
            )}
          </div>
        </div>

        {sharedContext ? (
          pmViewMode === "rendered" && sharedContext.renderedMd?.trim() ? (
            <div className="space-y-2.5 rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-default)] p-3.5">
              <div className="max-h-[42vh] overflow-y-auto pr-1">
                <RichText
                  content={sharedContext.renderedMd}
                  onCitationClick={onCitationClick}
                />
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-2 text-[10px] text-[var(--fg-tertiary)]">
                <span>
                  Raw stage logs stay under{" "}
                  <code className="font-mono text-[var(--fg-secondary)]">inputs/raw/</code>
                </span>
                {sharedContext.triggerStage && (
                  <span className="font-mono">stage: {sharedContext.triggerStage}</span>
                )}
              </div>
              {sharedContextHistory.length > 1 && (
                <details className="text-[10.5px] text-[var(--fg-secondary)]">
                  <summary className="cursor-pointer font-mono text-[10px] text-[#3291FF] hover:underline">
                    Version history ({sharedContextHistory.length} snapshots)
                  </summary>
                  <div className="mt-1.5 max-h-32 space-y-1 overflow-y-auto border-t border-[var(--border-subtle)] pt-1.5">
                    {sharedContextHistory.map((h) => (
                      <div
                        key={h.id}
                        className="flex items-center justify-between gap-2 rounded-[5px] bg-[var(--bg-inset)] px-2 py-1 font-mono text-[10px]"
                      >
                        <span className="truncate text-[var(--fg-primary)]">
                          v{h.version} · {h.triggerStage || "update"} ({h.updatedBy})
                        </span>
                        <span className="shrink-0 text-[var(--fg-tertiary)]">
                          {formatTimeShort(h.createdAt)}
                        </span>
                      </div>
                    ))}
                  </div>
                </details>
              )}
            </div>
          ) : (
            <div className="space-y-2 rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-3 text-[11.5px] text-[var(--fg-secondary)]">
              <div>
                <div className="font-mono text-[10px] uppercase tracking-[0.04em] text-[var(--fg-tertiary)]">
                  Goal &amp; Conventions
                </div>
                <div className="mt-1 text-[var(--fg-primary)]">
                  <RichText
                    content={sharedContext.data.goalConventions || "(none)"}
                    onCitationClick={onCitationClick}
                    compact
                  />
                </div>
                {sharedContext.data.playbookSharedMd && (
                  <div className="mt-1.5 border-l-2 border-[var(--border-strong)] pl-2.5 text-[11px] text-[var(--fg-secondary)]">
                    <RichText
                      content={sharedContext.data.playbookSharedMd}
                      onCitationClick={onCitationClick}
                      compact
                    />
                  </div>
                )}
              </div>

              {(sharedContext.data.agreedDecisions.length > 0 ||
                (sharedContext.data.notesFromUsers?.length ?? 0) > 0) && (
                <div>
                  <div className="font-mono text-[10px] uppercase tracking-[0.04em] text-[#3291FF]">
                    Agreed Decisions &amp; Constraints
                  </div>
                  <ul className="mt-1 list-disc space-y-0.5 pl-4 text-[var(--fg-primary)]">
                    {sharedContext.data.agreedDecisions.map((d, i) => (
                      <li key={`dec-${i}`}>{d}</li>
                    ))}
                    {sharedContext.data.notesFromUsers?.map((n, i) => (
                      <li key={`note-${i}`} className="text-[#3291FF]">
                        [User] {n}
                      </li>
                    ))}
                  </ul>
                </div>
              )}

              {sharedContext.data.progressTimeline.length > 0 && (
                <div>
                  <div className="font-mono text-[10px] uppercase tracking-[0.04em] text-[var(--fg-secondary)]">
                    Progress Timeline
                  </div>
                  <ul className="mt-1 list-disc space-y-0.5 pl-4 text-[var(--fg-secondary)]">
                    {sharedContext.data.progressTimeline.slice(-5).map((item, i) => (
                      <li key={`tl-${i}`}>{item}</li>
                    ))}
                  </ul>
                </div>
              )}

              {sharedContext.data.keyFindings.length > 0 && (
                <div>
                  <div className="font-mono text-[10px] uppercase tracking-[0.04em] text-[#F5A623]">
                    Key Findings &amp; Open Risks
                  </div>
                  <ul className="mt-1 list-disc space-y-0.5 pl-4 text-[#F5A623]">
                    {sharedContext.data.keyFindings.map((f, i) => (
                      <li key={`kf-${i}`}>{f}</li>
                    ))}
                  </ul>
                </div>
              )}

              {sharedContext.data.nextHandoff && (
                <div className="rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-2">
                  <div className="mb-1 font-mono text-[10px] uppercase tracking-[0.04em] text-[#46A758]">
                    Next Handoff
                  </div>
                  <RichText
                    content={sharedContext.data.nextHandoff}
                    onCitationClick={onCitationClick}
                    compact
                  />
                </div>
              )}

              <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-[var(--fg-tertiary)]">
                <span>
                  Raw stage logs stay under{" "}
                  <code className="font-mono text-[var(--fg-secondary)]">inputs/raw/</code>
                </span>
                {sharedContext.triggerStage && (
                  <span className="font-mono">stage: {sharedContext.triggerStage}</span>
                )}
              </div>

              {sharedContextHistory.length > 1 && (
                <details className="pt-1 text-[10.5px] text-[var(--fg-secondary)]">
                  <summary className="cursor-pointer font-mono text-[10px] text-[#3291FF] hover:underline">
                    Version history ({sharedContextHistory.length} snapshots)
                  </summary>
                  <div className="mt-1.5 max-h-32 space-y-1 overflow-y-auto border-t border-[var(--border-subtle)] pt-1.5">
                    {sharedContextHistory.map((h) => (
                      <div
                        key={h.id}
                        className="flex items-center justify-between gap-2 rounded-[5px] bg-[var(--bg-surface)] px-2 py-1 font-mono text-[10px]"
                      >
                        <span className="truncate text-[var(--fg-primary)]">
                          v{h.version} · {h.triggerStage || "update"} ({h.updatedBy})
                        </span>
                        <span className="shrink-0 text-[var(--fg-tertiary)]">
                          {formatTimeShort(h.createdAt)}
                        </span>
                      </div>
                    ))}
                  </div>
                </details>
              )}
            </div>
          )
        ) : (
          <div className="rounded-[8px] border border-dashed border-[var(--border-default)] bg-[var(--bg-inset)] px-3 py-2.5 text-[11px] text-[var(--fg-secondary)]">
            No curated Shared Context snapshot yet —{" "}
            <code className="font-mono text-[#3291FF]">@pm</code> will seed{" "}
            <code className="font-mono text-[var(--fg-primary)]">SHARED_CONTEXT.md</code> when the
            DAG starts or when you ask <code className="font-mono text-[var(--fg-primary)]">@pm</code>{" "}
            directly.
          </div>
        )}
      </div>

      {/* Section 1: Evidence Pack */}
      <div className="space-y-2.5 border-b border-[var(--border-subtle)] p-3">
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-1.5">
            <Database className="h-3.5 w-3.5 text-[#3291FF]" />
            <h3 className="font-mono text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--fg-primary)]">
              Evidence Pack
            </h3>
            <span className="rounded-full bg-[var(--bg-inset)] px-2 py-0.5 wm-tabular text-[10px] text-[var(--fg-secondary)]">
              {evidence.length}
            </span>
          </div>

          <button
            type="button"
            onClick={() => setAddOpen((o) => !o)}
            className="inline-flex items-center gap-1 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 py-1 text-[11px] font-medium text-[var(--fg-primary)] hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
          >
            {addOpen ? <X className="h-3 w-3" /> : <Plus className="h-3 w-3 text-[#3291FF]" />}
            <span>{addOpen ? "Close" : "Add Evidence"}</span>
          </button>
        </div>

        {highlightedEvKey && (
          <div className="flex items-center justify-between rounded-[6px] border border-[#3291FF]/35 bg-[#3291FF]/10 px-2.5 py-1.5 text-[11px] text-[#EDEDED]">
            <span>
              Highlighted citation:{" "}
              <code className="font-mono font-semibold text-[#3291FF]">
                [{formatEvTag(highlightedEvKey)}]
              </code>
            </span>
            <button
              type="button"
              onClick={onClearHighlight}
              className="text-[10.5px] text-[#3291FF] underline hover:text-white"
            >
              Clear
            </button>
          </div>
        )}

        {addOpen && (
          <form
            onSubmit={handleAddSubmit}
            className="space-y-2 rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-2.5"
          >
            <div className="flex items-center gap-2 text-[11px]">
              <button
                type="button"
                onClick={() => setAddMode("file")}
                className={`rounded-[5px] border px-2 py-0.5 font-medium transition-colors ${
                  addMode === "file"
                    ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                    : "border-[var(--border-subtle)] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                }`}
              >
                Upload File
              </button>
              <button
                type="button"
                onClick={() => setAddMode("note")}
                className={`rounded-[5px] border px-2 py-0.5 font-medium transition-colors ${
                  addMode === "note"
                    ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                    : "border-[var(--border-subtle)] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                }`}
              >
                Inline Note / Context
              </button>
            </div>

            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <input
                type="text"
                value={newEvKey}
                onChange={(e) => setNewEvKey(e.target.value)}
                placeholder="ev:key (e.g. ev:cv_candidate)"
                className="rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-default)] px-2.5 py-1.5 font-mono text-[11px] text-[#3291FF] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
              />
              <input
                type="text"
                value={newTitle}
                onChange={(e) => setNewTitle(e.target.value)}
                placeholder="Title"
                className="rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-default)] px-2.5 py-1.5 text-[11px] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
              />
            </div>

            {addMode === "file" ? (
              <label className="flex cursor-pointer items-center justify-center gap-2 rounded-[6px] border border-dashed border-[var(--border-default)] bg-[var(--bg-default)] px-3 py-2 text-xs text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]">
                <Upload className="h-3.5 w-3.5 text-[#3291FF]" />
                <span>{newFile ? newFile.name : "Choose .md / .pdf / .docx / .doc / .txt"}</span>
                <input
                  type="file"
                  accept=".md,.txt,.pdf,.docx,.doc,.json,.csv"
                  onChange={(e) => setNewFile(e.target.files?.[0] ?? null)}
                  className="hidden"
                />
              </label>
            ) : (
              <textarea
                rows={3}
                value={newContent}
                onChange={(e) => setNewContent(e.target.value)}
                placeholder="Paste raw evidence text, Markdown snippet, or constraint note..."
                className="w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-default)] px-2.5 py-1.5 text-xs text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
              />
            )}

            {uploadError && (
              <div className="text-[11px] text-[#F59497]">{uploadError}</div>
            )}

            <div className="flex justify-end">
              <button
                type="submit"
                disabled={uploading}
                className="inline-flex items-center gap-1 rounded-[6px] bg-white px-3 py-1 text-xs font-medium text-black hover:bg-[#E5E5E5] disabled:opacity-50"
              >
                {uploading && <Loader2 className="h-3 w-3 animate-spin" />}
                <span>Save Evidence</span>
              </button>
            </div>
          </form>
        )}

        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-[var(--fg-tertiary)]" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search [ev:...] key, title, or raw text..."
            className="w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] py-1.5 pl-8 pr-2.5 text-xs text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
          />
        </div>

        <div className="space-y-2">
          {filteredEvidence.length === 0 ? (
            <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-4 text-center text-xs text-[var(--fg-tertiary)]">
              No evidence items match.
            </div>
          ) : (
            filteredEvidence.map((ev) => {
              const isHighlighted = !!highlightedEvKey && matchesEvKey(ev.evKey, highlightedEvKey);
              const isOpen = expandedIds[ev.id] ?? isHighlighted;
              const defaultEvMode: "rendered" | "raw" = shouldDefaultRawEvidence(ev)
                ? "raw"
                : "rendered";
              const evMode = viewModeByEvId[ev.id] ?? defaultEvMode;

              return (
                <div
                  key={ev.id}
                  ref={(el) => {
                    itemRefs.current[ev.id] = el;
                  }}
                  className={`rounded-[8px] border transition-colors ${
                    isHighlighted
                      ? "border-[#3291FF]/45 bg-[#3291FF]/8 ring-1 ring-[#3291FF]/30"
                      : "border-[var(--border-default)] bg-[var(--bg-inset)]"
                  }`}
                >
                  <button
                    type="button"
                    onClick={() =>
                      setExpandedIds((prev) => ({ ...prev, [ev.id]: !isOpen }))
                    }
                    className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left"
                  >
                    <div className="flex min-w-0 items-center gap-1.5">
                      {isOpen ? (
                        <ChevronDown className="h-3.5 w-3.5 shrink-0 text-[var(--fg-secondary)]" />
                      ) : (
                        <ChevronRight className="h-3.5 w-3.5 shrink-0 text-[var(--fg-secondary)]" />
                      )}
                      <span className="shrink-0 rounded-[5px] border border-[#3291FF]/28 bg-[#3291FF]/10 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-[#3291FF]">
                        [{formatEvTag(ev.evKey)}]
                      </span>
                      <span className="truncate text-xs font-medium text-[var(--fg-primary)]">
                        {ev.title}
                      </span>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <span className="rounded-full bg-[var(--bg-surface)] px-2 py-0.5 font-mono text-[9.5px] text-[var(--fg-secondary)]">
                        {ev.sourceKind}
                      </span>
                    </div>
                  </button>

                  {isOpen && (
                    <div className="space-y-2 border-t border-[var(--border-subtle)] px-3 py-2.5">
                      <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-[var(--fg-tertiary)]">
                        <div className="flex items-center gap-2 font-mono">
                          <span>sha256: {ev.sha256.slice(0, 12)}</span>
                          <span>{formatTimeShort(ev.createdAt)}</span>
                          {ev.sourceUrl && (
                            <a
                              href={ev.sourceUrl}
                              target="_blank"
                              rel="noreferrer"
                              className="inline-flex items-center gap-0.5 text-[#3291FF] hover:underline"
                            >
                              <span>Source</span>
                              <ExternalLink className="h-2.5 w-2.5" />
                            </a>
                          )}
                        </div>
                        <div className="flex items-center gap-1.5">
                          <div
                            className="inline-flex rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-0.5 font-mono text-[9.5px]"
                            role="group"
                            aria-label="Evidence content view"
                          >
                            <button
                              type="button"
                              onClick={() =>
                                setViewModeByEvId((prev) => ({ ...prev, [ev.id]: "rendered" }))
                              }
                              className={`rounded-[4px] px-1.5 py-0.5 transition-colors ${
                                evMode === "rendered"
                                  ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                                  : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                              }`}
                            >
                              Rendered
                            </button>
                            <button
                              type="button"
                              onClick={() =>
                                setViewModeByEvId((prev) => ({ ...prev, [ev.id]: "raw" }))
                              }
                              className={`rounded-[4px] px-1.5 py-0.5 transition-colors ${
                                evMode === "raw"
                                  ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                                  : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                              }`}
                            >
                              Raw
                            </button>
                          </div>

                          <button
                            type="button"
                            onClick={() => void handleCopyEvidence(ev)}
                            className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-1.5 py-0.5 text-[10px] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
                          >
                            {copiedId === ev.id ? (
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
                      {evMode === "rendered" ? (
                        <div className="max-h-[65vh] overflow-y-auto rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-default)] p-3.5">
                          <RichText
                            content={ev.contentText}
                            onCitationClick={onCitationClick}
                          />
                        </div>
                      ) : (
                        <pre className="max-h-[65vh] overflow-y-auto whitespace-pre-wrap break-words rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-default)] p-3 font-mono text-[11px] leading-relaxed text-[var(--fg-primary)]">
                          {ev.contentText}
                        </pre>
                      )}
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      </div>

      {/* Section 2: Jev Decision Gate Probability Inspector */}
      <div className="space-y-2.5 p-3">
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-1.5">
            <Gauge className="h-3.5 w-3.5 text-[#3291FF]" />
            <h3 className="font-mono text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--fg-primary)]">
              System 1 · Decision Gate Inspector
            </h3>
            <span className="rounded-full bg-[var(--bg-inset)] px-2 py-0.5 wm-tabular text-[10px] text-[var(--fg-secondary)]">
              {decisionGateLogs.length}
            </span>
          </div>
        </div>

        {decisionGateLogs.length === 0 ? (
          <div className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-4 text-center">
            <FileText className="mx-auto mb-1.5 h-6 w-6 text-[var(--fg-tertiary)]" />
            <p className="text-xs text-[var(--fg-secondary)]">
              No System 1 Decision Gate evaluations recorded yet.
            </p>
          </div>
        ) : (
          <div className="space-y-3">
            {decisionGateLogs.map((log) => {
              const isStageMatch =
                !!selectedStageExecId && log.stageExecId === selectedStageExecId;
              const questions = normalizeGateQuestions(
                log.questionsJson,
                log.answersJson
              );

              return (
                <div
                  key={log.id}
                  className={`space-y-2.5 rounded-[8px] border p-3 ${
                    isStageMatch
                      ? "border-[#3291FF]/45 bg-[#3291FF]/8 ring-1 ring-[#3291FF]/30"
                      : "border-[var(--border-default)] bg-[var(--bg-inset)]"
                  }`}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span
                        className={`rounded-full border px-2 py-0.5 font-mono text-[10px] font-semibold uppercase ${
                          log.provider === "gemini_decision"
                            ? "border-[#3291FF]/35 bg-[#3291FF]/12 text-[#3291FF]"
                            : log.provider === "jev"
                            ? "border-[#46A758]/35 bg-[#46A758]/12 text-[#46A758]"
                            : "border-[#F5A623]/35 bg-[#F5A623]/12 text-[#F5A623]"
                        }`}
                      >
                        {log.provider}
                      </span>
                      <span className="rounded-[5px] border border-[#3291FF]/30 bg-[#3291FF]/10 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-[#6CB0FF]">
                        route → {log.chosenRoute}
                      </span>
                      {log.longContextUsed && (
                        <span className="rounded-[5px] border border-[#E5484D]/35 bg-[#E5484D]/12 px-1.5 py-0.5 font-mono text-[9.5px] text-[#F59497]">
                          262k LongCtx
                        </span>
                      )}
                    </div>

                    <span
                      className={`font-mono text-xs font-semibold ${
                        log.minConfidence >= 0.85
                          ? "text-[#46A758]"
                          : log.minConfidence >= 0.65
                          ? "text-[#3291FF]"
                          : "text-[#F5A623]"
                      }`}
                    >
                      {Math.round(log.minConfidence * 100)}% min conf
                    </span>
                  </div>

                  {/* Telemetry strip: latency, state tokens, input tokens, cost */}
                  <div className="grid grid-cols-2 gap-1.5 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-default)] px-2.5 py-1.5 font-mono text-[10px] text-[var(--fg-secondary)] sm:grid-cols-4">
                    <div>
                      <span className="block text-[9px] text-[var(--fg-tertiary)]">LATENCY</span>
                      <span className="text-[var(--fg-primary)]">{formatDurationMs(log.latencyMs)}</span>
                    </div>
                    <div>
                      <span className="block text-[9px] text-[var(--fg-tertiary)]">STATE EST</span>
                      <span className="text-[var(--fg-primary)]">{formatTokens(log.stateTokensEst)}</span>
                    </div>
                    <div>
                      <span className="block text-[9px] text-[var(--fg-tertiary)]">INPUT TOK</span>
                      <span className="text-[var(--fg-primary)]">{formatTokens(log.inputTokens)}</span>
                    </div>
                    <div>
                      <span className="block text-[9px] text-[var(--fg-tertiary)]">COST</span>
                      <span className="text-[#46A758]">{formatUsd(log.costUsd)}</span>
                    </div>
                  </div>

                  {/* Per-question probability bars */}
                  <div className="space-y-2">
                    {questions.map((q) => (
                      <div
                        key={q.id}
                        className="space-y-1.5 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-default)] p-2.5"
                      >
                        <div className="flex items-start justify-between gap-2">
                          <div className="min-w-0">
                            <div className="flex items-center gap-1.5">
                              <span className="font-mono text-[10px] font-bold text-[#3291FF]">
                                {q.id}
                              </span>
                              <span className="rounded-[4px] bg-[var(--bg-inset)] px-1 py-0.5 font-mono text-[9px] uppercase text-[var(--fg-tertiary)]">
                                {q.kind}
                              </span>
                            </div>
                            <p className="mt-0.5 text-[11px] text-[var(--fg-primary)]">{q.prompt}</p>
                          </div>
                          {q.summaryValue && (
                            <span className="shrink-0 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] font-semibold text-[var(--fg-primary)]">
                              {q.summaryValue}
                            </span>
                          )}
                        </div>

                        {q.bars.length > 0 && (
                          <div className="space-y-1 pt-0.5">
                            {q.bars.map((b, bIdx) => {
                              const pct = Math.round(b.prob * 100);
                              return (
                                <div key={bIdx} className="space-y-0.5">
                                  <div className="flex items-center justify-between text-[10.5px]">
                                    <span
                                      className={`truncate font-mono ${
                                        b.selected
                                          ? "font-semibold text-[var(--fg-primary)]"
                                          : "text-[var(--fg-secondary)]"
                                      }`}
                                    >
                                      {b.label}
                                    </span>
                                    <span className="ml-2 shrink-0 wm-tabular text-[var(--fg-secondary)]">
                                      {pct}%
                                    </span>
                                  </div>
                                  <div className="relative h-1.5 w-full overflow-hidden rounded-full bg-[var(--border-subtle)]">
                                    <div
                                      aria-hidden="true"
                                      title="0.85 threshold"
                                      className="absolute bottom-0 top-0 z-10 w-px bg-[#F5A623]/75"
                                      style={{ left: "85%" }}
                                    />
                                    <div
                                      className={`h-full rounded-full transition-all ${
                                        b.selected ? "bg-[#3291FF]" : "bg-[var(--fg-tertiary)]"
                                      }`}
                                      style={{ width: `${Math.max(2, pct)}%` }}
                                    />
                                  </div>
                                </div>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
};
