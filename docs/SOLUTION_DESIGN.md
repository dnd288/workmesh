# Solution Design: Workmesh — Multi-Agent DAG Room, Review Workbench & Code Factory

> **Phiên bản:** v2.0  
> **Ngày cập nhật:** 2026-12-17  
> **Workspace mục tiêu:** `/home/mrdnd/src/workmesh`  
> **Runtime & Đóng gói:** Go `1.26+` *(xác minh trên `x300`: `go1.27.4`)* · `modernc.org/sqlite` *(WAL, 0 CGO)* · React 19 + Vite 6 + Tailwind CSS v4 *(`bun` build, nhúng qua `//go:embed all:dist`)*  
> **Cổng dịch vụ mặc định:** `:3090` *(bind `127.0.0.1:3090`, bật `--tailscale` mới bind `100.76.162.19:3090`; tránh đụng `:3080` của `sunshine-dsh`, `:5090` của `sunshine-collector`, `:8080` của `mework`)*

---

## 1. Kiến trúc tổng thể (System Architecture)

```text
┌─────────────────────────────────────────────────────────────────────────────┐
│                   STANDALONE SOURCES (Hoạt động 100% độc lập)               │
│  • Browser / Web Workbench UI (:3090)                                       │
│  • Local Git Repos (TDAH / Game / Monorepo) + Docs Intake (.doc/.pdf/.docx) │
│  • GitHub Issues / PRs (gh CLI / REST API)                                  │
└───────────────────────────────┬───────────────────────────▲─────────────────┘
                                │                           │ Commit / Merge /
                                │ Intake & Worktree         │ PR Comment / Close
                                ▼                           │ (sau Approval)
┌───────────────────────────────────────────────────────────┴─────────────────┐
│                SINGLE GO BINARY: `workmesh` (serve | worker | step)         │
│                                                                             │
│  ┌───────────────────────────────────────────────────────────────────────┐  │
│  │ HTTP REST + SSE Hub (net/http stdlib) + //go:embed all:dist (React 19)│  │
│  └─────────────────────────────┬─────────────────────────────────────────┘  │
│                                ▼                                            │
│  ┌───────────────────────────────────────────────────────────────────────┐  │
│  │ 3-Tier Playbook & DAG Engine (internal/playbook + internal/runtime)   │  │
│  │ • Batch/Epic Parent Runner (sequential child rooms)                   │  │
│  │ • Stages: PARALLEL | SEQUENTIAL | REVIEW_LOOP | LOOP_GROUP (max<=3)   │  │
│  │ • System 0 (command_gate) | System 1 (decision_gate: Jev) | System 2  │  │
│  │ • Crash-Resumable Cursor · MentionPlanner · RequestFinish             │  │
│  │ • Citation Validator ([ev:...]) · DebateLedger · Model ROI View       │  │
│  └────────┬────────────────────┬───────────────────────┬─────────────────┘  │
│           │                    │                       │                    │
│  ┌────────▼────────┐  ┌────────▼────────┐   ┌──────────▼─────────────────┐  │
│  │ internal/gate   │  │ internal/adapter│   │ internal/worker + executor │  │
│  │ • CommandRunner │  │ • LocalRepo     │   │ • InProcessWorker / Remote │  │
│  │ • JevClient     │  │ • GitHubAdapter │   │ • DirectAPI (OAI/Anthropic)│  │
│  │   (noul/choice/ │  │ • NccCrmAdapter │   │ • 7 CLI Drivers:           │  │
│  │    score)       │  │ • CvPoolAdapter │   │   claude, agy, opencode,   │  │
│  │ • FlashFallback │  │ • MeworkBridge  │   │   codex, pi, muse, omp     │  │
│  └─────────────────┘  │ • MelloOneWay   │   │ • `workmesh step` RPC (~3ms)│  │
│                       └────────┬────────┘   └──────────┬─────────────────┘  │
│                                │                       ▼                    │
│  ┌─────────────────────────────▼────────┐   ┌────────────────────────────┐  │
│  │ SQLite WAL (modernc.org/sqlite)      │   │ WorkspaceManager           │  │
│  │ • Durable Authority (tách stdout)    │   │ • Mode 1: scratch_ro/      │  │
│  │ • actors, rooms, runs, attempts,     │   │ • Mode 2: git_worktree/    │  │
│  │   decision_gate_logs, findings, diffs│   │   (+ isolatedGitMetadata)  │  │
│  └──────────────────────────────────────┘   └────────────────────────────┘  │
└────────────────────────▲──────────────────────────────────┬─────────────────┘
                         │ Webhook / Dispatch               │ POST /api/v1/webhook
                         │ (POST /api/rooms)                │ (workmesh_hitl)
               ┌─────────┴──────────────────────────────────▼─────────┐
               │       OPTIONAL ECOSYSTEM ADAPTERS (Bật khi cần)      │
               │ • mework (wsl :8080): extensions/workmesh/ + Mezon   │
               │ • ncc-crm-v2: Deals, Quotes, ResourceReq, Write-back │
               └──────────────────────────────────────────────────────┘
```

### Nguyên tắc kiến trúc cốt lõi
1. **Standalone-First, Single Go Binary:** Lõi Workmesh biên dịch thành đúng **1 file binary `workmesh`** (chạy 3 vai trò `workmesh serve`, `workmesh worker`, `workmesh step`), không cần Node.js lúc chạy, không phụ thuộc `mework` hay `ncc-crm-v2`.
2. **System 0 / System 1 / System 2 Separation:**
   - **System 0 (`command_gate`)** xử lý chân lý xác định bằng 0 token (`openspec validate`, `dotnet test`, assert KPI JSON, `git merge`).
   - **System 1 (`decision_gate` — TypeSafe Jev)** quyết định rẽ nhánh, phân loại lỗi, chấm rủi ro theo xác suất chuẩn hóa trong ~100–250ms với chi phí `$0.042 / 1M input` (output free).
   - **System 2 (`agent` / `reviewer`)** chỉ được đánh thức khi cần sáng tạo, lập trình, thiết kế, hoặc phản biện sâu viết `DebateLedger`.
3. **Durable SQLite Authority tách biệt khỏi Subagent Transcript:** Raw stdout/stderr của CLI không phải nguồn chân lý. Agent giao tiếp trạng thái bền vững qua file `.workmesh/context.json` và lệnh `workmesh step` (nhiều pattern học từ `multica` & Durable Mailbox của `wrongstack`).
4. **Zero Split-Brain & Pluggable Harness:** Không thay thế GitHub Issues hay CRM; cho phép pha trộn linh hoạt 7 CLI subscription (`claude`, `agy`, `opencode`, `pi`, `codex`, `muse`, `omp`) với Direct API theo từng vai.

---

## 2. Tech Stack & Cấu trúc Repository Go

### 2.1. Tech Stack chi tiết
- **Backend & Core (`go1.26+`, xác minh `go1.27.4`):**
  - **Database:** `modernc.org/sqlite` (thuần Go, không phụ thuộc CGO hay `gcc` khi cross-compile), bật `PRAGMA journal_mode = WAL; PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;`.
  - **HTTP & SSE:** Standard library `net/http` (Go 1.22+ method+path routing) + goroutine-safe SSE Hub theo từng `room_id`.
  - **Config & Schema:** `gopkg.in/yaml.v3` + Go struct validation chặt chẽ cho `runtime-profiles.yaml` và `playbooks/*.yaml`.
  - **Diff Engine:** `github.com/pmezard/go-difflib` hoặc `github.com/sergi/go-diff` để tính unified & side-by-side diff ngay trong Go.
- **Frontend (`web/`):**
  - React 19 + TypeScript + Vite 6 + Tailwind CSS v4.
  - Build bằng **`bun`** (`bun install && bun run build` — trên `x300` đã xác minh sẵn `bun 1.4.5`).
  - Nhúng thẳng `web/dist` vào binary qua `web/embed.go` (`//go:embed all:dist`).
