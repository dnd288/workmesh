# MCP & Coding Harness Integration Guide

Workmesh is designed so coding teams stay inside their everyday CLI harness for authoring and triggering workflows, while Workmesh handles orchestration, cross-model debate, and browser display.

---

## 1. Interactive Harness Installer (`workmesh setup`)

Run `./workmesh setup` (or `./workmesh init`) from your Workmesh checkout.

### 4-Step TUI Flow

1. **Host Scan & Target Selection (`MultiSelect`)**
   - Scans binaries and credential stores across all 7 harnesses (`agy`, `claude`, `opencode`, `omp`, `codex`, `cursor`, `universal`).
   - Pre-selects **only** harnesses that are genuinely `READY` on your machine plus `Universal Skills (~/.agents/skills)`. Use `↑`/`↓` (`j`/`k`), `Space`, `a`, `Enter`.
2. **MCP Transport Selection (`SingleSelect`)**
   - **Streamable HTTP (`http://127.0.0.1:<port>/mcp`, Recommended)**: connects directly to `workmesh serve` for instant in-process hot-reload across edits.
   - **Stdio (`workmesh mcp`)**: spawns an offline subprocess from the binary path (`resolveWorkmeshRoot` auto-locates the repo root regardless of caller CWD) and triggers a best-effort reload call to `workmesh serve` if running.
3. **Host Runner Sync (`MultiSelect`)**
   - Scans `agy`, `claude`, `codex`, `muse`, `omp`, `opencode`, `pi`, and configured API runners (`deepseek_api`, `openai_api`, `anthropic_api`, `openrouter_api`).
   - Updates `configs/runtime-profiles.yaml` keeping existing custom per-runner tuning, generating strictly acyclic `fallback` chains, repairing evaluator fallbacks, and automatically rebinding any orphaned playbook roles.
4. **Preview & Safe Apply (`Confirm`)**
   - Displays the exact files and symlinks to be updated before writing anything.
   - Automatically removes legacy directory symlinks (such as `~/.gemini/config/agents/workmesh-builder`) before writing template files so repository sources are never mutated through a symlink.
   - Preserves existing file permissions (`0600` on `.claude.json` / `.codex/config.toml`) and preserves every unrelated setting and MCP server.

### CLI Flags (Automation / CI / Non-TTY)

```bash
workmesh setup [flags]
  -y, --yes             Accept pre-selected defaults without prompting
  --dry-run             Simulate all actions and print the plan without modifying disk
  --harnesses <list>    Comma-separated targets: agy,claude,opencode,omp,codex,cursor,universal
  --transport <mode>    MCP transport: http (default) or stdio
  --port <int>          Workmesh server port (default 3090)
  --sync-runners <bool> Sync host-ready runners into configs/runtime-profiles.yaml (default true)
  --copy                Copy SKILL.md files instead of symlinking
  --plain               Force numbered stdin prompts instead of raw ANSI TUI
  --root <dir>          Explicit Workmesh repository root
```

Generate standalone MCP snippets anytime without touching config files:

```bash
workmesh mcp config
```

---

## 2. Config Formats Written Per Harness

- **Antigravity (`~/.gemini/config/mcp_config.json`)**: merges `"mcpServers.workmesh": {"url": "http://127.0.0.1:3090/mcp"}` (or `command`/`args` for stdio), symlinks skills to `~/.gemini/config/skills/`, and installs `~/.gemini/config/agents/workmesh-builder/agent.md`.
- **Claude Code (`~/.claude.json`)**: merges `"mcpServers.workmesh": {"type": "http", "url": "http://127.0.0.1:3090/mcp"}` (or `"type": "stdio"`), symlinks skills to `~/.claude/skills/`, and installs `~/.claude/agents/workmesh-builder.md`.
- **OpenCode (`~/.config/opencode/opencode.json`)**: merges OpenCode v2 `"mcp.servers.workmesh": {"type": "remote", "url": "http://127.0.0.1:3090/mcp", "oauth": false}` (or `"type": "local", "command": ["<bin>", "mcp"]`) and symlinks skills to `~/.config/opencode/skills/`.
- **Oh My Pi (`~/.omp/agent/mcp.json`)**: merges `"mcpServers.workmesh"` and symlinks skills to `~/.omp/agent/skills/`.
- **OpenAI Codex (`~/.codex/config.toml`)**: idempotently upserts `[mcp_servers.workmesh]` in TOML without altering any `[projects.*]` or sibling MCP blocks, and symlinks skills to `~/.codex/skills/`.
- **Cursor (`~/.cursor/mcp.json`)**: merges `"mcpServers.workmesh"` and installs universal skills into `~/.agents/skills/`.

---

## 3. Complete MCP Reference (`29 Tools`, `6 Base Resources`, `2 Prompts`)

Endpoint: `POST http://127.0.0.1:3090/mcp` (Streamable HTTP) or `workmesh mcp` (Stdio JSON-RPC `2024-11-05`).

### War-Room & Debate Tools (`9`)

