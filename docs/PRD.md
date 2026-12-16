# PRD: Workmesh — Multi-Agent DAG Room, Adversarial Review Workbench & Spec-Driven Factory

> **Phiên bản:** v2.0  
> **Ngày cập nhật:** 2026-12-17  
> **Workspace mục tiêu:** `/home/mrdnd/src/workmesh`  
> **Đóng gói & Runtime:** Single Go Binary (`workmesh`: `serve` | `worker` | `step`) + Embedded React 19 UI  
> **Cổng dịch vụ mặc định:** `:3090` (loopback `127.0.0.1:3090`, tùy chọn `--tailscale`; tránh đụng `:3080` của `sunshine-dsh`, `:5090` của `sunshine-collector`, `:8080` của `mework`)

---

## 1. Bối cảnh & Định vị (Standalone-First, Zero Split-Brain)

### 1.1. Bài toán cần giải quyết
Trong hệ sinh thái làm việc hằng ngày có hai nhóm tác vụ phức tạp đều cần **nhiều agent phối hợp theo DAG và phản biện chéo**, nhưng các công cụ hiện có không giải quyết trọn vẹn:

1. **Nhóm Business / CRM Ops (Deal từ `ncc-crm-v2` + ngữ cảnh Mezon):**
   - Khi một Deal tới (project-based cần BA/SA/Presales lập Proposal + WBS, hoặc resource-based cần khớp pool nhân sự + enrich CV), dùng một chat AI đơn lẻ hoặc board Kanban `mello` khiến người duyệt **không nhìn thấy rõ các vai phản biện nhau chỗ nào**, AI có đang "tô hồng" vượt quá bằng chứng gốc (CV gốc, lịch sử Mezon, quote) hay không.
   - Copy-paste ngữ cảnh giữa các CLI (`claude`, `agy`, `opencode`, `pi`, `codex`, `muse`, `omp`) hoặc nhồi hết logic điều phối + UI review vào daemon `mework` đều khiến hệ thống nặng nề, khó bảo trì.
2. **Nhóm Spec-Driven Code & Game Factory (GitHub OSS / dự án cá nhân như TDAH `.NET` Engine):**
   - Các workflow chạy thẳng qua `run_workflow` của 1 CLI agent dễ đứt gãy giữa chừng khi chạy nhiều giờ qua nhiều Issue/Khung (mất SSE, rớt mạng, tắt máy không resume được từ đúng stage/attempt).
   - Khi `dotnet test` hoặc kiểm chứng fail, script cứng nhắc thường retry thẳng từ đầu (đốt token LLM thiết kế lại spec trong khi chỉ sai compile/code), và thiếu phanh **Cross-Model Critic** hoặc **Confidence-Gated HITL** trước khi merge vào `main`.

### 1.2. Workmesh là gì? (Và khác gì Multica / WrongStack?)
**Workmesh** là một **Standalone-First Attachable Multi-Agent DAG Room, Adversarial Review Workbench & Spec-Driven Factory**:
- **Chạy 100% độc lập (`workmesh serve`)** chỉ với một binary Go nhúng sẵn Web UI và SQLite WAL — **không phụ thuộc `mework` hay `ncc-crm-v2`**. Khi làm game, OSS trên GitHub, hay chạy TDD Factory nội bộ repo, chỉ cần trỏ Workmesh vào thư mục repo local là chạy ngay.
- **Khác `Multica` (Zero Split-Brain):** Workmesh **không** tự đẻ thêm một Issue Tracker kiểu Linear tách biệt khỏi nơi lưu công việc thật. GitHub Issues/PRs (với OSS/Factory) và `ncc-crm-v2` + Mezon (với Deal công ty) vẫn là Source of Truth; Workmesh chỉ là **phòng tác chiến tạm (Attachable War-Room)** kéo ngữ cảnh về xử lý đa agent rồi ghi sạch kết quả đã duyệt ngược về đích.
- **Khác `WrongStack` (Domain-Agnostic & Tận dụng đa CLI Subscription):** WrongStack tự viết nguyên coding agent runtime gọi Direct API cho riêng bài toán SWE và tự quản local Kanban + bộ nhớ AST/code churn. Workmesh **không** viết lại coding agent runtime: Workmesh điều phối **7 CLI harnesses sẵn có trên máy** (`claude`, `agy`, `opencode`, `pi`, `codex`, `muse`, `omp`) + Direct API rẻ + **System 1 Decision Gate (Jev)** theo DAG rõ ràng, áp dụng đồng nhất cho cả **Proposal/CV Review** lẫn **Code/Game Factory**.

