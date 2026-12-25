package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type hookTemplateFile struct {
	Rel     string
	Content string
}

var hookTemplates = map[string][]hookTemplateFile{
	"antigravity": {
		{
			Rel: "hooks/hooks.json",
			Content: `{
  "hooks": {
    "SessionStart": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "harness2 hooks run --ide antigravity --event SessionStart",
            "description": "Recall relevant cross-session lessons when starting an Antigravity session"
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "harness2 hooks run --ide antigravity --event PostToolUse",
            "description": "Recall verified lessons automatically when a tool execution fails"
          }
        ]
      }
    ],
    "Stop": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "harness2 hooks run --ide antigravity --event Stop",
            "description": "Emit a concise distill reminder before stopping"
          }
        ]
      }
    ]
  }
}
`,
		},
		{
			Rel: "rules/reflexion.md",
			Content: `# Antigravity Reflexion Workflow

- Before non-trivial debugging, query prior Antigravity lessons using harness2 exp search --compact <topic> or MCP harness2_exp_search.
- After confirming a root-cause fix, record one atomic lesson via harness2 exp add or MCP harness2_exp_add (cue, lesson, evidence, confidence).
- Never persist secrets, API tokens, or raw stack dumps in rules or lessons.
`,
		},
	},
	"claude-code": {
		{
			Rel: ".claude/settings.json",
			Content: `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit|Write|Bash",
        "hooks": [
          {
            "type": "command",
            "command": "harness2 hooks run --ide claude-code --event PreToolUse"
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "harness2 hooks run --ide claude-code --event PostToolUse"
          }
        ]
      }
    ],
    "Stop": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "harness2 hooks run --ide claude-code --event Stop"
          }
        ]
      }
    ]
  }
}
`,
		},
		{
			Rel: ".claude/rules/harness2-reflexion.md",
			Content: `# Claude Code Reflexion Workflow

- Start complex debugging tasks by recalling Claude Code lessons via harness2 exp search --compact <topic> or MCP harness2_exp_search.
- Once a bug fix is tested and verified, save one concise atomic lesson with harness2 exp add or MCP harness2_exp_add (cue, lesson, evidence).
- Exclude credentials, private keys, and verbose logs from stored experience records.
`,
		},
	},
	"cursor": {
		{
			Rel: ".cursor/rules/harness2-reflexion.mdc",
			Content: `---
description: Recall prior lessons before debugging and distill verified fixes in Cursor
alwaysApply: true
---

# Cursor Reflexion Workflow

- Prior to editing code for a recurring bug, recall Cursor lessons with harness2 exp search --compact <topic> or MCP harness2_exp_search.
- When tests confirm a non-obvious fix, distill a single atomic lesson using harness2 exp add or MCP harness2_exp_add (cue, lesson, evidence).
- Keep Cursor guidance brief; avoid saving tokens, keys, or raw transcripts.
`,
		},
		{
			Rel: ".cursor/hooks.json",
			Content: `{
  "version": 1,
  "hooks": {
    "beforeSubmitPrompt": [
      {
        "command": "harness2 hooks run --ide cursor --event beforeSubmitPrompt"
      }
    ],
    "stop": [
      {
        "command": "harness2 hooks run --ide cursor --event stop"
      }
    ]
  }
}
`,
		},
	},
}

func cmdHooks(args []string) int {
	if len(args) == 0 {
		hooksUsage()
		return 1
	}
	switch args[0] {
	case "init":
		return cmdHooksInit(args[1:])
	case "run":
		return cmdHooksRun(args[1:])
	case "help", "--help", "-h":
		hooksUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "error: unknown hooks subcommand %q\n", args[0])
		hooksUsage()
		return 1
	}
}

func hooksUsage() {
	fmt.Fprint(os.Stderr, `usage:
  harness2 hooks init <antigravity|claude-code|cursor> [--output DIR] [--dry-run] [--force]
  harness2 hooks run [--ide antigravity|claude-code|cursor|generic] --event NAME [--budget-chars N] [--domain D] [--project P]

Generate static, BOM-free, injection-safe reflexion hook/rule templates, or run
the active reflexion hook handler against a JSON event payload on stdin.
`)
}

