<p align="center">
  <strong>Tiếng Việt</strong> · <a href="README.md">English</a> · <a href="README.zh-CN.md">中文</a>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>Tối ưu hóa Harness Đệ quy · MCP <code>2025-11-25</code> &amp; Web Dashboard Đa IDE · Go Thuần (0 Dependency)</strong><br>
  Bản port Go native từ <a href="https://github.com/google-research/harness2">Harness² của Google Research</a> (<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>), phát hành <code>v2.3.0</code> trong một binary thuần stdlib duy nhất (~15 MB, 0 dependency ngoài, <code>go 1.24</code>, <code>CGO_ENABLED=0</code>, hỗ trợ <code>go install</code> qua <code>/v2</code>) gồm bộ nhớ Cognitive Retrieval v2 neo mã nguồn, TLS gốc, <code>daemon</code> chạy nền, Web Dashboard nhúng hỗ trợ CRUD đầy đủ tại <code>/ui/</code>, SSE watcher thời gian thực, gói plugin Antigravity nhúng sẵn, hook reflexion trực tiếp, lệnh <code>doctor</code> 6 hạng mục, kiểm toán đa IDE xuất SARIF và host plugin MCP có giám sát cho <strong>9 IDE &amp; AI client</strong>.
</p>

<p align="center">
  <a href="https://github.com/HongSon04/HarnessGo/actions/workflows/ci.yml"><img src="https://github.com/HongSon04/HarnessGo/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/vi/MCP.md"><img src="https://img.shields.io/badge/MCP-2025--11--25%20%2F%20HTTP%20%2B%20UI-10B981" alt="MCP"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-34A853" alt="License"></a>
</p>

---

## Harness² là gì?

**Harness** là toàn bộ hệ thống bao quanh mô hình AI để biến nó thành agent hiệu quả: prompt, rule, skill, bộ nhớ, hook, script, subagent và plugin. **Harness²** tối ưu hệ thống đó qua 2 vòng đệ quy mà **không cần fine-tune trọng số mô hình**:

1. **Đệ quy cấp task (`Propose–Probe–Compose`)** — đề xuất chỉnh sửa harness, thử nghiệm trên cùng task (`R = 4k` rollout, `P = 3k` phiên biên tập), rồi tổng hợp bản tốt nhất từ đối chiếu hành vi thực tế mà không cần rubric đáp án.
2. **Đệ quy cấp hệ thống (`Experience Library`)** — đúc kết bài học đã kiểm chứng (`cue` / `lesson` / `evidence`) vào thư viện song thời gian có liên kết đồ thị (`INDEX.md` + `EXPERIENCE.md`) để AI tra lại ở các task tiếp theo.

<p align="center">
  <img src="assets/architecture-go.jpg" alt="Kiến trúc Harness² Native Go — MCP Server cho mọi IDE" width="100%">
</p>

> **Dùng được cho MỌI IDE / AI client hỗ trợ MCP stdio hoặc Streamable HTTP:** Antigravity (`agy`), Cursor, Windsurf, VS Code (Copilot / Cline / Roo Code), Claude Code, Claude Desktop, Perch và DeepSeek Harness — **không bị khóa riêng vào Antigravity**.

---

## Điểm mới ở `v2.3.0`

- **Phát hành đủ 6 kiến trúc (thêm `windows/arm64`):** Release nay cung cấp đủ bản dựng sẵn `CGO_ENABLED=0` cho **`windows/amd64`, `windows/arm64`, `darwin/arm64`, `darwin/amd64`, `linux/amd64` và `linux/arm64`**, kèm `install.ps1` tự nhận diện Windows ARM64/AMD64.
- **Gói plugin Antigravity chuẩn, nhúng sẵn & đóng zip Release:** Thêm [`plugins/antigravity/`](plugins/antigravity/) di động (gồm `plugin.json`, `skills/harness2`, `skills/harness2-evolve`, `rules/AGENTS.md`, `README.md`, `assets/logo.jpg`) — nhúng thẳng vào binary để `harness2 install antigravity` giải nén offline đầy đủ, đồng thời phát hành riêng `harness2_antigravity_plugin_v2.3.0.zip` (`plugin.json` ở gốc zip, kiểm tra bằng `audit --strict` và `agy plugin validate --strict`).
- **Cài trực tiếp bằng `go install` (`/v2` SIV):** Đổi `go.mod` sang `module github.com/HongSon04/HarnessGo/v2`, cho phép cài thẳng từ GitHub bằng:
  ```bash
  go install github.com/HongSon04/HarnessGo/v2/cmd/harness2@latest
  ```