### 1.3. Ranh giới hệ sinh thái 5 thành phần

| Thành phần | Vai trò & Ranh giới trách nhiệm (Single Responsibility) | Mức độ phụ thuộc |
| :--- | :--- | :--- |
| **`workmesh`** | Lõi điều phối độc lập (`/home/mrdnd/src/workmesh`): quản lý Room, Batch/Epic Runner, Evidence Pack, Runtime Profiles & Skills, 3-Tier DAG Engine (`System 0/1/2`), DebateLedger, Attempt Lineage, Artifact Diff, và Embedded React 19 Workbench. | **Core Standalone** |
| **`Local Git Repo / GitHub`** | Adapter bản địa làm việc trực tiếp với thư mục git local (`git worktree`, commit/merge, chuẩn hóa `.doc`/`.pdf`/`.docx`) và GitHub Issues/PR qua `gh` / REST. | **Native Adapter** |
| **`ncc-crm-v2`** | System of Record thương mại (tùy chọn): Deals, Quotes, Rate Cards, Resource Requests, Employees, Skills, Attachments, Mezon Targets. Chỉ bị ghi ngược (comment/attachment) sau khi người dùng bấm Approve. | **Optional Adapter** |
| **`mework`** (`mezon-assistant`) | Daemon Go + NATS JetStream chạy 24/7 (tùy chọn): Event Router bắt webhook CRM/Mezon, kéo lịch sử Mezon gửi sang Workmesh, và nhận callback tạo Async HITL Approval Card trên Mezon DM qua `extensions/workmesh/` (`Plugin API v1`). | **Optional Bridge** |
| **`sunshine-dsh`** | Công cụ thu thập, lọc và tổng hợp tin FB Groups / RSS định kỳ — tách biệt hoàn toàn, không gộp vào Workmesh. | **Tách biệt hoàn toàn** |

---

## 2. Khái niệm lõi — 6 Core Primitives (Domain-Agnostic)

Toàn bộ Workmesh xoay quanh 6 thực thể tổng quát; mọi nghiệp vụ cụ thể nằm trong `configs/runtime-profiles.yaml`, `skills/*.md`, `playbooks/*.yaml` và tầng `internal/adapter`:

### 2.1. `Room`, `Batch/Epic Parent` & `EvidencePack` (Durable SQLite Authority)
- **`Room`** là phiên làm việc bền vững cho 1 Case (ví dụ: `CRM Deal #42`, `OSS PR #118`, hoặc `TDAH Khung 2`).
- **`Batch/Epic Parent Room`** hỗ trợ 1 Parent Room sinh và chạy tuần tự (hoặc song song có kiểm soát) các **Child Rooms** (ví dụ: 1 chuỗi 7 Khung TDAH phụ thuộc nhau, mỗi Khung là 1 Child Room trên `git worktree` riêng, xong Khung nào merge `main` rồi mới mở Khung kế tiếp).
- **`EvidencePack`** đóng băng dữ liệu đầu vào theo snapshot có mã định danh `[ev:...]` (ví dụ `[ev:crm_deal]`, `[ev:mezon_482]`, `[ev:cv_nv_a]`, `[ev:doc_tdah_canon]`). Mọi nhận định/lỗi phản biện bắt buộc gắn `[ev:...]`.
- **Durable SQLite Authority:** Tách biệt hoàn toàn **Trạng thái thật của Room** (messages, artifacts, findings, attempts trong SQLite WAL) khỏi raw stdout transcript của từng subagent CLI. Nếu CLI bị kill, timeout hay crash giữa chừng, Room vẫn nguyên trạng và có thể resume hoặc fallback ngay lập tức.

