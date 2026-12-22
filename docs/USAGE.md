# Cách dùng harness2 (bản Go native cho Windows)

Tài liệu này là hướng dẫn sử dụng thực tế: build, chạy demo, chạy benchmark,
chấm điểm, báo cáo, plugin và MCP. Các tài liệu liên quan:

- `docs/PORT_GO.md` — kiến trúc port, vì sao Go, module map Python → Go
- `docs/MCP.md` — nối harness2 với Perch / Claude Code / DeepSeek Harness
- `docs/PLUGINS.md` — viết plugin (builtin Go hoặc MCP server ngoài)
- `docs/BENCHMARKS.md` — chi tiết từng benchmark (JobBench, LAB, WorkBuddy)
- `docs/SETUP.md` — cài đặt benchmark, model, xác thực

---

## 1. Build

Yêu cầu: Go 1.24+ (máy này có 1.27.4). Không cần cgo, không cần Python cho
framework.

```powershell
cd E:\Code\harness2
go build -o harness2.exe .\cmd\harness2
go build -o harness2-jb-runner.exe .\cmd\harness2-jb-runner
go build -o harness2-gif.exe .\cmd\harness2-gif
```

Kiểm tra:

```powershell
.\harness2.exe version
# harness2 0.1.0-go (native go, windows)
```

Ba binary:

| Binary | Việc |
|---|---|
| `harness2.exe` | CLI chính: demo, run, judge, report, setup, check, plugin, mcp, bridge, split, provenance |
| `harness2-jb-runner.exe` | launcher JobBench OpenCode (thay `jb_opencode_runner.py`); `run --bench jb --substrate oc` tự dùng bản Go khi exe nằm cạnh `harness2.exe` hoặc ở repo root, không có thì fallback sang script Python |
| `harness2-gif.exe` | tạo `assets/harness2-setup.gif` từ README (thay `render_readme_typing.py`) |

---

## 2. Chạy demo (không cần model, không cần credential)

```powershell
.\harness2.exe demo --output runs\demo --k 2 --mode both
```

| Flag | Ý nghĩa |
|---|---|
| `--output`, `-o` | thư mục output (mặc định `runs/demo`) |
| `--k` | scale đệ quy: R=4k rollout, P=3k session (mặc định 2) |
| `--mode` | `both` \| `parallel` \| `sequential` (mặc định `both`) |

Kết quả: `runs\demo\demo.json` với `done`, `failed`, `execution_count`,
`editor_calls`. Demo chạy cả hai mode đệ quy trên 2 task kế toán, dùng
proposer scripted (không gọi model).

---

## 3. Chạy benchmark thật

### 3.1 Cài benchmark (một lần)

```powershell
.\harness2.exe setup jb            # JobBench
.\harness2.exe setup lab           # LAB (harvey-labs)
.\harness2.exe setup wb --subset office   # WorkBuddy (office|web|code)
```

| Flag | Ý nghĩa |
|---|---|
| `--subset` | chỉ cho `wb`: `office` \| `web` \| `code`; bỏ trống = cả ba |
| `--substrate` | `oc` (mặc định) \| `cx` |
| `--dry-run` | in kế hoạch, không chạy lệnh |

`setup` clone dependency đúng pin, áp patch, cài bun/opencode, `uv sync`, và
với `cx` thì cài codex + viết `CODEX_HOME/config.toml`.

### 3.2 Kiểm tra sẵn sàng

```powershell
.\harness2.exe check --bench jb --substrate oc
```

In `Ready: jb/oc; N tasks.` hoặc danh sách `FAIL: ...`. Không gọi model —
lần chạy thật đầu tiên mới là lần gọi model đầu tiên.

### 3.3 Xem trước stream task (không tốn tiền)

```powershell
.\harness2.exe run --bench jb --substrate oc --k 1 --mode parallel --dry-run --max-tasks 2
```

In namespace, thư mục summary, thư mục library, và thứ tự (domain, task).

