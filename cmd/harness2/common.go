package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/schedule"
)

// parseModes is parse_modes: 'parallel,sequential' (or the on-disk tokens
// 'agg,seq') -> tokens in MODES order.
func parseModes(raw string) ([]string, error) {
	var names []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			names = append(names, s)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("--modes takes a comma list of parallel | sequential (agg | seq), got %q", raw)
	}
	tokens := map[string]bool{}
	for _, name := range names {
		tok, err := schedule.ModeToken(name)
		if err != nil {
			return nil, fmt.Errorf("--modes: %v (got %q)", err, raw)
		}
		tokens[tok] = true
	}
	var out []string
	for _, t := range schedule.Modes {
		if tokens[t] {
			out = append(out, t)
		}
	}
	return out, nil
}

// modeLabel is mode_label: the human name for an on-disk token ('agg' ->
// 'parallel'); unknown tokens pass through.
func modeLabel(token string) string {
	if name, ok := schedule.ModeNames[token]; ok {
		return name
	}
	return token
}

// libraryRootFor is library_root_for: the per-(benchmark, substrate, k, seed,
// tag) experience-library root.
func libraryRootFor(adapter model.BenchmarkAdapter, k int, seed *int, tag string) string {
	variant := adapter.Substrate().Name()
	if seed != nil {
		variant += fmt.Sprintf("-s%d", *seed)
	}
	if tag != "" {
		variant += "-" + tag
	}
	return exp.RootFor(filepath.Join(adapter.Spec().RunsRoot, "library"), adapter.Spec().Name, k, variant, tag)
}
