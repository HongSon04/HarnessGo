<p align="center">
  <a href="README.vi.md">Tiếng Việt</a> · <a href="README.md">English</a> · <strong>中文</strong>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>递归式 Agent Harness 优化 · 通用 MCP <code>2025-11-25</code> 服务器 · 原生 Go（零外部依赖）</strong><br>
  基于 <a href="https://github.com/google-research/harness2">Google Research Harness²</a>（<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>）的原生 Go 移植与扩展，以约 14.5–15.5 MB 单二进制集成 Cognitive Retrieval v2 记忆库、多 IDE SARIF 审计器、安全反思钩子与带监督的动态 MCP 插件宿主，开箱支持 <strong>9 款主流 IDE 与 AI 客户端</strong>。
</p>

<p align="center">
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-GitHub%20Actions-2088FF?logo=githubactions&logoColor=white" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/zh-CN/MCP.md"><img src="https://img.shields.io/badge/MCP-2025--11--25%20%2F%20HTTP-10B981" alt="MCP"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-34A853" alt="License"></a>
</p>

---

## 项目简介

**Harness** 是模型之外让 AI 成为高效 Agent 的全部系统组件：提示词、规则、技能、记忆、钩子、脚本、子代理和插件。**Harness²** 在冻结模型权重的前提下，通过双层递归持续优化 Harness：

1. **任务级递归（`Propose–Probe–Compose`）** — 提出改进方案，在同一任务上探测对比（`R = 4k` 次执行、`P = 3k` 次编辑会话），无需标准答案评分即可合成更优版本。
2. **Harness 级递归（`Experience Library`）** — 将经过验证的 `cue` / `lesson` / `evidence` 记录沉淀到支持双时态与因果图谱的经验库（`INDEX.md` + `EXPERIENCE.md`），供后续任务检索复用。

<p align="center">
  <img src="assets/architecture-go.jpg" alt="Harness² Native Go 架构图 — 适用于所有 MCP IDE" width="100%">
</p>

> **支持所有兼容 MCP stdio 或 Streamable HTTP 的客户端：** Antigravity（`agy`）、Cursor、Windsurf、VS Code（Copilot / Cline / Roo Code）、Claude Code、Claude Desktop、Perch 与 DeepSeek Harness —— **不限于单一 IDE**。

---

## `v1.0.0` 核心升级

### 认知检索引擎 v2（`internal/exp/`）

- **保守英文词干还原 + 26 组双向工程同义词簇**（`exact=1.0`、`stem=0.70`、`synonym=0.55`），叠加 BM25F、字符三元组（Trigram）、越南语 `Đ/đ` 折叠、CJK 单字/双字分词与 ACT-R 衰减。
- **A-MEM 因果图激活扩散**（1 跳 `0.35`、2 跳 `0.12`，出边 `1.0x` / 入边 `0.7x`，封顶 `< 0.85 * seedScore`），支持 `--auto-link` 自动关联。
- **双时态记忆与冲突检测**（`status`：`active|superseded|archived`、`valid_from`、`valid_to`、`supersedes`、`superseded_by`、`conflicts`、`--include-superseded`、`--as-of` 时间点回溯）。
- **上下文预算感知打包**（`--budget-chars`、`--max-tokens`）、**非破坏性记忆归并**（`harness2 exp consolidate [--dry-run|--apply]`，基于 64 位 SimHash + Jaccard，绝不硬删除），以及**可选零依赖 3-Way RRF 稠密向量融合**（`HARNESS2_EMBED_URL`、`HARNESS2_EMBED_MODEL`、`HARNESS2_EMBED_API_KEY`、`HARNESS2_EMBED_ALLOW_PRIVATE=1`），内置防 SSRF `net/http` 客户端与 `int8` 量化 `.vectors.json` 缓存（`0o600`），离线时静默回退至 2-Way RRF。

#### 检索评测（`TestRetrievalEval`，29 正例 / 4 负例）

| 指标 | `v0.4.0` | `v1.0.0` | 提升 |
|---|---:|---:|---:|
| `NDCG@5` | `0.8115` | **`0.9873`** | `+0.1758` |
| `MRR` | `0.8276` | **`0.9828`** | `+0.1552` |
| `Recall@5` | `0.7874` | **`1.0000`** | `+0.2126` |
| `FalsePositiveRate` | `0.5000` | **`0.0000`** | `-0.5000` |
| `synonym`（`n=6`）`NDCG@5` / `Recall@5` | `0.1667` / `0.1667` | **`0.9385` / `1.0000`** | `+0.7718` / `+0.8333` |
| `graph`（`n=2`）`NDCG@5` / `Recall@5` | `0.7662` / `0.4167` | **`1.0000` / `1.0000`** | `+0.2338` / `+0.5833` |

