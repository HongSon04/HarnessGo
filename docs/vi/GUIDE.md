<p align="center">
  <strong>Tiếng Việt</strong> · <a href="../SETUP.md">English</a> · <a href="../zh-CN/GUIDE.md">中文</a>
</p>

# Hướng dẫn sử dụng nhanh Harness² (Go)

## 1. Cài đặt & Build

Cần **Go 1.24+** (không cần dependency ngoài, không cần CGO):

```bash
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount
```

*(Trên Windows PowerShell, thêm `.exe`.)*

Chạy kiểm tra:

```bash
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 plugin list
```

## 2. Dùng Experience Library (giúp AI nhớ bài học cũ)

```bash
# Lưu bài học đã kiểm chứng
./harness2 exp add \
  --domain go-windows \
  --cue "os.Rename loi EXDEV khi khac o dia" \
  --lesson "Fallback copy de quy giu mode roi moi xoa src" \
  --evidence "TestMovePath PASS" \
  --confidence high \
  --tags windows,io

# Tìm kiếm (hỗ trợ tiếng Việt, tiếng Anh, CJK)
./harness2 exp search --query "EXDEV khac o dia"

# Liệt kê domain hoặc xem chi tiết 1 domain
./harness2 exp list
./harness2 exp list --domain go-windows

# Xóa bài học lỗi thời
./harness2 exp forget --domain go-windows --id <id>
```

## 3. Kiểm toán cấu hình plugin / `.agents/`

```bash
./harness2 audit /duong-dan/toi/workspace-hoac-plugin
```

Kiểm tra `plugin.json`, `mcp_config.json`, `hooks.json`, `skills/*/SKILL.md` (frontmatter, trùng tên, >300 dòng), `rules/AGENTS.md` (giới hạn `always_on` 12.000 ký tự), BOM UTF-8 và secret lộ.

## 4. Chạy Demo & Benchmark

```bash
# Demo nội bộ (cần Python 3 trên PATH, không cần API key)
./harness2 demo --output runs/demo --k 2 --mode both

# Benchmark (jb | lab | wb)
./harness2 setup lab
./harness2 check --bench lab --substrate oc
./harness2 run --bench lab --substrate oc --k 1 --mode parallel --dry-run --max-tasks 2
./harness2 judge --bench lab --substrate oc --k 1 --modes parallel
./harness2 report --bench lab --substrate oc --k 1 --modes parallel
```

## 5. Nguồn gốc & Giấy phép

- Dựa trên nghiên cứu gốc **Harness²: Recursive Agent Harnessing for an Open World** — Google LLC ([arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)).
- Giấy phép: **Apache License 2.0** ([LICENSE](../../LICENSE)). Giấy phép bên thứ ba tại [third_party/licenses/](../../third_party/licenses/).
