package context

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

type stubSubstrate struct {
	surface model.SurfaceSpec
}

func (s *stubSubstrate) Name() string                                            { return "stub" }
func (s *stubSubstrate) Surface() model.SurfaceSpec                              { return s.surface }
func (s *stubSubstrate) Materialise(string, model.BenchSpec, map[string]string) (model.Install, error) {
	return model.Install{}, nil
}
func (s *stubSubstrate) Execute(string, model.Install, []string, int) ([]string, error) {
	return nil, nil
}
func (s *stubSubstrate) ReadTrajectory(string, int, int, int) (string, error) { return "", nil }
func (s *stubSubstrate) Preflight() error                                     { return nil }

type stubAdapter struct {
	spec         *model.BenchSpec
	sub          *stubSubstrate
	taskPrompt   string
	taskFilesDir string
	taskFilesOK  bool
	trajFn       func(runDir string, obsTrunc int) string
	delivTextFn  func(runDir string) string
	delivFiles   map[string]string
	delivImages  []string
	delivAssets  []string
	delivListing []string
}

func newStubAdapter(name string) *stubAdapter {
	return &stubAdapter{
		spec: &model.BenchSpec{
			Name:                 name,
			ObsTrunc:             100,
			ProposerDeliverables: "contents",
			LeakGlobs:            []string{"reference_answer.txt", "secret_*.json"},
		},
		sub: &stubSubstrate{
			surface: model.SurfaceSpec{
				Name:     "stub",
				AlwaysOn: []string{"systemprompt.md"},
				SkillDir: "skills",
			},
		},
		taskPrompt: "Solve the task.",
		trajFn: func(runDir string, obsTrunc int) string {
			return fmt.Sprintf("traj from %s (trunc=%d)", filepath.Base(runDir), obsTrunc)
		},
		delivTextFn: func(runDir string) string {
			return "deliverable text"
		},
	}
}

func (a *stubAdapter) Spec() *model.BenchSpec                  { return a.spec }
func (a *stubAdapter) Substrate() model.Substrate              { return a.sub }
func (a *stubAdapter) Tasks(string) []string                   { return []string{"t1"} }
func (a *stubAdapter) DomainOf(string) string                  { return "dom" }
func (a *stubAdapter) TaskPrompt(string) string                { return a.taskPrompt }
func (a *stubAdapter) Execute(string, *string, string, int) (string, error) { return "", nil }
func (a *stubAdapter) Delivered(string) bool                   { return true }
func (a *stubAdapter) Trajectory(runDir string, obsTrunc int) string {
	return a.trajFn(runDir, obsTrunc)
}
func (a *stubAdapter) DeliverableText(runDir string) string { return a.delivTextFn(runDir) }
func (a *stubAdapter) BaseHarness() string                  { return "" }
func (a *stubAdapter) ValidateTree(model.Tree) error        { return nil }
func (a *stubAdapter) Score(string, string) (map[string]any, error) {
	return nil, nil
}
func (a *stubAdapter) TaskFiles(string) (string, bool) {
	return a.taskFilesDir, a.taskFilesOK
}
func (a *stubAdapter) DeliverableFiles(string) map[string]string { return a.delivFiles }
func (a *stubAdapter) DeliverableImages(string) []string         { return a.delivImages }
func (a *stubAdapter) DeliverableAssets(string) []string         { return a.delivAssets }
func (a *stubAdapter) DeliverableListing(string) []string        { return a.delivListing }