func cmdHooksInit(args []string) int {
	var (
		ide    string
		outDir string
		dryRun bool
		force  bool
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--help" || a == "-h" {
			hooksUsage()
			return 0
		}
		if a == "--dry-run" || a == "-n" {
			dryRun = true
			continue
		}
		if a == "--force" {
			force = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--output"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			outDir, i = val, ni
			continue
		}
		if strings.HasPrefix(a, "-") {
			fmt.Fprintf(os.Stderr, "error: unknown flag %q\n", a)
			return 1
		}
		if ide != "" {
			fmt.Fprintf(os.Stderr, "error: expected exactly one IDE target, got extra argument %q\n", a)
			return 1
		}
		ide = strings.ToLower(strings.TrimSpace(a))
	}

	if ide == "" {
		fmt.Fprintln(os.Stderr, "error: missing IDE target (expected antigravity, claude-code, or cursor)")
		hooksUsage()
		return 1
	}
	files, ok := hookTemplates[ide]
	if !ok {
		fmt.Fprintf(os.Stderr, "error: unsupported IDE %q (expected antigravity, claude-code, or cursor)\n", ide)
		return 1
	}

	if outDir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: cannot determine working directory: %v\n", err)
			return 1
		}
		outDir = cwd
	}
	if strings.ContainsRune(outDir, 0) {
		fmt.Fprintln(os.Stderr, "error: --output must not contain null bytes")
		return 1
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: invalid --output path: %v\n", err)
		return 1
	}
	if st, statErr := os.Stat(absOut); statErr == nil && !st.IsDir() {
		fmt.Fprintf(os.Stderr, "error: --output %q is not a directory\n", absOut)
		return 1
	}

	type plannedWrite struct {
		rel     string
		full    string
		content string
		exists  bool
	}
	var planned []plannedWrite
	var conflicts []string

	for _, f := range files {
		full, pathErr := safeJoinWithin(absOut, f.Rel)
		if pathErr != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", pathErr)
			return 1
		}
		exists := false
		if lst, lerr := os.Lstat(full); lerr == nil {
			if lst.Mode()&os.ModeSymlink != 0 {
				fmt.Fprintf(os.Stderr, "error: refusing to overwrite symlink %s\n", f.Rel)
				return 1
			}
			if lst.IsDir() {
				fmt.Fprintf(os.Stderr, "error: target path %s is a directory\n", f.Rel)
				return 1
			}
			exists = true
			if !force {
				conflicts = append(conflicts, f.Rel)
			}
		} else if !os.IsNotExist(lerr) {
			fmt.Fprintf(os.Stderr, "error: inspecting %s: %v\n", f.Rel, lerr)
			return 1
		}
		if parentErr := checkNoEscapingSymlinkParent(absOut, f.Rel); parentErr != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", parentErr)
			return 1
		}
		planned = append(planned, plannedWrite{
			rel:     f.Rel,
			full:    full,
			content: f.Content,
			exists:  exists,
		})
	}

	if dryRun {
		fmt.Printf("dry-run: hooks init %s -> %s\n", ide, absOut)
		for _, p := range planned {
			action := "create"
			if p.exists {
				if force {
					action = "overwrite"
				} else {
					action = "conflict (use --force to overwrite)"
				}
			}
			fmt.Printf("  [%s] %s\n%s\n", action, p.rel, p.content)
		}
		return 0
	}

	if len(conflicts) > 0 {
		fmt.Fprintf(os.Stderr, "error: refusing to overwrite existing file(s): %s (pass --force to overwrite)\n", strings.Join(conflicts, ", "))
		return 1
	}

	for _, p := range planned {
		if err := os.MkdirAll(filepath.Dir(p.full), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "error: creating directory for %s: %v\n", p.rel, err)
			return 1
		}
		if err := checkNoEscapingSymlinkParent(absOut, p.rel); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		var writeErr error
		if !force {
			writeErr = writeHookFileExclusive(p.full, []byte(p.content))
		} else {
			writeErr = writeHookFileAtomic(p.full, []byte(p.content))
		}
		if writeErr != nil {
			fmt.Fprintf(os.Stderr, "error: writing %s: %v\n", p.rel, writeErr)
			return 1
		}
		action := "created"
		if p.exists {
			action = "overwrote"
		}
		fmt.Printf("%s: %s\n", action, p.full)
	}
	return 0
}

func writeHookFileExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}

func writeHookFileAtomic(path string, data []byte) error {
	if err := rejectSymlinkOrDir(path); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".harness2-hook-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := rejectSymlinkOrDir(path); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func rejectSymlinkOrDir(path string) error {
	lst, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink %s", path)
	}
	if lst.IsDir() {
		return fmt.Errorf("target path %s is a directory", path)
	}
	return nil
}

func safeJoinWithin(root, rel string) (string, error) {
	if strings.ContainsRune(rel, 0) || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", fmt.Errorf("invalid relative path %q", rel)
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes output directory", rel)
	}
	full := filepath.Join(root, clean)
	relCheck, err := filepath.Rel(root, full)
	if err != nil || relCheck == ".." || filepath.IsAbs(relCheck) || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes output directory", rel)
	}
	return full, nil
}

func checkNoEscapingSymlinkParent(root, rel string) error {
	realRoot := root
	if _, statErr := os.Lstat(root); statErr == nil {
		r, err := filepath.EvalSymlinks(root)
		if err != nil {
			return fmt.Errorf("resolving output directory %s: %w", root, err)
		}
		realRoot = r
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("inspecting output directory %s: %w", root, statErr)
	}
	parts := strings.Split(filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel))), "/")
	cur := root
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		lst, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("inspecting parent %s: %w", cur, err)
		}
		if lst.Mode()&os.ModeSymlink != 0 {
			realCur, rerr := filepath.EvalSymlinks(cur)
			if rerr != nil {
				return fmt.Errorf("refusing to traverse broken symlink %s", cur)
			}
			relCheck, relErr := filepath.Rel(realRoot, realCur)
			if relErr != nil || relCheck == ".." || filepath.IsAbs(relCheck) || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
				return fmt.Errorf("refusing to traverse symlink %s escaping output directory", cur)
			}
		}
	}
	return nil
}
