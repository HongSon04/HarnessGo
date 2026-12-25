<p align="center">
  <strong>Tiếng Việt</strong> · <a href="../MCP.md">English</a> · <a href="../zh-CN/MCP.md">中文</a>
</p>

# Harness² MCP Server (Đa IDE — Stdio & Streamable HTTP)

`harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote]` là **MCP `2025-11-25` server** thuần Go không dependency (tự thương lượng `protocolVersion`: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`), hỗ trợ cả **stdio** (JSON-RPC 2.0 phân tách dòng) lẫn **Streamable HTTP** (`/mcp` + `/healthz`). Hoạt động với **mọi IDE và AI client hỗ trợ MCP**, không riêng gì Antigravity.

---

## Cấu hình cho từng IDE / Client

Thay `/duong-dan/toi/harness2` (trên Windows là `C:\\duong-dan\\toi\\harness2.exe`) và luôn đặt `HARNESS2_HOME` để plugin & Experience Library trỏ đúng chỗ bất kể thư mục làm việc. Bạn cũng có thể chạy `harness2 install` để tự cấu hình 9 IDE chỉ bằng 1 lệnh.

### 1. Cursor (`~/.cursor/mcp.json` hoặc `.cursor/mcp.json`)

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/duong-dan/toi/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/duong-dan/toi/harness2/.harness2" }
    }
  }
}
```

### 2. Windsurf (`~/.codeium/windsurf/mcp_config.json`)

Dùng cùng cấu hình `mcpServers` như Cursor.

### 3. VS Code (`.vscode/mcp.json` — GitHub Copilot Agent Mode)

```json
{
  "servers": {
    "harness2": {
      "type": "stdio",
      "command": "/duong-dan/toi/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/duong-dan/toi/harness2/.harness2" }
    }
  }
}
```

*(Với **Cline** / **Roo Code**, dán block `mcpServers` của Cursor vào file cấu hình MCP của extension.)*

### 4. Antigravity App & `agy` CLI (`~/.gemini/config/plugins/harness2/mcp_config.json`)

Dùng cùng block `mcpServers`. Kiểm tra hợp lệ bằng:

```bash
harness2 audit ~/.gemini/config/plugins/harness2 --ide antigravity
agy plugin validate ~/.gemini/config/plugins/harness2
```

### 5. Claude Desktop (`claude_desktop_config.json`)

Dùng cùng block `mcpServers`.

### 6. Claude Code CLI

```bash
# Linux / macOS / Git Bash
claude mcp add harness2 -e HARNESS2_HOME="/duong-dan/toi/harness2/.harness2" -- "/duong-dan/toi/harness2" mcp
```

```powershell
# Windows PowerShell
claude mcp add harness2 -e HARNESS2_HOME="C:\duong-dan\toi\harness2\.harness2" -- "C:\duong-dan\toi\harness2.exe" mcp
```

### 7. Perch Terminal & DeepSeek Harness

- **Perch:** dùng `.perch/mcp.json` sẵn có trong repo.
- **DeepSeek Harness:** ghép `docs/dsh-harness2.cordis.yml` vào `~/.dsh/profiles/desktop/cordis.patch.yml` (nên tăng `toolCallTimeoutMs` lên `3600000`+ nếu chạy sweep benchmark dài).

---

## Streamable HTTP Transport

```bash
# Lắng nghe trên loopback (chế độ an toàn mặc định cho client cục bộ)
./harness2 mcp --http 127.0.0.1:8787

# Chế độ chỉ đọc & giới hạn đồng thời
./harness2 mcp --http 127.0.0.1:8787 --read-only --max-concurrency 16

# Mở ngoài loopback BẮT BUỘC có --allow-remote VÀ token (fallback env: HARNESS2_MCP_TOKEN)
HARNESS2_MCP_TOKEN="thay-bang-token-manh" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote
```

- **Endpoint:** `/mcp` (`POST` JSON-RPC, `GET` luồng SSE, `DELETE` hủy phiên) và `/healthz`.
- **Bảo vệ bảo mật:**
  - Kiểm tra CSRF chặt chẽ qua `Host`, `Origin` và `Content-Type` trên loopback.
  - Xác thực Bearer constant-time bằng SHA-256 (`--auth-token TOKEN` hoặc `HARNESS2_MCP_TOKEN`).
  - Xác thực header `MCP-Protocol-Version`.
  - Quản lý phiên `Mcp-Session-Id`: tối đa **256** phiên, hết hạn nhàn rỗi sau **30 phút**.
  - Giới hạn kích thước request **4 MiB**.
  - **Chặn mở remote:** từ chối bind địa chỉ ngoài loopback nếu thiếu `--allow-remote` hoặc token. Server chạy HTTP thuần — hãy **đặt sau reverse proxy kết thúc TLS** (Caddy, nginx…) trước khi expose ra mạng ngoài.

---

## Danh sách 22 Tool tích hợp sẵn (+ Proxy plugin động)

### Experience Library (Cognitive Retrieval v2)

Kết hợp **BM25F + trigram ký tự nén + stemmer tiếng Anh bảo thủ + 26 cụm từ đồng nghĩa kỹ thuật hai chiều (`exact=1.0`, `stem=0.70`, `synonym=0.55`) + lan truyền kích hoạt A-MEM (1-hop `0.35`, 2-hop `0.12`, chiều đi `1.0x` / chiều về `0.7x`, trần `< 0.85 * seedScore`) + suy giảm ACT-R**, kèm gập dấu tiếng Việt (`Đ/đ`) và unigram/bigram CJK. Bật tùy chọn 3-Way RRF dense vector khi đặt `HARNESS2_EMBED_URL` (cùng `HARNESS2_EMBED_MODEL`, `HARNESS2_EMBED_API_KEY` và `HARNESS2_EMBED_ALLOW_PRIVATE=1` cho endpoint nội bộ) — client `net/http` chống SSRF, cache `.vectors.json` lượng tử hóa `int8` (`0o600`), tự lùi về 2-Way RRF khi offline.

| Tool | Bắt buộc | Tùy chọn | Trả về |
|---|---|---|---|
| `harness2_exp_search` | — | `query`, `domain`, `project`, `tag`, `min_confidence`, `limit` (`1..50`, mặc định `10`), `compact`, `include_score_details`, `budget_chars`, `max_tokens`, `include_superseded`, `as_of` (RFC3339), `spread_hops` (`-1..2`) | `{store_root, compact, results}` |
| `harness2_exp_get` | `id` | `domain` | Toàn bộ bản ghi gồm `evidence`, `edits`, `links`, trường song thời gian và telemetry recall |
| `harness2_exp_add` | `domain`, `cue`, `lesson`, `evidence` | `project`, `task`, `confidence`, `tags`, `links`, `supersedes`, `auto_link`, `edits`, `id` | Bản ghi phẳng + `upserted` + `similar_hints` + `conflicts` (chặn lộ secret) |
| `harness2_exp_list` | — | `domain`, `project` | Tóm tắt tất cả domain hoặc danh sách trong 1 domain |
| `harness2_exp_forget` | `domain`, `id` | — | `{removed, domain, id}` |
| `harness2_exp_feedback` | `id`, `outcome` (`helpful\|stale\|recalled`) | `domain`, `note` | Bản ghi đã cập nhật ACT-R (tự hạ confidence nếu `stale` lặp lại) |
| `harness2_exp_merge` | `from_domain`, `to_domain` | — | `{from, to, moved, merged, skipped}` |
| `harness2_exp_consolidate` | — | `apply` (mặc định `false` = dry-run), `project`, `domain`, `min_similarity` (`0.1..1.0`), `max_lesson_runes` (`100..8192`), `stale_threshold` (`1..100`) | Cụm trùng lặp (SimHash + Jaccard), project phân mảnh, bài học quá dài, ứng viên cũ, số lượng gộp/lưu trữ (không xóa cứng) |
| `harness2_exp_capture_failure` | `error_output` | `command`, `domain`, `project`, `budget_chars` (`256..200000`, mặc định `4000`) | Công cụ chỉ đọc: lọc secret/đường dẫn tạm/số dòng → `{extracted_query, matched_lessons, is_repeat_failure, suggested_cue, distill_hint}` |
| `harness2_exp_stats` | — | — | Tổng số bản ghi, phân bố confidence, project, hits, helpful & stale |

### Kiểm toán Harness

| Tool | Bắt buộc | Tùy chọn | Trả về |
|---|---|---|---|
| `harness2_audit_harness` | — | `path` (mặc định root repo/cwd), `ide` (phân cách dấu phẩy: `auto\|all\|antigravity\|cursor\|claude-code\|windsurf\|copilot`), `format` (`json` hoặc `sarif` 2.1.0) | Báo cáo gồm `H2-BUDGET-001`, `H2-DUP-001`, `H2-CONFLICT-001`, cảnh báo hook/MCP/BOM/secret hoặc JSON SARIF 2.1.0 |

### Plugin Host động

| Tool | Bắt buộc | Tùy chọn | Mô tả |
|---|---|---|---|
| `harness2_plugin_list` | — | — | Liệt kê plugin builtin & external (không spawn; giá trị `config` bị che `<redacted>`) |
| `harness2_plugin_call` | `plugin`, `tool` | `arguments`, `timeout_ms` (`100..300000`) | Gọi trực tiếp 1 tool trên plugin ngoài |
| `harness2_plugin_doctor` | — | — | Kiểm tra manifest kèm mảng `health` giám sát runtime (không spawn) |
| `harness2_plugin_reload` | — | — | Hot-reload plugin theo profile, xóa cache tool & gửi `notifications/tools/list_changed` |
| `plugin__<tên>__<tool>` | theo schema plugin | theo schema plugin | Proxy động các tool từ external MCP plugin |

### Benchmark & Demo

- `harness2_demo`, `harness2_tasks`, `harness2_version`
- `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report`

---

## Nguyên thủy MCP `2025-11-25`

- **Prompts (`prompts/list`, `prompts/get`):** `harness2_recall` (`topic`, tùy chọn `project`/`domain`), `harness2_distill` (`domain`, tùy chọn `project`/`summary`), `harness2_evolve` (tùy chọn `path`/`domain`).
- **Resources (`resources/list`, `resources/read`):** `harness2://experience/index` (`text/markdown`), `harness2://experience/stats` (`application/json`), `harness2://plugins` (`application/json`, đã che `config`) và `harness2://experience/<domain>` động (template `harness2://experience/{domain}`).
- **Gợi ý tự động (`completion/complete`):** Gợi ý theo tiền tố cho `domain` và `project` trên prompt và `harness2://experience/{domain}` (tối đa 100 giá trị kèm `hasMore`).
- **Logging (`logging/setLevel`):** Các mức RFC 5424 (`debug` đến `emergency`) phát qua `notifications/message`.
- **Notifications:** `notifications/progress`, `notifications/resources/list_changed`, `notifications/tools/list_changed` và `notifications/cancelled`.
- **Cờ vận hành:** `--read-only` (chặn tool ghi và bỏ qua ghi cache vector), `--max-concurrency N` (`1..128`, mặc định `16`).

---

## Đảm bảo kỹ thuật

- **Stdout sạch tuyệt đối (stdio):** `os.Stdout` được chuyển hướng sang `os.Stderr` đúng 1 lần khi khởi động; chỉ JSON-RPC NDJSON qua mutex được ghi ra stdout.
- **Không treo khi chạy lâu:** `ping`, `tools/list`, `resources/list`, `prompts/list` phản hồi tức thì; hỗ trợ `notifications/cancelled`.
- **Chuẩn JSON-RPC 2.0:** `-32700` (lỗi parse JSON, `id: null`), `-32600` (sai envelope), `-32601` (không rõ method), `-32602` (sai tham số/tool — không bao giờ âm thầm fallback `k` hay `max_tasks`). Notification không nhận byte nào ra stdout.
- **Giấy phép & Nguồn gốc:** Apache-2.0, bản port Go thuần từ **Harness²** của Google LLC ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)). Xem thêm [../PLUGINS.md](../PLUGINS.md).
