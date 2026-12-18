# Web UI & HITL Review Workbench Guide

The Workmesh Web UI (`http://127.0.0.1:3090`, embedded into the binary via `web/embed.go`) is purposefully **display-first**. You build and customize Playbooks/Agents/Skills by chatting in your coding CLI, and open the Web UI to **watch runs live, inspect debates & diffs, and approve side-effects**.

---

## 1. Vercel Geist Dark Workspace-First War-Room Layout

Workmesh uses a pure-black **Vercel Geist Dark** workspace (`web/src/tokens.css` + Tailwind v4 `@theme` in `web/src/index.css`) engineered for effortless long-form reading, quiet monochrome chrome, and clear semantic signals.

```text
+---------------------------------------------------------------------------------------------------+
| Top Bar (48px, #0A0A0A): [☰ Mobile] Workmesh | SSE | [Chat | Launchpad] | Harnesses & Health         |
+--------------------+-------------------------------------+----------------------------------------+
| Rooms Rail         | Center Stage (`NewChatCanvas` OR `War-Room`) | Resizable Review & Evidence Inspector |
| (260px <-> 56px)   |                                     | (default ~48% / 520-680px, drag & Wide)|
| - Slide-over on    | - Mobile 5-Tab Bar (<768px)         | Tabs (`Output` prioritized first):     |
|   mobile (<768px)  | - Slim 1-line DagStrip (+ Show DAG) | 1. Output (`Rendered | Raw MD` + Diff) |
| - Search & LED     | - 760px Centered Stream / Chat      | 2. Evidence (@pm MD + full-height Pack)|
| - Batch parents    |   + Opening You Brief (GFM MD)      | 3. Debate (KPI + Option A/B + MD note) |
| - New Chat CTA     |   + Thread / All Logs + WorkerCards | 4. Trace (Waterfall, Bottlenecks, ROI) |
|                    |   + LiveStdoutBox (RUNNING stdout)  |                                        |
+--------------------+-------------------------------------+----------------------------------------+
| Contextual HITL Command Dock (amber gate when WAITING_HITL; compact bar otherwise)                |
+---------------------------------------------------------------------------------------------------+
```

### Keyboard Shortcuts & Responsive Layout (Desktop, Resizable Splitter & Mobile View)
- **`[`** — Collapse or expand the Left Room Rail (`260px ↔ 56px` quick-switch icon rail on desktop/tablet).
- **`]`** — Toggle the Review & Evidence Inspector on desktop/tablet (`xl:` sits side-by-side at ~48% viewport width by default; `md..xl` renders as a `min(640px, 90vw)` overlay drawer).
- **Resizable Inspector & `Wide | Split` Preset:** On desktop (`>= 1280px`), drag the left-edge splitter handle cleanly (`360px` to `window.innerWidth - 340px`, double-click to reset), or click **`Wide | Split`** (~66% vs ~48% split, saved to `localStorage` under `wm.inspectorWidth`) so reviewing outputs and evidence takes priority over narrow chat logs.
- **Responsive Mobile View (`< 768px`):** Uses `100dvh` (`viewport-fit=cover`) + iOS non-zoom `16px` composer inputs, compacts the Top Bar (`☰` slide-over Room Rail drawer), and adds a 5-tab mobile War-Room strip (**`Chat | Output | Evidence | Debate | Trace`**) with tapping `[ev:...]` citations or `Inspect` jumping directly to the corresponding tab and diffs defaulting cleanly to Unified view.
- **`Ctrl/Cmd + Enter`** — Submit a message or Live Steer instruction in the composer.
- **`Esc`** — Dismiss mobile drawer, open context popovers, the System Health menu, or the Playbooks & Harness modal.

### LobeHub-Native Chat Canvas (`NewChatCanvas`) & Markdown Authoring
Opening `/` without `?room=` opens directly onto the centered **Chat Canvas** (`NewChatCanvas.tsx`) alongside the persistent Left Room Rail (no blocking modal dialog):
- **Playbook & Team Header:** Pick any Playbook pill at the top to preview its role roster (`@architect`, `@coder`, etc.) before sending.
- **Minimalist Markdown Composer:** Type your task brief directly in Markdown (auto-derives a concise room title if omitted, or click **`+ Title`** to reveal an optional custom title field and **`Preview`** to render GFM inline before sending). Starter prompt chips populate common briefs per Playbook.
- **Compact Context Attachments & Auto-Run:** Attach a **Local Repo** (`git_worktree`), **GitHub** PR/issue, **CRM Deal** (pre-fills Markdown summary), or **TDAH 7-Frame** batch spec via the **`+ Context`** popover, drag/click **`Attach`** for Markdown/spec files (mapped cleanly to `ev:` keys), toggle **`Auto-run ON | Draft only`**, and hit **Send & Run** (`POST /api/rooms`).
- **Opening Human Message Persistence:** `POST /api/rooms` accepts `description` (with fallback to `prompt`) + `briefEvKey`, stores `contextMeta.description` and `contextMeta.prompt`, seeds initial evidence, and persists an opening `RoomMessage` (`createdVia: "intake_chat"`, `messageKind: "human"`, `authorBadge: "BRIEF"`) so newly created rooms jump straight into the live chat stream as a clean **You** message (suppressing any redundant `Task Brief` card).

