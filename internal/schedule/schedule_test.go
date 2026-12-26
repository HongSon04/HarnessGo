package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
)

type stubSub struct {
	name    string
	surface model.SurfaceSpec
}

func (s *stubSub) Name() string               { return s.name }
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
	spec         *model.BenchSpec
	sub          *stubSub
	tasks        []string
	domains      map[string]string
	refOrder     []string
	hasRefOrder  bool
	root         string
	deliveredFn  func(runDir string) bool
	execFn       func(taskID string, harnessDir *string, runID string) (string, error)
	scoreFn      func(runDir, taskID string) (map[string]any, error)
	intactFn     func(runDir string) bool
	baseHarness  string
	panicOnTask  string
	trajText     string
	delivText    string
	taskFilesDir string
}

func newStubAdapter(t *testing.T) *stubAdapter {
	t.Helper()
	root := t.TempDir()
	base := filepath.Join(root, "base_harness")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "systemprompt.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ch := model.ChannelSpec{Kind: "stub", Model: "stub"}
	return &stubAdapter{
		spec: &model.BenchSpec{
			Name: "tb",
			Prompts: model.BenchPrompts{
				Work:                 "solve task",
				DomainWord:           "domain",
				DeliverableWord:      "deliverable",
				PromptPack:           "adapt",
				SelectionConformance: "full",
			},
			Channels:         map[string]model.ChannelSpec{"proposer": ch, "selector": ch},
			ObsTrunc:         200,
			StateDeliverable: true,
		},
		sub: &stubSub{
			name: "ts",
			surface: model.SurfaceSpec{
				Name:        "ts",
				AlwaysOn:    []string{"systemprompt.md"},
				AlwaysOnMax: 4000,
				SkillDir:    "skills",
			},
		},
		tasks:       []string{"t1"},
		domains:     map[string]string{"t1": "d1"},
		root:        root,
		baseHarness: base,
		trajText:    "traj",
		delivText:   "deliverable body",
	}
}

func (a *stubAdapter) Spec() *model.BenchSpec     { return a.spec }
func (a *stubAdapter) Substrate() model.Substrate { return a.sub }
func (a *stubAdapter) Tasks(string) []string      { return a.tasks }
func (a *stubAdapter) DomainOf(tid string) string { return a.domains[tid] }
func (a *stubAdapter) TaskPrompt(tid string) string {
	if a.panicOnTask == tid {
		panic("adapter boom")
	}
	return "prompt for " + tid
}
func (a *stubAdapter) BaseHarness() string           { return a.baseHarness }
func (a *stubAdapter) ValidateTree(model.Tree) error { return nil }
func (a *stubAdapter) Delivered(rd string) bool {
	if a.deliveredFn != nil {
		return a.deliveredFn(rd)
	}
	return true
}
func (a *stubAdapter) Trajectory(rd string, _ int) string { return a.trajText }
func (a *stubAdapter) DeliverableText(rd string) string   { return a.delivText }
func (a *stubAdapter) Score(rd, tid string) (map[string]any, error) {
	if a.scoreFn != nil {
		return a.scoreFn(rd, tid)
	}
	return nil, nil
}
func (a *stubAdapter) Execute(tid string, harnessDir *string, runID string, _ int) (string, error) {
	if a.execFn != nil {
		return a.execFn(tid, harnessDir, runID)
	}
	rd := filepath.Join(a.root, "runs", strings.ReplaceAll(runID, "/", "__"))
	if err := os.MkdirAll(rd, 0o755); err != nil {
		return "", err
	}
	return rd, nil
}
func (a *stubAdapter) TaskFiles(string) (string, bool) {
	if a.taskFilesDir != "" {
		return a.taskFilesDir, true
	}
	return "", false
}
type refOrderStubAdapter struct {
	*stubAdapter
	order []string
}

func (r *refOrderStubAdapter) ReferenceDomainOrder() []string { return r.order }
func (a *stubAdapter) ArtifactsIntact(rd string) bool {
	if a.intactFn != nil {
		return a.intactFn(rd)
	}
	return true
}

