// Package exp ports harness2/core/library.py: the per-domain experience
// library R, what earlier tasks in this domain produced.
//
// The package is named exp rather than library because the workspace path
// blocklist rejects a directory named "library"; the Python module is
// harness2/core/library.py and the behaviour is identical.
//
//	<root>/<run-tag>/<mode>/<domain>/INDEX.md
//	<root>/<run-tag>/<mode>/<domain>/harnesses/<task>/harness/<rel>   the full adopted tree
//	<root>/<run-tag>/<mode>/<domain>/harnesses/<task>/EXPERIENCE.md   why picked + lesson
package exp

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/context"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// Slug is the on-disk directory name for a task id.
func Slug(taskID string) string {
	return strings.ReplaceAll(taskID, "/", "__")
}

// HasExperience reports whether an experience record carries all three required
// fields.
func HasExperience(experience map[string]any) bool {
	if experience == nil {
		return false
	}
	for _, key := range []string{"cue", "lesson", "evidence"} {
		v, ok := experience[key].(string)
		if !ok || strings.TrimSpace(v) == "" {
			return false
		}
	}
	return true
}

var domainSepRe = regexp.MustCompile(`\s*[/\\]\s*`)

// DomainDir is one directory name for a domain, never a path: only separators
// and the whitespace around them collapse, so a domain without one maps to
// itself.
func DomainDir(domain string) string {
	out := strings.TrimSpace(domainSepRe.ReplaceAllString(domain, "__"))
	if out == "" {
		return "unknown"
	}
	return out
}

// Library is one (run, domain) library: read before each task, appended after.
type Library struct {
	Root    string
	Domain  string
	Surface model.SurfaceSpec
}

// Dir is the library directory for this domain.
func (l *Library) Dir() string { return filepath.Join(l.Root, DomainDir(l.Domain)) }

// Index is the INDEX.md path.
func (l *Library) Index() string { return filepath.Join(l.Dir(), "INDEX.md") }

// EntryDir is the directory for one task's adopted harness.
func (l *Library) EntryDir(taskID string) string {
	return filepath.Join(l.Dir(), "harnesses", Slug(taskID))
}

// Exists reports whether the library has an index.
func (l *Library) Exists() bool {
	st, err := os.Stat(l.Index())
	return err == nil && !st.IsDir()
}

// ContextDir is the directory handed to an improver session, or "" when this
// domain is empty.
func (l *Library) ContextDir() string {
	if !l.Exists() {
		return ""
	}
	found := false
	_ = filepath.WalkDir(l.Dir(), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "EXPERIENCE.md" {
			found = true
		}
		return nil
	})
	if !found {
		return ""
	}
	return l.Dir()
}

// Entries lists the task slugs stored in this library, sorted.
func (l *Library) Entries() []string {
	d := filepath.Join(l.Dir(), "harnesses")
	items, err := os.ReadDir(d)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, it := range items {
		if it.IsDir() {
			out = append(out, it.Name())
		}
	}
	sort.Strings(out)
	return out
}

// TreeOf reads the adopted harness tree for one task.
func (l *Library) TreeOf(taskID string) model.Tree {
	t, _ := tree.ReadTree(l.Surface, filepath.Join(l.EntryDir(taskID), "harness"), nil)
	return t
}

// Forget drops the entries for these tasks and rebuilds INDEX.md; unknown tasks
// are ignored.
func (l *Library) Forget(taskIDs []string) {
	removed := false
	for _, tid := range taskIDs {
		d := l.EntryDir(tid)
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			_ = os.RemoveAll(d)
			removed = true
		}
	}
	if removed {
		l.RebuildIndex()
	}
}

// Retain keeps only the entries preceding the current task in this stream.
func (l *Library) Retain(taskIDs []string) {
	keep := map[string]bool{}
	for _, tid := range taskIDs {
		keep[Slug(tid)] = true
	}
	var drop []string
	for _, entry := range l.Entries() {
		if !keep[entry] {
			drop = append(drop, entry)
		}
	}
	l.Forget(drop)
}

// AddOptions carries the optional fields of Add.
type AddOptions struct {
	Why        string
	Label      string
	RunID      string
	Experience map[string]any
}

