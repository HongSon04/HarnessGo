<p align="center">
  <a href="../vi/MCP.md">Tiếng Việt</a> · <a href="../MCP.md">English</a> · <strong>中文</strong>
</p>

# Harness² MCP 服务器（通用版 — Stdio 与 Streamable HTTP）

`harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote]` 是零依赖原生 Go **MCP `2025-11-25`** 服务器（自动协商 `protocolVersion`：`2025-11-25`、`2025-06-18`、`2025-03-26`、`2024-11-05`），同时支持 **stdio**（换行分隔 JSON-RPC 2.0）与 **Streamable HTTP**（`/mcp` + `/healthz`）。兼容**所有支持 MCP 的 IDE 与 AI 客户端**，不仅限于 Antigravity。

---

## 各 IDE / 客户端配置

请将 `/path/to/harness2`（Windows 为 `C:\\path\\to\\harness2.exe`）替换为实际路径，并始终设置 `HARNESS2_HOME`，确保无论客户端从哪个目录启动都能正确解析插件与经验库。也可以直接运行 `harness2 install` 一键配置 9 款已检测到的 IDE。

### 1. Cursor（`~/.cursor/mcp.json` 或 `.cursor/mcp.json`）

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/path/to/harness2/.harness2" }
    }
  }
}
```

### 2. Windsurf（`~/.codeium/windsurf/mcp_config.json`）

使用与 Cursor 相同的 `mcpServers` 配置块。

### 3. VS Code（`.vscode/mcp.json` — GitHub Copilot Agent 模式）

```json
{
  "servers": {
    "harness2": {
      "type": "stdio",
      "command": "/path/to/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/path/to/harness2/.harness2" }
    }
  }
}
```

*（**Cline** / **Roo Code** 请在其 MCP 设置 JSON 中粘贴 Cursor 的 `mcpServers` 配置。）*

### 4. Antigravity App & `agy` CLI（`~/.gemini/config/plugins/harness2/mcp_config.json`）

使用相同 `mcpServers` 配置块。校验命令：

```bash
harness2 audit ~/.gemini/config/plugins/harness2 --ide antigravity
agy plugin validate ~/.gemini/config/plugins/harness2
```

### 5. Claude Desktop（`claude_desktop_config.json`）

使用相同 `mcpServers` 配置块。

### 6. Claude Code CLI

```bash
# Linux / macOS / Git Bash
claude mcp add harness2 -e HARNESS2_HOME="/path/to/harness2/.harness2" -- "/path/to/harness2" mcp
```

```powershell
# Windows PowerShell
claude mcp add harness2 -e HARNESS2_HOME="C:\path\to\harness2\.harness2" -- "C:\path\to\harness2.exe" mcp
```

### 7. Perch Terminal & DeepSeek Harness

- **Perch：** 使用仓库内置 `.perch/mcp.json`。
- **DeepSeek Harness：** 将 `docs/dsh-harness2.cordis.yml` 合并至 `~/.dsh/profiles/desktop/cordis.patch.yml`（运行长基准测试时建议将 `toolCallTimeoutMs` 调至 `3600000`+）。

---

## Streamable HTTP 传输

```bash
# 仅监听回环地址（本机多客户端共享的安全默认模式）
./harness2 mcp --http 127.0.0.1:8787

# 可选只读模式与并发上限
./harness2 mcp --http 127.0.0.1:8787 --read-only --max-concurrency 16

