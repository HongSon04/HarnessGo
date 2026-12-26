package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/jobbench"
	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/install"
	"github.com/HongSon04/HarnessGo/v2/internal/judge"
)

func writeCLIFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func withTempCLIRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeCLIFile(t, filepath.Join(root, "go.mod"), "module temp-cli-root\n\ngo 1.22\n")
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

func writeFakeLitellm(t *testing.T, dir string, exitCode int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		body := "@echo off\r\nexit /b " + strconv.Itoa(exitCode) + "\r\n"
		writeCLIFile(t, filepath.Join(dir, "litellm.cmd"), body)
		return
	}
	p := filepath.Join(dir, "litellm")
	body := "#!/bin/sh\nexit " + strconv.Itoa(exitCode) + "\n"
	writeCLIFile(t, p, body)
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func seedFakeJBDataset(t *testing.T, root string) {
	t.Helper()
	base := filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main")
	writeCLIFile(t, filepath.Join(base, "lawyers", "t1", "task_folder", "TASK_INSTRUCTIONS.txt"), "Draft memo 1.")
	writeCLIFile(t, filepath.Join(base, "lawyers", "t2", "task_folder", "TASK_INSTRUCTIONS.txt"), "Draft memo 2.")
	writeCLIFile(t, filepath.Join(base, "statisticians", "t3", "task_folder", "TASK_INSTRUCTIONS.txt"), "Compute stats 3.")
	writeCLIFile(t, filepath.Join(base, "statisticians", "t4", "task_folder", "TASK_INSTRUCTIONS.txt"), "Compute stats 4.")
}

func seedFakeWBOfficeDataset(t *testing.T, root string) {
	t.Helper()
	base := filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-office-v1.0", "tasks")
	for _, tc := range []struct{ id, cat string }{
		{"wb1", "finance"},
		{"wb2", "finance"},
		{"wb3", "legal"},
		{"wb4", "legal"},
	} {
		writeCLIFile(t, filepath.Join(base, tc.id, "task.toml"), "[metadata]\ncategory = \""+tc.cat+"\"\n")
		writeCLIFile(t, filepath.Join(base, tc.id, "instruction.md"), "Do "+tc.id)
	}
}

func TestBridgeEndpointFreePortAndCmdBridge(t *testing.T) {
	root := withTempCLIRoot(t)

	// freePort valid and invalid host.
	if p := freePort("127.0.0.1"); p <= 0 || p > 65535 {
		t.Fatalf("freePort(127.0.0.1) = %d", p)
	}
	if p := freePort("invalid host ::: bad"); p != 0 {
		t.Fatalf("freePort(invalid) = %d, want 0", p)
	}

	// bridgeEndpoint creates, persists, reuses, and supports explicit port override.
	epPath := filepath.Join(t.TempDir(), "codex", "bridge.json")
	ep1, err := bridgeEndpoint(epPath, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("bridgeEndpoint #1: %v", err)
	}
	p1 := ep1["port"].(int)
	k1 := ep1["key"].(string)
	if p1 <= 0 || k1 == "" {
		t.Fatalf("unexpected ep1: %#v", ep1)
	}
	ep2, err := bridgeEndpoint(epPath, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("bridgeEndpoint #2: %v", err)
	}
	if ep2["port"].(int) != p1 || ep2["key"].(string) != k1 {
		t.Fatalf("ep2 did not reuse saved port/key: %#v vs %#v", ep2, ep1)
	}
	ep3, err := bridgeEndpoint(epPath, "127.0.0.1", 18080)
	if err != nil {
		t.Fatalf("bridgeEndpoint #3: %v", err)
	}
	if ep3["port"].(int) != 18080 || ep3["key"].(string) != k1 {
		t.Fatalf("ep3 override mismatch: %#v", ep3)
	}
	if _, err := bridgeEndpoint(filepath.Join(t.TempDir(), "bad.json"), "invalid host ::: bad", 0); err == nil {
		t.Error("expected bridgeEndpoint error for invalid host")
	}
	blockingFile := filepath.Join(t.TempDir(), "file")
	writeCLIFile(t, blockingFile, "x")
	if _, err := bridgeEndpoint(filepath.Join(blockingFile, "bridge.json"), "127.0.0.1", 18081); err == nil {
		t.Error("expected bridgeEndpoint error when parent is a file")
	}

	// cmdBridge argument validation errors.
	t.Setenv("HARNESS2_CODEX_MODEL", "gemini-2.5-pro")
	if code := cmdBridge([]string{"--port"}); code != 1 {
		t.Errorf("cmdBridge(--port missing) = %d, want 1", code)
	}
	for _, badPort := range []string{"0", "65536", "abc"} {
		if code := cmdBridge([]string{"--port", badPort}); code != 1 {
			t.Errorf("cmdBridge(--port %s) = %d, want 1", badPort, code)
		}
	}
	if code := cmdBridge([]string{"--model", "bad model!"}); code != 1 {
		t.Errorf("cmdBridge(bad model) = %d, want 1", code)
	}

	// Missing litellm on PATH -> returns 1.
	t.Setenv("PATH", t.TempDir())
	if code := cmdBridge([]string{"--model", "gemini-2.5-pro", "--host", "127.0.0.1", "--port", "18082"}); code != 1 {
		t.Errorf("cmdBridge(no litellm) = %d, want 1", code)
	}

	// With fake litellm on PATH but missing GOOGLE_CLOUD_PROJECT -> returns 1.
	binOK := t.TempDir()
	writeFakeLitellm(t, binOK, 0)
	t.Setenv("PATH", binOK+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("HARNESS2_VERTEX_PROJECT", "")
	if code := cmdBridge([]string{"--model", "gemini-2.5-pro"}); code != 1 {
		t.Errorf("cmdBridge(no project) = %d, want 1", code)
	}

	// Verify mock upstream HTTP server + httptest.NewRecorder alongside full cmdBridge launch.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","model":"gemini-2.5-pro"}`))
	}))
	defer upstream.Close()
	rec := httptest.NewRecorder()
	http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(upstream.URL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
	}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("mock bridge upstream status = %d", rec.Code)
	}

	// Full cmdBridge success (host != 127.0.0.1 exercises HARNESS2_CODEX_CONTAINER_URL too).
	t.Setenv("GOOGLE_CLOUD_PROJECT", "demo-vertex-proj")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "us-central1")
	p := freePort("127.0.0.1")
	if code := cmdBridge([]string{"--model", "gemini-2.5-pro", "--host", "0.0.0.0", "--port", strconv.Itoa(p)}); code != 0 {
		t.Fatalf("cmdBridge success path = %d, want 0", code)
	}
	yamlPath := filepath.Join(root, "dependencies", "codex", "bridge.yaml")
	yamlBytes, err := os.ReadFile(yamlPath)
	if err != nil || !strings.Contains(string(yamlBytes), "vertex_ai/gemini-2.5-pro") {
		t.Fatalf("bridge.yaml invalid: err=%v body=%q", err, string(yamlBytes))
	}

	// Fake litellm exiting non-zero -> cmdBridge returns 1.
	binFail := t.TempDir()
	writeFakeLitellm(t, binFail, 1)
	t.Setenv("PATH", binFail+string(os.PathListSeparator)+os.Getenv("PATH"))
	if code := cmdBridge([]string{"--model", "gemini-2.5-pro", "--port", strconv.Itoa(p)}); code != 1 {
		t.Fatalf("cmdBridge failing litellm = %d, want 1", code)
	}
}

