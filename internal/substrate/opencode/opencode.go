// Package opencode ports harness2/substrate/opencode.py: the OpenCode agent
// framework as a solver substrate.
//
// Carries the c1..c8 surface (OPENCODE_SURFACE), the three install modes, the
// bun-run CLI contract, and the one opencode event-stream trajectory renderer.
// The install modes are different delivery channels for the always-on text and
// are not interchangeable: changing the one a benchmark uses moves that
// benchmark's baseline.
//
//	workspace_agents_md   JB   AGENTS.md append + .opencode/{skills,agent} + scripts
//	home_dir_jinja        WB   _composed/prompt.j2 + a component map for the container agent
//	workspace_config      LAB  render composition + ENV_DELTA + the opencode.json tool gate
package opencode

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// OutputTokenMax is the output-token ceiling the reference env sets.
const OutputTokenMax = 64000

// Surface is the editable surface of the OpenCode framework.
var Surface = model.SurfaceSpec{
	Name: "opencode",
	AlwaysOn: []string{
		"systemprompt.md",
		"guardrails.md",
		"LongTermMEMORY.md",
		"tool_descriptions/tool_guidance.md",
	},
	AlwaysOnMax:          24000,
	AlwaysOnCapReason:    "every token here competes with the agent's own output budget",
	SkillDir:             "skills",
	SkillNameRule:        "must_match",
	TriggerHint:          "Fix it by adding a trigger line naming `{name}` to systemprompt.md or guardrails.md, e.g. \"When <the situation this skill handles>, load the `{name}` skill.\"",
	AutotriggerFile:      "guardrails.md",
	TriggerLine:          "- When {desc}, load the `{name}` skill.\n",
	SubagentRequiresMode: true,
	PluginDir:            "plugin",
	HooksFile:            "",
	Stubs: [][2]string{
		{
			"scripts/README.md",
			"<!-- c7: deterministic helpers, run as `python3 scripts/<name>.py`. Add one by emitting scripts/<name>.py. -->\n",
		},
		{
			"sub_agents/README.md",
			"<!-- c5: delegated subagents, invoked with the `task` tool in their OWN context. Add one as sub_agents/<name>/AGENT.md with frontmatter `mode: subagent` and `description:`. -->\n",
		},
		{
			"plugin/README.md",
			"<!-- c8: OpenCode plugins. Acts INSIDE the tool loop -- the only lever that can enforce something the model cannot skip. Add one as plugin/<name>.ts. -->\n",
		},
		{
			"skills/README.md",
			"<!-- c6: reusable workflows loaded on demand via the `skill` tool. Add one as skills/<name>/SKILL.md with frontmatter `name:` matching the directory and a `description:`. -->\n",
		},
	},
}

var installModes = []string{"workspace_agents_md", "home_dir_jinja", "workspace_config"}

const jinjaPlaceholder = "{{ instruction }}"

var braceRe = regexp.MustCompile(`\{\{|\{%|\{#`)

// AssertJinjaSafe enforces the Jinja invariant for a composed home_dir_jinja
// template: exactly one `{{ instruction }}` placeholder, at the very end, and
// no other brace pair anywhere.
func AssertJinjaSafe(composed string) error {
	n := strings.Count(composed, jinjaPlaceholder)
	if n != 1 {
		return fmt.Errorf("composed template must contain the '{{ instruction }}' placeholder exactly once (found %d); Harbor renders it with StrictUndefined and substitutes the task instruction there, so a literal placeholder in always-on text would inject the task twice", n)
	}
	without := strings.Replace(composed, jinjaPlaceholder, "", 1)
	if m := braceRe.FindString(without); m != "" {
		return fmt.Errorf("always-on text or a skill/subagent description contains a Jinja brace pair ('%s'); the composed prompt template renders with StrictUndefined, so any braces other than the one '{{ instruction }}' placeholder kill the job pre-trial (and '{#' comments delete text silently). Use a single brace, or words.", m)
	}
	if !strings.HasSuffix(strings.TrimRight(composed, " \t\n\r"), jinjaPlaceholder) {
		return fmt.Errorf("composed template must END with the instruction placeholder (StrictUndefined render contract)")
	}
	return nil
}

