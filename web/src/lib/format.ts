import type { PlaybookStage } from "../types";

export function normalizeEvKey(key: string): string {
  return key.trim().replace(/^\[/, "").replace(/\]$/, "").replace(/^ev:/i, "");
}

export function formatEvTag(key: string): string {
  const trimmed = key.trim().replace(/^\[/, "").replace(/\]$/, "");
  return trimmed.toLowerCase().startsWith("ev:") ? trimmed : `ev:${trimmed}`;
}

export function matchesEvKey(a: string, b: string): boolean {
  return normalizeEvKey(a).toLowerCase() === normalizeEvKey(b).toLowerCase();
}

export function formatDurationMs(ms?: number | null): string {
  if (ms === undefined || ms === null || ms < 0) return "—";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const sec = ms / 1000;
  if (sec < 60) return `${sec.toFixed(sec < 10 ? 1 : 0)}s`;
  const mins = Math.floor(sec / 60);
  const rem = Math.round(sec % 60);
  return `${mins}m ${rem}s`;
}

export function formatTokens(n?: number | null): string {
  if (!n) return "0";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

export function formatUsd(amount?: number | null): string {
  if (amount === undefined || amount === null) return "$0.00";
  if (amount === 0) return "$0.00";
  if (amount < 0.01) return `$${amount.toFixed(4)}`;
  return `$${amount.toFixed(2)}`;
}

export function formatTimeShort(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

export function formatRelativeTime(iso?: string): string {
  if (!iso) return "never";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const diffSec = Math.floor((Date.now() - d.getTime()) / 1000);
  if (diffSec < 5) return "just now";
  if (diffSec < 60) return `${diffSec}s ago`;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`;
  return d.toLocaleDateString();
}

export function statusPillClass(status: string): string {
  switch (status.toUpperCase()) {
    case "RUNNING":
      return "bg-[#00D4FF]/12 text-[#00D4FF] border-[#00D4FF]/35";
    case "WAITING_HITL":
    case "NEEDS_HITL":
      return "bg-[#FF9F43]/12 text-[#FF9F43] border-[#FF9F43]/38";
    case "APPROVED":
    case "MERGED":
    case "SUCCEEDED":
    case "COMPLETED":
    case "FIXED":
    case "ACCEPTED":
    case "RESOLVED_BY_HITL":
    case "ONLINE":
      return "bg-[#26DE81]/12 text-[#26DE81] border-[#26DE81]/34";
    case "FAILED":
    case "TIMED_OUT":
    case "HALLUCINATION":
      return "bg-[#FF4757]/13 text-[#FF4757] border-[#FF4757]/42";
    case "FINISHING_EARLY":
    case "EARLY_FINISHED":
    case "INTERRUPTED":
    case "MUST_FIX":
      return "bg-[#FF9F43]/12 text-[#FF9F43] border-[#FF9F43]/38";
    case "RISK":
      return "bg-[#FFB800]/12 text-[#FFB800] border-[#FFB800]/36";
    case "JUDGMENT_CALL":
      return "bg-[#00D4FF]/12 text-[#33DFFF] border-[#00D4FF]/35";
    case "CANCELLED":
    case "SKIPPED":
    case "DISMISSED":
    case "REJECTED_WITH_REASON":
    case "OFFLINE":
      return "bg-[#080D18] text-[#8BA3C7] border-[#1E3A5F]";
    default:
      return "bg-[#080D18] text-[#8BA3C7] border-[#162035]";
  }
}

export interface FlattenedStageNode {
  stage: PlaybookStage;
  depth: number;
  parentLoopId?: string;
}

export function flattenPlaybookStages(
  stages: PlaybookStage[],
  depth = 0,
  parentLoopId?: string
): FlattenedStageNode[] {
  const out: FlattenedStageNode[] = [];
  for (const s of stages) {
    out.push({ stage: s, depth, parentLoopId });
    if (s.kind === "loop_group" && Array.isArray(s.stages) && s.stages.length > 0) {
      out.push(...flattenPlaybookStages(s.stages, depth + 1, s.id));
    }
  }
  return out;
}

export function extractHitlApprovalActions(stages: PlaybookStage[]): string[] {
  const actions: string[] = [];
  const visit = (list: PlaybookStage[]) => {
    for (const s of list) {
      if (s.kind === "hitl_gate" && Array.isArray(s.requiresExplicitApprovalFor)) {
        for (const act of s.requiresExplicitApprovalFor) {
          if (act && !actions.includes(act)) {
            actions.push(act);
          }
        }
      }
      if (Array.isArray(s.stages)) {
        visit(s.stages);
      }
    }
  };
  visit(stages);
  return actions;
}

export function extractInlineCitations(text: string): string[] {
  const matches = text.match(/\[(ev:[a-z0-9_.-]+)\]/gi) ?? [];
  const uniq = new Set<string>();
  for (const m of matches) {
    uniq.add(m.slice(1, -1));
  }
  return Array.from(uniq);
}

export function summarizePreviewText(markdown: string, maxChars = 220): string {
  const cleaned = markdown
    .replace(/```[\s\S]*?```/g, " [code] ")
    .replace(/^#+\s+/gm, "")
    .replace(/\*\*([^*]+)\*\*/g, "$1")
    .replace(/`([^`]+)`/g, "$1")
    .replace(/\s+/g, " ")
    .trim();
  if (!cleaned) return "";
  if (cleaned.length <= maxChars) return cleaned;
  return `${cleaned.slice(0, maxChars - 1).trimEnd()}…`;
}
