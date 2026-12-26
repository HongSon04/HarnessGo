// Package recursion ports harness2/core/recursion.py: parallel and sequential
// task-level recursion.
//
// Each mode schedules 4k rollouts and 3k improvement stages, including shared
// base executions. Invalid proposals receive one retry before inheriting the
// current harness.
package recursion

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/HongSon04/HarnessGo/v2/internal/context"
	"github.com/HongSon04/HarnessGo/v2/internal/ledger"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/prompts"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// StageAttempts is the number of tries one improvement stage gets.
const StageAttempts = 2

// TransportAttempts is the per-call transport retry count.
const TransportAttempts = model.TransportTrys

// PhaseWidth is the default concurrency width.
const PhaseWidth = model.PhaseWidth

// Stage is an improvement stage, including retries, its harness, and decision
// notes.
type Stage struct {
	Label           string
	Dim             string
	Tree            model.Tree
	KeptBase        bool
	FellBack        bool
	Error           string
	USD             float64
	Attempts        int
	Cached          bool
	Notes           string
	ExecutionFailed bool
}

// ModeResult is everything one recursion mode produced for one task.
type ModeResult struct {
	Mode       string
	TaskID     string
	K          int
	Stages     []Stage
	Trees      map[string]model.Tree
	Rollouts   map[string]model.RunView
	Finals     []string
	Ledger     *ledger.Ledger
	Similarity map[string]any
	Errors     []string
}

// OK reports whether the mode produced finals and recorded no error.
func (m *ModeResult) OK() bool {
	if len(m.Finals) == 0 || len(m.Errors) > 0 {
		return false
	}
	for _, s := range m.Stages {
		if s.ExecutionFailed {
			return false
		}
	}
	return true
}

// FellBack lists the stages that fell back to the fallback harness.
func (m *ModeResult) FellBack() []string {
	out := []string{}
	for _, s := range m.Stages {
		if s.FellBack {
			out = append(out, s.Label)
		}
	}
	return out
}

// ToDict renders the mode result as a JSON-friendly map.
func (m *ModeResult) ToDict() map[string]any {
	stages := make([]map[string]any, 0, len(m.Stages))
	keptBase := []string{}
	for _, s := range m.Stages {
		if s.KeptBase {
			keptBase = append(keptBase, s.Label)
		}
		errText := truncateRunes(s.Error, 400)
		stages = append(stages, map[string]any{
			"label":            s.Label,
			"dim":              s.Dim,
			"fell_back":        s.FellBack,
			"kept_base":        s.KeptBase,
			"execution_failed": s.ExecutionFailed,
			"attempts":         s.Attempts,
			"usd":              s.USD,
			"cached":           s.Cached,
			"notes":            s.Notes,
			"error":            errText,
		})
	}
	var led any
	if m.Ledger != nil {
		led = m.Ledger.ToDict()
	}
	return map[string]any{
		"mode":       m.Mode,
		"task_id":    m.TaskID,
		"k":          m.K,
		"finals":     m.Finals,
		"ok":         m.OK(),
		"fell_back":  m.FellBack(),
		"kept_base":  keptBase,
		"stages":     stages,
		"similarity": m.Similarity,
		"ledger":     led,
		"errors":     m.Errors,
	}
}

var notesRe = regexp.MustCompile(`(?s)<notes>(.*?)</notes>`)

func acceptTree(surface model.SurfaceSpec, adapter model.BenchmarkAdapter, newTree, fallbackTree model.Tree, label string) (bool, string) {
	triggered := tree.Autotrigger(surface, newTree, 0)
	if len(triggered) > 0 {
		fmt.Printf("  [%s] auto-triggered skill(s): %s\n", label, strings.Join(triggered, ", "))
	}
	changed := tree.DiffSummary(surface, fallbackTree, newTree)
	kept := len(anySlice(changed["added"])) == 0 && len(anySlice(changed["removed"])) == 0 && len(anySlice(changed["modified"])) == 0
	reserved := map[string]bool{}
	for k, v := range model.ReservedScripts {
		reserved[k] = v
	}
	for _, s := range adapter.Spec().ReservedScripts {
		reserved[s] = true
	}
	if _, err := tree.Validate(surface, newTree, tree.ValidateOptions{
		AllowSubagents:  adapter.Spec().AllowSubagents,
		ReservedScripts: reserved,
	}); err != nil {
		return kept, err.Error()
	}
	if err := adapter.ValidateTree(newTree); err != nil {
		return kept, err.Error()
	}
	if err := context.AssertTreeHasNoGraderVerdicts(newTree); err != nil {
		return kept, err.Error()
	}
	return kept, ""
}

