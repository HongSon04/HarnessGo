package tree

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// ValidateOptions are the per-call knobs of Validate.
type ValidateOptions struct {
	// AllowSubagents gates sub-agents. The zero value is false; Python's default
	// is True, so callers that want the Python default must set it.
	AllowSubagents bool
	// AlwaysOnMax overrides the surface cap when > 0; otherwise the surface's
	// AlwaysOnMax is used.
	AlwaysOnMax int
	// ReservedScripts are basenames a script reference may name without shipping
	// the file. When nil, model.ReservedScripts is used; callers union it with
	// any adapter-specific reserved scripts.
	ReservedScripts map[string]bool
}

// The frontmatter and trigger patterns. Python's \s and \S are Unicode-aware,
// so they are spelled out with pySpaceClass / pyNonSpaceClass.
var (
	reDescriptionLine = regexp.MustCompile(`(?m)^description:[` + pySpaceClass + `]*(.+)` + `$`)
	reDescriptionAny  = regexp.MustCompile(`(?m)^description:[` + pySpaceClass + `]*` + pyNonSpaceClass)
	reNameLine        = regexp.MustCompile(`(?m)^name:[` + pySpaceClass + `]*(` + pyNonSpaceClass + `+)[` + pySpaceClass + `]*$`)
	reModeSubagent    = regexp.MustCompile(`(?m)^mode:[` + pySpaceClass + `]*subagent[` + pySpaceClass + `]*$`)
)

// pyNonSpaceClass is Python's \S: any character outside pySpaceClass.
const pyNonSpaceClass = `[^` + pySpaceClass + `]`

// pyPrefix returns the first n code points of s (Python's s[:n]).
func pyPrefix(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

// sortedTreeKeys returns the tree's keys in Python's sorted(Path.rglob()) order
// on Windows (case-folded path parts, compared part by part), so error order
// matches the Python original for trees read from disk.
func sortedTreeKeys(t model.Tree) []string {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool { return pyPathLess(keys[i], keys[j]) })
	return keys
}

// Autotrigger gives every skill a trigger line in the always-on text and returns
// the names repaired. A line that would push the always-on text over the cap is
// skipped instead. alwaysOnMax <= 0 means use the surface's AlwaysOnMax. The
// tree is modified in place.
func Autotrigger(s model.SurfaceSpec, t model.Tree, alwaysOnMax int) []string {
	cap := alwaysOnMax
	if cap <= 0 {
		cap = s.AlwaysOnMax
	}
	body := AlwaysOnText(s, t)
	fixed := []string{}
	for _, name := range SkillNames(s, t) {
		if strings.Contains(body, name) {
			continue
		}
		fm := pyPrefix(t[s.SkillDir+"/"+name+"/SKILL.md"], 600)
		desc := "the " + name + " workflow applies"
		if m := reDescriptionLine.FindStringSubmatch(fm); m != nil {
			desc = strings.TrimRight(pyStrip(m[1]), ".")
		}
		line := pyFormatTrigger(s.TriggerLine, name, desc)
		cur := t[s.AutotriggerFile]
		if pyLen(AlwaysOnText(s, t))+pyLen(line)+2 > cap {
			continue
		}
		if pyStrip(cur) != "" {
			t[s.AutotriggerFile] = pyRstrip(cur) + "\n" + line
		} else {
			t[s.AutotriggerFile] = line
		}
		body = AlwaysOnText(s, t)
		fixed = append(fixed, name)
	}
	return fixed
}

