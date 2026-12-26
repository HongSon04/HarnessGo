package jobbench

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// joinParts is _join: the non-empty stripped parts joined by a blank line.
func joinParts(parts ...string) string {
	var out []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n\n")
}

// withGuidance is _with_guidance: base with guidance appended to DomainGuidance.
func withGuidance(base model.BenchPrompts, guidance ...string) model.BenchPrompts {
	base.DomainGuidance = joinParts(append([]string{base.DomainGuidance}, guidance...)...)
	return base
}

var (
	normNonAlnum = regexp.MustCompile(`[^a-z0-9]+`)
	normUnders   = regexp.MustCompile(`_+`)
)

// norm is _norm: lowercase, non-alphanumerics to "_", runs of "_" collapsed,
// leading and trailing "_" stripped.
func norm(value string) string {
	s := normNonAlnum.ReplaceAllString(strings.ToLower(value), "_")
	s = normUnders.ReplaceAllString(s, "_")
	return strings.Trim(s, "_")
}

// lookup is _lookup: an exact key hit, else the first entry whose normalised
// key matches, else "".
func lookup(table []tableEntry, value string) string {
	for _, e := range table {
		if e.Key == value {
			return e.Text
		}
	}
	key := norm(value)
	for _, e := range table {
		if norm(e.Key) == key {
			return e.Text
		}
	}
	return ""
}

// JobBenchPrompts is jobbench_prompts: the JobBench-wide profile plus SOC-style
// domain and occupation overlays.
func JobBenchPrompts(domain, profession string) model.BenchPrompts {
	return withGuidance(
		JobBenchBase,
		lookup(JobBenchDomains, domain),
		lookup(JobBenchProfessions, profession),
	)
}

var (
	tokenRe   = regexp.MustCompile(`\{\{\s*(\w+)\s*\}\}`)
	commentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// interp is _interp: substitute {{ name }} tokens only; single braces in prose
// stay untouched, and an unknown name becomes "".
func interp(text string, ctx map[string]string) string {
	return tokenRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := tokenRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		return ctx[sub[1]]
	})
}

// stripComments is _strip_comments: drop HTML comment blocks, so a
// comment-only component renders to nothing.
func stripComments(text string) string {
	return strings.TrimSpace(commentRe.ReplaceAllString(text, ""))
}

// readComponent is _read_component: the staged file's text, or "" when it is
// not a regular file.
func readComponent(staged, rel string) string {
	p := filepath.Join(staged, filepath.FromSlash(rel))
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(data)
}

// renderCtx is _render_ctx: the template slots used by the JobBench harness.
// The date is today's UTC date, like datetime.now(timezone.utc).date().isoformat().
func renderCtx(domain string) map[string]string {
	return map[string]string{
		"env_description": "A command-line workspace containing the task folder and an " +
			"output directory; standard CLI + Python tooling is available.",
		"domain_focus":      domain,
		"date":              time.Now().UTC().Format("2006-01-02"),
		"working_directory": "the temp workspace (task_folder/ has inputs; write to output/)",
	}
}

// listScripts is _list_scripts: the non-underscore *.py files under
// staged/scripts, sorted by name.
func listScripts(staged string) []string {
	d := filepath.Join(staged, "scripts")
	st, err := os.Stat(d)
	if err != nil || !st.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(d)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), "_") || !strings.HasSuffix(e.Name(), ".py") {
			continue
		}
		out = append(out, filepath.Join(d, e.Name()))
	}
	sort.Slice(out, func(i, j int) bool { return filepath.Base(out[i]) < filepath.Base(out[j]) })
	return out
}

// docstringRe mirrors Python's docstring search without re.M: it only matches
// a module docstring at the very start of the file (after leading whitespace),
// not a quoted line appearing later in the script.
var docstringRe = regexp.MustCompile(`^\s*(?:"""|''')(.+)`)

// scriptDoc is _script_doc: the first line of the script's module docstring, if
// any, trimmed and capped at 120 characters; "helper script" otherwise.
func scriptDoc(p string) string {
	txt, err := pyReadText(p)
	if err != nil {
		return "helper script"
	}
	m := docstringRe.FindStringSubmatch(txt)
	if m == nil {
		return "helper script"
	}
	s := strings.TrimSpace(m[1])
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}

