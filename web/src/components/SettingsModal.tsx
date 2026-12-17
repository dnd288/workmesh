import React, { useEffect, useMemo, useState } from "react";
import {
  Check,
  CheckCircle2,
  Copy,
  Cpu,
  Eye,
  EyeOff,
  KeyRound,
  Layers,
  Loader2,
  MessageSquareCode,
  Plug,
  RefreshCw,
  Save,
  Terminal,
  Workflow,
  X,
  XCircle,
  Zap,
} from "lucide-react";
import { api } from "../lib/api";
import { copyToClipboard } from "../lib/clipboard";
import type {
  Playbook,
  RolePersona,
  RunnerStatus,
  SettingStatus,
  SettingsResponse,
  TestConnectionResponse,
} from "../types";

export type SettingsTab = "playbooks" | "harness" | "keys";

interface SettingsModalProps {
  initialTab?: SettingsTab;
  onClose: () => void;
  onSaved: (res: SettingsResponse) => void;
}

const SYSTEM1_KEYS = new Set(["GEMINI_API_KEY", "TYPESAFE_JEV_API_KEY"]);

export const SettingsModal: React.FC<SettingsModalProps> = ({
  initialTab = "playbooks",
  onClose,
  onSaved,
}) => {
  const [tab, setTab] = useState<SettingsTab>(initialTab);
  const [loading, setLoading] = useState(true);
  const [data, setData] = useState<SettingsResponse | null>(null);
  const [selectedPbId, setSelectedPbId] = useState<string>("");

  const [banner, setBanner] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [syncing, setSyncing] = useState(false);
  const [reloading, setReloading] = useState(false);

  // Minimal Optional Keys drawer state
  const [secretDrafts, setSecretDrafts] = useState<Record<string, string>>({});
  const [clearQueue, setClearQueue] = useState<Record<string, boolean>>({});
  const [revealed, setRevealed] = useState<Record<string, boolean>>({});
  const [savingKeys, setSavingKeys] = useState(false);
  const [testingTarget, setTestingTarget] = useState<string | null>(null);
  const [testResult, setTestResult] = useState<TestConnectionResponse | null>(null);

  const applyPayload = (res: SettingsResponse) => {
    setData(res);
    const nonSecretDrafts: Record<string, string> = {};
    for (const st of res.settings ?? []) {
      if (!st.isSecret && st.value !== undefined) {
        nonSecretDrafts[st.key] = st.value;
      }
    }
    setSecretDrafts(nonSecretDrafts);
    setClearQueue({});
    setSelectedPbId((cur) => {
      if (cur && (res.playbooks ?? []).some((p) => p.id === cur)) return cur;
      return res.playbooks?.[0]?.id ?? "";
    });
  };

  useEffect(() => {
    let active = true;
    setLoading(true);
    api
      .getSettings()
      .then((res) => {
        if (active) applyPayload(res);
      })
      .catch((err) => {
        if (active) {
          setBanner({
            kind: "err",
            text: err instanceof Error ? err.message : "Failed to load Workbench overview",
          });
        }
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  const handleCopy = async (id: string, value: string) => {
    const ok = await copyToClipboard(value);
    if (ok) {
      setCopiedId(id);
      window.setTimeout(() => {
        setCopiedId((cur) => (cur === id ? null : cur));
      }, 1500);
    }
  };

  const handleSyncHostRunners = async () => {
    setSyncing(true);
    setBanner(null);
    try {
      const res = await api.syncHostRunners();
      applyPayload(res);
      onSaved(res);
      const syncedCount = res.syncedRunners?.length ?? Object.keys(res.runtimeProfiles.profiles).length;
      const reboundCount = res.reboundRoles?.length ?? 0;
      const parts = [`Synced ${syncedCount} ready runner(s)`];
      if ((res.added?.length ?? 0) > 0) parts.push(`added: ${res.added!.join(", ")}`);
      if ((res.removed?.length ?? 0) > 0) parts.push(`removed: ${res.removed!.join(", ")}`);
      if (reboundCount > 0) parts.push(`rebound ${reboundCount} playbook role(s)`);
      setBanner({ kind: "ok", text: parts.join(" · ") });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Host runner sync failed",
      });
    } finally {
      setSyncing(false);
    }
  };

  const handleReload = async () => {
    setReloading(true);
    setBanner(null);
    try {
      const res = await api.reloadSettings();
      applyPayload(res);
      onSaved(res);
      setBanner({ kind: "ok", text: "Reloaded playbooks, personas, skills, and runners from disk." });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Reload failed",
      });
    } finally {
      setReloading(false);
    }
  };

  const handleSaveKeys = async () => {
    setSavingKeys(true);
    setBanner(null);
    try {
      const values: Record<string, string> = {};
      for (const [k, v] of Object.entries(secretDrafts)) {
        if (clearQueue[k]) continue;
        if (v !== undefined && v.trim() !== "") values[k] = v.trim();
      }
      const clearKeys = Object.entries(clearQueue)
        .filter(([, on]) => on)
        .map(([k]) => k);
      const res = await api.saveSecrets({ values, clearKeys });
      applyPayload(res);
      onSaved(res);
      setBanner({ kind: "ok", text: "Saved optional keys & integrations." });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to save keys",
      });
    } finally {
      setSavingKeys(false);
    }
  };

  const handleTest = async (target: "gemini_decision" | "jev") => {
    setTestingTarget(target);
    setTestResult(null);
    try {
      const res = await api.testConnection({ target });
      setTestResult(res);
    } catch (err) {
      setTestResult({
        ok: false,
        target,
        latencyMs: 0,
        message: err instanceof Error ? err.message : "Connection test failed",
      });
    } finally {
      setTestingTarget(null);
    }
  };

  const playbooks = data?.playbooks ?? [];
  const selectedPlaybook: Playbook | undefined = useMemo(
    () => playbooks.find((p) => p.id === selectedPbId) ?? playbooks[0],
    [playbooks, selectedPbId]
  );

  const system1Settings = useMemo(
    () => (data?.settings ?? []).filter((s) => SYSTEM1_KEYS.has(s.key)),
    [data]
  );
  const optionalSettings = useMemo(
    () => (data?.settings ?? []).filter((s) => !SYSTEM1_KEYS.has(s.key)),
    [data]
  );

  const mcpUrl = data?.mcpUrl || "http://127.0.0.1:3090/mcp";
  const mcpSnippet = useMemo(
    () =>
      JSON.stringify(
        {
          mcpServers: {
            workmesh: { url: mcpUrl },
          },
        },
        null,
        2
      ),
    [mcpUrl]
  );

  const CopyBtn: React.FC<{ id: string; text: string; label?: string }> = ({
    id,
    text,
    label,
  }) => {
    const copied = copiedId === id;
    return (
      <button
        type="button"
        onClick={() => void handleCopy(id, text)}
        className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[10.5px] text-zinc-200 transition-colors hover:border-sky-500/50 hover:text-sky-200"
      >
        {copied ? (
          <Check className="h-3 w-3 text-emerald-400" />
        ) : (
          <Copy className="h-3 w-3 text-zinc-400" />
        )}
        <span>{copied ? "Copied!" : label || text}</span>
      </button>
    );
  };

  const renderSettingRow = (st: SettingStatus) => {
    const isQueuedClear = !!clearQueue[st.key];
    const isBool = st.inputType === "boolean";
    const draftVal = secretDrafts[st.key] ?? "";
    const showSecret = !!revealed[st.key];
    return (
      <div
        key={st.key}
        className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-zinc-800 bg-zinc-950/70 px-3 py-2"
      >
        <div className="min-w-[180px] flex-1">
          <div className="flex items-center gap-2">
            <span className="font-mono text-[11px] font-semibold text-zinc-200">{st.label}</span>
            <span
              className={`rounded border px-1.5 py-0.2 font-mono text-[9px] ${
                st.isSet && !isQueuedClear
                  ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                  : "border-zinc-700 bg-zinc-900 text-zinc-500"
              }`}
            >
              {isQueuedClear ? "CLEARING" : st.isSet ? st.maskedValue || "SET" : "UNSET"}
            </span>
          </div>
          <p className="mt-0.5 text-[10.5px] text-zinc-500">{st.hint}</p>
        </div>

        <div className="flex items-center gap-1.5">
          {isBool ? (
            <button
              type="button"
              onClick={() =>
                setSecretDrafts((prev) => ({
                  ...prev,
                  [st.key]: prev[st.key] === "true" ? "false" : "true",
                }))
              }
              className={`rounded border px-2.5 py-1 font-mono text-[10.5px] ${
                draftVal === "true"
                  ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-200"
                  : "border-zinc-700 bg-zinc-900 text-zinc-400"
              }`}
            >
              {draftVal === "true" ? "true" : "false"}
            </button>
          ) : (
            <div className="flex items-center gap-1">
              <input
                type={st.isSecret && !showSecret ? "password" : "text"}
                disabled={isQueuedClear}
                value={draftVal}
                onChange={(e) =>
                  setSecretDrafts((prev) => ({ ...prev, [st.key]: e.target.value }))
                }
                placeholder={st.isSet ? `Keep (${st.maskedValue || "set"})` : `Enter ${st.key}...`}
                className="w-48 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[11px] text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none disabled:opacity-40"
              />
              {st.isSecret && (
                <button
                  type="button"
                  onClick={() => setRevealed((p) => ({ ...p, [st.key]: !p[st.key] }))}
                  className="rounded border border-zinc-800 bg-zinc-900 p-1 text-zinc-400 hover:text-zinc-200"
                  title={showSecret ? "Hide" : "Reveal"}
                >
                  {showSecret ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                </button>
              )}
              {st.isSet && (
                <button
                  type="button"
                  onClick={() => setClearQueue((p) => ({ ...p, [st.key]: !p[st.key] }))}
                  className={`rounded border px-1.5 py-1 font-mono text-[9.5px] ${
                    isQueuedClear
                      ? "border-rose-500/50 bg-rose-500/15 text-rose-200"
                      : "border-zinc-800 bg-zinc-900 text-zinc-500 hover:text-zinc-300"
                  }`}
                >
                  {isQueuedClear ? "Undo" : "Clear"}
                </button>
              )}
            </div>
          )}
        </div>
      </div>
    );
  };

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="flex max-h-[88vh] w-full max-w-5xl flex-col overflow-hidden rounded-[8px] border border-[var(--border-strong)] bg-[var(--bg-surface)] shadow-[var(--shadow-modal)]">
        {/* Header */}
        <div className="flex items-center justify-between border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-4 py-3">
          <div className="flex items-center gap-2.5">
            <Layers className="h-4 w-4 text-[var(--fg-secondary)]" />
            <div>
              <h2 className="text-[14px] font-semibold tracking-[-0.01em] text-[var(--fg-primary)]">
                Workmesh Playbooks &amp; Harness Registry
              </h2>
              <p className="text-[11px] text-[var(--fg-secondary)]">
                Display-first view · Configure workflows via chat in your coding harness · Esc to close
              </p>
            </div>
          </div>

          <button
            type="button"
            onClick={onClose}
            className="rounded-[6px] border border-[var(--border-default)] bg-[var(--bg-inset)] p-1.5 text-[var(--fg-secondary)] hover:border-[var(--border-strong)] hover:text-[var(--fg-primary)]"
            aria-label="Close Settings modal"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* 3 Clean Tabs */}
        <div className="flex border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] px-4">
          {(
            [
              { id: "playbooks", label: "Playbooks & Team", icon: Workflow },
              { id: "harness", label: "Harness & Setup", icon: Terminal },
              { id: "keys", label: "Optional Keys", icon: KeyRound },
            ] as const
          ).map((item) => {
            const Icon = item.icon;
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => setTab(item.id)}
                className={`inline-flex items-center gap-1.5 border-b-2 px-3 py-2.5 text-xs font-medium transition-colors ${
                  active
                    ? "border-white text-[var(--fg-primary)]"
                    : "border-transparent text-[var(--fg-secondary)] hover:text-[var(--fg-primary)]"
                }`}
              >
                <Icon className="h-3.5 w-3.5" />
                <span>{item.label}</span>
              </button>
            );
          })}
        </div>

        {banner && (
          <div
            className={`mx-4 mt-3 flex items-center justify-between rounded border px-3 py-1.5 text-xs ${
              banner.kind === "ok"
                ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                : "border-rose-500/40 bg-rose-500/10 text-rose-200"
            }`}
          >
            <span>{banner.text}</span>
            <button
              type="button"
              onClick={() => setBanner(null)}
              className="font-mono text-[10px] underline"
            >
              dismiss
            </button>
          </div>
        )}

        {/* Body */}
        <div className="min-h-0 flex-1 overflow-y-auto p-4">
          {loading || !data ? (
            <div className="flex h-48 items-center justify-center text-xs text-zinc-400">
              <Loader2 className="mr-2 h-4 w-4 animate-spin text-sky-400" />
              Loading Workbench overview...
            </div>
          ) : tab === "playbooks" ? (
            <div className="grid grid-cols-1 gap-4 md:grid-cols-[240px_1fr]">
              {/* Left Playbook Selector */}
              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <span className="font-mono text-[10px] font-bold uppercase tracking-wider text-zinc-500">
                    Playbooks ({playbooks.length})
                  </span>
                  <button
                    type="button"
                    onClick={() => void handleReload()}
                    disabled={reloading}
                    className="inline-flex items-center gap-1 font-mono text-[10px] text-sky-400 hover:underline disabled:opacity-50"
                  >
                    <RefreshCw className={`h-2.5 w-2.5 ${reloading ? "animate-spin" : ""}`} />
                    <span>Reload</span>
                  </button>
                </div>

                {playbooks.map((pb) => {
                  const active = selectedPlaybook?.id === pb.id;
                  return (
                    <button
                      key={pb.id}
                      type="button"
                      onClick={() => setSelectedPbId(pb.id)}
                      className={`w-full rounded-lg border p-2.5 text-left transition-colors ${
                        active
                          ? "border-sky-500/60 bg-sky-500/10"
                          : "border-zinc-800 bg-zinc-900/50 hover:border-zinc-700"
                      }`}
                    >
                      <div className="font-mono text-[11px] font-bold text-sky-300">{pb.id}</div>
                      <div className="mt-0.5 text-xs font-medium text-zinc-200">{pb.name}</div>
                      <div className="mt-1 font-mono text-[10px] text-zinc-500">
                        {Object.keys(pb.roles).length} roles · {pb.stages.length} stages ·{" "}
                        {pb.workspaceMode}
                      </div>
                    </button>
                  );
                })}

                <div className="rounded-lg border border-zinc-800 bg-zinc-900/30 p-2.5 text-[10.5px] text-zinc-400">
                  <div className="font-mono text-[10px] font-bold uppercase text-zinc-500">
                    Skills Loaded
                  </div>
                  <div className="mt-1 font-mono text-zinc-300">
                    {data.skillsCatalog?.length ?? 0} Workmesh shared ·{" "}
                    {data.hostSkills?.length ?? 0} host discovered
                  </div>
                </div>
              </div>

              {/* Right Read-Only Playbook Inspector */}
              <div className="space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-sky-500/30 bg-sky-500/10 p-3">
                  <div className="flex items-start gap-2.5">
                    <MessageSquareCode className="mt-0.5 h-4 w-4 shrink-0 text-sky-300" />
                    <div>
                      <div className="text-xs font-bold text-sky-100">
                        Tạo hoặc chỉnh Playbook, Agent &amp; Skill bằng cách chat
                      </div>
                      <div className="mt-0.5 text-[11px] text-sky-200/80">
                        Web UI tập trung hiển thị &amp; HITL Approve. Mọi tùy chỉnh dùng skill{" "}
                        <span className="font-mono">workmesh-brainstorm</span> hoặc{" "}
                        <span className="font-mono">workmesh-builder</span> qua MCP.
                      </div>
                    </div>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    <CopyBtn id="chat-builder" text="agy --agent workmesh-builder" />
                    <CopyBtn id="chat-setup" text="workmesh setup" />
                  </div>
                </div>

                {selectedPlaybook ? (
                  <>
                    {/* DAG Stages Strip */}
                    <div className="rounded-lg border border-zinc-800 bg-zinc-900/40 p-3">
                      <div className="mb-2 flex items-center justify-between">
                        <span className="font-mono text-[10px] font-bold uppercase tracking-wider text-zinc-400">
                          DAG Stages ({selectedPlaybook.stages.length})
                        </span>
                        <span className="font-mono text-[10px] text-zinc-500">
                          mode: {selectedPlaybook.workspaceMode}
                        </span>
                      </div>
                      <div className="flex flex-wrap gap-1.5">
                        {selectedPlaybook.stages.map((st, idx) => (
                          <div
                            key={st.id}
                            className="inline-flex items-center gap-1.5 rounded border border-zinc-800 bg-zinc-950 px-2 py-1 font-mono text-[10.5px]"
                          >
                            <span className="text-zinc-500">{idx + 1}.</span>
                            <span className="font-semibold text-zinc-200">{st.id}</span>
                            <span className="rounded bg-zinc-900 px-1 text-[9.5px] text-sky-300">
                              {st.kind}
                            </span>
                            {st.role && <span className="text-zinc-400">→ {st.role}</span>}
                          </div>
                        ))}
                      </div>
                    </div>

                    {/* Agent Roster Cards (Read-Only) */}
                    <div className="space-y-2.5">
                      <div className="font-mono text-[10px] font-bold uppercase tracking-wider text-zinc-400">
                        Agent Team Roster ({Object.keys(selectedPlaybook.roles).length})
                      </div>
                      <div className="grid grid-cols-1 gap-2.5 lg:grid-cols-2">
                        {Object.entries(selectedPlaybook.roles).map(([roleId, role]) => {
                          const persona: RolePersona | undefined =
                            data.playbookPersonas?.[selectedPlaybook.id]?.[roleId];
                          const rStat = data.runnerStatus?.[role.profile];
                          const isReady = rStat?.ready ?? true;
                          const allSkills = [
                            ...(role.skills ?? []),
                            ...(persona?.localSkills ?? []).map((s) => `role:${s}`),
                          ];
                          return (
                            <div
                              key={roleId}
                              className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-3"
                            >
                              <div className="flex items-start justify-between gap-2">
                                <div>
                                  <div className="flex items-center gap-1.5">
                                    <span className="font-mono text-xs font-bold text-sky-300">
                                      {role.mention || `@${roleId}`}
                                    </span>
                                    <span className="text-xs font-semibold text-zinc-100">
                                      {role.label}
                                    </span>
                                  </div>
                                  <div className="mt-1 flex flex-wrap items-center gap-1.5 font-mono text-[10px]">
                                    <span
                                      className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 ${
                                        isReady
                                          ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                                          : "border-amber-500/40 bg-amber-500/10 text-amber-300"
                                      }`}
                                      title={rStat?.reason || role.profile}
                                    >
                                      {role.profile}
                                      {role.model ? ` / ${role.model}` : ""}
                                    </span>
                                  </div>
                                </div>
                              </div>

                              {allSkills.length > 0 && (
                                <div className="mt-2 flex flex-wrap gap-1">
                                  {allSkills.map((sk) => (
                                    <span
                                      key={sk}
                                      className="rounded border border-zinc-800 bg-zinc-950 px-1.5 py-0.5 font-mono text-[9.5px] text-zinc-300"
                                    >
                                      {sk}
                                    </span>
                                  ))}
                                </div>
                              )}

                              {(persona?.soulMd || persona?.memoryMd) && (
                                <details className="mt-2 rounded border border-zinc-800/80 bg-zinc-950/60 px-2.5 py-1.5">
                                  <summary className="cursor-pointer font-mono text-[10px] text-zinc-400 hover:text-zinc-200">
                                    Preview SOUL.md &amp; MEMORY.md
                                  </summary>
                                  <div className="mt-2 space-y-2 text-[11px] text-zinc-300">
                                    {persona.soulMd && (
                                      <pre className="max-h-32 overflow-y-auto whitespace-pre-wrap rounded bg-zinc-900/70 p-2 font-mono text-[10px]">
                                        {persona.soulMd}
                                      </pre>
                                    )}
                                    {persona.memoryMd && (
                                      <pre className="max-h-24 overflow-y-auto whitespace-pre-wrap rounded bg-zinc-900/70 p-2 font-mono text-[10px] text-zinc-400">
                                        {persona.memoryMd}
                                      </pre>
                                    )}
                                  </div>
                                </details>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  </>
                ) : (
                  <div className="rounded-lg border border-zinc-800 p-6 text-center text-xs text-zinc-500">
                    No Playbooks found. Run <span className="font-mono">workmesh setup</span> or ask{" "}
                    <span className="font-mono">workmesh-builder</span> to create one.
                  </div>
                )}
              </div>
            </div>
          ) : tab === "harness" ? (
            <div className="space-y-4">
              {/* Sync & Detected CLIs */}
              <div className="rounded-lg border border-zinc-800 bg-zinc-900/40 p-3.5">
                <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="flex items-center gap-1.5 text-xs font-bold text-zinc-100">
                      <Cpu className="h-4 w-4 text-sky-400" />
                      <span>Detected Harnesses &amp; Active Runners</span>
                    </div>
                    <p className="mt-0.5 text-[11px] text-zinc-400">
                      One clean runner per logged-in CLI on this machine. Sync after logging into a
                      new CLI.
                    </p>
                  </div>
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      onClick={() => void handleReload()}
                      disabled={reloading}
                      className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-[11px] text-zinc-200 hover:bg-zinc-800 disabled:opacity-50"
                    >
                      <RefreshCw className={`h-3 w-3 ${reloading ? "animate-spin" : ""}`} />
                      <span>Reload</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleSyncHostRunners()}
                      disabled={syncing}
                      className="inline-flex items-center gap-1.5 rounded-[6px] bg-white px-3 py-1.5 text-[11.5px] font-medium text-black transition-colors hover:bg-[#E5E5E5] disabled:opacity-50"
                    >
                      {syncing ? (
                        <Loader2 className="h-3 w-3 animate-spin" />
                      ) : (
                        <Zap className="h-3 w-3" />
                      )}
                      <span>Sync Host Runners</span>
                    </button>
                  </div>
                </div>

                {/* Active Configured Runners */}
                <div className="mb-3 grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
                  {Object.entries(data.runtimeProfiles.profiles).map(([id, prof]) => {
                    const st: RunnerStatus | undefined = data.runnerStatus?.[id];
                    const ready = st?.ready ?? false;
                    return (
                      <div
                        key={id}
                        className="rounded-md border border-zinc-800 bg-zinc-950/80 p-2.5 font-mono text-[10.5px]"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-bold text-sky-300">{id}</span>
                          <span
                            className={`rounded border px-1.5 py-0.2 text-[9px] ${
                              ready
                                ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                                : "border-amber-500/40 bg-amber-500/10 text-amber-300"
                            }`}
                          >
                            {ready ? "READY" : "NOT READY"}
                          </span>
                        </div>
                        <div className="mt-1 text-zinc-400">
                          {prof.executor}
                          {prof.model ? ` · ${prof.model}` : ""}
                        </div>
                        {prof.fallback && prof.fallback.length > 0 && (
                          <div className="mt-1 text-[9.5px] text-amber-300/90">
                            fallback → {prof.fallback.join(" → ")}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>

                {/* 7 CLI Host Probes */}
                <div className="font-mono text-[10px] font-bold uppercase tracking-wider text-zinc-500">
                  Machine CLI Auth Scan ({(data.detectedHostCLIs ?? []).length})
                </div>
                <div className="mt-1.5 grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                  {(data.detectedHostCLIs ?? []).map((cli) => (
                    <div
                      key={cli.executor}
                      className="flex items-center justify-between gap-2 rounded border border-zinc-800/80 bg-zinc-950/60 px-2.5 py-1.5 font-mono text-[10.5px]"
                    >
                      <div className="flex min-w-0 items-center gap-1.5">
                        {cli.ready ? (
                          <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-400" />
                        ) : cli.binaryFound ? (
                          <XCircle className="h-3.5 w-3.5 shrink-0 text-amber-400" />
                        ) : (
                          <XCircle className="h-3.5 w-3.5 shrink-0 text-zinc-600" />
                        )}
                        <span className="font-bold text-zinc-200">{cli.executor}</span>
                        <span className="truncate text-[10px] text-zinc-500">{cli.reason}</span>
                      </div>
                      <span
                        className={`shrink-0 rounded px-1.5 py-0.2 text-[9px] ${
                          cli.ready
                            ? "bg-emerald-500/15 text-emerald-300"
                            : cli.binaryFound
                            ? "bg-amber-500/15 text-amber-300"
                            : "bg-zinc-900 text-zinc-500"
                        }`}
                      >
                        {cli.ready ? "READY" : cli.binaryFound ? "NOT LOGGED IN" : "NOT FOUND"}
                      </span>
                    </div>
                  ))}
                </div>
              </div>

              {/* Connect Your Coding Harness */}
              <div className="rounded-lg border border-zinc-800 bg-zinc-900/40 p-3.5">
                <div className="flex items-center gap-1.5 text-xs font-bold text-zinc-100">
                  <Plug className="h-4 w-4 text-sky-400" />
                  <span>Plug into Your Coding Harness (1-Command Setup)</span>
                </div>
                <p className="mt-0.5 text-[11px] text-zinc-400">
                  Run the interactive installer to plug MCP, Skills (
                  <span className="font-mono">workmesh-brainstorm</span>,{" "}
                  <span className="font-mono">workmesh-architect</span>,{" "}
                  <span className="font-mono">workmesh-run</span>) &amp; builder agent into{" "}
                  <span className="font-mono">agy / claude / opencode / omp / codex / cursor</span>:
                </p>

                <div className="mt-3 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-950 px-3 py-2">
                    <span className="font-mono text-[11px] text-zinc-300">
                      Interactive TUI installer
                    </span>
                    <CopyBtn id="setup-cmd" text="workmesh setup" />
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-950 px-3 py-2">
                    <span className="font-mono text-[11px] text-zinc-300">
                      Streamable HTTP MCP endpoint
                    </span>
                    <div className="flex flex-wrap gap-1.5">
                      <CopyBtn id="mcp-url" text={mcpUrl} />
                      {data.tailscaleMcpUrl && (
                        <CopyBtn
                          id="ts-mcp-url"
                          text={data.tailscaleMcpUrl}
                          label={`Tailscale: ${data.tailscaleMcpUrl}`}
                        />
                      )}
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-950 px-3 py-2">
                    <span className="font-mono text-[11px] text-zinc-300">
                      Generic MCP JSON config snippet
                    </span>
                    <CopyBtn id="mcp-json" text={mcpSnippet} label="Copy mcpServers JSON" />
                  </div>
                </div>
              </div>
            </div>
          ) : (
            <div className="space-y-4">
              <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs text-emerald-100">
                CLI harnesses use your logged-in machine accounts with <strong>0 API keys</strong>{" "}
                needed. Only add keys below if you want fast System 1 decision gates or external
                integrations (CRM / GitHub / Mello / Mework).
              </div>

              {/* System 1 Decision Gate */}
              <div className="space-y-2 rounded-lg border border-zinc-800 bg-zinc-900/40 p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="text-xs font-bold text-zinc-100">
                      System 1 Decision Gate (Optional)
                    </div>
                    <div className="text-[11px] text-zinc-400">
                      Default routing:{" "}
                      <span className="font-mono text-sky-300">
                        {data.runtimeProfiles.defaultEvaluator || "auto"}
                      </span>
                    </div>
                  </div>
                  <div className="flex gap-1.5">
                    <button
                      type="button"
                      disabled={testingTarget !== null}
                      onClick={() => void handleTest("gemini_decision")}
                      className="rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[10px] text-zinc-200 hover:bg-zinc-800 disabled:opacity-50"
                    >
                      {testingTarget === "gemini_decision" ? "Testing..." : "Test Gemini Decision"}
                    </button>
                    <button
                      type="button"
                      disabled={testingTarget !== null}
                      onClick={() => void handleTest("jev")}
                      className="rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[10px] text-zinc-200 hover:bg-zinc-800 disabled:opacity-50"
                    >
                      {testingTarget === "jev" ? "Testing..." : "Test Jev"}
                    </button>
                  </div>
                </div>

                {testResult && (
                  <div
                    className={`rounded border px-2.5 py-1.5 font-mono text-[10.5px] ${
                      testResult.ok
                        ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                        : "border-rose-500/40 bg-rose-500/10 text-rose-200"
                    }`}
                  >
                    [{testResult.target}] {testResult.message} ({testResult.latencyMs}ms)
                  </div>
                )}

                <div className="space-y-1.5">{system1Settings.map(renderSettingRow)}</div>
              </div>

              {/* Optional Integrations */}
              <details className="rounded-lg border border-zinc-800 bg-zinc-900/40 p-3.5">
                <summary className="cursor-pointer text-xs font-bold text-zinc-200">
                  Optional API Fallback &amp; External Integrations ({optionalSettings.length})
                </summary>
                <div className="mt-3 space-y-1.5">{optionalSettings.map(renderSettingRow)}</div>
              </details>

              <div className="flex justify-end">
                <button
                  type="button"
                  disabled={savingKeys}
                  onClick={() => void handleSaveKeys()}
                  className="inline-flex items-center gap-1.5 rounded-[6px] bg-white px-3.5 py-1.5 text-xs font-medium text-black transition-colors hover:bg-[#E5E5E5] disabled:opacity-50"
                >
                  {savingKeys ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Save className="h-3.5 w-3.5" />
                  )}
                  <span>Save Optional Keys</span>
                </button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
