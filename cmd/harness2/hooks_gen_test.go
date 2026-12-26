package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

func TestHooksGenToolNamesAndRunCommands(t *testing.T) {
	cases := []struct {
		ide      string
		ruleFile string
		hookFile string
		events   []string
	}{
		{
			ide:      "antigravity",
			ruleFile: "rules/reflexion.md",
			hookFile: "hooks/hooks.json",
			events:   []string{"SessionStart", "PostToolUse", "Stop"},
		},
		{
			ide:      "claude-code",
			ruleFile: ".claude/rules/harness2-reflexion.md",
			hookFile: ".claude/settings.json",
			events:   []string{"PreToolUse", "PostToolUse", "Stop"},
		},
		{
			ide:      "cursor",
			ruleFile: ".cursor/rules/harness2-reflexion.mdc",
			hookFile: ".cursor/hooks.json",
			events:   []string{"beforeSubmitPrompt", "stop"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.ide, func(t *testing.T) {
			out := t.TempDir()
			code, _ := captureStdout(t, func() int {
				return cmdHooks([]string{"init", tc.ide, "--output", out})
			})
			if code != 0 {
				t.Fatalf("hooks init %s exit=%d", tc.ide, code)
			}

			ruleBytes, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(tc.ruleFile)))
			if err != nil {
				t.Fatalf("read rule %s: %v", tc.ruleFile, err)
			}
			ruleText := string(ruleBytes)
			if strings.Contains(ruleText, "harness_exp_search") || strings.Contains(ruleText, "harness_exp_add") {
				t.Fatalf("%s still contains wrong legacy MCP tool name:\n%s", tc.ruleFile, ruleText)
			}
			if !strings.Contains(ruleText, "harness2_exp_search") || !strings.Contains(ruleText, "harness2_exp_add") {
				t.Fatalf("%s missing harness2_exp_search/harness2_exp_add:\n%s", tc.ruleFile, ruleText)
			}

			hookBytes, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(tc.hookFile)))
			if err != nil {
				t.Fatalf("read hook %s: %v", tc.hookFile, err)
			}
			hookText := string(hookBytes)
			for _, ev := range tc.events {
				want := "harness2 hooks run --ide " + tc.ide + " --event " + ev
				if !strings.Contains(hookText, want) {
					t.Fatalf("%s missing command %q:\n%s", tc.hookFile, want, hookText)
				}
			}
		})
	}

	// Verify cmdHooks dispatches `run` and always exits 0 even on invalid stdin.
	code, _ := captureStdout(t, func() int {
		return cmdHooks([]string{"run", "--help"})
	})
	if code != 0 {
		t.Fatalf("hooks run --help exit=%d, want 0", code)
	}
}

func TestHooksGenInitAllIDEs(t *testing.T) {
	ides := []struct {
		name      string
		jsonFiles []string
	}{
		{"antigravity", []string{"hooks/hooks.json"}},
		{"claude-code", []string{".claude/settings.json"}},
		{"cursor", []string{".cursor/hooks.json"}},
	}

	bom := []byte{0xef, 0xbb, 0xbf}
	for _, tc := range ides {
		t.Run(tc.name, func(t *testing.T) {
			out := t.TempDir()

			// Dry run writes nothing.
			code, _ := captureStdout(t, func() int {
				return cmdHooks([]string{"init", tc.name, "--output", out, "--dry-run"})
			})
			if code != 0 {
				t.Fatalf("dry-run exit=%d", code)
			}
			for _, jf := range tc.jsonFiles {
				if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(jf))); !os.IsNotExist(err) {
					t.Fatalf("dry-run should not have created %s", jf)
				}
			}

			// Real write succeeds.
			code, _ = captureStdout(t, func() int {
				return cmdHooks([]string{"init", tc.name, "--output", out})
			})
			if code != 0 {
				t.Fatalf("init exit=%d", code)
			}

			// Every generated JSON file parses cleanly without BOM.
			for _, jf := range tc.jsonFiles {
				raw, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(jf)))
				if err != nil {
					t.Fatalf("read %s: %v", jf, err)
				}
				if bytes.HasPrefix(raw, bom) {
					t.Fatalf("%s must not contain UTF-8 BOM", jf)
				}
				var obj map[string]any
				if err := json.Unmarshal(raw, &obj); err != nil {
					t.Fatalf("%s invalid JSON: %v", jf, err)
				}
			}

			// Generated harness passes AuditHarness strictly with 0 errors and 0 warnings.
			report := tree.AuditHarness(out, tree.AuditOptions{IDEs: []string{tc.name}})
			if !report.OK || len(report.Errors) != 0 || len(report.Warnings) != 0 {
				t.Fatalf("audit %s failed: ok=%v errors=%v warnings=%v", tc.name, report.OK, report.Errors, report.Warnings)
			}

			// Re-running without --force refuses to overwrite.
			code, _ = captureStdout(t, func() int {
				return cmdHooks([]string{"init", tc.name, "--output", out})
			})
			if code == 0 {
				t.Fatalf("expected non-zero exit when overwriting without --force")
			}

			// Re-running with --force succeeds.
			code, _ = captureStdout(t, func() int {
				return cmdHooks([]string{"init", tc.name, "--output", out, "--force"})
			})
			if code != 0 {
				t.Fatalf("init --force exit=%d", code)
			}
		})
	}
}

