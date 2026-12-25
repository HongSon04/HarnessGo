<p align="center">
  <strong>Tiếng Việt</strong> · <a href="README.md">English</a> · <a href="README.zh-CN.md">中文</a>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>Tối ưu hóa Harness Đệ quy · MCP <code>2025-11-25</code> Đa IDE · Go Thuần (0 Dependency)</strong><br>
  Bản port Go native từ <a href="https://github.com/google-research/harness2">Harness² của Google Research</a> (<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>), đóng gói gọn trong một binary ~14,5–15,5 MB gồm bộ nhớ Cognitive Retrieval v2, công cụ kiểm toán đa IDE xuất SARIF, hook reflexion an toàn và host plugin MCP có giám sát cho <strong>9 IDE &amp; AI client</strong>.
</p>

<p align="center">
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-GitHub%20Actions-2088FF?logo=githubactions&logoColor=white" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/vi/MCP.md"><img src="https://img.shields.io/badge/MCP-2025--11--25%20%2F%20HTTP-10B981" alt="MCP"></a>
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

## Điểm mới ở `v1.0.0`

### Bộ máy truy xuất nhận thức v2 (`internal/exp/`)

- **Stemmer hậu tố tiếng Anh bảo thủ + 26 cụm từ đồng nghĩa kỹ thuật hai chiều** (`exact=1.0`, `stem=0.70`, `synonym=0.55`), kết hợp BM25F, trigram ký tự, gập dấu tiếng Việt (`Đ/đ`), unigram/bigram CJK và suy giảm ACT-R.
- **Lan truyền kích hoạt đồ thị A-MEM** (1-hop `0.35`, 2-hop `0.12`, chiều đi `1.0x` / chiều về `0.7x`, chặn trần `< 0.85 * seedScore`) cùng tùy chọn `--auto-link`.
- **Bộ nhớ song thời gian & phát hiện mâu thuẫn** (`status`: `active|superseded|archived`, `valid_from`, `valid_to`, `supersedes`, `superseded_by`, `conflicts`, `--include-superseded`, `--as-of`).
- **Đóng gói theo ngân sách ngữ cảnh** (`--budget-chars`, `--max-tokens`), **hợp nhất bộ nhớ không xóa cứng** (`harness2 exp consolidate [--dry-run|--apply]` với SimHash 64-bit + Jaccard), và **tùy chọn 3-Way RRF dense vector 0-dependency** (`HARNESS2_EMBED_URL`, `HARNESS2_EMBED_MODEL`, `HARNESS2_EMBED_API_KEY`, `HARNESS2_EMBED_ALLOW_PRIVATE=1`) dùng `net/http` chống SSRF, cache `.vectors.json` lượng tử hóa `int8` (`0o600`), tự lùi về 2-Way RRF khi offline.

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

| Quy mô kho | `v0.4.0` | `v1.0.0` | Cải thiện |
|---|---|---|---|
| `100` bản ghi | `373.8 µs` / `23.3 KB` / `103 allocs` | **`187.7 µs` / `9.2 KB` / `69 allocs`** | **Nhanh 2,0x, ít RAM 2,5x** |
| `1.000` bản ghi | `3.45 ms` / `162.6 KB` / `142 allocs` | **`1.43 ms` / `12.8 KB` / `89 allocs`** | **Nhanh 2,4x, ít RAM 12,7x** |
| `10.000` bản ghi (lọc chọn lọc, `TTL=0`) | — | **`374.0 µs` / `6.97 KB` / `54 allocs`** | — |

### Kiểm toán đa IDE, SARIF 2.1.0, Reflexion Hook & Gia cố bảo mật

- **Kiểm toán Harness đa IDE:** `harness2 audit [path] [--ide auto|all|antigravity|cursor|claude-code|windsurf|copilot] [--strict] [--fix] [--format json|text|sarif]` rà soát cả 5 IDE, ngân sách token luôn nạp (`H2-BUDGET-001`), đoạn văn trùng lặp (`H2-DUP-001`), chỉ thị mâu thuẫn (`H2-CONFLICT-001`), lệnh hook đáng ngờ, URL MCP `http://` không mã hóa ngoài loopback, BOM, secret (gồm AWS STS, JWT, userinfo trong URL), chặn FIFO/symlink và xuất **SARIF 2.1.0** cho GitHub Code Scanning.
- **Hook Reflexion an toàn:** `harness2 hooks init <antigravity|claude-code|cursor> [--output DIR] [--dry-run] [--force]` sinh template tĩnh, không BOM, chống injection.
- **Giám sát plugin bền bỉ:** tự khởi động lại kèm exponential backoff & stability window, cache `tools/list` theo TTL, giới hạn `--timeout` / `timeout_ms`, lệnh `plugin health`, 6 payload hook có kiểu dữ liệu rõ ràng, lọc biến môi trường nhạy cảm và che `<redacted>` cho `Manifest.Config` qua MCP. Xem [docs/PLUGINS.md](docs/PLUGINS.md).
- **Red-team & Độ phủ test:** Đã rà soát bảo mật (**0 CRITICAL**; khắc phục toàn bộ 4 HIGH, 14 MEDIUM và các lỗi LOW mục tiêu kèm test hồi quy). Độ phủ các gói lõi: `context` `92.5%`, `demo` `94.9%`, `recursion` `98.2%`, `proposer` `94.2%`, `preflight` `97.1%`.

---

## Tại sao chọn Go thay vì Rust?

Với một MCP server stdio/HTTP và plugin host vốn bị giới hạn bởi tốc độ I/O và phản hồi từ mô hình AI (không phải CPU), ưu tiên hàng đầu là tốc độ phát triển, build nhanh và đóng gói đơn giản. Dùng Rust cho bài toán này đồng nghĩa với việc chờ `cargo build` lâu hơn và gánh thư mục `target/` cồng kềnh không cần thiết.

