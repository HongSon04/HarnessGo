<p align="center">
  <a href="README.vi.md">Tiếng Việt</a> · <a href="README.md">English</a> · <strong>中文</strong>
</p>

<p align="center">
  <img src="assets/banner-go.jpg" alt="Harness² Native Go" width="100%">
</p>

<h1 align="center">HarnessGo <small>(Harness²)</small></h1>

<p align="center">
  <strong>递归式 Agent Harness 优化 · 通用 MCP <code>2025-11-25</code> 服务器与 Web 仪表盘 · 原生 Go（零外部依赖）</strong><br>
  基于 <a href="https://github.com/google-research/harness2">Google Research Harness²</a>（<a href="https://arxiv.org/pdf/2610.14224">arXiv:2610.14224</a>）的原生 Go 移植与扩展，<code>v2.3.0</code> 以约 15 MB 纯标准库单二进制（0 外部依赖、<code>go 1.24</code>、<code>CGO_ENABLED=0</code>、支持通过 <code>/v2</code> 直接 <code>go install</code>）集成代码锚定 Cognitive Retrieval v2 记忆库、原生 TLS、后台 <code>daemon</code>、支持完整 CRUD 的内嵌 <code>/ui/</code> 工作台、实时 SSE 监听器、内嵌 Antigravity 插件包、实时反思钩子、6 项 <code>doctor</code> 诊断、多 IDE SARIF 审计器与受监督 MCP 插件宿主，开箱支持 <strong>9 款主流 IDE 与 AI 客户端</strong>。
</p>

<p align="center">
  <a href="https://github.com/HongSon04/HarnessGo/actions/workflows/ci.yml"><img src="https://github.com/HongSon04/HarnessGo/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.24%2B%20stdlib-00ADD8?logo=go&logoColor=white" alt="Go"></a>
  <a href="docs/zh-CN/MCP.md"><img src="https://img.shields.io/badge/MCP-2025--11--25%20%2F%20HTTP%20%2B%20UI-10B981" alt="MCP"></a>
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

## `v2.3.0` 核心升级

- **6 大目标架构全齐（新增 `windows/arm64`）：** Release 现提供完整 `CGO_ENABLED=0` 预编译包：**`windows/amd64`、`windows/arm64`、`darwin/arm64`、`darwin/amd64`、`linux/amd64` 与 `linux/arm64`**，`install.ps1` 自动识别 Windows ARM64/AMD64。
- **内置并随 Release 发布的 Antigravity 插件包：** 新增可移植的 [`plugins/antigravity/`](plugins/antigravity/)（含 `plugin.json`、`skills/harness2`、`skills/harness2-evolve`、`rules/AGENTS.md`、`README.md`、`assets/logo.jpg`）—— 内嵌进二进制供 `harness2 install antigravity` 离线解压安装，并同步发布独立包 `harness2_antigravity_plugin_v2.3.0.zip`（`plugin.json` 位于压缩包根目录，通过 `audit --strict` 与 `agy plugin validate --strict` 校验）。
- **支持 `go install` 直接从源码安装（`/v2` SIV）：** 将 `go.mod` 模块路径切换为 `github.com/HongSon04/HarnessGo/v2`，Go 1.24+ 可直接执行：
  ```bash
  go install github.com/HongSon04/HarnessGo/v2/cmd/harness2@latest
  ```
- **带测试门禁的 Release 与全绿 3 平台 CI：** `release.yml` 在构建打包前先执行 `vet` + `test` + `-race` 门禁；`ci.yml` 在 **`ubuntu-latest`（`-race`）**、**`windows-latest`** 与 **`macos-15-intel`（`-race`）** 上运行原生测试（避开拥堵的 GitHub ARM64 macOS 队列），并强制执行 **6 目标 `CGO_ENABLED=0` 交叉编译检查**，另保留按需手动触发的 `workflow_dispatch` 原生 `macos-latest`（ARM64）任务。

---

## `v2.2.0` 能力回顾

### `/ui/` 完整 CRUD、升级、自动关联与代码漂移检测

