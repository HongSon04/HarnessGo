<p align="center">
  <a href="../vi/MCP.md">Tiếng Việt</a> · <a href="../MCP.md">English</a> · <strong>中文</strong>
</p>

# Harness² MCP 服务器（通用版 — Stdio、Streamable HTTP 与 Web 仪表盘）

`harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]` 是零依赖原生 Go **MCP `2025-11-25`** 服务器（自动协商 `protocolVersion`：`2025-11-25`、`2025-06-18`、`2025-03-26`、`2024-11-05`），同时支持 **stdio**（换行分隔 JSON-RPC 2.0）、**Streamable HTTP/HTTPS**（`/mcp`、`/healthz`、内嵌 Web 仪表盘 `/ui/`、`/api/*` 及实时 SSE 监听器）与后台守护进程（`harness2 daemon`）。兼容**所有支持 MCP 的 IDE 与 AI 客户端**，不仅限于 Antigravity。

---

## 各 IDE / 客户端配置

请将 `/path/to/harness2`（Windows 为 `C:\\path\\to\\harness2.exe`）替换为实际路径，并始终设置 `HARNESS2_HOME`，确保无论客户端从哪个目录启动都能正确解析插件与经验库。也可以直接运行 `harness2 install` 一键配置 9 款已检测到的 IDE（支持 `--http URL`、`--token-env VARNAME`、`--with-hooks`、`--profile NAME`、`--scope user|project`、`--dry-run` 与 `--uninstall`）。

```bash
# 一键配置 stdio MCP 并生成实时反思钩子
harness2 install --with-hooks

# 或接入共享本机 HTTP 服务器，通过环境变量引用 Bearer 令牌
harness2 install --http http://127.0.0.1:8787 --token-env HARNESS2_MCP_TOKEN

# 全面诊断 6 项指标：二进制、经验库、9 款 IDE 配置、插件、Embedding 与 code_drift
harness2 doctor --fix
```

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

执行 `harness2 install antigravity` 会自动从 `plugins/antigravity/` 解压完整内嵌插件包（包含 skills、`rules/AGENTS.md`、`README.md`、`assets/logo.jpg` 与 `plugin.json`），并将实际二进制路径写入 `mcp_config.json`。GitHub Release 亦独立附带 `harness2_antigravity_plugin_v2.3.0.zip`。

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

## Streamable HTTP 传输、Web 仪表盘与 SSE 监听器

```bash
# 仅监听回环地址（本机多客户端共享安全默认模式，并在 /ui/ 提供 Web 仪表盘）
./harness2 mcp --http 127.0.0.1:8787

# 可选只读模式与并发上限
./harness2 mcp --http 127.0.0.1:8787 --read-only --max-concurrency 16

# 非回环绑定必须同时指定 --allow-remote 与令牌（环境变量回退：HARNESS2_MCP_TOKEN）。
# 可传入 --tls-cert/--tls-key 启用原生 TLS 1.2+（屏蔽明文告警），或置于 TLS 反向代理之后。
HARNESS2_MCP_TOKEN="替换为强随机令牌" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote \
  --tls-cert /path/to/cert.pem --tls-key /path/to/key.pem

# 后台守护进程（daemon.json / daemon.log 权限 0o600；令牌仅经 HARNESS2_MCP_TOKEN 传递）
./harness2 daemon start --http 127.0.0.1:8787 [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]
./harness2 daemon status [--json]
./harness2 daemon stop [--json]
```

- **端点：**
  - `/mcp`（`POST` JSON-RPC、`GET` SSE 流、`DELETE` 关闭会话）
  - `/healthz`
  - `/ui/`（`/` 与 `/ui` 返回 `302` 跳转至 `/ui/`）：零 CDN 内嵌工作台（`//go:embed ui/*`，亮/暗双主题，Bearer 令牌弹窗仅存 `sessionStorage`）。
