---
name: workmesh-brainstorm
description: Interactive Workmesh Playbook interview & brainstorming skill (/grill-me style). Use when the user wants to design a new Workmesh Playbook, debate multi-agent roles/DAG topologies, pick runners & models, import or craft skills, and deploy validated YAML + SOUL.md/MEMORY.md via Workmesh MCP.
---
# Workmesh Playbook Grill-Me & Brainstorm Protocol

Follow these 4 phases in strict order whenever designing or heavily refactoring a Workmesh Playbook.

## Phase 0: Live Discovery First (Before Asking Questions)

Never ask the user something Workmesh or the workspace already knows. Before your first question:
1. Call `workmesh_list_runners` to inspect **`readyRunners`** (the ONLY runners both installed AND authenticated/configured on this machine), `detectedHostCLIs`, `notReadyRunners`, and live `agyModels`. **Never assign unauthenticated CLIs (`ready: false`) unless the user explicitly requests setting them up.**
2. Call `workmesh_list_skills` (with `includeHost: true`) to see Workmesh shared skills and auto-discovered host machine skills.
3. Call `workmesh_list_playbooks` and read resource `workmesh://schema/playbook` to see existing workflows and exact YAML constraints.
4. If the user named a local repository, doc, CRM deal, or board, read only the key entry files (`README`, directory layout, `package.json`/`go.mod`/`*.sln`) to ground your questions in real artifacts.

## Phase 1: Grill-Me Interview (1 Question at a Time)

Walk down open design branches **one focused question per turn**. Whenever multiple-choice fits, call `ask_question` with the best choice first prefixed by `(Recommended)`. Always allow freeform overrides.

Cover these 6 decision branches (skip any branch already decided by the user's request or existing code):
1. **Outcome, Workspace & Batch Mode:**
   - What concrete output(s) end this Playbook (`proposal`, `enriched_cv`, verified PR/code, research report)?
   - `workspace_mode`: `scratch_ro` (analysis/docs/proposals) vs `git_worktree` (editing/building/testing a codebase), and single Room vs `batch` (`sequential_children` over issues/items).
2. **Evidence & Intake Source:**
   - Where do raw facts enter (`manual` prompt/files, `crm_deal`, `local_repo`, `github_issue`/`github_pr`), and which claims need strict `[ev:...]` citation discipline?
3. **Agent Roles & Cross-Model Adversarial Pairing:**
   - Which distinct roles are needed (Author, Researcher, Architect, Reviewer/Auditor), and which **different model families/harnesses from `readyRunners` + `agyModels`** should challenge each other (e.g., `agy` drafting with Gemini 4 vs `omp` or `agy` Claude 5.5 adversarial reviewing; `muse` coding + `omp` balance/sim QA)?
   - Only pick runners with `ready: true` in `workmesh_list_runners`, using 1 clean runner per harness and per-role `model` overrides where needed.
4. **Skills Strategy (Reuse Host Skills First):**
   - Suggest relevant host skills already discovered in Phase 0 (e.g., `docx`, `pdf`, `presales-estimate`, `mello`, `seo-*`, `deep-research`, `omarchy`) plus Workmesh built-ins (`citation-discipline`, `adversarial-reviewer`, `openspec-tdd-worker`) and whether any new custom skill should be authored.
5. **Gates, Loops & Cost Control:**
   - Deterministic `command_gate` (0-token shell checks like tests/linters/validators) before expensive AI passes.
   - System 1 `decision_gate` (`provider: system1` for fast cheap routing when tests fail or risk spikes).
   - `review_loop` / `loop_group` (`max_loops` strictly `1..3`) vs final `hitl_gate` approval points (`auto_verify_diff_on_mention`, `requires_explicit_approval_for`).
6. **Per-Role Persona Guardrails (`SOUL.md` & `MEMORY.md`):**
   - Confirm non-negotiable rules, formatting tone, and anti-hallucination constraints for each role's `SOUL.md`.

> **Autonomous Bypass Rule:** If the user explicitly tells you to decide on your own (*"tự chốt đi"*, *"mày chọn luôn"*), stop interviewing, choose pragmatic defaults, and record every choice under a concise **Decision Log** before Phase 2.

## Phase 2: 2-Option Architecture Brainstorm (Sign-Off Before Writing)

Present **2 concrete architectures** tailored to the user's answers:
- **Option A — Lean & Fast:** Minimum stages/roles, lower latency & cost, single review/gate pass.
- **Option B — Thorough & Adversarial:** Parallel specialization + cross-model `review_loop` + deterministic `command_gate` / System 1 `decision_gate` + HITL checkpoint.

Include for the `(Recommended)` option:
1. A compact Mermaid DAG (`flowchart LR`) showing stages, parallel branches, gates, and loop edges.
2. A role-by-role table: `@mention` | Runner (`profile`) | Model Override | Attached Skills | Output Artifacts.
3. Exact skills to import from host or create new.

Ask the user to confirm Option A / B (or tweak) before writing to Workmesh.

## Phase 3: Deploy & Hot-Reload via Workmesh MCP

Once approved, execute deployment **exclusively through Workmesh MCP tools** (never hand-edit YAML files directly when MCP is available so validation & live hot-reload stay atomic):
1. Import chosen host skills via `workmesh_import_host_skill(slug, scope="shared")` (or `scope="role"` for role-specific rules).
2. Create any new custom skills via `workmesh_upsert_skill(slug, content, ...)`.
3. Deploy the validated Playbook YAML + rich, concrete `personas` (`SOUL.md` and starter `MEMORY.md` for every role — never leave empty placeholders!) via `workmesh_upsert_playbook`.
4. Confirm `"reloaded": true` from the MCP response.
5. Summarize the deployed Playbook (`id`, roles, runner/model bindings, skills, stage count) and offer to create and launch a first test War-Room via `workmesh_create_room`.