var descRe = regexp.MustCompile(`(?m)^description:\s*(.+)$`)

func frontmatterDesc(body string) string {
	if r := []rune(body); len(r) > 600 {
		body = string(r[:600])
	}
	if m := descRe.FindStringSubmatch(body); m != nil {
		return strings.TrimSpace(m[1])
	}
	return "(no description)"
}

func componentIndex(staged, pattern string) string {
	matches, _ := filepath.Glob(filepath.Join(staged, filepath.FromSlash(pattern)))
	sort.Slice(matches, func(i, j int) bool {
		return filepath.Base(filepath.Dir(matches[i])) < filepath.Base(filepath.Dir(matches[j]))
	})
	var lines []string
	for _, p := range matches {
		data, _ := os.ReadFile(p)
		lines = append(lines, fmt.Sprintf("- `%s`: %s", filepath.Base(filepath.Dir(p)), frontmatterDesc(string(data))))
	}
	return strings.Join(lines, "\n")
}

// ComposePrompt builds the Jinja template that carries the always-on harness
// into a WB run.
func ComposePrompt(staged string) string {
	var parts []string
	for _, f := range Surface.AlwaysOn {
		p := filepath.Join(staged, filepath.FromSlash(f))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			data, _ := os.ReadFile(p)
			if t := strings.TrimSpace(string(data)); t != "" {
				parts = append(parts, t)
			}
		}
	}
	if idx := componentIndex(staged, "skills/*/SKILL.md"); idx != "" {
		parts = append(parts, "# AVAILABLE SKILLS\nLoad with the `skill` tool when the situation matches:\n"+idx)
	}
	if idx := componentIndex(staged, "sub_agents/*/AGENT.md"); idx != "" {
		parts = append(parts, "# AVAILABLE SUBAGENTS\nDelegate with the `task` tool when the situation matches:\n"+idx)
	}
	scripts, _ := filepath.Glob(filepath.Join(staged, "scripts", "*.py"))
	if len(scripts) > 0 {
		names := make([]string, 0, len(scripts))
		for _, s := range scripts {
			names = append(names, filepath.Base(s))
		}
		sort.Strings(names)
		parts = append(parts, fmt.Sprintf("# HELPER SCRIPTS\nAvailable at `~/harness_scripts/`: %s\nRun with `python ~/harness_scripts/<name>.py`.", strings.Join(names, ", ")))
	}
	parts = append(parts, jinjaPlaceholder)
	return strings.Join(parts, "\n\n---\n\n")
}

// Launcher is the benchmark-supplied body that runs the rollouts.
type Launcher func(model.RunRequest, model.Install) ([]string, error)

// Substrate is OpenCode behind the one Substrate interface; the launcher body is
// benchmark-supplied.
type Substrate struct {
	Launcher Launcher
}

// Name is the substrate token.
func (s *Substrate) Name() string { return "oc" }

// Surface returns the editable surface of this substrate.
func (s *Substrate) Surface() model.SurfaceSpec { return Surface }

