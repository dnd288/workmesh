import React, { useEffect, useMemo, useState } from "react";
import {
  Briefcase,
  ChevronDown,
  ChevronRight,
  FilePlus2,
  FolderGit2,
  GitBranch,
  GitPullRequest,
  Layers,
  Loader2,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import { api } from "../lib/api";
import { formatRelativeTime, statusPillClass } from "../lib/format";
import type {
  BatchIntakeItem,
  CreateRoomPayload,
  CreateRoomResponse,
  CrmDeal,
  Playbook,
  Room,
} from "../types";

export type IntakeTab = "local_repo" | "github" | "crm_deal" | "manual";

export interface IntakeLaunchRequest {
  nonce: number;
  playbookId?: string;
  tab?: IntakeTab;
}

interface RoomTreeProps {
  rooms: Room[];
  selectedRoomId: string | null;
  loading?: boolean;
  collapsed?: boolean;
  onToggleCollapse?: () => void;
  onOpenNewRoom: () => void;
  onSelectRoom: (roomId: string) => void;
  onRefresh: () => void;
}

interface PendingUploadFile {
  id: string;
  file: File;
  evKey: string;
  title: string;
}

const TDAH_SEVEN_FRAMES: BatchIntakeItem[] = [
  {
    changeId: "iss-2-character-progression",
    title: "Frame 2: Character, Tam Nguyên/108 Huyệt & Progression",
    needsResearch: false,
    needsHeavyDataExtract: true,
    needsBalanceSim: false,
  },
  {
    changeId: "iss-4-forging",
    title: "Frame 4: Forging 5 Giai Đoạn & 27 Chính Liệu / 60 Phụ Liệu",
    needsResearch: true,
    needsHeavyDataExtract: true,
    needsBalanceSim: true,
  },
  {
    changeId: "iss-3-combat-engine",
    title: "Frame 3: Combat Engine, Khí Thế, Trận Pháp & 7 Môn Phái",
    needsResearch: true,
    needsHeavyDataExtract: true,
    needsBalanceSim: true,
  },
  {
    changeId: "iss-1-world-clock",
    title: "Frame 1: World Clock 24p/ngày, Thiên Thời/Địa Lợi & Map Graph",
    needsResearch: false,
    needsHeavyDataExtract: true,
    needsBalanceSim: false,
  },
  {
    changeId: "iss-5-alchemy",
    title: "Frame 5: Alchemy Đông Y 8 Vị & Kinh Tế Bạc",
    needsResearch: true,
    needsHeavyDataExtract: true,
    needsBalanceSim: true,
  },
  {
    changeId: "iss-6-world-guilds",
    title: "Frame 6: Quests, PvP 3 Chế Độ, Bang Hội & 8 Sơn Trại",
    needsResearch: true,
    needsHeavyDataExtract: false,
    needsBalanceSim: false,
  },
  {
    changeId: "iss-7-endgame",
    title: "Frame 7: Lĩnh Hội, Chuyển Sinh, Tự Sáng Tạo & Huyết Ẩn Giáo",
    needsResearch: true,
    needsHeavyDataExtract: false,
    needsBalanceSim: true,
  },
];

function sanitizeEvKey(filename: string): string {
  const stem = filename
    .replace(/\.[^.]+$/, "")
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "_")
    .replace(/^_+|_+$/g, "");
  return `ev:${stem || "upload"}`;
}

