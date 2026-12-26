package selection

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
)

type stubSub struct {
	surface model.SurfaceSpec
}

func (s *stubSub) Name() string               { return "stub" }
func (s *stubSub) Surface() model.SurfaceSpec { return s.surface }
func (s *stubSub) Materialise(string, model.BenchSpec, map[string]string) (model.Install, error) {
	return model.Install{}, nil
}
func (s *stubSub) Execute(string, model.Install, []string, int) ([]string, error) {
	return nil, nil
}
func (s *stubSub) ReadTrajectory(string, int, int, int) (string, error) { return "", nil }
func (s *stubSub) Preflight() error                                     { return nil }

type stubAdapter struct {
	spec          *model.BenchSpec
	sub           *stubSub
	taskPrompt    string
	taskFilesDir  string
	delivFn       func(runDir string) string
	trajFn        func(runDir string) string
	assets        []string
	assetsNote    string
	assetsLine    string
	referenceOnly bool
	baseHarness   string
}

func newStubAdapter(t *testing.T) *stubAdapter {
	t.Helper()
	base := filepath.Join(t.TempDir(), "base")
	_ = os.MkdirAll(base, 0o755)
	_ = os.WriteFile(filepath.Join(base, "systemprompt.md"), []byte("base\n"), 0o644)
	return &stubAdapter{
		spec: &model.BenchSpec{
			Name: "sb",
			Prompts: model.BenchPrompts{
				Work:                 "solve task",
				DomainWord:           "domain",
				DeliverableWord:      "deliverable",
				PromptPack:           "adapt",
				SelectionConformance: "full",
			},
			LeakGlobs: []string{"secret.key"},
			ObsTrunc:  200,
		},
		sub: &stubSub{
			surface: model.SurfaceSpec{Name: "stub", AlwaysOn: []string{"systemprompt.md"}, SkillDir: "skills"},
		},
		taskPrompt:  "do work",
		baseHarness: base,
		delivFn:     func(rd string) string { return "deliverable from " + filepath.Base(rd) },
		trajFn:      func(rd string) string { return "trajectory from " + filepath.Base(rd) },
	}
}

func (a *stubAdapter) Spec() *model.BenchSpec     { return a.spec }
func (a *stubAdapter) Substrate() model.Substrate { return a.sub }
func (a *stubAdapter) Tasks(string) []string      { return []string{"t1"} }
func (a *stubAdapter) DomainOf(string) string     { return "dom" }
func (a *stubAdapter) TaskPrompt(string) string   { return a.taskPrompt }
func (a *stubAdapter) BaseHarness() string        { return a.baseHarness }
func (a *stubAdapter) Execute(string, *string, string, int) (string, error) {
	return "", nil
}
func (a *stubAdapter) Delivered(string) bool                        { return true }
func (a *stubAdapter) ValidateTree(model.Tree) error                { return nil }
func (a *stubAdapter) Score(string, string) (map[string]any, error) { return nil, nil }
func (a *stubAdapter) DeliverableText(rd string) string             { return a.delivFn(rd) }
func (a *stubAdapter) Trajectory(rd string, _ int) string           { return a.trajFn(rd) }
func (a *stubAdapter) TaskFiles(string) (string, bool) {
	if a.taskFilesDir != "" {
		return a.taskFilesDir, true
	}
	return "", false
}
func (a *stubAdapter) DeliverableAssets(string) []string { return a.assets }
func (a *stubAdapter) DeliverableAssetsNote([]string) string {
	return a.assetsNote
}
func (a *stubAdapter) DeliverableAssetsLine(shown string) string {
	return a.assetsLine + shown
}
func (a *stubAdapter) DeliverableAssetsReferenceOnly() bool { return a.referenceOnly }

type stubProposer struct {
	fn func(mission, contextDir, label string, opts model.CallOptions) (model.Reply, error)
}

func (p *stubProposer) Call(mission, contextDir, label string, opts model.CallOptions) (model.Reply, error) {
	return p.fn(mission, contextDir, label, opts)
}

