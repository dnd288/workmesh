import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUp,
  Briefcase,
  Check,
  Eye,
  FilePlus2,
  FolderGit2,
  GitPullRequest,
  LayoutGrid,
  Loader2,
  Paperclip,
  PenLine,
  Plus,
  RefreshCw,
  Sparkles,
  Trash2,
  Type,
  Upload,
  X,
} from "lucide-react";
import { api } from "../lib/api";
import type {
  BatchIntakeItem,
  CreateRoomPayload,
  CreateRoomResponse,
  CrmDeal,
  Playbook,
} from "../types";
import { RichText } from "./RichText";

export type IntakeTab = "local_repo" | "github" | "crm_deal" | "manual";

export interface IntakeLaunchRequest {
  nonce: number;
  playbookId?: string;
  tab?: IntakeTab;
}

interface PendingUploadFile {
  id: string;
  file: File;
  evKey: string;
  title: string;
}

interface NewChatCanvasProps {
  playbooks: Playbook[];
  initialPlaybookId?: string;
  initialTab?: IntakeTab;
  onCreated: (res: CreateRoomResponse) => void;
  onOpenLaunchpad?: () => void;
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

function buildDealMarkdownSummary(deal: CrmDeal): string {
  const lines = [
    `## CRM Deal #${deal.id} — ${deal.title}`,
    "",
    `- **Client:** ${deal.clientName}`,
    `- **Type / Stage:** ${deal.kind} · ${deal.stage}`,
    `- **Budget:** ${deal.valueUsd.toLocaleString()} ${deal.currency}`,
  ];
  if (deal.mezonChannelId) {
    lines.push(`- **Mezon Channel:** \`${deal.mezonChannelId}\``);
  }
  if (deal.summary?.trim()) {
    lines.push("", deal.summary.trim());
  }
  return lines.join("\n");
}

function deriveTitleFromPrompt(prompt: string): string {
  for (const raw of prompt.split("\n")) {
    const cleaned = raw
      .trim()
      .replace(/^#{1,6}\s+/, "")
      .replace(/^[-*+]\s+(?:\[[ xX]\]\s+)?/, "")
      .replace(/^\d+\.\s+/, "")
      .replace(/\*\*([^*]+)\*\*/g, "$1")
      .replace(/`([^`]+)`/g, "$1")
      .trim();
    if (cleaned) {
      return cleaned.length <= 72 ? cleaned : `${cleaned.slice(0, 71).trimEnd()}…`;
    }
  }
  return "";
}

function starterPromptsForPlaybook(pb?: Playbook): Array<{ label: string; text: string }> {
  const id = pb?.id ?? "";
  if (id.includes("project-deal")) {
    return [
      {
        label: "Analyze enterprise proposal",
        text: "## Proposal Brief\n- Client needs a multi-tenant workflow portal with SSO & audit trails\n- Deliver WBS, architecture options, timeline, and open risk assumptions\n- Highlight `[NEED_VERIFY]` items for presales call",
      },
      {
        label: "Review scope & timeline risk",
        text: "## Scope Sanity Check\nEvaluate delivery feasibility in 8 weeks with 1 Tech Lead + 2 Fullstack engineers, listing hard constraints and MVP cuts.",
      },
      {
        label: "Draft executive SOW",
        text: "## Executive SOW\nSummarize scope boundaries, SLA expectations, and integration milestones ready for `.docx` export.",
      },
    ];
  }
  if (id.includes("resource-cv")) {
    return [
      {
        label: "Match & enrich Python/AI devs",
        text: "## Resource Request\nNeed **2 Senior Python / AI Engineers** (FastAPI, RAG evaluation, vector indexing, AWS).\n\n- Enrich matched CVs strictly from verified candidate facts\n- Produce structured interview verification questions",
      },
      {
        label: "Audit CV claims vs evidence",
        text: "## Strict Evidence Check\nFlag any unverified skills or metrics with `[NEED_VERIFY]` and suggest targeted technical probe questions.",
      },
      {
        label: "Prepare client shortlist",
        text: "## Candidate Shortlist Brief\nRank top 3 matching internal engineers with strengths, gaps, and readiness notes.",
      },
    ];
  }
  if (id.includes("supervisor") || pb?.stages.some((s) => s.kind === "supervisor")) {
    return [
      {
        label: "Design & implement feature",
        text: "## Feature Task\nAnalyze requirements, delegate implementation + tests across specialist roles, run System 0 checks, and summarize diff for HITL merge.",
      },
      {
        label: "Investigate & fix bug",
        text: "## Bug Hunt\nReproduce the root cause, write a regression test first, verify green test suite via `run-gate`, and present fix summary.",
      },
      {
        label: "Architecture + security audit",
        text: "## Focused Code Audit\nReview changed packages for race conditions, error handling, and API backwards compatibility.",
      },
    ];
  }
  return [
    {
      label: "Start a multi-agent task",
      text: "## Task Objective\nDescribe requirements, target constraints, and expected verification outputs using Markdown.",
    },
    {
      label: "Audit repository module",
      text: "## Technical Audit\nAttach a local git repository or GitHub PR via **+ Context**, run tests, and produce a concise review report.",
    },
    {
      label: "Summarize brief & plan",
      text: "## Plan & Deliverables\n- Clarify core acceptance criteria\n- Identify key technical risks\n- Propose crisp phased execution steps",
    },
  ];
}

export const NewChatCanvas: React.FC<NewChatCanvasProps> = ({
  playbooks,
  initialPlaybookId,
  initialTab,
  onCreated,
  onOpenLaunchpad,
}) => {
  const [playbookId, setPlaybookId] = useState<string>(
    initialPlaybookId || playbooks[0]?.id || ""
  );
  const [contextTab, setContextTab] = useState<IntakeTab>(initialTab ?? "local_repo");
  const [contextOpen, setContextOpen] = useState(false);

  const [showTitleInput, setShowTitleInput] = useState(false);
  const [title, setTitle] = useState("");
  const [prompt, setPrompt] = useState("");
  const [previewMode, setPreviewMode] = useState(false);
  const [autoStart, setAutoStart] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Attached Local Repo state
  const [repoPath, setRepoPath] = useState("");
  const [baseBranch, setBaseBranch] = useState("main");
  const [docPathsText, setDocPathsText] = useState("");
  const [batchItems, setBatchItems] = useState<BatchIntakeItem[]>([]);

  // Attached GitHub state
  const [ghKind, setGhKind] = useState<"github_issue" | "github_pr">("github_issue");
  const [ghRef, setGhRef] = useState("");
  const [ghRepoPath, setGhRepoPath] = useState("");
  const [ghBranch, setGhBranch] = useState("main");

  // Attached CRM Deal state
  const [deals, setDeals] = useState<CrmDeal[]>([]);
  const [dealsLoading, setDealsLoading] = useState(false);
  const [dealsError, setDealsError] = useState<string | null>(null);
  const [selectedDealId, setSelectedDealId] = useState("");
  const [crmMezonChannel, setCrmMezonChannel] = useState("");

  // Attached Manual Files + EvKey state
  const [manualEvKey, setManualEvKey] = useState("ev:manual_brief");
  const [manualFiles, setManualFiles] = useState<PendingUploadFile[]>([]);

  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const quickFileInputRef = useRef<HTMLInputElement | null>(null);
  const popoverRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (initialPlaybookId) {
      setPlaybookId(initialPlaybookId);
    } else if (!playbookId && playbooks.length > 0 && playbooks[0]) {
      setPlaybookId(playbooks[0].id);
    }
  }, [initialPlaybookId, playbooks, playbookId]);

  useEffect(() => {
    if (initialTab) {
      setContextTab(initialTab);
    }
  }, [initialTab]);

  useEffect(() => {
    if (!contextOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setContextOpen(false);
      }
    };
    const onMouseDown = (e: MouseEvent) => {
      if (popoverRef.current && !popoverRef.current.contains(e.target as Node)) {
        setContextOpen(false);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    window.addEventListener("mousedown", onMouseDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      window.removeEventListener("mousedown", onMouseDown);
    };
  }, [contextOpen]);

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
    if (contextOpen && contextTab === "crm_deal" && deals.length === 0 && !dealsLoading) {
      void loadDeals();
    }
  }, [contextOpen, contextTab]);

  const activePlaybook = useMemo(
    () => playbooks.find((p) => p.id === playbookId) ?? playbooks[0],
    [playbooks, playbookId]
  );

  const selectedDeal = useMemo(
    () => deals.find((d) => d.id === selectedDealId),
    [deals, selectedDealId]
  );

  const starters = useMemo(() => starterPromptsForPlaybook(activePlaybook), [activePlaybook]);

  const applyTdahPreset = () => {
    const worktreePlaybook =
      playbooks.find((p) => p.workspaceMode === "git_worktree" && p.batch) ??
      playbooks.find((p) => p.workspaceMode === "git_worktree");
    if (worktreePlaybook) {
      setPlaybookId(worktreePlaybook.id);
    }
    if (!title.trim()) {
      setShowTitleInput(true);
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
    if (!title.trim()) {
      setTitle(`${deal.title} (${deal.clientName})`);
    }
    setCrmMezonChannel(deal.mezonChannelId || "");
    if (!prompt.trim()) {
      setPrompt(buildDealMarkdownSummary(deal));
    }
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

  const submitChat = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (submitting) return;
    setError(null);

    const effectivePbId = playbookId || activePlaybook?.id || "";
    if (!effectivePbId) {
      setError("No playbook loaded. Open Playbooks & Harness or Launchpad first.");
      return;
    }

    const trimmedPrompt = prompt.trim();
    const derivedTitle = title.trim() || deriveTitleFromPrompt(trimmedPrompt);
    const hasRepo = repoPath.trim().length > 0;
    const hasGithub = ghRef.trim().length > 0;
    const hasDeal = selectedDealId.trim().length > 0;

    if (!trimmedPrompt && !hasRepo && !hasGithub && !hasDeal && manualFiles.length === 0) {
      setError("Type a message or attach a Repo / Issue / CRM Deal / File to start.");
      return;
    }

    let payload: CreateRoomPayload;
    const docs = docPathsText
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);

    if (hasRepo && !hasGithub && !hasDeal) {
      payload = {
        playbookId: effectivePbId,
        title: derivedTitle || `Repo: ${repoPath.trim().split("/").pop() || "local"}`,
        externalRefType: "local_repo",
        externalRefId: repoPath.trim(),
        repoPath: repoPath.trim(),
        baseBranch: baseBranch.trim() || "main",
        description: trimmedPrompt || undefined,
        prompt: trimmedPrompt || undefined,
        docPaths: docs.length > 0 ? docs : undefined,
        batchItems: batchItems.length > 0 ? batchItems : undefined,
        autoStart,
      };
    } else if (hasGithub && !hasDeal) {
      payload = {
        playbookId: effectivePbId,
        title: derivedTitle || `GitHub ${ghKind === "github_pr" ? "PR" : "Issue"} ${ghRef.trim()}`,
        externalRefType: ghKind,
        externalRefId: ghRef.trim(),
        repoPath: ghRepoPath.trim() || (hasRepo ? repoPath.trim() : undefined),
        baseBranch: ghBranch.trim() || "main",
        description: trimmedPrompt || undefined,
        prompt: trimmedPrompt || undefined,
        docPaths: docs.length > 0 ? docs : undefined,
        autoStart,
      };
    } else if (hasDeal) {
      payload = {
        playbookId: effectivePbId,
        title: derivedTitle || `CRM Deal #${selectedDealId.trim()}`,
        externalRefType: "ncc_crm_deal",
        externalRefId: selectedDealId.trim(),
        mezonChannelId: crmMezonChannel.trim() || undefined,
        description: trimmedPrompt || undefined,
        prompt: trimmedPrompt || undefined,
        autoStart,
      };
    } else {
      const deferStartForUploads = autoStart && manualFiles.length > 0;
      payload = {
        playbookId: effectivePbId,
        title: derivedTitle || "New Chat War-Room",
        externalRefType: "manual",
        description: trimmedPrompt || undefined,
        prompt: trimmedPrompt || undefined,
        briefEvKey: manualEvKey.trim() || undefined,
        autoStart: deferStartForUploads ? false : autoStart,
      };
    }