- **Document Normalization khi Intake:**
  - `.md` / `.txt` / `.json`: đọc trực tiếp.
  - `.pdf`: trích xuất qua `pdftotext` (Poppler) hoặc pure-Go fallback.
  - `.docx` / `.doc` cũ (ví dụ `TDAH_Version1.01.doc` 114 trang): tự động chuẩn hóa ngay lúc intake qua `libreoffice --headless --convert-to txt` (hoặc `antiword` / `pandoc`), lưu bản `.md`/`.txt` kèm **Table of Contents index** vào `EvidencePack` để agent đọc đúng section mà không bị rác encoding nhị phân.

### 2.2. Cấu trúc thư mục `/home/mrdnd/src/workmesh`

```text
workmesh/
├── go.mod
├── go.sum
├── Makefile                          # build UI (bun) -> embed -> go build ./cmd/workmesh
├── start.sh                          # chạy `workmesh serve` (--tailscale, --port 3090)
├── docs/
│   ├── PRD.md
│   └── SOLUTION_DESIGN.md
├── configs/
│   └── runtime-profiles.yaml         # Tách cấu hình 7 CLIs, Direct API, Jev, fallback, unset_env, permissions
├── skills/                           # SKILL.md dùng chung bơm vào scratch/worktree cho từng vai
│   ├── adversarial-reviewer/SKILL.md
│   ├── citation-discipline/SKILL.md
│   └── openspec-tdd-worker/SKILL.md
├── playbooks/                        # Playbook YAML thuần dữ liệu
│   ├── project-deal-proposal.yaml
│   ├── resource-cv-enrich.yaml
│   └── spec-driven-code-factory.yaml
├── cmd/workmesh/
│   ├── main.go                       # Root dispatcher: serve | worker | step | doctor | validate
│   ├── serve.go                      # Khởi động HTTP :3090, SQLite migrations, InProcessWorker
│   ├── worker.go                     # Chạy Worker daemon độc lập kết nối Server qua Tailscale
│   └── step.go                       # Helper CLI (~3ms) cho agent ghi findings/artifacts/messages
├── internal/
│   ├── config/                       # Nạp env + runtime-profiles.yaml + validate paths
│   ├── domain/                       # Struct thuần: Actor, Room, Evidence, Run, Attempt, Finding, Gate
│   ├── store/                        # SQLite WAL migrations & Repositories (modernc.org/sqlite)
│   ├── playbook/                     # YAML parser, DAG cycle/ref validator, schema registry
│   ├── runtime/                      # DagRunner, BatchRunner, LoopGroup (inner/outer), MentionPlanner,
│   │                                 # ResumeCursor, GracefulFinish (requestFinish)
│   ├── debate/                       # Citation validator ([ev:...]), DebateLedger rules, Diff, ModelROI SQL
│   ├── gate/                         # System 0 (command_gate) & System 1 (jev.go + fallback_llm.go)
│   ├── executor/                     # WorkspaceManager (scratch_ro / git_worktree), 7 CLI drivers, DirectAPI,
│   │                                 # stream-json parsers, output extractor + Flash JSON repair
│   ├── worker/                       # WorkerTransport interface (InProcessWorker & TailscaleHTTPWorker)
│   ├── adapter/                      # LocalRepoAdapter, GitHubAdapter, NccCrmAdapter, CvPoolAdapter,
│   │                                 # MeworkAdapter, MelloSyncAdapter, DocNormalizer
│   └── server/                       # REST handlers, /api/rooms/:id/step/*, SSE hub, HMAC auth, static SPA
├── web/                              # React 19 + Vite 6 + Tailwind v4 SPA
│   ├── package.json                  # Dùng `bun` scripts
│   ├── embed.go                      # //go:embed all:dist
│   └── src/
│       ├── components/
│       │   ├── RoomTree.tsx          # Single & Batch Parent->Child rooms + Multi-source Intake modal
│       │   ├── DagStrip.tsx          # Timeline 3-Tier: CmdGate | JevGate (% badge) | System 2 Agents
│       │   ├── RoomFeed.tsx          # Polymorphic Actor chat + [ev:...] pills + @mention composer
│       │   ├── DebateMatrix.tsx      # Findings + Option A/B + Accept/Dismiss verdicts
│       │   ├── ArtifactDiff.tsx      # Preview + Side-by-Side Diff (v1↔v2, Raw↔Enrich, Git Worktree Diff)
│       │   ├── EvidenceContext.tsx   # Evidence items + DecisionGateLogs (Jev probability chart)
│       │   └── AttemptsRoiDrawer.tsx # Attempt Lineage + Model Friction & ROI Matrix
│       └── App.tsx
├── integrations/
│   └── mework-extension/             # Copy/symlink sang wsl:~/src/mezon-assistant/extensions/workmesh/
└── data/                             # Gitignored: workmesh.db, workspaces/, worktrees/, bare-repos/
```

---

## 3. Thiết kế cơ sở dữ liệu (SQLite WAL qua `modernc.org/sqlite`)

Lưu tại `data/workmesh.db`. Toàn bộ bảng sử dụng UUID/ULID `TEXT PRIMARY KEY` và timestamp ISO-8601 UTC.

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;

-- 1. Polymorphic Actors: thống nhất Human, Agent Role và System Gate trong Room Feed & @mention
CREATE TABLE actors (
  id                 TEXT PRIMARY KEY,              -- vd: "act_human_owner", "act_role_ba", "act_sys_jev"
  kind               TEXT NOT NULL,                 -- human | agent | system
  slug               TEXT NOT NULL UNIQUE,          -- vd: "you", "ba", "sa", "muse_dev", "jev"
  display_name       TEXT NOT NULL,
  runtime_profile_id TEXT,                          -- trỏ tới configs/runtime-profiles.yaml (nếu kind='agent')
  created_at         TEXT NOT NULL
);

-- 2. Phòng tác chiến (hỗ trợ Single Room & Batch Parent -> Child Rooms + Worktree mode)
CREATE TABLE rooms (
  id                 TEXT PRIMARY KEY,              -- vd: "rm_01J..."
  parent_room_id     TEXT REFERENCES rooms(id) ON DELETE CASCADE,
  batch_order        INTEGER NOT NULL DEFAULT 0,    -- thứ tự chạy tuần tự trong Batch
  playbook_id        TEXT NOT NULL,                 -- vd: "project-deal-proposal" | "spec-driven-code-factory"
  title              TEXT NOT NULL,
  status             TEXT NOT NULL,                 -- INTAKE | RUNNING | WAITING_HITL | APPROVED | MERGED | FAILED
  workspace_mode     TEXT NOT NULL DEFAULT 'scratch_ro', -- scratch_ro | git_worktree
  repo_path          TEXT,                          -- đường dẫn repo local (nếu dùng LocalRepoAdapter)
  base_branch        TEXT DEFAULT 'main',
  branch_name        TEXT,                          -- vd: "feat/iss-2-character-progression"
  worktree_path      TEXT,                          -- vd: "/repo/.worktrees/iss-2-..."
  isolated_git_meta  INTEGER NOT NULL DEFAULT 0,    -- 1 nếu bật fallback isolatedGitMetadata
  external_ref_type  TEXT,                          -- local_repo | github_issue | github_pr | ncc_crm_deal | manual
  external_ref_id    TEXT,                          -- vd: "42" hoặc "owner/repo#15"
  mezon_channel_id   TEXT,
  mework_job_id      TEXT,
  context_meta_json  TEXT NOT NULL DEFAULT '{}',
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL
);