内嵌 Web 仪表盘（`harness2 mcp --http 127.0.0.1:8787`，零 CDN、零 `innerHTML`/`localStorage`/`eval`）现提供 **16 个受保护的 `/api/*` 路由** —— 新增 **7 个接口**，全部受 `Host` / 单值回环 `Origin` / 恒定时间 Bearer 鉴权保护（`--read-only` → `403`、非 JSON → `415`、1 MiB 请求体上限 → `413`，并在变更时通过 SSE 广播 `notifications/resources/list_changed`）：

- **`POST /api/record/save`** — 创建、更新或替代（supersede）经验记录，支持 `files`、`symbols`、`supersedes` 与 `auto_link`；返回 `{record, upserted, similar_hints, conflicts}`（校验或密钥错误返回 `400`，绝不回显密钥内容）。
- **`POST /api/record/delete`** — 按 `{domain, id}` 删除记录（缺参 `400`，未找到 `404`，成功返回 `200 {deleted: true, domain, id}`）。
- **`GET /api/upgrade` 与 `POST /api/upgrade/apply`** — 无损旧库升级预览（dry-run）与应用（`include_consolidate`、`min_similarity` `0.05..1.0`、`domain`、`project`）。
- **`GET /api/autolink` 与 `POST /api/autolink/apply`** — 相似关联预览与应用（`min_similarity` `0.05..1.0`、`max_links_per_record` `1..20`、`same_domain_only`、`domain`、`project`）。
- **`GET /api/drift`** — 代码漂移检测，严格限定于服务端工作区/`cwd`（忽略调用方传入的 `repo` 查询参数）。

**界面更新（依然零 `innerHTML`/`localStorage`/`eval`）：**

- **`+ New Lesson` 弹窗**（`role="dialog"`，按 `Esc` 关闭；`--read-only` 下禁用），涵盖 `domain`/`project`/`cue`/`lesson`/`evidence`/`edits`/`confidence`、逗号分隔的 `tags`/`files`/`symbols`/`links`/`supersedes`、`auto_link` 勾选及 `similar_hints`/`conflicts` 提示。
- **详情抽屉（Detail Drawer）** — 展示 `files`/`symbols` 代码锚点标签与 `valid_from`/`valid_to`，新增 `Edit`、`Supersede`（自动预填 `supersedes`）及两步内联确认 `Delete`（`Confirm Delete` / `Cancel`），`--read-only` 下统一禁用。
- **Consolidate 标签页** — 保留经验库归并，新增 **Legacy Store Upgrade & Auto-Link**（预览、拟增边表格、内联确认应用按钮）与 **Code Drift Detector**（`anchored_records`、`drifted_count` 及 `missing_file`/`missing_symbol` 列表）。

### CI `-race` 竞态加固

- **修复 `MCPClient.Close()` / `cmd.Wait()` 竞态（`internal/plugin/plugin.go`）：** 新增 `reaped atomic.Bool`；当 `CloseReaderTimeout` 先于 `readLoop` 结束时改由后台 reaper 协程等待后回收进程，严格遵守 `os/exec.Cmd.StdoutPipe` 约定。
- **插件测试同步加固（`internal/plugin/plugin_test.go`）：** 读取 `l.client` 时统一加锁 `startMu`，并将无同步的 `cmd.ProcessState` 轮询替换为 `reaped.Load()`。
- **MCP 并发日志安全（`cmd/harness2/mcp.go`）：** 使用互斥锁保护的 `syncWriter` 包装 `errOut`，防止并发工具协程写入 stderr 或测试缓冲时触发数据竞态。

---

## `v2.1.0` 能力回顾

### 向后兼容与一条命令升级旧版经验库（`v0.1.0`–`v2.0.0`）

所有 `v0.1.0`–`v2.0.0` 的旧版 `records.json` **无需迁移即可直接加载**，因为新增字段（`files`、`symbols`、`valid_from`、`valid_to`、`status`、`supersedes`、`superseded_by`）均标记为 `omitempty`。如需补全与增强历史经验库：