// StageRequest carries the inputs of one improvement stage.
type StageRequest struct {
	Label      string
	Dim        string
	Job        string
	Fallback   model.Tree
	Adapter    model.BenchmarkAdapter
	Prop       model.Proposer
	CtxDir     string
	TaskID     string
	Rollouts   []model.RunView
	HarnessDir string
	LibraryDir string
	Pool       []context.PoolEntry
	Decisions  map[string]string
}

func runStage(req StageRequest) Stage {
	surface := req.Adapter.Substrate().Surface()
	ctxDir := filepath.Join(req.CtxDir, req.Label)
	evidence, err := context.Build(ctxDir, req.Adapter, req.TaskID, req.Rollouts, context.BuildOptions{
		HarnessDir: req.HarnessDir,
		LibraryDir: req.LibraryDir,
		Pool:       req.Pool,
		Decisions:  req.Decisions,
	})
	if err != nil {
		return Stage{
			Label:    req.Label,
			Dim:      req.Dim,
			Tree:     cloneTree(req.Fallback),
			FellBack: true,
			Error:    fmt.Sprintf("could not build evidence: %v", err),
		}
	}
	mission := context.Mission(evidence, req.Job)

	errText := ""
	spentUSD := 0.0
	spentCalls := 0
	allCached := true
	executionFailed := false
	for attempt := 1; attempt <= StageAttempts; attempt++ {
		callMission := mission
		if errText != "" {
			callMission = mission + "\n\n# YOUR PREVIOUS ATTEMPT WAS REJECTED\n\n" + errText + "\n\nFix it in `context/harness/` and reply again."
		}
		reply, callErr := req.Prop.Call(callMission, evidence.Root, fmt.Sprintf("%s.a%d", req.Label, attempt), model.CallOptions{
			Harvest:     "context/harness",
			MaxAttempts: TransportAttempts,
		})
		if callErr != nil {
			errText = callErr.Error()
			executionFailed = true
			if pe, ok := callErr.(*proposer.ProposerError); ok {
				spentCalls += pe.Attempts
				if pe.Attempts == 0 {
					spentCalls += TransportAttempts
				}
				spentUSD += pe.CostUSD
			} else {
				spentCalls += TransportAttempts
			}
			allCached = false
			break
		}
		spentUSD += reply.CostUSD
		if !reply.Cached {
			a := reply.Attempts
			if a < 1 {
				a = 1
			}
			spentCalls += a
		}
		allCached = allCached && reply.Cached

		if reply.Workspace == "" {
			errText = "the harness directory did not come back from the session; edit the files in `context/harness/` in place"
			continue
		}
		var rejected []string
		newTree, _ := tree.ReadTree(surface, reply.Workspace, &rejected)
		if len(newTree) == 0 {
			errText = "`context/harness/` came back empty -- edit the files, do not delete them all"
			continue
		}
		if len(rejected) > 0 {
			shown := rejected
			if len(shown) > 6 {
				shown = shown[:6]
			}
			errText = "these files are off the editable surface and were not applied: " + strings.Join(shown, ", ") +
				". Component names must be lowercase letters, digits, `_` or `-` (e.g. `" + surface.SkillDir + "/doc_review/SKILL.md`, `scripts/check_totals.py`)."
			_, _ = tree.WriteTree(surface, newTree, filepath.Join(evidence.Root, "harness"), true)
			continue
		}
		kept, acceptErr := acceptTree(surface, req.Adapter, newTree, req.Fallback, req.Label)
		if acceptErr != "" {
			errText = acceptErr
			_, _ = tree.WriteTree(surface, newTree, filepath.Join(evidence.Root, "harness"), true)
			continue
		}
		notes := strings.TrimSpace(reply.Text)
		if m := notesRe.FindStringSubmatch(reply.Text); m != nil {
			notes = strings.TrimSpace(m[1])
		}
		return Stage{
			Label:    req.Label,
			Dim:      req.Dim,
			Tree:     newTree,
			KeptBase: kept,
			USD:      spentUSD,
			Attempts: spentCalls,
			Cached:   allCached,
			Notes:    notes,
		}
	}
	errOut := truncateRunes(errText, 400)
	return Stage{
		Label:           req.Label,
		Dim:             req.Dim,
		Tree:            cloneTree(req.Fallback),
		FellBack:        true,
		Error:           errOut,
		USD:             spentUSD,
		Attempts:        spentCalls,
		Cached:          allCached,
		ExecutionFailed: executionFailed,
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func recordSessions(led *ledger.Ledger, stages []Stage) {
	for _, s := range stages {
		led.Session(s.Label, s.USD, s.Cached, s.Attempts)
	}
}

type treeItem struct {
	Label string
	Tree  model.Tree
}

func roll(adapter model.BenchmarkAdapter, led *ledger.Ledger, taskID, label string, t model.Tree, runIDOf func(string) string, workDir string, record bool) model.RunView {
	harnessDir := ""
	if t != nil {
		harnessDir, _ = tree.WriteTree(adapter.Substrate().Surface(), t, filepath.Join(workDir, "harnesses", label), true)
	}
	runID := runIDOf(label)
	rd, err := adapter.Execute(taskID, strPtr(harnessDir), runID, 0)
	rv := model.RunView{Label: label, RunID: runID}
	if err != nil {
		rv.RunDir = filepath.Join(workDir, "missing")
		rv.Error = err.Error()
	} else {
		rv.RunDir = rd
		exists := pathExists(rd)
		rv.OK = exists
		rv.Delivered = exists && adapter.Delivered(rd)
		if !exists {
			rv.Error = "adapter returned a missing run directory"
		}
	}
	if record {
		led.Rollout(label, 0, false)
	}
	if err := plugin.EmitDefault(plugin.EventAfterRollout, map[string]any{
		"task_id": taskID,
		"label":   label,
		"ok":      rv.OK,
		"run_id":  rv.RunID,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "warning: hook %s: %v\n", plugin.EventAfterRollout, err)
	}
	return rv
}

func rollMany(adapter model.BenchmarkAdapter, led *ledger.Ledger, taskID string, items []treeItem, runIDOf func(string) string, workDir string, width int) map[string]model.RunView {
	out := map[string]model.RunView{}
	if len(items) == 0 {
		return out
	}
	n := width
	if n < 1 {
		n = 1
	}
	if n > len(items) {
		n = len(items)
	}
	if n == 1 {
		for _, it := range items {
			out[it.Label] = roll(adapter, led, taskID, it.Label, it.Tree, runIDOf, workDir, true)
		}
		return out
	}
	results := make([]model.RunView, len(items))
	var wg sync.WaitGroup
	sem := make(chan struct{}, n)
	for i, it := range items {
		wg.Add(1)
		go func(i int, it treeItem) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = roll(adapter, led, taskID, it.Label, it.Tree, runIDOf, workDir, false)
		}(i, it)
	}
	wg.Wait()
	for i, it := range items {
		led.Rollout(it.Label, 0, false)
		out[it.Label] = results[i]
	}
	return out
}

// RunParallel is WIDTH: 2k iid candidates from shared evidence, then k
// INDEPENDENT compositions.
func RunParallel(taskID string, k int, base []model.RunView, adapter model.BenchmarkAdapter, prop model.Proposer, workDir string, runIDOf func(string) string, baseTree model.Tree, libraryDir string, proposeWorkers, rolloutWorkers int) *ModeResult {
	surface := adapter.Substrate().Surface()
	led := &ledger.Ledger{Mode: "agg", TaskID: taskID, K: k}
	for _, r := range base {
		led.Rollout(r.Label, 0, false)
	}
	result := &ModeResult{Mode: "agg", TaskID: taskID, K: k, Ledger: led, Trees: map[string]model.Tree{}, Rollouts: map[string]model.RunView{}}
	for _, r := range base {
		result.Rollouts[r.Label] = r
	}
	ctxDir := filepath.Join(workDir, "context")
	bp := resolvePrompts(adapter, taskID)
	baseDir, _ := tree.WriteTree(surface, baseTree, filepath.Join(workDir, "harnesses", "base"), true)

	type spec struct {
		label string
		dim   string
		index int
	}
	var specs []spec
	for i := 1; i <= k; i++ {
		for _, d := range []string{"INV", "DOM"} {
			specs = append(specs, spec{fmt.Sprintf("%s%d", strings.ToLower(d), i), d, i})
		}
	}
	stages := runStagesParallel(specs, proposeWorkers, func(s spec) Stage {
		job, _ := prompts.Propose(bp, s.dim, surface, prompts.ProposeOptions{K: k, Index: s.index})
		return runStage(StageRequest{
			Label: s.label, Dim: s.dim, Job: job, Fallback: baseTree,
			Adapter: adapter, Prop: prop, CtxDir: ctxDir, TaskID: taskID,
			Rollouts: base, HarnessDir: baseDir, LibraryDir: libraryDir,
		})
	})
	recordSessions(led, stages)
	for _, st := range stages {
		result.Stages = append(result.Stages, st)
		result.Trees[st.Label] = st.Tree
	}
	items := make([]treeItem, 0, len(stages))
	for _, st := range stages {
		items = append(items, treeItem{st.Label, st.Tree})
	}
	for lbl, rv := range rollMany(adapter, led, taskID, items, runIDOf, workDir, rolloutWorkers) {
		result.Rollouts[lbl] = rv
	}

	var poolEv []context.PoolEntry
	for _, st := range stages {
		rv := result.Rollouts[st.Label]
		poolEv = append(poolEv, context.PoolEntry{Label: st.Label, Dir: filepath.Join(workDir, "harnesses", st.Label), Run: &rv})
	}
	decisions := map[string]string{}
	for _, st := range stages {
		notes := st.Notes
		if notes == "" {
			notes = st.Error
		}
		decisions[st.Label] = notes
	}
	var aggSpecs []spec
	for i := 1; i <= k; i++ {
		aggSpecs = append(aggSpecs, spec{fmt.Sprintf("agg%d", i), "AGG", i})
	}
	aggs := runStagesParallel(aggSpecs, proposeWorkers, func(s spec) Stage {
		job, _ := prompts.Aggregate(bp, surface, k, s.index)
		return runStage(StageRequest{
			Label: s.label, Dim: "AGG", Job: job, Fallback: baseTree,
			Adapter: adapter, Prop: prop, CtxDir: ctxDir, TaskID: taskID,
			Rollouts: base, HarnessDir: baseDir, LibraryDir: libraryDir,
			Pool: poolEv, Decisions: decisions,
		})
	})
	recordSessions(led, aggs)
	for _, st := range aggs {
		result.Stages = append(result.Stages, st)
		result.Trees[st.Label] = st.Tree
		result.Finals = append(result.Finals, st.Label)
	}
	aggItems := make([]treeItem, 0, len(aggs))
	for _, st := range aggs {
		aggItems = append(aggItems, treeItem{st.Label, st.Tree})
	}
	for lbl, rv := range rollMany(adapter, led, taskID, aggItems, runIDOf, workDir, rolloutWorkers) {
		result.Rollouts[lbl] = rv
	}
	aggTrees := map[string]model.Tree{}
	for _, st := range aggs {
		aggTrees[st.Label] = st.Tree
	}
	result.Similarity = tree.Diversity(aggTrees)
	if err := led.AssertIdentity(); err != nil {
		result.Errors = append(result.Errors, err.Error())
	}
	return result
}

// RunSequential is DEPTH: k nested passes over the same shared base evidence.
func RunSequential(taskID string, k int, base []model.RunView, adapter model.BenchmarkAdapter, prop model.Proposer, workDir string, runIDOf func(string) string, baseTree model.Tree, libraryDir string, proposeWorkers, rolloutWorkers int) *ModeResult {
	surface := adapter.Substrate().Surface()
	led := &ledger.Ledger{Mode: "seq", TaskID: taskID, K: k}
	for _, r := range base {
		led.Rollout(r.Label, 0, false)
	}
	result := &ModeResult{Mode: "seq", TaskID: taskID, K: k, Ledger: led, Trees: map[string]model.Tree{}, Rollouts: map[string]model.RunView{}}
	for _, r := range base {
		result.Rollouts[r.Label] = r
	}
	ctxDir := filepath.Join(workDir, "context")
	bp := resolvePrompts(adapter, taskID)

	currentHarness := cloneTree(baseTree)
	var history []context.PoolEntry
	for t := 1; t <= k; t++ {
		currentLabel := "base"
		if t > 1 {
			currentLabel = fmt.Sprintf("c%d", t-1)
		}
		currentDir, _ := tree.WriteTree(surface, currentHarness, filepath.Join(workDir, "harnesses", currentLabel), true)
		type spec struct {
			label string
			dim   string
		}
		specs := []spec{{fmt.Sprintf("inv%d", t), "INV"}, {fmt.Sprintf("dom%d", t), "DOM"}}
		stages := runStagesParallel(specs, proposeWorkers, func(s spec) Stage {
			opts := prompts.ProposeOptions{K: k, Index: t}
			if k > 1 {
				rt := t
				opts.RoundT = &rt
			}
			job, _ := prompts.Propose(bp, s.dim, surface, opts)
			decisions := map[string]string{}
			for _, st := range result.Stages {
				notes := st.Notes
				if notes == "" {
					notes = st.Error
				}
				decisions[st.Label] = notes
			}
			return runStage(StageRequest{
				Label: s.label, Dim: s.dim, Job: job, Fallback: currentHarness,
				Adapter: adapter, Prop: prop, CtxDir: ctxDir, TaskID: taskID,
				Rollouts: base, HarnessDir: currentDir, LibraryDir: libraryDir,
				Pool: history, Decisions: decisions,
			})
		})
		recordSessions(led, stages)
		for _, st := range stages {
			result.Stages = append(result.Stages, st)
			result.Trees[st.Label] = st.Tree
		}
		items := make([]treeItem, 0, len(stages))
		for _, st := range stages {
			items = append(items, treeItem{st.Label, st.Tree})
		}
		for lbl, rv := range rollMany(adapter, led, taskID, items, runIDOf, workDir, rolloutWorkers) {
			result.Rollouts[lbl] = rv
		}
		roundPool := append([]context.PoolEntry{}, history...)
		for _, st := range stages {
			rv := result.Rollouts[st.Label]
			roundPool = append(roundPool, context.PoolEntry{Label: st.Label, Dir: filepath.Join(workDir, "harnesses", st.Label), Run: &rv})
		}
		ck := fmt.Sprintf("c%d", t)
		var compJob string
		if k == 1 {
			compJob, _ = prompts.Aggregate(bp, surface, 1, 1)
		} else {
			compJob, _ = prompts.ComposeRound(bp, surface, t, k)
		}
		decisions := map[string]string{}
		for _, st := range result.Stages {
			notes := st.Notes
			if notes == "" {
				notes = st.Error
			}
			decisions[st.Label] = notes
		}
		comp := runStage(StageRequest{
			Label: ck, Dim: "COMPOSE", Job: compJob, Fallback: currentHarness,
			Adapter: adapter, Prop: prop, CtxDir: ctxDir, TaskID: taskID,
			Rollouts: base, HarnessDir: currentDir, LibraryDir: libraryDir,
			Pool: roundPool, Decisions: decisions,
		})
		recordSessions(led, []Stage{comp})
		result.Stages = append(result.Stages, comp)
		result.Trees[ck] = comp.Tree
		result.Rollouts[ck] = roll(adapter, led, taskID, ck, comp.Tree, runIDOf, workDir, true)

		rv := result.Rollouts[ck]
		history = append(roundPool, context.PoolEntry{Label: ck, Dir: filepath.Join(workDir, "harnesses", ck), Run: &rv})
		currentHarness = comp.Tree
	}
	for i := 1; i <= k; i++ {
		result.Finals = append(result.Finals, fmt.Sprintf("c%d", i))
	}
	if err := led.AssertIdentity(); err != nil {
		result.Errors = append(result.Errors, err.Error())
	}
	return result
}

// RunMode dispatches on the on-disk mode token: "agg" (parallel) or "seq"
// (sequential).
func RunMode(mode string, taskID string, k int, base []model.RunView, adapter model.BenchmarkAdapter, prop model.Proposer, workDir string, runIDOf func(string) string, baseTree model.Tree, libraryDir string) (*ModeResult, error) {
	switch mode {
	case "agg":
		return RunParallel(taskID, k, base, adapter, prop, workDir, runIDOf, baseTree, libraryDir, PhaseWidth, PhaseWidth), nil
	case "seq":
		return RunSequential(taskID, k, base, adapter, prop, workDir, runIDOf, baseTree, libraryDir, 2, PhaseWidth), nil
	}
	return nil, fmt.Errorf("unknown mode %q; the method has exactly two: 'agg' (parallel) and 'seq' (sequential)", mode)
}

// --- helpers ---

func runStagesParallel[T any](specs []T, workers int, fn func(T) Stage) []Stage {
	out := make([]Stage, len(specs))
	if len(specs) == 0 {
		return out
	}
	n := workers
	if n < 1 {
		n = 1
	}
	if n > len(specs) {
		n = len(specs)
	}
	if n == 1 {
		for i, s := range specs {
			out[i] = fn(s)
		}
		return out
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, n)
	for i, s := range specs {
		wg.Add(1)
		go func(i int, s T) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = fn(s)
		}(i, s)
	}
	wg.Wait()
	return out
}

func resolvePrompts(adapter model.BenchmarkAdapter, taskID string) model.BenchPrompts {
	if p, ok := adapter.(model.PromptsProvider); ok {
		return p.PromptsFor(taskID)
	}
	return adapter.Spec().Prompts
}

func cloneTree(t model.Tree) model.Tree {
	out := make(model.Tree, len(t))
	for k, v := range t {
		out[k] = v
	}
	return out
}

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

func strPtr(s string) *string { return &s }

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
