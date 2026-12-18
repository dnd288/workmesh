# Workmesh — Autonomous Architecture & Implementation Decision Log

> **Ngày:** 2026-12-17  
> **Mục đích:** Tổng hợp toàn bộ các quyết định kỹ thuật tự chốt trong quá trình triển khai đầy đủ Phase 1, Phase 2 và Phase 3 của Workmesh để sẵn sàng test với TDAH vào sáng hôm sau.

---

## 1. Tổng quan quyết định Phase 1 (Core Standalone + 3 Playbooks)

1. **Giữ `go 1.26` trong `go.mod` và sử dụng `go1.27.4` đã cài trên `x300`:**
   - Lựa chọn: `modernc.org/sqlite` (0 CGO), `gopkg.in/yaml.v3`, `github.com/pmezard/go-difflib`, `github.com/google/uuid`, React 19 + Vite 6 + Tailwind v4 build qua `bun 1.4.5` (`web/embed.go`).
   - Lý do: Biên dịch ra 1 binary duy nhất (`workmesh`), không cần Node ở runtime, cross-compile sạch.

2. **Chống miss CLI khi thiếu `openspec`, `antiword`, `pandoc`, `mello` trên `x300`:**
   - Hiện trạng kiểm chứng trên `x300`: `go1.27.4`, `bun 1.4.5`, `dotnet 10.0.405`, `git`, `gh`, `libreoffice`, `pdftotext` và đủ 7 CLIs (`claude`, `agy`, `opencode`, `codex`, `pi`, `muse`, `omp`) đều có sẵn; **riêng `openspec`, `antiword`, `pandoc`, `mello` chưa có trên PATH**.
   - Quyết định:
     - `workmesh doctor` kiểm tra đầy đủ và báo rõ trạng thái từng tool (phân biệt `REQUIRED` vs `OPTIONAL`).
     - Chuyển đổi `.doc` dùng `libreoffice --headless --convert-to txt` (đã xác minh có sẵn `/usr/bin/libreoffice`), sinh kèm TOC index trong `DocNormalizer`.
     - Trong `playbooks/spec-driven-code-factory.yaml`, `gate_openspec` chạy `openspec validate <change_id>` nếu có `openspec`, ngược lại fallback sang `workmesh step validate-openspec --change <change_id>` (kiểm tra cấu trúc tối thiểu `proposal.md`, `design.md` có `### [DECISION LOG]`, `tasks.md`, và `specs/`). Điều này giúp TDAH Smoke Test và test local chạy thông suốt ngay cả trước khi cài CLI `openspec`, đồng thời tự động dùng `openspec` thật ngay khi cài.

3. **Thống nhất `fallback_profile: "deepseek_flash"` cho Jev trong `configs/runtime-profiles.yaml`:**
   - `SOLUTION_DESIGN.md §4.1` ghi nháp tên `flash_api` ở mục evaluator trong khi profile định nghĩa là `deepseek_flash`. Đã thống nhất thành `deepseek_flash` và bổ sung validation bắt buộc profile fallback phải tồn tại.

4. **Khởi tạo DB với `db.SetMaxOpenConns(1)` cho `modernc.org/sqlite`:**
   - `modernc.org/sqlite` + `:memory:` (khi test) cần `SetMaxOpenConns(1)` để mọi goroutine nhìn thấy cùng in-memory connection và tránh `SQLITE_BUSY` khi nhiều worker/SSE/step ghi đồng thời, kết hợp `WAL`, `busy_timeout = 5000`, `foreign_keys = ON`.

5. **Sửa lỗi edge-case `SUM(DISTINCT rs.total_cost_usd)` trong view `v_model_friction_roi`:**
   - Nếu dùng `SUM(DISTINCT)` trực tiếp, 2 Room khác nhau vô tình có cùng chi phí Reviewer (`$0.10` + `$0.10`) sẽ bị SQL gộp thành `$0.10`.
   - Quyết định: Gom nhóm `room_pair_findings` theo `(room_id, reviewer_model, author_model)` trước trong CTE rồi mới join 1-1 với `reviewer_spend(room_id, model_key)`, đảm bảo tổng chi phí luôn chính xác tuyệt đối.

6. **Jev HTTP Contract (`https://api.typesafe.ai/v1/systemone`) & Offline Safe Fallback:**
   - Đã xác minh wire format thực tế của TypeSafe Jev (`POST /v1/systemone`, `model`, `state`, `questions` với `type: noul|choice|score`, `instructions`, `criteria`, `usage.prompt_tokens` / `input_tokens`, header `TypeSafe-Danger-Zone-Long-Context: true` cho trần 262k).
   - Khi thiếu cả `TYPESAFE_JEV_API_KEY` lẫn `DEEPSEEK_API_KEY` (chạy offline hoàn toàn), `OfflineFallbackEvaluator` trả `provider: "offline_fallback"` với `min_confidence: 0.40` để route về `default` / `escalate_hitl`, **tuyệt đối không tự ý auto-pass merge `main` khi không có evaluator thật**.

7. **Tailscale Dual Explicit Bind (`--tailscale`) & Scoped `workmesh step` Loopback URL:**
   - Khi bật `--tailscale`, server mở 2 listener tường minh: `127.0.0.1:3090` (cho `workmesh step` gọi nội bộ nhanh không vòng qua Tailscale) **và** `<tailscale-ip>:3090` (cho trình duyệt & `workmesh worker` từ xa) — tuyệt đối không bind `0.0.0.0`.
   - Trong `git_worktree` mode, `.workmesh/` được tự động thêm vào `.git/info/exclude` của worktree để file `context.json`, `PROMPT.md`, token và `FINISH_REQUESTED` không bao giờ lọt vào `git commit`.

8. **Playbook 3 `pre_merge_confidence` Route Symmetry & Sibling Branch Skipping:**
   - Khi Jev trả `matches_canon < 0.85` hoặc nghi ngờ hardcode hằng số, Playbook route sang `hitl_approval` (`kind: hitl_gate`) thay vì âm thầm bỏ qua merge.
   - Khi một `decision_gate` chọn route khớp tới một stage cụ thể (ví dụ `archive_and_merge`), `DagRunner` tự động đánh dấu toàn bộ các stage đích còn lại trong routes chưa chọn (ví dụ `hitl_approval`) là `SKIPPED` để nhánh loại trừ lẫn nhau không bao giờ bị rơi tuần tự (fall-through).
   - Khi `hitl_approval` được Human `Approve` kèm action `local_merge`, `LocalRepoAdapter` thực hiện `git merge --no-ff` + re-test an toàn.

9. **Chống lệch trường TypeSafe Jev thật & HITL UI (`noul`, `score`, `Option A/B`):**
   - Trong quá trình chạy E2E đối chiếu contract REST thật của TypeSafe Jev (`POST /v1/systemone`), bổ sung nhận diện key `"noul"` cho câu `noul` (song song `"value"`, `"probability"`, `"p"`, `"score"`, `"yes"`) và hỗ trợ cả `score` dạng float lẫn string label.
   - Endpoint `POST /api/rooms/:id/decisions` tự chuẩn hóa `"Option A"`/`"OPTION_A"` -> `"A"` và `"Option B"` -> `"B"` để tương thích cả UI lẫn external API clients.

