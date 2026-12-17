# Web UI & HITL Review Workbench Guide

The Workmesh Web UI (`http://127.0.0.1:3090`, embedded into the binary via `web/embed.go`) is purposefully **display-first**. You build and customize Playbooks/Agents/Skills by chatting in your coding CLI, and open the Web UI to **watch runs live, inspect debates & diffs, and approve side-effects**.

---

## 1. Mission Control Workspace-First War-Room Layout

Workmesh uses a **Mission Control Telemetry** dark workspace (`web/src/tokens.css` + Tailwind v4 `@theme` in `web/src/index.css`) built for sub-second status scanning and distraction-free reading of long Lead Orchestrator threads.

```text
+---------------------------------------------------------------------------------------------------+
| Mission Top Bar (46px): WORKMESH · MISSION CONTROL | SSE LIVE | [War-Room | Launchpad] | Health |
+--------------------+-------------------------------------+----------------------------------------+
| Room Rail          | Center Mission Stage                | Contextual Right Inspector Drawer      |
| (264px <-> 52px)   |                                     | (420px, toggleable via header or ']')  |
| - Search & LED     | - Slim Room Header + Inspector btn  | Tabs:                                  |
| - ALL/RUN/HITL/... | - 3-Tier DAG Telemetry + cyan track | 1. Debate (KPI strip + verdicts)       |
| - Batch parents    | - 768px Centered RoomFeed           | 2. Diff (Unified / Side-by-Side)       |
| - Quick R1..Rn nav |   (Thread | All Logs + WorkerCards) | 3. Evidence (@pm + [ev:...] + JEV 0.85)|
|   when collapsed   | - Live Steer Composer               | 4. Attempts (fallback lineage + ROI $) |
+--------------------+-------------------------------------+----------------------------------------+
| Contextual HITL Command Dock (amber gate when WAITING_HITL; nominal/standby 1-line bar otherwise) |
+---------------------------------------------------------------------------------------------------+
```

### Keyboard Shortcuts
- **`[`** — Collapse or expand the Left Room Rail (`264px ↔ 52px` quick-switch icon rail).
- **`]`** — Toggle the Right Inspector Drawer (`420px`; displays as an overlay drawer on viewports `<1280px` and auto-opens when clicking a DAG node, `[ev:...]` citation, or Worker Card **Inspect**).
- **`Ctrl/Cmd + Enter`** — Submit a message or Live Steer instruction in the composer.
- **`Esc`** — Dismiss the System Health popover, Intake Modal, or Playbooks & Harness Modal.

### Mission Launchpad View (`Launchpad`)
Toggle **`Launchpad`** in the top bar (or open Workmesh with no selected room) for the operational home screen:
- **3 Mission Control KPI Tiles**: Local Harnesses & Tools readiness, System 1 Decision Gate evaluator readiness, and Agent Auth Mode (local CLI account readiness with 0 keys needed).
- **Copyable CLI Quick-Start Strip**: 1-click copy buttons for `workmesh setup`, `agy --agent workmesh-builder`, and `workmesh serve --tailscale --port 3090`.
- **Playbook Quick-Launch Grid**: inspect each Playbook's roles, runner pairings, and skill counts, and launch a pre-configured `IntakeModal` directly.

### Design System & Tokens
- **Core Palette (`web/src/tokens.css`):** Deep-space navy canvas (`#0B1120`), elevated surfaces (`#111827` / `#141E30`), inset terminal wells (`#080D18`), structural borders (`#1E3A5F` / `#162035`), amber primary telemetry (`#FFB800`), live cyan signals (`#00D4FF`), nominal green (`#26DE81`), HITL warning (`#FF9F43`), and critical red (`#FF4757`).
- **Typography & Geometry:** `Inter` for thread prose and readable hierarchy paired with `JetBrains Mono` (`tabular-nums` via `.wm-tabular`) for timers, exit codes, git SHAs, confidence percentages, and citations; strict sharp corners (`<= 4px`), accessible `:focus-visible` telemetry rings, and `prefers-reduced-motion` support.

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
- Contextual **HITL Command Dock** adapts by room state: renders an amber-accented gate panel when `WAITING_HITL` or critical findings are open (`local_merge`, `crm_write_back`, `mezon_notify`, `mello_sync`, `github_sync` + approval note + **Approve & Execute Action**), a compact green confirmation strip once approved, or a slim 1-line standby bar while runs are active so the **Live Steer** composer stays unobstructed.

---

## 3. Slim Workbench Overview Modal (`Playbooks & Harness`)

Instead of overwhelming manual YAML/role CRUD forms, the top-bar **`Playbooks & Harness`** button opens a lightweight 3-tab display & sync overview:

1. **Playbooks & Team** *(Read-Only)*: browse loaded Playbooks, inspect their DAG stage chips, inspect each role's `@mention`, runner/model readiness badge, attached skills, and collapsible previews of `SOUL.md` & `MEMORY.md`, with 1-click Copy chips for `agy --agent workmesh-builder` and `workmesh setup`.
2. **Harness & Setup**: view live machine CLI scan (`READY` / `NOT LOGGED IN` / `NOT FOUND`), run **Sync Host Runners** or **Reload** with 1 click, and copy `workmesh setup`, MCP URLs (loopback + Tailscale if active), or `mcpServers` JSON.
3. **Optional Keys**: compact drawer for optional System 1 keys (`GEMINI_API_KEY`, `TYPESAFE_JEV_API_KEY`) with live connection Test buttons, plus collapsed `<details>` inputs for optional API fallback and CRM/GitHub/Mello/Mework integrations.