### 2.2. 3-Tier Execution Model trong `DAG Playbook`
Mọi Playbook YAML (validate bằng schema Go chặt chẽ) kết hợp 3 tầng xử lý để tối ưu tốc độ, chi phí và độ tin cậy:

| Tầng | Kiểu Node (`stage_kind`) | Động cơ thực thi | Tốc độ & Chi phí | Vai trò chính |
| :--- | :--- | :--- | :--- | :--- |
| **System 0** | `command_gate` | Shell / Exit code / JSON assert | **$0**, ms–vài giây | Chân lý xác định tuyệt đối: `openspec validate`, `dotnet test`, kiểm tra ngưỡng KPI (`38% <= win_rate <= 62%`), `git merge`. |
| **System 1** | `decision_gate` | **TypeSafe Jev** (`noul` / `choice` / `score`) *(fallback: cheap structured-JSON API)* | **~$0.042 / 1M input**, **output free**, ~100–250ms | Không sinh văn xuôi; nhận state 1 lần để chấm xác suất chuẩn hóa cho: triage nguyên nhân fail, confidence-gated HITL, phân loại intent intake, guardrail an toàn trước side-effect. |
| **System 2** | `agent` / `reviewer` | **7 CLI Harnesses** (`claude`, `agy`, `opencode`, `pi`, `codex`, `muse`, `omp`) + Direct API | Cao hơn, chậm hơn | Phân tích sâu, viết spec/code/proposal/CV, và phản biện viết `DebateLedger` / `tuning_notes`. |

Các kiểu điều phối stage hỗ trợ trên DAG:
- `PARALLEL`: Nhiều vai chạy độc lập đồng thời (`@ba ‖ @sa`).
- `SEQUENTIAL`: Tổng hợp hoặc biến đổi tuần tự.
- `REVIEW_LOOP`: Phản biện chéo model/executor đối chiếu với **Raw Evidence Pack** + tự sửa tối đa `maxLoops` vòng (trần cứng `<= 3`).
- `LOOP_GROUP`: Nhóm vòng lặp lồng nhau (`inner_loop` vs `outer_loop`) — ví dụ lỗi compile/xUnit ở Frame 3 chỉ quay lại Frame 3 (`inner_loop`), chỉ khi `BalanceSim` lệch kèo hoặc Jev xác định `spec_flaw` mới vòng ngược ra Frame 2 sửa thiết kế (`outer_loop`).

### 2.3. `Runtime Profiles`, `SKILL.md` & `Permission Blast-Radius`
- **Tách Role nghiệp vụ khỏi Cấu hình Harness:** Playbook chỉ gọi `profile: muse_coder` hoặc `role: reviewer`; còn việc chạy CLI nào, model nào, gắn `SKILL.md` nào, dùng cờ gì nằm tập trung trong `configs/runtime-profiles.yaml` (học tập cách tách Runtime Profile của Multica).
- **Fallback Chain & Env Control:** Khai báo thẳng dây chuyền dự phòng khi dính `429` / rate-limit / quota / timeout (ví dụ `muse_coder` → `omp_coder`), kèm **`unset_env`** per-profile (ví dụ xóa `META_API_KEY` để ép `muse` chạy bằng gói subscription thay vì trừ tiền pay-as-you-go).
- **Permission Blast-Radius (`auto` / `confirm` / `deny`):** Kiểm soát rõ quyền theo vai và môi trường:
  - Đọc `evidence/` hoặc ghi file trong `git_worktree`: `auto`.
  - Side-effect ra ngoài (ghi comment/attachment lên `ncc-crm-v2`, comment/close GitHub Issue, đẩy tin lên Mezon): `confirm` (chỉ mở khóa sau lệnh Approve của người dùng).
  - Hành động phá hủy hoặc đọc bí mật hệ thống (`.env`, `git push --force`, sửa `openspec/specs/` bằng tay): `deny`.