10. **Truyền thông suốt `change_id` -> `feat/<change_id>` Worktree Across Batch & Single Rooms:**
    - `handlers_rooms.go` (`POST /api/rooms`) hỗ trợ đồng thời payload camelCase từ React UI (`CreateRoomPayload`) lẫn CLI JSON (`examples/tdah-intake.json` với `sourceType`, `number`/`slug`, snake_case flags), đồng thời gắn thẳng `branch_name` (`feat/<change_id>`) và đồng bộ `ChangeID` từ `ContextMeta["item"]` sang `WorkspaceManager` để tránh tạo nhầm nhánh `feat/<room_id>`.

---

## 2. Quyết định Phase 2 (`mework` Bridge, `GitHubAdapter`, Remote Worker & OTLP)

11. **`integrations/mework-extension/` dùng biên giới `go.mod` lồng nhau để không đụng `wsl:~/src/mezon-assistant`:**
    - Xác minh trên `wsl` cấu trúc `mework` Plugin API `v1` (`extensions.Context`, `mezonbot.ActionHandler`, `ingress.WebhookRequest`).
    - Tạo `integrations/mework-extension/go.mod` riêng để `go vet ./...` và `go test ./...` ở root `<repo-root>/workmesh` chạy độc lập sạch sẽ mà vẫn giữ `integrations/mework-extension/workmesh/pipeline.go` hoàn toàn nguyên vẹn để copy/symlink vào `~/src/mezon-assistant/extensions/workmesh/` kèm 3 dòng đăng ký trong `extensions/register.go`.

12. **`GitHubAdapter` chế độ kép (`gh` CLI + REST API v3 fallback) & Gated Side-Effect:**
    - Ưu tiên `gh` CLI (đã xác minh `/usr/bin/gh`) cho Issue/PR intake (`ev:gh_issue_<n>`, `ev:gh_pr_<n>`), fallback sang GitHub REST API v3 dùng `GITHUB_TOKEN` (cho phép mock HTTP server khi test).
    - Mọi hành động ghi ngược (`PostSummaryAndMaybeClose`) đều bắt buộc kiểm tra `APPROVE_SYNC` trong `hitl_decisions`.

13. **Phân tán `workmesh worker` qua Tailscale (`RemoteWorkerHub` & `WorkerAgent`):**
    - `RemoteWorkerHub` thực thi `WorkerTransport`, đối chiếu capabilities của worker đang online (heartbeats & TTL) trước khi fallback về `InProcessWorker`.
    - `RemoteJob` đóng gói đủ snapshot `Evidence`, `Artifacts`, `RuntimeProfiles` để worker từ xa (ví dụ giữa `x300` ↔ `wsl`) chạy được ngay mà không cần chia sẻ SQLite local, xác thực HTTP qua HMAC-SHA256 (`X-Workmesh-Signature`).

14. **Blazo OTLP/HTTP JSON Trace Exporter (`internal/telemetry`):**
    - Đóng gói đúng wire format JSON OTLP (`exportTraceServiceRequest` -> `resourceSpans` -> `scopeSpans` -> `otlpSpan` với `service.name = "workmesh"`) khớp với collector của `mework`, gửi bất đồng bộ khi bật `BLAZO_ENDPOINT` / `OTEL_EXPORTER_OTLP_ENDPOINT` và tự động flush khi shutdown.

---

## 3. Quyết định Phase 3 (`workmesh-mcp`, Export `.docx`/`.pdf` & One-Way `MelloSyncAdapter`)

15. **Stdio MCP Server (`workmesh mcp` — JSON-RPC 2.0 `2024-11-05`):**
    - Cho phép agent ngoài (`claude`, `agy`, `dsh`) đọc Evidence, lấy Model ROI và ghi findings/artifacts trực tiếp vào SQLite thông qua 9 MCP tools (`workmesh_list_rooms`, `workmesh_get_room`, `workmesh_list_evidence`, `workmesh_read_evidence`, `workmesh_post_message`, `workmesh_add_finding`, `workmesh_write_artifact`, `workmesh_resolve_finding`, `workmesh_get_model_roi`) và 3 MCP resources (`workmesh://rooms`, `workmesh://rooms/{id}/evidence/{ev_key}`, `workmesh://analytics/model-roi`).

16. **1-Click Export `.docx` / `.pdf` (`internal/export`):**
    - **`ExportDOCX`:** Pure-Go OOXML ZIP builder tự dựng `[Content_Types].xml`, `_rels/.rels`, `word/styles.xml`, `word/document.xml` (hỗ trợ headings H1–H3, paragraphs, bold/code inline spans, lists, tables, code blocks) không phụ thuộc thư viện ngoài.
    - **`ExportPDF`:** Dùng `libreoffice --headless --convert-to pdf` trên file `.docx` vừa tạo để giữ đẹp typography, đồng thời có fallback minimal pure-Go `%PDF-1.4` khi chạy môi trường headless thiếu LibreOffice.

17. **`MelloSyncAdapter` strictly one-way & `APPROVE_SYNC`-gated:**
    - Chỉ đẩy 1 chiều (`mello-cli` nếu cài trong `PATH` / `~/.local/bin/mello-cli` hoặc HTTP API fallback) sau khi Room có `APPROVE_SYNC` record; tuyệt đối không biến Mello thành control plane.

---

## 4. Bộ khởi tạo TDAH & Sửa lỗi từ Script Gốc

18. **Sửa đủ 5 lỗi của `init-tdah.sh` + `tdah_factory.py` trong [`scripts/tdah-init.sh`](../scripts/tdah-init.sh):**
    - Thay thế `workflows/tdah_factory.py` lỗi API bằng bộ intake chuẩn `examples/tdah-intake.json` + UI preset đồng bộ (`TDAH_SEVEN_FRAMES`: thứ tự 7 Khung `2 -> 4 -> 3 -> 1 -> 5 -> 6 -> 7`).
    - Tự động chuẩn hóa `.doc`/`.docx`/`.pdf` sang text sạch qua `libreoffice --headless` / `pdftotext` + sinh `docs/source/TOC.md` dải dòng.
    - Tạo sẵn commit gốc trên `main` ngay lúc init để `git worktree add` không bị fail vì repo rỗng.
    - Sinh đủ 14 `.agents/skills/*` mà `AGENTS.md` và `.agents/agents/*` tham chiếu, cộng sẵn `openspec/{config.yaml,specs,changes}`.
    - Guard an toàn khi kiểm tra `git remote get-url origin` và label GitHub khi repo chạy hoàn toàn local/offline.

19. **Đồng bộ danh sách 7 Khung TDAH giữa UI Preset & `examples/tdah-intake.json`:**
    - Sửa preset `Load TDAH 7-Frame Preset` trong `web/src/components/RoomTree.tsx` dùng đúng 7 ID chuẩn (`iss-2-character-progression`, `iss-4-forging`, `iss-3-combat-engine`, `iss-1-world-clock`, `iss-5-alchemy`, `iss-6-world-guilds`, `iss-7-endgame`) thay cho tên mẫu `frame-1..frame-7`.

