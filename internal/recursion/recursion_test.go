package recursion

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/ledger"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
)

type fakeSub struct {
	surface model.SurfaceSpec
}

func (s *fakeSub) Name() string                                            { return "fake" }
func (s *fakeSub) Surface() model.SurfaceSpec                              { return s.surface }
func (s *fakeSub) Materialise(string, model.BenchSpec, map[string]string) (model.Install, error) {
	return model.Install{}, nil
}
func (s *fakeSub) Execute(string, model.Install, []string, int) ([]string, error) {
	return nil, nil
}
func (s *fakeSub) ReadTrajectory(string, int, int, int) (string, error) { return "", nil }
func (s *fakeSub) Preflight() error                                     { return nil }

type fakeAdapter struct {
	spec        *model.BenchSpec
	sub         *fakeSub
	workRoot    string
	validateErr error
	execFn      func(taskID string, harnessDir *string, runID string) (string, error)
	delivered   bool
}

func newFakeAdapter(t *testing.T) *fakeAdapter {
	t.Helper()
	root := t.TempDir()
	return &fakeAdapter{
		spec: &model.BenchSpec{
			Name: "fake-bench",
			Prompts: model.BenchPrompts{
				Work:                 "solve a synthetic task",
				DomainWord:           "domain",
				DeliverableWord:      "deliverable",
				PromptPack:           "adapt",
				SelectionConformance: "full",
			},
			LeakGlobs:       []string{"answer.key"},
			ReservedScripts: []string{"custom_reserved.py"},
			ObsTrunc:        200,
		},
		sub: &fakeSub{
			surface: model.SurfaceSpec{
				Name:            "fake",
				AlwaysOn:        []string{"systemprompt.md"},
				AlwaysOnMax:     4000,
				SkillDir:        "skills",
				AutotriggerFile: "systemprompt.md",
				TriggerLine:     "Use skill {name}",
			},
		},
		workRoot:  root,
		delivered: true,
	}
}

func (a *fakeAdapter) Spec() *model.BenchSpec     { return a.spec }
func (a *fakeAdapter) Substrate() model.Substrate { return a.sub }
func (a *fakeAdapter) Tasks(string) []string      { return []string{"t1"} }
func (a *fakeAdapter) DomainOf(string) string     { return "dom" }
func (a *fakeAdapter) TaskPrompt(string) string   { return "task prompt" }
func (a *fakeAdapter) BaseHarness() string        { return filepath.Join(a.workRoot, "base") }
func (a *fakeAdapter) ValidateTree(model.Tree) error {
	return a.validateErr
}
func (a *fakeAdapter) Score(string, string) (map[string]any, error) { return nil, nil }
func (a *fakeAdapter) Delivered(string) bool                        { return a.delivered }
func (a *fakeAdapter) Trajectory(runDir string, _ int) string {
	data, _ := os.ReadFile(filepath.Join(runDir, "traj.md"))
	return string(data)
}
func (a *fakeAdapter) DeliverableText(runDir string) string {
	data, _ := os.ReadFile(filepath.Join(runDir, "deliv.md"))
	return string(data)
}
func (a *fakeAdapter) Execute(taskID string, harnessDir *string, runID string, _ int) (string, error) {
	if a.execFn != nil {
		return a.execFn(taskID, harnessDir, runID)
	}
	rd := filepath.Join(a.workRoot, "runs", runID)
	if err := os.MkdirAll(rd, 0o755); err != nil {
		return "", err
	}
	sp := ""
	if harnessDir != nil && *harnessDir != "" {
		b, _ := os.ReadFile(filepath.Join(*harnessDir, "systemprompt.md"))
		sp = string(b)
	}
	_ = os.WriteFile(filepath.Join(rd, "traj.md"), []byte("ran "+runID+" with "+strings.TrimSpace(sp)), 0o644)
	_ = os.WriteFile(filepath.Join(rd, "deliv.md"), []byte("out "+runID), 0o644)
	return rd, nil
}

type promptOverrideAdapter struct {
	*fakeAdapter
	override model.BenchPrompts
}

func (p *promptOverrideAdapter) PromptsFor(string) model.BenchPrompts { return p.override }

type fakeProposer struct {
	mu       sync.Mutex
	calls    []string
	missions []string
	fn       func(mission, contextDir, label string, opts model.CallOptions) (model.Reply, error)
}