func TestCommonHelpersAndIdentity(t *testing.T) {
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_IMPROVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_JUDGE_MODEL", "gemini-2.5-pro")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "proj-1")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "global")
	t.Setenv("HARNESS2_CODEX_MODEL", "gpt-codex")
	t.Setenv("HARNESS2_CODEX_BASE_URL", "http://127.0.0.1:18080/v1")

	// parseModes
	got, err := parseModes("sequential, parallel")
	if err != nil || !reflect.DeepEqual(got, []string{"agg", "seq"}) {
		t.Fatalf("parseModes canonical = (%v, %v)", got, err)
	}
	got, err = parseModes("seq")
	if err != nil || !reflect.DeepEqual(got, []string{"seq"}) {
		t.Fatalf("parseModes(seq) = (%v, %v)", got, err)
	}
	if _, err := parseModes(" , "); err == nil {
		t.Error("expected parseModes error for empty list")
	}
	if _, err := parseModes("bogus"); err == nil {
		t.Error("expected parseModes error for bogus mode")
	}

	// modeLabel
	if modeLabel("agg") != "parallel" || modeLabel("seq") != "sequential" || modeLabel("custom") != "custom" {
		t.Errorf("modeLabel unexpected: agg=%q seq=%q custom=%q", modeLabel("agg"), modeLabel("seq"), modeLabel("custom"))
	}

	// libraryRootFor
	adapter, err := jobbench.New("oc", "", t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	seed := 42
	lib1 := libraryRootFor(adapter, 2, nil, "")
	lib2 := libraryRootFor(adapter, 2, &seed, "")
	lib3 := libraryRootFor(adapter, 2, &seed, "exp1")
	if !strings.HasSuffix(filepath.ToSlash(lib1), "/jb/k2-oc") ||
		!strings.HasSuffix(filepath.ToSlash(lib2), "/jb/k2-oc-s42") ||
		!strings.HasSuffix(filepath.ToSlash(lib3), "/jb/exp1") {
		t.Fatalf("libraryRootFor mismatch: lib1=%q lib2=%q lib3=%q", lib1, lib2, lib3)
	}

	// sortedStrings & jsonEqual
	orig := []string{"b", "a", "c"}
	sorted := sortedStrings(orig)
	if !reflect.DeepEqual(sorted, []string{"a", "b", "c"}) || orig[0] != "b" {
		t.Fatalf("sortedStrings mutated or wrong: orig=%v sorted=%v", orig, sorted)
	}
	if !jsonEqual(map[string]any{"a": 1, "b": "x"}, map[string]any{"b": "x", "a": 1}) {
		t.Error("jsonEqual should return true for equal maps")
	}
	if jsonEqual(map[string]any{"a": 1}, map[string]any{"a": 2}) {
		t.Error("jsonEqual should return false for unequal maps")
	}

	// checkIdentity: first write, identical recheck, mismatch detection, cx substrate, corrupt config.
	nsDir := filepath.Join(t.TempDir(), "ns_oc")
	maxT := 5
	opts := cellOptions{
		bench:       "jb",
		substrate:   "oc",
		split:       "all",
		maxTasks:    &maxT,
		onlyDomains: []string{"z", "a"},
		seed:        &seed,
	}
	if err := checkIdentity(adapter, opts, nsDir, []string{"a/1", "z/2"}); err != nil {
		t.Fatalf("checkIdentity initial: %v", err)
	}
	// Identical call (with domains in different order) must pass.
	opts2 := opts
	opts2.onlyDomains = []string{"a", "z"}
	if err := checkIdentity(adapter, opts2, nsDir, []string{"a/1", "z/2"}); err != nil {
		t.Fatalf("checkIdentity identical: %v", err)
	}
	// Different tasks must fail.
	if err := checkIdentity(adapter, opts, nsDir, []string{"a/1"}); err == nil {
		t.Fatal("expected checkIdentity mismatch error")
	}

	// Codex substrate identity.
	cxAdapter, err := jobbench.New("cx", "", t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	cxDir := filepath.Join(t.TempDir(), "ns_cx")
	cxOpts := cellOptions{bench: "jb", substrate: "cx", split: "all"}
	if err := checkIdentity(cxAdapter, cxOpts, cxDir, []string{"a/1"}); err != nil {
		t.Fatalf("checkIdentity cx: %v", err)
	}
	rawCfg, err := os.ReadFile(filepath.Join(cxDir, "config.json"))
	if err != nil || !strings.Contains(string(rawCfg), "http://127.0.0.1:18080/v1") {
		t.Fatalf("cx config.json missing endpoint: %q err=%v", string(rawCfg), err)
	}

	// Corrupt config.json is tolerated without error.
	corruptDir := filepath.Join(t.TempDir(), "ns_corrupt")
	writeCLIFile(t, filepath.Join(corruptDir, "config.json"), "{not-json")
	if err := checkIdentity(adapter, opts, corruptDir, []string{"a/1"}); err != nil {
		t.Fatalf("checkIdentity corrupt: %v", err)
	}
}

func TestCmdSplitTasksAndCmdProvenance(t *testing.T) {
	root := withTempCLIRoot(t)

	// cmdSplitTasks validation errors.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"empty", nil},
		{"missing output", []string{"--bench", "jb"}},
		{"seed missing val", []string{"--bench", "jb", "--seed"}},
		{"seed invalid", []string{"--bench", "jb", "--seed", "nope", "--output", "x.json"}},
		{"fraction missing val", []string{"--bench", "jb", "--train-fraction"}},
		{"fraction invalid", []string{"--bench", "jb", "--train-fraction", "abc", "--output", "x.json"}},
		{"fraction 0", []string{"--bench", "jb", "--train-fraction", "0", "--output", "x.json"}},
		{"fraction 1", []string{"--bench", "jb", "--train-fraction", "1", "--output", "x.json"}},
		{"wb without subset", []string{"--bench", "wb", "--output", "x.json"}},
		{"jb with subset", []string{"--bench", "jb", "--subset", "office", "--output", "x.json"}},
		{"empty dataset", []string{"--bench", "jb", "--output", filepath.Join(t.TempDir(), "s.json")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code := cmdSplitTasks(tc.args); code != 1 {
				t.Errorf("cmdSplitTasks(%v) = %d, want 1", tc.args, code)
			}
		})
	}

	// Valid jb split + O_EXCL overwrite refusal.
	seedFakeJBDataset(t, root)
	outJB := filepath.Join(t.TempDir(), "splits", "jb.json")
	if code := cmdSplitTasks([]string{"--bench", "jb", "--seed", "7", "--train-fraction", "0.5", "--output", outJB}); code != 0 {
		t.Fatalf("cmdSplitTasks(jb) = %d, want 0", code)
	}
	var splitDoc map[string]any
	data, err := os.ReadFile(outJB)
	if err != nil || json.Unmarshal(data, &splitDoc) != nil {
		t.Fatalf("failed reading split output: err=%v data=%q", err, string(data))
	}
	if splitDoc["benchmark"] != "jb" || len(splitDoc["train"].([]any)) != 2 || len(splitDoc["test"].([]any)) != 2 {
		t.Fatalf("unexpected jb split doc: %#v", splitDoc)
	}
	// Existing output must fail.
	if code := cmdSplitTasks([]string{"--bench", "jb", "--output", outJB}); code != 1 {
		t.Errorf("cmdSplitTasks existing file = %d, want 1", code)
	}

	// Valid wb --subset office split.
	seedFakeWBOfficeDataset(t, root)
	outWB := filepath.Join(t.TempDir(), "wb_office.json")
	if code := cmdSplitTasks([]string{"--bench", "wb", "--subset", "office", "--output", outWB}); code != 0 {
		t.Fatalf("cmdSplitTasks(wb office) = %d, want 0", code)
	}
	dataWB, _ := os.ReadFile(outWB)
	if !strings.Contains(string(dataWB), `"benchmark": "wb-office"`) {
		t.Fatalf("unexpected wb split output: %s", string(dataWB))
	}

	// cmdProvenance: missing, invalid JSON, pass (with CRLF + binary NUL), fail (mismatch + missing).
	if code := cmdProvenance(nil); code != 1 {
		t.Errorf("cmdProvenance(missing) = %d, want 1", code)
	}
	assetsPath := filepath.Join(root, "dependencies", "ASSETS.json")
	writeCLIFile(t, assetsPath, "{invalid")
	if code := cmdProvenance(nil); code != 1 {
		t.Errorf("cmdProvenance(bad json) = %d, want 1", code)
	}

	txtPath := filepath.Join(root, "third_party", "note.txt")
	writeCLIFile(t, txtPath, "line1\r\nline2\r\n")
	binPath := filepath.Join(root, "third_party", "blob.bin")
	binBytes := []byte{0x00, '\r', '\n', 0x42}
	if err := os.WriteFile(binPath, binBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	txtSum := sha256.Sum256([]byte("line1\nline2\n"))
	binSum := sha256.Sum256(binBytes)
	manifest, _ := json.Marshal(map[string]string{
		"third_party/note.txt": hex.EncodeToString(txtSum[:]),
		"third_party/blob.bin": hex.EncodeToString(binSum[:]),
	})
	writeCLIFile(t, assetsPath, string(manifest))
	if code := cmdProvenance(nil); code != 0 {
		t.Fatalf("cmdProvenance(valid) = %d, want 0", code)
	}

	// Tamper & add missing entry -> fails.
	manifestBad, _ := json.Marshal(map[string]string{
		"third_party/note.txt": "0000000000000000000000000000000000000000000000000000000000000000",
		"third_party/gone.txt": "1111111111111111111111111111111111111111111111111111111111111111",
	})
	writeCLIFile(t, assetsPath, string(manifestBad))
	if code := cmdProvenance(nil); code != 1 {
		t.Errorf("cmdProvenance(mismatch) = %d, want 1", code)
	}
}

func TestCmdSetupAndCmdCheck(t *testing.T) {
	root := withTempCLIRoot(t)
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "google-vertex/gemini-2.5-pro")
	t.Setenv("HARNESS2_JUDGE_MODEL", "gemini-2.5-pro")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "proj-setup")

	// cmdSetup validation errors.
	if code := cmdSetup(nil); code != 1 {
		t.Errorf("cmdSetup(empty) = %d, want 1", code)
	}
	if code := cmdSetup([]string{"nope"}); code != 1 {
		t.Errorf("cmdSetup(unknown) = %d, want 1", code)
	}
	if code := cmdSetup([]string{"jb", "--subset", "office"}); code != 1 {
		t.Errorf("cmdSetup(jb --subset) = %d, want 1", code)
	}
	// Missing third_party runners without --dry-run fails.
	if code := cmdSetup([]string{"jb"}); code != 1 {
		t.Errorf("cmdSetup(missing runners) = %d, want 1", code)
	}

	// Dry-run covers jb, lab, wb (with and without subset), and cx substrate!
	if code := cmdSetup([]string{"jb", "--dry-run"}); code != 0 {
		t.Errorf("cmdSetup(jb --dry-run) = %d, want 0", code)
	}
	if code := cmdSetup([]string{"lab", "--dry-run"}); code != 0 {
		t.Errorf("cmdSetup(lab --dry-run) = %d, want 0", code)
	}
	if code := cmdSetup([]string{"wb", "--dry-run"}); code != 0 {
		t.Errorf("cmdSetup(wb --dry-run) = %d, want 0", code)
	}
	if code := cmdSetup([]string{"wb", "--subset", "office", "--dry-run"}); code != 0 {
		t.Errorf("cmdSetup(wb office --dry-run) = %d, want 0", code)
	}
	// cx dry-run fails without HARNESS2_CODEX_BASE_URL, then succeeds with it.
	t.Setenv("HARNESS2_CODEX_BASE_URL", "")
	if code := cmdSetup([]string{"jb", "--substrate", "cx", "--dry-run"}); code != 1 {
		t.Errorf("cmdSetup(jb cx --dry-run no base url) = %d, want 1", code)
	}
	t.Setenv("HARNESS2_CODEX_BASE_URL", "http://127.0.0.1:18080/v1")
	if code := cmdSetup([]string{"jb", "--substrate", "cx", "--dry-run"}); code != 0 {
		t.Errorf("cmdSetup(jb cx --dry-run) = %d, want 0", code)
	}

	// Non-dry-run with third_party assets present but empty PATH hits missing binary check.
	for _, patch := range install.Patches {
		writeCLIFile(t, filepath.Join(root, "third_party", "patches", patch), "")
	}
	for _, runner := range install.Runners {
		writeCLIFile(t, filepath.Join(root, "third_party", filepath.FromSlash(runner)), "")
	}
	t.Setenv("PATH", t.TempDir())
	if code := cmdSetup([]string{"wb"}); code != 1 {
		t.Errorf("cmdSetup(wb missing binaries) = %d, want 1", code)
	}

	// cmdCheck validation & preflight failures.
	if code := cmdCheck(nil); code != 1 {
		t.Errorf("cmdCheck(empty) = %d, want 1", code)
	}
	if code := cmdCheck([]string{"--bench", "demo"}); code != 1 {
		t.Errorf("cmdCheck(demo) = %d, want 1", code)
	}
	if code := cmdCheck([]string{"--bench", "jb"}); code != 1 {
		t.Errorf("cmdCheck(jb incomplete) = %d, want 1", code)
	}
}