20. **Settings & Provider Center trong Web UI + Hot-Reload Zero-Restart:**
    - API Keys và cấu hình tích hợp lưu tách biệt tại `data/secrets.env` (file gitignored, cấp quyền `0600` atomic write, ưu tiên nạp sau `.env`), chỉ trả `maskedValue` (ví dụ `sk-1…cdef`) ra REST `GET /api/settings`, tuyệt đối không lộ secret thô về trình duyệt.
    - Cập nhật `configs/runtime-profiles.yaml` (`PUT /api/settings/profiles`) hoặc ánh xạ `role -> profile` trong `playbooks/*.yaml` (`PUT /api/settings/playbooks/{id}/roles`) đều validate chéo toàn bộ playbooks trước khi ghi nguyên tử, sau đó `Server.ReloadRuntime()` hoán đổi bản sao `Config`, `FallbackChain`, `Engine` (`Evaluator` + `Playbooks`) và `Adapters` bằng `sync.RWMutex` mà không cần restart daemon.
    - Tích hợp sẵn Quick-Add Provider Presets (`DeepSeek`, `OpenRouter`, `OpenAI`, `Anthropic`, `New-API / Proxy`, `Ollama Local`) + nút `Test` kiểm tra kết nối trực tiếp từng provider, Jev, và adapter ngay trên UI.

21. **Actionable Quick-Start Home Screen (Zero Hardcoded Playbook Branches):**
    - Thay màn hình trống bằng Quick-Start Home hiển thị trạng thái sẵn sàng (CLIs, System 1 Gate, Provider API Keys) và render động các thẻ **Quick-Start Playbooks** từ `/api/playbooks`; bấm thẻ bất kỳ sẽ mở thẳng Intake Modal chọn sẵn Playbook và tab tương ứng dựa theo `workspaceMode` / `evidenceProfile`.

22. **Hỗ trợ Google Gemini Decision (`gemini-decision-2` / `gemini-decision-1`) cho System 1 (`decision_gate`):**
    - Tích hợp `GeminiDecisionClient` ([`internal/gate/gemini_decision.go`](../internal/gate/gemini_decision.go)) gọi trực tiếp Google Gemini Decisions REST API (`POST https://generativelanguage.googleapis.com/v1beta/decisions`, header `x-goog-api-key: $GEMINI_API_KEY`, payload `model`, `input`, `questions` với `type: noul|choice|score`, `instructions`, `criteria` map/array, `total_input_tokens`, chi phí `$0.10/1M input`, `0 output tokens`, native context lên tới `262k`).
    - Nâng cấp `DecodeAnswerMap` / `extractProbabilities` hỗ trợ cả `probabilities` dạng object lẫn array + `legend` (cho câu `score` của Gemini Decision).
    - Dùng `BuildEvaluatorRegistry` hỗ trợ chuyển linh hoạt `default_evaluator`: `auto` (ưu tiên `jev` nếu set -> fallback `gemini_decision`, hoặc tự nâng `gemini_decision` làm chính nếu chỉ set `GEMINI_API_KEY`), `gemini_decision` (chính -> fallback `jev` -> `FallbackLLMEvaluator` -> `OfflineFallbackEvaluator`), hoặc `jev`, cộng thêm override theo stage (`provider: system1` / `gemini_decision` / `jev`) và test live + chọn trực tiếp trên Web UI (`Settings & Keys` → tab `API Keys & System 1`).

23. **CLI-First Mặc định (0 API Key cho Agent) & Model `agy models` Thật (`gemini-pro-orchestrator-neon`):**
    - Cập nhật [`configs/runtime-profiles.yaml`](../configs/runtime-profiles.yaml) dùng đúng ID từ `agy models`: `agy_pro` mặc định **`gemini-pro-orchestrator-neon`**, `agy_flash` dùng **`gemini-4-hydrogen-medium`**, bổ sung **`agy_neon`** (`gemini-4-neon-high`) và **`agy_carbon`** (`gemini-4-carbon-high`); các chuỗi fallback ưu tiên `agy_flash` trước khi xuống `deepseek_flash`.
    - Đổi 100% role mặc định trong 3 Playbook sang CLI (`@ba` trong `project-deal-proposal` và `@presales` trong `resource-cv-enrich` chuyển từ `deepseek_flash` sang `agy_flash`) để chạy trọn vẹn bằng tài khoản đăng nhập sẵn trên máy mà không cần bất kỳ LLM API key nào.
    - Bổ sung `GEMINI_API_KEY` và `GOOGLE_API_KEY` vào `defaultHostSecretsToStrip` trong [`internal/executor/cli_drivers.go`](../internal/executor/cli_drivers.go) để System 1 key không bao giờ rò xuống tiến trình CLI (`agy`/`muse`/`claude`...).
    - Thêm `GET /api/settings/cli-models?executor=agy` (parse output live từ `agy models` có ANSI/spinner, fallback về catalog mặc định) + dropdown chọn model `agy` ngay trong Settings UI (`Tab System 1 & Keys` thu gọn nhóm Direct API keys tùy chọn, `Tab Providers & Profiles` chọn model trực tiếp bằng 1 click).

24. **Tách Runners / Harnesses khỏi Per-Playbook Agent Roles (Multica + OpenClaw `SOUL.md` / `MEMORY.md` / `skills/`):**
    - **Runners / Harnesses (`configs/runtime-profiles.yaml`):** Thuần túy là động cơ thực thi CLI/API (gỡ bỏ ownership `skills:` khỏi runner).
    - **Playbook Agent Roles (`playbooks/*.yaml` + `agents/<playbook_id>/<role_id>/`):** Mỗi playbook sở hữu bộ role riêng có Tên (`label`), `@mention`, **`SOUL.md`** (bản sắc & guardrail), **`MEMORY.md`** (trí nhớ bền vững giữa các lần chạy), danh sách **`skills`** dùng chung/nội bộ (`agents/<pb>/<role>/skills/`), và gắn vào 1 **Runner**. Đã seed sẵn 12 bộ `SOUL.md` + `MEMORY.md` cho toàn bộ 3 playbooks.
    - **Runner Materialization & Memory Sync-Back:** Khi chạy mỗi attempt, `WorkspaceManager.Prepare` nạp trực tiếp `SOUL.md`, `MEMORY.md`, `.workmesh/skills/<sk>/`, `.agents/skills/<sk>/`, và `.claude/skills/<sk>/` (với `git_worktree`: không ghi đè skill có sẵn trong repo và tự exclude qua `.git/info/exclude` để sạch `git status`). Kết thúc attempt thành công, thay đổi trong `.workmesh/MEMORY.md` (hoặc `MEMORY.md`) được đồng bộ ngược an toàn (atomic, capped 64KB) về `agents/<pb>/<role>/MEMORY.md`.
    - **Agent Studio UI & CRUD API:** Bổ sung `PUT/DELETE /api/settings/playbooks/{id}/roles/{roleId}` và `PUT/DELETE /api/settings/skills/{slug}` cùng tab **`Playbook Agents`** & **`Runners & Harnesses`** trên Web UI. Đồng thời sửa triệt để race condition đọc `st.room.ID` trong `executeParallelStage` / `persistAttemptResults` / `persistStepExtras` ([`internal/runtime/runner.go`](../internal/runtime/runner.go)).

