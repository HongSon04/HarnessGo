package codex

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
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

// wantRender was produced by the Python original
// (harness2/substrate/codex.py: render_events) on streamFixture.
const wantRender = `[ACTION] shell: echo hi && sleep 1
[OBSERVATION] hi

[ACTION] shell: false
[OBSERVATION ERROR] err | exit_code=1
[ACTION] shell: x
[OBSERVATION] out
[ASSISTANT] All done — 完成
[REASONING]   thought  
[ASSISTANT] plan: [x] step one | [ ] step two
[HARNESS] bad
[HARNESS AGENTS.md] # AGENTS.md instructions

hello
[USER] do the task
[HARNESS] mystery: a
b
[HARNESS] turn completed | tokens in=10 cached=None out=5 reasoning=None
[HARNESS] turn completed | tokens in=1 cached=2 out=3 reasoning=4
[ACTION] shell: ['bash', '-lc', 'echo hi']
[OBSERVATION] ok!
[HARNESS AGENTS.md] # AGENTS.md instructions

body
[USER] actual question
[ASSISTANT] answer
[HARNESS developer] dev note
[ASSISTANT] final answer
[REASONING] hmm
[ERROR] boom
[ERROR] strerr`

const streamFixture = `junk
{"timestamp": "t1", "type": "item.completed", "item": {"id": "i1", "type": "command_execution", "command": "echo hi && sleep 1", "status": "in_progress", "aggregated_output": "", "exit_code": null}}
{"timestamp": "t2", "type": "item.completed", "item": {"id": "i1", "type": "command_execution", "command": "echo hi && sleep 1", "status": "completed", "aggregated_output": "hi\n", "exit_code": 0}}
{"timestamp": "t3", "type": "item.completed", "item": {"id": "i2", "type": "command_execution", "command": "false", "status": "failed", "aggregated_output": "err", "exit_code": 1}}
{"timestamp": "t4", "type": "item.completed", "item": {"id": "i3", "type": "command_execution", "command": "x", "status": "completed", "aggregated_output": "out"}}
{"timestamp": "t5", "type": "item.completed", "item": {"id": "i4", "type": "agent_message", "text": "All done — 完成"}}
{"timestamp": "t6", "type": "item.completed", "item": {"id": "i5", "type": "reasoning", "text": "  thought  "}}
{"timestamp": "t7", "type": "item.completed", "item": {"id": "i6", "type": "todo_list", "items": [{"completed": true, "text": "step one"}, {"completed": false, "text": "step two"}]}}
{"timestamp": "t8", "type": "item.completed", "item": {"id": "i7", "type": "error", "message": "bad"}}
{"timestamp": "t9", "type": "item.completed", "item": {"id": "i8", "type": "user_message", "message": "# AGENTS.md instructions\n\nhello"}}
{"timestamp": "t10", "type": "item.completed", "item": {"id": "i9", "type": "user_message", "message": "do the task"}}
{"timestamp": "t11", "type": "item.completed", "item": {"id": "i10", "type": "mystery", "content": [{"text": "a"}, {"text": "b"}]}}
{"timestamp": "t12", "type": "turn.completed", "usage": {"input_tokens": 10, "output_tokens": 5}}
{"timestamp": "t13", "type": "turn.completed", "usage": {"input_tokens": 1, "cached_input_tokens": 2, "output_tokens": 3, "reasoning_output_tokens": 4}}
{"type": "response_item", "payload": {"type": "function_call", "name": "shell", "arguments": "{\"cmd\":[\"bash\",\"-lc\",\"echo hi\"]}"}}
{"type": "response_item", "payload": {"type": "function_call_output", "output": "ok!"}}
{"type": "response_item", "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "# AGENTS.md instructions\n\nbody"}]}}
{"type": "response_item", "payload": {"type": "message", "role": "user", "content": [{"type": "input_text", "text": "actual question"}]}}
{"type": "response_item", "payload": {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "answer"}]}}
{"type": "response_item", "payload": {"type": "message", "role": "developer", "content": [{"type": "input_text", "text": "dev note"}]}}
{"type": "event_msg", "payload": {"type": "agent_message", "message": "final answer"}}
{"type": "event_msg", "payload": {"type": "task_complete", "last_agent_message": "final answer 2"}}
{"type": "event_msg", "payload": {"type": "reasoning", "text": "hmm"}}
{"type": "turn.failed", "error": {"message": "boom"}}
{"type": "error", "error": "strerr"}
`

