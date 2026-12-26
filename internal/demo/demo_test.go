package demo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

func requirePython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python"); err != nil {
		t.Skip("python not available on PATH")
	}
}

func TestNewAndMetadata(t *testing.T) {
	root := t.TempDir()
	a, err := New(root)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if a.Spec().Name != "demo" || a.Spec().InstallMode != "workspace_config" || a.Spec().ProposerDeliverables != "contents" {
		t.Fatalf("unexpected spec: %+v", a.Spec())
	}
	if a.Substrate() == nil || a.Substrate().Name() == "" {
		t.Fatal("expected non-nil substrate")
	}
	tasks := a.Tasks("all")
	if len(tasks) != 2 || tasks[0] != "ledger-1" || tasks[1] != "ledger-2" {
		t.Fatalf("unexpected tasks: %v", tasks)
	}
	if got := a.DomainOf("ledger-1"); got != "accounting" {
		t.Fatalf("unexpected domain: %q", got)
	}
	if !strings.Contains(a.TaskPrompt("ledger-1"), "ledger.csv") {
		t.Fatalf("unexpected task prompt: %q", a.TaskPrompt("ledger-1"))
	}
	tf, ok := a.TaskFiles("ledger-1")
	if !ok || tf != a.TaskFiles2("ledger-1") {
		t.Fatalf("TaskFiles mismatch: %q, %v vs %q", tf, ok, a.TaskFiles2("ledger-1"))
	}
	if sc, err := a.Score("any", "ledger-1"); sc != nil || err != nil {
		t.Fatalf("expected nil score, got %v, %v", sc, err)
	}
	for _, rel := range []string{
		filepath.Join("base", "systemprompt.md"),
		filepath.Join("base", "scripts", "summarize.py"),
		filepath.Join("sources", "ledger-1", "ledger.csv"),
		filepath.Join("sources", "ledger-2", "ledger.csv"),
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("missing expected file %s: %v", rel, err)
		}
	}

	if err := a.ValidateTree(model.Tree{"scripts/summarize.py": BaseScript}); err != nil {
		t.Fatalf("ValidateTree rejected valid tree: %v", err)
	}
	if err := a.ValidateTree(model.Tree{"systemprompt.md": "hi"}); err == nil || !strings.Contains(err.Error(), "scripts/summarize.py") {
		t.Fatalf("expected missing script error, got %v", err)
	}

	// File as root fails cleanly.
	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileRoot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(fileRoot); err == nil {
		t.Fatal("expected error when root is a regular file")
	}
}

