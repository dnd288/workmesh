import type {
  CLIModelOption,
  CreateRoomPayload,
  CreateRoomResponse,
  CrmDeal,
  DiffResponse,
  EvidenceItem,
  HealthReport,
  HitlDecision,
  ModelROIRow,
  Playbook,
  RolePersona,
  Room,
  RoomDetail,
  RoomMessage,
  Run,
  RuntimeProfilesResponse,
  SSEEventName,
  SettingsResponse,
  SharedContextData,
  SharedContextSnapshot,
  SkillDoc,
  SyncHostRunnersResponse,
  TestConnectionResponse,
  RunTraceResponse,
  TraceAnalysis,
  TraceComparison,
  TracePayload,
  Worker,
} from "../types";

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

async function requestJson<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init);
  const text = await res.text();
  if (!res.ok) {
    let msg = text || `HTTP ${res.status}`;
    try {
      const parsed = JSON.parse(text) as { error?: string; message?: string };
      msg = parsed.error ?? parsed.message ?? msg;
    } catch {
      // keep raw text
    }
    throw new ApiError(res.status, msg);
  }
  if (!text) return {} as T;
  return JSON.parse(text) as T;
}

export const api = {
  getHealth: () => requestJson<HealthReport>("/api/health"),

  getRuntimeProfiles: () => requestJson<RuntimeProfilesResponse>("/api/runtime-profiles"),

  getPlaybooks: () => requestJson<{ playbooks: Playbook[] }>("/api/playbooks"),

  getCrmDeals: () => requestJson<{ deals: CrmDeal[] }>("/api/crm/deals"),

  getRooms: (params?: { status?: string; playbookId?: string; parentRoomId?: string }) => {
    const sp = new URLSearchParams();
    if (params?.status) sp.set("status", params.status);
    if (params?.playbookId) sp.set("playbookId", params.playbookId);
    if (params?.parentRoomId) sp.set("parentRoomId", params.parentRoomId);
    const qs = sp.toString();
    return requestJson<{ rooms: Room[] }>(`/api/rooms${qs ? `?${qs}` : ""}`);
  },

  createRoom: (payload: CreateRoomPayload) =>
    requestJson<CreateRoomResponse>("/api/rooms", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  getRoomDetail: (roomId: string) => requestJson<RoomDetail>(`/api/rooms/${encodeURIComponent(roomId)}`),

  uploadEvidenceFile: (roomId: string, file: File, evKey: string, title: string) => {
    const fd = new FormData();
    fd.append("file", file);
    if (evKey) fd.append("evKey", evKey);
    if (title) fd.append("title", title);
    return requestJson<{ evidence?: EvidenceItem }>(`/api/rooms/${encodeURIComponent(roomId)}/evidence`, {
      method: "POST",
      body: fd,
    });
  },

  addEvidenceJson: (
    roomId: string,
    payload: { evKey: string; title: string; contentText: string; sourceKind: string }
  ) =>
    requestJson<{ evidence?: EvidenceItem }>(`/api/rooms/${encodeURIComponent(roomId)}/evidence`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  startRun: (roomId: string, stageId?: string) =>
    requestJson<{ run: Run }>(`/api/rooms/${encodeURIComponent(roomId)}/runs`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(stageId ? { stageId } : {}),
    }),

  resumeRun: (roomId: string, runId: string) =>
    requestJson<{ run: Run }>(
      `/api/rooms/${encodeURIComponent(roomId)}/runs/${encodeURIComponent(runId)}/resume`,
      { method: "POST" }
    ),

  finishRunEarly: (roomId: string, runId: string) =>
    requestJson<{ run: Run }>(
      `/api/rooms/${encodeURIComponent(roomId)}/runs/${encodeURIComponent(runId)}/finish-early`,
      { method: "POST" }
    ),

  cancelRun: (roomId: string, runId: string) =>
    requestJson<{ run: Run }>(
      `/api/rooms/${encodeURIComponent(roomId)}/runs/${encodeURIComponent(runId)}/cancel`,
      { method: "POST" }
    ),

  getDiff: (params: {
    roomId: string;
    mode: "version" | "evidence" | "git";
    artifactKey?: string;
    fromVer?: number;
    toVer?: number;
  }) => {
    const sp = new URLSearchParams();
    sp.set("mode", params.mode);
    if (params.artifactKey) sp.set("artifactKey", params.artifactKey);
    if (params.fromVer !== undefined) sp.set("fromVer", String(params.fromVer));
    if (params.toVer !== undefined) sp.set("toVer", String(params.toVer));
    return requestJson<DiffResponse>(
      `/api/rooms/${encodeURIComponent(params.roomId)}/diff?${sp.toString()}`
    );
  },

  artifactExportUrl: (roomId: string, artifactKey: string, format: "docx" | "pdf" | "md") =>
    `/api/rooms/${encodeURIComponent(roomId)}/artifacts/${encodeURIComponent(
      artifactKey
    )}/export?format=${format}`,

  postMessage: (roomId: string, text: string) =>
    requestJson<{
      message?: RoomMessage;
      pmReply?: RoomMessage;
      sharedContext?: SharedContextSnapshot;
      run?: Run;
      steered?: boolean;
    }>(
      `/api/rooms/${encodeURIComponent(roomId)}/messages`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text }),
      }
    ),

  getSharedContext: (roomId: string) =>
    requestJson<{
      sharedContext?: SharedContextSnapshot | null;
      history: SharedContextSnapshot[];
    }>(`/api/rooms/${encodeURIComponent(roomId)}/shared-context`),

  updateSharedContext: (
    roomId: string,
    payload: {
      updatedBy?: string;
      summary?: string;
      data?: SharedContextData;
      goalConventions?: string;
      addDecision?: string;
      addFinding?: string;
      addNote?: string;
      nextHandoff?: string;
    }
  ) =>
    requestJson<{ sharedContext: SharedContextSnapshot }>(
      `/api/rooms/${encodeURIComponent(roomId)}/shared-context`,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      }
    ),

  postDecision: (
    roomId: string,
    payload: {
      decisionKind: string;
      findingId?: string;
      chosenOption?: string;
      humanVerdict?: string;
      note?: string;
    }
  ) =>
    requestJson<{ decision?: HitlDecision }>(
      `/api/rooms/${encodeURIComponent(roomId)}/decisions`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      }
    ),

  approveRoom: (roomId: string, actions: string[], note?: string) =>
    requestJson<{ room?: Room; decision?: HitlDecision; syncResults?: unknown }>(
      `/api/rooms/${encodeURIComponent(roomId)}/approve`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ actions, note }),
      }
    ),

  getModelRoi: (playbookId?: string) => {
    const sp = new URLSearchParams();
    if (playbookId) sp.set("playbookId", playbookId);
    const qs = sp.toString();
    return requestJson<{ rows: ModelROIRow[] }>(
      `/api/analytics/model-roi${qs ? `?${qs}` : ""}`
    );
  },

  modelRoiCsvUrl: (playbookId?: string) => {
    const sp = new URLSearchParams();
    if (playbookId) sp.set("playbookId", playbookId);
    sp.set("format", "csv");
    return `/api/analytics/model-roi?${sp.toString()}`;
  },

  getWorkers: () => requestJson<{ workers: Worker[] }>("/api/workers"),

  getSettings: () => requestJson<SettingsResponse>("/api/settings"),

  reloadSettings: () =>
    requestJson<SettingsResponse>("/api/settings/reload", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    }),

  syncHostRunners: (payload?: {
    runners?: string[];
    removeUnready?: boolean;
    rebindPlaybooks?: boolean;
  }) =>
    requestJson<SyncHostRunnersResponse>("/api/settings/sync-host-runners", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload ?? {}),
    }),

  saveSecrets: (payload: { values: Record<string, string>; clearKeys?: string[] }) =>
    requestJson<SettingsResponse>("/api/settings/secrets", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  saveProfiles: (payload: RuntimeProfilesResponse) =>
    requestJson<SettingsResponse>("/api/settings/profiles", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  updatePlaybookRoles: (playbookId: string, roles: Record<string, string>) =>
    requestJson<SettingsResponse & { playbook: Playbook }>(
      `/api/settings/playbooks/${encodeURIComponent(playbookId)}/roles`,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ roles }),
      }
    ),

  upsertPlaybookRole: (
    playbookId: string,
    roleId: string,
    payload: {
      label: string;
      mention: string;
      profile: string;
      model?: string;
      skills: string[];
      canWriteArtifacts: string[];
      soulMd: string;
      memoryMd: string;
    }
  ) =>
    requestJson<SettingsResponse & { playbook: Playbook; role: RolePersona }>(
      `/api/settings/playbooks/${encodeURIComponent(playbookId)}/roles/${encodeURIComponent(roleId)}`,
      {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      }
    ),

  deletePlaybookRole: (playbookId: string, roleId: string) =>
    requestJson<SettingsResponse & { playbook: Playbook }>(
      `/api/settings/playbooks/${encodeURIComponent(playbookId)}/roles/${encodeURIComponent(roleId)}`,
      { method: "DELETE" }
    ),

  saveSkill: (
    slug: string,
    payload: { content: string; playbookId?: string; roleId?: string }
  ) =>
    requestJson<SettingsResponse>(`/api/settings/skills/${encodeURIComponent(slug)}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  importHostSkill: (payload: {
    slug: string;
    sourcePath?: string;
    scope?: "shared" | "role";
    playbookId?: string;
    roleId?: string;
    attachToRole?: boolean;
  }) =>
    requestJson<SettingsResponse & { skill: SkillDoc }>("/api/settings/skills/import-host", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  deleteSkill: (slug: string, params?: { playbookId?: string; roleId?: string }) => {
    const sp = new URLSearchParams();
    if (params?.playbookId) sp.set("playbookId", params.playbookId);
    if (params?.roleId) sp.set("roleId", params.roleId);
    const qs = sp.toString();
    return requestJson<SettingsResponse>(
      `/api/settings/skills/${encodeURIComponent(slug)}${qs ? `?${qs}` : ""}`,
      { method: "DELETE" }
    );
  },

  testConnection: (payload: {
    target: "jev" | "gemini_decision" | "profile" | "crm" | "github" | "mework";
    profileId?: string;
  }) =>
    requestJson<TestConnectionResponse>("/api/settings/test", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }),

  listCLIModels: (executor = "agy") =>
    requestJson<{ executor: string; source: string; models: CLIModelOption[] }>(
      `/api/settings/cli-models?executor=${encodeURIComponent(executor)}`
    ),

  getRunTrace: (roomId: string, runId = "latest") =>
    requestJson<RunTraceResponse>(
      `/api/rooms/${encodeURIComponent(roomId)}/runs/${encodeURIComponent(runId)}/trace`
    ),

  getTracePayload: (roomId: string, runId: string, ref: string) =>
    requestJson<{ payload: TracePayload }>(
      `/api/rooms/${encodeURIComponent(roomId)}/runs/${encodeURIComponent(runId)}/trace/payload?ref=${encodeURIComponent(ref)}`
    ),

  analyzeRunTrace: (roomId: string, runId = "latest") =>
    requestJson<{ analysis: TraceAnalysis }>(
      `/api/rooms/${encodeURIComponent(roomId)}/runs/${encodeURIComponent(runId)}/trace/analyze`
    ),

  compareRunTraces: (roomId: string, runA: string, runB: string) =>
    requestJson<{ comparison: TraceComparison }>(
      `/api/rooms/${encodeURIComponent(roomId)}/trace/compare?runA=${encodeURIComponent(runA)}&runB=${encodeURIComponent(runB)}`
    ),

  exportRunTraceUrl: (roomId: string, runId: string, format: "json" | "jsonl" | "chrome") =>
    `/api/rooms/${encodeURIComponent(roomId)}/runs/${encodeURIComponent(runId)}/trace/export?format=${encodeURIComponent(format)}`,
};

export const SSE_EVENT_NAMES: SSEEventName[] = [
  "run.started",
  "stage.started",
  "stage.finished",
  "attempt.started",
  "attempt.fallback",
  "agent.delta",
  "gate.evaluated",
  "message.created",
  "artifact.created",
  "debate.updated",
  "context.updated",
  "supervisor.steered",
  "trace.span",
  "run.waiting_hitl",
  "run.failed",
  "run.completed",
];

export function openRoomStream(
  roomId: string,
  onEvent: (eventName: string, data: Record<string, unknown>) => void,
  onStatusChange: (status: "connecting" | "open" | "error") => void
): () => void {
  onStatusChange("connecting");
  const es = new EventSource(`/api/rooms/${encodeURIComponent(roomId)}/stream`);

  es.onopen = () => {
    onStatusChange("open");
  };

  es.onerror = () => {
    onStatusChange("error");
  };

  const handlePayload = (eventName: string, raw: string) => {
    try {
      const parsed = JSON.parse(raw) as Record<string, unknown>;
      const payload =
        parsed && typeof parsed.payload === "object" && parsed.payload !== null
          ? (parsed.payload as Record<string, unknown>)
          : parsed;
      onEvent(eventName, payload);
    } catch {
      onEvent(eventName, { raw });
    }
  };

  for (const name of SSE_EVENT_NAMES) {
    es.addEventListener(name, (ev) => {
      const me = ev as MessageEvent<string>;
      handlePayload(name, me.data);
    });
  }

  es.onmessage = (ev) => {
    try {
      const parsed = JSON.parse(ev.data) as Record<string, unknown>;
      const evType = typeof parsed.type === "string" ? parsed.type : "message";
      const payload =
        parsed && typeof parsed.payload === "object" && parsed.payload !== null
          ? (parsed.payload as Record<string, unknown>)
          : parsed;
      onEvent(evType, payload);
    } catch {
      // ignore unparseable ping
    }
  };

  return () => {
    es.close();
  };
}