### 2.4. `Versioned Artifact` & `Diff`
- Mọi đầu ra chính (`Proposal`, `Enriched CV`, `Interview Kit`, `Architecture RFC`, `OpenSpec Design`) được đánh phiên bản (`v1 → v2 → v3`) kèm `git_sha` (nếu chạy trong `git_worktree`).
- Hỗ trợ **Side-by-Side Diff**: `v(N-1) ↔ v(N)`, **Raw Evidence ↔ Enriched** (`CV gốc ↔ CV Enrich`), và **Worktree Diff (`main ↔ feat/iss-X`)**.

### 2.5. `DebateLedger` & `Model Friction/ROI Telemetry`
- Mọi Reviewer System 2 xuất phản biện có cấu trúc qua 4 mức độ:
  - `HALLUCINATION`: Bịa số liệu, kinh nghiệm, cam kết hoặc hardcode không có trong nguồn gốc.
  - `MUST_FIX`: Sót yêu cầu CRM/Mezon/Spec, mâu thuẫn kiến trúc–WBS, lỗi logic.
  - `RISK`: Giả định ẩn hoặc rủi ro phỏng vấn / vận hành cần gắn cờ.
  - `JUDGMENT_CALL`: Tranh luận đánh đổi giữa các phương án — đi kèm **Option A** vs **Option B** để HITL chốt.
- Sau vòng tự sửa, mỗi mục chuyển trạng thái `FIXED`, `REJECTED_WITH_REASON`, `NEEDS_HITL`, hoặc `RESOLVED_BY_HITL`.
- **Model Friction & ROI Telemetry (kiểu mini-WrongTrace cho Reasoning):** Ghi nhận phán quyết cuối cùng của người duyệt (`ACCEPTED` / `DISMISSED` / `OVERRIDDEN`) trên từng finding và từng lần chạy `execution_attempts`, từ đó tổng hợp ma trận: **cặp model Author–Reviewer nào hay va chạm nhất** và **Reviewer nào bắt được nhiều `HALLUCINATION`/`MUST_FIX` được người dùng công nhận nhất trên mỗi `$` (`accepted_critical / $`)**.

### 2.6. `Polymorphic Actors`, `Confidence-Gated HITL`, `@Mention Follow-up` & `Graceful Finish`
- **Polymorphic Actors:** Con người (`human`), từng vai AI (`agent`), và gate hệ thống (`system`) dùng chung mô hình `actor` thống nhất trong Room Feed và cơ chế `@mention`.
- **Confidence-Gated HITL:** Kết hợp ngưỡng xác suất từ Jev (`decision_gate`): độ tin cậy cao (`>= 0.85`) và không có finding `MUST_FIX`/`HALLUCINATION` → auto-pass; vùng xám (`0.45–0.85`) → dừng **Waiting HITL**; thấp (`< 0.45`) → tự động kích hoạt vòng phản biện System 2 trước khi gọi người.
- **`@Mention` Follow-up:** Trong `WAITING_HITL`, user gõ `@sa @presales chuyển queue sang Postgres rồi tính lại WBS` → `MentionPlanner` chỉ chạy lại đúng các vai được tag và tùy chọn cho Reviewer kiểm tra nhanh phần diff để ra `v(N+1)`.
- **Graceful Finish (`finish-early`):** Khi user bấm kết thúc sớm hoặc gần hết thời gian Run, Workmesh gửi tín hiệu yêu cầu các agent/reviewer đang chạy đẩy kết quả hiện có về `workmesh step` trước khi chốt vòng thay vì chặt process đột ngột làm mất toàn bộ findings.

---

## 3. 3 Playbook chuẩn kiểm chứng Abstraction

> **Nguyên tắc kiểm chứng abstraction:** Lõi Go Engine (`internal/playbook`, `internal/runtime`) và Web UI (`web/`) **tuyệt đối không chứa bất kỳ nhánh `if playbookID == "..."` nào**. Cả 3 Playbook hoàn toàn khác miền dưới đây phải chạy trên cùng một DAG schema và cùng một UI.