func TestAnonIDAndAssignIDsDeterminism(t *testing.T) {
	cases := map[int]string{-1: "", 0: "A", 1: "B", 25: "Z", 26: "AA", 27: "AB", 51: "AZ", 52: "BA"}
	for i, want := range cases {
		if got := AnonID(i); got != want {
			t.Errorf("AnonID(%d) = %q, want %q", i, got, want)
		}
	}

	if got := AssignIDs(nil, "t1", 1, "agg"); len(got) != 0 {
		t.Fatalf("expected empty map for empty labels, got %+v", got)
	}
	if got := AssignIDs([]string{"only"}, "t1", 1, "agg"); !reflect.DeepEqual(got, map[string]string{"A": "only"}) {
		t.Fatalf("single label AssignIDs = %+v", got)
	}

	labels := []string{"agg3", "agg1", "agg2", "agg4"}
	orig := append([]string(nil), labels...)
	m1 := AssignIDs(labels, "task-x", 4, "agg")
	m2 := AssignIDs([]string{"agg2", "agg4", "agg1", "agg3"}, "task-x", 4, "agg")
	if !reflect.DeepEqual(m1, m2) {
		t.Fatalf("AssignIDs not deterministic across input order: %+v vs %+v", m1, m2)
	}
	if !reflect.DeepEqual(labels, orig) {
		t.Fatalf("AssignIDs mutated caller slice: %v", labels)
	}
}

func TestSelectionPoolAndOrderGradedFirst(t *testing.T) {
	rollouts := map[string]model.RunView{
		"base1": {Label: "base1"},
		"inv1":  {Label: "inv1"},
		"agg1":  {Label: "agg1"},
		"agg2":  {Label: "agg2"},
		"c1":    {Label: "c1"},
		"c2":    {Label: "c2"},
	}
	aggPool := SelectionPool("agg", 2, rollouts)
	if len(aggPool) != 2 || aggPool["agg1"].Label != "agg1" || aggPool["agg2"].Label != "agg2" {
		t.Fatalf("unexpected agg pool: %+v", aggPool)
	}
	seqPool := SelectionPool("seq", 3, rollouts)
	if len(seqPool) != 2 || seqPool["c1"].Label != "c1" || seqPool["c2"].Label != "c2" {
		t.Fatalf("unexpected seq pool: %+v", seqPool)
	}
	if empty := SelectionPool("agg", 0, rollouts); len(empty) != 0 {
		t.Fatalf("expected empty pool for k=0, got %+v", empty)
	}

	type item struct {
		id     string
		graded bool
	}
	ordered := OrderGradedFirst([]item{{"a", false}, {"b", true}, {"c", false}, {"d", true}}, func(it item) bool { return it.graded })
	want := []item{{"b", true}, {"d", true}, {"a", false}, {"c", false}}
	if !reflect.DeepEqual(ordered, want) {
		t.Fatalf("OrderGradedFirst = %+v, want %+v", ordered, want)
	}
}

func TestRenderPoolAndStateDeliverableFallback(t *testing.T) {
	a := newStubAdapter(t)
	a.spec.StateDeliverable = true
	a.delivFn = func(rd string) string {
		if strings.Contains(rd, "panic") {
			panic("boom")
		}
		return "   "
	}
	a.trajFn = func(rd string) string {
		if strings.Contains(rd, "notraj") {
			return "(no trajectory)"
		}
		return "useful session trace"
	}
	sel := &Selection{}
	cands := map[string]model.RunView{
		"agg1": {Label: "agg1", RunDir: "/panic", OK: true, Delivered: true},
		"agg2": {Label: "agg2", RunDir: "/notraj", OK: true, Delivered: false},
		"agg3": {Label: "agg3", RunDir: "/dead", OK: false, Delivered: true},
	}
	pool, artifacts := renderPool(cands, a, sel)
	if sel.Evidence != "trajectory" || len(pool) != 1 || pool["agg1"].Label != "agg1" {
		t.Fatalf("expected trajectory fallback for agg1, got evidence=%q pool=%+v dropped=%v", sel.Evidence, pool, sel.Dropped)
	}
	if !strings.Contains(artifacts["agg1"], "useful session trace") {
		t.Fatalf("unexpected fallback artifact: %q", artifacts["agg1"])
	}
}

