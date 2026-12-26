package tree

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// opencodeSurface mirrors harness2/substrate/opencode.py:OPENCODE_SURFACE.
func opencodeSurface() model.SurfaceSpec {
	return model.SurfaceSpec{
		Name:                 "opencode",
		AlwaysOn:             []string{"systemprompt.md", "guardrails.md", "LongTermMEMORY.md", "tool_descriptions/tool_guidance.md"},
		AlwaysOnMax:          24000,
		AlwaysOnCapReason:    "every token here competes with the agent's own output budget",
		SkillDir:             "skills",
		SkillNameRule:        "must_match",
		TriggerHint:          "Fix it by adding a trigger line naming `{name}` to systemprompt.md or guardrails.md, e.g. \"When <the situation this skill handles>, load the `{name}` skill.\"",
		AutotriggerFile:      "guardrails.md",
		TriggerLine:          "- When {desc}, load the `{name}` skill.\n",
		SubagentRequiresMode: true,
		PluginDir:            "plugin",
		Stubs: [][2]string{
			{"scripts/README.md", "<!-- c7 -->\n"},
			{"sub_agents/README.md", "<!-- c5 -->\n"},
			{"plugin/README.md", "<!-- c8 -->\n"},
			{"skills/README.md", "<!-- c6 -->\n"},
		},
	}
}

// codexSurface mirrors harness2/substrate/codex.py:CODEX_SURFACE.
func codexSurface() model.SurfaceSpec {
	return model.SurfaceSpec{
		Name:                 "codex",
		AlwaysOn:             []string{"AGENTS.md"},
		AlwaysOnMax:          8000,
		AlwaysOnCapReason:    "AGENTS.md is injected whole into EVERY turn, and codex additionally truncates it silently at 32,768 bytes",
		SkillDir:             ".agents/skills",
		SkillNameRule:        "overrides_dir",
		TriggerHint:          "Fix it by adding a trigger line naming `{name}` to AGENTS.md, e.g. \"When <the situation this skill handles>, read .agents/skills/{name}/SKILL.md and follow it.\"",
		AutotriggerFile:      "AGENTS.md",
		TriggerLine:          "- When {desc}, read .agents/skills/{name}/SKILL.md and follow it.\n",
		SubagentRequiresMode: false,
		HooksFile:            ".codex/hooks.json",
		HookEvents:           []string{"PreToolUse", "PostToolUse", "PermissionRequest", "PreCompact", "PostCompact", "SessionStart", "SubagentStart", "SubagentStop", "UserPromptSubmit", "Stop"},
		CompileSkillScripts:  true,
		RejectEmptyAlwaysOn:  true,
		Stubs: [][2]string{
			{"scripts/README.md", "<!-- c7 -->\n"},
			{"sub_agents/README.md", "<!-- c5 -->\n"},
			{".codex/README.md", "<!-- c8 -->\n"},
			{".agents/skills/README.md", "<!-- c6 -->\n"},
		},
	}
}

// baseTree is a valid opencode tree used by several tests.
func baseTree() model.Tree {
	return model.Tree{
		"systemprompt.md":                    "Use the a skill",
		"guardrails.md":                      "",
		"LongTermMEMORY.md":                  "",
		"tool_descriptions/tool_guidance.md": "",
		"skills/a/SKILL.md":                  "---\nname: a\ndescription: A thing.\n---\n",
		"scripts/ok.py":                      "x = 1\n",
	}
}