# 非回环绑定必须同时指定 --allow-remote 与令牌（环境变量回退：HARNESS2_MCP_TOKEN）
HARNESS2_MCP_TOKEN="替换为强随机令牌" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote
```

- **端点：** `/mcp`（`POST` JSON-RPC、`GET` SSE 流、`DELETE` 关闭会话）与 `/healthz`。
- **安全机制：**
  - 回环请求严格执行 `Host`、`Origin` 与 `Content-Type` CSRF 校验。
  - SHA-256 恒定时间 Bearer 鉴权（`--auth-token TOKEN` 或 `HARNESS2_MCP_TOKEN`）。
  - `MCP-Protocol-Version` 请求头校验。
  - `Mcp-Session-Id` 会话生命周期：上限 **256** 个并发会话，空闲 TTL **30 分钟**。
  - **4 MiB** 请求体大小上限。
  - **远程绑定保护：** 缺少 `--allow-remote` 或令牌时拒绝绑定非回环地址。内置服务为明文 HTTP，如需跨主机访问**请务必置于 TLS 反向代理之后**（如 Caddy、nginx）。

---

## 22 个内置工具（+ 动态插件代理）

### Experience Library（认知检索引擎 v2）

检索融合 **BM25F + 压缩字符三元组 + 保守英文词干还原 + 26 组双向工程同义词簇（`exact=1.0`、`stem=0.70`、`synonym=0.55`）+ A-MEM 激活扩散（1 跳 `0.35`、2 跳 `0.12`，出边 `1.0x` / 入边 `0.7x`，封顶 `< 0.85 * seedScore`）+ ACT-R 衰减**，并支持越南语 `Đ/đ` 折叠与 CJK 单字/双字分词。配置 `HARNESS2_EMBED_URL`（可选 `HARNESS2_EMBED_MODEL`、`HARNESS2_EMBED_API_KEY`、`HARNESS2_EMBED_ALLOW_PRIVATE=1`）后启用零依赖 3-Way RRF 稠密向量融合：内置防 SSRF `net/http` 客户端、`int8` 量化 `.vectors.json` 缓存（`0o600`），离线时静默回退至 2-Way RRF。

| 工具 | 必填参数 | 可选参数 | 返回 |
|---|---|---|---|
| `harness2_exp_search` | — | `query`、`domain`、`project`、`tag`、`min_confidence`、`limit`（`1..50`，默认 `10`）、`compact`、`include_score_details`、`budget_chars`、`max_tokens`、`include_superseded`、`as_of`（RFC3339）、`spread_hops`（`-1..2`） | `{store_root, compact, results}` |
| `harness2_exp_get` | `id` | `domain` | 完整记录，含 `evidence`、`edits`、`links`、双时态字段与召回统计 |
| `harness2_exp_add` | `domain`、`cue`、`lesson`、`evidence` | `project`、`task`、`confidence`、`tags`、`links`、`supersedes`、`auto_link`、`edits`、`id` | 扁平记录 + `upserted` + `similar_hints` + `conflicts`（密钥拦截） |
| `harness2_exp_list` | — | `domain`、`project` | 领域摘要或单个领域的全部记录 |
| `harness2_exp_forget` | `domain`、`id` | — | `{removed, domain, id}` |
| `harness2_exp_feedback` | `id`、`outcome`（`helpful\|stale\|recalled`） | `domain`、`note` | 更新 ACT-R 计数后的记录（连续 `stale` 自动降级） |
| `harness2_exp_merge` | `from_domain`、`to_domain` | — | `{from, to, moved, merged, skipped}` |
| `harness2_exp_consolidate` | — | `apply`（默认 `false` = 干跑）、`project`、`domain`、`min_similarity`（`0.1..1.0`）、`max_lesson_runes`（`100..8192`）、`stale_threshold`（`1..100`） | 近似重复簇（SimHash + Jaccard）、碎片化项目、过长经验、陈旧候选及归并/归档统计（绝不硬删除） |
| `harness2_exp_capture_failure` | `error_output` | `command`、`domain`、`project`、`budget_chars`（`256..200000`，默认 `4000`） | 只读脱敏分析（抹除凭据/临时路径/行号）→ `{extracted_query, matched_lessons, is_repeat_failure, suggested_cue, distill_hint}` |
| `harness2_exp_stats` | — | — | 总量、置信度分布、项目统计及 hits / helpful / stale 汇总 |

### Harness 审计器

| 工具 | 必填参数 | 可选参数 | 返回 |
|---|---|---|---|
| `harness2_audit_harness` | — | `path`（默认工作区根目录/cwd）、`ide`（逗号分隔：`auto\|all\|antigravity\|cursor\|claude-code\|windsurf\|copilot`）、`format`（`json` 或 `sarif` 2.1.0） | 含 `H2-BUDGET-001`、`H2-DUP-001`、`H2-CONFLICT-001` 及 Hook/MCP/BOM/密钥结果的审计报告，或 SARIF 2.1.0 JSON |

### 动态插件宿主

| 工具 | 必填参数 | 可选参数 | 说明 |
|---|---|---|---|
| `harness2_plugin_list` | — | — | 列出内置与外部插件（不启动子进程；`config` 值脱敏为 `<redacted>`） |
| `harness2_plugin_call` | `plugin`、`tool` | `arguments`、`timeout_ms`（`100..300000`） | 调用指定外部插件工具 |
| `harness2_plugin_doctor` | — | — | 校验插件清单并附带运行时监督 `health` 数组（不启动子进程） |
| `harness2_plugin_reload` | — | — | 热重载当前 Profile 插件、失效工具缓存并推送 `notifications/tools/list_changed` |
| `plugin__<name>__<tool>` | 按插件 Schema | 按插件 Schema | 自动代理外部 MCP 插件工具 |

### 基准测试与演示

- `harness2_demo`、`harness2_tasks`、`harness2_version`
- `harness2_check`、`harness2_run`、`harness2_judge`、`harness2_report`

---

## MCP `2025-11-25` 原语

- **Prompts（`prompts/list`、`prompts/get`）：** `harness2_recall`（`topic`，可选 `project`/`domain`）、`harness2_distill`（`domain`，可选 `project`/`summary`）、`harness2_evolve`（可选 `path`/`domain`）。
- **Resources（`resources/list`、`resources/read`）：** `harness2://experience/index`（`text/markdown`）、`harness2://experience/stats`（`application/json`）、`harness2://plugins`（`application/json`，`config` 已脱敏）及动态 `harness2://experience/<domain>`（模板 `harness2://experience/{domain}`）。
- **自动补全（`completion/complete`）：** 为 Prompt 与 `harness2://experience/{domain}` 提供 `domain` 和 `project` 前缀补全（最多返回 100 项，带 `hasMore`）。
- **日志（`logging/setLevel`）：** 支持 RFC 5424 级别（`debug` 至 `emergency`），通过 `notifications/message` 推送。
- **通知机制：** `notifications/progress`、`notifications/resources/list_changed`、`notifications/tools/list_changed` 与 `notifications/cancelled`。
- **运行参数：** `--read-only`（禁用写操作工具并跳过向量缓存写入）、`--max-concurrency N`（`1..128`，默认 `16`）。

---

## 协议与安全保障

- **严格纯净 stdout（stdio）：** 启动时一次性将 `os.Stdout` 重定向至 `os.Stderr`，stdout 仅通过互斥锁输出 NDJSON JSON-RPC 帧。
- **并发与取消：** `ping`、`tools/list`、`resources/list`、`prompts/list` 即时响应；支持 `notifications/cancelled`。
- **标准 JSON-RPC 2.0 错误码：** `-32700`（解析错误，`id: null`）、`-32600`（请求信封无效）、`-32601`（方法不存在）、`-32602`（参数或工具无效，绝不静默回退 `k` 或 `max_tasks`）。Notification 不返回任何字节。
- **许可证与来源：** Apache-2.0，基于 Google LLC **Harness²**（[arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)）的原生 Go 移植扩展版。受监督插件宿主详见 [../PLUGINS.md](../PLUGINS.md)。
