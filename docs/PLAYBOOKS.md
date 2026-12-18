# Playbooks & Agent Personas Guide

Workmesh Playbooks define multi-agent pipelines, tool/skill bindings, `SOUL.md` / `MEMORY.md` identities, automated gates, and human approval checkpoints.

---

## 1. Two Ways to Author Playbooks

### Method A — Chat-First via `workmesh-builder` or `workmesh-brainstorm` *(Recommended)*

Because the Web UI (`:3090`) focuses on displaying runs and approvals, the fastest way to design or modify a Playbook is directly from your coding CLI via Workmesh MCP:

- **Antigravity:** `agy --agent workmesh-builder`
- **Claude Code / OpenCode / OMP / Codex / Cursor:** ask your agent to run skill **`workmesh-brainstorm`** (or **`workmesh-architect`** for targeted updates).

`workmesh-builder` follows a zero-jargon interview protocol:
1. Probes `workmesh_list_runners`, `workmesh_list_skills` (`includeHost: true`), `workmesh_list_playbooks`, and `workmesh://schema/playbook` silently.
2. Asks plain outcome questions one decision at a time (or auto-decides if you tell it to).
3. Proposes **Option A (Lean & Fast)** vs **Option B (Thorough & Adversarial)** with a Mermaid DAG and cross-model pairings from **host-ready runners only**.
4. Imports chosen host skills, writes `SOUL.md` & starter `MEMORY.md` for each role, saves the validated YAML, hot-reloads the running server, and offers to launch a sample War-Room right away.

#### Starter Recipes Included in `workmesh-builder`
1. **PR / Code Review** — cross-model diff critique + adversarial edge-case hunt + HITL merge/comment gate.
2. **Feature Factory TDD** — spec design -> isolated worktree coder -> automated test gate -> review loop -> HITL `--no-ff` merge.
3. **Research & Proposal** — parallel BA/SA discovery -> writer synthesis -> strict `[ev:...]` citation audit -> `.docx`/`.pdf` export.
4. **Bug Hunt & Fix** — root-cause reproducer -> targeted patch -> test gate (`System 0`) + triage (`System 1`) -> review -> HITL.

---

### Method B — Declarative YAML + Persona Files

Playbooks live in `playbooks/<id>.yaml` and role personas live in `agents/<playbook_id>/<role_id>/`.

```text
playbooks/
  my-workflow.yaml
agents/
  my-workflow/
    SHARED.md            # optional static conventions seeded into v1 Shared Context
    author/
      SOUL.md
      MEMORY.md
      skills/            # optional role-local skills
    reviewer/
      SOUL.md
      MEMORY.md
```

#### Top-Level Schema

```yaml
id: my-workflow                  # path-safe slug: ^[a-z0-9][a-z0-9_-]{0,63}$
name: My Multi-Agent Workflow
workspace_mode: scratch_ro       # scratch_ro | git_worktree
evidence_profile: custom         # optional hint for intake adapter matching
orchestrator:                    # optional; default @pm PM Orchestrator is ON automatically
  enabled: true                  # set false to opt out of @pm curation & SHARED_CONTEXT.md
  profile: deepseek_api          # optional runner override (default: Auto Fast-Path)
  model: ""                      # optional PM model override
shared_context:                  # optional Shared Context size & static seed hints
  max_bytes: 16384               # default 16 KB cap
  initial_seed_md: "Always link [ev:...] citations."
batch:                           # optional: enables parent/child Epic runs
  mode: sequential_children
  intake_adapter: local_repo     # local_repo | github_issue | manual

roles:
  author:
    label: Lead Author
    mention: "@author"
    profile: agy                 # runner ID from configs/runtime-profiles.yaml
    model: gemini-4-neon-high    # optional per-role override (primary attempt only!)
    skills: [citation-discipline]
    can_write_artifacts: [proposal]

  reviewer:
    label: Adversarial Critic
    mention: "@reviewer"
    profile: omp                 # different harness/model family for real critique
    skills: [adversarial-reviewer, citation-discipline]

stages:
  - ...
```

---

## 2. All 8 DAG Stage Kinds

Think of stages as building blocks along Workmesh's 3-Tier pipeline:

1. **`parallel`**: Concurrent System 2 worker tasks.
2. **`sequential`**: Single-role System 2 step.
3. **`command_gate`**: 0-token System 0 deterministic shell verification.
4. **`decision_gate`**: Fast millisecond System 1 classification & routing.
5. **`review_loop`**: Cross-model adversarial critic <-> author fix loop.
6. **`loop_group`**: Nested outer/inner retry loop.
7. **`hitl_gate`**: Mandatory Human-in-the-Loop approval gate.
8. **`supervisor`**: Bounded Lead Orchestrator multi-turn coordination with `workmesh step delegate`, `run-gate`, `synthesize`, and Live Steer.

