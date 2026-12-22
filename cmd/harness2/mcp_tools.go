package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"harness2/internal/benchmarks/jobbench"
	"harness2/internal/benchmarks/lab"
	"harness2/internal/benchmarks/workbuddy"
	"harness2/internal/exp"
	"harness2/internal/judge"
	"harness2/internal/model"
	"harness2/internal/plugin"
	"harness2/internal/preflight"
	"harness2/internal/report"
	"harness2/internal/schedule"
	"harness2/internal/tree"
)

// mcpMakeAdapter builds a benchmark adapter from MCP tool arguments.
func mcpMakeAdapter(bench, subset, substrate string) (model.BenchmarkAdapter, error) {
	switch bench {
	case "jb":
		return jobbench.New(substrate, "", "", 0)
	case "lab":
		return lab.New(substrate, "", "", "native", 0)
	case "wb":
		if subset == "" {
			return nil, fmt.Errorf("--bench wb needs subset from (office, web, code)")
		}
		return workbuddy.New(subset, substrate, "")
	}
	return nil, fmt.Errorf("unknown bench %q; expected jb, lab or wb", bench)
}

// mcpStr reads a string argument with a default, rejecting non-string values
// (other than nil/absent).
func mcpStr(args map[string]any, key, def string) (string, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return def, nil
	}
	v, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string, got %T", key, raw)
	}
	if v == "" {
		return def, nil
	}
	return v, nil
}

// mcpIntStrict reads an integer argument strictly within [minVal, maxVal].
// Absent or nil values return def; wrong types, non-integers, or out-of-range
// values return an error instead of silently falling back.
func mcpIntStrict(args map[string]any, key string, def, minVal, maxVal int) (int, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return def, nil
	}
	var n int
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, fmt.Errorf("%s must be an integer, got %v", key, v)
		}
		if v < float64(minVal) || v > float64(maxVal) {
			return 0, fmt.Errorf("%s must be between %d and %d, got %v", key, minVal, maxVal, v)
		}
		n = int(v)
	case json.Number:
		i, err := v.Int64()
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer, got %s", key, v.String())
		}
		if i < int64(minVal) || i > int64(maxVal) {
			return 0, fmt.Errorf("%s must be between %d and %d, got %d", key, minVal, maxVal, i)
		}
		n = int(i)
	case int:
		n = v
	case int64:
		if v < int64(minVal) || v > int64(maxVal) {
			return 0, fmt.Errorf("%s must be between %d and %d, got %d", key, minVal, maxVal, v)
		}
		n = int(v)
	default:
		return 0, fmt.Errorf("%s must be an integer, got %T (%v)", key, raw, raw)
	}
	if n < minVal || n > maxVal {
		return 0, fmt.Errorf("%s must be between %d and %d, got %s", key, minVal, maxVal, strconv.Itoa(n))
	}
	return n, nil
}

// mcpBool reads a boolean argument strictly, rejecting non-boolean values
// (other than nil/absent).
func mcpBool(args map[string]any, key string) (bool, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean, got %T", key, raw)
	}
	return b, nil
}

// mcpModes parses the modes argument ("parallel" by default).
func mcpModes(args map[string]any) ([]string, error) {
	raw, err := mcpStr(args, "modes", "parallel")
	if err != nil {
		return nil, err
	}
	modes, err := parseModes(raw)
	if err != nil {
		return nil, err
	}
	if len(modes) == 0 {
		return nil, fmt.Errorf("modes: expected parallel | sequential, got %q", raw)
	}
	return modes, nil
}

// mcpStringSlice reads an optional array-of-strings argument, rejecting
// non-array values or non-string elements cleanly.
func mcpStringSlice(args map[string]any, key string) ([]string, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return nil, nil
	}
	switch v := raw.(type) {
	case []string:
		out := make([]string, len(v))
		copy(out, v)
		return out, nil
	case []any:
		out := make([]string, 0, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s[%d] must be a string, got %T", key, i, item)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%s must be an array of strings, got %T", key, raw)
	}
}

func marshalMCPJSON(v any) (string, bool, error) {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", true, err
	}
	return string(out), true, nil
}

func isExtraTool(name string) bool {
	switch name {
	case "harness2_check",
		"harness2_run",
		"harness2_judge",
		"harness2_report",
		"harness2_plugin_list",
		"harness2_plugin_call",
		"harness2_exp_search",
		"harness2_exp_add",
		"harness2_exp_list",
		"harness2_exp_forget",
		"harness2_audit_harness":
		return true
	}
	return false
}

