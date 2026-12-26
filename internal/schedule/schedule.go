// Package schedule ports harness2/core/schedule.py: namespacing, the seeded
// stream order, and the drivers: one task, one domain, a sweep.
//
// `Ns()` is the only function that builds a run namespace; `Namespace` is the
// only thing that globs over one. Scheme:
// <bench>-<substrate>-<mode><k>[-s<seed>][-<tag>].
package schedule

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
	"github.com/HongSon04/HarnessGo/v2/internal/recursion"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
	"github.com/HongSon04/HarnessGo/v2/internal/selection"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// Modes are the two recursion modes the method has, as on-disk tokens.
var Modes = []string{"agg", "seq"}

// ModeNames maps the on-disk token to the human name.
var ModeNames = map[string]string{"agg": "parallel", "seq": "sequential"}

var modeAliases = map[string]string{
	"agg": "agg", "seq": "seq", "parallel": "agg", "sequential": "seq",
}

// RolloutParallel is the default rollout concurrency width.
const RolloutParallel = recursion.PhaseWidth

// ModeToken is the on-disk token for a mode name: parallel/agg -> "agg",
// sequential/seq -> "seq".
func ModeToken(name string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	if tok, ok := modeAliases[key]; ok {
		return tok, nil
	}
	return "", fmt.Errorf("unknown mode %q; expected parallel | sequential (or the on-disk tokens %v)", name, Modes)
}