-- 3. Kho bằng chứng gốc bất biến theo snapshot của Room [ev:...]
CREATE TABLE evidence_items (
  id                 TEXT PRIMARY KEY,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  ev_key             TEXT NOT NULL,                 -- vd: "ev:crm_deal", "ev:mezon_482", "ev:tdah_canon"
  source_kind        TEXT NOT NULL,                 -- repo_doc | github_issue | crm_deal | mezon_msg | cv_raw | attachment | user_note
  title              TEXT NOT NULL,
  source_url         TEXT,
  content_text       TEXT NOT NULL,
  sha256             TEXT NOT NULL,
  metadata_json      TEXT NOT NULL DEFAULT '{}',
  created_at         TEXT NOT NULL,
  UNIQUE(room_id, ev_key)
);

-- 4. Lượt chạy DAG (kèm Resume Cursor để khôi phục chính xác sau crash/restart)
CREATE TABLE runs (
  id                 TEXT PRIMARY KEY,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  trigger_kind       TEXT NOT NULL,                 -- INITIAL_DAG | MENTION_REVISION | MANUAL_STAGE | BATCH_CHILD | RESUME
  trigger_prompt     TEXT,
  status             TEXT NOT NULL,                 -- RUNNING | WAITING_HITL | FINISHING_EARLY | COMPLETED | FAILED | CANCELLED
  current_stage_id   TEXT,
  resume_cursor_json TEXT NOT NULL DEFAULT '{}',    -- {"stage_id": "...", "outer_loop": 1, "inner_loop": 2, "completed_nodes": [...]}
  started_at         TEXT NOT NULL,
  finished_at        TEXT
);

-- 5. Kết quả logic của từng Node/Stage trong DAG (tách khỏi chi tiết retry từng lần gọi CLI)
CREATE TABLE stage_executions (
  id                 TEXT PRIMARY KEY,
  run_id             TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  stage_id           TEXT NOT NULL,
  stage_kind         TEXT NOT NULL,                 -- parallel_task | sequential | review_loop | command_gate | decision_gate | hitl_gate
  outer_loop_index   INTEGER NOT NULL DEFAULT 0,    -- vòng ngoài (vd: Design -> Impl -> BalanceSim)
  inner_loop_index   INTEGER NOT NULL DEFAULT 0,    -- vòng trong (vd: Impl <-> dotnet test)
  role_id            TEXT,
  actor_id           TEXT REFERENCES actors(id),
  status             TEXT NOT NULL,                 -- PENDING | RUNNING | SUCCEEDED | FAILED | SKIPPED | EARLY_FINISHED
  gate_verdict_json  TEXT,                          -- kết quả System 0 / System 1 (exit_code hoặc route/confidence)
  citations_json     TEXT NOT NULL DEFAULT '[]',
  missing_cites_json TEXT NOT NULL DEFAULT '[]',
  started_at         TEXT NOT NULL,
  finished_at        TEXT
);

-- 6. Execution Attempt Lineage (mỗi StageExecution có 1..N attempts khi fallback 429/timeout/repair)
CREATE TABLE execution_attempts (
  id                 TEXT PRIMARY KEY,
  stage_exec_id      TEXT NOT NULL REFERENCES stage_executions(id) ON DELETE CASCADE,
  run_id             TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  attempt_number     INTEGER NOT NULL,              -- 1, 2, 3...
  profile_id         TEXT NOT NULL,                 -- vd: "muse_coder" -> attempt 2: "omp_coder"
  executor_type      TEXT NOT NULL,                 -- api | claude | agy | opencode | pi | codex | muse | omp | cmd | jev
  model_name         TEXT,
  worker_id          TEXT NOT NULL DEFAULT 'local', -- "local" hoặc ID của remote `workmesh worker`
  fallback_reason    TEXT,                          -- vd: "rate_limit_429" | "timeout" | "json_repair"
  attempt_token_hash TEXT,                          -- SHA-256 của scoped token dùng cho `workmesh step`
  exit_code          INTEGER,
  status             TEXT NOT NULL,                 -- RUNNING | SUCCEEDED | FAILED | TIMED_OUT | CANCELLED
  raw_output_text    TEXT,
  structured_json    TEXT,
  duration_ms        INTEGER NOT NULL DEFAULT 0,
  input_tokens       INTEGER NOT NULL DEFAULT 0,
  output_tokens      INTEGER NOT NULL DEFAULT 0,
  cost_usd           REAL NOT NULL DEFAULT 0,
  error_message      TEXT,
  started_at         TEXT NOT NULL,
  finished_at        TEXT,
  UNIQUE(stage_exec_id, attempt_number)
);

-- 7. Nhật ký System 1 Decision Gate (Jev hoặc Fallback Evaluator)
CREATE TABLE decision_gate_logs (
  id                 TEXT PRIMARY KEY,
  stage_exec_id      TEXT NOT NULL REFERENCES stage_executions(id) ON DELETE CASCADE,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  provider           TEXT NOT NULL,                 -- "jev" | "fallback_flash"
  state_hash         TEXT NOT NULL,
  state_tokens_est   INTEGER NOT NULL DEFAULT 0,
  long_context_used  INTEGER NOT NULL DEFAULT 0,    -- 1 nếu bật TypeSafe-Danger-Zone-Long-Context: true
  questions_json     TEXT NOT NULL,                 -- danh sách câu noul / choice / score
  answers_json       TEXT NOT NULL,                 -- xác suất + confidence trả về
  chosen_route       TEXT NOT NULL,                 -- branch đích được chọn (vd: "frame3_dotnet_dev")
  min_confidence     REAL NOT NULL DEFAULT 0,
  latency_ms         INTEGER NOT NULL DEFAULT 0,
  input_tokens       INTEGER NOT NULL DEFAULT 0,
  cost_usd           REAL NOT NULL DEFAULT 0,
  created_at         TEXT NOT NULL
);

-- 8. Dòng chat chung trong Room (Human + Agent + System Gates)
CREATE TABLE room_messages (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  run_id             TEXT,
  stage_exec_id      TEXT,
  actor_id           TEXT NOT NULL REFERENCES actors(id),
  author_badge       TEXT,                          -- vd: "muse (fallback: omp)" | "jev · 92% conf"
  summary_md         TEXT NOT NULL,
  mentions_json      TEXT NOT NULL DEFAULT '[]',
  created_via        TEXT NOT NULL DEFAULT 'runtime', -- runtime | workmesh_step | human_ui | mework
  created_at         TEXT NOT NULL
);

-- 9. Sản phẩm theo phiên bản (Proposal, Enriched CV, OpenSpec Design)
CREATE TABLE artifacts (
  id                 TEXT PRIMARY KEY,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  run_id             TEXT NOT NULL,
  artifact_key       TEXT NOT NULL,
  version            INTEGER NOT NULL,
  title              TEXT NOT NULL,
  format             TEXT NOT NULL DEFAULT 'markdown',
  content_md         TEXT NOT NULL,
  base_ev_key        TEXT,
  git_sha            TEXT,                          -- commit SHA nếu sản xuất trên git_worktree
  produced_by_actor  TEXT NOT NULL REFERENCES actors(id),
  change_note        TEXT,
  created_at         TEXT NOT NULL,
  UNIQUE(room_id, artifact_key, version)
);

-- 10. Sổ phản biện (DebateLedger + Human Verdict để tính Model ROI)
CREATE TABLE debate_findings (
  id                 TEXT PRIMARY KEY,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  run_id             TEXT NOT NULL,
  artifact_key       TEXT NOT NULL,
  artifact_version   INTEGER NOT NULL,
  raised_by_role     TEXT NOT NULL,
  raised_by_model    TEXT,
  target_role        TEXT NOT NULL,
  target_model       TEXT,
  severity           TEXT NOT NULL,                 -- HALLUCINATION | MUST_FIX | RISK | JUDGMENT_CALL
  title              TEXT NOT NULL,
  critique_md        TEXT NOT NULL,
  evidence_keys_json TEXT NOT NULL DEFAULT '[]',
  option_a_label     TEXT,
  option_b_label     TEXT,
  status             TEXT NOT NULL,                 -- OPEN | FIXED | REJECTED_WITH_REASON | NEEDS_HITL | RESOLVED_BY_HITL
  human_verdict      TEXT,                          -- ACCEPTED | DISMISSED | OVERRIDDEN (feed cho ROI Matrix)
  resolution_note    TEXT,
  resolved_in_ver    INTEGER,
  created_at         TEXT NOT NULL,
  updated_at         TEXT NOT NULL
);

