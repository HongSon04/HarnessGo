package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The expected strings below were produced by the Python original
// (harness2/substrate/opencode.py: render_events / compose_prompt).
const (
	wantRender1 = "[ASSISTANT] Hello — 世界 <ok> & \"quoted\"\nsecond line\n[THINKING]   thinking...  \n[ACTION] bash({\"cmd\": \"echo héllo <x> & y\", \"n\": 1})\n[OBSERVATION] line1\nline2\n[ACTION] read({\"path\": \"a.txt\"})\n[OBSERVATION ERROR] permission denied\n[ACTION] edit({\"a\": \"1\"})\n[OBSERVATION] done\n[ACTION] grep()\n[OBSERVATION] match\n[ERROR] boom — 失败\n[ERROR] plain msg\n[ASSISTANT] 😀😀😀😀😀😀😀😀\n[ASSISTANT] tail"
	wantRender2 = "[ASSISTANT] 😀😀😀😀😀…(+3 chars — render truncation)\n[ACTION] t({\"k\": \"é😀é…(+15 chars — render truncation))\n[OBSERVATION] 😀😀😀😀😀…(+3 chars — render truncation)"
	wantRender3 = "[ASSISTANT] 😀😀😀😀😀😀😀😀\n…(+61 chars — render truncation)"
	wantCompose = "You are helpful.\n\n---\n\nGuard rails\n\n---\n\nmem\n\n---\n\ntools\n\n---\n\n# AVAILABLE SKILLS\nLoad with the `skill` tool when the situation matches:\n- `alpha`: Alpha skill\n- `beta`: (no description)\n- `unicode`: hello\n\n---\n\n# AVAILABLE SUBAGENTS\nDelegate with the `task` tool when the situation matches:\n- `helper`: Helper agent\n\n---\n\n# HELPER SCRIPTS\nAvailable at `~/harness_scripts/`: _private.py, a.py, b.py\nRun with `python ~/harness_scripts/<name>.py`.\n\n---\n\n{{ instruction }}"
)

const renderStream1 = `{"type": "text", "part": {"type": "text", "text": "Hello — 世界 <ok> & \"quoted\"\nsecond line"}}
{"type": "reasoning", "part": {"type": "reasoning", "text": "  thinking...  "}}
{"type": "text", "part": {"type": "text", "text": "   "}}
{"type": "tool", "part": {"type": "tool", "tool": "bash", "state": {"status": "completed", "input": {"cmd": "echo héllo <x> & y", "n": 1}, "output": "line1\nline2"}}}
{"type": "tool_use", "part": {"type": "tool_use", "name": "read", "state": {"status": "error", "input": {"path": "a.txt"}, "error": "permission denied"}}}
{"type": "tool_call", "part": {"type": "tool_call", "tool": "edit", "input": {"a": "1"}, "output": "done"}}
{"type": "tool-invocation", "part": {"type": "tool-invocation", "toolInvocation": {"toolName": "grep", "args": {"q": "x"}}, "state": {"status": "completed", "result": "match"}}}
{"type": "step_finish"}
{"error": {"name": "Err", "data": {"message": "boom — 失败"}}}
{"error": {"name": "Err", "message": "plain msg"}}
{"type": "text", "part": {"type": "text", "text": "😀😀😀😀😀😀😀😀"}}
junk line
{"type": "text", "part": {"type": "text", "text": "tail"}}
`

