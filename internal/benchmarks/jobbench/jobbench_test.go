package jobbench

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fakeBunStdout = "{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"hello\"}}\n" +
	"noise line\n" +
	"{\"type\":\"step_finish\"}\n"

func TestMain(m *testing.M) {
	switch os.Getenv("HARNESS2_TEST_HELPER") {
	case "bun":
		if os.Getenv("HARNESS2_TEST_BUN_MODE") == "sleep" {
			time.Sleep(30 * time.Second)
			os.Exit(0)
		}
		_, _ = os.Stdout.WriteString(fakeBunStdout)
		os.Exit(0)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "exit0":
		os.Exit(0)
	case "exit3":
		os.Exit(3)
	}
	os.Exit(m.Run())
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeBunDir copies the test binary as a `bun` executable that TestMain runs
// in helper mode, so attempt() can be exercised without a real OpenCode.
func fakeBunDir(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	name := "bun"
	if runtime.GOOS == "windows" {
		name = "bun.exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func setupAttempt(t *testing.T, timeout string) (*RunnerSettings, string, string, string) {
	t.Helper()
	binDir := fakeBunDir(t)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := &RunnerSettings{
		Label:          "lbl",
		RenderDir:      t.TempDir(),
		OpencodeDir:    t.TempDir(),
		ModelID:        "m",
		TimeoutPerTask: timeout,
		LogDir:         t.TempDir(),
	}
	if err := os.MkdirAll(filepath.Join(cfg.RenderDir, ".opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	trajDir := t.TempDir()
	return cfg, workspace, filepath.Join(trajDir, "t.jsonl"), filepath.Join(t.TempDir(), "log.txt")
}

func TestAttemptPreservesEventNewlines(t *testing.T) {
	t.Setenv("HARNESS2_TEST_HELPER", "bun")
	t.Setenv("HARNESS2_TEST_BUN_MODE", "emit")
	cfg, workspace, trajFile, logFile := setupAttempt(t, "30")

	code := attempt(cfg, workspace, trajFile, logFile, "task1", 1)
	if code != 0 {
		t.Fatalf("attempt exit code = %d", code)
	}
	data, err := os.ReadFile(trajFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"hello\"}}\n{\"type\":\"step_finish\"}\n"
	if string(data) != want {
		t.Fatalf("trajectory events lost their newlines or kept junk:\n got %q\nwant %q", string(data), want)
	}
	// The raw stdout file must be removed.
	raws, _ := filepath.Glob(filepath.Join(filepath.Dir(trajFile), ".task1_a1.stdout.*"))
	if len(raws) != 0 {
		t.Fatalf("raw stdout file not removed: %v", raws)
	}
}

func TestAttemptTimeoutReturns124(t *testing.T) {
	t.Setenv("HARNESS2_TEST_HELPER", "bun")
	t.Setenv("HARNESS2_TEST_BUN_MODE", "sleep")
	cfg, workspace, trajFile, logFile := setupAttempt(t, "1")

	start := time.Now()
	code := attempt(cfg, workspace, trajFile, logFile, "task1", 1)
	if code != 124 {
		t.Fatalf("attempt timeout code = %d, want 124", code)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestRunWithTimeout(t *testing.T) {
	cases := []struct {
		name   string
		helper string
		limit  string
		want   int
	}{
		{"exit0", "exit0", "10", 0},
		{"exit3", "exit3", "10", 3},
		{"timeout", "sleep", "1", 124},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HARNESS2_TEST_HELPER", c.helper)
			cmd := exec.Command(os.Args[0])
			setDetached(cmd)
			if got := runWithTimeout(cmd, c.limit); got != c.want {
				t.Fatalf("runWithTimeout = %d, want %d", got, c.want)
			}
		})
	}
}

func TestTrajectoryArgsTrunc(t *testing.T) {
	store := t.TempDir()
	runDir := filepath.Join(store, "lawyers", "task1", "model_output", "lbl")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	td := filepath.Join(store, "lawyers", "task1", "model_traj", "lbl")
	if err := os.MkdirAll(td, 0o755); err != nil {
		t.Fatal(err)
	}
	trajFile := filepath.Join(td, "attempt1.jsonl")

	// oc default args_trunc = 400.
	ocArgs := `{"cmd": "` + strings.Repeat("x", 3000) + `"}`
	ocStream := `{"type":"tool","part":{"type":"tool","tool":"bash","state":{"status":"completed","input":` + ocArgs + `,"output":"ok"}}}` + "\n"
	if err := os.WriteFile(trajFile, []byte(ocStream), 0o644); err != nil {
		t.Fatal(err)
	}
	oc, err := New("oc", "", store, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := oc.Trajectory(runDir, 500)
	ocRunes := []rune(ocArgs)
	wantArgs := string(ocRunes[:400]) + fmt.Sprintf("…(+%d chars — render truncation)", len(ocRunes)-400)
	want := "[ACTION] bash(" + wantArgs + ")\n[OBSERVATION] ok"
	if got != want {
		t.Fatalf("oc trajectory args_trunc mismatch\n got: %q\nwant: %q", got, want)
	}

	// cx default args_trunc = 2000.
	cxCmd := strings.Repeat("x", 3000)
	cxStream := `{"type":"item.completed","item":{"id":"i1","type":"command_execution","command":"` + cxCmd + `","status":"completed","aggregated_output":"ok","exit_code":0}}` + "\n"
	if err := os.WriteFile(trajFile, []byte(cxStream), 0o644); err != nil {
		t.Fatal(err)
	}
	cx, err := New("cx", "", store, 0)
	if err != nil {
		t.Fatal(err)
	}
	got = cx.Trajectory(runDir, 500)
	cxRunes := []rune(cxCmd)
	wantArgs = string(cxRunes[:2000]) + fmt.Sprintf("…(+%d chars — render truncation)", len(cxRunes)-2000)
	want = "[ACTION] shell: " + wantArgs + "\n[OBSERVATION] ok"
	if got != want {
		t.Fatalf("cx trajectory args_trunc mismatch\n got: %q\nwant: %q", got, want)
	}

	// Missing trajectory directory.
	noTraj := filepath.Join(store, "lawyers", "task1", "model_output", "lbl2")
	if err := os.MkdirAll(noTraj, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := oc.Trajectory(noTraj, 500); got != "(no trajectory for lawyers/task1 @ lbl2)" {
		t.Fatalf("missing trajectory: %q", got)
	}
	if got := oc.Trajectory(filepath.Join(store, "bad"), 500); got != "(no trajectory for "+filepath.Join(store, "bad")+")" {
		t.Fatalf("bad run dir: %q", got)
	}
}

func TestScriptDoc(t *testing.T) {
	dir := t.TempDir()
	cases := []struct{ name, body, want string }{
		{"p1", "\"\"\"Echo helper.\nSecond line.\"\"\"\n", "Echo helper."},
		{"p2", "#!/usr/bin/env python3\n\"\"\"Should not match.\"\"\"\n", "helper script"},
		{"p3", "   \n\t'''Single quoted doc'''\n", "Single quoted doc'''"},
		{"p4", "\"\"\"" + strings.Repeat("x", 150) + "\"\"\"\n", strings.Repeat("x", 120)},
		{"p6", "\"\"\"\nDoc on next line\n\"\"\"\n", "helper script"},
		{"p7", "\"\"\"   spaced doc   \"\"\"\n", "spaced doc   \"\"\""},
		{"p8", "\"\"\"\n", "helper script"},
	}
	for _, c := range cases {
		p := filepath.Join(dir, c.name)
		if err := os.WriteFile(p, []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := scriptDoc(p); got != c.want {
			t.Errorf("scriptDoc(%s) = %q, want %q", c.name, got, c.want)
		}
	}
	if got := scriptDoc(filepath.Join(dir, "missing")); got != "helper script" {
		t.Errorf("missing scriptDoc = %q", got)
	}
}

func TestComposeAgentBody(t *testing.T) {
	staged := t.TempDir()
	writeTestFile(t, filepath.Join(staged, "systemprompt.md"), "You are {{ domain_focus }} helper.\n<!-- hidden -->\n")
	writeTestFile(t, filepath.Join(staged, "guardrails.md"), "Be careful.\n")
	writeTestFile(t, filepath.Join(staged, "tool_descriptions", "tool_guidance.md"), "Use tools.\n")
	writeTestFile(t, filepath.Join(staged, "LongTermMEMORY.md"), "Remember.\n")
	writeTestFile(t, filepath.Join(staged, "scripts", "b.py"), "\"\"\"Beta helper.\nmore\"\"\"\n")
	writeTestFile(t, filepath.Join(staged, "scripts", "a.py"), "\"\"\"Alpha helper.\"\"\"\n")
	writeTestFile(t, filepath.Join(staged, "scripts", "_skip.py"), "\"\"\"Skip.\"\"\"\n")
	ctx := map[string]string{
		"env_description":   "env",
		"domain_focus":      "lawyers",
		"date":              "2026-01-02",
		"working_directory": "ws",
	}
	want := "You are lawyers helper.\n\n# Operating Guardrails\n\nBe careful.\n\nUse tools.\n\n# Long-Term Memory\n\nRemember.\n\n# Helper scripts (run via Bash)\n\nDeterministic helpers are available in `./scripts`. Prefer them over hand-rolling the same logic:\n\n- `python scripts/a.py` — Alpha helper.\"\"\"\n- `python scripts/b.py` — Beta helper.\n"
	if got := ComposeAgentBody(staged, ctx); got != want {
		t.Fatalf("ComposeAgentBody mismatch\n got: %q\nwant: %q", got, want)
	}
}

func TestParseDetails(t *testing.T) {
	cases := []struct {
		name string
		got  map[string]any
		want map[string]any
	}{
		{
			"weighted",
			map[string]any{
				"rubrics":     []any{map[string]any{"result": map[string]any{"criteria_count": float64(3), "criteria_passed": float64(3)}}},
				"total_score": float64(7.5),
				"max_score":   float64(10),
				"judge_model": "gemini/x",
			},
			map[string]any{
				"n_passed": 7.5, "n_criteria": 10.0, "all_pass": true, "metric": "weighted",
				"criteria_passed": 3, "criteria_count": 3, "judge_model": "gemini/x",
			},
		},
		{
			"weighted partial",
			map[string]any{
				"rubrics":     []any{map[string]any{"result": map[string]any{"criteria_count": float64(4), "criteria_passed": float64(3)}}},
				"total_score": float64(7.5),
				"max_score":   float64(10),
				"judge_model": "gemini/x",
			},
			map[string]any{
				"n_passed": 7.5, "n_criteria": 10.0, "all_pass": false, "metric": "weighted",
				"criteria_passed": 3, "criteria_count": 4, "judge_model": "gemini/x",
			},
		},
		{
			"unweighted fallback",
			map[string]any{
				"rubrics": []any{
					map[string]any{"result": map[string]any{"criteria_count": float64(2), "criteria_passed": float64(2)}},
					map[string]any{"result": map[string]any{"criteria_count": float64(1), "criteria_passed": float64(1)}},
				},
				"total_score": float64(0), "max_score": float64(0),
			},
			map[string]any{"n_passed": 3, "n_criteria": 3, "all_pass": true, "metric": "unweighted-fallback"},
		},
		{
			"unweighted partial",
			map[string]any{
				"rubrics":     []any{map[string]any{"result": map[string]any{"criteria_count": float64(2), "criteria_passed": float64(1)}}},
				"total_score": float64(0), "max_score": float64(0),
			},
			map[string]any{"n_passed": 1, "n_criteria": 2, "all_pass": false, "metric": "unweighted-fallback"},
		},
		{
			"string counts",
			map[string]any{
				"rubrics":     []any{map[string]any{"result": map[string]any{"criteria_count": "3", "criteria_passed": "2"}}},
				"total_score": float64(1), "max_score": float64(2),
			},
			map[string]any{
				"n_passed": 1.0, "n_criteria": 2.0, "all_pass": false, "metric": "weighted",
				"criteria_passed": 2, "criteria_count": 3, "judge_model": "",
			},
		},
		{
			"missing rubrics",
			map[string]any{"total_score": float64(1), "max_score": float64(2)},
			map[string]any{
				"n_passed": 1.0, "n_criteria": 2.0, "all_pass": false, "metric": "weighted",
				"criteria_passed": 0, "criteria_count": 0, "judge_model": "",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseDetails(c.got)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("parseDetails:\n got %#v\nwant %#v", got, c.want)
			}
		})
	}
	for _, bad := range []map[string]any{
		{"rubrics": []any{}, "total_score": float64(0), "max_score": float64(0)},
		{"rubrics": []any{}, "total_score": "abc", "max_score": float64(10)},
		{"rubrics": []any{map[string]any{"result": map[string]any{"criteria_count": "x"}}}, "total_score": float64(1), "max_score": float64(2)},
	} {
		if got := parseDetails(bad); got != nil {
			t.Errorf("parseDetails(%v) = %#v, want nil", bad, got)
		}
	}
}

func TestJudgeFailed(t *testing.T) {
	cases := []struct {
		got  map[string]any
		want bool
	}{
		{map[string]any{"error": "boom"}, true},
		{map[string]any{"error": "boom", "rubrics": []any{map[string]any{"x": 1}}}, false},
		{map[string]any{"overall_reasoning": "Opus judge failed: x"}, true},
		{map[string]any{"reasoning": "JUDGE FAILED"}, true},
		{map[string]any{"rubrics": []any{map[string]any{"result": map[string]any{"overall_reasoning": "failed after 3 retries"}}}}, true},
		{map[string]any{"details": []any{map[string]any{"overall_reasoning": "Failed to get judge response"}}}, true},
		{map[string]any{"rubrics": []any{map[string]any{"result": map[string]any{"overall_reasoning": "judge raised an exception: x"}}}}, true},
		{map[string]any{"rubrics": []any{map[string]any{"result": map[string]any{"overall_reasoning": "normal reasoning"}}}}, false},
		{map[string]any{"rubrics": []any{}, "details": []any{map[string]any{"result": map[string]any{"overall_reasoning": "opus judge failed"}}}}, true},
		{map[string]any{"rubrics": []any{map[string]any{"result": map[string]any{"overall_reasoning": ""}, "overall_reasoning": "failed after 2"}}}, true},
		{map[string]any{"error": "  "}, false},
		{map[string]any{"error": "boom", "details": []any{}}, true},
	}
	for i, c := range cases {
		if got := judgeFailed(c.got); got != c.want {
			t.Errorf("judgeFailed case %d (%v) = %v, want %v", i, c.got, got, c.want)
		}
	}
}

func TestRawExtract(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "a.txt"), []byte("hello\r\nworld\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "sub", "b.txt"), []byte{0xff, 'x'}, 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9; i++ {
		if err := os.WriteFile(filepath.Join(d, fmt.Sprintf("img%d.PNG", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	big := strings.Repeat("a", 200005)
	if err := os.WriteFile(filepath.Join(d, "big.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}

	got := rawExtract(d)
	files, _ := got["files"].(map[string]any)
	if files["a.txt"] != "hello\nworld\n" {
		t.Errorf("a.txt = %q", files["a.txt"])
	}
	// Relative paths use forward slashes on every OS (docs/PORT_GO.md §4.4).
	if files["sub/b.txt"] != "\uFFFDx" {
		t.Errorf("sub/b.txt = %q", files["sub/b.txt"])
	}
	if len(files["big.txt"].(string)) != 200005 {
		t.Errorf("big.txt should be unclipped in files, len=%d", len(files["big.txt"].(string)))
	}
	flat, _ := got["flat"].(string)
	clipped := strings.Repeat("a", 200000) + "\n... [Content truncated at 200000 characters]"
	if !strings.Contains(flat, "=== FILE: big.txt ===\n"+clipped+"\n") {
		t.Error("flat output missing clipped big.txt section")
	}
	if !strings.Contains(flat, "=== FILE: a.txt ===\nhello\nworld\n\n") {
		t.Error("flat output missing a.txt section")
	}
	images, _ := got["images"].([]string)
	if len(images) != 8 {
		t.Fatalf("images len = %d: %v", len(images), images)
	}
	for i, p := range images {
		if filepath.Base(p) != fmt.Sprintf("img%d.PNG", i) {
			t.Errorf("images[%d] = %s", i, p)
		}
	}

	empty := rawExtract(t.TempDir())
	if files, ok := empty["files"].(map[string]any); !ok || len(files) != 0 {
		t.Errorf("empty files: %#v", empty["files"])
	}
	if empty["flat"] != "" {
		t.Errorf("empty flat: %q", empty["flat"])
	}
	if images, ok := empty["images"].([]string); !ok || len(images) != 0 {
		t.Errorf("empty images: %#v", empty["images"])
	}
}

func TestHasEventsAndExtractorLacksDeps(t *testing.T) {
	d := t.TempDir()
	withEvents := filepath.Join(d, "with.jsonl")
	writeTestFile(t, withEvents, "junk\n  \t{\"type\":\"x\"}\n")
	if !hasEvents(withEvents) {
		t.Error("hasEvents should be true")
	}
	noEvents := filepath.Join(d, "no.jsonl")
	writeTestFile(t, noEvents, "junk\n[]\n")
	if hasEvents(noEvents) {
		t.Error("hasEvents should be false")
	}
	if hasEvents(filepath.Join(d, "missing.jsonl")) {
		t.Error("hasEvents missing should be false")
	}
	if !extractorLacksDeps(map[string]any{"files": map[string]any{"a": "[ERROR: pandas not available]"}}) {
		t.Error("extractorLacksDeps should be true")
	}
	if extractorLacksDeps(map[string]any{"files": map[string]any{"a": "ok"}}) {
		t.Error("extractorLacksDeps should be false")
	}
	if extractorLacksDeps(map[string]any{}) {
		t.Error("extractorLacksDeps no files should be false")
	}
}

func TestReadDetails(t *testing.T) {
	a := &Adapter{}
	dir := t.TempDir()

	valid := filepath.Join(dir, "valid.json")
	b, _ := json.Marshal(map[string]any{"rubrics": []any{map[string]any{"x": 1}}, "total_count": 1})
	writeTestFile(t, valid, string(b))
	if got := a.readDetails(valid); got == nil {
		t.Error("valid details returned nil")
	}

	partial := filepath.Join(dir, "partial.json")
	b, _ = json.Marshal(map[string]any{"rubrics": []any{}, "total_count": 2})
	writeTestFile(t, partial, string(b))
	if got := a.readDetails(partial); got != nil {
		t.Error("partial details should return nil")
	}
	if _, err := os.Stat(partial); err != nil {
		t.Error("partial details file should not be moved")
	}

	failed := filepath.Join(dir, "failed.json")
	b, _ = json.Marshal(map[string]any{"error": "boom"})
	writeTestFile(t, failed, string(b))
	if got := a.readDetails(failed); got != nil {
		t.Error("judge-failed details should return nil")
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Error("judge-failed details should be quarantined")
	}
	if _, err := os.Stat(failed + ".judge_failed"); err != nil {
		t.Errorf("quarantine file missing: %v", err)
	}

	invalid := filepath.Join(dir, "invalid.json")
	writeTestFile(t, invalid, "{not json")
	if got := a.readDetails(invalid); got != nil {
		t.Error("invalid json should return nil")
	}
	if got := a.readDetails(filepath.Join(dir, "missing.json")); got != nil {
		t.Error("missing details should return nil")
	}
}

func TestMovePath(t *testing.T) {
	t.Run("single file", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src.txt")
		dst := filepath.Join(root, "dst", "out.txt")
		writeTestFile(t, src, "hello move")
		if err := movePath(src, dst); err != nil {
			t.Fatalf("movePath file failed: %v", err)
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Fatalf("src still exists after move: %v", err)
		}
		data, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("read dst: %v", err)
		}
		if string(data) != "hello move" {
			t.Fatalf("dst = %q, want %q", string(data), "hello move")
		}
	})

	t.Run("nested dir overwriting existing dst", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src_dir")
		dst := filepath.Join(root, "dst_dir")
		writeTestFile(t, filepath.Join(src, "a.txt"), "alpha")
		writeTestFile(t, filepath.Join(src, "sub", "deep", "b.txt"), "beta")
		// Pre-populate dst so os.Rename fails (notably on Windows / non-empty dir).
		writeTestFile(t, filepath.Join(dst, "stale.txt"), "old")
		writeTestFile(t, filepath.Join(dst, "a.txt"), "old-alpha")

		if err := movePath(src, dst); err != nil {
			t.Fatalf("movePath dir failed: %v", err)
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Fatalf("src dir still exists after move: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dst, "stale.txt")); !os.IsNotExist(err) {
			t.Fatalf("stale file remained in dst: %v", err)
		}
		for rel, want := range map[string]string{
			"a.txt":          "alpha",
			"sub/deep/b.txt": "beta",
		} {
			got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
			if err != nil {
				t.Fatalf("read %s: %v", rel, err)
			}
			if string(got) != want {
				t.Fatalf("%s = %q, want %q", rel, string(got), want)
			}
		}
	})
}