- **5 个仪表盘标签页（`v2.2.0` 完整 CRUD、升级、自动关联与代码漂移）：**
  - **Search & Score Inspector：** 可视化展示 `BM25F` / `Trigram` / `Spread` / `Vector` / `RRF` 得分分解（支持 `/` 聚焦搜索），新增 `+ New Lesson` 弹窗（`role="dialog"`，按 `Esc` 关闭，支持 `files`/`symbols`/`auto_link` 与 `similar_hints`/`conflicts`），详情抽屉展示 `files`/`symbols` 代码锚点、`valid_from`/`valid_to`、反馈按钮及 `Edit`、`Supersede`（自动预填 `supersedes`）、两步内联确认 `Delete`（`Confirm Delete` / `Cancel`）。`--read-only` 下禁用全部写操作。
  - **Memory Graph：** 可交互 SVG 图谱，支持平移、缩放与筛选（实线 `link`、虚线 `supersedes`，最多 500 节点）。
  - **Consolidate：** 卫生状况干跑与行内确认应用（绝不硬删除），新增 **Legacy Store Upgrade & Auto-Link**（预览、拟增边表格与内联确认应用按钮）及 **Code Drift Detector**（`anchored_records`、`drifted_count`、`missing_file`/`missing_symbol` 列表）。
  - **IDE Audit：** 5 IDE 常驻 Token 仪表盘及可筛选发现列表（严格限定在服务端工作区根目录）。
  - **Plugins：** 运行时监督健康状态（`config` 值脱敏为 `<redacted>`）。
- **16 个受保护的 JSON API 路由（`/api/*`）：**
  - `GET /api/overview` — 版本（`2.3.0`）、只读/鉴权模式、库统计、插件健康数、活跃 SSE 会话及监听器状态
  - `GET /api/search` — 混合检索并附带得分明细（`--read-only` 下跳过向量缓存写入）
  - `GET /api/record` — 按 `id`（可选 `domain`）读取单条记录
  - `POST /api/record/save` — 创建、更新或替代（supersede）记录，支持 `files`、`symbols`、`supersedes`、`auto_link`；返回 `{record, upserted, similar_hints, conflicts}`（校验/密钥错误返回 `400`，不回显密钥；广播 `notifications/resources/list_changed`）
  - `POST /api/record/delete` — 删除 `{domain, id}`（缺参 `400`，未找到 `404`，成功 `200 {deleted: true, domain, id}`；广播 `notifications/resources/list_changed`）
  - `GET /api/graph` — 确定性关系图谱（上限 500 节点）
  - `GET /api/consolidate` — 归并卫生干跑
  - `POST /api/consolidate/apply` — 应用归并（`--read-only` 下禁用；变更时广播 `notifications/resources/list_changed`）
  - `GET /api/upgrade` 与 `POST /api/upgrade/apply` — 旧库升级预览与应用（`include_consolidate`、`min_similarity` `0.05..1.0`、`domain`、`project`；当 `DomainsRewritten > 0 || LinksAdded > 0` 时广播 `notifications/resources/list_changed`）
  - `GET /api/autolink` 与 `POST /api/autolink/apply` — 相似关联预览与应用（`min_similarity` `0.05..1.0`、`max_links_per_record` `1..20`、`same_domain_only`、`domain`、`project`；当 `EdgesAdded > 0` 时广播 `notifications/resources/list_changed`）
  - `GET /api/drift` — 代码漂移检测，严格限定于服务端工作区/`cwd`（忽略调用方 `repo` 查询参数）
  - `POST /api/feedback` — 提交 `helpful` / `stale` 反馈（`--read-only` 下禁用）
  - `GET /api/audit` — 多 IDE 审计（严格绑定服务端工作区根目录，忽略客户端传入的 `path`）
  - `GET /api/plugins` — 脱敏后的插件清单与运行时健康状态