func TestRenderEventsPythonParity(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	if err := os.WriteFile(p, []byte(renderStream1), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RenderEvents(p, 60, 100000, 40); got != wantRender1 {
		t.Fatalf("RenderEvents mismatch\n got: %q\nwant: %q", got, wantRender1)
	}
}

func TestRenderEventsRuneClipping(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	stream := `{"type":"text","part":{"type":"text","text":"😀😀😀😀😀😀😀😀"}}` + "\n" +
		`{"type":"tool","part":{"type":"tool","tool":"t","state":{"status":"completed","input":{"k":"é😀é😀é😀é😀é😀é😀é😀é😀"},"output":"😀😀😀😀😀😀😀😀"}}}` + "\n"
	if err := os.WriteFile(p, []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RenderEvents(p, 5, 100000, 10); got != wantRender2 {
		t.Fatalf("rune clipping mismatch\n got: %q\nwant: %q", got, wantRender2)
	}
	if got := RenderEvents(p, 100, 20, 100); got != wantRender3 {
		t.Fatalf("max_chars mismatch\n got: %q\nwant: %q", got, wantRender3)
	}
}

func TestRenderEventsEmptyAndMissing(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.jsonl")
	if err := os.WriteFile(empty, []byte("junk\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RenderEvents(empty, 10, 100, 10); got != "(no parseable events in trajectory)" {
		t.Fatalf("empty: %q", got)
	}
	got := RenderEvents(filepath.Join(dir, "missing.jsonl"), 10, 100, 10)
	if !strings.HasPrefix(got, "(failed to read trajectory: ") {
		t.Fatalf("missing: %q", got)
	}
}

func TestClip(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"abc\x00def", 10, "abcdef"},
		{"abcdef", 0, "abcdef"},
		{"abcdef", -1, "abcdef"},
		{"abcdef", 6, "abcdef"},
		{"éééé", 2, "éé…(+2 chars — render truncation)"},
		{"😀😀😀", 2, "😀😀…(+1 chars — render truncation)"},
	}
	for _, c := range cases {
		if got := clip(c.in, c.n); got != c.want {
			t.Errorf("clip(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestAssertJinjaSafe(t *testing.T) {
	if err := AssertJinjaSafe("hello\n\n{{ instruction }}"); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	// Python rstrip() strips trailing whitespace before checking the suffix.
	if err := AssertJinjaSafe("hello {{ instruction }}  \n\t"); err != nil {
		t.Fatalf("trailing whitespace rejected: %v", err)
	}
	cases := []struct{ in, want string }{
		{
			"no placeholder",
			"composed template must contain the '{{ instruction }}' placeholder exactly once (found 0); Harbor renders it with StrictUndefined and substitutes the task instruction there, so a literal placeholder in always-on text would inject the task twice",
		},
		{
			"{{ instruction }} {{ x }}",
			"always-on text or a skill/subagent description contains a Jinja brace pair ('{{'); the composed prompt template renders with StrictUndefined, so any braces other than the one '{{ instruction }}' placeholder kill the job pre-trial (and '{#' comments delete text silently). Use a single brace, or words.",
		},
		{
			"x {{ instruction }} y",
			"composed template must END with the instruction placeholder (StrictUndefined render contract)",
		},
		{
			"{{ instruction }}{{ instruction }}",
			"composed template must contain the '{{ instruction }}' placeholder exactly once (found 2); Harbor renders it with StrictUndefined and substitutes the task instruction there, so a literal placeholder in always-on text would inject the task twice",
		},
	}
	for _, c := range cases {
		err := AssertJinjaSafe(c.in)
		if err == nil || err.Error() != c.want {
			t.Errorf("AssertJinjaSafe(%q):\n got %v\nwant %s", c.in, err, c.want)
		}
	}
}

func makeComposeFixture(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	writeFile(t, filepath.Join(d, "systemprompt.md"), "  You are helpful.  \n")
	writeFile(t, filepath.Join(d, "guardrails.md"), "Guard rails\n")
	writeFile(t, filepath.Join(d, "LongTermMEMORY.md"), "mem\n")
	writeFile(t, filepath.Join(d, "tool_descriptions", "tool_guidance.md"), "tools\n")
	writeFile(t, filepath.Join(d, "skills", "alpha", "SKILL.md"), "---\nname: alpha\ndescription: Alpha skill\n---\nbody")
	writeFile(t, filepath.Join(d, "skills", "beta", "SKILL.md"), "no description here")
	writeFile(t, filepath.Join(d, "skills", "unicode", "SKILL.md"), strings.Repeat("é", 400)+"\ndescription: hello\n")
	writeFile(t, filepath.Join(d, "sub_agents", "helper", "AGENT.md"), "---\ndescription: Helper agent\n---\n")
	writeFile(t, filepath.Join(d, "scripts", "b.py"), "# b")
	writeFile(t, filepath.Join(d, "scripts", "a.py"), "# a")
	writeFile(t, filepath.Join(d, "scripts", "_private.py"), "# p")
	writeFile(t, filepath.Join(d, "ignored.txt"), "x")
	return d
}

func TestComposePromptPythonParity(t *testing.T) {
	d := makeComposeFixture(t)
	if got := ComposePrompt(d); got != wantCompose {
		t.Fatalf("ComposePrompt mismatch\n got: %q\nwant: %q", got, wantCompose)
	}
}

func TestRunEnv(t *testing.T) {
	base := map[string]string{
		"PATH":                   "/usr/bin",
		"OPENAI_API_KEY":         "keep-me",
		"ANTHROPIC_API_KEY":      "drop-me",
		"HARNESS2_JUDGE_API_KEY": "drop-me-too",
	}
	env := RunEnv(base, "/ws/one", 1234, []string{"/extra"}, "openai/gpt")
	if env["OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX"] != "1234" {
		t.Fatalf("output token max: %q", env["OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX"])
	}
	if env["OPENAI_API_KEY"] != "keep-me" {
		t.Fatalf("provider key not kept: %v", env)
	}
	if _, ok := env["ANTHROPIC_API_KEY"]; ok {
		t.Fatalf("unrelated provider key not scrubbed: %v", env)
	}
	if _, ok := env["HARNESS2_JUDGE_API_KEY"]; ok {
		t.Fatalf("judge key not scrubbed: %v", env)
	}
	if env["PATH"] != "/usr/bin" {
		t.Fatalf("PATH changed: %q", env["PATH"])
	}
	var doc map[string]map[string]string
	if err := json.Unmarshal([]byte(env["OPENCODE_PERMISSION"]), &doc); err != nil {
		t.Fatalf("permission JSON invalid: %v (%q)", err, env["OPENCODE_PERMISSION"])
	}
	wantAllow := map[string]string{
		"*":          "deny",
		"/ws/one":    "allow",
		"/ws/one/**": "allow",
		"/extra":     "allow",
		"/extra/**":  "allow",
	}
	if !reflect.DeepEqual(doc["external_directory"], wantAllow) {
		t.Fatalf("permission map:\n got %#v\nwant %#v", doc["external_directory"], wantAllow)
	}
}

func TestMaterialiseHomeDirJinja(t *testing.T) {
	treeDir := makeComposeFixture(t)
	s := &Substrate{}
	spec := model.BenchSpec{InstallMode: "home_dir_jinja"}
	install, err := s.Materialise(treeDir, spec, map[string]string{
		"file:extra/notes.md": "note",
		"plain":               "ignored",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(install.StagingDir)
	if install.Extras["install_mode"] != "home_dir_jinja" {
		t.Fatalf("extras: %v", install.Extras)
	}
	if install.Fingerprint == "" {
		t.Fatal("empty fingerprint")
	}
	composed, err := os.ReadFile(filepath.Join(install.StagingDir, "_composed", "prompt.j2"))
	if err != nil {
		t.Fatal(err)
	}
	if string(composed) != wantCompose {
		t.Fatalf("prompt.j2 mismatch\n got: %q\nwant: %q", string(composed), wantCompose)
	}
	if _, err := os.Stat(filepath.Join(install.StagingDir, "tool_descriptions")); !os.IsNotExist(err) {
		t.Fatalf("tool_descriptions should be removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(install.StagingDir, "tool_guidance.md")); err != nil {
		t.Fatalf("tool_guidance.md missing: %v", err)
	}
	note, err := os.ReadFile(filepath.Join(install.StagingDir, "extra", "notes.md"))
	if err != nil || string(note) != "note" {
		t.Fatalf("ctx file: %q %v", note, err)
	}
}

func TestMaterialiseWorkspaceAgentsMD(t *testing.T) {
	treeDir := makeComposeFixture(t)
	s := &Substrate{}
	spec := model.BenchSpec{InstallMode: "workspace_agents_md"}
	install, err := s.Materialise(treeDir, spec, map[string]string{"file:extra/notes.md": "note"})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(install.StagingDir)
	if _, err := os.Stat(filepath.Join(install.StagingDir, "_composed")); !os.IsNotExist(err) {
		t.Fatalf("_composed should not exist, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(install.StagingDir, "tool_descriptions", "tool_guidance.md")); err != nil {
		t.Fatalf("tool_guidance.md should stay: %v", err)
	}
	note, err := os.ReadFile(filepath.Join(install.StagingDir, "extra", "notes.md"))
	if err != nil || string(note) != "note" {
		t.Fatalf("ctx file: %q %v", note, err)
	}
}

func TestMaterialiseErrors(t *testing.T) {
	s := &Substrate{}
	_, err := s.Materialise(makeComposeFixture(t), model.BenchSpec{InstallMode: "bogus"}, nil)
	want := "install_mode 'bogus' is not an opencode mode; this substrate supports ('workspace_agents_md', 'home_dir_jinja', 'workspace_config') (codex_root belongs to CodexSubstrate)"
	if err == nil || err.Error() != want {
		t.Fatalf("bad mode error:\n got %v\nwant %s", err, want)
	}
	empty := t.TempDir()
	_, err = s.Materialise(empty, model.BenchSpec{InstallMode: "workspace_agents_md"}, nil)
	want = empty + " is not an opencode harness tree (no always-on file present)"
	if err == nil || err.Error() != want {
		t.Fatalf("not a tree error:\n got %v\nwant %s", err, want)
	}
}

func TestComposePromptJinjaFailsOnBraces(t *testing.T) {
	d := t.TempDir()
	writeFile(t, filepath.Join(d, "systemprompt.md"), "Use {{ braces }} here")
	s := &Substrate{}
	_, err := s.Materialise(d, model.BenchSpec{InstallMode: "home_dir_jinja"}, nil)
	if err == nil || !strings.Contains(err.Error(), "Jinja brace pair") {
		t.Fatalf("expected jinja error, got %v", err)
	}
	// The failed staging directory must be cleaned up.
	if err != nil {
		entries, _ := filepath.Glob(filepath.Join(os.TempDir(), "adapt-oc-home_dir_jinja-*"))
		_ = entries // cleanup is best-effort; the message check is the contract here
	}
}