-- 11. Quyết định HITL & Nhật ký Sync ra hệ thống đích
CREATE TABLE hitl_decisions (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  room_id            TEXT NOT NULL REFERENCES rooms(id) ON DELETE CASCADE,
  decision_kind      TEXT NOT NULL,                 -- JUDGMENT_PICK | TARGETED_REVISION | APPROVE_SYNC | FINDING_VERDICT
  finding_id         TEXT,
  chosen_option      TEXT,
  note               TEXT,
  sync_result_json   TEXT,
  created_at         TEXT NOT NULL
);

-- 12. Trạng thái Worker Daemon phân tán (cho `workmesh worker` qua Tailscale)
CREATE TABLE workers (
  id                 TEXT PRIMARY KEY,              -- vd: "wkr_x300", "wkr_wsl"
  display_name       TEXT NOT NULL,
  endpoint_url       TEXT,                          -- NULL nếu InProcessWorker
  capabilities_json  TEXT NOT NULL DEFAULT '[]',    -- danh sách CLI khả dụng: ["claude","agy","dotnet"]
  status             TEXT NOT NULL,                 -- ONLINE | BUSY | OFFLINE
  last_heartbeat_at  TEXT NOT NULL
);
```

### View SQL: Model Friction & ROI Matrix (Mini-WrongTrace cho Debate & Attempt)

```sql
CREATE VIEW v_model_friction_roi AS
WITH reviewer_spend AS (
  SELECT
    se.room_id,
    COALESCE(ea.model_name, ea.executor_type) AS model_key,
    SUM(ea.cost_usd)                          AS total_cost_usd
  FROM execution_attempts ea
  JOIN stage_executions se ON se.id = ea.stage_exec_id
  GROUP BY se.room_id, model_key
)
SELECT
  COALESCE(df.raised_by_model, 'unknown') AS reviewer_model,
  COALESCE(df.target_model, 'unknown')    AS author_model,
  COUNT(*)                                AS total_findings,
  SUM(CASE WHEN df.severity IN ('HALLUCINATION','MUST_FIX')
            AND COALESCE(df.human_verdict, df.status) IN ('ACCEPTED','FIXED','RESOLVED_BY_HITL')
           THEN 1 ELSE 0 END)             AS accepted_critical_count,
  SUM(CASE WHEN df.status = 'REJECTED_WITH_REASON' OR df.human_verdict = 'DISMISSED'
           THEN 1 ELSE 0 END)             AS friction_rejected_count,
  ROUND(
    1.0 * SUM(CASE WHEN df.status = 'REJECTED_WITH_REASON' OR df.human_verdict = 'DISMISSED'
                   THEN 1 ELSE 0 END) / MAX(COUNT(*), 1), 3
  )                                       AS friction_rate,
  ROUND(
    COALESCE(SUM(DISTINCT rs.total_cost_usd), 0), 4
  )                                       AS reviewer_cost_usd,
  ROUND(
    CASE WHEN COALESCE(SUM(DISTINCT rs.total_cost_usd), 0) > 0
         THEN SUM(CASE WHEN df.severity IN ('HALLUCINATION','MUST_FIX')
                        AND COALESCE(df.human_verdict, df.status) IN ('ACCEPTED','FIXED','RESOLVED_BY_HITL')
                       THEN 1 ELSE 0 END) / SUM(DISTINCT rs.total_cost_usd)
         ELSE 0 END, 2
  )                                       AS accepted_critical_per_usd
FROM debate_findings df
LEFT JOIN reviewer_spend rs
  ON rs.room_id = df.room_id AND rs.model_key = df.raised_by_model
GROUP BY df.raised_by_model, df.target_model;
```

---

## 4. Runtime Profiles, Skills & 3-Tier Playbook YAML DSL

### 4.1. `configs/runtime-profiles.yaml` (Tách Harness khỏi Playbook)

```yaml
# configs/runtime-profiles.yaml
evaluators:
  jev:
    base_url: "https://api.typesafe.ai/v1"
    api_key_env: "TYPESAFE_JEV_API_KEY"
    timeout_ms: 8000
    max_state_tokens: 64000
    max_question_tokens: 32000
    allow_long_context_262k: false
    fallback_profile: "flash_api"

permission_presets:
  read_only_scratch:
    read: auto
    write_worktree: deny
    external_write: deny
    destructive: deny
  worktree_coder:
    read: auto
    write_worktree: auto
    external_write: confirm     # Ghi CRM/GitHub/Merge main chờ Approve
    destructive: deny           # Cấm push --force, sửa .env, sửa tay openspec/specs

profiles:
  deepseek_flash:
    executor: api
    provider: openai_compatible
    base_url: "https://api.deepseek.com/v1"
    api_key_env: "DEEPSEEK_API_KEY"
    model: "deepseek-chat"
    permissions: read_only_scratch
    skills: [citation-discipline]

  agy_pro:
    executor: agy
    binary: "/home/mrdnd/.local/bin/agy"
    model: "gemini-pro"
    permissions: worktree_coder
    timeout_sec: 900
    skills: [citation-discipline]

  agy_flash:
    executor: agy
    binary: "/home/mrdnd/.local/bin/agy"
    model: "gemini-flash"
    permissions: read_only_scratch
    timeout_sec: 300

  claude_reviewer:
    executor: claude
    binary: "/home/mrdnd/.local/state/omarchy/agent-accounts/bin/claude"
    model: "sonnet"
    permissions: read_only_scratch
    timeout_sec: 600
    fallback: [codex_reviewer, deepseek_flash]
    skills: [adversarial-reviewer, citation-discipline]

  codex_reviewer:
    executor: codex
    binary: "/home/mrdnd/.local/state/omarchy/agent-accounts/bin/codex"
    permissions: read_only_scratch
    timeout_sec: 600

  muse_coder:
    executor: muse
    binary: "/home/mrdnd/.local/share/mise/shims/muse"
    unset_env: ["META_API_KEY"]   # Bắt buộc: ép chạy subscription quota, không đốt pay-as-you-go
    permissions: worktree_coder
    timeout_sec: 1200
    retry_on_signals: ["429", "rate limit", "rate_limit", "quota", "too many requests", "timeout"]
    fallback: [omp_coder]
    skills: [openspec-tdd-worker]

  omp_coder:
    executor: omp
    binary: "/home/mrdnd/.local/share/mise/shims/omp"
    max_time: "25m"
    permissions: worktree_coder
    timeout_sec: 1500
    skills: [openspec-tdd-worker]

  opencode_matcher:
    executor: opencode
    binary: "/usr/bin/opencode"
    permissions: read_only_scratch
    timeout_sec: 600

  pi_fast:
    executor: pi
    binary: "/usr/bin/pi"
    permissions: read_only_scratch
    timeout_sec: 480
```

### 4.2. Playbook 1 — `playbooks/project-deal-proposal.yaml` (và tóm tắt Playbook 2)

```yaml
# playbooks/project-deal-proposal.yaml
id: project-deal-proposal
name: Project Deal — BA/SA & Adversarial Proposal Review
workspace_mode: scratch_ro
evidence_profile: crm_project_deal

roles:
  ba:
    label: Business Analyst
    mention: "@ba"
    profile: deepseek_flash
  sa:
    label: Solution Architect
    mention: "@sa"
    profile: agy_pro
  presales:
    label: Presales Lead
    mention: "@presales"
    profile: agy_pro
    can_write_artifacts: [proposal, client_qa]
  reviewer:
    label: Adversarial Deal Reviewer
    mention: "@reviewer"
    profile: claude_reviewer      # Cross-model khác họ với BA/SA/Presales