func (p *fakeProposer) Call(mission, contextDir, label string, opts model.CallOptions) (model.Reply, error) {
	p.mu.Lock()
	p.calls = append(p.calls, label)
	p.missions = append(p.missions, mission)
	p.mu.Unlock()
	return p.fn(mission, contextDir, label, opts)
}

func TestModeResultMethodsAndHelpers(t *testing.T) {
	longErr := strings.Repeat("é", 450)
	mr := &ModeResult{
		Mode:   "agg",
		TaskID: "t1",
		K:      1,
		Finals: []string{"agg1"},
		Stages: []Stage{
			{Label: "inv1", Dim: "INV", KeptBase: true, USD: 0.1, Attempts: 1, Notes: "kept"},
			{Label: "dom1", Dim: "DOM", FellBack: true, Error: longErr, USD: 0.2, Attempts: 2},
		},
		Ledger: &ledger.Ledger{Mode: "agg", TaskID: "t1", K: 1},
	}
	if !mr.OK() {
		t.Fatal("expected OK=true")
	}
	if fb := mr.FellBack(); len(fb) != 1 || fb[0] != "dom1" {
		t.Fatalf("unexpected FellBack: %v", fb)
	}
	d := mr.ToDict()
	if d["ok"] != true || d["ledger"] == nil {
		t.Fatalf("unexpected ToDict: %+v", d)
	}
	stages := d["stages"].([]map[string]any)
	errText := stages[1]["error"].(string)
	if len([]rune(errText)) != 400 {
		t.Fatalf("expected error truncated to 400 runes, got %d", len([]rune(errText)))
	}

	// Failure conditions for OK().
	noFinals := &ModeResult{Stages: mr.Stages}
	if noFinals.OK() {
		t.Fatal("expected OK=false with no finals")
	}
	withErr := &ModeResult{Finals: []string{"agg1"}, Errors: []string{"bad ledger"}}
	if withErr.OK() {
		t.Fatal("expected OK=false with errors")
	}
	execFail := &ModeResult{Finals: []string{"agg1"}, Stages: []Stage{{ExecutionFailed: true}}}
	if execFail.OK() {
		t.Fatal("expected OK=false with ExecutionFailed stage")
	}
	nilLedger := (&ModeResult{}).ToDict()
	if nilLedger["ledger"] != nil {
		t.Fatalf("expected untyped nil ledger in ToDict, got %#v", nilLedger["ledger"])
	}

	if got := truncateRunes("héllo", 0); got != "" {
		t.Fatalf("truncateRunes(0) = %q", got)
	}
	if got := truncateRunes("héllo", 2); got != "hé" {
		t.Fatalf("truncateRunes(2) = %q", got)
	}
	if got := truncateRunes("héllo", 10); got != "héllo" {
		t.Fatalf("truncateRunes(10) = %q", got)
	}

	orig := model.Tree{"a": "1"}
	cp := cloneTree(orig)
	cp["a"] = "2"
	if orig["a"] != "1" {
		t.Fatal("cloneTree mutated original")
	}
	if got := anySlice([]any{"x"}); len(got) != 1 || got[0] != "x" {
		t.Fatalf("anySlice([]any) = %v", got)
	}
	if got := anySlice([]string{"y"}); len(got) != 1 || got[0] != "y" {
		t.Fatalf("anySlice([]string) = %v", got)
	}
	if got := anySlice(123); got != nil {
		t.Fatalf("anySlice(123) = %v", got)
	}

	// resolvePrompts with and without PromptsProvider.
	a := newFakeAdapter(t)
	if got := resolvePrompts(a, "t1"); got.Work != "solve a synthetic task" {
		t.Fatalf("unexpected default prompts: %+v", got)
	}
	pa := &promptOverrideAdapter{fakeAdapter: a, override: model.BenchPrompts{Work: "override"}}
	if got := resolvePrompts(pa, "t1"); got.Work != "override" {
		t.Fatalf("unexpected override prompts: %+v", got)
	}

	// runStagesParallel edge cases + order preservation.
	if res := runStagesParallel([]int{}, 2, func(i int) Stage { return Stage{} }); len(res) != 0 {
		t.Fatalf("expected empty slice, got %d", len(res))
	}
	gotSeq := runStagesParallel([]int{1, 2, 3}, 0, func(i int) Stage { return Stage{Label: fmt.Sprintf("s%d", i)} })
	if gotSeq[0].Label != "s1" || gotSeq[2].Label != "s3" {
		t.Fatalf("unexpected sequential order: %+v", gotSeq)
	}
	gotPar := runStagesParallel([]int{1, 2, 3}, 10, func(i int) Stage { return Stage{Label: fmt.Sprintf("p%d", i)} })
	if gotPar[0].Label != "p1" || gotPar[1].Label != "p2" || gotPar[2].Label != "p3" {
		t.Fatalf("unexpected parallel order: %+v", gotPar)
	}
	if pathExists(filepath.Join(t.TempDir(), "nope")) {
		t.Fatal("expected pathExists=false")
	}
	if !pathExists(a.workRoot) {
		t.Fatal("expected pathExists=true")
	}
}

