package tree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeAuditTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func containsSubstr(items []string, sub string) bool {
	for _, s := range items {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestAuditAntigravityHarnessValidPlugin(t *testing.T) {
	dir := t.TempDir()

	writeAuditTestFile(t, dir, "assets/logo.png", "png")
	writeAuditTestFile(t, dir, "plugin.json", `{
  "name": "demo-plugin",
  "displayName": "Demo Plugin",
  "description": "A valid test plugin",
  "version": "1.0.0",
  "author": "harness2",
  "homepage": "https://example.com",
  "repository": "https://github.com/example/demo-plugin",
  "logo": "assets/logo.png",
  "suggestedPrompts": ["One", "Two", "Three"],
  "disabled": false
}`)
	writeAuditTestFile(t, dir, "mcp_config.json", `{
  "mcpServers": {
    "local-go": {
      "command": "go"
    },
    "remote-api": {
      "url": "https://example.com/mcp"
    },
    "remote-alt": {
      "serverUrl": "http://localhost:8080/mcp"
    }
  }
}`)
	writeAuditTestFile(t, dir, "hooks.json", `{"hooks": {}}`)
	writeAuditTestFile(t, dir, "skills/alpha-skill/SKILL.md", "---\nname: alpha-skill\ndescription: Does alpha work\n---\n\n# Alpha\n")
	writeAuditTestFile(t, dir, ".agents/skills/beta-skill/SKILL.md", "---\nname: beta-skill\ndescription: |\n  Does beta work\n---\n\n# Beta\n")
	writeAuditTestFile(t, dir, "agents/reviewer.md", "# Reviewer\n")
	writeAuditTestFile(t, dir, ".agents/agents/planner.md", "# Planner\n")
	writeAuditTestFile(t, dir, "AGENTS.md", "Root agents rule.\n")
	writeAuditTestFile(t, dir, "GEMINI.md", "Root gemini rule.\n")
	writeAuditTestFile(t, dir, "rules/AGENTS.md", "# Plugin Rules\nPlain markdown only.\n")
	writeAuditTestFile(t, dir, ".agents/rules/style.md", "# Style\n")

	report := AuditAntigravityHarness(dir)
	if !report.OK {
		t.Fatalf("expected OK=true, got errors: %v", report.Errors)
	}
	if len(report.Errors) != 0 {
		t.Fatalf("expected 0 errors, got: %v", report.Errors)
	}
	if len(report.Warnings) != 0 {
		t.Fatalf("expected 0 warnings, got: %v", report.Warnings)
	}
	if report.Path != dir {
		t.Errorf("Path = %q, want %q", report.Path, dir)
	}

	wantStats := AuditStats{
		PluginJSON:     true,
		MCPConfig:      true,
		HooksJSON:      true,
		SkillCount:     2,
		RuleCount:      4,
		AgentCount:     2,
		AlwaysOnChars:  len("Root agents rule.\n") + len("Root gemini rule.\n") + len("# Plugin Rules\nPlain markdown only.\n") + len("# Style\n"),
		MCPServerCount: 3,
	}
	if report.Stats != wantStats {
		t.Errorf("Stats = %+v, want %+v", report.Stats, wantStats)
	}
}

func TestAuditAntigravityHarnessSkillErrors(t *testing.T) {
	dir := t.TempDir()

	writeAuditTestFile(t, dir, "skills/no-fm/SKILL.md", "# No frontmatter here\n")
	writeAuditTestFile(t, dir, "skills/bad-name/SKILL.md", "---\nname: Bad_Name\ndescription: Invalid name\n---\n")
	writeAuditTestFile(t, dir, "skills/dup-one/SKILL.md", "---\nname: shared-skill\ndescription: First copy\n---\n")
	writeAuditTestFile(t, dir, ".agents/skills/dup-two/SKILL.md", "---\nname: shared-skill\ndescription: Second copy\n---\n")

	report := AuditAntigravityHarness(dir)
	if report.OK {
		t.Fatalf("expected OK=false")
	}
	if report.Stats.SkillCount != 4 {
		t.Errorf("SkillCount = %d, want 4", report.Stats.SkillCount)
	}
	if !containsSubstr(report.Errors, "skills/no-fm/SKILL.md") {
		t.Errorf("expected missing frontmatter error, got: %v", report.Errors)
	}
	if !containsSubstr(report.Errors, "Bad_Name") {
		t.Errorf("expected bad skill name error, got: %v", report.Errors)
	}
	if !containsSubstr(report.Errors, "duplicate skill name") {
		t.Errorf("expected duplicate skill name error, got: %v", report.Errors)
	}
}

func TestAuditAntigravityHarnessMCPAndPluginErrors(t *testing.T) {
	dir := t.TempDir()

	writeAuditTestFile(t, dir, "plugin.json", `{
  "name": "InvalidName",
  "description": "",
  "logo": "missing.png"
}`)
	writeAuditTestFile(t, dir, "mcp_config.json", `{
  "mcpServers": {
    "missing-bin": {
      "command": "definitely-nonexistent-harness2-binary-xyz"
    },
    "missing-path": {
      "command": "./bin/does-not-exist"
    },
    "bad-url": {
      "url": "ftp://example.com/mcp"
    },
    "empty-server": {}
  }
}`)
	writeAuditTestFile(t, dir, "hooks.json", `["not", "an", "object"]`)

	report := AuditAntigravityHarness(dir)
	if report.OK {
		t.Fatalf("expected OK=false")
	}
	if report.Stats.MCPServerCount != 4 {
		t.Errorf("MCPServerCount = %d, want 4", report.Stats.MCPServerCount)
	}
	for _, want := range []string{
		"plugin.json",
		"missing.png",
		"missing-bin",
		"missing-path",
		"bad-url",
		"empty-server",
		"hooks.json",
	} {
		if !containsSubstr(report.Errors, want) {
			t.Errorf("expected error mentioning %q, got: %v", want, report.Errors)
		}
	}
}

func TestAuditAntigravityHarnessWarnings(t *testing.T) {
	dir := t.TempDir()

	// plugin.json with unknown field, >3 suggestedPrompts, and UTF-8 BOM
	bom := "\xef\xbb\xbf"
	writeAuditTestFile(t, dir, "plugin.json", bom+`{
  "name": "warn-plugin",
  "description": "Triggers warnings",
  "suggestedPrompts": ["a", "b", "c", "d"],
  "extraField": true
}`)

	// Bloated AGENTS.md (>12000 runes) + fake secret patterns
	bloated := strings.Repeat("a", 12005) + "\n" +
		"OPENAI=sk-abcdefghijklmnopqrstuvwxyz1234\n" +
		"GOOGLE=AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz\n" +
		"GITHUB=ghp_0123456789abcdefghijklmnop\n" +
		"AWS=AKIAIOSFODNN7EXAMPLE\n"
	writeAuditTestFile(t, dir, "AGENTS.md", bloated)

	// Plugin rules/AGENTS.md with YAML frontmatter
	writeAuditTestFile(t, dir, "rules/AGENTS.md", "---\ntrigger: always_on\n---\n\n# Rule\n")

	// >300-line SKILL.md and folder name mismatch
	longBody := strings.Repeat("line\n", 305)
	writeAuditTestFile(t, dir, "skills/wrong-folder/SKILL.md", "---\nname: real-skill\ndescription: Long skill\n---\n"+longBody)

	report := AuditAntigravityHarness(dir)
	if !report.OK {
		t.Fatalf("expected OK=true (warnings only), got errors: %v", report.Errors)
	}
	if report.Stats.AlwaysOnChars <= 12000 {
		t.Errorf("expected AlwaysOnChars > 12000, got %d", report.Stats.AlwaysOnChars)
	}

	for _, want := range []string{
		"UTF-8 BOM",
		"extraField",
		"suggestedPrompts",
		"12000",
		"rules/AGENTS.md",
		"frontmatter",
		"300",
		"wrong-folder",
		"sk- API key",
		"AIza Google API key",
		"ghp_ GitHub token",
		"AKIA AWS access key",
	} {
		if !containsSubstr(report.Warnings, want) {
			t.Errorf("expected warning mentioning %q, got: %v", want, report.Warnings)
		}
	}
}

func TestAuditAntigravityHarnessMissingDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	report := AuditAntigravityHarness(missing)
	if report.OK {
		t.Fatalf("expected OK=false for missing directory")
	}
	if len(report.Errors) == 0 {
		t.Fatalf("expected at least one error for missing directory")
	}
	if report.Warnings == nil {
		t.Fatalf("expected Warnings slice to be initialized non-nil")
	}
}

func TestAuditAntigravityHarnessLogoRejectsURLAndAbs(t *testing.T) {
	dir := t.TempDir()
	absPath := filepath.Join(dir, "logo.png")
	writeAuditTestFile(t, dir, "logo.png", "png")

	for _, logo := range []string{"https://example.com/logo.png", absPath} {
		writeAuditTestFile(t, dir, "plugin.json", `{"name":"p","description":"d","logo":"`+filepath.ToSlash(logo)+`"}`)
		report := AuditAntigravityHarness(dir)
		if report.OK {
			t.Errorf("expected OK=false for logo=%q", logo)
		}
		if !containsSubstr(report.Errors, "logo") {
			t.Errorf("expected logo error for logo=%q, got: %v", logo, report.Errors)
		}
	}
}

func TestAuditAntigravityHarnessFixes(t *testing.T) {
	t.Run("relative mcp command does not fall through to process cwd", func(t *testing.T) {
		cwdDir := t.TempDir()
		harnessDir := t.TempDir()
		writeAuditTestFile(t, cwdDir, "bin/helper", "#!/bin/sh\n")
		writeAuditTestFile(t, harnessDir, "mcp_config.json", `{
  "mcpServers": {
    "rel": {
      "command": "./bin/helper"
    }
  }
}`)

		origWD, err := os.Getwd()
		if err != nil {
			t.Fatalf("Getwd: %v", err)
		}
		if err := os.Chdir(cwdDir); err != nil {
			t.Fatalf("Chdir: %v", err)
		}
		t.Cleanup(func() { _ = os.Chdir(origWD) })

		report := AuditAntigravityHarness(harnessDir)
		if report.OK {
			t.Fatalf("expected OK=false when relative command exists only in process cwd")
		}
		if !containsSubstr(report.Errors, "rel") {
			t.Fatalf("expected error for rel server, got: %v", report.Errors)
		}
	})

	t.Run("mcp config warns on both command and url, validates host args and env", func(t *testing.T) {
		dir := t.TempDir()
		writeAuditTestFile(t, dir, "mcp_config.json", `{
  "mcpServers": {
    "both": {
      "command": "go",
      "url": "https://example.com/mcp",
      "args": ["version"],
      "env": {"FOO": "bar"}
    },
    "no-host": {
      "url": "https:///mcp"
    },
    "bad-args": {
      "command": "go",
      "args": ["ok", 123]
    },
    "bad-args-null": {
      "command": "go",
      "args": ["ok", null]
    },
    "bad-env": {
      "command": "go",
      "env": {"A": true}
    },
    "bad-env-null": {
      "command": "go",
      "env": {"A": null}
    }
  }
}`)
		report := AuditAntigravityHarness(dir)
		if report.OK {
			t.Fatalf("expected OK=false")
		}
		if !containsSubstr(report.Warnings, "both") {
			t.Errorf("expected warning for server defining both command and url, got: %v", report.Warnings)
		}
		for _, want := range []string{"no-host", "bad-args", "bad-args-null", "bad-env", "bad-env-null"} {
			if !containsSubstr(report.Errors, want) {
				t.Errorf("expected error mentioning %q, got: %v", want, report.Errors)
			}
		}
	})

	t.Run("auditRules skips non always_on triggers", func(t *testing.T) {
		dir := t.TempDir()
		alwaysPlain := "Plain rule.\n"
		alwaysExplicit := "---\ntrigger: always_on # inline comment\n---\nAlways on.\n"
		manual := "---\ntrigger: manual\n---\nManual only.\n"
		glob := "---\ntrigger: glob\nglobs: '*.go'\n---\nGlob only.\n"
		model := "---\ntrigger: model_decision\n---\nModel decision.\n"

		writeAuditTestFile(t, dir, "rules/plain.md", alwaysPlain)
		writeAuditTestFile(t, dir, "rules/always.md", alwaysExplicit)
		writeAuditTestFile(t, dir, "rules/manual.md", manual)
		writeAuditTestFile(t, dir, "rules/glob.md", glob)
		writeAuditTestFile(t, dir, "rules/model.md", model)

		report := AuditAntigravityHarness(dir)
		if !report.OK {
			t.Fatalf("unexpected errors: %v", report.Errors)
		}
		if report.Stats.RuleCount != 5 {
			t.Errorf("RuleCount = %d, want 5", report.Stats.RuleCount)
		}
		wantChars := len(alwaysPlain) + len(alwaysExplicit)
		if report.Stats.AlwaysOnChars != wantChars {
			t.Errorf("AlwaysOnChars = %d, want %d", report.Stats.AlwaysOnChars, wantChars)
		}
	})

	t.Run("frontmatter parsing comments quotes escapes and block scalars", func(t *testing.T) {
		content := "---   \r\n" +
			"plain: value # inline comment\r\n" +
			"url: https://example.com#anchor\r\n" +
			"dbl: \"a \\\"quoted\\\" \\\\ line\\nnext\" # trailing\r\n" +
			"sgl: 'it''s # fine' # trailing\r\n" +
			"lit: |-\r\n" +
			"  line 1\r\n" +
			"  line 2\r\n" +
			"lit_keep: |+\r\n" +
			"  keep 1\r\n" +
			"  keep 2\r\n" +
			"lit_clip: |\r\n" +
			"  clip 1\r\n" +
			"  clip 2\r\n" +
			"fold: >\r\n" +
			"  fold 1\r\n" +
			"  fold 2\r\n" +
			"---  \r\n"
		if !startsWithFrontmatter(content) {
			t.Fatalf("expected startsWithFrontmatter=true for trailing spaces on ---")
		}
		fm, ok := parseYAMLFrontmatter(content)
		if !ok {
			t.Fatalf("parseYAMLFrontmatter failed")
		}
		checks := map[string]string{
			"plain":    "value",
			"url":      "https://example.com#anchor",
			"dbl":      "a \"quoted\" \\ line\nnext",
			"sgl":      "it's # fine",
			"lit":      "line 1\nline 2",
			"lit_keep": "keep 1\nkeep 2",
			"lit_clip": "clip 1\nclip 2\n",
			"fold":     "fold 1 fold 2",
		}
		for k, want := range checks {
			if fm[k] != want {
				t.Errorf("fm[%q] = %q, want %q", k, fm[k], want)
			}
		}
	})

	t.Run("validatePluginLogo rejects null byte and symlink escape", func(t *testing.T) {
		dir := t.TempDir()
		writeAuditTestFile(t, dir, "plugin.json", `{"name":"p","description":"d","logo":"logo\u0000.png"}`)
		report := AuditAntigravityHarness(dir)
		if report.OK || !containsSubstr(report.Errors, "null") {
			t.Errorf("expected null byte logo error, got ok=%v errors=%v", report.OK, report.Errors)
		}

		outside := t.TempDir()
		outsideLogo := filepath.Join(outside, "evil.png")
		if err := os.WriteFile(outsideLogo, []byte("png"), 0o644); err != nil {
			t.Fatalf("write outside logo: %v", err)
		}
		linkPath := filepath.Join(dir, "escape.png")
		if err := os.Symlink(outsideLogo, linkPath); err != nil {
			t.Skipf("symlinks unavailable in this environment: %v", err)
		}
		writeAuditTestFile(t, dir, "plugin.json", `{"name":"p","description":"d","logo":"escape.png"}`)
		report = AuditAntigravityHarness(dir)
		if report.OK || !containsSubstr(report.Errors, "symlink") {
			t.Errorf("expected symlink escape logo error, got ok=%v errors=%v", report.OK, report.Errors)
		}
	})

	t.Run("expanded secretPatterns", func(t *testing.T) {
		dir := t.TempDir()
		content := strings.Join([]string{
			"sk-proj-1234567890_abcdefghij-1234",
			"sk-ant-1234567890_abcdefghij-1234",
			"gho_1234567890abcdefghij1234",
			"ghs_1234567890abcdefghij1234",
			"github_pat_1234567890_abcdefghij",
		}, "\n")
		writeAuditTestFile(t, dir, "AGENTS.md", content)
		report := AuditAntigravityHarness(dir)
		if !report.OK {
			t.Fatalf("unexpected errors: %v", report.Errors)
		}
		for _, want := range []string{"sk- API key", "gho_/ghs_ GitHub token", "github_pat_ GitHub token"} {
			if !containsSubstr(report.Warnings, want) {
				t.Errorf("expected warning mentioning %q, got: %v", want, report.Warnings)
			}
		}
	})
}

func TestReadAuditFileSizeLimitAndSymlinkEscape(t *testing.T) {
	t.Run("oversized file rejected", func(t *testing.T) {
		dir := t.TempDir()
		oversized := strings.Repeat("a", maxAuditFileBytes+1)
		writeAuditTestFile(t, dir, "AGENTS.md", oversized)

		report := AuditAntigravityHarness(dir)
		if report.OK {
			t.Fatalf("expected OK=false for oversized file")
		}
		if !containsSubstr(report.Errors, "exceeds limit") {
			t.Errorf("expected size limit error, got: %v", report.Errors)
		}
	})

	t.Run("symlink escape rejected", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		outsideFile := filepath.Join(outside, "secret.md")
		if err := os.WriteFile(outsideFile, []byte("# Outside\n"), 0o644); err != nil {
			t.Fatalf("write outside file: %v", err)
		}
		linkPath := filepath.Join(dir, "AGENTS.md")
		if err := os.Symlink(outsideFile, linkPath); err != nil {
			t.Skipf("symlinks unavailable in this environment: %v", err)
		}

		report := AuditAntigravityHarness(dir)
		if report.OK {
			t.Fatalf("expected OK=false for symlink escaping harness dir")
		}
		if !containsSubstr(report.Errors, "symlink escapes harness directory") {
			t.Errorf("expected symlink escape error, got: %v", report.Errors)
		}
	})
}