25. **Gộp Runner về đúng 1 Runner / Harness & Chuyển chọn Model xuống từng Playbook Agent Role:**
    - **1 Runner / 1 Harness (`configs/runtime-profiles.yaml`):** Xóa bỏ các profile nhân bản theo model/role (`agy_pro`, `agy_neon`, `agy_carbon`, `agy_flash`, `claude_reviewer`, `codex_reviewer`, `muse_coder`, `omp_coder`, `opencode_matcher`, `pi_fast`, `deepseek_flash`), hợp nhất gọn về **8 runner** đại diện cho từng công cụ thật: `agy` (default `gemini-pro-orchestrator-neon`), `claude` (`sonnet`), `codex`, `muse`, `omp`, `opencode`, `pi`, và `deepseek_api`.
    - **Per-Agent `model` Override (`playbook.Role.Model` → `ChainRequest.ModelOverride`):** Bổ sung field `model` trực tiếp trên từng Role trong `playbooks/*.yaml` (`@ba`, `@presales` [CV], `@researcher` dùng `profile: agy` + `model: gemini-4-hydrogen-medium`; `@sa`, `@presales` [Proposal], `@designer` dùng `profile: agy` kế thừa mặc định `gemini-pro-orchestrator-neon`).
    - **Isolation khi Fallback:** `FallbackChain.Execute` chỉ áp dụng `req.ModelOverride` ở lượt primary (`idx == 0`), tuyệt đối không làm rò chuỗi model của `agy` sang runner fallback khác họ (`omp`, `codex`, `deepseek_api`...).
    - **UI Agent Inspector:** Bổ sung ô **Model (Agent Override)** ngay cạnh **Runner / Harness Binding** trong tab **`Playbook Agents`** (dạng dropdown `agy models` kèm nút `Refresh` khi chọn `agy`, tự reset override khi đổi sang harness khác họ, và hiển thị `<mention>→<runner>/<model>` trên Quick-Start card).

26. **Workmesh Studio & Control-Plane MCP Server (Streamable HTTP `/mcp` + Zero-CWD Stdio + Host Skills Discovery):**
    - **Host Skills Auto-Discovery (`DiscoverHostSkills` / `ImportHostSkill`):** Quét có thứ tự các kho skill có sẵn trên máy (`~/.claude/skills/synced/*`, `~/.claude/skills`, `~/.gemini/config/skills`, `~/.agents/skills`, `~/.codex/skills`, `~/.gemini/config/plugins/*/skills`) qua `os.Stat` hỗ trợ symlink và kiểm soát bảo mật chỉ đọc file tên `SKILL.md` (`256KB` cap). Cho phép import thành shared skill (`skills/<slug>/`) hoặc role-local (`agents/<pb>/<role>/skills/<slug>/`) và gắn tự động vào Role.
    - **23 MCP Tools, 6 Resources & 2 Prompts (`internal/mcp`):** Nâng cấp `internal/mcp` với 14 Studio & Orchestration tools mới (`workmesh_list_runners`, `workmesh_list_skills`, `workmesh_read_skill`, `workmesh_upsert_skill`, `workmesh_import_host_skill`, `workmesh_delete_skill`, `workmesh_list_playbooks`, `workmesh_get_playbook`, `workmesh_upsert_playbook`, `workmesh_delete_playbook`, `workmesh_upsert_role`, `workmesh_delete_role`, `workmesh_create_room`, `workmesh_start_run`), resource schema `workmesh://schema/playbook` và prompts `design_playbook` / `tune_agent_role`.
    - **Streamable HTTP `/mcp` & Zero-CWD `workmesh mcp`:** Mount trực tiếp `POST /mcp` trên `workmesh serve` (in-process hot-reload ngay lập tức khi chat với `agy`/`claude`/`codex`), kèm cải tiến `cmd/workmesh/mcp.go` tự nhận diện workspace root từ binary (`resolveWorkmeshRoot`), best-effort gọi `POST /api/settings/reload`, và lệnh tiện ích `workmesh mcp config`. Thêm companion skill [`skills/workmesh-architect/SKILL.md`](../skills/workmesh-architect/SKILL.md) và khung Host Skills + Copy MCP Config trên Web UI.

27. **`workmesh-builder` Custom Antigravity Agent & `workmesh-brainstorm` Interactive Skill:**
    - Tạo dedicated interactive architect agent tại [`.agents/agents/workmesh-builder/agent.md`](../.agents/agents/workmesh-builder/agent.md) (`mainAgent: true`, `subagent: true`, `model: pro`, omit `tools:` để dùng trọn bộ tool mặc định gồm `ask_question` và MCP `workmesh_*` tools) gắn kèm [`skills/workmesh-brainstorm/SKILL.md`](../skills/workmesh-brainstorm/SKILL.md) & [`skills/workmesh-architect/SKILL.md`](../skills/workmesh-architect/SKILL.md).
    - `workmesh-brainstorm` chuẩn hóa quy trình 4 pha: (0) đọc live Workmesh MCP trước khi hỏi → (1) phỏng vấn từng quyết định theo kiểu `/grill-me` (`(Recommended)` đầu tiên) → (2) brainstorm 2 phương án kiến trúc (Lean/Fast vs Thorough/Adversarial + Mermaid DAG) → (3) deploy & hot-reload qua Workmesh MCP kèm `SOUL.md`/`MEMORY.md` chi tiết cho từng role.
    - Symlink toàn cục ra `~/.gemini/config/agents/workmesh-builder` và `~/.gemini/config/skills/{workmesh-brainstorm,workmesh-architect}` để gọi `agy --agent workmesh-builder` từ mọi workspace.

28. **Host-Aware Runner Readiness Detection (`CheckRunnerStatus`) & Loại bỏ Unauthenticated Runners (`codex`, `claude`, `pi`):**
    - Bổ sung [`internal/config/runners_probe.go`](../internal/config/runners_probe.go) (`CheckRunnerStatus`, `DiscoverHostCLIs`, `EvaluateAllRunners`) kiểm tra song song **cả binary lẫn file đăng nhập/cấu hình thật** trên máy (không bao giờ coi shim Omarchy chưa login như `codex`, OAuth token rỗng như `claude`, hay `auth.json` rỗng `{}` như `pi` là runner sẵn sàng).
    - Gỡ `codex`, `claude`, `pi` khỏi [`configs/runtime-profiles.yaml`](../configs/runtime-profiles.yaml) — chỉ giữ **5 runner thật sự ready** trên máy (`agy`, `muse`, `omp`, `opencode`, `deepseek_api`), bỏ hardcode path `~/.local/...` (tự tìm qua `CheckBinary` trong `PATH` + `~/.local/bin`, `~/.local/share/mise/shims`). Chuyển `@reviewer` (`project-deal-proposal`) và `@hr_ta` (`resource-cv-enrich`) sang `omp`.
    - MCP `workmesh_list_runners`, dynamic resource `workmesh://schema/playbook`, `GET /api/settings`, `workmesh doctor`, và Web UI tab `Runners & Harnesses` đều trả/hiển thị rõ `readyRunners`, `notReadyRunners`, `detectedHostCLIs` (kèm badge `READY` / `NOT LOGGED IN` / `MISSING`), đồng thời khóa rule trong `workmesh-builder` và skills: **chỉ gán runner có `ready: true` trên máy hiện tại**.

