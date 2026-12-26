// Package tree is the native Go port of harness2/core/tree.py: the c1..c8
// component tree — read, validate, write, diff — parametrised by
// model.SurfaceSpec.
//
// Everything that differs between the two agent frameworks is data on the
// SurfaceSpec (paths, caps, frontmatter rules, README seeds) plus the hooks
// schema validator; the shared logic exists once. The edit contract is
// omitted-is-inherited: a proposal emits only what it changes.
//
// # Deliberate deviations from the Python original
//
//   - Tree keys always use forward slashes on every OS. Python's
//     str(p.relative_to(d)) yields the OS separator, so a Python-on-Windows
//     tree has backslash keys; this port normalises them to "/" (filepath.ToSlash)
//     so fingerprints and diffs are stable across operating systems. They are
//     therefore not byte-identical to a Python-on-Windows run.
//   - File contents are read the way Python's Path.read_text(encoding="utf-8",
//     errors="replace") reads them: "\r\n" and lone "\r" become "\n", and every
//     byte that is not part of a valid UTF-8 sequence becomes one U+FFFD.
//   - File contents are written the way Python's Path.write_text does on
//     Windows: "\n" becomes "\r\n" (os.linesep). Existing "\r\n" pairs are
//     left alone.
//   - _py_compiles has no in-process Python compiler in Go. When a "python"
//     interpreter is found on PATH the source is syntax-checked by running it
//     in a child process; when no interpreter is found the check is skipped
//     silently. The error text keeps Python's shape:
//     "<rel> does not compile: <Type>: <msg> (line <n>)".
//   - JSON syntax errors reported by CheckHooks reproduce CPython's
//     json.loads messages and positions ("Expecting value: line 1 column 1
//     (char 0)"), and Python's repr() quoting for names interpolated into
//     messages.
//   - Directory walks visit entries in the order Python's sorted(Path.rglob())
//     produces on Windows (case-folded path parts compared part by part), so
//     the order of collected errors matches the Python original there.
package tree