// mcpCallExtra handles the operator tools beyond the demo surface.
func mcpCallExtra(ctx context.Context, reg *plugin.Registry, name string, args map[string]any) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		if isExtraTool(name) {
			return "", true, err
		}
		return "", false, nil
	}
	switch name {
	case "harness2_check":
		bench, err := mcpStr(args, "bench", "")
		if err != nil {
			return "", true, err
		}
		if bench == "" {
			return "", true, fmt.Errorf("bench is required (jb, lab or wb)")
		}
		subset, err := mcpStr(args, "subset", "")
		if err != nil {
			return "", true, err
		}
		substrate, err := mcpStr(args, "substrate", "oc")
		if err != nil {
			return "", true, err
		}
		adapter, err := mcpMakeAdapter(bench, subset, substrate)
		if err != nil {
			return "", true, err
		}
		errors := preflight.Check(adapter, true)
		out, err := json.MarshalIndent(map[string]any{
			"ready":  len(errors) == 0,
			"errors": errors,
			"tasks":  len(adapter.Tasks("all")),
		}, "", "  ")
		if err != nil {
			return "", true, err
		}
		return string(out), true, nil

	case "harness2_run":
		bench, err := mcpStr(args, "bench", "")
		if err != nil {
			return "", true, err
		}
		if bench == "" {
			return "", true, fmt.Errorf("bench is required (jb, lab or wb)")
		}
		subset, err := mcpStr(args, "subset", "")
		if err != nil {
			return "", true, err
		}
		substrate, err := mcpStr(args, "substrate", "oc")
		if err != nil {
			return "", true, err
		}
		adapter, err := mcpMakeAdapter(bench, subset, substrate)
		if err != nil {
			return "", true, err
		}
		k, err := mcpIntStrict(args, "k", 1, 1, 100)
		if err != nil {
			return "", true, err
		}
		modes, err := mcpModes(args)
		if err != nil {
			return "", true, err
		}
		split, err := mcpStr(args, "split", "all")
		if err != nil {
			return "", true, err
		}
		var maxTasks *int
		if raw, exists := args["max_tasks"]; exists && raw != nil {
			v, err := mcpIntStrict(args, "max_tasks", 0, 1, 100000)
			if err != nil {
				return "", true, err
			}
			maxTasks = &v
		}
		dryRun, err := mcpBool(args, "dry_run")
		if err != nil {
			return "", true, err
		}
		byDomain, err := schedule.TaskStream(adapter, split, nil, nil, nil, maxTasks)
		if err != nil {
			return "", true, err
		}
		if dryRun {
			out, err := json.MarshalIndent(map[string]any{
				"dry_run": true,
				"stream":  byDomain,
				"modes":   modes,
				"k":       k,
			}, "", "  ")
			if err != nil {
				return "", true, err
			}
			return string(out), true, nil
		}
		if err := preflight.RequireReady(adapter, true); err != nil {
			return "", true, err
		}
		runsRoot := runsRootFor(adapter)
		ns := summaryNamespace(adapter, k, nil)
		nsDir := filepath.Join(runsRoot, ns)
		var stream []string
		for _, d := range sortedDomainKeys(byDomain) {
			stream = append(stream, byDomain[d]...)
		}
		opts := cellOptions{
			bench:     bench,
			subset:    subset,
			substrate: substrate,
			k:         k,
			modes:     modes,
			split:     split,
			maxTasks:  maxTasks,
		}
		if err := checkIdentity(adapter, opts, nsDir, stream); err != nil {
			return "", true, err
		}
		// Same library root as `harness2 run` / Python library_root_for: the
		// substrate variant must be part of the path, or cells share a library.
		libRoot := libraryRootFor(adapter, k, nil, "")
		prop, err := newProposerFor(adapter, runsRoot, k, nil)
		if err != nil {
			return "", true, err
		}
		rep, err := schedule.RunSweep(k, adapter, prop, runsRoot, libRoot, split, modes, nil, "", 1, nil, nil, "finals", maxTasks, nil)
		if err != nil {
			return "", true, err
		}
		out, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return "", true, err
		}
		stamp := time.Now().UTC().Format("20060102T150405Z")
		rec := filepath.Join(runsRoot, "_sweeps", ns+"-"+stamp+".json")
		if err := os.MkdirAll(filepath.Dir(rec), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not create sweep record dir %s: %v\n", filepath.Dir(rec), err)
		} else if err := os.WriteFile(rec, out, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not write sweep record %s: %v\n", rec, err)
		}
		return string(out), true, nil

	case "harness2_judge":
		bench, err := mcpStr(args, "bench", "")
		if err != nil {
			return "", true, err
		}
		if bench == "" {
			return "", true, fmt.Errorf("bench is required (jb, lab or wb)")
		}
		subset, err := mcpStr(args, "subset", "")
		if err != nil {
			return "", true, err
		}
		substrate, err := mcpStr(args, "substrate", "oc")
		if err != nil {
			return "", true, err
		}
		adapter, err := mcpMakeAdapter(bench, subset, substrate)
		if err != nil {
			return "", true, err
		}
		k, err := mcpIntStrict(args, "k", 1, 1, 100)
		if err != nil {
			return "", true, err
		}
		modes, err := mcpModes(args)
		if err != nil {
			return "", true, err
		}
		nsDir := filepath.Join(runsRootFor(adapter), summaryNamespace(adapter, k, nil))
		sels := collectSelections(nsDir, modes)
		if len(sels) == 0 {
			return "", true, fmt.Errorf("no selections under %s", nsDir)
		}
		rows := judge.JudgeSelections(adapter, sels, 8)
		outPath := filepath.Join(nsDir, "judged.json")
		merged := mergeRows(loadRows(outPath), rows)
		if _, err := judge.Write(merged, outPath); err != nil {
			return "", true, err
		}
		graded := 0
		for _, r := range merged {
			if r.Graded() {
				graded++
			}
		}
		out, err := json.MarshalIndent(map[string]any{
			"rows": len(merged), "graded": graded, "ungraded": len(merged) - graded, "path": outPath,
		}, "", "  ")
		if err != nil {
			return "", true, err
		}
		return string(out), true, nil

	case "harness2_report":
		bench, err := mcpStr(args, "bench", "")
		if err != nil {
			return "", true, err
		}
		if bench == "" {
			return "", true, fmt.Errorf("bench is required (jb, lab or wb)")
		}
		subset, err := mcpStr(args, "subset", "")
		if err != nil {
			return "", true, err
		}
		substrate, err := mcpStr(args, "substrate", "oc")
		if err != nil {
			return "", true, err
		}
		adapter, err := mcpMakeAdapter(bench, subset, substrate)
		if err != nil {
			return "", true, err
		}
		k, err := mcpIntStrict(args, "k", 1, 1, 100)
		if err != nil {
			return "", true, err
		}
		modes, err := mcpModes(args)
		if err != nil {
			return "", true, err
		}
		nsDir := filepath.Join(runsRootFor(adapter), summaryNamespace(adapter, k, nil))
		rows := loadRows(filepath.Join(nsDir, "judged.json"))
		if len(rows) == 0 {
			return "", true, fmt.Errorf("no judged rows at %s", nsDir)
		}
		var kept []*judge.Scored
		for _, r := range rows {
			for _, m := range modes {
				if r.Mode == m {
					kept = append(kept, r)
				}
			}
		}
		if len(kept) == 0 {
			return "", true, fmt.Errorf("nothing to report")
		}
		fellBack, usd := spendAndFallbacks(nsDir, modes, k)
		summaries := report.Summarise(kept, fellBack, usd)
		labels := make([]string, 0, len(modes))
		for _, m := range modes {
			labels = append(labels, schedule.ModeNames[m])
		}
		title := fmt.Sprintf("%s-%s modes=%s", adapter.Spec().Name, adapter.Substrate().Name(), strings.Join(labels, ","))
		return report.Render(summaries, title, adapter.Spec().Name), true, nil

	case "harness2_plugin_list":
		if reg == nil {
			return "", true, fmt.Errorf("plugin registry unavailable")
		}
		manifests := reg.List()
		out, err := json.MarshalIndent(manifests, "", "  ")
		if err != nil {
			return "", true, err
		}
		return string(out), true, nil

	case "harness2_plugin_call":
		if reg == nil {
			return "", true, fmt.Errorf("plugin registry unavailable")
		}
		pluginName, err := mcpStr(args, "plugin", "")
		if err != nil {
			return "", true, err
		}
		if pluginName == "" {
			return "", true, fmt.Errorf("plugin is required")
		}
		toolName, err := mcpStr(args, "tool", "")
		if err != nil {
			return "", true, err
		}
		if toolName == "" {
			return "", true, fmt.Errorf("tool is required")
		}
		callArgs := map[string]any{}
		if raw, exists := args["arguments"]; exists && raw != nil {
			m, ok := raw.(map[string]any)
			if !ok {
				return "", true, fmt.Errorf("arguments must be an object, got %T", raw)
			}
			callArgs = m
		}
		text, err := reg.CallTool(pluginName, toolName, callArgs)
		if err != nil {
			return "", true, err
		}
		return text, true, nil

	case "harness2_exp_search":
		query, err := mcpStr(args, "query", "")
		if err != nil {
			return "", true, err
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		limit, err := mcpIntStrict(args, "limit", expDefaultSearchLimit, 1, expMaxSearchLimit)
		if err != nil {
			return "", true, err
		}
		store := expStore()
		results, err := store.Search(query, domain, limit)
		if err != nil {
			return "", true, err
		}
		if results == nil {
			results = []exp.SearchResult{}
		}
		return marshalMCPJSON(map[string]any{
			"store_root": store.Root,
			"results":    results,
		})

	case "harness2_exp_add":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		cue, err := mcpStr(args, "cue", "")
		if err != nil {
			return "", true, err
		}
		lesson, err := mcpStr(args, "lesson", "")
		if err != nil {
			return "", true, err
		}
		evidence, err := mcpStr(args, "evidence", "")
		if err != nil {
			return "", true, err
		}
		task, err := mcpStr(args, "task", "")
		if err != nil {
			return "", true, err
		}
		confidence, err := mcpStr(args, "confidence", "")
		if err != nil {
			return "", true, err
		}
		tags, err := mcpStringSlice(args, "tags")
		if err != nil {
			return "", true, err
		}
		edits, err := mcpStr(args, "edits", "")
		if err != nil {
			return "", true, err
		}
		id, err := mcpStr(args, "id", "")
		if err != nil {
			return "", true, err
		}
		saved, err := expStore().Add(exp.ExperienceRecord{
			ID:         id,
			Domain:     domain,
			Task:       task,
			Cue:        cue,
			Lesson:     lesson,
			Evidence:   evidence,
			Confidence: confidence,
			Tags:       tags,
			Edits:      edits,
		})
		if err != nil {
			return "", true, err
		}
		return marshalMCPJSON(saved)

	case "harness2_exp_list":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		store := expStore()
		if strings.TrimSpace(domain) == "" {
			domains, err := store.ListDomains()
			if err != nil {
				return "", true, err
			}
			if domains == nil {
				domains = []exp.DomainSummary{}
			}
			return marshalMCPJSON(map[string]any{
				"store_root": store.Root,
				"domains":    domains,
			})
		}
		records, err := store.ListDomain(domain)
		if err != nil {
			return "", true, err
		}
		if records == nil {
			records = []exp.ExperienceRecord{}
		}
		return marshalMCPJSON(map[string]any{
			"store_root": store.Root,
			"domain":     domain,
			"records":    records,
		})

	case "harness2_exp_forget":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		id, err := mcpStr(args, "id", "")
		if err != nil {
			return "", true, err
		}
		removed, err := expStore().Forget(domain, id)
		if err != nil {
			return "", true, err
		}
		return marshalMCPJSON(map[string]any{
			"removed": removed,
			"domain":  domain,
			"id":      id,
		})

	case "harness2_audit_harness":
		path, err := mcpStr(args, "path", "")
		if err != nil {
			return "", true, err
		}
		var absPath string
		if strings.TrimSpace(path) == "" {
			absPath, err = defaultAuditPath()
		} else {
			absPath, err = filepath.Abs(path)
		}
		if err != nil {
			return "", true, err
		}
		return marshalMCPJSON(tree.AuditAntigravityHarness(absPath))
	}
	return "", false, nil
}

