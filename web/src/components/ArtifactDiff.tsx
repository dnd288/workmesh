import React, { useEffect, useMemo, useState } from "react";
import {
  Check,
  Columns2,
  Copy,
  Download,
  Eye,
  FileCode2,
  GitCompare,
  Loader2,
  RefreshCw,
} from "lucide-react";
import { api } from "../lib/api";
import { copyToClipboard } from "../lib/clipboard";
import { formatTimeShort } from "../lib/format";
import type { Artifact, DiffResponse, DiffRow } from "../types";
import { RichText } from "./RichText";

interface ArtifactDiffProps {
  roomId: string;
  artifacts: Artifact[];
  isWorktreeMode: boolean;
  onCitationClick?: (evKey: string) => void;
}

type DiffViewMode = "preview" | "version" | "evidence" | "git";

function buildFallbackRows(oldText: string, newText: string): DiffRow[] {
  const left = oldText ? oldText.split("\n") : [];
  const right = newText ? newText.split("\n") : [];
  const max = Math.max(left.length, right.length);
  const rows: DiffRow[] = [];
  for (let i = 0; i < max; i++) {
    const l = left[i];
    const r = right[i];
    if (l === r) {
      rows.push({
        type: "equal",
        leftLine: i + 1,
        rightLine: i + 1,
        leftText: l ?? "",
        rightText: r ?? "",
      });
    } else if (l !== undefined && r === undefined) {
      rows.push({
        type: "remove",
        leftLine: i + 1,
        rightLine: null,
        leftText: l,
        rightText: "",
      });
    } else if (l === undefined && r !== undefined) {
      rows.push({
        type: "add",
        leftLine: null,
        rightLine: i + 1,
        leftText: "",
        rightText: r,
      });
    } else {
      rows.push({
        type: "change",
        leftLine: i + 1,
        rightLine: i + 1,
        leftText: l ?? "",
        rightText: r ?? "",
      });
    }
  }
  return rows;
}

function rowColors(rowType: string): { left: string; right: string; badge: string } {
  const t = rowType.toLowerCase();
  if (t === "add" || t === "insert" || t === "added") {
    return {
      left: "bg-[var(--bg-inset)] text-[var(--fg-tertiary)]",
      right: "bg-[var(--diff-add-bg)] text-[var(--diff-add-fg)]",
      badge: "+",
    };
  }
  if (t === "remove" || t === "delete" || t === "del" || t === "removed") {
    return {
      left: "bg-[var(--diff-del-bg)] text-[var(--diff-del-fg)]",
      right: "bg-[var(--bg-inset)] text-[var(--fg-tertiary)]",
      badge: "-",
    };
  }
  if (t === "change" || t === "replace" || t === "modified") {
    return {
      left: "bg-[var(--diff-del-bg)] text-[var(--diff-del-fg)]",
      right: "bg-[var(--diff-add-bg)] text-[var(--diff-add-fg)]",
      badge: "~",
    };
  }
  return {
    left: "text-[var(--fg-secondary)]",
    right: "text-[var(--fg-secondary)]",
    badge: " ",
  };
}