func TestNormalizeRel(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"a/b.txt", "a/b.txt", false},
		{"./a/b.txt", "a/b.txt", false},
		{"././a", "a", false},
		{"a/", "a", false},
		{"/a", "", true},
		{"a/../b", "", true},
		{"..", "", true},
		{`a\b`, "a/b", false},
		{"  a/b  ", "a/b", false},
		{"a//b", "a//b", false},
		{"", "", false},
		{".", ".", false},
		{"./", "", false},
		{"a/./b", "a/./b", false},
		{"a/b/../c", "", true},
		{`a\..\b`, "", true},
		{"C:/x", "C:/x", false},
	}
	for _, c := range cases {
		got, err := NormalizeRel(c.in)
		if (err != nil) != c.wantErr {
			t.Errorf("NormalizeRel(%q) err = %v, wantErr %v", c.in, err, c.wantErr)
			continue
		}
		if err == nil && got != c.want {
			t.Errorf("NormalizeRel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	_, err := NormalizeRel("../x")
	if err == nil || err.Error() != "path escapes the harness: '../x'" {
		t.Errorf("escape error = %v", err)
	}
}

func TestIsAllowed(t *testing.T) {
	S, C := opencodeSurface(), codexSurface()
	cases := []struct {
		surface model.SurfaceSpec
		rel     string
		want    bool
	}{
		{S, "systemprompt.md", true},
		{S, "guardrails.md", true},
		{S, "tool_descriptions/tool_guidance.md", true},
		{S, "skills/x/SKILL.md", true},
		{S, "skills/X/SKILL.md", false},
		{S, "skills/x/scripts/a.py", true},
		{S, "skills/x/scripts/a b.py", false},
		{S, "sub_agents/x/AGENT.md", true},
		{S, "scripts/a.py", true},
		{S, "scripts/_a.py", true},
		{S, "scripts/A.py", false},
		{S, "scripts/a-b.py", false},
		{S, "plugin/x.ts", true},
		{S, "plugin/X.ts", false},
		{S, "plugin/x.js", false},
		{S, "other.md", false},
		{S, "skills/x/SKILL.md.bak", false},
		{S, "skills/x/y/SKILL.md", false},
		{S, "skills/x/scripts/sub/a.py", false},
		{S, "./skills/x/SKILL.md", true},
		{S, "skills/x/SKILL.md/", true},
		{S, "../skills/x/SKILL.md", false},
		{S, "skills/x/scripts/.hidden", true},
		{S, "skills/x/scripts/a-b.c_d.py", true},
		{C, "AGENTS.md", true},
		{C, ".codex/hooks.json", true},
		{C, ".agents/skills/x/SKILL.md", true},
		{C, ".agents/skills/x/scripts/a.py", true},
		{C, "plugin/x.ts", false},
		{C, "scripts/a.py", true},
	}
	for _, c := range cases {
		if got := IsAllowed(c.surface, c.rel); got != c.want {
			t.Errorf("IsAllowed(%s, %q) = %v, want %v", c.surface.Name, c.rel, got, c.want)
		}
	}
}

func TestSkillAndSubagentNames(t *testing.T) {
	S := opencodeSurface()
	tree := model.Tree{
		"skills/b/SKILL.md":     "x",
		"skills/a/SKILL.md":     "x",
		"skills/a/scripts/x.py": "x",
		"sub_agents/z/AGENT.md": "x",
		"sub_agents/y/AGENT.md": "x",
		"skills/README.md":      "x",
	}
	if got, want := SkillNames(S, tree), []string{"a", "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("SkillNames = %v, want %v", got, want)
	}
	if got, want := SubagentNames(S, tree), []string{"y", "z"}; !reflect.DeepEqual(got, want) {
		t.Errorf("SubagentNames = %v, want %v", got, want)
	}
	if got := SkillNames(S, model.Tree{}); got == nil || len(got) != 0 {
		t.Errorf("SkillNames(empty) = %#v, want empty non-nil slice", got)
	}
}

func TestAlwaysOnText(t *testing.T) {
	S := opencodeSurface()
	got := AlwaysOnText(S, model.Tree{"systemprompt.md": "S", "guardrails.md": "G"})
	want := "S\n\nG\n\n\n\n"
	if got != want {
		t.Errorf("AlwaysOnText = %q, want %q", got, want)
	}
}

func TestDiffSummary(t *testing.T) {
	S := opencodeSurface()
	before := model.Tree{"systemprompt.md": "a", "scripts/x.py": "1", "other.md": "z"}
	after := model.Tree{"systemprompt.md": "ab", "scripts/x.py": "2", "scripts/y.py": "3", "guardrails.md": "g"}
	got := DiffSummary(S, before, after)
	want := map[string]any{
		"added":                []string{"guardrails.md", "scripts/y.py"},
		"removed":              []string{"other.md"},
		"modified":             []string{"scripts/x.py", "systemprompt.md"},
		"always_on_char_delta": 2,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DiffSummary = %#v, want %#v", got, want)
	}
	empty := DiffSummary(S, model.Tree{}, model.Tree{})
	if !reflect.DeepEqual(empty["added"], []string{}) || !reflect.DeepEqual(empty["removed"], []string{}) || !reflect.DeepEqual(empty["modified"], []string{}) {
		t.Errorf("DiffSummary(empty) lists = %#v", empty)
	}
}

func TestDiversity(t *testing.T) {
	cases := []struct {
		name  string
		trees map[string]model.Tree
		want  map[string]any
	}{
		{"none", map[string]model.Tree{}, map[string]any{"n": 0, "n_distinct": 0, "mean_line_jaccard": 1.0}},
		{"one", map[string]model.Tree{"a": {"x": "1"}}, map[string]any{"n": 1, "n_distinct": 1, "mean_line_jaccard": 1.0}},
		{"same", map[string]model.Tree{"a": {"x": "1\n"}, "b": {"x": "1\n"}}, map[string]any{"n": 2, "n_distinct": 1, "mean_line_jaccard": 1.0}},
		{"blank", map[string]model.Tree{"a": {"x": "  \n\n"}, "b": {"x": "\t\n"}}, map[string]any{"n": 2, "n_distinct": 2, "mean_line_jaccard": 1.0}},
		{"pair", map[string]model.Tree{"a": {"x": "1\n2\n3\n"}, "b": {"x": "1\n2\n4\n"}}, map[string]any{"n": 2, "n_distinct": 2, "mean_line_jaccard": 0.5}},
		{"three", map[string]model.Tree{"a": {"x": "1\n2\n3\n"}, "b": {"x": "1\n2\n4\n"}, "c": {"x": "9\n"}}, map[string]any{"n": 3, "n_distinct": 3, "mean_line_jaccard": 0.1667}},
		{"dupe", map[string]model.Tree{"a": {"x": "1\n2\n3\n"}, "b": {"x": "1\n2\n4\n"}, "c": {"x": "1\n2\n3\n"}}, map[string]any{"n": 3, "n_distinct": 2, "mean_line_jaccard": 0.6667}},
		{"disjoint", map[string]model.Tree{"a": {"x": "1\n"}, "b": {"x": "2\n"}, "c": {"x": "3\n"}}, map[string]any{"n": 3, "n_distinct": 3, "mean_line_jaccard": 0.0}},
		{"chain", map[string]model.Tree{"a": {"x": "1\n2\n"}, "b": {"x": "2\n3\n"}, "c": {"x": "3\n4\n"}, "d": {"x": "4\n5\n"}}, map[string]any{"n": 4, "n_distinct": 4, "mean_line_jaccard": 0.1667}},
		{"near", map[string]model.Tree{"a": {"x": "1\n2\n3\n4\n5\n6\n7\n"}, "b": {"x": "1\n2\n3\n4\n5\n6\n8\n"}, "c": {"x": "1\n2\n3\n4\n5\n6\n9\n"}}, map[string]any{"n": 3, "n_distinct": 3, "mean_line_jaccard": 0.75}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Diversity(c.trees)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("Diversity = %#v, want %#v", got, c.want)
			}
		})
	}
}