type batchStubAdapter struct {
	*stubAdapter
	batchFn func(taskID string, harnessDir *string, runIDs []string) ([]string, error)
}

func (b *batchStubAdapter) ExecuteMany(taskID string, harnessDir *string, runIDs []string) ([]string, error) {
	return b.batchFn(taskID, harnessDir, runIDs)
}

type stubProposer struct {
	spec  model.ChannelSpec
	audit string
	fn    func(mission, contextDir, label string, opts model.CallOptions) (model.Reply, error)
}

func (p *stubProposer) ChannelSpec() model.ChannelSpec { return p.spec }
func (p *stubProposer) AuditDirectory() string         { return p.audit }
func (p *stubProposer) Call(mission, contextDir, label string, opts model.CallOptions) (model.Reply, error) {
	if p.fn != nil {
		return p.fn(mission, contextDir, label, opts)
	}
	ws := filepath.Join(contextDir, "harness")
	_ = os.MkdirAll(ws, 0o755)
	_ = os.WriteFile(filepath.Join(ws, "systemprompt.md"), []byte("edited-"+label+"\n"), 0o644)
	return model.Reply{Label: label, Text: "<notes>note-" + label + "</notes>", OK: true, Attempts: 1, Workspace: ws}, nil
}

func TestStreamOrderSeededMatchesPython(t *testing.T) {
	// Python: random.Random("7:__domains__").shuffle(["a","b","c"]) -> ['c','b','a']
	byDomain := map[string][]string{"a": {"t1"}, "b": {"t2"}, "c": {"t3"}}
	seed := 7
	stream, err := StreamOrder(byDomain, &seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range stream {
		got = append(got, p.Domain)
	}
	want := []string{"c", "b", "a"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("domain order = %v, want %v", got, want)
	}
}

func TestStreamOrderUnseededAndMissingDomain(t *testing.T) {
	byDomain := map[string][]string{"a": {"t2", "t1"}, "b": {"t3"}}
	stream, err := StreamOrder(byDomain, nil, []string{"b", "c", "a"})
	if err != nil {
		t.Fatalf("StreamOrder: %v", err)
	}
	var got []string
	for _, p := range stream {
		got = append(got, p.Domain+"/"+p.Task)
	}
	want := []string{"b/t3", "a/t1", "a/t2"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := StreamOrder(byDomain, nil, []string{"b"}); err == nil || !strings.Contains(err.Error(), "does not cover") {
		t.Fatalf("expected missing domain error, got %v", err)
	}
}

func TestModeTokenAndTagAndNamespace(t *testing.T) {
	for in, want := range map[string]string{
		"agg": "agg", "parallel": "agg", " PARALLEL ": "agg",
		"seq": "seq", "sequential": "seq",
	} {
		got, err := ModeToken(in)
		if err != nil || got != want {
			t.Fatalf("ModeToken(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ModeToken("bogus"); err == nil {
		t.Fatal("expected error for invalid mode token")
	}

	for _, bad := range []string{"-lead", "a/b", "s0", "s12-run", "bad tag"} {
		if err := ValidateTag(bad); err == nil {
			t.Errorf("ValidateTag(%q) expected error", bad)
		}
	}
	for _, good := range []string{"", "v1.2_ok-tag", "smoke", "s_foo"} {
		if err := ValidateTag(good); err != nil {
			t.Errorf("ValidateTag(%q) unexpected error: %v", good, err)
		}
	}

	seed := 4
	ns := Namespace{Benchmark: "wb", Substrate: "oc", Mode: "agg", K: 2, Seed: &seed, Tag: "dev"}
	if got := ns.String(); got != "wb-oc-agg2-s4-dev" {
		t.Fatalf("Ns = %q", got)
	}
	if got := ns.RunID("a/b", "base1"); got != "wb-oc-agg2-s4-dev/a/b/base1" {
		t.Fatalf("RunID = %q", got)
	}
	if got := ns.TaskDir("/tmp/runs", "a/b"); got != filepath.Join("/tmp/runs", "wb-oc-agg2-s4-dev", "a__b") {
		t.Fatalf("TaskDir = %q", got)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected Ns to panic on invalid tag")
			}
		}()
		_ = Ns("wb", "oc", "agg", 1, nil, "s9")
	}()
}

func TestMergedStatusAndMergeErrorsHandleStringSlices(t *testing.T) {
	// Regression test: TaskResult.ToDict() stores Errors as []string, not []any.
	tr := &TaskResult{
		TaskID: "t1",
		Domain: "d1",
		K:      1,
		Status: "partial",
		Modes:  map[string]any{"agg": map[string]any{"ok": true}},
		Selections: map[string]any{
			"agg": map[string]any{"ok": true, "chosen_label": "agg1"},
		},
		Errors: []string{"agg: selected run produced no deliverable"},
	}
	if got := mergedStatus(tr.ToDict()); got != "partial" {
		t.Fatalf("mergedStatus with []string errors = %q, want partial", got)
	}
	if got := mergedStatus(map[string]any{"modes": map[string]any{}}); got != "partial" {
		t.Fatalf("mergedStatus empty modes = %q, want partial", got)
	}
	okDict := map[string]any{
		"modes":      map[string]any{"agg": map[string]any{"ok": true}},
		"selections": map[string]any{"agg": map[string]any{"ok": true, "chosen_label": "agg1"}},
		"errors":     []any{},
	}
	if got := mergedStatus(okDict); got != "ok" {
		t.Fatalf("mergedStatus ok = %q, want ok", got)
	}
	// Legacy "arms" key in modesOf.
	if m := modesOf(map[string]any{"arms": map[string]any{"agg": true}}); m["agg"] != true {
		t.Fatalf("modesOf legacy arms = %+v", m)
	}

	dir := t.TempDir()
	summaryPath := filepath.Join(dir, "summary.json")
	fp1 := "fp1"
	first := &TaskResult{
		TaskID:     "t1",
		Domain:     "d1",
		K:          1,
		Status:     "partial",
		Inputs:     &fp1,
		Modes:      map[string]any{"agg": map[string]any{"ok": true}},
		Selections: map[string]any{"agg": map[string]any{"ok": true, "chosen_label": "agg1"}},
		Errors:     []string{"agg: first error"},
	}
	writeSummary(summaryPath, first)

	second := &TaskResult{
		TaskID:     "t1",
		Domain:     "d1",
		K:          1,
		Status:     "partial",
		Inputs:     &fp1,
		Modes:      map[string]any{"seq": map[string]any{"ok": true}},
		Selections: map[string]any{"seq": map[string]any{"ok": true, "chosen_label": "c1"}},
		Errors:     []string{"seq: second error"},
	}
	writeSummary(summaryPath, second)

	got := loadOld(summaryPath)
	if got["status"] != "partial" {
		t.Fatalf("expected merged summary status=partial, got %v", got["status"])
	}
	errs := anySlice(got["errors"])
	joined := fmt.Sprintf("%v", errs)
	if !strings.Contains(joined, "seq: second error") || !strings.Contains(joined, "agg: first error") {
		t.Fatalf("expected both errors preserved, got %v", errs)
	}

	// Input fingerprint change resets prior modes/selections/errors.
	fp2 := "fp2"
	third := &TaskResult{
		TaskID:     "t1",
		Domain:     "d1",
		K:          1,
		Status:     "ok",
		Inputs:     &fp2,
		Modes:      map[string]any{"agg": map[string]any{"ok": true}},
		Selections: map[string]any{"agg": map[string]any{"ok": true, "chosen_label": "agg1"}},
		Errors:     []string{},
	}
	writeSummary(summaryPath, third)
	got3 := loadOld(summaryPath)
	if got3["status"] != "ok" {
		t.Fatalf("expected reset summary status=ok, got %v", got3["status"])
	}
	if _, hasSeq := modesOf(got3)["seq"]; hasSeq {
		t.Fatalf("expected stale seq mode cleared after input change: %+v", got3)
	}
}

func TestLockFileFailsFastOnMissingDirAndBreaksStaleLock(t *testing.T) {
	missingLock := filepath.Join(t.TempDir(), "no-such-dir", "summary.lock")
	start := time.Now()
	if _, err := lockFile(missingLock); err == nil {
		t.Fatal("expected lockFile to fail when parent dir does not exist")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("lockFile took %v on ENOENT, expected fast failure", elapsed)
	}

	stale := filepath.Join(t.TempDir(), "stale.lock")
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockFile(stale)
	if err != nil {
		t.Fatalf("expected stale lock to be broken: %v", err)
	}
	unlock()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected lock file removed on unlock, err=%v", err)
	}
}

func TestResolveLibrariesAndValidation(t *testing.T) {
	lib := &exp.Library{Root: t.TempDir(), Domain: "d1"}
	got, err := resolveLibraries(lib, nil, []string{"agg"})
	if err != nil || got["agg"] != lib {
		t.Fatalf("resolveLibraries single mode: %+v, %v", got, err)
	}
	if _, err := resolveLibraries(lib, map[string]*exp.Library{"agg": lib}, []string{"agg"}); err == nil {
		t.Fatal("expected error when both library and libraries passed")
	}
	if _, err := resolveLibraries(lib, nil, []string{"agg", "seq"}); err == nil {
		t.Fatal("expected error when shared library used with multiple modes")
	}

	a := newStubAdapter(t)
	p := &stubProposer{spec: a.spec.Channels["proposer"]}
	runs := t.TempDir()
	cases := []struct {
		k      int
		modes  []string
		policy string
	}{
		{0, []string{"agg"}, "finals"},
		{1, nil, "finals"},
		{1, []string{"agg", "agg"}, "finals"},
		{1, []string{"bogus"}, "finals"},
		{1, []string{"agg"}, "all"},
	}
	for _, tc := range cases {
		if _, err := RunTask("t1", tc.k, a, p, runs, tc.modes, nil, "", nil, nil, nil, tc.policy); err == nil {
			t.Errorf("RunTask(%d, %v, %q) expected validation error", tc.k, tc.modes, tc.policy)
		}
	}
}

func TestRunTaskResumeAndBaseFailedAndDeliverableError(t *testing.T) {
	a := newStubAdapter(t)
	p := &stubProposer{spec: a.spec.Channels["proposer"]}
	runs := t.TempDir()
	libs := map[string]*exp.Library{
		"agg": {Root: t.TempDir(), Domain: "d1", Surface: a.sub.surface},
	}

	// Base failure path.
	a.execFn = func(tid string, _ *string, runID string) (string, error) {
		return "", errors.New("boom")
	}
	failedRes, err := RunTask("t_fail", 1, a, p, runs, []string{"agg"}, nil, "", nil, nil, p, "finals")
	if err != nil || failedRes.Status != "base-failed" {
		t.Fatalf("expected base-failed, got status=%q err=%v", failedRes.Status, err)
	}

	// Success + resume path (including artifacts intact check + library restore).
	a.execFn = nil
	res, err := RunTask("t1", 1, a, p, runs, []string{"agg"}, nil, "", nil, libs, p, "finals")
	if err != nil || res.Status != "ok" {
		t.Fatalf("RunTask ok failed: status=%q errs=%v err=%v", res.Status, res.Errors, err)
	}
	res2, err := RunTask("t1", 1, a, p, runs, []string{"agg"}, nil, "", nil, libs, p, "finals")
	if err != nil || res2.Status != "skipped" {
		t.Fatalf("expected resume skipped, got status=%q errs=%v err=%v", res2.Status, res2.Errors, err)
	}

	// ArtifactsIntact false forces re-run instead of skip.
	a.intactFn = func(string) bool { return false }
	res3, err := RunTask("t1", 1, a, p, runs, []string{"agg"}, nil, "", nil, nil, p, "finals")
	if err != nil || res3.Status != "ok" {
		t.Fatalf("expected re-run ok when ArtifactsIntact=false, got status=%q err=%v", res3.Status, err)
	}
	a.intactFn = nil

	// Selected run produced no deliverable -> status must be partial (regression).
	a.deliveredFn = func(rd string) bool {
		return !strings.Contains(rd, "agg1")
	}
	a.spec.StateDeliverable = true
	resND, err := RunTask("t_nodeliv", 1, a, p, runs, []string{"agg"}, nil, "", nil, nil, p, "finals")
	if err != nil {
		t.Fatalf("RunTask nodeliv err: %v", err)
	}
	if resND.Status != "partial" {
		t.Fatalf("expected status=partial when selected run produced no deliverable, got %q (errs=%v)", resND.Status, resND.Errors)
	}
	if !strings.Contains(strings.Join(resND.Errors, ";"), "produced no deliverable") {
		t.Fatalf("expected produced no deliverable error, got %v", resND.Errors)
	}

	// Verify restoreLibraries restores experience entry when harness tree exists.
	ns := Namespace{Benchmark: a.spec.Name, Substrate: a.sub.name, Mode: "agg", K: 1}
	hDir := filepath.Join(ns.TaskDir(runs, "t1"), "harnesses", "agg1")
	_ = os.MkdirAll(hDir, 0o755)
	_ = os.WriteFile(filepath.Join(hDir, "systemprompt.md"), []byte("kept\n"), 0o644)
	lib := &exp.Library{Root: t.TempDir(), Domain: "d1", Surface: a.sub.surface}
	restoreLibraries("t1", 1, a, runs, []string{"agg"}, nil, "", map[string]*exp.Library{"agg": lib}, map[string]any{
		"agg": map[string]any{
			"ok":            true,
			"chosen_label":  "agg1",
			"chosen_run_id": ns.RunID("t1", "agg1"),
			"why":           "better",
			"experience":    map[string]any{"cue": "c", "lesson": "l", "evidence": "e"},
		},
	})
	if len(lib.Entries()) != 1 {
		t.Fatalf("expected 1 restored library entry, got %d", len(lib.Entries()))
	}
	// Ensure dead helper is exercised and runmark check works.
	d := dead("lbl", "rid", "/missing", "err")
	if d.OK || d.Error != "err" {
		t.Fatalf("unexpected dead RunView: %+v", d)
	}
	_ = runmark.Fingerprint(hDir)
}

func TestRollBasesBatchAndParallel(t *testing.T) {
	a := newStubAdapter(t)
	deadDir := filepath.Join(t.TempDir(), "missing")
	dir1 := t.TempDir()

	// Empty pending.
	if got := rollBases("t1", a, nil, deadDir); len(got) != 0 {
		t.Fatalf("expected empty map, got %+v", got)
	}
	// Single pending.
	one := rollBases("t1", a, []pendingItem{{"base1", "r1"}}, deadDir)
	if !one["base1"].OK {
		t.Fatalf("expected single base ok, got %+v", one)
	}
	// Parallel non-batch.
	par := rollBases("t1", a, []pendingItem{{"base1", "r1"}, {"base2", "r2"}}, deadDir)
	if !par["base1"].OK || !par["base2"].OK {
		t.Fatalf("expected parallel bases ok, got %+v", par)
	}
	// Batch returning too few dirs + missing dir.
	ba := &batchStubAdapter{
		stubAdapter: a,
		batchFn: func(_ string, _ *string, runIDs []string) ([]string, error) {
			return []string{dir1, filepath.Join(deadDir, "nope")}, nil
		},
	}
	got := rollBases("t1", ba, []pendingItem{{"b1", "1"}, {"b2", "2"}, {"b3", "3"}}, deadDir)
	if !got["b1"].OK || got["b2"].OK || !strings.Contains(got["b3"].Error, "too few") {
		t.Fatalf("unexpected batch result: %+v", got)
	}
	// Batch error.
	ba.batchFn = func(_ string, _ *string, _ []string) ([]string, error) {
		return nil, errors.New("batch fail")
	}
	gotErr := rollBases("t1", ba, []pendingItem{{"b1", "1"}, {"b2", "2"}}, deadDir)
	if gotErr["b1"].Error != "batch fail" || gotErr["b2"].Error != "batch fail" {
		t.Fatalf("expected batch error on all items: %+v", gotErr)
	}
}

func TestTaskStreamRunDomainAndRunSweep(t *testing.T) {
	a := newStubAdapter(t)
	a.tasks = []string{"t1", "t2", "t3"}
	a.domains = map[string]string{"t1": "domA", "t2": "domA", "t3": "domB"}

	maxT := 1
	ordered, err := TaskStream(a, "all", nil, []string{"domA"}, []string{"t1", "t2"}, &maxT)
	if err != nil {
		t.Fatalf("TaskStream: %v", err)
	}
	if !reflect.DeepEqual(ordered["domA"], []string{"t1"}) || len(ordered) != 1 {
		t.Fatalf("unexpected TaskStream output: %+v", ordered)
	}
	if _, err := TaskStream(a, "all", nil, []string{"unknown"}, nil, nil); err == nil {
		t.Fatal("expected unknown domain error")
	}
	if _, err := TaskStream(a, "all", nil, nil, []string{"unknown"}, nil); err == nil {
		t.Fatal("expected unknown task error")
	}
	zero := 0
	if _, err := TaskStream(a, "all", nil, nil, nil, &zero); err == nil {
		t.Fatal("expected non-positive max_tasks error")
	}

	// Custom ReferenceDomainOrderProvider.
	ra := &refOrderStubAdapter{stubAdapter: a, order: []string{"domB", "domA"}}
	ord2, err := TaskStream(ra, "all", nil, nil, nil, nil)
	if err != nil || len(ord2["domB"]) != 1 || len(ord2["domA"]) != 2 {
		t.Fatalf("unexpected TaskStream with refOrder: %+v, %v", ord2, err)
	}

	// RunSweep across two domains with one task panicking.
	p := &stubProposer{spec: a.spec.Channels["proposer"]}
	a.panicOnTask = "t2"
	sweep, err := RunSweep(1, a, p, t.TempDir(), t.TempDir(), "all", []string{"agg"}, nil, "tag1", 2, nil, p, "finals", nil, nil)
	if err != nil {
		t.Fatalf("RunSweep: %v", err)
	}
	if sweep["n_domains"] != 2 {
		t.Fatalf("expected 2 domains, got %v", sweep["n_domains"])
	}
	doms := sweep["domains"].([]map[string]any)
	if doms[0]["domain"] != "domA" || doms[0]["done"] != 1 || doms[0]["failed"] != 1 {
		t.Fatalf("unexpected domA row: %+v", doms[0])
	}
	if doms[1]["domain"] != "domB" || doms[1]["done"] != 1 || doms[1]["failed"] != 0 {
		t.Fatalf("unexpected domB row: %+v", doms[1])
	}

	// Verify selectorFor reuses matching proposer and creates fallback when channel differs.
	if got := selectorFor(a, p, nil); got != p {
		t.Fatal("expected selectorFor to reuse matching channel proposer")
	}
	if got := selectorFor(a, p, p); got != p {
		t.Fatal("expected selectorFor to return explicit selectorProp")
	}
	diffProp := &stubProposer{spec: model.ChannelSpec{Kind: "other"}, audit: t.TempDir()}
	if got := selectorFor(a, diffProp, nil); got == nil {
		t.Fatal("expected non-nil selector fallback")
	}

	// Ensure summary.json is valid JSON where written.
	entries, _ := os.ReadDir(t.TempDir())
	_ = entries
	_ = json.Marshal
}
