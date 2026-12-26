package lab

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
)

func TestMain(m *testing.M) {
	switch os.Getenv("HARNESS2_LAB_FAKE_PY") {
	case "exit0":
		os.Exit(0)
	case "exit3":
		_, _ = os.Stderr.WriteString("line1\nfake failure stderr\n")
		os.Exit(3)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "extract_ok":
		_, _ = os.Stdout.WriteString(`{"memo.md":"Legal analysis","empty.txt":"   "}`)
		os.Exit(0)
	case "extract_empty":
		_, _ = os.Stdout.WriteString(`{}`)
		os.Exit(0)
	case "extract_badjson":
		_, _ = os.Stdout.WriteString(`{not-json`)
		os.Exit(0)
	case "basebody_ok":
		_, _ = os.Stdout.WriteString("Base body with output/ and read_doc.py\n")
		os.Exit(0)
	case "basebody_empty":
		_, _ = os.Stdout.WriteString("   \n")
		os.Exit(0)
	case "validate_ok":
		_, _ = os.Stdout.WriteString(`{"ok":true,"missing":[],"error":""}`)
		os.Exit(0)
	case "validate_missing":
		_, _ = os.Stdout.WriteString(`{"ok":false,"missing":["output/","read_doc.py"],"error":""}`)
		os.Exit(0)
	case "validate_err":
		_, _ = os.Stdout.WriteString(`{"ok":false,"missing":[],"error":"render boom"}`)
		os.Exit(0)
	case "validate_badjson":
		_, _ = os.Stdout.WriteString(`not-json`)
		os.Exit(0)
	case "score_write":
		// Locate --run-id <dir> and write scores.json inside it.
		for i := 1; i+1 < len(os.Args); i++ {
			if os.Args[i] == "--run-id" {
				dir := os.Args[i+1]
				_ = os.MkdirAll(dir, 0o755)
				_ = os.WriteFile(filepath.Join(dir, "scores.json"), []byte(`{"n_passed":3,"n_criteria":4,"all_pass":false}`), 0o644)
			}
		}
		os.Exit(0)
	case "score_badjson":
		for i := 1; i+1 < len(os.Args); i++ {
			if os.Args[i] == "--run-id" {
				dir := os.Args[i+1]
				_ = os.MkdirAll(dir, 0o755)
				_ = os.WriteFile(filepath.Join(dir, "scores.json"), []byte(`{broken`), 0o644)
			}
		}
		os.Exit(0)
	case "launch_ok", "launch_no_metrics":
		var runID, resultsRoot string
		for i := 1; i+1 < len(os.Args); i++ {
			switch os.Args[i] {
			case "--run-id":
				runID = os.Args[i+1]
			case "--results-root":
				resultsRoot = os.Args[i+1]
			}
		}
		if resultsRoot == "" {
			resultsRoot = os.Getenv("ADAPT_LABCX_RESULTS")
		}
		outDir := filepath.Join(resultsRoot, filepath.FromSlash(runID))
		_ = os.MkdirAll(filepath.Join(outDir, "output"), 0o755)
		_ = os.WriteFile(filepath.Join(outDir, "output", "memo.md"), []byte("final memo"), 0o644)
		if os.Getenv("HARNESS2_LAB_FAKE_PY") == "launch_ok" {
			_ = os.WriteFile(filepath.Join(outDir, "metrics.json"), []byte(`{"ok":true}`), 0o644)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func writeLabTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func withTempLabRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeLabTestFile(t, filepath.Join(root, "go.mod"), "module temp-lab-root\n\ngo 1.22\n")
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

func installFakeLabPython(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dst := config.LABPython()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatal(err)
	}
	return dst
}

func resetBaseCaches(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		baseLock.Lock()
		baseDone = map[string]bool{}
		baseLock.Unlock()
		baseBodyMu.Lock()
		baseBodyCache = map[string]string{}
		baseBodyMu.Unlock()
	})
}