func TestPyRound(t *testing.T) {
	// Expected values are Python's round(x, 4) for the same floats.
	cases := []struct {
		in   float64
		want float64
	}{
		{0.00005, 0.0001},
		{0.00015, 0.0001},
		{0.00025, 0.0003},
		{0.00035, 0.0003},
		{0.00045, 0.0004},
		{0.12345, 0.1235},
		{0.12335, 0.1234},
		{2.0 / 3, 0.6667},
		{0.0005, 0.0005},
		{0.0015, 0.0015},
		{0.0025, 0.0025},
		{0.0035, 0.0035},
		{0.0045, 0.0045},
		{0.005, 0.005},
		{0.015, 0.015},
		{0.025, 0.025},
		{0.035, 0.035},
		{0.045, 0.045},
		{0.5, 0.5},
		{1.5, 1.5},
		{2.5, 2.5},
		{0.125, 0.125},
		{0.375, 0.375},
		{1.0 / 3, 0.3333},
		{0.99995, 1.0},
		{0.99985, 0.9999},
		{1234.56785, 1234.5678},
		{1234.56775, 1234.5677},
		{0.0, 0.0},
		{1.0, 1.0},
		{0.99999999999, 1.0},
		{0.000049999, 0.0},
		{0.000050001, 0.0001},
	}
	for _, c := range cases {
		if got := pyRound(c.in, 4); got != c.want {
			t.Errorf("pyRound(%v, 4) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestAutotrigger(t *testing.T) {
	S := opencodeSurface()
	tree := model.Tree{
		"skills/a/SKILL.md":                  "---\nname: a\ndescription: A thing.\n---\n",
		"skills/b/SKILL.md":                  "---\ndescription: B thing\n---\n",
		"skills/c/SKILL.md":                  "no desc here",
		"systemprompt.md":                    "Use a",
		"guardrails.md":                      "existing line\n",
		"LongTermMEMORY.md":                  "",
		"tool_descriptions/tool_guidance.md": "",
	}
	fixed := Autotrigger(S, tree, 0)
	if want := []string{"b", "c"}; !reflect.DeepEqual(fixed, want) {
		t.Errorf("fixed = %v, want %v", fixed, want)
	}
	wantGuard := "existing line\n" +
		"- When B thing, load the `b` skill.\n" +
		"- When the c workflow applies, load the `c` skill.\n"
	if tree["guardrails.md"] != wantGuard {
		t.Errorf("guardrails.md = %q, want %q", tree["guardrails.md"], wantGuard)
	}

	// A cap that cannot fit the line skips the skill.
	tree2 := model.Tree{
		"skills/a/SKILL.md":                  "---\ndescription: A thing.\n---\n",
		"systemprompt.md":                    "x",
		"guardrails.md":                      "",
		"LongTermMEMORY.md":                  "",
		"tool_descriptions/tool_guidance.md": "",
	}
	if fixed := Autotrigger(S, tree2, 5); len(fixed) != 0 {
		t.Errorf("capped fixed = %v, want none", fixed)
	}
	if tree2["guardrails.md"] != "" {
		t.Errorf("capped guardrails.md = %q, want empty", tree2["guardrails.md"])
	}

	// A whitespace-only autotrigger file is replaced, not appended to.
	tree3 := model.Tree{
		"skills/a/SKILL.md":                  "---\ndescription: A thing.\n---\n",
		"systemprompt.md":                    "x",
		"guardrails.md":                      "   \n",
		"LongTermMEMORY.md":                  "",
		"tool_descriptions/tool_guidance.md": "",
	}
	if fixed := Autotrigger(S, tree3, 0); !reflect.DeepEqual(fixed, []string{"a"}) {
		t.Errorf("blank fixed = %v, want [a]", fixed)
	}
	if want := "- When A thing, load the `a` skill.\n"; tree3["guardrails.md"] != want {
		t.Errorf("blank guardrails.md = %q, want %q", tree3["guardrails.md"], want)
	}
}

func TestCheckHooks(t *testing.T) {
	C := codexSurface()
	const good = `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo hi"}]}]}}`
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"valid", good, []string{}},
		{"empty list ok", `{"hooks": {"PreToolUse": []}}`, []string{}},
		{"empty file", "", []string{`.codex/hooks.json is not valid JSON: Expecting value: line 1 column 1 (char 0)`}},
		{"not json", "x", []string{`.codex/hooks.json is not valid JSON: Expecting value: line 1 column 1 (char 0)`}},
		{"no hooks key", "{}", []string{`.codex/hooks.json needs a top-level {"hooks": {"<Event>": [...]}} object`}},
		{"hooks empty", `{"hooks": {}}`, []string{`.codex/hooks.json needs a top-level {"hooks": {"<Event>": [...]}} object`}},
		{"hooks list", `{"hooks": []}`, []string{`.codex/hooks.json needs a top-level {"hooks": {"<Event>": [...]}} object`}},
		{"hooks null", `{"hooks": null}`, []string{`.codex/hooks.json needs a top-level {"hooks": {"<Event>": [...]}} object`}},
		{"top list", `[]`, []string{`.codex/hooks.json needs a top-level {"hooks": {"<Event>": [...]}} object`}},
		{"unknown event", `{"hooks": {"Nope": []}}`, []string{`.codex/hooks.json: unknown event 'Nope'; the framework dispatches PermissionRequest, PostCompact, PostToolUse, PreCompact, PreToolUse, SessionStart, Stop, SubagentStart, SubagentStop, UserPromptSubmit (PascalCase)`}},
		{"not a list", `{"hooks": {"PreToolUse": {}}}`, []string{`.codex/hooks.json: PreToolUse must map to a LIST of matcher entries`}},
		{"entry not object", `{"hooks": {"PreToolUse": [1]}}`, []string{`.codex/hooks.json: PreToolUse[0] needs a ` + "`hooks`" + ` list`}},
		{"entry no hooks", `{"hooks": {"PreToolUse": [{}]}}`, []string{`.codex/hooks.json: PreToolUse[0] needs a ` + "`hooks`" + ` list`}},
		{"wrong type", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "prompt", "command": "x"}]}]}}`, []string{`.codex/hooks.json: PreToolUse[0] hook type must be "command" — async/prompt/agent hooks are skipped as 'not supported yet'`}},
		{"empty command", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": ""}]}]}}`, []string{`.codex/hooks.json: PreToolUse[0] has an empty ` + "`command`"}},
		{"blank command", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "  "}]}]}}`, []string{`.codex/hooks.json: PreToolUse[0] has an empty ` + "`command`"}},
		{"missing command", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command"}]}]}}`, []string{`.codex/hooks.json: PreToolUse[0] has an empty ` + "`command`"}},
		// Python's str(None) is "None", which is not blank, so a null command passes.
		{"null command", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": null}]}]}}`, []string{}},
		{"two hooks one bad", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "x"}, {"type": "command"}]}]}}`, []string{`.codex/hooks.json: PreToolUse[0] has an empty ` + "`command`"}},
		{"trailing comma", `{"hooks": {"PreToolUse": []},}`, []string{`.codex/hooks.json is not valid JSON: Illegal trailing comma before end of object: line 1 column 29 (char 28)`}},
		{"extra data", good + " extra", []string{`.codex/hooks.json is not valid JSON: Extra data: line 1 column 104 (char 103)`}},
		{"unterminated", `{"hooks": {"PreToolUse": []}`, []string{`.codex/hooks.json is not valid JSON: Expecting ',' delimiter: line 1 column 29 (char 28)`}},
		{"bad escape", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "\q"}]}]}}`, []string{`.codex/hooks.json is not valid JSON: Invalid \escape: line 1 column 70 (char 69)`}},
		{"control char", "{\"hooks\": {\"PreToolUse\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"x\ny\"}]}]}}", []string{`.codex/hooks.json is not valid JSON: Invalid control character at: line 1 column 71 (char 70)`}},
		{"bom", "\ufeff{}", []string{`.codex/hooks.json is not valid JSON: Unexpected UTF-8 BOM (decode using utf-8-sig): line 1 column 1 (char 0)`}},
		{"duplicate hooks last wins", `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "x"}]}]}, "hooks": 5}`, []string{`.codex/hooks.json needs a top-level {"hooks": {"<Event>": [...]}} object`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			errs := []string{}
			CheckHooks(C, c.src, &errs)
			if !reflect.DeepEqual(errs, c.want) {
				t.Errorf("CheckHooks(%q)\n got: %q\nwant: %q", c.src, errs, c.want)
			}
		})
	}
}

