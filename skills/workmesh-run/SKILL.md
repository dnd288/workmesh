---
name: workmesh-run
description: Offload a task, PR, code review, or research brief from any workspace into Workmesh War-Room via MCP and return the live Web UI link.
---
# Workmesh Run — Launch & Monitor War-Rooms from Chat

Use this skill when the user wants to delegate a task, PR review, bug hunt, feature build, or proposal/research brief from their current coding session to Workmesh's multi-agent War-Room.

## Workflow

1. **Gather Minimal Context Silently:**
   - Identify the current repository path (`pwd`), git branch, and any key prompt/issue/PR/files the user referenced.
   - Call `workmesh_list_playbooks` to see available pipelines on this host.

2. **Match or Propose Playbook (Zero Jargon):**
   - Pick the clearest matching Playbook (or ask 1 short question if ambiguous).
   - If no existing Playbook fits well, offer to design one quickly via `workmesh-brainstorm` (or `agy --agent workmesh-builder`).

3. **Launch War-Room via MCP:**
   - Call `workmesh_create_room`:
     - `playbookId`: chosen Playbook ID
     - `title`: crisp human-readable title for the task
     - `sourceType`: `"local_repo"` (when working on a local git repository), `"github_pr"`, `"github_issue"`, `"crm_deal"`, or `"manual"`
     - `repoPath` / `baseBranch`: current repo root and branch when applicable
     - `prompt`: structured goal, acceptance criteria, and file pointers
     - `autoStart: true`

4. **Return Direct Browser Link (Web UI = Display & HITL):**
   - Immediately reply with the clickable link so the user can watch the live DAG, multi-agent debate, and side-by-side diffs:
     `http://127.0.0.1:3090/?room=<roomId>`
   - Mention concisely that when agents reach the approval gate (`WAITING_HITL`), the user only needs to review and click **Approve** in the browser.

5. **Follow-Up, Thread View & Live Steer on Demand:**
   - In the Web UI (`http://127.0.0.1:3090/?room=<roomId>`), **Thread View** highlights Human, Lead (`supervisor`), `@pm`, and HITL messages while keeping parallel workers & `SYS 0` gates tidy in collapsible Worker Cards (`All Logs` shows every raw transcript).
   - If the user asks *"tới đâu rồi?"*, *"sửa đoạn này"*, or wants to steer execution:
     - Call `workmesh_get_shared_context(roomId)` for the fast curated `@pm` brief & timeline (or `workmesh_get_room(roomId)` for full details).
     - When a **`supervisor` stage is active**, call `workmesh_post_message(roomId, "<guidance without @mention>")` to **Live Steer** the Lead's next turn without restarting the DAG.
     - Otherwise, use `workmesh_update_shared_context` or `workmesh_post_message(roomId, "@pm ...")` to add constraints without restarting, or `workmesh_post_message(roomId, "@<role> ...")` for targeted revisions.
   - Inside bounded `supervisor` prompts, Leads coordinate teammates via `workmesh step delegate`, verify builds/tests via `workmesh step run-gate`, and finalize via `workmesh step synthesize`.