func TestAcceptTree(t *testing.T) {
	a := newFakeAdapter(t)
	base := model.Tree{"systemprompt.md": "base"}

	kept, err := acceptTree(a.sub.surface, a, cloneTree(base), base, "s1")
	if !kept || err != "" {
		t.Fatalf("expected kept=true err='', got %v %q", kept, err)
	}

	kept, err = acceptTree(a.sub.surface, a, model.Tree{"systemprompt.md": "changed"}, base, "s1")
	if kept || err != "" {
		t.Fatalf("expected kept=false err='', got %v %q", kept, err)
	}

	// Reserved script referenced without shipping is allowed; unshipped non-reserved script is rejected.
	_, err = acceptTree(a.sub.surface, a, model.Tree{"systemprompt.md": "run python scripts/custom_reserved.py"}, base, "s1")
	if err != "" {
		t.Fatalf("expected adapter-reserved script reference to be allowed, got %q", err)
	}
	_, err = acceptTree(a.sub.surface, a, model.Tree{"systemprompt.md": "run python scripts/missing_helper.py"}, base, "s1")
	if err == "" {
		t.Fatal("expected unshipped non-reserved script reference to fail validation")
	}

	// Autotrigger inserts trigger line for an unreferenced skill.
	skillTree := model.Tree{
		"systemprompt.md":         "base",
		"skills/my_skill/SKILL.md": "---\ndescription: Check totals.\n---\nBody\n",
	}
	if _, err := acceptTree(a.sub.surface, a, skillTree, base, "s1"); err != "" {
		t.Fatalf("expected skill tree to pass after autotrigger, got %q", err)
	}

	// Adapter ValidateTree error.
	a.validateErr = errors.New("custom validate failed")
	_, err = acceptTree(a.sub.surface, a, cloneTree(base), base, "s1")
	if err != "custom validate failed" {
		t.Fatalf("expected custom validate error, got %q", err)
	}
	a.validateErr = nil

	// Grader verdict marker rejected.
	_, err = acceptTree(a.sub.surface, a, model.Tree{"systemprompt.md": `"pass_rate": 1.0`}, base, "s1")
	if !strings.Contains(err, "grader-verdict marker") {
		t.Fatalf("expected grader verdict error, got %q", err)
	}
}