export const RoomTree: React.FC<RoomTreeProps> = ({
  rooms,
  selectedRoomId,
  loading = false,
  collapsed = false,
  onToggleCollapse,
  onOpenNewRoom,
  onSelectRoom,
  onRefresh,
}) => {
  const [search, setSearch] = useState("");
  const [statusFilter, setStatusFilter] = useState<string>("ALL");
  const [collapsedParents, setCollapsedParents] = useState<Record<string, boolean>>({});

  const { topRooms, childrenByParent } = useMemo(() => {
    const byId = new Map<string, Room>();
    for (const r of rooms) byId.set(r.id, r);

    const children = new Map<string, Room[]>();
    const tops: Room[] = [];

    const matchesFilter = (r: Room) => {
      if (statusFilter === "HITL") {
        if (r.status !== "WAITING_HITL") return false;
      } else if (statusFilter === "DONE") {
        if (r.status !== "APPROVED" && r.status !== "MERGED") return false;
      } else if (statusFilter !== "ALL" && r.status !== statusFilter) {
        return false;
      }
      if (!search.trim()) return true;
      const q = search.trim().toLowerCase();
      return (
        r.title.toLowerCase().includes(q) ||
        r.id.toLowerCase().includes(q) ||
        r.playbookId.toLowerCase().includes(q) ||
        (r.externalRefId ?? "").toLowerCase().includes(q) ||
        (r.branchName ?? "").toLowerCase().includes(q)
      );
    };

    for (const r of rooms) {
      if (r.parentRoomId && byId.has(r.parentRoomId)) {
        const list = children.get(r.parentRoomId) ?? [];
        list.push(r);
        children.set(r.parentRoomId, list);
      }
    }

    for (const [, list] of children) {
      list.sort((a, b) => a.batchOrder - b.batchOrder || a.createdAt.localeCompare(b.createdAt));
    }

    for (const r of rooms) {
      if (!r.parentRoomId || !byId.has(r.parentRoomId)) {
        const kids = children.get(r.id) ?? [];
        if (matchesFilter(r) || kids.some(matchesFilter)) {
          tops.push(r);
        }
      }
    }

    // Filter children inside matching parents only when search/status filter is active
    if (search.trim() || statusFilter !== "ALL") {
      for (const [pid, list] of children) {
        const parentMatches = byId.get(pid) ? matchesFilter(byId.get(pid)!) : false;
        if (!parentMatches) {
          children.set(pid, list.filter(matchesFilter));
        }
      }
    }

    return { topRooms: tops, childrenByParent: children };
  }, [rooms, search, statusFilter]);

  const toggleCollapse = (parentId: string, e: React.MouseEvent) => {
    e.stopPropagation();
    setCollapsedParents((prev) => ({ ...prev, [parentId]: !prev[parentId] }));
  };

  const statusLedClass = (status: string) => {
    if (status === "RUNNING" || status === "FINISHING_EARLY") {
      return "bg-[#00D4FF] shadow-[0_0_6px_#00D4FF]";
    }
    if (status === "WAITING_HITL" || status === "NEEDS_HITL") {
      return "bg-[#FF9F43]";
    }
    if (status === "APPROVED" || status === "MERGED") {
      return "bg-[#26DE81]";
    }
    if (status === "FAILED") {
      return "bg-[#FF4757]";
    }
    return "bg-[#4A6080]";
  };

  const renderRoomItem = (r: Room, isChild = false) => {
    const kids = childrenByParent.get(r.id) ?? [];
    const hasKids = kids.length > 0;
    const isCollapsed = collapsedParents[r.id] ?? false;
    const isSelected = selectedRoomId === r.id;
    const doneKids = kids.filter((k) => k.status === "APPROVED" || k.status === "MERGED").length;

    return (
      <div key={r.id} className={isChild ? "ml-2.5 border-l border-[#2B4C7E] pl-3" : ""}>
        <div
          role="button"
          tabIndex={0}
          onClick={() => onSelectRoom(r.id)}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              onSelectRoom(r.id);
            }
          }}
          className={`group relative mb-1 cursor-pointer rounded-[2px] border border-l-2 px-2.5 py-2 transition-colors ${
            isSelected
              ? "border-[#2B4C7E] border-l-[#00D4FF] bg-[var(--bg-surface-active)]"
              : "border-[var(--border-subtle)] border-l-transparent bg-[var(--bg-inset)] hover:border-[var(--border-default)] hover:bg-[var(--bg-surface-hover)]"
          }`}
        >
          <div className="flex items-start justify-between gap-1.5">
            <div className="flex min-w-0 items-start gap-1.5">
              {hasKids && (
                <button
                  type="button"
                  onClick={(e) => toggleCollapse(r.id, e)}
                  className="mt-0.5 rounded-[2px] p-0.5 text-[var(--fg-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--fg-primary)]"
                  title={isCollapsed ? "Expand child rooms" : "Collapse child rooms"}
                >
                  {isCollapsed ? (
                    <ChevronRight className="h-3.5 w-3.5" />
                  ) : (
                    <ChevronDown className="h-3.5 w-3.5" />
                  )}
                </button>
              )}
              <div className="min-w-0">
                <div className="flex items-center gap-1.5">
                  <span
                    className={`h-1.5 w-1.5 shrink-0 rounded-full ${statusLedClass(r.status)}`}
                    aria-hidden="true"
                  />
                  {isChild && (
                    <span className="wm-tabular text-[10px] text-[var(--fg-tertiary)]">
                      #{r.batchOrder + 1}
                    </span>
                  )}
                  <span
                    className="truncate text-[12px] font-semibold text-[var(--fg-primary)]"
                    title={r.title}
                  >
                    {r.title}
                  </span>
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-1">
                  <span className="inline-flex items-center rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]">
                    {r.playbookId}
                  </span>
                  {hasKids && (
                    <span className="inline-flex items-center gap-1 rounded-[2px] border border-[#00D4FF]/30 bg-[#00D4FF]/10 px-1.5 py-0.5 wm-tabular text-[10px] text-[#00D4FF]">
                      <Layers className="h-2.5 w-2.5" />
                      {doneKids}/{kids.length}
                    </span>
                  )}
                  {r.branchName && (
                    <span
                      className="inline-flex max-w-[128px] items-center gap-1 truncate rounded-[2px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]"
                      title={r.branchName}
                    >
                      <GitBranch className="h-2.5 w-2.5 shrink-0 text-[#26DE81]" />
                      <span className="truncate">{r.branchName}</span>
                    </span>
                  )}
                </div>
              </div>
            </div>

            <span
              className={`shrink-0 rounded-[2px] border px-1.5 py-0.5 font-mono text-[9.5px] font-semibold uppercase tracking-[0.05em] ${statusPillClass(
                r.status
              )}`}
            >
              {r.status}
            </span>
          </div>

          <div className="mt-1.5 flex items-center justify-between wm-tabular text-[10px] text-[var(--fg-tertiary)]">
            <span className="truncate">{r.externalRefId || r.id}</span>
            <span className="shrink-0">{formatRelativeTime(r.updatedAt)}</span>
          </div>
        </div>

        {hasKids && !isCollapsed && (
          <div className="mt-0.5 space-y-0.5">
            {kids.map((child) => renderRoomItem(child, true))}
          </div>
        )}
      </div>
    );
  };

  if (collapsed) {
    return (
      <aside
        aria-label="War Rooms navigation (collapsed)"
        className="flex h-full w-[52px] shrink-0 flex-col items-center border-r border-[var(--border-default)] bg-[var(--bg-surface)] transition-[width] duration-150"
      >
        <div className="flex w-full flex-col items-center gap-1 border-b border-[var(--border-subtle)] py-2">
          {onToggleCollapse && (
            <button
              type="button"
              onClick={onToggleCollapse}
              className="inline-flex h-7 w-8 items-center justify-center rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
              title="Expand Room Rail ([)"
              aria-label="Expand Room Rail"
              aria-expanded={false}
            >
              <PanelLeftOpen className="h-3.5 w-3.5" />
            </button>
          )}
          <button
            type="button"
            onClick={onOpenNewRoom}
            className="inline-flex h-7 w-8 items-center justify-center rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/12 text-[#00D4FF] hover:bg-[#00D4FF]/20"
            title="New War-Room"
            aria-label="New War-Room"
          >
            <Plus className="h-3.5 w-3.5" />
          </button>
        </div>

        <div className="flex flex-1 flex-col items-center gap-1.5 overflow-y-auto py-2">
          {rooms.map((r, idx) => {
            const active = selectedRoomId === r.id;
            return (
              <button
                key={r.id}
                type="button"
                onClick={() => onSelectRoom(r.id)}
                title={`${r.title} (${r.status})`}
                className={`flex h-9 w-9 shrink-0 flex-col items-center justify-center gap-0.5 rounded-[2px] border wm-tabular text-[10px] font-bold transition-colors ${
                  active
                    ? "border-[#00D4FF] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                    : "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-default)] hover:bg-[var(--bg-surface-hover)]"
                }`}
              >
                <span className={`h-1.5 w-1.5 rounded-full ${statusLedClass(r.status)}`} />
                <span>R{idx + 1}</span>
              </button>
            );
          })}
        </div>

        <div className="flex w-full justify-center border-t border-[var(--border-subtle)] py-1.5">
          <kbd
            className="rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1 font-mono text-[9.5px] text-[var(--fg-tertiary)]"
            title="Press [ to expand rail"
          >
            [
          </kbd>
        </div>
      </aside>
    );
  }

  return (
    <aside
      aria-label="War Rooms navigation"
      className="flex h-full w-[264px] shrink-0 flex-col border-r border-[var(--border-default)] bg-[var(--bg-surface)] transition-[width] duration-150"
    >
      <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-3 py-2">
        <div className="flex items-center gap-2">
          <span className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
            WAR ROOMS
          </span>
        </div>
        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={onOpenNewRoom}
            className="inline-flex h-6 items-center gap-1 rounded-[2px] border border-[#00D4FF]/35 bg-[#00D4FF]/12 px-2 font-mono text-[10.5px] font-semibold text-[#00D4FF] transition-colors hover:bg-[#00D4FF]/20"
          >
            <Plus className="h-3 w-3" />
            <span>New</span>
          </button>
          <button
            type="button"
            onClick={onRefresh}
            disabled={loading}
            className="inline-flex h-6 w-6 items-center justify-center rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)] disabled:opacity-50"
            title="Refresh rooms"
            aria-label="Refresh rooms"
          >
            <RefreshCw className={`h-3 w-3 ${loading ? "animate-spin" : ""}`} />
          </button>
          {onToggleCollapse && (
            <button
              type="button"
              onClick={onToggleCollapse}
              className="inline-flex h-6 w-6 items-center justify-center rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
              title="Collapse Room Rail ([)"
              aria-label="Collapse Room Rail"
              aria-expanded={true}
            >
              <PanelLeftClose className="h-3 w-3" />
            </button>
          )}
        </div>
      </div>

      <div className="space-y-2 border-b border-[var(--border-subtle)] px-3 py-2">
        <div className="relative flex items-center">
          <Search className="pointer-events-none absolute left-2 h-3 w-3 text-[var(--fg-tertiary)]" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Filter rooms, branch..."
            className="h-[30px] w-full rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] pl-7 pr-6 text-[12px] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[#00D4FF] focus:outline-none"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch("")}
              className="absolute right-1.5 inline-flex h-5 w-5 items-center justify-center rounded-[2px] text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
              aria-label="Clear room search"
            >
              <X className="h-3 w-3" />
            </button>
          )}
        </div>
        <div className="grid grid-cols-5 gap-1">
          {[
            { id: "ALL", label: "ALL" },
            { id: "RUNNING", label: "RUN" },
            { id: "HITL", label: "HITL" },
            { id: "DONE", label: "DONE" },
            { id: "FAILED", label: "FAIL" },
          ].map((st) => (
            <button
              key={st.id}
              type="button"
              onClick={() => setStatusFilter(st.id)}
              className={`h-6 rounded-[2px] border px-1 font-mono text-[9.5px] font-semibold tracking-[0.03em] transition-colors ${
                statusFilter === st.id
                  ? "border-[#00D4FF] bg-[var(--bg-surface-active)] text-[#00D4FF]"
                  : "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
              }`}
            >
              {st.label}
            </button>
          ))}
        </div>
      </div>

      <div className="flex-1 overflow-y-auto p-2">
        {topRooms.length === 0 ? (
          <div className="mt-6 flex flex-col items-center justify-center rounded-[4px] border border-dashed border-[var(--border-default)] px-4 py-6 text-center">
            <Layers className="mb-2 h-6 w-6 text-[var(--fg-tertiary)]" />
            <p className="text-xs font-medium text-[var(--fg-secondary)]">No rooms match filter</p>
            <p className="mt-1 text-[11px] text-[var(--fg-tertiary)]">
              Create a room from Local Git Repo, GitHub Issue/PR, CRM Deal, or Manual intake.
            </p>
          </div>
        ) : (
          topRooms.map((r) => renderRoomItem(r, false))
        )}
      </div>

      <div className="flex items-center justify-between border-t border-[var(--border-subtle)] px-3 py-1.5 font-mono text-[10px] text-[var(--fg-tertiary)]">
        <span className="wm-tabular">{rooms.length} ROOMS</span>
        <kbd
          className="rounded-[2px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1 text-[9.5px]"
          title="Press [ to toggle rail"
        >
          [
        </kbd>
      </div>
    </aside>
  );
};

