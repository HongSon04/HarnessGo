package jobbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
	"github.com/HongSon04/HarnessGo/v2/internal/substrate/opencode"
)

// withTempRepoRoot chdirs into a fresh temporary directory containing a dummy
// go.mod so config.Root() resolves to that isolated directory.
func withTempRepoRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "go.mod"), "module temp-test-root\n\ngo 1.22\n")
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})
	if r, err := filepath.EvalSymlinks(root); err == nil {
		return r
	}
	return root
}

// copyTestExeAs copies the currently running test binary to dst so it can be
// invoked with HARNESS2_TEST_HELPER in TestMain without external tools.
func copyTestExeAs(t *testing.T, dst string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAdapterBasicsAndSpec(t *testing.T) {
	runsDir := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", runsDir)

	if _, err := New("bad", "", "", 0); err == nil {
		t.Fatal("expected error for invalid substrate")
	}

	oc, err := New("oc", "split.json", "", 123)
	if err != nil {
		t.Fatalf("New(oc): %v", err)
	}
	if oc.Spec().Name != "jb" || oc.Spec().InstallMode != "workspace_agents_md" || !oc.Spec().AllowSubagents {
		t.Fatalf("unexpected oc spec: %+v", oc.Spec())
	}
	if oc.Substrate().Name() != "oc" {
		t.Fatalf("oc substrate = %q", oc.Substrate().Name())
	}
	if oc.timeout != 123 {
		t.Fatalf("oc timeout = %d, want 123", oc.timeout)
	}
	if err := oc.ValidateTree(model.Tree{}); err != nil {
		t.Fatalf("ValidateTree: %v", err)
	}

	cx, err := New("cx", "", "", 0)
	if err != nil {
		t.Fatalf("New(cx): %v", err)
	}
	if cx.Spec().InstallMode != "codex_root" || cx.Spec().AllowSubagents {
		t.Fatalf("unexpected cx spec: %+v", cx.Spec())
	}
	if cx.Substrate().Name() != "cx" || cx.timeout != defaultTimeout["cx"] {
		t.Fatalf("unexpected cx substrate/timeout: %s %d", cx.Substrate().Name(), cx.timeout)
	}

	fallbackSpec := MakeSpec("other")
	if fallbackSpec.InstallMode != "workspace_agents_md" || fallbackSpec.AllowSubagents {
		t.Fatalf("unexpected fallback spec: %+v", fallbackSpec)
	}

	if got := oc.DomainOf("lawyers/task1"); got != "lawyers" {
		t.Errorf("DomainOf nested = %q", got)
	}
	if got := oc.DomainOf("solo"); got != "solo" {
		t.Errorf("DomainOf flat = %q", got)
	}
	if p := oc.PromptsFor("lawyers/task1"); !strings.Contains(p.DomainGuidance, "PROFESSION LENS") {
		t.Errorf("PromptsFor missing profession lens: %q", p.DomainGuidance)
	}
	if !strings.HasSuffix(filepath.ToSlash(oc.BaseHarness()), "third_party/jb_runner/harness_baseline_oc") {
		t.Errorf("oc BaseHarness = %q", oc.BaseHarness())
	}
	if !strings.HasSuffix(filepath.ToSlash(cx.BaseHarness()), "third_party/jb_runner/codex_base_harness") {
		t.Errorf("cx BaseHarness = %q", cx.BaseHarness())
	}
	if !strings.HasSuffix(filepath.ToSlash(cxRunner()), "third_party/jb_runner/run_benchmark_codex_cli_adapt.sh") {
		t.Errorf("cxRunner = %q", cxRunner())
	}
	if got := ocRunner(); !strings.Contains(filepath.Base(got), "harness2-jb-runner") {
		t.Errorf("ocRunner = %q", got)
	}
}

func TestTasksDatasetAndEnsureStoreTask(t *testing.T) {
	root := withTempRepoRoot(t)
	store := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())

	a, err := New("oc", "", store, 60)
	if err != nil {
		t.Fatal(err)
	}

	// Empty dataset yields nil/errors.
	if got := a.Tasks("all"); got != nil {
		t.Fatalf("expected nil tasks on empty repo, got %v", got)
	}
	if _, err := a.TasksE("all"); err == nil {
		t.Fatal("expected TasksE error on empty repo")
	}
	if got := a.ReferenceDomainOrder(); got != nil {
		t.Fatalf("expected nil ReferenceDomainOrder on empty repo, got %v", got)
	}
	if got := a.TaskPrompt("lawyers/t1"); got != "" {
		t.Fatalf("expected empty prompt, got %q", got)
	}
	if _, ok := a.TaskFiles("lawyers/t1"); ok {
		t.Fatal("expected TaskFiles=false for missing task")
	}
	if _, err := a.ensureStoreTask("lawyers/t1"); err == nil {
		t.Fatal("expected ensureStoreTask error for missing dataset task")
	}

	// Populate fake JobBench dataset tasks.
	jbMain := filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main")
	writeTestFile(t, filepath.Join(jbMain, "lawyers", "t1", "task_folder", "TASK_INSTRUCTIONS.txt"), "Draft brief.")
	writeTestFile(t, filepath.Join(jbMain, "lawyers", "t1", "task_folder", "ref.txt"), "reference data")
	writeTestFile(t, filepath.Join(jbMain, "statisticians", "t2", "task_folder", "TASK_INSTRUCTIONS.txt"), "Compute stats.")

	if got := a.Tasks("all"); !reflect.DeepEqual(got, []string{"lawyers/t1", "statisticians/t2"}) {
		t.Fatalf("Tasks(all) = %v", got)
	}
	if got := a.Tasks("invalid-split"); got != nil {
		t.Fatalf("Tasks(invalid-split) = %v, want nil", got)
	}
	if got := a.ReferenceDomainOrder(); !reflect.DeepEqual(got, []string{"lawyers", "statisticians"}) {
		t.Fatalf("ReferenceDomainOrder = %v", got)
	}
	if got := a.TaskPrompt("lawyers/t1"); got != "Draft brief." {
		t.Fatalf("TaskPrompt = %q", got)
	}
	tf, ok := a.TaskFiles("lawyers/t1")
	if !ok || !strings.HasSuffix(filepath.ToSlash(tf), "lawyers/t1/task_folder") {
		t.Fatalf("TaskFiles = (%q, %v)", tf, ok)
	}

	// ensureStoreTask copies inputs once and reuses them on subsequent calls.
	dst, err := a.ensureStoreTask("lawyers/t1")
	if err != nil {
		t.Fatalf("ensureStoreTask: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "ref.txt"))
	if err != nil || string(data) != "reference data" {
		t.Fatalf("copied ref.txt = %q, err=%v", string(data), err)
	}
	// Modify destination and ensure second call returns cached dst without recopying.
	writeTestFile(t, filepath.Join(dst, "ref.txt"), "cached")
	dst2, err := a.ensureStoreTask("lawyers/t1")
	if err != nil || dst2 != dst {
		t.Fatalf("second ensureStoreTask = (%q, %v)", dst2, err)
	}
	data2, _ := os.ReadFile(filepath.Join(dst2, "ref.txt"))
	if string(data2) != "cached" {
		t.Fatalf("second ensureStoreTask overwrote cached dir: %q", string(data2))
	}
}

func TestDeliveredArtifactsIntactAndExecuteFlow(t *testing.T) {
	root := withTempRepoRoot(t)
	store := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())

	jbMain := filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main")
	writeTestFile(t, filepath.Join(jbMain, "lawyers", "t1", "task_folder", "TASK_INSTRUCTIONS.txt"), "Do legal work.")
	harnessDir := t.TempDir()
	writeTestFile(t, filepath.Join(harnessDir, "systemprompt.md"), "You are a helpful lawyer.")

	a, err := New("oc", "", store, 30)
	if err != nil {
		t.Fatal(err)
	}

	// Delivered checks.
	if a.Delivered(filepath.Join(store, "missing")) {
		t.Error("Delivered true on missing dir")
	}
	emptyDir := t.TempDir()
	if a.Delivered(emptyDir) {
		t.Error("Delivered true on empty dir")
	}
	if got := a.outputFingerprint(emptyDir); got != "" {
		t.Errorf("outputFingerprint(empty) = %q", got)
	}

	// ArtifactsIntact negative cases.
	if a.ArtifactsIntact(filepath.Join(store, "bad")) {
		t.Error("ArtifactsIntact true on non-model_output path")
	}
	runDir := a.outDir("lawyers/t1", "ns__r1")
	if a.ArtifactsIntact(runDir) {
		t.Error("ArtifactsIntact true without marker")
	}

	// Execute with stub launcher to cover fresh run, cache reuse, and re-roll.
	calls := 0
	a.substrate = &opencode.Substrate{
		Launcher: func(req model.RunRequest, inst model.Install) ([]string, error) {
			calls++
			lbl := strings.ReplaceAll(req.RunIDs[0], "/", "__")
			out := a.outDir(req.TaskRef, lbl)
			writeTestFile(t, filepath.Join(out, "memo.txt"), "deliverable v1")
			return []string{out}, nil
		},
	}

	gotDir, err := a.Execute("lawyers/t1", &harnessDir, "ns/r1", 0)
	if err != nil {
		t.Fatalf("Execute #1: %v", err)
	}
	if calls != 1 || gotDir != runDir {
		t.Fatalf("Execute #1 calls=%d dir=%q", calls, gotDir)
	}
	if !a.Delivered(runDir) || !a.ArtifactsIntact(runDir) {
		t.Fatal("expected Delivered and ArtifactsIntact after Execute")
	}

	// Second call must reuse cached artifacts without calling Launcher again.
	gotDir2, err := a.Execute("lawyers/t1", &harnessDir, "ns/r1", 10)
	if err != nil || gotDir2 != runDir || calls != 1 {
		t.Fatalf("Execute #2 (cache hit): calls=%d dir=%q err=%v", calls, gotDir2, err)
	}

	// Tamper with output to invalidate fingerprint -> must re-roll.
	writeTestFile(t, filepath.Join(runDir, "memo.txt"), "tampered")
	if a.ArtifactsIntact(runDir) {
		t.Fatal("expected ArtifactsIntact=false after tampering")
	}
	if _, err := a.Execute("lawyers/t1", &harnessDir, "ns/r1", 10); err != nil {
		t.Fatalf("Execute #3 (re-roll): %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected re-roll to invoke launcher, calls=%d", calls)
	}

	// Empty-output completion with trajectory events counts as ArtifactsIntact.
	emptyOut := a.outDir("lawyers/t1", "empty_lbl")
	emptyTraj := a.trajDir("lawyers/t1", "empty_lbl")
	if err := os.MkdirAll(emptyOut, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runmark.MarkComplete(emptyTraj, runmark.MarkOptions{
		RunID: "empty_lbl",
		Extra: map[string]any{"output_fingerprint": ""},
	}); err != nil {
		t.Fatal(err)
	}
	if a.ArtifactsIntact(emptyOut) {
		t.Error("empty output without trajectory events should not be intact")
	}
	writeTestFile(t, filepath.Join(emptyTraj, "a1.jsonl"), "{\"type\":\"text\"}\n")
	if !a.ArtifactsIntact(emptyOut) {
		t.Error("empty output with JSON trajectory event should be intact")
	}
}

func TestLaunchersRunnerArgvAndRunDetached(t *testing.T) {
	root := withTempRepoRoot(t)
	store := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())

	a, err := New("oc", "", store, 20)
	if err != nil {
		t.Fatal(err)
	}

	// launchCommon validation.
	if _, _, _, err := a.launchCommon(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: nil}); err == nil {
		t.Error("expected error for 0 run IDs")
	}
	if _, _, _, err := a.launchCommon(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"a", "b"}}); err == nil {
		t.Error("expected error for 2 run IDs")
	}
	taskRef, lbl, to, err := a.launchCommon(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"ns/r1"}, Timeout: 15})
	if err != nil || taskRef != "lawyers/t1" || lbl != "ns__r1" || to != 15 {
		t.Fatalf("launchCommon = (%q, %q, %d, %v)", taskRef, lbl, to, err)
	}

	// requireArtifacts cases.
	if _, err := a.requireArtifacts("lawyers/t1", "dead"); err == nil || !strings.Contains(err.Error(), "dead agent") {
		t.Fatalf("expected dead agent error, got %v", err)
	}
	writeTestFile(t, filepath.Join(a.trajDir("lawyers/t1", "notraj_deliv"), "a1.jsonl"), "{\"type\":\"step\"}\n")
	if _, err := a.requireArtifacts("lawyers/t1", "notraj_deliv"); err == nil || !strings.Contains(err.Error(), "trajectory without deliverables") {
		t.Fatalf("expected trajectory without deliverables error, got %v", err)
	}
	writeTestFile(t, filepath.Join(a.outDir("lawyers/t1", "oklbl"), "out.txt"), "hi")
	if got, err := a.requireArtifacts("lawyers/t1", "oklbl"); err != nil || got != a.outDir("lawyers/t1", "oklbl") {
		t.Fatalf("requireArtifacts ok = (%q, %v)", got, err)
	}

	// runnerArgv error and script cases.
	if _, err := runnerArgv(filepath.Join(root, "harness2-jb-runner")); err == nil {
		t.Error("expected missing Go runner error")
	}
	if _, err := runnerArgv(filepath.Join(root, "missing.py")); err == nil {
		t.Error("expected missing script runner error")
	}
	pyScript := filepath.Join(root, "fake_runner.py")
	writeTestFile(t, pyScript, "print('hi')\n")
	argv, err := runnerArgv(pyScript)
	if err != nil || len(argv) != 2 || argv[1] != pyScript {
		t.Fatalf("runnerArgv(py) = %v, %v", argv, err)
	}
	shScript := filepath.Join(root, "fake_runner.sh")
	writeTestFile(t, shScript, "#!/bin/sh\nexit 0\n")
	if _, lookErr := exec.LookPath("bash"); lookErr == nil {
		argv, err = runnerArgv(shScript)
		if err != nil || len(argv) != 2 || argv[1] != shScript {
			t.Fatalf("runnerArgv(sh) = %v, %v", argv, err)
		}
	}

	// runDetached exit0, exit3, and wall timeout.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := runDetached([]string{exe}, map[string]string{"HARNESS2_TEST_HELPER": "exit0"}, 10); err != nil {
		t.Fatalf("runDetached exit0: %v", err)
	}
	if err := runDetached([]string{exe}, map[string]string{"HARNESS2_TEST_HELPER": "exit3"}, 10); err == nil || !strings.Contains(err.Error(), "status 3") {
		t.Fatalf("runDetached exit3 = %v", err)
	}
	if err := runDetached([]string{exe}, map[string]string{"HARNESS2_TEST_HELPER": "sleep"}, 1); err == nil || !strings.Contains(err.Error(), "wall timeout") {
		t.Fatalf("runDetached timeout = %v", err)
	}

	// launchOpencode preflight failure then full launch with fake Go runner.
	staged := t.TempDir()
	writeTestFile(t, filepath.Join(staged, "systemprompt.md"), "Prompt")
	if _, err := a.launchOpencode(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"ns/r2"}, Timeout: 10}, model.Install{StagingDir: staged}); err == nil {
		t.Error("expected launchOpencode preflight failure without opencode checkout")
	}

	// Set up fake opencode checkout, fake bun, and fake harness2-jb-runner binary.
	writeTestFile(t, filepath.Join(config.OpencodeDir(), "packages", "opencode", "src", "index.ts"), "// stub")
	writeTestFile(t, config.Bun(), "stub")
	runnerName := "harness2-jb-runner"
	if runtime.GOOS == "windows" {
		runnerName += ".exe"
	}
	fakeRunner := filepath.Join(root, runnerName)
	copyTestExeAs(t, fakeRunner)
	if got := goRunnerPath(); got == "" {
		t.Fatal("expected goRunnerPath to find fake runner in temp root")
	}
	if argv, err := runnerArgv(fakeRunner); err != nil || len(argv) != 1 {
		t.Fatalf("runnerArgv(go runner) = %v, %v", argv, err)
	}

	// Pre-seed output so launchOpencode succeeds after fake runner exits 0.
	t.Setenv("HARNESS2_TEST_HELPER", "exit0")
	writeTestFile(t, filepath.Join(a.outDir("lawyers/t1", "ns__r2"), "res.txt"), "done")
	dirs, err := a.launchOpencode(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"ns/r2"}, Timeout: 10}, model.Install{StagingDir: staged})
	if err != nil || len(dirs) != 1 || dirs[0] != a.outDir("lawyers/t1", "ns__r2") {
		t.Fatalf("launchOpencode = (%v, %v)", dirs, err)
	}

	// launchCodex error paths (bad runIDs, preflight failure, stale config).
	cx, err := New("cx", "", store, 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cx.launchCodex(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: nil}, model.Install{}); err == nil {
		t.Error("expected launchCodex error on empty RunIDs")
	}
	if _, err := cx.launchCodex(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"r1"}}, model.Install{}); err == nil {
		t.Error("expected launchCodex preflight error")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("HARNESS2_CODEX_BASE_URL", srv.URL)
	t.Setenv("HARNESS2_CODEX_API_KEY", "test_key_"+"placeholder")
	t.Setenv("HARNESS2_CODEX_MODEL", "gpt-test")
	writeTestFile(t, filepath.Join(config.CodexDist(), "codex"), "stub")
	// Without CODEX_HOME/config.toml, launchCodex fails with stale config error.
	if _, err := cx.launchCodex(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"r1"}, Timeout: 10}, model.Install{StagingDir: staged}); err == nil || !strings.Contains(err.Error(), "config.toml") {
		t.Fatalf("expected stale codex config error, got %v", err)
	}
	// Write matching config.toml -> fails on missing cxRunner script.
	writeTestFile(t, filepath.Join(config.CodexHomeDir(), "config.toml"), "model = \"gpt-test\"\nbase_url = \""+srv.URL+"\"\n")
	if _, err := cx.launchCodex(model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"r1"}, Timeout: 10}, model.Install{StagingDir: staged}); err == nil || !strings.Contains(err.Error(), "JobBench runner missing") {
		t.Fatalf("expected missing cx runner error, got %v", err)
	}
}