    setSubmitting(true);
    setContextOpen(false);
    try {
      const created = await api.createRoom(payload);
      if (manualFiles.length > 0) {
        for (const item of manualFiles) {
          await api.uploadEvidenceFile(
            created.room.id,
            item.file,
            item.evKey.trim() || sanitizeEvKey(item.file.name),
            item.title.trim() || item.file.name
          );
        }
        if (autoStart && !created.run && !hasRepo && !hasGithub && !hasDeal) {
          const started = await api.startRun(created.room.id);
          created.run = started.run;
        }
      }
      onCreated(created);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to start chat room");
    } finally {
      setSubmitting(false);
    }
  };

  const hasAttachedContext =
    repoPath.trim().length > 0 ||
    ghRef.trim().length > 0 ||
    selectedDealId.trim().length > 0 ||
    manualFiles.length > 0;

  return (
    <div className="flex flex-1 flex-col overflow-y-auto bg-[var(--bg-default)] px-3 py-5 pb-[max(1.25rem,env(safe-area-inset-bottom))] sm:px-6 sm:py-8">
      <div className="mx-auto my-auto w-full max-w-[760px] space-y-6">
        {/* LobeHub-style Hero Header */}
        <div className="space-y-3 text-center">
          <div className="mx-auto inline-flex h-10 w-10 items-center justify-center rounded-[10px] border border-[var(--border-default)] bg-[var(--bg-surface)]">
            <svg width="22" height="22" viewBox="0 0 24 24" fill="none" aria-hidden="true">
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
          </div>

          <div>
            <h1 className="text-[22px] font-semibold tracking-[-0.02em] text-[var(--fg-primary)]">
              {activePlaybook?.name || "Start a new War-Room"}
            </h1>
            <p className="mt-1 text-[13px] text-[var(--fg-secondary)]">
              Chat naturally in Markdown with your agent team, or attach a repo, PR, deal, or files.
            </p>
          </div>

          {/* Active Playbook Team Roster */}
          {activePlaybook && (
            <div className="flex flex-wrap items-center justify-center gap-1.5 pt-0.5">
              {Object.entries(activePlaybook.roles).map(([rid, r]) => {
                const effModel = r.model ? `/${r.model}` : "";
                return (
                  <span
                    key={rid}
                    className="rounded-full border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2.5 py-0.5 font-mono text-[10.5px] text-[var(--fg-secondary)]"
                    title={`${r.label} · ${r.profile}${effModel}`}
                  >
                    <span className="text-[var(--fg-primary)]">{r.mention || `@${rid}`}</span>{" "}
                    <span className="text-[var(--fg-tertiary)]">· {r.profile}{effModel}</span>
                  </span>
                );
              })}
            </div>
          )}
        </div>

        {/* Playbook Selector Pills */}
        {playbooks.length > 0 && (
          <div className="flex flex-wrap items-center justify-center gap-1.5">
            {playbooks.map((pb) => {
              const active = (activePlaybook?.id ?? playbookId) === pb.id;
              return (
                <button
                  key={pb.id}
                  type="button"
                  onClick={() => setPlaybookId(pb.id)}
                  className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-[11.5px] font-medium transition-colors ${
                    active
                      ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--fg-secondary)] hover:border-[var(--border-default)] hover:text-[var(--fg-primary)]"
                  }`}
                >
                  <span>{pb.name}</span>
                  <span className="font-mono text-[10px] text-[var(--fg-tertiary)]">
                    {pb.stages.length}s
                  </span>
                </button>
              );
            })}
          </div>
        )}

        {/* Unified LobeHub Chat Composer Card */}
        <form
          onSubmit={submitChat}
          className="relative rounded-[12px] border border-[var(--border-default)] bg-[var(--bg-surface)] shadow-[var(--shadow-card)] transition-colors focus-within:border-[var(--border-strong)]"
        >
          {/* Floating Upward + Context Popover */}
          {contextOpen && (
            <div
              ref={popoverRef}
              className="absolute bottom-full left-0 z-30 mb-2 w-full max-w-[680px] rounded-[10px] border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-[var(--shadow-popover)]"
            >
              <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-3 py-2">
                <div className="flex flex-wrap items-center gap-1">
                  {(
                    [
                      { id: "local_repo", label: "Local Repo", icon: FolderGit2 },
                      { id: "github", label: "GitHub", icon: GitPullRequest },
                      { id: "crm_deal", label: "CRM Deal", icon: Briefcase },
                      { id: "manual", label: "Files & EvKey", icon: FilePlus2 },
                    ] as const
                  ).map((t) => {
                    const Icon = t.icon;
                    const active = contextTab === t.id;
                    return (
                      <button
                        key={t.id}
                        type="button"
                        onClick={() => setContextTab(t.id)}
                        className={`inline-flex h-7 items-center gap-1.5 rounded-[6px] px-2.5 text-[11.5px] font-medium transition-colors ${
                          active
                            ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                            : "text-[var(--fg-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--fg-primary)]"
                        }`}
                      >
                        <Icon className="h-3.5 w-3.5" />
                        <span>{t.label}</span>
                      </button>
                    );
                  })}
                </div>
                <button
                  type="button"
                  onClick={() => setContextOpen(false)}
                  className="inline-flex h-7 items-center gap-1 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 text-[11px] font-medium text-[var(--fg-primary)] hover:border-[var(--border-strong)]"
                >
                  <Check className="h-3 w-3 text-[#46A758]" />
                  <span>Done</span>
                </button>
              </div>

              <div className="max-h-[340px] overflow-y-auto p-3.5">
                {contextTab === "local_repo" && (
                  <div className="space-y-3">
                    <div className="flex flex-wrap items-center justify-between gap-2 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-3 py-2">
                      <span className="text-[11px] text-[var(--fg-secondary)]">
                        Attach a local git repo (<span className="font-mono">git_worktree</span> or batch frames).
                      </span>
                      <button
                        type="button"
                        onClick={applyTdahPreset}
                        className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-2 py-1 text-[11px] font-medium text-[var(--fg-primary)] hover:border-[var(--border-strong)]"
                      >
                        <Sparkles className="h-3 w-3 text-[#3291FF]" />
                        <span>Load TDAH 7-Frame Preset</span>
                      </button>
                    </div>

                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                      <div className="sm:col-span-2">
                        <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                          Repository Path
                        </label>
                        <input
                          type="text"
                          value={repoPath}
                          onChange={(e) => setRepoPath(e.target.value)}
                          placeholder="/path/to/your-repo"
                          className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                          Base Branch
                        </label>
                        <input
                          type="text"
                          value={baseBranch}
                          onChange={(e) => setBaseBranch(e.target.value)}
                          placeholder="main"
                          className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] focus:border-[var(--border-strong)] focus:outline-none"
                        />
                      </div>
                    </div>

                    <div>
                      <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                        Canon / Spec Docs (one path per line)
                      </label>
                      <textarea
                        rows={2}
                        value={docPathsText}
                        onChange={(e) => setDocPathsText(e.target.value)}
                        placeholder={"docs/SPEC.md\nREADME.md"}
                        className="w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 py-1.5 font-mono text-[11.5px] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
                      />
                    </div>

                    <div className="rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-2.5">
                      <div className="mb-1.5 flex items-center justify-between">
                        <span className="font-mono text-[10.5px] font-medium uppercase text-[var(--fg-secondary)]">
                          Batch Frames ({batchItems.length})
                        </span>
                        <div className="flex items-center gap-2">
                          {batchItems.length > 0 && (
                            <button
                              type="button"
                              onClick={() => setBatchItems([])}
                              className="text-[11px] text-[var(--fg-secondary)] hover:text-[#E5484D]"
                            >
                              Clear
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
                            className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-surface)] px-2 py-0.5 text-[10.5px] text-[var(--fg-primary)]"
                          >
                            <Plus className="h-3 w-3" /> Add Frame
                          </button>
                        </div>
                      </div>
                      {batchItems.length === 0 ? (
                        <p className="text-[11px] text-[var(--fg-tertiary)]">
                          Optional: add batch items for a sequential multi-room pipeline.
                        </p>
                      ) : (
                        <div className="max-h-32 space-y-1 overflow-y-auto pr-1">
                          {batchItems.map((item, idx) => (
                            <div
                              key={idx}
                              className="grid grid-cols-12 items-center gap-1.5 rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-1"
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
                                className="col-span-5 rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10.5px] text-[var(--fg-primary)]"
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
                                className="col-span-6 rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 text-[10.5px] text-[var(--fg-primary)]"
                              />
                              <button
                                type="button"
                                onClick={() =>
                                  setBatchItems((prev) => prev.filter((_, i) => i !== idx))
                                }
                                className="col-span-1 flex justify-center text-[var(--fg-tertiary)] hover:text-[#E5484D]"
                              >
                                <Trash2 className="h-3 w-3" />
                              </button>
                            </div>
                          ))}
                        </div>
                      )}
                    </div>
                  </div>
                )}

                {contextTab === "github" && (
                  <div className="space-y-3">
                    <div className="flex items-center gap-4 text-[12px] text-[var(--fg-primary)]">
                      <label className="flex cursor-pointer items-center gap-1.5">
                        <input
                          type="radio"
                          checked={ghKind === "github_issue"}
                          onChange={() => setGhKind("github_issue")}
                        />
                        <span>GitHub Issue</span>
                      </label>
                      <label className="flex cursor-pointer items-center gap-1.5">
                        <input
                          type="radio"
                          checked={ghKind === "github_pr"}
                          onChange={() => setGhKind("github_pr")}
                        />
                        <span>GitHub Pull Request</span>
                      </label>
                    </div>
                    <div>
                      <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                        Issue / PR Reference or URL
                      </label>
                      <input
                        type="text"
                        value={ghRef}
                        onChange={(e) => setGhRef(e.target.value)}
                        placeholder="owner/repo#15 or https://github.com/owner/repo/pull/15"
                        className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
                      />
                    </div>
                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                      <div className="sm:col-span-2">
                        <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                          Local Clone Path (optional)
                        </label>
                        <input
                          type="text"
                          value={ghRepoPath}
                          onChange={(e) => setGhRepoPath(e.target.value)}
                          placeholder="Leave blank for bare cache"
                          className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                          Base Branch
                        </label>
                        <input
                          type="text"
                          value={ghBranch}
                          onChange={(e) => setGhBranch(e.target.value)}
                          placeholder="main"
                          className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] focus:border-[var(--border-strong)] focus:outline-none"
                        />
                      </div>
                    </div>
                  </div>
                )}

                {contextTab === "crm_deal" && (
                  <div className="space-y-3">
                    <div className="flex items-center justify-between">
                      <span className="text-[11.5px] font-medium text-[var(--fg-primary)]">
                        CRM Deals (ncc-crm-v2 / Fixtures)
                      </span>
                      <div className="flex items-center gap-1.5">
                        {selectedDeal && prompt.trim() && (
                          <button
                            type="button"
                            onClick={() => {
                              const sum = buildDealMarkdownSummary(selectedDeal);
                              setPrompt((prev) =>
                                prev.includes(`CRM Deal #${selectedDeal.id}`)
                                  ? prev
                                  : `${prev.trimEnd()}\n\n${sum}`
                              );
                            }}
                            className="rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 text-[10.5px] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                          >
                            Insert deal summary
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={loadDeals}
                          disabled={dealsLoading}
                          className="inline-flex items-center gap-1 rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-0.5 text-[10.5px] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                        >
                          <RefreshCw className={`h-3 w-3 ${dealsLoading ? "animate-spin" : ""}`} />
                          <span>Reload</span>
                        </button>
                      </div>
                    </div>

                    {dealsError && (
                      <div className="rounded-[6px] border border-[#E5484D]/35 bg-[#E5484D]/10 px-2.5 py-1.5 text-xs text-[#F59497]">
                        {dealsError}
                      </div>
                    )}

                    <div className="max-h-36 space-y-1.5 overflow-y-auto pr-1">
                      {dealsLoading ? (
                        <div className="flex items-center justify-center py-4 text-xs text-[var(--fg-secondary)]">
                          <Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" /> Loading deals...
                        </div>
                      ) : deals.length === 0 ? (
                        <div className="rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] p-2.5 text-[11px] text-[var(--fg-tertiary)]">
                          No deals returned. Enter a Deal ID below.
                        </div>
                      ) : (
                        deals.map((d) => {
                          const selected = selectedDealId === d.id;
                          return (
                            <button
                              key={d.id}
                              type="button"
                              onClick={() => handleSelectDeal(d)}
                              className={`w-full rounded-[6px] border p-2 text-left transition-colors ${
                                selected
                                  ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)]"
                                  : "border-[var(--border-subtle)] bg-[var(--bg-inset)] hover:border-[var(--border-default)]"
                              }`}
                            >
                              <div className="flex items-center justify-between gap-2 text-[11.5px]">
                                <span className="font-medium text-[var(--fg-primary)]">
                                  #{d.id} — {d.title}
                                </span>
                                <span className="font-mono text-[10px] text-[#46A758]">
                                  {d.valueUsd.toLocaleString()} {d.currency}
                                </span>
                              </div>
                              <div className="mt-0.5 text-[10.5px] text-[var(--fg-secondary)]">
                                {d.clientName} · {d.kind} · {d.stage}
                              </div>
                            </button>
                          );
                        })
                      )}
                    </div>

                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      <div>
                        <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                          CRM Deal ID
                        </label>
                        <input
                          type="text"
                          value={selectedDealId}
                          onChange={(e) => setSelectedDealId(e.target.value)}
                          placeholder="42"
                          className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] focus:border-[var(--border-strong)] focus:outline-none"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                          Mezon Channel ID (optional)
                        </label>
                        <input
                          type="text"
                          value={crmMezonChannel}
                          onChange={(e) => setCrmMezonChannel(e.target.value)}
                          placeholder="mezon_ch_..."
                          className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] focus:border-[var(--border-strong)] focus:outline-none"
                        />
                      </div>
                    </div>
                  </div>
                )}

                {contextTab === "manual" && (
                  <div className="space-y-3">
                    <div>
                      <label className="mb-1 block text-[11px] font-medium text-[var(--fg-secondary)]">
                        Brief Evidence Key
                      </label>
                      <input
                        type="text"
                        value={manualEvKey}
                        onChange={(e) => setManualEvKey(e.target.value)}
                        className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 font-mono text-[11.5px] text-[var(--fg-primary)] focus:border-[var(--border-strong)] focus:outline-none"
                      />
                    </div>

                    <label className="flex cursor-pointer flex-col items-center justify-center rounded-[6px] border border-dashed border-[var(--border-default)] bg-[var(--bg-inset)] px-4 py-3 text-center transition-colors hover:border-[var(--border-strong)]">
                      <Upload className="mb-1 h-4 w-4 text-[var(--fg-secondary)]" />
                      <span className="text-[11.5px] font-medium text-[var(--fg-primary)]">
                        Attach evidence files (.md, .txt, .pdf, .docx, .json)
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
                      <div className="space-y-1.5">
                        {manualFiles.map((mf) => (
                          <div
                            key={mf.id}
                            className="grid grid-cols-12 items-center gap-2 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2 py-1"
                          >
                            <span className="col-span-5 truncate font-mono text-[10.5px] text-[var(--fg-primary)]">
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
                              className="col-span-6 rounded-[4px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-1.5 py-0.5 font-mono text-[10.5px] text-[#3291FF]"
                            />
                            <button
                              type="button"
                              onClick={() =>
                                setManualFiles((prev) => prev.filter((x) => x.id !== mf.id))
                              }
                              className="col-span-1 flex justify-center text-[var(--fg-tertiary)] hover:text-[#E5484D]"
                            >
                              <Trash2 className="h-3 w-3" />
                            </button>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </div>
            </div>
          )}

          {/* Optional Custom Title Row */}
          {showTitleInput && (
            <div className="flex items-center gap-2 border-b border-[var(--border-subtle)] px-4 py-2.5">
              <input
                type="text"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder="Task title (optional — auto-derived from first line if blank)..."
                className="flex-1 bg-transparent text-[16px] font-medium text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:outline-none sm:text-[13.5px]"
              />
              <button
                type="button"
                onClick={() => {
                  setShowTitleInput(false);
                  setTitle("");
                }}
                className="rounded-[4px] p-1 text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
                title="Hide custom title"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          )}

          {/* Attached Context Chips */}
          {hasAttachedContext && (
            <div className="flex flex-wrap items-center gap-1.5 border-b border-[var(--border-subtle)] px-4 py-2">
              {repoPath.trim() && (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 py-0.5 font-mono text-[11px] text-[var(--fg-primary)]">
                  <FolderGit2 className="h-3 w-3 text-[#46A758]" />
                  <span className="max-w-[240px] truncate">
                    {repoPath.trim()} @ {baseBranch || "main"}
                    {batchItems.length > 0 ? ` · ${batchItems.length} frames` : ""}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setRepoPath("");
                      setBatchItems([]);
                    }}
                    className="text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
                    aria-label="Remove attached repo"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              )}

              {ghRef.trim() && (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 py-0.5 font-mono text-[11px] text-[var(--fg-primary)]">
                  <GitPullRequest className="h-3 w-3 text-[#3291FF]" />
                  <span className="max-w-[220px] truncate">
                    {ghKind === "github_pr" ? "PR" : "Issue"}: {ghRef.trim()}
                  </span>
                  <button
                    type="button"
                    onClick={() => setGhRef("")}
                    className="text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
                    aria-label="Remove GitHub reference"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              )}

              {selectedDealId.trim() && (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 py-0.5 font-mono text-[11px] text-[var(--fg-primary)]">
                  <Briefcase className="h-3 w-3 text-[#F5A623]" />
                  <span>CRM Deal #{selectedDealId.trim()}</span>
                  <button
                    type="button"
                    onClick={() => setSelectedDealId("")}
                    className="text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
                    aria-label="Remove CRM deal"
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              )}

              {manualFiles.map((mf) => (
                <span
                  key={mf.id}
                  className="inline-flex items-center gap-1.5 rounded-full border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 py-0.5 font-mono text-[11px] text-[var(--fg-primary)]"
                >
                  <Paperclip className="h-3 w-3 text-[#3291FF]" />
                  <span className="max-w-[180px] truncate">{mf.file.name}</span>
                  <span className="text-[10px] text-[#3291FF]">[{mf.evKey}]</span>
                  <button
                    type="button"
                    onClick={() =>
                      setManualFiles((prev) => prev.filter((x) => x.id !== mf.id))
                    }
                    className="text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
                    aria-label={`Remove ${mf.file.name}`}
                  >
                    <X className="h-3 w-3" />
                  </button>
                </span>
              ))}
            </div>
          )}

          {/* Main Chat Input OR Rendered Markdown Preview */}
          {previewMode ? (
            <div className="min-h-[146px] max-h-[320px] overflow-y-auto px-4 py-3.5">
              {prompt.trim() ? (
                <RichText content={prompt} />
              ) : (
                <p className="text-[13px] text-[var(--fg-tertiary)]">
                  Nothing to preview yet — switch back to Edit and write Markdown.
                </p>
              )}
            </div>
          ) : (
            <textarea
              ref={textareaRef}
              rows={5}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              onKeyDown={(e) => {
                if ((e.metaKey || e.ctrlKey) && e.key === "Enter") {
                  e.preventDefault();
                  void submitChat();
                }
              }}
              placeholder="Describe what you need in plain Markdown, paste specs or PR links, or attach context below... (Ctrl/Cmd+Enter to send)"
              className="block min-h-[136px] w-full resize-y bg-transparent px-4 py-3.5 text-[16px] leading-[1.6] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:outline-none sm:text-[14px]"
            />
          )}

          {error && (
            <div className="mx-4 mb-2 rounded-[6px] border border-[#E5484D]/35 bg-[#E5484D]/10 px-3 py-1.5 text-xs text-[#F59497]">
              {error}
            </div>
          )}

          {/* Hidden direct file picker */}
          <input
            ref={quickFileInputRef}
            type="file"
            multiple
            accept=".md,.txt,.pdf,.docx,.doc,.json,.yaml,.yml,.csv"
            onChange={(e) => {
              handleFilesSelected(e.target.files);
              e.target.value = "";
            }}
            className="hidden"
          />

          {/* Bottom LobeHub Action Bar */}
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] px-3 py-2">
            <div className="flex flex-wrap items-center gap-1">
              <button
                type="button"
                onClick={() => setContextOpen((o) => !o)}
                className={`inline-flex h-7 items-center gap-1.5 rounded-[6px] border px-2.5 text-[11.5px] font-medium transition-colors ${
                  contextOpen || repoPath.trim() || ghRef.trim() || selectedDealId.trim()
                    ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                    : "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-default)] hover:text-[var(--fg-primary)]"
                }`}
              >
                <Plus className="h-3.5 w-3.5" />
                <span>Context</span>
              </button>

              <button
                type="button"
                onClick={() => quickFileInputRef.current?.click()}
                className="inline-flex h-7 items-center gap-1.5 rounded-[6px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-2.5 text-[11.5px] font-medium text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-default)] hover:text-[var(--fg-primary)]"
                title="Attach files to Evidence Pack"
              >
                <Paperclip className="h-3.5 w-3.5" />
                <span>Attach</span>
              </button>

              <button
                type="button"
                onClick={() => setShowTitleInput((v) => !v)}
                className={`inline-flex h-7 items-center gap-1 rounded-[6px] border px-2 text-[11.5px] font-medium transition-colors ${
                  showTitleInput
                    ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                    : "border-transparent text-[var(--fg-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--fg-primary)]"
                }`}
                title="Set optional task title"
              >
                <Type className="h-3.5 w-3.5" />
                <span>Title</span>
              </button>

              <button
                type="button"
                onClick={() => setPreviewMode((p) => !p)}
                className={`inline-flex h-7 items-center gap-1 rounded-[6px] border px-2 text-[11.5px] font-medium transition-colors ${
                  previewMode
                    ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                    : "border-transparent text-[var(--fg-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--fg-primary)]"
                }`}
                title="Toggle rendered Markdown preview"
              >
                {previewMode ? (
                  <>
                    <PenLine className="h-3.5 w-3.5" />
                    <span>Edit</span>
                  </>
                ) : (
                  <>
                    <Eye className="h-3.5 w-3.5" />
                    <span>Preview</span>
                  </>
                )}
              </button>
            </div>

            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => setAutoStart((v) => !v)}
                className={`inline-flex h-7 items-center gap-1.5 rounded-full border px-2.5 font-mono text-[10.5px] font-medium transition-colors ${
                  autoStart
                    ? "border-[#46A758]/28 bg-[#46A758]/10 text-[#46A758]"
                    : "border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)]"
                }`}
                title="Start DAG execution automatically on send"
              >
                <span
                  className={`h-1.5 w-1.5 rounded-full ${
                    autoStart ? "bg-[#46A758]" : "bg-[var(--fg-tertiary)]"
                  }`}
                />
                <span>{autoStart ? "Auto-run ON" : "Draft only"}</span>
              </button>

              <button
                type="submit"
                disabled={submitting}
                className="inline-flex h-8 items-center gap-1.5 rounded-[8px] bg-white px-3.5 text-[12px] font-medium text-black transition-colors hover:bg-[#E5E5E5] disabled:opacity-50"
              >
                {submitting ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <ArrowUp className="h-3.5 w-3.5" />
                )}
                <span>{autoStart ? "Send & Run" : "Save Room"}</span>
              </button>
            </div>
          </div>
        </form>

        {/* Quick Starter Prompt Chips */}
        <div className="space-y-2">
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            {starters.map((st) => (
              <button
                key={st.label}
                type="button"
                onClick={() => {
                  setPrompt(st.text);
                  setPreviewMode(false);
                  requestAnimationFrame(() => textareaRef.current?.focus());
                }}
                className="rounded-[8px] border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2.5 text-left transition-colors hover:border-[var(--border-default)] hover:bg-[var(--bg-elevated)]"
              >
                <div className="text-[12px] font-medium text-[var(--fg-primary)]">
                  {st.label}
                </div>
                <p className="mt-0.5 line-clamp-2 text-[11px] text-[var(--fg-tertiary)]">
                  {st.text.replace(/^#+\s*/gm, "")}
                </p>
              </button>
            ))}
          </div>

          {onOpenLaunchpad && (
            <div className="flex justify-center pt-1">
              <button
                type="button"
                onClick={onOpenLaunchpad}
                className="inline-flex items-center gap-1.5 text-[11.5px] text-[var(--fg-tertiary)] transition-colors hover:text-[var(--fg-primary)]"
              >
                <LayoutGrid className="h-3 w-3" />
                <span>Inspect Harnesses, CLIs &amp; Playbooks in Launchpad →</span>
              </button>
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
