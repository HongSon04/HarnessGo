package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

const (
	expDefaultSearchLimit = 10
	expMaxSearchLimit     = 50
)

var (
	expStoresMu sync.Mutex
	expStores   = map[string]*exp.Store{}
)

// expStore returns a shared *exp.Store per cleaned root path so concurrent MCP
// tool calls serialize on the same store mutex (critical on Windows where
// concurrent os.Rename to the same file fails with "Access is denied").
func expStore() *exp.Store {
	root := filepath.Join(plugin.HomeDir(), "experience")
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	key := root
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	expStoresMu.Lock()
	defer expStoresMu.Unlock()
	if s, ok := expStores[key]; ok {
		return s
	}
	s := exp.NewStore(root)
	expStores[key] = s
	return s
}

func defaultAuditPath() (string, error) {
	p := strings.TrimSpace(config.Root())
	if p == "" {
		var err error
		p, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("cannot determine working directory: %w", err)
		}
	}
	return filepath.Abs(p)
}

func printJSON(v any) int {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: encoding JSON: %v\n", err)
		return 1
	}
	fmt.Println(string(data))
	return 0
}

func cmdExp(args []string) int {
	if len(args) == 0 {
		expUsage()
		return 1
	}
	switch args[0] {
	case "search":
		return cmdExpSearch(args[1:])
	case "add":
		return cmdExpAdd(args[1:])
	case "get":
		return cmdExpGet(args[1:])
	case "list":
		return cmdExpList(args[1:])
	case "forget":
		return cmdExpForget(args[1:])
	case "feedback":
		return cmdExpFeedback(args[1:])
	case "merge":
		return cmdExpMerge(args[1:])
	case "consolidate":
		return cmdExpConsolidate(args[1:])
	case "graph":
		return cmdExpGraph(args[1:])
	case "sync":
		return cmdExpSync(args[1:])
	case "distill-git":
		return cmdExpDistillGit(args[1:])
	case "for-files":
		return cmdExpForFiles(args[1:])
	case "drift":
		return cmdExpDrift(args[1:])
	case "auto-link":
		return cmdExpAutoLink(args[1:])
	case "upgrade":
		return cmdExpUpgrade(args[1:])
	case "stats":
		return cmdExpStats(args[1:])
	case "export":
		return cmdExpExport(args[1:])
	case "import":
		return cmdExpImport(args[1:])
	case "help", "--help", "-h":
		expUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "error: unknown exp subcommand %q\n", args[0])
		expUsage()
		return 1
	}
}

