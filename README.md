# Workmesh

> **Author workflows in your coding CLI. Watch live multi-agent debates, diffs, and HITL approvals in one single Go binary.**

[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![React UI](https://img.shields.io/badge/Web_UI-React_19_%2B_Tailwind_v4-61DAFB?logo=react&logoColor=black)](./web)
[![SQLite WAL](https://img.shields.io/badge/Storage-SQLite_WAL_%280_CGO%29-003B57?logo=sqlite&logoColor=white)](./internal/store)
[![MCP Server](https://img.shields.io/badge/MCP-29_Tools_%28HTTP_%2B_Stdio%29-7C3AED)](./docs/MCP_AND_HARNESSES.md)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

**Workmesh** is a standalone multi-agent **DAG War-Room Orchestrator** built for vibe-code teams.

Instead of forcing developers into another heavy browser-based Kanban/YAML editor or re-implementing coding agents from scratch, Workmesh splits responsibilities cleanly:

1. **Plug into your coding harness (`workmesh setup`)** — Install Workmesh MCP, vibe-coder skills, and the interactive `workmesh-builder` agent into **Antigravity (`agy`), Claude Code, OpenCode, Oh My Pi (`omp`), Codex, Cursor**, or universal `~/.agents/skills` in one interactive terminal wizard.
2. **Design & launch from chat** — Describe what you want in plain language (zero YAML jargon). `workmesh-builder` interviews you one question at a time, pairs distinct host-ready harnesses/models for adversarial review, deploys validated Playbooks + per-role `SOUL.md`/`MEMORY.md`, and returns a clickable War-Room URL.
3. **Watch & approve in the embedded Vercel Geist Dark Web UI (`:3090`)** — The React 19 Workbench (`tokens.css` Vercel Geist Dark pure-black palette with `Geist` + `Geist Mono`) opens onto a LobeHub-native Chat Canvas (`NewChatCanvas`) beside the collapsible Room Rail (`[`), switches cleanly on mobile (`< 768px` drawer + 5-tab War-Room strip) and desktop into active War-Rooms with a slim 1-line `DagStrip` pipeline bar (`Show DAG` / `Hide DAG`), renders a centered `760px` Live Steer Thread View + auto-expanding **`LiveStdoutBox`** (`#050505` live terminal streaming with 64 KB SSE reconnect replay across CLI drivers & System 0 gates), and pairs a **resizable, wide-default Review & Evidence Inspector (`Output | Evidence | Debate | Trace`)** with full GFM Markdown rendering across PM Shared Context, Evidence Pack, Artifacts, Span Waterfall, 0-token Bottleneck Analyzer, Payload Inspector, and Attempts & ROI alongside the contextual HITL Command Dock.

---

## Why Workmesh?

- **CLI-First, Zero API Keys Required** — Orchestrates your machine's already-authenticated CLI coding tools (`agy`, `claude`, `codex`, `muse`, `omp`, `opencode`, `pi`) with 1 runner per harness, per-agent model overrides, and strictly acyclic fallback chains. *(Direct OpenAI-compatible & Anthropic APIs remain optional.)*
- **3-Tier Execution Saves Tokens (`System 0 -> 1 -> 2`)**:
  - **System 0 (`command_gate`)**: Deterministic 0-token shell checks (unit tests, linters, schema validators, JSON KPI assertions).
  - **System 1 (`decision_gate` + `supervisor` Router)**: Fast millisecond routing & risk triage via Google Gemini Decision or TypeSafe Jev (with LLM/offline fallback) so simple tasks run directly (`intake_triage`), code bugs retry (`post_step_route`) without waking `@lead`, and unverified syntheses trigger one-shot `pre_hitl_audit` risk findings.
  - **System 2 (`parallel` / `sequential` / `review_loop` / `supervisor`)**: Isolated worktree execution with cross-model adversarial review (`HALLUCINATION`, `MUST_FIX`, `RISK`, `JUDGMENT_CALL`) tied to strict `[ev:...]` citations — plus a Go-bounded **`supervisor`** Lead Orchestrator supporting both the **Native Go Lead Harness** (`lead_harness: native_go`, direct streaming API tool loop over OpenAI-compatible/Anthropic preserving in-memory transcript & prompt cache across `delegate`, `run_gate`, `read_evidence`, `read_file`, and `synthesize`) and CLI turn-loop fallback (`workmesh step delegate`, `run-gate`, `synthesize`) with hard caps and **Live Steer**.
- **Host-Aware & Portable** — Probes both binaries and real local credential files before suggesting or assigning any CLI runner. Never routes agents onto unconfigured tools.
- **Single Self-Contained Binary** — Compiles backend Go API + SSE hub + SQLite WAL (`modernc.org/sqlite`, no CGO) + embedded React 19 UI (`//go:embed all:dist`) into a single `workmesh` binary.
- **Built-In `@pm` PM Orchestrator & 2-Layer Shared Context** — Every DAG auto-enables a Context Curator `@pm` agent (Auto Fast-Path runner: ready Direct API -> lightest CLI, deterministic fallback so PM never fails a DAG) that maintains a compact `<= 16 KB` `SHARED_CONTEXT.md` across stages, keeps raw stage outputs in `inputs/raw/`, strips author framing into a Neutral View for `review_loop` critics, rolls up batch child rooms, and supports live 2-way `@pm` chat without restarting runs.
- **No Unapproved Side Effects** — Local git merges, GitHub comments/PR updates, CRM write-backs, and one-way exports stay locked until a human clicks **Approve & Execute Action** (or triggers an authorized HITL gate).

---

## Architecture Overview

![Workmesh System Architecture](./docs/assets/workmesh-architecture.svg)

*Coding harnesses connect via Workmesh MCP (`/mcp` or stdio) to author workflows and launch War-Rooms; the single Go binary orchestrates the 3-Tier DAG (`System 0/1/2`) over SQLite WAL and streams live updates to the embedded React 19 UI (`:3090`), gating all merges and external syncs behind explicit `APPROVE_SYNC`.*

See [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) for the deep architectural breakdown, SQLite tables, 3-Tier DAG execution diagram, and Tailscale multi-node workers.

---

## 60-Second Quick Start

### Prerequisites

- **Go `1.26+`**
- **Bun** (to build the React 19 frontend embedded into the binary)
- **Git** (`>= 2.25` recommended for worktrees)
- At least one logged-in CLI coding harness (`agy`, `claude`, `opencode`, `omp`, `codex`, `muse`, or `pi`), or an API key such as `DEEPSEEK_API_KEY`

### 1. Clone & Build Single Binary

```bash
git clone https://github.com/dnd288/workmesh.git
cd workmesh
make build
```

This builds `web/dist` via `bun run build` and embeds it into `./workmesh`.

### 2. Run the Interactive Harness Installer

```bash
./workmesh setup
```

`workmesh setup` scans your machine and launches an interactive terminal wizard:
1. **Select Coding Harnesses** (`Space` to toggle, `Enter` to continue) — pre-selects only detected/logged-in harnesses (`Antigravity`, `Claude Code`, `OpenCode`, `Oh My Pi`, `OpenAI Codex`, `Cursor`, `Universal ~/.agents/skills`).
2. **Choose MCP Transport** — **Streamable HTTP** (`http://127.0.0.1:3090/mcp`, instant hot-reload) or **Stdio** (`workmesh mcp`).
3. **Sync Host Runners** — Generates `configs/runtime-profiles.yaml` for your logged-in runners with strictly acyclic fallback chains and cleanly rebinds any orphaned playbook roles.
4. **Preview & Confirm** — Merges only the `workmesh` entry into existing MCP JSON/TOML files without touching your other servers, symlinks skills, and safely separates legacy symlinks before writing agent files.

### 3. Start the Display & Control-Plane Server

```bash
./workmesh serve
# Or expose safely on loopback + your Tailscale IP (never 0.0.0.0):
./start.sh --tailscale
```

Open **`http://127.0.0.1:3090`** in your browser.

### 4. Design or Launch Workflows Right From Your CLI

- **Design a custom Playbook via interactive chat (Antigravity):**
  ```bash
  agy --agent workmesh-builder
  ```
- **Or in Claude Code / OpenCode / OMP / Codex / Cursor:**
  Ask your agent to use `workmesh-brainstorm` (guided zero-jargon interview + MCP deployment) or `workmesh-run` (offload the current task/repo/PR to a live War-Room and return `http://127.0.0.1:3090/?room=<roomId>`).

---

## Supported Harnesses (`workmesh setup`)

| Target | MCP Config Merged | Skills Installed | Agent Installed | Notes |
| :--- | :--- | :--- | :--- | :--- |
| **Antigravity (`agy`)** | `~/.gemini/config/mcp_config.json` | `~/.gemini/config/skills/` | `~/.gemini/config/agents/workmesh-builder/agent.md` | Full MCP + portable `workmesh-builder` custom agent |
| **Claude Code (`claude`)** | `~/.claude.json` | `~/.claude/skills/` | `~/.claude/agents/workmesh-builder.md` | Preserves all existing settings & `mcpServers` |
| **OpenCode (`opencode`)** | `~/.config/opencode/opencode.json` | `~/.config/opencode/skills/` | — | OpenCode v2 `mcp.servers` (`type: "remote"`, `oauth: false` or `type: "local"`) |
| **Oh My Pi (`omp`)** | `~/.omp/agent/mcp.json` | `~/.omp/agent/skills/` | — | Ready for `omp` MCP & `--skill` loading |
| **OpenAI Codex (`codex`)** | `~/.codex/config.toml` | `~/.codex/skills/` | — | Safe idempotent `[mcp_servers.workmesh]` TOML upsert |
| **Cursor (`cursor`)** | `~/.cursor/mcp.json` | `~/.agents/skills/` | — | Standard `mcpServers.workmesh` entry |
| **Universal (`universal`)** | — | `~/.agents/skills/` | — | Shared skill folder discovered by `muse`, `pi`, `omp`, `codex`, `opencode` |

---

## Bundled Skills & Builder Agent

| Component | Path | Purpose |
| :--- | :--- | :--- |
| **`workmesh-builder`** | [`.agents/agents/workmesh-builder/agent.md`](./.agents/agents/workmesh-builder/agent.md) | Zero-jargon `/grill-me` architect agent that inspects your host via MCP, proposes 2 DAG topologies, and deploys Playbooks + personas. |
| **`workmesh-brainstorm`** | [`skills/workmesh-brainstorm/SKILL.md`](./skills/workmesh-brainstorm/SKILL.md) | 4-phase interactive discovery -> 1-question interview -> Lean vs Adversarial brainstorm -> MCP deploy protocol. |
| **`workmesh-architect`** | [`skills/workmesh-architect/SKILL.md`](./skills/workmesh-architect/SKILL.md) | Direct MCP control-plane playbook/role/skill authoring & hot-reload skill. |
| **`workmesh-run`** | [`skills/workmesh-run/SKILL.md`](./skills/workmesh-run/SKILL.md) | Offload a task, PR, bug, or brief from any repo into a War-Room and return `http://127.0.0.1:3090/?room=<roomId>`. |
| **`adversarial-reviewer`** | [`skills/adversarial-reviewer/SKILL.md`](./skills/adversarial-reviewer/SKILL.md) | Forces critical findings to verify raw evidence `[ev:...]` and emit structured `DebateLedger` verdicts. |
| **`citation-discipline`** | [`skills/citation-discipline/SKILL.md`](./skills/citation-discipline/SKILL.md) | Blocks unverified claims outside original sources (`[NEED_VERIFY]`, `[ASSUMPTION]`). |
| **`openspec-tdd-worker`** | [`skills/openspec-tdd-worker/SKILL.md`](./skills/openspec-tdd-worker/SKILL.md) | Isolated `git_worktree` TDD worker protocol with `workmesh step` progress reporting. |

---

## Included Playbooks & Starter Recipes

Workmesh ships with 4 validated reference Playbooks ready out of the box (and `workmesh-builder` includes 5 starter recipes for **PR / Code Review**, **Feature Factory TDD**, **Research & Proposal**, **Bug Hunt & Fix**, and **Lead + Specialist Team (`supervisor`)**):

1. **[`project-deal-proposal`](./playbooks/project-deal-proposal.yaml)** (`scratch_ro`): Parallel BA + SA analysis -> Presales proposal draft -> System 1 commercial risk gate -> cross-model adversarial `review_loop` -> `.docx`/`.pdf` export & HITL approval.
2. **[`resource-cv-enrich`](./playbooks/resource-cv-enrich.yaml)** (`scratch_ro`): Normalize client requirements -> match internal CV pool -> enrich CV strictly from source evidence -> 3-way HR/TA anti-hallucination audit + interview kit -> side-by-side HITL diff.
3. **[`spec-driven-code-factory`](./playbooks/spec-driven-code-factory.yaml)** (`git_worktree`, `sequential_children` batching): Lore/spec research -> static data catalog extraction -> nested outer/inner `loop_group` (OpenSpec validate `System 0` -> TDD implementation -> `dotnet test` `System 0` -> `decision_gate` `System 1` failure triage -> Monte Carlo balance KPI assert `System 0`) -> pre-merge canon gate -> HITL `--no-ff` merge.
4. **[`lead-team-supervisor`](./playbooks/lead-team-supervisor.yaml)** (`git_worktree`, 3-Tier `supervisor`): Bounded Lead Orchestrator running `@lead` on the **Native Go Lead Harness** (`lead_harness: native_go`, auto-selecting a ready API profile such as `deepseek_api` with automatic CLI fallback to `agy`) plus System 1 `decision_router` (`intake_triage`, `post_step_route`, `pre_hitl_audit`), delegating parallel tasks to `@architect`, `@coder`, and `@reviewer`, verifying changes via 0-token `run_gate`, synthesizing for `HITL` approval, and streaming Live Steer Thread View + Collapsible Worker Cards.

---

## CLI Command Reference

| Command | Description |
| :--- | :--- |
| `workmesh setup` *(alias `init`)* | Interactive TUI installer: detect ready CLIs, plug MCP/skills/agents into selected harnesses, sync `configs/runtime-profiles.yaml` (`--yes`, `--dry-run`, `--harnesses`, `--transport`, `--port`, `--sync-runners`, `--copy`, `--plain`, `--root`). |
| `workmesh serve` | Start the Workmesh HTTP/SSE control plane, `/mcp` Streamable HTTP server, and embedded React 19 UI (`--port`, `--bind`, `--tailscale`, `--db`, `--profiles`, `--playbooks`, `--skills`). |
| `workmesh mcp` | Start the stdio MCP server (`--root` auto-detected from binary dir) or print setup JSON snippets via `workmesh mcp config`. |
| `workmesh doctor` | Verify SQLite writability, required/optional tools (`git`, `dotnet`, `gh`, `libreoffice`, `pdftotext`, `openspec`, `mello-cli`), real CLI login readiness, evaluators, and API key presence. |
| `workmesh validate` | Validate `configs/runtime-profiles.yaml` (acyclic fallback chains, presets, skills) and all `playbooks/*.yaml` (acyclic DAG, `max_loops <= 3`). |
| `workmesh worker` | Run a remote Tailscale worker agent polling the control plane (`--server`, `--capabilities`, `--secret`). |
| `workmesh step` | Scoped per-attempt helper CLI for agents (`post-message`, `add-finding`, `write-artifact`, `resolve-finding`, `list-evidence`, `assert-json`, `validate-openspec`, `merge-worktree`, plus bounded supervisor commands `delegate`, `run-gate`, `synthesize`). |
| `workmesh export` | Export any stored artifact version from SQLite to `.docx` (pure-Go OOXML), `.pdf`, or `.md`. |
| `workmesh trace` | Inspect run span waterfalls, 0-token bottleneck analysis, redacted payloads, A/B run comparisons, and JSON/JSONL/Chrome Trace exports. |

---

## Documentation Index

- **[Architecture Guide](./docs/ARCHITECTURE.md)** — Binary layout, 3-Tier DAG engine, workspace isolation, persona/memory sync-back, host-aware runner probing, SQLite schema, and Tailscale workers.
- **[Playbooks & Agent Personas](./docs/PLAYBOOKS.md)** — Chat-first creation vs YAML reference, all 8 stage kinds (including bounded `supervisor`), `SOUL.md`/`MEMORY.md`, skills injection, and validation rules.
- **[MCP & Harness Integration](./docs/MCP_AND_HARNESSES.md)** — `workmesh setup` internals, generated MCP configs per CLI, HTTP vs stdio MCP, and full reference for all 29 MCP tools, resources, and prompts.
- **[Web UI & HITL Guide](./docs/WEB_UI_AND_HITL.md)** — Vercel Geist Dark theme, LobeHub-native Chat Canvas (`NewChatCanvas`), slim 1-line `DagStrip` pipeline bar, end-to-end live `stdout` streaming (`LiveStdoutBox` + 64 KB SSE replay), **resizable wide Review & Evidence Inspector (`Output | Evidence | Debate | Trace`)** with Span Waterfall, 0-token Bottleneck Analyzer, Payload Inspector & Attempts/ROI, full GFM Markdown rendering across artifacts/PM context/evidence, responsive Mobile View (`< 768px`), collapsible Room Rail (`[`) & Inspector (`]`), `?room=` deep-linking, and contextual HITL Command Dock.
- **[Design History & Decision Log](./docs/DECISIONS.md)** — Chronological architectural decisions & verified engineering milestones.
- **[TDAH Batch Factory Quickstart](./docs/TDAH_QUICKSTART.md)** — Runbook for `spec-driven-code-factory` + [`scripts/tdah-init.sh`](./scripts/tdah-init.sh).
- **[Mework Bridge Extension](./integrations/mework-extension/README.md)** — Optional webhook/DM approval bridge for Mework.

---

## Development

```bash
make vet         # Run go vet ./...
make test-race   # Run full Go race-detector suite across all packages
make ui          # Build React 19 UI with bun
make build       # Build UI + compile embedded single binary ./workmesh
make validate    # Validate runtime-profiles.yaml and playbooks/*.yaml
make doctor      # Inspect local environment, CLIs, tools, and evaluators
```

---

## License

Released under the [MIT License](./LICENSE).