func TestLabAdapterDiscoveryPromptsAndTaskFiles(t *testing.T) {
	_ = withTempLabRoot(t)
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_IMPROVER_MODEL", "")
	t.Setenv("HARNESS2_CODEX_MODEL", "gpt-codex")

	a, err := New("oc", "", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	if a.Spec().Name != "lab" || a.Substrate().Name() != "oc" {
		t.Fatalf("unexpected spec/substrate: %s / %s", a.Spec().Name, a.Substrate().Name())
	}
	if got := a.DomainOf("tax/task1"); got != "tax" {
		t.Errorf("DomainOf nested = %q", got)
	}
	if got := a.DomainOf("flat"); got != "flat" {
		t.Errorf("DomainOf flat = %q", got)
	}

	// Empty dataset error paths.
	if got := a.Tasks("all"); got != nil {
		t.Errorf("Tasks on empty repo = %v, want nil", got)
	}
	if _, err := a.TasksE("all"); err == nil {
		t.Error("expected TasksE error on empty repo")
	}
	if got := a.ReferenceDomainOrder(); got != nil {
		t.Errorf("ReferenceDomainOrder on empty repo = %v", got)
	}
	if _, ok := a.TaskFiles("tax/t1"); ok {
		t.Error("TaskFiles should be false when missing")
	}
	// Missing task.json yields empty fields prompt.
	if p := a.TaskPrompt("tax/missing"); !strings.Contains(p, "# TASK tax/missing") {
		t.Errorf("TaskPrompt(missing) = %q", p)
	}

	// Populate fake LAB tasks (including criteria which MUST be stripped).
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "tasks", "tax", "t1", "task.json"), `{
		"title": "Tax Memo",
		"work_type": "analyze",
		"instructions": "Analyze tax impact.",
		"criteria": ["SECRET RUBRIC MUST NOT LEAK"],
		"deliverables": {"memo.md": "Full tax memo"}
	}`)
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "tasks", "tax", "t1", "documents", "filing.txt"), "doc")
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "tasks", "contracts", "t2", "task.json"), `{bad json`)

	if got := a.Tasks("all"); !reflect.DeepEqual(got, []string{"contracts/t2", "tax/t1"}) {
		t.Fatalf("Tasks(all) = %v", got)
	}
	if got := a.ReferenceDomainOrder(); !reflect.DeepEqual(got, []string{"contracts", "tax"}) {
		t.Fatalf("ReferenceDomainOrder = %v", got)
	}
	td := a.loadTask("tax/t1")
	if _, leaked := td.fields["criteria"]; leaked {
		t.Fatal("loadTask must strip criteria")
	}
	// Corrupt JSON task.json returns empty fields gracefully.
	if bad := a.loadTask("contracts/t2"); len(bad.fields) != 0 {
		t.Fatalf("corrupt task.json should yield empty fields, got %#v", bad.fields)
	}
	prompt := a.TaskPrompt("tax/t1")
	if !strings.Contains(prompt, "Tax Memo") || strings.Contains(prompt, "SECRET RUBRIC") {
		t.Fatalf("TaskPrompt = %q", prompt)
	}
	bp := a.PromptsFor("tax/t1")
	if !strings.Contains(bp.DomainGuidance, "PRACTICE LENS — TAX") || !strings.Contains(bp.DomainGuidance, "WORK TYPE — ANALYSE") {
		t.Fatalf("PromptsFor guidance = %q", bp.DomainGuidance)
	}
	docsDir, ok := a.TaskFiles("tax/t1")
	if !ok || !strings.HasSuffix(filepath.ToSlash(docsDir), "tax/t1/documents") {
		t.Fatalf("TaskFiles = (%q, %v)", docsDir, ok)
	}

	// Default model fallback for cx when modelID == "".
	cx, err := New("cx", "", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	if cx.model != "gpt-codex" {
		t.Errorf("cx default model = %q, want gpt-codex", cx.model)
	}
}

