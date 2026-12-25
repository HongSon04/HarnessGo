<p align="center">
  <strong>Tiếng Việt</strong> · <a href="README.md">English</a> · <a href="README.zh-CN.md">中文</a>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>Tối ưu hóa Harness Đệ quy · MCP Server Đa IDE · Go Thuần (0 Dependency)</strong><br>
  Bản port Go native từ <a href="https://github.com/google-research/harness2">Harness² của Google Research</a> (<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>), đóng gói trong một binary duy nhất gồm bộ nhớ kinh nghiệm xuyên phiên, công cụ kiểm toán harness và host plugin MCP động cho <strong>9 IDE &amp; AI client</strong>.
</p>

<p align="center">
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-GitHub%20Actions-2088FF?logo=githubactions&logoColor=white" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/vi/MCP.md"><img src="https://img.shields.io/badge/MCP-M%E1%BB%8Di%20IDE%20%2F%20Client-10B981" alt="MCP"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-34A853" alt="License"></a>
</p>

---

## Harness² là gì?

**Harness** là toàn bộ hệ thống bao quanh mô hình AI để biến nó thành agent hiệu quả: prompt, rule, skill, bộ nhớ, script, subagent và plugin. **Harness²** tối ưu hệ thống đó qua 2 vòng đệ quy mà **không cần fine-tune trọng số mô hình**:

1. **Đệ quy cấp task (`Propose–Probe–Compose`)** — đề xuất chỉnh sửa harness, thử nghiệm trên cùng task (`R = 4k` rollout, `P = 3k` phiên biên tập), rồi tổng hợp bản tốt nhất từ đối chiếu hành vi thực tế mà không cần rubric đáp án.
2. **Đệ quy cấp hệ thống (`Experience Library`)** — đúc kết bài học đã kiểm chứng (`cue` / `lesson` / `evidence`) vào thư viện theo domain (`INDEX.md` + `EXPERIENCE.md`) để AI tra lại ở các task tiếp theo.

<p align="center">
  <img src="assets/architecture-go.jpg" alt="Kiến trúc Harness² Native Go — MCP Server cho mọi IDE" width="100%">
</p>

> **Dùng được cho MỌI IDE / AI client hỗ trợ MCP stdio:** Antigravity (`agy`), Cursor, Windsurf, VS Code (Copilot / Cline / Roo Code), Claude Code, Claude Desktop, Perch và DeepSeek Harness — **không bị khóa riêng vào Antigravity**.

---

## Tại sao chọn Go thay vì Rust?

Với một MCP server stdio và plugin host vốn bị giới hạn bởi tốc độ I/O và phản hồi từ mô hình AI (không phải CPU), ưu tiên hàng đầu là tốc độ phát triển, build nhanh và đóng gói đơn giản. Dùng Rust cho bài toán này đồng nghĩa với việc chờ `cargo build` lâu hơn và gánh thư mục `target/` cồng kềnh không cần thiết.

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

<details>
<summary>Cấu hình JSON / CLI thủ công</summary>

`harness2 mcp` giao tiếp qua **JSON-RPC 2.0 phân tách dòng** trên stdio (tự thương lượng `protocolVersion`: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`) kèm `annotations`, `structuredContent`, `prompts/*`, `resources/*` và `notifications/tools/list_changed`. Hãy đặt biến `HARNESS2_HOME` để plugin và Experience Library luôn trỏ đúng thư mục dù IDE mở ở đâu.

### Cấu hình JSON chuẩn (`Cursor`, `Windsurf`, `VS Code`, `Claude Desktop`, `Antigravity`)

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

### Claude Code CLI

```bash
claude mcp add harness2 -e HARNESS2_HOME=/duong-dan/toi/harness2/.harness2 -- /duong-dan/toi/harness2 mcp
```

Xem cấu hình chi tiết cho từng IDE (**Antigravity, Cursor, Windsurf, VS Code Copilot / Cline / Roo Code, Claude Code, Claude Desktop, Perch, DeepSeek Harness**) tại [docs/vi/MCP.md](docs/vi/MCP.md).
</details>

---

## 20 MCP Tool tích hợp sẵn (+ Plugin động)

- **Tìm kiếm lai BM25F + Trigram ký tự RRF + Suy giảm ACT-R:** tách định danh code (`camelCase`/`snake_case`), gập dấu tiếng Việt (kể cả `Đ/đ`), tách unigram/bigram CJK, gợi ý trùng lặp gần và cache theo mtime từng domain.
- **Hỗ trợ trọn vẹn MCP `2025-11-25`:** `annotations`, `structuredContent` (cho client `2025-06-18`+), MCP **Prompts** (`harness2_recall`, `harness2_distill`, `harness2_evolve`), MCP **Resources** (`harness2://experience/index`, `harness2://experience/stats`, `harness2://experience/{domain}`, `harness2://plugins`) và `notifications/tools/list_changed` khi reload plugin.

| Nhóm | Tool |
|---|---|
| **Bộ nhớ kinh nghiệm** | `harness2_exp_search`, `harness2_exp_get`, `harness2_exp_add`, `harness2_exp_list`, `harness2_exp_forget`, `harness2_exp_feedback`, `harness2_exp_merge`, `harness2_exp_stats` |
| **Kiểm toán Harness** | `harness2_audit_harness` |
| **Plugin Host** | `harness2_plugin_list`, `harness2_plugin_call`, `harness2_plugin_doctor`, `harness2_plugin_reload`, và proxy động `plugin__<tên>__<tool>` |
| **Benchmark & Demo** | `harness2_demo`, `harness2_tasks`, `harness2_version`, `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report` |

---

## 14 lệnh CLI trong 1 binary duy nhất

| Lệnh | Chức năng |
|---|---|
| `harness2 mcp [--profile NAME]` | Khởi động MCP `2025-11-25` stdio server & host plugin động |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|stats\|export\|import>` | Experience Library: tìm kiếm lai BM25F + trigram RRF + ACT-R (`--project`, `--compact`, `--details`), phản hồi hữu ích/lỗi thời, gộp domain, import/export JSON/JSONL, chặn secret |
| `harness2 audit [path]` | Kiểm toán plugin IDE, `.agents/`, rules, skills và `mcp_config.json` |
| `harness2 plugin <list\|info\|add\|remove\|doctor\|profile\|call>` | Quản lý builtin & external MCP plugin, profile, bundle |
| `harness2 demo [--output] [--k] [--mode]` | Chạy demo đệ quy cục bộ tất định |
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
- **Kho mã nguồn này:** Bản port **Go thuần độc lập** (`go.mod`, 0 dependency ngoài), được mở rộng thêm **MCP stdio server đa IDE**, **Experience Library**, **Harness Auditor** và **host micro-plugin MCP ngoài** (mã nguồn Python cũ đã được gỡ bỏ).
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