func TestCheckHooksNoHooksFile(t *testing.T) {
	// A surface without a hooks file reports its problems under "None", as
	// Python's f-string interpolation of hooks_file=None does.
	errs := []string{}
	CheckHooks(opencodeSurface(), `{"hooks": {"PreToolUse": []}}`, &errs)
	want := []string{"None: unknown event 'PreToolUse'; the framework dispatches  (PascalCase)"}
	if !reflect.DeepEqual(errs, want) {
		t.Errorf("CheckHooks = %q, want %q", errs, want)
	}
}

func TestValidateCensus(t *testing.T) {
	S, C := opencodeSurface(), codexSurface()
	got, err := Validate(S, baseTree(), ValidateOptions{AllowSubagents: true})
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	want := map[string]any{
		"always_on_chars": 21,
		"n_files":         6,
		"skills":          1,
		"sub_agents":      0,
		"scripts":         1,
		"plugins":         0,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("census = %#v, want %#v", got, want)
	}

	codexTree := model.Tree{
		"AGENTS.md":                 "a",
		".agents/skills/a/SKILL.md": "---\nname: a\ndescription: d\n---\n",
		".codex/hooks.json":         `{"hooks": {"PreToolUse": []}}`,
	}
	got, err = Validate(C, codexTree, ValidateOptions{AllowSubagents: true})
	if err != nil {
		t.Fatalf("Validate(codex): %v", err)
	}
	want = map[string]any{
		"always_on_chars": 1,
		"n_files":         3,
		"skills":          1,
		"sub_agents":      0,
		"scripts":         0,
		"hooks":           1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("codex census = %#v, want %#v", got, want)
	}
}

