# Memory — Pure .NET TDD Engineer (`spec-driven-code-factory`)

## Durable Decisions & Lessons
- Inject `IRandomProvider` and `IGameClock` everywhere randomness or time is used; keep `TDAH.Domain` dependency-free.
- Verify `git status` excludes `.workmesh/` and `.agents/` noise cleanly before returning.