```bash
./harness2 exp upgrade --dry-run    # 预览变更（默认安全干跑，不写磁盘）
./harness2 exp upgrade --apply      # 无损补全时间戳、代码锚点与关联边
```

- **`harness2 exp upgrade [--dry-run|--apply] [--consolidate] [--min-similarity F] [--domain D] [--project P]`** — 自动剥离 UTF-8 BOM、回填 `valid_from = created_at`、提取并校验 `files`/`symbols` 锚点、执行 `auto-link`（默认 `min_similarity = 0.14`）、重写整洁的 `EXPERIENCE.md`/`INDEX.md`，并可选运行 `consolidate`。严格幂等，零记录丢失。
- **在真实 96 条记录 / 29 领域经验库临时副本上的实测结果：** 关联边 `0` → `32`，`96/96` 完成 `valid_from` 与锚点回填，`0` 条丢失，第 2 次运行报告 `0` 处变更。

### 代码锚定召回与漂移检测（Drift）

HarnessGo 坚持纯标准库（`CGO_ENABLED=0`、0 外部依赖），仅维护轻量的**经验/记忆图谱**，而不重复造轮子引入重型 CGO AST 解析：`codebase-memory-mcp` 等 AST 服务负责代码调用图，HarnessGo 负责经验证的工程经验，两者通过 `files` 与 `symbols` 干净联动。

- **`harness2 exp for-files [--files f1,f2] [--symbols s1,s2] [--domain D] [--project P] [--limit N] [--budget-chars N] [--spread-hops -1..2] [--compact] [--include-superseded] [file1 file2...]`** — 按相对文件路径与代码符号精准召回经验（支持 1 跳扩散激活）。`harness2 hooks run` 亦在 `PreToolUse`（`Edit`/`Write`/`Read`）中自动触发文件锚定召回。
- **`harness2 exp drift [--repo DIR] [--domain D] [--project P]`** — 符号链接安全检测，定位锚定的 `files` 或 `symbols` 已缺失的活动记录（`missing_file` / `missing_symbol`）。
- **`harness2 doctor`（现为 6 项检查）：** 在 `binary`、`experience_store`、`ide_configs`、`plugins`、`embeddings` 之外新增只读 `code_drift` 检查（未检测到 `.git` 仓库时自动跳过）。

### 新增 3 个 MCP 工具（总计 27 个内置）

- **`harness2_exp_for_files`**（只读）— `files`、`symbols`、`domain`、`project`、`limit`、`budget_chars`、`spread_hops`、`compact`。
- **`harness2_exp_auto_link`** — `apply`（默认 `false` 干跑）、`min_similarity`（默认 `0.14`，范围 `0.05..1.0`）、`max_links_per_record`（默认 `4`，范围 `1..20`）、`same_domain_only`、`domain`、`project`。
- **`harness2_exp_upgrade`** — `apply`（默认 `false` 干跑）、`include_consolidate`、`min_similarity`（`0.05..1.0`）、`domain`、`project`。
- **`harness2_exp_add`** 现支持可选字符串数组 `files` 与 `symbols`。

### 原生 TLS 与后台守护进程

- **原生 TLS（TLS 1.2+）：** `harness2 mcp --http ADDR --tls-cert FILE --tls-key FILE` 成对校验文件并直接提供 HTTPS，开启后不再输出远程明文 HTTP 警告。
- **后台守护进程（第 18 个 CLI 子命令）：** `harness2 daemon <start|stop|status> [--http ADDR] [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]`（默认 `--http 127.0.0.1:8787`）。`daemon.json` 与 `daemon.log` 使用 `0o600` 权限，鉴权令牌**仅通过 `HARNESS2_MCP_TOKEN` 环境变量传递**（绝不落盘或出现在子进程参数中）。

### 测试覆盖率与 Bug 修复（`v2.1.0`）

修复了 `DeliverableImages` 丢弃 `rawExtract` 中 `[]string` 及 `launchOpencode` 的 `renderDir` 临时目录泄漏（`jobbench`），以及 `splitFields` 保留领域名空格和 `parseCellArgsChecked` 去重 `--modes`（`cmd/harness2`）。