Workmesh supports 8 stage types validated by `internal/playbook/validator.go`:

### 1. `parallel`
Runs multiple independent role tasks concurrently in the same stage:

```yaml
- id: discovery
  kind: parallel
  title: Parallel BA & SA Analysis
  tasks:
    - role: ba
      produces_artifact: ba_notes
      prompt: "Analyze business requirements citing [ev:...]."
    - role: sa
      produces_artifact: sa_notes
      prompt: "Propose architecture & effort breakdown citing [ev:...]."
```

### 2. `sequential`
Executes a single role (supports `depends_on`, optional `when` condition, `produces_artifact`, and `output_schema`):

```yaml
- id: draft
  kind: sequential
  title: Draft Proposal
  depends_on: [discovery]
  role: author
  produces_artifact: proposal
  output_schema: artifact_draft
  prompt: "Synthesize @ba and @sa notes into a grounded proposal."
```

### 3. `command_gate` (System 0 — 0 Tokens)
Runs deterministic commands inside the workspace:

```yaml
- id: gate_tests
  kind: command_gate
  title: Run Unit Tests
  cmd: "go test -race ./..."
  timeout_sec: 180
  on_pass: break_inner_loop     # next | break_inner_loop
  on_fail: next                 # next | retry_stage(<id>) | continue_inner_loop(<id>) | continue_outer_loop(<id>) | escalate_hitl
```

### 4. `decision_gate` (System 1 — Fast Probabilistic Triage)
Evaluates compact state (`artifacts.*`, `evidence.*`, `gate_<id>.stderr`, `git.diff_stat`) against `noul`, `choice`, or `score` questions and routes deterministically:

```yaml
- id: triage_failure
  kind: decision_gate
  title: System 1 Failure Triage
  provider: system1             # system1 | gemini_decision | jev
  allow_long_context: false     # true unlocks 262k context when supported
  state_from: ["gate_tests.stderr", "git.diff_stat"]
  questions:
    - id: root_cause
      kind: choice
      prompt: "Primary reason tests failed?"
      options:
        code_bug: "Compile error, domain bug, or broken test"
        spec_flaw: "Specification contradiction or missing formula"
        env_error: "Missing SDK or environment failure"
    - id: safe_auto_retry
      kind: noul
      prompt: "Can the coder safely fix this autonomously?"
  routes:
    - when: "root_cause == 'code_bug' && min_confidence >= 0.70 && safe_auto_retry >= 0.65"
      goto: continue_inner_loop(implement)
    - when: "root_cause == 'spec_flaw' && min_confidence >= 0.70"
      goto: continue_outer_loop(design_spec)
    - default: escalate_hitl
```

When a `decision_gate` selects one specific target stage among mutually exclusive branches, Workmesh automatically marks unchosen sibling target stages as `SKIPPED` so execution never falls through into the unchosen branch.

### 5. `review_loop`
Pairs an `author_role` and `reviewer_role` for adversarial critique over `target_artifact` (and optional `extra_artifact`), bounded by `max_loops` (`1..3`):

```yaml
- id: review_and_fix
  kind: review_loop
  title: Cross-Model Adversarial Review
  depends_on: [draft]
  max_loops: 2                              # strictly 1..3
  reviewer_role: reviewer
  author_role: author
  target_artifact: proposal
  reviewer_receives_raw_evidence: true
  trigger_loop_on_severities: [HALLUCINATION, MUST_FIX]
```

### 6. `loop_group`
Nests stages into bounded outer/inner fix loops (up to depth 2, each `max_loops <= 3`), ideal for Design -> Test -> Balance workflows (see [`playbooks/spec-driven-code-factory.yaml`](../playbooks/spec-driven-code-factory.yaml)).

### 7. `hitl_gate`
Pauses the room in `WAITING_HITL` and unlocks guarded side-effects only upon explicit human approval:

```yaml
- id: hitl_approval
  kind: hitl_gate
  title: Human Approval & Sync
  depends_on: [review_and_fix]
  auto_verify_diff_on_mention: true
  requires_explicit_approval_for: [local_merge] # e.g. crm_write_back, mezon_notify, mello_sync, github_sync
```

### 8. `supervisor` *(3-Tier Bounded Orchestrator)*
Runs a multi-turn Lead Orchestrator bounded cleanly in Go (`max_turns <= 10`, `max_delegations <= 20`, `max_parallel_workers <= 8`, destructive command block, `timeout_sec`) with three execution tiers working together:

- **`lead_harness` (`auto` | `native_go` | `cli`)**:
  - `native_go` (or `auto` when `@lead`'s profile is a ready `api` runner): runs `@lead` inside Workmesh's **Native Go Lead Harness** — a single in-memory streaming SSE tool loop over OpenAI-compatible (`/chat/completions`) or Anthropic (`/v1/messages`) APIs, preserving prompt cache and offering 5 native tools: `delegate`, `run_gate`, `read_evidence`, `read_file` (workspace/worktree sandboxed, max 250 lines / 16 KB, symlink & `..` traversal blocked), and `synthesize`. Falls back automatically (`attempt.fallback`) to the CLI turn loop if an API fails pre-tool or lacks credentials.
  - `cli`: invokes the CLI turn loop (`workmesh step delegate`, `workmesh step run-gate`, `workmesh step synthesize`) with automatic JSON action fallback for API-only runners.
- **`decision_router` (System 1 Fast-Path Routing)**: optional low-latency checkpoints (`gemini_decision` / `jev` / configured evaluator) supporting `intake_triage` (direct `@coder` execution for clear localized tasks), `post_step_route` (bounded `retry_coder`, `run_review`, `ready_synthesize`, or `wake_lead`), and one-shot `pre_hitl_audit` (creates a `DebateFinding` `RISK` if unverified claims fail evidence/git verification). Any queued **Live Steer** immediately bypasses System 1 fast paths and wakes `@lead`.

See [`playbooks/lead-team-supervisor.yaml`](../playbooks/lead-team-supervisor.yaml):

```yaml
- id: lead_orchestrate
  kind: supervisor
  title: Bounded Tech Lead Orchestration
  lead_role: lead
  lead_harness: native_go         # auto | native_go | cli
  allowed_workers: [architect, coder, reviewer]
  max_turns: 5
  max_delegations: 10
  max_parallel_workers: 3
  timeout_sec: 900
  produces_artifact: solution_report
  auto_hitl_on_synthesize: true
  decision_router:
    enabled: true
    provider: auto                # auto | system1 | gemini_decision | jev
    min_confidence: 0.85          # 0.5..1.0 (default 0.85)
    intake_triage: true
    post_step_route: true
    pre_hitl_audit: true
    allow_long_context: true
    fast_coder_role: coder        # optional explicit worker override
    reviewer_role: reviewer       # optional explicit reviewer override
```

---

## 3. Personas (`SOUL.md` & `MEMORY.md`) & Skills

- **`SOUL.md`**: Defines the role's persona, non-negotiable rules, formatting expectations, and critique mindset.
- **`MEMORY.md`**: Persistent role memory seeded per role. Successful attempts sync `.workmesh/MEMORY.md` updates back cleanly (`64 KB` cap).
- **`agents/<playbook_id>/SHARED.md`**: Optional playbook-wide static conventions and architecture constraints automatically seeded into v1 `@pm` Shared Context at the start of every room run (also editable via `workmesh_upsert_playbook(..., sharedContextMd=...)`).
- **Skills Scope**:
  - **Shared skills** (`skills/<slug>/SKILL.md`): reusable across playbooks.
  - **Role-local skills** (`agents/<playbook_id>/<role_id>/skills/<slug>/SKILL.md`): private instructions/checklists specific to one role.
  - **Host Skill Discovery**: `workmesh_list_skills(includeHost: true)` scans local harness directories (`~/.claude/skills`, `~/.gemini/config/skills`, `~/.agents/skills`, `~/.codex/skills`, plugins), and `workmesh_import_host_skill` safely imports any `SKILL.md` into Workmesh.

---

## 4. Validation Rules

Run `./workmesh validate` at any time (also enforced automatically on `workmesh serve` and every MCP `workmesh_upsert_playbook` call):
- Unique, path-safe Playbook & Role slugs.
- Every role `profile` exists in `configs/runtime-profiles.yaml` and every attached skill exists in `skills/` or role-local `skills/`.
- Acyclic `depends_on` graph across stages.
- `max_loops` on `review_loop` and `loop_group` strictly within `1..3`.
- `supervisor` bounds enforced cleanly: `max_turns` (`1..10`), `max_delegations` (`1..20`), `max_parallel_workers` (`1..8`), non-empty `lead_role` & `allowed_workers[]` (excluding `lead_role`), `lead_harness` (`auto | native_go | cli`), `decision_router.min_confidence` (`0.5..1.0`), and valid `fast_coder_role`/`reviewer_role` distinct from `lead_role`.
- Destructive shell commands (e.g. `git push --force`, `rm -rf /`) blocked in both `command_gate` and `supervisor` `workmesh step run-gate`.
