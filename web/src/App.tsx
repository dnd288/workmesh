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
  LayoutGrid,
  Loader2,
  PanelRightClose,
  PanelRightOpen,
  Plus,
  ShieldCheck,
  Sliders,
  Sparkles,
  Terminal,
  Wrench,
  X,
  XCircle,
} from "lucide-react";
import { ArtifactDiff } from "./components/ArtifactDiff";
import { AttemptsRoiDrawer } from "./components/AttemptsRoiDrawer";
import { DagStrip } from "./components/DagStrip";
import { DebateMatrix } from "./components/DebateMatrix";
import { EvidenceContext } from "./components/EvidenceContext";
import { RoomFeed } from "./components/RoomFeed";
import { IntakeModal, RoomTree, type IntakeLaunchRequest, type IntakeTab } from "./components/RoomTree";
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

type DrawerTab = "debate" | "diff" | "evidence" | "attempts";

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

  const [activeView, setActiveView] = useState<"war-room" | "launchpad">("war-room");
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [inspectorOpen, setInspectorOpen] = useState<boolean>(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1360 : true
  );
  const [toolsMenuOpen, setToolsMenuOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsTab, setSettingsTab] = useState<SettingsTab>("playbooks");
  const [intakeOpen, setIntakeOpen] = useState(false);
  const [launchIntake, setLaunchIntake] = useState<IntakeLaunchRequest | null>(null);
  const [hitlExpanded, setHitlExpanded] = useState(false);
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
    setHitlExpanded(false);
    void loadRoomDetail(selectedRoomId);
  }, [selectedRoomId, loadRoomDetail]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const tag = target?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || target?.isContentEditable) {
        return;
      }
      if (e.key === "Escape") {
        setToolsMenuOpen(false);
        setIntakeOpen(false);
        return;
      }
      if (settingsOpen || intakeOpen) return;
      if (e.key === "[" && activeView === "war-room") {
        e.preventDefault();
        setRailCollapsed((c) => !c);
      } else if (e.key === "]" && activeView === "war-room" && selectedRoomId) {
        e.preventDefault();
        setInspectorOpen((o) => !o);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [activeView, selectedRoomId, settingsOpen, intakeOpen]);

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
    setInspectorOpen(true);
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
    setInspectorOpen(true);
  };

  const handleRoomCreated = (res: CreateRoomResponse) => {
    void loadRooms(false);
    const targetId = res.childRooms?.[0]?.id ?? res.room.id;
    setSelectedRoomId(targetId);
    setActiveView("war-room");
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
    setIntakeOpen(true);
  };

  const openNewRoomModal = () => {
    setLaunchIntake(null);
    setIntakeOpen(true);
  };

  const isHitlAttention =
    !!roomDetail &&
    (roomDetail.room.status === "WAITING_HITL" ||
      openCriticalCount > 0 ||
      hitlBanner !== null ||
      hitlExpanded);

  const isRoomApproved =
    !!roomDetail &&
    (roomDetail.room.status === "APPROVED" || roomDetail.room.status === "MERGED");

  const showLaunchpad = activeView === "launchpad" || !selectedRoomId;

  return (
    <div className="flex h-screen w-screen flex-col overflow-hidden bg-[var(--bg-default)] text-[var(--fg-primary)]">
      {/* Compact Mission Top Bar (46px) */}
      <header className="relative z-40 flex h-[46px] shrink-0 items-center justify-between gap-3 border-b border-[var(--border-default)] bg-[var(--bg-inset)] px-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <div className="flex shrink-0 items-center gap-2 border-r border-[var(--border-subtle)] pr-2.5">
            <span className="inline-flex h-6 w-6 items-center justify-center rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/12 text-[#00D4FF]">
              <Layers className="h-3.5 w-3.5" />
            </span>
            <span className="font-mono text-[13px] font-bold tracking-[0.08em] text-[var(--fg-primary)]">
              WORKMESH
            </span>
            <span className="hidden font-mono text-[10px] font-semibold uppercase tracking-[0.08em] text-[var(--fg-tertiary)] md:inline">
              MISSION CONTROL
            </span>
          </div>

          {/* SSE Status Pill */}
          <span
            className={`inline-flex shrink-0 items-center gap-1.5 rounded-[2px] border px-2 py-0.5 font-mono text-[10px] font-semibold tracking-[0.05em] ${
              sseStatus === "open"
                ? "border-[#26DE81]/34 bg-[#26DE81]/12 text-[#26DE81]"
                : sseStatus === "connecting"
                ? "border-[#00D4FF]/35 bg-[#00D4FF]/12 text-[#00D4FF]"
                : sseStatus === "error"
                ? "border-[#FF9F43]/38 bg-[#FF9F43]/12 text-[#FF9F43]"
                : "border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--fg-tertiary)]"
            }`}
          >
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                sseStatus === "open"
                  ? "wm-sse-pulse bg-[#26DE81] shadow-[0_0_8px_#26DE81]"
                  : sseStatus === "connecting"
                  ? "animate-pulse bg-[#00D4FF]"
                  : sseStatus === "error"
                  ? "bg-[#FF9F43]"
                  : "bg-[#4A6080]"
              }`}
            />
            <span>
              {sseStatus === "open"
                ? "SSE LIVE"
                : sseStatus === "connecting"
                ? "SSE SYNC"
                : sseStatus === "error"
                ? "SSE RETRY"
                : "STANDBY"}
            </span>
          </span>

          {/* Workspace View Switcher */}
          <nav
            className="inline-flex items-center gap-0.5 rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-0.5"
            role="tablist"
            aria-label="Primary workspace view"
          >
            <button
              type="button"
              role="tab"
              aria-selected={!showLaunchpad}
              onClick={() => setActiveView("war-room")}
              className={`inline-flex h-[26px] items-center gap-1.5 rounded-[2px] border px-2.5 text-[12px] font-semibold transition-colors ${
                !showLaunchpad
                  ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                  : "border-transparent text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
              }`}
            >
              <Terminal className="h-3 w-3" />
              <span>War-Room</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={showLaunchpad}
              onClick={() => setActiveView("launchpad")}
              className={`inline-flex h-[26px] items-center gap-1.5 rounded-[2px] border px-2.5 text-[12px] font-semibold transition-colors ${
                showLaunchpad
                  ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                  : "border-transparent text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
              }`}
            >
              <LayoutGrid className="h-3 w-3" />
              <span>Launchpad</span>
            </button>
          </nav>
        </div>

        {/* Right Telemetry Pills & Global Actions */}
        <div className="flex shrink-0 items-center gap-2">
          {health?.tailscaleIp && (
            <span className="hidden rounded-[2px] border border-[#00D4FF]/30 bg-[#00D4FF]/10 px-2 py-0.5 wm-tabular text-[10px] text-[#00D4FF] xl:inline-flex">
              ts: {health.tailscaleIp}
            </span>
          )}

          <span
            className={`hidden items-center gap-1 rounded-[2px] border px-2 py-0.5 font-mono text-[10px] lg:inline-flex ${
              health?.dbWritable
                ? "border-[#26DE81]/30 bg-[#26DE81]/10 text-[#26DE81]"
                : "border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--fg-secondary)]"
            }`}
          >
            <Database className="h-3 w-3" />
            <span>{health?.dbWritable ? "SQLite WAL" : "DB check"}</span>
          </span>

          <button
            type="button"
            onClick={() => setToolsMenuOpen((o) => !o)}
            className="hidden items-center gap-1.5 rounded-[2px] border border-[#26DE81]/34 bg-[#26DE81]/10 px-2 py-0.5 wm-tabular text-[10px] font-semibold text-[#26DE81] hover:bg-[#26DE81]/18 md:inline-flex"
            title="Inspect CLI harnesses"
          >
            <span className="h-1.5 w-1.5 rounded-full bg-[#26DE81]" />
            <span>{readyCLICount > 0 ? `${readyCLICount} CLIs READY` : "CLI SETUP"}</span>
          </button>

          <button
            type="button"
            onClick={() => setToolsMenuOpen((o) => !o)}
            className={`hidden items-center gap-1.5 rounded-[2px] border px-2 py-0.5 font-mono text-[10px] font-semibold lg:inline-flex ${
              system1Status.ready
                ? "border-[#00D4FF]/35 bg-[#00D4FF]/10 text-[#00D4FF] hover:bg-[#00D4FF]/18"
                : "border-[#FF9F43]/35 bg-[#FF9F43]/10 text-[#FF9F43] hover:bg-[#FF9F43]/18"
            }`}
            title={system1Status.label}
          >
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                system1Status.ready ? "bg-[#00D4FF]" : "bg-[#FF9F43]"
              }`}
            />
            <span>{system1Status.ready ? "SYS-1 READY" : "SYS-1 FALLBACK"}</span>
          </button>

          <button
            type="button"
            onClick={() => openSettings("playbooks")}
            className="inline-flex h-7 items-center gap-1.5 rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/10 px-2.5 font-mono text-[11px] font-semibold text-[#00D4FF] transition-colors hover:bg-[#00D4FF]/20"
          >
            <Sliders className="h-3 w-3" />
            <span>Playbooks &amp; Harness</span>
            <span className="rounded-[2px] bg-[var(--bg-inset)] px-1 py-0.2 wm-tabular text-[9.5px] text-[var(--fg-secondary)]">
              {readyCLICount > 0 || configuredKeysCount > 0
                ? configuredKeysCount > 0
                  ? `${readyCLICount}r · ${configuredKeysCount}k`
                  : `${readyCLICount}r`
                : "setup"}
            </span>
          </button>

          <button
            type="button"
            onClick={() => setToolsMenuOpen((o) => !o)}
            className="inline-flex h-7 items-center gap-1.5 rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-2.5 font-mono text-[11px] text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
            aria-expanded={toolsMenuOpen}
          >
            <Wrench className="h-3 w-3 text-[#FFB800]" />
            <span className="wm-tabular">
              Health {health ? `${availableToolsCount}/${health.tools.length}` : "..."}
            </span>
            <ChevronDown className="h-3 w-3 text-[var(--fg-secondary)]" />
          </button>
        </div>

        {/* Tools & Runtime Profiles Popover */}
        {toolsMenuOpen && (
          <div className="absolute right-3 top-12 z-50 w-[420px] max-w-[95vw] rounded-[4px] border border-[var(--border-strong)] bg-[var(--bg-surface)] p-3 shadow-[var(--shadow-popover)]">
            <div className="mb-2 flex items-center justify-between border-b border-[var(--border-subtle)] pb-2">
              <span className="font-mono text-[11px] font-bold uppercase tracking-[0.08em] text-[var(--fg-primary)]">
                System Health, Tools &amp; Runners
              </span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => void loadBootstrap()}
                  className="font-mono text-[10.5px] text-[#00D4FF] hover:underline"
                >
                  Refresh
                </button>
                <button
                  type="button"
                  onClick={() => setToolsMenuOpen(false)}
                  className="rounded-[2px] p-0.5 text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  aria-label="Close System Health"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>

            {health && (
              <div className="space-y-3">
                <div>
                  <div className="mb-1 font-mono text-[10px] uppercase tracking-[0.06em] text-[var(--fg-secondary)]">
                    CLI Harnesses &amp; Binaries
                  </div>
                  <div className="grid grid-cols-2 gap-1">
                    {health.tools.map((t) => (
                      <div
                        key={t.name}
                        className="flex items-center justify-between rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2 py-1 font-mono text-[10.5px]"
                        title={t.path || t.note || ""}
                      >
                        <span className="flex items-center gap-1.5 truncate text-[var(--fg-primary)]">
                          {t.available ? (
                            <CheckCircle2 className="h-3 w-3 shrink-0 text-[#26DE81]" />
                          ) : (
                            <XCircle
                              className={`h-3 w-3 shrink-0 ${
                                t.required ? "text-[#FF4757]" : "text-[var(--fg-tertiary)]"
                              }`}
                            />
                          )}
                          <span className="truncate">{t.name}</span>
                        </span>
                        <span className="text-[9.5px] text-[var(--fg-tertiary)]">
                          {t.available ? "ready" : t.required ? "missing!" : "opt"}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>

                {health.envFlags && Object.keys(health.envFlags).length > 0 && (
                  <div>
                    <div className="mb-1 font-mono text-[10px] uppercase tracking-[0.06em] text-[var(--fg-secondary)]">
                      Environment Keys
                    </div>
                    <div className="flex flex-wrap gap-1">
                      {Object.entries(health.envFlags).map(([k, ok]) => (
                        <span
                          key={k}
                          className={`rounded-[2px] border px-1.5 py-0.5 font-mono text-[9.5px] ${
                            ok
                              ? "border-[#26DE81]/34 bg-[#26DE81]/10 text-[#26DE81]"
                              : "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-tertiary)]"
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
                    <div className="mb-1 flex items-center justify-between font-mono text-[10px] uppercase tracking-[0.06em] text-[var(--fg-secondary)]">
                      <span>
                        Runners &amp; Harnesses ({Object.keys(runtimeProfiles.profiles).length})
                      </span>
                      <button
                        type="button"
                        onClick={() => openSettings("harness")}
                        className="text-[#00D4FF] hover:underline"
                      >
                        Harness Setup &amp; Sync →
                      </button>
                    </div>
                    <div className="max-h-40 space-y-1 overflow-y-auto pr-1">
                      {Object.entries(runtimeProfiles.profiles).map(([id, prof]) => (
                        <div
                          key={id}
                          className="flex items-center justify-between rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2 py-1 font-mono text-[10px]"
                        >
                          <div className="truncate">
                            <span className="font-bold text-[#00D4FF]">{id}</span>
                            <span className="ml-1.5 text-[var(--fg-secondary)]">
                              [{prof.executor}
                              {prof.model ? `/${prof.model}` : ""}]
                            </span>
                          </div>
                          {prof.fallback && prof.fallback.length > 0 && (
                            <span className="shrink-0 text-[#FFB800]">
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

      {/* Main Workspace Container */}
      <main className="relative flex min-h-0 flex-1 overflow-hidden">
        {/* Column 1: Collapsible Left Room Rail */}
        <RoomTree
          rooms={rooms}
          selectedRoomId={selectedRoomId}
          loading={roomsLoading}
          collapsed={railCollapsed}
          onToggleCollapse={() => setRailCollapsed((c) => !c)}
          onOpenNewRoom={openNewRoomModal}
          onSelectRoom={(id) => {
            setSelectedRoomId(id);
            setActiveView("war-room");
          }}
          onRefresh={() => void loadRooms(false)}
        />

        {/* Mission Launchpad OR Active War-Room Stage */}
        {showLaunchpad ? (
          <div className="flex flex-1 flex-col overflow-y-auto bg-[var(--bg-default)] p-6">
            <div className="mx-auto w-full max-w-[1180px] space-y-6">
              {/* Launchpad Header */}
              <div className="flex flex-wrap items-end justify-between gap-4 border-b border-[var(--border-default)] pb-4">
                <div>
                  <div className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[#00D4FF]">
                    WORKMESH MISSION LAUNCHPAD
                  </div>
                  <h1 className="mt-1 text-2xl font-semibold tracking-[-0.01em] text-[var(--fg-primary)]">
                    Multi-Agent DAG Operations Workbench
                  </h1>
                  <p className="mt-1 max-w-2xl text-[13px] text-[var(--fg-secondary)]">
                    Plug skills and <span className="font-mono text-[#FFB800]">workmesh-builder</span>{" "}
                    into your coding harness to author Playbooks via chat, or launch an isolated
                    War-Room below.
                  </p>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  {selectedRoomId && (
                    <button
                      type="button"
                      onClick={() => setActiveView("war-room")}
                      className="inline-flex h-8 items-center gap-1.5 rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-3 text-xs font-semibold text-[var(--fg-primary)] hover:border-[#00D4FF]/50"
                    >
                      <Terminal className="h-3.5 w-3.5 text-[#00D4FF]" />
                      <span>Return to War-Room</span>
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={openNewRoomModal}
                    className="inline-flex h-8 items-center gap-1.5 rounded-[2px] border border-[#00D4FF]/50 bg-[#00D4FF]/15 px-3 text-xs font-semibold text-[#00D4FF] hover:bg-[#00D4FF]/25"
                  >
                    <Plus className="h-3.5 w-3.5" />
                    <span>New War-Room</span>
                  </button>
                  <button
                    type="button"
                    onClick={() => openSettings("harness")}
                    className="inline-flex h-8 items-center gap-1.5 rounded-[2px] border border-[#FFB800]/45 bg-[#FFB800]/12 px-3 text-xs font-semibold text-[#FFB800] hover:bg-[#FFB800]/20"
                  >
                    <KeyRound className="h-3.5 w-3.5" />
                    <span>Harness Setup &amp; Sync</span>
                  </button>
                </div>
              </div>

              {/* 3 Mission Control KPI Telemetry Tiles */}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="rounded-[4px] border border-[var(--border-default)] border-t-2 border-t-[#FFB800] bg-[var(--bg-surface)] p-4">
                  <div className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
                    Local Harnesses &amp; Tools
                  </div>
                  <div className="mt-1.5 wm-tabular text-2xl font-bold leading-none text-[#FFB800]">
                    {health ? `${availableToolsCount}/${health.tools.length}` : "..."}
                  </div>
                  <div className="mt-1.5 font-mono text-[11px] text-[var(--fg-tertiary)]">
                    {readyCLICount} host-authenticated agent CLIs detected
                  </div>
                </div>

                <div className="rounded-[4px] border border-[var(--border-default)] border-t-2 border-t-[#00D4FF] bg-[var(--bg-surface)] p-4">
                  <div className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
                    System 1 Decision Gate
                  </div>
                  <div className="mt-1.5 wm-tabular text-lg font-bold leading-tight text-[#00D4FF]">
                    {system1Status.label}
                  </div>
                  <div className="mt-1.5 font-mono text-[11px] text-[var(--fg-tertiary)]">
                    Pre-escalation evaluator · threshold &gt;= 0.85
                  </div>
                </div>

                <div className="rounded-[4px] border border-[var(--border-default)] border-t-2 border-t-[#26DE81] bg-[var(--bg-surface)] p-4">
                  <div className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
                    Agent Auth Mode
                  </div>
                  <div className="mt-1.5 wm-tabular text-lg font-bold leading-tight text-[#26DE81]">
                    {readyCLICount > 0 && configuredKeysCount === 0
                      ? "CLI Accounts Ready (0 keys)"
                      : readyCLICount > 0
                      ? `${readyCLICount} CLIs + ${configuredKeysCount} key(s)`
                      : `${configuredKeysCount} API key(s)`}
                  </div>
                  <div className="mt-1.5 font-mono text-[11px] text-[var(--fg-tertiary)]">
                    Zero repeated API tokens for local runners
                  </div>
                </div>
              </div>

              {/* Copyable CLI Setup Strip */}
              <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
                {[
                  {
                    key: "setup",
                    label: "Sync Host Skills & MCP",
                    cmd: "workmesh setup",
                  },
                  {
                    key: "builder",
                    label: "Design Playbook via Agent",
                    cmd: "agy --agent workmesh-builder",
                  },
                  {
                    key: "serve",
                    label: "Serve War-Room + Tailscale",
                    cmd: "workmesh serve --tailscale --port 3090",
                  },
                ].map((item) => (
                  <div
                    key={item.key}
                    className="flex flex-col justify-between gap-2 rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-3"
                  >
                    <span className="font-mono text-[10px] font-bold uppercase tracking-[0.06em] text-[var(--fg-secondary)]">
                      {item.label}
                    </span>
                    <button
                      type="button"
                      onClick={() => void handleCopyHomeCmd(item.key, item.cmd)}
                      className="flex items-center justify-between gap-2 rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2.5 py-1.5 font-mono text-[11px] text-[#00D4FF] hover:border-[var(--border-strong)]"
                    >
                      <span className="truncate">{item.cmd}</span>
                      {copiedHomeCmd === item.key ? (
                        <Check className="h-3.5 w-3.5 shrink-0 text-[#26DE81]" />
                      ) : (
                        <Copy className="h-3.5 w-3.5 shrink-0 text-[var(--fg-tertiary)]" />
                      )}
                    </button>
                  </div>
                ))}
              </div>

              {/* Playbook Quick-Launch Grid */}
              <div>
                <div className="mb-3 flex items-center justify-between">
                  <h2 className="font-mono text-[11px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
                    Quick-Start Playbooks ({playbooks.length})
                  </h2>
                  <button
                    type="button"
                    onClick={() => openSettings("playbooks")}
                    className="font-mono text-[11px] text-[#00D4FF] hover:underline"
                  >
                    Inspect Team, SOUL &amp; Skills →
                  </button>
                </div>

                <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                  {playbooks.map((pb) => (
                    <button
                      key={pb.id}
                      type="button"
                      onClick={() => launchQuickPlaybook(pb)}
                      className="flex flex-col justify-between gap-3 rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 text-left transition-colors hover:border-[#00D4FF]/60 hover:bg-[var(--bg-surface-hover)]"
                    >
                      <div>
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-mono text-[11px] font-bold text-[#00D4FF]">
                            {pb.id}
                          </span>
                          <span className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[9.5px] text-[var(--fg-secondary)]">
                            {pb.workspaceMode}
                          </span>
                        </div>
                        <div className="mt-1.5 text-sm font-semibold text-[var(--fg-primary)]">
                          {pb.name}
                        </div>
                        <div className="mt-2.5 flex flex-wrap gap-1.5">
                          {Object.entries(pb.roles).map(([rid, r]) => {
                            const effectiveModel = r.model ? `/${r.model}` : "";
                            return (
                              <span
                                key={rid}
                                className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]"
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
                      <div className="flex items-center justify-between border-t border-[var(--border-subtle)] pt-3 font-mono text-[11px] font-semibold text-[#26DE81]">
                        <span className="inline-flex items-center gap-1.5">
                          <Plus className="h-3.5 w-3.5" />
                          <span>Launch Room</span>
                        </span>
                        <span className="wm-tabular text-[10px] text-[var(--fg-secondary)]">
                          {pb.stages.length} stages
                        </span>
                      </div>
                    </button>
                  ))}
                </div>
              </div>
            </div>
          </div>
        ) : roomLoading && !roomDetail ? (
          <div className="flex flex-1 items-center justify-center bg-[var(--bg-default)] text-xs text-[var(--fg-secondary)]">
            <Loader2 className="mr-2 h-4 w-4 animate-spin text-[#00D4FF]" />
            Loading war-room telemetry...
          </div>
        ) : roomError && !roomDetail ? (
          <div className="flex flex-1 flex-col items-center justify-center bg-[var(--bg-default)] p-6 text-center">
            <AlertTriangle className="mb-2 h-7 w-7 text-[#FF4757]" />
            <p className="text-xs text-[#FF9CA5]">{roomError}</p>
            <button
              type="button"
              onClick={() => void loadRoomDetail(selectedRoomId)}
              className="mt-3 rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-3 py-1 text-xs text-[var(--fg-primary)] hover:bg-[var(--bg-surface-hover)]"
            >
              Retry
            </button>
          </div>
        ) : roomDetail ? (
          <>
            {/* Column 2: Spacious Center Mission Stage */}
            <div className="flex min-w-0 flex-1 flex-col bg-[var(--bg-default)]">
              {/* Slim Room Header */}
              <div className="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--border-default)] bg-[var(--bg-surface)] px-5 py-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h1 className="truncate text-[18px] font-semibold leading-tight tracking-[-0.01em] text-[var(--fg-primary)]">
                      {roomDetail.room.title}
                    </h1>
                    <span
                      className={`rounded-[2px] border px-1.5 py-0.5 font-mono text-[10px] font-semibold uppercase tracking-[0.05em] ${statusPillClass(
                        roomDetail.room.status
                      )}`}
                    >
                      {roomDetail.room.status}
                    </span>
                    <span className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[#00D4FF]">
                      {roomDetail.room.playbookId}
                    </span>
                    <span className="rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]">
                      {roomDetail.room.workspaceMode}
                    </span>
                  </div>

                  <div className="mt-1.5 flex flex-wrap items-center gap-2 wm-tabular text-[10.5px] text-[var(--fg-secondary)]">
                    <span className="text-[var(--fg-tertiary)]">id: {roomDetail.room.id}</span>
                    {roomDetail.room.externalRefType && (
                      <span>
                        ref: {roomDetail.room.externalRefType}
                        {roomDetail.room.externalRefId ? ` (${roomDetail.room.externalRefId})` : ""}
                      </span>
                    )}
                    {roomDetail.room.branchName && (
                      <span className="inline-flex items-center gap-1 text-[#26DE81]">
                        <GitBranch className="h-3 w-3" />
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
                        className={`inline-flex items-center gap-1.5 rounded-[2px] border px-2 py-0.5 font-mono text-[10px] transition-colors ${
                          copiedPath
                            ? "border-[#26DE81]/40 bg-[#26DE81]/12 text-[#26DE81]"
                            : "border-[var(--border-default)] bg-[var(--bg-inset)] text-[#00D4FF] hover:border-[var(--border-strong)]"
                        }`}
                        title="Copy workspace path"
                      >
                        <span className="max-w-[240px] truncate">
                          {roomDetail.room.worktreePath || roomDetail.room.repoPath}
                        </span>
                        {copiedPath ? (
                          <Check className="h-2.5 w-2.5 shrink-0" />
                        ) : (
                          <Copy className="h-2.5 w-2.5 shrink-0" />
                        )}
                      </button>
                    )}
                  </div>
                </div>

                {/* Contextual Inspector Toggle Button */}
                <button
                  type="button"
                  onClick={() => setInspectorOpen((o) => !o)}
                  className={`inline-flex h-8 shrink-0 items-center gap-2 rounded-[2px] border px-2.5 font-mono text-[11px] font-semibold transition-colors ${
                    inspectorOpen
                      ? "border-[#00D4FF] bg-[var(--bg-surface-active)] text-[#00D4FF]"
                      : "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-primary)] hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
                  }`}
                  title="Toggle Inspector Drawer (])"
                  aria-expanded={inspectorOpen}
                >
                  {inspectorOpen ? (
                    <PanelRightClose className="h-3.5 w-3.5" />
                  ) : (
                    <PanelRightOpen className="h-3.5 w-3.5" />
                  )}
                  <span>Inspector</span>
                  {openCriticalCount > 0 && (
                    <span className="rounded-[2px] border border-[#FF4757]/42 bg-[#FF4757]/15 px-1.5 py-0.2 wm-tabular text-[10px] font-bold text-[#FF4757]">
                      {openCriticalCount}
                    </span>
                  )}
                  <kbd className="rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-1 text-[9.5px] text-[var(--fg-tertiary)]">
                    ]
                  </kbd>
                </button>
              </div>

              {/* 3-Tier Live DAG Telemetry Strip */}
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

              {/* Shared Polymorphic Room Stream + @mention / Live Steer Composer */}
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
                  setInspectorOpen(true);
                }}
                composerPrefill={composerPrefill}
              />

              {/* Contextual HITL Command Dock */}
              <div className="shrink-0 border-t border-[var(--border-default)] bg-[var(--bg-surface)] px-5 py-2.5">
                <div className="mx-auto w-full max-w-[768px]">
                  {hitlBanner && (
                    <div
                      className={`mb-2 flex items-center justify-between rounded-[2px] border px-2.5 py-1 text-xs ${
                        hitlBanner.kind === "ok"
                          ? "border-[#26DE81]/40 bg-[#26DE81]/12 text-[#8BF0B9]"
                          : "border-[#FF4757]/40 bg-[#FF4757]/12 text-[#FF9CA5]"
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

                  {isHitlAttention ? (
                    <div className="space-y-2 rounded-[4px] border border-[#FF9F43]/38 border-l-[3px] border-l-[#FF9F43] bg-[var(--bg-elevated)] p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2.5">
                          <div className="flex items-center gap-1.5">
                            <ShieldCheck
                              className={`h-4 w-4 ${
                                roomDetail.room.status === "WAITING_HITL"
                                  ? "text-[#FF9F43]"
                                  : isRoomApproved
                                  ? "text-[#26DE81]"
                                  : "text-[var(--fg-secondary)]"
                              }`}
                            />
                            <span className="font-mono text-[11px] font-bold uppercase tracking-[0.08em] text-[var(--fg-primary)]">
                              HITL Gate
                            </span>
                          </div>

                          {openCriticalCount > 0 ? (
                            <span className="inline-flex items-center gap-1 rounded-[2px] border border-[#FF4757]/42 bg-[#FF4757]/13 px-2 py-0.5 font-mono text-[10px] font-semibold text-[#FF4757]">
                              <AlertTriangle className="h-3 w-3" />
                              {openCriticalCount} critical open
                            </span>
                          ) : (
                            <span className="inline-flex items-center gap-1 rounded-[2px] border border-[#26DE81]/34 bg-[#26DE81]/12 px-2 py-0.5 font-mono text-[10px] font-semibold text-[#26DE81]">
                              <CheckCircle2 className="h-3 w-3" />0 critical open
                            </span>
                          )}
                        </div>

                        <div className="flex items-center gap-2">
                          <button
                            type="button"
                            onClick={handleTargetedRevision}
                            className="inline-flex items-center gap-1.5 rounded-[2px] border border-[#00D4FF]/40 bg-[#00D4FF]/12 px-2.5 py-1 text-xs font-semibold text-[#00D4FF] transition-colors hover:bg-[#00D4FF]/20"
                          >
                            <Sparkles className="h-3.5 w-3.5" />
                            <span>Targeted Revision</span>
                          </button>
                          {roomDetail.room.status !== "WAITING_HITL" &&
                            openCriticalCount === 0 && (
                              <button
                                type="button"
                                onClick={() => setHitlExpanded(false)}
                                className="font-mono text-[10px] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                              >
                                Collapse
                              </button>
                            )}
                        </div>
                      </div>

                      {availableHitlActions.length > 0 && (
                        <div className="flex flex-wrap items-center gap-3 rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2.5 py-1.5">
                          <span className="font-mono text-[10px] uppercase tracking-[0.06em] text-[var(--fg-tertiary)]">
                            Actions:
                          </span>
                          {availableHitlActions.map((act) => {
                            const checked = selectedActions.includes(act);
                            return (
                              <label
                                key={act}
                                className="flex cursor-pointer items-center gap-1.5 font-mono text-[11px] text-[var(--fg-primary)]"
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
                                  className="accent-[#00D4FF]"
                                />
                                <span>{act}</span>
                              </label>
                            );
                          })}
                        </div>
                      )}

                      <div className="flex flex-wrap items-center gap-2">
                        <input
                          type="text"
                          value={approveNote}
                          onChange={(e) => setApproveNote(e.target.value)}
                          placeholder="Approval / merge verification note..."
                          className="h-8 min-w-[200px] flex-1 rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 text-xs text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[#26DE81] focus:outline-none"
                        />
                        <button
                          type="button"
                          disabled={approving}
                          onClick={() => void handleApproveAndExecute()}
                          className="inline-flex h-8 items-center gap-1.5 rounded-[2px] border border-[#26DE81]/45 bg-[#26DE81]/18 px-3 text-xs font-bold text-[#26DE81] transition-colors hover:bg-[#26DE81]/28 disabled:opacity-50"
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
                  ) : isRoomApproved ? (
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-[4px] border border-[#26DE81]/34 border-l-[3px] border-l-[#26DE81] bg-[var(--bg-elevated)] px-3 py-1.5">
                      <div className="flex items-center gap-2 font-mono text-[11px] text-[#26DE81]">
                        <CheckCircle2 className="h-3.5 w-3.5" />
                        <span>HITL Gate Approved · {roomDetail.room.status}</span>
                      </div>
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          onClick={handleTargetedRevision}
                          className="inline-flex items-center gap-1 rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/10 px-2 py-0.5 font-mono text-[10.5px] font-semibold text-[#00D4FF] hover:bg-[#00D4FF]/20"
                        >
                          <Sparkles className="h-3 w-3" />
                          <span>Targeted Revision</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => setHitlExpanded(true)}
                          className="font-mono text-[10.5px] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                        >
                          Controls
                        </button>
                      </div>
                    </div>
                  ) : (
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
                      <div className="flex items-center gap-2 font-mono text-[var(--fg-secondary)]">
                        <ShieldCheck className="h-3.5 w-3.5 text-[var(--fg-tertiary)]" />
                        <span>HITL Gate · Standby</span>
                      </div>
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          onClick={handleTargetedRevision}
                          className="inline-flex items-center gap-1 rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/10 px-2 py-0.5 font-mono text-[10.5px] font-semibold text-[#00D4FF] hover:bg-[#00D4FF]/20"
                        >
                          <Sparkles className="h-3 w-3" />
                          <span>Targeted Revision</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => setHitlExpanded(true)}
                          className="rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 font-mono text-[10.5px] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
                        >
                          Open HITL Controls
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            </div>

            {/* Mobile/Narrow Scrim when Inspector Overlay is open */}
            {inspectorOpen && (
              <div
                onClick={() => setInspectorOpen(false)}
                className="fixed inset-0 top-[46px] z-20 bg-[#03060F]/65 xl:hidden"
                aria-hidden="true"
              />
            )}

            {/* Column 3: Contextual Right Inspector Drawer (420px) */}
            {inspectorOpen && (
              <aside
                aria-label="Room Inspector"
                className="fixed bottom-0 right-0 top-[46px] z-30 flex w-[420px] max-w-[92vw] shrink-0 flex-col border-l border-[var(--border-default)] bg-[var(--bg-surface)] xl:static xl:z-auto"
              >
                <div className="flex items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-3 py-2">
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
                      INSPECTOR
                    </span>
                    {selectedStageExecId && (
                      <span className="inline-flex items-center gap-1 rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/12 px-1.5 py-0.5 font-mono text-[10px] text-[#00D4FF]">
                        <span className="max-w-[140px] truncate">{selectedStageExecId}</span>
                        <button
                          type="button"
                          onClick={() => setSelectedStageExecId(null)}
                          className="hover:text-white"
                          title="Clear stage filter"
                        >
                          ×
                        </button>
                      </span>
                    )}
                  </div>
                  <button
                    type="button"
                    onClick={() => setInspectorOpen(false)}
                    className="inline-flex h-6 w-6 items-center justify-center rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
                    title="Close Inspector (])"
                    aria-label="Close Inspector"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>

                <div className="grid grid-cols-4 border-b border-[var(--border-default)] bg-[var(--bg-elevated)]">
                  {(
                    [
                      {
                        id: "debate",
                        label: "Debate",
                        count: roomDetail.debateFindings.length,
                        alert: openCriticalCount > 0,
                      },
                      {
                        id: "diff",
                        label: "Diff",
                        count: roomDetail.artifacts.length,
                        alert: false,
                      },
                      {
                        id: "evidence",
                        label: "Evidence",
                        count:
                          roomDetail.evidence.length +
                          roomDetail.decisionGateLogs.length,
                        alert: false,
                      },
                      {
                        id: "attempts",
                        label: "Attempts",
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
                            ? "border-[#00D4FF] bg-[var(--bg-surface)] text-[#00D4FF]"
                            : "border-transparent text-[var(--fg-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--fg-primary)]"
                        }`}
                      >
                        <span className="truncate">{t.label}</span>
                        <span className="rounded-[2px] bg-[var(--bg-inset)] px-1.5 py-0.5 wm-tabular text-[10px] text-[var(--fg-secondary)]">
                          {t.count}
                        </span>
                        {t.alert && (
                          <span className="h-1.5 w-1.5 rounded-full bg-[#FFB800]" />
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
                  {drawerTab === "diff" && (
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
              </aside>
            )}
          </>
        ) : null}
      </main>

      {intakeOpen && (
        <IntakeModal
          playbooks={playbooks}
          initialPlaybookId={launchIntake?.playbookId}
          initialTab={launchIntake?.tab}
          onClose={() => setIntakeOpen(false)}
          onCreated={(res) => {
            setIntakeOpen(false);
            handleRoomCreated(res);
          }}
        />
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