func TestJudgeReportCellArgsAndMerging(t *testing.T) {
	root := withTempCLIRoot(t)
	runsDir := t.TempDir()
	t.Setenv("HARNESS2_RUNS_DIR", runsDir)
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_IMPROVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_JUDGE_MODEL", "gemini-2.5-pro")

	// parseCellArgs / parseCellArgsChecked valid & error cases.
	opts, err := parseCellArgsChecked([]string{
		"--bench", "wb", "--subset", "office", "--substrate", "cx",
		"--k", "1,2", "--seed", "7", "--modes", "parallel,sequential",
		"--bases", "--split-file", "split.json",
	})
	if err != nil {
		t.Fatalf("parseCellArgsChecked valid: %v", err)
	}
	if opts.bench != "wb" || opts.subset != "office" || opts.substrate != "cx" ||
		opts.k != 1 || !reflect.DeepEqual(opts.ks, []int{1, 2}) ||
		opts.seed == nil || *opts.seed != 7 ||
		!reflect.DeepEqual(opts.modes, []string{"agg", "seq"}) ||
		!opts.bases || opts.splitFile != "split.json" {
		t.Fatalf("unexpected parsed opts: %+v", opts)
	}
	if got := parseCellArgs([]string{"--bench", "jb", "--mode", "seq"}); got.bench != "jb" || !reflect.DeepEqual(got.modes, []string{"seq"}) {
		t.Fatalf("parseCellArgs = %+v", got)
	}
	// Regression: --modes deduplicates aliases (parallel + agg -> ["agg"]) and preserves canonical order.
	dedupOpts, err := parseCellArgsChecked([]string{"--bench", "jb", "--modes", "parallel,agg"})
	if err != nil || !reflect.DeepEqual(dedupOpts.modes, []string{"agg"}) {
		t.Fatalf("parseCellArgsChecked(--modes parallel,agg) = (%v, %v), want [agg]", dedupOpts.modes, err)
	}
	dedupBoth, err := parseCellArgsChecked([]string{"--bench", "jb", "--modes", "sequential,parallel,seq,agg"})
	if err != nil || !reflect.DeepEqual(dedupBoth.modes, []string{"agg", "seq"}) {
		t.Fatalf("parseCellArgsChecked(--modes sequential,parallel,seq,agg) = (%v, %v), want [agg seq]", dedupBoth.modes, err)
	}
	for _, bad := range [][]string{
		{"--bench"},
		{"--subset"},
		{"--substrate"},
		{"--k"},
		{"--k", "0"},
		{"--k", "abc"},
		{"--seed"},
		{"--seed", "abc"},
		{"--modes"},
		{"--modes", "badmode"},
		{"--modes", " , "},
		{"--split-file"},
	} {
		if _, err := parseCellArgsChecked(bad); err == nil {
			t.Errorf("expected parseCellArgsChecked(%v) error", bad)
		}
	}

	// makeAdapter across all branches.
	if _, err := makeAdapter(cellOptions{bench: "jb", substrate: "oc"}); err != nil {
		t.Errorf("makeAdapter(jb): %v", err)
	}
	if _, err := makeAdapter(cellOptions{bench: "lab", substrate: "oc"}); err != nil {
		t.Errorf("makeAdapter(lab): %v", err)
	}
	if _, err := makeAdapter(cellOptions{bench: "wb", substrate: "oc"}); err == nil {
		t.Error("makeAdapter(wb no subset) should fail")
	}
	if _, err := makeAdapter(cellOptions{bench: "wb", subset: "office", substrate: "oc"}); err != nil {
		t.Errorf("makeAdapter(wb office): %v", err)
	}
	if _, err := makeAdapter(cellOptions{bench: "demo"}); err == nil {
		t.Error("makeAdapter(demo) should fail")
	}
	if _, err := makeAdapter(cellOptions{bench: "unknown"}); err == nil {
		t.Error("makeAdapter(unknown) should fail")
	}

	// loadRows & mergeRows.
	rowsPath := filepath.Join(t.TempDir(), "judged.json")
	if got := loadRows(rowsPath); got != nil {
		t.Errorf("loadRows missing = %v", got)
	}
	writeCLIFile(t, rowsPath, "{bad")
	if got := loadRows(rowsPath); got != nil {
		t.Errorf("loadRows bad json = %v", got)
	}
	writeCLIFile(t, rowsPath, `[
		{"task_id":"lawyers/t1","arm":"agg","k":1,"run_id":"r1","selected_at":"2026-01-01T00:00:00Z","n_passed":3,"n_criteria":4,"frac":0.75,"graded":true}
	]`)
	loaded := loadRows(rowsPath)
	if len(loaded) != 1 || loaded[0].Mode != "agg" || !loaded[0].Graded() || loaded[0].Raw == nil {
		t.Fatalf("loadRows legacy arm = %#v", loaded)
	}

	oldRow := loaded[0]
	ungradedSame := &judge.Scored{TaskID: "lawyers/t1", Mode: "agg", K: 1, RunID: "r1", SelectedAt: "2026-01-01T00:00:00Z", Error: "judge timeout"}
	merged := mergeRows([]*judge.Scored{oldRow}, []*judge.Scored{ungradedSame})
	if len(merged) != 1 || !merged[0].Graded() {
		t.Fatalf("mergeRows should keep graded row on transient judge error: %#v", merged)
	}
	selectionErr := &judge.Scored{TaskID: "lawyers/t1", Mode: "agg", K: 1, RunID: "r1", SelectedAt: "2026-01-01T00:00:00Z", Error: "selection failed"}
	merged2 := mergeRows([]*judge.Scored{oldRow}, []*judge.Scored{selectionErr})
	if len(merged2) != 1 || merged2[0].Graded() {
		t.Fatalf("mergeRows should overwrite graded row on selection error: %#v", merged2)
	}

	// End-to-end cmdJudge (--bases and selection judging) + cmdReport using cached JB judge details.
	seedFakeJBDataset(t, root)
	adapter, err := makeAdapter(cellOptions{bench: "jb", substrate: "oc"})
	if err != nil {
		t.Fatal(err)
	}
	seed := 7
	ns := summaryNamespace(adapter, 1, &seed)
	nsDir := filepath.Join(runsRootFor(adapter), ns)

	// cmdJudge / cmdReport error paths before nsDir exists.
	if code := cmdJudge([]string{"--k", "bad"}); code != 1 {
		t.Errorf("cmdJudge bad args = %d", code)
	}
	if code := cmdJudge(nil); code != 1 {
		t.Errorf("cmdJudge missing bench = %d", code)
	}
	if code := cmdJudge([]string{"--bench", "unknown"}); code != 1 {
		t.Errorf("cmdJudge unknown bench = %d", code)
	}
	if code := cmdJudge([]string{"--bench", "jb", "--seed", "7"}); code != 1 {
		t.Errorf("cmdJudge missing nsDir = %d", code)
	}
	if code := cmdReport([]string{"--k", "bad"}); code != 1 {
		t.Errorf("cmdReport bad args = %d", code)
	}
	if code := cmdReport(nil); code != 1 {
		t.Errorf("cmdReport missing bench = %d", code)
	}
	if code := cmdReport([]string{"--bench", "unknown"}); code != 1 {
		t.Errorf("cmdReport unknown bench = %d", code)
	}
	if code := cmdReport([]string{"--bench", "jb", "--seed", "7"}); code != 1 {
		t.Errorf("cmdReport no judged rows = %d", code)
	}

	// Empty nsDir -> cmdJudge returns 1 (no selections), --bases returns 2 (no base refs).
	if err := os.MkdirAll(nsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if code := cmdJudge([]string{"--bench", "jb", "--seed", "7"}); code != 1 {
		t.Errorf("cmdJudge empty nsDir = %d, want 1", code)
	}
	if code := cmdJudge([]string{"--bench", "jb", "--seed", "7", "--bases"}); code != 2 {
		t.Errorf("cmdJudge empty --bases = %d, want 2", code)
	}

	// Create cached JB judge details for run1 ("lbl_ok") and base1 ("base_ok").
	jbDatasetStore := filepath.Join(config.Runs(), "jb", "dataset")
	runOK := filepath.Join(jbDatasetStore, "lawyers", "t1", "model_output", "lbl_ok")
	writeCLIFile(t, filepath.Join(runOK, "memo.txt"), "output")
	baseOK := filepath.Join(jbDatasetStore, "lawyers", "t1", "model_output", "base_ok")
	writeCLIFile(t, filepath.Join(baseOK, "memo.txt"), "base output")
	detailsJSON := `{"rubrics":[{"result":{"criteria_count":2,"criteria_passed":2}}],"total_score":4.0,"max_score":4.0,"total_count":1,"judge_model":"google/gemini-2.5-pro"}`
	writeCLIFile(t, filepath.Join(jbDatasetStore, "lawyers", "t1", "eval_result", "eval_lbl_ok", "gemini-2-5-pro_judge.json"), detailsJSON)
	writeCLIFile(t, filepath.Join(jbDatasetStore, "lawyers", "t1", "eval_result", "eval_base_ok", "gemini-2-5-pro_judge.json"), detailsJSON)

	summaryDoc := map[string]any{
		"task_id": "lawyers/t1",
		"base": []any{
			"legacy-non-map",
			map[string]any{"label": "legacy_empty"},
			map[string]any{"label": "base_ok", "run_id": "base_ok", "run_dir": baseOK},
		},
		"arms": map[string]any{
			"agg": map[string]any{
				"fell_back": []any{"stage1"},
				"stages":    []any{map[string]any{"usd": 0.42}},
			},
		},
		"selections": map[string]any{
			"agg": map[string]any{
				"task_id":        "lawyers/t1",
				"arm":            "agg",
				"k":              1,
				"ok":             true,
				"chosen_label":   "lbl_ok",
				"chosen_run_id":  "lbl_ok",
				"chosen_run_dir": runOK,
				"selected_at":    "2026-01-01T00:00:00Z",
				"usd":            0.18,
			},
		},
	}
	sb, _ := json.MarshalIndent(summaryDoc, "", "  ")
	writeCLIFile(t, filepath.Join(nsDir, "lawyers__t1", "summary.json"), string(sb))
	writeCLIFile(t, filepath.Join(nsDir, "corrupt", "summary.json"), "{bad json")

	// collectSelections & spendAndFallbacks.
	sels := collectSelections(nsDir, []string{"agg"})
	if len(sels) != 1 || sels[0]["mode"] != "agg" {
		t.Fatalf("collectSelections = %#v", sels)
	}
	fb, usd := spendAndFallbacks(nsDir, []string{"agg"}, 1)
	if fb["agg|1"] != 1 || usd["agg|1"] < 0.59 || usd["agg|1"] > 0.61 {
		t.Fatalf("spendAndFallbacks = fb:%v usd:%v", fb, usd)
	}

	// cmdJudge --bases scores base_ok -> writes base_judged.json -> returns 0.
	if code := cmdJudge([]string{"--bench", "jb", "--seed", "7", "--bases"}); code != 0 {
		t.Fatalf("cmdJudge --bases = %d, want 0", code)
	}
	if _, err := os.Stat(filepath.Join(nsDir, "base_judged.json")); err != nil {
		t.Fatalf("base_judged.json missing: %v", err)
	}

	// cmdJudge scores selection -> writes judged.json -> returns 0.
	if code := cmdJudge([]string{"--bench", "jb", "--seed", "7", "--modes", "parallel"}); code != 0 {
		t.Fatalf("cmdJudge selections = %d, want 0", code)
	}
	// cmdReport reads judged.json + summary spend -> returns 0.
	if code := cmdReport([]string{"--bench", "jb", "--seed", "7", "--k", "1,2", "--modes", "parallel"}); code != 0 {
		t.Fatalf("cmdReport = %d, want 0", code)
	}

	// Unscorable selection causes cmdJudge to return 2 (partial/ungraded).
	ungradedSummary := map[string]any{
		"task_id": "lawyers/t2",
		"selections": map[string]any{
			"seq": map[string]any{
				"task_id": "lawyers/t2",
				"mode":    "seq",
				"k":       1,
				"run_id":  "",
				"run_dir": "",
			},
		},
	}
	usb, _ := json.Marshal(ungradedSummary)
	writeCLIFile(t, filepath.Join(nsDir, "lawyers__t2", "summary.json"), string(usb))
	if code := cmdJudge([]string{"--bench", "jb", "--seed", "7", "--modes", "sequential"}); code != 2 {
		t.Fatalf("cmdJudge ungraded = %d, want 2", code)
	}
}

func TestCmdRunAndHelpers(t *testing.T) {
	root := withTempCLIRoot(t)
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_JUDGE_MODEL", "gemini-2.5-pro")

	// Pure helpers in run.go.
	if got := splitCSV(" a, , b , c "); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("splitCSV = %v", got)
	}
	// Regression: splitFields/splitCSV preserve internal spaces/tabs while trimming outer whitespace.
	if got := splitCSV(" corporate law , tax accounting , \t investment\tbanking , "); !reflect.DeepEqual(got, []string{"corporate law", "tax accounting", "investment\tbanking"}) {
		t.Errorf("splitCSV with internal spaces = %v", got)
	}
	if got := splitFields("  data science , machine learning "); !reflect.DeepEqual(got, []string{"data science", "machine learning"}) {
		t.Errorf("splitFields = %v", got)
	}
	if got := sortedDomainKeys(map[string][]string{"z": {"1"}, "a": {"2"}, "m": {"3"}}); !reflect.DeepEqual(got, []string{"a", "m", "z"}) {
		t.Errorf("sortedDomainKeys = %v", got)
	}

	// Flag validation error paths in cmdRun.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"bad profile", []string{"--profile"}},
		{"bad cell args", []string{"--bench", "jb", "--k", "0"}},
		{"missing bench", nil},
		{"workers missing", []string{"--bench", "jb", "--workers"}},
		{"workers 0", []string{"--bench", "jb", "--workers", "0"}},
		{"only-domains missing", []string{"--bench", "jb", "--only-domains"}},
		{"max-tasks missing", []string{"--bench", "jb", "--max-tasks"}},
		{"max-tasks 0", []string{"--bench", "jb", "--max-tasks", "0"}},
		{"split missing", []string{"--bench", "jb", "--split"}},
		{"bad bench", []string{"--bench", "nope"}},
		{"unknown domain", []string{"--bench", "jb", "--only-domains", "no_such_domain", "--dry-run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code := cmdRun(tc.args); code != 1 {
				t.Errorf("cmdRun(%v) = %d, want 1", tc.args, code)
			}
		})
	}

	// Seed fake dataset -> --dry-run succeeds; real run fails preflight cleanly.
	seedFakeJBDataset(t, root)
	if code := cmdRun([]string{
		"--bench", "jb", "--substrate", "oc", "--k", "1",
		"--modes", "parallel,sequential", "--workers", "2",
		"--only-domains", "lawyers", "--max-tasks", "1",
		"--split", "all", "--seed", "42", "--dry-run",
	}); code != 0 {
		t.Fatalf("cmdRun --dry-run = %d, want 0", code)
	}
	if code := cmdRun([]string{"--bench", "jb", "--substrate", "oc", "--k", "1"}); code != 1 {
		t.Fatalf("cmdRun preflight fail = %d, want 1", code)
	}

	// Exercise preflightCheck and newProposerFor helpers directly.
	adapter, err := makeAdapter(cellOptions{bench: "jb", substrate: "oc"})
	if err != nil {
		t.Fatal(err)
	}
	if errs := preflightCheck(adapter); len(errs) == 0 {
		t.Error("expected preflightCheck issues in empty temp root")
	}
	if _, err := newProposerFor(adapter, t.TempDir(), 1, nil); err != nil {
		t.Fatalf("newProposerFor: %v", err)
	}
}

