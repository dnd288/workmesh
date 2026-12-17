import React, { useEffect, useMemo, useState } from "react";
import {
  Check,
  CheckCircle2,
  Copy,
  Cpu,
  Download,
  Eye,
  EyeOff,
  KeyRound,
  Loader2,
  Plug,
  Plus,
  RefreshCw,
  Save,
  Shield,
  Sliders,
  Trash2,
  Workflow,
  X,
  XCircle,
  Zap,
} from "lucide-react";
import { api } from "../lib/api";
import type {
  CLIModelOption,
  EvaluatorConfig,
  Playbook,
  ProfileConfig,
  ProviderPreset,
  RunnerStatus,
  RuntimeProfilesResponse,
  SettingStatus,
  SettingsResponse,
  TestConnectionResponse,
} from "../types";

type SettingsTab = "keys" | "profiles" | "roles" | "integrations";

interface SettingsModalProps {
  initialTab?: SettingsTab;
  onClose: () => void;
  onSaved: (res: SettingsResponse) => void;
}

const EXECUTOR_OPTIONS = ["api", "claude", "agy", "opencode", "pi", "codex", "muse", "omp"];

export const SettingsModal: React.FC<SettingsModalProps> = ({
  initialTab = "keys",
  onClose,
  onSaved,
}) => {
  const [tab, setTab] = useState<SettingsTab>(initialTab);
  const [loading, setLoading] = useState(true);
  const [data, setData] = useState<SettingsResponse | null>(null);

  // Editable secret/setting drafts
  const [secretDrafts, setSecretDrafts] = useState<Record<string, string>>({});
  const [clearQueue, setClearQueue] = useState<Record<string, boolean>>({});
  const [revealed, setRevealed] = useState<Record<string, boolean>>({});
  const [customKeyName, setCustomKeyName] = useState("");
  const [customKeyVal, setCustomKeyVal] = useState("");

  // Editable Jev + Profiles copy
  const [rpDraft, setRpDraft] = useState<RuntimeProfilesResponse | null>(null);
  const [newProfileId, setNewProfileId] = useState("");
  const [showOptionalKeys, setShowOptionalKeys] = useState(false);
  const [agyModels, setAgyModels] = useState<CLIModelOption[]>([]);
  const [refreshingAgyModels, setRefreshingAgyModels] = useState(false);

  // Playbook Agents Studio state
  const [selectedPbId, setSelectedPbId] = useState<string>("");
  const [selectedRoleId, setSelectedRoleId] = useState<string>("");
  const [creatingRole, setCreatingRole] = useState(false);
  const [newRoleId, setNewRoleId] = useState("");
  const [agentLabel, setAgentLabel] = useState("");
  const [agentMention, setAgentMention] = useState("");
  const [agentProfile, setAgentProfile] = useState("");
  const [agentModel, setAgentModel] = useState("");
  const [agentSkills, setAgentSkills] = useState<string[]>([]);
  const [agentArtifactsText, setAgentArtifactsText] = useState("");
  const [agentSoulMd, setAgentSoulMd] = useState("");
  const [agentMemoryMd, setAgentMemoryMd] = useState("");

  // Inline Skill Editor drawer & Host Skills state
  const [skillDrawerOpen, setSkillDrawerOpen] = useState(false);
  const [skillDraftSlug, setSkillDraftSlug] = useState("");
  const [skillDraftScope, setSkillDraftScope] = useState<"shared" | "role">("shared");
  const [skillDraftContent, setSkillDraftContent] = useState("");
  const [showHostSkills, setShowHostSkills] = useState(false);
  const [hostSkillFilter, setHostSkillFilter] = useState("");
  const [mcpCopied, setMcpCopied] = useState(false);

  // Save / Probe feedback
  const [saving, setSaving] = useState(false);
  const [banner, setBanner] = useState<{ kind: "ok" | "err"; text: string } | null>(null);
  const [probeBusy, setProbeBusy] = useState<string | null>(null);
  const [probeResults, setProbeResults] = useState<Record<string, TestConnectionResponse>>({});

  const applySettingsPayload = (res: SettingsResponse) => {
    setData(res);
    setRpDraft(structuredClone(res.runtimeProfiles));
    if (res.cliModelCatalog?.agy) {
      setAgyModels(res.cliModelCatalog.agy);
    }
    if (
      res.settings.some(
        (s) =>
          s.group === "providers" &&
          s.key !== "GEMINI_API_KEY" &&
          s.key !== "TYPESAFE_JEV_API_KEY" &&
          s.isSet
      )
    ) {
      setShowOptionalKeys(true);
    }

    const nextDrafts: Record<string, string> = {};
    for (const st of res.settings) {
      if (!st.isSecret) {
        nextDrafts[st.key] = st.value ?? (st.inputType === "boolean" ? "false" : "");
      } else {
        nextDrafts[st.key] = "";
      }
    }
    setSecretDrafts(nextDrafts);
    setClearQueue({});

    const activePb =
      res.playbooks.find((p) => p.id === selectedPbId) ?? res.playbooks[0];
    if (activePb) {
      setSelectedPbId(activePb.id);
      const roleKeys = Object.keys(activePb.roles).sort();
      const nextRole =
        selectedRoleId && activePb.roles[selectedRoleId]
          ? selectedRoleId
          : roleKeys[0] ?? "";
      setSelectedRoleId(nextRole);
    }
  };

  const loadSettings = async () => {
    setLoading(true);
    setBanner(null);
    try {
      const res = await api.getSettings();
      applySettingsPayload(res);
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to load settings",
      });
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadSettings();
  }, []);

  const selectedPlaybook: Playbook | undefined = useMemo(
    () => data?.playbooks.find((p) => p.id === selectedPbId),
    [data?.playbooks, selectedPbId]
  );

  const loadAgentDraft = (pb: Playbook | undefined, roleId: string, src: SettingsResponse | null) => {
    if (!pb || !roleId || !pb.roles[roleId]) return;
    const role = pb.roles[roleId]!;
    const persona = src?.playbookPersonas?.[pb.id]?.[roleId];
    setAgentLabel(persona?.label || role.label || roleId);
    setAgentMention(persona?.mention || role.mention || `@${roleId}`);
    setAgentProfile(persona?.profile || role.profile || "");
    setAgentModel(persona?.model ?? role.model ?? "");
    setAgentSkills([...(persona?.skills ?? role.skills ?? [])]);
    setAgentArtifactsText((persona?.canWriteArtifacts ?? role.canWriteArtifacts ?? []).join(", "));
    setAgentSoulMd(persona?.soulMd ?? "");
    setAgentMemoryMd(persona?.memoryMd ?? "");
  };

  useEffect(() => {
    if (!selectedPlaybook || creatingRole) return;
    const roleKeys = Object.keys(selectedPlaybook.roles).sort();
    const targetRole =
      selectedRoleId && selectedPlaybook.roles[selectedRoleId]
        ? selectedRoleId
        : roleKeys[0] ?? "";
    if (targetRole !== selectedRoleId) {
      setSelectedRoleId(targetRole);
    }
    if (targetRole) {
      loadAgentDraft(selectedPlaybook, targetRole, data);
    }
  }, [selectedPlaybook, selectedRoleId, data, creatingRole]);

  const providerSettings = useMemo(
    () => (data?.settings ?? []).filter((s) => s.group === "providers"),
    [data?.settings]
  );
  const system1KeySettings = useMemo(
    () =>
      providerSettings.filter(
        (s) => s.key === "GEMINI_API_KEY" || s.key === "TYPESAFE_JEV_API_KEY"
      ),
    [providerSettings]
  );
  const optionalApiKeySettings = useMemo(
    () =>
      providerSettings.filter(
        (s) => s.key !== "GEMINI_API_KEY" && s.key !== "TYPESAFE_JEV_API_KEY"
      ),
    [providerSettings]
  );
  const optionalKeysSetCount = useMemo(
    () => optionalApiKeySettings.filter((s) => s.isSet).length,
    [optionalApiKeySettings]
  );
  const integrationSettings = useMemo(
    () => (data?.settings ?? []).filter((s) => s.group === "integrations"),
    [data?.settings]
  );

  const jevEvaluator: EvaluatorConfig = rpDraft?.evaluators?.jev ?? {
    kind: "jev",
    baseUrl: "https://api.typesafe.ai/v1",
    model: "jev-latest",
    apiKeyEnv: "TYPESAFE_JEV_API_KEY",
    timeoutMs: 8000,
    maxStateTokens: 64000,
    maxQuestionTokens: 32000,
    allowLongContext262k: false,
    fallbackProfile: "deepseek_api",
  };

  const geminiEvaluator: EvaluatorConfig = rpDraft?.evaluators?.gemini_decision ?? {
    kind: "gemini_decision",
    baseUrl: "https://generativelanguage.googleapis.com/v1beta",
    model: "gemini-decision-2",
    apiKeyEnv: "GEMINI_API_KEY",
    timeoutMs: 10000,
    maxStateTokens: 64000,
    maxQuestionTokens: 32000,
    allowLongContext262k: true,
    fallbackProfile: "deepseek_api",
  };

  const updateEvaluatorField = <K extends keyof EvaluatorConfig>(
    id: "jev" | "gemini_decision",
    key: K,
    val: EvaluatorConfig[K]
  ) => {
    setRpDraft((prev) => {
      if (!prev) return prev;
      const def = id === "gemini_decision" ? geminiEvaluator : jevEvaluator;
      const cur = prev.evaluators?.[id] ?? def;
      return {
        ...prev,
        evaluators: {
          ...prev.evaluators,
          [id]: { ...cur, kind: cur.kind || id, [key]: val },
        },
      };
    });
  };

  const handleSaveKeysAndJev = async () => {
    setSaving(true);
    setBanner(null);
    try {
      // 1. Save secret/env updates (including optional custom key)
      const values: Record<string, string> = {};
      const clearKeys: string[] = [];

      for (const st of providerSettings) {
        if (clearQueue[st.key]) {
          clearKeys.push(st.key);
          continue;
        }
        const v = (secretDrafts[st.key] ?? "").trim();
        if (v !== "") values[st.key] = v;
      }

      if (customKeyName.trim() && customKeyVal.trim()) {
        values[customKeyName.trim().toUpperCase()] = customKeyVal.trim();
      }

      let latest = await api.saveSecrets({ values, clearKeys });

      // 2. Also save System 1 defaultEngine + evaluator configs if edited
      if (rpDraft) {
        latest = await api.saveProfiles({
          ...latest.runtimeProfiles,
          defaultEvaluator:
            rpDraft.defaultEvaluator ?? latest.runtimeProfiles.defaultEvaluator ?? "auto",
          evaluators: {
            ...latest.runtimeProfiles.evaluators,
            ...rpDraft.evaluators,
          },
        });
      }

      setCustomKeyName("");
      setCustomKeyVal("");
      applySettingsPayload(latest);
      onSaved(latest);
      setBanner({
        kind: "ok",
        text: `Saved & hot-reloaded to ${latest.secretsPath || "data/secrets.env"} (no restart needed).`,
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to save API keys",
      });
    } finally {
      setSaving(false);
    }
  };

  const handleSaveIntegrations = async () => {
    setSaving(true);
    setBanner(null);
    try {
      const values: Record<string, string> = {};
      const clearKeys: string[] = [];

      for (const st of integrationSettings) {
        if (clearQueue[st.key]) {
          clearKeys.push(st.key);
          continue;
        }
        const v = (secretDrafts[st.key] ?? "").trim();
        if (st.isSecret) {
          if (v !== "") values[st.key] = v;
        } else {
          if (v === "" && st.isSet) {
            clearKeys.push(st.key);
          } else if (v !== "") {
            values[st.key] = v;
          }
        }
      }

      const latest = await api.saveSecrets({ values, clearKeys });
      applySettingsPayload(latest);
      onSaved(latest);
      setBanner({
        kind: "ok",
        text: "Saved integration settings & reloaded adapters live.",
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to save integrations",
      });
    } finally {
      setSaving(false);
    }
  };

  const handleSaveProfiles = async () => {
    if (!rpDraft) return;
    setSaving(true);
    setBanner(null);
    try {
      const latest = await api.saveProfiles(rpDraft);
      applySettingsPayload(latest);
      onSaved(latest);
      setBanner({
        kind: "ok",
        text: `Saved ${Object.keys(latest.runtimeProfiles.profiles).length} runners to ${latest.profilesPath} & hot-reloaded.`,
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to save runners",
      });
    } finally {
      setSaving(false);
    }
  };

  const beginCreateRole = () => {
    if (!rpDraft) return;
    const runnerKeys = Object.keys(rpDraft.profiles).sort();
    const firstRunner = rpDraft.profiles["agy"] ? "agy" : runnerKeys[0] ?? "";
    setCreatingRole(true);
    setNewRoleId("");
    setAgentLabel("");
    setAgentMention("");
    setAgentProfile(firstRunner);
    setAgentModel("");
    setAgentSkills(["citation-discipline"]);
    setAgentArtifactsText("");
    setAgentSoulMd(
      "# Agent Soul\n\nDescribe this agent's identity, responsibilities, evidence rules, and boundaries.\n"
    );
    setAgentMemoryMd("## Durable Decisions & Lessons\n");
    setBanner(null);
  };

  const handleSaveAgentRole = async () => {
    if (!selectedPlaybook) return;
    const targetId = creatingRole
      ? newRoleId
          .trim()
          .toLowerCase()
          .replace(/[^a-z0-9_-]+/g, "_")
      : selectedRoleId;
    if (!targetId) {
      setBanner({ kind: "err", text: "Role ID is required (lowercase letters, digits, _ or -)." });
      return;
    }
    setSaving(true);
    setBanner(null);
    try {
      const canWriteArtifacts = agentArtifactsText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      const latest = await api.upsertPlaybookRole(selectedPlaybook.id, targetId, {
        label: agentLabel.trim() || targetId,
        mention: agentMention.trim() || `@${targetId}`,
        profile: agentProfile,
        model: agentModel.trim(),
        skills: agentSkills,
        canWriteArtifacts,
        soulMd: agentSoulMd,
        memoryMd: agentMemoryMd,
      });
      setCreatingRole(false);
      setSelectedRoleId(targetId);
      applySettingsPayload(latest);
      loadAgentDraft(
        latest.playbooks.find((p) => p.id === selectedPlaybook.id),
        targetId,
        latest
      );
      onSaved(latest);
      const effRunner = rpDraft?.profiles[agentProfile];
      const effModel = agentModel.trim() || effRunner?.model || "";
      setBanner({
        kind: "ok",
        text: `Saved agent @${targetId} (${agentProfile}${effModel ? `/${effModel}` : ""}) with SOUL.md, MEMORY.md & ${agentSkills.length} skill(s) → hot-reloaded.`,
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to save playbook agent",
      });
    } finally {
      setSaving(false);
    }
  };

  const handleDeleteAgentRole = async (roleId: string) => {
    if (!selectedPlaybook) return;
    setSaving(true);
    setBanner(null);
    try {
      const latest = await api.deletePlaybookRole(selectedPlaybook.id, roleId);
      const updatedPb = latest.playbooks.find((p) => p.id === selectedPlaybook.id);
      const nextFirst = updatedPb ? Object.keys(updatedPb.roles).sort()[0] ?? "" : "";
      setCreatingRole(false);
      setSelectedRoleId(nextFirst);
      applySettingsPayload(latest);
      if (nextFirst) {
        loadAgentDraft(updatedPb, nextFirst, latest);
      }
      onSaved(latest);
      setBanner({
        kind: "ok",
        text: `Deleted agent @${roleId} from ${selectedPlaybook.id}.`,
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Cannot delete agent role",
      });
    } finally {
      setSaving(false);
    }
  };

  const openSkillEditor = (slug = "", scope: "shared" | "role" = "shared", content = "") => {
    setSkillDraftSlug(slug);
    setSkillDraftScope(scope);
    setSkillDraftContent(
      content ||
        `---\nname: ${slug || "my-custom-skill"}\ndescription: Reusable procedural skill loaded into the runner folder.\n---\n# Protocol\n\n1. Step-by-step instructions...\n`
    );
    setSkillDrawerOpen(true);
  };

  const handleSaveSkillDoc = async () => {
    const slug = skillDraftSlug
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9_-]+/g, "-");
    if (!slug) {
      setBanner({ kind: "err", text: "Skill slug is required." });
      return;
    }
    setSaving(true);
    setBanner(null);
    try {
      const payload =
        skillDraftScope === "role" && selectedPlaybook && selectedRoleId && !creatingRole
          ? {
              content: skillDraftContent,
              playbookId: selectedPlaybook.id,
              roleId: selectedRoleId,
            }
          : { content: skillDraftContent };
      const latest = await api.saveSkill(slug, payload);
      applySettingsPayload(latest);
      onSaved(latest);
      if (!agentSkills.includes(slug)) {
        setAgentSkills((prev) => [...prev, slug]);
      }
      setSkillDrawerOpen(false);
      setBanner({
        kind: "ok",
        text: `Saved ${skillDraftScope === "role" ? "role-local" : "shared"} skill "${slug}" (${skillDraftScope === "role" ? "attach & click Save Agent Role to bind" : "ready to attach"}).`,
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to save skill",
      });
    } finally {
      setSaving(false);
    }
  };

  const handleDeleteSkillDoc = async (slug: string) => {
    setSaving(true);
    setBanner(null);
    try {
      const latest = await api.deleteSkill(slug);
      applySettingsPayload(latest);
      onSaved(latest);
      setAgentSkills((prev) => prev.filter((s) => s !== slug));
      setBanner({ kind: "ok", text: `Deleted shared skill "${slug}".` });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Cannot delete skill",
      });
    } finally {
      setSaving(false);
    }
  };

  const handleImportHostSkill = async (slug: string, sourcePath?: string) => {
    setSaving(true);
    setBanner(null);
    try {
      const attach = !!selectedPlaybook && !!selectedRoleId && !creatingRole;
      const latest = await api.importHostSkill({
        slug,
        sourcePath,
        scope: "shared",
        playbookId: attach ? selectedPlaybook.id : undefined,
        roleId: attach ? selectedRoleId : undefined,
        attachToRole: attach,
      });
      applySettingsPayload(latest);
      onSaved(latest);
      setAgentSkills((prev) => (prev.includes(slug) ? prev : [...prev, slug]));
      setBanner({
        kind: "ok",
        text: attach
          ? `Imported host skill "${slug}" & attached to @${selectedRoleId} → hot-reloaded.`
          : `Imported host skill "${slug}" into shared skills/.`,
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to import host skill",
      });
    } finally {
      setSaving(false);
    }
  };

  const handleCopyMCPConfig = () => {
    const mcpUrl = `${window.location.origin}/mcp`;
    const snippet = JSON.stringify(
      {
        mcpServers: {
          workmesh: {
            url: mcpUrl,
          },
        },
      },
      null,
      2
    );
    void navigator.clipboard?.writeText(snippet);
    setMcpCopied(true);
    window.setTimeout(() => setMcpCopied(false), 2000);
  };

  const handleTest = async (
    target: "jev" | "gemini_decision" | "profile" | "crm" | "github" | "mework",
    profileId?: string
  ) => {
    const key = profileId ? `profile:${profileId}` : target;
    setProbeBusy(key);
    try {
      const res = await api.testConnection({ target, profileId });
      setProbeResults((prev) => ({ ...prev, [key]: res }));
    } catch (err) {
      setProbeResults((prev) => ({
        ...prev,
        [key]: {
          ok: false,
          target,
          profileId,
          latencyMs: 0,
          message: err instanceof Error ? err.message : "Probe error",
        },
      }));
    } finally {
      setProbeBusy(null);
    }
  };

  const addProfileFromPreset = (preset: ProviderPreset) => {
    if (!rpDraft) return;
    let id = preset.profileId;
    let suffix = 2;
    while (rpDraft.profiles[id]) {
      id = `${preset.profileId}_${suffix}`;
      suffix++;
    }
    const nextProf: ProfileConfig = {
      executor: preset.executor,
      provider: preset.provider,
      baseUrl: preset.baseUrl,
      apiKeyEnv: preset.apiKeyEnv,
      model: preset.model,
      permissions: preset.permissions || "worktree_coder",
      timeoutSec: preset.timeoutSec || 600,
    };
    setRpDraft({
      ...rpDraft,
      profiles: { ...rpDraft.profiles, [id]: nextProf },
    });
    setBanner({
      kind: "ok",
      text: `Added preset profile "${id}". Click Save Profiles below to persist & activate.`,
    });
  };

  const handleRefreshAgyModels = async () => {
    setRefreshingAgyModels(true);
    try {
      const res = await api.listCLIModels("agy");
      setAgyModels(res.models ?? []);
      setBanner({
        kind: "ok",
        text: `Loaded ${res.models?.length ?? 0} agy model(s) from ${res.source}.`,
      });
    } catch (err) {
      setBanner({
        kind: "err",
        text: err instanceof Error ? err.message : "Failed to query agy models",
      });
    } finally {
      setRefreshingAgyModels(false);
    }
  };

  const addCustomCLIProfile = () => {
    if (!rpDraft) return;
    const raw = newProfileId
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9_]+/g, "_");
    const id = raw || `custom_cli_${Object.keys(rpDraft.profiles).length + 1}`;
    if (rpDraft.profiles[id]) {
      setBanner({ kind: "err", text: `Profile "${id}" already exists.` });
      return;
    }
    setRpDraft({
      ...rpDraft,
      profiles: {
        ...rpDraft.profiles,
        [id]: {
          executor: "agy",
          model: "gemini-pro-orchestrator-neon",
          permissions: "worktree_coder",
          timeoutSec: 900,
        },
      },
    });
    setNewProfileId("");
  };

  const updateProfile = (id: string, patch: Partial<ProfileConfig>) => {
    setRpDraft((prev) => {
      if (!prev || !prev.profiles[id]) return prev;
      return {
        ...prev,
        profiles: {
          ...prev.profiles,
          [id]: { ...prev.profiles[id], ...patch },
        },
      };
    });
  };

  const deleteProfile = (id: string) => {
    setRpDraft((prev) => {
      if (!prev) return prev;
      const next = { ...prev.profiles };
      delete next[id];
      return { ...prev, profiles: next };
    });
  };

  const renderSettingRow = (st: SettingStatus) => {
    const isRevealed = !!revealed[st.key];
    const isCleared = !!clearQueue[st.key];

    if (st.inputType === "boolean") {
      const checked = (secretDrafts[st.key] ?? "false").toLowerCase() === "true";
      return (
        <div
          key={st.key}
          className="flex items-center justify-between rounded-md border border-zinc-800 bg-zinc-900/50 px-3 py-2"
        >
          <div>
            <div className="flex items-center gap-2">
              <span className="text-xs font-semibold text-zinc-100">{st.label}</span>
              <span className="font-mono text-[10px] text-zinc-500">{st.key}</span>
            </div>
            <p className="text-[11px] text-zinc-400">{st.hint}</p>
          </div>
          <label className="flex cursor-pointer items-center gap-2 font-mono text-xs text-zinc-200">
            <input
              type="checkbox"
              checked={checked}
              onChange={(e) =>
                setSecretDrafts((prev) => ({
                  ...prev,
                  [st.key]: e.target.checked ? "true" : "false",
                }))
              }
            />
            <span>{checked ? "ON (Mock)" : "OFF (Live)"}</span>
          </label>
        </div>
      );
    }

    return (
      <div
        key={st.key}
        className="rounded-md border border-zinc-800 bg-zinc-900/50 px-3 py-2.5"
      >
        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs font-semibold text-zinc-100">{st.label}</span>
              <span className="rounded bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                {st.key}
              </span>
            </div>
            <p className="mt-0.5 text-[11px] text-zinc-400">{st.hint}</p>
          </div>
          <div className="flex items-center gap-1.5">
            {isCleared ? (
              <span className="rounded border border-rose-500/40 bg-rose-500/10 px-1.5 py-0.5 font-mono text-[10px] text-rose-300">
                will clear on save
              </span>
            ) : st.isSet ? (
              <span className="rounded border border-emerald-500/40 bg-emerald-500/10 px-1.5 py-0.5 font-mono text-[10px] text-emerald-300">
                SET {st.maskedValue ? `(${st.maskedValue})` : ""}
              </span>
            ) : (
              <span className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-500">
                UNSET
              </span>
            )}
          </div>
        </div>

        <div className="flex items-center gap-1.5">
          <input
            type={st.isSecret && !isRevealed ? "password" : "text"}
            value={secretDrafts[st.key] ?? ""}
            onChange={(e) => {
              const val = e.target.value;
              setSecretDrafts((prev) => ({ ...prev, [st.key]: val }));
              if (clearQueue[st.key]) {
                setClearQueue((prev) => ({ ...prev, [st.key]: false }));
              }
            }}
            placeholder={
              st.isSecret
                ? st.isSet
                  ? `Leave blank to keep existing (${st.maskedValue || "set"}) or paste new key...`
                  : `Paste ${st.key}...`
                : `Enter ${st.key}...`
            }
            className="min-w-0 flex-1 rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
          />
          {st.isSecret && (
            <button
              type="button"
              onClick={() =>
                setRevealed((prev) => ({ ...prev, [st.key]: !prev[st.key] }))
              }
              className="rounded border border-zinc-700 bg-zinc-900 p-1.5 text-zinc-400 hover:text-zinc-100"
              title={isRevealed ? "Hide input" : "Show input"}
            >
              {isRevealed ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
            </button>
          )}
          {(st.isSet || (secretDrafts[st.key] ?? "") !== "") && (
            <button
              type="button"
              onClick={() => {
                setSecretDrafts((prev) => ({ ...prev, [st.key]: "" }));
                setClearQueue((prev) => ({ ...prev, [st.key]: !prev[st.key] }));
              }}
              className="rounded border border-zinc-700 bg-zinc-900 px-2 py-1.5 font-mono text-[10.5px] text-zinc-300 hover:border-rose-500/40 hover:text-rose-300"
            >
              {isCleared ? "Undo" : "Clear"}
            </button>
          )}
        </div>
      </div>
    );
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-xs">
      <div className="flex max-h-[90vh] w-full max-w-5xl flex-col overflow-hidden rounded-xl border border-zinc-700 bg-zinc-950 shadow-2xl">
        {/* Header */}
        <div className="flex items-center justify-between border-b border-zinc-800 bg-zinc-900/70 px-4 py-3">
          <div className="flex items-center gap-2.5">
            <div className="flex h-7 w-7 items-center justify-center rounded-md border border-sky-500/40 bg-sky-500/15 text-sky-300">
              <Sliders className="h-4 w-4" />
            </div>
            <div>
              <h2 className="text-sm font-bold text-zinc-100">
                Workmesh Runners, Playbook Agents &amp; System 1
              </h2>
              <p className="font-mono text-[10.5px] text-zinc-400">
                Runners ({data?.profilesPath || "configs/runtime-profiles.yaml"}) · Agents (
                {data?.agentsDir || "agents"}) · Secrets mode 0600 (
                {data?.secretsPath || "data/secrets.env"})
              </p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => void loadSettings()}
              className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[11px] text-zinc-300 hover:bg-zinc-800"
            >
              <RefreshCw className="h-3 w-3" />
              <span>Reload</span>
            </button>
            <button
              type="button"
              onClick={onClose}
              className="rounded border border-zinc-800 p-1 text-zinc-400 hover:bg-zinc-800 hover:text-zinc-100"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {/* Navigation Tabs */}
        <div className="grid grid-cols-4 border-b border-zinc-800 bg-zinc-900/40">
          {(
            [
              { id: "roles", label: "Playbook Agents", icon: Workflow },
              { id: "profiles", label: "Runners & Harnesses", icon: Cpu },
              { id: "keys", label: "System 1 & Keys", icon: KeyRound },
              { id: "integrations", label: "Integrations", icon: Plug },
            ] as const
          ).map((t) => {
            const Icon = t.icon;
            const active = tab === t.id;
            return (
              <button
                key={t.id}
                type="button"
                onClick={() => {
                  setTab(t.id);
                  setBanner(null);
                }}
                className={`flex items-center justify-center gap-2 border-b-2 px-3 py-2.5 text-xs font-semibold transition-colors ${
                  active
                    ? "border-sky-400 bg-zinc-950 text-sky-200"
                    : "border-transparent text-zinc-400 hover:bg-zinc-900/70 hover:text-zinc-200"
                }`}
              >
                <Icon className="h-3.5 w-3.5" />
                <span>{t.label}</span>
              </button>
            );
          })}
        </div>

        {/* Status Banner */}
        {banner && (
          <div
            className={`mx-4 mt-3 flex items-center justify-between rounded-md border px-3 py-2 text-xs ${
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

        {/* Tab Body */}
        <div className="min-h-0 flex-1 overflow-y-auto p-4">
          {loading || !data || !rpDraft ? (
            <div className="flex h-48 items-center justify-center text-xs text-zinc-400">
              <Loader2 className="mr-2 h-4 w-4 animate-spin text-sky-400" />
              Loading settings...
            </div>
          ) : tab === "keys" ? (
            <div className="space-y-4">
              {/* CLI-First Zero-Key Callout */}
              <div className="rounded-md border border-emerald-500/35 bg-emerald-950/20 px-3.5 py-2.5 text-xs text-emerald-100">
                <div className="font-semibold text-emerald-300">
                  CLI-First Mode — 0 API Keys Needed for Local Agents
                </div>
                <p className="mt-0.5 text-[11px] text-zinc-300">
                  {(() => {
                    const readyCLIs = (data.detectedHostCLIs ?? []).filter((c) => c.ready);
                    if (readyCLIs.length === 0) {
                      return (
                        <>
                          No pre-authenticated local CLIs detected on this machine yet. Log in to
                          a CLI (e.g. <code className="font-mono">agy</code>) or configure{" "}
                          <code className="font-mono">DEEPSEEK_API_KEY</code> /{" "}
                          <code className="font-mono">GEMINI_API_KEY</code>.
                        </>
                      );
                    }
                    return (
                      <>
                        Ready local CLI harnesses detected on this host (
                        {readyCLIs.map((c, idx) => (
                          <React.Fragment key={c.executor}>
                            {idx > 0 ? ", " : ""}
                            <code className="font-mono">{c.executor}</code>
                          </React.Fragment>
                        ))}
                        ) use your machine&apos;s existing logins automatically. Add{" "}
                        <code className="font-mono">GEMINI_API_KEY</code> or{" "}
                        <code className="font-mono">TYPESAFE_JEV_API_KEY</code> below to enable live
                        System 1 Decision Gates.
                      </>
                    );
                  })()}
                </p>
              </div>

              {/* System 1 Decision Gate Configuration (Gemini Decision & TypeSafe Jev) */}
              <div className="space-y-3 rounded-lg border border-sky-500/30 bg-sky-950/15 p-3.5">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <div className="flex items-center gap-2">
                      <Zap className="h-4 w-4 text-sky-400" />
                      <h3 className="text-xs font-bold uppercase tracking-wider text-sky-200">
                        System 1 Decision Gate — Primary Engine &amp; Fallback
                      </h3>
                    </div>
                    <p className="mt-0.5 text-[11px] text-zinc-400">
                      Choose between Google Gemini Decision and TypeSafe Jev (zero output tokens).
                      If primary is unset or fails, Workmesh automatically cascades through the
                      fallback chain.
                    </p>
                  </div>

                  <label className="block">
                    <span className="font-mono text-[10px] uppercase text-zinc-400">
                      Active Primary Engine
                    </span>
                    <select
                      value={rpDraft.defaultEvaluator || "auto"}
                      onChange={(e) =>
                        setRpDraft((prev) =>
                          prev ? { ...prev, defaultEvaluator: e.target.value } : prev
                        )
                      }
                      className="mt-1 block rounded border border-sky-500/40 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-400 focus:outline-none"
                    >
                      <option value="auto">
                        Auto (Jev if key set → Gemini Decision → Fallback LLM)
                      </option>
                      <option value="gemini_decision">
                        Google Gemini Decision (gemini-decision-2 → Jev → Fallback LLM)
                      </option>
                      <option value="jev">
                        TypeSafe Jev (jev-latest → Gemini Decision → Fallback LLM)
                      </option>
                    </select>
                  </label>
                </div>

                {/* Google Gemini Decision Card */}
                <div className="rounded-md border border-zinc-800 bg-zinc-950/70 p-3">
                  <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <div className="flex items-center gap-2">
                        <span className="rounded border border-sky-500/40 bg-sky-500/15 px-1.5 py-0.5 font-mono text-[10px] font-bold text-sky-300">
                          gemini_decision
                        </span>
                        <span className="text-xs font-semibold text-zinc-100">
                          Google Gemini Decision (Decisions API)
                        </span>
                      </div>
                      <p className="mt-0.5 text-[10.5px] text-zinc-400">
                        noul / choice / score · $0.10 / 1M input · 0 output tokens · up to 262k
                        tokens (uses GEMINI_API_KEY)
                      </p>
                    </div>
                    <button
                      type="button"
                      disabled={probeBusy === "gemini_decision"}
                      onClick={() => void handleTest("gemini_decision")}
                      className="inline-flex items-center gap-1.5 rounded border border-sky-500/40 bg-sky-500/15 px-2.5 py-1 font-mono text-[11px] font-semibold text-sky-200 hover:bg-sky-500/25 disabled:opacity-50"
                    >
                      {probeBusy === "gemini_decision" ? (
                        <Loader2 className="h-3 w-3 animate-spin" />
                      ) : (
                        <Zap className="h-3 w-3" />
                      )}
                      <span>Test Gemini Decision</span>
                    </button>
                  </div>

                  {probeResults["gemini_decision"] && (
                    <div
                      className={`mb-2.5 flex items-center gap-2 rounded border px-2.5 py-1.5 font-mono text-[11px] ${
                        probeResults["gemini_decision"].ok
                          ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                          : "border-amber-500/40 bg-amber-500/10 text-amber-200"
                      }`}
                    >
                      {probeResults["gemini_decision"].ok ? (
                        <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
                      ) : (
                        <XCircle className="h-3.5 w-3.5 shrink-0" />
                      )}
                      <span>
                        {probeResults["gemini_decision"].message} (
                        {probeResults["gemini_decision"].latencyMs}ms)
                      </span>
                    </div>
                  )}

                  <div className="grid grid-cols-1 gap-2.5 md:grid-cols-3">
                    <label className="block">
                      <span className="font-mono text-[10px] uppercase text-zinc-400">
                        Base URL
                      </span>
                      <input
                        type="text"
                        value={geminiEvaluator.baseUrl}
                        onChange={(e) =>
                          updateEvaluatorField("gemini_decision", "baseUrl", e.target.value)
                        }
                        className="mt-1 w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                      />
                    </label>
                    <label className="block">
                      <span className="font-mono text-[10px] uppercase text-zinc-400">
                        Model (gemini-decision-2 / 1)
                      </span>
                      <input
                        type="text"
                        list="gemini-decision-models"
                        value={geminiEvaluator.model}
                        onChange={(e) =>
                          updateEvaluatorField("gemini_decision", "model", e.target.value)
                        }
                        className="mt-1 w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                      />
                      <datalist id="gemini-decision-models">
                        <option value="gemini-decision-2" />
                        <option value="gemini-decision-1" />
                      </datalist>
                    </label>
                    <label className="block">
                      <span className="font-mono text-[10px] uppercase text-zinc-400">
                        Fallback LLM Profile
                      </span>
                      <select
                        value={geminiEvaluator.fallbackProfile}
                        onChange={(e) =>
                          updateEvaluatorField(
                            "gemini_decision",
                            "fallbackProfile",
                            e.target.value
                          )
                        }
                        className="mt-1 w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                      >
                        <option value="">(None — use Offline Safe Fallback)</option>
                        {Object.keys(rpDraft.profiles)
                          .sort()
                          .map((pid) => (
                            <option key={pid} value={pid}>
                              {pid} ({rpDraft.profiles[pid]?.executor}
                              {rpDraft.profiles[pid]?.model
                                ? `/${rpDraft.profiles[pid]?.model}`
                                : ""}
                              )
                            </option>
                          ))}
                      </select>
                    </label>
                  </div>

                  <div className="mt-2 flex flex-wrap items-center gap-4 text-[11px] text-zinc-300">
                    <label className="flex items-center gap-1.5 font-mono">
                      <span>Timeout (ms):</span>
                      <input
                        type="number"
                        value={geminiEvaluator.timeoutMs}
                        onChange={(e) =>
                          updateEvaluatorField(
                            "gemini_decision",
                            "timeoutMs",
                            Number(e.target.value) || 10000
                          )
                        }
                        className="w-24 rounded border border-zinc-700 bg-zinc-900 px-2 py-0.5 font-mono text-xs text-zinc-100"
                      />
                    </label>
                    <label className="flex cursor-pointer items-center gap-1.5">
                      <input
                        type="checkbox"
                        checked={geminiEvaluator.allowLongContext262k}
                        onChange={(e) =>
                          updateEvaluatorField(
                            "gemini_decision",
                            "allowLongContext262k",
                            e.target.checked
                          )
                        }
                      />
                      <span>Allow 262k native context window</span>
                    </label>
                  </div>
                </div>

                {/* TypeSafe Jev Card */}
                <div className="rounded-md border border-zinc-800 bg-zinc-950/70 p-3">
                  <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <div className="flex items-center gap-2">
                        <span className="rounded border border-violet-500/40 bg-violet-500/15 px-1.5 py-0.5 font-mono text-[10px] font-bold text-violet-300">
                          jev
                        </span>
                        <span className="text-xs font-semibold text-zinc-100">
                          TypeSafe Jev (System 1)
                        </span>
                      </div>
                      <p className="mt-0.5 text-[10.5px] text-zinc-400">
                        noul / choice / score · ~$0.042 / 1M input · 0 output tokens (uses
                        TYPESAFE_JEV_API_KEY)
                      </p>
                    </div>
                    <button
                      type="button"
                      disabled={probeBusy === "jev"}
                      onClick={() => void handleTest("jev")}
                      className="inline-flex items-center gap-1.5 rounded border border-violet-500/40 bg-violet-500/15 px-2.5 py-1 font-mono text-[11px] font-semibold text-violet-200 hover:bg-violet-500/25 disabled:opacity-50"
                    >
                      {probeBusy === "jev" ? (
                        <Loader2 className="h-3 w-3 animate-spin" />
                      ) : (
                        <Zap className="h-3 w-3" />
                      )}
                      <span>Test Jev</span>
                    </button>
                  </div>

                  {probeResults["jev"] && (
                    <div
                      className={`mb-2.5 flex items-center gap-2 rounded border px-2.5 py-1.5 font-mono text-[11px] ${
                        probeResults["jev"].ok
                          ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                          : "border-amber-500/40 bg-amber-500/10 text-amber-200"
                      }`}
                    >
                      {probeResults["jev"].ok ? (
                        <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
                      ) : (
                        <XCircle className="h-3.5 w-3.5 shrink-0" />
                      )}
                      <span>
                        {probeResults["jev"].message} ({probeResults["jev"].latencyMs}ms)
                      </span>
                    </div>
                  )}

                  <div className="grid grid-cols-1 gap-2.5 md:grid-cols-3">
                    <label className="block">
                      <span className="font-mono text-[10px] uppercase text-zinc-400">
                        Base URL
                      </span>
                      <input
                        type="text"
                        value={jevEvaluator.baseUrl}
                        onChange={(e) => updateEvaluatorField("jev", "baseUrl", e.target.value)}
                        className="mt-1 w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                      />
                    </label>
                    <label className="block">
                      <span className="font-mono text-[10px] uppercase text-zinc-400">Model</span>
                      <input
                        type="text"
                        value={jevEvaluator.model}
                        onChange={(e) => updateEvaluatorField("jev", "model", e.target.value)}
                        className="mt-1 w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                      />
                    </label>
                    <label className="block">
                      <span className="font-mono text-[10px] uppercase text-zinc-400">
                        Fallback LLM Profile
                      </span>
                      <select
                        value={jevEvaluator.fallbackProfile}
                        onChange={(e) =>
                          updateEvaluatorField("jev", "fallbackProfile", e.target.value)
                        }
                        className="mt-1 w-full rounded border border-zinc-700 bg-zinc-900 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                      >
                        <option value="">(None — use Offline Safe Fallback)</option>
                        {Object.keys(rpDraft.profiles)
                          .sort()
                          .map((pid) => (
                            <option key={pid} value={pid}>
                              {pid} ({rpDraft.profiles[pid]?.executor}
                              {rpDraft.profiles[pid]?.model
                                ? `/${rpDraft.profiles[pid]?.model}`
                                : ""}
                              )
                            </option>
                          ))}
                      </select>
                    </label>
                  </div>

                  <div className="mt-2 flex flex-wrap items-center gap-4 text-[11px] text-zinc-300">
                    <label className="flex items-center gap-1.5 font-mono">
                      <span>Timeout (ms):</span>
                      <input
                        type="number"
                        value={jevEvaluator.timeoutMs}
                        onChange={(e) =>
                          updateEvaluatorField(
                            "jev",
                            "timeoutMs",
                            Number(e.target.value) || 8000
                          )
                        }
                        className="w-24 rounded border border-zinc-700 bg-zinc-900 px-2 py-0.5 font-mono text-xs text-zinc-100"
                      />
                    </label>
                    <label className="flex cursor-pointer items-center gap-1.5">
                      <input
                        type="checkbox"
                        checked={jevEvaluator.allowLongContext262k}
                        onChange={(e) =>
                          updateEvaluatorField(
                            "jev",
                            "allowLongContext262k",
                            e.target.checked
                          )
                        }
                      />
                      <span>Allow 262k Danger-Zone Long Context header</span>
                    </label>
                  </div>
                </div>
              </div>

              {/* System 1 Gate API Keys */}
              <div className="space-y-2">
                <h3 className="font-mono text-[11px] font-bold uppercase tracking-wider text-zinc-300">
                  System 1 Gate API Keys
                </h3>
                {system1KeySettings.map(renderSettingRow)}
              </div>

              {/* Collapsible Optional Direct API Keys */}
              <div className="rounded-lg border border-zinc-800 bg-zinc-900/30">
                <button
                  type="button"
                  onClick={() => setShowOptionalKeys((v) => !v)}
                  className="flex w-full items-center justify-between px-3.5 py-2.5 text-left"
                >
                  <div>
                    <span className="font-mono text-[11px] font-bold uppercase tracking-wider text-zinc-300">
                      Optional Direct API Keys (only needed for executor: api profiles)
                    </span>
                    <span className="ml-2 rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                      {optionalKeysSetCount}/{optionalApiKeySettings.length} set
                    </span>
                  </div>
                  <span className="font-mono text-[11px] text-sky-400">
                    {showOptionalKeys ? "Hide ▲" : "Expand ▼"}
                  </span>
                </button>

                {showOptionalKeys && (
                  <div className="space-y-2.5 border-t border-zinc-800 p-3">
                    {optionalApiKeySettings.map(renderSettingRow)}

                    {/* Add Arbitrary Key */}
                    <div className="rounded-md border border-dashed border-zinc-700 bg-zinc-900/30 p-3">
                      <div className="mb-2 font-mono text-[10.5px] font-semibold uppercase text-zinc-400">
                        + Add Custom Environment Key (e.g. MY_PROXY_API_KEY)
                      </div>
                      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                        <input
                          type="text"
                          value={customKeyName}
                          onChange={(e) => setCustomKeyName(e.target.value.toUpperCase())}
                          placeholder="ENV_VAR_NAME"
                          className="rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600"
                        />
                        <input
                          type="password"
                          value={customKeyVal}
                          onChange={(e) => setCustomKeyVal(e.target.value)}
                          placeholder="Secret value..."
                          className="rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600"
                        />
                      </div>
                    </div>
                  </div>
                )}
              </div>

              <div className="flex justify-end pt-1">
                <button
                  type="button"
                  disabled={saving}
                  onClick={() => void handleSaveKeysAndJev()}
                  className="inline-flex items-center gap-1.5 rounded-md border border-emerald-500/50 bg-emerald-500/20 px-4 py-2 text-xs font-bold text-emerald-200 hover:bg-emerald-500/30 disabled:opacity-50"
                >
                  {saving ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Save className="h-3.5 w-3.5" />
                  )}
                  <span>Save Keys &amp; System 1 Config</span>
                </button>
              </div>
            </div>
          ) : tab === "profiles" ? (
            <div className="space-y-4">
              {/* Host-Aware CLI Readiness Strip */}
              {(data.detectedHostCLIs?.length ?? 0) > 0 && (
                <div className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-3">
                  <div className="mb-2 flex items-center justify-between gap-2">
                    <span className="font-mono text-[10.5px] font-bold uppercase tracking-wider text-zinc-300">
                      Detected CLI Harnesses on This Machine (Binary + Real Login)
                    </span>
                    <span className="font-mono text-[10px] text-zinc-500">
                      {(data.detectedHostCLIs ?? []).filter((c) => c.ready).length}/
                      {data.detectedHostCLIs!.length} ready
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {data.detectedHostCLIs!.map((cli: RunnerStatus) => {
                      const inDraft = Object.values(rpDraft.profiles).some(
                        (p) => p.executor === cli.executor
                      );
                      return (
                        <div
                          key={cli.executor}
                          title={`${cli.binaryPath || cli.executor} — ${cli.reason}`}
                          className={`inline-flex items-center gap-1.5 rounded border px-2 py-1 font-mono text-[10.5px] ${
                            cli.ready
                              ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                              : cli.binaryFound
                                ? "border-amber-500/40 bg-amber-500/10 text-amber-200"
                                : "border-zinc-800 bg-zinc-950 text-zinc-500"
                          }`}
                        >
                          <span className="font-bold">{cli.executor}</span>
                          <span className="text-[9.5px] opacity-85">
                            {cli.ready
                              ? "READY"
                              : cli.binaryFound
                                ? "NOT LOGGED IN"
                                : "MISSING"}
                          </span>
                          {cli.ready && !inDraft && (
                            <button
                              type="button"
                              onClick={() => {
                                const id = rpDraft.profiles[cli.executor]
                                  ? `${cli.executor}_runner`
                                  : cli.executor;
                                setRpDraft({
                                  ...rpDraft,
                                  profiles: {
                                    ...rpDraft.profiles,
                                    [id]: {
                                      executor: cli.executor,
                                      model:
                                        cli.executor === "agy"
                                          ? "gemini-pro-orchestrator-neon"
                                          : undefined,
                                      unsetEnv:
                                        cli.executor === "muse" ? ["META_API_KEY"] : undefined,
                                      permissions: "worktree_coder",
                                      timeoutSec: 900,
                                    },
                                  },
                                });
                                setBanner({
                                  kind: "ok",
                                  text: `Added host-ready runner "${id}". Click Save Runners & Hot-Reload below.`,
                                });
                              }}
                              className="rounded border border-emerald-500/50 bg-emerald-500/20 px-1.5 py-0.2 text-[9.5px] text-emerald-100 hover:bg-emerald-500/35"
                            >
                              + Add
                            </button>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}

              {/* Quick-Add Presets */}
              <div className="rounded-lg border border-zinc-800 bg-zinc-900/50 p-3">
                <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                  <span className="font-mono text-[10.5px] font-bold uppercase tracking-wider text-zinc-300">
                    Quick-Add API Provider Preset
                  </span>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      disabled={refreshingAgyModels}
                      onClick={() => void handleRefreshAgyModels()}
                      className="inline-flex items-center gap-1 rounded border border-sky-500/40 bg-sky-500/10 px-2 py-1 font-mono text-[11px] text-sky-200 hover:bg-sky-500/20 disabled:opacity-50"
                      title="Run agy models live on host"
                    >
                      <RefreshCw
                        className={`h-3 w-3 ${refreshingAgyModels ? "animate-spin" : ""}`}
                      />
                      <span>Refresh agy models ({agyModels.length})</span>
                    </button>
                    <input
                      type="text"
                      value={newProfileId}
                      onChange={(e) => setNewProfileId(e.target.value)}
                      placeholder="custom_cli_profile"
                      className="w-40 rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                    />
                    <button
                      type="button"
                      onClick={addCustomCLIProfile}
                      className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[11px] text-zinc-200 hover:bg-zinc-800"
                    >
                      <Plus className="h-3 w-3" />
                      <span>Add CLI</span>
                    </button>
                  </div>
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {data.providerPresets.map((preset) => (
                    <button
                      key={preset.key}
                      type="button"
                      onClick={() => addProfileFromPreset(preset)}
                      className="inline-flex items-center gap-1 rounded border border-sky-500/30 bg-sky-500/10 px-2.5 py-1 font-mono text-[11px] text-sky-200 hover:bg-sky-500/20"
                    >
                      <Plus className="h-3 w-3" />
                      <span>{preset.label}</span>
                    </button>
                  ))}
                </div>
              </div>

              {/* Profiles Editor List */}
              <div className="space-y-2.5">
                {Object.entries(rpDraft.profiles)
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([pid, prof]) => {
                    const probeKey = `profile:${pid}`;
                    const probe = probeResults[probeKey];
                    const isAPI = prof.executor === "api";
                    return (
                      <div
                        key={pid}
                        className="rounded-lg border border-zinc-800 bg-zinc-900/40 p-3"
                      >
                        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2">
                            <span className="font-mono text-xs font-bold text-sky-300">
                              {pid}
                            </span>
                            <span className="rounded border border-zinc-700 bg-zinc-950 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                              {prof.executor}
                            </span>
                            {data.runnerStatus?.[pid] && (
                              <span
                                title={data.runnerStatus[pid]!.reason}
                                className={`rounded border px-1.5 py-0.5 font-mono text-[9.5px] ${
                                  data.runnerStatus[pid]!.ready
                                    ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                                    : "border-amber-500/40 bg-amber-500/10 text-amber-300"
                                }`}
                              >
                                {data.runnerStatus[pid]!.ready ? "READY" : "NOT READY"}
                              </span>
                            )}
                            {prof.unsetEnv && prof.unsetEnv.length > 0 && (
                              <span className="inline-flex items-center gap-1 rounded border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 font-mono text-[10px] text-amber-300">
                                <Shield className="h-2.5 w-2.5" />
                                unset: {prof.unsetEnv.join(", ")}
                              </span>
                            )}
                          </div>
                          <div className="flex items-center gap-1.5">
                            <button
                              type="button"
                              disabled={probeBusy === probeKey}
                              onClick={() => void handleTest("profile", pid)}
                              className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[10.5px] text-zinc-200 hover:border-sky-500/50 hover:text-sky-200 disabled:opacity-50"
                            >
                              {probeBusy === probeKey ? (
                                <Loader2 className="h-3 w-3 animate-spin" />
                              ) : (
                                <Zap className="h-3 w-3 text-sky-400" />
                              )}
                              <span>Test</span>
                            </button>
                            <button
                              type="button"
                              onClick={() => deleteProfile(pid)}
                              className="rounded border border-zinc-800 p-1 text-zinc-500 hover:border-rose-500/40 hover:text-rose-300"
                              title="Delete profile (blocked if bound to any playbook role)"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </div>

                        {probe && (
                          <div
                            className={`mb-2 flex items-center gap-2 rounded border px-2 py-1 font-mono text-[10.5px] ${
                              probe.ok
                                ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                                : "border-rose-500/40 bg-rose-500/10 text-rose-200"
                            }`}
                          >
                            {probe.ok ? (
                              <CheckCircle2 className="h-3 w-3 shrink-0" />
                            ) : (
                              <XCircle className="h-3 w-3 shrink-0" />
                            )}
                            <span>
                              {probe.message} ({probe.latencyMs}ms)
                            </span>
                          </div>
                        )}

                        <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
                          <label className="block">
                            <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                              Executor
                            </span>
                            <select
                              value={prof.executor}
                              onChange={(e) =>
                                updateProfile(pid, { executor: e.target.value })
                              }
                              className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                            >
                              {EXECUTOR_OPTIONS.map((ex) => (
                                <option key={ex} value={ex}>
                                  {ex}
                                </option>
                              ))}
                            </select>
                          </label>

                          <label className="block">
                            <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                              Default Model (Role Overridable)
                            </span>
                            {prof.executor === "agy" && agyModels.length > 0 ? (
                              <select
                                value={prof.model ?? ""}
                                onChange={(e) =>
                                  updateProfile(pid, { model: e.target.value })
                                }
                                className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                              >
                                <option value="">(CLI default)</option>
                                {prof.model &&
                                  !agyModels.some((m) => m.id === prof.model) && (
                                    <option value={prof.model}>
                                      {prof.model} (custom)
                                    </option>
                                  )}
                                {agyModels.map((m) => (
                                  <option key={m.id} value={m.id}>
                                    {m.id} — {m.label}
                                  </option>
                                ))}
                              </select>
                            ) : (
                              <input
                                type="text"
                                value={prof.model ?? ""}
                                onChange={(e) =>
                                  updateProfile(pid, { model: e.target.value })
                                }
                                placeholder="model name..."
                                className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                              />
                            )}
                          </label>

                          <label className="block">
                            <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                              Permissions
                            </span>
                            <select
                              value={prof.permissions}
                              onChange={(e) =>
                                updateProfile(pid, { permissions: e.target.value })
                              }
                              className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                            >
                              {Object.keys(rpDraft.permissionPresets).map((pk) => (
                                <option key={pk} value={pk}>
                                  {pk}
                                </option>
                              ))}
                            </select>
                          </label>

                          <label className="block">
                            <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                              Timeout (sec)
                            </span>
                            <input
                              type="number"
                              value={prof.timeoutSec ?? 600}
                              onChange={(e) =>
                                updateProfile(pid, {
                                  timeoutSec: Number(e.target.value) || 600,
                                })
                              }
                              className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                            />
                          </label>

                          {isAPI ? (
                            <>
                              <label className="block">
                                <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                                  API Provider
                                </span>
                                <select
                                  value={prof.provider || "openai_compatible"}
                                  onChange={(e) =>
                                    updateProfile(pid, { provider: e.target.value })
                                  }
                                  className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                                >
                                  <option value="openai_compatible">openai_compatible</option>
                                  <option value="anthropic">anthropic</option>
                                </select>
                              </label>
                              <label className="col-span-2 block">
                                <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                                  Base URL
                                </span>
                                <input
                                  type="text"
                                  value={prof.baseUrl ?? ""}
                                  onChange={(e) =>
                                    updateProfile(pid, { baseUrl: e.target.value })
                                  }
                                  className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                                />
                              </label>
                              <label className="block">
                                <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                                  API Key Env
                                </span>
                                <input
                                  type="text"
                                  value={prof.apiKeyEnv ?? ""}
                                  onChange={(e) =>
                                    updateProfile(pid, {
                                      apiKeyEnv: e.target.value.toUpperCase(),
                                    })
                                  }
                                  className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                                />
                              </label>
                            </>
                          ) : (
                            <>
                              <label className="col-span-2 block">
                                <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                                  CLI Binary Path
                                </span>
                                <input
                                  type="text"
                                  value={prof.binary ?? ""}
                                  onChange={(e) =>
                                    updateProfile(pid, { binary: e.target.value })
                                  }
                                  className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                                />
                              </label>
                              <label className="col-span-2 block">
                                <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                                  Unset Env (comma-separated)
                                </span>
                                <input
                                  type="text"
                                  value={(prof.unsetEnv ?? []).join(", ")}
                                  onChange={(e) =>
                                    updateProfile(pid, {
                                      unsetEnv: e.target.value
                                        .split(",")
                                        .map((s) => s.trim())
                                        .filter(Boolean),
                                    })
                                  }
                                  placeholder="META_API_KEY"
                                  className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                                />
                              </label>
                            </>
                          )}

                          <label className="col-span-2 block md:col-span-4">
                            <span className="font-mono text-[9.5px] uppercase text-zinc-500">
                              Fallback Chain (comma-separated profile IDs)
                            </span>
                            <input
                              type="text"
                              value={(prof.fallback ?? []).join(", ")}
                              onChange={(e) =>
                                updateProfile(pid, {
                                  fallback: e.target.value
                                    .split(",")
                                    .map((s) => s.trim())
                                    .filter(Boolean),
                                })
                              }
                              placeholder="e.g. omp, agy, deepseek_api"
                              className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-[11px] text-zinc-100"
                            />
                          </label>
                        </div>
                      </div>
                    );
                  })}
              </div>

              <div className="flex justify-end pt-1">
                <button
                  type="button"
                  disabled={saving}
                  onClick={() => void handleSaveProfiles()}
                  className="inline-flex items-center gap-1.5 rounded-md border border-emerald-500/50 bg-emerald-500/20 px-4 py-2 text-xs font-bold text-emerald-200 hover:bg-emerald-500/30 disabled:opacity-50"
                >
                  {saving ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Save className="h-3.5 w-3.5" />
                  )}
                  <span>Save Runners &amp; Hot-Reload</span>
                </button>
              </div>
            </div>
          ) : tab === "roles" ? (
            <div className="space-y-4">
              {/* Chat via MCP Banner */}
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-sky-500/30 bg-sky-950/20 px-3 py-2">
                <div className="min-w-0 text-[11px] text-zinc-300">
                  <span className="font-semibold text-sky-200">
                    Chat to Design Playbooks, Agents &amp; Skills via Workmesh MCP:
                  </span>{" "}
                  <code className="rounded bg-zinc-950 px-1.5 py-0.5 font-mono text-[10.5px] text-sky-300">
                    {window.location.origin}/mcp
                  </code>{" "}
                  <span className="text-zinc-500">
                    (or CLI stdio <code className="font-mono">workmesh mcp</code> · companion{" "}
                    <code className="font-mono">workmesh-architect</code>)
                  </span>
                </div>
                <button
                  type="button"
                  onClick={handleCopyMCPConfig}
                  className="inline-flex shrink-0 items-center gap-1 rounded border border-sky-500/40 bg-sky-500/15 px-2.5 py-1 font-mono text-[10.5px] text-sky-200 hover:bg-sky-500/25"
                >
                  {mcpCopied ? (
                    <Check className="h-3 w-3 text-emerald-300" />
                  ) : (
                    <Copy className="h-3 w-3" />
                  )}
                  <span>{mcpCopied ? "Copied MCP JSON" : "Copy MCP Config"}</span>
                </button>
              </div>

              {/* Playbook Selector Pills */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap gap-1.5">
                  {data.playbooks.map((pb) => (
                    <button
                      key={pb.id}
                      type="button"
                      onClick={() => {
                        setCreatingRole(false);
                        setSelectedPbId(pb.id);
                        const first = Object.keys(pb.roles).sort()[0] ?? "";
                        setSelectedRoleId(first);
                        loadAgentDraft(pb, first, data);
                      }}
                      className={`rounded-md border px-3 py-1.5 text-left transition-colors ${
                        pb.id === selectedPbId
                          ? "border-sky-500/60 bg-sky-500/15 text-sky-200"
                          : "border-zinc-800 bg-zinc-900/50 text-zinc-400 hover:text-zinc-200"
                      }`}
                    >
                      <div className="font-mono text-[11px] font-bold">{pb.id}</div>
                      <div className="text-[10px] opacity-80">
                        {Object.keys(pb.roles).length} agents · {pb.workspaceMode}
                      </div>
                    </button>
                  ))}
                </div>

                <button
                  type="button"
                  onClick={beginCreateRole}
                  className="inline-flex items-center gap-1 rounded border border-sky-500/40 bg-sky-500/15 px-3 py-1.5 font-mono text-[11px] font-semibold text-sky-200 hover:bg-sky-500/25"
                >
                  <Plus className="h-3.5 w-3.5" />
                  <span>New Agent Role</span>
                </button>
              </div>

              {selectedPlaybook && (
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
                  {/* Left: Roles list in selected Playbook */}
                  <div className="space-y-2 rounded-lg border border-zinc-800 bg-zinc-900/40 p-3 lg:col-span-4">
                    <div className="border-b border-zinc-800 pb-2">
                      <div className="text-xs font-bold text-zinc-100">
                        {selectedPlaybook.name}
                      </div>
                      <div className="mt-0.5 font-mono text-[10px] text-zinc-400">
                        Each role has Name, @mention, SOUL.md, MEMORY.md, Skills, Runner &amp; Model override.
                      </div>
                    </div>

                    <div className="space-y-1.5">
                      {Object.entries(selectedPlaybook.roles)
                        .sort(([a], [b]) => a.localeCompare(b))
                        .map(([roleId, role]) => {
                          const persona = data.playbookPersonas?.[selectedPlaybook.id]?.[roleId];
                          const active = !creatingRole && selectedRoleId === roleId;
                          const runnerProf = rpDraft.profiles[role.profile];
                          const effectiveModel = role.model || runnerProf?.model || "";
                          const skillCnt =
                            (role.skills?.length ?? 0) + (persona?.localSkills?.length ?? 0);
                          return (
                            <button
                              key={roleId}
                              type="button"
                              onClick={() => {
                                setCreatingRole(false);
                                setSelectedRoleId(roleId);
                                loadAgentDraft(selectedPlaybook, roleId, data);
                              }}
                              className={`w-full rounded-md border px-2.5 py-2 text-left transition-colors ${
                                active
                                  ? "border-sky-500/60 bg-sky-500/15 text-sky-100"
                                  : "border-zinc-800 bg-zinc-950/70 text-zinc-300 hover:border-zinc-700"
                              }`}
                            >
                              <div className="flex items-center justify-between gap-1">
                                <span className="font-mono text-[11px] font-bold text-sky-300">
                                  {role.mention || `@${roleId}`}
                                </span>
                                <span className="rounded bg-zinc-900 px-1.5 py-0.5 font-mono text-[9.5px] text-zinc-400">
                                  {role.profile}
                                </span>
                              </div>
                              <div className="mt-0.5 truncate text-xs font-semibold">
                                {role.label}
                              </div>
                              <div className="mt-1 flex flex-wrap gap-1 font-mono text-[9.5px] text-zinc-500">
                                <span>id: {roleId}</span>
                                <span>·</span>
                                <span className={role.model ? "text-sky-300" : ""}>
                                  {runnerProf?.executor || "?"}
                                  {effectiveModel ? `/${effectiveModel}` : ""}
                                  {role.model ? " (override)" : ""}
                                </span>
                                <span>·</span>
                                <span className="text-emerald-400/90">{skillCnt} skills</span>
                                {persona?.soulMd && <span className="text-violet-300">· SOUL</span>}
                                {persona?.memoryMd && <span className="text-amber-300">· MEM</span>}
                              </div>
                            </button>
                          );
                        })}
                    </div>
                  </div>

                  {/* Right: Selected / New Role Inspector */}
                  <div className="space-y-3 rounded-lg border border-zinc-800 bg-zinc-900/40 p-3.5 lg:col-span-8">
                    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-zinc-800 pb-2">
                      <div>
                        <div className="text-xs font-bold text-zinc-100">
                          {creatingRole
                            ? `Create New Role in ${selectedPlaybook.id}`
                            : `Agent Inspector — ${agentMention || `@${selectedRoleId}`} (${selectedRoleId})`}
                        </div>
                        <div className="font-mono text-[10px] text-zinc-400">
                          Persists to playbooks/{selectedPlaybook.id}.yaml &amp;{" "}
                          {data.agentsDir || "agents"}/{selectedPlaybook.id}/
                          {creatingRole ? newRoleId || "<role>" : selectedRoleId}/
                        </div>
                      </div>
                      {!creatingRole && selectedRoleId && (
                        <button
                          type="button"
                          disabled={saving}
                          onClick={() => void handleDeleteAgentRole(selectedRoleId)}
                          className="inline-flex items-center gap-1 rounded border border-rose-500/30 bg-rose-500/10 px-2.5 py-1 font-mono text-[10.5px] text-rose-300 hover:bg-rose-500/20 disabled:opacity-50"
                          title="Delete role (blocked if referenced by any stage)"
                        >
                          <Trash2 className="h-3 w-3" />
                          <span>Delete Role</span>
                        </button>
                      )}
                    </div>

                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      {creatingRole && (
                        <label className="block sm:col-span-2">
                          <span className="font-mono text-[9.5px] uppercase text-zinc-400">
                            Role ID (slug, e.g. security_auditor)
                          </span>
                          <input
                            type="text"
                            value={newRoleId}
                            onChange={(e) => setNewRoleId(e.target.value)}
                            placeholder="security_auditor"
                            className="mt-0.5 w-full rounded border border-sky-500/50 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:outline-none"
                          />
                        </label>
                      )}
                      <label className="block">
                        <span className="font-mono text-[9.5px] uppercase text-zinc-400">
                          Agent Name / Display Label
                        </span>
                        <input
                          type="text"
                          value={agentLabel}
                          onChange={(e) => setAgentLabel(e.target.value)}
                          placeholder="Solution Architect"
                          className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                        />
                      </label>
                      <label className="block">
                        <span className="font-mono text-[9.5px] uppercase text-zinc-400">
                          @mention Handle
                        </span>
                        <input
                          type="text"
                          value={agentMention}
                          onChange={(e) => setAgentMention(e.target.value)}
                          placeholder="@sa"
                          className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                        />
                      </label>
                      <label className="block">
                        <span className="font-mono text-[9.5px] uppercase text-zinc-400">
                          Runner / Harness Binding
                        </span>
                        <select
                          value={agentProfile}
                          onChange={(e) => {
                            const nextId = e.target.value;
                            const prevExec = rpDraft.profiles[agentProfile]?.executor;
                            const nextExec = rpDraft.profiles[nextId]?.executor;
                            setAgentProfile(nextId);
                            if (prevExec && nextExec && prevExec !== nextExec) {
                              setAgentModel("");
                            }
                          }}
                          className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                        >
                          {Object.entries(rpDraft.profiles)
                            .sort(([a], [b]) => a.localeCompare(b))
                            .map(([pid, prof]) => (
                              <option key={pid} value={pid}>
                                {pid} — [{prof.executor}
                                {prof.model ? ` default: ${prof.model}` : ""}]
                              </option>
                            ))}
                        </select>
                      </label>
                      {(() => {
                        const selectedRunnerProf = rpDraft.profiles[agentProfile];
                        const defaultModelLabel = selectedRunnerProf?.model || "CLI default";
                        return (
                          <label className="block">
                            <div className="flex items-center justify-between gap-2">
                              <span className="font-mono text-[9.5px] uppercase text-zinc-400">
                                Model (Agent Override)
                              </span>
                              {selectedRunnerProf?.executor === "agy" && (
                                <button
                                  type="button"
                                  disabled={refreshingAgyModels}
                                  onClick={() => void handleRefreshAgyModels()}
                                  className="inline-flex items-center gap-1 font-mono text-[9.5px] text-sky-400 hover:underline disabled:opacity-50"
                                  title="Refresh live agy models"
                                >
                                  <RefreshCw
                                    className={`h-2.5 w-2.5 ${refreshingAgyModels ? "animate-spin" : ""}`}
                                  />
                                  <span>Refresh</span>
                                </button>
                              )}
                            </div>
                            {selectedRunnerProf?.executor === "agy" && agyModels.length > 0 ? (
                              <select
                                value={agentModel}
                                onChange={(e) => setAgentModel(e.target.value)}
                                className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                              >
                                <option value="">
                                  (Use runner default: {defaultModelLabel})
                                </option>
                                {agentModel &&
                                  !agyModels.some((m) => m.id === agentModel) && (
                                    <option value={agentModel}>{agentModel} (custom)</option>
                                  )}
                                {agyModels.map((m) => (
                                  <option key={m.id} value={m.id}>
                                    {m.id} — {m.label}
                                  </option>
                                ))}
                              </select>
                            ) : (
                              <>
                                <input
                                  type="text"
                                  list={
                                    selectedRunnerProf?.executor === "claude"
                                      ? "claude-model-presets"
                                      : undefined
                                  }
                                  value={agentModel}
                                  onChange={(e) => setAgentModel(e.target.value)}
                                  placeholder={`Inherit runner default (${defaultModelLabel})`}
                                  className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                                />
                                {selectedRunnerProf?.executor === "claude" && (
                                  <datalist id="claude-model-presets">
                                    <option value="sonnet" />
                                    <option value="opus" />
                                    <option value="haiku" />
                                  </datalist>
                                )}
                              </>
                            )}
                          </label>
                        );
                      })()}
                      <label className="block sm:col-span-2">
                        <span className="font-mono text-[9.5px] uppercase text-zinc-400">
                          Allowed Artifacts (comma-separated)
                        </span>
                        <input
                          type="text"
                          value={agentArtifactsText}
                          onChange={(e) => setAgentArtifactsText(e.target.value)}
                          placeholder="e.g. proposal, client_qa"
                          className="mt-0.5 w-full rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 font-mono text-xs text-zinc-100 focus:border-sky-500 focus:outline-none"
                        />
                      </label>
                    </div>

                    {/* Role Skills Attachment & Skill Drawer Trigger */}
                    <div className="rounded-md border border-zinc-800 bg-zinc-950/70 p-3">
                      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                        <div>
                          <span className="font-mono text-[10px] font-bold uppercase text-zinc-300">
                            Loaded Skills (Injected into Runner Folder)
                          </span>
                          <p className="text-[10.5px] text-zinc-500">
                            Materialized into <code className="font-mono">.agents/skills/</code>{" "}
                            &amp; <code className="font-mono">.claude/skills/</code> on execution.
                          </p>
                        </div>
                        <button
                          type="button"
                          onClick={() => openSkillEditor("", "shared", "")}
                          className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-900 px-2 py-1 font-mono text-[10.5px] text-sky-300 hover:border-sky-500/50"
                        >
                          <Plus className="h-3 w-3" />
                          <span>Create / Edit Skill</span>
                        </button>
                      </div>

                      <div className="flex flex-wrap gap-1.5">
                        {(data.skillsCatalog ?? []).map((sk) => {
                          const checked = agentSkills.includes(sk.slug);
                          return (
                            <div
                              key={sk.slug}
                              className={`inline-flex items-center gap-1.5 rounded border px-2 py-1 font-mono text-[11px] ${
                                checked
                                  ? "border-emerald-500/50 bg-emerald-500/15 text-emerald-200"
                                  : "border-zinc-800 bg-zinc-900 text-zinc-400"
                              }`}
                              title={sk.description}
                            >
                              <label className="flex cursor-pointer items-center gap-1.5">
                                <input
                                  type="checkbox"
                                  checked={checked}
                                  onChange={(e) => {
                                    if (e.target.checked) {
                                      setAgentSkills((prev) =>
                                        prev.includes(sk.slug) ? prev : [...prev, sk.slug]
                                      );
                                    } else {
                                      setAgentSkills((prev) => prev.filter((x) => x !== sk.slug));
                                    }
                                  }}
                                />
                                <span>{sk.slug}</span>
                              </label>
                              <button
                                type="button"
                                onClick={() => openSkillEditor(sk.slug, "shared", sk.content)}
                                className="text-[9.5px] text-sky-400 hover:underline"
                                title="Edit SKILL.md"
                              >
                                edit
                              </button>
                              <button
                                type="button"
                                onClick={() => void handleDeleteSkillDoc(sk.slug)}
                                className="text-[9.5px] text-zinc-500 hover:text-rose-300"
                                title="Delete shared skill"
                              >
                                ×
                              </button>
                            </div>
                          );
                        })}

                        {!creatingRole &&
                          (
                            data.playbookPersonas?.[selectedPlaybook.id]?.[selectedRoleId]
                              ?.localSkills ?? []
                          ).map((lsk) => (
                            <span
                              key={`local-${lsk}`}
                              className="inline-flex items-center gap-1 rounded border border-violet-500/40 bg-violet-500/15 px-2 py-1 font-mono text-[11px] text-violet-200"
                            >
                              <span>{lsk} (role-local)</span>
                            </span>
                          ))}
                      </div>

                      {skillDrawerOpen && (
                        <div className="mt-3 space-y-2 rounded-md border border-sky-500/40 bg-zinc-900/90 p-3">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <span className="font-mono text-[10.5px] font-bold text-sky-300">
                              SKILL.md Editor
                            </span>
                            <button
                              type="button"
                              onClick={() => setSkillDrawerOpen(false)}
                              className="font-mono text-[10px] text-zinc-400 hover:text-white"
                            >
                              close
                            </button>
                          </div>
                          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                            <input
                              type="text"
                              value={skillDraftSlug}
                              onChange={(e) => setSkillDraftSlug(e.target.value)}
                              placeholder="skill-slug (e.g. security-audit)"
                              className="rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-xs text-zinc-100"
                            />
                            <select
                              value={skillDraftScope}
                              onChange={(e) =>
                                setSkillDraftScope(e.target.value as "shared" | "role")
                              }
                              className="rounded border border-zinc-700 bg-zinc-950 px-2 py-1 font-mono text-xs text-zinc-100"
                            >
                              <option value="shared">Shared (skills/&lt;slug&gt;/SKILL.md)</option>
                              {!creatingRole && selectedRoleId && (
                                <option value="role">
                                  Role-Local (agents/{selectedPlaybook.id}/{selectedRoleId}/skills/)
                                </option>
                              )}
                            </select>
                          </div>
                          <textarea
                            rows={6}
                            value={skillDraftContent}
                            onChange={(e) => setSkillDraftContent(e.target.value)}
                            className="w-full rounded border border-zinc-700 bg-zinc-950 p-2 font-mono text-[11px] text-zinc-100 focus:border-sky-500 focus:outline-none"
                          />
                              <div className="flex justify-end">
                            <button
                              type="button"
                              disabled={saving}
                              onClick={() => void handleSaveSkillDoc()}
                              className="inline-flex items-center gap-1 rounded border border-sky-500/50 bg-sky-500/20 px-3 py-1 font-mono text-[11px] font-semibold text-sky-200 hover:bg-sky-500/30"
                            >
                              <Save className="h-3 w-3" />
                              <span>Save SKILL.md</span>
                            </button>
                          </div>
                        </div>
                      )}

                      {/* Auto-Discovered Host Skills Import Bar */}
                      {(data.hostSkills?.length ?? 0) > 0 && (
                        <div className="mt-3 border-t border-zinc-800/80 pt-2.5">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <button
                              type="button"
                              onClick={() => setShowHostSkills((v) => !v)}
                              className="font-mono text-[10.5px] font-semibold text-sky-300 hover:underline"
                            >
                              {showHostSkills ? "▼" : "▶"} Host Skills on Machine (
                              {data.hostSkills!.length} discovered — ~/.claude, ~/.gemini, ~/.agents,
                              plugins)
                            </button>
                            {showHostSkills && (
                              <input
                                type="text"
                                value={hostSkillFilter}
                                onChange={(e) => setHostSkillFilter(e.target.value)}
                                placeholder="Filter host skills..."
                                className="w-44 rounded border border-zinc-700 bg-zinc-900 px-2 py-0.5 font-mono text-[10.5px] text-zinc-100 placeholder:text-zinc-600 focus:border-sky-500 focus:outline-none"
                              />
                            )}
                          </div>

                          {showHostSkills && (
                            <div className="mt-2 grid max-h-44 grid-cols-1 gap-1.5 overflow-y-auto sm:grid-cols-2">
                              {data.hostSkills!
                                .filter((hs) => {
                                  const q = hostSkillFilter.trim().toLowerCase();
                                  if (!q) return true;
                                  return (
                                    hs.slug.toLowerCase().includes(q) ||
                                    hs.description.toLowerCase().includes(q) ||
                                    (hs.source ?? "").toLowerCase().includes(q)
                                  );
                                })
                                .map((hs) => {
                                  const alreadyShared = (data.skillsCatalog ?? []).some(
                                    (s) => s.slug === hs.slug
                                  );
                                  return (
                                    <div
                                      key={`${hs.source}-${hs.slug}`}
                                      className="flex items-center justify-between gap-2 rounded border border-zinc-800 bg-zinc-900/70 px-2 py-1.5"
                                      title={`${hs.path || ""}\n${hs.description}`}
                                    >
                                      <div className="min-w-0">
                                        <div className="flex items-center gap-1.5 font-mono text-[10.5px] text-zinc-200">
                                          <span className="truncate font-semibold">{hs.slug}</span>
                                          {hs.source && (
                                            <span className="rounded bg-zinc-950 px-1 py-0.2 text-[9px] text-zinc-500">
                                              {hs.source}
                                            </span>
                                          )}
                                        </div>
                                        {hs.description && (
                                          <div className="truncate text-[10px] text-zinc-500">
                                            {hs.description}
                                          </div>
                                        )}
                                      </div>
                                      <button
                                        type="button"
                                        disabled={saving}
                                        onClick={() => void handleImportHostSkill(hs.slug, hs.path)}
                                        className="inline-flex shrink-0 items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-0.5 font-mono text-[10px] text-emerald-200 hover:bg-emerald-500/25 disabled:opacity-50"
                                      >
                                        <Download className="h-2.5 w-2.5" />
                                        <span>
                                          {alreadyShared
                                            ? creatingRole || !selectedRoleId
                                              ? "Re-import"
                                              : "Attach"
                                            : creatingRole || !selectedRoleId
                                              ? "Import"
                                              : "Import & Attach"}
                                        </span>
                                      </button>
                                    </div>
                                  );
                                })}
                            </div>
                          )}
                        </div>
                      )}
                    </div>

                    {/* SOUL.md & MEMORY.md Editors */}
                    <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                      <label className="block">
                        <span className="font-mono text-[10px] font-bold uppercase text-violet-300">
                          SOUL.md (Identity, Values &amp; Guardrails)
                        </span>
                        <textarea
                          rows={7}
                          value={agentSoulMd}
                          onChange={(e) => setAgentSoulMd(e.target.value)}
                          placeholder="# Role Identity & Guardrails..."
                          className="mt-1 w-full rounded border border-zinc-700 bg-zinc-950 p-2.5 font-mono text-[11px] text-zinc-100 focus:border-violet-400 focus:outline-none"
                        />
                      </label>
                      <label className="block">
                        <span className="font-mono text-[10px] font-bold uppercase text-amber-300">
                          MEMORY.md (Persistent Learnings · Auto-Synced)
                        </span>
                        <textarea
                          rows={7}
                          value={agentMemoryMd}
                          onChange={(e) => setAgentMemoryMd(e.target.value)}
                          placeholder="## Durable Decisions & Lessons..."
                          className="mt-1 w-full rounded border border-zinc-700 bg-zinc-950 p-2.5 font-mono text-[11px] text-zinc-100 focus:border-amber-400 focus:outline-none"
                        />
                      </label>
                    </div>

                    <div className="flex justify-end gap-2 pt-1">
                      {creatingRole && (
                        <button
                          type="button"
                          onClick={() => {
                            setCreatingRole(false);
                            if (selectedRoleId) loadAgentDraft(selectedPlaybook, selectedRoleId, data);
                          }}
                          className="rounded-md border border-zinc-700 bg-zinc-900 px-3 py-2 text-xs text-zinc-300 hover:bg-zinc-800"
                        >
                          Cancel
                        </button>
                      )}
                      <button
                        type="button"
                        disabled={saving}
                        onClick={() => void handleSaveAgentRole()}
                        className="inline-flex items-center gap-1.5 rounded-md border border-emerald-500/50 bg-emerald-500/20 px-4 py-2 text-xs font-bold text-emerald-200 hover:bg-emerald-500/30 disabled:opacity-50"
                      >
                        {saving ? (
                          <Loader2 className="h-3.5 w-3.5 animate-spin" />
                        ) : (
                          <Save className="h-3.5 w-3.5" />
                        )}
                        <span>
                          {creatingRole ? "Create Agent Role" : "Save Agent Role & Hot-Reload"}
                        </span>
                      </button>
                    </div>
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div className="space-y-4">
              {/* Connection Probe Buttons */}
              <div className="flex flex-wrap items-center gap-2 rounded-lg border border-zinc-800 bg-zinc-900/50 p-3">
                <span className="font-mono text-[10.5px] font-bold uppercase text-zinc-400">
                  Live Probes:
                </span>
                {(["crm", "github", "mework"] as const).map((tgt) => (
                  <button
                    key={tgt}
                    type="button"
                    disabled={probeBusy === tgt}
                    onClick={() => void handleTest(tgt)}
                    className="inline-flex items-center gap-1 rounded border border-zinc-700 bg-zinc-950 px-2.5 py-1 font-mono text-[11px] text-zinc-200 hover:border-sky-500/50 hover:text-sky-200"
                  >
                    {probeBusy === tgt ? (
                      <Loader2 className="h-3 w-3 animate-spin" />
                    ) : (
                      <Zap className="h-3 w-3 text-sky-400" />
                    )}
                    <span>Test {tgt.toUpperCase()}</span>
                  </button>
                ))}
              </div>

              {(["crm", "github", "mework"] as const).map((tgt) => {
                const p = probeResults[tgt];
                if (!p) return null;
                return (
                  <div
                    key={tgt}
                    className={`flex items-center gap-2 rounded border px-3 py-1.5 font-mono text-[11px] ${
                      p.ok
                        ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-200"
                        : "border-amber-500/40 bg-amber-500/10 text-amber-200"
                    }`}
                  >
                    {p.ok ? (
                      <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
                    ) : (
                      <XCircle className="h-3.5 w-3.5 shrink-0" />
                    )}
                    <span>
                      [{tgt}] {p.message} ({p.latencyMs}ms)
                    </span>
                  </div>
                );
              })}

              <div className="space-y-2">{integrationSettings.map(renderSettingRow)}</div>

              <div className="flex justify-end pt-1">
                <button
                  type="button"
                  disabled={saving}
                  onClick={() => void handleSaveIntegrations()}
                  className="inline-flex items-center gap-1.5 rounded-md border border-emerald-500/50 bg-emerald-500/20 px-4 py-2 text-xs font-bold text-emerald-200 hover:bg-emerald-500/30 disabled:opacity-50"
                >
                  {saving ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Save className="h-3.5 w-3.5" />
                  )}
                  <span>Save Integrations</span>
                </button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