func TestRunStageRetriesAndErrors(t *testing.T) {
	a := newFakeAdapter(t)
	baseTree := model.Tree{"systemprompt.md": "base line\n"}
	baseDir := filepath.Join(t.TempDir(), "base")
	_ = os.MkdirAll(baseDir, 0o755)
	_ = os.WriteFile(filepath.Join(baseDir, "systemprompt.md"), []byte("base line\n"), 0o644)

	t.Run("evidence_build_error_falls_back", func(t *testing.T) {
		leakDir := filepath.Join(t.TempDir(), "leak_h")
		_ = os.MkdirAll(leakDir, 0o755)
		_ = os.WriteFile(filepath.Join(leakDir, "answer.key"), []byte("secret"), 0o644)
		st := runStage(StageRequest{
			Label: "inv1", Dim: "INV", Job: "job", Fallback: baseTree,
			Adapter: a, CtxDir: t.TempDir(), TaskID: "t1", HarnessDir: leakDir,
		})
		if !st.FellBack || !strings.Contains(st.Error, "could not build evidence") || st.Tree["systemprompt.md"] != "base line\n" {
			t.Fatalf("unexpected stage result: %+v", st)
		}
	})

	t.Run("empty_workspace_then_valid_notes_extracted", func(t *testing.T) {
		calls := 0
		prop := &fakeProposer{fn: func(mission, contextDir, label string, _ model.CallOptions) (model.Reply, error) {
			calls++
			if calls == 1 {
				return model.Reply{Label: label, Text: "no ws", OK: true, CostUSD: 0.1, Attempts: 1}, nil
			}
			if !strings.Contains(mission, "YOUR PREVIOUS ATTEMPT WAS REJECTED") {
				t.Errorf("expected retry feedback in mission")
			}
			ws := filepath.Join(contextDir, "harness")
			_ = os.WriteFile(filepath.Join(ws, "systemprompt.md"), []byte("edited\n"), 0o644)
			return model.Reply{
				Label: label, Text: "preamble <notes> kept edit </notes> post", OK: true,
				CostUSD: 0.25, Attempts: 1, Workspace: ws,
			}, nil
		}}
		st := runStage(StageRequest{
			Label: "inv1", Dim: "INV", Job: "job", Fallback: baseTree,
			Adapter: a, Prop: prop, CtxDir: t.TempDir(), TaskID: "t1", HarnessDir: baseDir,
		})
		if st.FellBack || st.KeptBase || st.Notes != "kept edit" || st.Attempts != 2 || st.USD != 0.35 || st.Cached {
			t.Fatalf("unexpected retry success stage: %+v", st)
		}
	})

	t.Run("empty_tree_and_off_surface_rejected_fallback", func(t *testing.T) {
		calls := 0
		prop := &fakeProposer{fn: func(_, contextDir, label string, _ model.CallOptions) (model.Reply, error) {
			calls++
			ws := t.TempDir()
			if calls == 2 {
				_ = os.WriteFile(filepath.Join(ws, "systemprompt.md"), []byte("ok\n"), 0o644)
				for i := 0; i < 8; i++ {
					_ = os.WriteFile(filepath.Join(ws, fmt.Sprintf("BAD_%d.txt", i)), []byte("x"), 0o644)
				}
			}
			return model.Reply{Label: label, Text: "reply", OK: true, Workspace: ws, Cached: true}, nil
		}}
		st := runStage(StageRequest{
			Label: "dom1", Dim: "DOM", Job: "job", Fallback: baseTree,
			Adapter: a, Prop: prop, CtxDir: t.TempDir(), TaskID: "t1", HarnessDir: baseDir,
		})
		if !st.FellBack || st.ExecutionFailed || !st.Cached || !strings.Contains(st.Error, "off the editable surface") || strings.Contains(st.Error, "BAD_7.txt") {
			t.Fatalf("unexpected fallback stage: %+v", st)
		}
	})

	t.Run("proposer_error_stops_without_retry", func(t *testing.T) {
		prop := &fakeProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
			return model.Reply{}, &proposer.ProposerError{Message: "api down", Attempts: 0, CostUSD: 0.4}
		}}
		st := runStage(StageRequest{
			Label: "inv1", Dim: "INV", Job: "job", Fallback: baseTree,
			Adapter: a, Prop: prop, CtxDir: t.TempDir(), TaskID: "t1", HarnessDir: baseDir,
		})
		if !st.FellBack || !st.ExecutionFailed || st.Attempts != TransportAttempts || st.USD != 0.4 || len(prop.calls) != 1 {
			t.Fatalf("unexpected ProposerError stage: %+v calls=%d", st, len(prop.calls))
		}

		plainProp := &fakeProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
			return model.Reply{}, errors.New("plain boom")
		}}
		st2 := runStage(StageRequest{
			Label: "inv2", Dim: "INV", Job: "job", Fallback: baseTree,
			Adapter: a, Prop: plainProp, CtxDir: t.TempDir(), TaskID: "t1", HarnessDir: baseDir,
		})
		if !st2.ExecutionFailed || st2.Attempts != TransportAttempts {
			t.Fatalf("unexpected plain error stage: %+v", st2)
		}

		// ProposerError with explicit Attempts > 0 uses that count directly.
		countedProp := &fakeProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
			return model.Reply{}, &proposer.ProposerError{Message: "counted fail", Attempts: 3, CostUSD: 0.9}
		}}
		st3 := runStage(StageRequest{
			Label: "inv2b", Dim: "INV", Job: "job", Fallback: baseTree,
			Adapter: a, Prop: countedProp, CtxDir: t.TempDir(), TaskID: "t1", HarnessDir: baseDir,
		})
		if !st3.ExecutionFailed || st3.Attempts != 3 || st3.USD != 0.9 {
			t.Fatalf("unexpected counted ProposerError stage: %+v", st3)
		}
	})

	t.Run("acceptTree_rejection_retries", func(t *testing.T) {
		calls := 0
		prop := &fakeProposer{fn: func(_, _, label string, _ model.CallOptions) (model.Reply, error) {
			calls++
			ws := t.TempDir()
			if calls == 1 {
				_ = os.WriteFile(filepath.Join(ws, "systemprompt.md"), []byte(`"pass_rate": 1`), 0o644)
			} else {
				_ = os.WriteFile(filepath.Join(ws, "systemprompt.md"), []byte("clean\n"), 0o644)
			}
			return model.Reply{Label: label, Text: "plain note", OK: true, Workspace: ws}, nil
		}}
		st := runStage(StageRequest{
			Label: "inv3", Dim: "INV", Job: "job", Fallback: baseTree,
			Adapter: a, Prop: prop, CtxDir: t.TempDir(), TaskID: "t1", HarnessDir: baseDir,
		})
		if st.FellBack || st.Notes != "plain note" || st.Attempts != 2 {
			t.Fatalf("unexpected acceptTree retry stage: %+v", st)
		}
	})
}

