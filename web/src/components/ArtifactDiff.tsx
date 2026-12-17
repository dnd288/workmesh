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
  const [previewRaw, setPreviewRaw] = useState(false);
  const [showUnified, setShowUnified] = useState<boolean>(() =>
    typeof window !== "undefined" ? window.innerWidth < 768 : false
  );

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
      <div className="space-y-2 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-1.5">
            {artifactKeys.length > 0 ? (
              <select
                value={selectedKey}
                onChange={(e) => setSelectedKey(e.target.value)}
                className="rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2.5 py-1 font-mono text-xs text-[var(--fg-primary)] focus:border-[var(--border-strong)] focus:outline-none"
              >
                {artifactKeys.map((k) => (
                  <option key={k} value={k}>
                    {k}
                  </option>
                ))}
              </select>
            ) : (
              <span className="font-mono text-xs text-[var(--fg-tertiary)]">No artifacts yet</span>
            )}

            {/* Version pills v1..vN */}
            {versionsForKey.length > 0 && (
              <div className="flex flex-wrap items-center gap-1">
                {versionsForKey.map((v) => (
                  <button
                    key={v.id}
                    type="button"
                    onClick={() => setSelectedVersion(v.version)}
                    className={`rounded-[5px] border px-2 py-0.5 font-mono text-[10.5px] font-medium transition-colors ${
                      selectedVersion === v.version
                        ? "border-[var(--border-strong)] bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                        : "border-[var(--border-subtle)] bg-[var(--bg-inset)] text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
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
              className="inline-flex items-center gap-1 rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-2 py-1 text-[11px] font-medium text-[var(--fg-primary)] hover:border-[var(--border-strong)] hover:bg-[var(--bg-surface-hover)] disabled:opacity-40"
              title="Copy artifact / diff"
            >
              {copied ? (
                <>
                  <Check className="h-3 w-3 text-[#46A758]" />
                  <span className="text-[#46A758]">Copied!</span>
                </>
              ) : (
                <>
                  <Copy className="h-3 w-3" />
                  <span>Copy</span>
                </>
              )}
            </button>

            {selectedKey && (
              <div className="flex items-center overflow-hidden rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)]">
                {(["docx", "pdf", "md"] as const).map((fmt, i) => (
                  <a
                    key={fmt}
                    href={api.artifactExportUrl(roomId, selectedKey, fmt)}
                    download
                    className={`inline-flex items-center gap-1 px-2 py-1 font-mono text-[10.5px] text-[var(--fg-secondary)] transition-colors hover:bg-[var(--bg-surface-hover)] hover:text-[var(--fg-primary)] ${
                      i > 0 ? "border-l border-[var(--border-subtle)]" : ""
                    }`}
                    title={`Export ${selectedKey} as .${fmt}`}
                  >
                    <Download className="h-2.5 w-2.5 text-[var(--fg-secondary)]" />
                    <span>.{fmt}</span>
                  </a>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Mode Switcher */}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="inline-flex max-w-full overflow-x-auto rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-0.5">
            {(
              [
                { id: "preview", label: "Preview", icon: Eye },
                { id: "version", label: "Version Diff", icon: Columns2 },
                { id: "evidence", label: "Evidence ↔ Enriched", icon: FileCode2 },
                { id: "git", label: "Git Diff", icon: GitCompare },
              ] as const
            ).map((m) => {
              const Icon = m.icon;
              const active = mode === m.id;
              return (
                <button
                  key={m.id}
                  type="button"
                  onClick={() => setMode(m.id)}
                  className={`inline-flex shrink-0 items-center gap-1 rounded-[5px] px-2 py-1 text-[11px] font-medium transition-colors ${
                    active
                      ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                      : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                  }`}
                >
                  <Icon className="h-3 w-3" />
                  <span>{m.label}</span>
                </button>
              );
            })}
          </div>

          {mode === "version" && versionsForKey.length > 0 && (
            <div className="flex items-center gap-1.5 font-mono text-[11px] text-[var(--fg-secondary)]">
              <span>Compare</span>
              <select
                value={fromVer}
                onChange={(e) => setFromVer(Number(e.target.value))}
                className="rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 text-[var(--fg-primary)]"
              >
                {versionsForKey.map((v) => (
                  <option key={v.id} value={v.version}>
                    v{v.version}
                  </option>
                ))}
              </select>
              <span>→</span>
              <span className="font-semibold text-[#3291FF]">v{selectedVersion}</span>
            </div>
          )}

          {mode !== "preview" && diffData && (
            <div className="flex items-center gap-2 font-mono text-[10.5px]">
              <span className="text-[#46A758]">+{diffData.addedLines}</span>
              <span className="text-[#E5484D]">-{diffData.removedLines}</span>
              {diffData.unifiedPatch && (
                <button
                  type="button"
                  onClick={() => setShowUnified((s) => !s)}
                  className="rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-1.5 py-0.5 text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                >
                  {showUnified ? "Side-by-Side" : "Unified"}
                </button>
              )}
              <button
                type="button"
                onClick={() => void fetchDiff(mode)}
                className="rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-1 text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                title="Refresh diff"
              >
                <RefreshCw className={`h-3 w-3 ${diffLoading ? "animate-spin" : ""}`} />
              </button>
            </div>
          )}
        </div>
      </div>

      {/* Body */}
      <div className="flex-1 overflow-y-auto p-3.5 sm:p-4">
        {mode === "preview" ? (
          !activeArtifact ? (
            <div className="flex h-48 flex-col items-center justify-center text-center">
              <FileCode2 className="mb-2 h-7 w-7 text-[var(--fg-tertiary)]" />
              <p className="text-xs font-medium text-[var(--fg-secondary)]">No artifact produced yet</p>
              <p className="mt-1 text-[11px] text-[var(--fg-tertiary)]">
                {isWorktreeMode
                  ? "Artifacts or Git Worktree Diff will appear once stages run."
                  : "Produced proposals, CVs, and interview kits appear here with versioning."}
              </p>
            </div>
          ) : (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-inset)] px-3 py-2 text-[11px]">
                <div className="min-w-0">
                  <span className="font-semibold text-[var(--fg-primary)]">{activeArtifact.title}</span>
                  {activeArtifact.changeNote && (
                    <span className="ml-2 text-[var(--fg-secondary)]">— {activeArtifact.changeNote}</span>
                  )}
                </div>
                <div className="flex flex-wrap items-center gap-2 font-mono text-[10px] text-[var(--fg-secondary)]">
                  {activeArtifact.baseEvKey && (
                    <span className="rounded-[5px] border border-[#3291FF]/28 bg-[#3291FF]/10 px-1.5 py-0.5 text-[#3291FF]">
                      base: {activeArtifact.baseEvKey}
                    </span>
                  )}
                  {activeArtifact.gitSha && (
                    <span className="rounded-[5px] border border-[#46A758]/28 bg-[#46A758]/10 px-1.5 py-0.5 text-[#46A758]">
                      {activeArtifact.gitSha.slice(0, 8)}
                    </span>
                  )}
                  <span>{formatTimeShort(activeArtifact.createdAt)}</span>
                  <div
                    className="inline-flex rounded-[5px] border border-[var(--border-default)] bg-[var(--bg-surface)] p-0.5 font-mono text-[9.5px]"
                    role="group"
                    aria-label="Artifact Markdown view mode"
                  >
                    <button
                      type="button"
                      onClick={() => setPreviewRaw(false)}
                      className={`rounded-[4px] px-1.5 py-0.5 transition-colors ${
                        !previewRaw
                          ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                          : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                      }`}
                    >
                      Rendered
                    </button>
                    <button
                      type="button"
                      onClick={() => setPreviewRaw(true)}
                      className={`rounded-[4px] px-1.5 py-0.5 transition-colors ${
                        previewRaw
                          ? "bg-[var(--bg-surface-active)] text-[var(--fg-primary)]"
                          : "text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                      }`}
                    >
                      Raw MD
                    </button>
                  </div>
                </div>
              </div>

              {previewRaw ? (
                <pre className="overflow-x-auto whitespace-pre-wrap break-words rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-default)] p-4 font-mono text-[11.5px] leading-relaxed text-[var(--fg-primary)]">
                  {activeArtifact.contentMd}
                </pre>
              ) : (
                <div className="rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-default)] p-4 sm:p-5">
                  <RichText
                    content={activeArtifact.contentMd}
                    onCitationClick={onCitationClick}
                  />
                </div>
              )}
            </div>
          )
        ) : diffLoading ? (
          <div className="flex h-48 items-center justify-center text-xs text-[var(--fg-secondary)]">
            <Loader2 className="mr-2 h-4 w-4 animate-spin" /> Computing diff...
          </div>
        ) : diffError ? (
          <div className="rounded-[8px] border border-[#E5484D]/35 bg-[#E5484D]/10 p-3 text-xs text-[#F59497]">
            {diffError}
          </div>
        ) : !diffData ? (
          <div className="flex h-48 items-center justify-center text-xs text-[var(--fg-tertiary)]">
            No diff data available for this selection.
          </div>
        ) : showUnified && diffData.unifiedPatch ? (
          <pre className="overflow-x-auto rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-default)] p-3 font-mono text-[11.5px] leading-5 text-[var(--fg-primary)]">
            {diffData.unifiedPatch}
          </pre>
        ) : (
          <div className="overflow-hidden rounded-[8px] border border-[var(--border-default)] bg-[var(--bg-default)]">
            {/* Side-by-Side Column Headers */}
            <div className="grid grid-cols-2 border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] font-mono text-[11px] font-semibold">
              <div className="truncate border-r border-[var(--border-subtle)] px-3 py-1.5 text-[#F59497]">
                {diffData.oldLabel || "Previous / Baseline"}
              </div>
              <div className="truncate px-3 py-1.5 text-[#7DD394]">
                {diffData.newLabel || "Current / Enriched"}
              </div>
            </div>

            {renderedRows.length === 0 ? (
              <div className="p-4 text-center text-xs text-[var(--fg-tertiary)]">
                No differences detected between {diffData.oldLabel} and {diffData.newLabel}.
              </div>
            ) : (
              <div className="overflow-x-auto font-mono text-[11px] leading-5">
                {renderedRows.map((row, idx) => {
                  const colors = rowColors(row.type);
                  return (
                    <div
                      key={idx}
                      className="grid min-w-[620px] grid-cols-2 border-b border-[var(--border-subtle)] last:border-b-0"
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
