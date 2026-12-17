import React, { useMemo, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  GitBranch,
  Layers,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  RefreshCw,
  Search,
  X,
} from "lucide-react";
import { formatRelativeTime, statusPillClass } from "../lib/format";
import type { Room } from "../types";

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
      return "bg-[#3291FF]";
    }
    if (status === "WAITING_HITL" || status === "NEEDS_HITL") {
      return "bg-[#F5A623]";
    }
    if (status === "APPROVED" || status === "MERGED") {
      return "bg-[#46A758]";
    }
    if (status === "FAILED") {
      return "bg-[#E5484D]";
    }
    return "bg-[#666666]";
  };

  const renderRoomItem = (r: Room, isChild = false) => {
    const kids = childrenByParent.get(r.id) ?? [];
    const hasKids = kids.length > 0;
    const isCollapsed = collapsedParents[r.id] ?? false;
    const isSelected = selectedRoomId === r.id;
    const doneKids = kids.filter((k) => k.status === "APPROVED" || k.status === "MERGED").length;

    return (
      <div key={r.id} className={isChild ? "ml-2.5 border-l border-[var(--border-default)] pl-2.5" : ""}>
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
          className={`group relative mb-1 cursor-pointer rounded-[6px] border px-2.5 py-2 transition-colors ${
            isSelected
              ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)]"
              : "border-[var(--border-subtle)] bg-transparent hover:border-[var(--border-default)] hover:bg-[var(--bg-surface-hover)]"
          }`}
        >
          <div className="flex items-start justify-between gap-1.5">
            <div className="flex min-w-0 items-start gap-1.5">
              {hasKids && (
                <button
                  type="button"
                  onClick={(e) => toggleCollapse(r.id, e)}
                  className="mt-0.5 rounded-[4px] p-0.5 text-[var(--fg-secondary)] hover:bg-[var(--bg-surface-hover)] hover:text-[var(--fg-primary)]"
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
                    className="truncate text-[12.5px] font-medium text-[var(--fg-primary)]"
                    title={r.title}
                  >
                    {r.title}
                  </span>
                </div>
                <div className="mt-1.5 flex flex-wrap items-center gap-1">
                  <span className="inline-flex items-center rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]">
                    {r.playbookId}
                  </span>
                  {hasKids && (
                    <span className="inline-flex items-center gap-1 rounded-[5px] border border-[#3291FF]/28 bg-[#3291FF]/10 px-1.5 py-0.5 wm-tabular text-[10px] text-[#3291FF]">
                      <Layers className="h-2.5 w-2.5" />
                      {doneKids}/{kids.length}
                    </span>
                  )}
                  {r.branchName && (
                    <span
                      className="inline-flex max-w-[120px] items-center gap-1 truncate rounded-[5px] border border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 font-mono text-[10px] text-[var(--fg-secondary)]"
                      title={r.branchName}
                    >
                      <GitBranch className="h-2.5 w-2.5 shrink-0 text-[#46A758]" />
                      <span className="truncate">{r.branchName}</span>
                    </span>
                  )}
                </div>
              </div>
            </div>

            <span
              className={`shrink-0 rounded-full border px-2 py-0.5 font-mono text-[9.5px] font-medium uppercase tracking-[0.02em] ${statusPillClass(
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
        className="flex h-full w-[56px] shrink-0 flex-col items-center border-r border-[var(--border-subtle)] bg-[var(--bg-surface)] transition-[width] duration-150"
      >
        <div className="flex w-full flex-col items-center gap-1.5 border-b border-[var(--border-subtle)] py-2.5">
          {onToggleCollapse && (
            <button
              type="button"
              onClick={onToggleCollapse}
              className="inline-flex h-7 w-8 items-center justify-center rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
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
            className="inline-flex h-7 w-8 items-center justify-center rounded-[6px] bg-white text-black transition-colors hover:bg-[#E5E5E5]"
            title="New Chat"
            aria-label="New Chat"
          >
            <Plus className="h-3.5 w-3.5" />
          </button>
        </div>

        <div className="flex flex-1 flex-col items-center gap-1.5 overflow-y-auto py-2.5">
          {rooms.map((r, idx) => {
            const active = selectedRoomId === r.id;
            return (
              <button
                key={r.id}
                type="button"
                onClick={() => onSelectRoom(r.id)}
                title={`${r.title} (${r.status})`}
                className={`flex h-9 w-9 shrink-0 flex-col items-center justify-center gap-0.5 rounded-[6px] border wm-tabular text-[10px] font-medium transition-colors ${
                  active
                    ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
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
            className="rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 font-mono text-[9.5px] text-[var(--fg-tertiary)]"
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
      className="flex h-full w-full shrink-0 flex-col border-r border-[var(--border-subtle)] bg-[var(--bg-surface)] transition-[width] duration-150 md:w-[260px]"
    >
      <div className="flex items-center justify-between border-b border-[var(--border-subtle)] px-3 py-2.5">
        <span className="text-[12px] font-medium text-[var(--fg-secondary)]">Rooms</span>
        <div className="flex items-center gap-1">
          <button
            type="button"
            onClick={onOpenNewRoom}
            className="inline-flex h-7 items-center gap-1 rounded-[6px] bg-white px-2.5 text-[11.5px] font-medium text-black transition-colors hover:bg-[#E5E5E5]"
          >
            <Plus className="h-3 w-3" />
            <span>New Chat</span>
          </button>
          <button
            type="button"
            onClick={onRefresh}
            disabled={loading}
            className="inline-flex h-7 w-7 items-center justify-center rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)] disabled:opacity-50"
            title="Refresh rooms"
            aria-label="Refresh rooms"
          >
            <RefreshCw className={`h-3 w-3 ${loading ? "animate-spin" : ""}`} />
          </button>
          {onToggleCollapse && (
            <button
              type="button"
              onClick={onToggleCollapse}
              className="inline-flex h-7 w-7 items-center justify-center rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] transition-colors hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
              title="Collapse Room Rail ([)"
              aria-label="Collapse Room Rail"
              aria-expanded={true}
            >
              <PanelLeftClose className="h-3 w-3" />
            </button>
          )}
        </div>
      </div>

      <div className="space-y-2 border-b border-[var(--border-subtle)] px-3 py-2.5">
        <div className="relative flex items-center">
          <Search className="pointer-events-none absolute left-2.5 h-3 w-3 text-[var(--fg-tertiary)]" />
          <input
            type="text"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search rooms, branches..."
            className="h-8 w-full rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] pl-7 pr-6 text-[12px] text-[var(--fg-primary)] placeholder:text-[var(--fg-tertiary)] focus:border-[var(--border-strong)] focus:outline-none"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch("")}
              className="absolute right-1.5 inline-flex h-5 w-5 items-center justify-center rounded-[4px] text-[var(--fg-tertiary)] hover:text-[var(--fg-primary)]"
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
              className={`h-6 rounded-[6px] border px-1 font-mono text-[10px] font-medium transition-colors ${
                statusFilter === st.id
                  ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                  : "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:border-[var(--border-default)] hover:text-[var(--fg-primary)]"
              }`}
            >
              {st.label}
            </button>
          ))}
        </div>
      </div>

      <div className="flex-1 overflow-y-auto p-2">
        {topRooms.length === 0 ? (
          <div className="mt-6 flex flex-col items-center justify-center rounded-[8px] border border-dashed border-[var(--border-default)] px-4 py-6 text-center">
            <Layers className="mb-2 h-6 w-6 text-[var(--fg-tertiary)]" />
            <p className="text-xs font-medium text-[var(--fg-secondary)]">No rooms match filter</p>
            <p className="mt-1 text-[11px] text-[var(--fg-tertiary)]">
              Click New Chat to start a War-Room with your team.
            </p>
          </div>
        ) : (
          topRooms.map((r) => renderRoomItem(r, false))
        )}
      </div>

      <div className="flex items-center justify-between border-t border-[var(--border-subtle)] px-3 py-1.5 font-mono text-[10.5px] text-[var(--fg-tertiary)]">
        <span className="wm-tabular">{rooms.length} rooms</span>
        <kbd
          className="rounded-[4px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 text-[9.5px]"
          title="Press [ to toggle rail"
        >
          [
        </kbd>
      </div>
    </aside>
  );
};
