<p align="center">
  <strong>Tiếng Việt</strong> · <a href="../MCP.md">English</a> · <a href="../zh-CN/MCP.md">中文</a>
</p>

# Harness² MCP Server (Đa IDE — Dùng cho mọi AI Client)

`harness2 mcp [--profile NAME]` là **stdio MCP server chuẩn JSON-RPC 2.0** (thương lượng `protocolVersion`: `2025-06-18`, `2025-03-26`, `2024-11-05`). Hoạt động trên **tất cả IDE và AI client hỗ trợ MCP stdio**, không riêng gì Antigravity.

---

## Cấu hình cho từng IDE / Client

Thay `/duong-dan/toi/harness2` (trên Windows là `C:\\duong-dan\\toi\\harness2.exe`) và luôn đặt `HARNESS2_HOME` để plugin & Experience Library trỏ đúng chỗ bất kể thư mục làm việc của IDE.

### 1. Cursor (`~/.cursor/mcp.json` hoặc `.cursor/mcp.json`)

```json
{
  "mcpServers": {
    "harness2": {
      "command": "/duong-dan/toi/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/duong-dan/toi/harness2/.harness2" }
    }
  }
}
```

### 2. Windsurf (`~/.codeium/windsurf/mcp_config.json`)

Dùng cùng cấu hình `mcpServers` như Cursor.

### 3. VS Code (`.vscode/mcp.json` — GitHub Copilot Agent Mode)

```json
{
  "servers": {
    "harness2": {
      "type": "stdio",
      "command": "/duong-dan/toi/harness2",
      "args": ["mcp"],
      "env": { "HARNESS2_HOME": "/duong-dan/toi/harness2/.harness2" }
    }
  }
}
```

*(Với **Cline** / **Roo Code**, dán block `mcpServers` của Cursor vào file cấu hình MCP của extension.)*

### 4. Antigravity App & `agy` CLI (`~/.gemini/config/plugins/harness2/mcp_config.json`)

Dùng cùng block `mcpServers`. Kiểm tra hợp lệ bằng:

```bash
harness2 audit ~/.gemini/config/plugins/harness2
agy plugin validate ~/.gemini/config/plugins/harness2
```

### 5. Claude Desktop (`claude_desktop_config.json`)

Dùng cùng block `mcpServers`.

### 6. Claude Code CLI

```bash
# Linux / macOS / Git Bash
claude mcp add harness2 -e HARNESS2_HOME="/duong-dan/toi/harness2/.harness2" -- "/duong-dan/toi/harness2" mcp
```

```powershell
# Windows PowerShell
claude mcp add harness2 -e HARNESS2_HOME="C:\duong-dan\toi\harness2\.harness2" -- "C:\duong-dan\toi\harness2.exe" mcp
```

### 7. Perch Terminal & DeepSeek Harness

- **Perch:** dùng `.perch/mcp.json` sẵn có trong repo.
- **DeepSeek Harness:** ghép `docs/dsh-harness2.cordis.yml` vào `~/.dsh/profiles/desktop/cordis.patch.yml` (nên tăng `toolCallTimeoutMs` lên `3600000`+ nếu chạy sweep benchmark dài).

---

## Danh sách 14 Tool tích hợp sẵn (+ Proxy plugin động)

### Experience Library (Bộ nhớ kinh nghiệm xuyên phiên)

| Tool | Bắt buộc | Tùy chọn | Trả về |
|---|---|---|---|
| `harness2_exp_search` | — | `query`, `domain`, `limit` (`1..50`, mặc định `10`) | `{store_root, results: [{record, score}]}` (hỗ trợ tiếng Việt & CJK) |
| `harness2_exp_add` | `domain`, `cue`, `lesson`, `evidence` | `task`, `confidence`, `tags`, `edits`, `id` | Bản ghi đã lưu (tự khử trùng, chặn lộ secret) |
| `harness2_exp_list` | — | `domain` | Tóm tắt tất cả domain hoặc danh sách trong 1 domain |
| `harness2_exp_forget` | `domain`, `id` | — | `{removed, domain, id}` |

### Kiểm toán Harness

| Tool | Bắt buộc | Tùy chọn | Trả về |
|---|---|---|---|
| `harness2_audit_harness` | — | `path` (mặc định root repo/cwd) | `{path, ok, errors, warnings, stats}` |

### Plugin Host động

| Tool | Bắt buộc | Tùy chọn | Mô tả |
|---|---|---|---|
| `harness2_plugin_list` | — | — | Liệt kê plugin builtin & external (không spawn process) |
| `harness2_plugin_call` | `plugin`, `tool` | `arguments` | Gọi trực tiếp 1 tool trên plugin ngoài |
| `plugin__<tên>__<tool>` | theo schema plugin | theo schema plugin | Proxy động các tool từ external MCP plugin |

### Benchmark & Demo

- `harness2_demo`, `harness2_tasks`, `harness2_version`
- `harness2_check`, `harness2_run`, `harness2_judge`, `harness2_report`

---

## Đảm bảo kỹ thuật

- **Stdout sạch tuyệt đối:** `os.Stdout` được chuyển hướng sang `os.Stderr` đúng 1 lần khi khởi động; chỉ JSON-RPC NDJSON qua mutex được ghi ra stdout.
- **Không treo khi chạy lâu:** `ping`, `tools/list`, `resources/list`, `prompts/list` phản hồi tức thì; hỗ trợ `notifications/cancelled`.
- **Chuẩn JSON-RPC 2.0:** `-32700` (lỗi parse JSON, `id: null`), `-32600` (sai envelope), `-32601` (không rõ method), `-32602` (sai tham số/tool — không bao giờ âm thầm fallback `k` hay `max_tasks`). Notification không nhận byte nào ra stdout.
- **Giấy phép & Nguồn gốc:** Apache-2.0, bản port Go thuần từ **Harness²** của Google LLC ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)).