stages:
  - id: discovery
    kind: parallel
    title: BA & SA Parallel Analysis
    tasks:
      - role: ba
        output_schema: analysis_note
        prompt: |
          Phân tích Business Goals, Actors, In/Out Scope, NFRs từ Evidence Pack.
          Mọi dữ kiện bắt buộc dẫn [ev:...]; giả định chưa có nguồn ghi rõ dưới mục ASSUMPTION.
      - role: sa
        output_schema: analysis_note
        prompt: |
          Đề xuất Kiến trúc giải pháp, Tích hợp, Stack, Trade-offs và Effort thô theo module [ev:...].

  - id: draft_proposal
    kind: sequential
    depends_on: [discovery]
    role: presales
    produces_artifact: proposal
    output_schema: artifact_draft
    prompt: |
      Tổng hợp @ba, @sa, Rate Card và Quotes thành Proposal v1: Executive Summary,
      Solution Overview, WBS theo Phase/Role, Timeline, Resource Plan, Assumptions, Client Q&A.

  - id: proposal_risk_gate
    kind: decision_gate
    depends_on: [draft_proposal]
    provider: jev
    state_from: ["artifacts.proposal", "evidence.crm_deal", "evidence.crm_quotes"]
    questions:
      - id: has_rate_card_gap
        kind: noul
        prompt: "Proposal có bỏ sót hạng mục chi phí/quote hoặc cam kết timeline phi thực tế so với deal gốc không?"
      - id: deal_risk_level
        kind: score
        scale: ["low", "medium", "high", "critical"]
        prompt: "Mức độ rủi ro thương mại & phạm vi của bản Proposal hiện tại?"
    routes:
      - default: review_and_fix   # Đính kèm verdict Jev vào context cho Reviewer soi trúng đích

  - id: review_and_fix
    kind: review_loop
    depends_on: [proposal_risk_gate]
    max_loops: 1                  # Trần cứng hệ thống <= 3
    reviewer_role: reviewer
    author_role: presales
    target_artifact: proposal
    reviewer_receives_raw_evidence: true
    trigger_loop_on_severities: [HALLUCINATION, MUST_FIX]

  - id: hitl_approval
    kind: hitl_gate
    depends_on: [review_and_fix]
    auto_verify_diff_on_mention: true
    requires_explicit_approval_for: [crm_write_back, mezon_notify]
```

**Tóm tắt Playbook 2 (`playbooks/resource-cv-enrich.yaml`):** Dùng chung `workspace_mode: scratch_ro` với 3 role (`presales` → `deepseek_flash`, `resource_mgr` → `opencode_matcher`, `hr_ta` → `claude_reviewer`) qua các stage: `profile_requirements` → `match_pool` → `enrich_cv` *(hard constraint: cấm bịa, gắn `[NEED_VERIFY]`)* → `hr_audit_loop` (`REVIEW_LOOP`, `max_loops: 1`, đối chiếu 3 chiều *Yêu cầu khách × CV gốc × CV Enrich* + sinh `interview_kit`) → `hitl_approval` *(Side-by-Side Diff CV gốc ↔ Enrich)*.

### 4.3. Playbook 3 — `playbooks/spec-driven-code-factory.yaml` (Standalone TDAH / OSS)

```yaml
# playbooks/spec-driven-code-factory.yaml
id: spec-driven-code-factory
name: Spec-Driven Code & Game Factory (Worktree + Jev 3-Tier Loop)
workspace_mode: git_worktree
batch:
  mode: sequential_children       # Khung sau kế thừa `main` sau khi Khung trước merge
  intake_adapter: local_repo

roles:
  lore_researcher:
    label: Domain & Web Researcher
    mention: "@researcher"
    profile: agy_flash
  data_extractor:
    label: Static Catalog Extractor
    mention: "@extractor"
    profile: omp_coder
  game_designer:
    label: Game Designer & OpenSpec Architect
    mention: "@designer"
    profile: agy_pro
  dotnet_dev:
    label: Pure .NET TDD Engineer
    mention: "@dev"
    profile: muse_coder           # Primary Muse (unset META_API_KEY) -> Auto-fallback OMP
  balance_qa:
    label: Monte Carlo Balance QA
    mention: "@qa"
    profile: omp_coder

stages:
  - id: research
    kind: sequential
    when: "item.needs_research == true"
    role: lore_researcher
    prompt: "Tra cứu tư liệu gốc và xuất `docs/research/{{item.change_id}}.md` [ev:...]."

  - id: extract_data
    kind: sequential
    when: "item.needs_heavy_data_extract == true"
    role: data_extractor
    prompt: "Bóc bảng thông số tĩnh ra `data/*.json` theo schema chuẩn."

  - id: design_to_balance_loop
    kind: loop_group
    max_loops: 3
    stages:
      - id: design_spec
        kind: sequential
        role: game_designer
        produces_artifact: openspec_design
        prompt: |
          Tự chốt công thức kèm `### [DECISION LOG]` trong `openspec/changes/{{item.change_id}}/design.md`.
          Feedback vòng trước (nếu có): {{loop.feedback}}.

      - id: gate_openspec
        kind: command_gate
        cmd: "openspec validate {{item.change_id}}"
        on_fail: retry_stage(design_spec)

      - id: impl_inner_loop
        kind: loop_group
        max_loops: 3
        stages:
          - id: implement_tdd
            kind: sequential
            role: dotnet_dev
            prompt: |
              Code Pure C# (`src/TDAH.Domain`, 0 external deps) & xUnit TDD theo `openspec/changes/{{item.change_id}}/`.
              Feedback: {{loop.feedback}}.

          - id: gate_dotnet_test
            kind: command_gate
            cmd: "dotnet test --nologo --verbosity minimal"
            on_pass: break_inner_loop
            on_fail: next

          - id: triage_test_fail
            kind: decision_gate
            provider: jev
            state_from: ["gate_dotnet_test.stderr", "gate_dotnet_test.stdout_tail", "git.diff_stat", "artifacts.openspec_design"]
            questions:
              - id: root_cause
                kind: choice
                prompt: "Nguyên nhân chính làm `dotnet test` thất bại?"
                options:
                  code_bug: "Lỗi compile C#, bug logic trong Domain hoặc test xUnit viết sai"
                  spec_flaw: "Công thức hoặc yêu cầu trong design.md mâu thuẫn/thiếu định nghĩa"
                  env_error: "Lỗi môi trường SDK, thiếu tool hoặc file lock"
              - id: safe_auto_retry
                kind: noul
                prompt: "Lỗi này có rõ ràng để agent tự sửa không cần hỏi người dùng?"
            routes:
              - when: "root_cause == 'code_bug' && min_confidence >= 0.70 && safe_auto_retry >= 0.65"
                goto: continue_inner_loop(implement_tdd)     # Chỉ chạy lại Muse/OMP, 0 tốn token AGY Pro
              - when: "root_cause == 'spec_flaw' && min_confidence >= 0.70"
                goto: continue_outer_loop(design_spec)       # Vòng ngoài về Game Designer
              - default: escalate_hitl

      - id: balance_sim
        kind: sequential
        when: "item.needs_balance_sim == true"
        role: balance_qa
        output_schema: balance_report
        prompt: "Chạy `dotnet run --project tests/TDAH.BalanceSim` >= 2000 trận, xuất `docs/reports/{{item.change_id}}.md`."

      - id: gate_balance_kpi
        kind: command_gate
        when: "item.needs_balance_sim == true"
        cmd: "workmesh step assert-json --file docs/reports/{{item.change_id}}.kpi.json --expr 'win_rate_min >= 0.38 && win_rate_max <= 0.62 && overflow == false'"
        on_fail: continue_outer_loop(design_spec)

  - id: pre_merge_confidence
    kind: decision_gate
    provider: jev
    state_from: ["artifacts.openspec_design", "git.diff_summary", "evidence.tdah_canon"]
    questions:
      - id: matches_canon
        kind: noul
        prompt: "Các công thức và hằng số có nhất quán với tài liệu canon gốc không?"
      - id: hardcoded_constants
        kind: noul
        prompt: "Có dấu hiệu hardcode hằng số cân bằng trong C# thay vì đọc từ data/*.json không?"
    routes:
      - when: "matches_canon >= 0.85 && hardcoded_constants <= 0.20"
        goto: archive_and_merge
      - default: hitl_approval

  - id: archive_and_merge
    kind: command_gate
    cmd: "openspec archive {{item.change_id}} --yes && git -C {{room.repo_path}} merge --no-ff {{room.branch_name}} && dotnet test --nologo"