| 包名 | 之前 | `v2.1.0` |
|---|---:|---:|
| `internal/benchmarks/lab` | `40.4%` | **`92.6%`** |
| `internal/benchmarks/jobbench` | `32.6%` | **`89.4%`** |
| `internal/exp` | — | **`80.6%`** |
| `cmd/harness2` | `53.7%` | **`69.7%`** |

---

## `v2.0.0` 基础能力

### 内嵌 Web 仪表盘与实时 SSE 监听器

由 `harness2 mcp --http 127.0.0.1:8787` 直接托管，**零 CDN 外部资源**（`//go:embed ui/*`，纯标准库，支持亮/暗双主题）：

- **`GET /ui/`**（`/` 与 `/ui` 自动 `302` 重定向至 `/ui/`）：严格 CSP（`default-src 'self'`、`frame-ancestors 'none'`）、`X-Frame-Options: DENY`、`X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`，100% 防 XSS DOM/SVG API（禁用 `innerHTML`/`localStorage`），Bearer 令牌弹窗仅保存在 `sessionStorage`。
- **5 个工作台标签页：**
  1. **Search & Score Inspector** — 可视化拆解 `BM25F` / `Trigram` / `Spread` / `Vector` / `RRF` 得分，附侧边详情与反馈抽屉（支持 `/` 快捷键聚焦搜索）。
  2. **Memory Graph** — 可交互 SVG 图谱，支持拖拽平移、缩放与过滤（实线 `link`、虚线 `supersedes`，节点上限 500）。
  3. **Consolidate** — 卫生状况干跑检测与行内确认应用（绝不硬删除；`--read-only` 下禁用写入）。
  4. **IDE Audit** — 面向服务端工作区根目录的 5 IDE 常驻 Token 仪表盘与可筛选审计发现。
  5. **Plugins** — 运行时监督健康状态与脱敏 `<redacted>` 配置。
- **9 个基础 JSON API 路由（`v2.2.0` 已扩展至 16 个）：** `/api/overview`、`/api/search`、`/api/record`、`/api/graph`、`/api/consolidate`、`/api/consolidate/apply`、`/api/feedback`、`/api/audit`、`/api/plugins`。
- **实时 SSE 监听器（`mcp_watcher.go`）：** 轮询经验库目录指纹（默认 `1s`），在外部修改经验库时向所有打开的 SSE 会话广播 `notifications/resources/list_changed`。

### 经验库增强工具

- **`harness2 exp graph [--format json|mermaid|dot] [--domain D] [--project P] [--include-superseded] [--max-nodes N]`**（`1..1000`，默认 `200`）— 将 `link` 与 `supersedes` 关系确定性导出为 JSON、Mermaid 或 Graphviz DOT。
- **`harness2 exp sync --remote PATH [--direction both|pull|push] [--dry-run|--apply]`** — 幂等 CRDT/并集合并跨库同步（取最新 `UpdatedAt`、最早 `CreatedAt`/`ValidFrom`、各计数最大值并拒绝密钥；默认 `--dry-run`）。
- **`harness2 exp distill-git [--rev HEAD] [--repo DIR] [--domain D] [--project P] [--save]`** — 安全校验 git rev、自动密钥脱敏，并从单次提交启发式生成 `cue`/`lesson`/`evidence`/`tags` 草稿。
- **`harness2 exp auto-link [--dry-run|--apply] [--min-similarity F] [--max-links N] [--same-domain-only] [--domain D] [--project P]`** — 提议或写入双向关联边（默认 `min_similarity = 0.14`、`max_links = 4`）。

### 实时反思钩子（`harness2 hooks <init|run>`）

- 已统一修正全部 3 款 IDE 规则模板（`antigravity`、`claude-code`、`cursor`）中的工具名（`harness2_exp_search` / `harness2_exp_add`），并默认接入 `harness2 hooks run`。
- **`harness2 hooks run [--ide antigravity|claude-code|cursor|generic] --event NAME [--budget-chars N] [--domain D] [--project P]`** — 从 stdin 读取 JSON（上限 256 KiB，**始终返回退出码 `0`** 以避免阻塞 IDE 工具调用），在 `PreToolUse`（`Edit`/`Write`/`Read`）中自动触发文件锚定召回，并在失败时注入匹配历史经验（Claude Code 输出 `hookSpecificOutput.additionalContext`；Cursor/Antigravity 输出紧凑 JSON）。

