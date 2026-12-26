// Package codex ports harness2/substrate/codex.py: codex-cli as a solver
// substrate.
//
// Carries the c1..c8 surface (Surface), the one install mode (codex_root:
// AGENTS.md, .agents, scripts and .codex copied to the workspace root, where
// `codex exec -C <ws>` finds them), the `codex exec` flag contract, and the
// codex thread-item trajectory renderer.
package codex

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// Surface is the editable surface of the codex framework.
var Surface = model.SurfaceSpec{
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
	PluginDir:            "",
	HooksFile:            ".codex/hooks.json",
	HookEvents: []string{
		"PreToolUse", "PostToolUse", "PermissionRequest", "PreCompact", "PostCompact",
		"SessionStart", "SubagentStart", "SubagentStop", "UserPromptSubmit", "Stop",
	},
	CompileSkillScripts: true,
	RejectEmptyAlwaysOn: true,
	Stubs: [][2]string{
		{
			"scripts/README.md",
			"<!-- c7: deterministic helpers, run as `python3 scripts/<name>.py`. Add one by emitting scripts/<name>.py. -->\n",
		},
		{
			"sub_agents/README.md",
			"<!-- c5: delegated codex agent roles, each spawned in its OWN context. Add one as sub_agents/<name>/AGENT.md with frontmatter `description:`; the runner installs it as a [agents.<name>] role. -->\n",
		},
		{
			".codex/README.md",
			"<!-- c8: codex lifecycle hooks -- the only lever that acts INSIDE the tool loop, so the model cannot skip it. Add ONE file, .codex/hooks.json, Claude-Code hook schema: {\"hooks\": {\"PostToolUse\": [{\"matcher\": \"Bash\", \"hooks\": [{\"type\": \"command\", \"command\": \"...\"}]}]}}. A PostToolUse command that prints {\"decision\":\"block\",\"reason\":\"...\"} feeds the reason back to the model. -->\n",
		},
		{
			".agents/skills/README.md",
			"<!-- c6: reusable workflows. Add one as .agents/skills/<name>/SKILL.md with YAML frontmatter: `description:` is REQUIRED (no frontmatter = skill silently dropped); `name:` is optional and must match the directory. Only name+description are advertised to the agent; the body is read on demand. -->\n",
		},
	},
}

// RootEntries are the paths staged for a copy to the workspace root.
var RootEntries = []string{"AGENTS.md", ".agents", "scripts", ".codex"}

// Launcher is the benchmark-supplied body that runs the rollouts.
type Launcher func(model.RunRequest, model.Install) ([]string, error)

// Substrate is codex-cli behind the one Substrate interface.
type Substrate struct {
	Launcher Launcher
}

// Name is the substrate token.
func (s *Substrate) Name() string { return "cx" }

// Surface returns the editable surface of this substrate.
func (s *Substrate) Surface() model.SurfaceSpec { return Surface }

// Materialise stages exactly the codex_root entries for a copy to the workspace
// root; there is no render step, because the CLI injects AGENTS.md itself.
func (s *Substrate) Materialise(treeDir string, spec model.BenchSpec, ctx map[string]string) (model.Install, error) {
	if spec.InstallMode != "codex_root" {
		return model.Install{}, fmt.Errorf("install_mode '%s' is not the codex mode; this substrate has exactly one: 'codex_root'", spec.InstallMode)
	}
	if !tree.IsTree(Surface, treeDir) {
		return model.Install{}, fmt.Errorf("%s is not a codex harness tree (no AGENTS.md)", treeDir)
	}
	staged, err := os.MkdirTemp("", "adapt-cx-root-")
	if err != nil {
		return model.Install{}, err
	}
	for _, entry := range RootEntries {
		src := filepath.Join(treeDir, filepath.FromSlash(entry))
		st, err := os.Stat(src)
		if err != nil {
			continue
		}
		dst := filepath.Join(staged, filepath.FromSlash(entry))
		if st.IsDir() {
			if err := copyTree(src, dst); err != nil {
				_ = os.RemoveAll(staged)
				return model.Install{}, err
			}
		} else {
			data, err := os.ReadFile(src)
			if err != nil {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				_ = os.RemoveAll(staged)
				return model.Install{}, err
			}
			if err := os.WriteFile(dst, data, 0o644); err != nil {
				_ = os.RemoveAll(staged)
				return model.Install{}, err
			}
		}
	}
	extras := map[string]string{"install_mode": "codex_root"}
	for k, v := range ctx {
		if !strings.HasPrefix(k, "file:") {
			extras[k] = v
		}
	}
	return model.Install{
		StagingDir:  staged,
		Fingerprint: runmark.Fingerprint(treeDir),
		Extras:      extras,
	}, nil
}

