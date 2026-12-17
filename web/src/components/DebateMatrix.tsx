import React, { useMemo, useState } from "react";
import {
  AlertOctagon,
  AlertTriangle,
  Check,
  FileSearch,
  HelpCircle,
  Loader2,
  Scale,
  ShieldAlert,
  X,
} from "lucide-react";
import { formatEvTag, statusPillClass } from "../lib/format";
import type { DebateFinding, HitlDecision } from "../types";
import { RichText } from "./RichText";

interface DebateMatrixProps {
  findings: DebateFinding[];
  hitlDecisions?: HitlDecision[];
  onCitationClick: (evKey: string) => void;
  onDecision: (payload: {
    decisionKind: string;
    findingId: string;
    chosenOption?: string;
    humanVerdict?: string;
    note?: string;
  }) => Promise<void>;
}

const SEVERITY_ORDER = ["HALLUCINATION", "MUST_FIX", "RISK", "JUDGMENT_CALL"] as const;

function severityMeta(sev: string): {
  label: string;
  desc: string;
  headerCls: string;
  topAccent: string;
  icon: React.ComponentType<{ className?: string }>;
} {
  switch (sev) {
    case "HALLUCINATION":
      return {
        label: "HALLUCINATION",
        desc: "Claims, numbers, or skills fabricated beyond raw evidence",
        headerCls: "border-[#FF4757]/42 bg-[#FF4757]/12 text-[#FF4757]",
        topAccent: "border-t-[#FF4757]",
        icon: AlertOctagon,
      };
    case "MUST_FIX":
      return {
        label: "MUST_FIX",
        desc: "Missing requirements, contradictions, or logic errors",
        headerCls: "border-[#FF9F43]/38 bg-[#FF9F43]/12 text-[#FF9F43]",
        topAccent: "border-t-[#FF9F43]",
        icon: ShieldAlert,
      };
    case "RISK":
      return {
        label: "RISK",
        desc: "Hidden assumptions or [NEED_VERIFY] interview/balance flags",
        headerCls: "border-[#FFB800]/36 bg-[#FFB800]/12 text-[#FFB800]",
        topAccent: "border-t-[#FFB800]",
        icon: AlertTriangle,
      };
    case "JUDGMENT_CALL":
      return {
        label: "JUDGMENT_CALL",
        desc: "Trade-off requiring Option A vs Option B human choice",
        headerCls: "border-[#00D4FF]/35 bg-[#00D4FF]/12 text-[#00D4FF]",
        topAccent: "border-t-[#00D4FF]",
        icon: Scale,
      };
    default:
      return {
        label: sev || "OTHER",
        desc: "Additional review findings",
        headerCls: "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]",
        topAccent: "border-t-[var(--border-strong)]",
        icon: HelpCircle,
      };
  }
}