- **Release có test gate & CI xanh cả 3 HĐH:** `release.yml` chạy cổng `vet` + `test` + `-race` trước khi build & đóng gói; `ci.yml` kiểm thử native trên **`ubuntu-latest` (`-race`)**, **`windows-latest`** và **`macos-15-intel` (`-race`)** (tránh nghẽn hàng đợi ARM64 của GitHub), kèm bước bắt buộc **cross-compile 6 đích `CGO_ENABLED=0`** và job thủ công `workflow_dispatch` cho `macos-latest` (ARM64).

---

## Điểm nhấn từ `v2.2.0`

### CRUD đầy đủ, Nâng cấp kho, Auto-Link & Code Drift ngay trên `/ui/`

Web Dashboard nhúng (`harness2 mcp --http 127.0.0.1:8787`, không CDN, không `innerHTML`/`localStorage`/`eval`) nay cung cấp **16 route `/api/*` có bảo vệ** — bổ sung **7 endpoint mới** đứng sau kiểm tra `Host` / `Origin` loopback đơn trị / xác thực Bearer constant-time (`--read-only` → `403`, JSON `415`, giới hạn body 1 MiB → `413`, phát SSE `notifications/resources/list_changed` khi có thay đổi):

- **`POST /api/record/save`** — tạo mới, upsert hoặc thay thế (supersede) bản ghi kèm `files`, `symbols`, `supersedes` và `auto_link`; trả về `{record, upserted, similar_hints, conflicts}` (`400` khi sai dữ liệu hoặc chứa secret, không lặp lại secret trong thông báo lỗi).
- **`POST /api/record/delete`** — xóa bản ghi theo `{domain, id}` (`400` nếu thiếu tham số, `404` nếu không tồn tại, `200 {deleted: true, domain, id}`).
- **`GET /api/upgrade` & `POST /api/upgrade/apply`** — xem trước (dry-run) và áp dụng nâng cấp kho cũ không mất dữ liệu (`include_consolidate`, `min_similarity` `0.05..1.0`, `domain`, `project`).
- **`GET /api/autolink` & `POST /api/autolink/apply`** — xem trước và tạo liên kết tương đồng (`min_similarity` `0.05..1.0`, `max_links_per_record` `1..20`, `same_domain_only`, `domain`, `project`).
- **`GET /api/drift`** — phát hiện trôi lệch mã nguồn giới hạn chặt trong workspace/`cwd` của server (bỏ qua tham số `repo` do client truyền lên).

**Nâng cấp giao diện (vẫn 0 `innerHTML`/`localStorage`/`eval`):**

- **Modal `+ New Lesson`** (`role="dialog"`, bấm `Esc` để đóng; tự khóa ở `--read-only`) hỗ trợ đầy đủ `domain`/`project`/`cue`/`lesson`/`evidence`/`edits`/`confidence`, danh sách cách nhau dấu phẩy `tags`/`files`/`symbols`/`links`/`supersedes`, tùy chọn `auto_link` và hiển thị `similar_hints`/`conflicts`.
- **Ngăn chi tiết (Detail Drawer)** — hiển thị chip neo mã nguồn `files`/`symbols` cùng `valid_from`/`valid_to`, kèm nút `Edit`, `Supersede` (tự điền `supersedes`) và `Delete` xác nhận 2 bước nội tuyến (`Confirm Delete` / `Cancel`), tất cả đều khóa ở `--read-only`.
- **Tab Consolidate** — giữ nguyên dọn dẹp kho và bổ sung **Legacy Store Upgrade & Auto-Link** (xem trước dry-run, bảng cạnh đề xuất, nút Apply xác nhận nội tuyến) cùng **Code Drift Detector** (`anchored_records`, `drifted_count`, danh sách `missing_file`/`missing_symbol`).

### Gia cố `-race` cho CI

- **Sửa race giữa `MCPClient.Close()` và `cmd.Wait()` (`internal/plugin/plugin.go`):** bổ sung `reaped atomic.Bool` và đẩy việc chờ thu hồi tiến trình sang goroutine riêng khi `CloseReaderTimeout` hết hạn trước lúc `readLoop` kết thúc, tuân thủ nghiêm hợp đồng `os/exec.Cmd.StdoutPipe`.
- **Đồng bộ hóa test plugin (`internal/plugin/plugin_test.go`):** bảo vệ mọi thao tác đọc `l.client` dưới `startMu` và thay việc đọc `cmd.ProcessState` không đồng bộ bằng `reaped.Load()`.
- **Ghi log MCP an toàn đa luồng (`cmd/harness2/mcp.go`):** bọc `errOut` bằng `syncWriter` có mutex để nhiều goroutine tool cùng ghi cảnh báo không gây data race.

---

## Nền tảng từ `v2.1.0`

### Tương thích ngược & Nâng cấp kho cũ chỉ bằng 1 lệnh (`v0.1.0`–`v2.0.0`)