func TestRunSelectionSuccessAssetsAndFallbacks(t *testing.T) {
	a := newStubAdapter(t)
	assetFile := filepath.Join(t.TempDir(), "preview.png")
	_ = os.WriteFile(assetFile, []byte("png"), 0o644)
	a.assets = []string{assetFile}
	a.assetsNote = "NOTE {anon}\n"
	a.assetsLine = "LINE "

	cands := map[string]model.RunView{
		"agg1": {Label: "agg1", RunID: "r1", RunDir: filepath.Join(t.TempDir(), "agg1"), OK: true, Delivered: true},
		"agg2": {Label: "agg2", RunID: "r2", RunDir: filepath.Join(t.TempDir(), "agg2"), OK: true, Delivered: true},
	}
	workDir := t.TempDir()
	prop := &stubProposer{fn: func(mission, root, label string, _ model.CallOptions) (model.Reply, error) {
		if !strings.Contains(mission, "INCLUDING the rendered evidence") {
			t.Errorf("expected rendered evidence clause in mission")
		}
		return model.Reply{Text: "```choice\nB\n```\n<why>B is cleaner</why>", CostUSD: 0.12, OK: true}, nil
	}}
	sel := RunSelection("t1", 2, "agg", cands, a, prop, workDir, "finals")
	if !sel.OK || sel.ChosenID != "B" || sel.Why != "B is cleaner" || sel.USD != 0.12 {
		t.Fatalf("unexpected selection: %+v", sel)
	}
	if _, err := os.Stat(filepath.Join(workDir, "selection", "agg2", "selection.json")); err != nil {
		t.Fatalf("expected persisted selection.json: %v", err)
	}
	if got := sel.ToDict(); got["chosen_id"] != "B" {
		t.Fatalf("unexpected ToDict: %+v", got)
	}

	// Empty pool.
	emptySel := RunSelection("t1", 2, "agg", nil, a, prop, t.TempDir(), "finals")
	if emptySel.OK || !strings.Contains(emptySel.Error, "no candidate") {
		t.Fatalf("unexpected empty selection: %+v", emptySel)
	}

	// Grader verdict in task prompt is blocked before calling proposer.
	a.taskPrompt = `"pass_rate": 0.9`
	verdictSel := RunSelection("t1", 2, "agg", cands, a, prop, t.TempDir(), "finals")
	if verdictSel.OK || !strings.Contains(verdictSel.Error, "grader verdict") {
		t.Fatalf("expected grader verdict error, got %+v", verdictSel)
	}
	a.taskPrompt = "clean prompt"

	// Proposer error falls back to base label when present, else sorted finals.
	withBase := map[string]model.RunView{
		"base1": {Label: "base1", RunID: "rb", RunDir: t.TempDir(), OK: true, Delivered: true},
		"agg1":  {Label: "agg1", RunID: "r1", RunDir: t.TempDir(), OK: true, Delivered: true},
	}
	errProp := &stubProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
		return model.Reply{}, &proposer.ProposerError{Message: "timeout", CostUSD: 0.3}
	}}
	fbBase := RunSelection("t1", 2, "agg", withBase, a, errProp, t.TempDir(), "finals")
	if fbBase.OK || !fbBase.Fallback || fbBase.ChosenLabel != "base1" || !fbBase.ChosenIsBase || fbBase.USD != 0.3 {
		t.Fatalf("unexpected base fallback: %+v", fbBase)
	}

	// No choice block -> finals fallback picks first sorted label.
	noChoice := &stubProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
		return model.Reply{Text: "no block here", OK: true}, nil
	}}
	fbFinal := RunSelection("t1", 2, "agg", cands, a, noChoice, t.TempDir(), "finals")
	if fbFinal.OK || !fbFinal.Fallback || fbFinal.ChosenLabel != "agg1" {
		t.Fatalf("unexpected finals fallback: %+v", fbFinal)
	}

	// Invalid anon ID -> fallback fails for "mixed" pool without base.
	badID := &stubProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
		return model.Reply{Text: "```choice\nZZ\n```", OK: true}, nil
	}}
	fbBad := RunSelection("t1", 2, "agg", cands, a, badID, t.TempDir(), "mixed")
	if fbBad.OK || fbBad.Fallback || !strings.Contains(fbBad.Error, "no delivered base artifact") {
		t.Fatalf("unexpected mixed fallback failure: %+v", fbBad)
	}

	// Reference-only assets omit "INCLUDING the rendered evidence".
	a.referenceOnly = true
	refProp := &stubProposer{fn: func(mission, _, _ string, _ model.CallOptions) (model.Reply, error) {
		if strings.Contains(mission, "INCLUDING the rendered evidence") {
			t.Errorf("referenceOnly should omit rendered evidence clause")
		}
		return model.Reply{Text: "```choice\nA\n```", OK: true}, nil
	}}
	refSel := RunSelection("t1", 2, "agg", cands, a, refProp, t.TempDir(), "finals")
	if !refSel.OK {
		t.Fatalf("unexpected referenceOnly selection failure: %+v", refSel)
	}
}