*（覆盖英文、带/不带声调越南语、CJK、代码标识符、拼写容错、词形变化、同义词及 1/2 跳因果关联。）*

#### 延迟与内存基准（`windows/amd64`，i5-14600KF）

| 记录规模 | `v0.4.0` | `v1.0.0` | 提升 |
|---|---|---|---|
| `100` 条 | `373.8 µs` / `23.3 KB` / `103 allocs` | **`187.7 µs` / `9.2 KB` / `69 allocs`** | **快 2.0x，内存降 2.5x** |
| `1,000` 条 | `3.45 ms` / `162.6 KB` / `142 allocs` | **`1.43 ms` / `12.8 KB` / `89 allocs`** | **快 2.4x，内存降 12.7x** |
| `10,000` 条（选择性查询，`TTL=0`） | — | **`374.0 µs` / `6.97 KB` / `54 allocs`** | — |

### 多 IDE 审计器、SARIF 2.1.0、反思钩子与安全加固

- **通用 Harness 审计器：** `harness2 audit [path] [--ide auto|all|antigravity|cursor|claude-code|windsurf|copilot] [--strict] [--fix] [--format json|text|sarif]` 覆盖全部 5 款 IDE，检查常驻 Token 预算（`H2-BUDGET-001`）、重复段落（`H2-DUP-001`）、冲突指令（`H2-CONFLICT-001`）、可疑 Hook 命令、非回环明文 `http://` MCP 地址、BOM、敏感凭据（含 AWS STS、JWT、URL 用户凭据）与 FIFO/符号链接防护，并支持 GitHub Code Scanning **SARIF 2.1.0** 输出。
- **安全反思钩子：** `harness2 hooks init <antigravity|claude-code|cursor> [--output DIR] [--dry-run] [--force]` 生成静态、无 BOM、防注入的钩子与规则模板。
- **高可靠插件监督器：** 崩溃自动重启（指数退避 + 稳定窗口防重启风暴）、`tools/list` TTL 缓存、单次调用 `--timeout` / `timeout_ms`、`plugin health`、6 类强类型 Hook 负载、环境变量凭据擦除与 MCP 侧 `Manifest.Config` 脱敏（`<redacted>`）。详见 [docs/PLUGINS.md](docs/PLUGINS.md)。
- **安全审计与测试覆盖：** 完成红队审计（**0 CRITICAL**；全部 4 个 HIGH、14 个 MEDIUM 及关键 LOW 问题已修复并补充回归测试）。核心包覆盖率：`context` `92.5%`、`demo` `94.9%`、`recursion` `98.2%`、`proposer` `94.2%`、`preflight` `97.1%`。

---

## 为什么选择 Go 而不是 Rust？

对于一个性能瓶颈在 I/O 与模型推理延迟上的轻量级 stdio/HTTP MCP 服务器和插件宿主而言，更快的构建效率、清晰的并发模型以及无痛的跨平台分发，比压榨最后一点 CPU 性能更重要。若用 Rust 构建此类工具，往往需要忍受漫长的 `cargo build` 与体积远超源码的 `target/` 目录。

使用 **Go**，整个零依赖单二进制可在 **2 秒内**完成编译，原生交叉编译覆盖 Windows、macOS 与 Ubuntu，同时保持代码库精简易读。

<p align="center">
  <img src="assets/platforms-go.jpg" alt="HarnessGo 原生支持 Windows、macOS 与 Ubuntu" width="100%">
</p>

## 支持平台

| 操作系统 | 架构 | 安装脚本 | CI 测试 |
|---|---|---|---|
| **Windows** | `amd64` | `install.ps1` / `harness2.exe` | `windows-latest` |
| **macOS** | `arm64`、`amd64` | `install.sh` | `macos-latest` (`-race`) |
| **Ubuntu / Linux** | `amd64`、`arm64` | `install.sh` | `ubuntu-latest` (`-race`) |

---

## 快速开始

### 一行命令安装（无需安装 Go）

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/HongSon04/HarnessGo/main/install.sh | bash
```

```powershell
# Windows PowerShell
irm https://raw.githubusercontent.com/HongSon04/HarnessGo/main/install.ps1 | iex
```

脚本会自动下载最新预编译 Release，并自动运行 `harness2 install` 为所有已检测到的 IDE 配置 MCP。

### 从源码编译

需要 **Go 1.24+**（纯标准库，`CGO_ENABLED=0`，零外部依赖）。

```bash
# 编译原生二进制
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount

# 验证
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 plugin list
```

*(Windows PowerShell 请为输出文件添加 `.exe` 后缀。)*

运行本地确定性演示（需要 `PATH` 中有 Python 3 运行内嵌脚本，无需 API Key）：

```bash
./harness2 demo --output runs/demo --k 2 --mode both
```

---

## 一键接入任意 IDE（单条命令）

自动检测并将 `harness2 mcp` 安全写入 **9 款主流 IDE 与 AI 客户端**（**Antigravity / `agy`、Cursor、Windsurf、VS Code、Cline、Roo Code、Claude Desktop、Claude Code、Perch**），不会覆盖原有 MCP 服务器：

```bash
./harness2 install             # 自动检测并配置全部已安装 IDE
./harness2 install --list      # 查看检测到的 IDE 及配置文件路径
./harness2 install --dry-run   # 预览更改而不写入
./harness2 install --uninstall # 仅移除 harness2，不影响其他服务器
./harness2 install vscode      # 或显式指定单个目标
```

*(Windows PowerShell 请运行 `.\harness2.exe install`，重启 IDE 即可生效！)*

### Streamable HTTP 模式（可选）

```bash
# 仅监听本地回环地址（适合本机多客户端共享）
./harness2 mcp --http 127.0.0.1:8787

# 远程绑定必须同时指定 --allow-remote 与令牌（请置于 TLS 反向代理之后）
HARNESS2_MCP_TOKEN="替换为强随机令牌" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote
```

提供 `/mcp`（`POST` / `GET` SSE / `DELETE`）与 `/healthz` 端点，启用 `Host`/`Origin`/`Content-Type` CSRF 校验、SHA-256 恒定时间 Bearer 鉴权、`MCP-Protocol-Version` 校验、`Mcp-Session-Id` 会话生命周期（上限 256，空闲 TTL 30 分钟）以及 4 MiB 请求体限制。

<details>
<summary>手动 JSON / CLI 配置</summary>

`harness2 mcp` 使用基于 stdio 的**换行分隔 JSON-RPC 2.0**（开启 `--http` 后支持 Streamable HTTP），自动协商 `protocolVersion`：`2025-11-25`、`2025-06-18`、`2025-03-26`、`2024-11-05`。建议设置 `HARNESS2_HOME`，确保无论客户端从哪个目录启动都能正确找到插件与经验库。

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": {
        "HARNESS2_HOME": "/path/to/harness2/.harness2"
      }
    }
  }
}
```

```bash
claude mcp add harness2 -e HARNESS2_HOME=/path/to/harness2/.harness2 -- /path/to/harness2 mcp
```

完整的多 IDE 配置示例（**Antigravity、Cursor、Windsurf、VS Code Copilot / Cline / Roo Code、Claude Code、Claude Desktop、Perch、DeepSeek Harness**）请查看 [docs/zh-CN/MCP.md](docs/zh-CN/MCP.md)。
</details>

---

## 内置 MCP 工具（22 个 + 动态插件代理）

完整支持 MCP `2025-11-25` 原语：工具 `annotations`、`outputSchema` + `structuredContent`、`completion/complete`（自动补全 `domain` 与 `project`）、`logging/setLevel` + `notifications/message`、`notifications/progress`、`notifications/resources/list_changed`、`notifications/tools/list_changed`、`--read-only` 与 `--max-concurrency`。

- **Prompts：** `harness2_recall`、`harness2_distill`、`harness2_evolve`
- **Resources：** `harness2://experience/index`、`harness2://experience/stats`、`harness2://experience/{domain}`、`harness2://plugins`

| 类别 | 工具 |
|---|---|
| **经验记忆库（10）** | `harness2_exp_search`、`harness2_exp_get`、`harness2_exp_add`、`harness2_exp_list`、`harness2_exp_forget`、`harness2_exp_feedback`、`harness2_exp_merge`、`harness2_exp_consolidate`、`harness2_exp_capture_failure`、`harness2_exp_stats` |
| **Harness 审计（1）** | `harness2_audit_harness`（`json` 或 `sarif` 2.1.0） |
| **插件宿主（4 + 动态）** | `harness2_plugin_list`、`harness2_plugin_call`、`harness2_plugin_doctor`、`harness2_plugin_reload`，以及动态 `plugin__<name>__<tool>` |
| **基准测试与演示（7）** | `harness2_demo`、`harness2_tasks`、`harness2_version`、`harness2_check`、`harness2_run`、`harness2_judge`、`harness2_report` |

---

## 16 个 CLI 子命令（单二进制集成）