func TestValidateErrors(t *testing.T) {
	S, C := opencodeSurface(), codexSurface()
	cases := []struct {
		name    string
		surface model.SurfaceSpec
		tree    model.Tree
		opts    ValidateOptions
		want    string
	}{
		{
			name:    "cap",
			surface: S,
			tree:    model.Tree{"systemprompt.md": strings.Repeat("x", 100)},
			opts:    ValidateOptions{AllowSubagents: true, AlwaysOnMax: 10},
			want:    "always-on content is 106 chars, over the 10 cap; every token here competes with the agent's own output budget",
		},
		{
			name:    "empty always-on",
			surface: C,
			tree:    model.Tree{"AGENTS.md": "   "},
			opts:    ValidateOptions{AllowSubagents: true},
			want:    "AGENTS.md is empty — it is the only always-on file on this framework, so an empty one is a harness that does not exist",
		},
		{
			name:    "skill description missing",
			surface: S,
			tree:    model.Tree{"systemprompt.md": "a", "guardrails.md": "", "LongTermMEMORY.md": "", "tool_descriptions/tool_guidance.md": "", "skills/a/SKILL.md": "---\nname: a\n---\n"},
			opts:    ValidateOptions{AllowSubagents: true},
			want:    "skills/a/SKILL.md needs a `description:` in its frontmatter, or the skill is dropped SILENTLY at load",
		},
		{
			name:    "skill name must_match",
			surface: S,
			tree:    model.Tree{"systemprompt.md": "a", "guardrails.md": "", "LongTermMEMORY.md": "", "tool_descriptions/tool_guidance.md": "", "skills/a/SKILL.md": "---\nname: b\ndescription: d\n---\n"},
			opts:    ValidateOptions{AllowSubagents: true},
			want:    "skills/a/SKILL.md needs frontmatter `name: a` matching its directory (a mismatch is dropped SILENTLY at load)",
		},
		{
			name:    "skill name overrides_dir",
			surface: C,
			tree:    model.Tree{"AGENTS.md": "a", ".agents/skills/a/SKILL.md": "---\nname: b\ndescription: d\n---\n"},
			opts:    ValidateOptions{AllowSubagents: true},
			want:    ".agents/skills/a/SKILL.md frontmatter `name: b` OVERRIDES the directory name at load, so every trigger line naming `a` stops matching; drop the `name:` line or make it `name: a`",
		},
		{
			name:    "subagents gated",
			surface: S,
			tree:    model.Tree{"systemprompt.md": "a", "guardrails.md": "", "LongTermMEMORY.md": "", "tool_descriptions/tool_guidance.md": "", "sub_agents/x/AGENT.md": "---\nmode: subagent\ndescription: X\n---\n"},
			opts:    ValidateOptions{AllowSubagents: false},
			want:    "sub_agents are not available on this deployment: ['x']",
		},
		{
			name:    "subagent mode and description",
			surface: S,
			tree:    model.Tree{"systemprompt.md": "a", "guardrails.md": "", "LongTermMEMORY.md": "", "tool_descriptions/tool_guidance.md": "", "sub_agents/x/AGENT.md": "---\ndescription: X\n---\n"},
			opts:    ValidateOptions{AllowSubagents: true},
			want:    "sub_agents/x/AGENT.md needs frontmatter `mode: subagent`",
		},
		{
			name:    "subagent description missing",
			surface: S,
			tree:    model.Tree{"systemprompt.md": "a", "guardrails.md": "", "LongTermMEMORY.md": "", "tool_descriptions/tool_guidance.md": "", "sub_agents/x/AGENT.md": "---\nmode: subagent\n---\n"},
			opts:    ValidateOptions{AllowSubagents: true},
			want:    "sub_agents/x/AGENT.md needs a `description:`",
		},
		{
			name:    "script refs",
			surface: S,
			tree:    model.Tree{"systemprompt.md": "run python3 scripts/pack.py and python3 scripts/nope.py and python3 skills/a/scripts/missing.py", "skills/a/SKILL.md": "---\nname: a\ndescription: d\n---\n", "guardrails.md": "a", "LongTermMEMORY.md": "", "tool_descriptions/tool_guidance.md": ""},
			opts:    ValidateOptions{AllowSubagents: true},
			want:    "systemprompt.md invokes `scripts/nope.py` but that file is not in the harness | systemprompt.md invokes `skills/a/scripts/missing.py` but that file is not in the harness",
		},
		{
			name:    "script refs reserved override",
			surface: S,
			tree:    model.Tree{"systemprompt.md": "run python3 scripts/nope.py", "guardrails.md": "", "LongTermMEMORY.md": "", "tool_descriptions/tool_guidance.md": ""},
			opts:    ValidateOptions{AllowSubagents: true, ReservedScripts: map[string]bool{"nope.py": true}},
			want:    "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Validate(c.surface, c.tree, c.opts)
			if c.want == "" {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error %q, got nil", c.want)
			}
			if err.Error() != c.want {
				t.Errorf("error\n got: %q\nwant: %q", err.Error(), c.want)
			}
		})
	}
}

