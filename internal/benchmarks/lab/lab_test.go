package lab

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
)

func TestNormAndLookup(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Corporate MA", "corporate_ma"},
		{"  ---Tax---  ", "tax"},
		{"white-collar-defense-investigations", "white_collar_defense_investigations"},
		{"", ""},
		{"___", ""},
	}
	for _, tc := range cases {
		if got := norm(tc.in); got != tc.want {
			t.Errorf("norm(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := lookup(LABPracticeAreas, "corporate-ma"); got != LABPracticeAreas["corporate-ma"] {
		t.Errorf("exact lookup failed: %q", got)
	}
	if got := lookup(LABPracticeAreas, "Corporate MA"); got != LABPracticeAreas["corporate-ma"] {
		t.Errorf("normalized lookup failed: %q", got)
	}
	if got := lookup(LABWorkTypes, "RESEARCH"); got != LABWorkTypes["research"] {
		t.Errorf("normalized work-type lookup failed: %q", got)
	}
	if got := lookup(LABWorkTypes, "nope"); got != "" {
		t.Errorf("unknown lookup = %q, want empty", got)
	}
	if got := lookup(LABWorkTypes, ""); got != "" {
		t.Errorf("empty lookup = %q, want empty", got)
	}
}

func TestLabPrompts(t *testing.T) {
	got := LabPrompts("corporate-ma", "analyze")
	wantGuidance := strings.TrimSpace(LABPracticeAreas["corporate-ma"]) + "\n\n" + strings.TrimSpace(LABWorkTypes["analyze"])
	if got.DomainGuidance != wantGuidance {
		t.Errorf("DomainGuidance mismatch:\n got=%q\nwant=%q", got.DomainGuidance, wantGuidance)
	}
	if got.Work != LABBase.Work || got.Yardstick != LABBase.Yardstick || got.PromptPack != LABBase.PromptPack {
		t.Errorf("LabPrompts must preserve the LAB-wide profile")
	}
	if got := LabPrompts("unknown", "unknown"); got.DomainGuidance != "" {
		t.Errorf("unknown overlays should produce empty guidance, got %q", got.DomainGuidance)
	}
	if got := LabPrompts("Tax", "draft"); got.DomainGuidance != strings.TrimSpace(LABPracticeAreas["tax"])+"\n\n"+strings.TrimSpace(LABWorkTypes["draft"]) {
		t.Errorf("normalized overlays mismatch: %q", got.DomainGuidance)
	}
}

func TestJudgeKeysFor(t *testing.T) {
	cases := []struct {
		model string
		want  []string
	}{
		{"vertex/claude-sonnet", nil},
		{"Claude-3", []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL"}},
		{"gemini-2.5-pro", []string{"GOOGLE_API_KEY", "GEMINI_API_KEY"}},
		{"gpt-4.1", []string{"OPENAI_API_KEY"}},
		{"o3-mini", []string{"OPENAI_API_KEY"}},
		{"o5-preview", []string{"OPENAI_API_KEY"}},
		{"something-else", nil},
	}
	for _, tc := range cases {
		got := judgeKeysFor(tc.model)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("judgeKeysFor(%q) = %#v, want %#v", tc.model, got, tc.want)
		}
	}
}

func TestNewValidation(t *testing.T) {
	t.Setenv("HARNESS2_RUNS_DIR", t.TempDir())
	t.Setenv("HARNESS2_SOLVER_MODEL", "anthropic/claude-sonnet")
	t.Setenv("HARNESS2_IMPROVER_MODEL", "")
	t.Setenv("HARNESS2_JUDGE_MODEL", "")

	if _, err := New("oc", "", "", "bogus", 0); err == nil || err.Error() != "skill_mode must be 'native' or 'inline', got 'bogus'" {
		t.Errorf("invalid skill_mode error = %v", err)
	}
	if _, err := New("bad", "", "", "native", 0); err == nil || err.Error() != "substrate must be 'oc' or 'cx', got 'bad'" {
		t.Errorf("invalid substrate error = %v", err)
	}
	// skill_mode is validated before substrate, as in LabAdapter.__init__.
	if _, err := New("bad", "", "", "bogus", 0); err == nil || !strings.HasPrefix(err.Error(), "skill_mode must be") {
		t.Errorf("validation order wrong: %v", err)
	}

	a, err := New("oc", "", "", "", 0)
	if err != nil {
		t.Fatalf("New(oc) error: %v", err)
	}
	if a.skillMode != "native" || a.timeout != 3600 || a.model != "anthropic/claude-sonnet" {
		t.Errorf("New(oc) defaults wrong: skill=%q timeout=%d model=%q", a.skillMode, a.timeout, a.model)
	}
	if a.spec.Name != "lab" || a.spec.InstallMode != "workspace_config" || a.spec.ObsTrunc != 50000 {
		t.Errorf("LabSpec(oc) wrong: %+v", a.spec)
	}
	if a.spec.Channels["proposer"].Model != "anthropic/claude-sonnet" || a.spec.Channels["proposer"].Steps != 120 {
		t.Errorf("channel spec wrong: %+v", a.spec.Channels["proposer"])
	}
	runsDir := os.Getenv("HARNESS2_RUNS_DIR")
	if r, err := filepath.EvalSymlinks(runsDir); err == nil {
		runsDir = r
	}
	want := filepath.Join(runsDir, "lab", "results", "oc")
	gotRoot := a.resultsRoot
	if r, err := filepath.EvalSymlinks(gotRoot); err == nil {
		gotRoot = r
	}
	if !strings.EqualFold(filepath.Clean(gotRoot), filepath.Clean(want)) {
		t.Errorf("resultsRoot = %q, want %q", a.resultsRoot, want)
	}
	cx, err := New("cx", "codex-model", "", "native", 10)
	if err != nil {
		t.Fatalf("New(cx) error: %v", err)
	}
	if cx.spec.InstallMode != "codex_root" || cx.model != "codex-model" || cx.timeout != 10 {
		t.Errorf("New(cx) wrong: install=%q model=%q timeout=%d", cx.spec.InstallMode, cx.model, cx.timeout)
	}

	t.Setenv("HARNESS2_IMPROVER_MODEL", "bare-model")
	if _, err := New("oc", "", "", "native", 0); err == nil || err.Error() != "opencode channel needs a provider-prefixed model id in HARNESS2_IMPROVER_MODEL or HARNESS2_SOLVER_MODEL, got 'bare-model'" {
		t.Errorf("bare improver model error = %v", err)
	}
}

func TestRenderTaskPrompt(t *testing.T) {
	fields := map[string]any{
		"title":        "Deal Memo",
		"work_type":    "draft",
		"tags":         []any{"one", int64(2), float64(3), true},
		"instructions": "  Do the thing.  \n",
		"deliverables": map[string]any{
			"a.docx": "first",
			"b.docx": "b.docx",
			"c.xlsx": "third",
			"d.txt":  "",
		},
	}
	order := []string{"c.xlsx", "a.docx", "b.docx"}
	want := "# TASK x/1\n\n" +
		"**Title:** Deal Memo\n\n" +
		"**Work type:** draft\n\n" +
		"**Tags:** one, 2, 3.0, True\n\n" +
		"\n## Instructions\nDo the thing.\n\n" +
		"\n## Deliverables\n- `c.xlsx` — third\n- `a.docx` — first\n- `b.docx`\n- `d.txt`"
	if got := renderTaskPrompt("x/1", fields, order); got != want {
		t.Errorf("renderTaskPrompt mismatch:\n got=%q\nwant=%q", got, want)
	}

	wantMissing := "# TASK x\n\n**Title:** \n\n**Work type:** \n\n\n## Instructions\n"
	if got := renderTaskPrompt("x", map[string]any{}, nil); got != wantMissing {
		t.Errorf("missing-field render mismatch:\n got=%q\nwant=%q", got, wantMissing)
	}

	long := map[string]any{"instructions": strings.Repeat("é", 13000)}
	got := renderTaskPrompt("x", long, nil)
	if !utf8.ValidString(got) {
		t.Errorf("truncated prompt is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(got); n != 12000 {
		t.Errorf("truncated prompt has %d runes, want 12000", n)
	}
	if strings.ContainsRune(got, utf8.RuneError) {
		t.Errorf("truncated prompt contains a replacement rune")
	}
}

func TestPyHelpers(t *testing.T) {
	strCases := []struct {
		in   any
		want string
	}{
		{nil, "None"},
		{true, "True"},
		{false, "False"},
		{"hi", "hi"},
		{int64(7), "7"},
		{float64(1), "1.0"},
		{float64(2.5), "2.5"},
		{float64(1e20), "1e+20"},
	}
	for _, tc := range strCases {
		if got := pyStr(tc.in); got != tc.want {
			t.Errorf("pyStr(%#v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	reprCases := []struct {
		in   any
		want string
	}{
		{nil, "None"},
		{true, "True"},
		{"bash", "'bash'"},
		{"it's", `"it's"`},
		{int64(1), "1"},
		{float64(1), "1.0"},
	}
	for _, tc := range reprCases {
		if got := pyRepr(tc.in); got != tc.want {
			t.Errorf("pyRepr(%#v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	truthy := []struct {
		in   any
		want bool
	}{
		{nil, false},
		{false, false},
		{true, true},
		{"", false},
		{"x", true},
		{int64(0), false},
		{float64(0), false},
		{int64(1), true},
		{[]any{}, false},
		{[]any{1}, true},
		{map[string]any{}, false},
		{map[string]any{"a": 1}, true},
	}
	for _, tc := range truthy {
		if got := pyTruthy(tc.in); got != tc.want {
			t.Errorf("pyTruthy(%#v) = %v, want %v", tc.in, got, tc.want)
		}
	}
	suffixCases := []struct{ name, want string }{
		{"a.PNG", ".png"},
		{".png", ""},
		{"..png", ""},
		{"a.tar.gz", ".gz"},
		{"foo.", "."},
		{"noext", ""},
	}
	for _, tc := range suffixCases {
		if got := pySuffix(tc.name); got != tc.want {
			t.Errorf("pySuffix(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := tail("héllo", 3); got != "llo" {
		t.Errorf("tail rune mismatch: %q", got)
	}
	if got := tail("abc", 0); got != "abc" {
		t.Errorf("tail(0) should keep the string, got %q", got)
	}
	if got := truncateRunes("aébc", 2); got != "aé" {
		t.Errorf("truncateRunes = %q", got)
	}
	if got := truncateRunes("abc", 10); got != "abc" {
		t.Errorf("truncateRunes short = %q", got)
	}
}

func TestDecodeJSONPy(t *testing.T) {
	m, err := decodeJSONPy([]byte(`{"i": 1, "f": 1.0, "s": "x", "b": true, "n": null}`))
	if err != nil {
		t.Fatalf("decodeJSONPy error: %v", err)
	}
	if v, ok := m["i"].(int64); !ok || v != 1 {
		t.Errorf("integer literal decoded as %#v, want int64(1)", m["i"])
	}
	if v, ok := m["f"].(float64); !ok || v != 1.0 {
		t.Errorf("float literal decoded as %#v, want float64(1)", m["f"])
	}
	if _, err := decodeJSONPy([]byte(`{"a": 1} trailing`)); err == nil {
		t.Errorf("decodeJSONPy should reject trailing data")
	}
	if _, err := decodeJSONPy([]byte(`[1,2]`)); err == nil {
		t.Errorf("decodeJSONPy should reject non-object roots")
	}
}

func TestToolGateProblems(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"tools":{"bash":true,"edit":false,"write":true,"weird":1,"s":""},"permission":{"bash":"deny","edit":"allow"}}`
	if err := os.WriteFile(filepath.Join(ws, "opencode.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{}
	want := []string{
		"tool gate conflict for 'bash': tools=True, permission='deny'; expected 'allow'",
		"tool gate conflict for 'edit': tools=False, permission='allow'; expected 'deny'",
		"tool gate conflict for 'write': tools=True, permission=None; expected 'allow'",
		"tool gate conflict for 'weird': tools=1, permission=None; expected 'allow'",
		"tool gate conflict for 's': tools='', permission=None; expected 'deny'",
	}
	if got := a.toolGateProblems(dir); !reflect.DeepEqual(got, want) {
		t.Errorf("toolGateProblems:\n got=%#v\nwant=%#v", got, want)
	}
	if err := a.checkToolGate(dir); err == nil || err.Error() != strings.Join(want, " | ") {
		t.Errorf("checkToolGate error = %v", err)
	}

	okDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(okDir, "workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(okDir, "workspace", "opencode.json"), []byte(`{"tools":{"bash":true},"permission":{"bash":"allow"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := a.toolGateProblems(okDir); len(got) != 0 {
		t.Errorf("matching gate reported problems: %v", got)
	}
	if got := a.toolGateProblems(t.TempDir()); got != nil {
		t.Errorf("missing config should report no problems, got %v", got)
	}
}

func TestDeliveredAndImages(t *testing.T) {
	run := t.TempDir()
	if (&Adapter{}).Delivered(run) {
		t.Errorf("Delivered true without output dir")
	}
	out := filepath.Join(run, "output")
	if err := os.MkdirAll(filepath.Join(out, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"A.JPG", "b.png", ".png", "x.txt", "sub/c.webp"} {
		if err := os.WriteFile(filepath.Join(out, filepath.FromSlash(name)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := &Adapter{}
	if !a.Delivered(run) {
		t.Errorf("Delivered false with files under output/")
	}
	want := []string{
		filepath.Join(out, "A.JPG"),
		filepath.Join(out, "b.png"),
		filepath.Join(out, "sub", "c.webp"),
	}
	if got := a.DeliverableImages(run); !reflect.DeepEqual(got, want) {
		t.Errorf("DeliverableImages = %#v, want %#v", got, want)
	}

	// output as a regular file is not a directory and has no deliverables.
	fileRun := t.TempDir()
	if err := os.WriteFile(filepath.Join(fileRun, "output"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if (&Adapter{}).Delivered(fileRun) {
		t.Errorf("Delivered true when output is a regular file")
	}
	if got := (&Adapter{}).DeliverableImages(fileRun); len(got) != 0 {
		t.Errorf("DeliverableImages on file output = %v", got)
	}
}

func TestArtifactsIntact(t *testing.T) {
	run := t.TempDir()
	if err := os.WriteFile(filepath.Join(run, "metrics.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Adapter{}
	if _, err := runmark.MarkComplete(run, runmark.MarkOptions{
		RunID: "r",
		Extra: map[string]any{"output_fingerprint": nil},
	}); err != nil {
		t.Fatal(err)
	}
	if !a.artifactsIntact(run) {
		t.Errorf("artifactsIntact false for nil fingerprint with no deliverables")
	}
	if err := os.MkdirAll(filepath.Join(run, "output"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, "output", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if a.artifactsIntact(run) {
		t.Errorf("artifactsIntact true after an unrecorded deliverable appeared")
	}
	fp := runmark.Fingerprint(filepath.Join(run, "output"))
	if _, err := runmark.MarkComplete(run, runmark.MarkOptions{
		RunID: "r",
		Extra: map[string]any{"output_fingerprint": fp},
	}); err != nil {
		t.Fatal(err)
	}
	if !a.artifactsIntact(run) {
		t.Errorf("artifactsIntact false for matching fingerprint")
	}
	if err := os.Remove(filepath.Join(run, "metrics.json")); err != nil {
		t.Fatal(err)
	}
	if a.artifactsIntact(run) {
		t.Errorf("artifactsIntact true without metrics.json")
	}
}
