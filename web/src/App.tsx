import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  ChevronDown,
  Copy,
  Database,
  GitBranch,
  KeyRound,
  Layers,
  Loader2,
  Plus,
  Radio,
  ShieldCheck,
  Sliders,
  Sparkles,
  Wrench,
  XCircle,
} from "lucide-react";
import { ArtifactDiff } from "./components/ArtifactDiff";
import { AttemptsRoiDrawer } from "./components/AttemptsRoiDrawer";
import { DagStrip } from "./components/DagStrip";
import { DebateMatrix } from "./components/DebateMatrix";
import { EvidenceContext } from "./components/EvidenceContext";
import { RoomFeed } from "./components/RoomFeed";
import { RoomTree, type IntakeLaunchRequest, type IntakeTab } from "./components/RoomTree";
import { SettingsModal, type SettingsTab } from "./components/SettingsModal";
import { api, openRoomStream } from "./lib/api";
import { copyToClipboard } from "./lib/clipboard";
import { extractHitlApprovalActions, statusPillClass } from "./lib/format";
import type {
  CreateRoomResponse,
  HealthReport,
  Playbook,
  PlaybookStage,
  Room,
  RoomDetail,
  RuntimeProfilesResponse,
  SettingsResponse,
  SharedContextSnapshot,
  StageExecution,
  StreamingDeltaEntry,
  Worker,
} from "./types";

type DrawerTab = "debate" | "artifact" | "evidence" | "attempts";