### 升级版安装器与统一 `doctor` 诊断

- **`harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user|project] [--http URL] [--token-env VARNAME] [--with-hooks]`** — 支持配置 Streamable HTTP 端点（仅限回环 `http://` 或 `https://`）、通过 `Authorization: Bearer ${VARNAME}` 引用环境变量避免明文落盘，并可联动执行 `hooks init`。
- **`harness2 doctor [--fix] [--json] [--profile NAME]`** — 执行 6 项检查：二进制元数据、经验库健康度（回收过期 `.store.lock`、剥离 UTF-8 BOM、归并卫生扫描）、全部 **9 款 IDE 配置**、无派生进程的插件诊断、可选 Embedding 端点（不泄露 API Key）与只读 `code_drift`。

### 早期 Bug 修复与覆盖率（`v2.0.0`）

共修复 **19 个真实 Bug**，包括 `selection.distil` 泄露熔断的 JSON 转义绕过、`install/extras.go` `hfAllowed` 路径穿越、`workbuddy` tar slip 与空 `RunIDs` panic、`schedule` `[]string` 错误吞没与锁自旋、`judge` `NaN`/`Inf` 与非原子写入、`context` 未闭合 `[` 以及 `recursion` 无类型 nil ledger。

| 包名 | 修复前 | `v2.0.0` |
|---|---:|---:|
| `schedule` | `3.4%` | **`86.7%`** |
| `selection` | `21.2%` | **`88.5%`** |
| `judge` | `15.1%` | **`92.3%`** |
| `report` | `40.3%` | **`100.0%`** |
| `workbuddy` | `16.4%` | **`61.7%`** |
| `install` | `0.0%` | **`53.0%`** |

### 基线能力：认知检索引擎 v2（`v1.0.0`）

保守英文词干还原 + 26 组双向工程同义词簇（`exact=1.0`、`stem=0.70`、`synonym=0.55`），叠加 BM25F、压缩字符三元组、越南语 `Đ/đ` 折叠、CJK 单字/双字分词、ACT-R 衰减、A-MEM 因果图激活扩散（1 跳 `0.35`、2 跳 `0.12`，出边 `1.0x` / 入边 `0.7x`，封顶 `< 0.85 * seedScore`）、双时态冲突检测、上下文预算打包、非破坏性 `consolidate`，以及可选零依赖 3-Way RRF 稠密向量融合（`HARNESS2_EMBED_URL`、`HARNESS2_EMBED_MODEL`、`HARNESS2_EMBED_API_KEY`、`HARNESS2_EMBED_ALLOW_PRIVATE=1`，内置防 SSRF 客户端与 `int8` 量化 `.vectors.json` 缓存 `0o600`）。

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

| 记录规模 | `v0.4.0` | `v1.0.0+` | 提升 |
|---|---|---|---|
| `100` 条 | `373.8 µs` / `23.3 KB` / `103 allocs` | **`187.7 µs` / `9.2 KB` / `69 allocs`** | **快 2.0x，内存降 2.5x** |
| `1,000` 条 | `3.45 ms` / `162.6 KB` / `142 allocs` | **`1.43 ms` / `12.8 KB` / `89 allocs`** | **快 2.4x，内存降 12.7x** |
| `10,000` 条（选择性查询，`TTL=0`） | — | **`168.8 µs/op` / `6.8 KB` / `54 allocs`** | — |

---

## 为什么选择 Go 而不是 Rust？

对于一个性能瓶颈在 I/O 与模型推理延迟上的轻量级 stdio/HTTP MCP 服务器、内嵌工作台和插件宿主而言，更快的构建效率、清晰的并发模型以及无痛的跨平台分发，比压榨最后一点 CPU 性能更重要。若用 Rust 构建此类工具，往往需要忍受漫长的 `cargo build` 与体积远超源码的 `target/` 目录。

