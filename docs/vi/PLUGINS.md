<p align="center">
  <strong>Tiếng Việt</strong> · <a href="../PLUGINS.md">English</a> · <a href="../zh-CN/PLUGINS.md">中文</a>
</p>

# Kiến trúc Plugin, Hook, Profile & Bundle

Harness² có hệ thống plugin gọn nhẹ lấy cảm hứng từ Cordis:

- **Builtin plugin (Go):** `harness2-demo`, `harness2-exp`, `harness2-hooks` — đăng ký qua `Register()`, tự động gọi `Apply(ctx)` khi nạp và `Dispose()` theo thứ tự **LIFO** khi đóng.
- **External plugin (mọi ngôn ngữ):** một thư mục trong `.harness2/plugins/<tên>/` chứa `plugin.json` (UTF-8 không BOM) và một file thực thi nói MCP stdio.

## Cấu trúc `plugin.json` tối thiểu

```json
{
  "name": "wordcount",
  "version": "0.1.0",
  "description": "Đếm số từ trong văn bản qua MCP stdio.",
  "kind": "tool",
  "entry": "wordcount.exe",
  "args": [],
  "hooks": ["after_task"]
}
```

- `entry` hỗ trợ đường dẫn **tương đối** nằm trong chính thư mục plugin (chặn thoát ra ngoài bằng `..`).
- Biến môi trường nhạy cảm của tiến trình cha được lọc sạch qua `config.ScrubEnv` và chặn ghi đè các biến hệ thống (`PATH`, `HOME`, `LD_PRELOAD`...).

## Lệnh quản lý plugin

```bash
harness2 plugin list                              # chỉ đọc manifest, 0 spawn
harness2 plugin info wordcount                    # lazy-start đúng plugin cần xem
harness2 plugin call wordcount wordcount '{"text":"xin chao"}'
harness2 plugin add examples/plugins/wordcount    # hỗ trợ cả 1 plugin lẫn bundle.json
harness2 plugin profile [tên]                     # xem profile tại .harness2/profiles/<tên>.json
```

## 6 sự kiện Lifecycle Hook

Tất cả đều được phát trong runtime qua `plugin.EmitDefault`:

`before_task` · `after_task` · `after_rollout` · `after_selection` · `before_propose` · `after_propose`

Plugin ngoài đăng ký trong `"hooks": [...]` sẽ nhận notification `harness2/hook` một chiều.