func TestExecuteAndArtifacts(t *testing.T) {
	requirePython(t)
	root := t.TempDir()
	a, err := New(root)
	if err != nil {
		t.Fatal(err)
	}

	// Base harness sums positive amounts only (100.25 + 5.00 = 105.25).
	runDir, err := a.Execute("ledger-1", nil, "base-1", 30)
	if err != nil {
		t.Fatalf("Execute base failed: %v", err)
	}
	if !a.Delivered(runDir) {
		t.Fatal("expected Delivered=true")
	}
	if got := strings.TrimSpace(a.DeliverableText(runDir)); got != "Total: 105.25" {
		t.Fatalf("unexpected base total: %q", got)
	}
	if traj := a.Trajectory(runDir, 100); !strings.Contains(traj, "[ACTION]") || !strings.Contains(traj, "Total: 105.25") {
		t.Fatalf("unexpected trajectory: %q", traj)
	}
	if files := a.DeliverableFiles(runDir); strings.TrimSpace(files["answer.txt"]) != "Total: 105.25" {
		t.Fatalf("unexpected DeliverableFiles: %+v", files)
	}

	// Edited harness includes negative amounts (100.25 - 20.10 + 5.00 = 85.15).
	edited := filepath.Join(root, "edited")
	scriptPath := filepath.Join(edited, "scripts", "summarize.py")
	if err := os.MkdirAll(filepath.Dir(scriptPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte(strings.ReplaceAll(BaseScript, " if amount > 0", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	// Concurrent executions check mutex around ExecutionCount.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	totals := make(map[string]string)
	var mu sync.Mutex
	for _, id := range []string{"ledger-1", "ledger-2"} {
		wg.Add(1)
		go func(taskID string) {
			defer wg.Done()
			rd, err := a.Execute(taskID, &edited, "signed-"+taskID, 30)
			if err != nil {
				errs <- err
				return
			}
			mu.Lock()
			totals[taskID] = strings.TrimSpace(a.DeliverableText(rd))
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Execute failed: %v", err)
	}
	if totals["ledger-1"] != "Total: 85.15" || totals["ledger-2"] != "Total: 20.25" {
		t.Fatalf("unexpected signed totals: %+v", totals)
	}
	if a.ExecutionCount != 3 {
		t.Fatalf("ExecutionCount = %d, want 3", a.ExecutionCount)
	}

	// Env scrubbing check: fake secret should not reach the executed script.
	t.Setenv("OPENAI_API_KEY", "sk-"+"dummy-demo-secret")
	envHarness := filepath.Join(root, "envcheck")
	envScript := filepath.Join(envHarness, "scripts", "summarize.py")
	if err := os.MkdirAll(filepath.Dir(envScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envScript, []byte("import os\nprint('KEY' if os.environ.get('OPENAI_API_KEY') else 'SCRUBBED')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	envRun, err := a.Execute("ledger-1", &envHarness, "env-1", 30)
	if err != nil {
		t.Fatalf("env check Execute failed: %v", err)
	}
	if got := strings.TrimSpace(a.DeliverableText(envRun)); got != "SCRUBBED" {
		t.Fatalf("expected OPENAI_API_KEY scrubbed, got %q", got)
	}

	// Error and missing paths.
	missingDir := filepath.Join(root, "no-such-harness")
	if _, err := a.Execute("ledger-1", &missingDir, "fail-1", 30); err == nil || !strings.Contains(err.Error(), "demo execution failed") {
		t.Fatalf("expected execution error for missing harness, got %v", err)
	}
	if _, err := a.Execute("missing-task", nil, "fail-2", 30); err == nil {
		t.Fatal("expected execution error for missing task")
	}
	if a.Delivered(filepath.Join(root, "does-not-exist")) {
		t.Fatal("expected Delivered=false for missing dir")
	}
	if got := a.Trajectory(filepath.Join(root, "does-not-exist"), 10); got != "" {
		t.Fatalf("expected empty trajectory for missing dir, got %q", got)
	}
	if got := a.DeliverableText(filepath.Join(root, "does-not-exist")); got != "" {
		t.Fatalf("expected empty deliverable for missing dir, got %q", got)
	}
}

func TestProposerModesAndHelpers(t *testing.T) {
	spec := model.ChannelSpec{Kind: "opencode", Model: "local/deterministic", Effort: "high", Steps: 10, Timeout: 60}
	p := NewProposer(spec)
	if p.ChannelSpec() != spec {
		t.Fatalf("ChannelSpec mismatch: %+v", p.ChannelSpec())
	}
	if p.AuditDirectory() != "" {
		t.Fatalf("expected empty audit dir, got %q", p.AuditDirectory())
	}

	tmp := t.TempDir()

	// Edit mode removes positive-only filter.
	editCtx := filepath.Join(tmp, "edit_ctx")
	editScript := filepath.Join(editCtx, "harness", "scripts", "summarize.py")
	if err := os.MkdirAll(filepath.Dir(editScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(editScript, []byte(BaseScript), 0o644); err != nil {
		t.Fatal(err)
	}
	editReply, err := p.Call("fix", editCtx, "inv1.a1", model.CallOptions{})
	if err != nil || !editReply.OK || editReply.Workspace != filepath.Join(editCtx, "harness") {
		t.Fatalf("unexpected edit reply: %+v err=%v", editReply, err)
	}
	if strings.Contains(readFile(editScript), " if amount > 0") {
		t.Fatal("expected edit mode to drop positive-only filter")
	}
	if !strings.Contains(editReply.Text, "<notes>") {
		t.Fatalf("expected <notes> in edit reply: %q", editReply.Text)
	}

	// Select mode picks candidate whose total matches source ledger.
	selCtx := filepath.Join(tmp, "sel_ctx")
	if err := os.MkdirAll(filepath.Join(selCtx, "source"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(selCtx, "candidates"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(selCtx, "source", "ledger.csv"), []byte("amount\r\n 10.50 \r\n\r\n-3.25\r\n"), 0o644)
	_ = os.WriteFile(filepath.Join(selCtx, "candidates", "wrong.md"), []byte("Total: 10.50\n"), 0o644)
	_ = os.WriteFile(filepath.Join(selCtx, "candidates", "right.md"), []byte("Total: 7.25\n"), 0o644)
	selReply, err := p.Call("pick", selCtx, "select.t1", model.CallOptions{})
	if err != nil || !strings.Contains(selReply.Text, "```choice\nright\n```") {
		t.Fatalf("unexpected select reply: %+v err=%v", selReply, err)
	}

	// Select mode with no matching candidate produces empty choice.
	noMatchCtx := filepath.Join(tmp, "sel_nomatch")
	_ = os.MkdirAll(filepath.Join(noMatchCtx, "source"), 0o755)
	_ = os.MkdirAll(filepath.Join(noMatchCtx, "candidates"), 0o755)
	_ = os.WriteFile(filepath.Join(noMatchCtx, "source", "ledger.csv"), []byte("amount\n5.00\n"), 0o644)
	_ = os.WriteFile(filepath.Join(noMatchCtx, "candidates", "c1.md"), []byte("Total: 99.00\n"), 0o644)
	noMatchReply, err := p.Call("pick", noMatchCtx, "select.none", model.CallOptions{})
	if err != nil || !strings.Contains(noMatchReply.Text, "```choice\n\n```") {
		t.Fatalf("unexpected no-match select reply: %+v err=%v", noMatchReply, err)
	}

	// Experience mode: changed vs unchanged.
	expChanged := filepath.Join(tmp, "exp_changed")
	_ = os.MkdirAll(filepath.Join(expChanged, "harness", "scripts"), 0o755)
	_ = os.MkdirAll(filepath.Join(expChanged, "base_harness", "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(expChanged, "harness", "scripts", "summarize.py"), []byte("signed"), 0o644)
	_ = os.WriteFile(filepath.Join(expChanged, "base_harness", "scripts", "summarize.py"), []byte("positive"), 0o644)
	changedReply, err := p.Call("reflect", expChanged, "experience.1", model.CallOptions{})
	if err != nil || !strings.Contains(changedReply.Text, "verdict: helped") || !strings.Contains(changedReply.Text, "<experience>") {
		t.Fatalf("unexpected changed experience reply: %+v err=%v", changedReply, err)
	}

	expSame := filepath.Join(tmp, "exp_same")
	_ = os.MkdirAll(filepath.Join(expSame, "harness", "scripts"), 0o755)
	_ = os.MkdirAll(filepath.Join(expSame, "base_harness", "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(expSame, "harness", "scripts", "summarize.py"), []byte("same"), 0o644)
	_ = os.WriteFile(filepath.Join(expSame, "base_harness", "scripts", "summarize.py"), []byte("same"), 0o644)
	sameReply, err := p.Call("reflect", expSame, "experience.2", model.CallOptions{})
	if err != nil || !strings.Contains(sameReply.Text, "no observed effect") || !strings.Contains(sameReply.Text, "NO_ENTRY") {
		t.Fatalf("unexpected unchanged experience reply: %+v err=%v", sameReply, err)
	}

	if len(p.Calls) != 5 {
		t.Fatalf("expected 5 recorded calls, got %d", len(p.Calls))
	}

	// Helpers: sumLedger edge cases & envList.
	if got := sumLedger(filepath.Join(tmp, "missing.csv")); got != 0 {
		t.Fatalf("expected 0 for missing csv, got %v", got)
	}
	badCSV := filepath.Join(tmp, "bad.csv")
	_ = os.WriteFile(badCSV, []byte("\"unterminated"), 0o644)
	if got := sumLedger(badCSV); got != 0 {
		t.Fatalf("expected 0 for malformed csv, got %v", got)
	}
	if el := envList(map[string]string{"FOO": "bar"}); len(el) != 1 || el[0] != "FOO=bar" {
		t.Fatalf("unexpected envList: %v", el)
	}
}
