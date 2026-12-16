# TDAH Quickstart — Chạy 7 Khung Pure `.NET` + OpenSpec trên Workmesh

Runbook 3 bước để khởi tạo repo TDAH độc lập từ tài liệu thiết kế gốc (`.doc`/`.docx`/`.pdf`), nạp Batch 7 Khung theo đúng thứ tự phụ thuộc vào Playbook `spec-driven-code-factory`, và nghiệm thu trên Workbench `:3090`.

---

## Bước 1 — Khởi tạo Repo TDAH Pure `.NET` + OpenSpec (`scripts/tdah-init.sh`)

Chạy script từ thư mục `/home/mrdnd/src/workmesh`:

```bash
cd /home/mrdnd/src/workmesh
./scripts/tdah-init.sh /path/to/TDAH_Version1.01.doc /home/mrdnd/src/tdah-mezon-dotnet
```

Script thực hiện tự động:
1. **Chuẩn hóa tài liệu canon (`.doc`/`.docx`/`.pdf` → `.txt` + `TOC.md`):** Chạy `libreoffice --headless` (hoặc `pdftotext` / `antiword`), xuất bản text sạch vào `docs/source/` kèm mục lục dải dòng `docs/source/TOC.md` để agent đọc đúng section không tràn context.
2. **Scaffold Pure `.NET` + OpenSpec + `.agents/`:** Tạo `TDAH.sln`, `src/TDAH.Domain` (0 dependency ngoài, kèm `IGameClock`, `IGameRng`, `CatalogLoader`), `tests/TDAH.Domain.Tests`, `tests/TDAH.BalanceSim`, `openspec/{config.yaml,specs,changes}`, `AGENTS.md`, `.agents/rules/dotnet-engine.md`, `.agents/agents/*` và toàn bộ `.agents/skills/*`.
3. **Commit đầu tiên trên nhánh `main`:** Commit toàn bộ khung ban đầu để `git worktree` hoạt động ngay, kiểm tra `git remote get-url origin` an toàn (không fail khi repo chạy local/offline).

---

## Bước 2 — Khởi chạy Workmesh & Nạp Batch 7 Khung (`:3090`)

### 2.1. Bật Workmesh Server

```bash
cd /home/mrdnd/src/workmesh
./workmesh doctor          # Kiểm tra go, dotnet, libreoffice, 7 CLIs & Jev
./start.sh --tailscale     # Bind 127.0.0.1:3090 và 100.76.162.19:3090
```

### 2.2. Nạp Intake (Chọn 1 trong 2 cách)

- **Cách A — Qua Web UI (`:3090`):**
  1. Mở `http://127.0.0.1:3090` (hoặc `http://100.76.162.19:3090` qua Tailscale).
  2. Bấm **New Room** → chọn **Local Git Repo** → trỏ tới `/home/mrdnd/src/tdah-mezon-dotnet` → chọn Playbook **`spec-driven-code-factory`** và danh sách 7 Khung.

- **Cách B — Qua `curl` với `examples/tdah-intake.json`:**
  *(Nếu dùng đường dẫn repo khác `/home/mrdnd/src/tdah-mezon-dotnet`, sửa field `"repoPath"` trong `examples/tdah-intake.json` trước khi POST.)*

  ```bash
  curl -sS -X POST http://127.0.0.1:3090/api/rooms \
    -H "Content-Type: application/json" \
    -d @examples/tdah-intake.json
  ```

**Thứ tự Batch 7 Khung mặc định:** `2 (character-progression)` → `4 (forging)` → `3 (combat-engine)` → `1 (world-clock)` → `5 (alchemy)` → `6 (world-guilds)` → `7 (endgame)`. Mỗi Khung chạy trong worktree riêng `.worktrees/iss-<num>-<slug>` và chỉ mở Khung sau khi Khung trước merge sạch về `main`.

---

## Bước 3 — Giám sát `DagStrip`, `DebateMatrix` & `Attempts & ROI`

Mở Room đang chạy trên Web UI (`:3090`) để theo dõi 3 khu vực chính:

1. **`DagStrip` (3-Tier Live Timeline):**
   - **System 0 (`command_gate`):** Hiển thị pass/fail tức thì (0 token) cho `gate_openspec`, `gate_dotnet_test`, `gate_balance_kpi` (`win_rate_min >= 0.38`, `win_rate_max <= 0.62`, `overflow == false`).
   - **System 1 (`decision_gate` — Jev):** Khi `dotnet test` fail, xem badge xác suất & lý do route (`code_bug` quay lại `implement_tdd` ở `inner_loop` không gọi lại Design; `spec_flaw` vòng `outer_loop` về `design_spec`; `env_error` / confidence thấp đẩy lên `WAITING_HITL`).
   - **System 2 (`@researcher`, `@extractor`, `@designer`, `@dev`, `@qa`):** Theo dõi stream, trích dẫn `[ev:...]` và nút **Finish Early** nếu cần chốt sớm.
2. **`DebateMatrix` (Tab Phản biện & Phán quyết):**
   - Xem toàn bộ `HALLUCINATION`, `MUST_FIX`, `RISK`, `JUDGMENT_CALL` gắn với `[ev:...]`.
   - Chọn **Option A / Option B** cho `JUDGMENT_CALL`, bấm **Accept / Dismiss** trên từng finding, hoặc gõ `@designer` / `@dev` trong `@mention` composer để chạy Targeted Revision trước khi bấm **Approve & Execute Action**.
3. **`Attempts & ROI` (Tab Attempt Lineage & Model ROI):**
   - Bấm vào node bất kỳ trên `DagStrip` để soi chuỗi attempt (ví dụ `attempt 1: muse_coder [429/timeout]` → tự fallback sang `attempt 2: omp_coder [ok]`) kèm token, latency và chi phí `$`.
   - Theo dõi bảng **Model Friction & ROI Matrix** để đánh giá hiệu quả từng model theo `accepted_critical / $`.

---

## Phụ lục — Cài đặt `openspec` CLI (Tùy chọn)

Workmesh đã tích hợp sẵn fallback `workmesh step validate-openspec --change <change_id>` trong `playbooks/spec-driven-code-factory.yaml`, nên **không bắt buộc** cài `openspec` CLI để chạy TDAH. Nếu muốn dùng validator chính thức của OpenSpec:

```bash
# Cài global qua bun hoặc npm
bun add -g @fission-ai/openspec
# hoặc: npm install -g @fission-ai/openspec

# Kiểm tra trong repo TDAH
cd /home/mrdnd/src/tdah-mezon-dotnet
openspec --version
```