### Full GFM Markdown Rendering & Spacious Reading
- **Legacy Task Brief Guard:** Rooms created without an opening human message still display a collapsible Markdown **Task Brief** card at the top of the `760px` stream; intake-chat rooms render the brief directly as your opening **You** turn.
- **GFM `RichText` Renderer:** Renders headings (`#`–`####`), GFM tables with column alignment, task checklists (`- [ ]` / `- [x]`), nested ordered/unordered lists, blockquotes, horizontal rules, inline links (`https://`, `mailto:`, `#`), strikethrough, fenced code blocks with 1-click Copy, clickable `[ev:...]` citations, and `[NEED_VERIFY]` badges without unsafe HTML injection.
- **Inspector-Wide Markdown Reading (`Output | Evidence | Debate | Trace`):**
  - **PM Shared Context (`@pm`):** Defaults to **`Rendered`** Markdown on `SHARED_CONTEXT.md` (with clickable `[ev:...]` links and **`Structured`** toggle).
  - **Evidence Pack:** Scrolls across the full drawer height without cramped inner height caps; expanded text/Markdown/doc/brief/deal items default cleanly to **`Rendered`** GFM Markdown (`65vh` reading box), while JSON/code/diff/log items default to **`Raw`** (every item keeps a **`Rendered | Raw`** toggle).
  - **Artifact Preview (`Output`):** Includes a **`Rendered | Raw MD`** toggle over a pure-black spacious reading canvas.
  - **Debate & Composer:** `resolutionNote` entries render Markdown + citations, and the room composer offers an inline **`Preview MD`** check before sending.

### Launchpad View (`Launchpad`)
Toggle **`Launchpad`** in the top bar (or open Workmesh with no selected room) for the operational home screen:
- **3 KPI Tiles**: Local Harnesses & Tools readiness, System 1 Decision Gate evaluator readiness, and Agent Auth Mode (local CLI account readiness with 0 keys needed).
- **Copyable CLI Quick-Start Strip**: 1-click copy buttons for `workmesh setup`, `agy --agent workmesh-builder`, and `workmesh serve --tailscale --port 3090`.
- **Playbook Quick-Launch Grid**: inspect each Playbook's roles, runner pairings, and skill counts, and launch a pre-configured `NewChatCanvas` directly in the **Chat** view.

### Design System & Tokens
- **Core Palette (`web/src/tokens.css`):** Pure achromatic black canvas (`#000000`), panel surface (`#0A0A0A`), elevated cards (`#111111`), hover/active grays (`#1A1A1A` / `#1F1F1F`), inset code/input wells (`#050505`), whisper-thin neutral hairline borders (`rgba(255,255,255,0.07–0.20)`), inverted white primary CTAs (`#FFFFFF` on `#000000`), and restrained semantic signals (`#3291FF` running/links, `#46A758` pass, `#F5A623` HITL/warn, `#E5484D` error/critical).
- **Typography & Geometry:** `Geist` (`"liga"` + `"calt"` enabled) paired with `Geist Mono` (`tabular-nums` via `.wm-tabular`), soft structural radii (`6px` controls / `8px` panels / `9999px` pill status badges), `#0070F3` accessible `:focus-visible` rings, and `prefers-reduced-motion` support.

### Deep-Linking Direct From Chat (`?room=<roomId>`)

When `workmesh-run` or `workmesh-builder` starts a War-Room via MCP, it returns a clickable deep link:

```text
http://127.0.0.1:3090/?room=rm_01J...
```

Opening this URL jumps directly into that room's live DAG, SSE stream, and HITL drawer. Switching rooms keeps the `?room=` query parameter synchronized cleanly in browser history.

---

## 2. Reviewing & Steering Runs

### `DagStrip` (Slim Status Bar + Expandable 3-Tier DAG)
- Renders as a compact 1-line live pipeline status bar by default (pulsing/colored status dot, active stage progress summary such as `Stage 2/5 · Running @coder`, inline progress bar, `Run #N` switcher, and **Run DAG** button).
- Click **`Show DAG`** to expand the horizontal 3-Tier DAG card graph (`PENDING`, `RUNNING`, `DONE`, `FAILED`, `SKIPPED`, `WAITING_HITL`); bounded **`supervisor`** stages display a **`LEAD · SUP`** badge with child `tasks` / `gates` counts.
- Click any stage node inside the expanded DAG to filter **Attempts & ROI** and **Evidence & Gate** down to that exact execution.

