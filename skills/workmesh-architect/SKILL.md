---
name: workmesh-architect
description: Design and manage Workmesh Playbooks, Agents (SOUL.md/MEMORY.md/runner/model), Host Skills, and War-Rooms conversationally via Workmesh MCP.
---
# Workmesh Studio & Control-Plane Protocol (via MCP)

Use the Workmesh MCP server (`http://127.0.0.1:3090/mcp` or `workmesh mcp`) to inspect, build, and live-reload Playbooks, Agents, and Skills instead of editing YAML files manually. For interactive `/grill-me` + brainstorming Playbook design from scratch, also load [workmesh-brainstorm](../workmesh-brainstorm/SKILL.md) (or launch `agy --agent workmesh-builder`).

## Recommended Conversational Workflow

1. **Inspect Environment & Host Capabilities First:**
   - Call `workmesh_list_runners` to see available CLI/API runners (`agy`, `claude`, `codex`, `muse`, `omp`, `opencode`, `pi`, `deepseek_api`) and live `agy` model IDs.
   - Call `workmesh_list_skills` to view Workmesh shared skills and auto-discovered host machine skills (`~/.claude/skills`, `~/.gemini/config/skills`, `~/.agents/skills`, `~/.codex/skills`, plugins).
   - Call `workmesh_list_playbooks` or `workmesh_get_playbook` before modifying existing workflows.
   - Read resource `workmesh://schema/playbook` whenever creating a new Playbook from scratch.

2. **Import or Author Skills:**
   - Reuse existing machine skills via `workmesh_import_host_skill(slug, scope="shared", playbookId, roleId, attachToRole=true)`.
   - Write new custom procedural skills via `workmesh_upsert_skill(slug, content, ...)`.

3. **Create or Tune Playbooks & Agents:**
   - Use `workmesh_upsert_playbook` (YAML or structured JSON + `personas` for `SOUL.md`/`MEMORY.md`) for full pipelines. Remember `max_loops` MUST be between `1` and `3`, and `depends_on` must be acyclic.
   - Use `workmesh_upsert_role` for targeted tweaks (runner, per-agent `model` override, `skills`, `soulMd`, `memoryMd`). Omitted fields preserve existing persona files.

4. **Launch & Monitor Runs:**
   - Start a War-Room immediately with `workmesh_create_room(playbookId=..., autoStart=true)` and inspect state via `workmesh_get_room`.