---

## 5. Kết quả Kiểm chứng Tự động (Verified Test & Build Summary)

- **`web/` Frontend Build (`bun run build`):** `tsc --noEmit` & `vite build` exit `0` (`dist/index.html`, CSS, JS nhúng vào binary qua `web/embed.go`).
- **`go vet ./...` & `go test -race -count=1 ./...`:** Pass **100%** trên toàn bộ 15 test packages (`cmd/workmesh`, `internal/{adapter,config,debate,executor,export,gate,mcp,playbook,runtime,server,store,telemetry,worker}`, `tests/e2e`) với `-race`, 0 fail, 0 skip (bao gồm `TestWorkspaceMaterializesSoulMemoryAndNativeSkills`, `TestPlaybookRolePersonaAndSkillsCRUD`, `TestRolePersonaInjectionAndMemorySyncBack`).
- **4 Kịch bản E2E Smoke (`tests/e2e/smoke_test.go`):**
  - `TestE2E_Smoke1_TdahRealDotnet10CodeFactory`: Pass trên repo `.NET 10` (`net10.0`) thật — `dotnet test` fail vòng 1 → Jev triage `code_bug` quay nội bộ `inner_loop` không gọi lại `design_spec` → `muse_coder` `429` tự fallback sang `omp_coder` → `dotnet test` pass → `TDAH.BalanceSim` + `workmesh step assert-json` pass → Jev `pre_merge_confidence` pass → `workmesh step merge-worktree` merge `--no-ff` sạch về `main`.
  - `TestE2E_Smoke2_ProjectDealProposalEndToEnd`: Pass — Mock CRM Deal #42, `PARALLEL`, `REVIEW_LOOP`, Option A & `ACCEPTED`, `@sa @presales` -> v3, Diff, `.docx`/`.pdf` export, `APPROVE_SYNC`, `v_model_friction_roi`.
  - `TestE2E_Smoke3_ResourceCVEnrichEndToEnd`: Pass — Mock Deal #43 + `CvPoolAdapter`, HR Audit Loop gỡ hallucination -> v2 + `interview_kit` + Diff `Raw CV <-> Enrich v2`.
  - `TestE2E_Smoke4_CrashResumeRemoteWorkerMcpAndOTLP`: Pass — Crash-Resume (`ResumeCursor`), `WorkerAgent` HTTP round-trip, `workmesh mcp` JSON-RPC tools, Blazo OTLP trace span delivery.
- **`./workmesh validate` & `./workmesh doctor`:** Pass exit `0`; xác nhận đủ `7` CLI binaries, `git`, `dotnet 10.0.405`, `gh`, `libreoffice`, `pdftotext`, `mello-cli` `READY`, binary đơn `workmesh` (`22M`).

29. **Interactive TUI Harness Kit (`workmesh setup`), Zero-Jargon Vibe-Coder Skills & Display-First Slim Web UI:**
    - Bổ sung lệnh `workmesh setup` / `workmesh init` ([`cmd/workmesh/setup.go`](../cmd/workmesh/setup.go), [`internal/setup/`](../internal/setup)) bằng raw-mode POSIX termios (`golang.org/x/sys/unix`, 0 dependency ngoài, fallback plain-mode khi pipe) giúp team vibe code cài nhanh MCP, 3 bundled skills (`workmesh-brainstorm`, `workmesh-architect`, `workmesh-run`) và agent `workmesh-builder` vào 7 harness (`agy`, `claude`, `opencode`, `omp`, `codex`, `cursor`, `universal ~/.agents/skills`) đồng thời sync runner sẵn sàng (`SyncRuntimeProfiles` + `RebindOrphanedRoles`) và bẻ symlink cũ an toàn trước khi ghi `agent.md`.
    - Bổ sung MCP tool `workmesh_sync_host_runners` (nâng tổng lên 24 tools) và endpoint `POST /api/settings/sync-host-runners`.
    - Chuyển `.agents/agents/workmesh-builder/agent.md` sang skill path portable `//skills/...`, cập nhật kỹ năng trả lời zero-jargon + `?room=<roomId>` deep-link.
    - Rút gọn Web UI Settings modal (`SettingsModal.tsx`: 2.484 dòng -> 860 dòng) thành **Workbench Overview** thiên về hiển thị & sync (`Playbooks & Team`, `Harness & Setup`, `Optional Keys`) để giữ trải nghiệm War-Room tập trung quan sát DAG, phản biện, diff và bấm HITL Approve.

30. **Default DAG `@pm` PM Orchestrator & 2-Layer Curated Shared Context (`room_shared_contexts`, `SHARED_CONTEXT.md`):**
    - **Vai trò & Thẩm quyền (`internal/runtime/orchestrator.go`):** `@pm` làm **Context Curator & PM Narrator** — giữ Shared Context sạch (`<= 16 KB`), tóm tắt handoff sau mọi stage (`sequential`, `parallel`, `command_gate`, `decision_gate`, `review_loop`), lập pre-HITL decision brief trước `hitl_gate`, và đồng bộ batch child ↔ parent; KHÔNG bao giờ sửa topo YAML hay skip/re-route stage. Mọi lỗi/timeout của `@pm` luôn **non-fatal** (fallback deterministic `<1ms` trong Go).
    - **Curated-First + Raw On-Demand + Neutral Reviewer View:** `SharedContextSnapshot` lưu tại bảng `room_shared_contexts` (`internal/store`), materializes ra `.workmesh/SHARED_CONTEXT.md` & scratch root `SHARED_CONTEXT.md`, trong khi output/log thô chuyển vào `inputs/raw/` (`stage_*.md`, `gate_*.txt`). Riêng reviewer trong `review_loop` nhận `NeutralMD` (cắt bỏ `Progress Timeline` và `Next Handoff` của author để giữ góc nhìn phản biện trung lập), và các verdict HITL trên findings cũng tự động đồng bộ ngược vào Shared Context.
    - **Auto Fast-Path & Opt-Out + Chat 2 Chiều:** Mặc định bật cho mọi DAG (opt-out qua `orchestrator.enabled: false`; hỗ trợ seed tĩnh từ `agents/<playbook_id>/SHARED.md`). Chọn runner theo Auto Fast-Path: Direct API sẵn sàng (`deepseek_api > openai_api > anthropic_api > openrouter_api > sorted api`) → CLI nhẹ nhất (`agy` mặc định `gemini-4-hydrogen-low` `> opencode > omp > claude > codex > muse > pi`). Bổ sung `GET/PUT /api/rooms/{id}/shared-context`, SSE `context.updated`, MCP tools `workmesh_get_shared_context` & `workmesh_update_shared_context` (26 tools), tab drawer **PM Shared Context (`@pm`)**, và chat `@pm` / `@orchestrator` trả lời/cập nhật constraint mà **không kích hoạt restart DAG**.