func TestCheckMCPCommandRelativeEscapeWarning(t *testing.T) {
	parent := t.TempDir()
	harnessDir := filepath.Join(parent, "harness")
	writeAuditTestFile(t, parent, "outside-tool", "#!/bin/sh\n")
	writeAuditTestFile(t, harnessDir, "mcp_config.json", `{
  "mcpServers": {
    "esc": {
      "command": "../outside-tool"
    },
    "esc-missing": {
      "command": "../missing-tool"
    }
  }
}`)

	report := AuditAntigravityHarness(harnessDir)
	if !containsSubstr(report.Warnings, "esc") || !containsSubstr(report.Warnings, "escapes harness directory") {
		t.Errorf("expected warning for escaping relative command, got: %v", report.Warnings)
	}
	if !containsSubstr(report.Errors, "esc-missing") {
		t.Errorf("expected error for missing escaping command, got: %v", report.Errors)
	}
}

func TestAuditExpandedSecretPatterns(t *testing.T) {
	dir := t.TempDir()
	content := strings.Join([]string{
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"xoxb-1234567890-abcdefghij",
		"glpat-1234567890_abcdefghij",
		"ghu_1234567890abcdefghij1234",
		"ghr_1234567890abcdefghij1234",
		"hf_1234567890abcdefghij1234",
		"sk_live_" + "1234567890abcdefghij1234",
	}, "\n")
	writeAuditTestFile(t, dir, "AGENTS.md", content)

	report := AuditAntigravityHarness(dir)
	if !report.OK {
		t.Fatalf("unexpected errors: %v", report.Errors)
	}
	for _, want := range []string{
		"private key header",
		"xox Slack token",
		"glpat- GitLab token",
		"ghu_/ghr_ GitHub token",
		"hf_ HuggingFace token",
		"sk_live_ Stripe key",
	} {
		if !containsSubstr(report.Warnings, want) {
			t.Errorf("expected warning mentioning %q, got: %v", want, report.Warnings)
		}
	}
}