### 3.1. Playbook 1 — `project-deal-proposal` (CRM Deal Project-Based)
- **Adapter:** `NccCrmAdapter` + `MeworkAdapter` (hoặc tạo manual/import log trên Web UI khi chạy standalone).
- **Workspace Mode:** `scratch_ro` (thư mục đọc-only chứa snapshot `[ev:crm_deal]`, `[ev:crm_quotes]`, `[ev:crm_rate_cards]`, `[ev:mezon_...]`, attachments).
- **Luồng DAG:**
  1. `discovery` (`PARALLEL`: `@ba ‖ @sa`): Bóc tách Business Goals, Actors, In/Out Scope, NFRs (`[ev:...]`, phân biệt Fact vs Assumption) song song với Kiến trúc giải pháp, Tích hợp, Trade-offs.
  2. `draft_proposal` (`SEQUENTIAL`: `@presales`): Tổng hợp BA + SA + Rate Card + bối cảnh khách hàng → Artifact `proposal` v1 (Summary, Architecture, WBS, Timeline, Resource Plan, Assumptions, Client Q&A).
  3. `proposal_risk_gate` (`decision_gate` — Jev): Quét nhanh 3 câu `noul`/`score` kiểm tra có thiếu hạng mục Quote/Timeline bắt buộc hoặc rủi ro cam kết quá đà không → quyết định đi thẳng Review tiêu chuẩn hay gắn cờ cảnh báo.
  4. `review_and_fix` (`REVIEW_LOOP`, `@reviewer` [khác họ model] ↔ `@presales`, `maxLoops = 1`): Reviewer đọc thẳng Raw Evidence + Proposal v1 → ghi `DebateLedger`; `@presales` tự sửa `v1 → v2`.
  5. `hitl_gate` (`WAITING_HITL`): Chốt `Option A/B` hoặc `@mention` chỉnh thêm → Approve đẩy comment/attachment lên `ncc-crm-v2` (và Mezon qua `mework` nếu bật).

### 3.2. Playbook 2 — `resource-cv-enrich` (CRM Deal Resource-Based)
- **Adapter:** `NccCrmAdapter` + `CvPoolAdapter` (thư mục CV local/NAS, attachment CRM, hoặc upload trực tiếp trong Room).
- **Workspace Mode:** `scratch_ro`.
- **Luồng DAG:**
  1. `profile_requirements` (`SEQUENTIAL`: `@presales`): Chuẩn hóa JD từ Deal/Mezon thành `role_spec` (Must-have, Nice-to-have, Seniority, câu hỏi test thực tế).
  2. `match_pool` (`SEQUENTIAL`: `@resource_mgr`): Đối chiếu `[ev:crm_employees]`, `[ev:crm_skills]` và kho CV gốc → chấm điểm Top 3–5 ứng viên kèm Gap Table.
  3. `enrich_cv` (`SEQUENTIAL`: `@presales`): Sinh `enriched_cv` v1 nhấn mạnh đúng stack khách cần. **Hard Constraint:** Cấm bịa kinh nghiệm không có trong CV gốc; điểm chưa rõ bắt buộc gắn `[NEED_VERIFY]`.
  4. `hr_audit_loop` (`REVIEW_LOOP`, `@hr_ta` ↔ `@presales`, `maxLoops = 1`): Audit 3 chiều *(Yêu cầu khách × CV gốc × CV Enrich v1)* bắt `HALLUCINATION` / `MUST_FIX` / `RISK`; Loop 1 gỡ bỏ phần tô hồng quá đà → `v2` + sinh `interview_kit` (câu hỏi kiểm tra chéo cho `[NEED_VERIFY]`).
  5. `hitl_gate`: Xem Side-by-Side Diff `CV gốc ↔ CV Enrich v2`, duyệt/chỉnh và đồng bộ ngược.

