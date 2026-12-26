// Package tasks ports harness2/benchmarks/tasks.py: task discovery and optional
// user-created partitions; no bundled task lists.
package tasks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// Discover returns sorted task IDs mapped to their dataset-provided domain.
func Discover(bench, subset string) (map[string]string, error) {
	out := map[string]string{}
	var root string
	switch {
	case bench == "jb":
		root = filepath.Join(config.JBRepo(), "dataset", "main")
		matches, _ := filepath.Glob(filepath.Join(root, "*", "*", "task_folder", "TASK_INSTRUCTIONS.txt"))
		sort.Strings(matches)
		for _, p := range matches {
			taskDir := filepath.Dir(filepath.Dir(p))
			rel, err := filepath.Rel(root, taskDir)
			if err != nil {
				continue
			}
			rel = filepath.ToSlash(rel)
			parts := strings.Split(rel, "/")
			out[rel] = parts[0]
		}
	case bench == "lab":
		root = filepath.Join(config.LABRepo(), "tasks")
		matches, _ := filepath.Glob(filepath.Join(root, "*", "*", "task.json"))
		sort.Strings(matches)
		for _, p := range matches {
			taskDir := filepath.Dir(p)
			rel, err := filepath.Rel(root, taskDir)
			if err != nil {
				continue
			}
			rel = filepath.ToSlash(rel)
			parts := strings.Split(rel, "/")
			out[rel] = parts[0]
		}
	case bench == "wb" && (subset == "office" || subset == "web" || subset == "code"):
		root = filepath.Join(config.WBRepo(), "datasets", "wb-bench-"+subset+"-v1.0", "tasks")
		matches, _ := filepath.Glob(filepath.Join(root, "*", "task.toml"))
		sort.Strings(matches)
		field := "category"
		if subset == "code" {
			field = "role"
		}
		for _, p := range matches {
			meta, err := readTOMLMetadata(p)
			if err != nil {
				return nil, err
			}
			domain, ok := meta[field]
			if !ok || !domain.isString || strings.TrimSpace(domain.str) == "" {
				return nil, fmt.Errorf("%s: metadata.%s must be a nonempty string", p, field)
			}
			if st, err := os.Stat(filepath.Join(filepath.Dir(p), "instruction.md")); err != nil || st.IsDir() {
				return nil, fmt.Errorf("Missing task instructions: %s", filepath.Join(filepath.Dir(p), "instruction.md"))
			}
			out[filepath.Base(filepath.Dir(p))] = strings.TrimSpace(domain.str)
		}
	default:
		return nil, fmt.Errorf("Unknown benchmark/subset: %s/%s", bench, subset)
	}
	if len(out) == 0 {
		extra := ""
		if subset != "" {
			extra = " --subset " + subset
		}
		return nil, fmt.Errorf("No %s tasks found at %s. Run harness2 setup %s%s.", bench, root, bench, extra)
	}
	return out, nil
}

// Select applies a split (all/train/test) and an optional split file.
func Select(tasks map[string]string, split, path, benchmark string) ([]string, error) {
	if split != "all" && split != "train" && split != "test" {
		return nil, fmt.Errorf("Unknown split %s; use all, train, or test", pyRepr(split))
	}
	if path == "" {
		if split != "all" {
			return nil, fmt.Errorf("--split train/test requires --split-file; create one with `harness2 split`, or use --split all")
		}
		ids := make([]string, 0, len(tasks))
		for id := range tasks {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: expected a split for %s", path, benchmark)
	}
	if b, _ := doc["benchmark"].(string); b != benchmark {
		return nil, fmt.Errorf("%s: expected a split for %s", path, benchmark)
	}
	var halves []map[string]bool
	for _, name := range []string{"train", "test"} {
		raw, ok := doc[name].([]any)
		if !ok {
			return nil, fmt.Errorf("%s: %s must be a list of task IDs", path, name)
		}
		set := map[string]bool{}
		for _, item := range raw {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s: %s must be a list of task IDs", path, name)
			}
			if set[s] {
				return nil, fmt.Errorf("%s: duplicate task IDs in %s", path, name)
			}
			set[s] = true
		}
		halves = append(halves, set)
	}
	for id := range halves[0] {
		if halves[1][id] {
			return nil, fmt.Errorf("%s: train and test overlap", path)
		}
	}
	var unknown []string
	for id := range halves[0] {
		if _, ok := tasks[id]; !ok {
			unknown = append(unknown, id)
		}
	}
	for id := range halves[1] {
		if _, ok := tasks[id]; !ok {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		if len(unknown) > 5 {
			unknown = unknown[:5]
		}
		return nil, fmt.Errorf("%s: task IDs absent from the dataset: %s", path, pyListRepr(unknown))
	}
	if split == "all" {
		ids := make([]string, 0, len(halves[0])+len(halves[1]))
		for id := range halves[0] {
			ids = append(ids, id)
		}
		for id := range halves[1] {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids, nil
	}
	raw, _ := doc[split].([]any)
	ids := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			ids = append(ids, s)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// tomlValue is one parsed TOML metadata value: whether it is a string and its
// text. Python's tomllib distinguishes strings from numbers/bools; the caller
// rejects non-strings the way `not isinstance(domain, str)` does.
type tomlValue struct {
	str      string
	isString bool
}

// readTOMLMetadata reads the [metadata] table of a task.toml with a small line
// parser (the Go stdlib has no TOML decoder). Inline comments, single- and
// double-quoted strings are recognised; unquoted scalars are marked non-string.
func readTOMLMetadata(path string) (map[string]tomlValue, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]tomlValue{}
	inMeta := false
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "["), "]"))
			inMeta = section == "metadata" && !strings.HasPrefix(line, "[[")
			continue
		}
		if !inMeta {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(stripTOMLComment(val))
		switch {
		case len(val) >= 2 && strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`):
			if unq, err := strconv.Unquote(val); err == nil {
				out[key] = tomlValue{str: unq, isString: true}
			} else {
				out[key] = tomlValue{str: val[1 : len(val)-1], isString: true}
			}
		case len(val) >= 2 && strings.HasPrefix(val, "'") && strings.HasSuffix(val, "'"):
			out[key] = tomlValue{str: val[1 : len(val)-1], isString: true}
		default:
			out[key] = tomlValue{str: val, isString: false}
		}
	}
	return out, nil
}

// stripTOMLComment removes an unquoted '#' comment from a TOML value.
func stripTOMLComment(val string) string {
	inDouble, inSingle, escaped := false, false, false
	for i, r := range val {
		switch {
		case escaped:
			escaped = false
		case r == '\\' && inDouble:
			escaped = true
		case r == '"' && !inSingle:
			inDouble = !inDouble
		case r == '\'' && !inDouble:
			inSingle = !inSingle
		case r == '#' && !inDouble && !inSingle:
			return val[:i]
		}
	}
	return val
}

// pyRepr renders a string the way Python's repr does for simple values
// (single quotes unless the value contains a single quote and no double quote).
func pyRepr(s string) string {
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
}

// pyListRepr renders a string slice the way Python prints a list of strings.
func pyListRepr(items []string) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, pyRepr(it))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