### `RoomFeed` Thread View, Auto-Expanding `LiveStdoutBox` & Live Steer
- **View Mode Toggle (`Thread` [default] | `All Logs`)**:
  - **Thread View** keeps the main timeline clean for **You** (`human`), **Live Steer** (`STEER`), **Lead Orchestrator** (`LEAD`), **`@pm`** PM Orchestrator, and **HITL/System** messages.
  - Delegated workers (`supervisor_delegate`), parallel tasks, and System 0/1 verification gates (`supervisor_gate` / `command_gate` / `decision_gate`) fold into **Worker Cards** (`WorkerCard.tsx`) backed by end-to-end **live `stdout` streaming**:
    - Backend CLI drivers (`agy`, `claude`, `omp`, `pi`, `muse`, `opencode`, `codex`) emit live `$ cmd`, `▸ [tool] ...`, `✓ [tool] done`, `[stderr]` / `[error]`, and thinking lines via `FeedLineWithLog`; System 0 `command_gate` streams live stdout/stderr via `RunStreaming`.
    - `SSEHub` maintains a UTF-8 safe 64 KB per-room live ring buffer and replays buffered `agent.delta` payloads (`"replay": true`) on browser reconnect without duplicating lines.
    - While a worker or gate is `RUNNING` (or `FAILED` / `TIMED_OUT`), its Worker Card switches to full width and automatically expands onto **`LiveStdoutBox.tsx`** (`#050505` ANSI-stripped terminal with `Follow live` scroll lock, `Expand`/`Compact`, `Copy`, and blinking cursor). Once the stage transitions to `SUCCEEDED`, the card collapses neatly back to a 2-line preview (preserving manual toggles) with **`stdout | Summary`** tabs.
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

### `Trace` Inspector (`Waterfall | Bottlenecks | Attempts & ROI`)
- **Waterfall + Span Payload Inspector:** Inspect the live parent-linked span hierarchy (`run` -> `stage` -> `attempt` -> `lead_round` -> `lead_tool`, `system0_gate`, `system1_router`, `human_steer`, `pm_curate`) streamed via SSE `trace.span`, inspect timing breakdown (TTFT, CLI cold-start, cached/reasoning tokens), view `64 KB`-capped redacted payloads (`prompt`, `tool_args`, `tool_output`, `stdout`, `stderr`, `http_error`), compare two runs, open Fullscreen modal, or export `JSON` / `JSONL` / `Chrome Trace`.
- **0-Token Bottlenecks:** Surface deterministic optimization findings (`AnalyzeRunTrace`) across slow cold-starts, high TTFT, missing prompt cache hits, repeated retries/tool loops, and System 0/1 overhead without spending LLM tokens.
- **Attempts & ROI:** Inspect every attempt in a fallback chain (e.g. `attempt 1: muse [429]` -> `attempt 2: omp [ok]`), including exit code, duration, token counts, cost, and System 1 decision probabilities, plus the cross-room **Model Friction & ROI Matrix** (`accepted_critical_per_usd`, `friction_rate`).

### `HITL Gate` Footer
- Contextual **HITL Command Dock** adapts by room state: renders an amber-accented gate panel when `WAITING_HITL` or critical findings are open (`local_merge`, `crm_write_back`, `mezon_notify`, `mello_sync`, `github_sync` + approval note + **Approve & Execute Action**), a compact green confirmation strip once approved, or a slim 1-line standby bar while runs are active so the **Live Steer** composer stays unobstructed.

---

## 3. Slim Workbench Overview Modal (`Playbooks & Harness`)

Instead of overwhelming manual YAML/role CRUD forms, the top-bar **`Playbooks & Harness`** button opens a lightweight 3-tab display & sync overview:

1. **Playbooks & Team** *(Read-Only)*: browse loaded Playbooks, inspect their DAG stage chips, inspect each role's `@mention`, runner/model readiness badge, attached skills, and collapsible previews of `SOUL.md` & `MEMORY.md`, with 1-click Copy chips for `agy --agent workmesh-builder` and `workmesh setup`.
2. **Harness & Setup**: view live machine CLI scan (`READY` / `NOT LOGGED IN` / `NOT FOUND`), run **Sync Host Runners** or **Reload** with 1 click, and copy `workmesh setup`, MCP URLs (loopback + Tailscale if active), or `mcpServers` JSON.
3. **Optional Keys**: compact drawer for optional System 1 keys (`GEMINI_API_KEY`, `TYPESAFE_JEV_API_KEY`) with live connection Test buttons, plus collapsed `<details>` inputs for optional API fallback and CRM/GitHub/Mello/Mework integrations.