// ExecArgv is the reference `codex exec` argv; the real launchers build their
// own.
func ExecArgv(prompt, workspace, modelID, reasoningEffort string) []string {
	return []string{
		filepath.Join(config.CodexDist(), "codex"),
		"exec",
		prompt,
		"--model",
		modelID,
		"-c",
		fmt.Sprintf(`model_reasoning_effort="%s"`, reasoningEffort),
		"--skip-git-repo-check",
		"--dangerously-bypass-approvals-and-sandbox",
		"--dangerously-bypass-hook-trust",
		"--ephemeral",
		"--json",
		"-C",
		workspace,
		"--add-dir",
		workspace,
	}
}

// ExecEnv is the reference `codex exec` environment; the real launchers build
// their own.
func ExecEnv(baseEnv map[string]string, codexHome string) map[string]string {
	env := config.ScrubEnv(baseEnv)
	deleteEnvKey(env, "OPENAI_BASE_URL")
	curPath := envValue(env, "PATH")
	deleteEnvKey(env, "PATH")
	env["CODEX_HOME"] = codexHome
	env["PATH"] = filepath.Join(config.CodexDist(), "codex-path") + string(os.PathListSeparator) + curPath
	return env
}

// envValue reads a key from an environment map the way Python's os.environ
// does: case-insensitively on Windows (where the ambient key is "Path", not
// "PATH").
func envValue(env map[string]string, key string) string {
	if v, ok := env[key]; ok {
		return v
	}
	if runtime.GOOS == "windows" {
		for k, v := range env {
			if strings.EqualFold(k, key) {
				return v
			}
		}
	}
	return ""
}

// deleteEnvKey removes a key, case-insensitively on Windows.
func deleteEnvKey(env map[string]string, key string) {
	delete(env, key)
	if runtime.GOOS == "windows" {
		for k := range env {
			if strings.EqualFold(k, key) {
				delete(env, k)
			}
		}
	}
}

// Execute runs rollouts via the benchmark-supplied launcher.
func (s *Substrate) Execute(taskRef string, install model.Install, runIDs []string, timeout int) ([]string, error) {
	if s.Launcher == nil {
		return nil, fmt.Errorf("CodexSubstrate was constructed without a launcher body; the benchmark adapter must supply one (it owns runner choice, CODEX_HOME flavour and read-back locations)")
	}
	return s.Launcher(model.RunRequest{TaskRef: taskRef, RunIDs: runIDs, Timeout: timeout}, install)
}

// ReadTrajectory renders this substrate's capture format into the shared
// grammar.
func (s *Substrate) ReadTrajectory(streamPath string, obsTrunc, maxChars, argsTrunc int) (string, error) {
	return RenderEvents(streamPath, obsTrunc, maxChars, argsTrunc), nil
}

// Preflight checks the CLI and Responses endpoint, including container
// configuration.
func (s *Substrate) Preflight() error {
	if _, err := config.Require("HARNESS2_CODEX_BASE_URL", "Codex Responses endpoint"); err != nil {
		return err
	}
	if _, err := config.Require("HARNESS2_CODEX_API_KEY", "Codex endpoint authentication"); err != nil {
		return err
	}
	raw := config.CodexBaseURL()
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return &config.ConfigError{Message: "HARNESS2_CODEX_BASE_URL must be an HTTP(S) URL"}
	}
	binary := filepath.Join(config.CodexDist(), "codex")
	if st, err := os.Stat(binary); err != nil || st.IsDir() {
		return fmt.Errorf("Codex is not installed; run harness2 setup <bench> --substrate cx")
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(u.Hostname(), port), 5*time.Second)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// TruncFmt is the renderer-truncation marker.
const TruncFmt = "…(+%d chars — render truncation)"

const agentsMDTitle = "# AGENTS.md instructions"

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

func textOf(obj any) string {
	switch t := obj.(type) {
	case nil:
		return ""
	case string:
		return t
	case map[string]any:
		for _, k := range []string{"text", "message", "content", "summary"} {
			v, ok := t[k]
			if !ok {
				continue
			}
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
			if sub := textOf(v); strings.TrimSpace(sub) != "" {
				return sub
			}
		}
		return ""
	case []any:
		var parts []string
		for _, x := range t {
			if s := textOf(x); strings.TrimSpace(s) != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// ParseItems reads the exec --json stream (junk tolerated), in stream order,
// thread-items deduped by .item.id: last state wins, first-appearance position
// kept.
func ParseItems(path string) []map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return []map[string]any{{"type": "_read_error", "message": err.Error()}}
	}
	raw := strings.ReplaceAll(string(data), "\x00", "")
	var events []map[string]any
	byID := map[string]int{}
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimSpace(ln)
		if !(strings.HasPrefix(ln, `{"type":`) || strings.HasPrefix(ln, `{"timestamp":`)) {
			continue
		}
		var ev map[string]any
		if err := decodeJSON(ln, &ev); err != nil {
			continue
		}
		if item, ok := ev["item"].(map[string]any); ok {
			if iid, ok := item["id"]; ok && iid != nil {
				key := fmt.Sprintf("%v", iid)
				if idx, seen := byID[key]; seen {
					events[idx] = ev
					continue
				}
				byID[key] = len(events)
			}
		}
		events = append(events, ev)
	}
	return events
}