export const ArtifactDiff: React.FC<ArtifactDiffProps> = ({
  roomId,
  artifacts,
  isWorktreeMode,
  onCitationClick,
}) => {
  const artifactKeys = useMemo(() => {
    const keys: string[] = [];
    for (const a of artifacts) {
      if (!keys.includes(a.artifactKey)) keys.push(a.artifactKey);
    }
    return keys;
  }, [artifacts]);

  const [selectedKey, setSelectedKey] = useState<string>("");
  const [selectedVersion, setSelectedVersion] = useState<number>(0);
  const [fromVer, setFromVer] = useState<number>(1);
  const [mode, setMode] = useState<DiffViewMode>("preview");
  const [showUnified, setShowUnified] = useState(false);

  const [diffData, setDiffData] = useState<DiffResponse | null>(null);
  const [diffLoading, setDiffLoading] = useState(false);
  const [diffError, setDiffError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  // Sync selectedKey with available artifacts
  useEffect(() => {
    if (artifactKeys.length === 0) {
      setSelectedKey("");
      return;
    }
    if (!selectedKey || !artifactKeys.includes(selectedKey)) {
      setSelectedKey(artifactKeys[0]!);
    }
  }, [artifactKeys, selectedKey]);

  const versionsForKey = useMemo(
    () =>
      artifacts
        .filter((a) => a.artifactKey === selectedKey)
        .sort((a, b) => a.version - b.version),
    [artifacts, selectedKey]
  );

  // Sync selectedVersion & fromVer when versions change
  useEffect(() => {
    if (versionsForKey.length === 0) {
      setSelectedVersion(0);
      setFromVer(1);
      return;
    }
    const latest = versionsForKey[versionsForKey.length - 1]!;
    if (!versionsForKey.some((v) => v.version === selectedVersion)) {
      setSelectedVersion(latest.version);
    }
    const prevVer =
      versionsForKey.length > 1
        ? versionsForKey[versionsForKey.length - 2]!.version
        : latest.version;
    setFromVer((cur) =>
      versionsForKey.some((v) => v.version === cur) ? cur : prevVer
    );
  }, [versionsForKey]);

  const activeArtifact = useMemo(
    () =>
      versionsForKey.find((v) => v.version === selectedVersion) ??
      versionsForKey[versionsForKey.length - 1],
    [versionsForKey, selectedVersion]
  );

  const fetchDiff = async (targetMode: "version" | "evidence" | "git") => {
    if (!roomId) return;
    if (targetMode !== "git" && !selectedKey) return;
    setDiffLoading(true);
    setDiffError(null);
    try {
      const res = await api.getDiff({
        roomId,
        mode: targetMode,
        artifactKey: selectedKey || undefined,
        fromVer: targetMode === "version" ? fromVer : undefined,
        toVer: selectedVersion || undefined,
      });
      setDiffData(res);
    } catch (err) {
      setDiffError(err instanceof Error ? err.message : "Failed to compute diff");
      setDiffData(null);
    } finally {
      setDiffLoading(false);
    }
  };

  useEffect(() => {
    if (mode === "preview") {
      setDiffData(null);
      setDiffError(null);
      return;
    }
    void fetchDiff(mode);
  }, [roomId, mode, selectedKey, selectedVersion, fromVer]);

  const handleCopy = async () => {
    const textToCopy =
      mode === "preview"
        ? activeArtifact?.contentMd ?? ""
        : showUnified
        ? diffData?.unifiedPatch ?? diffData?.newText ?? ""
        : diffData?.newText ?? activeArtifact?.contentMd ?? "";
    if (!textToCopy) return;
    const ok = await copyToClipboard(textToCopy);
    if (ok) {
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    }
  };

  const renderedRows = useMemo(() => {
    if (!diffData) return [];
    if (Array.isArray(diffData.rows) && diffData.rows.length > 0) {
      return diffData.rows;
    }
    return buildFallbackRows(diffData.oldText ?? "", diffData.newText ?? "");
  }, [diffData]);

  return (
    <div className="flex h-full flex-col">
      {/* Toolbar */}
      <div className="space-y-2 border-b border-zinc-800 bg-zinc-900/40 p-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            {artifactKeys.length > 0 ? (
              <select
                value={selectedKey}
                onChange={(e) => setSelectedKey(e.target.value)}
                className="rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
              >
                {artifactKeys.map((k) => (
                  <option key={k} value={k}>
                    {k}
                  </option>
                ))}
              </select>
            ) : (
              <span className="font-mono text-xs text-zinc-500">No artifacts yet</span>
            )}

            {/* Version pills v1..vN */}
            {versionsForKey.length > 0 && (
              <div className="flex items-center gap-1">
                {versionsForKey.map((v) => (
                  <button
                    key={v.id}
                    type="button"
                    onClick={() => setSelectedVersion(v.version)}
                    className={`rounded border px-1.5 py-0.5 font-mono text-[10.5px] font-semibold transition-colors ${
                      selectedVersion === v.version
                        ? "border-sky-500/60 bg-sky-500/20 text-sky-200"
                        : "border-zinc-800 bg-zinc-950 text-zinc-400 hover:text-zinc-200"
                    }`}
                    title={v.changeNote || `Version ${v.version}`}
                  >
                    v{v.version}
                  </button>
                ))}
              </div>
            )}
          </div>

          <div className="flex items-center gap-1">
            <button
              type="button"
              onClick={() => void handleCopy()}
              disabled={!activeArtifact && !diffData}
              className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-950 px-2 py-1 text-[11px] font-medium text-zinc-200 hover:border-zinc-500 disabled:opacity-40"
              title="Copy artifact / diff (works on HTTP Tailscale via execCommand fallback)"
            >
              {copied ? (
                <>
                  <Check className="h-3 w-3 text-emerald-400" />
                  <span className="text-emerald-300">Copied!</span>
                </>
              ) : (
                <>
                  <Copy className="h-3 w-3" />
                  <span>Copy</span>
                </>
              )}
            </button>

            {selectedKey && (
              <div className="flex items-center overflow-hidden rounded border border-zinc-700 bg-zinc-950">
                {(["docx", "pdf", "md"] as const).map((fmt, i) => (
                  <a
                    key={fmt}
                    href={api.artifactExportUrl(roomId, selectedKey, fmt)}
                    download
                    className={`inline-flex items-center gap-1 px-2 py-1 font-mono text-[10.5px] text-zinc-300 transition-colors hover:bg-zinc-800 hover:text-white ${
                      i > 0 ? "border-l border-zinc-800" : ""
                    }`}
                    title={`Export ${selectedKey} as .${fmt}`}
                  >
                    <Download className="h-2.5 w-2.5 text-sky-400" />
                    <span>.{fmt}</span>
                  </a>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Mode Switcher */}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="inline-flex rounded border border-zinc-800 bg-zinc-950 p-0.5">
            {(
              [
                { id: "preview", label: "Preview", icon: Eye },
                { id: "version", label: "Version Diff", icon: Columns2 },
                { id: "evidence", label: "Raw Evidence ↔ Enriched", icon: FileCode2 },
                { id: "git", label: "Git Worktree Diff", icon: GitCompare },
              ] as const
            ).map((m) => {
              const Icon = m.icon;
              const active = mode === m.id;
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => setMode(m.id)}
                  className={`inline-flex items-center gap-1 rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                    active
                      ? "bg-sky-500/20 text-sky-200"
                      : "text-zinc-400 hover:text-zinc-200"
                  }`}
                >
                  <Icon className="h-3 w-3" />
                  <span>{m.label}</span>
                </button>
              );
            })}
          </div>

          {mode === "version" && versionsForKey.length > 0 && (
            <div className="flex items-center gap-1.5 font-mono text-[11px] text-zinc-400">
              <span>Compare</span>
              <select
                value={fromVer}
                onChange={(e) => setFromVer(Number(e.target.value))}
                className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 text-zinc-200"
              >
                {versionsForKey.map((v) => (
                  <option key={v.id} value={v.version}>
                    v{v.version}
                  </option>
                ))}
              </select>
              <span>→</span>
              <span className="font-semibold text-sky-300">v{selectedVersion}</span>
            </div>
          )}

          {mode !== "preview" && diffData && (
            <div className="flex items-center gap-2 font-mono text-[10.5px]">
              <span className="text-emerald-400">+{diffData.addedLines}</span>
              <span className="text-rose-400">-{diffData.removedLines}</span>
              {diffData.unifiedPatch && (
                <button
                  type="button"
                  onClick={() => setShowUnified((s) => !s)}
                  className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 text-zinc-300 hover:bg-zinc-800"
                >
                  {showUnified ? "Side-by-Side" : "Unified"}
                </button>
              )}
              <button
                type="button"
                onClick={() => void fetchDiff(mode)}
                className="rounded border border-zinc-700 bg-zinc-950 p-1 text-zinc-400 hover:text-zinc-100"
                title="Refresh diff"
              >
                <RefreshCw className={`h-3 w-3 ${diffLoading ? "animate-spin" : ""}`} />
              </button>
            </div>
          )}
        </div>
      </div>

      {/* Body */}
      <div className="flex-1 overflow-y-auto p-3">
        {mode === "preview" ? (
          !activeArtifact ? (
            <div className="flex h-48 flex-col items-center justify-center text-center">
              <FileCode2 className="mb-2 h-7 w-7 text-zinc-700" />
              <p className="text-xs font-medium text-zinc-400">No artifact produced yet</p>
              <p className="mt-1 text-[11px] text-zinc-500">
                {isWorktreeMode
                  ? "Artifacts or Git Worktree Diff will appear once stages run."
                  : "Produced proposals, CVs, and interview kits appear here with versioning."}
              </p>
            </div>
          ) : (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-900/50 px-3 py-2 text-[11px]">
                <div>
                  <span className="font-semibold text-zinc-100">{activeArtifact.title}</span>
                  {activeArtifact.changeNote && (
                    <span className="ml-2 text-zinc-400">— {activeArtifact.changeNote}</span>
                  )}
                </div>
                <div className="flex items-center gap-2 font-mono text-[10px] text-zinc-400">
                  {activeArtifact.baseEvKey && (
                    <span className="rounded border border-cyan-500/30 bg-cyan-500/10 px-1.5 py-0.5 text-cyan-300">
                      base: {activeArtifact.baseEvKey}
                    </span>
                  )}
                  {activeArtifact.gitSha && (
                    <span className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 text-emerald-300">
                      {activeArtifact.gitSha.slice(0, 8)}
                    </span>
                  )}
                  <span>{formatTimeShort(activeArtifact.createdAt)}</span>
                </div>
              </div>

              <div className="rounded-md border border-zinc-800 bg-zinc-900/35 p-3.5">
                <RichText
                  content={activeArtifact.contentMd}
                  onCitationClick={onCitationClick}
                />
              </div>
            </div>
          )
        ) : diffLoading ? (
          <div className="flex h-48 items-center justify-center text-xs text-zinc-400">
            <Loader2 className="mr-2 h-4 w-4 animate-spin" /> Computing diff...
          </div>
        ) : diffError ? (
          <div className="rounded border border-rose-500/40 bg-rose-500/10 p-3 text-xs text-rose-300">
            {diffError}
          </div>
        ) : !diffData ? (
          <div className="flex h-48 items-center justify-center text-xs text-zinc-500">
            No diff data available for this selection.
          </div>
        ) : showUnified && diffData.unifiedPatch ? (
          <pre className="overflow-x-auto rounded-md border border-zinc-800 bg-zinc-950 p-3 font-mono text-[11.5px] leading-5 text-zinc-200">
            {diffData.unifiedPatch}
          </pre>
        ) : (
          <div className="overflow-hidden rounded-md border border-zinc-800 bg-zinc-950">
            {/* Side-by-Side Column Headers */}
            <div className="grid grid-cols-2 border-b border-zinc-800 bg-zinc-900/80 font-mono text-[11px] font-semibold">
              <div className="truncate border-r border-zinc-800 px-3 py-1.5 text-rose-300">
                {diffData.oldLabel || "Previous / Baseline"}
              </div>
              <div className="truncate px-3 py-1.5 text-emerald-300">
                {diffData.newLabel || "Current / Enriched"}
              </div>
            </div>

            {renderedRows.length === 0 ? (
              <div className="p-4 text-center text-xs text-zinc-500">
                No differences detected between {diffData.oldLabel} and {diffData.newLabel}.
              </div>
            ) : (
              <div className="overflow-x-auto font-mono text-[11px] leading-5">
                {renderedRows.map((row, idx) => {
                  const colors = rowColors(row.type);
                  return (
                    <div
                      key={idx}
                      className="grid min-w-[620px] grid-cols-2 border-b border-zinc-900/80 last:border-b-0"
                    >
                      <div
                        className={`flex border-r border-[var(--border-subtle)] ${colors.left}`}
                      >
                        <span className="w-9 shrink-0 select-none border-r border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 text-right wm-tabular text-[10px] text-[var(--fg-tertiary)]">
                          {row.leftLine ?? ""}
                        </span>
                        <pre className="min-w-0 flex-1 whitespace-pre-wrap break-all px-2 py-0.5">
                          {row.leftText}
                        </pre>
                      </div>
                      <div className={`flex ${colors.right}`}>
                        <span className="w-9 shrink-0 select-none border-r border-[var(--border-subtle)] bg-[var(--bg-inset)] px-1.5 py-0.5 text-right wm-tabular text-[10px] text-[var(--fg-tertiary)]">
                          {row.rightLine ?? ""}
                        </span>
                        <pre className="min-w-0 flex-1 whitespace-pre-wrap break-all px-2 py-0.5">
                          {row.rightText}
                        </pre>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
};
