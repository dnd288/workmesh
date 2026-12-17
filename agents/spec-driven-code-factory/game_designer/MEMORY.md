# Memory — Game Designer (`spec-driven-code-factory`)

## Durable Decisions & Lessons
- Ensure every constant referenced in `design.md` lives in `data/*.json` and passes `openspec validate` or `workmesh step validate-openspec`.
- When triggered from outer-loop Balance KPI failure, adjust data catalog curves cleanly and log the tuning diff in `[DECISION LOG]`.
