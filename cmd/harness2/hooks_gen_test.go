package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"harness2/internal/tree"
)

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
