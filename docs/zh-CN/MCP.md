<p align="center">
  <a href="../vi/MCP.md">Tiếng Việt</a> · <a href="../MCP.md">English</a> · <strong>中文</strong>
</p>

# Harness² MCP 服务器（通用版 — 支持所有 IDE）

`harness2 mcp [--profile NAME]` 是标准的**换行分隔 JSON-RPC 2.0 stdio MCP 服务器**（自动协商 `protocolVersion`：`2025-06-18`、`2025-03-26`、`2024-11-05`）。支持**所有兼容 MCP stdio 的 IDE 和 AI 客户端**，不仅限于 Antigravity。

---

## 各 IDE / 客户端配置

请将 `/path/to/harness2`（Windows 为 `C:\\path\\to\\harness2.exe`）替换为实际路径，并始终设置 `HARNESS2_HOME`，确保无论客户端的工作目录在哪里都能正确解析插件与经验库。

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
harness2 audit ~/.gemini/config/plugins/harness2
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

## 14 个内置工具（+ 动态插件代理）

### Experience Library（跨会话经验库）

| 工具 | 必填参数 | 可选参数 | 返回 |
|---|---|---|---|
| `harness2_exp_search` | — | `query`、`domain`、`limit`（`1..50`，默认 `10`） | `{store_root, results: [{record, score}]}`（支持中文/越南语/Unicode） |
| `harness2_exp_add` | `domain`、`cue`、`lesson`、`evidence` | `task`、`confidence`、`tags`、`edits`、`id` | 已保存记录（自动去重、拦截敏感密钥） |
| `harness2_exp_list` | — | `domain` | 领域摘要或单个领域的全部记录 |
| `harness2_exp_forget` | `domain`、`id` | — | `{removed, domain, id}` |

### Harness 审计器

| 工具 | 必填参数 | 可选参数 | 返回 |
|---|---|---|---|
| `harness2_audit_harness` | — | `path`（默认仓库根目录/cwd） | `{path, ok, errors, warnings, stats}` |

### 动态插件宿主

| 工具 | 必填参数 | 可选参数 | 说明 |
|---|---|---|---|
| `harness2_plugin_list` | — | — | 列出内置与外部插件（不启动子进程） |
| `harness2_plugin_call` | `plugin`、`tool` | `arguments` | 调用指定外部插件工具 |
| `plugin__<name>__<tool>` | 按插件 Schema | 按插件 Schema | 自动代理外部 MCP 插件工具 |

### 基准测试与演示

- `harness2_demo`、`harness2_tasks`、`harness2_version`
- `harness2_check`、`harness2_run`、`harness2_judge`、`harness2_report`

---

## 协议与安全保障

- **严格纯净 stdout：** 启动时一次性将 `os.Stdout` 重定向至 `os.Stderr`，stdout 仅通过互斥锁输出 NDJSON JSON-RPC 帧。
- **并发与取消：** `ping`、`tools/list`、`resources/list`、`prompts/list` 即时响应；支持 `notifications/cancelled`。
- **标准 JSON-RPC 2.0 错误码：** `-32700`（解析错误，`id: null`）、`-32600`（请求信封无效）、`-32601`（方法不存在）、`-32602`（参数或工具无效，绝不静默回退 `k` 或 `max_tasks`）。Notification 不返回任何字节。
- **许可证与来源：** Apache-2.0，基于 Google LLC **Harness²**（[arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)）的原生 Go 移植扩展版。
