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
  LayoutGrid,
  Loader2,
  Maximize2,
  Menu,
  MessageSquare,
  Minimize2,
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
import { DagStrip } from "./components/DagStrip";
import { DebateMatrix } from "./components/DebateMatrix";
import { EvidenceContext } from "./components/EvidenceContext";
import { NewChatCanvas, type IntakeLaunchRequest, type IntakeTab } from "./components/NewChatCanvas";
import { RoomFeed } from "./components/RoomFeed";
import { RoomTree } from "./components/RoomTree";
import { SettingsModal, type SettingsTab } from "./components/SettingsModal";
import { TraceInspector } from "./components/TraceInspector";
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
  TraceSpan,
  Worker,
} from "./types";

type DrawerTab = "debate" | "diff" | "evidence" | "attempts";

const computeDefaultInspectorWidth = () => {
  if (typeof window === "undefined") return 560;
  return Math.max(520, Math.min(680, Math.round(window.innerWidth * 0.48)));
};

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
  const [drawerTab, setDrawerTab] = useState<DrawerTab>("diff");
  const [highlightedEvKey, setHighlightedEvKey] = useState<string | null>(null);

  const [sseStatus, setSseStatus] = useState<"idle" | "connecting" | "open" | "error">("idle");
  const [streamingDeltas, setStreamingDeltas] = useState<Record<string, StreamingDeltaEntry>>({});
  const [liveTraceSpansByRun, setLiveTraceSpansByRun] = useState<Record<string, TraceSpan[]>>({});

  const [activeView, setActiveView] = useState<"new-chat" | "war-room" | "launchpad">(() => {
    const sp = new URLSearchParams(window.location.search);
    return sp.get("room")?.trim() ? "war-room" : "new-chat";
  });
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [mobileRailOpen, setMobileRailOpen] = useState(false);
  const [mobileRoomTab, setMobileRoomTab] = useState<"chat" | DrawerTab>("chat");
  const [isDesktopXl, setIsDesktopXl] = useState<boolean>(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1280 : true
  );
  const [inspectorOpen, setInspectorOpen] = useState<boolean>(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1280 : true
  );
  const [inspectorWidth, setInspectorWidth] = useState<number>(() => {
    if (typeof window === "undefined") return 560;
    const raw = window.localStorage.getItem("wm.inspectorWidth");
    const parsed = raw ? Number(raw) : NaN;
    if (!Number.isNaN(parsed) && parsed >= 360 && parsed <= 1100) {
      return parsed;
    }
    return computeDefaultInspectorWidth();
  });
  const [isResizingInspector, setIsResizingInspector] = useState(false);
  const [toolsMenuOpen, setToolsMenuOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsTab, setSettingsTab] = useState<SettingsTab>("playbooks");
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
    void loadRooms(false);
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
    const mq = window.matchMedia("(min-width: 1280px)");
    const sync = () => setIsDesktopXl(mq.matches);
    sync();
    mq.addEventListener("change", sync);
    return () => mq.removeEventListener("change", sync);
  }, []);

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
    setMobileRoomTab("chat");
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
        setMobileRailOpen(false);
        return;
      }
      if (settingsOpen) return;
      if (e.key === "[" && activeView !== "launchpad") {
        e.preventDefault();
        setRailCollapsed((c) => !c);
      } else if (e.key === "]" && activeView === "war-room" && selectedRoomId) {
        e.preventDefault();
        setInspectorOpen((o) => !o);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [activeView, selectedRoomId, settingsOpen]);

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
          const isReplay = data.replay === true;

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
                text: isReplay ? delta : (existing?.text ?? "") + delta,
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

        if (eventName === "trace.span") {
          const sp = data as unknown as TraceSpan;
          if (sp && sp.id && sp.runId) {
            setLiveTraceSpansByRun((prev) => {
              const cur = prev[sp.runId] ?? [];
              const next = cur.filter((x) => x.id !== sp.id);
              next.push(sp);
              return { ...prev, [sp.runId]: next };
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
    setMobileRoomTab("evidence");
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
      setMobileRoomTab("evidence");
    } else if (exec) {
      setDrawerTab("attempts");
      setMobileRoomTab("attempts");
    }
    setInspectorOpen(true);
  };

  const startInspectorResize = (e: React.PointerEvent<HTMLDivElement>) => {
    if (!isDesktopXl) return;
    e.preventDefault();
    const startX = e.clientX;
    const startWidth = inspectorWidth;
    let latestWidth = startWidth;
    setIsResizingInspector(true);

    const onMove = (ev: PointerEvent) => {
      const maxW = Math.max(460, window.innerWidth - 340);
      const next = Math.max(360, Math.min(maxW, Math.round(startWidth + (startX - ev.clientX))));
      latestWidth = next;
      setInspectorWidth(next);
    };

    const onUp = () => {
      setIsResizingInspector(false);
      window.localStorage.setItem("wm.inspectorWidth", String(latestWidth));
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
    };

    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
  };

  const isWideInspector =
    typeof window !== "undefined"
      ? inspectorWidth >= Math.round(window.innerWidth * 0.56)
      : inspectorWidth >= 720;

  const toggleInspectorWide = () => {
    const maxW = Math.max(520, window.innerWidth - 340);
    const next = isWideInspector
      ? computeDefaultInspectorWidth()
      : Math.max(560, Math.min(maxW, Math.round(window.innerWidth * 0.66)));
    setInspectorWidth(next);
    window.localStorage.setItem("wm.inspectorWidth", String(next));
  };

  const handleRoomCreated = (res: CreateRoomResponse) => {
    void loadRooms(false);
    const targetId = res.childRooms?.[0]?.id ?? res.room.id;
    setSelectedRoomId(targetId);
    setMobileRoomTab("chat");
    setMobileRailOpen(false);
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
    setActiveView("new-chat");
  };

  const openNewRoomModal = () => {
    setLaunchIntake({ nonce: Date.now() });
    setMobileRailOpen(false);
    setActiveView("new-chat");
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

  const showLaunchpad = activeView === "launchpad";
  const showNewChat =
    activeView === "new-chat" || (activeView === "war-room" && !selectedRoomId);

  return (
    <div
      className={`flex h-dvh w-screen flex-col overflow-hidden bg-[var(--bg-default)] text-[var(--fg-primary)] ${
        isResizingInspector ? "cursor-col-resize select-none" : ""
      }`}
    >
      {/* Compact Vercel Geist Dark Top Bar (48px) */}
      <header className="relative z-40 flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 sm:gap-3 sm:px-4">
        <div className="flex min-w-0 items-center gap-1.5 sm:gap-2.5">
          <button
            type="button"
            onClick={() => setMobileRailOpen((o) => !o)}
            className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)] md:hidden"
            aria-label="Open Rooms Menu"
            aria-expanded={mobileRailOpen}
          >
            <Menu className="h-4 w-4" />
          </button>

          <div className="flex shrink-0 items-center gap-2 border-r border-[var(--border-subtle)] pr-2 sm:pr-3">
            <svg width="20" height="20" viewBox="0 0 24 24" fill="none" aria-hidden="true">
              <rect x="2" y="2" width="20" height="20" rx="5" stroke="#EDEDED" strokeWidth="1.5" />
              <path
                d="M7.5 16L12 7L16.5 16"
                stroke="#FFFFFF"
                strokeWidth="1.75"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
              <circle cx="12" cy="14.2" r="1.5" fill="#3291FF" />
            </svg>
            <span className="hidden text-[13.5px] font-semibold tracking-[-0.02em] text-[var(--fg-primary)] min-[400px]:inline">
              Workmesh
            </span>
          </div>

          {/* SSE Status Pill */}
          <span
            className={`inline-flex shrink-0 items-center gap-1.5 rounded-full border px-2 py-0.5 font-mono text-[11px] font-medium ${
              sseStatus === "open"
                ? "border-[#46A758]/28 bg-[#46A758]/12 text-[#46A758]"
                : sseStatus === "connecting"
                ? "border-[#3291FF]/28 bg-[#3291FF]/12 text-[#3291FF]"
                : sseStatus === "error"
                ? "border-[#F5A623]/28 bg-[#F5A623]/12 text-[#F5A623]"
                : "border-[var(--border-default)] bg-[var(--bg-elevated)] text-[var(--fg-secondary)]"
            }`}
            title={`SSE: ${sseStatus}`}
          >
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                sseStatus === "open"
                  ? "wm-sse-pulse bg-[#46A758]"
                  : sseStatus === "connecting"
                  ? "animate-pulse bg-[#3291FF]"
                  : sseStatus === "error"
                  ? "bg-[#F5A623]"
                  : "bg-[#666666]"
              }`}
            />
            <span className="hidden sm:inline">
              {sseStatus === "open"
                ? "Live"
                : sseStatus === "connecting"
                ? "Sync"
                : sseStatus === "error"
                ? "Retry"
                : "Standby"}
            </span>
          </span>

          {/* Workspace View Switcher */}
          <nav
            className="inline-flex items-center gap-0.5 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-0.5"
            role="tablist"
            aria-label="Primary workspace view"
          >
            <button
              type="button"
              role="tab"
              aria-selected={!showLaunchpad}
              onClick={() => setActiveView(selectedRoomId ? "war-room" : "new-chat")}
              className={`inline-flex h-[26px] items-center gap-1.5 rounded-[5px] px-2 text-[12px] font-medium transition-colors sm:px-2.5 ${
                !showLaunchpad
                  ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)] shadow-[0_0_0_1px_var(--border-subtle)]"
                  : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
              }`}
            >
              <MessageSquare className="h-3 w-3" />
              <span>Chat</span>
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={showLaunchpad}
              onClick={() => setActiveView("launchpad")}
              className={`inline-flex h-[26px] items-center gap-1.5 rounded-[5px] px-2 text-[12px] font-medium transition-colors sm:px-2.5 ${
                showLaunchpad
                  ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)] shadow-[0_0_0_1px_var(--border-subtle)]"
                  : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
              }`}
            >
              <LayoutGrid className="h-3 w-3" />
              <span>Launchpad</span>
            </button>
          </nav>
        </div>

        {/* Right Readiness & Global Actions */}
        <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
          {health?.tailscaleIp && (
            <span className="hidden rounded-full border border-[var(--border-default)] bg-[var(--bg-elevated)] px-2.5 py-0.5 wm-tabular text-[11px] text-[var(--fg-secondary)] xl:inline-flex">
              ts: {health.tailscaleIp}
            </span>
          )}

          <span
            className="hidden items-center gap-1.5 rounded-full border border-[var(--border-default)] bg-[var(--bg-elevated)] px-2.5 py-0.5 font-mono text-[11px] text-[var(--fg-secondary)] lg:inline-flex"
            title={health?.dbWritable ? "SQLite WAL writable" : "DB read-only or unavailable"}
          >
            <Database
              className={`h-3 w-3 ${
                health?.dbWritable ? "text-[#46A758]" : "text-[var(--fg-tertiary)]"
              }`}
            />
            <span>{health?.dbWritable ? "WAL" : "DB"}</span>
          </span>

          <button
            type="button"
            onClick={() => setToolsMenuOpen((o) => !o)}
            className="hidden items-center gap-1.5 rounded-full border border-[var(--border-default)] bg-[var(--bg-elevated)] px-2.5 py-0.5 font-mono text-[11px] font-medium text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)] md:inline-flex"
            title={system1Status.label}
          >
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                readyCLICount > 0 ? "bg-[#46A758]" : "bg-[#F5A623]"
              }`}
            />
            <span>
              {readyCLICount > 0 ? `${readyCLICount} CLIs` : "CLI setup"} ·{" "}
              {system1Status.ready ? "SYS-1 Ready" : "SYS-1 Fallback"}
            </span>
          </button>

          <button
            type="button"
            onClick={() => openSettings("playbooks")}
            className="inline-flex h-7 items-center gap-1.5 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-2 text-[12px] font-medium text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)] sm:px-2.5"
            title="Playbooks & Harness"
          >
            <Sliders className="h-3 w-3 text-[var(--fg-secondary)]" />
            <span className="hidden sm:inline">Playbooks &amp; Harness</span>
            <span className="rounded-full bg-[var(--bg-inset)] px-1.5 py-0.2 wm-tabular text-[10px] text-[var(--fg-secondary)]">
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
            className="inline-flex h-7 items-center gap-1.5 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-2 text-[12px] font-medium text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)] sm:px-2.5"
            aria-expanded={toolsMenuOpen}
            title="System Health, Tools & Runners"
          >
            <Wrench className="h-3 w-3 text-[var(--fg-secondary)]" />
            <span className="hidden wm-tabular sm:inline">
              Health {health ? `${availableToolsCount}/${health.tools.length}` : "..."}
            </span>
            <ChevronDown className="h-3 w-3 text-[var(--fg-secondary)]" />
          </button>
        </div>

        {/* Tools & Runtime Profiles Popover */}
        {toolsMenuOpen && (
          <div className="absolute right-4 top-14 z-50 w-[420px] max-w-[95vw] rounded-[8px] border border-[var(--border-strong)] bg-[var(--bg-surface)] p-3.5 shadow-[var(--shadow-popover)]">
            <div className="mb-2.5 flex items-center justify-between border-b border-[var(--border-subtle)] pb-2">
              <span className="font-mono text-[11px] font-semibold uppercase tracking-[0.04em] text-[var(--fg-primary)]">
                System Health, Tools &amp; Runners
              </span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => void loadBootstrap()}
                  className="font-mono text-[11px] text-[#3291FF] hover:underline"
                >
                  Refresh
                </button>
                <button
                  type="button"
                  onClick={() => setToolsMenuOpen(false)}
                  className="rounded-[4px] p-0.5 text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  aria-label="Close System Health"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>

            {health && (
              <div className="space-y-3">
                <div>
                  <div className="mb-1.5 font-mono text-[10.5px] uppercase tracking-[0.04em] text-[var(--fg-secondary)]">
                    CLI Harnesses &amp; Binaries
                  </div>
                  <div className="grid grid-cols-2 gap-1.5">
                    {health.tools.map((t) => (
                      <div
                        key={t.name}
                        className="flex items-center justify-between rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2.5 py-1.5 font-mono text-[11px]"
                        title={t.path || t.note || ""}
                      >
                        <span className="flex items-center gap-1.5 truncate text-[var(--fg-primary)]">
                          {t.available ? (
                            <CheckCircle2 className="h-3 w-3 shrink-0 text-[#46A758]" />
                          ) : (
                            <XCircle
                              className={`h-3 w-3 shrink-0 ${
                                t.required ? "text-[#E5484D]" : "text-[var(--fg-tertiary)]"
                              }`}
                            />
                          )}
                          <span className="truncate">{t.name}</span>
                        </span>
                        <span className="text-[10px] text-[var(--fg-tertiary)]">
                          {t.available ? "ready" : t.required ? "missing" : "opt"}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>

                {health.envFlags && Object.keys(health.envFlags).length > 0 && (
                  <div>
                    <div className="mb-1.5 font-mono text-[10.5px] uppercase tracking-[0.04em] text-[var(--fg-secondary)]">
                      Environment Keys
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {Object.entries(health.envFlags).map(([k, ok]) => (
                        <span
                          key={k}
                          className={`rounded-full border px-2 py-0.5 font-mono text-[10px] ${
                            ok
                              ? "border-[#46A758]/28 bg-[#46A758]/10 text-[#46A758]"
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
                    <div className="mb-1.5 flex items-center justify-between font-mono text-[10.5px] uppercase tracking-[0.04em] text-[var(--fg-secondary)]">
                      <span>
                        Runners &amp; Harnesses ({Object.keys(runtimeProfiles.profiles).length})
                      </span>
                      <button
                        type="button"
                        onClick={() => openSettings("harness")}
                        className="text-[#3291FF] hover:underline"
                      >
                        Harness Setup &amp; Sync →
                      </button>
                    </div>
                    <div className="max-h-40 space-y-1 overflow-y-auto pr-1">
                      {Object.entries(runtimeProfiles.profiles).map(([id, prof]) => (
                        <div
                          key={id}
                          className="flex items-center justify-between rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2.5 py-1.5 font-mono text-[10.5px]"
                        >
                          <div className="truncate">
                            <span className="font-medium text-[var(--fg-primary)]">{id}</span>
                            <span className="ml-1.5 text-[var(--fg-secondary)]">
                              [{prof.executor}
                              {prof.model ? `/${prof.model}` : ""}]
                            </span>
                          </div>
                          {prof.fallback && prof.fallback.length > 0 && (
                            <span className="shrink-0 text-[#F5A623]">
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
        {/* Column 1: Desktop Collapsible Left Room Rail */}
        <div className="hidden h-full md:flex">
          <RoomTree
            rooms={rooms}
            selectedRoomId={activeView === "war-room" ? selectedRoomId : null}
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
        </div>

        {/* Mobile Left Room Drawer (< md) */}
        {mobileRailOpen && (
          <div className="fixed inset-0 top-12 z-50 flex md:hidden">
            <div
              onClick={() => setMobileRailOpen(false)}
              className="fixed inset-0 top-12 bg-black/75"
              aria-hidden="true"
            />
            <div className="relative z-10 flex h-full w-[86vw] max-w-[320px] shadow-2xl">
              <RoomTree
                rooms={rooms}
                selectedRoomId={activeView === "war-room" ? selectedRoomId : null}
                loading={roomsLoading}
                collapsed={false}
                onToggleCollapse={() => setMobileRailOpen(false)}
                onOpenNewRoom={openNewRoomModal}
                onSelectRoom={(id) => {
                  setSelectedRoomId(id);
                  setMobileRoomTab("chat");
                  setMobileRailOpen(false);
                  setActiveView("war-room");
                }}
                onRefresh={() => void loadRooms(false)}
              />
            </div>
          </div>
        )}

        {/* Launchpad, New Chat Canvas OR Active War-Room Stage */}
        {showLaunchpad ? (
          <div className="flex flex-1 flex-col overflow-y-auto bg-[var(--bg-default)] p-4 sm:p-6">
            <div className="mx-auto w-full max-w-[1180px] space-y-6">
              {/* Launchpad Header */}
              <div className="flex flex-wrap items-end justify-between gap-4 border-b border-[var(--border-subtle)] pb-5">
                <div>
                  <div className="font-mono text-[11px] font-medium uppercase tracking-[0.04em] text-[var(--fg-secondary)]">
                    Launchpad
                  </div>
                  <h1 className="mt-1 text-[22px] font-semibold tracking-[-0.02em] text-[var(--fg-primary)]">
                    Multi-Agent DAG War-Room
                  </h1>
                  <p className="mt-1 max-w-2xl text-[13px] text-[var(--fg-secondary)]">
                    Plug skills and{" "}
                    <span className="font-mono text-[var(--fg-primary)]">workmesh-builder</span> into
                    your coding harness to author Playbooks via chat, or launch an isolated War-Room.
                  </p>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  {selectedRoomId && (
                    <button
                      type="button"
                      onClick={() => setActiveView("war-room")}
                      className="inline-flex h-8 items-center gap-1.5 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-3 text-xs font-medium text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
                    >
                      <Terminal className="h-3.5 w-3.5 text-[var(--fg-secondary)]" />
                      <span>Return to War-Room</span>
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => openSettings("harness")}
                    className="inline-flex h-8 items-center gap-1.5 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-3 text-xs font-medium text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
                  >
                    <KeyRound className="h-3.5 w-3.5 text-[var(--fg-secondary)]" />
                    <span>Harness Setup &amp; Sync</span>
                  </button>
                  <button
                    type="button"
                    onClick={openNewRoomModal}
                    className="inline-flex h-8 items-center gap-1.5 rounded-[6px] bg-white px-3.5 text-xs font-medium text-black transition-colors hover:bg-[#E5E5E5]"
                  >
                    <Plus className="h-3.5 w-3.5" />
                    <span>New War-Room</span>
                  </button>
                </div>
              </div>

              {/* 3 Clean KPI Tiles */}
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-4">
                  <div className="text-[12px] font-medium text-[var(--fg-secondary)]">
                    Local Harnesses &amp; Tools
                  </div>
                  <div className="mt-1.5 wm-tabular text-[24px] font-semibold leading-none tracking-[-0.02em] text-[var(--fg-primary)]">
                    {health ? `${availableToolsCount}/${health.tools.length}` : "..."}
                  </div>
                  <div className="mt-2 font-mono text-[11px] text-[var(--fg-tertiary)]">
                    {readyCLICount} host-authenticated agent CLIs detected
                  </div>
                </div>

                <div className="rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-4">
                  <div className="text-[12px] font-medium text-[var(--fg-secondary)]">
                    System 1 Decision Gate
                  </div>
                  <div className="mt-1.5 wm-tabular text-[17px] font-semibold leading-tight text-[var(--fg-primary)]">
                    {system1Status.label}
                  </div>
                  <div className="mt-2 font-mono text-[11px] text-[var(--fg-tertiary)]">
                    Pre-escalation evaluator · threshold &gt;= 0.85
                  </div>
                </div>

                <div className="rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-4">
                  <div className="text-[12px] font-medium text-[var(--fg-secondary)]">
                    Agent Auth Mode
                  </div>
                  <div
                    className={`mt-1.5 wm-tabular text-[17px] font-semibold leading-tight ${
                      readyCLICount > 0 ? "text-[#46A758]" : "text-[var(--fg-primary)]"
                    }`}
                  >
                    {readyCLICount > 0 && configuredKeysCount === 0
                      ? "CLI Accounts Ready (0 keys)"
                      : readyCLICount > 0
                      ? `${readyCLICount} CLIs + ${configuredKeysCount} key(s)`
                      : `${configuredKeysCount} API key(s)`}
                  </div>
                  <div className="mt-2 font-mono text-[11px] text-[var(--fg-tertiary)]">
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
                    className="flex flex-col justify-between gap-2 rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-3.5"
                  >
                    <span className="text-[11.5px] font-medium text-[var(--fg-secondary)]">
                      {item.label}
                    </span>
                    <button
                      type="button"
                      onClick={() => void handleCopyHomeCmd(item.key, item.cmd)}
                      className="flex items-center justify-between gap-2 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2.5 py-1.5 font-mono text-[11.5px] text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)]"
                    >
                      <span className="truncate">{item.cmd}</span>
                      {copiedHomeCmd === item.key ? (
                        <Check className="h-3.5 w-3.5 shrink-0 text-[#46A758]" />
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
                  <h2 className="text-[13px] font-medium text-[var(--fg-secondary)]">
                    Quick-Start Playbooks ({playbooks.length})
                  </h2>
                  <button
                    type="button"
                    onClick={() => openSettings("playbooks")}
                    className="text-[12px] text-[#3291FF] hover:underline"
                  >
                    Inspect Team, SOUL &amp; Skills →
                  </button>
                </div>

                <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2">
                  {playbooks.map((pb) => (
                    <button
                      key={pb.id}
                      type="button"
                      onClick={() => launchQuickPlaybook(pb)}
                      className="flex flex-col justify-between gap-3 rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-4 text-left transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-elevated)]"
                    >
                      <div>
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-mono text-[11.5px] font-medium text-[var(--fg-secondary)]">
                            {pb.id}
                          </span>
                          <span className="rounded-full border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]">
                            {pb.workspaceMode}
                          </span>
                        </div>
                        <div className="mt-1.5 text-[15px] font-semibold tracking-[-0.01em] text-[var(--fg-primary)]">
                          {pb.name}
                        </div>
                        <div className="mt-2.5 flex flex-wrap gap-1.5">
                          {Object.entries(pb.roles).map(([rid, r]) => {
                            const effectiveModel = r.model ? `/${r.model}` : "";
                            return (
                              <span
                                key={rid}
                                className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--fg-secondary)]"
                                title={
                                  (r.skills?.length ?? 0) > 0
                                    ? `Runner: ${r.profile}${effectiveModel} | Skills: ${r.skills!.join(", ")}`
                                    : `Runner: ${r.profile}${effectiveModel}`
                                }
                              >
                                {r.mention || `@${rid}`} → {r.profile}
                                {effectiveModel}
                                {(r.skills?.length ?? 0) > 0 ? ` · ${r.skills!.length}s` : ""}
                              </span>
                            );
                          })}
                        </div>
                      </div>
                      <div className="flex items-center justify-between border-t border-[var(--border-subtle)] pt-3 text-[12px] font-medium text-[var(--fg-primary)]">
                        <span className="inline-flex items-center gap-1.5">
                          <Plus className="h-3.5 w-3.5 text-[var(--fg-secondary)]" />
                          <span>Launch Room</span>
                        </span>
                        <span className="wm-tabular text-[11px] text-[var(--fg-tertiary)]">
                          {pb.stages.length} stages
                        </span>
                      </div>
                    </button>
                  ))}
                </div>
              </div>
            </div>
          </div>
        ) : showNewChat ? (
          <NewChatCanvas
            key={launchIntake?.nonce ?? 0}
            playbooks={playbooks}
            initialPlaybookId={launchIntake?.playbookId}
            initialTab={launchIntake?.tab}
            onCreated={handleRoomCreated}
            onOpenLaunchpad={() => setActiveView("launchpad")}
          />
        ) : roomLoading && !roomDetail ? (
          <div className="flex flex-1 items-center justify-center bg-[var(--bg-default)] text-xs text-[var(--fg-secondary)]">
            <Loader2 className="mr-2 h-4 w-4 animate-spin text-[var(--fg-secondary)]" />
            Loading war-room...
          </div>
        ) : roomError && !roomDetail ? (
          <div className="flex flex-1 flex-col items-center justify-center bg-[var(--bg-default)] p-6 text-center">
            <AlertTriangle className="mb-2 h-7 w-7 text-[#E5484D]" />
            <p className="text-xs text-[#F59497]">{roomError}</p>
            <button
              type="button"
              onClick={() => selectedRoomId && void loadRoomDetail(selectedRoomId)}
              className="mt-3 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-3 py-1.5 text-xs text-[var(--fg-primary)] hover:bg-[var(--bg-surface-hover)]"
            >
              Retry
            </button>
          </div>
        ) : roomDetail ? (
          <div className="flex min-w-0 flex-1 flex-col overflow-hidden md:flex-row">
            {/* Mobile Room Sub-Header & 5-Tab Bar (< md) */}
            <div className="shrink-0 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] md:hidden">
              <div className="flex items-center justify-between gap-2 px-3 py-2">
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <h1 className="truncate text-[14.5px] font-semibold text-[var(--fg-primary)]">
                      {roomDetail.room.title}
                    </h1>
                    <span
                      className={`shrink-0 rounded-full border px-1.5 py-0.5 font-mono text-[9.5px] font-medium uppercase ${statusPillClass(
                        roomDetail.room.status
                      )}`}
                    >
                      {roomDetail.room.status}
                    </span>
                  </div>
                  {(roomDetail.room.branchName ||
                    roomDetail.room.worktreePath ||
                    roomDetail.room.repoPath) && (
                    <div className="mt-1 flex flex-wrap items-center gap-2 text-[10.5px] text-[var(--fg-secondary)]">
                      {roomDetail.room.branchName && (
                        <span className="inline-flex items-center gap-1 text-[#46A758]">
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
                          className="inline-flex max-w-[200px] items-center gap-1 truncate rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px]"
                        >
                          <span className="truncate">
                            {roomDetail.room.worktreePath || roomDetail.room.repoPath}
                          </span>
                          {copiedPath ? (
                            <Check className="h-2.5 w-2.5 shrink-0 text-[#46A758]" />
                          ) : (
                            <Copy className="h-2.5 w-2.5 shrink-0" />
                          )}
                        </button>
                      )}
                    </div>
                  )}
                </div>
              </div>

              <div
                className="flex items-center gap-1 overflow-x-auto border-t border-[var(--border-subtle)] px-2 py-1"
                role="tablist"
                aria-label="Mobile room tabs"
              >
                {(
                  [
                    {
                      id: "chat" as const,
                      label: "Chat",
                      count: roomDetail.messages.length,
                      alert: false,
                    },
                    {
                      id: "diff" as const,
                      label: "Output",
                      count: roomDetail.artifacts.length,
                      alert: false,
                    },
                    {
                      id: "evidence" as const,
                      label: "Evidence",
                      count:
                        roomDetail.evidence.length + roomDetail.decisionGateLogs.length,
                      alert: false,
                    },
                    {
                      id: "debate" as const,
                      label: "Debate",
                      count: roomDetail.debateFindings.length,
                      alert: openCriticalCount > 0,
                    },
                    {
                      id: "attempts" as const,
                      label: "Trace",
                      count: roomDetail.attempts.length,
                      alert: hasFallbackAttempts,
                    },
                  ] as const
                ).map((mt) => {
                  const active = mobileRoomTab === mt.id;
                  return (
                    <button
                      key={mt.id}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      onClick={() => {
                        setMobileRoomTab(mt.id);
                        if (mt.id !== "chat") {
                          setDrawerTab(mt.id);
                        }
                      }}
                      className={`inline-flex min-h-[34px] shrink-0 items-center gap-1.5 rounded-[6px] px-2.5 text-[11.5px] font-medium transition-colors ${
                        active
                          ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)] shadow-[0_0_0_1px_var(--border-subtle)]"
                          : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                      }`}
                    >
                      <span>{mt.label}</span>
                      <span className="rounded-full bg-[var(--bg-inset)] px-1.5 py-0.2 wm-tabular text-[10px] text-[var(--fg-secondary)]">
                        {mt.count}
                      </span>
                      {mt.alert && (
                        <span className="h-1.5 w-1.5 rounded-full bg-[#F5A623]" />
                      )}
                    </button>
                  );
                })}
              </div>
            </div>

            {/* Column 2: Center Mission Stage */}
            <div
              className={`min-w-0 flex-1 flex-col bg-[var(--bg-default)] ${
                mobileRoomTab !== "chat" ? "hidden md:flex" : "flex"
              }`}
            >
              {/* Desktop/Tablet Slim Room Header */}
              <div className="hidden flex-wrap items-center justify-between gap-3 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-5 py-3 md:flex">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <h1
                      className="truncate text-[17px] font-semibold leading-tight tracking-[-0.02em] text-[var(--fg-primary)]"
                      title={[
                        roomDetail.room.title,
                        `id: ${roomDetail.room.id}`,
                        roomDetail.room.externalRefType
                          ? `ref: ${roomDetail.room.externalRefType}${
                              roomDetail.room.externalRefId
                                ? ` (${roomDetail.room.externalRefId})`
                                : ""
                            }`
                          : "",
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                    >
                      {roomDetail.room.title}
                    </h1>
                    <span
                      className={`rounded-full border px-2 py-0.5 font-mono text-[10px] font-medium uppercase tracking-[0.02em] ${statusPillClass(
                        roomDetail.room.status
                      )}`}
                    >
                      {roomDetail.room.status}
                    </span>
                    <span className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--fg-secondary)]">
                      {roomDetail.room.playbookId}
                    </span>
                    <span className="rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--fg-tertiary)]">
                      {roomDetail.room.workspaceMode}
                    </span>
                  </div>

                  {(roomDetail.room.branchName ||
                    roomDetail.room.worktreePath ||
                    roomDetail.room.repoPath) && (
                    <div className="mt-1.5 flex flex-wrap items-center gap-2.5 wm-tabular text-[11px] text-[var(--fg-secondary)]">
                      {roomDetail.room.branchName && (
                        <span className="inline-flex items-center gap-1 text-[#46A758]">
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
                          className={`inline-flex items-center gap-1.5 rounded-[5px] border px-2 py-0.5 font-mono text-[10.5px] transition-colors ${
                            copiedPath
                              ? "border-[#46A758]/35 bg-[#46A758]/10 text-[#46A758]"
                              : "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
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
                  )}
                </div>

                {/* Contextual Inspector Toggle Button */}
                <button
                  type="button"
                  onClick={() => setInspectorOpen((o) => !o)}
                  className={`inline-flex h-8 shrink-0 items-center gap-2 rounded-[6px] border px-2.5 text-[12px] font-medium transition-colors ${
                    inspectorOpen
                      ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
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
                    <span className="rounded-full border border-[#E5484D]/35 bg-[#E5484D]/12 px-1.5 py-0.2 wm-tabular text-[10px] font-semibold text-[#E5484D]">
                      {openCriticalCount}
                    </span>
                  )}
                  <kbd className="rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-1 text-[9.5px] text-[var(--fg-tertiary)]">
                    ]
                  </kbd>
                </button>
              </div>

              {/* 3-Tier Live DAG Strip */}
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
                evidence={roomDetail.evidence}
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
                  setMobileRoomTab("attempts");
                  setInspectorOpen(true);
                }}
                composerPrefill={composerPrefill}
              />

              {/* Contextual HITL Command Dock */}
              <div className="shrink-0 border-t border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 pb-[max(0.5rem,env(safe-area-inset-bottom))] sm:px-5 sm:py-2.5 sm:pb-[max(0.625rem,env(safe-area-inset-bottom))]">
                <div className="mx-auto w-full max-w-[760px]">
                  {hitlBanner && (
                    <div
                      className={`mb-2 flex items-center justify-between rounded-[6px] border px-3 py-1.5 text-xs ${
                        hitlBanner.kind === "ok"
                          ? "border-[#46A758]/35 bg-[#46A758]/10 text-[#7DD394]"
                          : "border-[#E5484D]/35 bg-[#E5484D]/10 text-[#F59497]"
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
                    <div className="space-y-2.5 rounded-[8px] border border-[#F5A623]/30 bg-[var(--bg-elevated)] p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2.5">
                          <div className="flex items-center gap-1.5">
                            <ShieldCheck
                              className={`h-4 w-4 ${
                                roomDetail.room.status === "WAITING_HITL"
                                  ? "text-[#F5A623]"
                                  : isRoomApproved
                                  ? "text-[#46A758]"
                                  : "text-[var(--fg-secondary)]"
                              }`}
                            />
                            <span className="text-[12px] font-semibold text-[var(--fg-primary)]">
                              HITL Gate
                            </span>
                          </div>

                          {openCriticalCount > 0 ? (
                            <span className="inline-flex items-center gap-1 rounded-full border border-[#E5484D]/30 bg-[#E5484D]/10 px-2 py-0.5 font-mono text-[10.5px] font-medium text-[#E5484D]">
                              <AlertTriangle className="h-3 w-3" />
                              {openCriticalCount} critical open
                            </span>
                          ) : (
                            <span className="inline-flex items-center gap-1 rounded-full border border-[#46A758]/30 bg-[#46A758]/10 px-2 py-0.5 font-mono text-[10.5px] font-medium text-[#46A758]">
                              <CheckCircle2 className="h-3 w-3" />0 critical open
                            </span>
                          )}
                        </div>

                        <div className="flex items-center gap-2">
                          <button
                            type="button"
                            onClick={handleTargetedRevision}
                            className="inline-flex h-7 items-center gap-1.5 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 text-[11.5px] font-medium text-[var(--fg-primary)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)]"
                          >
                            <Sparkles className="h-3 w-3 text-[#3291FF]" />
                            <span>Targeted Revision</span>
                          </button>
                          {roomDetail.room.status !== "WAITING_HITL" &&
                            openCriticalCount === 0 && (
                              <button
                                type="button"
                                onClick={() => setHitlExpanded(false)}
                                className="font-mono text-[10.5px] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                              >
                                Collapse
                              </button>
                            )}
                        </div>
                      </div>

                      {availableHitlActions.length > 0 && (
                        <div className="flex flex-wrap items-center gap-3 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-3 py-1.5">
                          <span className="font-mono text-[10.5px] uppercase tracking-[0.04em] text-[var(--fg-tertiary)]">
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
                                  className="accent-white"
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
                          className="h-8 min-w-[200px] flex-1 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-3 text-xs text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
                        />
                        <button
                          type="button"
                          disabled={approving}
                          onClick={() => void handleApproveAndExecute()}
                          className="inline-flex h-8 items-center gap-1.5 rounded-[6px] bg-white px-3.5 text-xs font-medium text-black transition-colors hover:bg-[#E5E5E5] disabled:opacity-50"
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
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-[8px] border border-[#46A758]/28 bg-[#46A758]/8 px-3 py-1.5">
                      <div className="flex items-center gap-2 font-mono text-[11px] text-[#46A758]">
                        <CheckCircle2 className="h-3.5 w-3.5" />
                        <span>HITL Gate Approved · {roomDetail.room.status}</span>
                      </div>
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          onClick={handleTargetedRevision}
                          className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 text-[11px] font-medium text-[var(--fg-primary)] hover:border-[var(--border-strong)]"
                        >
                          <Sparkles className="h-3 w-3 text-[#3291FF]" />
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
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px]">
                      <div className="flex items-center gap-2 font-mono text-[var(--fg-secondary)]">
                        <ShieldCheck className="h-3.5 w-3.5 text-[var(--fg-tertiary)]" />
                        <span>HITL Gate · Standby</span>
                      </div>
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          onClick={handleTargetedRevision}
                          className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 text-[11px] font-medium text-[var(--fg-primary)] hover:border-[var(--border-strong)]"
                        >
                          <Sparkles className="h-3 w-3 text-[#3291FF]" />
                          <span>Targeted Revision</span>
                        </button>
                        <button
                          type="button"
                          onClick={() => setHitlExpanded(true)}
                          className="rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 font-mono text-[10.5px] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
                        >
                          Open HITL Controls
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            </div>

            {/* Tablet Scrim when Inspector Overlay is open (md..xl) */}
            {inspectorOpen && (
              <div
                onClick={() => setInspectorOpen(false)}
                className="fixed inset-0 top-12 z-20 hidden bg-black/70 md:block xl:hidden"
                aria-hidden="true"
              />
            )}

            {/* Column 3: Resizable Review & Evidence Inspector (Inline on Mobile Tab, Overlay on Tablet, Side-by-Side Resizable on Desktop) */}
            <aside
              aria-label="Room Inspector"
              style={isDesktopXl && inspectorOpen ? { width: `${inspectorWidth}px` } : undefined}
              className={
                mobileRoomTab !== "chat"
                  ? inspectorOpen
                    ? "relative flex min-h-0 flex-1 flex-col bg-[var(--bg-surface)] md:fixed md:bottom-0 md:right-0 md:top-12 md:z-30 md:w-[min(640px,90vw)] md:flex-none md:border-l md:border-[var(--border-subtle)] xl:static xl:z-auto xl:shrink-0"
                    : "relative flex min-h-0 flex-1 flex-col bg-[var(--bg-surface)] md:hidden"
                  : inspectorOpen
                  ? "relative hidden md:fixed md:bottom-0 md:right-0 md:top-12 md:z-30 md:flex md:w-[min(640px,90vw)] md:flex-col md:border-l md:border-[var(--border-subtle)] md:bg-[var(--bg-surface)] xl:static xl:z-auto xl:shrink-0"
                  : "hidden"
              }
            >
              {/* Desktop Drag Splitter Handle (xl:) */}
              <div
                role="separator"
                aria-orientation="vertical"
                aria-label="Resize Review Inspector"
                onPointerDown={startInspectorResize}
                onDoubleClick={() => {
                  const next = computeDefaultInspectorWidth();
                  setInspectorWidth(next);
                  window.localStorage.setItem("wm.inspectorWidth", String(next));
                }}
                title="Drag to resize Inspector (double-click to reset)"
                className="group absolute bottom-0 left-0 top-0 z-10 hidden w-1.5 -translate-x-1/2 cursor-col-resize items-center justify-center transition-colors hover:bg-[#3291FF]/45 xl:flex"
              >
                <div className="h-10 w-0.5 rounded-full bg-[var(--border-default)] transition-colors group-hover:bg-[#3291FF]" />
              </div>

              <div className="hidden items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-3.5 py-2.5 md:flex">
                <div className="flex min-w-0 items-center gap-2">
                  <span className="text-[12px] font-medium text-[var(--fg-secondary)]">
                    Review &amp; Evidence
                  </span>
                  {selectedStageExecId && (
                    <span className="inline-flex items-center gap-1 rounded-full border border-[#3291FF]/28 bg-[#3291FF]/10 px-2 py-0.5 font-mono text-[10px] text-[#3291FF]">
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
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    onClick={toggleInspectorWide}
                    className="hidden h-6 items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 font-mono text-[10px] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)] xl:inline-flex"
                    title={isWideInspector ? "Switch to Split view" : "Expand Inspector wider"}
                  >
                    {isWideInspector ? (
                      <>
                        <Minimize2 className="h-3 w-3" />
                        <span>Split</span>
                      </>
                    ) : (
                      <>
                        <Maximize2 className="h-3 w-3" />
                        <span>Wide</span>
                      </>
                    )}
                  </button>
                  <button
                    type="button"
                    onClick={() => setInspectorOpen(false)}
                    className="inline-flex h-6 w-6 items-center justify-center rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
                    title="Close Inspector (])"
                    aria-label="Close Inspector"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>

              <div className="hidden grid-cols-4 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] md:grid">
                {(
                  [
                    {
                      id: "diff",
                      label: "Output",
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
                      id: "debate",
                      label: "Debate",
                      count: roomDetail.debateFindings.length,
                      alert: openCriticalCount > 0,
                    },
                    {
                      id: "attempts",
                      label: "Trace",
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
                      onClick={() => {
                        setDrawerTab(t.id);
                        setMobileRoomTab(t.id);
                      }}
                      className={`relative flex items-center justify-center gap-1.5 border-b-2 px-2 py-2.5 text-[12px] font-medium transition-colors ${
                        active
                          ? "border-white text-[var(--fg-primary)]"
                          : "border-transparent text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                      }`}
                    >
                      <span className="truncate">{t.label}</span>
                      <span className="rounded-full bg-[var(--bg-inset)] px-1.5 py-0.2 wm-tabular text-[10px] text-[var(--fg-secondary)]">
                        {t.count}
                      </span>
                      {t.alert && (
                        <span className="h-1.5 w-1.5 rounded-full bg-[#F5A623]" />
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
                    onCitationClick={handleCitationClick}
                    onAskPM={() => {
                      setComposerPrefill({ text: "@pm ", nonce: Date.now() });
                      setMobileRoomTab("chat");
                    }}
                    highlightedEvKey={highlightedEvKey}
                    selectedStageExecId={selectedStageExecId}
                    onClearHighlight={() => setHighlightedEvKey(null)}
                    onEvidenceAdded={() => void loadRoomDetail(roomDetail.room.id, true)}
                  />
                )}
                {drawerTab === "attempts" && (
                  <TraceInspector
                    roomId={roomDetail.room.id}
                    roomPlaybookId={roomDetail.room.playbookId}
                    runs={roomDetail.runs}
                    selectedRunId={selectedRunId}
                    onSelectRunId={(id) => setSelectedRunId(id)}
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
                    liveSpansByRun={liveTraceSpansByRun}
                  />
                )}
              </div>
            </aside>
          </div>
        ) : null}
      </main>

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