func expUsage() {
	fmt.Fprint(os.Stderr, `usage: harness2 exp <search|add|get|list|forget|feedback|merge|consolidate|graph|sync|distill-git|for-files|drift|auto-link|upgrade|stats|export|import> ...

  search [--query Q] [--domain D] [--project P] [--tag T] [--min-confidence high|medium|low] [--limit N] [--compact] [--details] [--budget-chars N] [--max-tokens N] [--include-superseded] [--as-of RFC3339] [--spread-hops -1..2] [--json] [query]
      search experience records across domains (or within one domain)
  add --domain D --cue C --lesson L --evidence E [--project P] [--task T] [--confidence high|medium|low] [--tags t1,t2] [--links id1,id2] [--files f1,f2] [--symbols s1,s2] [--supersedes id1,id2] [--auto-link] [--edits S] [--id ID]
      save or upsert one experience record (rejects secret-shaped values)
  get --id ID [--domain D]
      fetch one experience record by id (searches all domains if --domain is omitted)
  list [--domain D]
      list domain summaries, or all records in one domain
  forget --domain D (--id ID | --all)
      remove one experience record by domain and id, or all records in a domain
  feedback --id ID --outcome helpful|stale|recalled [--domain D] [--note S]
      record recall or utility feedback for a lesson (auto-demotes repeated stale entries)
  merge --from D1 --to D2
      merge records from domain D1 into D2, removing D1 when empty
  consolidate [--dry-run|--apply] [--project P] [--domain D] [--min-similarity F] [--max-lesson-runes N] [--stale-threshold N]
      detect near-duplicates, fragmented projects, oversized lessons, and stale records (defaults to --dry-run)
  graph [--format json|mermaid|dot] [--domain D] [--project P] [--include-superseded] [--max-nodes N]
      export the experience relationship graph as JSON, Mermaid, or Graphviz DOT
  sync --remote PATH [--direction both|pull|push] [--dry-run|--apply]
      synchronize local experience store with another store directory (defaults to --dry-run)
  distill-git [--rev HEAD] [--repo DIR] [--domain D] [--project P] [--save]
      distill a secret-scrubbed draft experience record from a git commit (optionally saving it)
  for-files [--files f1,f2] [--symbols s1,s2] [--domain D] [--project P] [--limit N] [--budget-chars N] [--spread-hops -1..2] [--compact] [file1 file2...]
      recall experience records anchored to specific relative file paths and/or code symbols
  drift [--repo DIR] [--domain D] [--project P]
      detect active experience records whose anchored files or symbols are missing in the repository
  auto-link [--dry-run|--apply] [--min-similarity F] [--max-links N] [--same-domain-only] [--domain D] [--project P]
      propose or add high-precision bidirectional related links between active records (defaults to --dry-run)
  upgrade [--dry-run|--apply] [--consolidate] [--min-similarity F] [--domain D] [--project P]
      non-destructively modernize legacy stores (strip BOMs, backfill valid_from & code anchors, auto-link; defaults to --dry-run)
  stats
      print JSON summary statistics for the experience store
  export [--domain D] [--format json|jsonl]
      export experience records as a JSON array or JSONL stream
  import --file PATH [--overwrite]
      bulk import records from a JSON array or JSONL file (exits 1 if any record is rejected)
`)
}

// nextFlagValue reads a value for either "--flag value" or "--flag=value".
func nextFlagValue(args []string, i int, name string) (string, int, bool, error) {
	a := args[i]
	if a == name {
		if i+1 >= len(args) {
			return "", i, true, fmt.Errorf("%s requires a value", name)
		}
		return args[i+1], i + 1, true, nil
	}
	prefix := name + "="
	if strings.HasPrefix(a, prefix) {
		return strings.TrimPrefix(a, prefix), i, true, nil
	}
	return "", i, false, nil
}