31. **Bounded Orchestrator (`supervisor` Stage Kind), `workmesh step delegate/run-gate/synthesize`, Thread View + Collapsible Worker Cards & Live Steer:**
    - **Bounded `supervisor` Stage (`internal/playbook`, `internal/runtime/supervisor.go`):** Bổ sung stage kind thứ 8 (`supervisor`) mang UX giao việc linh hoạt kiểu LobeHub vào trong vòng kiểm soát cứng của Go: giới hạn ngân sách ngay từ Validator + Runtime (`max_turns <= 10`, `max_delegations <= 20`, `max_parallel_workers <= 8`, timeout tổng, và chặn lệnh phá hoại qua `IsDestructiveCommand`). Lead Orchestrator điều phối đa vòng bằng 3 lệnh `workmesh step delegate` (fan-out worker song song trong `allowed_workers[]`), `workmesh step run-gate` (System 0 shell gate 0-token), và `workmesh step synthesize` (chốt artifact + khóa `HITL`, kèm JSON fallback cho API-only runners).
    - **Schema & Endpoint Auth Isolation (`internal/store`, `internal/server`, `cmd/workmesh`):** Bổ sung cột backwards-compatible `parent_stage_exec_id`, `task_summary` (`stage_executions`) và `parent_stage_exec_id`, `message_kind` (`room_messages`) kèm `ensureColumn` trước khi tạo index cho DB cũ; 3 HTTP step routes `POST /api/rooms/{id}/step/{delegate,run-gate,synthesize}` kiểm tra chặt Bearer `attempt_token` đồng thời ép `StageKind == "supervisor"` (worker ngoài gọi trả `HTTP 403`). Live Steer trong `handlePostMessage` gom tin nhắn không `@mention` vào hàng đợi của `supervisorSession` (`messageKind = "steer"`, SSE `supervisor.steered`) để lái lượt kế của Lead mà không restart DAG.
    - **Web UI Thread View & Reference Playbook (`web/src`, `playbooks/lead-team-supervisor.yaml`):** Bổ sung chế độ **`Thread` (mặc định) | `All Logs`** trong [`RoomFeed.tsx`](../web/src/components/RoomFeed.tsx) cùng [`WorkerCard.tsx`](../web/src/components/WorkerCard.tsx) — luồng chính nổi bật tin Human, Steer, Lead (`LEAD`), `@pm`, và HITL; toàn bộ worker và System 0/1 gate lồng gọn thành các thẻ thu gọn kèm status, role/gate badge, runner/model, elapsed timer sống, tóm tắt 2 dòng, citation `[ev:...]` click được, streaming delta live và nút `Inspect`. [`DagStrip.tsx`](../web/src/components/DagStrip.tsx) hiển thị badge `LEAD · SUP` + đếm `tasks/gates` con thay vì làm rối DAG strip. Kèm playbook mẫu `lead-team-supervisor.yaml` + personas `agents/lead-team-supervisor/*`.

32. **Mission Control Telemetry Web UI Redesign & Workspace-First Architecture (`web/src`):**
    - **Mission Control Design Tokens (`web/src/tokens.css`, `web/src/index.css`, `web/index.html`, `web/src/lib/format.ts`):** Thiết kế trên OpenDesign theo hệ thẩm mỹ **Mission Control** và port 1:1 vào React 19 + Tailwind CSS v4 (`@theme` hex mapping hỗ trợ opacity modifiers, nền navy sâu `#0B1120`/`#111827`/`#080D18`, viền cấu trúc `#1E3A5F`, amber telemetry `#FFB800`, live cyan `#00D4FF`, nominal green `#26DE81`, critical red `#FF4757`, cặp font `Inter` + `JetBrains Mono` `.wm-tabular`, bo góc sắc nét `<= 4px`, `.wm-activity-bar`, `.wm-sse-pulse` và `prefers-reduced-motion`).
    - **Workspace-First Shell, Collapsible Rails & Mission Launchpad (`App.tsx`, `RoomTree.tsx`):** Thanh Top Bar gọn `46px` (`WORKMESH · MISSION CONTROL`, `SSE LIVE`, switcher **`War-Room | Launchpad`**); Left Room Rail thu gọn mượt **`264px ↔ 52px`** (phím `[` + cột chọn nhanh `R1..Rn` kèm đèn trạng thái LED, tách riêng `IntakeModal` ra `App.tsx`); màn hình **Mission Launchpad** hiển thị 3 ô KPI telemetry, lệnh CLI copy 1-click và lưới Playbook Quick-Launch.
    - **Center Mission Stage, Contextual Inspector Drawer & Contextual HITL Dock (`DagStrip.tsx`, `RoomFeed.tsx`, `WorkerCard.tsx`, `RichText.tsx`, `DebateMatrix.tsx`, `ArtifactDiff.tsx`, `EvidenceContext.tsx`, `AttemptsRoiDrawer.tsx`, `SettingsModal.tsx`):** Thu gọn cột đọc Thread về **`max-w-[768px]`** dễ đọc lâu; bổ sung đường tiến độ cyan trên `DagStrip`, thanh quét cyan cho Worker Card đang `RUNNING`, thanh ngưỡng `0.85` trên JEV probability bar và `Escape` đóng modal; Right Inspector Drawer (`420px`, phím `]`, auto-mở khi click node DAG, `[ev:...]` hoặc `Inspect`, overlay trên `<1280px`) giải phóng không gian đọc; Contextual HITL Command Dock chỉ bung đầy đủ khi `WAITING_HITL`/còn critical mở (1 dòng gọn khi đang `RUNNING` để nhường chỗ cho Live Steer).
    - **Kiểm chứng:** `bun run build` (`tsc --noEmit && vite build`), `go vet ./...`, và `go test -race -count=1 ./...` pass 100% trên toàn bộ 15 test packages.