export const DebateMatrix: React.FC<DebateMatrixProps> = ({
  findings,
  hitlDecisions = [],
  onCitationClick,
  onDecision,
}) => {
  const [severityFilter, setSeverityFilter] = useState<string>("ALL");
  const [statusFilter, setStatusFilter] = useState<string>("ALL");
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [notesByFinding, setNotesByFinding] = useState<Record<string, string>>({});
  const [noteOpenId, setNoteOpenId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const chosenOptionByFinding = useMemo(() => {
    const m = new Map<string, string>();
    for (const d of hitlDecisions) {
      if (d.findingId && d.chosenOption) {
        m.set(d.findingId, d.chosenOption);
      }
    }
    return m;
  }, [hitlDecisions]);

  const counts = useMemo(() => {
    const sevCounts: Record<string, number> = {
      HALLUCINATION: 0,
      MUST_FIX: 0,
      RISK: 0,
      JUDGMENT_CALL: 0,
    };
    let openCount = 0;
    for (const f of findings) {
      sevCounts[f.severity] = (sevCounts[f.severity] ?? 0) + 1;
      if (f.status === "OPEN" || f.status === "NEEDS_HITL") {
        openCount++;
      }
    }
    return { sevCounts, openCount };
  }, [findings]);

  const grouped = useMemo(() => {
    const filtered = findings.filter((f) => {
      if (severityFilter !== "ALL" && f.severity !== severityFilter) return false;
      if (statusFilter === "UNRESOLVED") {
        return f.status === "OPEN" || f.status === "NEEDS_HITL";
      }
      if (statusFilter !== "ALL" && f.status !== statusFilter) return false;
      return true;
    });

    const groups = new Map<string, DebateFinding[]>();
    for (const sev of SEVERITY_ORDER) groups.set(sev, []);
    for (const f of filtered) {
      const bucket = groups.has(f.severity) ? f.severity : "OTHER";
      if (!groups.has(bucket)) groups.set(bucket, []);
      groups.get(bucket)!.push(f);
    }
    return Array.from(groups.entries()).filter(([, list]) => list.length > 0);
  }, [findings, severityFilter, statusFilter]);

  const triggerDecision = async (
    key: string,
    payload: {
      decisionKind: string;
      findingId: string;
      chosenOption?: string;
      humanVerdict?: string;
    }
  ) => {
    setBusyKey(key);
    setError(null);
    try {
      const note = notesByFinding[payload.findingId]?.trim() || undefined;
      await onDecision({ ...payload, note });
      setNoteOpenId(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save decision");
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div className="flex h-full flex-col">
      {/* Top KPI Strip */}
      <div className="space-y-2 border-b border-[var(--border-default)] bg-[var(--bg-elevated)] p-2.5">
        <div className="grid grid-cols-4 gap-1.5">
          {SEVERITY_ORDER.map((sev) => {
            const meta = severityMeta(sev);
            const active = severityFilter === sev;
            const count = counts.sevCounts[sev] ?? 0;
            return (
              <button
                key={sev}
                type="button"
                onClick={() => setSeverityFilter(active ? "ALL" : sev)}
                className={`rounded-[2px] border border-t-2 px-2 py-1.5 text-left transition-colors ${meta.topAccent} ${
                  active
                    ? "border-[#00D4FF] bg-[var(--bg-surface-active)]"
                    : "border-[var(--border-default)] bg-[var(--bg-inset)] hover:border-[var(--border-strong)]"
                }`}
              >
                <div className="font-mono text-[9.5px] font-bold tracking-[0.04em] text-[var(--fg-secondary)]">
                  {sev === "HALLUCINATION"
                    ? "HALLUC."
                    : sev === "JUDGMENT_CALL"
                    ? "JUDGMENT"
                    : sev}
                </div>
                <div className="mt-0.5 wm-tabular text-sm font-bold text-[var(--fg-primary)]">
                  {count}
                </div>
              </button>
            );
          })}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-1.5">
          <div className="flex flex-wrap gap-1">
            {["ALL", "UNRESOLVED", "FIXED", "RESOLVED_BY_HITL"].map((st) => (
              <button
                key={st}
                type="button"
                onClick={() => setStatusFilter(st)}
                className={`rounded-[2px] border px-1.5 py-0.5 font-mono text-[10px] transition-colors ${
                  statusFilter === st
                    ? "border-[#00D4FF] bg-[var(--bg-surface-active)] text-[#00D4FF]"
                    : "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                }`}
              >
                {st}
              </button>
            ))}
          </div>
          <span className="wm-tabular text-[10px] text-[var(--fg-secondary)]">
            {counts.openCount} open / {findings.length} total
          </span>
        </div>

        {error && (
          <div className="rounded border border-rose-500/40 bg-rose-500/10 px-2.5 py-1.5 text-xs text-rose-300">
            {error}
          </div>
        )}
      </div>

      {/* Findings List */}
      <div className="flex-1 space-y-4 overflow-y-auto p-3">
        {grouped.length === 0 ? (
          <div className="flex h-48 flex-col items-center justify-center text-center">
            <Scale className="mb-2 h-7 w-7 text-zinc-700" />
            <p className="text-xs font-medium text-zinc-400">No debate findings recorded</p>
            <p className="mt-1 text-[11px] text-zinc-500">
              Adversarial cross-model findings & Option A/B trade-offs appear here.
            </p>
          </div>
        ) : (
          grouped.map(([severity, list]) => {
            const meta = severityMeta(severity);
            const Icon = meta.icon;
            return (
              <div key={severity} className="space-y-2">
                <div
                  className={`flex items-center justify-between rounded border px-2.5 py-1.5 ${meta.headerCls}`}
                >
                  <div className="flex items-center gap-1.5">
                    <Icon className="h-3.5 w-3.5 shrink-0" />
                    <span className="font-mono text-[11px] font-bold">{meta.label}</span>
                    <span className="hidden text-[10px] opacity-80 sm:inline">· {meta.desc}</span>
                  </div>
                  <span className="rounded bg-black/30 px-1.5 py-0.5 font-mono text-[10px] font-bold">
                    {list.length}
                  </span>
                </div>

                {list.map((f) => {
                  const pickedOption = chosenOptionByFinding.get(f.id);
                  const hasOptions = Boolean(f.optionALabel || f.optionBLabel);
                  const isJudgment = f.severity === "JUDGMENT_CALL" || hasOptions;

                  return (
                    <div
                      key={f.id}
                      className="rounded-md border border-zinc-800 bg-zinc-900/60 p-3 space-y-2"
                    >
                      <div className="flex flex-wrap items-start justify-between gap-2">
                        <div className="min-w-0 flex-1">
                          <div className="text-xs font-semibold text-zinc-100">{f.title}</div>
                          <div className="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[10px] text-zinc-400">
                            <span className="text-sky-300">
                              @{f.raisedByRole}
                              {f.raisedByModel ? ` (${f.raisedByModel})` : ""}
                            </span>
                            <span>→</span>
                            <span className="text-amber-300">
                              @{f.targetRole}
                              {f.targetModel ? ` (${f.targetModel})` : ""}
                            </span>
                            <span className="rounded bg-zinc-950 px-1 py-0.5 text-zinc-300">
                              {f.artifactKey} v{f.artifactVersion}
                              {f.resolvedInVer ? ` → v${f.resolvedInVer}` : ""}
                            </span>
                          </div>
                        </div>

                        <div className="flex shrink-0 flex-wrap items-center gap-1">
                          <span
                            className={`rounded border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${statusPillClass(
                              f.status
                            )}`}
                          >
                            {f.status}
                          </span>
                          {f.humanVerdict && (
                            <span
                              className={`rounded border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold ${statusPillClass(
                                f.humanVerdict
                              )}`}
                            >
                              {f.humanVerdict}
                            </span>
                          )}
                        </div>
                      </div>

                      <RichText
                        content={f.critiqueMd}
                        onCitationClick={onCitationClick}
                        compact
                      />

                      {f.evidenceKeys && f.evidenceKeys.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1">
                          {f.evidenceKeys.map((ek, i) => (
                            <button
                              key={i}
                              type="button"
                              onClick={() => onCitationClick(ek)}
                              className="inline-flex items-center gap-1 rounded border border-cyan-500/40 bg-cyan-500/10 px-1.5 py-0.5 font-mono text-[10px] text-cyan-300 hover:border-cyan-400 hover:bg-cyan-500/20"
                            >
                              <FileSearch className="h-2.5 w-2.5" />
                              <span>[{formatEvTag(ek)}]</span>
                            </button>
                          ))}
                        </div>
                      )}

                      {f.resolutionNote && (
                        <div className="rounded border border-zinc-800 bg-zinc-950/70 px-2 py-1 text-[11px] text-zinc-300">
                          <span className="font-semibold text-zinc-400">Note: </span>
                          {f.resolutionNote}
                        </div>
                      )}

                      {/* Option A / B Picker for JUDGMENT_CALL */}
                      {isJudgment && (
                        <div className="grid grid-cols-1 gap-1.5 pt-1 sm:grid-cols-2">
                          <button
                            type="button"
                            disabled={busyKey !== null}
                            onClick={() =>
                              void triggerDecision(`${f.id}-optA`, {
                                decisionKind: "JUDGMENT_PICK",
                                findingId: f.id,
                                chosenOption: "A",
                              })
                            }
                            className={`flex items-center justify-between gap-2 rounded border px-2.5 py-1.5 text-left text-[11px] transition-colors ${
                              pickedOption === "A"
                                ? "border-violet-400 bg-violet-500/25 text-violet-100"
                                : "border-zinc-700 bg-zinc-950 text-zinc-200 hover:border-violet-500/50 hover:bg-violet-500/10"
                            }`}
                          >
                            <span className="min-w-0 truncate">
                              <strong className="font-mono text-violet-300">Option A: </strong>
                              {f.optionALabel || "Approve Option A"}
                            </span>
                            {busyKey === `${f.id}-optA` && (
                              <Loader2 className="h-3 w-3 shrink-0 animate-spin" />
                            )}
                          </button>

                          <button
                            type="button"
                            disabled={busyKey !== null}
                            onClick={() =>
                              void triggerDecision(`${f.id}-optB`, {
                                decisionKind: "JUDGMENT_PICK",
                                findingId: f.id,
                                chosenOption: "B",
                              })
                            }
                            className={`flex items-center justify-between gap-2 rounded border px-2.5 py-1.5 text-left text-[11px] transition-colors ${
                              pickedOption === "B"
                                ? "border-violet-400 bg-violet-500/25 text-violet-100"
                                : "border-zinc-700 bg-zinc-950 text-zinc-200 hover:border-violet-500/50 hover:bg-violet-500/10"
                            }`}
                          >
                            <span className="min-w-0 truncate">
                              <strong className="font-mono text-violet-300">Option B: </strong>
                              {f.optionBLabel || "Approve Option B"}
                            </span>
                            {busyKey === `${f.id}-optB` && (
                              <Loader2 className="h-3 w-3 shrink-0 animate-spin" />
                            )}
                          </button>
                        </div>
                      )}

                      {/* Accept / Dismiss ROI Verdict Bar */}
                      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-zinc-800/80 pt-2">
                        <button
                          type="button"
                          onClick={() =>
                            setNoteOpenId(noteOpenId === f.id ? null : f.id)
                          }
                          className="text-[10.5px] text-zinc-400 hover:text-zinc-200"
                        >
                          {noteOpenId === f.id ? "Hide note" : "+ Add verdict note"}
                        </button>

                        <div className="flex items-center gap-1.5">
                          <button
                            type="button"
                            disabled={busyKey !== null}
                            onClick={() =>
                              void triggerDecision(`${f.id}-accept`, {
                                decisionKind: "FINDING_VERDICT",
                                findingId: f.id,
                                humanVerdict: "ACCEPTED",
                              })
                            }
                            className={`inline-flex items-center gap-1 rounded border px-2 py-1 text-[11px] font-semibold transition-colors ${
                              f.humanVerdict === "ACCEPTED"
                                ? "border-emerald-400 bg-emerald-500/25 text-emerald-200"
                                : "border-emerald-500/40 bg-emerald-500/10 text-emerald-300 hover:bg-emerald-500/20"
                            }`}
                          >
                            {busyKey === `${f.id}-accept` ? (
                              <Loader2 className="h-3 w-3 animate-spin" />
                            ) : (
                              <Check className="h-3 w-3" />
                            )}
                            <span>Accept</span>
                          </button>

                          <button
                            type="button"
                            disabled={busyKey !== null}
                            onClick={() =>
                              void triggerDecision(`${f.id}-dismiss`, {
                                decisionKind: "FINDING_VERDICT",
                                findingId: f.id,
                                humanVerdict: "DISMISSED",
                              })
                            }
                            className={`inline-flex items-center gap-1 rounded border px-2 py-1 text-[11px] font-semibold transition-colors ${
                              f.humanVerdict === "DISMISSED"
                                ? "border-zinc-400 bg-zinc-700 text-zinc-100"
                                : "border-zinc-700 bg-zinc-900 text-zinc-300 hover:bg-zinc-800"
                            }`}
                          >
                            {busyKey === `${f.id}-dismiss` ? (
                              <Loader2 className="h-3 w-3 animate-spin" />
                            ) : (
                              <X className="h-3 w-3" />
                            )}
                            <span>Dismiss</span>
                          </button>
                        </div>
                      </div>

                      {noteOpenId === f.id && (
                        <input
                          type="text"
                          value={notesByFinding[f.id] ?? ""}
                          onChange={(e) =>
                            setNotesByFinding((prev) => ({
                              ...prev,
                              [f.id]: e.target.value,
                            }))
                          }
                          placeholder="Optional rationale for Accept / Dismiss / Option choice..."
                          className="w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 text-xs text-zinc-100 placeholder:text-zinc-500 focus:border-sky-500 focus:outline-none"
                        />
                      )}
                    </div>
                  );
                })}
              </div>
            );
          })
        )}
      </div>
    </div>
  );
};