// Materialise stages the editable tree as substrate-native files, per
// spec.install_mode.
func (s *Substrate) Materialise(treeDir string, spec model.BenchSpec, ctx map[string]string) (model.Install, error) {
	mode := spec.InstallMode
	ok := false
	for _, m := range installModes {
		if m == mode {
			ok = true
		}
	}
	if !ok {
		return model.Install{}, fmt.Errorf("install_mode '%s' is not an opencode mode; this substrate supports %s (codex_root belongs to CodexSubstrate)", mode, pyStrTuple(installModes))
	}
	if !tree.IsTree(Surface, treeDir) {
		return model.Install{}, fmt.Errorf("%s is not an opencode harness tree (no always-on file present)", treeDir)
	}
	staged, err := os.MkdirTemp("", "adapt-oc-"+mode+"-")
	if err != nil {
		return model.Install{}, err
	}
	fail := func(err error) (model.Install, error) {
		_ = os.RemoveAll(staged)
		return model.Install{}, err
	}
	if err := copyTree(treeDir, staged); err != nil {
		return fail(err)
	}
	for key, body := range ctx {
		if strings.HasPrefix(key, "file:") {
			rel, err := tree.NormalizeRel(key[len("file:"):])
			if err != nil {
				return fail(err)
			}
			p := filepath.Join(staged, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return fail(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				return fail(err)
			}
		}
	}
	if mode == "home_dir_jinja" {
		composed := ComposePrompt(staged)
		tg := filepath.Join(staged, "tool_descriptions", "tool_guidance.md")
		if st, err := os.Stat(tg); err == nil && !st.IsDir() {
			_ = os.Rename(tg, filepath.Join(staged, "tool_guidance.md"))
			_ = os.RemoveAll(filepath.Join(staged, "tool_descriptions"))
		}
		if err := AssertJinjaSafe(composed); err != nil {
			return fail(err)
		}
		out := filepath.Join(staged, "_composed", "prompt.j2")
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return fail(err)
		}
		if err := os.WriteFile(out, []byte(composed), 0o644); err != nil {
			return fail(err)
		}
	}
	return model.Install{
		StagingDir:  staged,
		Fingerprint: runmark.Fingerprint(treeDir),
		Extras:      map[string]string{"install_mode": mode},
	}, nil
}

// RunArgv is the reference argv; the real launchers build their own.
func RunArgv(prompt, workspace, modelID, title, variant, agent, session string) []string {
	argv := []string{
		config.Bun(),
		"run",
		"--cwd",
		filepath.Join(config.OpencodeDir(), "packages", "opencode"),
		"--conditions=browser",
		"src/index.ts",
		"run",
		prompt,
		"--dir",
		workspace,
		"--model",
		modelID,
		"--title",
		title,
		"--format",
		"json",
	}
	if agent != "" {
		argv = append(argv, "--agent", agent)
	}
	if variant != "" {
		argv = append(argv, "--variant", variant)
	}
	if session != "" {
		argv = append(argv, "--session", session)
	}
	return argv
}

// RunEnv is the reference permission fence and output-token ceiling.
func RunEnv(baseEnv map[string]string, workspace string, outputTokenMax int, extraAllowed []string, modelID string) map[string]string {
	allow := map[string]string{"*": "deny", workspace: "allow", workspace + "/**": "allow"}
	for _, root := range extraAllowed {
		allow[root] = "allow"
		allow[root+"/**"] = "allow"
	}
	if modelID == "" {
		modelID = config.SolverModelOC()
	}
	env := config.ScrubEnv(baseEnv, config.ProviderKeys(modelID)...)
	perm, _ := json.Marshal(map[string]any{"external_directory": allow})
	env["OPENCODE_PERMISSION"] = string(perm)
	env["OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX"] = fmt.Sprintf("%d", outputTokenMax)
	return env
}

// Execute runs rollouts via the benchmark-supplied launcher.
func (s *Substrate) Execute(taskRef string, install model.Install, runIDs []string, timeout int) ([]string, error) {
	if s.Launcher == nil {
		return nil, fmt.Errorf("OpencodeSubstrate was constructed without a launcher body; the benchmark adapter must supply one (it owns runner choice, env wiring and read-back locations)")
	}
	return s.Launcher(model.RunRequest{TaskRef: taskRef, RunIDs: runIDs, Timeout: timeout}, install)
}

// ReadTrajectory renders this substrate's capture format into the shared
// grammar.
func (s *Substrate) ReadTrajectory(streamPath string, obsTrunc, maxChars, argsTrunc int) (string, error) {
	return RenderEvents(streamPath, obsTrunc, maxChars, argsTrunc), nil
}

// Preflight checks the OpenCode checkout and bun exist; starts nothing.
func (s *Substrate) Preflight() error {
	oc := config.OpencodeDir()
	if _, err := os.Stat(filepath.Join(oc, "packages", "opencode", "src", "index.ts")); err != nil {
		pin := config.DependencyPins()["opencode"]
		if len(pin) > 12 {
			pin = pin[:12]
		}
		return fmt.Errorf("OpenCode checkout missing at %s (no packages/opencode/src/index.ts): run harness2 setup <benchmark> to fetch the pinned checkout at %s (v1.14.18).", oc, pin)
	}
	if st, err := os.Stat(config.Bun()); err != nil || st.IsDir() {
		return fmt.Errorf("bun not found at %s: install bun on PATH or at ~/.bun/bin/bun (the upstream OpenCode is run from source through bun).", config.Bun())
	}
	return nil
}