func TestLabTrajectoryDeliverablesAndImages(t *testing.T) {
	_ = withTempLabRoot(t)
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_IMPROVER_MODEL", "")
	installFakeLabPython(t)

	oc, err := New("oc", "", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	cx, err := New("cx", "gpt-codex", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}

	// Trajectory missing & present for both oc and cx.
	runDir := t.TempDir()
	if got := oc.Trajectory(runDir, 500); !strings.Contains(got, "no trajectory recorded") {
		t.Errorf("oc missing trajectory = %q", got)
	}
	writeLabTestFile(t, filepath.Join(runDir, "opencode_session.jsonl"),
		`{"type":"text","part":{"type":"text","text":"hello oc"}}`+"\n")
	if got := oc.Trajectory(runDir, 500); !strings.Contains(got, "hello oc") {
		t.Errorf("oc trajectory = %q", got)
	}
	writeLabTestFile(t, filepath.Join(runDir, "codex_session.jsonl"),
		`{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"hello cx"}}`+"\n")
	if got := cx.Trajectory(runDir, 500); !strings.Contains(got, "hello cx") {
		t.Errorf("cx trajectory = %q", got)
	}

	// DeliverableFiles & DeliverableText: success + cache hit.
	t.Setenv("HARNESS2_LAB_FAKE_PY", "extract_ok")
	d1 := t.TempDir()
	files := oc.DeliverableFiles(d1)
	if files["memo.md"] != "Legal analysis" || files["empty.txt"] != "   " {
		t.Fatalf("DeliverableFiles = %#v", files)
	}
	// Mutating returned copy must not pollute internal cache.
	files["memo.md"] = "mutated"
	text := oc.DeliverableText(d1)
	if !strings.Contains(text, "----- FILE: memo.md -----\nLegal analysis") || !strings.Contains(text, "(empty file)") {
		t.Fatalf("DeliverableText = %q", text)
	}

	// Non-zero exit, bad json, and empty deliverables.
	t.Setenv("HARNESS2_LAB_FAKE_PY", "exit3")
	d2 := t.TempDir()
	if got := oc.DeliverableText(d2); got != "(this run produced NO deliverables)" {
		t.Errorf("DeliverableText(exit3) = %q", got)
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "extract_badjson")
	if got := oc.DeliverableFiles(t.TempDir()); len(got) != 0 {
		t.Errorf("DeliverableFiles(badjson) = %#v", got)
	}

	// DeliverableImages workspace/output fallback + 8-image cap.
	wsRun := t.TempDir()
	for i := 0; i < 10; i++ {
		writeLabTestFile(t, filepath.Join(wsRun, "workspace", "output", fmt.Sprintf("img%02d.png", i)), "x")
	}
	imgs := oc.DeliverableImages(wsRun)
	if len(imgs) != 8 {
		t.Fatalf("DeliverableImages len = %d, want 8", len(imgs))
	}
}

func TestLabBaseHarnessValidateTreeAndPreflight(t *testing.T) {
	_ = withTempLabRoot(t)
	resetBaseCaches(t)
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_IMPROVER_MODEL", "")
	t.Setenv("HARNESS2_CODEX_MODEL", "gpt-codex")

	oc, err := New("oc", "", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}
	cx, err := New("cx", "gpt-codex", "", "native", 0)
	if err != nil {
		t.Fatal(err)
	}

	// BaseHarness for cx (no subprocess required, cached on 2nd call).
	cxBase := cx.BaseHarness()
	if !isFile(filepath.Join(cxBase, "AGENTS.md")) {
		t.Fatalf("cx BaseHarness missing AGENTS.md in %s", cxBase)
	}
	if cxBase2 := cx.BaseHarness(); cxBase2 != cxBase {
		t.Fatalf("cx BaseHarness not cached: %q vs %q", cxBase2, cxBase)
	}

	// BaseHarness for oc: fails without opencode/render.py, then fails on bad exit, then succeeds.
	if _, err := oc.opencodeBaseBody(); err == nil {
		t.Fatal("expected opencodeBaseBody error without render.py")
	}
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "opencode", "render.py"), "# stub")
	installFakeLabPython(t)
	t.Setenv("HARNESS2_LAB_FAKE_PY", "exit3")
	if _, err := oc.opencodeBaseBody(); err == nil {
		t.Fatal("expected opencodeBaseBody error on rc=3")
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "basebody_empty")
	if _, err := oc.opencodeBaseBody(); err == nil {
		t.Fatal("expected opencodeBaseBody error on empty stdout")
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "basebody_ok")
	ocBase := oc.BaseHarness()
	if !isFile(filepath.Join(ocBase, "systemprompt.md")) {
		t.Fatalf("oc BaseHarness missing systemprompt.md in %s", ocBase)
	}
	// Cached hit on second call.
	if body, err := oc.opencodeBaseBody(); err != nil || !strings.Contains(body, "output/") {
		t.Fatalf("cached opencodeBaseBody = (%q, %v)", body, err)
	}

	// ValidateTree for cx.
	if err := cx.ValidateTree(model.Tree{"AGENTS.md": CodexBaseBody}); err != nil {
		t.Fatalf("validateCX valid failed: %v", err)
	}
	if err := cx.ValidateTree(model.Tree{"AGENTS.md": "nothing here"}); err == nil || !strings.Contains(err.Error(), "output/") || !strings.Contains(err.Error(), "read_doc.py") {
		t.Fatalf("validateCX invalid error = %v", err)
	}

	// ValidateTree for oc across all RenderCheckSrc responses.
	validTree := model.Tree{"systemprompt.md": "use output/ and read_doc.py"}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "validate_ok")
	if err := oc.ValidateTree(validTree); err != nil {
		t.Fatalf("validateOC ok failed: %v", err)
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "validate_missing")
	if err := oc.ValidateTree(validTree); err == nil || !strings.Contains(err.Error(), "output/") || !strings.Contains(err.Error(), "read_doc.py") {
		t.Fatalf("validateOC missing error = %v", err)
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "validate_err")
	if err := oc.ValidateTree(validTree); err == nil || !strings.Contains(err.Error(), "render boom") {
		t.Fatalf("validateOC render err = %v", err)
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "validate_badjson")
	if err := oc.ValidateTree(validTree); err == nil || !strings.Contains(err.Error(), "harness does not render") {
		t.Fatalf("validateOC badjson = %v", err)
	}

	// Preflight for oc: step through each missing prerequisite until green.
	if err := oc.Preflight(); err == nil {
		t.Fatal("expected oc Preflight failure without opencode checkout")
	}
	writeLabTestFile(t, filepath.Join(config.OpencodeDir(), "packages", "opencode", "src", "index.ts"), "// stub")
	writeLabTestFile(t, config.Bun(), "stub")
	if err := oc.Preflight(); err == nil || !strings.Contains(err.Error(), "run_opencode.py") {
		t.Fatalf("expected missing run_opencode.py error, got %v", err)
	}
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "opencode", "run_opencode.py"), "# stub")
	if err := oc.Preflight(); err == nil || !strings.Contains(err.Error(), "no skill scripts") {
		t.Fatalf("expected missing skill scripts error, got %v", err)
	}
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "harness", "skills", "docs", "scripts", "read_doc.py"), "# stub")
	if got := runtimeScripts(); !reflect.DeepEqual(got, []string{"read_doc.py"}) {
		t.Fatalf("runtimeScripts = %v", got)
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "exit3")
	if err := oc.Preflight(); err == nil || !strings.Contains(err.Error(), "import evaluation.scoring") {
		t.Fatalf("expected evaluation.scoring import error, got %v", err)
	}
	t.Setenv("HARNESS2_LAB_FAKE_PY", "exit0")
	if err := oc.Preflight(); err != nil {
		t.Fatalf("oc Preflight unexpected error: %v", err)
	}

	// Preflight for cx.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("HARNESS2_CODEX_BASE_URL", srv.URL)
	t.Setenv("HARNESS2_CODEX_API_KEY", "lab_cx_"+"tok")
	writeLabTestFile(t, filepath.Join(config.CodexDist(), "codex"), "stub")
	if err := cx.Preflight(); err == nil || !strings.Contains(err.Error(), "run_codex_lab.py") {
		t.Fatalf("expected missing run_codex_lab.py error, got %v", err)
	}
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "external", "adapt_runs_cx", "run_codex_lab.py"), "# stub")
	if err := cx.Preflight(); err != nil {
		t.Fatalf("cx Preflight unexpected error: %v", err)
	}
}