使用 **Go**（`go 1.24`，纯标准库，`CGO_ENABLED=0`），整个零依赖单二进制可在 **约 1 秒内**完成编译，原生交叉编译覆盖 Windows、macOS 与 Ubuntu，同时保持代码库精简易读。

<p align="center">
  <img src="assets/platforms-go.jpg" alt="HarnessGo 原生支持 Windows、macOS 与 Ubuntu" width="100%">
</p>

## 支持平台

| 操作系统 | 架构 | 安装脚本 | CI 测试 |
|---|---|---|---|
| **Windows** | `amd64`、`arm64` | `install.ps1` / `harness2.exe` | `windows-latest` + `arm64` 交叉编译 |
| **macOS** | `arm64`、`amd64` | `install.sh` | `macos-15-intel` (`-race`) + `arm64` 交叉编译 |
| **Ubuntu / Linux** | `amd64`、`arm64` | `install.sh` | `ubuntu-latest` (`-race`) + `arm64` 交叉编译 |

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
# 直接从 GitHub 安装（Go 1.24+，/v2 模块路径）
go install github.com/HongSon04/HarnessGo/v2/cmd/harness2@latest

# 或克隆仓库编译全部原生二进制（约 1 秒）
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount

# 验证
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 doctor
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
./harness2 install                                        # 自动检测并配置全部已安装 IDE
./harness2 install --list                                 # 查看检测到的 IDE 及配置文件路径
./harness2 install --dry-run                              # 预览更改而不写入
./harness2 install --with-hooks                           # 同步生成实时反思钩子与规则
./harness2 install --http http://127.0.0.1:8787 \
  --token-env HARNESS2_MCP_TOKEN                          # 接入共享 HTTP 服务并引用令牌环境变量
./harness2 install --uninstall                            # 仅移除 harness2，不影响其他服务器
./harness2 install vscode                                 # 或显式指定单个目标
./harness2 doctor --fix                                   # 检查经验库、9 款 IDE 配置、插件与 Embedding
```

*(Windows PowerShell 请运行 `.\harness2.exe install`，重启 IDE 即可生效！)*

### Streamable HTTP 模式 + Web 仪表盘

```bash
# 仅监听本地回环地址（推荐本机多客户端共享，并在 /ui/ 提供 Web 仪表盘）
./harness2 mcp --http 127.0.0.1:8787

# 远程绑定必须同时指定 --allow-remote 与令牌（可传入 --tls-cert/--tls-key 或置于 TLS 反向代理之后）
HARNESS2_MCP_TOKEN="替换为强随机令牌" \
  ./harness2 mcp --http 0.0.0.0:8787 --allow-remote \
  --tls-cert /path/to/cert.pem --tls-key /path/to/key.pem