// TruncFmt is the renderer-truncation marker.
const TruncFmt = "…(+%d chars — render truncation)"

// clip mirrors Python's _clip: character (rune) counts, NULs dropped, and a
// non-positive limit leaves the text untouched.
func clip(s string, n int) string {
	s = strings.ReplaceAll(s, "\x00", "")
	r := []rune(s)
	if n <= 0 || len(r) <= n {
		return s
	}
	return string(r[:n]) + fmt.Sprintf(TruncFmt, len(r)-n)
}

var textTags = map[string]string{"text": "ASSISTANT", "reasoning": "THINKING"}

// RenderEvents renders OpenCode's `--format json` JSONL event stream into the
// shared grammar.
func RenderEvents(path string, obsTrunc, maxChars, argsTrunc int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(failed to read trajectory: %v)", err)
	}
	raw := string(data)
	var lines []string
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimSpace(ln)
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var ev map[string]any
		if err := decodeJSON(ln, &ev); err != nil {
			continue
		}
		if errVal, ok := ev["error"]; ok && errVal != nil {
			if em, ok := errVal.(map[string]any); ok {
				msg := ""
				if d, ok := em["data"].(map[string]any); ok {
					msg = str(d["message"])
				}
				if msg == "" {
					msg = str(em["message"])
				}
				if msg == "" {
					b, _ := json.Marshal(em)
					msg = string(b)
					if len(msg) > 300 {
						msg = msg[:300]
					}
				}
				lines = append(lines, "[ERROR] "+clip(msg, 300))
				continue
			}
		}
		part := ev
		if p, ok := ev["part"].(map[string]any); ok {
			part = p
		}
		// Python's part.get("type", ev.get("type")): an explicit key wins even
		// when its value is null or empty.
		ptype := ""
		if v, ok := part["type"]; ok {
			ptype = pyStr(v)
		} else {
			ptype = pyStr(ev["type"])
		}
		if tag, ok := textTags[ptype]; ok {
			txt := ""
			if v, ok := part["text"].(string); ok && v != "" {
				txt = v
			} else if v, ok := part["content"].(string); ok {
				txt = v
			}
			if strings.TrimSpace(txt) != "" {
				lines = append(lines, fmt.Sprintf("[%s] %s", tag, clip(txt, obsTrunc)))
			}
			continue
		}
		switch ptype {
		case "tool", "tool_use", "tool_call", "tool-invocation":
			name := firstNonEmpty(pyStr(part["tool"]), pyStr(ev["tool"]), pyStr(part["name"]))
			if name == "" {
				if ti, ok := part["toolInvocation"].(map[string]any); ok {
					name = pyStr(ti["toolName"])
				}
			}
			if name == "" {
				name = "tool"
			}
			state := part
			if st, ok := part["state"].(map[string]any); ok {
				state = st
			}
			status := pyStr(state["status"])
			tin := firstTruthy(state["input"], part["input"], part["args"])
			tout := firstTruthy(state["output"], state["result"], part["output"])
			args := ""
			if tin != nil {
				args = pyDumps(tin)
			}
			lines = append(lines, fmt.Sprintf("[ACTION] %s(%s)", name, clip(args, argsTrunc)))
			if status == "error" {
				lines = append(lines, "[OBSERVATION ERROR] "+clip(clipValue(state["error"]), obsTrunc))
			} else if tout != nil {
				lines = append(lines, "[OBSERVATION] "+clip(clipValue(tout), obsTrunc))
			}
		}
	}
	rendered := strings.TrimSpace(strings.Join(lines, "\n"))
	if rendered == "" {
		return "(no parseable events in trajectory)"
	}
	if r := []rune(rendered); len(r) > maxChars {
		dropped := len(r) - maxChars
		rendered = string(r[:maxChars]) + "\n" + fmt.Sprintf(TruncFmt, dropped)
	}
	return rendered
}