| 命令 | 说明 |
|---|---|
| `harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote]` | 启动 stdio 或 Streamable HTTP MCP `2025-11-25` 服务器与插件宿主 |
| `harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user\|project]` | 自动检测并接入 9 款 IDE 与 AI 客户端 |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|consolidate\|stats\|export\|import>` | Cognitive Retrieval v2 经验库（`--project`、`--compact`、`--details`、`--budget-chars`、`--max-tokens`、`--supersedes`、`--auto-link`、`--include-superseded`、`--as-of`、`--spread-hops`、`consolidate --dry-run\|--apply`） |
| `harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json\|text\|sarif]` | 多 IDE Harness 审计器（Antigravity、Cursor、Claude Code、Windsurf、Copilot）+ SARIF 2.1.0 |
| `harness2 hooks init <antigravity\|claude-code\|cursor> [--output DIR] [--dry-run] [--force]` | 生成静态、无 BOM、防注入的反思钩子与规则模板 |
| `harness2 plugin [--profile NAME] <list\|info\|add\|remove\|doctor\|health\|profile\|call [--timeout DUR]>` | 管理受监督的内置与外部 MCP 插件、Profile 与 Bundle |
| `harness2 demo [--output DIR] [--k N] [--mode both\|parallel\|sequential] [--profile NAME]` | 本地确定性递归演示 |
| `harness2 setup <jb\|lab\|wb>` | 安装基准测试仓库与 Overlay |
| `harness2 check --bench <b>` | 运行前环境检查 |
| `harness2 run --bench <b>` | 执行适应性扫描（`--substrate oc\|cx`、`--k`、`--mode`、`--profile`） |
| `harness2 judge --bench <b>` | 评分并缓存 `judged.json` |
| `harness2 report --bench <b>` | 输出汇总报告 |
| `harness2 split --bench <b>` | 按领域分层划分 train/test（禁止覆盖已有文件） |
| `harness2 provenance` | 校验 `third_party/` SHA256 校验和（自动规范化 CRLF/LF） |
| `harness2 bridge` | 面向 Codex 的 OpenAI Responses 桥接服务 |
| `harness2 version` | 显示版本与平台信息 |

---

## 文档导航

| 语言 | 主页 | MCP（全 IDE） | 指南与插件 |
|---|---|---|---|
| **Tiếng Việt** | [README.vi.md](README.vi.md) | [docs/vi/MCP.md](docs/vi/MCP.md) | [GUIDE](docs/vi/GUIDE.md) · [PLUGINS](docs/vi/PLUGINS.md) |
| **English** | [README.md](README.md) | [docs/MCP.md](docs/MCP.md) | [SETUP](docs/SETUP.md) · [PLUGINS](docs/PLUGINS.md) · [BENCHMARKS](docs/BENCHMARKS.md) · [EXPERIMENTS](docs/EXPERIMENTS.md) |
| **中文** | [README.zh-CN.md](README.zh-CN.md) | [docs/zh-CN/MCP.md](docs/zh-CN/MCP.md) | [GUIDE](docs/zh-CN/GUIDE.md) · [PLUGINS](docs/zh-CN/PLUGINS.md) |

---

## 原始来源、致谢与许可证

- **原始研究与 Python 参考实现：** **Google LLC** — *Harness²: Recursive Agent Harnessing for an Open World* — [arXiv:2610.14224](https://arxiv.org/pdf/2610.14224) · [harness2.github.io](https://harness2.github.io)。
- **本仓库说明：** 独立的**原生 Go 重写与扩展版**（`go.mod`，零外部依赖），新增了**通用 stdio/HTTP MCP 服务器**、**Cognitive Retrieval v2 经验库**、**多 IDE SARIF 审计器**、**安全反思钩子**与**受监督外部 MCP 微插件宿主**（旧版 Python 包已移除）。
- **第三方声明：** 上游 Runner Overlay、补丁与许可证位于 [`third_party/`](third_party/README.md) 及 [`third_party/licenses/`](third_party/licenses/)（Harvey Labs、JobBench Eval、OpenCode、WorkBuddy-Bench）。
- **开源许可证：** 采用 **[Apache License, Version 2.0](LICENSE)** 许可协议。

```bibtex
@article{harness2_2026,
  title   = {Harness$^2$: Recursive Agent Harnessing for an Open World},
  author  = {Google LLC},
  journal = {arXiv preprint arXiv:2610.14224},
  year    = {2026}
}
```

---

## Star 趋势

<a href="https://star-history.com/#HongSon04/HarnessGo&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date&theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date" />
    <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=HongSon04/HarnessGo&type=Date" />
  </picture>
</a>