func TestLabExecuteLaunchersSafeRmtreeAndScore(t *testing.T) {
	_ = withTempLabRoot(t)
	resetBaseCaches(t)
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_IMPROVER_MODEL", "")
	t.Setenv("HARNESS2_JUDGE_MODEL", "claude-sonnet")
	installFakeLabPython(t)
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "opencode", "render.py"), "# stub")
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "opencode", "run_opencode.py"), "# stub")
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "external", "adapt_runs_cx", "run_codex_lab.py"), "# stub")
	writeLabTestFile(t, filepath.Join(config.LABRepo(), "tasks", "tax", "t1", "task.json"), `{"title":"T1","instructions":"Go"}`)

	oc, err := New("oc", "", "", "native", 10)
	if err != nil {
		t.Fatal(err)
	}
	cx, err := New("cx", "gpt-codex", "", "native", 10)
	if err != nil {
		t.Fatal(err)
	}

	// safeRmtree refuses paths outside resultsRoot and removes inside resultsRoot.
	outside := t.TempDir()
	if err := oc.safeRmtree(outside); err == nil {
		t.Fatal("safeRmtree should refuse path outside resultsRoot")
	}
	inside := oc.runDir("safe_del")
	writeLabTestFile(t, filepath.Join(inside, "a.txt"), "x")
	if err := oc.safeRmtree(inside); err != nil {
		t.Fatalf("safeRmtree inside failed: %v", err)
	}
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Fatal("safeRmtree did not remove inside dir")
	}

	// Execute OC with staged harness -> writes metrics.json + output -> cached reuse -> tampered re-roll.
	staged := t.TempDir()
	writeLabTestFile(t, filepath.Join(staged, "systemprompt.md"), "Prompt")
	t.Setenv("HARNESS2_LAB_FAKE_PY", "launch_ok")
	outDir, err := oc.Execute("tax/t1", &staged, "ns/run1", 0)
	if err != nil {
		t.Fatalf("oc Execute #1: %v", err)
	}
	if !oc.ArtifactsIntact(outDir) || !oc.Delivered(outDir) {
		t.Fatal("expected ArtifactsIntact and Delivered after Execute")
	}
	// Cached hit should succeed even if fake python would fail.
	t.Setenv("HARNESS2_LAB_FAKE_PY", "exit3")
	if out2, err := oc.Execute("tax/t1", &staged, "ns/run1", 5); err != nil || out2 != outDir {
		t.Fatalf("oc Execute #2 cache hit failed: (%q, %v)", out2, err)
	}
	// Tamper output -> triggers re-roll via safeRmtree.
	writeLabTestFile(t, filepath.Join(outDir, "output", "memo.md"), "tampered")
	t.Setenv("HARNESS2_LAB_FAKE_PY", "launch_ok")
	if _, err := oc.Execute("tax/t1", &staged, "ns/run1", 5); err != nil {
		t.Fatalf("oc Execute #3 re-roll failed: %v", err)
	}

	// Missing metrics.json error path.
	t.Setenv("HARNESS2_LAB_FAKE_PY", "launch_no_metrics")
	if _, err := oc.Execute("tax/t1", &staged, "ns/no_metrics", 5); err == nil || !strings.Contains(err.Error(), "metrics.json") {
		t.Fatalf("expected missing metrics.json error, got %v", err)
	}

	// Execute CX with base harness (harnessDir == nil) -> exercises install(base) and launchCX!
	t.Setenv("HARNESS2_LAB_FAKE_PY", "launch_ok")
	t.Setenv("HARNESS2_CODEX_BASE_URL", "http://127.0.0.1:9999/v1")
	t.Setenv("HARNESS2_CODEX_API_KEY", "cx_key_"+"val")
	cxOut, err := cx.Execute("tax/t1", nil, "ns/cxrun1", 5)
	if err != nil {
		t.Fatalf("cx Execute: %v", err)
	}
	if !cx.ArtifactsIntact(cxOut) {
		t.Fatal("expected cx ArtifactsIntact after Execute")
	}

	// Score: subprocess writes scores.json, then cached read, then error paths.
	scoreDir := t.TempDir()
	t.Setenv("HARNESS2_LAB_FAKE_PY", "score_write")
	gotScore, err := oc.Score(scoreDir, "tax/t1")
	if err != nil || gotScore == nil || gotScore["n_passed"] != int64(3) || gotScore["n_criteria"] != int64(4) || gotScore["all_pass"] != false {
		t.Fatalf("Score(subprocess) = (%#v, %v)", gotScore, err)
	}
	// Existing scores.json is read directly even when fake python would fail.
	t.Setenv("HARNESS2_LAB_FAKE_PY", "exit3")
	gotCached, err := oc.Score(scoreDir, "tax/t1")
	if err != nil || gotCached == nil || gotCached["n_passed"] != int64(3) {
		t.Fatalf("Score(cached) = (%#v, %v)", gotCached, err)
	}
	// Non-zero judge exit returns runnerExitError with log path.
	failScoreDir := t.TempDir()
	if got, err := oc.Score(failScoreDir, "tax/t1"); err == nil || got != nil || !strings.Contains(err.Error(), "status 3") {
		t.Fatalf("Score(exit3) = (%#v, %v)", got, err)
	}
	// Bad JSON in scores.json returns nil, nil.
	badJSONDir := t.TempDir()
	t.Setenv("HARNESS2_LAB_FAKE_PY", "score_badjson")
	if got, err := oc.Score(badJSONDir, "tax/t1"); err != nil || got != nil {
		t.Fatalf("Score(badjson) = (%#v, %v)", got, err)
	}
}