interface IntakeModalProps {
  playbooks: Playbook[];
  initialPlaybookId?: string;
  initialTab?: IntakeTab;
  onClose: () => void;
  onCreated: (res: CreateRoomResponse) => void;
}

export const IntakeModal: React.FC<IntakeModalProps> = ({
  playbooks,
  initialPlaybookId,
  initialTab,
  onClose,
  onCreated,
}) => {
  const [tab, setTab] = useState<IntakeTab>(initialTab ?? "local_repo");
  const [playbookId, setPlaybookId] = useState<string>(
    initialPlaybookId || playbooks[0]?.id || ""
  );
  const [title, setTitle] = useState("");
  const [autoStart, setAutoStart] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Local Git Repo state
  const [repoPath, setRepoPath] = useState("");
  const [baseBranch, setBaseBranch] = useState("main");
  const [docPathsText, setDocPathsText] = useState("");
  const [localPrompt, setLocalPrompt] = useState("");
  const [batchItems, setBatchItems] = useState<BatchIntakeItem[]>([]);

  // GitHub state
  const [ghKind, setGhKind] = useState<"github_issue" | "github_pr">("github_issue");
  const [ghRef, setGhRef] = useState("");
  const [ghRepoPath, setGhRepoPath] = useState("");
  const [ghBranch, setGhBranch] = useState("main");
  const [ghPrompt, setGhPrompt] = useState("");

  // CRM Deal state
  const [deals, setDeals] = useState<CrmDeal[]>([]);
  const [dealsLoading, setDealsLoading] = useState(false);
  const [dealsError, setDealsError] = useState<string | null>(null);
  const [selectedDealId, setSelectedDealId] = useState<string>("");
  const [crmMezonChannel, setCrmMezonChannel] = useState("");
  const [crmNote, setCrmNote] = useState("");

  // Manual + File Upload state
  const [manualPrompt, setManualPrompt] = useState("");
  const [manualEvKey, setManualEvKey] = useState("ev:manual_brief");
  const [manualFiles, setManualFiles] = useState<PendingUploadFile[]>([]);

  useEffect(() => {
    if (!playbookId && playbooks.length > 0 && playbooks[0]) {
      setPlaybookId(playbooks[0].id);
    }
  }, [playbooks, playbookId]);

  const loadDeals = async () => {
    setDealsLoading(true);
    setDealsError(null);
    try {
      const res = await api.getCrmDeals();
      setDeals(res.deals ?? []);
    } catch (err) {
      setDealsError(err instanceof Error ? err.message : "Failed to load CRM deals");
    } finally {
      setDealsLoading(false);
    }
  };

  useEffect(() => {
    if (tab === "crm_deal" && deals.length === 0 && !dealsLoading) {
      void loadDeals();
    }
  }, [tab]);

  const applyTdahPreset = () => {
    const worktreePlaybook =
      playbooks.find((p) => p.workspaceMode === "git_worktree" && p.batch) ??
      playbooks.find((p) => p.workspaceMode === "git_worktree");
    if (worktreePlaybook) {
      setPlaybookId(worktreePlaybook.id);
    }
    if (!title.trim()) {
      setTitle("TDAH Pure .NET Engine — 7-Frame Batch");
    }
    if (!repoPath.trim()) {
      setRepoPath("/path/to/tdah-mezon-dotnet");
    }
    setBaseBranch("main");
    setBatchItems(TDAH_SEVEN_FRAMES.map((item) => ({ ...item })));
  };

  const handleSelectDeal = (deal: CrmDeal) => {
    setSelectedDealId(deal.id);
    setTitle(`${deal.title} (${deal.clientName})`);
    setCrmMezonChannel(deal.mezonChannelId || "");
    const matchingPb = playbooks.find(
      (p) =>
        p.workspaceMode === "scratch_ro" &&
        (deal.kind.toLowerCase().includes("resource")
          ? p.evidenceProfile?.includes("resource")
          : p.evidenceProfile?.includes("project"))
    );
    if (matchingPb) {
      setPlaybookId(matchingPb.id);
    }
  };

  const handleFilesSelected = (files: FileList | null) => {
    if (!files) return;
    const additions: PendingUploadFile[] = Array.from(files).map((f, idx) => ({
      id: `${Date.now()}-${idx}-${f.name}`,
      file: f,
      evKey: sanitizeEvKey(f.name),
      title: f.name,
    }));
    setManualFiles((prev) => [...prev, ...additions]);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    if (!playbookId) {
      setError("Please select a playbook.");
      return;
    }

    let payload: CreateRoomPayload;
    const trimmedTitle = title.trim();

    if (tab === "local_repo") {
      if (!repoPath.trim()) {
        setError("Local Git Repo path is required.");
        return;
      }
      const docs = docPathsText
        .split("\n")
        .map((s) => s.trim())
        .filter(Boolean);
      payload = {
        playbookId,
        title: trimmedTitle || `Repo: ${repoPath.trim().split("/").pop() || "local"}`,
        externalRefType: "local_repo",
        externalRefId: repoPath.trim(),
        repoPath: repoPath.trim(),
        baseBranch: baseBranch.trim() || "main",
        prompt: localPrompt.trim() || undefined,
        docPaths: docs.length > 0 ? docs : undefined,
        batchItems: batchItems.length > 0 ? batchItems : undefined,
        autoStart,
      };
    } else if (tab === "github") {
      if (!ghRef.trim()) {
        setError("GitHub Issue/PR reference (e.g. owner/repo#15) is required.");
        return;
      }
      payload = {
        playbookId,
        title: trimmedTitle || `GitHub ${ghKind === "github_pr" ? "PR" : "Issue"} ${ghRef.trim()}`,
        externalRefType: ghKind,
        externalRefId: ghRef.trim(),
        repoPath: ghRepoPath.trim() || undefined,
        baseBranch: ghBranch.trim() || "main",
        prompt: ghPrompt.trim() || undefined,
        autoStart,
      };
    } else if (tab === "crm_deal") {
      if (!selectedDealId.trim()) {
        setError("Please pick a CRM Deal or enter a Deal ID.");
        return;
      }
      payload = {
        playbookId,
        title: trimmedTitle || `CRM Deal #${selectedDealId.trim()}`,
        externalRefType: "ncc_crm_deal",
        externalRefId: selectedDealId.trim(),
        mezonChannelId: crmMezonChannel.trim() || undefined,
        prompt: crmNote.trim() || undefined,
        autoStart,
      };
    } else {
      if (!trimmedTitle && !manualPrompt.trim() && manualFiles.length === 0) {
        setError("Provide a title, prompt, or attach at least one evidence file.");
        return;
      }
      const deferStartForUploads = autoStart && manualFiles.length > 0;
      payload = {
        playbookId,
        title: trimmedTitle || "Manual War-Room",
        externalRefType: "manual",
        prompt: manualPrompt.trim() || undefined,
        autoStart: deferStartForUploads ? false : autoStart,
      };
    }

    setSubmitting(true);
    try {
      const created = await api.createRoom(payload);

      if (tab === "manual") {
        if (manualPrompt.trim()) {
          await api.addEvidenceJson(created.room.id, {
            evKey: manualEvKey.trim() || "ev:manual_brief",
            title: "Manual Brief / Context",
            contentText: manualPrompt.trim(),
            sourceKind: "user_note",
          });
        }
        for (const item of manualFiles) {
          await api.uploadEvidenceFile(
            created.room.id,
            item.file,
            item.evKey.trim() || sanitizeEvKey(item.file.name),
            item.title.trim() || item.file.name
          );
        }
        if (autoStart && manualFiles.length > 0 && !created.run) {
          const started = await api.startRun(created.room.id);
          created.run = started.run;
        }
      }

      onCreated(created);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create room");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-[#03060F]/80 p-4 backdrop-blur-xs"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-[4px] border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-[var(--shadow-modal)]">
        <div className="flex items-center justify-between border-b border-[var(--border-default)] bg-[var(--bg-elevated)] px-4 py-3">
          <div>
            <div className="font-mono text-[10px] font-bold uppercase tracking-[0.08em] text-[var(--fg-secondary)]">
              SPAWN ISOLATED WAR-ROOM
            </div>
            <h2 className="mt-0.5 text-sm font-bold text-[var(--fg-primary)]">
              New Multi-Source Intake Room
            </h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="grid grid-cols-4 border-b border-zinc-800 bg-zinc-900/60">
          {(
            [
              { id: "local_repo", label: "Local Git Repo", icon: FolderGit2 },
              { id: "github", label: "GitHub Issue/PR", icon: GitPullRequest },
              { id: "crm_deal", label: "CRM Deal #", icon: Briefcase },
              { id: "manual", label: "Manual + Upload", icon: FilePlus2 },
            ] as const
          ).map((item) => {
            const Icon = item.icon;
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => {
                  setTab(item.id);
                  setError(null);
                }}
                className={`flex items-center justify-center gap-1.5 border-b-2 px-3 py-2.5 text-xs font-medium transition-colors ${
                  active
                    ? "border-sky-400 bg-zinc-950 text-sky-300"
                    : "border-transparent text-zinc-400 hover:bg-zinc-900 hover:text-zinc-200"
                }`}
              >
                <Icon className="h-3.5 w-3.5" />
                <span>{item.label}</span>
              </button>
            );
          })}
        </div>

        <form onSubmit={handleSubmit} className="flex flex-1 flex-col overflow-hidden">
          <div className="flex-1 space-y-4 overflow-y-auto p-4">
            {/* Common Playbook & Title row */}
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label className="mb-1 block text-[11px] font-semibold uppercase tracking-wider text-zinc-400">
                  Playbook
                </label>
                <select
                  value={playbookId}
                  onChange={(e) => setPlaybookId(e.target.value)}
                  className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                >
                  {playbooks.map((pb) => (
                    <option key={pb.id} value={pb.id}>
                      {pb.name} ({pb.id})
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="mb-1 block text-[11px] font-semibold uppercase tracking-wider text-zinc-400">
                  Room Title
                </label>
                <input
                  type="text"
                  value={title}
                  onChange={(e) => setTitle(e.target.value)}
                  placeholder="Optional — auto-derived from source if empty"
                  className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 placeholder:text-zinc-500 focus:border-sky-500 focus:outline-none"
                />
              </div>
            </div>

            {tab === "local_repo" && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-900/50 px-3 py-2">
                  <div className="text-[11px] text-zinc-400">
                    Standalone <span className="font-mono text-zinc-200">git_worktree</span> factory
                    mode. Supports sequential batch child rooms.
                  </div>
                  <button
                    type="button"
                    onClick={applyTdahPreset}
                    className="inline-flex items-center gap-1.5 rounded border border-violet-500/40 bg-violet-500/15 px-2.5 py-1 text-xs font-semibold text-violet-300 transition-colors hover:bg-violet-500/25"
                  >
                    <Sparkles className="h-3.5 w-3.5" />
                    <span>Load TDAH 7-Frame Preset</span>
                  </button>
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="sm:col-span-2">
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Local Repository Path *
                    </label>
                    <input
                      type="text"
                      value={repoPath}
                      onChange={(e) => setRepoPath(e.target.value)}
                      placeholder="/path/to/your-repo"
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Base Branch
                    </label>
                    <input
                      type="text"
                      value={baseBranch}
                      onChange={(e) => setBaseBranch(e.target.value)}
                      placeholder="main"
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Canon / Spec Docs to Normalize (one path per line: .doc/.docx/.pdf/.md)
                    </label>
                    <textarea
                      rows={3}
                      value={docPathsText}
                      onChange={(e) => setDocPathsText(e.target.value)}
                      placeholder={"docs/TDAH_Version1.01.doc\nREADME.md"}
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Additional Directives / Change Scope
                    </label>
                    <textarea
                      rows={3}
                      value={localPrompt}
                      onChange={(e) => setLocalPrompt(e.target.value)}
                      placeholder="Optional task instructions or change ID notes..."
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                </div>

                <div className="rounded border border-zinc-800 bg-zinc-900/40 p-2.5">
                  <div className="mb-2 flex items-center justify-between">
                    <span className="text-[11px] font-semibold uppercase tracking-wider text-zinc-300">
                      Sequential Batch Items ({batchItems.length})
                    </span>
                    <div className="flex items-center gap-2">
                      {batchItems.length > 0 && (
                        <button
                          type="button"
                          onClick={() => setBatchItems([])}
                          className="text-[11px] text-zinc-400 hover:text-rose-300"
                        >
                          Clear batch
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() =>
                          setBatchItems((prev) => [
                            ...prev,
                            {
                              changeId: `change-${prev.length + 1}`,
                              title: `Frame ${prev.length + 1}`,
                              needsResearch: false,
                              needsHeavyDataExtract: false,
                              needsBalanceSim: false,
                            },
                          ])
                        }
                        className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-800 px-2 py-0.5 text-[11px] text-zinc-200 hover:bg-zinc-700"
                      >
                        <Plus className="h-3 w-3" /> Add Frame
                      </button>
                    </div>
                  </div>
                  {batchItems.length === 0 ? (
                    <p className="text-[11px] text-zinc-500">
                      Empty = Single Room. Add frames or click &quot;Load TDAH 7-Frame Preset&quot; for a Batch Parent → Child Rooms pipeline.
                    </p>
                  ) : (
                    <div className="max-h-48 space-y-1.5 overflow-y-auto pr-1">
                      {batchItems.map((item, idx) => (
                        <div
                          key={idx}
                          className="grid grid-cols-12 items-center gap-1.5 rounded border border-zinc-800 bg-zinc-950/70 p-1.5"
                        >
                          <input
                            type="text"
                            value={item.changeId}
                            onChange={(e) =>
                              setBatchItems((prev) =>
                                prev.map((it, i) =>
                                  i === idx ? { ...it, changeId: e.target.value } : it
                                )
                              )
                            }
                            placeholder="change-id"
                            className="col-span-4 rounded border border-zinc-800 bg-zinc-900 px-1.5 py-1 font-mono text-[11px] text-zinc-100"
                          />
                          <input
                            type="text"
                            value={item.title}
                            onChange={(e) =>
                              setBatchItems((prev) =>
                                prev.map((it, i) =>
                                  i === idx ? { ...it, title: e.target.value } : it
                                )
                              )
                            }
                            placeholder="Title"
                            className="col-span-4 rounded border border-zinc-800 bg-zinc-900 px-1.5 py-1 text-[11px] text-zinc-100"
                          />
                          <div className="col-span-3 flex items-center justify-around text-[10px] text-zinc-400">
                            <label className="flex items-center gap-1" title="needs_research">
                              <input
                                type="checkbox"
                                checked={!!item.needsResearch}
                                onChange={(e) =>
                                  setBatchItems((prev) =>
                                    prev.map((it, i) =>
                                      i === idx ? { ...it, needsResearch: e.target.checked } : it
                                    )
                                  )
                                }
                              />
                              <span>Res</span>
                            </label>
                            <label className="flex items-center gap-1" title="needs_heavy_data_extract">
                              <input
                                type="checkbox"
                                checked={!!item.needsHeavyDataExtract}
                                onChange={(e) =>
                                  setBatchItems((prev) =>
                                    prev.map((it, i) =>
                                      i === idx
                                        ? { ...it, needsHeavyDataExtract: e.target.checked }
                                        : it
                                    )
                                  )
                                }
                              />
                              <span>Data</span>
                            </label>
                            <label className="flex items-center gap-1" title="needs_balance_sim">
                              <input
                                type="checkbox"
                                checked={!!item.needsBalanceSim}
                                onChange={(e) =>
                                  setBatchItems((prev) =>
                                    prev.map((it, i) =>
                                      i === idx ? { ...it, needsBalanceSim: e.target.checked } : it
                                    )
                                  )
                                }
                              />
                              <span>Sim</span>
                            </label>
                          </div>
                          <button
                            type="button"
                            onClick={() =>
                              setBatchItems((prev) => prev.filter((_, i) => i !== idx))
                            }
                            className="col-span-1 flex justify-center text-zinc-500 hover:text-rose-400"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            )}

            {tab === "github" && (
              <div className="space-y-3">
                <div className="flex items-center gap-3">
                  <label className="flex items-center gap-1.5 text-xs text-zinc-200">
                    <input
                      type="radio"
                      checked={ghKind === "github_issue"}
                      onChange={() => setGhKind("github_issue")}
                    />
                    <span>GitHub Issue</span>
                  </label>
                  <label className="flex items-center gap-1.5 text-xs text-zinc-200">
                    <input
                      type="radio"
                      checked={ghKind === "github_pr"}
                      onChange={() => setGhKind("github_pr")}
                    />
                    <span>GitHub Pull Request</span>
                  </label>
                </div>

                <div>
                  <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                    Issue / PR Reference or URL *
                  </label>
                  <input
                    type="text"
                    value={ghRef}
                    onChange={(e) => setGhRef(e.target.value)}
                    placeholder="owner/repo#15 or https://github.com/owner/repo/issues/15"
                    className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                  />
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="sm:col-span-2">
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Local Clone / Repo Path (optional)
                    </label>
                    <input
                      type="text"
                      value={ghRepoPath}
                      onChange={(e) => setGhRepoPath(e.target.value)}
                      placeholder="Leave blank to use bare-repo cache"
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Base Branch
                    </label>
                    <input
                      type="text"
                      value={ghBranch}
                      onChange={(e) => setGhBranch(e.target.value)}
                      placeholder="main"
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                </div>

                <div>
                  <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                    War-Room Instructions (optional)
                  </label>
                  <textarea
                    rows={3}
                    value={ghPrompt}
                    onChange={(e) => setGhPrompt(e.target.value)}
                    placeholder="Optional guidance for agents inspecting this Issue/PR..."
                    className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                  />
                </div>
              </div>
            )}

            {tab === "crm_deal" && (
              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <span className="text-xs font-medium text-zinc-300">
                    Select CRM Deal (`ncc-crm-v2` / Mock Fixtures)
                  </span>
                  <button
                    type="button"
                    onClick={loadDeals}
                    disabled={dealsLoading}
                    className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 text-[11px] text-zinc-300 hover:bg-zinc-800"
                  >
                    <RefreshCw className={`h-3 w-3 ${dealsLoading ? "animate-spin" : ""}`} />
                    <span>Reload</span>
                  </button>
                </div>

                {dealsError && (
                  <div className="rounded border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-300">
                    {dealsError}
                  </div>
                )}

                <div className="max-h-44 space-y-1.5 overflow-y-auto pr-1">
                  {dealsLoading ? (
                    <div className="flex items-center justify-center py-6 text-xs text-zinc-400">
                      <Loader2 className="mr-2 h-4 w-4 animate-spin" /> Loading CRM deals...
                    </div>
                  ) : deals.length === 0 ? (
                    <div className="rounded border border-zinc-800 bg-zinc-900/50 p-3 text-xs text-zinc-500">
                      No deals returned. You can enter a Deal ID manually below.
                    </div>
                  ) : (
                    deals.map((d) => {
                      const selected = selectedDealId === d.id;
                      return (
                        <button
                          key={d.id}
                          type="button"
                          onClick={() => handleSelectDeal(d)}
                          className={`w-full rounded border p-2.5 text-left transition-colors ${
                            selected
                              ? "border-sky-500/60 bg-sky-950/35"
                              : "border-zinc-800 bg-zinc-900/60 hover:border-zinc-700"
                          }`}
                        >
                          <div className="flex items-center justify-between gap-2">
                            <span className="text-xs font-semibold text-zinc-100">
                              #{d.id} — {d.title}
                            </span>
                            <div className="flex items-center gap-1.5">
                              <span className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                                {d.kind}
                              </span>
                              <span className="rounded border border-emerald-500/30 bg-emerald-500/10 px-1.5 py-0.5 font-mono text-[10px] text-emerald-300">
                                {d.valueUsd.toLocaleString()} {d.currency}
                              </span>
                            </div>
                          </div>
                          <div className="mt-1 flex items-center gap-3 text-[11px] text-zinc-400">
                            <span>Client: {d.clientName}</span>
                            <span>Stage: {d.stage}</span>
                            {d.mezonChannelId && (
                              <span className="font-mono text-zinc-500">
                                Mezon: {d.mezonChannelId}
                              </span>
                            )}
                          </div>
                          {d.summary && (
                            <p className="mt-1 line-clamp-2 text-[11px] text-zinc-400">
                              {d.summary}
                            </p>
                          )}
                        </button>
                      );
                    })
                  )}
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div>
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      CRM Deal ID *
                    </label>
                    <input
                      type="text"
                      value={selectedDealId}
                      onChange={(e) => setSelectedDealId(e.target.value)}
                      placeholder="42"
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Mezon Channel ID (optional)
                    </label>
                    <input
                      type="text"
                      value={crmMezonChannel}
                      onChange={(e) => setCrmMezonChannel(e.target.value)}
                      placeholder="mezon_ch_..."
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                </div>

                <div>
                  <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                    Additional Mezon Thread / Context Notes (optional)
                  </label>
                  <textarea
                    rows={3}
                    value={crmNote}
                    onChange={(e) => setCrmNote(e.target.value)}
                    placeholder="Paste Mezon thread messages or client notes if not pulled via mework..."
                    className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                  />
                </div>
              </div>
            )}

            {tab === "manual" && (
              <div className="space-y-3">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="sm:col-span-2">
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Initial Prompt / Raw Brief
                    </label>
                    <textarea
                      rows={4}
                      value={manualPrompt}
                      onChange={(e) => setManualPrompt(e.target.value)}
                      placeholder="Paste requirements, JD, chat logs, or instructions..."
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                      Brief Evidence Key
                    </label>
                    <input
                      type="text"
                      value={manualEvKey}
                      onChange={(e) => setManualEvKey(e.target.value)}
                      className="w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                    />
                    <p className="mt-1 text-[10px] text-zinc-500">
                      Stored in Evidence Pack so agents can cite [{manualEvKey || "ev:manual_brief"}].
                    </p>
                  </div>
                </div>

                <div>
                  <label className="mb-1 block text-[11px] font-medium text-zinc-400">
                    Attach Evidence Files (.md, .txt, .pdf, .docx, .doc, .json)
                  </label>
                  <label className="flex cursor-pointer flex-col items-center justify-center rounded-md border border-dashed border-zinc-700 bg-zinc-900/40 px-4 py-4 text-center transition-colors hover:border-sky-500/60 hover:bg-zinc-900/80">
                    <Upload className="mb-1.5 h-5 w-5 text-zinc-400" />
                    <span className="text-xs font-medium text-zinc-200">
                      Click to select files or drop here
                    </span>
                    <span className="mt-0.5 text-[10px] text-zinc-500">
                      Uploaded directly to Evidence Pack via multipart/form-data
                    </span>
                    <input
                      type="file"
                      multiple
                      accept=".md,.txt,.pdf,.docx,.doc,.json,.yaml,.yml,.csv"
                      onChange={(e) => handleFilesSelected(e.target.files)}
                      className="hidden"
                    />
                  </label>

                  {manualFiles.length > 0 && (
                    <div className="mt-2 space-y-1.5">
                      {manualFiles.map((mf) => (
                        <div
                          key={mf.id}
                          className="grid grid-cols-12 items-center gap-2 rounded border border-zinc-800 bg-zinc-900/60 px-2 py-1.5"
                        >
                          <span className="col-span-4 truncate font-mono text-[11px] text-zinc-300">
                            {mf.file.name}
                          </span>
                          <input
                            type="text"
                            value={mf.evKey}
                            onChange={(e) =>
                              setManualFiles((prev) =>
                                prev.map((x) =>
                                  x.id === mf.id ? { ...x, evKey: e.target.value } : x
                                )
                              )
                            }
                            placeholder="ev:key"
                            className="col-span-4 rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 font-mono text-[11px] text-cyan-300"
                          />
                          <input
                            type="text"
                            value={mf.title}
                            onChange={(e) =>
                              setManualFiles((prev) =>
                                prev.map((x) =>
                                  x.id === mf.id ? { ...x, title: e.target.value } : x
                                )
                              )
                            }
                            placeholder="Title"
                            className="col-span-3 rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 text-[11px] text-zinc-200"
                          />
                          <button
                            type="button"
                            onClick={() =>
                              setManualFiles((prev) => prev.filter((x) => x.id !== mf.id))
                            }
                            className="col-span-1 flex justify-center text-zinc-500 hover:text-rose-400"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            )}

            {error && (
              <div className="rounded border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-300">
                {error}
              </div>
            )}
          </div>

          <div className="flex items-center justify-between border-t border-zinc-800 bg-zinc-900/60 px-4 py-3">
            <label className="flex items-center gap-2 text-xs text-zinc-300">
              <input
                type="checkbox"
                checked={autoStart}
                onChange={(e) => setAutoStart(e.target.checked)}
                className="rounded border-zinc-700 bg-zinc-900"
              />
              <span>Start DAG execution immediately</span>
            </label>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={onClose}
                className="rounded border border-zinc-700 bg-zinc-900 px-3 py-1.5 text-xs font-medium text-zinc-300 hover:bg-zinc-800"
              >
                Cancel
              </button>
              <button
                type="submit"
                disabled={submitting}
                className="inline-flex items-center gap-1.5 rounded border border-sky-500/50 bg-sky-500/20 px-4 py-1.5 text-xs font-semibold text-sky-200 hover:bg-sky-500/30 disabled:opacity-50"
              >
                {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                <span>Create War-Room</span>
              </button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
};