var tagRe = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.\-]*$`)
var seedTagRe = regexp.MustCompile(`^s\d+(-|$)`)

// ValidateTag checks a tag's shape: it becomes a path segment and must not
// spell a seed segment.
func ValidateTag(tag string) error {
	if tag == "" {
		return nil
	}
	if !tagRe.MatchString(tag) {
		return fmt.Errorf("tag %q must be [A-Za-z0-9_.-] with no leading '-' and no '/': it becomes a path segment and a run-id segment", tag)
	}
	if seedTagRe.MatchString(tag) {
		return fmt.Errorf("tag %q spells a seed segment; pass --seed instead so seeded and tagged namespaces can never collide", tag)
	}
	return nil
}

// Namespace is every name for one (benchmark, substrate, mode, k, seed, tag)
// setting.
type Namespace struct {
	Benchmark string
	Substrate string
	Mode      string
	K         int
	Seed      *int
	Tag       string
}

// String is the on-disk namespace string.
func (n Namespace) String() string {
	return Ns(n.Benchmark, n.Substrate, n.Mode, n.K, n.Seed, n.Tag)
}

// RunID is the run id for one task and label.
func (n Namespace) RunID(taskID, label string) string {
	return n.String() + "/" + taskID + "/" + label
}

// TaskDir is the directory holding one task's runs.
func (n Namespace) TaskDir(root, taskID string) string {
	return filepath.Join(root, n.String(), strings.ReplaceAll(taskID, "/", "__"))
}

// Ns builds the namespace string.
func Ns(benchmark, substrate, mode string, k int, seed *int, tag string) string {
	if err := ValidateTag(tag); err != nil {
		// Callers validate earlier; an invalid tag here is a programming error.
		panic(err)
	}
	out := fmt.Sprintf("%s-%s-%s%d", benchmark, substrate, mode, k)
	if seed != nil {
		out += fmt.Sprintf("-s%d", *seed)
	}
	if tag != "" {
		out += "-" + tag
	}
	return out
}

// StreamOrder is the full (domain, task_id) stream, the one constructor of
// continual-learning order.
func StreamOrder(tasksByDomain map[string][]string, seed *int, referenceDomainOrder []string) ([]struct {
	Domain string
	Task   string
}, error) {
	domains := make([]string, 0, len(tasksByDomain))
	for d := range tasksByDomain {
		domains = append(domains, d)
	}
	sort.Strings(domains)

	var orderedDomains []string
	if seed == nil {
		refSet := map[string]bool{}
		for _, d := range referenceDomainOrder {
			refSet[d] = true
		}
		var missing []string
		for _, d := range domains {
			if !refSet[d] {
				missing = append(missing, d)
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("reference_domain_order does not cover domain(s) %v; the frozen order list is stale — regenerate it rather than letting an unlisted domain land in an arbitrary position", missing)
		}
		for _, d := range referenceDomainOrder {
			if _, ok := tasksByDomain[d]; ok {
				orderedDomains = append(orderedDomains, d)
			}
		}
	} else {
		orderedDomains = append([]string{}, domains...)
		shuffle(orderedDomains, fmt.Sprintf("%d:__domains__", *seed))
	}
	type pair struct {
		Domain string
		Task   string
	}
	var out []pair
	for _, d := range orderedDomains {
		tasks := append([]string{}, tasksByDomain[d]...)
		sort.Strings(tasks)
		if seed != nil {
			shuffle(tasks, fmt.Sprintf("%d:%s", *seed, d))
		}
		for _, t := range tasks {
			out = append(out, pair{d, t})
		}
	}
	res := make([]struct {
		Domain string
		Task   string
	}, 0, len(out))
	for _, p := range out {
		res = append(res, struct {
			Domain string
			Task   string
		}{p.Domain, p.Task})
	}
	return res, nil
}

// shuffle reproduces Python's random.Random(seed_string).shuffle: the seed is a
// string, hashed by CPython's string seeding (bytes + sha512 digest), and the
// Fisher-Yates loop runs from the end down. It uses selection's MT19937 port so
// the seeded stream order is byte-identical to the Python original.
func shuffle(items []string, seedKey string) {
	selection.ShuffleWithStringSeed(items, seedKey)
}

func defaultReferenceDomainOrder(byDomain map[string][]string) []string {
	domains := make([]string, 0, len(byDomain))
	for d := range byDomain {
		domains = append(domains, d)
	}
	sort.Slice(domains, func(i, j int) bool {
		if len(byDomain[domains[i]]) != len(byDomain[domains[j]]) {
			return len(byDomain[domains[i]]) > len(byDomain[domains[j]])
		}
		return domains[i] < domains[j]
	})
	return domains
}

func referenceDomainOrder(adapter model.BenchmarkAdapter, byDomain map[string][]string) []string {
	if p, ok := adapter.(model.ReferenceDomainOrderProvider); ok {
		return p.ReferenceDomainOrder()
	}
	return defaultReferenceDomainOrder(byDomain)
}

type pendingItem struct{ label, runID string }

// TaskResult is the summary record for one task.
type TaskResult struct {
	TaskID     string         `json:"task_id"`
	Domain     string         `json:"domain"`
	K          int            `json:"k"`
	Seed       *int           `json:"seed"`
	Status     string         `json:"status"`
	Inputs     *string        `json:"inputs"`
	Modes      map[string]any `json:"modes"`
	Selections map[string]any `json:"selections"`
	Base       []any          `json:"base"`
	Errors     []string       `json:"errors"`
}

// ToDict renders the task result as a JSON-friendly map.
func (r *TaskResult) ToDict() map[string]any {
	if r.Modes == nil {
		r.Modes = map[string]any{}
	}
	if r.Selections == nil {
		r.Selections = map[string]any{}
	}
	if r.Base == nil {
		r.Base = []any{}
	}
	if r.Errors == nil {
		r.Errors = []string{}
	}
	return map[string]any{
		"task_id":    r.TaskID,
		"domain":     r.Domain,
		"k":          r.K,
		"seed":       r.Seed,
		"status":     r.Status,
		"inputs":     r.Inputs,
		"base":       r.Base,
		"modes":      r.Modes,
		"selections": r.Selections,
		"errors":     r.Errors,
	}
}

func taskInputs(adapter model.BenchmarkAdapter, taskID string) *string {
	prompt := adapter.TaskPrompt(taskID)
	filesDir := ""
	if p, ok := adapter.(model.TaskFilesProvider); ok {
		if d, ok := p.TaskFiles(taskID); ok {
			filesDir = d
		}
	}
	fp := runmark.InputsFingerprint(prompt, filesDir)
	return &fp
}

func mergedStatus(merged map[string]any) string {
	modes, _ := merged["modes"].(map[string]any)
	selections, _ := merged["selections"].(map[string]any)
	if len(modes) == 0 {
		return "partial"
	}
	if len(anySlice(merged["errors"])) > 0 {
		return "partial"
	}
	for mode, value := range modes {
		vm, _ := value.(map[string]any)
		okv, _ := vm["ok"].(bool)
		sm, _ := selections[mode].(map[string]any)
		oks, _ := sm["ok"].(bool)
		chosen, _ := sm["chosen_label"].(string)
		if !(okv && oks && chosen != "") {
			return "partial"
		}
	}
	return "ok"
}

func modesOf(record map[string]any) map[string]any {
	if m, ok := record["modes"].(map[string]any); ok {
		return m
	}
	if m, ok := record["arms"].(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func loadOld(path string) map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return map[string]any{}
	}
	return out
}

// lockFile is a portable exclusive lock: O_CREATE|O_EXCL with retry and a
// stale-age break. It replaces Python's fcntl.flock, which does not exist on
// Windows.
var lockSeq atomic.Int64

func lockFile(path string) (func(), error) {
	deadline := time.Now().Add(30 * time.Second)
	token := fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), lockSeq.Add(1))
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, werr := f.WriteString(token)
			cerr := f.Close()
			if werr != nil || cerr != nil {
				_ = os.Remove(path)
				if werr != nil {
					return nil, fmt.Errorf("write lock %s: %w", path, werr)
				}
				return nil, fmt.Errorf("close lock %s: %w", path, cerr)
			}
			return func() {
				if data, rerr := os.ReadFile(path); rerr == nil && string(data) == token {
					if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) {
						fmt.Fprintf(os.Stderr, "warning: could not remove lock %s: %v\n", path, rerr)
					}
				}
			}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("create lock %s: %w", path, err)
		}
		if st, serr := os.Stat(path); serr == nil && time.Since(st.ModTime()) > 60*time.Second {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("could not acquire lock %s", path)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func writeSummary(summaryPath string, res *TaskResult) {
	lock := strings.TrimSuffix(summaryPath, filepath.Ext(summaryPath)) + ".lock"
	unlock, err := lockFile(lock)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: writeSummary(%s): lock failed: %v\n", summaryPath, err)
		return
	}
	defer unlock()

	merged := res.ToDict()
	if _, err := os.Stat(summaryPath); err == nil {
		old := loadOld(summaryPath)
		inputsChanged := false
		if res.Inputs != nil {
			if oldInputs, ok := old["inputs"].(string); ok && oldInputs != *res.Inputs {
				inputsChanged = true
			}
		}
		if !inputsChanged {
			for _, key := range []string{"modes", "selections"} {
				prev := map[string]any{}
				if key == "modes" {
					prev = modesOf(old)
				} else if m, ok := old[key].(map[string]any); ok {
					prev = m
				}
				cur, _ := merged[key].(map[string]any)
				if cur == nil {
					cur = map[string]any{}
				}
				for k, v := range cur {
					prev[k] = v
				}
				merged[key] = prev
			}
			merged["errors"] = mergeErrors(old, res, merged)
			if st, _ := merged["status"].(string); st == "ok" || st == "partial" {
				merged["status"] = mergedStatus(merged)
			}
		}
	}
	data, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: writeSummary(%s): marshal failed: %v\n", summaryPath, err)
		return
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(summaryPath), "summary-*.tmp")
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: writeSummary(%s): create temp failed: %v\n", summaryPath, err)
		return
	}
	tmp := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		fmt.Fprintf(os.Stderr, "warning: writeSummary(%s): write temp failed: %v\n", summaryPath, err)
		return
	}
	if err := tmpFile.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: writeSummary(%s): close temp failed: %v\n", summaryPath, err)
		return
	}
	if err := os.Rename(tmp, summaryPath); err != nil {
		fmt.Fprintf(os.Stderr, "warning: writeSummary(%s): rename failed: %v\n", summaryPath, err)
		return
	}
	cleanupTmp = false
}

func mergeErrors(old map[string]any, res *TaskResult, merged map[string]any) []any {
	errs := anySlice(merged["errors"])
	if errs == nil {
		errs = []any{}
	}
	seen := map[string]bool{}
	for _, e := range errs {
		b, _ := json.Marshal(e)
		seen[string(b)] = true
	}
	oldErrs, _ := old["errors"].([]any)
	for _, e := range oldErrs {
		if s, ok := e.(string); ok && s == "no base rollout produced anything" && (res.Status == "ok" || res.Status == "partial") {
			continue
		}
		s := fmt.Sprintf("%v", e)
		mode := s
		if i := strings.Index(s, ":"); i >= 0 {
			mode = s[:i]
		}
		if m, ok := res.Modes[mode].(map[string]any); ok {
			if okv, _ := m["ok"].(bool); okv {
				if sm, ok := res.Selections[mode].(map[string]any); ok {
					oks, _ := sm["ok"].(bool)
					chosen, _ := sm["chosen_label"].(string)
					if oks && chosen != "" {
						continue
					}
				}
			}
		}
		b, _ := json.Marshal(e)
		if !seen[string(b)] {
			seen[string(b)] = true
			errs = append(errs, e)
		}
	}
	return errs
}

func resolveLibraries(library *exp.Library, libraries map[string]*exp.Library, modes []string) (map[string]*exp.Library, error) {
	modeLibs := map[string]*exp.Library{}
	for k, v := range libraries {
		modeLibs[k] = v
	}
	if library == nil {
		return modeLibs, nil
	}
	if len(modeLibs) > 0 {
		return nil, fmt.Errorf("pass either library or libraries, not both")
	}
	if len(modes) != 1 {
		return nil, fmt.Errorf("a shared mutable library would leak one mode into another; pass libraries={'agg': ..., 'seq': ...} instead")
	}
	modeLibs[modes[0]] = library
	return modeLibs, nil
}

// RunTask is k shared reference executions -> every mode -> blind selection per
// mode -> summary.json.
func RunTask(taskID string, k int, adapter model.BenchmarkAdapter, prop model.Proposer, runsRoot string, modes []string, seed *int, tag string, library *exp.Library, libraries map[string]*exp.Library, selectorProp model.Proposer, poolPolicy string) (*TaskResult, error) {
	if k < 1 {
		return nil, fmt.Errorf("k must be positive, got %d", k)
	}
	if len(modes) == 0 {
		return nil, fmt.Errorf("modes must contain at least one distinct recursion mode")
	}
	seen := map[string]bool{}
	for _, m := range modes {
		if seen[m] {
			return nil, fmt.Errorf("modes must contain at least one distinct recursion mode")
		}
		seen[m] = true
		if m != "agg" && m != "seq" {
			return nil, fmt.Errorf("unknown modes [%s]; expected a subset of %v", m, Modes)
		}
	}
	if poolPolicy != "finals" {
		return nil, fmt.Errorf("unknown pool_policy %q; this release builds exactly one selection pool, 'finals' (the k composed finals)", poolPolicy)
	}
	modeLibs, err := resolveLibraries(library, libraries, modes)
	if err != nil {
		return nil, err
	}
	selector := selectorFor(adapter, prop, selectorProp)
	bench, sub := adapter.Spec().Name, adapter.Substrate().Name()

	domain := adapter.DomainOf(taskID)
	res := &TaskResult{TaskID: taskID, Domain: domain, K: k, Seed: seed, Status: "running", Modes: map[string]any{}, Selections: map[string]any{}, Base: []any{}, Errors: []string{}}
	modesCopy := append([]string(nil), modes...)
	if err := plugin.EmitDefault(plugin.EventBeforeTask, map[string]any{
		"domain":  domain,
		"task_id": taskID,
		"k":       k,
		"modes":   modesCopy,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "warning: hook %s: %v\n", plugin.EventBeforeTask, err)
	}
	defer func() {
		ok := res.Status == "ok" || res.Status == "skipped"
		if err := plugin.EmitDefault(plugin.EventAfterTask, map[string]any{
			"domain":  domain,
			"task_id": taskID,
			"k":       k,
			"modes":   modesCopy,
			"ok":      ok,
			"status":  res.Status,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: hook %s: %v\n", plugin.EventAfterTask, err)
		}
	}()
	baseNs := Namespace{Benchmark: bench, Substrate: sub, Mode: "agg", K: k, Seed: seed, Tag: tag}
	work := baseNs.TaskDir(runsRoot, taskID)
	_ = os.MkdirAll(work, 0o755)
	summaryPath := filepath.Join(work, "summary.json")
	res.Inputs = taskInputs(adapter, taskID)

	if _, err := os.Stat(summaryPath); err == nil {
		if resume(summaryPath, taskID, k, adapter, runsRoot, modes, seed, tag, modeLibs, res) {
			return res, nil
		}
	}

	surface := adapter.Substrate().Surface()
	baseTree, _ := tree.ReadTree(surface, adapter.BaseHarness(), nil)

	var labels []string
	for i := 1; i <= k; i++ {
		labels = append(labels, fmt.Sprintf("base%d", i))
	}
	deadDir := filepath.Join(work, "missing")

	var pending []pendingItem
	for _, lbl := range labels {
		pending = append(pending, pendingItem{lbl, baseNs.RunID(taskID, lbl)})
	}
	rolled := rollBases(taskID, adapter, pending, deadDir)
	var base []model.RunView
	for _, lbl := range labels {
		base = append(base, rolled[lbl])
	}
	for _, b := range base {
		res.Base = append(res.Base, map[string]any{"label": b.Label, "run_id": b.RunID, "run_dir": b.RunDir})
	}
	anyOK := false
	for _, b := range base {
		if b.OK {
			anyOK = true
		}
	}
	if !anyOK {
		errMsg := "no base rollout produced anything"
		res.Status = "base-failed"
		res.Errors = append(res.Errors, errMsg)
		for _, mode := range modes {
			res.Modes[mode] = map[string]any{"ok": false, "error": errMsg}
			sel := &selection.Selection{TaskID: taskID, Mode: mode, K: k, Error: errMsg, IDMap: map[string]string{}, Dropped: []string{}}
			res.Selections[mode] = sel.ToDict()
		}
		writeSummary(summaryPath, res)
		return res, nil
	}

	for _, mode := range modes {
		n := Namespace{Benchmark: bench, Substrate: sub, Mode: mode, K: k, Seed: seed, Tag: tag}
		func() {
			defer func() {
				if r := recover(); r != nil {
					errMsg := fmt.Sprintf("%v", r)
					res.Modes[mode] = map[string]any{"ok": false, "error": errMsg}
					sel := &selection.Selection{TaskID: taskID, Mode: mode, K: k, Error: errMsg, IDMap: map[string]string{}, Dropped: []string{}}
					res.Selections[mode] = sel.ToDict()
					res.Errors = append(res.Errors, fmt.Sprintf("%s: %s", mode, errMsg))
				}
			}()
			runOneMode(mode, taskID, k, base, adapter, prop, selector, n, runsRoot, modeLibs[mode], baseTree, surface, poolPolicy, res)
		}()
		res.Status = "partial"
		writeSummary(summaryPath, res)
	}

	res.Status = mergedStatus(res.ToDict())
	writeSummary(summaryPath, res)
	return res, nil
}

type channelSpeccer interface {
	ChannelSpec() model.ChannelSpec
}

type auditDirectoryer interface {
	AuditDirectory() string
}

func selectorFor(adapter model.BenchmarkAdapter, prop model.Proposer, selectorProp model.Proposer) model.Proposer {
	if selectorProp != nil {
		return selectorProp
	}
	spec := adapter.Spec().Channels["selector"]
	if cs, ok := prop.(channelSpeccer); ok && cs.ChannelSpec() == spec {
		return prop
	}
	audit := ""
	if ad, ok := prop.(auditDirectoryer); ok && ad.AuditDirectory() != "" {
		audit = filepath.Join(ad.AuditDirectory(), "selector")
	}
	attempts := 2
	project, region := "", ""
	if p, ok := prop.(*proposer.Proposer); ok {
		attempts = p.Attempts
		project = p.Project
		region = p.Region
	}
	np, err := proposer.NewProposer(spec, audit, attempts, project, region)
	if err != nil {
		return prop
	}
	return np
}

func treeIsBase(surface model.SurfaceSpec, baseTree, t model.Tree) bool {
	chg := tree.DiffSummary(surface, baseTree, t)
	return len(anySlice(chg["added"])) == 0 && len(anySlice(chg["removed"])) == 0 && len(anySlice(chg["modified"])) == 0
}

func runOneMode(mode, taskID string, k int, base []model.RunView, adapter model.BenchmarkAdapter, prop model.Proposer, selector model.Proposer, n Namespace, runsRoot string, modeLib *exp.Library, baseTree model.Tree, surface model.SurfaceSpec, poolPolicy string, res *TaskResult) {
	workDir := n.TaskDir(runsRoot, taskID)
	libDir := ""
	if modeLib != nil {
		libDir = modeLib.ContextDir()
	}
	runIDOf := func(lbl string) string { return n.RunID(taskID, lbl) }
	r, err := recursion.RunMode(mode, taskID, k, base, adapter, prop, workDir, runIDOf, baseTree, libDir)
	if err != nil {
		res.Modes[mode] = map[string]any{"ok": false, "error": err.Error()}
		res.Errors = append(res.Errors, fmt.Sprintf("%s: %s", mode, err.Error()))
		return
	}
	res.Modes[mode] = r.ToDict()
	for _, st := range r.Stages {
		if st.ExecutionFailed {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s: proposer execution failed: %s", mode, st.Label, st.Error))
		}
	}
	candidates := selection.SelectionPool(mode, k, r.Rollouts)
	var sel *selection.Selection
	if poolPolicy == "finals" && k == 1 {
		sel = selection.TrivialSelection(taskID, k, mode, candidates, adapter, workDir)
	} else {
		sel = selection.RunSelection(taskID, k, mode, candidates, adapter, selector, workDir, "finals")
	}
	res.Selections[mode] = sel.ToDict()
	if modeLib != nil && sel.OK {
		decisions := map[string]string{}
		for _, st := range r.Stages {
			notes := st.Notes
			if notes == "" {
				notes = st.Error
			}
			decisions[st.Label] = notes
		}
		experience := selection.ReflectAdoption(taskID, sel, r.Rollouts, adapter, selector, workDir, decisions)
		_ = experience
	}
	d := sel.ToDict()
	d["selected_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	chosenRunDir := ""
	if chosen, ok := candidates[sel.ChosenLabel]; ok {
		chosenRunDir = chosen.RunDir
	}
	d["chosen_run_dir"] = chosenRunDir

	chosenTree := baseTree
	if t, ok := r.Trees[sel.ChosenLabel]; ok {
		chosenTree = t
	}
	d["chosen_tree_is_base"] = treeIsBase(surface, baseTree, chosenTree)
	if sel.ChosenLabel != "" {
		d["harness_fingerprint"] = runmark.Fingerprint(filepath.Join(workDir, "harnesses", sel.ChosenLabel))
	}
	res.Selections[mode] = d
	if !sel.OK {
		res.Errors = append(res.Errors, fmt.Sprintf("%s: selection failed: %s", mode, sel.Error))
	}
	if chosen, ok := candidates[sel.ChosenLabel]; ok && sel.OK && !chosen.Delivered {
		res.Errors = append(res.Errors, fmt.Sprintf("%s: selected run %s produced no deliverable", mode, chosen.RunID))
	}
	if modeLib != nil && sel.OK && exp.HasExperience(sel.Experience) {
		modeLib.Add(taskID, chosenTree, exp.AddOptions{
			Why:        sel.Why,
			Label:      sel.ChosenLabel,
			RunID:      sel.ChosenRunID,
			Experience: sel.Experience,
		})
	}
}

func resume(summaryPath, taskID string, k int, adapter model.BenchmarkAdapter, runsRoot string, modes []string, seed *int, tag string, modeLibs map[string]*exp.Library, res *TaskResult) bool {
	data, err := os.ReadFile(summaryPath)
	if err != nil {
		return false
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		return false
	}
	status, _ := got["status"].(string)
	if status != "ok" && status != "partial" {
		return false
	}
	if recorded, ok := got["inputs"].(string); ok && res.Inputs != nil && recorded != *res.Inputs {
		return false
	}
	cachedModes := modesOf(got)
	cachedSels, _ := got["selections"].(map[string]any)
	for _, m := range modes {
		cm, _ := cachedModes[m].(map[string]any)
		cs, _ := cachedSels[m].(map[string]any)
		okv, _ := cm["ok"].(bool)
		oks, _ := cs["ok"].(bool)
		chosen, _ := cs["chosen_label"].(string)
		if !(okv && oks && chosen != "") {
			return false
		}
	}
	for _, mode := range modes {
		sel, _ := cachedSels[mode].(map[string]any)
		n := Namespace{Benchmark: adapter.Spec().Name, Substrate: adapter.Substrate().Name(), Mode: mode, K: k, Seed: seed, Tag: tag}
		chosenLabel, _ := sel["chosen_label"].(string)
		harnessDir := filepath.Join(n.TaskDir(runsRoot, taskID), "harnesses", chosenLabel)
		runDir, _ := sel["chosen_run_dir"].(string)
		if runDir == "" {
			return false
		}
		if st, err := os.Stat(runDir); err != nil || !st.IsDir() {
			return false
		}
		if ev, _ := sel["evidence"].(string); ev == "trajectory" && adapter.Spec().StateDeliverable {
			_ = adapter.Trajectory(runDir, adapter.Spec().ObsTrunc)
		} else if adapter.Delivered(runDir) {
			_ = adapter.DeliverableText(runDir)
		}
		if checker, ok := adapter.(model.ArtifactsIntactChecker); ok && !checker.ArtifactsIntact(runDir) {
			return false
		}
		if !tree.IsTree(adapter.Substrate().Surface(), harnessDir) {
			return false
		}
		if fp, ok := sel["harness_fingerprint"].(string); ok && fp != "" && runmark.Fingerprint(harnessDir) != fp {
			return false
		}
	}
	res.Status = "skipped"
	res.Modes = cachedModes
	res.Selections = cachedSels
	if errs, ok := got["errors"].([]any); ok {
		for _, e := range errs {
			res.Errors = append(res.Errors, fmt.Sprintf("%v", e))
		}
	}
	if base, ok := got["base"].([]any); ok {
		res.Base = base
	}
	restoreLibraries(taskID, k, adapter, runsRoot, modes, seed, tag, modeLibs, res.Selections)
	return true
}

func restoreLibraries(taskID string, k int, adapter model.BenchmarkAdapter, runsRoot string, modes []string, seed *int, tag string, libraries map[string]*exp.Library, selections map[string]any) {
	surface := adapter.Substrate().Surface()
	for _, mode := range modes {
		lib := libraries[mode]
		sel, _ := selections[mode].(map[string]any)
		label, _ := sel["chosen_label"].(string)
		okv, _ := sel["ok"].(bool)
		experience, _ := sel["experience"].(map[string]any)
		if lib == nil || label == "" || !okv || !exp.HasExperience(experience) {
			continue
		}
		n := Namespace{Benchmark: adapter.Spec().Name, Substrate: adapter.Substrate().Name(), Mode: mode, K: k, Seed: seed, Tag: tag}
		t, _ := tree.ReadTree(surface, filepath.Join(n.TaskDir(runsRoot, taskID), "harnesses", label), nil)
		if len(t) == 0 {
			continue
		}
		why, _ := sel["why"].(string)
		runID, _ := sel["chosen_run_id"].(string)
		lib.Add(taskID, t, exp.AddOptions{Why: why, Label: label, RunID: runID, Experience: experience})
	}
}

func rollBases(taskID string, adapter model.BenchmarkAdapter, pending []pendingItem, deadDir string) map[string]model.RunView {
	rolled := map[string]model.RunView{}
	if len(pending) == 0 {
		return rolled
	}
	if len(pending) > 1 {
		if batch, ok := adapter.(model.BatchExecutor); ok {
			ids := make([]string, 0, len(pending))
			for _, p := range pending {
				ids = append(ids, p.runID)
			}
			dirs, err := batch.ExecuteMany(taskID, nil, ids)
			if err == nil {
				for i, p := range pending {
					if i >= len(dirs) {
						rolled[p.label] = model.RunView{Label: p.label, RunID: p.runID, RunDir: deadDir, Error: "batch adapter returned too few run directories"}
						continue
					}
					rd := dirs[i]
					exists := pathExists(rd)
					rv := model.RunView{Label: p.label, RunID: p.runID, RunDir: rd, OK: exists}
					if exists {
						rv.Delivered = adapter.Delivered(rd)
					} else {
						rv.Error = "adapter returned a missing run directory"
					}
					rolled[p.label] = rv
				}
				return rolled
			}
			for _, p := range pending {
				rolled[p.label] = model.RunView{Label: p.label, RunID: p.runID, RunDir: deadDir, Error: err.Error()}
			}
			return rolled
		}
	}
	one := func(p pendingItem) model.RunView {
		rd, err := adapter.Execute(taskID, nil, p.runID, 0)
		if err != nil {
			return model.RunView{Label: p.label, RunID: p.runID, RunDir: deadDir, Error: err.Error()}
		}
		exists := pathExists(rd)
		rv := model.RunView{Label: p.label, RunID: p.runID, RunDir: rd, OK: exists}
		if exists {
			rv.Delivered = adapter.Delivered(rd)
		} else {
			rv.Error = "adapter returned a missing run directory"
		}
		return rv
	}
	if len(pending) == 1 {
		rv := one(pending[0])
		return map[string]model.RunView{rv.Label: rv}
	}
	width := len(pending)
	if width > RolloutParallel {
		width = RolloutParallel
	}
	if width < 1 {
		width = 1
	}
	results := make([]model.RunView, len(pending))
	var wg sync.WaitGroup
	sem := make(chan struct{}, width)
	for i, p := range pending {
		wg.Add(1)
		go func(i int, p pendingItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = one(p)
		}(i, p)
	}
	wg.Wait()
	for _, rv := range results {
		rolled[rv.Label] = rv
	}
	return rolled
}

// RunDomain runs every task in one domain, in StreamOrder order, threading the
// library forward.
func RunDomain(domain string, taskIDs []string, k int, adapter model.BenchmarkAdapter, prop model.Proposer, runsRoot, libraryRoot string, modes []string, seed *int, tag string, selectorProp model.Proposer, poolPolicy string) map[string]any {
	surface := adapter.Substrate().Surface()
	libs := map[string]*exp.Library{}
	for _, mode := range modes {
		libs[mode] = &exp.Library{Root: filepath.Join(libraryRoot, mode), Domain: domain, Surface: surface}
	}
	out := map[string]any{
		"domain":  domain,
		"n_tasks": len(taskIDs),
		"seed":    seed,
		"done":    0,
		"failed":  0,
		"tasks":   []any{},
	}
	tasks := out["tasks"].([]any)
	for i, tid := range taskIDs {
		row := map[string]any{"task": tid}
		func() {
			defer func() {
				if r := recover(); r != nil {
					out["failed"] = out["failed"].(int) + 1
					row["status"] = "exception"
					row["error"] = fmt.Sprintf("%v", r)
				}
			}()
			for _, lib := range libs {
				lib.Retain(taskIDs[:i])
			}
			before := map[string]int{}
			for mode, lib := range libs {
				before[mode] = len(lib.Entries())
			}
			r, err := RunTask(tid, k, adapter, prop, runsRoot, modes, seed, tag, nil, libs, selectorProp, poolPolicy)
			if err != nil {
				out["failed"] = out["failed"].(int) + 1
				row["status"] = "exception"
				row["error"] = err.Error()
				return
			}
			if r.Status == "ok" || r.Status == "skipped" {
				out["done"] = out["done"].(int) + 1
				row["status"] = r.Status
				row["library_entries_before"] = before
			} else {
				out["failed"] = out["failed"].(int) + 1
				row["status"] = r.Status
				errText := r.Status
				if len(r.Errors) > 0 {
					errText = strings.Join(r.Errors, "; ")
				}
				row["error"] = errText
				row["library_entries_before"] = before
			}
		}()
		tasks = append(tasks, row)
		out["tasks"] = tasks
		errText := ""
		if e, ok := row["error"].(string); ok && e != "" {
			errText = "  :: " + e
		}
		fmt.Printf("  [%s] %d/%d %-12v %s%s\n", domain, i+1, len(taskIDs), row["status"], tid, errText)
	}
	return out
}

// TaskStream resolves the ordered task stream for execution, previews, and
// resume identity.
func TaskStream(adapter model.BenchmarkAdapter, split string, seed *int, onlyDomains, onlyTasks []string, maxTasks *int) (map[string][]string, error) {
	byDomain := map[string][]string{}
	for _, t := range adapter.Tasks(split) {
		d := adapter.DomainOf(t)
		byDomain[d] = append(byDomain[d], t)
	}
	if len(onlyDomains) > 0 {
		keep := map[string]bool{}
		for _, d := range onlyDomains {
			keep[d] = true
		}
		var missing []string
		for d := range keep {
			if _, ok := byDomain[d]; !ok {
				missing = append(missing, d)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			keys := make([]string, 0, len(byDomain))
			for d := range byDomain {
				keys = append(keys, d)
			}
			sort.Strings(keys)
			return nil, fmt.Errorf("only_domains names unknown domain(s) %v; split %q has %v", missing, split, keys)
		}
		filtered := map[string][]string{}
		for d, v := range byDomain {
			if keep[d] {
				filtered[d] = v
			}
		}
		byDomain = filtered
	}
	if len(onlyTasks) > 0 {
		wanted := map[string]bool{}
		for _, t := range onlyTasks {
			wanted[t] = true
		}
		have := map[string]bool{}
		for _, v := range byDomain {
			for _, t := range v {
				have[t] = true
			}
		}
		var missing []string
		for t := range wanted {
			if !have[t] {
				missing = append(missing, t)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			return nil, fmt.Errorf("only_tasks names unknown task id(s) %v for split %q", missing, split)
		}
	}
	if maxTasks != nil && *maxTasks < 1 {
		return nil, fmt.Errorf("max_tasks must be positive, got %d", *maxTasks)
	}
	stream, err := StreamOrder(byDomain, seed, referenceDomainOrder(adapter, byDomain))
	if err != nil {
		return nil, err
	}
	ordered := map[string][]string{}
	onlySet := map[string]bool{}
	for _, t := range onlyTasks {
		onlySet[t] = true
	}
	for _, p := range stream {
		if len(onlySet) > 0 && !onlySet[p.Task] {
			continue
		}
		if maxTasks != nil && len(ordered[p.Domain]) >= *maxTasks {
			continue
		}
		ordered[p.Domain] = append(ordered[p.Domain], p.Task)
	}
	return ordered, nil
}

// RunSweep runs domains concurrently, preserving task order after stream
// filters are applied.
func RunSweep(k int, adapter model.BenchmarkAdapter, prop model.Proposer, runsRoot, libraryRoot, split string, modes []string, seed *int, tag string, domainParallel int, onlyDomains []string, selectorProp model.Proposer, poolPolicy string, maxTasks *int, onlyTasks []string) (map[string]any, error) {
	orderedTasks, err := TaskStream(adapter, split, seed, onlyDomains, onlyTasks, maxTasks)
	if err != nil {
		return nil, err
	}
	order := make([]string, 0, len(orderedTasks))
	for d := range orderedTasks {
		order = append(order, d)
	}
	sort.Strings(order)

	started := time.Now().UTC().Format(time.RFC3339Nano)
	selector := selectorFor(adapter, prop, selectorProp)
	rows := make([]map[string]any, 0, len(order))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, max(1, domainParallel))
	for _, d := range order {
		wg.Add(1)
		go func(d string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var row map[string]any
			func() {
				defer func() {
					if r := recover(); r != nil {
						row = map[string]any{"domain": d, "error": fmt.Sprintf("%v", r)}
					}
				}()
				row = RunDomain(d, orderedTasks[d], k, adapter, prop, runsRoot, libraryRoot, modes, seed, tag, selector, poolPolicy)
			}()
			mu.Lock()
			rows = append(rows, row)
			mu.Unlock()
		}(d)
	}
	wg.Wait()
	sort.Slice(rows, func(i, j int) bool {
		di, _ := rows[i]["domain"].(string)
		dj, _ := rows[j]["domain"].(string)
		return di < dj
	})
	return map[string]any{
		"benchmark":    adapter.Spec().Name,
		"substrate":    adapter.Substrate().Name(),
		"k":            k,
		"modes":        modes,
		"seed":         seed,
		"tag":          tag,
		"domain_order": order,
		"max_tasks":    maxTasks,
		"only_tasks":   onlyTasks,
		"started_at":   started,
		"finished_at":  time.Now().UTC().Format(time.RFC3339Nano),
		"n_domains":    len(order),
		"domains":      rows,
	}, nil
}

// --- helpers ---

func anySlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	if s, ok := v.([]string); ok {
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out
	}
	return nil
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