func TestLabSubprocessAndScalarHelpers(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()

	// runCmd: exit0, exit3, timeout.
	if _, _, code, err := runCmd([]string{exe}, cwd, map[string]string{"HARNESS2_LAB_FAKE_PY": "exit0"}, 10*time.Second); err != nil || code != 0 {
		t.Fatalf("runCmd exit0 = (%d, %v)", code, err)
	}
	if _, stderr, code, err := runCmd([]string{exe}, cwd, map[string]string{"HARNESS2_LAB_FAKE_PY": "exit3"}, 10*time.Second); err != nil || code != 3 || !strings.Contains(stderr, "fake failure stderr") {
		t.Fatalf("runCmd exit3 = (%d, %q, %v)", code, stderr, err)
	}
	if _, _, _, err := runCmd([]string{exe}, cwd, map[string]string{"HARNESS2_LAB_FAKE_PY": "sleep"}, 300*time.Millisecond); err == nil {
		t.Fatal("expected runCmd timeout")
	}

	// runDetached & runDetachedToFile: exit0, exit3, timeout.
	if err := runDetached([]string{exe}, cwd, map[string]string{"HARNESS2_LAB_FAKE_PY": "exit0"}, 10, ""); err != nil {
		t.Fatalf("runDetached exit0: %v", err)
	}
	if err := runDetached([]string{exe}, cwd, map[string]string{"HARNESS2_LAB_FAKE_PY": "exit3"}, 10, ""); err == nil || !strings.Contains(err.Error(), "status 3") {
		t.Fatalf("runDetached exit3 = %v", err)
	}
	if err := runDetached([]string{exe}, cwd, map[string]string{"HARNESS2_LAB_FAKE_PY": "sleep"}, 1, ""); !errors.Is(err, errTimeout) {
		t.Fatalf("runDetached timeout = %v, want errTimeout", err)
	}
	logPath := filepath.Join(t.TempDir(), "out.log")
	if err := runDetachedToFile([]string{exe}, cwd, map[string]string{"HARNESS2_LAB_FAKE_PY": "sleep"}, 1, logPath); !errors.Is(err, errTimeout) {
		t.Fatalf("runDetachedToFile timeout = %v, want errTimeout", err)
	}
	if err := runnerWaitError(nil); err != nil {
		t.Errorf("runnerWaitError(nil) = %v", err)
	}
	customErr := errors.New("other")
	if err := runnerWaitError(customErr); !errors.Is(err, customErr) {
		t.Errorf("runnerWaitError(custom) = %v", err)
	}

	// lastLine, copyStringMap, truncateRunes, containsString, keyOrder edge cases.
	if got := lastLine("   \n"); got != "no output" {
		t.Errorf("lastLine empty = %q", got)
	}
	if got := lastLine("a\r\nb\r\n"); got != "b" {
		t.Errorf("lastLine CRLF = %q", got)
	}
	if got := truncateRunes("abc", 0); got != "" {
		t.Errorf("truncateRunes(0) = %q", got)
	}
	if containsString([]string{"a", "b"}, "c") || !containsString([]string{"a", "b"}, "b") {
		t.Error("containsString mismatch")
	}
	if got := copyStringMap(map[string]string{"k": "v"}); !reflect.DeepEqual(got, map[string]string{"k": "v"}) {
		t.Errorf("copyStringMap = %#v", got)
	}
	if got := keyOrder([]byte(`[1,2]`), "x"); got != nil {
		t.Errorf("keyOrder array = %v", got)
	}
	if got := keyOrder([]byte(`{"a":1}`), "missing"); got != nil {
		t.Errorf("keyOrder missing = %v", got)
	}
	if got := objectKeyOrder([]byte(`{"b":1,"a":2,"b":3}`)); !reflect.DeepEqual(got, []string{"b", "a"}) {
		t.Errorf("objectKeyOrder = %v", got)
	}

	// pyFloatRepr, pyReprString, pyStr, pyRepr, pyTruthy edge cases.
	floatCases := []struct {
		in   float64
		want string
	}{
		{math.NaN(), "nan"},
		{math.Inf(1), "inf"},
		{math.Inf(-1), "-inf"},
		{0.0, "0.0"},
		{math.Copysign(0, -1), "-0.0"},
		{-12.5, "-12.5"},
		{0.00125, "0.00125"},
		{1e-6, "1e-06"},
		{1.5e-5, "1.5e-05"},
		{1000.0, "1000.0"},
	}
	for _, tc := range floatCases {
		if got := pyFloatRepr(tc.in); got != tc.want {
			t.Errorf("pyFloatRepr(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	reprStr := pyReprString("a\\b'c\"d\n\r\t\x01\x7f\u0085\U000e0001")
	for _, want := range []string{`\\`, `\'`, `\n`, `\r`, `\t`, `\x01`, `\x7f`, `\u0085`, `\U000e0001`} {
		if !strings.Contains(reprStr, want) {
			t.Errorf("pyReprString missing %q in %s", want, reprStr)
		}
	}
	if pyStr(int(3)) != "3" || pyStr(float32(1.5)) != "1.5" || pyStr(json.Number("9")) != "9" || pyStr(struct{}{}) != "{}" {
		t.Error("pyStr extra types mismatch")
	}
	if pyRepr(false) != "False" || pyRepr(int(3)) != "3" || pyRepr(float32(1.5)) != "1.5" || pyRepr(json.Number("9")) != "9" || pyRepr(struct{}{}) != "{}" {
		t.Error("pyRepr extra types mismatch")
	}
	if !pyTruthy(int(1)) || pyTruthy(float32(0)) || !pyTruthy(json.Number("2")) || !pyTruthy(struct{}{}) {
		t.Error("pyTruthy extra types mismatch")
	}
	if !pyPathLess("a/b", "a/b/c") || pyPathLess("a/b/c", "a/b") {
		t.Error("pyPathLess prefix length ordering failed")
	}
	// MarkComplete check in artifactsIntact when output_fingerprint missing.
	noFP := t.TempDir()
	writeLabTestFile(t, filepath.Join(noFP, "metrics.json"), "{}")
	if _, err := runmark.MarkComplete(noFP, runmark.MarkOptions{RunID: "x"}); err != nil {
		t.Fatal(err)
	}
	if (&Adapter{}).ArtifactsIntact(noFP) {
		t.Error("ArtifactsIntact should be false without output_fingerprint key")
	}
}
