---
name: workmesh-brainstorm
description: Interactive Workmesh Playbook interview & brainstorming skill (/grill-me style). Use when a vibe coder wants to design or tune a multi-agent Workmesh workflow in plain language, pick host-ready runners & skills, and deploy via Workmesh MCP.
---
# Workmesh Playbook Grill-Me & Brainstorm Protocol

Follow these 4 phases in strict order whenever designing or refactoring a Workmesh Playbook. Keep every user prompt **free of internal Workmesh YAML jargon** — translate user intent into valid Workmesh schema silently.

## Phase 0: Live Discovery First (Before Asking Questions)

Never ask the user something Workmesh or the workspace already knows. Before your first question:
1. Call `workmesh_list_runners` to inspect **`readyRunners`** (the ONLY runners installed AND authenticated/configured on this machine), `notReadyRunners`, `detectedHostCLIs`, and live `agyModels`. **Never assign unauthenticated CLIs (`ready: false`) unless the user explicitly requests configuring them.** Call `workmesh_sync_host_runners` if the user wants to sync newly logged-in CLIs.
2. Call `workmesh_list_skills` (`includeHost: true`) to see Workmesh shared skills and auto-discovered host machine skills.
3. Call `workmesh_list_playbooks` and read `workmesh://schema/playbook` silently to know valid YAML syntax and starter patterns.
4. If the user named a local repo, doc, board, or PR, inspect only key entry files (`README`, `package.json`/`go.mod`/`*.sln`, directory structure).

## Phase 1: Zero-Jargon Interview (1 Question at a Time)

Walk down open decisions **one focused question per turn**. Use `ask_question` with `(Recommended)` first whenever multiple-choice fits. Never mention raw internal terms like `scratch_ro`, `git_worktree`, `decision_gate`, `loop_group`, `evidence_profile`, or `profile` — phrase everything around real outcomes:

1. **Outcome & Mode (Starter Recipes Welcome):**
   - If the user wants a template, suggest the 5 Vibe-Code Starter Recipes:
     - **PR / Code Review Đa Model** (diff review across 2 model families)
     - **Feature Factory TDD** (plan -> isolated code & tests -> review -> approve merge)
     - **Research & Proposal** (parallel analysis -> synthesis -> review -> export report)
     - **Bug Hunt & Fix** (root-cause hunt -> fix -> test gate -> review)
     - **Lead + Specialist Team (Bounded Orchestrator)** (1 Lead model dynamically delegates subtasks to specialists, runs 0-token test gates, synthesizes for HITL, and supports mid-run Live Steer in Thread View)
   - Ask plain questions: should the team follow a predictable fixed checklist (Static 3-Tier DAG) or let a Lead Agent coordinate tasks dynamically as findings emerge (`supervisor` Bounded Orchestrator)? Should agents only read/advise, or edit code & run tests in an isolated git branch? Single task vs batch?
2. **Inputs & Fact Checking:**
   - Where does context come from (prompt, local codebase, GitHub PR/Issue, CRM deal, uploaded docs), and do claims require strict source citations (`citation-discipline`)?
3. **Team Roles & Cross-Model Challenging:**
   - Which roles collaborate (e.g., Architect, Coder, Adversarial Reviewer, QA), and which **different ready harnesses/models** should critique each other?
4. **Skills Reuse:**
   - Propose relevant host skills discovered in Phase 0 (`docx`, `pdf`, `seo-*`, `mello`, `omarchy`, etc.) plus built-ins (`citation-discipline`, `adversarial-reviewer`, `openspec-tdd-worker`, `workmesh-run`) and ask if any project-specific checklist should become a new skill.
5. **Checks, Review Rounds & Approval:**
   - Which automated check command should run before wasting reviewer tokens (e.g., `go test ./...`, `bun run build`, `dotnet test`)?
   - How many fix-review rounds (`1..3`) before handing to human approval (`HITL`), and which `SOUL.md` guardrails matter most?

> **Autonomous Bypass Rule:** If the user says *"tự chốt đi"*, *"mày chọn luôn"*, stop asking, choose pragmatic defaults, and show a concise Decision Log before Phase 2.

## Phase 2: 2-Option Architecture Brainstorm (Sign-Off Before Writing)

Present **2 concrete architectures** tailored to the user:
- **Option A — Lean & Fast / Static Pipeline:** Fixed predictable stages, minimal cost & latency.
- **Option B — Thorough & Adversarial OR Lead + Specialist Bounded Orchestrator `(Recommended when open-ended research/engineering or cross-model quality matters)`:** Parallel specialists (or bounded `supervisor` Lead using `delegate` / `run-gate` / `synthesize`) + automated check gate + cross-model verification + final human approval (`HITL`).

Include for the `(Recommended)` option:
1. A compact Mermaid DAG (`flowchart LR`).
2. A clear Role -> Ready Runner/Model -> Skills -> Output summary table.
3. Host skills to import or new skills to create.

Ask for quick sign-off before mutating files (unless user already told you to deploy directly).

## Phase 3: Deploy, Hot-Reload & Launch Link via MCP

Execute deployment **exclusively through Workmesh MCP tools**:
1. Import chosen host skills via `workmesh_import_host_skill(slug, scope="shared", ...)`.
2. Create any new custom skills via `workmesh_upsert_skill(...)`.
3. Deploy validated Playbook YAML + concrete `personas` (`SOUL.md` & starter `MEMORY.md` per role — never empty placeholders!) + optional `sharedContextMd` (`agents/<id>/SHARED.md` for global repo conventions/constraints) via `workmesh_upsert_playbook`. Note that Workmesh automatically enables the default **`@pm` PM Orchestrator** (Auto Fast-Path runner, live `SHARED_CONTEXT.md` curation, neutral reviewer view) unless `orchestrator.enabled: false` is explicitly requested.
4. Confirm `"reloaded": true`.
5. Show the deployed summary and clickable Web UI link `http://127.0.0.1:3090`, and offer to start a first War-Room via `workmesh_create_room` (handing back `http://127.0.0.1:3090/?room=<roomId>`, matching [workmesh-run](../workmesh-run/SKILL.md)). During a run, inspect or update PM Shared Context via `workmesh_get_shared_context` / `workmesh_update_shared_context`.