// CheckHooks validates the hooks file against the schema the framework
// dispatches; a malformed one never fires rather than erroring, so the shape is
// enforced where the proposer sees it. Problems are appended to errs.
func CheckHooks(s model.SurfaceSpec, src string, errs *[]string) {
	hf := hooksFileName(s)
	add := func(msg string) { *errs = append(*errs, msg) }
	v, err := pyJSONLoads(src)
	if err != nil {
		add(fmt.Sprintf("%s is not valid JSON: %s", hf, err.Error()))
		return
	}
	var hooks *jobj
	if v.kind == jObject {
		if hv, ok := v.obj.get("hooks"); ok && hv.kind == jObject {
			hooks = hv.obj
		}
	}
	if hooks == nil || len(hooks.keys) == 0 {
		add(fmt.Sprintf(`%s needs a top-level {"hooks": {"<Event>": [...]}} object`, hf))
		return
	}
	events := append([]string(nil), s.HookEvents...)
	sort.Strings(events)
	known := map[string]bool{}
	for _, e := range s.HookEvents {
		known[e] = true
	}
	for _, event := range hooks.keys {
		entries := hooks.vals[event]
		if !known[event] {
			add(fmt.Sprintf("%s: unknown event %s; the framework dispatches %s (PascalCase)",
				hf, pyRepr(event), strings.Join(events, ", ")))
			continue
		}
		if entries.kind != jArray {
			add(fmt.Sprintf("%s: %s must map to a LIST of matcher entries", hf, event))
			continue
		}
		for i, entry := range entries.arr {
			var hs []jval
			ok := false
			if entry.kind == jObject {
				if hv, present := entry.obj.get("hooks"); present && hv.kind == jArray {
					hs = hv.arr
					ok = true
				}
			}
			if !ok {
				add(fmt.Sprintf("%s: %s[%d] needs a `hooks` list", hf, event, i))
				continue
			}
			for _, h := range hs {
				typeOK := false
				if h.kind == jObject {
					if tv, present := h.obj.get("type"); present && tv.kind == jString && tv.str == "command" {
						typeOK = true
					}
				}
				if !typeOK {
					add(fmt.Sprintf(`%s: %s[%d] hook type must be "command" — async/prompt/agent hooks are skipped as 'not supported yet'`, hf, event, i))
					continue
				}
				cv, present := h.obj.get("command")
				if !present {
					// Python's h.get("command", "") defaults a missing key to "".
					cv = jval{kind: jString}
				}
				if pyStrip(pyStr(cv)) == "" {
					add(fmt.Sprintf("%s: %s[%d] has an empty `command`", hf, event, i))
				}
			}
		}
	}
}

// hooksFileName is the name CheckHooks reports problems under. Python's
// hooks_file is None on a surface without hooks, and f-string interpolation
// prints that as "None"; an empty HooksFile stands for None here.
func hooksFileName(s model.SurfaceSpec) string {
	if s.HooksFile == "" {
		return "None"
	}
	return s.HooksFile
}