func TestStripBOMs(t *testing.T) {
	dir := t.TempDir()
	bom := "\xef\xbb\xbf"
	writeAuditTestFile(t, dir, "plugin.json", bom+`{"name":"demo","description":"ok"}`)
	writeAuditTestFile(t, dir, "rules/AGENTS.md", bom+"# Rule\n")
	writeAuditTestFile(t, dir, "clean.md", "# Clean\n")
	writeAuditTestFile(t, dir, "notes.txt", bom+"leave alone\n")
	writeAuditTestFile(t, dir, ".git/config.json", bom+"{}\n")

	stripped, err := StripBOMs(dir)
	if err != nil {
		t.Fatalf("StripBOMs: %v", err)
	}
	if len(stripped) != 2 || stripped[0] != "plugin.json" || stripped[1] != "rules/AGENTS.md" {
		t.Fatalf("unexpected stripped list: %#v", stripped)
	}

	gotPlugin, _ := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if strings.HasPrefix(string(gotPlugin), bom) || string(gotPlugin) != `{"name":"demo","description":"ok"}` {
		t.Fatalf("plugin.json not stripped cleanly: %q", string(gotPlugin))
	}
	gotRule, _ := os.ReadFile(filepath.Join(dir, "rules", "AGENTS.md"))
	if strings.HasPrefix(string(gotRule), bom) || string(gotRule) != "# Rule\n" {
		t.Fatalf("rules/AGENTS.md not stripped cleanly: %q", string(gotRule))
	}
	gotTxt, _ := os.ReadFile(filepath.Join(dir, "notes.txt"))
	if !strings.HasPrefix(string(gotTxt), bom) {
		t.Fatalf("notes.txt should not have been modified")
	}
	gotGit, _ := os.ReadFile(filepath.Join(dir, ".git", "config.json"))
	if !strings.HasPrefix(string(gotGit), bom) {
		t.Fatalf(".git/config.json should not have been modified")
	}
}