func TestRollAndRollManyEdgeCases(t *testing.T) {
	a := newFakeAdapter(t)
	led := &ledger.Ledger{Mode: "agg", TaskID: "t1", K: 1}
	runIDOf := func(lbl string) string { return "run-" + lbl }
	workDir := t.TempDir()

	if empty := rollMany(a, led, "t1", nil, runIDOf, workDir, 2); len(empty) != 0 {
		t.Fatalf("expected empty map, got %+v", empty)
	}

	a.execFn = func(_ string, _ *string, runID string) (string, error) {
		if strings.Contains(runID, "err") {
			return "", errors.New("exec error")
		}
		if strings.Contains(runID, "missing") {
			return filepath.Join(workDir, "never-created"), nil
		}
		rd := filepath.Join(workDir, runID)
		_ = os.MkdirAll(rd, 0o755)
		return rd, nil
	}
	res := rollMany(a, led, "t1", []treeItem{
		{Label: "ok", Tree: model.Tree{"systemprompt.md": "x"}},
		{Label: "err", Tree: model.Tree{"systemprompt.md": "x"}},
		{Label: "missing", Tree: model.Tree{"systemprompt.md": "x"}},
	}, runIDOf, workDir, 1)
	if !res["ok"].OK || res["err"].OK || res["err"].Error != "exec error" || res["missing"].OK || !strings.Contains(res["missing"].Error, "missing run directory") {
		t.Fatalf("unexpected rollMany results: %+v", res)
	}
	if led.R() != 3 {
		t.Fatalf("expected 3 rollouts recorded, got %d", led.R())
	}
}

