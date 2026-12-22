<p align="center">
  <a href="README.vi.md">Tiếng Việt</a> · <a href="README.md">English</a> · <strong>中文</strong>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>递归式 Agent Harness 优化 · 通用 MCP 服务器 · 原生 Go（零外部依赖）</strong><br>
  单个二进制文件，为<em>任意</em>支持 MCP 的 IDE 或 AI 客户端提供跨会话经验库、Harness 审计器和动态 MCP 微插件宿主能力。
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

## 为什么选 Go 而不是 Rust？

说实话，我们也很佩服 Rust——但就为了写一个简单轻量的 stdio MCP 服务器去用 Rust，**我的电脑估计当场就炸了**，更别说还要坐等漫长的 `cargo build` 烧掉大半辈子时间，以及一个比源代码还大十倍的 `target/` 目录。

用 **Go** 编译整个零依赖单二进制不到 **2 秒**，轻松交叉编译 Windows、macOS 和 Ubuntu —— 把时间留给真正写功能，而不是帮 CPU 烤暖气。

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

自动检测并将 `harness2 mcp` 安全写入**所有**已安装的 IDE 配置（**Antigravity / `agy`、Cursor、Windsurf、Claude Desktop、Claude Code**），不会覆盖原有 MCP 服务器：

```bash
./harness2 install             # 自动检测并配置全部已安装 IDE
./harness2 install --dry-run   # 预览更改而不写入
./harness2 install vscode      # 或指定单个目标：antigravity | cursor | windsurf | vscode | claude-desktop | claude-code
```

*(Windows PowerShell 请运行 `.\harness2.exe install`，重启 IDE 即可生效！)*

<details>
<summary>手动 JSON / CLI 配置</summary>

`harness2 mcp` 使用基于 stdio 的**换行分隔 JSON-RPC 2.0**（自动协商 `protocolVersion`：`2025-06-18`、`2025-03-26`、`2024-11-05`）。建议设置 `HARNESS2_HOME`，确保无论客户端从哪个目录启动都能正确找到插件与经验库。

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

## 内置 MCP 工具（14 个 + 动态插件代理）

| 类别 | 工具 |
|---|---|
| **经验记忆库** | `harness2_exp_search`、`harness2_exp_add`、`harness2_exp_list`、`harness2_exp_forget` |
| **Harness 审计** | `harness2_audit_harness` |
| **插件宿主** | `harness2_plugin_list`、`harness2_plugin_call`，以及动态 `plugin__<name>__<tool>` |
| **基准测试与演示** | `harness2_demo`、`harness2_tasks`、`harness2_version`、`harness2_check`、`harness2_run`、`harness2_judge`、`harness2_report` |

---

## 14 个 CLI 子命令（单二进制集成）

| 命令 | 说明 |
|---|---|
| `harness2 mcp [--profile NAME]` | 启动 stdio MCP 服务器与动态插件宿主 |
| `harness2 exp <search\|add\|list\|forget>` | 跨会话经验库（支持中文/越南语/Unicode 分词检索、密钥拦截） |
| `harness2 audit [path]` | 审计 IDE 插件、`.agents/`、规则、技能与 `mcp_config.json` |
| `harness2 plugin <list\|info\|add\|profile\|call>` | 管理内置与外部 MCP 插件、Profile 与 Bundle |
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
