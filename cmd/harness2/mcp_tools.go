package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/jobbench"
	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/lab"
	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/workbuddy"
	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/judge"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/preflight"
	"github.com/HongSon04/HarnessGo/v2/internal/report"
	"github.com/HongSon04/HarnessGo/v2/internal/schedule"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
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

// mcpFloatStrict reads a finite number argument strictly within [minVal, maxVal].
// Absent or nil values return def.
func mcpFloatStrict(args map[string]any, key string, def, minVal, maxVal float64) (float64, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return def, nil
	}
	var f float64
	switch v := raw.(type) {
	case float64:
		f = v
	case json.Number:
		parsed, err := v.Float64()
		if err != nil {
			return 0, fmt.Errorf("%s must be a number, got %s", key, v.String())
		}
		f = parsed
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	default:
		return 0, fmt.Errorf("%s must be a number, got %T (%v)", key, raw, raw)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%s must be a finite number, got %v", key, raw)
	}
	if f < minVal || f > maxVal {
		return 0, fmt.Errorf("%s must be between %v and %v, got %v", key, minVal, maxVal, f)
	}
	return f, nil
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

type mcpExtraEnv struct {
	profileName           string
	httpMode              bool
	readOnly              bool
	notifyToolsChange     func()
	notifyResourcesChange func()
	reportProgress        func(progress, total float64, message string)
	emitLog               func(level string, data any)
}

func (e mcpExtraEnv) progress(progress, total float64, message string) {
	if e.reportProgress != nil {
		e.reportProgress(progress, total, message)
	}
}

func (e mcpExtraEnv) log(level string, data any) {
	if e.emitLog != nil {
		e.emitLog(level, data)
	}
}

func notifyIfDomainsChanged(before []string, beforeOK bool, env mcpExtraEnv) {
	if !beforeOK || env.notifyResourcesChange == nil {
		return
	}
	after, afterOK := listDomainNames()
	if !afterOK || slices.Equal(before, after) {
		return
	}
	env.notifyResourcesChange()
}

type mcpExpAddOutput struct {
	exp.ExperienceRecord
	Upserted     bool               `json:"upserted"`
	SimilarHints []exp.SimilarHint  `json:"similar_hints,omitempty"`
	Conflicts    []exp.ConflictHint `json:"conflicts,omitempty"`
}

const (
	captureFailureDefaultBudget   = 4000
	captureFailureMinBudget       = 256
	captureFailureMaxBudget       = 200000
	captureFailureMaxCommandBytes = 4 * 1024
	captureFailureMaxErrorBytes   = 64 * 1024
	captureFailureMaxQueryLen     = 180
	captureFailureMaxCueRunes     = 160
	captureFailureRepeatScore     = 8.0
	captureFailureOverlapScore    = 3.0
)

var (
	failureSecretRes = []*regexp.Regexp{
		regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`),
		regexp.MustCompile(`sk-(?:proj|ant)-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`sk_live_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`),
		regexp.MustCompile(`gh[opurs]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		regexp.MustCompile(`ASIA[0-9A-Z]{16}`),
		regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
		regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
		regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`hf_[A-Za-z0-9]{20,}`),
	}
	failureURLUserinfoRe    = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
	failureBearerRe         = regexp.MustCompile(`(?i)(authorization[ \t]*[:=][ \t]*["']?(?:bearer|basic)[ \t]+)[^\s"',;}\]]+`)
	failureStandaloneAuthRe = regexp.MustCompile(`(?i)\b(bearer|basic)([ \t]+)[A-Za-z0-9._~+/-]{6,}=*`)
	failureKVSecretRe       = regexp.MustCompile(`(?i)["']?([a-z0-9_-]*(?:api[_-]?key|access[_-]?key|secret[_-]?key|private[_-]?key|client[_-]?secret|auth[_-]?token|access[_-]?token|refresh[_-]?token|password|passwd|token|secret))["']?[ \t]*[:=][ \t]*(?:"[^"\r\n]*"|'[^'\r\n]*'|[^"'\s,;}\]]{4,})`)
	failureWinTempRe    = regexp.MustCompile(`(?i)[a-z]:\\(?:users\\[^\\\s]+\\appdata\\local\\temp|windows\\temp)\\[^\s:"']+`)
	failureUnixTempRe   = regexp.MustCompile(`(?:/private)?(?:/tmp|/var/folders|/var/tmp)/[^\s:"']+`)
	failureFileLineRe   = regexp.MustCompile(`(\.(?:go|py|js|ts|tsx|jsx|rs|java|rb|c|cc|cpp|h|hpp|json|yaml|yml|toml|md)):\d+(?::\d+)?`)
	failureLineNumRe    = regexp.MustCompile(`(?i)\bline\s+\d+(?:,?\s*(?:col|column)\s+\d+)?`)
	failureHexAddrRe    = regexp.MustCompile(`\b0x[0-9a-fA-F]{6,}\b`)
	failureWSRe         = regexp.MustCompile(`[ \t]+`)
	failureTokenSplitRe = regexp.MustCompile(`[^A-Za-z0-9_./-]+`)
	failureCodeTokenRe  = regexp.MustCompile(`^(?:E[A-Z]{3,}|ORA-\d+|CS\d{4}|TS\d{4}|SQLSTATE|[A-Z]{2,5}[-_]\d+|HTTP\d{3}|4\d{2}|5\d{2})$`)

	failureSignalWords = map[string]bool{
		"panic": true, "fatal": true, "error": true, "exception": true, "traceback": true,
		"undefined": true, "cannot": true, "failed": true, "failure": true, "timeout": true,
		"timed": true, "denied": true, "deadlock": true, "nil": true, "pointer": true,
		"segmentation": true, "overflow": true, "bom": true, "permission": true,
		"refused": true, "mismatch": true, "invalid": true, "missing": true, "locked": true,
		"corrupted": true, "broken": true, "unmarshal": true, "syntax": true, "parse": true,
		"status": true, "exit": true, "reset": true, "eof": true, "conflict": true,
		"duplicate": true, "unauthorized": true, "forbidden": true, "notfound": true,
		"frontmatter": true, "utf8": true, "utf-8": true, "stdout": true, "stderr": true,
	}
	failureStopwords = map[string]bool{
		"the": true, "and": true, "for": true, "with": true, "from": true, "that": true,
		"this": true, "when": true, "into": true, "not": true, "are": true, "was": true,
		"were": true, "has": true, "have": true, "had": true, "can": true, "use": true,
		"using": true, "how": true, "why": true, "what": true, "where": true, "which": true,
		"but": true, "its": true, "our": true, "your": true, "their": true, "they": true,
		"them": true, "then": true, "than": true, "there": true, "here": true, "about": true,
		"also": true, "only": true, "just": true, "very": true, "some": true, "such": true,
		"more": true, "most": true, "other": true, "over": true, "under": true, "again": true,
		"run": true, "running": true, "line": true, "file": true, "tmp": true, "redacted": true,
		"at": true, "in": true, "on": true, "to": true, "of": true, "by": true, "as": true,
		"or": true, "it": true, "be": true, "an": true, "if": true, "no": true, "is": true,
	}
)

func truncateUTF8Bytes(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

func scrubFailureText(s string) string {
	out := s
	for _, re := range failureSecretRes {
		out = re.ReplaceAllString(out, "[REDACTED]")
	}
	out = failureURLUserinfoRe.ReplaceAllString(out, "://[REDACTED]@")
	out = failureBearerRe.ReplaceAllString(out, "${1}[REDACTED]")
	out = failureStandaloneAuthRe.ReplaceAllString(out, "${1}${2}[REDACTED]")
	out = failureKVSecretRe.ReplaceAllString(out, "${1}=[REDACTED]")
	out = failureWinTempRe.ReplaceAllString(out, "<tmp>")
	out = failureUnixTempRe.ReplaceAllString(out, "<tmp>")
	out = failureFileLineRe.ReplaceAllString(out, "$1")
	out = failureLineNumRe.ReplaceAllString(out, "")
	out = failureHexAddrRe.ReplaceAllString(out, "")
	return out
}

func collapseSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = failureWSRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func truncateFailureRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:maxRunes]))
}