func renderItem(item map[string]any, lines *[]string, obsTrunc, argsTrunc int) {
	itype := str(item["type"])
	switch itype {
	case "command_execution":
		cmd := clip(str(item["command"]), argsTrunc)
		*lines = append(*lines, "[ACTION] shell: "+cmd)
		status := str(item["status"])
		exitCode, hasExit := item["exit_code"]
		failed := status == "failed" || (hasExit && exitCode != nil && fmt.Sprintf("%v", exitCode) != "0")
		obs := clip(str(item["aggregated_output"]), obsTrunc)
		suffix := ""
		if hasExit && exitCode != nil && fmt.Sprintf("%v", exitCode) != "0" {
			suffix = fmt.Sprintf(" | exit_code=%v", exitCode)
		}
		if status == "in_progress" && obs == "" {
			obs = "(no output captured — command still in_progress at end of stream)"
		}
		tag := "OBSERVATION"
		if failed {
			tag = "OBSERVATION ERROR"
		}
		*lines = append(*lines, fmt.Sprintf("[%s] %s%s", tag, obs, suffix))
		return
	case "agent_message":
		if txt, ok := item["text"].(string); ok && strings.TrimSpace(txt) != "" {
			*lines = append(*lines, "[ASSISTANT] "+clip(txt, obsTrunc))
		}
		return
	case "reasoning":
		if txt := textOf(item); strings.TrimSpace(txt) != "" {
			*lines = append(*lines, "[REASONING] "+clip(txt, obsTrunc))
		}
		return
	case "todo_list":
		rows, _ := item["items"].([]any)
		if len(rows) > 0 {
			var parts []string
			for _, r := range rows {
				rm, ok := r.(map[string]any)
				if !ok {
					continue
				}
				mark := " "
				if pyTruthy(rm["completed"]) {
					mark = "x"
				}
				parts = append(parts, fmt.Sprintf("[%s] %s", mark, clip(str(rm["text"]), 200)))
			}
			*lines = append(*lines, "[ASSISTANT] plan: "+strings.Join(parts, " | "))
		}
		return
	case "error":
		*lines = append(*lines, "[HARNESS] "+clip(str(item["message"]), 1000))
		return
	case "user_message", "message":
		txt := textOf(item)
		if strings.HasPrefix(strings.TrimLeft(txt, " \t\n\r"), agentsMDTitle) {
			*lines = append(*lines, "[HARNESS AGENTS.md] "+clip(txt, obsTrunc))
		} else if strings.TrimSpace(txt) != "" {
			*lines = append(*lines, "[USER] "+clip(txt, obsTrunc))
		}
		return
	}
	if txt := textOf(item); strings.TrimSpace(txt) != "" {
		label := itype
		if label == "" {
			label = "item"
		}
		*lines = append(*lines, fmt.Sprintf("[HARNESS] %s: %s", label, clip(txt, obsTrunc)))
	}
}

func emit(lines *[]string, line string) {
	if len(*lines) == 0 || (*lines)[len(*lines)-1] != line {
		*lines = append(*lines, line)
	}
}

func emitIf(lines *[]string, tag, txt string, trunc int) {
	if strings.TrimSpace(txt) != "" {
		emit(lines, fmt.Sprintf("[%s] %s", tag, clip(txt, trunc)))
	}
}

func emitUser(lines *[]string, txt string, obsTrunc int) {
	if strings.HasPrefix(strings.TrimLeft(txt, " \t\n\r"), agentsMDTitle) {
		emit(lines, "[HARNESS AGENTS.md] "+clip(txt, obsTrunc))
	} else {
		emitIf(lines, "USER", txt, obsTrunc)
	}
}