func TestContextTreeLayout(t *testing.T) {
	t.Run("minimal", func(t *testing.T) {
		ct := &ContextTree{}
		got := ct.Layout()
		if got != "context/task.md                  the task as the agent received it" {
			t.Fatalf("unexpected minimal layout:\n%s", got)
		}
	})

	t.Run("full_with_overflow_and_names_mode", func(t *testing.T) {
		ct := &ContextTree{
			SourceFiles:      2,
			Decisions:        1,
			Rollouts:         []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7", "r8"},
			Deliverables:     []string{"r1"},
			DeliverablesMode: "names",
			HarnessFiles:     3,
			Pool:             []string{"p1", "p2"},
			Library:          true,
		}
		got := ct.Layout()
		for _, want := range []string{
			"context/task.md",
			"context/source/",
			"context/decisions/",
			"r1.md, r2.md, r3.md, r4.md, r5.md, r6.md (+2 more)",
			"names only",
			"(3 files)",
			"2 candidates",
			"context/library/",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("layout missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("contents_mode", func(t *testing.T) {
		ct := &ContextTree{
			Rollouts:         []string{"base"},
			Deliverables:     []string{"base"},
			DeliverablesMode: "contents",
		}
		got := ct.Layout()
		if !strings.Contains(got, "one per artifact") || strings.Contains(got, "more)") {
			t.Fatalf("unexpected contents layout:\n%s", got)
		}
	})
}

func TestBuildContentsModeAndOverrides(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	if err := os.MkdirAll(filepath.Join(srcDir, "__pycache__"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(srcDir, "input.txt"), "hello café\r\nline2\r\n")
	mustWrite(t, filepath.Join(srcDir, "__pycache__", "mod.pyc"), "ignored")
	mustWrite(t, filepath.Join(srcDir, "reference_answer.txt"), "must not copy")
	mustWrite(t, filepath.Join(srcDir, "nested", "secret_key.json"), "must not copy")

	harnessDir := filepath.Join(tmp, "harness")
	mustWrite(t, filepath.Join(harnessDir, "systemprompt.md"), "Line 1\nLine 2\n")
	mustWrite(t, filepath.Join(harnessDir, "scripts", "run.py"), "print('hi')\n")
	mustWrite(t, filepath.Join(harnessDir, "__pycache__", "cached.pyc"), "skip")
	mustWrite(t, filepath.Join(harnessDir, "stray.pyc"), "skip")

	poolDir := filepath.Join(tmp, "pool_cand")
	mustWrite(t, filepath.Join(poolDir, "systemprompt.md"), "Line 1\nLine 2 edited\n")
	mustWrite(t, filepath.Join(poolDir, "scripts", "run.py"), "print('hi')\n")

	libDir := filepath.Join(tmp, "library")
	mustWrite(t, filepath.Join(libDir, "INDEX.md"), "# Library\n")
	mustWrite(t, filepath.Join(libDir, "keep.pyc"), "copyTreeAll keeps this")

	imgDir := filepath.Join(tmp, "imgs")
	var imgs []string
	for i := 0; i < 10; i++ {
		p := filepath.Join(imgDir, fmt.Sprintf("img_%02d.png", i))
		mustWrite(t, p, "pngdata")
		imgs = append(imgs, p)
	}
	rawAsset := filepath.Join(tmp, "raw", "sheet.xlsx")
	mustWrite(t, rawAsset, "xlsxbytes")

	adapter := newStubAdapter("test-bench")
	adapter.taskPrompt = "Reconcile café ledger\r\n"
	adapter.taskFilesDir = srcDir
	adapter.taskFilesOK = true
	adapter.delivFiles = map[string]string{
		"dir/report":  "report body",
		"already.txt": "already txt",
		"":            "empty name body",
	}
	adapter.delivImages = imgs
	adapter.delivAssets = []string{rawAsset}

	dest := filepath.Join(tmp, "ctx")
	mustWrite(t, filepath.Join(dest, "stale.txt"), "should be deleted")

	override := 42
	run1 := model.RunView{Label: "base", RunDir: filepath.Join(tmp, "run1")}
	poolRun := model.RunView{Label: "cand1", RunDir: filepath.Join(tmp, "run_pool")}

	ct, err := Build(dest, adapter, "t1", []model.RunView{run1}, BuildOptions{
		HarnessDir: harnessDir,
		LibraryDir: libDir,
		Pool: []PoolEntry{
			{Label: "cand1", Dir: poolDir, Run: &poolRun},
		},
		Decisions: map[string]string{
			"inv1": "Kept signed total",
			"dom1": "",
		},
		ObsTrunc: &override,
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "stale.txt")); !os.IsNotExist(err) {
		t.Fatal("expected stale file in dest to be removed")
	}
	if ct.SourceFiles != 1 || ct.HarnessFiles != 2 || !ct.Library || ct.Decisions != 2 || len(ct.Pool) != 1 || ct.DeliverablesMode != "contents" {
		t.Fatalf("unexpected ContextTree counts: %+v", ct)
	}
	if got := mustRead(t, filepath.Join(dest, "task.md")); got != "Reconcile café ledger\r\n" {
		t.Fatalf("unexpected task.md: %q", got)
	}
	if got := mustRead(t, filepath.Join(dest, "rollouts", "base.md")); !strings.Contains(got, "trunc=42") {
		t.Fatalf("ObsTrunc override not applied: %q", got)
	}
	if got := mustRead(t, filepath.Join(dest, "decisions", "dom1.md")); got != "No decision notes returned." {
		t.Fatalf("expected default decision note, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "source", "reference_answer.txt")); !os.IsNotExist(err) {
		t.Fatal("leak file copied into source/")
	}
	if _, err := os.Stat(filepath.Join(dest, "source", "__pycache__")); !os.IsNotExist(err) {
		t.Fatal("__pycache__ copied into source/")
	}
	if _, err := os.Stat(filepath.Join(dest, "harness", "stray.pyc")); !os.IsNotExist(err) {
		t.Fatal(".pyc copied into harness/")
	}
	if _, err := os.Stat(filepath.Join(dest, "library", "keep.pyc")); err != nil {
		t.Fatal("expected copyTreeAll to preserve library/keep.pyc")
	}

	delivDir := filepath.Join(dest, "deliverables", "base")
	for _, rel := range []string{"dir__report.txt", "already.txt", "unnamed.txt", "INDEX.md"} {
		if _, err := os.Stat(filepath.Join(delivDir, rel)); err != nil {
			t.Errorf("missing deliverable file %s: %v", rel, err)
		}
	}
	imgEntries, err := os.ReadDir(filepath.Join(delivDir, "images"))
	if err != nil || len(imgEntries) != 8 {
		t.Fatalf("expected 8 images cap, got %d (err=%v)", len(imgEntries), err)
	}
	if idx := mustRead(t, filepath.Join(delivDir, "INDEX.md")); !strings.Contains(idx, "`raw/` holds the binary originals") {
		t.Fatalf("expected raw note in INDEX.md:\n%s", idx)
	}
	diff := mustRead(t, filepath.Join(dest, "pool", "cand1", "harness.diff"))
	if !strings.Contains(diff, "--- current/systemprompt.md") || !strings.Contains(diff, "+Line 2 edited") {
		t.Fatalf("unexpected pool harness.diff:\n%s", diff)
	}
	if prod := mustRead(t, filepath.Join(dest, "pool", "cand1", "produced.md")); prod != "deliverable text" {
		t.Fatalf("unexpected pool produced.md: %q", prod)
	}
}

func TestBuildNamesModeAndFallbacks(t *testing.T) {
	tmp := t.TempDir()

	t.Run("names_mode_with_listing", func(t *testing.T) {
		adapter := newStubAdapter("names-bench")
		adapter.spec.ProposerDeliverables = "names"
		adapter.delivListing = []string{"out/a.csv", "it's.md"}
		dest := filepath.Join(tmp, "names1")
		poolRun := model.RunView{Label: "p1", RunDir: filepath.Join(tmp, "rp1")}
		ct, err := Build(dest, adapter, "t1", []model.RunView{{Label: "r1", RunDir: filepath.Join(tmp, "r1")}}, BuildOptions{
			Pool: []PoolEntry{{Label: "p1", Run: &poolRun}},
		})
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		if ct.DeliverablesMode != "names" {
			t.Fatalf("expected names mode, got %q", ct.DeliverablesMode)
		}
		idx := mustRead(t, filepath.Join(dest, "deliverables", "r1", "INDEX.md"))
		if !strings.Contains(idx, "CONTENTS ARE WITHHELD") || !strings.Contains(idx, `['out/a.csv', "it's.md"]`) {
			t.Fatalf("unexpected listing INDEX.md:\n%s", idx)
		}
		prod := mustRead(t, filepath.Join(dest, "pool", "p1", "produced.md"))
		if !strings.Contains(prod, "CONTENTS ARE WITHHELD") {
			t.Fatalf("unexpected pool produced.md in names mode:\n%s", prod)
		}
	})

	t.Run("names_mode_without_listing_provider", func(t *testing.T) {
		type bareAdapter struct{ model.BenchmarkAdapter }
		base := newStubAdapter("bare-names")
		base.spec.ProposerDeliverables = "names"
		ba := bareAdapter{BenchmarkAdapter: base}
		dest := filepath.Join(tmp, "names_bare")
		if _, err := Build(dest, ba, "t1", []model.RunView{{Label: "r1", RunDir: filepath.Join(tmp, "r1")}}, BuildOptions{}); err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		idx := mustRead(t, filepath.Join(dest, "deliverables", "r1", "INDEX.md"))
		if !strings.Contains(idx, "implements no deliverable_listing") {
			t.Fatalf("expected missing listing note, got:\n%s", idx)
		}
	})

	t.Run("empty_and_panicking_deliverable_text", func(t *testing.T) {
		adapter := newStubAdapter("fallback-deliv")
		adapter.delivTextFn = func(runDir string) string {
			if strings.Contains(runDir, "panic") {
				panic("boom deliverable")
			}
			return ""
		}
		dest := filepath.Join(tmp, "deliv_fb")
		_, err := Build(dest, adapter, "t1", []model.RunView{
			{Label: "empty", RunDir: filepath.Join(tmp, "empty")},
			{Label: "bad", RunDir: filepath.Join(tmp, "panic")},
		}, BuildOptions{})
		if err != nil {
			t.Fatalf("Build failed: %v", err)
		}
		if got := mustRead(t, filepath.Join(dest, "deliverables", "empty.md")); got != "(no deliverable produced)" {
			t.Fatalf("unexpected empty deliverable: %q", got)
		}
		if got := mustRead(t, filepath.Join(dest, "deliverables", "bad.md")); !strings.Contains(got, "boom deliverable") {
			t.Fatalf("unexpected panicked deliverable: %q", got)
		}
	})

	t.Run("partial_and_total_trajectory_failures", func(t *testing.T) {
		adapter := newStubAdapter("traj-fail")
		adapter.trajFn = func(runDir string, _ int) string {
			if strings.Contains(runDir, "bad") {
				panic("traj boom")
			}
			return "ok traj"
		}
		dest := filepath.Join(tmp, "partial")
		poolBad := model.RunView{Label: "pb", RunDir: filepath.Join(tmp, "badpool")}
		ct, err := Build(dest, adapter, "t1", []model.RunView{
			{Label: "good", RunDir: filepath.Join(tmp, "good")},
			{Label: "bad1", RunDir: filepath.Join(tmp, "bad1")},
		}, BuildOptions{Pool: []PoolEntry{{Label: "pb", Run: &poolBad}}})
		if err != nil {
			t.Fatalf("Build should succeed with one valid rollout: %v", err)
		}
		if len(ct.Rollouts) != 1 || ct.Rollouts[0] != "good" || len(ct.Failed) != 1 {
			t.Fatalf("unexpected rollout/failure lists: %+v", ct)
		}
		if got := mustRead(t, filepath.Join(dest, "pool", "pb", "rollout.md")); !strings.Contains(got, "traj boom") {
			t.Fatalf("expected pool unavailable note, got %q", got)
		}

		// All rollouts fail -> error, capped at 4 shown failures.
		var allBad []model.RunView
		for i := 1; i <= 6; i++ {
			allBad = append(allBad, model.RunView{Label: fmt.Sprintf("b%d", i), RunDir: filepath.Join(tmp, fmt.Sprintf("bad%d", i))})
		}
		_, err = Build(filepath.Join(tmp, "allbad"), adapter, "t1", allBad, BuildOptions{})
		if err == nil || !strings.Contains(err.Error(), "no trajectory could be rendered for ANY rollout") {
			t.Fatalf("expected total failure error, got %v", err)
		}
		if strings.Contains(err.Error(), "b5:") {
			t.Fatalf("expected at most 4 failures in error message, got %v", err)
		}
	})
}

func TestBuildRejectsLeaksAndVerdicts(t *testing.T) {
	tmp := t.TempDir()

	t.Run("harness_leak_glob", func(t *testing.T) {
		adapter := newStubAdapter("leak")
		hDir := filepath.Join(tmp, "h_leak")
		mustWrite(t, filepath.Join(hDir, "reference_answer.txt"), "42")
		_, err := Build(filepath.Join(tmp, "ctx_hl"), adapter, "t1", nil, BuildOptions{HarnessDir: hDir})
		if err == nil || !strings.Contains(err.Error(), "answer-key path(s)") {
			t.Fatalf("expected leak error, got %v", err)
		}
	})

	t.Run("pool_leak_glob", func(t *testing.T) {
		adapter := newStubAdapter("leak")
		pDir := filepath.Join(tmp, "p_leak")
		mustWrite(t, filepath.Join(pDir, "sub", "reference_answer.txt"), "42")
		_, err := Build(filepath.Join(tmp, "ctx_pl"), adapter, "t1", nil, BuildOptions{Pool: []PoolEntry{{Label: "p1", Dir: pDir}}})
		if err == nil || !strings.Contains(err.Error(), "answer-key path(s)") {
			t.Fatalf("expected pool leak error, got %v", err)
		}
	})

	t.Run("library_leak_glob_and_empty_library", func(t *testing.T) {
		adapter := newStubAdapter("leak")
		emptyLib := filepath.Join(tmp, "empty_lib")
		if err := os.MkdirAll(emptyLib, 0o755); err != nil {
			t.Fatal(err)
		}
		ct, err := Build(filepath.Join(tmp, "ctx_el"), adapter, "t1", nil, BuildOptions{LibraryDir: emptyLib})
		if err != nil || ct.Library {
			t.Fatalf("empty library should be ignored, got lib=%v err=%v", ct.Library, err)
		}
		libLeak := filepath.Join(tmp, "lib_leak")
		mustWrite(t, filepath.Join(libLeak, "secret_data.json"), "{}")
		_, err = Build(filepath.Join(tmp, "ctx_ll"), adapter, "t1", nil, BuildOptions{LibraryDir: libLeak})
		if err == nil || !strings.Contains(err.Error(), "answer-key path(s)") {
			t.Fatalf("expected library leak error, got %v", err)
		}
	})

	t.Run("task_prompt_grader_verdict", func(t *testing.T) {
		adapter := newStubAdapter("verdict")
		adapter.taskPrompt = `do not leak "pass_rate": 0.9`
		_, err := Build(filepath.Join(tmp, "ctx_v"), adapter, "t1", nil, BuildOptions{})
		if err == nil || !strings.Contains(err.Error(), "grader verdict") {
			t.Fatalf("expected grader verdict error, got %v", err)
		}
	})
}

func TestCopySourceEdgeCases(t *testing.T) {
	tmp := t.TempDir()
	// Adapter without TaskFilesProvider.
	type noFilesAdapter struct{ model.BenchmarkAdapter }
	base := newStubAdapter("nf")
	n, err := CopySource(noFilesAdapter{base}, "t1", tmp)
	if err != nil || n != 0 {
		t.Fatalf("expected 0, nil; got %d, %v", n, err)
	}
	base.taskFilesOK = false
	n, err = CopySource(base, "t1", tmp)
	if err != nil || n != 0 {
		t.Fatalf("expected 0, nil when TaskFiles returns false; got %d, %v", n, err)
	}
	base.taskFilesOK = true
	base.taskFilesDir = filepath.Join(tmp, "missing_dir")
	n, err = CopySource(base, "t1", tmp)
	if err != nil || n != 0 {
		t.Fatalf("expected 0, nil when TaskFiles dir missing; got %d, %v", n, err)
	}
}

func TestAssertNoLeakPathsAndGraderVerdicts(t *testing.T) {
	tmp := t.TempDir()
	if err := AssertNoLeakPaths(filepath.Join(tmp, "nope"), []string{"*.txt"}); err != nil {
		t.Fatalf("expected nil for missing root, got %v", err)
	}
	if err := AssertNoLeakPaths(tmp, nil); err != nil {
		t.Fatalf("expected nil for empty patterns, got %v", err)
	}
	leakRoot := filepath.Join(tmp, "leaks")
	for i := 0; i < 10; i++ {
		mustWrite(t, filepath.Join(leakRoot, fmt.Sprintf("sub/key_%02d.ans", i)), "x")
	}
	err := AssertNoLeakPaths(leakRoot, []string{`./sub\*.ans`})
	if err == nil || !strings.Contains(err.Error(), "key_00.ans") || strings.Contains(err.Error(), "key_08.ans") {
		t.Fatalf("expected capped sorted leak error, got %v", err)
	}

	if err := AssertNoGraderVerdicts(filepath.Join(tmp, "nope")); err != nil {
		t.Fatalf("expected nil for missing root, got %v", err)
	}

	nameRoot := filepath.Join(tmp, "vname")
	mustWrite(t, filepath.Join(nameRoot, "deterministic_eval_summary.json"), "{}")
	if err := AssertNoGraderVerdicts(nameRoot); err == nil || !strings.Contains(err.Error(), "in its NAME") {
		t.Fatalf("expected filename verdict error, got %v", err)
	}

	bodyRoot := filepath.Join(tmp, "vbody")
	// Binary extension is ignored; UTF-8 multibyte text in .md is scanned.
	mustWrite(t, filepath.Join(bodyRoot, "diagram.png"), `"passed_count": 3`)
	if err := AssertNoGraderVerdicts(bodyRoot); err != nil {
		t.Fatalf("binary extension should be skipped, got %v", err)
	}
	mustWrite(t, filepath.Join(bodyRoot, "notes"), "café résumé "+`"test_pass_rate": 1.0`+" end")
	if err := AssertNoGraderVerdicts(bodyRoot); err == nil || !strings.Contains(err.Error(), "contains marker") {
		t.Fatalf("expected content verdict error for extensionless file, got %v", err)
	}

	if err := AssertTreeHasNoGraderVerdicts(model.Tree{"README.md": "clean"}); err != nil {
		t.Fatalf("clean tree failed: %v", err)
	}
	if err := AssertTreeHasNoGraderVerdicts(model.Tree{"deterministic_eval_result.txt": "x"}); err == nil || !strings.Contains(err.Error(), "in its NAME") {
		t.Fatalf("expected tree name verdict error, got %v", err)
	}
	if err := AssertTreeHasNoGraderVerdicts(model.Tree{"skills/a/SKILL.md": strings.Repeat("a", 80) + "Judge findings on the rendered result" + strings.Repeat("b", 150)}); err == nil || !strings.Contains(err.Error(), "contains grader-verdict marker") {
		t.Fatalf("expected tree body verdict error, got %v", err)
	}
	if err := AssertTreeHasNoGraderVerdicts(model.Tree{"assets/chart.png": `"pass_rate": 0.5`}); err != nil {
		t.Fatalf("expected non-text extension skipped in tree, got %v", err)
	}
}

func TestMission(t *testing.T) {
	ct := &ContextTree{Rollouts: []string{"base"}, HarnessFiles: 1}
	got := Mission(ct, "  Do the work.  \n")
	for _, want := range []string{"Do the work.", "# YOUR EVIDENCE", "context/task.md", "context/rollouts/", "renderer-truncation marker"} {
		if !strings.Contains(got, want) {
			t.Errorf("Mission missing %q:\n%s", want, got)
		}
	}
	if strings.HasPrefix(got, " ") {
		t.Fatalf("expected Mission job to be trimmed, got %q", got[:20])
	}
}

func TestFnmatchAndMatchClass(t *testing.T) {
	cases := []struct {
		name, pat string
		want      bool
	}{
		{"a/b/c.txt", "*.txt", true},
		{"a/b/c.txt", "a/?/c.txt", true},
		{"abc", "a[bB]c", true},
		{"adc", "a[a-c]c", false},
		{"adc", "a[!a-c]c", true},
		{"adc", "a[^a-c]c", true},
		// Unclosed '[' matches literally, matching Python fnmatch.
		{"a[b", "a[b", true},
		{"a[", "a[", true},
		{"axb", "a[b", false},
		{"a[", "a[bc]", false},
		{"xxxyyyzzz", "*y*z*", true},
		{"abc", "abc***", true},
		{"abcd", "a*d", true},
		{"abc", "a*d", false},
		{"", "*", true},
	}
	for _, tc := range cases {
		if got := fnmatchAt(tc.name, tc.pat); got != tc.want {
			t.Errorf("fnmatchAt(%q, %q) = %v, want %v", tc.name, tc.pat, got, tc.want)
		}
	}
	if got := fnmatch("Foo/Bar.TXT", "foo/*.txt"); got != isWindows {
		t.Errorf("fnmatch case sensitivity mismatch: got %v, isWindows=%v", got, isWindows)
	}
}

func TestUnifiedDiffAndPyRepr(t *testing.T) {
	if got := unifiedDiff("", "", "a", "b"); got != "" {
		t.Fatalf("expected empty diff for empty inputs, got %q", got)
	}
	if got := unifiedDiff("same\n", "same\n", "a", "b"); got != "" {
		t.Fatalf("expected empty diff for equal inputs, got %q", got)
	}
	// Missing trailing newline + UTF-8 + CRLF.
	d := unifiedDiff("café\r\nnoeol", "café\r\nchanged\n", "old.txt", "new.txt")
	if !strings.Contains(d, "--- old.txt\n+++ new.txt\n") || !strings.Contains(d, `\ No newline at end of file`) || !strings.Contains(d, "+changed\n") {
		t.Fatalf("unexpected diff:\n%s", d)
	}
	// Two distant changes -> two hunks.
	a := strings.Repeat("keep\n", 12)
	bLines := strings.Split(strings.TrimSuffix(a, "\n"), "\n")
	bLines[0] = "mod0"
	bLines[11] = "mod11"
	b := strings.Join(bLines, "\n") + "\n"
	d2 := unifiedDiff(a, b, "a", "b")
	if count := strings.Count(d2, "@@ "); count != 2 {
		t.Fatalf("expected 2 hunks, got %d:\n%s", count, d2)
	}

	got := pyListRepr([]string{"simple", "it's", `both"'`, "a\\b\n\r\t"})
	want := `['simple', "it's", 'both"\'', 'a\\b\n\r\t']`
	if got != want {
		t.Fatalf("pyListRepr = %s, want %s", got, want)
	}
}

func mustWrite(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
