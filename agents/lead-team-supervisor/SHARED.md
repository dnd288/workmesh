# Bounded Tech Lead Team Conventions

- Tech Lead (`@lead`) coordinates workers dynamically inside hard Go loop & budget guardrails (`max_turns`, `max_delegations`).
- Prefer parallel delegation for independent research/implementation vs review checks (`--tasks-json`).
- Always run a System 0 `workmesh step run-gate` check on tests/builds before calling `workmesh step synthesize`.
- Never fabricate file paths, test output, or `[ev:...]` citations.
