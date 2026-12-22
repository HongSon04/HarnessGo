package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"harness2/internal/benchmarks/jobbench"
	"harness2/internal/benchmarks/lab"
	"harness2/internal/benchmarks/workbuddy"
	"harness2/internal/config"
	"harness2/internal/judge"
	"harness2/internal/model"
	"harness2/internal/report"
	"harness2/internal/schedule"
)

// cmdJudge implements `harness2 judge`: score the SELECTED run of each finished
// task in one namespace, and cache the rows.
func cmdJudge(args []string) int {
	opts, err := parseCellArgsChecked(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if opts.bench == "" {
		fmt.Fprintln(os.Stderr, "usage: harness2 judge --bench jb|lab|wb --substrate oc|cx --k N [--modes parallel] [--bases]")
		return 1
	}
	adapter, err := makeAdapter(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	ns := summaryNamespace(adapter, opts.k, opts.seed)
	nsDir := filepath.Join(runsRootFor(adapter), ns)
	if st, err := os.Stat(nsDir); err != nil || !st.IsDir() {
		fmt.Fprintf(os.Stderr, "nothing to judge: %s does not exist — has the sweep %q run on this machine?\n", nsDir, ns)
		return 1
	}
	if opts.bases {
		return judgeBases(adapter, nsDir)
	}
	sels := collectSelections(nsDir, opts.modes)
	if len(sels) == 0 {
		fmt.Fprintf(os.Stderr, "nothing to judge: no selections for modes %v under %s\n", opts.modes, nsDir)
		return 1
	}
	fmt.Printf("judging %d selection(s) under %s ...\n", len(sels), ns)
	rows := judge.JudgeSelections(adapter, sels, 8)
	outPath := filepath.Join(nsDir, "judged.json")
	merged := mergeRows(loadRows(outPath), rows)
	if _, err := judge.Write(merged, outPath); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	graded := 0
	for _, r := range merged {
		if r.Graded() {
			graded++
		}
	}
	fmt.Printf("judged.json: %d row(s), %d graded, %d ungraded (judge failure or no pick — NOT zeros)\n", len(merged), graded, len(merged)-graded)
	fmt.Printf("wrote %s\n", outPath)
	allGraded := len(rows) > 0
	for _, r := range rows {
		if !r.Graded() {
			allGraded = false
		}
	}
	if allGraded {
		return 0
	}
	return 2
}

func judgeBases(adapter model.BenchmarkAdapter, nsDir string) int {
	var rows []map[string]any
	legacy := 0
	summaries, _ := filepath.Glob(filepath.Join(nsDir, "*", "summary.json"))
	sort.Strings(summaries)
	for _, sp := range summaries {
		data, err := os.ReadFile(sp)
		if err != nil {
			continue
		}
		var summary map[string]any
		if err := json.Unmarshal(data, &summary); err != nil {
			continue
		}
		taskID, _ := summary["task_id"].(string)
		base, _ := summary["base"].([]any)
		for _, e := range base {
			entry, ok := e.(map[string]any)
			if !ok {
				legacy++
				continue
			}
			runDir, _ := entry["run_dir"].(string)
			if runDir == "" {
				legacy++
				continue
			}
			label, _ := entry["label"].(string)
			var got map[string]any
			if st, err := os.Stat(runDir); err == nil && st.IsDir() {
				got, _ = adapter.Score(runDir, taskID)
			}
			shown := "-"
			if got != nil {
				shown = fmt.Sprintf("%v/%v", got["n_passed"], got["n_criteria"])
			}
			fmt.Printf("  %-52s %s %s\n", taskID, label, shown)
			rows = append(rows, map[string]any{"task": taskID, "label": label, "run_id": entry["run_id"], "score": got})
		}
	}
	if legacy > 0 {
		fmt.Printf("  %d reference execution(s) predate run-directory recording and cannot be scored; re-run those tasks to include them.\n", legacy)
	}
	if len(rows) == 0 {
		fmt.Printf("no reference executions recorded under %s; wrote nothing\n", nsDir)
		return 2
	}
	out := filepath.Join(nsDir, "base_judged.json")
	data, _ := json.MarshalIndent(rows, "", " ")
	_ = os.WriteFile(out, data, 0o644)
	graded := 0
	for _, r := range rows {
		if r["score"] != nil {
			graded++
		}
	}
	fmt.Printf("wrote %s: %d row(s), %d graded\n", out, len(rows), graded)
	if graded == len(rows) {
		return 0
	}
	return 2
}

func loadRows(path string) []*judge.Scored {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	var out []*judge.Scored
	for _, row := range raw {
		delete(row, "frac")
		delete(row, "graded")
		if _, ok := row["mode"]; !ok {
			if arm, ok := row["arm"]; ok {
				row["mode"] = arm
			}
		}
		b, _ := json.Marshal(row)
		var s judge.Scored
		if err := json.Unmarshal(b, &s); err != nil {
			continue
		}
		if s.Raw == nil {
			s.Raw = map[string]any{}
		}
		out = append(out, &s)
	}
	return out
}

func mergeRows(old, new []*judge.Scored) []*judge.Scored {
	byKey := map[string]*judge.Scored{}
	for _, r := range old {
		byKey[fmt.Sprintf("%s|%s|%d", r.TaskID, r.Mode, r.K)] = r
	}
	for _, r := range new {
		key := fmt.Sprintf("%s|%s|%d", r.TaskID, r.Mode, r.K)
		prev, ok := byKey[key]
		if ok && prev.RunID == r.RunID && prev.SelectedAt == r.SelectedAt && prev.Graded() && !r.Graded() && !strings.HasPrefix(r.Error, "selection") {
			continue
		}
		byKey[key] = r
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*judge.Scored, 0, len(keys))
	for _, k := range keys {
		out = append(out, byKey[k])
	}
	return out
}

func collectSelections(nsDir string, modes []string) []map[string]any {
	var out []map[string]any
	summaries, _ := filepath.Glob(filepath.Join(nsDir, "*", "summary.json"))
	sort.Strings(summaries)
	for _, sp := range summaries {
		data, err := os.ReadFile(sp)
		if err != nil {
			continue
		}
		var summary map[string]any
		if err := json.Unmarshal(data, &summary); err != nil {
			continue
		}
		sels, _ := summary["selections"].(map[string]any)
		for _, mode := range modes {
			if sel, ok := sels[mode].(map[string]any); ok && sel != nil {
				if _, has := sel["mode"]; !has {
					if arm, ok := sel["arm"]; ok {
						sel["mode"] = arm
					}
				}
				out = append(out, sel)
			}
		}
	}
	return out
}

// cmdReport implements `harness2 report`: render the score report for one cell
// from cached judged.json rows, read-only.
func cmdReport(args []string) int {
	opts, err := parseCellArgsChecked(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if opts.bench == "" {
		fmt.Fprintln(os.Stderr, "usage: harness2 report --bench jb|lab|wb --substrate oc|cx --k 1,2 [--modes parallel]")
		return 1
	}
	adapter, err := makeAdapter(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	var rows []*judge.Scored
	fellBack := map[string]int{}
	usd := map[string]float64{}
	for _, k := range opts.ks {
		nsDir := filepath.Join(runsRootFor(adapter), summaryNamespace(adapter, k, opts.seed))
		got := loadRows(filepath.Join(nsDir, "judged.json"))
		if len(got) == 0 {
			fmt.Printf("  ! no judged rows at %s — run `harness2 judge` for k=%d first\n", filepath.Join(nsDir, "judged.json"), k)
			continue
		}
		for _, r := range got {
			for _, m := range opts.modes {
				if r.Mode == m {
					rows = append(rows, r)
				}
			}
		}
		fb, sp := spendAndFallbacks(nsDir, opts.modes, k)
		for key, v := range fb {
			fellBack[key] += v
		}
		for key, v := range sp {
			usd[key] += v
		}
	}
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "nothing to report")
		return 1
	}
	title := fmt.Sprintf("%s-%s", adapter.Spec().Name, adapter.Substrate().Name())
	if opts.seed != nil {
		title += fmt.Sprintf(" seed=%d", *opts.seed)
	}
	labels := make([]string, 0, len(opts.modes))
	for _, m := range opts.modes {
		labels = append(labels, schedule.ModeNames[m])
	}
	title += " modes=" + strings.Join(labels, ",")
	summaries := report.Summarise(rows, fellBack, usd)
	fmt.Println(report.Render(summaries, title, adapter.Spec().Name))
	spend := 0.0
	for _, s := range summaries {
		spend += s.USD
	}
	if spend > 0 {
		fmt.Printf("\n  improver (editors, composer, selection, reflection) spend across reported modes: $%.2f\n", spend)
	}
	return 0
}

func spendAndFallbacks(nsDir string, modes []string, k int) (map[string]int, map[string]float64) {
	fellBack := map[string]int{}
	usd := map[string]float64{}
	summaries, _ := filepath.Glob(filepath.Join(nsDir, "*", "summary.json"))
	sort.Strings(summaries)
	for _, sp := range summaries {
		data, err := os.ReadFile(sp)
		if err != nil {
			continue
		}
		var summary map[string]any
		if err := json.Unmarshal(data, &summary); err != nil {
			continue
		}
		records, _ := summary["modes"].(map[string]any)
		if records == nil {
			records, _ = summary["arms"].(map[string]any)
		}
		for _, mode := range modes {
			key := fmt.Sprintf("%s|%d", mode, k)
			rec, _ := records[mode].(map[string]any)
			if rec == nil {
				continue
			}
			if fb, ok := rec["fell_back"].([]any); ok {
				fellBack[key] += len(fb)
			}
			spend := 0.0
			if stages, ok := rec["stages"].([]any); ok {
				for _, st := range stages {
					if m, ok := st.(map[string]any); ok {
						if v, ok := m["usd"].(float64); ok {
							spend += v
						}
					}
				}
			}
			sels, _ := summary["selections"].(map[string]any)
			sel, _ := sels[mode].(map[string]any)
			if sel != nil {
				if v, ok := sel["usd"].(float64); ok {
					spend += v
				}
			}
			usd[key] += spend
		}
	}
	return fellBack, usd
}

// cellOptions is the parsed CLI cell selector.
type cellOptions struct {
	bench       string
	subset      string
	substrate   string
	k           int
	ks          []int
	seed        *int
	modes       []string
	bases       bool
	split       string
	splitFile   string
	maxTasks    *int
	onlyDomains []string
}

func parseCellArgs(args []string) cellOptions {
	opts, _ := parseCellArgsChecked(args)
	return opts
}

func parseCellArgsChecked(args []string) (cellOptions, error) {
	opts := cellOptions{substrate: "oc", k: 1, modes: []string{"agg"}}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--bench":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--bench requires a value")
			}
			opts.bench = args[i+1]
			i++
		case "--subset":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--subset requires a value")
			}
			opts.subset = args[i+1]
			i++
		case "--substrate":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--substrate requires a value")
			}
			opts.substrate = args[i+1]
			i++
		case "--k":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--k requires a value")
			}
			opts.ks = nil
			for _, part := range strings.Split(args[i+1], ",") {
				tok := strings.TrimSpace(part)
				n, err := strconv.Atoi(tok)
				if err != nil || n < 1 {
					return opts, fmt.Errorf("--k must be positive integer(s), got %q", args[i+1])
				}
				opts.ks = append(opts.ks, n)
			}
			if len(opts.ks) > 0 {
				opts.k = opts.ks[0]
			}
			i++
		case "--seed":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--seed requires a value")
			}
			n, err := strconv.Atoi(strings.TrimSpace(args[i+1]))
			if err != nil {
				return opts, fmt.Errorf("invalid --seed %q: %w", args[i+1], err)
			}
			opts.seed = &n
			i++
		case "--modes", "--mode":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("%s requires a value", args[i])
			}
			opts.modes = nil
			for _, part := range strings.Split(args[i+1], ",") {
				tokStr := strings.TrimSpace(part)
				tok, err := schedule.ModeToken(tokStr)
				if err != nil {
					return opts, fmt.Errorf("invalid mode %q: %w", tokStr, err)
				}
				opts.modes = append(opts.modes, tok)
			}
			if len(opts.modes) == 0 {
				return opts, fmt.Errorf("%s must specify at least one mode", args[i])
			}
			i++
		case "--bases":
			opts.bases = true
		case "--split-file":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--split-file requires a value")
			}
			opts.splitFile = args[i+1]
			i++
		}
	}
	if len(opts.ks) == 0 {
		opts.ks = []int{opts.k}
	}
	return opts, nil
}

// makeAdapter builds the benchmark adapter for a cell.
func makeAdapter(opts cellOptions) (model.BenchmarkAdapter, error) {
	switch opts.bench {
	case "jb":
		return jobbench.New(opts.substrate, opts.splitFile, "", 0)
	case "lab":
		return lab.New(opts.substrate, "", opts.splitFile, "native", 0)
	case "wb":
		if opts.subset == "" {
			return nil, fmt.Errorf("--bench wb needs --subset from (office, web, code)")
		}
		return workbuddy.New(opts.subset, opts.substrate, opts.splitFile)
	case "demo":
		return nil, fmt.Errorf("use `harness2 demo` for the local demo")
	}
	return nil, fmt.Errorf("unknown bench %q; expected one of (jb, lab, wb)", opts.bench)
}

func runsRootFor(adapter model.BenchmarkAdapter) string {
	return filepath.Join(adapter.Spec().RunsRoot, "adapt")
}

func summaryNamespace(adapter model.BenchmarkAdapter, k int, seed *int) string {
	return schedule.Ns(adapter.Spec().Name, adapter.Substrate().Name(), "agg", k, seed, "")
}

var _ = config.MethodVersion
