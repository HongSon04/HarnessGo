package runmark

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree creates the files listed in a fresh directory and returns it.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	return root
}

// harnessFixture is the tree used to capture the golden fingerprints from the
// Python original (with forward-slash relative paths, per PORT_GO.md 4.4).
func harnessFixture(t *testing.T) string {
	t.Helper()
	return writeTree(t, map[string]string{
		"a.txt":                        "alpha",
		"a-b.txt":                      "dash",
		"empty.txt":                    "",
		"sub/b.txt":                    "beta\n",
		"sub/__pycache__/x.pyc":        "\x00\x01",
		"sub dir/c d.txt":              "gamma",
		".DS_Store":                    "ds",
		".adapt_complete":              "{}",
		"z.pyc":                        "pyc",
		"sub/nested/deep/keep.txt":     "deep",
		"sub/nested/deep/skip.pyc":     "skip",
		"sub/nested/__pycache__/q.pyc": "q",
	})
}

func TestFingerprintGolden(t *testing.T) {
	// Golden values were produced by the Python original (core/runmark.py) on
	// the same tree, with forward-slash relative paths as documented.
	tests := []struct {
		name string
		dir  func(t *testing.T) string
		want string
	}{
		{
			name: "base is the empty string",
			dir:  func(t *testing.T) string { return "" },
			want: "base",
		},
		{
			name: "absent directory",
			dir:  func(t *testing.T) string { return filepath.Join(t.TempDir(), "nope") },
			want: "absent",
		},
		{
			name: "a plain file is not a directory",
			dir: func(t *testing.T) string {
				p := filepath.Join(t.TempDir(), "file.txt")
				if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				return p
			},
			want: "absent",
		},
		{
			name: "empty directory digests to sha1 of nothing",
			dir:  func(t *testing.T) string { return t.TempDir() },
			want: "da39a3ee5e6b4b0d",
		},
		{
			name: "harness fixture",
			dir:  harnessFixture,
			want: "01d7bc71a64efb15",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Fingerprint(tc.dir(t)); got != tc.want {
				t.Errorf("Fingerprint() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFingerprintIgnoresByproducts(t *testing.T) {
	clean := writeTree(t, map[string]string{
		"a.txt":     "alpha",
		"sub/b.txt": "beta",
	})
	before := Fingerprint(clean)
	for rel, content := range map[string]string{
		"__pycache__/x.pyc":     "\x00",
		"sub/__pycache__/y.pyc": "\x01",
		"z.pyc":                 "pyc",
		".DS_Store":             "ds",
		".adapt_complete":       `{"version": 1}`,
		"sub/.DS_Store":         "ds",
	} {
		p := filepath.Join(clean, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if after := Fingerprint(clean); after != before {
		t.Errorf("byproducts changed fingerprint: %q -> %q", before, after)
	}
}

func TestFingerprintChangesWithContentAndMembership(t *testing.T) {
	dir := writeTree(t, map[string]string{"a.txt": "one"})
	first := Fingerprint(dir)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := Fingerprint(dir)
	if first == second {
		t.Errorf("content change did not change fingerprint (%q)", first)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("more"), 0o644); err != nil {
		t.Fatal(err)
	}
	third := Fingerprint(dir)
	if second == third {
		t.Errorf("added file did not change fingerprint (%q)", second)
	}
}

func TestFingerprintEmptyFileAndEmptyDirDistinct(t *testing.T) {
	withEmptyFile := writeTree(t, map[string]string{"empty.txt": ""})
	if got := Fingerprint(withEmptyFile); got == "da39a3ee5e6b4b0d" {
		t.Errorf("an empty file must change the digest from the empty-directory digest")
	}
}

func TestFingerprintSortOrderIsComponentWise(t *testing.T) {
	// Python sorts Path objects component by component: "sub dir" < "sub/a"
	// because "sub dir" < "sub" as whole components. The digest must not
	// depend on map iteration order.
	a := writeTree(t, map[string]string{
		"sub/a.txt":     "1",
		"sub dir/a.txt": "2",
	})
	b := writeTree(t, map[string]string{
		"sub dir/a.txt": "2",
		"sub/a.txt":     "1",
	})
	if Fingerprint(a) != Fingerprint(b) {
		t.Errorf("fingerprint depends on creation order: %q vs %q", Fingerprint(a), Fingerprint(b))
	}
}

func TestInputsFingerprintGolden(t *testing.T) {
	files := writeTree(t, map[string]string{
		"source.txt":            "version-one",
		"ledger.csv":            "amount\n1.00\n",
		"__pycache__/stale.pyc": "\x00",
	})
	missing := filepath.Join(t.TempDir(), "absent")
	emptyDir := t.TempDir()

	tests := []struct {
		name   string
		prompt string
		dir    string
		want   string
	}{
		{"prompt only", "Use version one.", "", "dc012660c46031f5"},
		{"missing dir equals no dir", "Use version one.", missing, "dc012660c46031f5"},
		{"empty dir equals no dir", "Use version one.", emptyDir, "dc012660c46031f5"},
		{"prompt and files", "Use version one.", files, "65d00bc8f3167cc6"},
		{"unicode prompt", "Résumé — 100% ✓", "", "2134fe17dcf89e0c"},
		{"empty prompt", "", "", "9e2557ff3d125700"},
		{"other prompt with files", "Use version two.", files, "99c2aaa8bc8a6c99"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := InputsFingerprint(tc.prompt, tc.dir); got != tc.want {
				t.Errorf("InputsFingerprint(%q, %q) = %q, want %q", tc.prompt, tc.dir, got, tc.want)
			}
		})
	}
}

func TestInputsFingerprintFollowsInputs(t *testing.T) {
	files := writeTree(t, map[string]string{"source.txt": "version-one"})
	before := InputsFingerprint("Use version one.", files)
	if after := InputsFingerprint("Use version two.", files); after == before {
		t.Error("prompt change did not change the digest")
	}
	if err := os.WriteFile(filepath.Join(files, "source.txt"), []byte("version-two"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed := InputsFingerprint("Use version one.", files)
	if changed == before {
		t.Error("file content change did not change the digest")
	}
	if err := os.WriteFile(filepath.Join(files, "extra.txt"), []byte("more"), 0o644); err != nil {
		t.Fatal(err)
	}
	if added := InputsFingerprint("Use version one.", files); added == changed {
		t.Error("file membership change did not change the digest")
	}
}

func TestInputsFingerprintIgnoresByproductsButNotMark(t *testing.T) {
	files := writeTree(t, map[string]string{"a.txt": "alpha"})
	before := InputsFingerprint("p", files)
	if err := os.MkdirAll(filepath.Join(files, "__pycache__"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, "__pycache__", "x.pyc"), []byte("\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, ".DS_Store"), []byte("ds"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := InputsFingerprint("p", files); got != before {
		t.Errorf("byproducts changed inputs fingerprint: %q -> %q", before, got)
	}
	// Python's inputs_fingerprint does not skip the marker file.
	if err := os.WriteFile(filepath.Join(files, MarkFile), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := InputsFingerprint("p", files); got == before {
		t.Error("marker file in inputs dir should change the inputs fingerprint")
	}
}

func TestMarkCompleteWritesMarker(t *testing.T) {
	where := filepath.Join(t.TempDir(), "run")
	inputs := "aaaa"
	got, err := MarkComplete(where, MarkOptions{
		RunID:      "r1",
		HarnessDir: "",
		Inputs:     &inputs,
		Extra:      map[string]any{"install_mode": "workspace_config", "n": 3},
	})
	if err != nil {
		t.Fatalf("MarkComplete: %v", err)
	}
	if want := filepath.Join(where, MarkFile); got != want {
		t.Errorf("MarkComplete returned %q, want %q", got, want)
	}
	m := ReadMark(where)
	if m == nil {
		t.Fatal("ReadMark returned nil after MarkComplete")
	}
	if m["version"] != int64(MarkVersion) {
		t.Errorf("version = %v (%T), want %d as int64", m["version"], m["version"], MarkVersion)
	}
	if m["run_id"] != "r1" {
		t.Errorf("run_id = %v, want r1", m["run_id"])
	}
	if m["harness"] != "base" {
		t.Errorf("harness = %v, want base", m["harness"])
	}
	if m["inputs"] != "aaaa" {
		t.Errorf("inputs = %v, want aaaa", m["inputs"])
	}
	if m["install_mode"] != "workspace_config" || m["n"] != int64(3) {
		t.Errorf("extra keys not written: %v", m)
	}
	if _, ok := m["at"].(float64); !ok {
		t.Errorf("at = %T, want float64", m["at"])
	}
	// No temp file left behind.
	entries, err := os.ReadDir(where)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != MarkFile {
		t.Errorf("unexpected files in marker dir: %v", entries)
	}
}

func TestMarkCompleteOmitsNilInputs(t *testing.T) {
	where := t.TempDir()
	if _, err := MarkComplete(where, MarkOptions{RunID: "r1"}); err != nil {
		t.Fatal(err)
	}
	m := ReadMark(where)
	if _, ok := m["inputs"]; ok {
		t.Errorf("marker without inputs must not carry an inputs key: %v", m)
	}
	// The marker text must not contain a null inputs either.
	raw, err := os.ReadFile(filepath.Join(where, MarkFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"inputs"`) {
		t.Errorf("marker text mentions inputs: %s", raw)
	}
}

func TestMarkCompleteReplacesExistingMarker(t *testing.T) {
	where := t.TempDir()
	if _, err := MarkComplete(where, MarkOptions{RunID: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, err := MarkComplete(where, MarkOptions{RunID: "second"}); err != nil {
		t.Fatalf("second MarkComplete over existing marker: %v", err)
	}
	if m := ReadMark(where); m["run_id"] != "second" {
		t.Errorf("run_id = %v, want second", m["run_id"])
	}
}

func TestMarkCompleteWritesPythonJSONShape(t *testing.T) {
	where := t.TempDir()
	inputs := "aaaa"
	_, err := MarkComplete(where, MarkOptions{
		RunID:      "r1",
		HarnessDir: "",
		Inputs:     &inputs,
		Extra: map[string]any{
			"install_mode": "workspace_config",
			"n":            3,
			"ok":           true,
			"none":         nil,
			"ratio":        0.5,
			"big":          1e16,
			"small":        1e-05,
			"zero":         0.0,
			"negzero":      negZero(),
			"text":         "a\"b\\c\nd\te\x00f\x7fg\x1f",
			"uni":          "é中😀",
			"nested":       map[string]any{"z": []any{1, 2, map[string]any{"k": "v"}}, "a": []any{}},
			"empty":        map[string]any{},
			"list":         []any{},
			"flags":        []any{true, false, nil},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(where, MarkFile))
	if err != nil {
		t.Fatal(err)
	}
	// Replace the timestamp line with a fixed value so the whole file can be
	// compared against the golden output of Python's
	// json.dumps(payload, indent=2, sort_keys=True) for the same payload.
	text := string(raw)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, `  "at": `) {
			lines[i] = `  "at": 1797758625.8694587,`
		}
	}
	got := strings.Join(lines, "\n")

	want := `{
  "at": 1797758625.8694587,
  "big": 1e+16,
  "empty": {},
  "flags": [
    true,
    false,
    null
  ],
  "harness": "base",
  "inputs": "aaaa",
  "install_mode": "workspace_config",
  "list": [],
  "n": 3,
  "negzero": -0.0,
  "nested": {
    "a": [],
    "z": [
      1,
      2,
      {
        "k": "v"
      }
    ]
  },
  "none": null,
  "ok": true,
  "ratio": 0.5,
  "run_id": "r1",
  "small": 1e-05,
  "text": "a\"b\\c\nd\te\u0000f\u007fg\u001f",
  "uni": "\u00e9\u4e2d\ud83d\ude00",
  "version": 1,
  "zero": 0.0
}`
	if got != want {
		t.Errorf("marker JSON mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestReadMarkMissingOrInvalid(t *testing.T) {
	if m := ReadMark(t.TempDir()); m != nil {
		t.Errorf("ReadMark on empty dir = %v, want nil", m)
	}
	where := t.TempDir()
	if err := os.WriteFile(filepath.Join(where, MarkFile), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := ReadMark(where); m != nil {
		t.Errorf("ReadMark on invalid JSON = %v, want nil", m)
	}
	if err := os.WriteFile(filepath.Join(where, MarkFile), []byte("[1, 2]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := ReadMark(where); m != nil {
		t.Errorf("ReadMark on non-object JSON = %v, want nil", m)
	}
}

func TestIsComplete(t *testing.T) {
	harness := writeTree(t, map[string]string{"a.txt": "alpha"})
	inputs := "aaaa"
	other := "bbbb"
	run := t.TempDir()
	if _, err := MarkComplete(run, MarkOptions{RunID: "r1", HarnessDir: harness, Inputs: &inputs}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		opts CompleteOptions
		want bool
	}{
		{"same harness and inputs", CompleteOptions{HarnessDir: harness, MatchHarness: true, Inputs: &inputs}, true},
		{"changed inputs", CompleteOptions{HarnessDir: harness, MatchHarness: true, Inputs: &other}, false},
		{"no inputs comparison", CompleteOptions{HarnessDir: harness, MatchHarness: true}, true},
		{"different harness", CompleteOptions{HarnessDir: "", MatchHarness: true, Inputs: &inputs}, false},
		{"harness comparison off", CompleteOptions{HarnessDir: "", MatchHarness: false, Inputs: &inputs}, true},
		{"harness comparison off ignores inputs too", CompleteOptions{HarnessDir: "", MatchHarness: false, Inputs: &other}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsComplete(run, tc.opts); got != tc.want {
				t.Errorf("IsComplete() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsCompleteLegacyMarkerWithoutInputsStaysReusable(t *testing.T) {
	run := t.TempDir()
	if _, err := MarkComplete(run, MarkOptions{RunID: "r1"}); err != nil {
		t.Fatal(err)
	}
	inputs := "aaaa"
	if !IsComplete(run, CompleteOptions{MatchHarness: true, Inputs: &inputs}) {
		t.Error("a marker without inputs must stay reusable when inputs are supplied")
	}
	if got := WhyNot(run, CompleteOptions{MatchHarness: true, Inputs: &inputs}); got != "reusable" {
		t.Errorf("WhyNot() = %q, want reusable", got)
	}
}

func TestIsCompleteMissingAndBadVersion(t *testing.T) {
	inputs := "aaaa"
	if IsComplete(t.TempDir(), CompleteOptions{MatchHarness: true, Inputs: &inputs}) {
		t.Error("missing marker must not be complete")
	}
	where := t.TempDir()
	if err := os.WriteFile(filepath.Join(where, MarkFile), []byte(`{"version": 2, "harness": "base"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if IsComplete(where, CompleteOptions{MatchHarness: true}) {
		t.Error("wrong version must not be complete")
	}
	// Python's == treats 1.0 as equal to 1.
	if err := os.WriteFile(filepath.Join(where, MarkFile), []byte(`{"version": 1.0, "harness": "base"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsComplete(where, CompleteOptions{MatchHarness: true}) {
		t.Error("version 1.0 must match version 1, as in Python")
	}
}

func TestWhyNotSentences(t *testing.T) {
	harness := writeTree(t, map[string]string{"a.txt": "alpha"})
	inputs := "aaaa"
	other := "bbbb"
	run := t.TempDir()
	if _, err := MarkComplete(run, MarkOptions{RunID: "r1", HarnessDir: harness, Inputs: &inputs}); err != nil {
		t.Fatal(err)
	}
	fp := Fingerprint(harness)

	tests := []struct {
		name string
		dir  string
		opts CompleteOptions
		want string
	}{
		{
			name: "reusable",
			dir:  run,
			opts: CompleteOptions{HarnessDir: harness, MatchHarness: true, Inputs: &inputs},
			want: "reusable",
		},
		{
			name: "changed inputs",
			dir:  run,
			opts: CompleteOptions{HarnessDir: harness, MatchHarness: true, Inputs: &other},
			want: "task inputs aaaa != bbbb -- the task prompt or its source files changed since this rollout finished",
		},
		{
			name: "different harness",
			dir:  run,
			opts: CompleteOptions{HarnessDir: "", MatchHarness: true, Inputs: &inputs},
			want: "harness fingerprint " + fp + " != base -- produced by a different configuration",
		},
		{
			name: "missing marker",
			dir:  t.TempDir(),
			opts: CompleteOptions{MatchHarness: true},
			want: "no .adapt_complete -- never finished, or finished before completion was recorded",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := WhyNot(tc.dir, tc.opts); got != tc.want {
				t.Errorf("WhyNot() = %q, want %q", got, tc.want)
			}
		})
	}

	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, MarkFile), []byte(`{"version": 2, "harness": "x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := WhyNot(bad, CompleteOptions{MatchHarness: true}); got != "marker version 2 != 1" {
		t.Errorf("WhyNot(bad version) = %q, want %q", got, "marker version 2 != 1")
	}
	if err := os.WriteFile(filepath.Join(bad, MarkFile), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := WhyNot(bad, CompleteOptions{MatchHarness: true}); got != "no .adapt_complete -- never finished, or finished before completion was recorded" {
		t.Errorf("WhyNot(bad json) = %q", got)
	}
}

func TestWhyNotWithNilInputsSkipsInputComparison(t *testing.T) {
	run := t.TempDir()
	inputs := "aaaa"
	if _, err := MarkComplete(run, MarkOptions{RunID: "r1", Inputs: &inputs}); err != nil {
		t.Fatal(err)
	}
	if got := WhyNot(run, CompleteOptions{MatchHarness: true}); got != "reusable" {
		t.Errorf("WhyNot() with nil inputs = %q, want reusable", got)
	}
}

func TestPySuffix(t *testing.T) {
	tests := []struct{ name, want string }{
		{"a.pyc", ".pyc"},
		{"a.b.pyc", ".pyc"},
		{".pyc", ""},
		{"..pyc", ""},
		{"x", ""},
		{"foo.", "."},
		{"a..", "."},
		{".DS_Store", ""},
		{"foo.tar.gz", ".gz"},
	}
	for _, tc := range tests {
		if got := pySuffix(tc.name); got != tc.want {
			t.Errorf("pySuffix(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPyFloatRepr(t *testing.T) {
	tests := []struct {
		f    float64
		want string
	}{
		{0, "0.0"},
		{negZero(), "-0.0"},
		{1, "1.0"},
		{100, "100.0"},
		{0.5, "0.5"},
		{0.1, "0.1"},
		{1e15, "1000000000000000.0"},
		{1e16, "1e+16"},
		{1e20, "1e+20"},
		{1e-4, "0.0001"},
		{1e-5, "1e-05"},
		{2.5e-6, "2.5e-06"},
		{1234567890123456.0, "1234567890123456.0"},
		{12345678901234567.0, "1.2345678901234568e+16"},
		{1.5, "1.5"},
		{-1.5, "-1.5"},
		{1797758625.8694587, "1797758625.8694587"},
	}
	for _, tc := range tests {
		if got := pyFloatRepr(tc.f); got != tc.want {
			t.Errorf("pyFloatRepr(%v) = %q, want %q", tc.f, got, tc.want)
		}
	}
}

func TestEncodeMarkerJSONRoundTrips(t *testing.T) {
	payload := map[string]any{
		"version": 1,
		"run_id":  "r1",
		"at":      1797758625.8694587,
		"harness": "base",
		"tags":    []string{"a", "b"},
		"meta":    map[string]string{"k": "v"},
	}
	raw := encodeMarkerJSON(payload)
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("encoded marker is not valid JSON: %v\n%s", err, raw)
	}
	if back["run_id"] != "r1" || back["harness"] != "base" {
		t.Errorf("round trip lost values: %v", back)
	}
}

// negZero returns IEEE negative zero.
func negZero() float64 {
	z := 0.0
	return -z
}