33. **Vercel Dashboard (Geist Dark Mode) Redesign, Tách Bạch `Task Title + Markdown Description` & GFM Markdown Engine:**
    - **Vercel Geist Dark Design System (`workmesh-vercel-geist` -> `web/src/tokens.css`, `web/src/index.css`, `web/index.html`, `web/src/lib/format.ts`):** Loại bỏ nền xanh navy và viền neon gắt của Mission Control; chuyển hoàn toàn sang hệ màu achromatic thuần đen dịu mắt kiểu Vercel (`#000000` canvas, `#0A0A0A` rail/panel/drawer, `#111111` cards, `#1A1A1A`/`#1F1F1F` hover/active, `#050505` code/input), viền hairline trung tính (`rgba(255,255,255,0.07–0.20)`), chữ `#EDEDED`/`#A1A1A1`/`#666666`, cặp font **`Geist` + `Geist Mono`** (`"liga"`, `"calt"`, `tabular-nums`), bo góc mềm **`6px`/`8px`** + status pill **`9999px`**, CTA chính đảo ngược trắng (`#FFFFFF` chữ `#000000`), và màu trạng thái tiết chế (`#3291FF`, `#46A758`, `#F5A623`, `#E5484D`) đồng bộ trên cả 11 components + modals.
    - **Tách Rõ `Task Title` + `Task Description (Markdown)` (`internal/server/handlers_rooms.go`, `web/src/components/RoomTree.tsx`, `web/src/components/MarkdownEditor.tsx`):**
      - Backend `POST /api/rooms` hỗ trợ thêm `description` (fallback về `prompt`) và `briefEvKey`, tự động normalize `[ev:...]` qua `adapter.SanitizeEvKey`, lưu song song `contextMeta.description` + `contextMeta.prompt` để giữ 100% tương thích ngược và có unit test `TestCreateRoomSeparatedTitleAndMarkdownDescription`.
      - Modal tạo task tách rõ **Task Title** (`h-10`) lên đầu, chọn **Playbook + Source** trên 1 hàng, rồi tới **`MarkdownEditor`** thống nhất với 3 chế độ **`Write | Preview | Split`** + thanh công cụ nhanh (Heading, Bold, Italic, Code, Code Block, Bullet List, Checklist, Quote, Table). Đổi nguồn intake không làm mất text đã soạn; chọn CRM Deal tự điền tóm tắt Markdown gọn nếu ô description đang trống.
    - **GFM Markdown Renderer Đầy Đủ & Task Brief Card (`web/src/components/RichText.tsx`, `RoomFeed.tsx`, `EvidenceContext.tsx`):** Nâng cấp `RichText.tsx` (0 dependency ngoài, không dùng `dangerouslySetInnerHTML`) hỗ trợ đủ headings `#`–`####`, GFM table canh lề, checklist `- [ ]`/`- [x]`, nested list, blockquote, `---`, link an toàn (`https://`/`mailto:`/`#`), `~~strike~~`, code block kèm nút Copy, chip `[ev:...]` và `[NEED_VERIFY]`. Bổ sung **Task Brief Card** thu gọn được ngay đầu stream `760px`, nút **`Preview MD`** ở composer, và toggle **`Rendered | Raw`** cho từng item trong Evidence Pack.
    - **Kiểm chứng:** `bun run build` (`tsc --noEmit && vite build`), `go vet ./...`, và `go test -race -count=1 ./...` pass 100% trên toàn bộ 15 test packages; binary rebuild + reload `:3090` healthy.

34. **LobeHub-Native Chat Canvas Intake (`NewChatCanvas`), Slim Pipeline Bar & End-to-End Live `stdout` Streaming (`SSEHub` Replay + `LiveStdoutBox`):**
    - **Chuyển Intake từ Modal Form sang Chat-First (`NewChatCanvas.tsx`, `RoomTree.tsx`, `App.tsx`, `internal/server/handlers_rooms.go`):**
      - Xóa `IntakeModal` và `MarkdownEditor.tsx`; mở `/` không có `?room=` vào thẳng **Chat Canvas** (`activeView = "new-chat"`) đặt cạnh Left Room Rail cố định, hỗ trợ chuyển tab `Chat | Launchpad`, chọn nhanh Playbook pill kèm xem trước roster, khung nhập Markdown tối giản (có toggle inline `+ Title`, `Preview` GFM, starter prompt chips), popover **`+ Context`** (`Local Repo` / `GitHub` / `CRM Deal` / `TDAH 7-Frame`), đính kèm file **`Attach`** và nút `Auto-run ON | Draft only`.
      - Backend `createRoomFromIntake` gọi `recordOpeningIntakeMessage` để ghi tin nhắn mở đầu dạng `human` (`CreatedVia: "intake_chat"`, `AuthorBadge: "BRIEF"`) vào `room_messages`, đồng thời `RoomFeed.tsx` nhận diện `intake_chat` hiển thị gọn là **You** và ẩn thẻ `Task Brief` cũ khi đã có tin nhắn human mở đầu (tránh lặp nội dung), còn tiêu đề room gộp `id:`/`ref:` vào tooltip hover thay vì chiếm 1 dòng phụ.
    - **Slim `DagStrip` Pipeline Bar (`web/src/components/DagStrip.tsx`):** Thu gọn sơ đồ DAG ngang mặc định sau nút **`Show DAG | Hide DAG`**, thay bằng 1 dòng status bar live (đèn trạng thái + tóm tắt stage đang chạy + thanh tiến độ nhỏ + `Run #N` + `Run DAG`).
    - **End-to-End Live `stdout` Streaming (`internal/executor/parsers.go`, `cli_drivers.go`, `internal/gate/command.go`, `internal/runtime/{runner,supervisor}.go`, `internal/server/sse.go`, `web/src/components/{LiveStdoutBox,WorkerCard,RoomFeed}.tsx`):**
      - Bổ sung `FeedLineWithLog(rawLine) (delta, liveLog)` cho cả 7 CLI driver (`agy`, `claude`, `omp`, `pi`, `muse`, `opencode`, `codex`) kèm đọc `stderr` live có mutex đồng bộ, phát các dòng `$ cmd`, `▸ [tool] ...`, `✓ [tool] done`, `[stderr]`/`[error]`; System 0 `command_gate` bổ sung `RunStreaming` (`runner.go`, `supervisor.go`) phát trực tiếp lệnh + output từng dòng.
      - `SSEHub` nâng buffer subscriber lên `256` và thêm atomic `SubscribeWithReplay` cùng ring buffer UTF-8 an toàn `64 KB`/room (`liveBuffers`), tự tỉa khi `stage.finished` / `run.*`, gắn `"replay": true` để client (`App.tsx`) ghi đè thay vì nối lặp khi reconnect SSE.
      - `LiveStdoutBox.tsx` (`#050505`, lọc CSI/OSC ANSI, khóa auto-scroll `Follow live`, `Expand`/`Compact`, `Copy`) tự bung full-width trên `WorkerCard` / tray khi worker hoặc System 0 gate đang `RUNNING` (hoặc `FAILED`), rồi thu gọn sạch về tab `stdout | Summary` khi `SUCCEEDED` (vẫn giữ lựa chọn tay qua `userToggledRef`).

35. **Resizable Wide Review Inspector, Expanded Markdown Reading & Responsive Mobile View (`web/`):**
    - **Resizable Wide Review & Evidence Inspector (`App.tsx`):** Đặt mặc định Inspector tab là **`Output`** theo thứ tự **`Output | Evidence | Debate | Attempts`**, mở rộng bề rộng mặc định lên **`~48%` (`520–680px`)** trên desktop `>= 1280px` thay vì `420px` cố định, bổ sung thanh kéo mép trái (`cursor-col-resize`, double-click reset) và nút **`Wide | Split`** (~66% vs ~48%) lưu qua `localStorage["wm.inspectorWidth"]` để ưu tiên đọc output/evidence phục vụ duyệt HITL.
    - **Mở rộng GFM Markdown Rendering (`EvidenceContext.tsx`, `ArtifactDiff.tsx`, `DebateMatrix.tsx`):**
      - `@pm` Shared Context hỗ trợ toggle **`Rendered | Structured`**, mặc định render GFM `RichText` cho `SHARED_CONTEXT.md` kèm clickable `[ev:...]` links.
      - Evidence Pack bỏ giới hạn `max-h-72` bọc ngoài để cuộn thoáng cả drawer, tăng vùng đọc lên `max-h-[65vh]`, mặc định `Rendered` Markdown cho mọi text/brief/deal/doc (chỉ mặc định `Raw` với file code/diff/log/JSON hợp lệ), và nối `onCitationClick`.
      - Artifact Preview (`Output`) bổ sung toggle **`Rendered | Raw MD`** và tự mặc định `Unified` diff trên màn hình `< 768px`; `DebateMatrix` render `resolutionNote` qua `RichText`.
    - **Mobile View (`< 768px`, `web/index.html`, `App.tsx`, `RoomTree.tsx`, `RoomFeed.tsx`, `NewChatCanvas.tsx`, `DagStrip.tsx`):** Sử dụng `100dvh` (`viewport-fit=cover`), thu gọn Top Bar, nút `☰` mở Room Rail dạng slide-over drawer, thanh 5 tab trong phòng **`Chat | Output | Evidence | Debate | Attempts`** (bấm `[ev:...]` hoặc `Inspect` chuyển thẳng tab đích, `Ask @pm` quay về `Chat`), padding co giãn + safe-area bottom cho HITL dock, và font input `16px` trên mobile để iOS Safari không auto-zoom.

