<p align="center">
  <strong>Tiếng Việt</strong> · <a href="../MCP.md">English</a> · <a href="../zh-CN/MCP.md">中文</a>
</p>

# Harness² MCP Server (Đa IDE — Stdio, Streamable HTTP & Web Dashboard)

`harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]` là **MCP `2025-11-25` server** thuần Go không dependency (tự thương lượng `protocolVersion`: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`), hỗ trợ **stdio** (JSON-RPC 2.0 phân tách dòng), **Streamable HTTP/HTTPS** (`/mcp`, `/healthz`, Web Dashboard nhúng `/ui/`, `/api/*` và SSE watcher thời gian thực), cùng daemon chạy nền (`harness2 daemon`). Hoạt động với **mọi IDE và AI client hỗ trợ MCP**, không riêng gì Antigravity.

---

## Cấu hình cho từng IDE / Client

Thay `/duong-dan/toi/harness2` (trên Windows là `C:\\duong-dan\\toi\\harness2.exe`) và luôn đặt `HARNESS2_HOME` để plugin & Experience Library trỏ đúng chỗ bất kể thư mục làm việc. Bạn cũng có thể chạy `harness2 install` để tự cấu hình 9 IDE chỉ bằng 1 lệnh (hỗ trợ `--http URL`, `--token-env VARNAME`, `--with-hooks`, `--profile NAME`, `--scope user|project`, `--dry-run`, `--uninstall`).

```bash
# Tự gắn stdio MCP kèm hook reflexion trực tiếp
harness2 install --with-hooks

# Hoặc trỏ các client về HTTP server dùng chung với Bearer token từ biến môi trường
harness2 install --http http://127.0.0.1:8787 --token-env HARNESS2_MCP_TOKEN

# Kiểm tra 6 hạng mục: binary, kho kinh nghiệm, 9 config IDE, plugin, embedding và code_drift
harness2 doctor --fix
```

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

Lệnh `harness2 install antigravity` tự giải nén trọn bộ plugin di động nhúng sẵn từ `plugins/antigravity/` (skills, `rules/AGENTS.md`, `README.md`, `assets/logo.jpg`, `plugin.json`) và tự gắn đúng đường dẫn binary vào `mcp_config.json`. Bản Release cũng phát hành kèm `harness2_antigravity_plugin_v2.3.0.zip`.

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

## Streamable HTTP Transport, Web Dashboard & SSE Watcher

```bash
# Lắng nghe trên loopback (chế độ an toàn mặc định + mở Web Dashboard tại /ui/)
./harness2 mcp --http 127.0.0.1:8787

# Chế độ chỉ đọc & giới hạn đồng thời
./harness2 mcp --http 127.0.0.1:8787 --read-only --max-concurrency 16

# Mở ngoài loopback BẮT BUỘC có --allow-remote VÀ token (fallback env: HARNESS2_MCP_TOKEN).
# Truyền --tls-cert/--tls-key để bật TLS 1.2+ gốc (tự tắt cảnh báo HTTP thường), hoặc đặt sau reverse proxy TLS.
HARNESS2_MCP_TOKEN="thay-bang-token-manh" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote \
  --tls-cert /duong-dan/cert.pem --tls-key /duong-dan/key.pem

# Daemon chạy nền (daemon.json / daemon.log quyền 0o600; token chỉ truyền qua HARNESS2_MCP_TOKEN)
./harness2 daemon start --http 127.0.0.1:8787 [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]
./harness2 daemon status [--json]
./harness2 daemon stop [--json]
```

- **Endpoint:**
  - `/mcp` (`POST` JSON-RPC, `GET` luồng SSE, `DELETE` hủy phiên)
  - `/healthz`
  - `/ui/` (`/` và `/ui` chuyển hướng `302` sang `/ui/`): workbench nhúng không CDN (`//go:embed ui/*`, giao diện Sáng/Tối, modal Bearer token chỉ lưu `sessionStorage`).
- **5 tab Web Dashboard (`v2.2.0` CRUD đầy đủ, Upgrade, Auto-Link & Code Drift):**
  - **Search & Score Inspector:** phân rã trực quan `BM25F` / `Trigram` / `Spread` / `Vector` / `RRF` (`/` để focus ô tìm kiếm), modal `+ New Lesson` (`role="dialog"`, bấm `Esc` để đóng, hỗ trợ `files`/`symbols`/`auto_link` và `similar_hints`/`conflicts`), cùng ngăn chi tiết hiển thị chip `files`/`symbols`, `valid_from`/`valid_to`, phản hồi và nút `Edit`, `Supersede` (tự điền `supersedes`), `Delete` xác nhận 2 bước nội tuyến (`Confirm Delete` / `Cancel`). Tất cả nút ghi tự khóa ở `--read-only`.
  - **Memory Graph:** đồ thị SVG tương tác (kéo, zoom, lọc; nét liền `link`, nét đứt `supersedes`, tối đa 500 nút).
  - **Consolidate:** dry-run dọn dẹp kho & xác nhận apply nội tuyến (không xóa cứng), **Legacy Store Upgrade & Auto-Link** (xem trước, bảng cạnh đề xuất & nút Apply xác nhận nội tuyến) cùng **Code Drift Detector** (`anchored_records`, `drifted_count`, danh sách `missing_file`/`missing_symbol`).
  - **IDE Audit:** đồng hồ token luôn nạp cho 5 IDE & bảng kết quả lọc theo mức độ trên workspace của server.
  - **Plugins:** bảng giám sát sức khỏe runtime (giá trị `config` bị che `<redacted>`).
- **16 JSON API route có bảo vệ (`/api/*`):**
  - `GET /api/overview` — phiên bản (`2.3.0`), chế độ, thống kê kho, số plugin khỏe, phiên SSE và trạng thái watcher
  - `GET /api/search` — tìm kiếm lai kèm chi tiết điểm (tôn trọng `--read-only` khi ghi cache vector)
  - `GET /api/record` — lấy chi tiết một bản ghi theo `id` (tùy chọn `domain`)
  - `POST /api/record/save` — tạo mới, upsert hoặc supersede kèm `files`, `symbols`, `supersedes`, `auto_link`; trả về `{record, upserted, similar_hints, conflicts}` (`400` khi lỗi dữ liệu/secret, không lặp lại secret; phát `notifications/resources/list_changed`)
  - `POST /api/record/delete` — xóa `{domain, id}` (`400` khi thiếu, `404` nếu không tìm thấy, `200 {deleted: true, domain, id}`; phát `notifications/resources/list_changed`)
  - `GET /api/graph` — đồ thị quan hệ tất định (giới hạn 500 nút)
  - `GET /api/consolidate` — dry-run kiểm tra hygiene kho
  - `POST /api/consolidate/apply` — thực thi hợp nhất (chặn khi `--read-only`; phát `notifications/resources/list_changed` nếu có thay đổi)
  - `GET /api/upgrade` & `POST /api/upgrade/apply` — xem trước và áp dụng nâng cấp kho cũ (`include_consolidate`, `min_similarity` `0.05..1.0`, `domain`, `project`; phát `notifications/resources/list_changed` khi `DomainsRewritten > 0 || LinksAdded > 0`)
  - `GET /api/autolink` & `POST /api/autolink/apply` — xem trước và tạo liên kết tương đồng (`min_similarity` `0.05..1.0`, `max_links_per_record` `1..20`, `same_domain_only`, `domain`, `project`; phát `notifications/resources/list_changed` khi `EdgesAdded > 0`)
  - `GET /api/drift` — kiểm tra trôi lệch mã nguồn giới hạn chặt trong workspace/`cwd` của server (bỏ qua tham số `repo` từ client)
  - `POST /api/feedback` — ghi nhận `helpful` / `stale` (chặn khi `--read-only`)
  - `GET /api/audit` — kiểm toán đa IDE cố định theo workspace root của server (bỏ qua tham số `path` từ client)
  - `GET /api/plugins` — danh sách manifest đã che `<redacted>` kèm sức khỏe giám sát
- **SSE Watcher thời gian thực (`mcp_watcher.go`):** theo dõi dấu vân tay kho (`root` mtime, `INDEX.md`, các thư mục domain và `records.json`; mặc định `1s`) và phát `notifications/resources/list_changed` tới mọi phiên SSE đang mở khi có chỉnh sửa từ bên ngoài.
- **Bảo vệ bảo mật:**
  - Kiểm tra CSRF chặt chẽ qua `Host`, đơn trị `Origin` loopback và `Content-Type`.
  - CSP nghiêm ngặt trên `/ui/` (`default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'`), `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, thao tác DOM/SVG 100% chống XSS (không dùng `innerHTML`/`outerHTML`/`insertAdjacentHTML`/`document.write`/`localStorage`/`eval`/`new Function`).
  - Bảo vệ POST ghi dữ liệu: `--read-only` trả `403`, `Content-Type` không phải JSON trả `415`, payload vượt 1 MiB trả `413`.
  - Xác thực Bearer constant-time bằng SHA-256 (`--auth-token TOKEN` hoặc `HARNESS2_MCP_TOKEN`).
  - Xác thực header `MCP-Protocol-Version`.
  - Quản lý phiên `Mcp-Session-Id`: tối đa **256** phiên, hết hạn nhàn rỗi sau **30 phút**.
  - Giới hạn request body: **4 MiB** trên `/mcp`, **1 MiB** trên `/api/*`.
  - **Chặn mở remote & TLS gốc:** từ chối bind địa chỉ ngoài loopback nếu thiếu `--allow-remote` hoặc token. Truyền `--tls-cert FILE --tls-key FILE` để bật **TLS 1.2+** gốc (bắt buộc đủ cặp file, kiểm tra file thường đọc được; tắt cảnh báo HTTP thường), hoặc đặt sau reverse proxy kết thúc TLS (Caddy, nginx…).
  - **Bảo mật daemon:** `harness2 daemon` ghi `daemon.json` (`0o600`) và `daemon.log` (`0o600`), truyền token xác thực chỉ qua biến môi trường `HARNESS2_MCP_TOKEN` (không lưu ra đĩa hay argv tiến trình con).

---

## Danh sách 27 Tool tích hợp sẵn (+ Proxy plugin động)

### Experience Library (Cognitive Retrieval v2 + Neo mã nguồn)

Kết hợp **BM25F + trigram ký tự nén + stemmer tiếng Anh bảo thủ + 26 cụm từ đồng nghĩa kỹ thuật hai chiều (`exact=1.0`, `stem=0.70`, `synonym=0.55`) + lan truyền kích hoạt A-MEM (1-hop `0.35`, 2-hop `0.12`, chiều đi `1.0x` / chiều về `0.7x`, trần `< 0.85 * seedScore`) + suy giảm ACT-R**, kèm gập dấu tiếng Việt (`Đ/đ`) và unigram/bigram CJK. Bật tùy chọn 3-Way RRF dense vector khi đặt `HARNESS2_EMBED_URL` (cùng `HARNESS2_EMBED_MODEL`, `HARNESS2_EMBED_API_KEY` và `HARNESS2_EMBED_ALLOW_PRIVATE=1` cho endpoint nội bộ) — client `net/http` chống SSRF, cache `.vectors.json` lượng tử hóa `int8` (`0o600`), tự lùi về 2-Way RRF khi offline.

Mọi file `records.json` cũ (`v0.1.0`–`v2.0.0`) đều nạp mượt mà không cần migrate (`files`, `symbols`, `valid_from`, `valid_to`, `status`, `supersedes`, `superseded_by` dùng `omitempty`). HarnessGo giữ thuần stdlib (`CGO_ENABLED=0`) với **Đồ thị Kinh nghiệm/Bộ nhớ** gọn nhẹ thay vì lặp lại bộ phân tích AST dùng CGO — phối hợp mượt với các AST server như `codebase-memory-mcp` thông qua neo `files`/`symbols`.

| Tool | Bắt buộc | Tùy chọn | Trả về |
|---|---|---|---|
| `harness2_exp_search` | — | `query`, `domain`, `project`, `tag`, `min_confidence`, `limit` (`1..50`, mặc định `10`), `compact`, `include_score_details`, `budget_chars`, `max_tokens`, `include_superseded`, `as_of` (RFC3339), `spread_hops` (`-1..2`) | `{store_root, compact, results}` |
| `harness2_exp_for_files` | — | `files` (string[]), `symbols` (string[]), `domain`, `project`, `limit` (`1..50`, mặc định `10`), `budget_chars` (`1..200000`), `spread_hops` (`-1..2`), `compact` | Chỉ đọc: `{store_root, compact, results}` neo theo đường dẫn tương đối và/hoặc symbol |
| `harness2_exp_get` | `id` | `domain` | Toàn bộ bản ghi gồm `evidence`, `edits`, `links`, `files`, `symbols`, trường song thời gian và telemetry recall |
| `harness2_exp_add` | `domain`, `cue`, `lesson`, `evidence` | `project`, `task`, `confidence`, `tags`, `links`, `files` (string[]), `symbols` (string[]), `supersedes`, `auto_link`, `edits`, `id` | Bản ghi phẳng + `upserted` + `similar_hints` + `conflicts` (chặn lộ secret) |
| `harness2_exp_list` | — | `domain`, `project` | Tóm tắt tất cả domain hoặc danh sách trong 1 domain |
| `harness2_exp_forget` | `domain`, `id` | — | `{removed, domain, id}` |
| `harness2_exp_feedback` | `id`, `outcome` (`helpful\|stale\|recalled`) | `domain`, `note` | Bản ghi đã cập nhật ACT-R (tự hạ confidence nếu `stale` lặp lại) |
| `harness2_exp_merge` | `from_domain`, `to_domain` | — | `{from, to, moved, merged, skipped}` |
| `harness2_exp_consolidate` | — | `apply` (mặc định `false` = dry-run), `project`, `domain`, `min_similarity` (`0.1..1.0`), `max_lesson_runes` (`100..8192`), `stale_threshold` (`1..100`) | Cụm trùng lặp (SimHash + Jaccard), project phân mảnh, bài học quá dài, ứng viên cũ, số lượng gộp/lưu trữ (không xóa cứng) |
| `harness2_exp_auto_link` | — | `apply` (mặc định `false` = dry-run; dùng được trong `--read-only` khi `false`), `min_similarity` (mặc định `0.14`, miền `0.05..1.0`), `max_links_per_record` (mặc định `4`, miền `1..20`), `same_domain_only`, `domain`, `project` | `{dry_run, scanned_records, records_updated, edges_added, proposed_edges}` |
| `harness2_exp_upgrade` | — | `apply` (mặc định `false` = dry-run; dùng được trong `--read-only` khi `false`), `include_consolidate`, `min_similarity` (`0.05..1.0`), `domain`, `project` | Báo cáo nâng cấp kho cũ không mất dữ liệu (`valid_from_backfilled`, `anchors_backfilled`, `links_added`, `boms_stripped`, `domains_rewritten`) |
| `harness2_exp_graph` | — | `format` (`json\|mermaid\|dot`, mặc định `json`), `domain`, `project`, `include_superseded`, `max_nodes` (`1..1000`, mặc định `200`) | Công cụ chỉ đọc: `GraphData` (`nodes`, `edges`, `domains`, `total_records`) cho `json`, hoặc `{format, nodes, edges, diagram}` cho `mermaid`/`dot` |
| `harness2_exp_distill_git` | — | `rev` (mặc định `HEAD`), `repo_dir` (kiểm tra theo thư mục gốc cho phép), `domain`, `project` | Công cụ chỉ đọc đã lọc secret: `GitDistillDraft` gồm `suggested_*`, `record` và `secrets_scrubbed` |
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
- **Notifications:** `notifications/progress`, `notifications/resources/list_changed` (bao gồm thông báo từ SSE watcher thời gian thực), `notifications/tools/list_changed` và `notifications/cancelled`.
- **Structured output & annotations:** Có đủ `annotations` trên cả 27 tool tích hợp sẵn; `outputSchema` và `structuredContent` song song với `content` từ `2025-06-18` trở lên.
- **Cờ vận hành:** `--read-only` (chặn tool ghi, `apply=true` trên `consolidate`/`auto_link`/`upgrade`, API ghi và bỏ qua ghi cache vector), `--max-concurrency N` (`1..128`, mặc định `16`), `--tls-cert FILE --tls-key FILE` (TLS 1.2+).

---

## Đảm bảo kỹ thuật

- **Stdout sạch tuyệt đối (stdio):** `os.Stdout` được chuyển hướng sang `os.Stderr` đúng 1 lần khi khởi động; chỉ JSON-RPC NDJSON qua mutex được ghi ra stdout. Từ `v2.2.0`, `errOut` của MCP được bọc bởi `syncWriter` có mutex để các goroutine tool đồng thời không gây race khi ghi log.
- **Không treo khi chạy lâu:** `ping`, `tools/list`, `resources/list`, `prompts/list` phản hồi tức thì; hỗ trợ `notifications/cancelled`.
- **Chuẩn JSON-RPC 2.0:** `-32700` (lỗi parse JSON, `id: null`), `-32600` (sai envelope), `-32601` (không rõ method), `-32602` (sai tham số/tool — không bao giờ âm thầm fallback `k` hay `max_tasks`). Notification không nhận byte nào ra stdout.
- **Giấy phép & Nguồn gốc:** Apache-2.0, bản port Go thuần từ **Harness²** của Google LLC ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)). Xem thêm [../PLUGINS.md](../PLUGINS.md).
