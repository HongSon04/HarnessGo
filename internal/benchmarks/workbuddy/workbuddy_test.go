package workbuddy

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

func chdirTempRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	return root
}

func writeTarGz(t *testing.T, path string, entries []struct {
	name string
	body string
	typ  byte
}) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: typ}
		if typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkBuddyPromptsAndScoring(t *testing.T) {
	bp, err := WorkBuddyPrompts("CODE", "Developer")
	if err != nil || !strings.Contains(bp.DomainGuidance, "DEVELOPER") {
		t.Fatalf("WorkBuddyPrompts(CODE, Developer) unexpected: %+v, %v", bp, err)
	}
	if _, err := WorkBuddyPrompts("unknown", "x"); err == nil {
		t.Fatal("expected error for unknown subset")
	}

	if sc := ScoreFromPayload(map[string]any{"reward": 1.5, "overall": "0.8", "test_pass_rate": 0.2}); sc == nil || *sc != 0.8 {
		t.Fatalf("ScoreFromPayload precedence unexpected: %v", sc)
	}
	if sc := ScoreFromPayload(map[string]any{"tests_passed": "3_0", "tests_total": 40}); sc == nil || *sc != 0.75 {
		t.Fatalf("ScoreFromPayload tests ratio unexpected: %v", sc)
	}
	if sc := ScoreFromPayload(map[string]any{"tests_passed": 5, "tests_total": 4}); sc == nil || *sc != 1.0 {
		t.Fatalf("ScoreFromPayload clamp high unexpected: %v", sc)
	}
	if sc := ScoreFromPayload(map[string]any{"reward": math.NaN(), "tests_total": 0}); sc != nil {
		t.Fatalf("expected nil score, got %v", *sc)
	}
	if intOrNone(math.Inf(1)) != nil || intOrNone(json.Number("7.0")) == nil || *intOrNone(json.Number("7.0")) != 7 {
		t.Fatal("intOrNone edge case failed")
	}
	if unitFloat(true) == nil || *unitFloat(true) != 1 || unitFloat("1._2") != nil {
		t.Fatal("unitFloat edge case failed")
	}
}