// ComposeAgentBody is compose_agent_body: c1 prose + c6 guardrails + c4 tool
// guidance + c3 memory + a c7 script note.
func ComposeAgentBody(staged string, ctx map[string]string) string {
	var parts []string
	if sp := stripComments(interp(readComponent(staged, "systemprompt.md"), ctx)); sp != "" {
		parts = append(parts, sp)
	}
	if gr := stripComments(interp(readComponent(staged, "guardrails.md"), ctx)); gr != "" {
		parts = append(parts, "# Operating Guardrails\n\n"+gr)
	}
	if tg := stripComments(interp(readComponent(staged, "tool_descriptions/tool_guidance.md"), ctx)); tg != "" {
		parts = append(parts, tg)
	}
	if mem := stripComments(interp(readComponent(staged, "LongTermMEMORY.md"), ctx)); mem != "" {
		parts = append(parts, "# Long-Term Memory\n\n"+mem)
	}
	if scripts := listScripts(staged); len(scripts) > 0 {
		var lines []string
		for _, s := range scripts {
			lines = append(lines, fmt.Sprintf("- `python scripts/%s` \u2014 %s", filepath.Base(s), scriptDoc(s)))
		}
		parts = append(parts, "# Helper scripts (run via Bash)\n\nDeterministic helpers are available "+
			"in `./scripts`. Prefer them over hand-rolling the same logic:\n\n"+strings.Join(lines, "\n"))
	}
	var kept []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n") + "\n"
}

var modeSubagentRe = regexp.MustCompile(`(?m)^mode:\s*subagent`)

// ensureModeSubagent is _ensure_mode_subagent: make sure a subagent definition
// carries `mode: subagent` frontmatter.
func ensureModeSubagent(text string) string {
	if modeSubagentRe.MatchString(text) {
		return text
	}
	if strings.HasPrefix(strings.TrimLeft(text, " \t\n\r\v\f"), "---") {
		// re.sub(r"^---\n", "---\nmode: subagent\n", text, count=1)
		if strings.HasPrefix(text, "---\n") {
			return "---\nmode: subagent\n" + text[len("---\n"):]
		}
		return text
	}
	return "---\nmode: subagent\ndescription: delegated subagent\n---\n\n" + text
}

// RenderOpencodeTree is render_opencode_tree: materialise the staged tree into
// OpenCode-loadable artifacts under renderDir — AGENTS.md,
// .opencode/skills/<n>/, .opencode/agent/<sub>.md, scripts/, plugin/. Skill
// directories are copied whole, so skills/<n>/scripts/*.py survive.
func RenderOpencodeTree(staged, renderDir string, ctx map[string]string) error {
	if err := os.RemoveAll(renderDir); err != nil {
		return err
	}
	for _, d := range []string{
		filepath.Join(renderDir, ".opencode", "agent"),
		filepath.Join(renderDir, ".opencode", "skills"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}

	if body := ComposeAgentBody(staged, ctx); strings.TrimSpace(body) != "" {
		if err := os.WriteFile(filepath.Join(renderDir, "AGENTS.md"), []byte(body), 0o644); err != nil {
			return err
		}
	}

	if skillsDir := filepath.Join(staged, "skills"); isDir(skillsDir) {
		entries, _ := os.ReadDir(skillsDir)
		var names []string
		for _, e := range entries {
			if e.IsDir() && isFile(filepath.Join(skillsDir, e.Name(), "SKILL.md")) {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			if err := copyTree(filepath.Join(skillsDir, name), filepath.Join(renderDir, ".opencode", "skills", name)); err != nil {
				return err
			}
		}
	}

	if subDir := filepath.Join(staged, "sub_agents"); isDir(subDir) {
		entries, _ := os.ReadDir(subDir)
		var names []string
		for _, e := range entries {
			if e.IsDir() && isFile(filepath.Join(subDir, e.Name(), "AGENT.md")) {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			data, err := os.ReadFile(filepath.Join(subDir, name, "AGENT.md"))
			if err != nil {
				return err
			}
			dst := filepath.Join(renderDir, ".opencode", "agent", name+".md")
			if err := os.WriteFile(dst, []byte(ensureModeSubagent(string(data))), 0o644); err != nil {
				return err
			}
		}
	}

	for _, s := range listScripts(staged) {
		if err := os.MkdirAll(filepath.Join(renderDir, "scripts"), 0o755); err != nil {
			return err
		}
		if err := copyFile(s, filepath.Join(renderDir, "scripts", filepath.Base(s))); err != nil {
			return err
		}
	}

	if pluginDir := filepath.Join(staged, "plugin"); isDir(pluginDir) {
		entries, _ := os.ReadDir(pluginDir)
		var names []string
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), "_") || !strings.HasSuffix(e.Name(), ".ts") {
				continue
			}
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			if err := os.MkdirAll(filepath.Join(renderDir, ".opencode", "plugin"), 0o755); err != nil {
				return err
			}
			if err := copyFile(filepath.Join(pluginDir, name), filepath.Join(renderDir, ".opencode", "plugin", name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// isDir reports whether p is an existing directory.
func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// isFile reports whether p is an existing regular file.
func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// copyFile copies src to dst, creating dst's parent directory.
func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

// copyTree copies the directory src to dst recursively (shutil.copytree).
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(src, p)
		if relErr != nil {
			return relErr
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}