func TestHooksGenCombinedAuditClean(t *testing.T) {
	out := t.TempDir()
	for _, ide := range []string{"antigravity", "claude-code", "cursor"} {
		code, _ := captureStdout(t, func() int {
			return cmdHooks([]string{"init", ide, "--output", out})
		})
		if code != 0 {
			t.Fatalf("init %s exit=%d", ide, code)
		}
	}
	report := tree.AuditHarness(out, tree.AuditOptions{IDEs: []string{"auto"}})
	if !report.OK || len(report.Errors) != 0 || len(report.Warnings) != 0 {
		t.Fatalf("combined audit failed: ok=%v errors=%v warnings=%v", report.OK, report.Errors, report.Warnings)
	}
}

func TestHooksGenAtomicAndExclusiveWrites(t *testing.T) {
	t.Run("exclusive write refuses existing file", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "hooks.json")
		if err := writeHookFileExclusive(target, []byte("first")); err != nil {
			t.Fatalf("initial writeHookFileExclusive: %v", err)
		}
		err := writeHookFileExclusive(target, []byte("second"))
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("expected os.ErrExist, got %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read target: %v", err)
		}
		if string(got) != "first" {
			t.Fatalf("existing file was modified: %q", string(got))
		}
	})

	t.Run("atomic overwrite replaces file cleanly without temp residue", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "hooks.json")
		if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
			t.Fatalf("seed target: %v", err)
		}
		if err := writeHookFileAtomic(target, []byte("new")); err != nil {
			t.Fatalf("writeHookFileAtomic: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read target: %v", err)
		}
		if string(got) != "new" {
			t.Fatalf("got %q, want %q", string(got), "new")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir: %v", err)
		}
		if len(entries) != 1 || entries[0].Name() != "hooks.json" {
			t.Fatalf("unexpected directory entries after atomic write: %+v", entries)
		}
	})

	t.Run("atomic overwrite rejects directory and symlink targets", func(t *testing.T) {
		dir := t.TempDir()
		subDir := filepath.Join(dir, "as-dir")
		if err := os.Mkdir(subDir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := writeHookFileAtomic(subDir, []byte("x")); err == nil {
			t.Fatalf("expected error when overwriting directory")
		}

		outside := filepath.Join(t.TempDir(), "outside.json")
		if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
			t.Fatalf("write outside: %v", err)
		}
		link := filepath.Join(dir, "as-link")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := writeHookFileAtomic(link, []byte("overwrite")); err == nil {
			t.Fatalf("expected error when overwriting symlink")
		}
		if err := writeHookFileExclusive(link, []byte("overwrite")); err == nil {
			t.Fatalf("expected error on exclusive write to symlink")
		}
		got, _ := os.ReadFile(outside)
		if string(got) != "keep" {
			t.Fatalf("outside symlink target was modified: %q", string(got))
		}
	})

	t.Run("cmdHooks force fails on conflicting directory target", func(t *testing.T) {
		out := t.TempDir()
		conflictDir := filepath.Join(out, "hooks", "hooks.json")
		if err := os.MkdirAll(conflictDir, 0o755); err != nil {
			t.Fatalf("mkdir conflict: %v", err)
		}
		code, _ := captureStdout(t, func() int {
			return cmdHooks([]string{"init", "antigravity", "--output", out, "--force"})
		})
		if code == 0 {
			t.Fatalf("expected non-zero exit when target path is a directory")
		}
	})

	t.Run("checkNoEscapingSymlinkParent errors on unresolvable existing root", func(t *testing.T) {
		dir := t.TempDir()
		missing := filepath.Join(dir, "does-not-exist")
		brokenRoot := filepath.Join(dir, "broken-root")
		if err := os.Symlink(missing, brokenRoot); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := checkNoEscapingSymlinkParent(brokenRoot, "hooks/hooks.json"); err == nil {
			t.Fatalf("expected error when existing root fails EvalSymlinks")
		}
	})
}