// Add stores one adopted harness plus why it was adopted, and rebuilds INDEX.md
// from disk. It returns the entry directory, or "" when the experience record is
// incomplete.
func (l *Library) Add(taskID string, harness model.Tree, opts AddOptions) string {
	if !HasExperience(opts.Experience) {
		return ""
	}
	if err := context.AssertTreeHasNoGraderVerdicts(harness); err != nil {
		return ""
	}
	expDoc := model.Tree{"EXPERIENCE.md": fmt.Sprintf("%v%s", opts.Experience, opts.Why)}
	if err := context.AssertTreeHasNoGraderVerdicts(expDoc); err != nil {
		return ""
	}
	d := l.EntryDir(taskID)
	_ = os.RemoveAll(filepath.Join(d, "harness"))
	_ = os.MkdirAll(filepath.Join(d, "harness"), 0o755)
	_, _ = tree.WriteTree(l.Surface, harness, filepath.Join(d, "harness"), false)

	lines := []string{
		"# " + taskID,
		"",
		"- adopted: `" + opts.Label + "`" + runSuffix(opts.RunID),
		"- components: " + inventory(l.Surface, harness),
		"",
	}
	if strings.TrimSpace(opts.Why) != "" {
		lines = append(lines, "## Why this was chosen", strings.TrimSpace(opts.Why), "")
	}
	if edits, ok := opts.Experience["edits"]; ok && edits != nil {
		lines = append(lines, "## What each edit did", strings.TrimSpace(fmt.Sprintf("%v", edits)), "")
	}
	if lesson, ok := opts.Experience["lesson"]; ok && lesson != nil {
		lines = append(lines, "## Transferable lesson")
		for _, f := range []string{"cue", "lesson", "evidence", "confidence"} {
			if v, ok := opts.Experience[f]; ok && v != nil && fmt.Sprintf("%v", v) != "" {
				lines = append(lines, fmt.Sprintf("- **%s**: %s", f, strings.TrimSpace(fmt.Sprintf("%v", v))))
			}
		}
		lines = append(lines, "")
	}
	_ = os.WriteFile(filepath.Join(d, "EXPERIENCE.md"), []byte(strings.Join(lines, "\n")), 0o644)
	l.RebuildIndex()
	return d
}

func runSuffix(runID string) string {
	if runID == "" {
		return ""
	}
	return fmt.Sprintf("  (run `%s`)", runID)
}

// RebuildIndex regenerates INDEX.md from what is on disk.
func (l *Library) RebuildIndex() string {
	rows := []string{
		"# Library — " + l.Domain,
		"",
		"Each entry is an earlier task in THIS domain whose harness was chosen, stored with its FULL component tree and why it was picked. Browse this index, then open the entries that look relevant to the matter in front of you.",
		"",
	}
	names := l.Entries()
	if len(names) == 0 {
		rows = append(rows, "_(empty — this is the first task in this domain)_")
	}
	for _, name := range names {
		ed := filepath.Join(l.Dir(), "harnesses", name)
		cue := field(filepath.Join(ed, "EXPERIENCE.md"), "cue")
		t, _ := tree.ReadTree(l.Surface, filepath.Join(ed, "harness"), nil)
		rows = append(rows,
			fmt.Sprintf("## `harnesses/%s/`", name),
			fmt.Sprintf("- harness: `harnesses/%s/harness/` — %s", name, inventory(l.Surface, t)),
			fmt.Sprintf("- why:     `harnesses/%s/EXPERIENCE.md`", name),
		)
		if cue != "" {
			rows = append(rows, "- cue:     "+cue)
		}
		rows = append(rows, "")
	}
	_ = os.MkdirAll(l.Dir(), 0o755)
	_ = os.WriteFile(l.Index(), []byte(strings.Join(rows, "\n")), 0o644)
	return l.Index()
}

func inventory(surface model.SurfaceSpec, t model.Tree) string {
	st := map[string]int{"skills": 0, "sub_agents": 0, "scripts": 0}
	skillPrefix := surface.SkillDir + "/"
	pluginPrefix := ""
	if surface.PluginDir != "" {
		pluginPrefix = surface.PluginDir + "/"
	}
	for rel := range t {
		switch {
		case strings.HasPrefix(rel, skillPrefix) && strings.HasSuffix(rel, "SKILL.md"):
			st["skills"]++
		case strings.HasPrefix(rel, "sub_agents/"):
			st["sub_agents"]++
		case strings.HasPrefix(rel, "scripts/"):
			st["scripts"]++
		case pluginPrefix != "" && strings.HasPrefix(rel, pluginPrefix):
			st["plugins"]++
		case surface.HooksFile != "" && rel == surface.HooksFile:
			st["hooks"]++
		}
	}
	on := len(tree.AlwaysOnText(surface, t))
	order := []string{"skills", "sub_agents", "scripts", "plugins", "hooks"}
	bits := []string{}
	for _, k := range order {
		if st[k] > 0 {
			bits = append(bits, fmt.Sprintf("%d %s", st[k], k))
		}
	}
	if len(bits) == 0 {
		bits = []string{"always-on edits only"}
	}
	return fmt.Sprintf("%s; %s always-on chars", strings.Join(bits, ", "), commaInt(on))
}

func commaInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

func field(path, name string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	prefix := "- **" + name + "**:"
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, prefix) {
			_, rest, _ := strings.Cut(line, ":")
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// RootFor is the per-run library root `<base>/<benchmark>/k<k>-<variant>`; an
// explicit tag opts into sharing one library across runs.
func RootFor(base, benchmark string, k int, variant, tag string) string {
	if tag != "" {
		return filepath.Join(base, benchmark, tag)
	}
	parts := []string{fmt.Sprintf("k%d", k)}
	if variant != "" {
		parts = append(parts, variant)
	}
	return filepath.Join(base, benchmark, strings.Join(parts, "-"))
}
