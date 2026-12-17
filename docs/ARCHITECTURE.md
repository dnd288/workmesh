# Architecture Guide

This document explains how **Workmesh** is structured internally, how its 3-Tier DAG engine orchestrates CLI and API runners, how workspace isolation and agent memory work, and how the control plane exposes REST, SSE, and MCP from a single Go binary.

---

## 1. Repository & Package Layout

Workmesh compiles to one binary (`./workmesh`) with an embedded React 19 frontend (`web/dist`) and a pure-Go SQLite WAL engine (`modernc.org/sqlite`, zero CGO required).

```text
workmesh/
├── cmd/workmesh/                 # CLI subcommands: setup, serve, worker, step, mcp, doctor, validate, export
├── internal/
│   ├── config/                   # Config loader, secrets.env, runtime-profiles validation, host CLI auth probes
│   ├── setup/                    # Zero-dep POSIX termios TUI wizard & non-destructive MCP/skill/agent installer
│   ├── domain/                   # Core entities (Room, Run, StageExecution, ExecutionAttempt, Finding, Artifact)
│   ├── store/                    # SQLite WAL schema, transactions, crash-resume cursors, v_model_friction_roi
│   ├── playbook/                 # Playbook YAML parser, DAG validator, SOUL.md/MEMORY.md, host skill discovery, role rebind
│   ├── executor/                 # WorkspaceManager, 7 CLI drivers, OpenAI/Anthropic API client, FallbackChain, output parsers
│   ├── gate/                     # System 0 CommandRunner + System 1 Gemini Decision / TypeSafe Jev / LLM & offline fallbacks
│   ├── debate/                   # Evidence citation validator ([ev:...]), structured diffs, DebateLedger helpers
│   ├── runtime/                  # 3-Tier DAG runner, Batch/Epic runner, MentionPlanner, RequestFinish, resume engine
│   ├── worker/                   # WorkerTransport seam: InProcessWorker & HMAC-signed RemoteWorkerHub/WorkerAgent
│   ├── adapter/                  # LocalRepoAdapter, DocNormalizer, GitHubAdapter, NccCrmAdapter, CvPoolAdapter, Mework, Mello
│   ├── export/                   # Pure-Go OOXML .docx builder, LibreOffice/fallback .pdf renderer, Markdown exporter
│   ├── mcp/                      # 24-tool MCP server (Streamable HTTP POST /mcp + stdio JSON-RPC 2.0)
│   ├── server/                   # net/http REST server, per-room SSE hub, hot-reload runtime, SPA fallback
│   └── telemetry/                # Optional OTLP/HTTP JSON trace exporter (Blazo / OpenTelemetry compatible)
├── configs/runtime-profiles.yaml # Canonical runner, evaluator, and permission definitions
├── playbooks/                    # Declarative Playbook DAG definitions
├── agents/<playbook>/<role>/     # Per-role SOUL.md, MEMORY.md, and optional role-local skills/
├── skills/                       # Shared SKILL.md bundles injected across harnesses & attempts
├── web/                          # React 19 + TypeScript + Vite 6 + Tailwind v4 SPA (`//go:embed all:dist`)
└── integrations/mework-extension/# Isolated Go module for Mework Plugin API v1 webhook/DM cards
```

---

## 2. The 3-Tier Execution Architecture (`System 0 / System 1 / System 2`)

Workmesh avoids burning expensive frontier reasoning tokens on deterministic pass/fail checks or routine routing:

```mermaid
flowchart TD
    Stage["Stage Scheduled by DAG Engine"]
    Gate0{"System 0: command_gate"}
    Gate1{"System 1: decision_gate"}
    Spec2["System 2: CLI / API Agent"]
    Outer["Outer Loop (Re-design / Retry)"]
    Inner["Inner Loop (Code / Fix)"]
    Next["Advance to Next Stage or HITL"]

    Stage --> Gate0
    Gate0 -->|"Exit 0 (0 tokens)"| Next
    Gate0 -->|"Non-zero"| Gate1
    Gate1 -->|"code_bug (confidence >= threshold)"| Inner
    Gate1 -->|"spec_flaw (confidence >= threshold)"| Outer
    Gate1 -->|"Low confidence or unknown error"| Hitl["Pause: WAITING_HITL"]
    Stage --> Spec2
    Spec2 -->|"Writes Artifact / DebateFindings"| Next