Mọi file `records.json` cũ từ `v0.1.0`–`v2.0.0` **đều nạp trực tiếp không cần migrate** vì các trường mới (`files`, `symbols`, `valid_from`, `valid_to`, `status`, `supersedes`, `superseded_by`) đều dùng `omitempty`. Khi muốn làm giàu kho dữ liệu cũ:

```bash
./harness2 exp upgrade --dry-run    # xem trước thay đổi (mặc định an toàn, không ghi đĩa)
./harness2 exp upgrade --apply      # bổ sung mốc thời gian, neo mã nguồn & liên kết an toàn
```

- **`harness2 exp upgrade [--dry-run|--apply] [--consolidate] [--min-similarity F] [--domain D] [--project P]`** — gỡ UTF-8 BOM, điền `valid_from = created_at`, trích xuất & kiểm tra neo `files`/`symbols`, chạy `auto-link` (`min_similarity` mặc định `0.14`), ghi lại `EXPERIENCE.md`/`INDEX.md` sạch và tùy chọn chạy `consolidate`. Bất biến (idempotent), không mất bản ghi.
- **Đo thực tế trên bản sao tạm của kho 96 bản ghi / 29 domain:** từ `0` → `32` cạnh liên kết thực, điền `96/96` `valid_from` & neo mã nguồn, `0` bản ghi bị mất, lần chạy thứ 2 báo `0` thay đổi.

### Truy xuất neo mã nguồn & Phát hiện trôi lệch (Drift)

HarnessGo giữ thuần stdlib (`CGO_ENABLED=0`, 0 dependency ngoài) với **Đồ thị Kinh nghiệm/Bộ nhớ** gọn nhẹ thay vì nhân đôi bộ phân tích AST nặng dùng CGO: các AST server như `codebase-memory-mcp` phụ trách đồ thị lời gọi hàm, còn HarnessGo lưu bài học đã kiểm chứng — liên kết sạch với nhau qua `files` và `symbols`.

- **`harness2 exp for-files [--files f1,f2] [--symbols s1,s2] [--domain D] [--project P] [--limit N] [--budget-chars N] [--spread-hops -1..2] [--compact] [--include-superseded] [file1 file2...]`** — gọi lại bài học neo theo file tương đối và symbol (hỗ trợ lan truyền 1-hop). `harness2 hooks run` cũng tự gọi lại bài học neo file trong sự kiện `PreToolUse` (`Edit`/`Write`/`Read`).
- **`harness2 exp drift [--repo DIR] [--domain D] [--project P]`** — kiểm tra an toàn với symlink để phát hiện các bản ghi đang hoạt động bị mất file hoặc symbol (`missing_file` / `missing_symbol`).
- **`harness2 doctor` (nay gồm 6 hạng mục):** bổ sung kiểm tra chỉ đọc `code_drift` (tự bỏ qua nếu không có thư mục `.git`) bên cạnh `binary`, `experience_store`, `ide_configs`, `plugins` và `embeddings`.

### Thêm 3 MCP Tool mới (Tổng cộng: 27 tích hợp sẵn)

- **`harness2_exp_for_files`** (chỉ đọc) — `files`, `symbols`, `domain`, `project`, `limit`, `budget_chars`, `spread_hops`, `compact`.
- **`harness2_exp_auto_link`** — `apply` (mặc định `false` = dry-run), `min_similarity` (mặc định `0.14`, miền `0.05..1.0`), `max_links_per_record` (mặc định `4`, miền `1..20`), `same_domain_only`, `domain`, `project`.
- **`harness2_exp_upgrade`** — `apply` (mặc định `false` = dry-run), `include_consolidate`, `min_similarity` (`0.05..1.0`), `domain`, `project`.
- **`harness2_exp_add`** nay chấp nhận thêm hai mảng chuỗi tùy chọn `files` và `symbols`.

### TLS gốc & Daemon chạy nền

- **TLS gốc (TLS 1.2+):** `harness2 mcp --http ADDR --tls-cert FILE --tls-key FILE` kiểm tra đủ cặp file, phục vụ HTTPS trực tiếp và tự tắt cảnh báo HTTP không mã hóa khi mở remote có TLS.
- **Daemon chạy nền (lệnh CLI thứ 18):** `harness2 daemon <start|stop|status> [--http ADDR] [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]` (mặc định `--http 127.0.0.1:8787`). Ghi `daemon.json` và `daemon.log` quyền `0o600`; truyền token xác thực **chỉ qua biến môi trường `HARNESS2_MCP_TOKEN`** (không bao giờ lưu ra đĩa hay truyền qua argv tiến trình con).

### Độ phủ test & Sửa lỗi (`v2.1.0`)

Đã sửa lỗi `DeliverableImages` làm rơi `[]string` từ `rawExtract` và rò rỉ thư mục tạm `renderDir` trong `launchOpencode` (`jobbench`), `splitFields` giữ khoảng trắng trong tên domain, cùng `parseCellArgsChecked` loại trùng `--modes` (`cmd/harness2`).