func TestValidateCompile(t *testing.T) {
	if pyInterp() == "" {
		t.Skip("no python interpreter on PATH; the compile check is skipped silently")
	}
	bare := model.SurfaceSpec{Name: "bare", AlwaysOnMax: 1000000, SkillDir: "skills"}
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"ok", "x = 1\n", ""},
		{"bad", "def f(:\n  pass\n", "scripts/a.py does not compile: SyntaxError: invalid syntax (line 1)"},
		{"indent", "def f():\npass\n", "scripts/a.py does not compile: IndentationError: expected an indented block after function definition on line 1 (line 2)"},
		{"tab", "def f():\n\tx = 1\n        y = 2\n", "scripts/a.py does not compile: TabError: inconsistent use of tabs and spaces in indentation (line 3)"},
		{"null", "x = 1\x00\n", "scripts/a.py does not compile: SyntaxError: source code string cannot contain null bytes (line None)"},
		{"unicode", "x = 'héllo'\n", ""},
		{"unicode bad", "x = 'héllo'\ndef (:\n", "scripts/a.py does not compile: SyntaxError: invalid syntax (line 2)"},
		{"unterminated", "x = 'abc\n", "scripts/a.py does not compile: SyntaxError: unterminated string literal (detected at line 1) (line 1)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Validate(bare, model.Tree{"scripts/a.py": c.src}, ValidateOptions{AllowSubagents: true})
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestReadTree(t *testing.T) {
	S := opencodeSurface()
	root := t.TempDir()
	files := map[string]string{
		"systemprompt.md":                         "hello\nworld\n",
		"guardrails.md":                           "g",
		"skills/a/SKILL.md":                       "---\nname: a\ndescription: A.\n---\n",
		"skills/a/scripts/tool.py":                "x = 1\n",
		"skills/README.md":                        "stub",
		"scripts/README.md":                       "stub",
		"scripts/run.py":                          "print(1)\n",
		"scripts/__pycache__/run.cpython-312.pyc": "junk",
		"sub_agents/x/AGENT.md":                   "---\nmode: subagent\ndescription: X\n---\n",
		"plugin/p.ts":                             "export default 1",
		"notes.txt":                               "off surface",
		"nested/deep/file.md":                     "deep",
		"skills/Bad Name/SKILL.md":                "bad",
		"skills/a/other.txt":                      "off",
		"tool_descriptions/tool_guidance.md":      "tg",
		"weird.txt":                               "a\r\nb\rc\n",
	}
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var rejected []string
	got, err := ReadTree(S, root, &rejected)
	if err != nil {
		t.Fatalf("ReadTree: %v", err)
	}
	want := model.Tree{
		"guardrails.md":                      "g",
		"plugin/p.ts":                        "export default 1",
		"scripts/run.py":                     "print(1)\n",
		"skills/a/SKILL.md":                  "---\nname: a\ndescription: A.\n---\n",
		"skills/a/scripts/tool.py":           "x = 1\n",
		"sub_agents/x/AGENT.md":              "---\nmode: subagent\ndescription: X\n---\n",
		"systemprompt.md":                    "hello\nworld\n",
		"tool_descriptions/tool_guidance.md": "tg",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadTree\n got: %#v\nwant: %#v", got, want)
	}
	wantRej := []string{"nested/deep/file.md", "notes.txt", "skills/a/other.txt", "skills/Bad Name/SKILL.md", "weird.txt"}
	if !reflect.DeepEqual(rejected, wantRej) {
		t.Errorf("rejected = %#v, want %#v", rejected, wantRej)
	}
	// A nil rejected pointer must not panic.
	if _, err := ReadTree(S, root, nil); err != nil {
		t.Errorf("ReadTree(nil rejected): %v", err)
	}
	// A missing directory is an empty tree, not an error.
	empty, err := ReadTree(S, filepath.Join(root, "nope"), nil)
	if err != nil || len(empty) != 0 {
		t.Errorf("ReadTree(missing) = %v, %v", empty, err)
	}
}

func TestReadTreeUniversalNewlines(t *testing.T) {
	S := opencodeSurface()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "systemprompt.md"), []byte("a\r\nb\rc\r\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadTree(S, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "a\nb\nc\n\n"; got["systemprompt.md"] != want {
		t.Errorf("systemprompt.md = %q, want %q", got["systemprompt.md"], want)
	}
}