// mcpToolsExtra lists the operator tools.
func mcpToolsExtra() []map[string]any {
	return []map[string]any{
		{
			"name":        "harness2_check",
			"description": "Check one installed benchmark (jb, lab, wb) before running adaptation and judging.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"bench":     map[string]any{"type": "string", "enum": []string{"jb", "lab", "wb"}},
					"subset":    map[string]any{"type": "string", "enum": []string{"office", "web", "code"}},
					"substrate": map[string]any{"type": "string", "enum": []string{"oc", "cx"}},
				},
				"required": []string{"bench"},
			},
		},
		{
			"name":        "harness2_run",
			"description": "Run one adaptation sweep for a benchmark cell. Use dry_run=true to preview the task stream without spending money.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"bench":     map[string]any{"type": "string", "enum": []string{"jb", "lab", "wb"}},
					"subset":    map[string]any{"type": "string", "enum": []string{"office", "web", "code"}},
					"substrate": map[string]any{"type": "string", "enum": []string{"oc", "cx"}},
					"k":         map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"modes":     map[string]any{"type": "string", "description": "parallel | sequential"},
					"split":     map[string]any{"type": "string", "enum": []string{"all", "train", "test"}},
					"max_tasks": map[string]any{"type": "integer", "minimum": 1},
					"dry_run":   map[string]any{"type": "boolean"},
				},
				"required": []string{"bench"},
			},
		},
		{
			"name":        "harness2_judge",
			"description": "Score the selected run of each finished task in one namespace and cache judged.json.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"bench":     map[string]any{"type": "string", "enum": []string{"jb", "lab", "wb"}},
					"subset":    map[string]any{"type": "string", "enum": []string{"office", "web", "code"}},
					"substrate": map[string]any{"type": "string", "enum": []string{"oc", "cx"}},
					"k":         map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"modes":     map[string]any{"type": "string"},
				},
				"required": []string{"bench"},
			},
		},
		{
			"name":        "harness2_report",
			"description": "Render the score report for one benchmark cell from cached judged.json rows.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"bench":     map[string]any{"type": "string", "enum": []string{"jb", "lab", "wb"}},
					"subset":    map[string]any{"type": "string", "enum": []string{"office", "web", "code"}},
					"substrate": map[string]any{"type": "string", "enum": []string{"oc", "cx"}},
					"k":         map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"modes":     map[string]any{"type": "string"},
				},
				"required": []string{"bench"},
			},
		},
		{
			"name":        "harness2_plugin_list",
			"description": "List the loaded harness2 plugins (builtin + external MCP plugins).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "harness2_plugin_call",
			"description": "Call a tool on a loaded external MCP plugin.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"plugin":    map[string]any{"type": "string", "description": "external plugin name"},
					"tool":      map[string]any{"type": "string", "description": "tool name exposed by the plugin"},
					"arguments": map[string]any{"type": "object", "description": "optional tool arguments"},
				},
				"required": []string{"plugin", "tool"},
			},
		},
		{
			"name":        "harness2_exp_search",
			"description": "Search the cross-session Experience Library (cue/lesson/evidence) across all domains or within one domain.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":  map[string]any{"type": "string", "description": "search query (empty returns newest records)"},
					"domain": map[string]any{"type": "string", "description": "optional domain filter"},
					"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "max results to return (default 10)"},
				},
			},
		},
		{
			"name":        "harness2_exp_add",
			"description": "Add or upsert a persistent experience record (cue, lesson, evidence) into the Experience Library.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"domain":     map[string]any{"type": "string", "description": "domain name (safe relative segment)"},
					"cue":        map[string]any{"type": "string", "description": "triggering situation or symptom"},
					"lesson":     map[string]any{"type": "string", "description": "verified action or rule learned"},
					"evidence":   map[string]any{"type": "string", "description": "command, test, or outcome backing the lesson"},
					"task":       map[string]any{"type": "string", "description": "optional task identifier"},
					"confidence": map[string]any{"type": "string", "enum": []string{"high", "medium", "low"}},
					"tags":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"edits":      map[string]any{"type": "string", "description": "optional edit summary or diff notes"},
					"id":         map[string]any{"type": "string", "description": "optional explicit record id for upsert"},
				},
				"required": []string{"domain", "cue", "lesson", "evidence"},
			},
		},
		{
			"name":        "harness2_exp_list",
			"description": "List Experience Library domain summaries, or all records in one domain.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"domain": map[string]any{"type": "string", "description": "optional domain name; omit to list domain summaries"},
				},
			},
		},
		{
			"name":        "harness2_exp_forget",
			"description": "Remove one experience record from the Experience Library by domain and id.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"domain": map[string]any{"type": "string", "description": "domain name"},
					"id":     map[string]any{"type": "string", "description": "record id to remove"},
				},
				"required": []string{"domain", "id"},
			},
		},
		{
			"name":        "harness2_audit_harness",
			"description": "Audit an Antigravity plugin or workspace harness directory for manifest, MCP config, hook, skill, rule, BOM, and secret hygiene.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "description": "optional directory path (defaults to workspace root or cwd)"},
				},
			},
		},
	}
}