### 3.4 Chạy sweep thật

```powershell
.\harness2.exe run --bench jb --substrate oc --k 1 --mode parallel --workers 2
```

| Flag | Ý nghĩa |
|---|---|
| `--bench` | `jb` \| `lab` \| `wb` (bắt buộc) |
| `--subset` | chỉ `wb`: `office` \| `web` \| `code` |
| `--substrate` | `oc` (mặc định) \| `cx` |
| `--k` | scale (mặc định 1) |
| `--modes`, `--mode` | `parallel` \| `sequential` (hoặc token `agg`/`seq`), comma list |
| `--seed` | seed thứ tự stream; bỏ trống = thứ tự sorted |
| `--workers` | số domain chạy song song (mặc định 1) |
| `--only-domains` | comma list domain |
| `--max-tasks` | cap số task mỗi domain |
| `--split` | `all` \| `train` \| `test` (mặc định `all`) |
| `--split-file` | file split từ `harness2 split` (bắt buộc khi `--split` là train/test) |
| `--dry-run` | in stream rồi thoát |

Mỗi task: k base rollout → mọi mode → blind selection → `summary.json`.
Ghi đè resume: chạy lại cùng namespace sẽ bỏ qua task đã xong.

### 3.5 Chấm điểm

```powershell
.\harness2.exe judge --bench jb --substrate oc --k 1 --modes parallel
```

| Flag | Ý nghĩa |
|---|---|
| `--bench`, `--subset`, `--substrate`, `--k`, `--seed` | chọn cell/namespace |
| `--modes` | mode cần chấm |
| `--bases` | chấm các base rollout thay vì run được chọn (ghi `base_judged.json`) |

Chỉ chấm run mà selector đã chọn. Judge fail = `ungraded`, không phải 0.
Ghi `judged.json` trong namespace.

### 3.6 Báo cáo

```powershell
.\harness2.exe report --bench jb --substrate oc --k 1 --modes parallel
```

Đọc `judged.json` đã cache, in bảng điểm, pick provenance, cảnh báo.

### 3.7 Chia split theo domain

```powershell
.\harness2.exe split --bench jb --seed 42 --train-fraction 0.5 --output splits\jb.json
```

Với `wb` phải có `--subset`. Ghi file JSON `{benchmark, seed, train_fraction,
train, test}`. Dùng lại bằng `--split-file splits\jb.json` cùng `--split train`
hoặc `--split test` trên `run`, `judge`, `report`.

### 3.8 Kiểm tra checksum asset

```powershell
.\harness2.exe provenance
```

Đối chiếu `dependencies/ASSETS.json` (sha256). In `PASS: N release asset checksums`.

### 3.9 Bridge cho Codex executor

```powershell
.\harness2.exe bridge --model <vertex-model-id> --host 127.0.0.1 --port 0
```

In các dòng `HARNESS2_CODEX_*` để thêm vào `.env`, rồi chạy
`setup <bench> --substrate cx`. Cần LiteLLM và `GOOGLE_CLOUD_PROJECT`.

---

## 4. Plugin

```powershell
.\harness2.exe plugin list
.\harness2.exe plugin info wordcount
.\harness2.exe plugin add <bundle-dir>
.\harness2.exe plugin profile [name]
.\harness2.exe plugin call wordcount wordcount '{"text":"a b c"}'
```