```

### 4.4. Validator, Citation, `@Mention`, Crash Resume & Graceful Finish
- **DAG & Policy Validator (`internal/playbook`):** Kiểm tra trùng `id`, cycle trong `depends_on`, ép cứng `max_loops <= 3`, validate `role` & `profile` tồn tại trong `runtime-profiles.yaml`, và chặn YAML chứa rule ghi ngoài mà không qua `hitl_gate`.
- **Citation Validator (`internal/debate`):** Quét regex `\[(ev:[a-z0-9_-]+)\]` trên mọi output & finding, đối chiếu bảng `evidence_items`: trích dẫn hợp lệ lưu `citations_json`, mã bịa lưu `missing_cites_json` và gắn cảnh báo trên UI.
- **Crash-Resumable Execution (`ResumeCursor`):** Trước mỗi node và sau mỗi attempt, `DagRunner` ghi checkpoint nguyên tử vào `runs.resume_cursor_json` (gồm `stage_id`, `outer_loop`, `inner_loop`, `completed_nodes`). Khi `workmesh serve` khởi động lại hoặc user gọi `POST /api/rooms/:id/runs/:runId/resume`, engine khôi phục đúng node dở dang và skip toàn bộ node đã `SUCCEEDED`.
- **Graceful Finish (`requestFinish`):** Khi nhận `POST /api/rooms/:id/runs/:runId/finish-early` hoặc chạm 85% thời gian timeout trần, runtime tạo file cờ `.workmesh/FINISH_REQUESTED` và bơm tín hiệu nhẹ yêu cầu agent gọi `workmesh step` xả toàn bộ kết quả hiện có trong grace window `15s` trước khi hủy child process.

---

## 5. Execution Plane (`internal/gate`, `internal/executor`, `internal/worker`, `workmesh step`)

### 5.1. Interfaces lõi (Go)

```go
// internal/executor/ports.go
type RoleExecutor interface {
    Type() string
    Execute(ctx context.Context, req ExecutionRequest, onDelta func(string)) (ExecutionResult, error)
}

// internal/gate/ports.go
type EvaluatorProvider interface {
    Name() string
    Evaluate(ctx context.Context, req EvalRequest) (EvalResponse, error)
}