### 3.3. Playbook 3 — `spec-driven-code-factory` (Standalone Code / Game Factory — Ví dụ TDAH Pure `.NET`)
- **Adapter:** `LocalRepoAdapter` (+ tùy chọn `GitHubAdapter` qua `gh` để đọc/comment/close Issues). Không cần `mework` hay `ncc-crm-v2`.
- **Workspace Mode:** `git_worktree` (tạo branch `feat/iss-<num>-<slug>` tại `.worktrees/<change_id>` từ `main`, tự chuẩn hóa file `.doc`/`.pdf` như `TDAH_Version1.01.doc` sang Markdown/Text có mục lục lúc intake).
- **Luồng DAG (Batch Parent → Sequential Child Room cho từng Issue/Khung):**
  1. `research` (`SEQUENTIAL`, điều kiện `needs_research`): `@lore_researcher` (`agy/flash`) tra cứu chuẩn hóa về `docs/research/<change_id>.md`.
  2. `extract_data` (`SEQUENTIAL`, điều kiện `needs_heavy_data_extract`): `@data_extractor` (`omp`) bóc bảng hằng số ra `data/*.json`.
  3. `outer_loop` (`LOOP_GROUP`, `maxLoops = 3`):
     - `design_spec` (`@game_designer`, `agy/pro`): Tự chốt toán học kèm `### [DECISION LOG]` + bộ OpenSpec `openspec/changes/<change_id>/`.
     - `gate_openspec` (`command_gate` — 0 token): `openspec validate <change_id>` (fail → quay lại `design_spec`).
     - *(Tùy chọn)* `design_critic` (`decision_gate` Jev / Cross-Model Critic): Soi nhanh `[DECISION LOG]` có mâu thuẫn `tdah-domain-canon` không trước khi tốn công code.
     - `inner_loop` (`LOOP_GROUP`, `maxLoops = 3`):
       - `implement_tdd` (`@dotnet_dev`: primary `muse` với `unset_env: ["META_API_KEY"]`, auto-fallback `omp` khi 429/timeout): Code `TDAH.Domain` + xUnit tests.
       - `gate_dotnet_test` (`command_gate` — 0 token): `dotnet test --nologo --verbosity minimal`.
       - `triage_test_fail` (`decision_gate` — Jev, chỉ chạy khi `gate_dotnet_test` fail): Phân loại `code_bug` (inner retry về `implement_tdd` — tiết kiệm không gọi lại `agy/pro`) vs `spec_flaw` (break inner loop → outer retry về `design_spec`) vs `env_error` / confidence `< 0.70` → đẩy HITL.
     - `balance_sim` (`SEQUENTIAL` + `command_gate`, điều kiện `needs_balance_sim`): `@balance_qa` (`omp`) chạy `TDAH.BalanceSim` + assert KPI (`38%–62%` win-rate, không tràn thang đo) → fail thì quay outer loop về `design_spec` kèm `tuning_notes`.
  4. `confidence_hitl_or_merge` (`decision_gate` Jev + optional HITL → `command_gate`: `openspec archive` → `git merge --no-ff main` → `dotnet test` trên `main` → `gh issue close`).

---

## 4. Trải nghiệm người dùng (Embedded Room UI `:3090`)

Giao diện React 19 nhúng thẳng trong binary Go, truy cập qua loopback hoặc Tailscale tại `http://<tailscale-host>:3090`:

1. **Cột trái — Room Tree & Intake:**
   - Hiển thị cả **Single Rooms** lẫn **Parent Batch → Child Rooms** (thu gọn/mở rộng được theo Epic/Repo).
   - Intake đa nguồn: chọn **Local Git Repo** (kèm preset Playbook Factory), **GitHub Issue/PR**, **CRM Deal #** (nếu cấu hình `ncc-crm-v2`), hoặc **Manual Prompt + File Upload** (`.md`/`.pdf`/`.docx`/`.doc`).
2. **Cột giữa — War-Room Stream & Live DAG:**
   - **DAG & 3-Tier Strip:** Hiển thị rõ node nào là `System 0` (`cmd` xanh/đỏ), `System 1` (`Jev` kèm badge xác suất & ms), `System 2` (Agent/Reviewer + model badge + trạng thái fallback nếu có).
   - **Shared Room Stream:** Dòng trao đổi chung kiểu `agentchattr` giữa Human (`@you`) và các Agent (`@ba`, `@sa`, `@muse`, `@reviewer`…), hỗ trợ streaming real-time, pill trích dẫn `[ev:...]` click để nhảy sang Evidence gốc, và nút **Finish Early** (`requestFinish`).
   - **`@mention` Composer:** Tag đích danh 1 hoặc nhiều vai để sửa tiếp trên ngữ cảnh hiện có.