func cmdExpSearch(args []string) int {
	var (
		query               string
		hasQuery            bool
		domain              string
		project             string
		tag                 string
		minConfidence       string
		compact             bool
		includeScoreDetails bool
		includeSuperseded   bool
		asOf                string
		spreadHops          int
		budgetChars         int
		maxTokens           int
		limit               = expDefaultSearchLimit
		pos                 []string
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--json" {
			continue
		}
		if args[i] == "--compact" {
			compact = true
			continue
		}
		if args[i] == "--details" {
			includeScoreDetails = true
			continue
		}
		if args[i] == "--include-superseded" {
			includeSuperseded = true
			continue
		}
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--query"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			query, hasQuery, i = val, true, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--project"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			project, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--tag"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			tag, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--as-of"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			asOf, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--budget-chars"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 {
				fmt.Fprintf(os.Stderr, "error: --budget-chars must be a positive integer, got %q\n", val)
				return 1
			}
			budgetChars, i = n, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--max-tokens"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 {
				fmt.Fprintf(os.Stderr, "error: --max-tokens must be a positive integer, got %q\n", val)
				return 1
			}
			maxTokens, i = n, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--spread-hops"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < -1 || n > 2 {
				fmt.Fprintf(os.Stderr, "error: --spread-hops must be -1, 0, 1, or 2, got %q\n", val)
				return 1
			}
			spreadHops, i = n, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--min-confidence"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			lc := strings.ToLower(strings.TrimSpace(val))
			switch lc {
			case "high", "medium", "low":
				minConfidence = lc
			default:
				fmt.Fprintf(os.Stderr, "error: --min-confidence must be high, medium, or low, got %q\n", val)
				return 1
			}
			i = ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--limit"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 || n > expMaxSearchLimit {
				fmt.Fprintf(os.Stderr, "error: --limit must be an integer between 1 and %d, got %q\n", expMaxSearchLimit, val)
				return 1
			}
			limit, i = n, ni
			continue
		}
		if strings.HasPrefix(args[i], "-") && args[i] != "-" {
			fmt.Fprintf(os.Stderr, "error: unknown flag %q\n", args[i])
			return 1
		}
		pos = append(pos, args[i])
	}
	if len(pos) > 0 {
		if hasQuery {
			fmt.Fprintln(os.Stderr, "error: specify query via --query or positional argument, not both")
			return 1
		}
		query = strings.Join(pos, " ")
	}

	store := expStore()
	results, err := store.SearchWithOptions(exp.SearchOptions{
		Query:               query,
		Domain:              domain,
		Project:             project,
		Tag:                 tag,
		MinConfidence:       minConfidence,
		Limit:               limit,
		Compact:             compact,
		IncludeScoreDetails: includeScoreDetails,
		IncludeSuperseded:   includeSuperseded,
		AsOf:                asOf,
		SpreadHops:          spreadHops,
		BudgetChars:         budgetChars,
		MaxTokens:           maxTokens,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if results == nil {
		results = []exp.SearchResult{}
	}
	if compact {
		return printJSON(map[string]any{
			"store_root": store.Root,
			"compact":    true,
			"results":    exp.ToCompact(results),
		})
	}
	return printJSON(map[string]any{
		"store_root": store.Root,
		"results":    results,
	})
}

func cmdExpAdd(args []string) int {
	var (
		rec           exp.ExperienceRecord
		rawTags       string
		rawLinks      string
		rawFiles      string
		rawSymbols    string
		rawSupersedes string
		autoLink      bool
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--auto-link" {
			autoLink = true
			continue
		}
		flags := []struct {
			name string
			dst  *string
		}{
			{"--domain", &rec.Domain},
			{"--project", &rec.Project},
			{"--cue", &rec.Cue},
			{"--lesson", &rec.Lesson},
			{"--evidence", &rec.Evidence},
			{"--task", &rec.Task},
			{"--confidence", &rec.Confidence},
			{"--tags", &rawTags},
			{"--links", &rawLinks},
			{"--files", &rawFiles},
			{"--symbols", &rawSymbols},
			{"--supersedes", &rawSupersedes},
			{"--edits", &rec.Edits},
			{"--id", &rec.ID},
		}
		matched := false
		for _, f := range flags {
			if val, ni, ok, err := nextFlagValue(args, i, f.name); ok {
				if err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					return 1
				}
				*f.dst, i, matched = val, ni, true
				break
			}
		}
		if matched {
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	if rawTags != "" {
		for _, part := range strings.Split(rawTags, ",") {
			if tag := strings.TrimSpace(part); tag != "" {
				rec.Tags = append(rec.Tags, tag)
			}
		}
	}
	if rawLinks != "" {
		for _, part := range strings.Split(rawLinks, ",") {
			if link := strings.TrimSpace(part); link != "" {
				rec.Links = append(rec.Links, link)
			}
		}
	}
	if rawFiles != "" {
		for _, part := range strings.Split(rawFiles, ",") {
			if f := strings.TrimSpace(part); f != "" {
				rec.Files = append(rec.Files, f)
			}
		}
	}
	if rawSymbols != "" {
		for _, part := range strings.Split(rawSymbols, ",") {
			if sym := strings.TrimSpace(part); sym != "" {
				rec.Symbols = append(rec.Symbols, sym)
			}
		}
	}
	var supersedes []string
	if rawSupersedes != "" {
		for _, part := range strings.Split(rawSupersedes, ",") {
			if ref := strings.TrimSpace(part); ref != "" {
				supersedes = append(supersedes, ref)
			}
		}
	}

	res, err := expStore().AddWithOptions(rec, exp.AddRecordOptions{
		AutoLink:   autoLink,
		Supersedes: supersedes,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	out := map[string]any{}
	raw, err := json.Marshal(res.Record)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: encoding record: %v\n", err)
		return 1
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Fprintf(os.Stderr, "error: decoding record: %v\n", err)
		return 1
	}
	out["upserted"] = res.Upserted
	if len(res.Similar) > 0 {
		out["similar_hints"] = res.Similar
	}
	if len(res.Conflicts) > 0 {
		out["conflicts"] = res.Conflicts
	}
	return printJSON(out)
}

func cmdExpGet(args []string) int {
	var (
		id     string
		domain string
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--id"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			id, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	rec, found, err := expStore().Get(domain, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if !found {
		if strings.TrimSpace(domain) != "" {
			fmt.Fprintf(os.Stderr, "error: record %q not found in domain %q\n", strings.TrimSpace(id), strings.TrimSpace(domain))
		} else {
			fmt.Fprintf(os.Stderr, "error: record %q not found\n", strings.TrimSpace(id))
		}
		return 1
	}
	return printJSON(rec)
}

func cmdExpFeedback(args []string) int {
	var (
		id      string
		domain  string
		outcome string
		note    string
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		flags := []struct {
			name string
			dst  *string
		}{
			{"--id", &id},
			{"--domain", &domain},
			{"--outcome", &outcome},
			{"--note", &note},
		}
		matched := false
		for _, f := range flags {
			if val, ni, ok, err := nextFlagValue(args, i, f.name); ok {
				if err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					return 1
				}
				*f.dst, i, matched = val, ni, true
				break
			}
		}
		if matched {
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	rec, err := expStore().Feedback(domain, id, outcome, note)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(rec)
}

func cmdExpMerge(args []string) int {
	var (
		from string
		to   string
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--from"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			from, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--to"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			to, i = val, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	report, err := expStore().MergeDomain(from, to)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(report)
}

func cmdExpConsolidate(args []string) int {
	var (
		setDryRun      bool
		setApply       bool
		project        string
		domain         string
		minSimilarity  float64
		maxLessonRunes int
		staleThreshold int
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--dry-run" {
			setDryRun = true
			continue
		}
		if args[i] == "--apply" {
			setApply = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--project"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			project, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--min-similarity"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			f, convErr := strconv.ParseFloat(val, 64)
			if convErr != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > 1 {
				fmt.Fprintf(os.Stderr, "error: --min-similarity must be in (0, 1], got %q\n", val)
				return 1
			}
			minSimilarity, i = f, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--max-lesson-runes"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 100 {
				fmt.Fprintf(os.Stderr, "error: --max-lesson-runes must be an integer >= 100, got %q\n", val)
				return 1
			}
			maxLessonRunes, i = n, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--stale-threshold"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 {
				fmt.Fprintf(os.Stderr, "error: --stale-threshold must be an integer >= 1, got %q\n", val)
				return 1
			}
			staleThreshold, i = n, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	if setDryRun && setApply {
		fmt.Fprintln(os.Stderr, "error: specify --dry-run or --apply, not both")
		return 1
	}

	report, err := expStore().Consolidate(exp.ConsolidateOptions{
		DryRun:         !setApply,
		Project:        project,
		Domain:         domain,
		MinSimilarity:  minSimilarity,
		MaxLessonRunes: maxLessonRunes,
		StaleThreshold: staleThreshold,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(report)
}

func cmdExpGraph(args []string) int {
	var (
		format            = "json"
		domain            string
		project           string
		includeSuperseded bool
		maxNodes          = 200
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--include-superseded" {
			includeSuperseded = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--format"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			format, i = strings.ToLower(strings.TrimSpace(val)), ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--project"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			project, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--max-nodes"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 || n > 1000 {
				fmt.Fprintf(os.Stderr, "error: --max-nodes must be an integer between 1 and 1000, got %q\n", val)
				return 1
			}
			maxNodes, i = n, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	switch format {
	case "json", "mermaid", "dot":
	default:
		fmt.Fprintf(os.Stderr, "error: --format must be json, mermaid, or dot, got %q\n", format)
		return 1
	}

	g, err := expStore().BuildGraph(exp.GraphOptions{
		Domain:            domain,
		Project:           project,
		IncludeSuperseded: includeSuperseded,
		MaxNodes:          maxNodes,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	switch format {
	case "mermaid":
		fmt.Print(exp.FormatGraphMermaid(g))
		return 0
	case "dot":
		fmt.Print(exp.FormatGraphDOT(g))
		return 0
	default:
		return printJSON(g)
	}
}

func cmdExpSync(args []string) int {
	var (
		remote    string
		direction = "both"
		setDryRun bool
		setApply  bool
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--dry-run" {
			setDryRun = true
			continue
		}
		if args[i] == "--apply" {
			setApply = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--remote"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			remote, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--direction"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			direction, i = strings.ToLower(strings.TrimSpace(val)), ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	if setDryRun && setApply {
		fmt.Fprintln(os.Stderr, "error: specify --dry-run or --apply, not both")
		return 1
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		fmt.Fprintln(os.Stderr, "error: --remote is required")
		return 1
	}
	switch direction {
	case "both", "pull", "push":
	default:
		fmt.Fprintf(os.Stderr, "error: --direction must be both, pull, or push, got %q\n", direction)
		return 1
	}

	absRemote, err := filepath.Abs(remote)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	remoteStore := exp.NewStore(absRemote)
	report, err := exp.SyncStores(expStore(), remoteStore, exp.SyncOptions{
		DryRun:    !setApply,
		Direction: direction,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(report)
}

func cmdExpDistillGit(args []string) int {
	var (
		rev     = "HEAD"
		repoDir string
		domain  string
		project string
		save    bool
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--save" {
			save = true
			continue
		}
		flags := []struct {
			name string
			dst  *string
		}{
			{"--rev", &rev},
			{"--repo", &repoDir},
			{"--domain", &domain},
			{"--project", &project},
		}
		matched := false
		for _, f := range flags {
			if val, ni, ok, err := nextFlagValue(args, i, f.name); ok {
				if err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					return 1
				}
				*f.dst, i, matched = val, ni, true
				break
			}
		}
		if matched {
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}

	draft, err := exp.DistillGitCommit(exp.GitDistillOptions{
		RepoDir: repoDir,
		Rev:     rev,
		Domain:  domain,
		Project: project,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if !save {
		return printJSON(draft)
	}
	res, err := expStore().AddWithOptions(draft.Record, exp.AddRecordOptions{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(res)
}

func cmdExpForFiles(args []string) int {
	var (
		files             []string
		symbols           []string
		domain            string
		project           string
		limit             = expDefaultSearchLimit
		budgetChars       int
		spreadHops        int
		compact           bool
		includeSuperseded bool
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--json" {
			continue
		}
		if args[i] == "--compact" {
			compact = true
			continue
		}
		if args[i] == "--include-superseded" {
			includeSuperseded = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--files"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			for _, part := range strings.Split(val, ",") {
				if f := strings.TrimSpace(part); f != "" {
					files = append(files, f)
				}
			}
			i = ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--symbols"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			for _, part := range strings.Split(val, ",") {
				if sym := strings.TrimSpace(part); sym != "" {
					symbols = append(symbols, sym)
				}
			}
			i = ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--project"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			project, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--limit"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 || n > expMaxSearchLimit {
				fmt.Fprintf(os.Stderr, "error: --limit must be an integer between 1 and %d, got %q\n", expMaxSearchLimit, val)
				return 1
			}
			limit, i = n, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--budget-chars"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 {
				fmt.Fprintf(os.Stderr, "error: --budget-chars must be a positive integer, got %q\n", val)
				return 1
			}
			budgetChars, i = n, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--spread-hops"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < -1 || n > 2 {
				fmt.Fprintf(os.Stderr, "error: --spread-hops must be -1, 0, 1, or 2, got %q\n", val)
				return 1
			}
			spreadHops, i = n, ni
			continue
		}
		if strings.HasPrefix(args[i], "-") && args[i] != "-" {
			fmt.Fprintf(os.Stderr, "error: unknown flag %q\n", args[i])
			return 1
		}
		if f := strings.TrimSpace(args[i]); f != "" {
			files = append(files, f)
		}
	}
	if len(files) == 0 && len(symbols) == 0 {
		fmt.Fprintln(os.Stderr, "error: specify at least one file or symbol via --files, --symbols, or positional arguments")
		return 1
	}

	store := expStore()
	results, err := store.RecallForFiles(exp.FileRecallOptions{
		Files:             files,
		Symbols:           symbols,
		Domain:            domain,
		Project:           project,
		Limit:             limit,
		BudgetChars:       budgetChars,
		IncludeSuperseded: includeSuperseded,
		SpreadHops:        spreadHops,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if results == nil {
		results = []exp.SearchResult{}
	}
	if compact {
		return printJSON(map[string]any{
			"store_root": store.Root,
			"compact":    true,
			"results":    exp.ToCompact(results),
		})
	}
	return printJSON(map[string]any{
		"store_root": store.Root,
		"compact":    false,
		"results":    results,
	})
}

func cmdExpDrift(args []string) int {
	var (
		repoDir string
		domain  string
		project string
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		flags := []struct {
			name string
			dst  *string
		}{
			{"--repo", &repoDir},
			{"--domain", &domain},
			{"--project", &project},
		}
		matched := false
		for _, f := range flags {
			if val, ni, ok, err := nextFlagValue(args, i, f.name); ok {
				if err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					return 1
				}
				*f.dst, i, matched = val, ni, true
				break
			}
		}
		if matched {
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}

	var (
		absRepo string
		err     error
	)
	if strings.TrimSpace(repoDir) == "" {
		absRepo, err = defaultAuditPath()
	} else {
		absRepo, err = filepath.Abs(repoDir)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	report, err := expStore().DetectDrift(absRepo, exp.DriftOptions{
		Domain:  domain,
		Project: project,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(report)
}

func cmdExpAutoLink(args []string) int {
	var (
		setDryRun      bool
		setApply       bool
		minSimilarity  float64
		maxLinks       int
		sameDomainOnly bool
		domain         string
		project        string
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--dry-run" {
			setDryRun = true
			continue
		}
		if args[i] == "--apply" {
			setApply = true
			continue
		}
		if args[i] == "--same-domain-only" {
			sameDomainOnly = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--min-similarity"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			f, convErr := strconv.ParseFloat(val, 64)
			if convErr != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > 1 {
				fmt.Fprintf(os.Stderr, "error: --min-similarity must be in (0, 1], got %q\n", val)
				return 1
			}
			minSimilarity, i = f, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--max-links"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			n, convErr := strconv.Atoi(val)
			if convErr != nil || n < 1 || n > 20 {
				fmt.Fprintf(os.Stderr, "error: --max-links must be an integer between 1 and 20, got %q\n", val)
				return 1
			}
			maxLinks, i = n, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--project"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			project, i = val, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	if setDryRun && setApply {
		fmt.Fprintln(os.Stderr, "error: specify --dry-run or --apply, not both")
		return 1
	}

	report, err := expStore().AutoLink(exp.AutoLinkOptions{
		DryRun:            !setApply,
		Domain:            domain,
		Project:           project,
		MinSimilarity:     minSimilarity,
		MaxLinksPerRecord: maxLinks,
		SameDomainOnly:    sameDomainOnly,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(report)
}

func cmdExpUpgrade(args []string) int {
	var (
		setDryRun     bool
		setApply      bool
		consolidate   bool
		minSimilarity float64
		domain        string
		project       string
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--dry-run" {
			setDryRun = true
			continue
		}
		if args[i] == "--apply" {
			setApply = true
			continue
		}
		if args[i] == "--consolidate" {
			consolidate = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--min-similarity"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			f, convErr := strconv.ParseFloat(val, 64)
			if convErr != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > 1 {
				fmt.Fprintf(os.Stderr, "error: --min-similarity must be in (0, 1], got %q\n", val)
				return 1
			}
			minSimilarity, i = f, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--project"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			project, i = val, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	if setDryRun && setApply {
		fmt.Fprintln(os.Stderr, "error: specify --dry-run or --apply, not both")
		return 1
	}

	report, err := expStore().Upgrade(exp.UpgradeOptions{
		DryRun:                !setApply,
		IncludeConsolidate:    consolidate,
		AutoLinkMinSimilarity: minSimilarity,
		Domain:                domain,
		Project:               project,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(report)
}

func cmdExpImport(args []string) int {
	var (
		filePath  string
		overwrite bool
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--overwrite" {
			overwrite = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--file"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			filePath, i = val, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		fmt.Fprintln(os.Stderr, "error: --file is required")
		return 1
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: reading %s: %v\n", filePath, err)
		return 1
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	var records []exp.ExperienceRecord
	if len(trimmed) > 0 {
		if trimmed[0] == '[' {
			if err := json.Unmarshal(trimmed, &records); err != nil {
				fmt.Fprintf(os.Stderr, "error: parsing JSON array in %s: %v\n", filePath, err)
				return 1
			}
		} else {
			for idx, line := range strings.Split(string(trimmed), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var rec exp.ExperienceRecord
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					fmt.Fprintf(os.Stderr, "error: parsing JSONL line %d in %s: %v\n", idx+1, filePath, err)
					return 1
				}
				records = append(records, rec)
			}
		}
	}
	report, err := expStore().Import(records, overwrite)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if rc := printJSON(report); rc != 0 {
		return rc
	}
	if report.Rejected > 0 {
		return 1
	}
	return 0
}

func cmdExpList(args []string) int {
	var domain string
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}

	store := expStore()
	if strings.TrimSpace(domain) == "" {
		domains, err := store.ListDomains()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if domains == nil {
			domains = []exp.DomainSummary{}
		}
		return printJSON(map[string]any{
			"store_root": store.Root,
			"domains":    domains,
		})
	}
	records, err := store.ListDomain(domain)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if records == nil {
		records = []exp.ExperienceRecord{}
	}
	return printJSON(map[string]any{
		"store_root": store.Root,
		"domain":     domain,
		"records":    records,
	})
}

func cmdExpForget(args []string) int {
	var (
		domain string
		id     string
		all    bool
	)
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if args[i] == "--all" {
			all = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--id"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			id, i = val, ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}

	if all {
		if id != "" {
			fmt.Fprintln(os.Stderr, "error: specify --all or --id, not both")
			return 1
		}
		count, err := expStore().ForgetDomain(domain)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		return printJSON(map[string]any{
			"removed_count": count,
			"domain":        domain,
		})
	}

	removed, err := expStore().Forget(domain, id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(map[string]any{
		"removed": removed,
		"domain":  domain,
		"id":      id,
	})
}

func cmdExpStats(args []string) int {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			expUsage()
			return 0
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", a)
		return 1
	}
	stats, err := expStore().Stats()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return printJSON(stats)
}

func cmdExpExport(args []string) int {
	domain := ""
	format := "json"
	for i := 0; i < len(args); i++ {
		if args[i] == "--help" || args[i] == "-h" {
			expUsage()
			return 0
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			domain, i = val, ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--format"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			format, i = strings.ToLower(strings.TrimSpace(val)), ni
			continue
		}
		fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", args[i])
		return 1
	}
	if format != "json" && format != "jsonl" {
		fmt.Fprintf(os.Stderr, "error: --format must be json or jsonl, got %q\n", format)
		return 1
	}

	store := expStore()
	var records []exp.ExperienceRecord
	if strings.TrimSpace(domain) != "" {
		recs, err := store.ListDomain(domain)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		records = append(records, recs...)
	} else {
		domains, err := store.ListDomains()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		for _, d := range domains {
			recs, err := store.ListDomain(d.Domain)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			records = append(records, recs...)
		}
	}
	if records == nil {
		records = []exp.ExperienceRecord{}
	}
	if format == "jsonl" {
		for _, r := range records {
			b, err := json.Marshal(r)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: encoding JSONL: %v\n", err)
				return 1
			}
			fmt.Println(string(b))
		}
		return 0
	}
	return printJSON(records)
}

func cmdAudit(args []string) int {
	var (
		target string
		strict bool
		fix    bool
		format = "json"
		ides   []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--help" || a == "-h" {
			fmt.Fprintln(os.Stderr, "usage: harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json|text|sarif]")
			return 0
		}
		if a == "--strict" {
			strict = true
			continue
		}
		if a == "--fix" {
			fix = true
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--ide"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			for _, part := range strings.Split(val, ",") {
				if p := strings.TrimSpace(part); p != "" {
					ides = append(ides, p)
				}
			}
			i = ni
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--format"); ok {
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
				return 1
			}
			format, i = strings.ToLower(strings.TrimSpace(val)), ni
			continue
		}
		if strings.HasPrefix(a, "-") {
			fmt.Fprintf(os.Stderr, "error: unknown flag %q\n", a)
			return 1
		}
		if target != "" {
			fmt.Fprintln(os.Stderr, "error: expected at most one path argument")
			return 1
		}
		target = a
	}
	if format != "json" && format != "text" && format != "sarif" {
		fmt.Fprintf(os.Stderr, "error: --format must be json, text, or sarif, got %q\n", format)
		return 1
	}

	var (
		absPath string
		err     error
	)
	if target == "" {
		absPath, err = defaultAuditPath()
	} else {
		absPath, err = filepath.Abs(target)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	if fix {
		fixed, fixErr := tree.StripBOMs(absPath)
		if fixErr != nil {
			fmt.Fprintf(os.Stderr, "error: stripping BOMs: %v\n", fixErr)
			return 1
		}
		for _, p := range fixed {
			fmt.Fprintf(os.Stderr, "fixed BOM: %s\n", p)
		}
	}

	report := tree.AuditHarness(absPath, tree.AuditOptions{IDEs: ides})
	switch format {
	case "text":
		printAuditText(report)
	case "sarif":
		data, sarifErr := tree.FormatSARIF(report, version)
		if sarifErr != nil {
			fmt.Fprintf(os.Stderr, "error: encoding SARIF: %v\n", sarifErr)
			return 1
		}
		fmt.Print(string(data))
	default:
		if rc := printJSON(report); rc != 0 {
			return rc
		}
	}
	if !report.OK || (strict && len(report.Warnings) > 0) {
		return 1
	}
	return 0
}

func printAuditText(r tree.AuditReport) {
	status := "OK"
	if !r.OK {
		status = "FAIL"
	}
	meta := fmt.Sprintf("skills=%d rules=%d agents=%d mcp_servers=%d",
		r.Stats.SkillCount, r.Stats.RuleCount, r.Stats.AgentCount, r.Stats.MCPServerCount)
	if len(r.IDEs) > 0 {
		meta = "ides=" + strings.Join(r.IDEs, ",") + " " + meta
	}
	if r.EstimatedAlwaysOnTokens > 0 || r.Stats.AlwaysOnChars > 0 {
		meta += fmt.Sprintf(" est_tokens=%d", r.EstimatedAlwaysOnTokens)
	}
	fmt.Printf("%s  %s  (%s)\n", status, r.Path, meta)
	for _, e := range r.Errors {
		fmt.Printf("  ERROR: %s\n", e)
	}
	for _, w := range r.Warnings {
		fmt.Printf("  WARN:  %s\n", w)
	}
}