func TestRenderQuarantineAllowlistAndTarSafety(t *testing.T) {
	trial := t.TempDir()
	rawDir := filepath.Join(trial, "verifier", "raw_artifacts")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(rawDir, "report.md"), []byte(strings.Repeat("clean agent report ", 15)), 0o644)
	_ = os.WriteFile(filepath.Join(rawDir, "judge_evidence_1.txt"), []byte("bad"), 0o644)
	_ = os.WriteFile(filepath.Join(rawDir, "leaky.txt"), []byte("contains passed_count: 3"), 0o644)
	_ = os.WriteFile(filepath.Join(rawDir, "pic.png"), []byte("pngdata"), 0o644)
	_ = os.WriteFile(filepath.Join(rawDir, "blob.bin"), []byte{0, 1, 2}, 0o644)
	xlsxPath := buildXLSX(t, rawDir)
	_ = xlsxPath

	// Forbidden path rejected by admit.
	if _, err := admit(trial, filepath.Join(trial, "verifier", "score.json"), "office"); err == nil {
		t.Fatal("expected score.json rejected by admit")
	}
	if _, err := admit(trial, filepath.Join(trial, "..", "outside"), "office"); err == nil {
		t.Fatal("expected outside path rejected by admit")
	}
	if _, err := admit(trial, rawDir, "unknown"); err == nil {
		t.Fatal("expected unknown subset rejected by admit")
	}

	files, withheld, err := RenderReport(trial, "office")
	if err != nil {
		t.Fatalf("RenderReport(office): %v", err)
	}
	if _, ok := files["report.md"]; !ok {
		t.Fatalf("expected report.md in rendered files: %+v", files)
	}
	if _, ok := files["book.xlsx"]; !ok {
		t.Fatalf("expected book.xlsx rendered: %+v", files)
	}
	if len(withheld) != 2 {
		t.Fatalf("expected 2 withheld files, got %v", withheld)
	}
	flat, err := FlatText(trial, "office")
	if err != nil || !strings.Contains(flat, "## Files produced") || !strings.Contains(flat, "book.xlsx") {
		t.Fatalf("FlatText unexpected: err=%v len=%d", err, len(flat))
	}
	bc, err := BodyChars(trial, "office")
	if err != nil || bc < 200 {
		t.Fatalf("BodyChars unexpected: %d, %v", bc, err)
	}
	raw, err := RawFiles(trial, "office")
	if err != nil || len(raw) != 1 || raw[0].Name != "book.xlsx" {
		t.Fatalf("RawFiles unexpected: %+v, %v", raw, err)
	}

	// Code patch listing & rendering.
	patch := "diff --git a/main.go b/main.go\n+ok\n"
	_ = os.WriteFile(filepath.Join(trial, "verifier", "agent.patch"), []byte(patch), 0o644)
	codeFiles, err := Render(trial, "code")
	if err != nil || !strings.Contains(codeFiles["agent.patch"], "main.go") {
		t.Fatalf("Render(code) unexpected: %+v, %v", codeFiles, err)
	}
	listing, err := Listing(trial, "code")
	if err != nil || len(listing) != 1 || listing[0] != "main.go" {
		t.Fatalf("Listing(code) unexpected: %v, %v", listing, err)
	}

	// Web valid tarball.
	webTar := filepath.Join(trial, "verifier", "agent.workspace.tar.gz")
	writeTarGz(t, webTar, []struct {
		name string
		body string
		typ  byte
	}{
		{"src/app.js", "console.log(1)", tar.TypeReg},
		{"img/logo.png", "png", tar.TypeReg},
		{"bin/data.wasm", "wasm", tar.TypeReg},
		{"link", "", tar.TypeSymlink},
	})
	webFiles, err := Render(trial, "web")
	if err != nil || webFiles["src/app.js"] != "console.log(1)" || !strings.Contains(webFiles["img/logo.png"], "not inlined") {
		t.Fatalf("Render(web) unexpected: %+v, %v", webFiles, err)
	}
	webList, err := Listing(trial, "web")
	if err != nil || len(webList) != 3 {
		t.Fatalf("Listing(web) unexpected: %v, %v", webList, err)
	}

	// Web traversal tarball MUST be rejected (regression test).
	badTar := filepath.Join(t.TempDir(), "verifier", "agent.workspace.tar.gz")
	writeTarGz(t, badTar, []struct {
		name string
		body string
		typ  byte
	}{
		{"../../etc/passwd", "root", tar.TypeReg},
	})
	if _, err := Render(filepath.Dir(filepath.Dir(badTar)), "web"); err == nil || !strings.Contains(err.Error(), "unsafe tar member path") {
		t.Fatalf("expected unsafe tar member path error, got %v", err)
	}
	for _, bad := range []string{"/abs", "C:/win", `..\..\escape`, "a/../../b"} {
		if err := validateTarMemberName(bad); err == nil {
			t.Errorf("validateTarMemberName(%q) expected error", bad)
		}
	}

	// Corrupted tar.gz returns error.
	corruptTrial := t.TempDir()
	corruptTar := filepath.Join(corruptTrial, "verifier", "agent.workspace.tar.gz")
	_ = os.MkdirAll(filepath.Dir(corruptTar), 0o755)
	_ = os.WriteFile(corruptTar, []byte("not gzip"), 0o644)
	if _, err := Render(corruptTrial, "web"); err == nil {
		t.Fatal("expected error for corrupt web tarball")
	}

	// Sec listing.
	secTrial := t.TempDir()
	secFile := filepath.Join(secTrial, "artifacts", "logs", "artifacts", "out.txt")
	_ = os.MkdirAll(filepath.Dir(secFile), 0o755)
	_ = os.WriteFile(secFile, []byte("sec output"), 0o644)
	secList, err := Listing(secTrial, "sec")
	if err != nil || len(secList) != 1 || !strings.Contains(secList[0], "out.txt") {
		t.Fatalf("Listing(sec) unexpected: %v, %v", secList, err)
	}
}