func extractFailureTokens(scrubbedCmd, scrubbedErr string) ([]string, string) {
	combined := scrubbedCmd + "\n" + scrubbedErr
	type scoredTok struct {
		tok   string
		score int
		pos   int
	}
	seen := map[string]int{}
	var toks []scoredTok

	for pos, raw := range failureTokenSplitRe.Split(combined, -1) {
		tok := strings.Trim(raw, "-./_")
		if len(tok) < 2 {
			continue
		}
		lower := strings.ToLower(tok)
		if failureStopwords[lower] || lower == "tmp" || lower == "redacted" {
			continue
		}
		allDigits := true
		for i := 0; i < len(tok); i++ {
			if tok[i] < '0' || tok[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			continue
		}
		score := 1
		if failureCodeTokenRe.MatchString(tok) {
			score = 5
		} else if failureSignalWords[lower] {
			score = 4
		} else if strings.ContainsAny(tok, "_.") || (strings.ToLower(tok) != tok && strings.ToUpper(tok) != tok) {
			score = 3
		} else if len(tok) >= 5 {
			score = 2
		}
		if idx, exists := seen[lower]; exists {
			if score > toks[idx].score {
				toks[idx].score = score
			}
			continue
		}
		seen[lower] = len(toks)
		toks = append(toks, scoredTok{tok: lower, score: score, pos: pos})
	}

	slices.SortStableFunc(toks, func(a, b scoredTok) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return a.pos - b.pos
	})

	const maxTokens = 12
	var selected []string
	curLen := 0
	for _, t := range toks {
		if len(selected) >= maxTokens {
			break
		}
		add := len(t.tok)
		if len(selected) > 0 {
			add++
		}
		if curLen+add > captureFailureMaxQueryLen {
			continue
		}
		selected = append(selected, t.tok)
		curLen += add
	}
	query := strings.Join(selected, " ")
	if query == "" {
		for _, line := range strings.Split(scrubbedErr, "\n") {
			cl := collapseSingleLine(line)
			if cl != "" {
				query = truncateFailureRunes(cl, 120)
				break
			}
		}
	}
	return selected, query
}

func buildSuggestedCue(scrubbedCmd, scrubbedErr string) string {
	cmdLine := collapseSingleLine(scrubbedCmd)
	errLine := ""
	for _, line := range strings.Split(scrubbedErr, "\n") {
		cl := collapseSingleLine(line)
		if cl == "" {
			continue
		}
		lower := strings.ToLower(cl)
		if errLine == "" {
			errLine = cl
		}
		if strings.Contains(lower, "error") || strings.Contains(lower, "panic") ||
			strings.Contains(lower, "fatal") || strings.Contains(lower, "failed") ||
			strings.Contains(lower, "exception") {
			errLine = cl
			break
		}
	}
	var cue string
	switch {
	case cmdLine != "" && errLine != "":
		cue = cmdLine + ": " + errLine
	case errLine != "":
		cue = errLine
	default:
		cue = cmdLine
	}
	cue = strings.ReplaceAll(cue, "<tmp>", "tmp")
	return truncateFailureRunes(collapseSingleLine(cue), captureFailureMaxCueRunes)
}

func countQueryOverlap(queryTokens []string, rec exp.ExperienceRecord) int {
	if len(queryTokens) == 0 {
		return 0
	}
	hay := strings.ToLower(rec.Cue + " " + rec.Lesson + " " + strings.Join(rec.Tags, " "))
	hits := 0
	for _, tok := range queryTokens {
		if len(tok) >= 3 && strings.Contains(hay, tok) {
			hits++
		}
	}
	return hits
}

func isExtraTool(name string) bool {
	switch name {
	case "harness2_check",
		"harness2_run",
		"harness2_judge",
		"harness2_report",
		"harness2_plugin_list",
		"harness2_plugin_call",
		"harness2_plugin_doctor",
		"harness2_plugin_reload",
		"harness2_exp_search",
		"harness2_exp_for_files",
		"harness2_exp_get",
		"harness2_exp_add",
		"harness2_exp_list",
		"harness2_exp_stats",
		"harness2_exp_feedback",
		"harness2_exp_merge",
		"harness2_exp_consolidate",
		"harness2_exp_auto_link",
		"harness2_exp_upgrade",
		"harness2_exp_graph",
		"harness2_exp_distill_git",
		"harness2_exp_capture_failure",
		"harness2_exp_forget",
		"harness2_audit_harness":
		return true
	}
	return false
}