| Gói | Trước | `v2.1.0` |
|---|---:|---:|
| `internal/benchmarks/lab` | `40.4%` | **`92.6%`** |
| `internal/benchmarks/jobbench` | `32.6%` | **`89.4%`** |
| `internal/exp` | — | **`80.6%`** |
| `cmd/harness2` | `53.7%` | **`69.7%`** |

---

## Nền tảng từ `v2.0.0`

### Web Dashboard nhúng sẵn & SSE Watcher thời gian thực

Chạy trực tiếp cùng `harness2 mcp --http 127.0.0.1:8787`, **không dùng CDN** (`//go:embed ui/*`, thuần Go stdlib, hỗ trợ giao diện Sáng/Tối):

- **`GET /ui/`** (`/` và `/ui` tự chuyển hướng `302` sang `/ui/`): CSP nghiêm ngặt (`default-src 'self'`, `frame-ancestors 'none'`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, thao tác DOM/SVG an toàn tuyệt đối chống XSS (không dùng `innerHTML`/`localStorage`), modal Bearer token chỉ lưu trong `sessionStorage`.
- **5 tab làm việc:**
  1. **Search & Score Inspector** — biểu đồ phân rã điểm `BM25F` / `Trigram` / `Spread` / `Vector` / `RRF` kèm ngăn chi tiết & phản hồi (`/` để focus ô tìm kiếm).
  2. **Memory Graph** — đồ thị SVG tương tác (kéo thả, zoom, bộ lọc; nét liền `link`, nét đứt `supersedes`, giới hạn 500 nút).
  3. **Consolidate** — chạy dry-run kiểm tra sức khỏe kho và xác nhận nội tuyến trước khi apply (không xóa cứng; khóa trong `--read-only`).
  4. **IDE Audit** — đồng hồ ước lượng token luôn nạp cho 5 IDE & bảng lỗi lọc theo mức độ trên thư mục workspace của server.
  5. **Plugins** — trạng thái giám sát runtime và cấu hình đã che `<redacted>`.
- **9 JSON API route nền (mở rộng lên 16 ở `v2.2.0`):** `/api/overview`, `/api/search`, `/api/record`, `/api/graph`, `/api/consolidate`, `/api/consolidate/apply`, `/api/feedback`, `/api/audit`, `/api/plugins`.
- **SSE Watcher thời gian thực (`mcp_watcher.go`):** theo dõi dấu vân tay thư mục kinh nghiệm (mặc định `1s`) và phát `notifications/resources/list_changed` tới mọi phiên SSE đang mở khi kho bị chỉnh sửa từ bên ngoài.

### Công cụ mở rộng Experience

- **`harness2 exp graph [--format json|mermaid|dot] [--domain D] [--project P] [--include-superseded] [--max-nodes N]`** (`1..1000`, mặc định `200`) — xuất tất định đồ thị quan hệ `link` / `supersedes` ra JSON, Mermaid hoặc Graphviz DOT.
- **`harness2 exp sync --remote PATH [--direction both|pull|push] [--dry-run|--apply]`** — đồng bộ hợp nhất CRDT/union bất biến giữa hai thư mục kho (lấy `UpdatedAt` mới nhất, `CreatedAt`/`ValidFrom` sớm nhất, lấy max bộ đếm, chặn secret; mặc định `--dry-run`).
- **`harness2 exp distill-git [--rev HEAD] [--repo DIR] [--domain D] [--project P] [--save]`** — kiểm tra rev an toàn, lọc secret và rút trích bản nháp `cue`/`lesson`/`evidence`/`tags` từ một git commit.
- **`harness2 exp auto-link [--dry-run|--apply] [--min-similarity F] [--max-links N] [--same-domain-only] [--domain D] [--project P]`** — đề xuất hoặc tạo liên kết hai chiều (`min_similarity` mặc định `0.14`, `max_links` mặc định `4`).

### Hook Reflexion hoạt động trực tiếp (`harness2 hooks <init|run>`)

- Đã sửa đúng tên tool (`harness2_exp_search` / `harness2_exp_add`) trên cả 3 template IDE (`antigravity`, `claude-code`, `cursor`) và nối trực tiếp tới `harness2 hooks run`.
- **`harness2 hooks run [--ide antigravity|claude-code|cursor|generic] --event NAME [--budget-chars N] [--domain D] [--project P]`** — đọc JSON từ stdin (giới hạn 256 KiB, **luôn thoát mã `0`** để không bao giờ chặn IDE), tự gọi bài học neo file ở `PreToolUse` (`Edit`/`Write`/`Read`) và chèn bài học phù hợp khi gặp lỗi (`hookSpecificOutput.additionalContext` cho Claude Code; JSON gọn cho Cursor/Antigravity).

### Trình cài đặt nâng cấp & Lệnh `doctor` hợp nhất

- **`harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user|project] [--http URL] [--token-env VARNAME] [--with-hooks]`** — hỗ trợ cấu hình Streamable HTTP (chỉ loopback `http://` hoặc `https://`), ghi header `Authorization: Bearer ${VARNAME}` thay vì token cứng, và tự chạy `hooks init` khi cần.
- **`harness2 doctor [--fix] [--json] [--profile NAME]`** — thực hiện 6 hạng mục: binary, kho kinh nghiệm (thu hồi `.store.lock` cũ, gỡ UTF-8 BOM, quét hygiene hợp nhất), toàn bộ **9 cấu hình IDE**, plugin doctor không spawn, endpoint embedding (không lộ API key) và `code_drift` chỉ đọc.

### Khắc phục lỗi lõi trước đó (`v2.0.0`)

Đã vá **19 lỗi thực tế**, gồm: vượt rào lọc rò rỉ trong `selection.distil` qua JSON escaping, path traversal tại `hfAllowed` (`install/extras.go`), tar slip & panic `RunIDs` rỗng (`workbuddy`), nuốt lỗi `[]string` & quay vòng lock (`schedule`), ghi file `NaN`/`Inf` không nguyên tử (`judge`), dấu `[` chưa đóng (`context`), và ledger nil không kiểu (`recursion`).

| Gói | Trước | `v2.0.0` |
|---|---:|---:|
| `schedule` | `3.4%` | **`86.7%`** |
| `selection` | `21.2%` | **`88.5%`** |
| `judge` | `15.1%` | **`92.3%`** |
| `report` | `40.3%` | **`100.0%`** |
| `workbuddy` | `16.4%` | **`61.7%`** |
| `install` | `0.0%` | **`53.0%`** |

### Nền tảng: Cognitive Retrieval v2 (`v1.0.0`)

Stemmer hậu tố tiếng Anh bảo thủ + 26 cụm từ đồng nghĩa kỹ thuật hai chiều (`exact=1.0`, `stem=0.70`, `synonym=0.55`), BM25F, trigram ký tự nén, gập dấu tiếng Việt (`Đ/đ`), unigram/bigram CJK, suy giảm ACT-R, lan truyền kích hoạt đồ thị A-MEM (1-hop `0.35`, 2-hop `0.12`, chiều đi `1.0x` / chiều về `0.7x`, trần `< 0.85 * seedScore`), phát hiện mâu thuẫn song thời gian, đóng gói theo ngân sách token, `consolidate` không xóa cứng, và tùy chọn 3-Way RRF dense vector 0-dependency (`HARNESS2_EMBED_URL`, `HARNESS2_EMBED_MODEL`, `HARNESS2_EMBED_API_KEY`, `HARNESS2_EMBED_ALLOW_PRIVATE=1`) chống SSRF kèm cache `int8` `.vectors.json` (`0o600`).

#### Chất lượng truy xuất (`TestRetrievalEval`, 29 truy vấn dương / 4 âm)

| Chỉ số | `v0.4.0` | `v1.0.0` | Thay đổi |
|---|---:|---:|---:|
| `NDCG@5` | `0.8115` | **`0.9873`** | `+0.1758` |
| `MRR` | `0.8276` | **`0.9828`** | `+0.1552` |
| `Recall@5` | `0.7874` | **`1.0000`** | `+0.2126` |
| `FalsePositiveRate` | `0.5000` | **`0.0000`** | `-0.5000` |
| `synonym` (`n=6`) `NDCG@5` / `Recall@5` | `0.1667` / `0.1667` | **`0.9385` / `1.0000`** | `+0.7718` / `+0.8333` |
| `graph` (`n=2`) `NDCG@5` / `Recall@5` | `0.7662` / `0.4167` | **`1.0000` / `1.0000`** | `+0.2338` / `+0.5833` |

*(Bao phủ tiếng Anh, tiếng Việt có/không dấu, CJK, mã định danh code, gõ nhầm, biến thể từ, đồng nghĩa và liên kết nhân quả 1-hop/2-hop.)*

#### Độ trễ & Bộ nhớ (`windows/amd64`, i5-14600KF)

| Quy mô kho | `v0.4.0` | `v1.0.0+` | Cải thiện |
|---|---|---|---|
| `100` bản ghi | `373.8 µs` / `23.3 KB` / `103 allocs` | **`187.7 µs` / `9.2 KB` / `69 allocs`** | **Nhanh 2,0x, ít RAM 2,5x** |
| `1.000` bản ghi | `3.45 ms` / `162.6 KB` / `142 allocs` | **`1.43 ms` / `12.8 KB` / `89 allocs`** | **Nhanh 2,4x, ít RAM 12,7x** |
| `10.000` bản ghi (lọc chọn lọc, `TTL=0`) | — | **`168.8 µs/op` / `6.8 KB` / `54 allocs`** | — |

---

## Tại sao chọn Go thay vì Rust?

Với một MCP server stdio/HTTP, giao diện web nhúng và plugin host vốn bị giới hạn bởi tốc độ I/O và phản hồi từ mô hình AI (không phải CPU), ưu tiên hàng đầu là tốc độ phát triển, build nhanh và đóng gói đơn giản. Dùng Rust cho bài toán này đồng nghĩa với việc chờ `cargo build` lâu hơn và gánh thư mục `target/` cồng kềnh không cần thiết.

**Go** (`go 1.24`, thuần stdlib, `CGO_ENABLED=0`) biên dịch toàn bộ binary **không dependency** chỉ trong **~1 giây**, hỗ trợ cross-compile mượt mà sang Windows, macOS và Ubuntu, giúp mã nguồn gọn nhẹ và dễ bảo trì lâu dài.

<p align="center">
  <img src="assets/platforms-go.jpg" alt="HarnessGo chạy native trên Windows, macOS và Ubuntu" width="100%">
</p>

## Nền tảng hỗ trợ

| Hệ điều hành | Kiến trúc | Trình cài đặt | Kiểm thử CI |
|---|---|---|---|
| **Windows** | `amd64`, `arm64` | `install.ps1` / `harness2.exe` | `windows-latest` + cross-build `arm64` |
| **macOS** | `arm64`, `amd64` | `install.sh` | `macos-15-intel` (`-race`) + cross-build `arm64` |
| **Ubuntu / Linux** | `amd64`, `arm64` | `install.sh` | `ubuntu-latest` (`-race`) + cross-build `arm64` |

---

## Bắt đầu nhanh

### Cài 1 dòng duy nhất (không cần cài Go)

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/HongSon04/HarnessGo/main/install.sh | bash
```

```powershell
# Windows PowerShell
irm https://raw.githubusercontent.com/HongSon04/HarnessGo/main/install.ps1 | iex
```

Script tự tải bản release mới nhất và tự chạy `harness2 install` gắn MCP vào mọi IDE đang có trên máy.

### Tự build từ source

Yêu cầu **Go 1.24+** (chỉ dùng Go stdlib, `CGO_ENABLED=0`, không cần tải package ngoài).

```bash
# Cài trực tiếp từ GitHub (Go 1.24+, chuẩn /v2)
go install github.com/HongSon04/HarnessGo/v2/cmd/harness2@latest

# Hoặc clone & build các binary Go (~1s)
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount

# Kiểm tra code & test
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 doctor
./harness2 plugin list
```

*(Trên Windows PowerShell, thêm đuôi `.exe` cho các file đầu ra.)*

Chạy demo nội bộ (cần Python 3 trên `PATH` cho script kế toán nhúng sẵn; không cần API key):

```bash
./harness2 demo --output runs/demo --k 2 --mode both
```

---

## Kết nối với MỌI IDE chỉ bằng 1 lệnh duy nhất

Tự động dò và gắn `harness2 mcp` vào **9 IDE & AI client** (**Antigravity / `agy`, Cursor, Windsurf, VS Code, Cline, Roo Code, Claude Desktop, Claude Code, Perch**) mà không ghi đè mất các MCP server đang có:

```bash
./harness2 install                                        # tự dò & cài cho tất cả IDE đang có
./harness2 install --list                                 # kiểm tra IDE đã nhận diện & đường dẫn config
./harness2 install --dry-run                              # xem trước thay đổi (chưa ghi file)
./harness2 install --with-hooks                           # cài kèm hook & rule reflexion trực tiếp
./harness2 install --http http://127.0.0.1:8787 \
  --token-env HARNESS2_MCP_TOKEN                          # kết nối HTTP server dùng chung kèm biến môi trường token
./harness2 install --uninstall                            # gỡ sạch harness2 mà không ảnh hưởng server khác
./harness2 install vscode                                 # hoặc chỉ định riêng 1 IDE
./harness2 doctor --fix                                   # rà soát kho, 9 config IDE, plugin & embedding
```

*(Trên Windows PowerShell: `.\harness2.exe install`, xong mở lại IDE là có luôn!)*

### Chế độ Streamable HTTP + Web Dashboard

```bash
# Chỉ lắng nghe loopback (khuyên dùng khi chia sẻ cục bộ + mở Web Dashboard tại /ui/)
./harness2 mcp --http 127.0.0.1:8787

# Mở remote bắt buộc kèm --allow-remote VÀ token (truyền --tls-cert/--tls-key hoặc đặt sau reverse proxy TLS)
HARNESS2_MCP_TOKEN="thay-bang-token-manh" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote \
  --tls-cert /duong-dan/cert.pem --tls-key /duong-dan/key.pem

# Hoặc quản lý như daemon chạy nền (token chỉ truyền qua biến môi trường HARNESS2_MCP_TOKEN)
./harness2 daemon start --http 127.0.0.1:8787
./harness2 daemon status --json
./harness2 daemon stop
```

Cung cấp `/ui/` (Web Dashboard 5 tab hỗ trợ CRUD đầy đủ), `/api/*` (16 JSON route), `/mcp` (`POST` / `GET` SSE / `DELETE`) và `/healthz` với kiểm tra CSRF (`Host`/`Origin`/`Content-Type`), xác thực Bearer constant-time bằng SHA-256, kiểm tra `MCP-Protocol-Version`, quản lý phiên `Mcp-Session-Id` (tối đa 256 phiên, hết hạn nhàn rỗi 30 phút), SSE watcher thời gian thực và giới hạn body (4 MiB `/mcp`, 1 MiB `/api/*`).

<details>
<summary>Cấu hình JSON / CLI thủ công</summary>

`harness2 mcp` giao tiếp qua **JSON-RPC 2.0 phân tách dòng** trên stdio (và Streamable HTTP qua `--http`), tự thương lượng `protocolVersion`: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`. Hãy đặt biến `HARNESS2_HOME` để plugin và Experience Library luôn trỏ đúng thư mục dù IDE mở ở đâu.

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/duong-dan/toi/harness2",
      "args": ["mcp"],
      "env": {
        "HARNESS2_HOME": "/duong-dan/toi/harness2/.harness2"
      }
    }
  }
}
```

```bash
claude mcp add harness2 -e HARNESS2_HOME=/duong-dan/toi/harness2/.harness2 -- /duong-dan/toi/harness2 mcp
```

Xem cấu hình chi tiết cho từng IDE (**Antigravity, Cursor, Windsurf, VS Code Copilot / Cline / Roo Code, Claude Code, Claude Desktop, Perch, DeepSeek Harness**) tại [docs/vi/MCP.md](docs/vi/MCP.md).
</details>

---

## 27 MCP Tool tích hợp sẵn (+ Plugin động)

Hỗ trợ trọn vẹn nguyên thủy MCP `2025-11-25`: `annotations`, `outputSchema` + `structuredContent`, `completion/complete` (tự gợi ý `domain` & `project`), `logging/setLevel` + `notifications/message`, `notifications/progress`, `notifications/resources/list_changed` (đồng thời được phát bởi SSE watcher), `notifications/tools/list_changed`, `--read-only` và `--max-concurrency`.

- **Prompts:** `harness2_recall`, `harness2_distill`, `harness2_evolve`
- **Resources:** `harness2://experience/index`, `harness2://experience/stats`, `harness2://experience/{domain}`, `harness2://plugins`

| Nhóm | Tool |
|---|---|
| **Bộ nhớ kinh nghiệm (15)** | `harness2_exp_search`, `harness2_exp_for_files`, `harness2_exp_get`, `harness2_exp_add`, `harness2_exp_list`, `harness2_exp_forget`, `harness2_exp_feedback`, `harness2_exp_merge`, `harness2_exp_consolidate`, `harness2_exp_auto_link`, `harness2_exp_upgrade`, `harness2_exp_graph`, `harness2_exp_distill_git`, `harness2_exp_capture_failure`, `harness2_exp_stats` |
| **Kiểm toán Harness (1)** | `harness2_audit_harness` (`json` hoặc `sarif` 2.1.0) |
| **Plugin Host (4 + động)** | `harness2_plugin_list`, `harness2_plugin_call`, `harness2_plugin_doctor`, `harness2_plugin_reload`, và proxy động `plugin__<tên>__<tool>` |
| **Benchmark & Demo (7)** | `harness2_demo`, `harness2_tasks`, `harness2_version`, `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report` |

---

## 18 lệnh CLI trong 1 binary duy nhất

| Lệnh | Chức năng |
|---|---|
| `harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]` | Khởi động MCP `2025-11-25` stdio / Streamable HTTP/HTTPS (phục vụ kèm `/ui/`, `/api/*` và SSE watcher) |
| `harness2 daemon <start\|stop\|status> [--http ADDR] [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]` | Quản lý daemon MCP chạy nền (`daemon.json` `0o600`; token chỉ truyền qua `HARNESS2_MCP_TOKEN`) |
| `harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user\|project] [--http URL] [--token-env VARNAME] [--with-hooks]` | Tự dò và gắn `harness2 mcp` (stdio hoặc HTTP) & hook vào 9 IDE & AI client |
| `harness2 doctor [--fix] [--json] [--profile NAME]` | 6 kiểm tra: binary, kho kinh nghiệm (lock, BOM, hygiene), 9 config IDE, plugin, embedding & `code_drift` chỉ đọc |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|consolidate\|graph\|sync\|distill-git\|for-files\|drift\|auto-link\|upgrade\|stats\|export\|import>` | Cognitive Retrieval v2, truy xuất neo mã nguồn, `drift`, `auto-link`, nâng cấp 1 lệnh `upgrade`, xuất đồ thị, `sync` & `distill-git` |
| `harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json\|text\|sarif]` | Kiểm toán đa IDE (Antigravity, Cursor, Claude Code, Windsurf, Copilot) + SARIF 2.1.0 |
| `harness2 hooks <init\|run> ...` | Sinh template hook reflexion tĩnh (`init <antigravity\|claude-code\|cursor> [--output DIR] [--dry-run] [--force]`) hoặc chạy handler stdin trực tiếp (`run [--ide ...] --event NAME [--budget-chars N] [--domain D] [--project P]`) |
| `harness2 plugin [--profile NAME] <list\|info\|add\|remove\|doctor\|health\|profile\|call [--timeout DUR]>` | Quản lý plugin builtin & external MCP có giám sát, profile và bundle |
| `harness2 demo [--output DIR] [--k N] [--mode both\|parallel\|sequential] [--profile NAME]` | Chạy demo đệ quy cục bộ tất định |
| `harness2 setup <jb\|lab\|wb>` | Cài đặt repo benchmark & overlay |
| `harness2 check --bench <b>` | Kiểm tra điều kiện chạy benchmark |
| `harness2 run --bench <b>` | Chạy adaptation sweep (`--substrate oc\|cx`, `--k`, `--mode`, `--profile`) |
| `harness2 judge --bench <b>` | Chấm điểm và lưu cache `judged.json` |
| `harness2 report --bench <b>` | Xuất bảng tổng kết điểm |
| `harness2 split --bench <b>` | Chia train/test theo domain (từ chối ghi đè file cũ) |
| `harness2 provenance` | Kiểm tra SHA256 trong `third_party/` (chuẩn hóa CRLF/LF) |
| `harness2 bridge` | Bridge OpenAI Responses cho Codex |
| `harness2 version` | Xem phiên bản và nền tảng |

---

## Tài liệu chi tiết

| Ngôn ngữ | Trang chính | MCP (Mọi IDE) | Hướng dẫn & Plugin |
|---|---|---|---|
| **Tiếng Việt** | [README.vi.md](README.vi.md) | [docs/vi/MCP.md](docs/vi/MCP.md) | [Hướng dẫn](docs/vi/GUIDE.md) · [Plugin](docs/vi/PLUGINS.md) |
| **English** | [README.md](README.md) | [docs/MCP.md](docs/MCP.md) | [SETUP](docs/SETUP.md) · [PLUGINS](docs/PLUGINS.md) · [BENCHMARKS](docs/BENCHMARKS.md) · [EXPERIMENTS](docs/EXPERIMENTS.md) |
| **中文** | [README.zh-CN.md](README.zh-CN.md) | [docs/zh-CN/MCP.md](docs/zh-CN/MCP.md) | [指南](docs/zh-CN/GUIDE.md) · [插件](docs/zh-CN/PLUGINS.md) |

---

## Nguồn gốc, Ghi công & Giấy phép

- **Nghiên cứu & mã nguồn Python gốc:** **Harness²: Recursive Agent Harnessing for an Open World** của **Google LLC** — [arXiv:2610.14224](https://arxiv.org/pdf/2610.14224) · [harness2.github.io](https://harness2.github.io).
- **Kho mã nguồn này:** Bản port **Go thuần độc lập** (`go.mod`, 0 dependency ngoài), được mở rộng thêm **MCP stdio/HTTPS server đa IDE & daemon chạy nền**, **Web Dashboard `/ui/` & SSE watcher**, **Experience Library Cognitive Retrieval v2** (truy xuất neo mã nguồn, kiểm tra `drift`, `auto-link`, nâng cấp 1 lệnh, xuất đồ thị, đồng bộ, rút trích git), **hook reflexion trực tiếp**, **lệnh `doctor` 6 hạng mục**, **Harness Auditor đa IDE xuất SARIF** và **host micro-plugin MCP có giám sát** (mã nguồn Python cũ đã được gỡ bỏ).
- **Giấy phép bên thứ ba:** Các overlay, patch và file giấy phép thượng nguồn nằm trong [`third_party/`](third_party/README.md) và [`third_party/licenses/`](third_party/licenses/) (Harvey Labs, JobBench Eval, OpenCode, WorkBuddy-Bench).
- **Giấy phép phát hành:** **[Apache License, Version 2.0](LICENSE)**.

```bibtex
@article{harness2_2026,
  title   = {Harness$^2$: Recursive Agent Harnessing for an Open World},
  author  = {Google LLC},
  journal = {arXiv preprint arXiv:2610.14224},
  year    = {2026}
}
```

---

## Lịch sử Star

<a href="https://star-history.com/#HongSon04/HarnessGo&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date" />
  </picture>
</a>
