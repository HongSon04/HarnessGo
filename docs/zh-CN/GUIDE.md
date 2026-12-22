<p align="center">
  <a href="../vi/GUIDE.md">Tiếng Việt</a> · <a href="../SETUP.md">English</a> · <strong>中文</strong>
</p>

# Harness²（Go）快速使用指南

## 1. 安装与编译

需要 **Go 1.24+**（零外部依赖，无需 CGO）：

```bash
go build -o harness2 ./cmd/harness2
go build -o harness2-jb-runner ./cmd/harness2-jb-runner
go build -o examples/plugins/wordcount/wordcount ./examples/plugins/wordcount
```

*(Windows PowerShell 请添加 `.exe` 后缀。)*

验证：

```bash
go vet ./...
go test -count=1 ./...
./harness2 version
./harness2 plugin list
```

## 2. 使用跨会话经验库

```bash
# 记录经过验证的经验
./harness2 exp add \
  --domain go-windows \
  --cue "跨盘符 os.Rename 报错 EXDEV" \
  --lesson "回退为保留权限的递归复制，确认成功后再删除源目录" \
  --evidence "TestMovePath PASS" \
  --confidence high \
  --tags windows,io

# 检索（支持中文、越南语、英文）
./harness2 exp search --query "跨盘符 EXDEV"

# 列出所有领域或指定领域记录
./harness2 exp list
./harness2 exp list --domain go-windows

# 删除过期记录
./harness2 exp forget --domain go-windows --id <id>
```

## 3. 审计插件 / `.agents/` 配置

```bash
./harness2 audit /path/to/workspace-or-plugin
```

自动检查 `plugin.json`、`mcp_config.json`、`hooks.json`、`skills/*/SKILL.md`（frontmatter、重名、>300 行）、`rules/AGENTS.md`（常驻文本 12,000 字符预警）、UTF-8 BOM 与硬编码密钥。

## 4. 运行演示与基准测试

```bash
# 本地确定性演示（需 Python 3，无需 API Key）
./harness2 demo --output runs/demo --k 2 --mode both

# 基准测试（jb | lab | wb）
./harness2 setup lab
./harness2 check --bench lab --substrate oc
./harness2 run --bench lab --substrate oc --k 1 --mode parallel --dry-run --max-tasks 2
./harness2 judge --bench lab --substrate oc --k 1 --modes parallel
./harness2 report --bench lab --substrate oc --k 1 --modes parallel
```

## 5. 原始来源与许可证

- 基于 Google LLC 原始研究 **Harness²: Recursive Agent Harnessing for an Open World**（[arXiv:2610.14224](https://arxiv.org/pdf/2610.14224)）。
- 许可证：**Apache License 2.0**（[LICENSE](../../LICENSE)）。第三方许可文件见 [third_party/licenses/](../../third_party/licenses/)。