# 或作为后台守护进程管理（令牌仅通过 HARNESS2_MCP_TOKEN 环境变量传递）
./harness2 daemon start --http 127.0.0.1:8787
./harness2 daemon status --json
./harness2 daemon stop
```

提供 `/ui/`（支持完整 CRUD 的 5 标签页 Web 仪表盘）、`/api/*`（16 个 JSON 路由）、`/mcp`（`POST` / `GET` SSE / `DELETE`）与 `/healthz` 端点，启用 `Host`/`Origin`/`Content-Type` CSRF 校验、SHA-256 恒定时间 Bearer 鉴权、`MCP-Protocol-Version` 校验、`Mcp-Session-Id` 会话生命周期（上限 256，空闲 TTL 30 分钟）、实时 SSE 监听与请求体上限（`/mcp` 4 MiB、`/api/*` 1 MiB）。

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

## 内置 MCP 工具（27 个 + 动态插件代理）

完整支持 MCP `2025-11-25` 原语：工具 `annotations`、`outputSchema` + `structuredContent`、`completion/complete`（自动补全 `domain` 与 `project`）、`logging/setLevel` + `notifications/message`、`notifications/progress`、`notifications/resources/list_changed`（亦由 SSE 监听器推送）、`notifications/tools/list_changed`、`--read-only` 与 `--max-concurrency`。

- **Prompts：** `harness2_recall`、`harness2_distill`、`harness2_evolve`
- **Resources：** `harness2://experience/index`、`harness2://experience/stats`、`harness2://experience/{domain}`、`harness2://plugins`

| 类别 | 工具 |
|---|---|
| **经验记忆库（15）** | `harness2_exp_search`、`harness2_exp_for_files`、`harness2_exp_get`、`harness2_exp_add`、`harness2_exp_list`、`harness2_exp_forget`、`harness2_exp_feedback`、`harness2_exp_merge`、`harness2_exp_consolidate`、`harness2_exp_auto_link`、`harness2_exp_upgrade`、`harness2_exp_graph`、`harness2_exp_distill_git`、`harness2_exp_capture_failure`、`harness2_exp_stats` |
| **Harness 审计（1）** | `harness2_audit_harness`（`json` 或 `sarif` 2.1.0） |
| **插件宿主（4 + 动态）** | `harness2_plugin_list`、`harness2_plugin_call`、`harness2_plugin_doctor`、`harness2_plugin_reload`，以及动态 `plugin__<name>__<tool>` |
| **基准测试与演示（7）** | `harness2_demo`、`harness2_tasks`、`harness2_version`、`harness2_check`、`harness2_run`、`harness2_judge`、`harness2_report` |

---

## 18 个 CLI 子命令（单二进制集成）

| 命令 | 说明 |
|---|---|
| `harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]` | 启动 stdio 或 Streamable HTTP/HTTPS MCP `2025-11-25` 服务器（同时托管 `/ui/`、`/api/*` 与 SSE 监听器） |
| `harness2 daemon <start\|stop\|status> [--http ADDR] [--auth-token TOK] [--allow-remote] [--tls-cert F --tls-key F] [--profile NAME] [--read-only] [--json]` | 管理后台 HTTP/HTTPS MCP 守护进程（`daemon.json` `0o600`；令牌仅通过 `HARNESS2_MCP_TOKEN` 传递） |
| `harness2 install [target] [--list] [--dry-run] [--uninstall] [--profile NAME] [--scope user\|project] [--http URL] [--token-env VARNAME] [--with-hooks]` | 自动检测并接入 `harness2 mcp`（stdio 或 HTTP）及可选钩子至 9 款 IDE 与 AI 客户端 |
| `harness2 doctor [--fix] [--json] [--profile NAME]` | 6 项检查：二进制、经验库（过期锁回收、BOM 剥离、卫生扫描）、9 款 IDE 配置、插件、Embedding 与只读 `code_drift` |
| `harness2 exp <search\|add\|get\|list\|forget\|feedback\|merge\|consolidate\|graph\|sync\|distill-git\|for-files\|drift\|auto-link\|upgrade\|stats\|export\|import>` | Cognitive Retrieval v2 经验库、代码锚定召回、`drift`、`auto-link`、一键 `upgrade`、图谱导出、`sync` 与 `distill-git` |
| `harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json\|text\|sarif]` | 多 IDE Harness 审计器（Antigravity、Cursor、Claude Code、Windsurf、Copilot）+ SARIF 2.1.0 |
| `harness2 hooks <init\|run> ...` | 生成静态反思模板（`init <antigravity\|claude-code\|cursor> [--output DIR] [--dry-run] [--force]`）或运行实时 stdin 钩子处理器（`run [--ide ...] --event NAME [--budget-chars N] [--domain D] [--project P]`） |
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
- **本仓库说明：** 独立的**原生 Go 重写与扩展版**（`go.mod`，零外部依赖），新增了**通用 stdio/HTTPS MCP 服务器与后台守护进程**、**内嵌 `/ui/` Web 仪表盘与 SSE 监听器**、**Cognitive Retrieval v2 经验库**（代码锚定召回、漂移检测、`auto-link`、一键升级、图谱导出、同步与 git 提炼）、**实时反思钩子**、**6 项 `doctor` 诊断**、**多 IDE SARIF 审计器**与**受监督外部 MCP 微插件宿主**（旧版 Python 包已移除）。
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