| Tool | Description |
| :--- | :--- |
| `workmesh_list_rooms` | List War-Rooms (optional filters: `status`, `playbookId`, `parentRoomId`). |
| `workmesh_get_room` | Fetch complete room state: executions, attempts, messages, findings, latest artifacts. |
| `workmesh_list_evidence` | List all evidence items (`evKey`, `sourceKind`, `title`) in a room. |
| `workmesh_read_evidence` | Read the full text of a specific `evKey`. |
| `workmesh_post_message` | Post a room message (optionally triggering targeted `@mention` runs). |
| `workmesh_add_finding` | Record a structured critique finding (`HALLUCINATION`, `MUST_FIX`, `RISK`, `JUDGMENT_CALL`, `NOTE`) linked to `[ev:...]`. |
| `workmesh_write_artifact` | Save the next immutable version of an artifact key (`proposal`, `enriched_cv`, etc.). |
| `workmesh_resolve_finding` | Resolve or dismiss a finding with rationale and `resolvedInVer`. |
| `workmesh_get_model_roi` | Query `v_model_friction_roi` analytics across rooms or per `playbookId`. |

### Studio, Shared Context & Orchestration Tools (`17`)

| Tool | Description |
| :--- | :--- |
| `workmesh_list_runners` | Return `readyRunners`, `notReadyRunners`, `detectedHostCLIs`, System 1 evaluators, permission presets, and live `agyModels`. |
| `workmesh_sync_host_runners` | Sync `configs/runtime-profiles.yaml` to host-ready runners, optionally prune unready runners, rebind orphaned playbook roles, and hot-reload. |
| `workmesh_list_skills` | List Workmesh shared skills, role-local skills, and auto-discovered host machine skills. |
| `workmesh_read_skill` | Read full `SKILL.md` contents across shared, role-local, or host scopes. |
| `workmesh_upsert_skill` | Create/update a shared or role-local `SKILL.md` and optionally attach it to a role + reload. |
| `workmesh_import_host_skill` | Safely import an existing host `SKILL.md` into Workmesh shared/role scope + optional role attach. |
| `workmesh_delete_skill` | Remove an unreferenced shared or role-local skill. |
| `workmesh_list_playbooks` | Summarize all loaded Playbooks, roles, runner/model bindings, and DAG stage pipelines. |
| `workmesh_get_playbook` | Inspect a Playbook's YAML, `sharedContextMd` (`agents/<id>/SHARED.md`), plus every role's `SOUL.md`, `MEMORY.md`, and local skills. |
| `workmesh_upsert_playbook` | Validate (`depends_on` acyclic, `max_loops <= 3`, runners/skills) and atomically save Playbook YAML, `orchestrator`/`sharedContext` settings, optional `sharedContextMd`, and personas + hot-reload. |
| `workmesh_delete_playbook` | Delete a Playbook YAML and its `agents/<playbookId>/` persona directory + reload. |
| `workmesh_upsert_role` | Update a single role's label, `@mention`, runner `profile`, `model` override, `skills`, `SOUL.md`, or `MEMORY.md` (preserving omitted fields). |
| `workmesh_delete_role` | Remove an unused role from a Playbook + delete its persona folder. |
| `workmesh_create_room` | Create a room (`manual`, `local_repo`, `github_issue`, `github_pr`, `crm_deal`, or batch) with optional `autoStart: true`. |
| `workmesh_start_run` | Trigger a full DAG run or a specific stage on an existing room. |
| `workmesh_get_shared_context` | Fetch the current curated `@pm` Shared Context snapshot, rendered `SHARED_CONTEXT.md`, neutral reviewer view, and recent snapshot history for a Room. |
| `workmesh_update_shared_context` | Set or append curated decisions, constraints, findings, user notes, or next handoff into a Room's Shared Context and broadcast live SSE `context.updated`. |
| `workmesh_get_run_trace` | Fetch full trace span hierarchy, timing/token KPIs, and optional `64 KB`-capped redacted span payload by `run_id` or `room_id`. |
| `workmesh_analyze_run` | Run deterministic 0-token bottleneck analysis (`AnalyzeRunTrace`) on a run to pinpoint cold-start, TTFT, cache-miss, retry, and tool/gate bottlenecks. |
| `workmesh_compare_runs` | Compare two runs side-by-side (`CompareRunTraces`) across wall time, token/cache usage, cost, retries, and span metrics. |

### Resources & Prompts

- **Base Resources (`6`)** + **Dynamic Per-Room URIs**:
  - `workmesh://schema/playbook` *(dynamic schema guide populated with current host-ready runners & skills)*
  - `workmesh://studio/runners`
  - `workmesh://studio/playbooks`
  - `workmesh://studio/skills`
  - `workmesh://rooms`
  - `workmesh://analytics/model-roi`
  - Dynamic: `workmesh://rooms/{id}`, `workmesh://rooms/{id}/evidence/{evKey}`, `workmesh://rooms/{id}/artifacts/{artifactKey}`
- **Prompts (`2`)**:
  - `design_playbook` (`goal`)
  - `tune_agent_role` (`playbookId`, `roleId`)