```

### Tier Breakdown

1. **System 0 (`command_gate`)** — `internal/gate` executes shell checks directly in the attempt workspace with timeouts (`0` LLM tokens). Used for build/test gates (`go test ./...`, `dotnet test`, `openspec validate`, `workmesh step assert-json`). Supports routes: `next`, `break_inner_loop`, `retry_stage(<id>)`, `continue_inner_loop(<id>)`, `continue_outer_loop(<id>)`, `escalate_hitl`.
2. **System 1 (`decision_gate`)** — Low-latency classification & confidence-scored routing using one single shared `state` context and structured primitives:
   - `noul`: Yes/No probability `[0.0, 1.0]`
   - `choice`: discrete option classification + probabilities
   - `score`: ordered scale evaluation
   - **Evaluator Priority (`BuildEvaluatorRegistry`)**:
     - `default_evaluator: auto`: uses `jev` if `TYPESAFE_JEV_API_KEY` is set (falling back to `gemini_decision`), or promotes `gemini_decision` as primary if `GEMINI_API_KEY` is set.
     - Falls back gracefully to `FallbackLLMEvaluator` (when an API fallback profile key is configured) and finally `OfflineFallbackEvaluator` (`confidence = 0.40`, routing conservatively to `default` / `escalate_hitl` rather than silently passing unsafe merges).
   - Strict context budget guards (`64k` state tokens / `32k` question tokens by default, optional `262k` header when `allow_long_context: true`).
3. **System 2 (`parallel`, `sequential`, `review_loop`, `loop_group`)** — Wakes multi-agent runners (`agy`, `claude`, `codex`, `muse`, `omp`, `opencode`, `pi`, or Direct APIs) only for analysis, implementation, synthesis, or adversarial review.

---

## 3. Host-Aware Runner Architecture & Fallback Isolation

### One Runner per Harness + Per-Role Model Overrides
- `configs/runtime-profiles.yaml` defines **one clean runner per CLI harness** (plus optional direct API runners).
- Playbook roles bind to a runner (`profile: agy`) and optionally override `model` (`model: gemini-4-hydrogen-medium`) cleanly inside `playbooks/*.yaml`.
- **Fallback Isolation (`internal/executor/fallback.go`)**: `ChainRequest.ModelOverride` is applied **exclusively on the primary attempt (`attempt idx == 0`)**. If the primary harness hits rate-limits (`429`, quota, timeout, `retry_on_signals`) and fails over to a fallback harness (e.g. `agy` -> `omp` -> `deepseek_api`), Workmesh drops the primary model ID so an incompatible model string is never leaked to another provider.
- **Strictly Acyclic Fallbacks**: `ValidateRuntimeProfiles` and `SyncRuntimeProfiles` enforce a DAG over fallback edges so loops never form.

### Real Auth Probing (`internal/config/runners_probe.go`)
`CheckRunnerStatus` validates **both binary availability and local auth/configuration**:
- `agy`: non-empty `~/.gemini/antigravity-cli/{antigravity-oauth-token,credentials.json}`
- `claude`: `ANTHROPIC_API_KEY`/`ANTHROPIC_AUTH_TOKEN`, `settings.json` env keys, or non-empty OAuth tokens in `~/.claude/.credentials.json`
- `codex`: `OPENAI_API_KEY` or non-empty credential entries in `~/.codex/auth.json`
- `muse`: `providers` configured in `~/.config/muse/auth.json` (while respecting `unset_env: ["META_API_KEY"]` so subscription quota is used instead of pay-as-you-go)
- `omp`: non-empty `~/.omp/agent/{models.yml,config.yml}` or `auth.json`
- `opencode`: `~/.local/share/opencode/auth.json` or `provider` block in `~/.config/opencode/opencode.json`
- `pi`: non-empty JSON entries in `~/.pi/agent/{auth.json,models-store.json}`
- `api`: configured `APIKeyEnv` present in process env (or localhost endpoint)

---

## 4. Workspace Isolation, Personas & Memory Sync-Back

### Two Workspace Modes
- **`scratch_ro`**: Creates an isolated attempt workspace under `data/workspaces/<roomId>/<attemptId>/` with read-only `evidence/`, `inputs/`, and `.workmesh/`. Agents never mutate any source repository directly.
- **`git_worktree`**: Maintains a local worktree (or bare repo cache for remote GitHub repos) on branch `feat/<change_id>` under `.worktrees/`. Automatically adds `.workmesh/` to `.git/info/exclude` (and falls back to isolated git metadata if a sandbox blocks writing to parent `.git/worktrees/`) so prompt files and runtime tokens never enter `git commit`.

### OpenClaw / Multica-Style Personas & Memory Sync-Back
On every attempt (`WorkspaceManager.Prepare` in `internal/executor/workspace.go`):
1. Materializes the role's `agents/<playbook_id>/<role_id>/SOUL.md` and `MEMORY.md` directly into the attempt context and `.workmesh/`.
2. Copies attached shared (`skills/<slug>/SKILL.md`) and role-local (`agents/<pb>/<role>/skills/<slug>/SKILL.md`) skill bundles into `.workmesh/skills/`, `.agents/skills/`, and `.claude/skills/` without clobbering existing repository-owned skills.
3. Strips host API secrets (`defaultHostSecretsToStrip` + profile `unset_env`) before spawning CLI subprocesses.
4. Injects short-lived, room-scoped `attempt_token` credentials so agents can post structured messages, findings, and artifacts back to the control plane via `workmesh step`.
5. When an attempt completes successfully, any updated `.workmesh/MEMORY.md` (capped at 64 KB) is atomically written back to `agents/<playbook_id>/<role_id>/MEMORY.md` so each playbook role accumulates domain lessons across runs.

---

## 5. Durable SQLite WAL Authority & Crash Resume

Raw CLI stdout/stderr is captured for observability and fallback pattern matching, **never as the source of truth**. Structured state lives in SQLite WAL (`internal/store`):
- **Core tables**: `actors`, `rooms`, `evidence_items`, `runs`, `stage_executions`, `execution_attempts`, `decision_gate_logs`, `room_messages`, `artifacts` (versioned per `artifact_key`), `debate_findings`, `hitl_decisions`, `workers`.
- **Analytics view**: `v_model_friction_roi` aggregates `total_findings`, `accepted_critical_count`, `friction_rejected_count`, `friction_rate`, `reviewer_cost_usd`, and `accepted_critical_per_usd` across every `(reviewer_model, author_model)` pair.
- **Crash-Resumable Execution**: On startup (`workmesh serve`), stale active runs are marked `INTERRUPTED`. `POST /api/rooms/{id}/runs/{runId}/resume` continues from the persisted `ResumeCursor` without duplicating completed stages.

---

## 6. Network & Worker Topology

- **Explicit Bind Only**: Workmesh forbids `0.0.0.0` / `::` wildcard listeners (`ResolveBindAddresses` returns an error).
- **Default**: Binds strictly to `127.0.0.1:3090`.
- **`--tailscale` mode**: Detects the host's `tailscale0` / `tailscale ip -4` address dynamically (returning empty if Tailscale is absent) and opens explicit dual listeners on `127.0.0.1:3090` and `<tailscale-ip>:3090`.
- **Distributed Workers (`workmesh worker`)**: Remote machines on your Tailscale mesh can poll the control plane for jobs matching their CLI/tool capabilities (`WorkerAgent` ↔ `RemoteWorkerHub`), verified via HMAC-SHA256 (`X-Workmesh-Signature`) with automatic in-process fallback if no matching remote worker is online.
