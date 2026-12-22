<p align="center">
  <a href="../vi/PLUGINS.md">Tiếng Việt</a> · <a href="../PLUGINS.md">English</a> · <strong>中文</strong>
</p>

# 插件架构、Hook、Profile 与 Bundle

Harness² 提供受 Cordis 启发的轻量插件系统：

- **内置插件（Go）：** `harness2-demo`、`harness2-exp`、`harness2-hooks` —— 注册时自动调用 `Apply(ctx)`，关闭时按 **LIFO** 顺序执行 `Dispose()`。
- **外部插件（任意语言）：** 放置于 `.harness2/plugins/<name>/`，包含无 BOM UTF-8 的 `plugin.json` 与实现 MCP stdio 的可执行文件。

## 最小 `plugin.json` 示例

```json
{
  "name": "wordcount",
  "version": "0.1.0",
  "description": "通过 MCP stdio 统计文本词数。",
  "kind": "tool",
  "entry": "wordcount.exe",
  "args": [],
  "hooks": ["after_task"]
}
```

- `entry` 支持相对于插件目录的**相对路径**（严格禁止 `..` 路径穿越）。
- 启动外部插件时会通过 `config.ScrubEnv` 过滤父进程敏感环境变量，并阻止覆盖系统受保护变量（`PATH`、`HOME`、`LD_PRELOAD` 等）。

## 管理命令

```bash
harness2 plugin list                              # 仅读清单，不启动子进程
harness2 plugin info wordcount                    # 按需懒启动目标插件
harness2 plugin call wordcount wordcount '{"text":"hello world"}'
harness2 plugin add examples/plugins/wordcount    # 同时支持单插件目录与 bundle.json
harness2 plugin profile [name]                    # 查看 .harness2/profiles/<name>.json
```

## 6 个运行时 Hook 事件

全部通过 `plugin.EmitDefault` 在核心流程中触发：

`before_task` · `after_task` · `after_rollout` · `after_selection` · `before_propose` · `after_propose`

在 `"hooks": [...]` 中订阅的外部插件会收到单向 `harness2/hook` 通知。