func TestRunModeParallelSequentialAndInvalid(t *testing.T) {
	a := newFakeAdapter(t)
	baseTree := model.Tree{"systemprompt.md": "v0\n"}
	editProp := &fakeProposer{fn: func(_, contextDir, label string, _ model.CallOptions) (model.Reply, error) {
		ws := filepath.Join(contextDir, "harness")
		_ = os.WriteFile(filepath.Join(ws, "systemprompt.md"), []byte("edited-"+label+"\n"), 0o644)
		return model.Reply{Label: label, Text: "<notes>note-" + label + "</notes>", OK: true, Attempts: 1, Workspace: ws}, nil
	}}
	runIDOf := func(lbl string) string { return "r-" + lbl }

	// Unknown mode errors.
	if _, err := RunMode("bogus", "t1", 1, nil, a, editProp, t.TempDir(), runIDOf, baseTree, ""); err == nil || !strings.Contains(err.Error(), "unknown mode") {
		t.Fatalf("expected unknown mode error, got %v", err)
	}

	// Parallel (agg) k=1: R=4, P=3.
	baseRunDir := filepath.Join(t.TempDir(), "base1")
	_ = os.MkdirAll(baseRunDir, 0o755)
	_ = os.WriteFile(filepath.Join(baseRunDir, "traj.md"), []byte("base trajectory"), 0o644)
	_ = os.WriteFile(filepath.Join(baseRunDir, "deliv.md"), []byte("base deliverable"), 0o644)
	base1 := []model.RunView{{Label: "base1", RunID: "r-base1", RunDir: baseRunDir, OK: true, Delivered: true}}

	aggRes, err := RunMode("agg", "t1", 1, base1, a, editProp, t.TempDir(), runIDOf, baseTree, "")
	if err != nil {
		t.Fatalf("RunMode(agg) failed: %v", err)
	}
	if !aggRes.OK() || aggRes.Mode != "agg" || aggRes.Ledger.R() != 4 || aggRes.Ledger.P() != 3 || aggRes.Similarity == nil {
		t.Fatalf("unexpected agg result: ok=%v R=%d P=%d sim=%v errs=%v", aggRes.OK(), aggRes.Ledger.R(), aggRes.Ledger.P(), aggRes.Similarity, aggRes.Errors)
	}
	if len(aggRes.Finals) != 1 || aggRes.Finals[0] != "agg1" {
		t.Fatalf("unexpected agg finals: %v", aggRes.Finals)
	}

	// Sequential (seq) k=1 exercises Aggregate path in RunSequential.
	seq1Res, err := RunMode("seq", "t1", 1, base1, a, editProp, t.TempDir(), runIDOf, baseTree, "")
	if err != nil {
		t.Fatalf("RunMode(seq k=1) failed: %v", err)
	}
	if !seq1Res.OK() || seq1Res.Ledger.R() != 4 || seq1Res.Ledger.P() != 3 || len(seq1Res.Finals) != 1 || seq1Res.Finals[0] != "c1" {
		t.Fatalf("unexpected seq k=1 result: ok=%v R=%d P=%d finals=%v errs=%v", seq1Res.OK(), seq1Res.Ledger.R(), seq1Res.Ledger.P(), seq1Res.Finals, seq1Res.Errors)
	}

	// Sequential (seq) k=2: R=8, P=6, ComposeRound used, round 2 sees round 1 harness.
	base2 := []model.RunView{
		{Label: "base1", RunID: "r-base1", RunDir: baseRunDir, OK: true, Delivered: true},
		{Label: "base2", RunID: "r-base2", RunDir: baseRunDir, OK: true, Delivered: true},
	}
	var seenRound2Harness string
	seqProp := &fakeProposer{fn: func(_, contextDir, label string, _ model.CallOptions) (model.Reply, error) {
		ws := filepath.Join(contextDir, "harness")
		if strings.HasPrefix(label, "inv2.") {
			b, _ := os.ReadFile(filepath.Join(ws, "systemprompt.md"))
			seenRound2Harness = strings.TrimSpace(string(b))
		}
		_ = os.WriteFile(filepath.Join(ws, "systemprompt.md"), []byte("seq-"+label+"\n"), 0o644)
		return model.Reply{Label: label, Text: "<notes>n-" + label + "</notes>", OK: true, Attempts: 1, Workspace: ws}, nil
	}}
	seqRes, err := RunMode("seq", "t1", 2, base2, a, seqProp, t.TempDir(), runIDOf, baseTree, "")
	if err != nil {
		t.Fatalf("RunMode(seq) failed: %v", err)
	}
	if !seqRes.OK() || seqRes.Mode != "seq" || seqRes.Ledger.R() != 8 || seqRes.Ledger.P() != 6 {
		t.Fatalf("unexpected seq result: ok=%v R=%d P=%d errs=%v", seqRes.OK(), seqRes.Ledger.R(), seqRes.Ledger.P(), seqRes.Errors)
	}
	if len(seqRes.Finals) != 2 || seqRes.Finals[0] != "c1" || seqRes.Finals[1] != "c2" {
		t.Fatalf("unexpected seq finals: %v", seqRes.Finals)
	}
	if !strings.HasPrefix(seenRound2Harness, "seq-c1.") {
		t.Fatalf("expected round 2 to inherit c1 harness, got %q", seenRound2Harness)
	}

	// Duplicate base label triggers ledger identity error.
	dupBase := []model.RunView{
		{Label: "base1", RunID: "r-1", RunDir: baseRunDir, OK: true},
		{Label: "base1", RunID: "r-2", RunDir: baseRunDir, OK: true},
	}
	badRes, err := RunMode("agg", "t1", 1, dupBase, a, editProp, t.TempDir(), runIDOf, baseTree, "")
	if err != nil || badRes.OK() || len(badRes.Errors) == 0 {
		t.Fatalf("expected ledger identity error on duplicate base label, ok=%v errs=%v err=%v", badRes.OK(), badRes.Errors, err)
	}
}
