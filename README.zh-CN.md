<p align="center">
  <a href="README.vi.md">Tiếng Việt</a> · <a href="README.md">English</a> · <strong>中文</strong>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>递归式 Agent Harness 优化 · 通用 MCP 服务器 · 原生 Go（零外部依赖）</strong><br>
  基于 <a href="https://github.com/google-research/harness2">Google Research Harness²</a>（<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>）的原生 Go 移植与扩展，单二进制集成跨会话经验库、Harness 审计器与动态 MCP 插件宿主，开箱支持 <strong>9 款主流 IDE 与 AI 客户端</strong>。
</p>

<p align="center">
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-GitHub%20Actions-2088FF?logo=githubactions&logoColor=white" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/zh-CN/MCP.md"><img src="https://img.shields.io/badge/MCP-%E9%80%9A%E7%94%A8%20IDE%20%2F%20%E5%AE%A2%E6%88%B7%E7%AB%AF-10B981" alt="MCP"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache%202.0-34A853" alt="License"></a>
</p>

---

## 项目简介

**Harness** 是模型之外让 AI 成为高效 Agent 的全部系统组件：提示词、规则、技能、记忆、脚本、子代理和插件。**Harness²** 在冻结模型权重的前提下，通过双层递归持续优化 Harness：

1. **任务级递归（`Propose–Probe–Compose`）** — 提出改进方案，在同一任务上探测对比（`R = 4k` 次执行、`P = 3k` 次编辑会话），无需标准答案评分即可合成更优版本。
2. **Harness 级递归（`Experience Library`）** — 将经过验证的 `cue` / `lesson` / `evidence` 记录沉淀到按领域组织的经验库（`INDEX.md` + `EXPERIENCE.md`），供后续任务检索复用。

<p align="center">
  <img src="assets/architecture-go.jpg" alt="Harness² Native Go 架构图 — 适用于所有 MCP IDE" width="100%">
</p>

> **支持所有标准 MCP stdio 客户端：** Antigravity（`agy`）、Cursor、Windsurf、VS Code（Copilot / Cline / Roo Code）、Claude Code、Claude Desktop、Perch 与 DeepSeek Harness —— **不限于单一 IDE**。

---

## 为什么选择 Go 而不是 Rust？

对于一个性能瓶颈在 I/O 与模型推理延迟上的轻量级 stdio MCP 服务器和插件宿主而言，更快的构建效率、清晰的并发模型以及无痛的跨平台分发，比压榨最后一点 CPU 性能更重要。若用 Rust 构建此类工具，往往需要忍受漫长的 `cargo build` 与体积远超源码的 `target/` 目录。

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

<details>
<summary>手动 JSON / CLI 配置</summary>

`harness2 mcp` 使用基于 stdio 的**换行分隔 JSON-RPC 2.0**（自动协商 `protocolVersion`：`2025-11-25`、`2025-06-18`、`2025-03-26`、`2024-11-05`），完整支持 `annotations`、`structuredContent`、`prompts/*`、`resources/*` 与 `notifications/tools/list_changed`。建议设置 `HARNESS2_HOME`，确保无论客户端从哪个目录启动都能正确找到插件与经验库。

### 通用 JSON 配置（`Cursor`、`Windsurf`、`VS Code`、`Claude Desktop`、`Antigravity`）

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

### Claude Code CLI

```bash
claude mcp add harness2 -e HARNESS2_HOME=/path/to/harness2/.harness2 -- /path/to/harness2 mcp
```

完整的多 IDE 配置示例（**Antigravity、Cursor、Windsurf、VS Code Copilot / Cline / Roo Code、Claude Code、Claude Desktop、Perch、DeepSeek Harness**）请查看 [docs/zh-CN/MCP.md](docs/zh-CN/MCP.md)。
</details>

---

## 内置 MCP 工具（20 个 + 动态插件代理）

- **混合认知记忆检索：** **BM25F + 字符三元组（Trigram）RRF + ACT-R 衰减**，原生支持代码标识符拆分、越南语 `Đ/đ` 折叠、CJK 单字/双字分词、近似重复提示与按 mtime 失效的领域缓存。
- **完整支持 MCP `2025-11-25`：** 工具 `annotations`、结构化输出 `structuredContent`（`2025-06-18`+）、MCP **Prompts**（`harness2_recall`、`harness2_distill`、`harness2_evolve`）、MCP **Resources**（`harness2://experience/index`、`harness2://experience/stats`、`harness2://experience/{domain}`、`harness2://plugins`）以及热重载通知 `notifications/tools/list_changed`。

| 类别 | 工具 |
|---|---|
| **经验记忆库** | `harness2_exp_search`、`harness2_exp_get`、`harness2_exp_add`、`harness2_exp_list`、`harness2_exp_forget`、`harness2_exp_feedback`、`harness2_exp_merge`、`harness2_exp_stats` |
| **Harness 审计** | `harness2_audit_harness` |
| **插件宿主** | `harness2_plugin_list`、`harness2_plugin_call`、`harness2_plugin_doctor`、`harness2_plugin_reload`，以及动态 `plugin__<name>__<tool>` |
| **基准测试与演示** | `harness2_demo`、`harness2_tasks`、`harness2_version`、`harness2_check`、`harness2_run`、`harness2_judge`、`harness2_report` |

---

## 14 个 CLI 子命令（单二进制集成）

| 命令 | 说明 |
|---|---|
| `harness2 mcp [--profile NAME]` | 启动 stdio MCP `2025-11-25` 服务器与动态插件宿主 |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|stats\|export\|import>` | 跨会话经验库：混合 BM25F + Trigram RRF + ACT-R 检索（`--project`、`--compact`、`--details`）、反馈、合并、JSON/JSONL 导入导出与密钥拦截 |
| `harness2 audit [path]` | 审计 IDE 插件、`.agents/`、规则、技能与 `mcp_config.json` |
| `harness2 plugin <list\|info\|add\|remove\|doctor\|profile\|call>` | 管理内置与外部 MCP 插件、Profile 与 Bundle |
| `harness2 demo [--output] [--k] [--mode]` | 本地确定性递归演示 |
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
- **本仓库说明：** 独立的**原生 Go 重写与扩展版**（`go.mod`，零外部依赖），新增了**通用 stdio MCP 服务器**、**跨会话经验库**、**Harness 审计器**与**外部 MCP 微插件宿主**（旧版 Python 包已移除）。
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