func TestPyDecodeText(t *testing.T) {
	cases := []struct {
		in   []byte
		want string
	}{
		{[]byte("x\r\ny\rz\r\r\n"), "x\ny\nz\n\n"},
		{[]byte("a\xffb"), "a\ufffdb"},
		{[]byte{0xe2, 0x82}, "\ufffd"},
		{[]byte{0xe2, 0x82, 'x'}, "\ufffdx"},
		{[]byte{0xed, 0xa0, 0x80}, "\ufffd\ufffd\ufffd"},
		{[]byte{0xf0, 0x9f, 0x92}, "\ufffd"},
		{[]byte{0xc0, 0xaf}, "\ufffd\ufffd"},
		{[]byte{0xf4, 0x90, 0x80, 0x80}, "\ufffd\ufffd\ufffd\ufffd"},
		{[]byte{0xf0, 0x9f, 0x98, 0x80}, "\U0001f600"},
		{[]byte{0xe0, 0x80, 0x80}, "\ufffd\ufffd\ufffd"},
		{[]byte{0xe0, 0xa0, 0x80}, "\u0800"},
		{[]byte{0xed, 0x9f, 0xbf}, "\ud7ff"},
		{[]byte{0xf0, 0x8f, 0x80, 0x80}, "\ufffd\ufffd\ufffd\ufffd"},
		{[]byte{0xf0, 0x90, 0x80, 0x80}, "\U00010000"},
		{[]byte{0xf4, 0x8f, 0xbf, 0xbf}, "\U0010ffff"},
		{[]byte{0xc2, 'A'}, "\ufffdA"},
		{[]byte{0xc2, 0xc2, 0x80}, "\ufffd\u0080"},
	}
	for _, c := range cases {
		if got := pyDecodeText(c.in); got != c.want {
			t.Errorf("pyDecodeText(% x) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPyEncodeText(t *testing.T) {
	if os.PathSeparator != '\\' {
		t.Skip("CRLF translation only applies on Windows")
	}
	cases := []struct{ in, want string }{
		{"a\nb", "a\r\nb"},
		{"a\r\nb", "a\r\r\nb"},
		{"a\rb", "a\rb"},
		{"\n", "\r\n"},
	}
	for _, c := range cases {
		if got := pyEncodeText(c.in); got != c.want {
			t.Errorf("pyEncodeText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPyRepr(t *testing.T) {
	cases := []struct{ in, want string }{
		{"it's", `"it's"`},
		{`a"b`, `'a"b'`},
		{`a'"b`, `'a\'"b'`},
		{"a\nb\tc\\d", `'a\nb\tc\\d'`},
		{"\x00\x1f\u00e9", "'\\x00\\x1f\u00e9'"},
		{"\u00a0", `'\xa0'`},
		{"\U0001f600", "'\U0001f600'"},
		{"\u4e2d", "'\u4e2d'"},
		{"\u0301", "'\u0301'"},
	}
	for _, c := range cases {
		if got := pyRepr(c.in); got != c.want {
			t.Errorf("pyRepr(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestPySplitLinesAndStrip(t *testing.T) {
	got := pySplitLines("a\r\nb\rc\x0bd\x0ce\x1cf\x1dg\x1eh\u0085i\u2028j\u2029k")
	want := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pySplitLines = %q, want %q", got, want)
	}
	if got := pySplitLines("a\n\n"); !reflect.DeepEqual(got, []string{"a", ""}) {
		t.Errorf("pySplitLines(a\\n\\n) = %q", got)
	}
	if got := pySplitLines(""); len(got) != 0 {
		t.Errorf("pySplitLines(empty) = %q", got)
	}
	if got := pyStrip(" \x1c a \x1f "); got != "a" {
		t.Errorf("pyStrip = %q, want a", got)
	}
	if got := pyRstrip("a\x1c"); got != "a" {
		t.Errorf("pyRstrip = %q, want a", got)
	}
}

func TestWriteTree(t *testing.T) {
	S := opencodeSurface()
	dest := filepath.Join(t.TempDir(), "h")
	for rel, body := range map[string]string{"keep.txt": "keep", "systemprompt.md": "old", "skills/old/SKILL.md": "old", "scripts/README.md": "oldstub", "guardrails.md": "oldg"} {
		p := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	newTree := model.Tree{"systemprompt.md": "new\nbody", "skills/new/SKILL.md": "---\nname: new\ndescription: N\n---\n"}
	got, err := WriteTree(S, newTree, dest, true)
	if err != nil {
		t.Fatalf("WriteTree: %v", err)
	}
	if got != dest {
		t.Errorf("WriteTree returned %q, want %q", got, dest)
	}
	// Off-surface file preserved.
	if b, err := os.ReadFile(filepath.Join(dest, "keep.txt")); err != nil || string(b) != "keep" {
		t.Errorf("keep.txt = %q, %v", b, err)
	}
	// Editable files removed and rewritten; stubs recreated.
	if _, err := os.Stat(filepath.Join(dest, "skills", "old", "SKILL.md")); !os.IsNotExist(err) {
		t.Errorf("skills/old/SKILL.md should have been removed")
	}
	eol := "\n"
	if runtime.GOOS == "windows" {
		eol = "\r\n"
	}
	if b, err := os.ReadFile(filepath.Join(dest, "scripts", "README.md")); err != nil || string(b) != "<!-- c7 -->"+eol {
		t.Errorf("scripts/README.md = %q, %v", b, err)
	}
	// Always-on files present, missing ones created empty.
	for _, a := range S.AlwaysOn {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(a))); err != nil {
			t.Errorf("always-on %s missing: %v", a, err)
		}
	}
	// Content written with OS-native newlines, like Python's write_text.
	if b, err := os.ReadFile(filepath.Join(dest, "systemprompt.md")); err != nil || string(b) != "new"+eol+"body" {
		t.Errorf("systemprompt.md = %q, %v", b, err)
	}
	// Round-trip: reading back gives the original tree content.
	back, err := ReadTree(S, dest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if back["systemprompt.md"] != "new\nbody" || back["skills/new/SKILL.md"] != newTree["skills/new/SKILL.md"] {
		t.Errorf("round-trip = %#v", back)
	}
}

func TestWriteTreeNoStubsAndExistingAlwaysOn(t *testing.T) {
	S := opencodeSurface()
	dest := filepath.Join(t.TempDir(), "h2")
	p := filepath.Join(dest, "guardrails.md")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("preexisting"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteTree(S, model.Tree{"systemprompt.md": "x"}, dest, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "scripts", "README.md")); !os.IsNotExist(err) {
		t.Errorf("stub written although stubs=false")
	}
	// guardrails.md is editable, so it is removed first and then recreated empty
	// because it is always-on and not in the tree.
	if b, err := os.ReadFile(p); err != nil || len(b) != 0 {
		t.Errorf("guardrails.md = %q, %v; want empty", b, err)
	}
}

func TestIsTree(t *testing.T) {
	S, C := opencodeSurface(), codexSurface()
	root := t.TempDir()
	if IsTree(S, root) {
		t.Errorf("IsTree(empty dir) = true")
	}
	if IsTree(S, filepath.Join(root, "nope")) {
		t.Errorf("IsTree(missing) = true")
	}
	if err := os.WriteFile(filepath.Join(root, "systemprompt.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsTree(S, root) {
		t.Errorf("IsTree(opencode) = false")
	}
	if IsTree(C, root) {
		t.Errorf("IsTree(codex) = true without AGENTS.md")
	}
	if IsTree(S, filepath.Join(root, "systemprompt.md")) {
		t.Errorf("IsTree(file) = true")
	}
}

func TestPyFormatTrigger(t *testing.T) {
	got := pyFormatTrigger("- When {desc}, load the `{name}` skill.\n", "n", "d")
	want := "- When d, load the `n` skill.\n"
	if got != want {
		t.Errorf("pyFormatTrigger = %q, want %q", got, want)
	}
	got = pyFormatTrigger("{{literal}} {name} {desc} {other}", "n", "d")
	want = "{literal} n d {other}"
	if got != want {
		t.Errorf("pyFormatTrigger = %q, want %q", got, want)
	}
}