3. **Cột phải — Review, Diff & Telemetry Drawer (4 tabs):**
   - **Tab 1 — `Debate Matrix`:** Toàn bộ `HALLUCINATION`, `MUST_FIX`, `RISK`, `JUDGMENT_CALL`, nút chọn **Option A / Option B** hoặc đánh dấu verdict (`Accept` / `Dismiss`) để feed ngược vào Model ROI.
   - **Tab 2 — `Artifact & Diff`:** Preview + Side-by-Side Diff (`v1 ↔ v2`, `CV gốc ↔ Enrich`, hoặc `Git Worktree Diff`).
   - **Tab 3 — `Evidence & Context`:** Danh sách `[ev:...]` và log quyết định của `Jev` (`decision_gate_logs`: câu hỏi, phân phối xác suất từng lựa chọn, chi phí).
   - **Tab 4 — `Attempts & ROI`:** Attempt Lineage (`attempt 1 [muse 429] → attempt 2 [omp ok]`, token, latency, `$`) và bảng **Model Friction & ROI Matrix** tổng hợp liên phòng.
4. **Thanh chốt HITL:** **Run Targeted Revision** và **Approve & Execute Action** (mở khóa ghi CRM/GitHub/Merge `main`).

---

## 5. Yêu cầu kỹ thuật, An toàn & Kiểm soát chi phí

1. **Single Go Binary & Zero Split-Brain:** Không dùng Node runtime ở backend; mọi migration SQLite, server HTTP/SSE, CLI runner, `jev` HTTP client, và Web UI bundle đóng gói gọn trong 1 binary `workmesh` (build đa năng bằng `workmesh serve`, `workmesh worker`, `workmesh step`).
2. **Durable Step Writes (`workmesh step`) & Crash Resume:** Subagent không chỉ dựa vào parse stdout mong manh — hệ thống cấp `.workmesh/context.json` + scoped `attempt_token` để agent ghi trực tiếp findings/artifacts/messages vào SQLite qua lệnh `workmesh step ...` (~3ms), đảm bảo crash ở bất kỳ bước nào đều resume chính xác từ stage/loop dở dang.
3. **Khóa vòng lặp & Chi phí:**
   - Trần cứng mọi `REVIEW_LOOP` / `LOOP_GROUP`: `maxLoops <= 3`.
   - Ngưỡng context của `Jev` mặc định giới hạn `<= 64k` tokens/request (`<= 32k`/question) bằng cách chỉ truyền delta (`stderr`, `diff`, `design.md`), chỉ bật header long-context `262k` khi Playbook cho phép tường minh.
4. **Strict Blast-Radius & No Unapproved Write-Back:**
   - Chế độ `scratch_ro`: executor chỉ nhìn thấy thư mục tạm chứa evidence đọc-only.
   - Chế độ `git_worktree`: cô lập hoàn toàn trong `.worktrees/<change_id>`, không chạm thẳng working tree chính; quyền ghi ra hệ thống ngoài (`CRM`, `GitHub`, `Mezon`, merge `main` khi có HITL gate) bị khóa cho tới khi có lệnh `Approve`.
5. **Loose Coupling với Hệ sinh thái ngoài:** Khi tắt `ncc-crm-v2`, `mework`, thậm chí tắt mạng (chỉ còn CLI local / Ollama / OpenAI-compatible local), Workmesh vẫn khởi động và vận hành hoàn chỉnh trên `LocalRepoAdapter`.

---

## 6. Non-Goals (Không làm ở v1–v2)

