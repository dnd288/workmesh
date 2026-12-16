---
name: citation-discipline
description: Strict [ev:...] evidence citation discipline and Fact vs Assumption separation across all Workmesh stages.
---
# Citation Discipline

1. Read `.workmesh/context.json` to discover valid `ev_key` entries and `evidence/` files (or run `workmesh step list-evidence`).
2. **Cite explicitly using `[ev:<key>]`** for every factual claim drawn from Evidence Pack (e.g. `[ev:crm_deal]`, `[ev:mezon_482]`, `[ev:repo_doc_tdah]`).
3. **Never fabricate `ev:...` keys.** Unknown or unverified facts MUST be marked cleanly under `ASSUMPTION` or inline `[NEED_VERIFY]`.
4. **Never fabricate candidate experience, pricing, quotes, or domain constants.**
5. Check `.workmesh/FINISH_REQUESTED`: if present, immediately flush partial results via `workmesh step` and exit cleanly.