// internal/worker/ports.go
type WorkerTransport interface {
    DispatchAttempt(ctx context.Context, req WorkerDispatchRequest) (WorkerDispatchResult, error)
    Health(ctx context.Context) (WorkerHealth, error)
}
```

### 5.2. `.workmesh/context.json` & `workmesh step` Helper CLI (~3ms)
Thay vì chỉ phụ thuộc vào regex bắt JSON từ stdout dễ vỡ của CLI agents, Workmesh cấp sẵn cho mọi CLI attempt:
1. File `.workmesh/context.json` trong thư mục làm việc của stage (chứa `room_id`, `run_id`, `attempt_id`, `server_url`, `attempt_token` scoped theo attempt, đường dẫn `evidence/`, danh sách `ev_key` hợp lệ).
2. Agent gọi thẳng binary `workmesh step` (nhiều subcommand startup ~3ms gọi vào loopback HTTP `/api/rooms/:id/step/*` bằng `Authorization: Bearer <attempt_token>`):
   - `workmesh step post-message --summary "..." --mentions "@sa,@presales"`
   - `workmesh step add-finding --severity MUST_FIX --artifact proposal --evidence ev:crm_quotes --title "..." --critique-file body.md`
   - `workmesh step write-artifact --key proposal --file proposal.md --note "Fix WBS timeline"`
   - `workmesh step resolve-finding --id fnd_01 --status FIXED --in-version 2 --note "..."`
   - `workmesh step list-evidence` *(trả JSON danh sách `[ev:...]` để agent không bịa key)*
   - `workmesh step assert-json --file <path> --expr <cond>` *(dùng cho `command_gate` System 0)*
3. **Chuỗi Fallback Extraction (nếu agent không gọi `workmesh step`):** Đọc `.workmesh/output.json` → trích khối JSON cuối từ assistant message → nếu vẫn sai schema, gọi 1 pass `flash_api` để sửa JSON.

### 5.3. Ma trận 7 CLI Harnesses + Direct API (Đã xác minh trên `x300`)

| Executor | Binary thực tế trên `x300` | Headless Arguments | Cơ chế kiểm soát |
| :--- | :--- | :--- | :--- |
| `claude` | `/home/mrdnd/.local/state/omarchy/agent-accounts/bin/claude` | `-p <prompt> --dangerously-skip-permissions [--model <m>] --output-format stream-json --verbose` | Parse NDJSON delta + timeout kill PGID |
| `agy` | `/home/mrdnd/.local/bin/agy` | `-p <prompt> --dangerously-skip-permissions [--model <m>] --output-format stream-json` | Parse NDJSON delta + timeout |
| `opencode` | `/usr/bin/opencode` | `run [--model <m>] --format json <prompt>` | JSON line stream |
| `codex` | `/home/mrdnd/.local/state/omarchy/agent-accounts/bin/codex` | `exec [--model <m>] --json <prompt>` | JSON event stream |
| `pi` | `/usr/bin/pi` | `-p --mode json [--model <m>] <prompt>` | JSON event stream |
| `muse` | `/home/mrdnd/.local/share/mise/shims/muse` | `exec --json [--model <m>] --prompt-file .workmesh/PROMPT.md` | **`unset_env: ["META_API_KEY"]`** ép dùng subscription |
| `omp` | `/home/mrdnd/.local/share/mise/shims/omp` | `-p --mode json --no-title [--max-time <d>] [--model <m>] [--output-schema <file>] <prompt>` | JSON mode + strict `--output-schema` |
| `api` | Built-in Go `net/http` | OpenAI `/chat/completions` & Anthropic `/v1/messages` SSE | Auto stream-recovery & backoff |

**FallbackChain (`internal/executor/fallback.go`):** Mỗi lần spawn fail, matcher kiểm tra exit code + regex `retry_on_signals` (`429`, `rate limit`, `rate_limit`, `quota`, `too many requests`, `5-hour`, `weekly limit`, timeout exit `124`) → tự động tạo `execution_attempts` kế tiếp với profile trong `fallback[]` và ghi `fallback_reason`.

### 5.4. System 1 `JevClient` (`internal/gate/jev.go` — ~80 dòng Go thuần)
- Giao tiếp trực tiếp API của **TypeSafe Jev** qua Go `net/http` (không cần kéo SDK ngoài).
- Hỗ trợ đủ 3 primitive:
  - `noul`: trả float `0.0–1.0` (xác suất "Yes").
  - `choice`: tối đa 255 phương án không thứ tự, trả winning option + phân phối xác suất + `confidence`.
  - `score`: thang 2–10 mức có thứ tự, trả weighted score + level probabilities + `confidence`.
- **Chi phí & Context Budget:**
  - Nạp `state` đúng **1 lần cho cả batch câu hỏi** (`$0.042 / 1M input tokens`, **output free**), ghi đầy đủ vào `decision_gate_logs`.
  - Trimmer tự động cắt state an toàn dưới **64k tokens/request** (**32k/question**). Chỉ gửi header `TypeSafe-Danger-Zone-Long-Context: true` (mở trần **262k**) nếu Playbook bật cờ `allow_long_context: true`.
- **FallbackLLMEvaluator:** Nếu Jev hết hạn mức hoặc lỗi mạng, tự chuyển sang `flash_api` với JSON Schema ép trả cùng struct `EvalResponse` (`chosen_route`, `min_confidence`).

### 5.5. Workspace Isolation Modes (`scratch_ro` vs `git_worktree`)
1. **Mode 1 — `scratch_ro` (Deal / Proposal / CV / Text Review):**
   - Tạo `data/workspaces/<roomId>/<attemptId>/` chứa thư mục chỉ-đọc `evidence/` và `inputs/`, cùng `.workmesh/`. Tuyệt đối không đặt `cwd` vào source code của repo nào.
2. **Mode 2 — `git_worktree` (Spec-Driven Code / Game Factory / GitHub OSS):**
   - Với repo remote (GitHub): duy trì **bare repo cache** tại `data/bare-repos/<repo-slug>.git` (`git fetch --prune` trước run).
   - Với repo local hoặc bare cache: tạo worktree riêng tại `.worktrees/<change_id>` (hoặc `data/worktrees/<roomId>/`) trên nhánh `feat/<change_id>`.
   - **`isolatedGitMetadata` Fallback:** Nếu một số sandbox CLI chặn ghi vào `.git/worktrees` ở thư mục cha bên ngoài worktree, Workmesh tự động chuyển sang chế độ clone nhẹ/metadata git độc lập nằm trọn trong worktree (`isolated_git_meta = 1`) để agent vẫn chạy `git status`/`git diff`/`git commit` bình thường mà không bị sandbox block.

### 5.6. Control Plane ↔ Worker Seam (`workmesh worker`)
- **Phase 1 mặc định (`InProcessWorker`):** `workmesh serve` chạy worker pool ngay trong process bằng goroutines, gọi qua interface `WorkerTransport`.
- **Phase 2 mở rộng (`workmesh worker` Daemon):** Chạy `workmesh worker --server http://100.76.162.19:3090 --capabilities claude,dotnet` trên máy phụ (ví dụ giữa `x300` và `wsl` qua Tailscale) để san tải hoặc chạy agent cần tool riêng của máy đó. Server điều phối bằng hàng đợi SQLite + heartbeat trên bảng `workers`.

---

## 6. Hợp đồng Adapters & Tích hợp hệ thống ngoài (`internal/adapter`)

Tất cả adapter implement 2 interface tùy chọn `EvidenceAdapter` và `ActionAdapter`:

1. **`LocalRepoAdapter` (Core Standalone — Phase 1):**
   - Đọc cấu trúc repo local, git status/log/diff, và danh sách spec/docs.
   - Gọi `DocNormalizer` chuyển tự động `.doc` (Word cũ) / `.docx` / `.pdf` sang `.md`/`.txt` kèm mục lục để bơm vào `evidence_items`.
   - Quản lý vòng đời worktree, commit sau mỗi Frame, merge `--no-ff` vào nhánh đích khi gate/approval đạt.
2. **`GitHubAdapter` (Phase 1 cơ bản → Phase 2 đầy đủ):**
   - Dùng `gh` CLI (đã cài sẵn `/usr/bin/gh`) hoặc GitHub REST API: lấy danh sách/nội dung Issue & PR comment thành `[ev:gh_issue_#]`, tạo label/issue cho Batch Factory, đăng summary comment sạch và đóng Issue sau khi qua gate/`Approve`.
3. **`NccCrmAdapter` (Optional — Phase 1):**
   - Xác thực `Authorization: Bearer <CRM_API_TOKEN>`.
   - Endpoints đọc đã xác minh trên `/home/mrdnd/src/ncc-crm-v2`: `GET /deals/:id`, `/deals/:id/quotes`, `/deal-resource-requests`, `/rate-cards`, `/rate-cards/resolve`, `/employees`, `/skills/batch`, `/comments?entityType=deal&entityId=:id`, `/attachments/download/:id`, `/mezon/targets?entityType=deal&entityId=:id`.
   - *Gap đã ghi nhận:* `ncc-crm-v2` chưa có endpoint GET raw cho `mezon_message_logs` (route `POST /mezon/summary/sync/:dealId` hiện chỉ là placeholder). Workmesh giải quyết bằng cách nhận `mezonMessages[]` qua payload từ `mework` (đọc từ MCP `:3179`) hoặc cho dán/upload trực tiếp ở Web UI.
   - Endpoints ghi (**chỉ chạy sau `POST /api/rooms/:id/approve`**): `POST /comments`, `POST /attachments/deal/:id`. Hỗ trợ `CRM_MOCK_MODE=true` bằng fixture JSON khi dev/test offline.
4. **`CvPoolAdapter` (Optional — Phase 1):**
   - Hỗ trợ đồng thời 3 nguồn: thư mục/NAS local (`WORKMESH_CV_DIR`, quét `.md/.txt/.pdf/.docx`), attachments nhân sự từ CRM, và upload trực tiếp trên UI.
5. **`MeworkAdapter` & `integrations/mework-extension/` (Optional — Phase 2):**
   - Cài đặt sạch tại `wsl:~/src/mezon-assistant/extensions/workmesh/` theo `Plugin API v1` (`extensions/register.go`), không sửa core Mework:
     - Đón `deal.created` / `deal.stage.changed` từ CRM + kéo lịch sử thread Mezon → `POST /api/rooms` sang Workmesh.
     - Đón webhook `pipeline == "workmesh_hitl"` tại `POST /api/v1/webhook` (khớp `WebhookRequest` trong `internal/ingress/http.go`, verify HMAC-SHA256) → tạo Async Approval Card trên Mezon DM.
     - Đăng ký `workmesh_approve` và `workmesh_rework` qua `ctx.RegisterApprovalAction`.
   - Hỗ trợ đẩy OTLP HTTP JSON span (`service.name = "workmesh"`) sang `BLAZO_ENDPOINT` của `mework`.
6. **`MelloSyncAdapter` (Optional — Phase 3):**
   - Xuất 1 chiều summary & file Artifact sau Approval qua `mello-cli`/API (không dùng Mello làm control plane).

---

## 7. HTTP REST API, SSE & Embedded React 19 UI

### 7.1. HTTP REST API (`workmesh serve` trên `:3090`)

| Method | Path | Chức năng |
| :--- | :--- | :--- |
| `GET` | `/api/health` | Trạng thái DB SQLite, kiểm tra availability của **7 CLIs** + `gh` + `Jev` + tình trạng kết nối CRM/Mework (nếu bật) |
| `GET` | `/api/runtime-profiles` | Danh sách profiles, permission presets, fallback chains & skills |
| `GET` | `/api/playbooks` | Danh sách Playbooks YAML đã validate |
| `GET` | `/api/crm/deals` | Proxy đọc danh sách Deal từ `ncc-crm-v2` (hoặc fixture nếu mock mode) |
| `GET` | `/api/rooms` | Danh sách Room (lọc `status`, `playbookId`, `parentRoomId`) |
| `POST` | `/api/rooms` | Tạo Single Room hoặc Batch Parent Room (`local_repo` / `github` / `crm_deal` / `manual`) |
| `GET` | `/api/rooms/:id` | Toàn bộ Room state: `actors`, `evidence`, `runs`, `executions`, `attempts`, `decisionGateLogs`, `messages`, `artifacts`, `debateFindings` |
| `POST` | `/api/rooms/:id/evidence` | Bổ sung file (`.md/.pdf/.docx/.doc`) hoặc ghi chú vào Evidence Pack |
| `POST` | `/api/rooms/:id/runs` | Chạy DAG mới hoặc chạy stage chỉ định |
| `POST` | `/api/rooms/:id/runs/:runId/resume` | Tiếp tục chạy từ `resume_cursor_json` sau crash/restart |
| `POST` | `/api/rooms/:id/runs/:runId/finish-early` | Kích hoạt **Graceful Finish** (`requestFinish`) |
| `POST` | `/api/rooms/:id/runs/:runId/cancel` | Hủy Run và thu hồi process group của attempt đang chạy |
| `GET` | `/api/rooms/:id/attempts` | Chi tiết Execution Attempt Lineage (token, latency, fallback reason, exit code) |
| `POST` | `/api/rooms/:id/step/{message,finding,artifact,resolve}` | Internal endpoints cho CLI `workmesh step` (xác thực `attempt_token`) |
| `POST` | `/api/rooms/:id/messages` | Gửi tin nhắn `@mention` HITL (tạo Revision Run nhắm đúng vai được tag) |
| `POST` | `/api/rooms/:id/decisions` | Lưu `Option A/B` và `human_verdict` (`ACCEPTED`/`DISMISSED`) cho finding |
| `POST` | `/api/rooms/:id/approve` | Chốt `APPROVED` và kích hoạt `ActionAdapter` (CRM / GitHub / Merge `main` / Mework) |
| `GET` | `/api/analytics/model-roi` | Trả về view `v_model_friction_roi` (bảng hiệu quả & tỷ lệ va chạm từng cặp model) |
| `POST/GET` | `/api/workers/{register,heartbeat,list}` | Quản lý `workmesh worker` từ xa (Tailscale) |

### 7.2. SSE Stream (`GET /api/rooms/:id/stream`)
Sự kiện real-time đẩy về React UI:
- `run.started`, `stage.started`, `attempt.started`, `attempt.fallback` *(hiển thị ngay badge chuyển từ `muse` sang `omp`)*, `agent.delta`, `gate.evaluated` *(hiển thị exit code của `command_gate` hoặc xác suất + confidence của `Jev`)*, `message.created`, `artifact.created`, `debate.updated`, `run.waiting_hitl`, `run.failed`, `run.completed`.

### 7.3. Embedded React 19 UI (`web/embed.go`)
- Build tĩnh bằng `bun run build` → `web/dist/` được Go nhúng trực tiếp thành binary duy nhất.
- **Debate Matrix & Verdict Controls:** Cho phép bấm chọn `Option A/B` cho `JUDGMENT_CALL` và đánh dấu `Accept` / `Dismiss` trên từng finding để tự động cập nhật bảng **Model Friction & ROI**.
- **Attempt Lineage Drawer & Jev Inspector:** Bấm vào bất kỳ node nào trên DAG Strip để xem log của từng Attempt (`attempt 1` fail `429` → `attempt 2` pass) và bảng phân phối xác suất của `Jev`.
- **Clipboard Fallback trên HTTP Tailscale:** Giữ helper fallback `execCommand('copy')` (đã kiểm chứng trên `sunshine-dsh`) để Copy Proposal / CV chạy trơn tru trên URL `http://100.76.162.19:3090`.

---

## 8. Bảo mật, Guardrails & Kế hoạch Kiểm thử

### 8.1. Guardrails
1. **Network Isolation:** Mặc định bind `127.0.0.1:3090`. Chỉ khi chạy `./start.sh --tailscale` mới bind đúng Tailscale IP (`100.76.162.19:3090`), không mở `0.0.0.0`.
2. **Scoped `attempt_token` cho `workmesh step`:** Mỗi attempt sinh ngẫu nhiên 1 token ngắn hạn có quyền ghi duy nhất vào `room_id`/`run_id` của chính nó qua loopback; token hết hiệu lực ngay khi attempt kết thúc.
3. **HMAC-SHA256 Webhook Auth:** Xác thực chữ ký header `X-Workmesh-Signature` giữa `mework` ↔ `workmesh`.
4. **No Unapproved Side-Effects:** Mọi adapter ghi ra ngoài (`CRM`, `GitHub`, `Mezon`) hoặc merge nhạy cảm khi có `hitl_approval` đều bị khóa ở tầng Go code (`permission_policy: confirm`) nếu chưa có bản ghi `APPROVE_SYNC` trong `hitl_decisions`. Mọi executor không bao giờ được truyền CRM JWT hay secret `.env` của hệ thống ngoài vào môi trường chạy agent (đồng thời áp `unset_env` như đã cấu hình cho `muse`).
5. **Loop & Cost Ceilings:** `max_loops <= 3` là luật cứng trong parser YAML; timeout mặc định từng CLI attempt `10–25 phút` (tổng Run timeout cấu hình được); Jev ép budget context `64k/32k` mặc định.

### 8.2. Kế hoạch Kiểm thử (Verification Plan)
1. **Build & Static Gate:**
   - `cd web && bun install && bun run build` → sinh `web/dist/`.
   - `go vet ./... && go build ./cmd/workmesh` → ra binary đơn `workmesh` chạy được `./workmesh doctor`.
2. **Go Unit Tests (`go test -race ./...`):**
   - `internal/playbook`: kiểm tra validator chặn cycle, chặn `max_loops > 3`, validate cả 3 YAML playbooks.
   - `internal/runtime`: test mock `DagRunner` cho `PARALLEL`, `REVIEW_LOOP`, `LOOP_GROUP` (chứng minh lỗi `inner_loop` không gọi lại node `outer_loop`), `MentionPlanner` (`@sa @presales` chỉ chạy 2 vai), `ResumeCursor` (ngắt context giữa chừng ở Stage 3 và resume pass), `GracefulFinish`.
   - `internal/gate`: mock HTTP server giả lập TypeSafe **Jev** kiểm tra `noul`/`choice`/`score`, tính cost `$0.042/1M input`, context trimming `64k/32k`, routing branch theo ngưỡng `confidence >= 0.70`, và kích hoạt `FallbackLLMEvaluator` khi Jev HTTP `503`.
   - `internal/executor`: test parser JSON/NDJSON cho cả 7 CLI (`claude`, `agy`, `opencode`, `codex`, `pi`, `muse`, `omp`), test **`unset_env` thực sự xóa `META_API_KEY`** khỏi child env của `muse`, test fallback khi `muse` trả `429` → `omp`, test `workmesh step` auth token & reject cross-room write.
   - `internal/debate`: test Citation Validator phát hiện `[ev:...]` thật vs giả, test view SQL `v_model_friction_roi` tính đúng `accepted_critical_per_usd`.
3. **Integration Tests (`modernc.org/sqlite` `:memory:`):**
   - Test đầy đủ HTTP routes + SSE streaming + `workmesh step` end-to-end trong Go `httptest.Server`.
   - Test `LocalRepoAdapter` tạo `git worktree` thật trên `t.TempDir()`, commit và merge `--no-ff` vào `main`, cộng nhánh fallback `isolatedGitMetadata`.
   - Test mock `NccCrmAdapter` & `MeworkAdapter` verify chữ ký HMAC-SHA256.
4. **E2E Smoke Tests thực tế:**
   - **Smoke 1 (Standalone Factory):** Chạy Playbook `spec-driven-code-factory` trên 1 repo `.NET` mẫu thu nhỏ có test cố tình fail lần 1 → chứng minh `command_gate` fail → **Jev** route `code_bug` về inner retry → pass `dotnet test` mà không gọi lại Design.
   - **Smoke 2 (Deal Proposal) & Smoke 3 (CV Enrich):** Chạy 2 playbook CRM với dữ liệu mẫu/thật, kiểm chứng chéo model trên `Debate Matrix`, Side-by-Side Diff và `@mention` revision `v2 → v3`.