- **实时 SSE 监听器（`mcp_watcher.go`）：** 轮询经验库目录指纹（`root` mtime、`INDEX.md`、排序后的 domain 目录及 `records.json`；默认 `1s`），在检测到外部变更时向打开的 SSE 会话广播 `notifications/resources/list_changed`。
- **安全机制：**
  - 严格执行 `Host`、单值回环 `Origin` 与 `Content-Type` CSRF 校验。
  - `/ui/` 启用严格 CSP（`default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'`）、`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`，全量使用防 XSS DOM/SVG API（无 `innerHTML`/`outerHTML`/`insertAdjacentHTML`/`document.write`/`localStorage`/`eval`/`new Function`）。
  - POST 写操作保护：`--read-only` 返回 `403`，非 JSON `Content-Type` 返回 `415`，请求体超过 1 MiB 返回 `413`。
  - SHA-256 恒定时间 Bearer 鉴权（`--auth-token TOKEN` 或 `HARNESS2_MCP_TOKEN`）。
  - `MCP-Protocol-Version` 请求头校验。
  - `Mcp-Session-Id` 会话生命周期：上限 **256** 个并发会话，空闲 TTL **30 分钟**。
  - 请求体大小上限：`/mcp` **4 MiB**，`/api/*` **1 MiB**。
  - **远程绑定与原生 TLS 保护：** 缺少 `--allow-remote` 或令牌时拒绝绑定非回环地址。传入 `--tls-cert FILE --tls-key FILE` 即可启用 **TLS 1.2+**（须成对指定且校验为可读常规文件，开启后抑制明文告警），也可置于 TLS 反向代理之后（如 Caddy、nginx）。
  - **守护进程凭据隔离：** `harness2 daemon` 将元数据写入 `daemon.json`（`0o600`）、日志写入 `daemon.log`（`0o600`），鉴权令牌仅通过 `HARNESS2_MCP_TOKEN` 环境变量传递（绝不写入磁盘或子进程命令行）。

---

## 27 个内置工具（+ 动态插件代理）

### Experience Library（认知检索引擎 v2 + 代码锚点）

检索融合 **BM25F + 压缩字符三元组 + 保守英文词干还原 + 26 组双向工程同义词簇（`exact=1.0`、`stem=0.70`、`synonym=0.55`）+ A-MEM 激活扩散（1 跳 `0.35`、2 跳 `0.12`，出边 `1.0x` / 入边 `0.7x`，封顶 `< 0.85 * seedScore`）+ ACT-R 衰减**，并支持越南语 `Đ/đ` 折叠与 CJK 单字/双字分词。配置 `HARNESS2_EMBED_URL`（可选 `HARNESS2_EMBED_MODEL`、`HARNESS2_EMBED_API_KEY`、`HARNESS2_EMBED_ALLOW_PRIVATE=1`）后启用零依赖 3-Way RRF 稠密向量融合：内置防 SSRF `net/http` 客户端、`int8` 量化 `.vectors.json` 缓存（`0o600`），离线时静默回退至 2-Way RRF。

所有 `v0.1.0`–`v2.0.0` 旧版 `records.json` 无需迁移即可直接加载（`files`、`symbols`、`valid_from`、`valid_to`、`status`、`supersedes`、`superseded_by` 均为 `omitempty`）。HarnessGo 坚持纯标准库（`CGO_ENABLED=0`），维持轻量**经验/记忆图谱**而不重复引入重型 CGO AST 解析——可通过 `files`/`symbols` 与 `codebase-memory-mcp` 等 AST 服务无缝衔接。

