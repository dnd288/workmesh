# Web UI & HITL Review Workbench Guide

The Workmesh Web UI (`http://127.0.0.1:3090`, embedded into the binary via `web/embed.go`) is purposefully **display-first**. You build and customize Playbooks/Agents/Skills by chatting in your coding CLI, and open the Web UI to **watch runs live, inspect debates & diffs, and approve side-effects**.

---

## 1. 3-Column War-Room Layout

```text
+--------------------+-------------------------------------+----------------------------------+
| Column 1: Rooms    | Column 2: War-Room Stream           | Column 3: Review & ROI Drawer    |
|                    |                                     |                                  |
| - Search & filter  | - Live 3-Tier DagStrip              | Tabs:                            |
| - Batch parents    |   (System 0 / System 1 / System 2)  | 1. Debate Matrix (Verdicts/Opt)  |
| - Quick Launch &   | - Polymorphic SSE RoomFeed          | 2. Artifact & Diff (Side-by-Side)|
|   Intake Modal     |   (Deltas, Gate Logs, Citations)    | 3. Evidence & Gate ([ev:...] ref)|
|                    | - Targeted @mention Composer        | 4. Attempts & ROI Matrix         |
+--------------------+-------------------------------------+----------------------------------+
| Footer: HITL Gate — [critical open badge] [Run Targeted Revision] Actions [Approve & Execute] |
+-----------------------------------------------------------------------------------------------+
```

### Deep-Linking Direct From Chat (`?room=<roomId>`)

When `workmesh-run` or `workmesh-builder` starts a War-Room via MCP, it returns a clickable deep link:

```text
http://127.0.0.1:3090/?room=rm_01J...
```

Opening this URL jumps directly into that room's live DAG, SSE stream, and HITL drawer. Switching rooms keeps the `?room=` query parameter synchronized cleanly in browser history.

---

## 2. Reviewing & Steering Runs

### `DagStrip` (3-Tier Live Timeline)
- Inspect the stage pipeline in real time (`PENDING`, `RUNNING`, `DONE`, `FAILED`, `SKIPPED`, `WAITING_HITL`).
- Bounded **`supervisor`** stages display a **`LEAD · SUP`** indigo badge with aggregated child task/gate counters (`N tasks · M gates`), keeping delegated sub-executions neatly folded out of the top-level DAG strip.
- Click any stage node to filter **Attempts & ROI** and **Evidence & Gate** down to that exact execution.
- Use **Finish Early** (graceful completion signal), **Resume** (after interruption/restart), or **Cancel**.

### `RoomFeed` Thread View, Collapsible Worker Cards & Live Steer
- **View Mode Toggle (`Thread` [default] | `All Logs`)**:
  - **Thread View** keeps the main timeline clean for **Human**, **Live Steer** (`STEER`), **Lead Orchestrator** (`LEAD`), **`@pm`** PM Orchestrator, and **HITL/System** messages.
  - Delegated workers (`supervisor_delegate`), parallel tasks, and System 0/1 verification gates (`supervisor_gate` / `command_gate` / `decision_gate`) fold into indented **Collapsible Worker Cards** showing live status (`RUNNING` / `SUCCEEDED` / `FAILED`), role or `SYS 0` badge, runner/model pill, live elapsed duration, a 2-line preview, clickable `[ev:...]` citations, and an **Inspect** shortcut into **Attempts & ROI**. Click any card to expand its full streaming/final markdown output.
  - Switch to **`All Logs`** anytime for the unfiltered chronological message list.
- **Live Steer Composer**: While a `supervisor` stage is `RUNNING`, an indicator banner marks **Live Steer active** — sending any plain message *without* an `@mention` injects your steering note directly into `@lead`'s next turn without restarting the DAG.

### `Debate Matrix`, `@pm` PM Orchestrator & Targeted `@mention` Revision
- **`@pm` Shared Context (`Evidence & Gate` Drawer + Live Feed Cards)**: Watch `@pm` post concise 3–5 line stage updates & pre-HITL decision briefs in the stream, inspect curated Goal/Decisions/Timeline/Risks/Handoff snapshots with **Copy MD** and expandable version history in the right drawer, or ask `@pm` status / inject constraints (`@pm Prioritize Postgres...`) without triggering a DAG restart.
- Every critique (`HALLUCINATION`, `MUST_FIX`, `RISK`, `JUDGMENT_CALL`, `NOTE`) shows the raising role/model, target role/model, severity, and clickable `[ev:...]` citations that jump straight to raw source evidence (`inputs/raw/` & `evidence/`).
- For `JUDGMENT_CALL` items, pick **Option A** or **Option B**.
- For open issues, mark **Accept** or **Dismiss**. Verdicts automatically sync back into Shared Context so downstream roles know what was resolved.
- Need focused edits? Tag one or more roles in the composer (e.g. `@sa @presales tighten timeline assumptions`) or click **Run Targeted Revision** — Workmesh's `MentionPlanner` runs **only** the tagged roles instead of restarting the full DAG.

### `Artifact & Diff` + Export
- Compare **Version <-> Version** (e.g. Proposal v1 vs v2), **Evidence <-> Enriched** (raw CV vs enriched CV), or **Git Diff** (live worktree diff).
- Export any artifact version directly to **`.docx`**, **`.pdf`**, or **`.md`**.

### `Attempts & ROI`
- Inspect every attempt in a fallback chain (e.g. `attempt 1: muse [429]` -> `attempt 2: omp [ok]`), including exit code, duration, token counts, cost, and System 1 decision probabilities.
- View the cross-room **Model Friction & ROI Matrix** (`accepted_critical_per_usd`, `friction_rate`).

### `HITL Gate` Footer
- Select authorized side-effect actions (`local_merge`, `crm_write_back`, `mezon_notify`, `mello_sync`, `github_sync`), enter an optional approval note, and click **Approve & Execute Action**.
- All side-effects require this `APPROVE_SYNC` record before executing.

---

## 3. Slim Workbench Overview Modal (`Playbooks & Harness`)

Instead of overwhelming manual YAML/role CRUD forms, the top-bar **`Playbooks & Harness`** button opens a lightweight 3-tab display & sync overview:

1. **Playbooks & Team** *(Read-Only)*: browse loaded Playbooks, inspect their DAG stage chips, inspect each role's `@mention`, runner/model readiness badge, attached skills, and collapsible previews of `SOUL.md` & `MEMORY.md`, with 1-click Copy chips for `agy --agent workmesh-builder` and `workmesh setup`.
2. **Harness & Setup**: view live machine CLI scan (`READY` / `NOT LOGGED IN` / `NOT FOUND`), run **Sync Host Runners** or **Reload** with 1 click, and copy `workmesh setup`, MCP URLs (loopback + Tailscale if active), or `mcpServers` JSON.
3. **Optional Keys**: compact drawer for optional System 1 keys (`GEMINI_API_KEY`, `TYPESAFE_JEV_API_KEY`) with live connection Test buttons, plus collapsed `<details>` inputs for optional API fallback and CRM/GitHub/Mello/Mework integrations.