func TestUTF8HelpersAndXLSXPPTXEdgeCases(t *testing.T) {
	// Invalid continuation byte followed by ASCII preserves 'A'.
	if got := decodeUTF8Replace([]byte{0xc2, 'A', 0xe2, 0x82, 'B'}); got != "\ufffdA\ufffdB" {
		t.Fatalf("decodeUTF8Replace = %q", got)
	}
	if got := decodeTextFile([]byte("a\r\nb\rc")); got != "a\nb\nc" {
		t.Fatalf("decodeTextFile = %q", got)
	}
	if pySuffixOf(".gitignore") != "" || pySuffixOf(".env.local") != ".local" {
		t.Fatal("pySuffixOf unexpected")
	}
	if pyStrip(" \x1fhello\x1c ") != "hello" {
		t.Fatal("pyStrip unexpected")
	}
	if formatNumber("007") != "7" || formatNumber("-000") != "0" || formatNumber("+42") != "42" {
		t.Fatal("formatNumber integer edge case failed")
	}
	if pyFloatString(1e-5) != "1e-05" || pyFloatString(1.23e-4) != "0.000123" || pyFloatString(1234.0) != "1234.0" || pyFloatString(math.Copysign(0, -1)) != "-0.0" {
		t.Fatal("pyFloatString edge case failed")
	}
	if pyReprStr("it's") != `"it's"` || pyJSONStringASCII("a\u2028b") != `"a\u2028b"` {
		t.Fatal("pyReprStr / pyJSONStringASCII unexpected")
	}
	if !pyVersionEquals(true, 1) || pyVersionEquals(true, 2) || !pyVersionEquals(json.Number("3"), 3) {
		t.Fatal("pyVersionEquals unexpected")
	}

	// PPTX with presentation.xml, grouped shape, break tag, and table.
	dir := t.TempDir()
	pptxPath := filepath.Join(dir, "grouped.pptx")
	f, err := os.Create(pptxPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, body string) {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	add("ppt/presentation.xml", `<?xml version="1.0"?><p:presentation xmlns:p="p" xmlns:r="r"><p:sldIdLst><p:sldId id="256" r:id="rId2"/><p:sldId id="257" r:id="rId1"/></p:sldIdLst></p:presentation>`)
	add("ppt/_rels/presentation.xml.rels", `<?xml version="1.0"?><Relationships><Relationship Id="rId1" Target="slides/slide1.xml"/><Relationship Id="rId2" Target="slides/slide2.xml"/></Relationships>`)
	add("ppt/slides/slide1.xml", `<?xml version="1.0"?><p:sld><p:cSld><p:spTree><p:grpSp><p:sp><p:txBody><a:p><a:r><a:t>One</a:t></a:r><a:br/><a:r><a:t>Two</a:t></a:r></a:p></p:txBody></p:sp></p:grpSp></p:spTree></p:cSld></p:sld>`)
	add("ppt/slides/slide2.xml", `<?xml version="1.0"?><p:sld><p:cSld><p:spTree></p:spTree></p:cSld></p:sld>`)
	_ = zw.Close()
	_ = f.Close()
	got, err := pptxText(pptxPath, "grouped.pptx")
	if err != nil || !strings.Contains(got, "## slide 1\n(no text frames") || !strings.Contains(got, "One\vTwo") {
		t.Fatalf("pptxText grouped unexpected: err=%v\n%s", err, got)
	}
}

func TestAdapterDiscoveryLaunchGuardAndScore(t *testing.T) {
	root := chdirTempRoot(t)
	t.Setenv("HARNESS2_RUNS_DIR", filepath.Join(root, "runs"))
	t.Setenv("HARNESS2_SOLVER_MODEL", "google-vertex/gemini-2.5-pro")

	taskBase := filepath.Join(root, "dependencies", "workbuddy-bench", "datasets", "wb-bench-code-v1.0", "tasks")
	t1 := filepath.Join(taskBase, "alpha_task_1")
	t2 := filepath.Join(taskBase, "beta_task_2")
	_ = os.MkdirAll(t1, 0o755)
	_ = os.MkdirAll(t2, 0o755)
	_ = os.WriteFile(filepath.Join(t1, "task.toml"), []byte("[metadata]\nrole = \"developer\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(t1, "instruction.md"), []byte("do alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(t2, "task.toml"), []byte("[metadata]\nrole = \"qa\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(t2, "instruction.md"), []byte("do beta"), 0o644)

	if _, err := New("bad", "oc", ""); err == nil {
		t.Fatal("expected unknown subset error")
	}
	if _, err := New("code", "bad", ""); err == nil {
		t.Fatal("expected unknown substrate error")
	}
	a, err := New("code", "oc", "")
	if err != nil {
		t.Fatalf("New(code, oc): %v", err)
	}
	ids, err := a.TasksE("all")
	if err != nil || len(ids) != 2 {
		t.Fatalf("TasksE unexpected: %v, %v", ids, err)
	}
	if a.DomainOf("alpha_task_1") != "developer" || a.TaskPrompt("alpha_task_1") != "do alpha" {
		t.Fatal("DomainOf / TaskPrompt mismatch")
	}
	if res, err := ResolveTask("alpha", "code"); err != nil || res != "alpha_task_1" {
		t.Fatalf("ResolveTask unexpected: %q, %v", res, err)
	}
	if _, err := a.label("wrong-prefix/t/l", 1); err == nil {
		t.Fatal("expected invalid runID prefix error")
	}
	if _, err := a.launch(model.RunRequest{TaskRef: "alpha_task_1"}, model.Install{}); err == nil || !strings.Contains(err.Error(), "no run ids") {
		t.Fatalf("expected empty runIDs error, got %v", err)
	}
	if err := a.ValidateTree(model.Tree{"systemprompt.md": "hello"}); err != nil {
		t.Fatalf("ValidateTree unexpected: %v", err)
	}
	baseDir := a.BaseHarness()
	if _, err := os.Stat(filepath.Join(baseDir, "systemprompt.md")); err != nil {
		t.Fatalf("BaseHarness missing systemprompt.md: %v", err)
	}

	// Score reads verifier/score.json.
	runDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(runDir, "verifier"), 0o755)
	_ = os.WriteFile(filepath.Join(runDir, "verifier", "score.json"), []byte(`{"reward": 0.75}`), 0o644)
	_ = os.WriteFile(filepath.Join(runDir, "verifier", "agent.patch"), []byte(strings.Repeat("x", 250)), 0o644)
	sc, err := a.Score(runDir, "alpha_task_1")
	if err != nil || sc["n_passed"] != 75 || sc["n_criteria"] != 100 || sc["all_pass"] != false {
		t.Fatalf("Score unexpected: %+v, %v", sc, err)
	}

	// Killed trajectory with no deliverable returns nil, nil.
	killedDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(killedDir, "agent"), 0o755)
	_ = os.WriteFile(filepath.Join(killedDir, "agent", "oc-output.txt"), []byte(`{"type":"error","msg":"oom"}`+"\n"), 0o644)
	if sc, err := a.Score(killedDir, "alpha_task_1"); err != nil || sc != nil {
		t.Fatalf("expected nil score for killed run, got %+v, %v", sc, err)
	}

	// jobYAML builds both oc and cx outputs cleanly.
	ocYAML := jobYAML(Subsets["office"], "oc", "lbl", []string{"t1"}, baseDir, 2, filepath.Join(root, "jobs"))
	cxYAML := jobYAML(Subsets["web"], "cx", "lbl", []string{"t1"}, baseDir, 1, filepath.Join(root, "jobs"))
	if !strings.Contains(ocYAML, "OPENCODE_VARIANT") || !strings.Contains(cxYAML, "CODEX_BRIDGE_URL") {
		t.Fatalf("unexpected jobYAML:\n%s\n---\n%s", ocYAML, cxYAML)
	}

	// SweepOrphans removes only stale _ab-*.yaml files.
	jobsDir := filepath.Join(root, "dependencies", "workbuddy-bench", "configs", "jobs")
	_ = os.MkdirAll(jobsDir, 0o755)
	oldJob := filepath.Join(jobsDir, EphemeralPrefix+"old.yaml")
	keepJob := filepath.Join(jobsDir, "keep.yaml")
	_ = os.WriteFile(oldJob, []byte("x"), 0o644)
	_ = os.WriteFile(keepJob, []byte("y"), 0o644)
	if n := SweepOrphans(-1); n != 1 {
		t.Fatalf("expected 1 orphan swept, got %d", n)
	}
	if _, err := os.Stat(keepJob); err != nil {
		t.Fatal("SweepOrphans removed non-ephemeral file")
	}

	// RunBatch with all tasks already done skips subprocess.
	if created := RunBatch(Subsets["code"], "oc", t.TempDir(), "lbl", []string{"t1"}, "", 1, func(string) bool { return true }, nil, 10); created != nil {
		t.Fatalf("expected nil created when all done, got %v", created)
	}
}