Plugin ngoài: thư mục dưới `.harness2\plugins\<name>\` với `plugin.json` và
entry là một MCP server stdio. Plugin builtin đăng ký trong
`cmd\harness2\plugin.go` (`registerBuiltins`). Chi tiết: `docs/PLUGINS.md`.

---

## 5. MCP server

```powershell
.\harness2.exe mcp
```

Nói MCP qua stdio (JSON-RPC 2.0, newline-delimited). 8 tool:

| Tool | Việc |
|---|---|
| `harness2_version` | phiên bản |
| `harness2_tasks` | task demo + domain |
| `harness2_demo` | chạy demo (`output`, `k`, `mode`) |
| `harness2_check` | kiểm tra cell (`bench`, `subset`, `substrate`) |
| `harness2_run` | chạy sweep (`bench`, `k`, `modes`, `split`, `max_tasks`, `dry_run`) |
| `harness2_judge` | chấm điểm, ghi `judged.json` |
| `harness2_report` | render báo cáo |
| `harness2_plugin_list` | liệt kê plugin |

Nối vào Perch / Claude Code / DeepSeek Harness: xem `docs/MCP.md`.

---

## 6. Biến môi trường (`.env` hoặc shell)

| Biến | Ý nghĩa |
|---|---|
| `GOOGLE_CLOUD_PROJECT` | project Vertex AI |
| `GOOGLE_CLOUD_LOCATION` | region (mặc định `global`) |
| `HARNESS2_SOLVER_MODEL` | model executor, cú pháp `provider/model` |
| `HARNESS2_IMPROVER_MODEL` | model improver (bỏ trống = dùng solver) |
| `HARNESS2_JUDGE_MODEL` | model judge (bare id) |
| `HARNESS2_RUNS_DIR` | thư mục output (mặc định `runs/`) |
| `HARNESS2_CODEX_BASE_URL` / `_API_KEY` / `_MODEL` | cấu hình Codex executor |
| `HARNESS2_JUDGE_BASE_URL` / `_API_KEY` | endpoint judge JobBench |
| `HARNESS2_HOME` | thư mục plugin home (mặc định `<cwd>/.harness2`) |

`harness2` đọc `.env` ở repo root với ngữ nghĩa setdefault (shell thắng).

---

## 7. Cấu trúc output

```
runs/
  demo/                     demo.json, base/, executions/, library/
  jb/                       benchmark runs
    adapt/<namespace>/      summary.json, harnesses/, selection/, context/
    library/<bench>/k<k>-<variant>/<domain>/INDEX.md
    _sweeps/<ns>-<stamp>.json
  lab/
  wb/<subset>/
```

Namespace: `<bench>-<substrate>-<mode><k>[-s<seed>][-<tag>]`.
Ví dụ: `jb-oc-agg1`, `wb-office-cx-seq2-s7`.

---

## 8. Quy trình điển hình

```powershell
# 1. cài
.\harness2.exe setup jb
# 2. kiểm tra
.\harness2.exe check --bench jb --substrate oc
# 3. xem trước
.\harness2.exe run --bench jb --substrate oc --k 1 --mode parallel --dry-run --max-tasks 1
# 4. chạy thật (tốn tiền)
.\harness2.exe run --bench jb --substrate oc --k 1 --mode parallel --max-tasks 1
# 5. chấm
.\harness2.exe judge --bench jb --substrate oc --k 1 --modes parallel
# 6. báo cáo
.\harness2.exe report --bench jb --substrate oc --k 1 --modes parallel
```

---

## 9. Ghi chú Windows

- Không cần WSL, không cần Docker cho framework (WorkBuddy vẫn cần Docker cho
  container của nó).
- `os.killpg` → `taskkill /T /F /PID`; `fcntl.flock` → lock file portable;
  `/tmp` → `os.TempDir()`; `.venv/bin/python` → `Scripts/python.exe`.
- Đường dẫn trong tree harness dùng `/` trên mọi OS.
- `harness2-jb-runner.exe` tự bọc mỗi attempt OpenCode bằng timeout riêng
  (exit 124 khi hết giờ) thay cho lệnh `timeout` của GNU, và giữ nguyên
  newline giữa các event trong file trajectory.
- Biến môi trường Windows (`Path` thay vì `PATH`) được chuẩn hoá về chữ hoa
  khi dựng env cho tiến trình con.
- File cấu hình/skill nên lưu UTF-8 **không BOM** (BOM làm DSH bỏ qua
  `SKILL.md` và có thể làm hỏng parser JSON/YAML).