func TestTrivialSelectionAndReflectAdoption(t *testing.T) {
	a := newStubAdapter(t)
	workDir := t.TempDir()

	// >1 candidate rejected.
	tooMany := TrivialSelection("t1", 1, "agg", map[string]model.RunView{
		"agg1": {Label: "agg1", OK: true, Delivered: true},
		"agg2": {Label: "agg2", OK: true, Delivered: true},
	}, a, workDir)
	if tooMany.OK || !strings.Contains(tooMany.Error, "at most one candidate") {
		t.Fatalf("unexpected tooMany result: %+v", tooMany)
	}

	// Empty rejected.
	if empty := TrivialSelection("t1", 1, "agg", nil, a, workDir); empty.OK {
		t.Fatalf("expected empty TrivialSelection failure: %+v", empty)
	}

	// Single valid candidate succeeds.
	runDir := t.TempDir()
	hDir := filepath.Join(workDir, "harnesses", "agg1")
	_ = os.MkdirAll(hDir, 0o755)
	_ = os.WriteFile(filepath.Join(hDir, "systemprompt.md"), []byte("improved\n"), 0o644)
	cands := map[string]model.RunView{
		"agg1": {Label: "agg1", RunID: "r1", RunDir: runDir, OK: true, Delivered: true},
	}
	sel := TrivialSelection("t1", 1, "agg", cands, a, workDir)
	if !sel.OK || !sel.Trivial || sel.ChosenID != "A" || sel.ChosenLabel != "agg1" {
		t.Fatalf("unexpected TrivialSelection: %+v", sel)
	}

	// Nil selection safety regression test.
	if got := ReflectAdoption("t1", nil, cands, a, nil, workDir, nil); len(got) != 0 {
		t.Fatalf("expected empty map for nil selection, got %+v", got)
	}

	// ReflectAdoption parses markdown-formatted experience + edits.
	expProp := &stubProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
		return model.Reply{
			Text: `<edits>added verification</edits>
<experience>
- **cue:** reconciling totals
- **lesson**: always recompute sum
* evidence: base missed total row
+ confidence: high
</experience>`,
			CostUSD: 0.2,
			OK:      true,
		}, nil
	}}
	got := ReflectAdoption("t1", sel, cands, a, expProp, workDir, map[string]string{"agg1": "kept"})
	if got["cue"] != "reconciling totals" || got["lesson"] != "always recompute sum" || got["evidence"] != "base missed total row" || got["edits"] != "added verification" {
		t.Fatalf("unexpected experience map: %+v", got)
	}
	if sel.USD != 0.2 || sel.Experience["cue"] != "reconciling totals" {
		t.Fatalf("expected sel updated with USD and Experience: %+v", sel)
	}

	// Grader verdict inside experience is rejected.
	verdictExpProp := &stubProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
		return model.Reply{
			Text: `<experience>
cue: x
lesson: "pass_rate": 0.9
evidence: z
</experience>`,
			OK: true,
		}, nil
	}}
	if bad := ReflectAdoption("t1", sel, cands, a, verdictExpProp, workDir, nil); len(bad) != 0 {
		t.Fatalf("expected verdict-bearing experience rejected, got %+v", bad)
	}

	// Proposer error returns empty map and adds cost.
	errProp := &stubProposer{fn: func(_, _, _ string, _ model.CallOptions) (model.Reply, error) {
		return model.Reply{}, errors.New("fail")
	}}
	if bad := ReflectAdoption("t1", sel, cands, a, errProp, workDir, nil); len(bad) != 0 {
		t.Fatalf("expected empty experience on proposer error, got %+v", bad)
	}

	// commaInt and truncate helpers.
	if got := commaInt(1234567); got != "1,234,567" {
		t.Fatalf("commaInt = %q", got)
	}
	if got := truncate("héllo", 2); got != "hé" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("hi", 0); got != "" {
		t.Fatalf("truncate(0) = %q", got)
	}
}