// pyStr is Python's str() of a decoded JSON value, used only to test whether a
// hook's `command` is blank.
func pyStr(v jval) string {
	switch v.kind {
	case jString:
		return v.str
	case jNull:
		return "None"
	case jBool:
		if v.b {
			return "True"
		}
		return "False"
	case jNumber:
		return fmt.Sprintf("%v", v.num)
	case jArray:
		parts := make([]string, len(v.arr))
		for i, e := range v.arr {
			parts[i] = pyRepr(pyStr(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case jObject:
		parts := make([]string, len(v.obj.keys))
		for i, k := range v.obj.keys {
			parts[i] = pyRepr(k) + ": " + pyRepr(pyStr(v.obj.vals[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return ""
}

// checkSkills appends every skill-frontmatter and untriggered-skill problem and
// returns the skill names.
func checkSkills(s model.SurfaceSpec, t model.Tree, body string, errs *[]string) []string {
	skills := SkillNames(s, t)
	add := func(msg string) { *errs = append(*errs, msg) }
	for _, name := range skills {
		rel := s.SkillDir + "/" + name + "/SKILL.md"
		fm := pyPrefix(t[rel], 600)
		if !reDescriptionAny.MatchString(fm) {
			add(fmt.Sprintf("%s needs a `description:` in its frontmatter, or the skill is dropped SILENTLY at load", rel))
		}
		mName := reNameLine.FindStringSubmatch(fm)
		if s.SkillNameRule == "must_match" {
			if mName == nil || mName[1] != name {
				add(fmt.Sprintf("%s needs frontmatter `name: %s` matching its directory (a mismatch is dropped SILENTLY at load)", rel, name))
			}
		} else if mName != nil && mName[1] != name {
			add(fmt.Sprintf("%s frontmatter `name: %s` OVERRIDES the directory name at load, so every trigger line naming `%s` stops matching; drop the `name:` line or make it `name: %s`", rel, mName[1], name, name))
		}
		if !strings.Contains(body, name) {
			add(fmt.Sprintf("skill '%s' is never named in the always-on text, so the agent will not know to invoke it — an untriggered skill is dead weight. ", name) +
				pyFormatTrigger(s.TriggerHint, name, ""))
		}
	}
	return skills
}

// checkSubagents appends every sub-agent problem and returns the sub-agent names.
func checkSubagents(s model.SurfaceSpec, t model.Tree, allowSubagents bool, errs *[]string) []string {
	subs := SubagentNames(s, t)
	add := func(msg string) { *errs = append(*errs, msg) }
	if len(subs) > 0 && !allowSubagents {
		parts := make([]string, len(subs))
		for i, n := range subs {
			parts[i] = pyRepr(n)
		}
		add(fmt.Sprintf("sub_agents are not available on this deployment: [%s]", strings.Join(parts, ", ")))
	}
	for _, name := range subs {
		rel := "sub_agents/" + name + "/AGENT.md"
		fm := pyPrefix(t[rel], 600)
		if s.SubagentRequiresMode && !reModeSubagent.MatchString(fm) {
			add(fmt.Sprintf("%s needs frontmatter `mode: subagent`", rel))
		}
		if !reDescriptionAny.MatchString(fm) {
			add(fmt.Sprintf("%s needs a `description:`", rel))
		}
	}
	return subs
}

// checkScriptRefs appends a problem for every script a skill or always-on file
// invokes but does not ship.
func checkScriptRefs(s model.SurfaceSpec, t model.Tree, r *res, reserved map[string]bool, errs *[]string) {
	have := map[string]bool{}
	for rel := range t {
		if r.script.MatchString(rel) || r.skillScript.MatchString(rel) {
			have[rel] = true
		}
	}
	alwaysOn := map[string]bool{}
	for _, a := range s.AlwaysOn {
		alwaysOn[a] = true
	}
	for _, rel := range sortedTreeKeys(t) {
		if !r.skill.MatchString(rel) && !alwaysOn[rel] {
			continue
		}
		for _, m := range r.scriptRef.FindAllStringSubmatch(t[rel], -1) {
			ref := m[1]
			base := ref
			if i := strings.LastIndex(ref, "/"); i >= 0 {
				base = ref[i+1:]
			}
			if reserved[base] {
				continue
			}
			if !have[ref] {
				*errs = append(*errs, fmt.Sprintf("%s invokes `%s` but that file is not in the harness", rel, ref))
			}
		}
	}
}

// Validate checks the tree against the surface rules and returns a census of the
// validated tree. Every problem is collected and returned as one error joined
// with " | ", exactly like the Python original. The census keys are
// always_on_chars, n_files, skills, sub_agents and scripts, plus plugins when
// the surface has a plugin dir and hooks when it has a hooks file.
func Validate(s model.SurfaceSpec, t model.Tree, opts ValidateOptions) (map[string]any, error) {
	errs := []string{}
	r := rx(s)
	cap := opts.AlwaysOnMax
	if cap <= 0 {
		cap = s.AlwaysOnMax
	}
	reserved := opts.ReservedScripts
	if reserved == nil {
		reserved = model.ReservedScripts
	}
	body := AlwaysOnText(s, t)

	if pyLen(body) > cap {
		errs = append(errs, fmt.Sprintf("always-on content is %d chars, over the %d cap; %s", pyLen(body), cap, s.AlwaysOnCapReason))
	}
	if s.RejectEmptyAlwaysOn && pyStrip(body) == "" {
		first := ""
		if len(s.AlwaysOn) > 0 {
			first = s.AlwaysOn[0]
		}
		errs = append(errs, fmt.Sprintf("%s is empty — it is the only always-on file on this framework, so an empty one is a harness that does not exist", first))
	}

	skills := checkSkills(s, t, body, &errs)
	subs := checkSubagents(s, t, opts.AllowSubagents, &errs)

	for _, rel := range sortedTreeKeys(t) {
		if r.script.MatchString(rel) || (s.CompileSkillScripts && r.skillScript.MatchString(rel) && strings.HasSuffix(rel, ".py")) {
			if detail := pyCompiles(t[rel]); detail != "" {
				errs = append(errs, fmt.Sprintf("%s does not compile: %s", rel, pyPrefix(detail, 160)))
			}
		}
	}

	if s.HooksFile != "" {
		if src, ok := t[s.HooksFile]; ok {
			CheckHooks(s, src, &errs)
		}
	}

	checkScriptRefs(s, t, r, reserved, &errs)

	if len(errs) > 0 {
		return nil, errors.New(strings.Join(errs, " | "))
	}
	out := map[string]any{
		"always_on_chars": pyLen(body),
		"n_files":         len(t),
		"skills":          len(skills),
		"sub_agents":      len(subs),
		"scripts":         countMatches(t, r.script),
	}
	if s.PluginDir != "" {
		out["plugins"] = countMatches(t, r.plugin)
	}
	if s.HooksFile != "" {
		if _, ok := t[s.HooksFile]; ok {
			out["hooks"] = 1
		} else {
			out["hooks"] = 0
		}
	}
	return out, nil
}

// countMatches counts the tree keys that fully match re.
func countMatches(t model.Tree, re *regexp.Regexp) int {
	n := 0
	for rel := range t {
		if re != nil && re.MatchString(rel) {
			n++
		}
	}
	return n
}
