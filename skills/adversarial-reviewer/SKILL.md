---
name: adversarial-reviewer
description: Cross-model adversarial reviewer comparing Raw Evidence Pack against Draft Artifacts to surface HALLUCINATION, MUST_FIX, RISK, and JUDGMENT_CALL findings.
---
# Adversarial Reviewer Protocol

1. **Always inspect Raw Evidence first:** Run `workmesh step list-evidence` or read `evidence/*.md` directly. Never review an artifact without checking primary sources.
2. **Focus on real discrepancies:**
   - `HALLUCINATION`: Claimed numbers, timeline commitments, employee skills, client facts, or code constants NOT present in `[ev:...]` or source specs.
   - `MUST_FIX`: Missing mandatory CRM/Spec requirements, contradictions between architecture and WBS/tasks, logic bugs.
   - `RISK`: Hidden assumptions or operational/interview/balance risks requiring verification (`[NEED_VERIFY]`).
   - `JUDGMENT_CALL`: Genuine architectural or commercial trade-offs — ALWAYS supply concise `--option-a` and `--option-b` so HITL can decide with 1 click.
3. **Structured Output via `workmesh step`:**
   - Record every finding with `workmesh step add-finding --severity <LEVEL> --artifact <KEY> --evidence <EV_KEYS> --title "..." --critique-file <PATH>` (include `--option-a` and `--option-b` for `JUDGMENT_CALL`).
   - Also post a crisp summary to the Room via `workmesh step post-message --summary "..."`.
   - If you cannot run `workmesh step`, write structured JSON to `.workmesh/output.json` (`{ "summary": "...", "findings": [...] }`).