36. **3-Tier Supervisor Orchestrator (`System 0 -> System 1 Router -> System 2 Native Go Lead Harness`):**
    - **Native Go Lead Harness ([`internal/executor/lead_harness.go`](../internal/executor/lead_harness.go), [`internal/runtime/supervisor_lead.go`](../internal/runtime/supervisor_lead.go)):** Khắc phục độ trễ cold-start của CLI ở vai `@lead` bằng tool-calling loop thuần Go streaming SSE trực tiếp tới OpenAI-compatible (`/chat/completions`) và Anthropic (`/v1/messages`, tự khử duplicate `message_start` & retry `errPrematureStream`), giữ nguyên transcript & prompt cache trong RAM giữa các vòng gọi 5 native tools (`delegate`, `run_gate`, `read_evidence`, `read_file` sandbox chặn `..`/symlink escape và giới hạn `250 dòng / 16 KB`, `synthesize`), chèn Live Steer giữa các vòng, ghi nhận `execution_attempts` (`executor_type: "native_lead"`), stream live ra `LiveStdoutBox`, và fallback liền mạch (`attempt.fallback`) về CLI turn loop nếu API lỗi trước khi chạy tool hoặc chưa cấu hình key.
    - **System 1 Supervisor Decision Router ([`internal/runtime/supervisor_router.go`](../internal/runtime/supervisor_router.go)):** Gắn 3 checkpoint non-fatal `12s` dùng `gemini_decision` / `jev` trong stage `supervisor` kèm `decision_gate_logs` & `MsgKindGateResult`: `intake_triage` (task đơn giản chạy thẳng `@coder` 0 lượt Lead), `post_step_route` (`retry_coder` / `run_review` / `ready_synthesize` / `wake_lead`, tối đa 2 fast hops), và `pre_hitl_audit` 1 lần trước HITL (tạo `DebateFinding` `RISK` nếu còn claim chưa kiểm chứng); mọi **Live Steer** từ người dùng (kể cả khi worker đang chạy thông qua `requeueSteers`) luôn ưu tiên bypass System 1 để đánh thức `@lead` ngay lập tức.
    - **Schema & Playbook Mẫu ([`internal/playbook/`](../internal/playbook), [`playbooks/lead-team-supervisor.yaml`](../playbooks/lead-team-supervisor.yaml), [`web/src/types.ts`](../web/src/types.ts)):** Bổ sung `lead_harness` (`auto | native_go | cli`) và `decision_router` vào Validator + TypeScript types; `lead-team-supervisor.yaml` bật `lead_harness: native_go` (tự chọn API profile sẵn sàng như `deepseek_api`) kết hợp `roles.lead.profile: agy` làm CLI fallback tự động (`-> omp -> deepseek_api`), cùng System 1 `decision_router` và các specialist workers (`architect: agy`, `coder: omp`, `reviewer: opencode`). Đồng thời bỏ qua `offline_fallback` trong `resolveSupervisorRouter` để tránh sinh card `40%` nhiễu khi chưa cấu hình evaluator.
    - **Kiểm chứng:** Bổ sung 6 test tích hợp deterministic trong [`internal/runtime/supervisor_router_test.go`](../internal/runtime/supervisor_router_test.go) cùng test harness trong `lead_harness_test.go` và validator tests (`bun run build`, `go vet ./...`, `go test -race -count=1 ./...`, `./workmesh validate` pass 100%).

37. **Local-First Hybrid Observability, Unified Tracing, 0-Token Bottleneck Analyzer & Trace Inspector** *(2026-12-18)*
    - **Chốt thiết kế qua 6 tiêu chí (`/grill-me`):**
      1. *Local-First Hybrid Consumption:* UI Waterfall (`Trace` tab) + CLI `workmesh trace` + 3 MCP tools (`workmesh_get_run_trace`, `workmesh_analyze_run`, `workmesh_compare_runs`, tổng `29` tools) + tùy chọn OTLP.
      2. *Controlled Full Debug Depth:* Bắt full cây span (`run` -> `stage` -> `attempt` -> `lead_round` -> `lead_tool`, `system0_gate`, `system1_router`, `human_steer`, `pm_curate`) kèm `TTFTMs`, `ColdStartMs`, `CachedInputTokens`, `ReasoningTokens` và payload thực (`prompt`, `tool_args`, `tool_output`, `stdout`, `stderr`, `http_error`) qua `Redactor` (`CollectSecrets`) với giới hạn `64 KB` UTF-8 safe.
      3. *Storage Split & Retention:* Bảng SQLite `trace_spans` (hierarchy index + KPIs) tách khỏi file append-only `data/traces/<runId>.jsonl` (`0600`), kèm async pruning (`30 ngày` hoặc giữ `200` file mới nhất) nhưng vẫn giữ KPIs trong SQLite; endpoint đọc payload chặn cross-run traversal (`strings.HasPrefix(ref, run.ID+"#")`).
      4. *0-Token Optimization Engine:* `AnalyzeRunTrace` & `CompareRunTraces` phân tích bottleneck bằng thuật toán Go thuần (tránh double-count giữa `lead_round` và `native_lead` attempt) + `ExportChromeTrace` (`JSON` / `JSONL` / `Chrome Trace`).
      5. *Web UI Trace Inspector:* Nâng cấp tab `Attempts` -> `Trace` (`Output | Evidence | Debate | Trace` desktop; `Chat | Output | Evidence | Debate | Trace` mobile) với 3 sub-tab `Waterfall | Bottlenecks | Attempts & ROI`, Span Payload Inspector, Run Compare, Fullscreen modal và cập nhật live qua SSE `trace.span`.
      6. *Unified Tracer & slog:* Một điểm ghi duy nhất `Tracer.RecordSpan` fan-out tới SQLite + JSONL + live SSE + OTLP (`gen_ai.*`, `workmesh.*`) và `NewOperationalLogger` ghi JSON có auto-redact.
    - **Kiểm chứng:** Các suite test trong `internal/store/trace_spans_test.go`, `internal/telemetry/tracer_test.go`, `internal/runtime/trace_test.go`, `internal/server/trace_test.go`, `internal/mcp/server_test.go`, `cmd/workmesh/trace_test.go` và full workspace build/vet/race test (`bun run build`, `go vet ./...`, `go test -race -count=1 ./...`, `./workmesh validate`).



