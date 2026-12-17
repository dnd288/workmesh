import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  AtSign,
  Bot,
  Cpu,
  FastForward,
  Layers,
  Loader2,
  MessageSquareText,
  Play,
  RotateCcw,
  Send,
  Sparkles,
  Square,
  Terminal,
  User,
} from "lucide-react";
import { formatTimeShort, statusPillClass } from "../lib/format";
import type {
  Actor,
  ExecutionAttempt,
  MessageKind,
  Playbook,
  Room,
  RoomMessage,
  Run,
  StageExecution,
  StreamingDeltaEntry,
} from "../types";
import { RichText } from "./RichText";
import { WorkerCard } from "./WorkerCard";

interface RoomFeedProps {
  room: Room;
  playbook?: Playbook;
  actors: Actor[];
  messages: RoomMessage[];
  executions: StageExecution[];
  attempts: ExecutionAttempt[];
  runs: Run[];
  streamingDeltas: Record<string, StreamingDeltaEntry>;
  onCitationClick: (evKey: string) => void;
  onSendMessage: (text: string) => Promise<void>;
  onRunAction: (
    action: "start" | "resume" | "finish-early" | "cancel",
    runId?: string
  ) => Promise<void>;
  onInspectExecution?: (stageExecId: string) => void;
  composerPrefill?: { text: string; nonce: number } | null;
}

type EffectiveMsgKind =
  | "human"
  | "steer"
  | "lead"
  | "pm"
  | "worker_report"
  | "gate_result"
  | "system";

function classifyMessage(
  m: RoomMessage,
  stageExec?: StageExecution,
  slug?: string,
  actorKind?: string
): EffectiveMsgKind {
  const rawKind: MessageKind | undefined = m.messageKind;
  if (
    rawKind === "human" ||
    rawKind === "steer" ||
    rawKind === "lead" ||
    rawKind === "pm" ||
    rawKind === "worker_report" ||
    rawKind === "gate_result" ||
    rawKind === "system"
  ) {
    return rawKind;
  }
  if (m.createdVia === "human_ui" || actorKind === "human" || slug === "you") {
    return m.authorBadge === "STEER" ? "steer" : "human";
  }
  if (slug === "pm" || (m.authorBadge?.toLowerCase().startsWith("pm ") ?? false)) {
    return "pm";
  }
  if (stageExec?.stageKind === "supervisor") {
    return "lead";
  }
  if (
    stageExec?.stageKind === "supervisor_gate" ||
    stageExec?.stageKind === "command_gate" ||
    stageExec?.stageKind === "decision_gate"
  ) {
    return "gate_result";
  }
  if (
    stageExec?.stageKind === "supervisor_delegate" ||
    stageExec?.stageKind === "parallel" ||
    stageExec?.stageKind === "sequential" ||
    stageExec?.stageKind === "review_loop"
  ) {
    return "worker_report";
  }
  return "system";
}

interface MentionOption {
  slug: string;
  mention: string;
  label: string;
  profile?: string;
  kind: string;
}

function actorAvatarStyle(
  kind?: string,
  slug?: string,
  effKind?: EffectiveMsgKind
): {
  ring: string;
  bg: string;
  text: string;
  icon: "human" | "system" | "agent" | "pm" | "lead";
} {
  if (effKind === "steer") {
    return {
      ring: "border-amber-500/50",
      bg: "bg-amber-500/15",
      text: "text-amber-300",
      icon: "human",
    };
  }
  if (kind === "human" || slug === "you" || effKind === "human") {
    return {
      ring: "border-emerald-500/40",
      bg: "bg-emerald-500/15",
      text: "text-emerald-300",
      icon: "human",
    };
  }
  if (effKind === "lead" || slug === "lead") {
    return {
      ring: "border-indigo-500/50",
      bg: "bg-indigo-500/15",
      text: "text-indigo-300",
      icon: "lead",
    };
  }
  if (effKind === "pm" || slug === "pm") {
    return {
      ring: "border-teal-500/50",
      bg: "bg-teal-500/15",
      text: "text-teal-300",
      icon: "pm",
    };
  }
  if (
    kind === "system" ||
    effKind === "gate_result" ||
    slug === "jev" ||
    slug === "gemini_decision" ||
    !!slug?.startsWith("system1") ||
    slug === "cmd"
  ) {
    return {
      ring: "border-violet-500/40",
      bg: "bg-violet-500/15",
      text: "text-violet-300",
      icon: "system",
    };
  }
  return {
    ring: "border-sky-500/40",
    bg: "bg-sky-500/15",
    text: "text-sky-300",
    icon: "agent",
  };
}