func TestMainDispatchDemoAndPluginCommands(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HARNESS2_HOME", homeDir)

	// main.go run() dispatch & usage.
	if code := run(nil); code != 1 {
		t.Errorf("run(nil) = %d, want 1", code)
	}
	if code := run([]string{"help"}); code != 0 {
		t.Errorf("run(help) = %d, want 0", code)
	}
	if code := run([]string{"version"}); code != 0 {
		t.Errorf("run(version) = %d, want 0", code)
	}
	if code := run([]string{"daemon", "--help"}); code != 0 {
		t.Errorf("run(daemon --help) = %d, want 0", code)
	}
	if code := run([]string{"no-such-cmd"}); code != 1 {
		t.Errorf("run(unknown) = %d, want 1", code)
	}

	// cmdDemo validation & deterministic execution.
	if code := cmdDemo([]string{"--profile"}); code != 1 {
		t.Errorf("cmdDemo(bad profile) = %d", code)
	}
	if code := cmdDemo([]string{"--k", "0"}); code != 1 {
		t.Errorf("cmdDemo(--k 0) = %d", code)
	}
	if code := cmdDemo([]string{"--output", t.TempDir(), "--k", "1", "--mode", "bogus"}); code != 1 {
		t.Errorf("cmdDemo(bad mode) = %d", code)
	}
	demoOut := filepath.Join(t.TempDir(), "demo_run")
	if code := run([]string{"demo", "--output", demoOut, "--k", "1", "--mode", "parallel"}); code != 0 {
		t.Fatalf("run(demo parallel) = %d, want 0", code)
	}
	if _, err := os.Stat(filepath.Join(demoOut, "demo.json")); err != nil {
		t.Fatalf("demo.json missing: %v", err)
	}

	// plugin.go helpers & subcommands.
	if name, rest, err := extractProfileFlag([]string{"--profile=dev", "list"}); err != nil || name != "dev" || !reflect.DeepEqual(rest, []string{"list"}) {
		t.Fatalf("extractProfileFlag = (%q, %v, %v)", name, rest, err)
	}
	if _, _, err := extractProfileFlag([]string{"--profile="}); err == nil {
		t.Error("expected error for empty --profile=")
	}
	if got := truncateRunes("abcdef", 4); got != "abcd…" {
		t.Errorf("truncateRunes = %q", got)
	}
	if got := truncateRunes("abc", 4); got != "abc" {
		t.Errorf("truncateRunes short = %q", got)
	}
	if code := cmdPlugin(nil); code != 1 {
		t.Errorf("cmdPlugin(nil) = %d", code)
	}
	if code := cmdPlugin([]string{"list"}); code != 0 {
		t.Errorf("cmdPlugin(list) = %d", code)
	}
	if code := cmdPlugin([]string{"info", "harness2-demo"}); code != 0 {
		t.Errorf("cmdPlugin(info) = %d", code)
	}
	if code := cmdPlugin([]string{"info", "missing-plugin"}); code != 1 {
		t.Errorf("cmdPlugin(info missing) = %d", code)
	}
	if code := cmdPlugin([]string{"health"}); code != 0 {
		t.Errorf("cmdPlugin(health) = %d", code)
	}
	if code := cmdPlugin([]string{"profile"}); code != 0 {
		t.Errorf("cmdPlugin(profile) = %d", code)
	}
	if code := cmdPlugin([]string{"doctor"}); code != 0 {
		t.Errorf("cmdPlugin(doctor) = %d", code)
	}
	if code := cmdPlugin([]string{"remove", "../escape"}); code != 1 {
		t.Errorf("cmdPlugin(remove escape) = %d", code)
	}
	if code := cmdPlugin([]string{"remove", "does-not-exist"}); code != 1 {
		t.Errorf("cmdPlugin(remove missing) = %d", code)
	}
	// Create a fake installed plugin directory and remove it via cmdPluginRemove.
	fakePlugDir := filepath.Join(homeDir, "plugins", "sample-plug")
	writeCLIFile(t, filepath.Join(fakePlugDir, "plugin.json"), `{"name":"sample-plug"}`)
	if code := cmdPlugin([]string{"remove", "sample-plug"}); code != 0 {
		t.Errorf("cmdPlugin(remove sample-plug) = %d", code)
	}
	if code := cmdPlugin([]string{"call", "--timeout", "bad", "p", "t"}); code != 1 {
		t.Errorf("cmdPlugin(call bad timeout) = %d", code)
	}
	if code := cmdPlugin([]string{"unknown-sub"}); code != 1 {
		t.Errorf("cmdPlugin(unknown) = %d", code)
	}
}