- **Không** xây trình kéo-thả node DAG trên Web UI (Playbook khai báo bằng YAML version-controlled trên Git; UI tập trung hiển thị live state & review).
- **Không** làm Issue Tracker / Kanban Board riêng thay thế Jira, Linear, GitHub Issues hay `ncc-crm-v2`.
- **Không** tự viết lại coding agent loop (không làm đối thủ của Claude Code/OpenCode/Muse/OMP — Workmesh là tầng điều phối đứng trên chúng).
- **Không** biến `Mello` thành control plane; nếu cần chỉ xuất 1 chiều sau khi Approve.
- **Không** xây hệ thống RBAC/multi-tenant SaaS công khai (vận hành cá nhân / team nội bộ trên loopback hoặc mạng riêng Tailscale).

---

## 7. Lộ trình triển khai & Tiêu chí nghiệm thu

| Phase | Phạm vi | Tiêu chí hoàn thành |
| :--- | :--- | :--- |
| **Phase 1: Go Core Binary, 3-Tier Engine & Standalone UI** | Monorepo Go `1.26+` (`cmd/workmesh`, `modernc.org/sqlite` WAL, `internal/{playbook,runtime,gate,executor,debate,adapter,server}`), `workmesh step`, **Jev HTTP client + Fallback**, 7 CLI drivers (`claude`, `agy`, `opencode`, `pi`, `codex`, `muse`, `omp`) + Direct API, `LocalRepoAdapter` (`git worktree` + `.doc`/`.pdf` converter), `NccCrmAdapter`, `CvPoolAdapter`, 3 Playbooks YAML (`project-deal-proposal`, `resource-cv-enrich`, `spec-driven-code-factory`), embedded React 19 UI (`bun` + `//go:embed`), `:3090` Tailscale. | • Build thành 1 file binary `workmesh` duy nhất, `go test -race ./...` pass 100%.<br>• Chạy hoàn chỉnh **Playbook 3 (`spec-driven-code-factory`)** hoàn toàn standalone trên 1 repo local (kích hoạt `command_gate` + `decision_gate` Jev triage `code_bug` vs `spec_flaw` + fallback `muse → omp`).<br>• Chạy trơn tru **Playbook 1 & 2** trên dữ liệu thật/fixture CRM + CV, nhìn thấy Debate Matrix, Loop 1, Side-by-Side Diff và `@mention` tạo `v3`.<br>• Crash-kill giữa chừng ở Khung/Stage 3 và chạy `resume` tiếp tục đúng điểm dừng. |
| **Phase 2: `mework` Bridge, `GitHubAdapter`, Remote Worker & OTLP** | `integrations/mework-extension/` (`mework/extensions/workmesh/` theo Plugin API `v1`), đồng bộ webhook `deal.created`/`deal.stage.changed` & Mezon DM HITL cards (`workmesh_approve`, `workmesh_rework`), `GitHubAdapter` đầy đủ (`gh`/REST PR & Issue war-room), chế độ `workmesh worker` chạy phân tán giữa `x300` ↔ `wsl` qua Tailscale, gửi OTLP trace sang Blazo. | • Deal mới trên CRM tự mở Room kèm Mezon thread; Review xong bắn thẻ duyệt về Mezon DM.<br>• PR/Issue GitHub mở Room war-room riêng tư trên Workmesh, duyệt xong post summary comment sạch về GitHub.<br>• Một Stage có thể dispatch từ `workmesh serve` trên máy này sang `workmesh worker` trên máy khác qua Tailscale. |
| **Phase 3: `workmesh-mcp`, Export & Model ROI Analytics** | Đóng gói `workmesh-mcp` (để `claude`/`agy`/`dsh` ngoài nối vào đọc/bổ sung Room), export Proposal & CV Enrich ra `.docx`/`.pdf` chuẩn gửi khách, sync 1 chiều sang Mello (tùy chọn), dashboard **Model Friction & ROI Matrix** chi tiết từ dữ liệu thật nhiều tuần. | • Agent ngoài qua MCP đọc được EvidencePack và post finding vào Room.<br>• Xuất file `.docx`/`.pdf` sạch đẹp với 1 click và xếp hạng được cặp Author–Reviewer tối ưu theo `$/accepted_critical`. |
