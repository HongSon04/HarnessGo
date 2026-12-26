package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/preflight"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
	"github.com/HongSon04/HarnessGo/v2/internal/schedule"
)

// preflightCheck is preflight.Check(adapter, judge=true).
func preflightCheck(adapter model.BenchmarkAdapter) []string {
	return preflight.Check(adapter, true)
}

// cmdRun implements `harness2 run --bench jb|lab|wb --substrate oc|cx --k N`:
// one adaptation sweep, every task of a split, domains parallel, tasks in
// stream order.
func cmdRun(args []string) int {
	profileName, args, err := extractProfileFlag(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	opts, err := parseCellArgsChecked(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if opts.bench == "" {
		fmt.Fprintln(os.Stderr, "usage: harness2 run --bench jb|lab|wb --substrate oc|cx --k N [--modes parallel] [--dry-run] [--workers 1] [--only-domains a,b] [--max-tasks N] [--split all] [--profile NAME]")
		return 1
	}
	workers := 1
	onlyDomains := ""
	maxTasks := 0
	split := "all"
	dryRun := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--k":
			if i+1 < len(args) {
				for _, part := range strings.Split(args[i+1], ",") {
					n, convErr := strconv.Atoi(strings.TrimSpace(part))
					if convErr != nil || n < 1 {
						fmt.Fprintf(os.Stderr, "error: --k must be >= 1, got %q\n", args[i+1])
						return 1
					}
				}
				i++
			}
		case "--workers":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --workers requires a value")
				return 1
			}
			n, convErr := strconv.Atoi(strings.TrimSpace(args[i+1]))
			if convErr != nil || n < 1 {
				fmt.Fprintf(os.Stderr, "error: --workers must be >= 1, got %q\n", args[i+1])
				return 1
			}
			workers = n
			i++
		case "--only-domains":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --only-domains requires a value")
				return 1
			}
			onlyDomains = args[i+1]
			i++
		case "--max-tasks":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --max-tasks requires a value")
				return 1
			}
			n, convErr := strconv.Atoi(strings.TrimSpace(args[i+1]))
			if convErr != nil || n < 1 {
				fmt.Fprintf(os.Stderr, "error: --max-tasks must be >= 1, got %q\n", args[i+1])
				return 1
			}
			maxTasks = n
			i++
		case "--split":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --split requires a value")
				return 1
			}
			split = args[i+1]
			i++
		case "--dry-run":
			dryRun = true
		}
	}
	if opts.k < 1 {
		fmt.Fprintf(os.Stderr, "error: --k must be >= 1, got %d\n", opts.k)
		return 1
	}
	if workers < 1 {
		fmt.Fprintf(os.Stderr, "error: --workers must be >= 1, got %d\n", workers)
		return 1
	}
	adapter, err := makeAdapter(opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	var only []string
	for _, part := range splitCSV(onlyDomains) {
		only = append(only, part)
	}
	var maxPtr *int
	if maxTasks > 0 {
		maxPtr = &maxTasks
	}
	opts.split = split
	opts.maxTasks = maxPtr
	opts.onlyDomains = only
	byDomain, err := schedule.TaskStream(adapter, split, opts.seed, only, nil, maxPtr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if dryRun {
		fmt.Printf("# %s-%s split=%s k=%d modes=%v\n", adapter.Spec().Name, adapter.Substrate().Name(), split, opts.k, opts.modes)
		for _, m := range opts.modes {
			fmt.Printf("#   namespace[%s]: %s\n", schedule.ModeNames[m], schedule.Ns(adapter.Spec().Name, adapter.Substrate().Name(), m, opts.k, opts.seed, ""))
		}
		fmt.Printf("#   summaries under: %s\n", filepath.Join(runsRootFor(adapter), summaryNamespace(adapter, opts.k, opts.seed)))
		fmt.Printf("#   domains parallel: %d\n", workers)
		i := 0
		for _, d := range sortedDomainKeys(byDomain) {
			for _, t := range byDomain[d] {
				i++
				fmt.Printf("%4d  %-40s %s\n", i, d, t)
			}
		}
		return 0
	}
	if err := preflight.RequireReady(adapter, true); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	runsRoot := runsRootFor(adapter)
	nsDir := filepath.Join(runsRoot, summaryNamespace(adapter, opts.k, opts.seed))
	var stream []string
	for _, d := range sortedDomainKeys(byDomain) {
		stream = append(stream, byDomain[d]...)
	}
	if err := checkIdentity(adapter, opts, nsDir, stream); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	// Per-(benchmark, substrate, k, seed, tag) library root: the substrate
	// variant is part of the path so two cells never share a library.
	libRoot := libraryRootFor(adapter, opts.k, opts.seed, "")
	propSpec := adapter.Spec().Channels["proposer"]
	prop, err := proposer.NewProposer(propSpec, filepath.Join(runsRoot, "_audit", summaryNamespace(adapter, opts.k, opts.seed)), 2, config.VertexProject(), config.VertexRegion())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	reg := plugin.NewRegistry()
	defer reg.Close()
	registerBuiltins(reg)
	if prof, err := plugin.LoadProfile(profileName); err != nil {
		fmt.Fprintf(os.Stderr, "warning: profile %q: %v\n", profileName, err)
	} else if _, err := reg.LoadProfileLazy(prof); err != nil {
		fmt.Fprintf(os.Stderr, "warning: loading profile %q: %v\n", prof.Name, err)
	}
	plugin.SetDefaultBus(reg.Bus())
	defer plugin.SetDefaultBus(nil)

	rep, err := schedule.RunSweep(opts.k, adapter, prop, runsRoot, libRoot, split, opts.modes, opts.seed, "", workers, only, nil, "finals", maxPtr, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	rec := filepath.Join(runsRoot, "_sweeps", summaryNamespace(adapter, opts.k, opts.seed)+"-"+stamp+".json")
	_ = os.MkdirAll(filepath.Dir(rec), 0o755)
	data, _ := json.MarshalIndent(rep, "", "  ")
	_ = os.WriteFile(rec, data, 0o644)
	fmt.Printf("\nsweep %s: record: %s\n", summaryNamespace(adapter, opts.k, opts.seed), rec)

	var totalTasks, failedTasks, deadDomains int
	if domRows, ok := rep["domains"].([]map[string]any); ok {
		for _, row := range domRows {
			if errStr, ok := row["error"].(string); ok && errStr != "" {
				deadDomains++
			}
			if n, ok := row["n_tasks"].(int); ok {
				totalTasks += n
			}
			if f, ok := row["failed"].(int); ok {
				failedTasks += f
			}
		}
	}
	if totalTasks == 0 || failedTasks > 0 || deadDomains > 0 {
		fmt.Fprintf(os.Stderr, "sweep %s failed: scheduled=%d failed=%d dead_domains=%d\n", summaryNamespace(adapter, opts.k, opts.seed), totalTasks, failedTasks, deadDomains)
		return 1
	}
	return 0
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range splitFields(raw) {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func splitFields(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, len(parts))
	for i, part := range parts {
		out[i] = strings.TrimSpace(part)
	}
	return out
}

func sortedDomainKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