interface TrayEntry {
  key: string;
  stageExec?: StageExecution;
  message?: RoomMessage;
  actorSlug?: string;
  actorName?: string;
}

type ThreadBlock =
  | { kind: "message"; key: string; message: RoomMessage; effKind: EffectiveMsgKind }
  | { kind: "tray"; key: string; parentStageExecId?: string; groupTitle: string; items: TrayEntry[] };

export const RoomFeed: React.FC<RoomFeedProps> = ({
  room,
  playbook,
  actors,
  messages,
  executions,
  attempts,
  runs,
  streamingDeltas,
  onCitationClick,
  onSendMessage,
  onRunAction,
  onInspectExecution,
  composerPrefill,
}) => {
  const [draft, setDraft] = useState("");
  const [sending, setSending] = useState(false);
  const [actionBusy, setActionBusy] = useState<string | null>(null);
  const [feedError, setFeedError] = useState<string | null>(null);
  const [viewMode, setViewMode] = useState<"thread" | "all">("thread");
  const [nowMs, setNowMs] = useState<number>(() => Date.now());

  // @mention autocomplete state
  const [mentionQuery, setMentionQuery] = useState<string | null>(null);
  const [mentionStartIdx, setMentionStartIdx] = useState<number>(-1);
  const [activeSuggestionIdx, setActiveSuggestionIdx] = useState(0);

  const feedEndRef = useRef<HTMLDivElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  const latestRun = runs[runs.length - 1];
  const runningRun =
    runs.find((r) => r.status === "RUNNING" || r.status === "FINISHING_EARLY") ?? latestRun;

  const execById = useMemo(() => {
    const m = new Map<string, StageExecution>();
    for (const ex of executions) m.set(ex.id, ex);
    return m;
  }, [executions]);

  const actorById = useMemo(() => {
    const m = new Map<string, Actor>();
    for (const a of actors) m.set(a.id, a);
    return m;
  }, [actors]);

  const mentionOptions = useMemo<MentionOption[]>(() => {
    const seen = new Set<string>();
    const opts: MentionOption[] = [
      {
        slug: "pm",
        mention: "@pm",
        label: "PM Orchestrator (ask status or add constraint — no DAG restart)",
        profile: "pm",
        kind: "agent",
      },
    ];
    seen.add("pm");

    if (playbook?.roles) {
      for (const [roleKey, role] of Object.entries(playbook.roles)) {
        const cleanSlug = (role.mention || `@${roleKey}`).replace(/^@/, "");
        if (!seen.has(cleanSlug)) {
          seen.add(cleanSlug);
          opts.push({
            slug: cleanSlug,
            mention: `@${cleanSlug}`,
            label: role.label || roleKey,
            profile: role.profile,
            kind: "agent",
          });
        }
      }
    }

    for (const a of actors) {
      const cleanSlug = a.slug.replace(/^@/, "");
      if (a.kind === "agent" && !seen.has(cleanSlug)) {
        seen.add(cleanSlug);
        opts.push({
          slug: cleanSlug,
          mention: `@${cleanSlug}`,
          label: a.displayName,
          profile: a.runtimeProfileId,
          kind: a.kind,
        });
      }
    }
    return opts;
  }, [playbook, actors]);

  const filteredMentions = useMemo(() => {
    if (mentionQuery === null) return [];
    const q = mentionQuery.toLowerCase();
    return mentionOptions.filter(
      (o) =>
        o.slug.toLowerCase().includes(q) ||
        o.label.toLowerCase().includes(q) ||
        (o.profile ?? "").toLowerCase().includes(q)
    );
  }, [mentionOptions, mentionQuery]);

  const latestAttemptByStageExec = useMemo(() => {
    const m = new Map<string, ExecutionAttempt>();
    for (const a of attempts) {
      const prev = m.get(a.stageExecId);
      if (!prev || a.attemptNumber >= prev.attemptNumber) {
        m.set(a.stageExecId, a);
      }
    }
    return m;
  }, [attempts]);

  const activeSupervisorExec = useMemo(() => {
    const scopeRunId = runningRun?.id ?? latestRun?.id;
    return executions.find(
      (ex) =>
        (!scopeRunId || ex.runId === scopeRunId) &&
        ex.stageKind === "supervisor" &&
        ex.status === "RUNNING"
    );
  }, [executions, runningRun?.id, latestRun?.id]);

  const hasRunningExecution = useMemo(
    () =>
      executions.some((ex) => ex.status === "RUNNING") ||
      Object.keys(streamingDeltas).length > 0,
    [executions, streamingDeltas]
  );

  useEffect(() => {
    if (!hasRunningExecution) return;
    setNowMs(Date.now());
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [hasRunningExecution]);

  const deltaByStageExecId = useMemo(() => {
    const m = new Map<string, StreamingDeltaEntry>();
    for (const d of Object.values(streamingDeltas)) {
      if (d.stageExecId && d.text.trim().length > 0) {
        m.set(d.stageExecId, d);
      }
    }
    return m;
  }, [streamingDeltas]);

  const deltaList = useMemo(
    () =>
      Object.values(streamingDeltas)
        .filter((d) => d.text.trim().length > 0)
        .sort((a, b) => a.updatedAt - b.updatedAt),
    [streamingDeltas]
  );

  const { threadBlocks, unconsumedDeltas } = useMemo(() => {
    const blocks: ThreadBlock[] = [];
    const shownExecIds = new Set<string>();
    const consumedDeltas = new Set<string>();

    const appendTrayItem = (
      trayKey: string,
      parentStageExecId: string | undefined,
      groupTitle: string,
      entry: TrayEntry
    ) => {
      const last = blocks[blocks.length - 1];
      if (last && last.kind === "tray" && last.key === trayKey) {
        last.items.push(entry);
        return;
      }
      blocks.push({
        kind: "tray",
        key: trayKey,
        parentStageExecId,
        groupTitle,
        items: [entry],
      });
    };

    for (const m of messages) {
      const actor = actorById.get(m.actorId);
      const slug = m.actorSlug || actor?.slug || m.actorId;
      const actorKind = m.actorKind || actor?.kind || "agent";
      const name = m.actorName || actor?.displayName || slug;
      const stageExec = m.stageExecId ? execById.get(m.stageExecId) : undefined;
      const effKind = classifyMessage(m, stageExec, slug, actorKind);

      if (effKind === "worker_report" || effKind === "gate_result") {
        if (stageExec) shownExecIds.add(stageExec.id);
        const parentId = m.parentStageExecId || stageExec?.parentStageExecId;
        const trayKey = parentId
          ? `sup:${parentId}`
          : stageExec
          ? `stage:${stageExec.runId}:${stageExec.stageId}:${stageExec.outerLoopIndex}:${stageExec.innerLoopIndex}`
          : `msg:${m.id}`;
        const groupTitle = parentId
          ? "Delegated Worker Tasks"
          : stageExec?.stageKind === "parallel"
          ? `Parallel Workers (${stageExec.stageId})`
          : effKind === "gate_result"
          ? "Verification Gate"
          : `Worker Output (${stageExec?.stageId ?? slug})`;

        const delta = stageExec ? deltaByStageExecId.get(stageExec.id) : undefined;
        if (delta) consumedDeltas.add(delta.key);

        appendTrayItem(trayKey, parentId, groupTitle, {
          key: `m-${m.id}`,
          stageExec,
          message: m,
          actorSlug: slug,
          actorName: name,
        });
        continue;
      }

      blocks.push({
        kind: "message",
        key: `m-${m.id}`,
        message: m,
        effKind,
      });
    }

    const activeRunScopeId = runningRun?.id ?? latestRun?.id;
    for (const ex of executions) {
      if (activeRunScopeId && ex.runId !== activeRunScopeId) continue;
      if (ex.status !== "RUNNING") continue;
      if (ex.stageKind === "supervisor" || ex.stageKind === "hitl_gate") continue;
      if (shownExecIds.has(ex.id)) continue;

      shownExecIds.add(ex.id);
      const actor = ex.actorId ? actorById.get(ex.actorId) : undefined;
      const slug =
        ex.roleId ||
        actor?.slug ||
        (ex.stageKind === "supervisor_gate" || ex.stageKind === "command_gate"
          ? "cmd"
          : ex.stageKind === "decision_gate"
          ? "jev"
          : "worker");
      const name =
        actor?.displayName ||
        (ex.roleId ? playbook?.roles[ex.roleId]?.label : undefined);
      const delta = deltaByStageExecId.get(ex.id);
      if (delta) consumedDeltas.add(delta.key);

      const parentId = ex.parentStageExecId;
      const trayKey = parentId
        ? `sup:${parentId}`
        : `stage:${ex.runId}:${ex.stageId}:${ex.outerLoopIndex}:${ex.innerLoopIndex}`;
      const groupTitle = parentId
        ? "Delegated Worker Tasks"
        : ex.stageKind === "parallel"
        ? `Parallel Workers (${ex.stageId})`
        : `Running (${ex.stageId})`;

      appendTrayItem(trayKey, parentId, groupTitle, {
        key: `ex-${ex.id}`,
        stageExec: ex,
        actorSlug: slug,
        actorName: name,
      });
    }

    const remainingDeltas = deltaList.filter((d) => !consumedDeltas.has(d.key));
    return { threadBlocks: blocks, unconsumedDeltas: remainingDeltas };
  }, [
    messages,
    actorById,
    execById,
    deltaByStageExecId,
    executions,
    runningRun?.id,
    latestRun?.id,
    playbook,
    deltaList,
  ]);

  useEffect(() => {
    feedEndRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [messages.length, deltaList.length, room.id]);

  useEffect(() => {
    if (composerPrefill && composerPrefill.nonce > 0) {
      setDraft((prev) => {
        if (!prev.trim()) return composerPrefill.text;
        return prev;
      });
      textareaRef.current?.focus();
    }
  }, [composerPrefill]);

  const detectMentionTrigger = (value: string, caret: number) => {
    const upToCaret = value.slice(0, caret);
    const match = upToCaret.match(/(^|\s)@([a-z0-9_-]*)$/i);
    if (match) {
      const q = match[2] ?? "";
      const atIdx = caret - q.length - 1;
      setMentionQuery(q);
      setMentionStartIdx(atIdx);
      setActiveSuggestionIdx(0);
    } else {
      setMentionQuery(null);
      setMentionStartIdx(-1);
    }
  };

  const insertMention = (opt: MentionOption) => {
    const el = textareaRef.current;
    if (mentionStartIdx >= 0 && el) {
      const caret = el.selectionStart ?? draft.length;
      const before = draft.slice(0, mentionStartIdx);
      const after = draft.slice(caret);
      const inserted = `${opt.mention} `;
      const next = before + inserted + after;
      setDraft(next);
      setMentionQuery(null);
      setMentionStartIdx(-1);
      requestAnimationFrame(() => {
        el.focus();
        const pos = before.length + inserted.length;
        el.setSelectionRange(pos, pos);
      });
    } else {
      setDraft((prev) => (prev ? `${prev.trimEnd()} ${opt.mention} ` : `${opt.mention} `));
      setMentionQuery(null);
      textareaRef.current?.focus();
    }
  };

  const handleSubmitMessage = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const trimmed = draft.trim();
    if (!trimmed || sending) return;
    setSending(true);
    setFeedError(null);
    try {
      await onSendMessage(trimmed);
      setDraft("");
      setMentionQuery(null);
    } catch (err) {
      setFeedError(err instanceof Error ? err.message : "Failed to post message");
    } finally {
      setSending(false);
    }
  };

  const handleRunBtn = async (action: "start" | "resume" | "finish-early" | "cancel") => {
    if (actionBusy) return;
    setActionBusy(action);
    setFeedError(null);
    try {
      await onRunAction(action, runningRun?.id);
    } catch (err) {
      setFeedError(err instanceof Error ? err.message : `Failed to ${action} run`);
    } finally {
      setActionBusy(null);
    }
  };

  const isRunning = runningRun?.status === "RUNNING";
  const isFinishing = runningRun?.status === "FINISHING_EARLY";
  const canResume =
    !!runningRun &&
    (runningRun.status === "INTERRUPTED" ||
      runningRun.status === "FAILED" ||
      runningRun.status === "WAITING_HITL");

  return (
    <div className="flex min-h-0 flex-1 flex-col bg-zinc-950/60">
      {/* Run Control Strip */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-zinc-800/80 bg-zinc-900/40 px-3 py-1.5">
        <div className="flex items-center gap-2 text-xs">
          <span className="font-semibold text-zinc-300">Room Stream</span>
          <div
            className="inline-flex rounded border border-zinc-800 bg-zinc-950 p-0.5 text-[10px]"
            role="group"
            aria-label="Room stream view mode"
          >
            <button
              type="button"
              onClick={() => setViewMode("thread")}
              className={`inline-flex items-center gap-1 rounded px-2 py-0.5 font-medium transition-colors ${
                viewMode === "thread"
                  ? "bg-indigo-500/20 text-indigo-200"
                  : "text-zinc-400 hover:text-zinc-200"
              }`}
            >
              <MessageSquareText className="h-3 w-3" />
              <span>Thread</span>
            </button>
            <button
              type="button"
              onClick={() => setViewMode("all")}
              className={`inline-flex items-center gap-1 rounded px-2 py-0.5 font-medium transition-colors ${
                viewMode === "all"
                  ? "bg-sky-500/20 text-sky-200"
                  : "text-zinc-400 hover:text-zinc-200"
              }`}
            >
              <Layers className="h-3 w-3" />
              <span>All Logs</span>
            </button>
          </div>
          <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
            {messages.length} msgs
          </span>
          {runningRun && (
            <span
              className={`rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold ${statusPillClass(
                runningRun.status
              )}`}
            >
              {runningRun.status}
              {runningRun.currentStageId ? ` @ ${runningRun.currentStageId}` : ""}
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5">
          {isRunning && (
            <button
              type="button"
              disabled={actionBusy !== null}
              onClick={() => void handleRunBtn("finish-early")}
              className="inline-flex items-center gap-1 rounded border border-amber-500/40 bg-amber-500/15 px-2 py-1 text-[11px] font-semibold text-amber-300 hover:bg-amber-500/25 disabled:opacity-50"
              title="Signal agents to flush current output via workmesh step and finish gracefully"
            >
              {actionBusy === "finish-early" ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : (
                <FastForward className="h-3 w-3" />
              )}
              <span>Finish Early</span>
            </button>
          )}

          {(isRunning || isFinishing) && (
            <button
              type="button"
              disabled={actionBusy !== null}
              onClick={() => void handleRunBtn("cancel")}
              className="inline-flex items-center gap-1 rounded border border-rose-500/40 bg-rose-500/15 px-2 py-1 text-[11px] font-semibold text-rose-300 hover:bg-rose-500/25 disabled:opacity-50"
            >
              {actionBusy === "cancel" ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : (
                <Square className="h-3 w-3" />
              )}
              <span>Cancel</span>
            </button>
          )}

          {canResume && (
            <button
              type="button"
              disabled={actionBusy !== null}
              onClick={() => void handleRunBtn("resume")}
              className="inline-flex items-center gap-1 rounded border border-sky-500/40 bg-sky-500/15 px-2 py-1 text-[11px] font-semibold text-sky-300 hover:bg-sky-500/25 disabled:opacity-50"
              title="Resume from durable SQLite resume_cursor_json"
            >
              {actionBusy === "resume" ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : (
                <RotateCcw className="h-3 w-3" />
              )}
              <span>Resume</span>
            </button>
          )}

          {!isRunning && !isFinishing && (
            <button
              type="button"
              disabled={actionBusy !== null}
              onClick={() => void handleRunBtn("start")}
              className="inline-flex items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-1 text-[11px] font-semibold text-emerald-300 hover:bg-emerald-500/25 disabled:opacity-50"
            >
              {actionBusy === "start" ? (
                <Loader2 className="h-3 w-3 animate-spin" />
              ) : (
                <Play className="h-3 w-3" />
              )}
              <span>Start Run</span>
            </button>
          )}
        </div>
      </div>

      {/* Scrollable Feed */}
      <div className="flex-1 space-y-2.5 overflow-y-auto p-3">
        {(() => {
          const renderMessageArticle = (m: RoomMessage, forcedEffKind?: EffectiveMsgKind) => {
            const actor = actorById.get(m.actorId);
            const slug = m.actorSlug || actor?.slug || m.actorId;
            const kind = m.actorKind || actor?.kind || "agent";
            const name = m.actorName || actor?.displayName || slug;
            const stageExec = m.stageExecId ? execById.get(m.stageExecId) : undefined;
            const effKind = forcedEffKind ?? classifyMessage(m, stageExec, slug, kind);
            const style = actorAvatarStyle(kind, slug, effKind);
            const missingCites = stageExec?.missingCites ?? [];
            const isPM = effKind === "pm";
            const isLead = effKind === "lead";
            const isSteer = effKind === "steer";

            return (
              <article
                key={m.id}
                className={`rounded-md border p-3 transition-colors ${
                  isSteer
                    ? "border-amber-500/45 bg-amber-950/20 hover:border-amber-400/60"
                    : isLead
                    ? "border-indigo-500/45 bg-indigo-950/25 hover:border-indigo-400/60"
                    : isPM
                    ? "border-teal-500/40 bg-teal-950/20 hover:border-teal-400/60"
                    : "border-zinc-800/80 bg-zinc-900/50 hover:border-zinc-700/80"
                }`}
              >
                <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span
                      className={`inline-flex h-6 w-6 items-center justify-center rounded border ${style.ring} ${style.bg} ${style.text}`}
                    >
                      {style.icon === "human" && <User className="h-3.5 w-3.5" />}
                      {style.icon === "lead" && <Sparkles className="h-3.5 w-3.5" />}
                      {style.icon === "system" &&
                        (slug === "cmd" ? (
                          <Terminal className="h-3.5 w-3.5" />
                        ) : (
                          <Cpu className="h-3.5 w-3.5" />
                        ))}
                      {(style.icon === "agent" || style.icon === "pm") && (
                        <Bot className="h-3.5 w-3.5" />
                      )}
                    </span>

                    <span className={`font-mono text-xs font-bold ${style.text}`}>
                      @{slug.replace(/^@/, "")}
                    </span>
                    <span className="text-xs font-medium text-zinc-300">{name}</span>

                    {isLead && (
                      <span className="rounded border border-indigo-500/40 bg-indigo-500/20 px-1.5 py-0.5 font-mono text-[9.5px] font-semibold text-indigo-200">
                        LEAD
                      </span>
                    )}

                    {isSteer && (
                      <span className="rounded border border-amber-500/45 bg-amber-500/20 px-1.5 py-0.5 font-mono text-[9.5px] font-semibold text-amber-200">
                        STEER
                      </span>
                    )}

                    {m.authorBadge && !isSteer && (
                      <span
                        className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${
                          m.authorBadge.toLowerCase().includes("fallback")
                            ? "border-amber-500/40 bg-amber-500/15 text-amber-300"
                            : isPM
                              ? "border-teal-500/40 bg-teal-500/15 text-teal-200"
                              : isLead
                                ? "border-indigo-500/40 bg-indigo-500/15 text-indigo-200"
                                : "border-zinc-700 bg-zinc-950 text-zinc-300"
                        }`}
                      >
                        {m.authorBadge}
                      </span>
                    )}

                    {stageExec && (
                      <span className="rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                        {stageExec.stageId}
                        {(stageExec.outerLoopIndex > 0 || stageExec.innerLoopIndex > 0) &&
                          ` (L${stageExec.outerLoopIndex}.${stageExec.innerLoopIndex})`}
                      </span>
                    )}
                  </div>

                  <div className="flex items-center gap-1.5 text-[10px] text-zinc-500">
                    <span className="rounded bg-zinc-950 px-1.5 py-0.5 font-mono">
                      {m.createdVia}
                    </span>
                    <span className="font-mono">{formatTimeShort(m.createdAt)}</span>
                  </div>
                </div>

                <div className="pl-7">
                  <RichText
                    content={m.summaryMd}
                    onCitationClick={onCitationClick}
                    missingCites={missingCites}
                  />

                  {m.mentions && m.mentions.length > 0 && (
                    <div className="mt-2 flex flex-wrap items-center gap-1">
                      <span className="text-[10px] text-zinc-500">Targets:</span>
                      {m.mentions.map((tag, i) => (
                        <span
                          key={i}
                          className="rounded border border-sky-500/30 bg-sky-500/10 px-1.5 py-0.5 font-mono text-[10px] text-sky-300"
                        >
                          {tag.startsWith("@") ? tag : `@${tag}`}
                        </span>
                      ))}
                    </div>
                  )}

                  {missingCites.length > 0 && (
                    <div className="mt-2 flex flex-wrap items-center gap-1.5 rounded border border-rose-500/40 bg-rose-500/10 px-2.5 py-1.5 text-[11px] text-rose-300">
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                      <span className="font-semibold">Missing-cite warning:</span>
                      {missingCites.map((mc, i) => (
                        <code
                          key={i}
                          className="rounded bg-rose-950/80 px-1.5 py-0.5 font-mono text-[10px] text-rose-200"
                        >
                          [{mc}]
                        </code>
                      ))}
                    </div>
                  )}
                </div>
              </article>
            );
          };

          const renderStreamingDelta = (d: StreamingDeltaEntry) => {
            const se = d.stageExecId ? execById.get(d.stageExecId) : undefined;
            const isLeadStream = se?.stageKind === "supervisor" || d.actorSlug === "lead";
            return (
              <div
                key={d.key}
                className={`rounded-md border p-3 ${
                  isLeadStream
                    ? "border-indigo-500/45 bg-indigo-950/20 shadow-[0_0_15px_rgba(99,102,241,0.1)]"
                    : "border-sky-500/40 bg-sky-950/20 shadow-[0_0_15px_rgba(14,165,233,0.08)]"
                }`}
              >
                <div className="mb-1.5 flex items-center justify-between">
                  <div className="flex items-center gap-2">
                    <span className="relative flex h-2 w-2">
                      <span
                        className={`absolute inline-flex h-full w-full animate-ping rounded-full opacity-75 ${
                          isLeadStream ? "bg-indigo-400" : "bg-sky-400"
                        }`}
                      />
                      <span
                        className={`relative inline-flex h-2 w-2 rounded-full ${
                          isLeadStream ? "bg-indigo-500" : "bg-sky-500"
                        }`}
                      />
                    </span>
                    <span
                      className={`font-mono text-xs font-bold ${
                        isLeadStream ? "text-indigo-300" : "text-sky-300"
                      }`}
                    >
                      @{d.actorSlug.replace(/^@/, "")}
                    </span>
                    {isLeadStream && (
                      <span className="rounded border border-indigo-500/40 bg-indigo-500/20 px-1.5 py-0.5 font-mono text-[9.5px] font-semibold text-indigo-200">
                        LEAD
                      </span>
                    )}
                    {(d.modelName || d.profileId) && (
                      <span className="rounded border border-sky-500/30 bg-sky-500/10 px-1.5 py-0.5 font-mono text-[10px] text-sky-200">
                        {d.modelName || d.profileId}
                      </span>
                    )}
                    <span
                      className={`font-mono text-[10px] uppercase tracking-wider ${
                        isLeadStream ? "text-indigo-300" : "text-sky-400"
                      }`}
                    >
                      streaming
                    </span>
                  </div>
                </div>
                <pre className="max-h-48 overflow-y-auto whitespace-pre-wrap break-words pl-4 font-mono text-[11.5px] leading-relaxed text-zinc-200">
                  {d.text}
                </pre>
              </div>
            );
          };

          if (viewMode === "all") {
            return (
              <>
                {messages.length === 0 && deltaList.length === 0 ? (
                  <div className="flex h-full flex-col items-center justify-center py-12 text-center">
                    <Bot className="mb-2 h-8 w-8 text-zinc-700" />
                    <p className="text-xs font-medium text-zinc-400">
                      No room messages yet for <span className="font-mono text-zinc-200">{room.title}</span>
                    </p>
                    <p className="mt-1 max-w-sm text-[11px] text-zinc-500">
                      Start a DAG run or tag an agent role with <span className="font-mono text-sky-400">@mention</span> below.
                    </p>
                  </div>
                ) : (
                  messages.map((m) => renderMessageArticle(m))
                )}
                {deltaList.map((d) => renderStreamingDelta(d))}
              </>
            );
          }

          if (threadBlocks.length === 0 && unconsumedDeltas.length === 0) {
            return (
              <div className="flex h-full flex-col items-center justify-center py-12 text-center">
                <Bot className="mb-2 h-8 w-8 text-zinc-700" />
                <p className="text-xs font-medium text-zinc-400">
                  No thread activity yet for <span className="font-mono text-zinc-200">{room.title}</span>
                </p>
                <p className="mt-1 max-w-sm text-[11px] text-zinc-500">
                  Start a DAG run to follow Lead & Main Thread updates with collapsible Worker Cards.
                </p>
              </div>
            );
          }

          return (
            <>
              {threadBlocks.map((block) => {
                if (block.kind === "message") {
                  return renderMessageArticle(block.message, block.effKind);
                }
                const gridCls =
                  block.items.length > 1
                    ? "grid grid-cols-1 gap-2 md:grid-cols-2"
                    : "space-y-2";
                return (
                  <div
                    key={block.key}
                    className={`ml-3 space-y-1.5 border-l-2 pl-3 ${
                      block.parentStageExecId
                        ? "border-indigo-500/45"
                        : "border-zinc-700/70"
                    }`}
                  >
                    <div className="flex items-center gap-2 text-[10px] font-semibold uppercase tracking-wider text-zinc-400">
                      <span>{block.groupTitle}</span>
                      <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[9.5px] text-zinc-300">
                        {block.items.length}
                      </span>
                    </div>
                    <div className={gridCls}>
                      {block.items.map((item) => {
                        const se = item.stageExec;
                        const delta = se ? deltaByStageExecId.get(se.id) : undefined;
                        const latestAtt = se
                          ? latestAttemptByStageExec.get(se.id)
                          : undefined;
                        return (
                          <WorkerCard
                            key={item.key}
                            stageExec={se}
                            message={item.message}
                            latestAttempt={latestAtt}
                            streamingDelta={delta}
                            nowMs={nowMs}
                            onCitationClick={onCitationClick}
                            onInspect={onInspectExecution}
                            actorSlug={item.actorSlug}
                            actorName={item.actorName}
                          />
                        );
                      })}
                    </div>
                  </div>
                );
              })}
              {unconsumedDeltas.map((d) => renderStreamingDelta(d))}
            </>
          );
        })()}

        <div ref={feedEndRef} />
      </div>

      {/* @mention / Live Steer Composer */}
      <form
        onSubmit={handleSubmitMessage}
        className="relative border-t border-zinc-800 bg-zinc-900/60 p-2.5"
      >
        {feedError && (
          <div className="mb-2 rounded border border-rose-500/40 bg-rose-500/10 px-2.5 py-1.5 text-xs text-rose-300">
            {feedError}
          </div>
        )}

        {activeSupervisorExec && (
          <div className="mb-1.5 flex items-center gap-2 rounded border border-amber-500/40 bg-amber-500/10 px-2.5 py-1 text-[11px] text-amber-200">
            <Sparkles className="h-3.5 w-3.5 shrink-0 text-amber-300" />
            <span>
              <strong>Live Steer active:</strong> sending a plain message (without{" "}
              <code className="font-mono text-amber-100">@mention</code>) steers{" "}
              <code className="font-mono text-indigo-200">
                @{activeSupervisorExec.roleId || "lead"}
              </code>{" "}
              on its next turn without restarting the DAG.
            </span>
          </div>
        )}

        {/* Quick Role Mention Chips */}
        {mentionOptions.length > 0 && (
          <div className="mb-1.5 flex flex-wrap items-center gap-1">
            <span className="inline-flex items-center gap-1 text-[10px] text-zinc-500">
              <AtSign className="h-3 w-3" /> Tag role:
            </span>
            {mentionOptions.map((opt) => (
              <button
                key={opt.slug}
                type="button"
                onClick={() => insertMention(opt)}
                className="rounded border border-zinc-700/80 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-sky-300 transition-colors hover:border-sky-500/50 hover:bg-sky-950/40"
                title={`${opt.label}${opt.profile ? ` (${opt.profile})` : ""}`}
              >
                {opt.mention}
              </button>
            ))}
          </div>
        )}

        {/* Autocomplete Dropdown */}
        {mentionQuery !== null && filteredMentions.length > 0 && (
          <div className="absolute bottom-full left-2.5 right-2.5 z-30 mb-1 max-h-48 overflow-y-auto rounded-md border border-zinc-700 bg-zinc-900 shadow-xl">
            <div className="border-b border-zinc-800 px-2.5 py-1 text-[10px] font-semibold uppercase tracking-wider text-zinc-400">
              Mention Role (`Tab` / `Enter` to select)
            </div>
            {filteredMentions.map((opt, idx) => (
              <button
                key={opt.slug}
                type="button"
                onMouseDown={(e) => {
                  e.preventDefault();
                  insertMention(opt);
                }}
                className={`flex w-full items-center justify-between px-3 py-1.5 text-left text-xs ${
                  idx === activeSuggestionIdx
                    ? "bg-sky-500/20 text-sky-200"
                    : "text-zinc-200 hover:bg-zinc-800"
                }`}
              >
                <div className="flex items-center gap-2">
                  <span className="font-mono font-bold text-sky-300">{opt.mention}</span>
                  <span className="text-zinc-300">{opt.label}</span>
                </div>
                {opt.profile && (
                  <span className="font-mono text-[10px] text-zinc-400">{opt.profile}</span>
                )}
              </button>
            ))}
          </div>
        )}

        <div className="flex items-end gap-2">
          <textarea
            ref={textareaRef}
            rows={2}
            value={draft}
            onChange={(e) => {
              const val = e.target.value;
              setDraft(val);
              detectMentionTrigger(val, e.target.selectionStart ?? val.length);
            }}
            onKeyDown={(e) => {
              if (mentionQuery !== null && filteredMentions.length > 0) {
                if (e.key === "ArrowDown") {
                  e.preventDefault();
                  setActiveSuggestionIdx((i) => (i + 1) % filteredMentions.length);
                  return;
                }
                if (e.key === "ArrowUp") {
                  e.preventDefault();
                  setActiveSuggestionIdx(
                    (i) => (i - 1 + filteredMentions.length) % filteredMentions.length
                  );
                  return;
                }
                if (e.key === "Enter" || e.key === "Tab") {
                  const chosen = filteredMentions[activeSuggestionIdx];
                  if (chosen) {
                    e.preventDefault();
                    insertMention(chosen);
                    return;
                  }
                }
                if (e.key === "Escape") {
                  e.preventDefault();
                  setMentionQuery(null);
                  return;
                }
              }

              if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                e.preventDefault();
                void handleSubmitMessage();
              }
            }}
            placeholder={
              activeSupervisorExec
                ? "Live Steer: guide @lead directly (no @mention needed), or tag @pm / @role (Ctrl/Cmd+Enter)..."
                : "Type @pm (status/constraints, no restart) or @role (revision) (Ctrl/Cmd+Enter to send)..."
            }
            className="min-h-[54px] flex-1 resize-none rounded border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-xs text-zinc-100 placeholder:text-zinc-500 focus:border-sky-500 focus:outline-none"
          />
          <button
            type="submit"
            disabled={sending || !draft.trim()}
            className="inline-flex h-[54px] items-center gap-1.5 rounded border border-sky-500/50 bg-sky-500/20 px-3.5 text-xs font-semibold text-sky-200 transition-colors hover:bg-sky-500/30 disabled:cursor-not-allowed disabled:opacity-40"
          >
            {sending ? <Loader2 className="h-4 w-4 animate-spin" /> : <Send className="h-4 w-4" />}
            <span>Send</span>
          </button>
        </div>
      </form>
    </div>
  );
};
