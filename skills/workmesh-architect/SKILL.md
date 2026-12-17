---
name: workmesh-architect
description: Design and manage Workmesh Playbooks, Agents (SOUL.md/MEMORY.md/runner/model), Host Skills, Runner Sync, and War-Rooms conversationally via Workmesh MCP.
---
# Workmesh Studio & Control-Plane Protocol (via MCP)

Because the Workmesh Web UI (`:3090`) focuses on displaying War-Rooms, diffs, and HITL approvals, use Workmesh MCP (`http://127.0.0.1:3090/mcp` or `workmesh mcp`) directly from your coding harness to inspect, build, sync, and live-reload workflows.
- For interactive zero-jargon `/grill-me` + brainstorming a new Playbook: load [workmesh-brainstorm](../workmesh-brainstorm/SKILL.md) (or launch `agy --agent workmesh-builder`).
- To quickly offload a task/PR from any codebase into a running War-Room: load [workmesh-run](../workmesh-run/SKILL.md).

## Recommended Conversational Workflow

1. **Inspect Live Environment First:**
   - Call `workmesh_list_runners` to inspect `readyRunners`, `detectedHostCLIs`, and live `agy` model IDs (**only assign runners with `ready: true` on the current host**).
   - Call `workmesh_sync_host_runners` whenever the user logs into a new CLI harness and wants `configs/runtime-profiles.yaml` + orphaned Playbook roles synced cleanly.
   - Call `workmesh_list_skills` (`includeHost: true`) to view Workmesh shared skills and auto-discovered host machine skills (`~/.claude/skills`, `~/.gemini/config/skills`, `~/.agents/skills`, `~/.codex/skills`, plugins).
   - Call `workmesh_list_playbooks` / `workmesh_get_playbook` and read `workmesh://schema/playbook` silently before authoring Playbooks (keep internal YAML jargon hidden from non-technical prompts).

2. **Import or Author Skills:**
   - Reuse existing machine skills via `workmesh_import_host_skill(slug, scope="shared", playbookId, roleId, attachToRole=true)`.
   - Write new custom procedural skills via `workmesh_upsert_skill(slug, content, ...)`.

3. **Create or Tune Playbooks & Agents:**
   - Use `workmesh_upsert_playbook` (YAML or structured JSON + concrete `personas` `SOUL.md`/`MEMORY.md` per role + optional `sharedContextMd` for `agents/<id>/SHARED.md`). Support all 8 stage kinds including bounded **`supervisor`** (set `lead_role`, `allowed_workers[]`, `max_turns <= 10`, `max_delegations <= 20`, `max_parallel_workers <= 8`, `auto_hitl_on_synthesize`) alongside `parallel`, `sequential`, `command_gate`, `decision_gate`, `review_loop`, `loop_group` (`max_loops <= 3`), and `hitl_gate`. Default `@pm` PM Orchestrator & 2-layer Shared Context are ON by default.
   - Use `workmesh_upsert_role` for targeted tweaks (runner, per-agent `model` override, `skills`, `soulMd`, `memoryMd`). Omitted fields preserve existing persona files.

4. **Launch, Steer `@pm` & Share Display Link:**
   - Start a War-Room immediately with `workmesh_create_room(playbookId=..., autoStart=true)`.
   - Inspect or inject decisions/constraints into live `@pm` Shared Context via `workmesh_get_shared_context` / `workmesh_update_shared_context`, message `@pm` via `workmesh_post_message(roomId, "@pm ...")`, or send plain messages without `@mention` to **Live Steer** an active `supervisor` Lead on its next turn without restarting the DAG.
   - Reply with the direct War-Room URL `http://127.0.0.1:3090/?room=<roomId>` so the user can follow the **Thread View** (Lead/Human stream + collapsible Worker Cards), 3-Tier DAG Strip, `@pm` Shared Context drawer, debates, diffs, and click HITL Approve in the browser.