func TestPreflightOCAndCX(t *testing.T) {
	_ = withTempRepoRoot(t)
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())

	oc, err := New("oc", "", t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := oc.Preflight(); err == nil {
		t.Fatal("expected oc Preflight to fail without opencode")
	}
	writeTestFile(t, filepath.Join(config.OpencodeDir(), "packages", "opencode", "src", "index.ts"), "// stub")
	writeTestFile(t, config.Bun(), "stub")
	if err := oc.Preflight(); err == nil || !strings.Contains(err.Error(), "judge.py") {
		t.Fatalf("expected missing judge.py error, got %v", err)
	}
	writeTestFile(t, filepath.Join(config.JBRepo(), "eval", "judge.py"), "# stub")
	if err := oc.Preflight(); err == nil || !strings.Contains(err.Error(), "judge interpreter missing") {
		t.Fatalf("expected missing judge python error, got %v", err)
	}
	writeTestFile(t, config.JBJudgePython(), "stub")
	if err := oc.Preflight(); err != nil {
		t.Fatalf("oc Preflight unexpected error: %v", err)
	}

	// Codex preflight checks.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("HARNESS2_CODEX_BASE_URL", srv.URL)
	t.Setenv("HARNESS2_CODEX_API_KEY", "cx_tok_"+"12345")
	t.Setenv("HARNESS2_CODEX_MODEL", "cx-model")
	writeTestFile(t, filepath.Join(config.CodexDist(), "codex"), "stub")

	cx, err := New("cx", "", t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := cx.Preflight(); err == nil || !strings.Contains(err.Error(), "config.toml") {
		t.Fatalf("expected stale config.toml error, got %v", err)
	}
	writeTestFile(t, filepath.Join(config.CodexHomeDir(), "config.toml"), "model = \"cx-model\"\nbase_url = \""+srv.URL+"\"\n")
	if err := cx.Preflight(); err != nil {
		t.Fatalf("cx Preflight unexpected error: %v", err)
	}
}

func TestDeliverablesExtractAndScore(t *testing.T) {
	root := withTempRepoRoot(t)
	store := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_JUDGE_MODEL", "gemini-2.5-pro")

	a, err := New("oc", "", store, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Missing directory paths.
	missing := filepath.Join(store, "does_not_exist")
	if got := a.DeliverableFiles(missing); len(got) != 0 {
		t.Errorf("DeliverableFiles(missing) = %v", got)
	}
	if got := a.DeliverableImages(missing); got != nil {
		t.Errorf("DeliverableImages(missing) = %v", got)
	}
	if got := a.DeliverableText(missing); got != "" {
		t.Errorf("DeliverableText(missing) = %q", got)
	}

	// Real directory falls back to rawExtract (since judge.py is absent) and caches.
	runDir := a.outDir("lawyers/t1", "lbl1")
	writeTestFile(t, filepath.Join(runDir, "memo.txt"), "Important findings.")
	writeTestFile(t, filepath.Join(runDir, "chart.png"), "fake-png")
	t.Cleanup(func() { cacheDrop(absPath(runDir)) })

	files := a.DeliverableFiles(runDir)
	if files["memo.txt"] != "Important findings." {
		t.Fatalf("DeliverableFiles = %#v", files)
	}
	if text := a.DeliverableText(runDir); !strings.Contains(text, "Important findings.") {
		t.Fatalf("DeliverableText = %q", text)
	}
	// rawExtract fallback stores images as []string; DeliverableImages must preserve them.
	if imgs := a.DeliverableImages(runDir); !reflect.DeepEqual(imgs, []string{filepath.Join(runDir, "chart.png")}) {
		t.Fatalf("DeliverableImages(rawExtract) = %v", imgs)
	}
	// Verify cache hit + DeliverableImages with []any slice (matches json.Unmarshal shape).
	imgDir := t.TempDir()
	cachePut(absPath(imgDir), map[string]any{
		"files":  map[string]any{"a.txt": "body"},
		"flat":   "flat text",
		"images": []any{"/tmp/a.png", "/tmp/b.jpg"},
	})
	t.Cleanup(func() { cacheDrop(absPath(imgDir)) })
	if imgs := a.DeliverableImages(imgDir); !reflect.DeepEqual(imgs, []string{"/tmp/a.png", "/tmp/b.jpg"}) {
		t.Fatalf("DeliverableImages(cached) = %v", imgs)
	}

	// Score with pre-existing judge details.
	_, own := a.detailsCandidates("lawyers/t1", "lbl1")
	details := map[string]any{
		"rubrics":     []any{map[string]any{"result": map[string]any{"criteria_count": 2, "criteria_passed": 2}}},
		"total_score": 5.0,
		"max_score":   5.0,
		"judge_model": "google/gemini-2.5-pro",
		"total_count": 1,
	}
	b, _ := json.Marshal(details)
	writeTestFile(t, own, string(b))
	gotScore, err := a.Score(runDir, "lawyers/t1")
	if err != nil || gotScore == nil || gotScore["n_passed"] != 5.0 || gotScore["all_pass"] != true {
		t.Fatalf("Score(cached) = (%#v, %v)", gotScore, err)
	}

	// Score with empty runDir -> noOutputScore from RUBRICS.json.
	emptyRun := a.outDir("lawyers/t1", "empty_run")
	if err := os.MkdirAll(emptyRun, 0o755); err != nil {
		t.Fatal(err)
	}
	// Missing RUBRICS.json -> nil score.
	if s, err := a.Score(emptyRun, "lawyers/t1"); err != nil || s != nil {
		t.Fatalf("Score(no rubrics) = (%#v, %v)", s, err)
	}
	rubricsPath := filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main", "lawyers", "t1", "RUBRICS.json")
	writeTestFile(t, rubricsPath, `{"rubrics":[
		{"weight": 2.5, "criterion": "single"},
		{"weight": 1.5, "criterion": ["c1", "c2"]},
		"ignore-non-map",
		{"weight": "not-a-float", "criterion": "x"}
	]}`)
	s, err := a.Score(emptyRun, "lawyers/t1")
	if err != nil || s == nil {
		t.Fatalf("Score(noOutputScore) = (%#v, %v)", s, err)
	}
	if s["n_passed"] != 0.0 || s["n_criteria"] != 4.0 || s["criteria_count"] != 3 || s["no_output"] != true {
		t.Fatalf("unexpected noOutputScore: %#v", s)
	}

	// noOutputScore with 0 total weight returns nil.
	writeTestFile(t, filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main", "lawyers", "zero", "RUBRICS.json"), `{"rubrics":[]}`)
	if got := a.noOutputScore("lawyers/zero"); got != nil {
		t.Fatalf("expected nil for zero-weight rubrics, got %#v", got)
	}

	// Score with deliverables triggers runJudge error paths & fake python execution.
	delivRun := a.outDir("lawyers/t1", "lbl2")
	writeTestFile(t, filepath.Join(delivRun, "out.txt"), "work")
	// Missing judge.py -> nil.
	if s, err := a.Score(delivRun, "lawyers/t1"); err != nil || s != nil {
		t.Fatalf("Score(missing judge.py) = (%#v, %v)", s, err)
	}
	writeTestFile(t, filepath.Join(config.JBRepo(), "eval", "judge.py"), "# stub")
	// Missing judge python -> nil.
	if s, err := a.Score(delivRun, "lawyers/t1"); err != nil || s != nil {
		t.Fatalf("Score(missing py) = (%#v, %v)", s, err)
	}
	copyTestExeAs(t, config.JBJudgePython())
	// Missing API key and no gcloud on PATH -> false.
	t.Setenv("HARNESS2_JUDGE_API_KEY", "")
	t.Setenv("PATH", t.TempDir())
	if a.runJudge("lawyers/t1", "lbl2", delivRun) {
		t.Fatal("expected runJudge=false without API token")
	}
	// With API key and fake python exiting 3 -> false.
	t.Setenv("HARNESS2_JUDGE_API_KEY", "fake_tok_"+"abc")
	t.Setenv("HARNESS2_TEST_HELPER", "exit3")
	if a.runJudge("lawyers/t1", "lbl2", delivRun) {
		t.Fatal("expected runJudge=false on exit 3")
	}
	// With fake python exiting 0 -> true; Score still returns nil since details file wasn't written.
	t.Setenv("HARNESS2_TEST_HELPER", "exit0")
	if !a.runJudge("lawyers/t1", "lbl2", delivRun) {
		t.Fatal("expected runJudge=true on exit 0")
	}
	if s, err := a.Score(delivRun, "lawyers/t1"); err != nil || s != nil {
		t.Fatalf("Score(after exit0 without details file) = (%#v, %v)", s, err)
	}
}

func TestJudgeScalarHelpersAndRunCmd(t *testing.T) {
	// truthy
	for _, tc := range []struct {
		v    any
		want bool
	}{
		{nil, false},
		{false, false},
		{true, true},
		{"", false},
		{"a", true},
		{float64(0), false},
		{float64(1.5), true},
		{int(0), false},
		{int(2), true},
		{int64(0), false},
		{int64(3), true},
		{json.Number("0"), false},
		{json.Number("4"), true},
		{[]any{}, false},
		{[]any{1}, true},
		{map[string]any{}, false},
		{map[string]any{"k": 1}, true},
		{struct{}{}, true},
	} {
		if got := truthy(tc.v); got != tc.want {
			t.Errorf("truthy(%#v) = %v, want %v", tc.v, got, tc.want)
		}
	}

	// pyInt
	for _, tc := range []struct {
		v    any
		want int
		ok   bool
	}{
		{nil, 0, true},
		{true, 1, true},
		{false, 0, true},
		{float64(7.9), 7, true},
		{int(4), 4, true},
		{int64(5), 5, true},
		{json.Number("6"), 6, true},
		{json.Number("bad"), 0, false},
		{" 42 ", 42, true},
		{"nope", 0, false},
		{[]any{}, 0, false},
	} {
		got, err := pyInt(tc.v)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("pyInt(%#v) = (%d, %v), want (%d, ok=%v)", tc.v, got, err, tc.want, tc.ok)
		}
	}

	// pyFloat
	for _, tc := range []struct {
		v    any
		want float64
		ok   bool
	}{
		{nil, 0, true},
		{true, 1, true},
		{false, 0, true},
		{float64(2.5), 2.5, true},
		{int(3), 3, true},
		{int64(4), 4, true},
		{json.Number("1.25"), 1.25, true},
		{" 3.5 ", 3.5, true},
		{"bad", 0, false},
		{[]any{}, 0, false},
	} {
		got, err := pyFloat(tc.v)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("pyFloat(%#v) = (%v, %v), want (%v, ok=%v)", tc.v, got, err, tc.want, tc.ok)
		}
	}

	// strOf
	for _, tc := range []struct {
		v    any
		want string
	}{
		{nil, ""},
		{"abc", "abc"},
		{true, "True"},
		{false, "False"},
		{float64(5), "5"},
		{float64(5.25), "5.25"},
		{int(9), "9"},
		{int64(10), "10"},
		{[]int{1, 2}, "[1,2]"},
	} {
		if got := strOf(tc.v); got != tc.want {
			t.Errorf("strOf(%#v) = %q, want %q", tc.v, got, tc.want)
		}
	}

	// jsonInt
	for _, tc := range []struct {
		v    any
		want int
		ok   bool
	}{
		{float64(3), 3, true},
		{float64(3.5), 0, false},
		{int(2), 2, true},
		{int64(4), 4, true},
		{json.Number("8"), 8, true},
		{json.Number("8.5"), 0, false},
		{"8", 0, false},
	} {
		got, ok := jsonInt(tc.v)
		if ok != tc.ok || got != tc.want {
			t.Errorf("jsonInt(%#v) = (%d, %v), want (%d, %v)", tc.v, got, ok, tc.want, tc.ok)
		}
	}

	// envList, findPython, runCmd
	el := envList(map[string]string{"A": "1"})
	if !reflect.DeepEqual(el, []string{"A=1"}) {
		t.Errorf("envList = %v", el)
	}
	_ = findPython()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, code, err := runCmd([]string{exe}, map[string]string{"HARNESS2_TEST_HELPER": "exit0"}, 10*time.Second); err != nil || code != 0 {
		t.Fatalf("runCmd exit0 = (%d, %v)", code, err)
	}
	if _, _, code, err := runCmd([]string{exe}, map[string]string{"HARNESS2_TEST_HELPER": "exit3"}, 10*time.Second); err != nil || code != 3 {
		t.Fatalf("runCmd exit3 = (%d, %v)", code, err)
	}
	if _, _, _, err := runCmd([]string{exe}, map[string]string{"HARNESS2_TEST_HELPER": "sleep"}, 300*time.Millisecond); err == nil {
		t.Fatal("expected runCmd timeout error")
	}
}

func TestPromptsRenderOpencodeTreeAndHelpers(t *testing.T) {
	ctx := renderCtx("lawyers")
	if ctx["domain_focus"] != "lawyers" || len(ctx["date"]) != 10 {
		t.Fatalf("unexpected renderCtx: %#v", ctx)
	}
	if got := interp("Hello {{ domain_focus }} {single} {{ missing }}", ctx); got != "Hello lawyers {single} " {
		t.Fatalf("interp = %q", got)
	}

	// ensureModeSubagent cases.
	already := "---\nmode: subagent\ndescription: x\n---\nbody"
	if got := ensureModeSubagent(already); got != already {
		t.Errorf("ensureModeSubagent(already) changed text: %q", got)
	}
	withFM := "---\ndescription: x\n---\nbody"
	if got := ensureModeSubagent(withFM); got != "---\nmode: subagent\ndescription: x\n---\nbody" {
		t.Errorf("ensureModeSubagent(withFM) = %q", got)
	}
	spacedFM := "  ---\ndescription: x\n---\nbody"
	if got := ensureModeSubagent(spacedFM); got != spacedFM {
		t.Errorf("ensureModeSubagent(spacedFM) = %q", got)
	}
	plain := "Just prose."
	if got := ensureModeSubagent(plain); !strings.HasPrefix(got, "---\nmode: subagent\ndescription: delegated subagent\n---\n\nJust prose.") {
		t.Errorf("ensureModeSubagent(plain) = %q", got)
	}

	// Full RenderOpencodeTree.
	staged := t.TempDir()
	writeTestFile(t, filepath.Join(staged, "systemprompt.md"), "Role: {{ domain_focus }}")
	writeTestFile(t, filepath.Join(staged, "skills", "audit", "SKILL.md"), "---\nname: audit\n---\nbody")
	writeTestFile(t, filepath.Join(staged, "skills", "audit", "scripts", "check.py"), "print(1)\n")
	writeTestFile(t, filepath.Join(staged, "sub_agents", "reviewer", "AGENT.md"), "Review work.")
	writeTestFile(t, filepath.Join(staged, "scripts", "calc.py"), "\"\"\"Calc helper.\"\"\"\n")
	writeTestFile(t, filepath.Join(staged, "scripts", "_internal.py"), "# ignored\n")
	writeTestFile(t, filepath.Join(staged, "plugin", "guard.ts"), "export default {}\n")
	writeTestFile(t, filepath.Join(staged, "plugin", "_skip.ts"), "// ignored\n")
	writeTestFile(t, filepath.Join(staged, "plugin", "notes.md"), "ignored")

	renderDir := filepath.Join(t.TempDir(), "rendered")
	if err := RenderOpencodeTree(staged, renderDir, ctx); err != nil {
		t.Fatalf("RenderOpencodeTree: %v", err)
	}
	for _, rel := range []string{
		"AGENTS.md",
		".opencode/skills/audit/SKILL.md",
		".opencode/skills/audit/scripts/check.py",
		".opencode/agent/reviewer.md",
		"scripts/calc.py",
		".opencode/plugin/guard.ts",
	} {
		if !isFile(filepath.Join(renderDir, filepath.FromSlash(rel))) {
			t.Errorf("expected rendered file %s", rel)
		}
	}
	if isFile(filepath.Join(renderDir, "scripts", "_internal.py")) {
		t.Error("_internal.py should be skipped")
	}
	if isFile(filepath.Join(renderDir, ".opencode", "plugin", "_skip.ts")) {
		t.Error("_skip.ts should be skipped")
	}
	agentBody, _ := os.ReadFile(filepath.Join(renderDir, ".opencode", "agent", "reviewer.md"))
	if !strings.Contains(string(agentBody), "mode: subagent") {
		t.Errorf("subagent missing frontmatter: %q", string(agentBody))
	}
}

func TestRunnerSettingsNoteExitValidationAndRunOne(t *testing.T) {
	root := withTempRepoRoot(t)

	// validateTaskID & validateLabel.
	if err := validateTaskID("lawyers/t1"); err != nil {
		t.Errorf("valid taskID failed: %v", err)
	}
	for _, bad := range []string{"", "a\x00b", "../escape", "a/../b", filepath.Join(root, "abs")} {
		if err := validateTaskID(bad); err == nil {
			t.Errorf("expected validateTaskID(%q) error", bad)
		}
	}
	if err := validateLabel("lbl_1"); err != nil {
		t.Errorf("valid label failed: %v", err)
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "a\x00b"} {
		if err := validateLabel(bad); err == nil {
			t.Errorf("expected validateLabel(%q) error", bad)
		}
	}

	// RunnerSettingsFromEnv errors and success.
	t.Setenv("MODEL_ID", "")
	t.Setenv("LABEL", "")
	t.Setenv("HARNESS_RENDER_DIR", "")
	t.Setenv("TASK_IDS", "")
	if _, err := RunnerSettingsFromEnv(); err == nil || !strings.Contains(err.Error(), "unset:") {
		t.Fatalf("expected unset env error, got %v", err)
	}
	if code := RunJobBenchOpencode(); code != 2 {
		t.Fatalf("RunJobBenchOpencode missing env = %d, want 2", code)
	}

	renderDir := t.TempDir()
	opencodeDir := t.TempDir()
	tasksBase := t.TempDir()
	t.Setenv("MODEL_ID", "anthropic/claude-sonnet")
	t.Setenv("LABEL", "lbl_test")
	t.Setenv("HARNESS_RENDER_DIR", renderDir)
	t.Setenv("TASK_IDS", "lawyers/t1")
	t.Setenv("OPENCODE_DIR", opencodeDir)
	t.Setenv("TASKS_BASE_DIR", tasksBase)
	t.Setenv("MAX_RETRIES", "1")
	t.Setenv("TIMEOUT_PER_TASK", "15")
	t.Setenv("AGENT_NAME", "build")
	t.Setenv("VARIANT", "high")
	t.Setenv("AGENT_STEPS", "25")

	if _, err := RunnerSettingsFromEnv(); err == nil || !strings.Contains(err.Error(), ".opencode") {
		t.Fatalf("expected missing .opencode error, got %v", err)
	}
	if err := os.MkdirAll(filepath.Join(renderDir, ".opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RunnerSettingsFromEnv(); err == nil || !strings.Contains(err.Error(), "OpenCode not installed") {
		t.Fatalf("expected missing opencode dir error, got %v", err)
	}
	if err := os.MkdirAll(filepath.Join(opencodeDir, "packages", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, err := RunnerSettingsFromEnv()
	if err != nil {
		t.Fatalf("RunnerSettingsFromEnv: %v", err)
	}
	if cfg.MaxRetries != 1 || cfg.TimeoutPerTask != "15" || cfg.AgentName != "build" || cfg.Variant != "high" {
		t.Fatalf("unexpected RunnerSettings: %+v", cfg)
	}

	// runnerCommand with AgentName & Variant.
	cmd := runnerCommand(cfg, t.TempDir(), "do it", "title")
	joined := strings.Join(cmd, " ")
	if !strings.Contains(joined, "--agent build") || !strings.Contains(joined, "--variant high") {
		t.Errorf("runnerCommand missing flags: %q", joined)
	}

	// noteExit across exit codes.
	trajFile := filepath.Join(t.TempDir(), "traj.jsonl")
	logFile := filepath.Join(t.TempDir(), "run.log")
	noteExit(trajFile, logFile, 0, "60", false)
	if _, err := os.Stat(trajFile); !os.IsNotExist(err) {
		t.Error("noteExit(0) should not write trajFile")
	}
	noteExit(trajFile, logFile, 124, "60", false)
	noteExit(trajFile, logFile, 137, "60", true)
	noteExit(trajFile, logFile, -15, "1m", false)
	noteExit(trajFile, logFile, 2, "60", true)
	trajBytes, err := os.ReadFile(trajFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"exit 124", "SIGKILL (137)", "signal 15", "status 2", "files already in the output directory"} {
		if !strings.Contains(string(trajBytes), want) {
			t.Errorf("noteExit output missing %q: %s", want, string(trajBytes))
		}
	}

	// stageTask, resetTask, stageSandbox, envValue, runner_helpers.
	ws := filepath.Join(t.TempDir(), "ws1")
	taskSrc := t.TempDir()
	writeTestFile(t, filepath.Join(taskSrc, "TASK_INSTRUCTIONS.txt"), "hello")
	writeTestFile(t, filepath.Join(renderDir, "AGENTS.md"), "# Agent")
	writeTestFile(t, filepath.Join(renderDir, "scripts", "h.py"), "pass")
	stageTask(taskSrc, renderDir, ws)
	stageSandbox(ws)
	t.Cleanup(func() { _ = os.RemoveAll(sandboxOf(ws)) })
	if !isFile(filepath.Join(ws, "AGENTS.md")) || !isFile(filepath.Join(ws, "scripts", "h.py")) || !isFile(filepath.Join(ws, "task_folder", "TASK_INSTRUCTIONS.txt")) {
		t.Fatal("stageTask did not copy expected files")
	}
	resetTask(taskSrc, ws)
	if !isDir(filepath.Join(ws, "output")) {
		t.Fatal("resetTask did not recreate output dir")
	}
	if got := envValue(map[string]string{"Path": "/bin"}, "PATH"); got != "/bin" {
		t.Errorf("envValue case-insensitive = %q", got)
	}
	if got := envValue(map[string]string{"A": "1"}, "MISSING"); got != "" {
		t.Errorf("envValue missing = %q", got)
	}
	_ = configOpencodeDir()
	_ = configJBRepo()
	scrubbed := configScrubEnv([]string{"KEEP_ME=ok", "OPENAI_API_KEY=" + "sk_test_" + "123"})
	if scrubbed["KEEP_ME"] != "ok" || scrubbed["OPENAI_API_KEY"] != "" {
		t.Errorf("configScrubEnv unexpected: %#v", scrubbed)
	}

	// RunOne validation errors, missing task_folder, pre-completed skip, and no-output run.
	if err := os.MkdirAll(cfg.LogDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if RunOne(cfg, "../bad") {
		t.Error("RunOne should reject bad taskID")
	}
	badLabelCfg := *cfg
	badLabelCfg.Label = "bad/lbl"
	if RunOne(&badLabelCfg, "lawyers/t1") {
		t.Error("RunOne should reject bad label")
	}
	// Missing task_folder -> false.
	if RunOne(cfg, "lawyers/t1") {
		t.Error("RunOne should fail without task_folder")
	}
	// RunJobBenchOpencode returns 1 when task fails.
	if code := RunJobBenchOpencode(); code != 1 {
		t.Fatalf("RunJobBenchOpencode failing task = %d, want 1", code)
	}

	// Create task_folder + existing deliverable -> SKIP (done) -> RunOne=true, RunJobBenchOpencode=0.
	writeTestFile(t, filepath.Join(tasksBase, "lawyers", "t1", "task_folder", "TASK_INSTRUCTIONS.txt"), "go")
	writeTestFile(t, filepath.Join(tasksBase, "lawyers", "t1", "model_output", cfg.Label, "done.txt"), "ok")
	if !RunOne(cfg, "lawyers/t1") {
		t.Error("RunOne should skip and return true when output exists")
	}
	if code := RunJobBenchOpencode(); code != 0 {
		t.Fatalf("RunJobBenchOpencode completed task = %d, want 0", code)
	}

	// Full RunOne rollout with fake bun (produces no deliverables -> false, writes trajectory + opencode.json from AgentSteps).
	writeTestFile(t, filepath.Join(tasksBase, "lawyers", "t2", "task_folder", "TASK_INSTRUCTIONS.txt"), "go2")
	t.Setenv("HARNESS2_TEST_HELPER", "bun")
	t.Setenv("HARNESS2_TEST_BUN_MODE", "emit")
	t.Setenv("PATH", fakeBunDir(t)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if RunOne(cfg, "lawyers/t2") {
		t.Error("RunOne with empty output should return false")
	}
	trajs, _ := filepath.Glob(filepath.Join(tasksBase, "lawyers", "t2", TrajDirName, cfg.Label, "*.jsonl"))
	if len(trajs) == 0 {
		t.Error("expected RunOne to write a trajectory jsonl file")
	}
}

func TestDeliverableImagesSupportsRawExtractAndJSON(t *testing.T) {
	_ = withTempRepoRoot(t)
	store := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())

	a, err := New("oc", "", store, 0)
	if err != nil {
		t.Fatal(err)
	}

	// 1. rawExtract fallback ([]string) when judge.py is absent.
	rawDir := a.outDir("lawyers/t1", "raw_imgs")
	writeTestFile(t, filepath.Join(rawDir, "notes.txt"), "text only")
	writeTestFile(t, filepath.Join(rawDir, "b.jpg"), "jpg")
	writeTestFile(t, filepath.Join(rawDir, "a.png"), "png")
	writeTestFile(t, filepath.Join(rawDir, "sub", "c.webp"), "webp")
	t.Cleanup(func() { cacheDrop(absPath(rawDir)) })

	wantRaw := []string{
		filepath.Join(rawDir, "a.png"),
		filepath.Join(rawDir, "b.jpg"),
		filepath.Join(rawDir, "sub", "c.webp"),
	}
	gotRaw := a.DeliverableImages(rawDir)
	if !reflect.DeepEqual(gotRaw, wantRaw) {
		t.Fatalf("DeliverableImages(rawExtract) = %v, want %v", gotRaw, wantRaw)
	}
	// Mutating the returned slice must not corrupt the cached rawExtract entry.
	gotRaw[0] = "mutated"
	if gotAgain := a.DeliverableImages(rawDir); !reflect.DeepEqual(gotAgain, wantRaw) {
		t.Fatalf("DeliverableImages mutated cached slice: got %v, want %v", gotAgain, wantRaw)
	}

	// 2. JSON-decoded shape ([]any) as returned by the Python extractor subprocess.
	jsonDir := t.TempDir()
	cachePut(absPath(jsonDir), map[string]any{
		"files":  map[string]any{"x.txt": "ok"},
		"flat":   "ok",
		"images": []any{"/img/1.png", "/img/2.gif"},
	})
	t.Cleanup(func() { cacheDrop(absPath(jsonDir)) })
	if got := a.DeliverableImages(jsonDir); !reflect.DeepEqual(got, []string{"/img/1.png", "/img/2.gif"}) {
		t.Fatalf("DeliverableImages([]any) = %v", got)
	}

	// 3. Missing/unexpected images entry returns non-nil empty slice.
	emptyKeyDir := t.TempDir()
	cachePut(absPath(emptyKeyDir), map[string]any{"files": map[string]any{}, "flat": ""})
	t.Cleanup(func() { cacheDrop(absPath(emptyKeyDir)) })
	if got := a.DeliverableImages(emptyKeyDir); got == nil || len(got) != 0 {
		t.Fatalf("DeliverableImages(missing key) = %#v, want non-nil empty slice", got)
	}
}

func TestLaunchOpencodeCleansUpRenderDir(t *testing.T) {
	root := withTempRepoRoot(t)
	store := t.TempDir()
	staged := t.TempDir()
	isolatedTmp := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	// Isolate os.TempDir() across Windows (TMP/TEMP) and Unix (TMPDIR).
	t.Setenv("TMP", isolatedTmp)
	t.Setenv("TEMP", isolatedTmp)
	t.Setenv("TMPDIR", isolatedTmp)

	writeTestFile(t, filepath.Join(staged, "systemprompt.md"), "Prompt for {{ domain_focus }}")
	writeTestFile(t, filepath.Join(config.OpencodeDir(), "packages", "opencode", "src", "index.ts"), "// stub")
	writeTestFile(t, config.Bun(), "stub")
	runnerName := "harness2-jb-runner"
	if runtime.GOOS == "windows" {
		runnerName += ".exe"
	}
	copyTestExeAs(t, filepath.Join(root, runnerName))

	a, err := New("oc", "", store, 20)
	if err != nil {
		t.Fatal(err)
	}

	assertNoLeakedRenderDirs := func(t *testing.T, label string) {
		t.Helper()
		leaked, err := filepath.Glob(filepath.Join(os.TempDir(), "hrender_"+label+"_*"))
		if err != nil {
			t.Fatalf("glob temp dir: %v", err)
		}
		if len(leaked) != 0 {
			for _, d := range leaked {
				_ = os.RemoveAll(d)
			}
			t.Fatalf("launchOpencode leaked render temp dirs for %s: %v", label, leaked)
		}
	}

	t.Run("success", func(t *testing.T) {
		t.Setenv("HARNESS2_TEST_HELPER", "exit0")
		writeTestFile(t, filepath.Join(a.outDir("lawyers/t1", "clean__ok"), "out.txt"), "done")
		dirs, err := a.launchOpencode(
			model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"clean/ok"}, Timeout: 10},
			model.Install{StagingDir: staged},
		)
		if err != nil || len(dirs) != 1 {
			t.Fatalf("launchOpencode(success) = (%v, %v)", dirs, err)
		}
		assertNoLeakedRenderDirs(t, "clean__ok")
	})

	t.Run("runner_error", func(t *testing.T) {
		t.Setenv("HARNESS2_TEST_HELPER", "exit3")
		_, err := a.launchOpencode(
			model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"clean/fail"}, Timeout: 10},
			model.Install{StagingDir: staged},
		)
		if err == nil || !strings.Contains(err.Error(), "status 3") {
			t.Fatalf("expected runner status 3 error, got %v", err)
		}
		assertNoLeakedRenderDirs(t, "clean__fail")
	})

	t.Run("missing_artifacts", func(t *testing.T) {
		t.Setenv("HARNESS2_TEST_HELPER", "exit0")
		_, err := a.launchOpencode(
			model.RunRequest{TaskRef: "lawyers/t1", RunIDs: []string{"clean/empty"}, Timeout: 10},
			model.Install{StagingDir: staged},
		)
		if err == nil || !strings.Contains(err.Error(), "produced no output") {
			t.Fatalf("expected no-output error, got %v", err)
		}
		assertNoLeakedRenderDirs(t, "clean__empty")
	})
}