// decodeJSON decodes one JSON value with numbers preserved as json.Number, so
// 1 stays "1" and 1.0 stays "1.0" the way Python's json.loads distinguishes
// int from float. Trailing non-whitespace is rejected like json.loads.
func decodeJSON(text string, v any) error {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing data")
		}
		return err
	}
	return nil
}

// pyDumps mirrors Python's json.dumps(v, default=str, ensure_ascii=False):
// ", " and ": " separators, no HTML escaping, raw UTF-8. Go's json.Marshal
// emits compact JSON and escapes <, > and &.
func pyDumps(v any) string {
	var b strings.Builder
	writePyJSON(&b, v)
	return b.String()
}

func writePyJSON(b *strings.Builder, v any) {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case string:
		b.WriteString(pyJSONString(t))
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case json.Number:
		b.WriteString(string(t))
	case float64:
		b.WriteString(pyFloat(t))
	case int:
		b.WriteString(strconv.Itoa(t))
	case []any:
		b.WriteByte('[')
		for i, item := range t {
			if i > 0 {
				b.WriteString(", ")
			}
			writePyJSON(b, item)
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(pyJSONString(k))
			b.WriteString(": ")
			writePyJSON(b, t[k])
		}
		b.WriteByte('}')
	default:
		b.WriteString(pyJSONString(fmt.Sprintf("%v", t)))
	}
}

// pyJSONString encodes a string like json.dumps(ensure_ascii=False): only the
// mandatory escapes, raw UTF-8, no <, >, & escaping.
func pyJSONString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// clipValue is Python's _clip(x, n) input conversion: None -> "", everything
// else str(x).
func clipValue(v any) string {
	if v == nil {
		return ""
	}
	return pyStr(v)
}

// pyStr approximates Python's str(v) for JSON-decoded values: True/False for
// booleans, "5.0" for integral floats, Python-repr style for containers.
func pyStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "True"
		}
		return "False"
	case float64:
		return pyFloat(t)
	case json.Number:
		return string(t)
	case map[string]any, []any:
		return pyRepr(t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// pyRepr renders containers the way Python's str()/repr() does: single-quoted
// strings, ", " between items. Map keys are sorted so the output is stable.
func pyRepr(v any) string {
	switch t := v.(type) {
	case string:
		if strings.Contains(t, "'") && !strings.Contains(t, `"`) {
			return `"` + t + `"`
		}
		return "'" + strings.ReplaceAll(t, "'", `\'`) + "'"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case float64:
		return pyStr(t)
	case json.Number:
		return string(t)
	case []any:
		items := make([]string, 0, len(t))
		for _, it := range t {
			items = append(items, pyRepr(it))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		items := make([]string, 0, len(keys))
		for _, k := range keys {
			items = append(items, pyRepr(k)+": "+pyRepr(t[k]))
		}
		return "{" + strings.Join(items, ", ") + "}"
	default:
		return fmt.Sprintf("%v", t)
	}
}

// pyStrTuple renders a string slice like Python's repr of a tuple of strings.
func pyStrTuple(items []string) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = "'" + it + "'"
	}
	if len(parts) == 1 {
		return "(" + parts[0] + ",)"
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// firstTruthy is Python's `a or b or c`: the first truthy value.
func firstTruthy(vals ...any) any {
	for _, v := range vals {
		if pyTruthy(v) {
			return v
		}
	}
	return nil
}

// pyTruthy is Python truthiness for JSON-decoded values.
func pyTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	case int:
		return t != 0
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0
	case []any:
		return len(t) > 0
	case map[string]any:
		return len(t) > 0
	}
	return true
}

// pyFloat formats a float like Python's repr: "5.0", "0.5", "1e+16".
func pyFloat(f float64) string {
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eEnN") {
		s += ".0"
	}
	return s
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	case float64:
		return pyFloat(t)
	case json.Number:
		return string(t)
	case bool:
		return pyStr(t)
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return err
		}
		return os.WriteFile(t, data, 0o644)
	})
}