export function App() {
  const [health, setHealth] = useState<HealthReport | null>(null);
  const [runtimeProfiles, setRuntimeProfiles] = useState<RuntimeProfilesResponse | null>(null);
  const [playbooks, setPlaybooks] = useState<Playbook[]>([]);
  const [workers, setWorkers] = useState<Worker[]>([]);
  const [rooms, setRooms] = useState<Room[]>([]);
  const [roomsLoading, setRoomsLoading] = useState(false);

  const [selectedRoomId, setSelectedRoomId] = useState<string | null>(() => {
    const sp = new URLSearchParams(window.location.search);
    return sp.get("room")?.trim() || null;
  });
  const [roomDetail, setRoomDetail] = useState<RoomDetail | null>(null);
  const [roomLoading, setRoomLoading] = useState(false);
  const [roomError, setRoomError] = useState<string | null>(null);

  const [selectedRunId, setSelectedRunId] = useState<string | null>(null);
  const [selectedStageExecId, setSelectedStageExecId] = useState<string | null>(null);
  const [drawerTab, setDrawerTab] = useState<DrawerTab>("debate");
  const [highlightedEvKey, setHighlightedEvKey] = useState<string | null>(null);

  const [sseStatus, setSseStatus] = useState<"idle" | "connecting" | "open" | "error">("idle");
  const [streamingDeltas, setStreamingDeltas] = useState<Record<string, StreamingDeltaEntry>>({});

  const [toolsMenuOpen, setToolsMenuOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsTab, setSettingsTab] = useState<SettingsTab>("playbooks");
  const [launchIntake, setLaunchIntake] = useState<IntakeLaunchRequest | null>(null);
  const [copiedPath, setCopiedPath] = useState(false);
  const [copiedHomeCmd, setCopiedHomeCmd] = useState<string | null>(null);

  // Bottom HITL bar state
  const [selectedActions, setSelectedActions] = useState<string[]>([]);
  const [approveNote, setApproveNote] = useState("");
  const [approving, setApproving] = useState(false);
  const [hitlBanner, setHitlBanner] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [composerPrefill, setComposerPrefill] = useState<{ text: string; nonce: number } | null>(
    null
  );

  const refreshTimerRef = useRef<number | null>(null);

  const loadBootstrap = useCallback(async () => {
    const [hRes, rpRes, pbRes, wRes] = await Promise.allSettled([
      api.getHealth(),
      api.getRuntimeProfiles(),
      api.getPlaybooks(),
      api.getWorkers(),
    ]);
    if (hRes.status === "fulfilled") setHealth(hRes.value);
    if (rpRes.status === "fulfilled") setRuntimeProfiles(rpRes.value);
    if (pbRes.status === "fulfilled") setPlaybooks(pbRes.value.playbooks ?? []);
    if (wRes.status === "fulfilled") setWorkers(wRes.value.workers ?? []);
  }, []);

  const loadRooms = useCallback(async (selectFirstIfEmpty = false) => {
    setRoomsLoading(true);
    try {
      const res = await api.getRooms();
      const list = res.rooms ?? [];
      setRooms(list);
      if (selectFirstIfEmpty && list.length > 0) {
        setSelectedRoomId((cur) => cur ?? list[0]!.id);
      }
    } catch {
      // ignore transient error
    } finally {
      setRoomsLoading(false);
    }
  }, []);

  const loadRoomDetail = useCallback(async (roomId: string, silent = false) => {
    if (!silent) setRoomLoading(true);
    setRoomError(null);
    try {
      const detail = await api.getRoomDetail(roomId);
      setRoomDetail(detail);
      setSelectedRunId((cur) => {
        if (cur && detail.runs.some((r) => r.id === cur)) return cur;
        return detail.runs[detail.runs.length - 1]?.id ?? null;
      });
    } catch (err) {
      setRoomError(err instanceof Error ? err.message : "Failed to load room details");
    } finally {
      if (!silent) setRoomLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadBootstrap();
    void loadRooms(true);
  }, [loadBootstrap, loadRooms]);

  useEffect(() => {
    const url = new URL(window.location.href);
    if (selectedRoomId) {
      url.searchParams.set("room", selectedRoomId);
    } else {
      url.searchParams.delete("room");
    }
    window.history.replaceState({}, "", url.pathname + url.search);
  }, [selectedRoomId]);

  useEffect(() => {
    if (!selectedRoomId) {
      setRoomDetail(null);
      setSseStatus("idle");
      return;
    }
    setSelectedRunId(null);
    setSelectedStageExecId(null);
    setHighlightedEvKey(null);
    setStreamingDeltas({});
    setHitlBanner(null);
    void loadRoomDetail(selectedRoomId);
  }, [selectedRoomId, loadRoomDetail]);

  const scheduleDetailRefresh = useCallback(
    (roomId: string, alsoRefreshRooms = false) => {
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
      }
      refreshTimerRef.current = window.setTimeout(() => {
        refreshTimerRef.current = null;
        void loadRoomDetail(roomId, true);
        if (alsoRefreshRooms) {
          void loadRooms(false);
          void api.getWorkers().then((r) => setWorkers(r.workers ?? [])).catch(() => {});
        }
      }, 150);
    },
    [loadRoomDetail, loadRooms]
  );

  // SSE stream subscription per selected room
  useEffect(() => {
    if (!selectedRoomId) return;
    const activeId = selectedRoomId;

    const close = openRoomStream(
      activeId,
      (eventName, data) => {
        if (eventName === "agent.delta") {
          const delta =
            (typeof data.delta === "string" && data.delta) ||
            (typeof data.text === "string" && data.text) ||
            (typeof data.chunk === "string" && data.chunk) ||
            "";
          if (!delta) return;
          const key = String(
            data.attemptId ?? data.stageExecId ?? data.roleId ?? data.actorSlug ?? "live"
          );
          const actorSlug = String(data.actorSlug ?? data.roleId ?? "agent");
          const profileId =
            typeof data.profileId === "string" ? data.profileId : undefined;
          const modelName =
            typeof data.modelName === "string" ? data.modelName : undefined;
          const stageExecId =
            typeof data.stageExecId === "string" ? data.stageExecId : undefined;
          const attemptId =
            typeof data.attemptId === "string" ? data.attemptId : undefined;

          setStreamingDeltas((prev) => {
            const existing = prev[key];
            return {
              ...prev,
              [key]: {
                key,
                stageExecId,
                attemptId,
                actorSlug,
                profileId,
                modelName,
                text: (existing?.text ?? "") + delta,
                updatedAt: Date.now(),
              },
            };
          });
          return;
        }

        if (eventName === "stage.finished") {
          const stageExecId =
            typeof data.stageExecId === "string" ? data.stageExecId : undefined;
          if (stageExecId) {
            setStreamingDeltas((prev) => {
              const next = { ...prev };
              for (const [k, v] of Object.entries(next)) {
                if (v.stageExecId === stageExecId) delete next[k];
              }
              return next;
            });
          }
        }

        if (eventName === "context.updated") {
          const snap = data as unknown as SharedContextSnapshot;
          if (snap && snap.id) {
            setRoomDetail((prev) => {
              if (!prev || prev.room.id !== activeId) return prev;
              const prevHist = prev.sharedContextHistory ?? [];
              const nextHist = [
                snap,
                ...prevHist.filter((h) => h.id !== snap.id && h.version !== snap.version),
              ];
              return { ...prev, sharedContext: snap, sharedContextHistory: nextHist };
            });
          }
          return;
        }

        if (
          eventName === "run.completed" ||
          eventName === "run.failed" ||
          eventName === "run.waiting_hitl"
        ) {
          setStreamingDeltas({});
          scheduleDetailRefresh(activeId, true);
          return;
        }

        const isRoomTransition =
          eventName === "run.started" ||
          eventName === "stage.started" ||
          eventName === "attempt.fallback" ||
          eventName === "debate.updated";
        if (eventName === "supervisor.steered") {
          scheduleDetailRefresh(activeId, false);
          return;
        }
        scheduleDetailRefresh(activeId, isRoomTransition);
      },
      (status) => {
        setSseStatus(status);
      }
    );

    return () => {
      close();
      if (refreshTimerRef.current !== null) {
        window.clearTimeout(refreshTimerRef.current);
        refreshTimerRef.current = null;
      }
    };
  }, [selectedRoomId, scheduleDetailRefresh]);

  // Safety background refresh only when SSE is in error state while inspecting a room
  useEffect(() => {
    if (!selectedRoomId || sseStatus !== "error") return;
    const id = window.setInterval(() => {
      void loadRoomDetail(selectedRoomId, true);
      void loadRooms(false);
    }, 8000);
    return () => window.clearInterval(id);
  }, [selectedRoomId, sseStatus, loadRoomDetail, loadRooms]);

  const activePlaybook = useMemo(() => {
    const pbId = roomDetail?.room.playbookId;
    if (!pbId) return undefined;
    return playbooks.find((p) => p.id === pbId);
  }, [playbooks, roomDetail?.room.playbookId]);

  // Sync default HITL approval actions whenever room or playbook changes
  const availableHitlActions = useMemo(() => {
    if (!roomDetail) return [];
    const fromPlaybook = activePlaybook
      ? extractHitlApprovalActions(activePlaybook.stages)
      : [];
    if (fromPlaybook.length > 0) return fromPlaybook;
    return roomDetail.room.workspaceMode === "git_worktree" ? ["local_merge"] : [];
  }, [activePlaybook, roomDetail]);

  useEffect(() => {
    setSelectedActions(availableHitlActions);
  }, [roomDetail?.room.id, availableHitlActions.join(",")]);

  const handleCitationClick = (evKey: string) => {
    setHighlightedEvKey(evKey);
    setDrawerTab("evidence");
  };

  const handleDagNodeClick = (exec: StageExecution | null, stage: PlaybookStage | null) => {
    if (exec) {
      setSelectedStageExecId(exec.id);
    } else {
      setSelectedStageExecId(null);
    }
    if (stage?.kind === "decision_gate" || exec?.stageKind === "decision_gate") {
      setDrawerTab("evidence");
    } else if (exec) {
      setDrawerTab("attempts");
    }
  };

  const handleRoomCreated = (res: CreateRoomResponse) => {
    void loadRooms(false);
    const targetId = res.childRooms?.[0]?.id ?? res.room.id;
    setSelectedRoomId(targetId);
  };

  const handleSendMessage = async (text: string) => {
    if (!selectedRoomId) return;
    await api.postMessage(selectedRoomId, text);
    await loadRoomDetail(selectedRoomId, true);
    void loadRooms(false);
  };

  const handleRunAction = async (
    action: "start" | "resume" | "finish-early" | "cancel",
    runId?: string
  ) => {
    if (!selectedRoomId) return;
    if (action === "start") {
      await api.startRun(selectedRoomId);
    } else if (runId) {
      if (action === "resume") await api.resumeRun(selectedRoomId, runId);
      if (action === "finish-early") await api.finishRunEarly(selectedRoomId, runId);
      if (action === "cancel") await api.cancelRun(selectedRoomId, runId);
    }
    await loadRoomDetail(selectedRoomId, true);
    void loadRooms(false);
  };

  const handleDecision = async (payload: {
    decisionKind: string;
    findingId: string;
    chosenOption?: string;
    humanVerdict?: string;
    note?: string;
  }) => {
    if (!selectedRoomId) return;
    await api.postDecision(selectedRoomId, payload);
    await loadRoomDetail(selectedRoomId, true);
  };

  const handleTargetedRevision = () => {
    if (!roomDetail) return;
    const openFindings = roomDetail.debateFindings.filter(
      (f) => f.status === "OPEN" || f.status === "NEEDS_HITL"
    );
    const targetRoles = Array.from(
      new Set(openFindings.map((f) => `@${f.targetRole.replace(/^@/, "")}`))
    );
    const fallbackRoles = activePlaybook
      ? Object.values(activePlaybook.roles)
          .slice(0, 1)
          .map((r) => r.mention)
      : [];
    const mentions = (targetRoles.length > 0 ? targetRoles : fallbackRoles).join(" ");
    const summary =
      openFindings.length > 0
        ? `${mentions} Please address the ${openFindings.length} open review finding(s) and update the artifact.`
        : `${mentions} Please revise the latest artifact: `;
    setComposerPrefill({ text: summary.trim() + " ", nonce: Date.now() });
  };

  const handleApproveAndExecute = async () => {
    if (!selectedRoomId || approving) return;
    setApproving(true);
    setHitlBanner(null);
    try {
      await api.approveRoom(
        selectedRoomId,
        selectedActions,
        approveNote.trim() || undefined
      );
      setHitlBanner({
        kind: "ok",
        text:
          selectedActions.length > 0
            ? `Approved & executed actions: ${selectedActions.join(", ")}`
            : "Room approved & unlocked.",
      });
      setApproveNote("");
      await loadRoomDetail(selectedRoomId, true);
      void loadRooms(false);
    } catch (err) {
      setHitlBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Approval failed",
      });
    } finally {
      setApproving(false);
    }
  };

  const handleCopyWorktree = async (path: string) => {
    const ok = await copyToClipboard(path);
    if (ok) {
      setCopiedPath(true);
      setTimeout(() => setCopiedPath(false), 1500);
    }
  };

  const handleCopyHomeCmd = async (key: string, cmd: string) => {
    const ok = await copyToClipboard(cmd);
    if (ok) {
      setCopiedHomeCmd(key);
      window.setTimeout(() => setCopiedHomeCmd((c) => (c === key ? null : c)), 1500);
    }
  };

  const openCriticalCount = useMemo(() => {
    if (!roomDetail) return 0;
    return roomDetail.debateFindings.filter(
      (f) =>
        (f.severity === "HALLUCINATION" || f.severity === "MUST_FIX") &&
        (f.status === "OPEN" || f.status === "NEEDS_HITL")
    ).length;
  }, [roomDetail]);

  const hasFallbackAttempts = useMemo(
    () =>
      (roomDetail?.attempts ?? []).some(
        (a) => a.attemptNumber > 1 || !!a.fallbackReason
      ),
    [roomDetail?.attempts]
  );

  const availableToolsCount = useMemo(
    () => (health?.tools ?? []).filter((t) => t.available).length,
    [health]
  );

  const readyCLICount = useMemo(
    () =>
      (health?.tools ?? []).filter(
        (t) => t.name.startsWith("cli:") && t.available
      ).length,
    [health]
  );

    const configuredKeysCount = useMemo(() => {
    if (!health?.envFlags) return 0;
    return [
      "TYPESAFE_JEV_API_KEY",
      "GEMINI_API_KEY",
      "DEEPSEEK_API_KEY",
      "OPENAI_API_KEY",
      "ANTHROPIC_API_KEY",
      "OPENROUTER_API_KEY",
      "CUSTOM_OPENAI_API_KEY",
    ].filter((k) => health.envFlags[k]).length;
  }, [health]);

  const system1Status = useMemo(() => {
    const hasGemini = !!health?.envFlags?.GEMINI_API_KEY;
    const hasJev = !!health?.envFlags?.TYPESAFE_JEV_API_KEY;
    if (hasGemini && hasJev) {
      return { ready: true, label: "Gemini Decision + Jev READY" };
    }
    if (hasGemini) {
      return { ready: true, label: "Gemini Decision READY" };
    }
    if (hasJev) {
      return { ready: true, label: "TypeSafe Jev READY" };
    }
    return { ready: false, label: "UNSET (Fallback / Offline Gate)" };
  }, [health]);

  const openSettings = (tab: SettingsTab = "playbooks") => {
    setToolsMenuOpen(false);
    setSettingsTab(tab);
    setSettingsOpen(true);
  };

  const handleSettingsSaved = (res: SettingsResponse) => {
    setRuntimeProfiles(res.runtimeProfiles);
    if (res.playbooks) setPlaybooks(res.playbooks);
    if (res.health) setHealth(res.health);
    else void loadBootstrap();
  };

  const launchQuickPlaybook = (pb: Playbook) => {
    let tab: IntakeTab = "manual";
    if (pb.workspaceMode === "git_worktree") tab = "local_repo";
    else if (pb.evidenceProfile?.includes("crm")) tab = "crm_deal";
    setLaunchIntake({ nonce: Date.now(), playbookId: pb.id, tab });
  };

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden bg-zinc-950 text-zinc-100">
      {/* Top Health / Tools Status Bar */}
      <header className="relative z-30 flex h-11 shrink-0 items-center justify-between border-b border-zinc-800 bg-zinc-950 px-3">
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2">
            <div className="flex h-6 w-6 items-center justify-center rounded border border-sky-500/50 bg-sky-500/15 font-mono text-xs font-black text-sky-300">
              W
            </div>
            <span className="font-mono text-xs font-bold tracking-wider text-zinc-100">
              WORKMESH
            </span>
            <span className="hidden rounded border border-zinc-800 bg-zinc-900 px-1.5 py-0.5 font-mono text-[10px] text-zinc-400 sm:inline">
              3-Tier DAG Workbench
            </span>
          </div>

          <div className="hidden h-4 w-px bg-zinc-800 md:block" />

          {/* SSE Status Pill */}
          <div className="flex items-center gap-1.5 font-mono text-[10.5px]">
            <Radio
              className={`h-3 w-3 ${
                sseStatus === "open"
                  ? "text-emerald-400"
                  : sseStatus === "connecting"
                  ? "animate-pulse text-sky-400"
                  : sseStatus === "error"
                  ? "text-amber-400"
                  : "text-zinc-600"
              }`}
            />
            <span className="text-zinc-400">
              {sseStatus === "open"
                ? "SSE LIVE"
                : sseStatus === "connecting"
                ? "SSE CONNECTING"
                : sseStatus === "error"
                ? "SSE RETRYING"
                : "IDLE"}
            </span>
          </div>
        </div>

        {/* Right Health & Tools Controls */}
        <div className="flex items-center gap-2">
          {health?.tailscaleIp && (
            <span className="hidden rounded border border-violet-500/30 bg-violet-500/10 px-2 py-0.5 font-mono text-[10.5px] text-violet-300 lg:inline-flex">
              ts: {health.tailscaleIp}
            </span>
          )}

          <span
            className={`hidden items-center gap-1 rounded border px-2 py-0.5 font-mono text-[10.5px] sm:inline-flex ${
              health?.dbWritable
                ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-300"
                : "border-zinc-800 bg-zinc-900 text-zinc-400"
            }`}
          >
            <Database className="h-3 w-3" />
            <span>{health?.dbWritable ? "SQLite WAL" : "DB check..."}</span>
          </span>

          <button
            type="button"
            onClick={() => openSettings("playbooks")}
            className={`inline-flex items-center gap-1.5 rounded border px-2.5 py-1 font-mono text-[11px] transition-colors ${
              readyCLICount === 0 && configuredKeysCount === 0
                ? "border-amber-500/40 bg-amber-500/10 text-amber-200 hover:bg-amber-500/20"
                : "border-sky-500/40 bg-sky-500/10 text-sky-200 hover:bg-sky-500/20"
            }`}
          >
            <Sliders className="h-3 w-3" />
            <span>Playbooks &amp; Harness</span>
            <span className="rounded bg-zinc-950/80 px-1 py-0.2 text-[9.5px]">
              {readyCLICount > 0 || configuredKeysCount > 0
                ? configuredKeysCount > 0
                  ? `${readyCLICount} runners · ${configuredKeysCount} keys`
                  : `${readyCLICount} runners`
                : "setup"}
            </span>
          </button>

          <button
            type="button"
            onClick={() => setToolsMenuOpen((o) => !o)}
            className="inline-flex items-center gap-1.5 rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1 font-mono text-[11px] text-zinc-200 hover:border-zinc-600 hover:bg-zinc-800"
          >
            <Wrench className="h-3 w-3 text-sky-400" />
            <span>
              Tools {health ? `${availableToolsCount}/${health.tools.length}` : "..."}
            </span>
            <span className="text-zinc-500">·</span>
            <span>{health?.profilesLoaded ?? 0} profiles</span>
            <ChevronDown className="h-3 w-3 text-zinc-400" />
          </button>
        </div>

        {/* Tools & Runtime Profiles Popover */}
        {toolsMenuOpen && (
          <div className="absolute right-3 top-12 z-50 w-[440px] max-w-[95vw] rounded-lg border border-zinc-700 bg-zinc-950 p-3 shadow-2xl">
            <div className="mb-2 flex items-center justify-between border-b border-zinc-800 pb-2">
              <span className="text-xs font-bold uppercase tracking-wider text-zinc-200">
                System Health, Tools &amp; Runtime Profiles
              </span>
              <button
                type="button"
                onClick={() => void loadBootstrap()}
                className="font-mono text-[10.5px] text-sky-400 hover:underline"
              >
                Refresh
              </button>
            </div>

            {health && (
              <div className="space-y-3">
                <div>
                  <div className="mb-1 font-mono text-[10px] uppercase text-zinc-400">
                    CLI Harnesses &amp; Binaries
                  </div>
                  <div className="grid grid-cols-2 gap-1">
                    {health.tools.map((t) => (
                      <div
                        key={t.name}
                        className="flex items-center justify-between rounded border border-zinc-800 bg-zinc-900/70 px-2 py-1 font-mono text-[10.5px]"
                        title={t.path || t.note || ""}
                      >
                        <span className="flex items-center gap-1.5 truncate text-zinc-200">
                          {t.available ? (
                            <CheckCircle2 className="h-3 w-3 shrink-0 text-emerald-400" />
                          ) : (
                            <XCircle
                              className={`h-3 w-3 shrink-0 ${
                                t.required ? "text-rose-400" : "text-zinc-500"
                              }`}
                            />
                          )}
                          <span className="truncate">{t.name}</span>
                        </span>
                        <span className="text-[9.5px] text-zinc-500">
                          {t.available ? "ready" : t.required ? "missing!" : "opt"}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>

                {health.envFlags && Object.keys(health.envFlags).length > 0 && (
                  <div>
                    <div className="mb-1 font-mono text-[10px] uppercase text-zinc-400">
                      Environment Keys
                    </div>
                    <div className="flex flex-wrap gap-1">
                      {Object.entries(health.envFlags).map(([k, ok]) => (
                        <span
                          key={k}
                          className={`rounded border px-1.5 py-0.5 font-mono text-[9.5px] ${
                            ok
                              ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                              : "border-zinc-800 bg-zinc-900 text-zinc-500"
                          }`}
                        >
                          {k}: {ok ? "SET" : "UNSET"}
                        </span>
                      ))}
                    </div>
                  </div>
                )}

                {runtimeProfiles && (
                  <div>
                    <div className="mb-1 flex items-center justify-between font-mono text-[10px] uppercase text-zinc-400">
                      <span>
                        Runners &amp; Harnesses (
                        {Object.keys(runtimeProfiles.profiles).length})
                      </span>
                      <button
                        type="button"
                        onClick={() => openSettings("harness")}
                        className="text-sky-400 hover:underline"
                      >
                        Harness Setup &amp; Sync →
                      </button>
                    </div>
                    <div className="max-h-40 space-y-1 overflow-y-auto pr-1">
                      {Object.entries(runtimeProfiles.profiles).map(([id, prof]) => (
                        <div
                          key={id}
                          className="flex items-center justify-between rounded border border-zinc-800 bg-zinc-900/50 px-2 py-1 font-mono text-[10px]"
                        >
                          <div className="truncate">
                            <span className="font-bold text-sky-300">{id}</span>
                            <span className="ml-1.5 text-zinc-400">
                              [{prof.executor}
                              {prof.model ? `/${prof.model}` : ""}]
                            </span>
                          </div>
                          {prof.fallback && prof.fallback.length > 0 && (
                            <span className="shrink-0 text-amber-300">
                              → {prof.fallback.join(" → ")}
                            </span>
                          )}
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </header>

      {/* Main 3-Column War-Room */}
      <main className="flex min-h-0 flex-1 overflow-hidden">
        {/* Column 1: Room Tree & Intake */}
        <div className="w-72 shrink-0 xl:w-80">
          <RoomTree
            rooms={rooms}
            playbooks={playbooks}
            selectedRoomId={selectedRoomId}
            loading={roomsLoading}
            launchIntake={launchIntake}
            onSelectRoom={(id) => setSelectedRoomId(id)}
            onCreated={handleRoomCreated}
            onRefresh={() => void loadRooms(false)}
          />
        </div>

        {/* Column 2 & 3 */}
        {!selectedRoomId ? (
          <div className="flex flex-1 flex-col overflow-y-auto bg-zinc-950 p-6">
            <div className="mx-auto w-full max-w-3xl space-y-5 pt-4">
              {/* Welcome & Readiness Card */}
              <div className="rounded-xl border border-zinc-800 bg-zinc-900/50 p-5">
                <div className="flex flex-wrap items-start justify-between gap-4">
                  <div>
                    <div className="flex items-center gap-2">
                      <Layers className="h-5 w-5 text-sky-400" />
                      <h2 className="text-base font-bold text-zinc-100">
                        Workmesh Multi-Agent War-Room
                      </h2>
                    </div>
                    <p className="mt-1 max-w-xl text-xs text-zinc-400">
                      Plug skills &amp; <span className="font-mono">workmesh-builder</span> into
                      your coding harness to create/edit Playbooks via chat, then watch the live
                      DAG, multi-agent debates, diffs, and HITL approve bar right here.
                    </p>
                    <div className="mt-2.5 flex flex-wrap gap-1.5">
                      <button
                        type="button"
                        onClick={() => void handleCopyHomeCmd("setup", "workmesh setup")}
                        className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[10.5px] text-zinc-200 hover:border-sky-500/50"
                      >
                        {copiedHomeCmd === "setup" ? (
                          <Check className="h-3 w-3 text-emerald-400" />
                        ) : (
                          <Copy className="h-3 w-3 text-zinc-400" />
                        )}
                        <span>{copiedHomeCmd === "setup" ? "Copied!" : "workmesh setup"}</span>
                      </button>
                      <button
                        type="button"
                        onClick={() =>
                          void handleCopyHomeCmd("builder", "agy --agent workmesh-builder")
                        }
                        className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[10.5px] text-zinc-200 hover:border-sky-500/50"
                      >
                        {copiedHomeCmd === "builder" ? (
                          <Check className="h-3 w-3 text-emerald-400" />
                        ) : (
                          <Copy className="h-3 w-3 text-zinc-400" />
                        )}
                        <span>
                          {copiedHomeCmd === "builder"
                            ? "Copied!"
                            : "agy --agent workmesh-builder"}
                        </span>
                      </button>
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => openSettings("harness")}
                    className="inline-flex items-center gap-2 rounded-md border border-sky-500/50 bg-sky-500/15 px-3.5 py-2 text-xs font-bold text-sky-200 hover:bg-sky-500/25"
                  >
                    <KeyRound className="h-4 w-4" />
                    <span>Harness Setup &amp; Sync</span>
                  </button>
                </div>

                {/* Live Environment Readiness Pills */}
                <div className="mt-4 grid grid-cols-1 gap-2 sm:grid-cols-3">
                  <div className="rounded-md border border-zinc-800 bg-zinc-950/80 px-3 py-2">
                    <div className="font-mono text-[10px] uppercase text-zinc-500">
                      Local Harnesses &amp; Tools
                    </div>
                    <div className="mt-0.5 font-mono text-xs font-bold text-zinc-100">
                      {health ? `${availableToolsCount}/${health.tools.length} ready` : "..."}
                    </div>
                  </div>
                  <div className="rounded-md border border-zinc-800 bg-zinc-950/80 px-3 py-2">
                    <div className="font-mono text-[10px] uppercase text-zinc-500">
                      System 1 Decision Gate
                    </div>
                    <div
                      className={`mt-0.5 font-mono text-xs font-bold ${
                        system1Status.ready ? "text-emerald-300" : "text-amber-300"
                      }`}
                    >
                      {system1Status.label}
                    </div>
                  </div>
                  <div className="rounded-md border border-zinc-800 bg-zinc-950/80 px-3 py-2">
                    <div className="font-mono text-[10px] uppercase text-zinc-500">
                      Agent Auth Mode
                    </div>
                    <div
                      className={`mt-0.5 font-mono text-xs font-bold ${
                        readyCLICount > 0 ? "text-emerald-300" : "text-zinc-100"
                      }`}
                    >
                      {readyCLICount > 0 && configuredKeysCount === 0
                        ? "CLI Accounts Ready (0 keys needed)"
                        : readyCLICount > 0
                        ? `${readyCLICount} CLIs + ${configuredKeysCount} key(s)`
                        : `${configuredKeysCount} API key(s) configured`}
                    </div>
                  </div>
                </div>
              </div>

              {/* Dynamic Playbook Quick-Launch Cards */}
              <div>
                <div className="mb-2.5 flex items-center justify-between">
                  <h3 className="font-mono text-[11px] font-bold uppercase tracking-wider text-zinc-400">
                    Quick-Start Playbooks ({playbooks.length})
                  </h3>
                  <button
                    type="button"
                    onClick={() => openSettings("playbooks")}
                    className="font-mono text-[11px] text-sky-400 hover:underline"
                  >
                    Inspect Team &amp; Skills →
                  </button>
                </div>

                <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
                  {playbooks.map((pb) => (
                    <button
                      key={pb.id}
                      type="button"
                      onClick={() => launchQuickPlaybook(pb)}
                      className="flex flex-col justify-between rounded-lg border border-zinc-800 bg-zinc-900/50 p-3.5 text-left transition-all hover:border-sky-500/50 hover:bg-zinc-900"
                    >
                      <div>
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-mono text-[10.5px] font-bold text-sky-300">
                            {pb.id}
                          </span>
                          <span className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 font-mono text-[9.5px] text-zinc-400">
                            {pb.workspaceMode}
                          </span>
                        </div>
                        <div className="mt-1.5 text-xs font-semibold text-zinc-100">
                          {pb.name}
                        </div>
                        <div className="mt-2 flex flex-wrap gap-1">
                          {Object.entries(pb.roles).map(([rid, r]) => {
                            const effectiveModel = r.model ? `/${r.model}` : "";
                            return (
                              <span
                                key={rid}
                                className="rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 font-mono text-[9.5px] text-zinc-400"
                                title={
                                  (r.skills?.length ?? 0) > 0
                                    ? `Runner: ${r.profile}${effectiveModel} | Skills: ${r.skills!.join(", ")}`
                                    : `Runner: ${r.profile}${effectiveModel}`
                                }
                              >
                                {r.mention || `@${rid}`}→{r.profile}
                                {effectiveModel}
                                {(r.skills?.length ?? 0) > 0 ? ` · ${r.skills!.length}s` : ""}
                              </span>
                            );
                          })}
                        </div>
                      </div>
                      <div className="mt-3 flex items-center gap-1 border-t border-zinc-800/80 pt-2 font-mono text-[10.5px] font-semibold text-emerald-300">
                        <Plus className="h-3 w-3" />
                        <span>Launch Room ({pb.stages.length} stages)</span>
                      </div>
                    </button>
                  ))}
                </div>
              </div>
            </div>
          </div>
        ) : roomLoading && !roomDetail ? (
          <div className="flex flex-1 items-center justify-center bg-zinc-950 text-xs text-zinc-400">
            <Loader2 className="mr-2 h-4 w-4 animate-spin text-sky-400" />
            Loading war-room state...
          </div>
        ) : roomError && !roomDetail ? (
          <div className="flex flex-1 flex-col items-center justify-center bg-zinc-950 p-6 text-center">
            <AlertTriangle className="mb-2 h-7 w-7 text-rose-400" />
            <p className="text-xs text-rose-300">{roomError}</p>
            <button
              type="button"
              onClick={() => void loadRoomDetail(selectedRoomId)}
              className="mt-3 rounded border border-zinc-700 bg-zinc-900 px-3 py-1 text-xs text-zinc-200 hover:bg-zinc-800"
            >
              Retry
            </button>
          </div>
        ) : roomDetail ? (
          <>
            {/* Column 2: War-Room Header + DAG Strip + Polymorphic Feed */}
            <div className="flex min-w-0 flex-1 flex-col border-r border-zinc-800">
              {/* Active Room Header */}
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-zinc-800 bg-zinc-900/50 px-3 py-2">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <h1 className="truncate text-sm font-bold text-zinc-100">
                      {roomDetail.room.title}
                    </h1>
                    <span
                      className={`rounded border px-1.5 py-0.5 font-mono text-[10px] font-semibold ${statusPillClass(
                        roomDetail.room.status
                      )}`}
                    >
                      {roomDetail.room.status}
                    </span>
                    <span className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                      {roomDetail.room.playbookId}
                    </span>
                    <span className="rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                      {roomDetail.room.workspaceMode}
                    </span>
                  </div>

                  <div className="mt-1 flex flex-wrap items-center gap-2 font-mono text-[10px] text-zinc-400">
                    <span>id: {roomDetail.room.id}</span>
                    {roomDetail.room.externalRefType && (
                      <span>
                        ref: {roomDetail.room.externalRefType}
                        {roomDetail.room.externalRefId
                          ? ` (${roomDetail.room.externalRefId})`
                          : ""}
                      </span>
                    )}
                    {roomDetail.room.branchName && (
                      <span className="inline-flex items-center gap-1 text-emerald-300">
                        <GitBranch className="h-2.5 w-2.5" />
                        {roomDetail.room.branchName}
                      </span>
                    )}
                    {(roomDetail.room.worktreePath || roomDetail.room.repoPath) && (
                      <button
                        type="button"
                        onClick={() =>
                          void handleCopyWorktree(
                            roomDetail.room.worktreePath || roomDetail.room.repoPath || ""
                          )
                        }
                        className="inline-flex items-center gap-1 rounded bg-zinc-950 px-1.5 py-0.5 text-zinc-300 hover:text-white"
                        title="Copy workspace path"
                      >
                        <span className="max-w-[200px] truncate">
                          {roomDetail.room.worktreePath || roomDetail.room.repoPath}
                        </span>
                        {copiedPath ? (
                          <Check className="h-2.5 w-2.5 text-emerald-400" />
                        ) : (
                          <Copy className="h-2.5 w-2.5" />
                        )}
                      </button>
                    )}
                  </div>
                </div>
              </div>

              {/* 3-Tier Live DAG Timeline */}
              <DagStrip
                playbook={activePlaybook}
                runs={roomDetail.runs}
                selectedRunId={selectedRunId}
                onSelectRunId={(id) => setSelectedRunId(id)}
                executions={roomDetail.executions}
                attempts={roomDetail.attempts}
                decisionGateLogs={roomDetail.decisionGateLogs}
                selectedStageExecId={selectedStageExecId}
                onSelectStageExec={handleDagNodeClick}
                onStartRun={() => void handleRunAction("start")}
              />

              {/* Shared Polymorphic Room Stream + @mention Composer */}
              <RoomFeed
                room={roomDetail.room}
                playbook={activePlaybook}
                actors={roomDetail.actors}
                messages={roomDetail.messages}
                executions={roomDetail.executions}
                attempts={roomDetail.attempts}
                runs={roomDetail.runs}
                streamingDeltas={streamingDeltas}
                onCitationClick={handleCitationClick}
                onSendMessage={handleSendMessage}
                onRunAction={handleRunAction}
                onInspectExecution={(stageExecId) => {
                  setSelectedStageExecId(stageExecId);
                  setDrawerTab("attempts");
                }}
                composerPrefill={composerPrefill}
              />
            </div>

            {/* Column 3: 4-Tab Review, Diff & Telemetry Drawer */}
            <section className="flex w-[460px] shrink-0 flex-col bg-zinc-950 xl:w-[540px] 2xl:w-[600px]">
              <div className="grid grid-cols-4 border-b border-zinc-800 bg-zinc-900/70">
                {(
                  [
                    {
                      id: "debate",
                      label: "Debate Matrix",
                      count: roomDetail.debateFindings.length,
                      alert: openCriticalCount > 0,
                    },
                    {
                      id: "artifact",
                      label: "Artifact & Diff",
                      count: roomDetail.artifacts.length,
                      alert: false,
                    },
                    {
                      id: "evidence",
                      label: "Evidence & Gate",
                      count:
                        roomDetail.evidence.length +
                        roomDetail.decisionGateLogs.length,
                      alert: false,
                    },
                    {
                      id: "attempts",
                      label: "Attempts & ROI",
                      count: roomDetail.attempts.length,
                      alert: hasFallbackAttempts,
                    },
                  ] as const
                ).map((t) => {
                  const active = drawerTab === t.id;
                  return (
                    <button
                      key={t.id}
                      type="button"
                      onClick={() => setDrawerTab(t.id)}
                      className={`relative flex items-center justify-center gap-1.5 border-b-2 px-2 py-2.5 text-[11.5px] font-semibold transition-colors ${
                        active
                          ? "border-sky-400 bg-zinc-950 text-sky-200"
                          : "border-transparent text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
                      }`}
                    >
                      <span className="truncate">{t.label}</span>
                      <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                        {t.count}
                      </span>
                      {t.alert && (
                        <span className="h-1.5 w-1.5 rounded-full bg-amber-400" />
                      )}
                    </button>
                  );
                })}
              </div>

              <div className="min-h-0 flex-1 overflow-hidden">
                {drawerTab === "debate" && (
                  <DebateMatrix
                    findings={roomDetail.debateFindings}
                    hitlDecisions={roomDetail.hitlDecisions}
                    onCitationClick={handleCitationClick}
                    onDecision={handleDecision}
                  />
                )}
                {drawerTab === "artifact" && (
                  <ArtifactDiff
                    roomId={roomDetail.room.id}
                    artifacts={roomDetail.artifacts}
                    isWorktreeMode={roomDetail.room.workspaceMode === "git_worktree"}
                    onCitationClick={handleCitationClick}
                  />
                )}
                {drawerTab === "evidence" && (
                  <EvidenceContext
                    roomId={roomDetail.room.id}
                    evidence={roomDetail.evidence}
                    decisionGateLogs={roomDetail.decisionGateLogs}
                    sharedContext={roomDetail.sharedContext ?? null}
                    sharedContextHistory={roomDetail.sharedContextHistory ?? []}
                    onAskPM={() => setComposerPrefill({ text: "@pm ", nonce: Date.now() })}
                    highlightedEvKey={highlightedEvKey}
                    selectedStageExecId={selectedStageExecId}
                    onClearHighlight={() => setHighlightedEvKey(null)}
                    onEvidenceAdded={() => void loadRoomDetail(roomDetail.room.id, true)}
                  />
                )}
                {drawerTab === "attempts" && (
                  <AttemptsRoiDrawer
                    roomPlaybookId={roomDetail.room.playbookId}
                    playbooks={playbooks}
                    executions={roomDetail.executions}
                    attempts={roomDetail.attempts}
                    workers={workers}
                    selectedStageExecId={selectedStageExecId}
                    onClearStageFilter={() => setSelectedStageExecId(null)}
                    onRefreshWorkers={() =>
                      void api
                        .getWorkers()
                        .then((r) => setWorkers(r.workers ?? []))
                        .catch(() => {})
                    }
                  />
                )}
              </div>
            </section>
          </>
        ) : null}
      </main>

      {/* Bottom HITL Action Bar */}
      {roomDetail && (
        <footer className="shrink-0 border-t border-zinc-800 bg-zinc-900/90 px-3 py-2">
          {hitlBanner && (
            <div
              className={`mb-2 flex items-center justify-between rounded border px-2.5 py-1 text-xs ${
                hitlBanner.kind === "ok"
                  ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-200"
                  : "border-rose-500/40 bg-rose-500/15 text-rose-200"
              }`}
            >
              <span>{hitlBanner.text}</span>
              <button
                type="button"
                onClick={() => setHitlBanner(null)}
                className="font-mono text-[10px] underline"
              >
                dismiss
              </button>
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <div className="flex items-center gap-1.5">
                <ShieldCheck
                  className={`h-4 w-4 ${
                    roomDetail.room.status === "WAITING_HITL"
                      ? "text-amber-400"
                      : roomDetail.room.status === "APPROVED" ||
                        roomDetail.room.status === "MERGED"
                      ? "text-emerald-400"
                      : "text-zinc-400"
                  }`}
                />
                <span className="text-xs font-bold uppercase tracking-wider text-zinc-200">
                  HITL Gate
                </span>
              </div>

              {openCriticalCount > 0 && (
                <span className="inline-flex items-center gap-1 rounded border border-rose-500/40 bg-rose-500/15 px-2 py-0.5 font-mono text-[10.5px] font-semibold text-rose-300">
                  <AlertTriangle className="h-3 w-3" />
                  {openCriticalCount} critical open
                </span>
              )}

              <button
                type="button"
                onClick={handleTargetedRevision}
                className="inline-flex items-center gap-1.5 rounded border border-sky-500/40 bg-sky-500/15 px-2.5 py-1 text-xs font-semibold text-sky-200 transition-colors hover:bg-sky-500/25"
              >
                <Sparkles className="h-3.5 w-3.5" />
                <span>Run Targeted Revision</span>
              </button>
            </div>

            <div className="flex flex-wrap items-center gap-2.5">
              {availableHitlActions.length > 0 && (
                <div className="flex flex-wrap items-center gap-2 rounded border border-zinc-800 bg-zinc-950/70 px-2.5 py-1">
                  <span className="font-mono text-[10px] uppercase text-zinc-400">
                    Actions:
                  </span>
                  {availableHitlActions.map((act) => {
                    const checked = selectedActions.includes(act);
                    return (
                      <label
                        key={act}
                        className="flex cursor-pointer items-center gap-1 font-mono text-[11px] text-zinc-200"
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={(e) => {
                            if (e.target.checked) {
                              setSelectedActions((prev) => [...prev, act]);
                            } else {
                              setSelectedActions((prev) =>
                                prev.filter((item) => item !== act)
                              );
                            }
                          }}
                        />
                        <span>{act}</span>
                      </label>
                    );
                  })}
                </div>
              )}

              <input
                type="text"
                value={approveNote}
                onChange={(e) => setApproveNote(e.target.value)}
                placeholder="Approval / merge note..."
                className="w-48 rounded border border-zinc-700 bg-zinc-950 px-2 py-1 text-xs text-zinc-100 placeholder:text-zinc-500 focus:border-emerald-500 focus:outline-none"
              />

              <button
                type="button"
                disabled={approving}
                onClick={() => void handleApproveAndExecute()}
                className="inline-flex items-center gap-1.5 rounded border border-emerald-500/50 bg-emerald-500/20 px-3 py-1.5 text-xs font-bold text-emerald-200 transition-colors hover:bg-emerald-500/30 disabled:opacity-50"
              >
                {approving ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <CheckCircle2 className="h-3.5 w-3.5" />
                )}
                <span>Approve &amp; Execute Action</span>
              </button>
            </div>
          </div>
        </footer>
      )}

      {settingsOpen && (
        <SettingsModal
          initialTab={settingsTab}
          onClose={() => setSettingsOpen(false)}
          onSaved={handleSettingsSaved}
        />
      )}
    </div>
  );
}

export default App;