import (
	"fmt"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// namePat is the component-name pattern shared by skills, sub-agents and plugins.
const namePat = `[a-z0-9][a-z0-9_\-]*`

// pySpaceClass is Python's \s for str patterns: Unicode whitespace plus the
// ASCII separators U+001C..U+001F. Go's RE2 \s is ASCII-only, so the patterns
// that use \s spell the class out.
const pySpaceClass = `\t\n\v\f\r \x1c-\x1f\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`

// pyWordClass is Python's \w for str patterns: Unicode letters and numbers plus
// underscore.
const pyWordClass = `\p{L}\p{N}_`

// resCache caches the compiled regex set per (surface name, skill dir, plugin dir),
// mirroring Python's @lru_cache(maxsize=8) on _res.
var resCache sync.Map

// pyCompileCache memoises the outcome of the Python syntax check per source text.
var pyCompileCache sync.Map

// pyInterp resolves the Python interpreter once; "" means none was found.
var pyInterp = sync.OnceValue(func() string {
	p, err := exec.LookPath("python")
	if err != nil {
		return ""
	}
	return p
})

// res is the compiled regex set for one surface.
type res struct {
	skill       *regexp.Regexp
	skillScript *regexp.Regexp
	subagent    *regexp.Regexp
	script      *regexp.Regexp
	scriptRef   *regexp.Regexp
	plugin      *regexp.Regexp // nil when the surface has no plugin dir
}

// pyEscape escapes a literal for a Python re pattern (re.escape, Python 3.7+):
// the characters special to a regular expression are backslash-escaped.
func pyEscape(s string) string {
	const special = `()[]{}?*+-|^$\.&~# ` + "\t\n\r\v\f"
	var b strings.Builder
	for _, r := range s {
		if r < 0x80 && strings.ContainsRune(special, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// compileRes compiles the per-surface regex set. It panics on a pattern RE2 cannot
// compile, which can only be a programming error in a SurfaceSpec.
func compileRes(surfaceName, skillDir, pluginDir string) *res {
	sd := pyEscape(skillDir)
	must := func(pat string) *regexp.Regexp {
		re, err := regexp.Compile(pat)
		if err != nil {
			panic(fmt.Sprintf("tree: bad pattern %q: %v", pat, err))
		}
		return re
	}
	// Python uses fullmatch() for these, so the patterns are anchored to the
	// whole string with \A...\z (RE2's ^ and $ would also work without (?m),
	// but \A/\z state the intent).
	full := func(pat string) *regexp.Regexp { return must(`\A(?:` + pat + `)\z`) }
	out := &res{
		skill:       full(sd + `/(` + namePat + `)/SKILL\.md`),
		skillScript: full(sd + `/` + namePat + `/scripts/[A-Za-z0-9_.\-]+`),
		subagent:    full(`sub_agents/(` + namePat + `)/AGENT\.md`),
		script:      full(`scripts/[a-z0-9_][a-z0-9_]*\.py`),
		scriptRef:   must(`(?:python3?[` + pySpaceClass + `]+)((?:` + sd + `/[` + pyWordClass + `\-]+/)?scripts/[` + pyWordClass + `.\-]+\.py)`),
	}
	if pluginDir != "" {
		out.plugin = full(pyEscape(pluginDir) + `/(` + namePat + `)\.ts`)
	}
	return out
}

// rx returns the cached regex set for the surface.
func rx(surface model.SurfaceSpec) *res {
	key := surface.Name + "\x00" + surface.SkillDir + "\x00" + surface.PluginDir
	if v, ok := resCache.Load(key); ok {
		return v.(*res)
	}
	v, _ := resCache.LoadOrStore(key, compileRes(surface.Name, surface.SkillDir, surface.PluginDir))
	return v.(*res)
}

// stubPaths is the set of README stub paths declared by the surface.
func stubPaths(surface model.SurfaceSpec) map[string]bool {
	out := make(map[string]bool, len(surface.Stubs))
	for _, st := range surface.Stubs {
		out[st[0]] = true
	}
	return out
}

// NormalizeRel normalises a relative path, rejecting escapes before it is joined
// to a directory. It returns an error for a leading "/" or a ".." component; it
// strips surrounding whitespace, converts "\" to "/", drops leading "./" prefixes
// and trims leading and trailing "/". The result always uses forward slashes.
func NormalizeRel(rel string) (string, error) {
	r := strings.ReplaceAll(pyStrip(rel), `\`, "/")
	if strings.HasPrefix(r, "/") {
		return "", fmt.Errorf("path escapes the harness: %s", pyRepr(rel))
	}
	for _, part := range strings.Split(r, "/") {
		if part == ".." {
			return "", fmt.Errorf("path escapes the harness: %s", pyRepr(rel))
		}
	}
	for strings.HasPrefix(r, "./") {
		r = r[2:]
	}
	return strings.Trim(r, "/"), nil
}

// IsAllowed reports whether this path is on the editable surface. It is a
// predicate: it never raises. A path that escapes the harness is not allowed.
func IsAllowed(s model.SurfaceSpec, rel string) bool {
	n, err := NormalizeRel(rel)
	if err != nil {
		return false
	}
	rel = n
	for _, a := range s.AlwaysOn {
		if rel == a {
			return true
		}
	}
	if s.HooksFile != "" && rel == s.HooksFile {
		return true
	}
	r := rx(s)
	if r.skill.MatchString(rel) || r.skillScript.MatchString(rel) ||
		r.subagent.MatchString(rel) || r.script.MatchString(rel) {
		return true
	}
	return r.plugin != nil && r.plugin.MatchString(rel)
}

// SkillNames returns the sorted unique skill names present in the tree keys.
func SkillNames(surface model.SurfaceSpec, tree model.Tree) []string {
	r := rx(surface)
	seen := map[string]bool{}
	for rel := range tree {
		if m := r.skill.FindStringSubmatch(rel); m != nil {
			seen[m[1]] = true
		}
	}
	return sortedKeys(seen)
}

// SubagentNames returns the sorted unique sub-agent names present in the tree keys.
func SubagentNames(surface model.SurfaceSpec, tree model.Tree) []string {
	r := rx(surface)
	seen := map[string]bool{}
	for rel := range tree {
		if m := r.subagent.FindStringSubmatch(rel); m != nil {
			seen[m[1]] = true
		}
	}
	return sortedKeys(seen)
}

// sortedKeys returns the keys of a set in ascending order.
func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// IsTree reports whether dir is a directory that holds at least one of the
// surface's always-on files.
func IsTree(surface model.SurfaceSpec, dir string) bool {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	for _, a := range surface.AlwaysOn {
		if fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(a))); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// AlwaysOnText joins the surface's always-on files with "\n\n"; a missing file
// contributes the empty string.
func AlwaysOnText(surface model.SurfaceSpec, tree model.Tree) string {
	parts := make([]string, len(surface.AlwaysOn))
	for i, a := range surface.AlwaysOn {
		parts[i] = tree[a]
	}
	return strings.Join(parts, "\n\n")
}

// DiffSummary compares two trees: the sorted added, removed and modified paths,
// and the change in always-on text length.
func DiffSummary(surface model.SurfaceSpec, before, after model.Tree) map[string]any {
	added := []string{}
	removed := []string{}
	modified := []string{}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			added = append(added, rel)
		}
	}
	for rel := range before {
		if _, ok := after[rel]; !ok {
			removed = append(removed, rel)
		}
	}
	for rel, b := range before {
		if a, ok := after[rel]; ok && a != b {
			modified = append(modified, rel)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(modified)
	return map[string]any{
		"added":                added,
		"removed":              removed,
		"modified":             modified,
		"always_on_char_delta": pyLen(AlwaysOnText(surface, after)) - pyLen(AlwaysOnText(surface, before)),
	}
}

// Diversity computes pairwise line-Jaccard over candidate trees, so collapse to
// one body is visible. Lines are "rel:line" for every non-blank line of every
// file. The mean is rounded to 4 decimals (ties to even, like Python's round).
func Diversity(trees map[string]model.Tree) map[string]any {
	names := make([]string, 0, len(trees))
	for n := range trees {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) < 2 {
		return map[string]any{"n": len(names), "n_distinct": len(names), "mean_line_jaccard": 1.0}
	}
	sets := make(map[string]map[string]bool, len(names))
	for _, n := range names {
		set := map[string]bool{}
		for rel, c := range trees[n] {
			for _, ln := range pySplitLines(c) {
				if pyStrip(ln) != "" {
					set[rel+":"+ln] = true
				}
			}
		}
		sets[n] = set
	}
	sum := 0.0
	count := 0
	for i, a := range names {
		for _, b := range names[i+1:] {
			inter, union := 0, 0
			for k := range sets[a] {
				if sets[b][k] {
					inter++
				}
			}
			union = len(sets[a])
			for k := range sets[b] {
				if !sets[a][k] {
					union++
				}
			}
			if union == 0 {
				sum += 1.0
			} else {
				sum += float64(inter) / float64(union)
			}
			count++
		}
	}
	// n_distinct: number of distinct trees, keyed by their sorted (rel, content) pairs.
	distinct := map[string]bool{}
	for _, t := range trees {
		rels := make([]string, 0, len(t))
		for rel := range t {
			rels = append(rels, rel)
		}
		sort.Strings(rels)
		var b strings.Builder
		for _, rel := range rels {
			b.WriteString(strconv.Itoa(len(rel)))
			b.WriteByte(':')
			b.WriteString(rel)
			b.WriteString(strconv.Itoa(len(t[rel])))
			b.WriteByte(':')
			b.WriteString(t[rel])
		}
		distinct[b.String()] = true
	}
	return map[string]any{
		"n":                 len(names),
		"n_distinct":        len(distinct),
		"mean_line_jaccard": pyRound(sum/float64(count), 4),
	}
}

// pyRound rounds x to ndigits decimals like Python's round(float, ndigits): the
// exact binary value of x is rounded half-to-even at the requested digit, then
// converted back to the nearest float64. (Rounding the shortest decimal
// representation would disagree with Python, e.g. round(0.00015, 4) is 0.0001
// in Python because the exact value is just below 0.00015.)
func pyRound(x float64, ndigits int) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) || x == 0 {
		return x
	}
	if ndigits < 0 {
		ndigits = 0
	}
	// Exact rational value of the float, scaled by 10^ndigits.
	r := new(big.Rat).SetFloat64(x)
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(ndigits)), nil)
	r.Mul(r, new(big.Rat).SetInt(scale))
	// Round r to the nearest integer, ties to even.
	num := new(big.Int).Set(r.Num())
	den := r.Denom()
	neg := num.Sign() < 0
	if neg {
		num.Neg(num)
	}
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	// Compare 2*rem with den to decide the rounding direction.
	twice := new(big.Int).Lsh(rem, 1)
	cmp := twice.Cmp(den)
	if cmp > 0 || (cmp == 0 && q.Bit(0) == 1) {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	out := new(big.Rat).SetFrac(q, scale)
	f, _ := out.Float64()
	return f
}

// pyLen is Python's len() for a str: the number of code points.
func pyLen(s string) int {
	return utf8.RuneCountInString(s)
}

// pyStrip is Python's str.strip(): strips code points where str.isspace() is true.
func pyStrip(s string) string {
	return strings.TrimFunc(s, pyIsSpace)
}

// pyRstrip is Python's str.rstrip().
func pyRstrip(s string) string {
	return strings.TrimRightFunc(s, pyIsSpace)
}

// pyIsSpace reports whether r is whitespace for Python's str.isspace(): Unicode
// White_Space plus the ASCII separators U+001C..U+001F.
func pyIsSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x1c, 0x1d, 0x1e, 0x1f, 0x85, 0xa0,
		0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// pySplitLines is Python's str.splitlines(): splits on every line boundary
// (including "\r", "\v", "\f", "\x1c".."\x1e", "\x85", U+2028, U+2029) and
// drops the trailing empty piece after a final boundary.
func pySplitLines(s string) []string {
	out := []string{}
	start := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if isLineBoundary(r) {
			out = append(out, s[start:i])
			i += size
			if r == '\r' && i < len(s) && s[i] == '\n' {
				i++
			}
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// isLineBoundary reports whether r is a line boundary for str.splitlines().
func isLineBoundary(r rune) bool {
	switch r {
	case '\n', '\v', '\f', '\r', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

// pyRepr is Python's repr() of a str: single quotes unless the string contains a
// single quote and no double quote, backslash escapes for control and
// non-printable characters, and \x/\u/\U escapes otherwise.
func pyRepr(s string) string {
	quote := byte('\'')
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == rune(quote):
			b.WriteByte('\\')
			b.WriteByte(quote)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r < 0x7f:
			b.WriteRune(r)
		case pyIsPrintable(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// pyIsPrintable approximates Python's str.isprintable() for non-ASCII code points
// (ASCII is handled by the caller): false for the Other (C*) categories and the
// Zs/Zl/Zp separators, true otherwise.
func pyIsPrintable(r rune) bool {
	switch {
	case r >= 0x80 && r <= 0x9f: // C1 controls
		return false
	case r == 0xa0, r == 0xad, r == 0x1680, r == 0x2028, r == 0x2029, r == 0x202f, r == 0x205f, r == 0x3000:
		return false
	case r >= 0x2000 && r <= 0x200a:
		return false
	case r == 0x0600 || r == 0x061c || r == 0x06dd || r == 0x070f || r == 0x0890 || r == 0x0891 ||
		r == 0x08e2 || r == 0x180e || r == 0xfeff || r == 0xfff9 || r == 0xfffa || r == 0xfffb:
		return false
	case r >= 0xe000 && r <= 0xf8ff: // private use
		return false
	case r >= 0xf0000: // supplementary private use
		return false
	case r >= 0xd800 && r <= 0xdfff: // surrogates
		return false
	}
	return true
}

// pyFormatTrigger is Python's str.format(name=..., desc=...) for the trigger line:
// only the {name} and {desc} fields are substituted; "{{" and "}}" collapse to
// literal braces.
func pyFormatTrigger(tmpl, name, desc string) string {
	var b strings.Builder
	for i := 0; i < len(tmpl); i++ {
		c := tmpl[i]
		if c == '{' {
			if i+1 < len(tmpl) && tmpl[i+1] == '{' {
				b.WriteByte('{')
				i++
				continue
			}
			end := strings.IndexByte(tmpl[i:], '}')
			if end < 0 {
				b.WriteByte(c)
				continue
			}
			field := tmpl[i+1 : i+end]
			switch field {
			case "name":
				b.WriteString(name)
			case "desc":
				b.WriteString(desc)
			default:
				b.WriteString("{" + field + "}")
			}
			i += end
			continue
		}
		if c == '}' {
			if i+1 < len(tmpl) && tmpl[i+1] == '}' {
				i++
			}
			b.WriteByte('}')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