**Go** biên dịch toàn bộ binary **không dependency** chỉ trong **chưa tới 2 giây**, hỗ trợ cross-compile mượt mà sang Windows, macOS và Ubuntu, giúp mã nguồn gọn nhẹ và dễ bảo trì lâu dài.

<p align="center">
  <img src="assets/platforms-go.jpg" alt="HarnessGo chạy native trên Windows, macOS và Ubuntu" width="100%">
</p>

## Nền tảng hỗ trợ

| Hệ điều hành | Kiến trúc | Trình cài đặt | Kiểm thử CI |
|---|---|---|---|
| **Windows** | `amd64` | `install.ps1` / `harness2.exe` | `windows-latest` |
| **macOS** | `arm64`, `amd64` | `install.sh` | `macos-latest` (`-race`) |
| **Ubuntu / Linux** | `amd64`, `arm64` | `install.sh` | `ubuntu-latest` (`-race`) |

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
# Build các binary Go
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount

# Kiểm tra code & test
go vet ./...
go test -count=1 ./...
./harness2 version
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
./harness2 install             # tự dò & cài cho tất cả IDE đang có
./harness2 install --list      # kiểm tra IDE đã nhận diện & đường dẫn config
./harness2 install --dry-run   # xem trước thay đổi (chưa ghi file)
./harness2 install --uninstall # gỡ sạch harness2 mà không ảnh hưởng server khác
./harness2 install vscode      # hoặc chỉ định riêng 1 IDE
```

*(Trên Windows PowerShell: `.\harness2.exe install`, xong mở lại IDE là có luôn!)*

### Chế độ Streamable HTTP (tùy chọn)

```bash
# Chỉ lắng nghe loopback (khuyên dùng khi chia sẻ giữa nhiều client trên máy)
./harness2 mcp --http 127.0.0.1:8787

# Mở remote bắt buộc kèm --allow-remote VÀ token (đặt sau reverse proxy TLS)
HARNESS2_MCP_TOKEN="thay-bang-token-manh" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote
```

Cung cấp `/mcp` (`POST` / `GET` SSE / `DELETE`) và `/healthz` với kiểm tra CSRF (`Host`/`Origin`/`Content-Type`), xác thực Bearer constant-time bằng SHA-256, kiểm tra `MCP-Protocol-Version`, quản lý phiên `Mcp-Session-Id` (tối đa 256 phiên, hết hạn nhàn rỗi 30 phút) và giới hạn body 4 MiB.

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

## 22 MCP Tool tích hợp sẵn (+ Plugin động)

Hỗ trợ trọn vẹn nguyên thủy MCP `2025-11-25`: `annotations`, `outputSchema` + `structuredContent`, `completion/complete` (tự gợi ý `domain` & `project`), `logging/setLevel` + `notifications/message`, `notifications/progress`, `notifications/resources/list_changed`, `notifications/tools/list_changed`, `--read-only` và `--max-concurrency`.

- **Prompts:** `harness2_recall`, `harness2_distill`, `harness2_evolve`
- **Resources:** `harness2://experience/index`, `harness2://experience/stats`, `harness2://experience/{domain}`, `harness2://plugins`

| Nhóm | Tool |
|---|---|
| **Bộ nhớ kinh nghiệm (10)** | `harness2_exp_search`, `harness2_exp_get`, `harness2_exp_add`, `harness2_exp_list`, `harness2_exp_forget`, `harness2_exp_feedback`, `harness2_exp_merge`, `harness2_exp_consolidate`, `harness2_exp_capture_failure`, `harness2_exp_stats` |
| **Kiểm toán Harness (1)** | `harness2_audit_harness` (`json` hoặc `sarif` 2.1.0) |
| **Plugin Host (4 + động)** | `harness2_plugin_list`, `harness2_plugin_call`, `harness2_plugin_doctor`, `harness2_plugin_reload`, và proxy động `plugin__<tên>__<tool>` |
| **Benchmark & Demo (7)** | `harness2_demo`, `harness2_tasks`, `harness2_version`, `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report` |

---

## 16 lệnh CLI trong 1 binary duy nhất

| Lệnh | Chức năng |
|---|---|
| `harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote]` | Khởi động MCP `2025-11-25` stdio / Streamable HTTP server & host plugin động |
| `harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user\|project]` | Tự dò và gắn `harness2 mcp` vào 9 IDE & AI client |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|consolidate\|stats\|export\|import>` | Cognitive Retrieval v2 (`--project`, `--compact`, `--details`, `--budget-chars`, `--max-tokens`, `--supersedes`, `--auto-link`, `--include-superseded`, `--as-of`, `--spread-hops`, `consolidate --dry-run\|--apply`) |
| `harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json\|text\|sarif]` | Kiểm toán đa IDE (Antigravity, Cursor, Claude Code, Windsurf, Copilot) + SARIF 2.1.0 |
| `harness2 hooks init <antigravity\|claude-code\|cursor> [--output DIR] [--dry-run] [--force]` | Sinh hook & rule reflexion tĩnh, không BOM, chống injection |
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
- **Kho mã nguồn này:** Bản port **Go thuần độc lập** (`go.mod`, 0 dependency ngoài), được mở rộng thêm **MCP stdio/HTTP server đa IDE**, **Experience Library Cognitive Retrieval v2**, **Harness Auditor đa IDE xuất SARIF**, **hook reflexion an toàn** và **host micro-plugin MCP có giám sát** (mã nguồn Python cũ đã được gỡ bỏ).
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