| 工具 | 必填参数 | 可选参数 | 返回 |
|---|---|---|---|
| `harness2_exp_search` | — | `query`、`domain`、`project`、`tag`、`min_confidence`、`limit`（`1..50`，默认 `10`）、`compact`、`include_score_details`、`budget_chars`、`max_tokens`、`include_superseded`、`as_of`（RFC3339）、`spread_hops`（`-1..2`） | `{store_root, compact, results}` |
| `harness2_exp_for_files` | — | `files`（string[]）、`symbols`（string[]）、`domain`、`project`、`limit`（`1..50`，默认 `10`）、`budget_chars`（`1..200000`）、`spread_hops`（`-1..2`）、`compact` | 只读：`{store_root, compact, results}`，按相对路径与符号召回 |
| `harness2_exp_get` | `id` | `domain` | 完整记录，含 `evidence`、`edits`、`links`、`files`、`symbols`、双时态字段与召回统计 |
| `harness2_exp_add` | `domain`、`cue`、`lesson`、`evidence` | `project`、`task`、`confidence`、`tags`、`links`、`files`（string[]）、`symbols`（string[]）、`supersedes`、`auto_link`、`edits`、`id` | 扁平记录 + `upserted` + `similar_hints` + `conflicts`（密钥拦截） |
| `harness2_exp_list` | — | `domain`、`project` | 领域摘要或单个领域的全部记录 |
| `harness2_exp_forget` | `domain`、`id` | — | `{removed, domain, id}` |
| `harness2_exp_feedback` | `id`、`outcome`（`helpful\|stale\|recalled`） | `domain`、`note` | 更新 ACT-R 计数后的记录（连续 `stale` 自动降级） |
| `harness2_exp_merge` | `from_domain`、`to_domain` | — | `{from, to, moved, merged, skipped}` |
| `harness2_exp_consolidate` | — | `apply`（默认 `false` = 干跑）、`project`、`domain`、`min_similarity`（`0.1..1.0`）、`max_lesson_runes`（`100..8192`）、`stale_threshold`（`1..100`） | 近似重复簇（SimHash + Jaccard）、碎片化项目、过长经验、陈旧候选及归并/归档统计（绝不硬删除） |
| `harness2_exp_auto_link` | — | `apply`（默认 `false` = 干跑；`false` 时支持 `--read-only`）、`min_similarity`（默认 `0.14`，范围 `0.05..1.0`）、`max_links_per_record`（默认 `4`，范围 `1..20`）、`same_domain_only`、`domain`、`project` | `{dry_run, scanned_records, records_updated, edges_added, proposed_edges}` |
| `harness2_exp_upgrade` | — | `apply`（默认 `false` = 干跑；`false` 时支持 `--read-only`）、`include_consolidate`、`min_similarity`（`0.05..1.0`）、`domain`、`project` | 无损升级旧库报告（`valid_from_backfilled`、`anchors_backfilled`、`links_added`、`boms_stripped`、`domains_rewritten`） |
| `harness2_exp_graph` | — | `format`（`json\|mermaid\|dot`，默认 `json`）、`domain`、`project`、`include_superseded`、`max_nodes`（`1..1000`，默认 `200`） | 只读导出：`json` 返回 `GraphData`（`nodes`、`edges`、`domains`、`total_records`）；`mermaid`/`dot` 返回 `{format, nodes, edges, diagram}` |
| `harness2_exp_distill_git` | — | `rev`（默认 `HEAD`）、`repo_dir`（按允许根目录校验）、`domain`、`project` | 只读脱敏提炼：`GitDistillDraft`（含 `suggested_*`、`record` 与 `secrets_scrubbed`） |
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
- **通知机制：** `notifications/progress`、`notifications/resources/list_changed`（含实时 SSE 监听器推送）、`notifications/tools/list_changed` 与 `notifications/cancelled`。
- **结构化输出与标注：** 全部 27 个内置工具提供 `annotations`；`2025-06-18`+ 同时返回 `outputSchema` 与 `structuredContent`。
- **运行参数：** `--read-only`（禁用写操作工具、`consolidate`/`auto_link`/`upgrade` 的 `apply=true`、写 API 并跳过向量缓存写入）、`--max-concurrency N`（`1..128`，默认 `16`）、`--tls-cert FILE --tls-key FILE`（TLS 1.2+）。

---

## 协议与安全保障

- **严格纯净 stdout（stdio）：** 启动时一次性将 `os.Stdout` 重定向至 `os.Stderr`，stdout 仅通过互斥锁输出 NDJSON JSON-RPC 帧。自 `v2.2.0` 起，MCP `errOut` 使用互斥锁保护的 `syncWriter` 包装，防止并发工具协程记录日志时发生数据竞态。
- **并发与取消：** `ping`、`tools/list`、`resources/list`、`prompts/list` 即时响应；支持 `notifications/cancelled`。
- **标准 JSON-RPC 2.0 错误码：** `-32700`（解析错误，`id: null`）、`-32600`（请求信封无效）、`-32601`（方法不存在）、`-32602`（参数或工具无效，绝不静默回退 `k` 或 `max_tasks`）。Notification 不返回任何字节。
- **许可证与来源：** Apache-2.0，基于 Google LLC **Harness²**（[arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)）的原生 Go 移植扩展版。受监督插件宿主与反思钩子详见 [../PLUGINS.md](../PLUGINS.md)。