// mcpCallExtra handles the operator tools beyond the demo surface.
func mcpCallExtra(ctx context.Context, reg *plugin.Registry, env mcpExtraEnv, name string, args map[string]any) (string, bool, error) {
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
		env.progress(0, 3, "scheduling task stream")
		byDomain, err := schedule.TaskStream(adapter, split, nil, nil, nil, maxTasks)
		if err != nil {
			return "", true, err
		}
		if dryRun {
			env.progress(3, 3, "dry run complete")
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
		env.progress(1, 3, "running adaptation sweep")
		env.log("info", fmt.Sprintf("starting sweep %s", ns))
		rep, err := schedule.RunSweep(k, adapter, prop, runsRoot, libRoot, split, modes, nil, "", 1, nil, nil, "finals", maxTasks, nil)
		if err != nil {
			return "", true, err
		}
		env.progress(3, 3, "adaptation sweep complete")
		env.log("info", fmt.Sprintf("completed sweep %s", ns))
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
		env.progress(0, 2, "collecting selections")
		sels := collectSelections(nsDir, modes)
		if len(sels) == 0 {
			return "", true, fmt.Errorf("no selections under %s", nsDir)
		}
		env.progress(1, 2, fmt.Sprintf("judging %d selection(s)", len(sels)))
		env.log("info", fmt.Sprintf("judging %d selection(s) in %s", len(sels), nsDir))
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
		env.progress(2, 2, "judging complete")
		env.log("info", fmt.Sprintf("judging complete: %d graded, %d ungraded", graded, len(merged)-graded))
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
		manifests := redactPluginManifests(reg.List())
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
		timeoutMS, err := mcpIntStrict(args, "timeout_ms", 0, 100, 300000)
		if err != nil {
			return "", true, err
		}
		var text string
		if timeoutMS > 0 {
			text, err = reg.CallToolWithTimeout(ctx, pluginName, toolName, callArgs, time.Duration(timeoutMS)*time.Millisecond)
		} else {
			text, err = reg.CallToolWithTimeout(ctx, pluginName, toolName, callArgs, plugin.MCPRequestTimeout)
		}
		if err != nil {
			return "", true, err
		}
		return text, true, nil

	case "harness2_plugin_doctor":
		prof, err := plugin.LoadProfile(env.profileName)
		if err != nil {
			return "", true, err
		}
		entries, docErr := plugin.DoctorProfile(prof)
		if entries == nil {
			entries = []plugin.DoctorEntry{}
		}
		allOK := docErr == nil
		for _, e := range entries {
			if !e.OK {
				allOK = false
				break
			}
		}
		out := map[string]any{
			"profile": prof.Name,
			"ok":      allOK,
			"entries": entries,
		}
		if reg != nil {
			out["health"] = reg.Health()
		}
		if docErr != nil {
			out["error"] = docErr.Error()
		}
		return marshalMCPJSON(out)

	case "harness2_plugin_reload":
		if reg == nil {
			return "", true, fmt.Errorf("plugin registry unavailable")
		}
		prof, err := plugin.LoadProfile(env.profileName)
		if err != nil {
			return "", true, err
		}
		res, err := reg.ReloadProfile(prof)
		if err != nil {
			return "", true, err
		}
		if res.Added == nil {
			res.Added = []string{}
		}
		if res.Removed == nil {
			res.Removed = []string{}
		}
		if res.Kept == nil {
			res.Kept = []string{}
		}
		if (len(res.Added) > 0 || len(res.Removed) > 0) && env.notifyToolsChange != nil {
			env.notifyToolsChange()
		}
		env.log("info", fmt.Sprintf("plugin reload: added=%d removed=%d kept=%d", len(res.Added), len(res.Removed), len(res.Kept)))
		return marshalMCPJSON(res)

	case "harness2_exp_search":
		query, err := mcpStr(args, "query", "")
		if err != nil {
			return "", true, err
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		tag, err := mcpStr(args, "tag", "")
		if err != nil {
			return "", true, err
		}
		minConfidence, err := mcpStr(args, "min_confidence", "")
		if err != nil {
			return "", true, err
		}
		limit, err := mcpIntStrict(args, "limit", expDefaultSearchLimit, 1, expMaxSearchLimit)
		if err != nil {
			return "", true, err
		}
		compact, err := mcpBool(args, "compact")
		if err != nil {
			return "", true, err
		}
		includeScoreDetails, err := mcpBool(args, "include_score_details")
		if err != nil {
			return "", true, err
		}
		budgetChars, err := mcpIntStrict(args, "budget_chars", 0, 1, 200000)
		if err != nil {
			return "", true, err
		}
		maxTokens, err := mcpIntStrict(args, "max_tokens", 0, 1, 50000)
		if err != nil {
			return "", true, err
		}
		includeSuperseded, err := mcpBool(args, "include_superseded")
		if err != nil {
			return "", true, err
		}
		asOf, err := mcpStr(args, "as_of", "")
		if err != nil {
			return "", true, err
		}
		spreadHops, err := mcpIntStrict(args, "spread_hops", 0, -1, 2)
		if err != nil {
			return "", true, err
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
			SkipVectorWrite:     env.readOnly,
		})
		if err != nil {
			return "", true, err
		}
		if compact {
			return marshalMCPJSON(map[string]any{
				"store_root": store.Root,
				"compact":    true,
				"results":    exp.ToCompact(results),
			})
		}
		if results == nil {
			results = []exp.SearchResult{}
		}
		return marshalMCPJSON(map[string]any{
			"store_root": store.Root,
			"results":    results,
		})

	case "harness2_exp_for_files":
		files, err := mcpStringSlice(args, "files")
		if err != nil {
			return "", true, err
		}
		symbols, err := mcpStringSlice(args, "symbols")
		if err != nil {
			return "", true, err
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		limit, err := mcpIntStrict(args, "limit", expDefaultSearchLimit, 1, expMaxSearchLimit)
		if err != nil {
			return "", true, err
		}
		budgetChars, err := mcpIntStrict(args, "budget_chars", 0, 1, 200000)
		if err != nil {
			return "", true, err
		}
		spreadHops, err := mcpIntStrict(args, "spread_hops", 0, -1, 2)
		if err != nil {
			return "", true, err
		}
		compact, err := mcpBool(args, "compact")
		if err != nil {
			return "", true, err
		}
		store := expStore()
		results, err := store.RecallForFiles(exp.FileRecallOptions{
			Files:       files,
			Symbols:     symbols,
			Domain:      domain,
			Project:     project,
			Limit:       limit,
			BudgetChars: budgetChars,
			SpreadHops:  spreadHops,
		})
		if err != nil {
			return "", true, err
		}
		if compact {
			return marshalMCPJSON(map[string]any{
				"store_root": store.Root,
				"compact":    true,
				"results":    exp.ToCompact(results),
			})
		}
		if results == nil {
			results = []exp.SearchResult{}
		}
		return marshalMCPJSON(map[string]any{
			"store_root": store.Root,
			"compact":    false,
			"results":    results,
		})

	case "harness2_exp_get":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		id, err := mcpStr(args, "id", "")
		if err != nil {
			return "", true, err
		}
		rec, found, err := expStore().Get(domain, id)
		if err != nil {
			return "", true, err
		}
		if !found {
			if strings.TrimSpace(domain) != "" {
				return "", true, fmt.Errorf("experience record %q not found in domain %q", id, domain)
			}
			return "", true, fmt.Errorf("experience record %q not found", id)
		}
		return marshalMCPJSON(rec)

	case "harness2_exp_add":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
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
		links, err := mcpStringSlice(args, "links")
		if err != nil {
			return "", true, err
		}
		files, err := mcpStringSlice(args, "files")
		if err != nil {
			return "", true, err
		}
		symbols, err := mcpStringSlice(args, "symbols")
		if err != nil {
			return "", true, err
		}
		supersedes, err := mcpStringSlice(args, "supersedes")
		if err != nil {
			return "", true, err
		}
		autoLink, err := mcpBool(args, "auto_link")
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
		beforeDomains, beforeOK := listDomainNames()
		res, err := expStore().AddWithOptions(exp.ExperienceRecord{
			ID:         id,
			Domain:     domain,
			Project:    project,
			Task:       task,
			Cue:        cue,
			Lesson:     lesson,
			Evidence:   evidence,
			Confidence: confidence,
			Tags:       tags,
			Links:      links,
			Files:      files,
			Symbols:    symbols,
			Edits:      edits,
		}, exp.AddRecordOptions{
			AutoLink:   autoLink,
			Supersedes: supersedes,
		})
		if err != nil {
			return "", true, err
		}
		notifyIfDomainsChanged(beforeDomains, beforeOK, env)
		return marshalMCPJSON(mcpExpAddOutput{
			ExperienceRecord: res.Record,
			Upserted:         res.Upserted,
			SimilarHints:     res.Similar,
			Conflicts:        res.Conflicts,
		})

	case "harness2_exp_list":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		store := expStore()
		filterProject := strings.TrimSpace(project)
		if strings.TrimSpace(domain) == "" {
			domains, err := store.ListDomains()
			if err != nil {
				return "", true, err
			}
			if filterProject == "" {
				if domains == nil {
					domains = []exp.DomainSummary{}
				}
				return marshalMCPJSON(map[string]any{
					"store_root": store.Root,
					"domains":    domains,
				})
			}
			filtered := []exp.ExperienceRecord{}
			for _, d := range domains {
				recs, err := store.ListDomain(d.Domain)
				if err != nil {
					return "", true, err
				}
				for _, r := range recs {
					if strings.EqualFold(strings.TrimSpace(r.Project), filterProject) {
						filtered = append(filtered, r)
					}
				}
			}
			return marshalMCPJSON(map[string]any{
				"store_root": store.Root,
				"project":    filterProject,
				"records":    filtered,
			})
		}
		records, err := store.ListDomain(domain)
		if err != nil {
			return "", true, err
		}
		if filterProject != "" {
			filtered := make([]exp.ExperienceRecord, 0, len(records))
			for _, r := range records {
				if strings.EqualFold(strings.TrimSpace(r.Project), filterProject) {
					filtered = append(filtered, r)
				}
			}
			return marshalMCPJSON(map[string]any{
				"store_root": store.Root,
				"domain":     domain,
				"project":    filterProject,
				"records":    filtered,
			})
		}
		if records == nil {
			records = []exp.ExperienceRecord{}
		}
		return marshalMCPJSON(map[string]any{
			"store_root": store.Root,
			"domain":     domain,
			"records":    records,
		})

	case "harness2_exp_stats":
		stats, err := expStore().Stats()
		if err != nil {
			return "", true, err
		}
		if stats.ByConfidence == nil {
			stats.ByConfidence = map[string]int{}
		}
		if stats.Domains == nil {
			stats.Domains = []exp.DomainSummary{}
		}
		return marshalMCPJSON(stats)

	case "harness2_exp_feedback":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		id, err := mcpStr(args, "id", "")
		if err != nil {
			return "", true, err
		}
		outcome, err := mcpStr(args, "outcome", "")
		if err != nil {
			return "", true, err
		}
		note, err := mcpStr(args, "note", "")
		if err != nil {
			return "", true, err
		}
		rec, err := expStore().Feedback(domain, id, outcome, note)
		if err != nil {
			return "", true, err
		}
		return marshalMCPJSON(rec)

	case "harness2_exp_merge":
		fromDomain, err := mcpStr(args, "from_domain", "")
		if err != nil {
			return "", true, err
		}
		toDomain, err := mcpStr(args, "to_domain", "")
		if err != nil {
			return "", true, err
		}
		beforeDomains, beforeOK := listDomainNames()
		rep, err := expStore().MergeDomain(fromDomain, toDomain)
		if err != nil {
			return "", true, err
		}
		notifyIfDomainsChanged(beforeDomains, beforeOK, env)
		return marshalMCPJSON(rep)

	case "harness2_exp_consolidate":
		apply, err := mcpBool(args, "apply")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		minSimilarity, err := mcpFloatStrict(args, "min_similarity", 0, 0.1, 1.0)
		if err != nil {
			return "", true, err
		}
		maxLessonRunes, err := mcpIntStrict(args, "max_lesson_runes", 0, 100, 8192)
		if err != nil {
			return "", true, err
		}
		staleThreshold, err := mcpIntStrict(args, "stale_threshold", 0, 1, 100)
		if err != nil {
			return "", true, err
		}
		var (
			beforeDomains []string
			beforeOK      bool
		)
		if apply {
			beforeDomains, beforeOK = listDomainNames()
		}
		env.progress(0, 2, "scanning experience store")
		env.log("info", fmt.Sprintf("consolidate start (apply=%v, domain=%q)", apply, domain))
		env.progress(1, 2, "analyzing duplicate and stale records")
		rep, err := expStore().Consolidate(exp.ConsolidateOptions{
			DryRun:         !apply,
			Project:        project,
			Domain:         domain,
			MinSimilarity:  minSimilarity,
			MaxLessonRunes: maxLessonRunes,
			StaleThreshold: staleThreshold,
		})
		if err != nil {
			return "", true, err
		}
		if apply {
			notifyIfDomainsChanged(beforeDomains, beforeOK, env)
		}
		env.progress(2, 2, "consolidation complete")
		env.log("info", fmt.Sprintf("consolidate complete: scanned=%d merged=%d archived=%d", rep.ScannedRecords, rep.MergedCount, rep.ArchivedCount))
		return marshalMCPJSON(rep)

	case "harness2_exp_auto_link":
		apply, err := mcpBool(args, "apply")
		if err != nil {
			return "", true, err
		}
		minSimilarity, err := mcpFloatStrict(args, "min_similarity", 0, 0.05, 1.0)
		if err != nil {
			return "", true, err
		}
		maxLinksPerRecord, err := mcpIntStrict(args, "max_links_per_record", 0, 1, 20)
		if err != nil {
			return "", true, err
		}
		sameDomainOnly, err := mcpBool(args, "same_domain_only")
		if err != nil {
			return "", true, err
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		env.progress(0, 2, "scanning experience store for link candidates")
		env.log("info", fmt.Sprintf("auto_link start (apply=%v, domain=%q)", apply, domain))
		env.progress(1, 2, "evaluating similarity edges")
		rep, err := expStore().AutoLink(exp.AutoLinkOptions{
			DryRun:            !apply,
			Domain:            domain,
			Project:           project,
			MinSimilarity:     minSimilarity,
			MaxLinksPerRecord: maxLinksPerRecord,
			SameDomainOnly:    sameDomainOnly,
		})
		if err != nil {
			return "", true, err
		}
		if apply && rep.EdgesAdded > 0 && env.notifyResourcesChange != nil {
			env.notifyResourcesChange()
		}
		env.progress(2, 2, "auto-link complete")
		env.log("info", fmt.Sprintf("auto_link complete: scanned=%d updated=%d edges=%d", rep.ScannedRecords, rep.RecordsUpdated, rep.EdgesAdded))
		return marshalMCPJSON(rep)

	case "harness2_exp_upgrade":
		apply, err := mcpBool(args, "apply")
		if err != nil {
			return "", true, err
		}
		includeConsolidate, err := mcpBool(args, "include_consolidate")
		if err != nil {
			return "", true, err
		}
		minSimilarity, err := mcpFloatStrict(args, "min_similarity", 0, 0.05, 1.0)
		if err != nil {
			return "", true, err
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		env.progress(0, 2, "scanning experience store for upgrade")
		env.log("info", fmt.Sprintf("upgrade start (apply=%v, consolidate=%v, domain=%q)", apply, includeConsolidate, domain))
		env.progress(1, 2, "backfilling anchors, timestamps, and links")
		rep, err := expStore().Upgrade(exp.UpgradeOptions{
			DryRun:                !apply,
			IncludeConsolidate:    includeConsolidate,
			AutoLinkMinSimilarity: minSimilarity,
			Domain:                domain,
			Project:               project,
		})
		if err != nil {
			return "", true, err
		}
		if apply && (rep.DomainsRewritten > 0 || rep.LinksAdded > 0) && env.notifyResourcesChange != nil {
			env.notifyResourcesChange()
		}
		env.progress(2, 2, "upgrade complete")
		env.log("info", fmt.Sprintf("upgrade complete: scanned=%d anchors=%d links=%d domains=%d", rep.ScannedRecords, rep.AnchorsBackfilled, rep.LinksAdded, rep.DomainsRewritten))
		return marshalMCPJSON(rep)

	case "harness2_exp_graph":
		format, err := mcpStr(args, "format", "json")
		if err != nil {
			return "", true, err
		}
		format = strings.ToLower(strings.TrimSpace(format))
		switch format {
		case "json", "mermaid", "dot":
		default:
			return "", true, fmt.Errorf("format must be json, mermaid, or dot, got %q", format)
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		includeSuperseded, err := mcpBool(args, "include_superseded")
		if err != nil {
			return "", true, err
		}
		maxNodes, err := mcpIntStrict(args, "max_nodes", 200, 1, 1000)
		if err != nil {
			return "", true, err
		}
		g, err := expStore().BuildGraph(exp.GraphOptions{
			Domain:            domain,
			Project:           project,
			IncludeSuperseded: includeSuperseded,
			MaxNodes:          maxNodes,
		})
		if err != nil {
			return "", true, err
		}
		switch format {
		case "mermaid":
			return marshalMCPJSON(map[string]any{
				"format":  "mermaid",
				"nodes":   len(g.Nodes),
				"edges":   len(g.Edges),
				"diagram": exp.FormatGraphMermaid(g),
			})
		case "dot":
			return marshalMCPJSON(map[string]any{
				"format":  "dot",
				"nodes":   len(g.Nodes),
				"edges":   len(g.Edges),
				"diagram": exp.FormatGraphDOT(g),
			})
		default:
			return marshalMCPJSON(g)
		}

	case "harness2_exp_distill_git":
		rev, err := mcpStr(args, "rev", "HEAD")
		if err != nil {
			return "", true, err
		}
		repoDir, err := mcpStr(args, "repo_dir", "")
		if err != nil {
			return "", true, err
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		var absRepo string
		if strings.TrimSpace(repoDir) == "" {
			absRepo, err = defaultAuditPath()
		} else {
			absRepo, err = resolveAuditPath(repoDir)
		}
		if err != nil {
			return "", true, err
		}
		draft, err := exp.DistillGitCommit(exp.GitDistillOptions{
			RepoDir: absRepo,
			Rev:     rev,
			Domain:  domain,
			Project: project,
		})
		if err != nil {
			return "", true, err
		}
		return marshalMCPJSON(draft)

	case "harness2_exp_capture_failure":
		command, err := mcpStr(args, "command", "")
		if err != nil {
			return "", true, err
		}
		errorOutput, err := mcpStr(args, "error_output", "")
		if err != nil {
			return "", true, err
		}
		if strings.TrimSpace(errorOutput) == "" {
			return "", true, fmt.Errorf("error_output is required")
		}
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		project, err := mcpStr(args, "project", "")
		if err != nil {
			return "", true, err
		}
		budgetChars, err := mcpIntStrict(args, "budget_chars", captureFailureDefaultBudget, captureFailureMinBudget, captureFailureMaxBudget)
		if err != nil {
			return "", true, err
		}
		origCmdLen := len(command)
		origErrLen := len(errorOutput)
		command, cmdTrunc := truncateUTF8Bytes(command, captureFailureMaxCommandBytes)
		errorOutput, errTrunc := truncateUTF8Bytes(errorOutput, captureFailureMaxErrorBytes)
		truncated := cmdTrunc || errTrunc

		scrubbedCmd := scrubFailureText(command)
		scrubbedErr := scrubFailureText(errorOutput)
		queryTokens, extractedQuery := extractFailureTokens(scrubbedCmd, scrubbedErr)
		suggestedCue := buildSuggestedCue(scrubbedCmd, scrubbedErr)

		results, err := expStore().SearchWithOptions(exp.SearchOptions{
			Query:       extractedQuery,
			Domain:      domain,
			Project:     project,
			Compact:     true,
			BudgetChars:     budgetChars,
			Limit:           5,
			SkipVectorWrite: env.readOnly,
		})
		if err != nil {
			return "", true, err
		}
		compact := exp.ToCompact(results)
		if compact == nil {
			compact = []exp.CompactSearchResult{}
		}
		isRepeat := false
		if len(results) > 0 {
			top := results[0]
			if top.Score >= captureFailureRepeatScore {
				isRepeat = true
			} else if top.Score >= captureFailureOverlapScore && countQueryOverlap(queryTokens, top.Record) >= 2 {
				isRepeat = true
			}
		}
		var distillHint string
		if isRepeat {
			top := results[0].Record
			distillHint = fmt.Sprintf(
				"Repeat failure matches %s/%s (%q). Call harness2_exp_get(domain=%q, id=%q) to inspect full evidence before retrying, and record harness2_exp_feedback when resolved.",
				top.Domain, top.ID, top.Cue, top.Domain, top.ID,
			)
		} else {
			distillHint = fmt.Sprintf(
				"No high-confidence repeat failure matched. After verifying the root cause and fix, persist it via harness2_exp_add with cue=%q (never include secrets).",
				suggestedCue,
			)
		}
		if truncated {
			distillHint += fmt.Sprintf(" Note: input truncated to %d KiB command / %d KiB error_output before analysis.", captureFailureMaxCommandBytes/1024, captureFailureMaxErrorBytes/1024)
		}
		env.log("info", fmt.Sprintf("capture_failure: cmd_bytes=%d err_bytes=%d domain=%q matches=%d repeat=%v truncated=%v", origCmdLen, origErrLen, domain, len(compact), isRepeat, truncated))
		out := map[string]any{
			"extracted_query":   extractedQuery,
			"matched_lessons":   compact,
			"is_repeat_failure": isRepeat,
			"suggested_cue":     suggestedCue,
			"distill_hint":      distillHint,
		}
		if truncated {
			out["truncated"] = true
		}
		return marshalMCPJSON(out)

	case "harness2_exp_forget":
		domain, err := mcpStr(args, "domain", "")
		if err != nil {
			return "", true, err
		}
		id, err := mcpStr(args, "id", "")
		if err != nil {
			return "", true, err
		}
		beforeDomains, beforeOK := listDomainNames()
		removed, err := expStore().Forget(domain, id)
		if err != nil {
			return "", true, err
		}
		notifyIfDomainsChanged(beforeDomains, beforeOK, env)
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
		ideRaw, err := mcpStr(args, "ide", "auto")
		if err != nil {
			return "", true, err
		}
		format, err := mcpStr(args, "format", "json")
		if err != nil {
			return "", true, err
		}
		format = strings.ToLower(strings.TrimSpace(format))
		if format != "json" && format != "sarif" {
			return "", true, fmt.Errorf("format must be json or sarif, got %q", format)
		}
		var ides []string
		for _, part := range strings.Split(ideRaw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				ides = append(ides, p)
			}
		}
		var absPath string
		if strings.TrimSpace(path) == "" {
			absPath, err = defaultAuditPath()
		} else if env.httpMode {
			absPath, err = resolveAuditPath(path)
		} else {
			absPath, err = filepath.Abs(path)
		}
		if err != nil {
			return "", true, err
		}
		rep := tree.AuditHarness(absPath, tree.AuditOptions{IDEs: ides})
		if format == "sarif" {
			sarifBytes, err := tree.FormatSARIF(rep, version)
			if err != nil {
				return "", true, err
			}
			return string(sarifBytes), true, nil
		}
		return marshalMCPJSON(rep)
	}
	return "", false, nil
}

// mcpToolsExtra lists the operator tools.
func mcpToolsExtra() []map[string]any {
	return []map[string]any{
		{
			"name":        "harness2_check",
			"description": "Check one installed benchmark (jb, lab, wb) before running adaptation and judging.",
			"annotations": toolAnnotations("Check Benchmark", true, false, true, false),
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
			"annotations": toolAnnotations("Run Adaptation Sweep", false, false, false, true),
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
			"annotations": toolAnnotations("Judge Benchmark Runs", false, false, false, true),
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
			"annotations": toolAnnotations("Render Score Report", true, false, true, false),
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
			"annotations": toolAnnotations("List Plugins", true, false, true, false),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "harness2_plugin_call",
			"description": "Call a tool on a loaded external MCP plugin.",
			"annotations": toolAnnotations("Call Plugin Tool", false, true, false, true),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"plugin":     map[string]any{"type": "string", "description": "external plugin name"},
					"tool":       map[string]any{"type": "string", "description": "tool name exposed by the plugin"},
					"arguments":  map[string]any{"type": "object", "description": "optional tool arguments"},
					"timeout_ms": map[string]any{"type": "integer", "minimum": 100, "maximum": 300000, "description": "optional call timeout in milliseconds (100..300000)"},
				},
				"required": []string{"plugin", "tool"},
			},
		},
		{
			"name":        "harness2_plugin_doctor",
			"description": "Inspect the active profile's plugin manifests and verify entry resolution without spawning subprocesses.",
			"annotations": toolAnnotations("Doctor Plugins", true, false, true, false),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"profile": map[string]any{"type": "string"},
					"ok":      map[string]any{"type": "boolean"},
					"entries": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"name":   map[string]any{"type": "string"},
								"kind":   map[string]any{"type": "string"},
								"dir":    map[string]any{"type": "string"},
								"entry":  map[string]any{"type": "string"},
								"ok":     map[string]any{"type": "boolean"},
								"issues": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							},
						},
					},
					"health": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"name":         map[string]any{"type": "string"},
								"external":     map[string]any{"type": "boolean"},
								"running":      map[string]any{"type": "boolean"},
								"alive":        map[string]any{"type": "boolean"},
								"restarts":     map[string]any{"type": "integer"},
								"fail_count":   map[string]any{"type": "integer"},
								"cached_tools": map[string]any{"type": "integer"},
								"last_error":   map[string]any{"type": "string"},
							},
						},
					},
					"error": map[string]any{"type": "string"},
				},
				"required": []string{"profile", "ok", "entries"},
			},
		},
		{
			"name":        "harness2_plugin_reload",
			"description": "Hot-reload external plugins for the active profile from disk and emit notifications/tools/list_changed when the tool set changes.",
			"annotations": toolAnnotations("Reload Plugins", false, false, true, false),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"added":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"removed": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"kept":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"errors":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"added", "removed", "kept"},
			},
		},
		{
			"name":        "harness2_exp_search",
			"description": "Search the cross-session Experience Library using hybrid BM25F + Trigram RRF + ACT-R ranking, with optional project/tag/confidence filters and compact output.",
			"annotations": toolAnnotations("Search Experience Library", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":                 map[string]any{"type": "string", "description": "search query (empty returns newest records)"},
					"domain":                map[string]any{"type": "string", "description": "optional domain filter"},
					"project":               map[string]any{"type": "string", "description": "optional project filter (case-insensitive)"},
					"tag":                   map[string]any{"type": "string", "description": "optional tag filter (case-insensitive)"},
					"min_confidence":        map[string]any{"type": "string", "enum": []string{"high", "medium", "low"}, "description": "optional minimum confidence filter"},
					"limit":                 map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "max results to return (default 10)"},
					"compact":               map[string]any{"type": "boolean", "description": "return token-efficient compact projections"},
					"include_score_details": map[string]any{"type": "boolean", "description": "include component BM25F/trigram/RRF/ACT-R score breakdowns"},
					"budget_chars":          map[string]any{"type": "integer", "minimum": 1, "maximum": 200000, "description": "optional hard character budget for serialized results"},
					"max_tokens":            map[string]any{"type": "integer", "minimum": 1, "maximum": 50000, "description": "optional approximate token budget (~4 chars/token) when budget_chars is unset"},
					"include_superseded":    map[string]any{"type": "boolean", "description": "include superseded records (with score penalty)"},
					"as_of":                 map[string]any{"type": "string", "description": "optional RFC3339 timestamp for bi-temporal visibility"},
					"spread_hops":           map[string]any{"type": "integer", "minimum": -1, "maximum": 2, "description": "causal link spreading activation hops (-1 disables, 0 defaults to 1, 1 or 2)"},
				},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"store_root": map[string]any{"type": "string"},
					"compact":    map[string]any{"type": "boolean"},
					"results": map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "object", "additionalProperties": true},
					},
				},
				"required": []string{"store_root", "results"},
			},
		},
		{
			"name":        "harness2_exp_for_files",
			"description": "Recall Experience Library records anchored to specific relative source file paths and/or code symbols, with optional 1-hop spreading activation and budget packing.",
			"annotations": toolAnnotations("Recall Experience For Files", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"files":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "relative source file paths to match against anchored lessons"},
					"symbols":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "code symbols (functions, types, methods) to match against anchored lessons"},
					"domain":       map[string]any{"type": "string", "description": "optional domain filter"},
					"project":      map[string]any{"type": "string", "description": "optional project filter (case-insensitive)"},
					"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "max results to return (default 10)"},
					"budget_chars": map[string]any{"type": "integer", "minimum": 1, "maximum": 200000, "description": "optional hard character budget for serialized results"},
					"spread_hops":  map[string]any{"type": "integer", "minimum": -1, "maximum": 2, "description": "causal link spreading activation hops (-1 disables, 0 defaults to 1, 1 or 2)"},
					"compact":      map[string]any{"type": "boolean", "description": "return token-efficient compact projections"},
				},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"store_root": map[string]any{"type": "string"},
					"compact":    map[string]any{"type": "boolean"},
					"results": map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "object", "additionalProperties": true},
					},
				},
				"required": []string{"store_root", "compact", "results"},
			},
		},
		{
			"name":        "harness2_exp_get",
			"description": "Fetch a single Experience Library record by id (optionally scoped to one domain).",
			"annotations": toolAnnotations("Get Experience Record", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":     map[string]any{"type": "string", "description": "record id to fetch"},
					"domain": map[string]any{"type": "string", "description": "optional domain name to narrow lookup"},
				},
				"required": []string{"id"},
			},
		},
		{
			"name":        "harness2_exp_add",
			"description": "Add or upsert a persistent experience record (cue, lesson, evidence) into the Experience Library, returning upserted status, near-duplicate similar_hints, and opposing-directive conflicts.",
			"annotations": toolAnnotations("Add Experience Record", false, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"domain":     map[string]any{"type": "string", "description": "domain name (safe relative segment)"},
					"project":    map[string]any{"type": "string", "description": "optional project name"},
					"cue":        map[string]any{"type": "string", "description": "triggering situation or symptom"},
					"lesson":     map[string]any{"type": "string", "description": "verified action or rule learned"},
					"evidence":   map[string]any{"type": "string", "description": "command, test, or outcome backing the lesson"},
					"task":       map[string]any{"type": "string", "description": "optional task identifier"},
					"confidence": map[string]any{"type": "string", "enum": []string{"high", "medium", "low"}},
					"tags":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"links":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "optional related record ids, paths, or references"},
					"files":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "optional relative source file paths anchored to this lesson"},
					"symbols":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "optional code symbols (functions, types, methods) anchored to this lesson"},
					"supersedes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "optional record refs (id or domain/id) atomically marked superseded"},
					"auto_link":  map[string]any{"type": "boolean", "description": "automatically attach up to 3 related active domain/id links"},
					"edits":      map[string]any{"type": "string", "description": "optional edit summary or diff notes"},
					"id":         map[string]any{"type": "string", "description": "optional explicit record id for upsert"},
				},
				"required": []string{"domain", "cue", "lesson", "evidence"},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":               map[string]any{"type": "string"},
					"domain":           map[string]any{"type": "string"},
					"project":          map[string]any{"type": "string"},
					"task":             map[string]any{"type": "string"},
					"cue":              map[string]any{"type": "string"},
					"lesson":           map[string]any{"type": "string"},
					"evidence":         map[string]any{"type": "string"},
					"confidence":       map[string]any{"type": "string"},
					"tags":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"links":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"files":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"symbols":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"edits":            map[string]any{"type": "string"},
					"hits":             map[string]any{"type": "integer"},
					"helpful_count":    map[string]any{"type": "integer"},
					"stale_count":      map[string]any{"type": "integer"},
					"last_recalled_at": map[string]any{"type": "string"},
					"status":           map[string]any{"type": "string"},
					"valid_from":       map[string]any{"type": "string"},
					"valid_to":         map[string]any{"type": "string"},
					"superseded_by":    map[string]any{"type": "string"},
					"supersedes":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"created_at":       map[string]any{"type": "string"},
					"updated_at":       map[string]any{"type": "string"},
					"upserted":         map[string]any{"type": "boolean"},
					"similar_hints":    map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
					"conflicts":        map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
				},
				"required": []string{"id", "domain", "cue", "lesson", "evidence", "confidence", "created_at", "updated_at", "upserted"},
			},
		},
		{
			"name":        "harness2_exp_list",
			"description": "List Experience Library domain summaries, or all records in one domain (optionally filtered by project).",
			"annotations": toolAnnotations("List Experience Library", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"domain":  map[string]any{"type": "string", "description": "optional domain name; omit to list domain summaries"},
					"project": map[string]any{"type": "string", "description": "optional case-insensitive project filter"},
				},
			},
		},
		{
			"name":        "harness2_exp_stats",
			"description": "Return aggregate statistics across the Experience Library (domains, records, confidence counts, projects, and ACT-R telemetry).",
			"annotations": toolAnnotations("Experience Library Stats", true, false, true, false),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"domain_count":  map[string]any{"type": "integer"},
					"total_records": map[string]any{"type": "integer"},
					"by_confidence": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
					"projects":      map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}},
					"total_hits":    map[string]any{"type": "integer"},
					"total_helpful": map[string]any{"type": "integer"},
					"total_stale":   map[string]any{"type": "integer"},
					"domains": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"domain":     map[string]any{"type": "string"},
								"count":      map[string]any{"type": "integer"},
								"updated_at": map[string]any{"type": "string"},
								"top_cues":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							},
						},
					},
				},
				"required": []string{"domain_count", "total_records", "by_confidence", "total_hits", "total_helpful", "total_stale", "domains"},
			},
		},
		{
			"name":        "harness2_exp_feedback",
			"description": "Record recall or utility feedback (helpful, stale, recalled) on an Experience Library record to refine ACT-R ranking and auto-demote stale lessons.",
			"annotations": toolAnnotations("Record Experience Feedback", false, false, false, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":      map[string]any{"type": "string", "description": "record id"},
					"outcome": map[string]any{"type": "string", "enum": []string{"helpful", "stale", "recalled"}, "description": "feedback outcome"},
					"domain":  map[string]any{"type": "string", "description": "optional domain name to narrow lookup"},
					"note":    map[string]any{"type": "string", "description": "optional brief note appended to evidence (secret-scanned)"},
				},
				"required": []string{"id", "outcome"},
			},
		},
		{
			"name":        "harness2_exp_merge",
			"description": "Merge all records from one Experience Library domain into another, consolidating matching IDs/cues and removing the source domain when empty.",
			"annotations": toolAnnotations("Merge Experience Domains", false, true, false, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"from_domain": map[string]any{"type": "string", "description": "source domain name"},
					"to_domain":   map[string]any{"type": "string", "description": "destination domain name"},
				},
				"required": []string{"from_domain", "to_domain"},
			},
		},
		{
			"name":        "harness2_exp_consolidate",
			"description": "Analyze the Experience Library for near-duplicate clusters, fragmented projects, oversized lessons, and stale records. Defaults to dry-run (apply=false, safe in --read-only mode); set apply=true to merge high-similarity same-domain duplicates and archive clearly stale records without hard-deleting.",
			"annotations": toolAnnotations("Consolidate Experience", false, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"apply":            map[string]any{"type": "boolean", "description": "apply safe merges and stale archiving (default false = dry-run)"},
					"project":          map[string]any{"type": "string", "description": "optional project filter (case-insensitive)"},
					"domain":           map[string]any{"type": "string", "description": "optional domain filter"},
					"min_similarity":   map[string]any{"type": "number", "minimum": 0.1, "maximum": 1.0, "description": "minimum Jaccard similarity for duplicate clusters (0.1..1.0)"},
					"max_lesson_runes": map[string]any{"type": "integer", "minimum": 100, "maximum": 8192, "description": "flag lessons longer than this many runes (100..8192)"},
					"stale_threshold":  map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "minimum stale count to report (1..100)"},
				},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dry_run":             map[string]any{"type": "boolean"},
					"scanned_records":     map[string]any{"type": "integer"},
					"duplicate_clusters":  map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
					"fragmented_projects": map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
					"oversized_records":   map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
					"stale_candidates":    map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
					"merged_count":        map[string]any{"type": "integer"},
					"superseded_count":    map[string]any{"type": "integer"},
					"archived_count":      map[string]any{"type": "integer"},
				},
				"required": []string{"dry_run", "scanned_records"},
			},
		},
		{
			"name":        "harness2_exp_auto_link",
			"description": "Analyze active experience records and propose or add high-precision bidirectional causal/related links. Defaults to dry-run (apply=false, safe in --read-only mode); set apply=true to persist new edges idempotently.",
			"annotations": toolAnnotations("Auto-Link Experience", false, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"apply":                map[string]any{"type": "boolean", "description": "persist proposed bidirectional links (default false = dry-run)"},
					"min_similarity":       map[string]any{"type": "number", "minimum": 0.05, "maximum": 1.0, "description": "minimum similarity score to propose a link edge (0.05..1.0)"},
					"max_links_per_record": map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "description": "maximum top-K links to consider per record (1..20)"},
					"same_domain_only":     map[string]any{"type": "boolean", "description": "only link records within the same domain"},
					"domain":               map[string]any{"type": "string", "description": "optional domain filter"},
					"project":              map[string]any{"type": "string", "description": "optional project filter (case-insensitive)"},
				},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dry_run":         map[string]any{"type": "boolean"},
					"scanned_records": map[string]any{"type": "integer"},
					"records_updated": map[string]any{"type": "integer"},
					"edges_added":     map[string]any{"type": "integer"},
					"proposed_edges": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"from":   map[string]any{"type": "string"},
								"to":     map[string]any{"type": "string"},
								"score":  map[string]any{"type": "number"},
								"reason": map[string]any{"type": "string"},
							},
						},
					},
				},
				"required": []string{"dry_run", "scanned_records", "records_updated", "edges_added"},
			},
		},
		{
			"name":        "harness2_exp_upgrade",
			"description": "Non-destructively modernize legacy experience stores: strip UTF-8 BOMs, backfill valid_from timestamps and file/symbol code anchors, run auto-link, rewrite EXPERIENCE.md/INDEX.md, and optionally consolidate. Defaults to dry-run (apply=false, safe in --read-only mode).",
			"annotations": toolAnnotations("Upgrade Experience Store", false, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"apply":               map[string]any{"type": "boolean", "description": "apply non-destructive upgrade writes (default false = dry-run)"},
					"include_consolidate": map[string]any{"type": "boolean", "description": "also run consolidate as part of the upgrade"},
					"min_similarity":      map[string]any{"type": "number", "minimum": 0.05, "maximum": 1.0, "description": "optional minimum similarity threshold passed to auto-link (0.05..1.0)"},
					"domain":              map[string]any{"type": "string", "description": "optional domain filter"},
					"project":             map[string]any{"type": "string", "description": "optional project filter (case-insensitive)"},
				},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dry_run":               map[string]any{"type": "boolean"},
					"scanned_records":       map[string]any{"type": "integer"},
					"valid_from_backfilled": map[string]any{"type": "integer"},
					"anchors_backfilled":    map[string]any{"type": "integer"},
					"links_added":           map[string]any{"type": "integer"},
					"boms_stripped":         map[string]any{"type": "integer"},
					"domains_rewritten":     map[string]any{"type": "integer"},
					"consolidate":           map[string]any{"type": "object", "additionalProperties": true},
					"auto_link":             map[string]any{"type": "object", "additionalProperties": true},
				},
				"required": []string{"dry_run", "scanned_records", "valid_from_backfilled", "anchors_backfilled", "links_added", "boms_stripped", "domains_rewritten"},
			},
		},
		{
			"name":        "harness2_exp_graph",
			"description": "Export the Experience Library relationship graph (link and supersedes edges) as JSON, Mermaid flowchart, or Graphviz DOT.",
			"annotations": toolAnnotations("Export Experience Graph", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"format":             map[string]any{"type": "string", "enum": []string{"json", "mermaid", "dot"}, "description": "output format: json (default), mermaid, or dot"},
					"domain":             map[string]any{"type": "string", "description": "optional domain filter"},
					"project":            map[string]any{"type": "string", "description": "optional project filter (case-insensitive)"},
					"include_superseded": map[string]any{"type": "boolean", "description": "include superseded records and edges"},
					"max_nodes":          map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "maximum nodes to include (1..1000, default 200)"},
				},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"oneOf": []map[string]any{
					{
						"type": "object",
						"properties": map[string]any{
							"nodes":         map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
							"edges":         map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
							"domains":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"total_records": map[string]any{"type": "integer"},
						},
						"required": []string{"nodes", "edges", "domains", "total_records"},
					},
					{
						"type": "object",
						"properties": map[string]any{
							"format":  map[string]any{"type": "string", "enum": []string{"mermaid", "dot"}},
							"nodes":   map[string]any{"type": "integer"},
							"edges":   map[string]any{"type": "integer"},
							"diagram": map[string]any{"type": "string"},
						},
						"required": []string{"format", "nodes", "edges", "diagram"},
					},
				},
			},
		},
		{
			"name":        "harness2_exp_distill_git",
			"description": "Read-only git commit distiller: inspects a single commit, scrubs secrets from metadata and diff, and returns a draft ExperienceRecord ready for harness2_exp_add.",
			"annotations": toolAnnotations("Distill Git Commit", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"rev":      map[string]any{"type": "string", "description": "git revision to inspect (default HEAD)"},
					"repo_dir": map[string]any{"type": "string", "description": "optional repository directory path (defaults to workspace root or cwd; validated against allowed roots)"},
					"domain":   map[string]any{"type": "string", "description": "optional domain override"},
					"project":  map[string]any{"type": "string", "description": "optional project override"},
				},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"rev":                map[string]any{"type": "string"},
					"short_rev":          map[string]any{"type": "string"},
					"subject":            map[string]any{"type": "string"},
					"author_date":        map[string]any{"type": "string"},
					"files_changed":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"suggested_domain":   map[string]any{"type": "string"},
					"suggested_project":  map[string]any{"type": "string"},
					"suggested_cue":      map[string]any{"type": "string"},
					"suggested_lesson":   map[string]any{"type": "string"},
					"suggested_evidence": map[string]any{"type": "string"},
					"suggested_edits":    map[string]any{"type": "string"},
					"suggested_tags":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"record":             map[string]any{"type": "object", "additionalProperties": true},
					"secrets_scrubbed":   map[string]any{"type": "integer"},
				},
				"required": []string{"rev", "short_rev", "subject", "files_changed", "suggested_domain", "suggested_project", "suggested_cue", "suggested_lesson", "suggested_evidence", "record", "secrets_scrubbed"},
			},
		},
		{
			"name":        "harness2_exp_capture_failure",
			"description": "Read-only failure recall helper: scrubs secrets and ephemeral temp paths/line numbers from error output, extracts high-signal error tokens, checks the Experience Library for repeat failures, and returns a suggested cue and distill hint.",
			"annotations": toolAnnotations("Capture Failure Recall", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command":      map[string]any{"type": "string", "description": "optional command that failed"},
					"error_output": map[string]any{"type": "string", "description": "stderr/stdout error text to analyze (scrubbed before query and cue generation)"},
					"domain":       map[string]any{"type": "string", "description": "optional domain filter"},
					"project":      map[string]any{"type": "string", "description": "optional project filter"},
					"budget_chars": map[string]any{"type": "integer", "minimum": 256, "maximum": 200000, "description": "hard character budget for matched lessons (default 4000)"},
				},
				"required": []string{"error_output"},
			},
			"outputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"extracted_query": map[string]any{"type": "string"},
					"matched_lessons": map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "object", "additionalProperties": true},
					},
					"is_repeat_failure": map[string]any{"type": "boolean"},
					"suggested_cue":     map[string]any{"type": "string"},
					"distill_hint":      map[string]any{"type": "string"},
				},
				"required": []string{"extracted_query", "matched_lessons", "is_repeat_failure", "suggested_cue", "distill_hint"},
			},
		},
		{
			"name":        "harness2_exp_forget",
			"description": "Remove one experience record from the Experience Library by domain and id.",
			"annotations": toolAnnotations("Forget Experience Record", false, true, true, false),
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
			"description": "Audit a multi-IDE plugin or workspace harness directory (Antigravity, Cursor, Claude Code, Windsurf, VS Code Copilot) for manifest, MCP config, hook, skill, rule, token budget, duplicate/conflicting directive, BOM, and secret hygiene. Supports json or sarif 2.1.0 output.",
			"annotations": toolAnnotations("Audit Harness Directory", true, false, true, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":   map[string]any{"type": "string", "description": "optional directory path (defaults to workspace root or cwd)"},
					"ide":    map[string]any{"type": "string", "description": "comma-separated target IDEs: auto, all, antigravity, cursor, claude-code, windsurf, copilot (default: auto)"},
					"format": map[string]any{"type": "string", "enum": []string{"json", "sarif"}, "description": "output format: json (default) or sarif (SARIF 2.1.0)"},
				},
			},
			"outputSchema": map[string]any{
				"type":                 "object",
				"additionalProperties": true,
				"properties": map[string]any{
					"path":                       map[string]any{"type": "string"},
					"ok":                         map[string]any{"type": "boolean"},
					"errors":                     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"warnings":                   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"ides":                       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"estimated_always_on_tokens": map[string]any{"type": "integer"},
					"findings":                   map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					"stats": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"plugin_json":      map[string]any{"type": "boolean"},
							"mcp_config":       map[string]any{"type": "boolean"},
							"hooks_json":       map[string]any{"type": "boolean"},
							"skill_count":      map[string]any{"type": "integer"},
							"rule_count":       map[string]any{"type": "integer"},
							"agent_count":      map[string]any{"type": "integer"},
							"always_on_chars":  map[string]any{"type": "integer"},
							"mcp_server_count": map[string]any{"type": "integer"},
						},
					},
				},
			},
		},
	}
}