func renderRolloutPayload(payload map[string]any, lines *[]string, obsTrunc, argsTrunc int) {
	ptype := str(payload["type"])
	switch ptype {
	case "function_call":
		args := payload["arguments"]
		if s, ok := args.(string); ok {
			var parsed any
			if err := decodeJSON(s, &parsed); err == nil {
				args = parsed
			}
		}
		var cmd any = args
		if m, ok := args.(map[string]any); ok {
			cmd = m["cmd"]
		}
		name := str(payload["name"])
		if name == "" {
			name = "shell"
		}
		shown := cmd
		if shown == nil {
			shown = args
		}
		emit(lines, fmt.Sprintf("[ACTION] %s: %s", name, clip(str(shown), argsTrunc)))
	case "function_call_output":
		out := payload["output"]
		emit(lines, "[OBSERVATION] "+clip(firstNonEmptyStr(textOf(out), str(out)), obsTrunc))
	case "message":
		role := str(payload["role"])
		txt := textOf(payload)
		switch role {
		case "user":
			emitUser(lines, txt, obsTrunc)
		case "assistant":
			emitIf(lines, "ASSISTANT", txt, obsTrunc)
		default:
			label := role
			if label == "" {
				label = "message"
			}
			emitIf(lines, "HARNESS "+label, txt, obsTrunc)
		}
	case "user_message":
		emitUser(lines, textOf(payload), obsTrunc)
	case "agent_message":
		emitIf(lines, "ASSISTANT", textOf(payload), obsTrunc)
	case "reasoning":
		emitIf(lines, "REASONING", textOf(payload), obsTrunc)
	}
}

// RenderEvents renders a codex exec/rollout stream into the shared grammar.
func RenderEvents(path string, obsTrunc, maxChars, argsTrunc int) string {
	var lines []string
	for _, ev := range ParseItems(path) {
		et := str(ev["type"])
		if et == "_read_error" {
			return fmt.Sprintf("(failed to read trajectory: %s)", str(ev["message"]))
		}
		if item, ok := ev["item"].(map[string]any); ok {
			renderItem(item, &lines, obsTrunc, argsTrunc)
			continue
		}
		if payload, ok := ev["payload"].(map[string]any); ok {
			renderRolloutPayload(payload, &lines, obsTrunc, argsTrunc)
			continue
		}
		if et == "turn.completed" {
			if usage, ok := ev["usage"].(map[string]any); ok {
				// Python formats None as "None" for absent counters.
				lines = append(lines, fmt.Sprintf("[HARNESS] turn completed | tokens in=%s cached=%s out=%s reasoning=%s",
					pyStr(usage["input_tokens"]), pyStr(usage["cached_input_tokens"]),
					pyStr(usage["output_tokens"]), pyStr(usage["reasoning_output_tokens"])))
			}
			continue
		}
		// Python: et in ("turn.failed", "error") or isinstance(ev.get("error"), (dict, str))
		errVal := ev["error"]
		_, errIsMap := errVal.(map[string]any)
		_, errIsStr := errVal.(string)
		if et == "turn.failed" || et == "error" || errIsMap || errIsStr {
			msg := firstNonEmptyStr(textOf(errVal), textOf(ev))
			if msg == "" {
				msg = pyDumps(ev)
				if r := []rune(msg); len(r) > 300 {
					msg = string(r[:300])
				}
			}
			lines = append(lines, "[ERROR] "+clip(msg, 1000))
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

// FinalMessage is the last non-empty agent_message text: the deliverable
// summary before turn.completed.
func FinalMessage(path string) string {
	last := ""
	for _, ev := range ParseItems(path) {
		if item, ok := ev["item"].(map[string]any); ok {
			if str(item["type"]) == "agent_message" {
				if txt := str(item["text"]); strings.TrimSpace(txt) != "" {
					last = txt
				}
				continue
			}
		}
		if payload, ok := ev["payload"].(map[string]any); ok {
			switch str(payload["type"]) {
			case "agent_message":
				if txt := textOf(payload); strings.TrimSpace(txt) != "" {
					last = txt
				}
			case "task_complete":
				if txt := textOf(payload["last_agent_message"]); strings.TrimSpace(txt) != "" {
					last = txt
				}
			}
		}
	}
	return last
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// str is Python's _clip/str() conversion for JSON-decoded values: None -> "",
// True/False, "5.0" for integral floats, Python repr for containers.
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
		if t {
			return "True"
		}
		return "False"
	case map[string]any, []any:
		return pyRepr(t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

// pyStr is str() with None spelled "None" (for format slots Python fills with
// None when a key is absent).
func pyStr(v any) string {
	if v == nil {
		return "None"
	}
	return str(v)
}

// decodeJSON decodes JSON with numbers preserved as json.Number, so an int
// stays "10" and a float stays "10.0" the way Python's json.loads does.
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

func pyFloat(f float64) string {
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eEnN") {
		s += ".0"
	}
	return s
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

// pyRepr renders containers the way Python's str()/repr() does: single-quoted
// strings, ", " between items. Map keys are sorted so output is stable.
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
		return pyFloat(t)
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

// pyDumps mirrors Python's json.dumps(v, default=str, ensure_ascii=False):
// ", " and ": " separators, raw UTF-8, no HTML escaping.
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
		mode := os.FileMode(0o644)
		if info, err := d.Info(); err == nil {
			mode = info.Mode().Perm()
		}
		return os.WriteFile(t, data, mode)
	})
}