func writeFixture(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ev.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRenderEventsPythonParity(t *testing.T) {
	p := writeFixture(t, streamFixture)
	if got := RenderEvents(p, 80, 100000, 30); got != wantRender {
		t.Fatalf("RenderEvents mismatch\n got: %q\nwant: %q", got, wantRender)
	}
	if got := FinalMessage(p); got != "final answer 2" {
		t.Fatalf("FinalMessage = %q", got)
	}
}

func TestParseItemsDedupe(t *testing.T) {
	p := writeFixture(t, `{"type": "item.completed", "item": {"id": "a", "type": "agent_message", "text": "first"}}
{"type": "item.completed", "item": {"id": "b", "type": "agent_message", "text": "other"}}
not json
{"type": "item.completed", "item": {"id": "a", "type": "agent_message", "text": "last"}}
`)
	items := ParseItems(p)
	if len(items) != 2 {
		t.Fatalf("len=%d items=%v", len(items), items)
	}
	first := items[0]["item"].(map[string]any)
	second := items[1]["item"].(map[string]any)
	if first["id"] != "a" || first["text"] != "last" {
		t.Fatalf("first position not kept or last state not applied: %v", first)
	}
	if second["id"] != "b" || second["text"] != "other" {
		t.Fatalf("second item: %v", second)
	}
	if got := RenderEvents(p, 100, 1000, 10); got != "[ASSISTANT] last\n[ASSISTANT] other" {
		t.Fatalf("dedupe render: %q", got)
	}

	missing := ParseItems(filepath.Join(t.TempDir(), "missing.jsonl"))
	if len(missing) != 1 || missing[0]["type"] != "_read_error" {
		t.Fatalf("missing read: %v", missing)
	}
}

func TestRenderInProgressAndSuffix(t *testing.T) {
	p := writeFixture(t, `{"type":"item.completed","item":{"id":"a","type":"command_execution","command":"sleep 9","status":"in_progress","aggregated_output":"","exit_code":null}}
{"type":"item.completed","item":{"id":"b","type":"command_execution","command":"true","status":"failed","aggregated_output":"","exit_code":0}}
`)
	want := "[ACTION] shell: sleep 9\n" +
		"[OBSERVATION] (no output captured — command still in_progress at end of stream)\n" +
		"[ACTION] shell: true\n" +
		"[OBSERVATION ERROR]"
	if got := RenderEvents(p, 100, 1000, 100); got != want {
		t.Fatalf("in_progress render:\n got: %q\nwant: %q", got, want)
	}
}

func TestRenderEventsTruncationAndEmpty(t *testing.T) {
	p := writeFixture(t, `{"type":"item.completed","item":{"id":"x","type":"agent_message","text":"abcdefghij"}}`+"\n")
	if got := RenderEvents(p, 100, 12, 100); got != "[ASSISTANT] \n…(+10 chars — render truncation)" {
		t.Fatalf("max_chars: %q", got)
	}
	p2 := writeFixture(t, `{"type":"item.completed","item":{"id":"x","type":"agent_message","text":"😀😀😀😀😀😀😀😀"}}`+"\n")
	if got := RenderEvents(p2, 5, 100, 10); got != "[ASSISTANT] 😀😀😀😀😀…(+3 chars — render truncation)" {
		t.Fatalf("unicode clip: %q", got)
	}
	empty := writeFixture(t, "junk\n")
	if got := RenderEvents(empty, 10, 100, 10); got != "(no parseable events in trajectory)" {
		t.Fatalf("empty: %q", got)
	}
}

func TestRenderTurnCompletedFloats(t *testing.T) {
	p := writeFixture(t, `{"type":"turn.completed","usage":{"input_tokens":10.0,"output_tokens":2}}`+"\n")
	want := "[HARNESS] turn completed | tokens in=10.0 cached=None out=2 reasoning=None"
	if got := RenderEvents(p, 100, 1000, 100); got != want {
		t.Fatalf("float/int tokens: %q", got)
	}
}

func TestFinalMessageFromItemsAndPayloads(t *testing.T) {
	p := writeFixture(t, `{"type":"item.completed","item":{"id":"a","type":"agent_message","text":"first"}}
{"type":"item.completed","item":{"id":"b","type":"agent_message","text":"   "}}
{"type":"response_item","payload":{"type":"agent_message","message":"second"}}
{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"third"}}
`)
	if got := FinalMessage(p); got != "third" {
		t.Fatalf("FinalMessage = %q", got)
	}
}

func TestExecArgv(t *testing.T) {
	got := ExecArgv("do it", filepath.Join("/ws", "dir"), "m1", "high")
	want := []string{
		filepath.Join(config.CodexDist(), "codex"),
		"exec",
		"do it",
		"--model",
		"m1",
		"-c",
		`model_reasoning_effort="high"`,
		"--skip-git-repo-check",
		"--dangerously-bypass-approvals-and-sandbox",
		"--dangerously-bypass-hook-trust",
		"--ephemeral",
		"--json",
		"-C",
		filepath.Join("/ws", "dir"),
		"--add-dir",
		filepath.Join("/ws", "dir"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExecArgv:\n got %#v\nwant %#v", got, want)
	}
	got = ExecArgv("p", "w", "m", "low")
	if got[6] != `model_reasoning_effort="low"` {
		t.Fatalf("effort arg: %q", got[6])
	}
}

func TestExecEnv(t *testing.T) {
	base := map[string]string{
		"PATH":            "/usr/bin",
		"OPENAI_BASE_URL": "http://should-be-removed",
		"OPENAI_API_KEY":  "keep",
	}
	env := ExecEnv(base, "/codex/home")
	if _, ok := env["OPENAI_BASE_URL"]; ok {
		t.Fatalf("OPENAI_BASE_URL not removed: %v", env)
	}
	if _, ok := env["OPENAI_API_KEY"]; ok {
		t.Fatalf("OPENAI_API_KEY not scrubbed: %v", env)
	}
	if env["CODEX_HOME"] != "/codex/home" {
		t.Fatalf("CODEX_HOME = %q", env["CODEX_HOME"])
	}
	wantPath := filepath.Join(config.CodexDist(), "codex-path") + string(os.PathListSeparator) + "/usr/bin"
	if env["PATH"] != wantPath {
		t.Fatalf("PATH = %q, want %q", env["PATH"], wantPath)
	}
}

func TestMaterialiseCodexRoot(t *testing.T) {
	treeDir := t.TempDir()
	writeFile(t, filepath.Join(treeDir, "AGENTS.md"), "# Agents\n")
	writeFile(t, filepath.Join(treeDir, ".agents", "skills", "s1", "SKILL.md"), "skill")
	writeFile(t, filepath.Join(treeDir, "scripts", "a.py"), "print(1)")
	writeFile(t, filepath.Join(treeDir, ".codex", "hooks.json"), "{}")
	writeFile(t, filepath.Join(treeDir, "ignored.txt"), "x")

	s := &Substrate{}
	install, err := s.Materialise(treeDir, model.BenchSpec{InstallMode: "codex_root"}, map[string]string{
		"file:not/copied": "x",
		"flavour":         "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(install.StagingDir)
	for _, rel := range []string{"AGENTS.md", ".agents/skills/s1/SKILL.md", "scripts/a.py", ".codex/hooks.json"} {
		if _, err := os.Stat(filepath.Join(install.StagingDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("staged %s missing: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(install.StagingDir, "ignored.txt")); !os.IsNotExist(err) {
		t.Fatalf("ignored.txt should not be staged, err=%v", err)
	}
	if install.Extras["install_mode"] != "codex_root" || install.Extras["flavour"] != "test" {
		t.Fatalf("extras: %v", install.Extras)
	}
	if _, ok := install.Extras["file:not/copied"]; ok {
		t.Fatalf("file: ctx key leaked into extras: %v", install.Extras)
	}
	if install.Fingerprint == "" {
		t.Fatal("empty fingerprint")
	}
}

func TestMaterialiseErrors(t *testing.T) {
	s := &Substrate{}
	_, err := s.Materialise(t.TempDir(), model.BenchSpec{InstallMode: "bogus"}, nil)
	want := "install_mode 'bogus' is not the codex mode; this substrate has exactly one: 'codex_root'"
	if err == nil || err.Error() != want {
		t.Fatalf("bad mode error:\n got %v\nwant %s", err, want)
	}
	empty := t.TempDir()
	_, err = s.Materialise(empty, model.BenchSpec{InstallMode: "codex_root"}, nil)
	want = empty + " is not a codex harness tree (no AGENTS.md)"
	if err == nil || err.Error() != want {
		t.Fatalf("not a tree error:\n got %v\nwant %s", err, want)
	}
}

func TestSurfaceSpec(t *testing.T) {
	if Surface.Name != "codex" || Surface.AlwaysOnMax != 8000 || !Surface.RejectEmptyAlwaysOn || !Surface.CompileSkillScripts {
		t.Fatalf("surface fields: %+v", Surface)
	}
	if !reflect.DeepEqual(Surface.AlwaysOn, []string{"AGENTS.md"}) {
		t.Fatalf("always on: %v", Surface.AlwaysOn)
	}
	if strings.Join(RootEntries, ",") != "AGENTS.md,.agents,scripts,.codex" {
		t.Fatalf("root entries: %v", RootEntries)
	}
}
