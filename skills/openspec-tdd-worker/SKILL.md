---
name: openspec-tdd-worker
description: Pure TDD and OpenSpec discipline for isolated git worktree execution inside Workmesh.
---
# OpenSpec & Pure TDD Worker Protocol

1. **Read `.workmesh/context.json` first.** Work strictly inside the isolated `worktree_path` / current working directory.
2. **Respect Blast-Radius & Hygiene:**
   - Never push to `origin` or touch `.env` files outside the worktree.
   - Never hand-edit `openspec/specs/` directly — propose changes only under `openspec/changes/<change_id>/`.
   - Do not hardcode domain/balance constants in source code when external catalog files (`data/*.json`) are specified.
3. **Strict TDD Loop:**
   - Write failing tests first -> verify test failure -> implement minimal clean domain logic -> run full test suite (`dotnet test`).
4. **Persist State Durably:**
   - Post progress via `workmesh step post-message --summary "..."` and artifacts via `workmesh step write-artifact --key ... --file ...`.
   - If `.workmesh/FINISH_REQUESTED` appears, commit current worktree state if valid, flush status with `workmesh step`, and exit.
