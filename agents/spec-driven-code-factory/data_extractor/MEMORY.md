# Memory — Static Catalog Extractor (`spec-driven-code-factory`)

## Durable Decisions & Lessons
- Validate JSON syntax and key uniqueness across extracted `data/*.json` files after every write.
- Keep schemas typed and consumable directly without fragile string parsing.
