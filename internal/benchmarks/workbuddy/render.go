// Package workbuddy ports harness2/benchmarks/workbuddy.py and wb_render.py:
// the WorkBuddy-Bench adapter, one (subset, substrate) cell per Adapter.
//
// Execution is a Harbor batch, not a single run: one label is one rollout-store
// namespace and one batch is one generated job YAML with n_attempts=k.
// Everything a model sees of a deliverable comes through this package's
// renderer.
package workbuddy

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Allowlist is the positive allowlist of four locations, one per subset.
var Allowlist = map[string][]string{
	"office": {"verifier/raw_artifacts/**", "verifier/agent.patch"},
	"web":    {"verifier/agent.workspace.tar.gz"},
	"code":   {"verifier/agent.patch"},
	"sec":    {"artifacts/logs/artifacts/**"},
}

// Forbidden lists the grader-output paths that must never be read.
var Forbidden = []string{
	"verifier/artifact_text/**",
	"verifier/artifact_manifest.json",
	"verifier/evaluator_artifact_manifest.json",
	"verifier/score.json",
	"verifier/reward.json",
	"verifier/reward.txt",
	"verifier/results.xml",
	"verifier/test_output.txt",
	"verifier/eval_result.json",
	"verifier/evidence/**",
	"verifier/judge_evidence/**",
}

// RenderInputError is a path outside the subset's allowlist offered to the
// renderer.
type RenderInputError struct{ Message string }

func (e *RenderInputError) Error() string { return e.Message }

// RenderBackendError is a binary artifact that could not be rendered.
type RenderBackendError struct{ Message string }

func (e *RenderBackendError) Error() string { return e.Message }

// admit returns the trial-relative path, or an error. Every read in this
// package goes through here.
func admit(trial, path, subset string) (string, error) {
	pats := Allowlist[subset]
	if len(pats) == 0 {
		keys := make([]string, 0, len(Allowlist))
		for k := range Allowlist {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return "", &RenderInputError{Message: fmt.Sprintf("no input allowlist for subset %s; known: %s", pyReprStr(subset), pyReprList(keys))}
	}
	trialAbs := resolveAbs(trial)
	pathAbs := resolveAbs(path)
	rel, err := filepath.Rel(trialAbs, pathAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", &RenderInputError{Message: fmt.Sprintf("%s is not inside the trial dir %s", path, trial)}
	}
	rel = filepath.ToSlash(rel)
	for _, pat := range pats {
		if strings.HasSuffix(pat, "/**") {
			head := strings.TrimSuffix(pat, "/**")
			if rel == head || strings.HasPrefix(rel, head+"/") {
				return rel, nil
			}
		} else if rel == pat {
			return rel, nil
		}
	}
	return "", &RenderInputError{Message: fmt.Sprintf("wb_render refuses to open %s for subset %s: the allowlist is %s. Everything else in a WB trial directory is grader output written by the verifier stage of the same trial, and reading it is the leak this module replaces.", pyReprStr(rel), pyReprStr(subset), pyReprList(pats))}
}

func readBytes(trial, path, subset string) ([]byte, error) {
	if _, err := admit(trial, path, subset); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

var provenanceHead = []string{
	"verifier-owned",
	"verifier-extracted",
	"verifier-generated",
	"for the judge",
	"judge rubric",
	"judge modality",
	"deterministic verifier status",
}

const provenanceHeadChars = 4000

var verdictAny = []string{
	"deterministic checks:",
	"pass_rate",
	"passed_count",
	"failed_checks",
	"test_pass_rate",
}

var provenanceNamePrefixes = []string{"judge_evidence"}

// isVerifierAuthored returns a reason string if this admitted file looks
// verifier-authored, else "".
func isVerifierAuthored(name string, text *string, subset string) string {
	if subset == "code" || subset == "web" {
		return ""
	}
	lowName := strings.ToLower(name)
	for _, pre := range provenanceNamePrefixes {
		if strings.HasPrefix(lowName, pre) {
			return fmt.Sprintf("filename begins with %s, the verifier's evidence naming convention", pyReprStr(pre))
		}
	}
	if text == nil {
		return ""
	}
	body := *text
	head := strings.ToLower(firstRunes(body, provenanceHeadChars))
	for _, phrase := range provenanceHead {
		if strings.Contains(head, phrase) {
			return fmt.Sprintf("file head declares verifier provenance (%s)", pyReprStr(phrase))
		}
	}
	low := strings.ToLower(body)
	for _, phrase := range verdictAny {
		if strings.Contains(low, phrase) {
			return fmt.Sprintf("contains a grader verdict marker (%s)", pyReprStr(phrase))
		}
	}
	return ""
}

var textSuffixes = map[string]bool{
	".md": true, ".txt": true, ".json": true, ".csv": true, ".tsv": true,
	".yaml": true, ".yml": true, ".html": true, ".htm": true, ".log": true,
	".py": true, ".js": true, ".sh": true, ".xml": true, ".ini": true, ".toml": true,
}

var imageSuffixes = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".svg": true,
}

func textOf(data []byte) string { return decodeUTF8Replace(data) }

func imageStub(name string, size int) string {
	return fmt.Sprintf("(image, %s bytes -- not inlined)\nImages are named and sized, never rendered into text: a base64 blob or an OCR guess in an evidence file is noise to a reader and invites reasoning about pixels nobody actually looked at.", commaInt(size))
}

func binaryStub(name string, size int) string {
	ext := pySuffixOf(name)
	if ext == "" {
		ext = "no-extension"
	}
	return fmt.Sprintf("(%s file, %s bytes -- binary, not rendered)", ext, commaInt(size))
}

// entry is one rendered artifact: name, byte size, rendered text, and whether
// it was scannable as text.
type entry struct {
	Name    string
	Size    int
	Body    string
	Scanned bool
}

// Render returns filename -> rendered text for one rollout, agent-authored
// bytes only.
func Render(trialDir, subset string) (map[string]string, error) {
	files, _, err := RenderReport(trialDir, subset)
	return files, err
}

// RenderReport is Render plus the quarantine log: withheld files are dropped,
// not stubbed.
func RenderReport(trialDir, subset string) (map[string]string, []string, error) {
	entries, err := entriesOf(trialDir, subset)
	if err != nil {
		return nil, nil, err
	}
	out := map[string]string{}
	var withheld []string
	for _, e := range entries {
		var text *string
		if e.Scanned {
			t := e.Body
			text = &t
		}
		if reason := isVerifierAuthored(filepath.Base(e.Name), text, subset); reason != "" {
			withheld = append(withheld, fmt.Sprintf("%s: %s", e.Name, reason))
			continue
		}
		out[e.Name] = e.Body
	}
	return out, withheld, nil
}

// FlatText is the same rendering as one string, untrimmed.
func FlatText(trialDir, subset string) (string, error) {
	entries, err := entriesOf(trialDir, subset)
	if err != nil {
		return "", err
	}
	var kept []entry
	for _, e := range entries {
		var text *string
		if e.Scanned {
			t := e.Body
			text = &t
		}
		if isVerifierAuthored(filepath.Base(e.Name), text, subset) == "" {
			kept = append(kept, e)
		}
	}
	if len(kept) == 0 {
		return "", nil
	}
	var index []string
	for _, e := range kept {
		index = append(index, fmt.Sprintf("- %s (%s bytes)", e.Name, commaInt(e.Size)))
	}
	parts := []string{"## Files produced\n" + strings.Join(index, "\n")}
	for _, e := range kept {
		parts = append(parts, fmt.Sprintf("## %s\n%s", e.Name, e.Body))
	}
	return strings.Join(parts, "\n\n"), nil
}

// BodyChars is the rendered artifact BODY characters, excluding FlatText's
// index.
func BodyChars(trialDir, subset string) (int, error) {
	entries, err := entriesOf(trialDir, subset)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, e := range entries {
		var text *string
		if e.Scanned {
			t := e.Body
			text = &t
		}
		if isVerifierAuthored(filepath.Base(e.Name), text, subset) == "" {
			total += utf8.RuneCountInString(pyStrip(e.Body))
		}
	}
	return total, nil
}

// RawFile is one quarantine-passing RAW binary artifact.
type RawFile struct {
	Name string
	Path string
}

// RawFiles lists quarantine-passing raw binary artifacts, office and sec only.
func RawFiles(trialDir, subset string) ([]RawFile, error) {
	roots := map[string]string{
		"office": filepath.Join(trialDir, "verifier", "raw_artifacts"),
		"sec":    filepath.Join(trialDir, "artifacts", "logs", "artifacts"),
	}
	root, ok := roots[subset]
	if !ok {
		return []RawFile{}, nil
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return []RawFile{}, nil
	}
	if _, err := admit(trialDir, root, subset); err != nil {
		return nil, err
	}
	entries, err := entriesOf(trialDir, subset)
	if err != nil {
		return nil, err
	}
	withheld := map[string]bool{}
	for _, e := range entries {
		var text *string
		if e.Scanned {
			t := e.Body
			text = &t
		}
		if isVerifierAuthored(filepath.Base(e.Name), text, subset) != "" {
			withheld[e.Name] = true
		}
	}
	var out []RawFile
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		ext := strings.ToLower(pySuffixOf(rel))
		if ext != ".xlsx" && ext != ".pptx" {
			return nil
		}
		if _, err := admit(trialDir, p, subset); err != nil {
			return err
		}
		if withheld[rel] || isVerifierAuthored(filepath.Base(rel), nil, subset) != "" {
			return nil
		}
		out = append(out, RawFile{Name: rel, Path: p})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return pyPathLess(out[i].Name, out[j].Name) })
	return out, nil
}

// Listing is the deliverable NAMES only: the PROPOSER's view.
func Listing(trialDir, subset string) ([]string, error) {
	if subset == "office" || subset == "code" {
		patch := filepath.Join(trialDir, "verifier", "agent.patch")
		if st, err := os.Stat(patch); err != nil || st.IsDir() {
			return []string{}, nil
		}
		data, err := readBytes(trialDir, patch, subset)
		if err != nil {
			return nil, err
		}
		body := textOf(data)
		names := map[string]bool{}
		for _, ln := range strings.Split(body, "\n") {
			ln = strings.TrimRight(ln, "\r")
			if strings.HasPrefix(ln, "diff --git ") && strings.Contains(ln, " b/") {
				_, after, _ := strings.Cut(ln, " b/")
				names[strings.TrimSpace(after)] = true
			}
		}
		out := make([]string, 0, len(names))
		for n := range names {
			out = append(out, n)
		}
		sort.Strings(out)
		return out, nil
	}
	if subset == "web" {
		tb := filepath.Join(trialDir, "verifier", "agent.workspace.tar.gz")
		if st, err := os.Stat(tb); err != nil || st.IsDir() {
			return []string{}, nil
		}
		if _, err := admit(trialDir, tb, subset); err != nil {
			return nil, err
		}
		members, err := tarMembers(tb)
		if err != nil {
			return nil, &RenderBackendError{Message: fmt.Sprintf("web workspace tarball unreadable: %s: %v", tb, err)}
		}
		out := make([]string, 0, len(members))
		for _, m := range members {
			if m.File {
				out = append(out, fmt.Sprintf("%s (%s bytes)", m.Name, commaInt(m.Size)))
			}
		}
		sort.Strings(out)
		return out, nil
	}
	if subset == "sec" {
		root := filepath.Join(trialDir, "artifacts", "logs", "artifacts")
		if st, err := os.Stat(root); err != nil || !st.IsDir() {
			return []string{}, nil
		}
		if _, err := admit(trialDir, root, subset); err != nil {
			return nil, err
		}
		var out []string
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			st, _ := d.Info()
			size := int64(0)
			if st != nil {
				size = st.Size()
			}
			out = append(out, fmt.Sprintf("%s (%s bytes)", filepath.ToSlash(rel), commaInt(int(size))))
			return nil
		})
		sort.Strings(out)
		return out, nil
	}
	return nil, &RenderInputError{Message: fmt.Sprintf("wb_render has no listing for subset %s", pyReprStr(subset))}
}

func entriesOf(trialDir, subset string) ([]entry, error) {
	switch subset {
	case "office":
		return entriesDir(trialDir, subset, filepath.Join(trialDir, "verifier", "raw_artifacts"))
	case "sec":
		return entriesDir(trialDir, subset, filepath.Join(trialDir, "artifacts", "logs", "artifacts"))
	case "web":
		return entriesTar(trialDir, subset, filepath.Join(trialDir, "verifier", "agent.workspace.tar.gz"))
	case "code":
		return entriesPatch(trialDir, subset, filepath.Join(trialDir, "verifier", "agent.patch"))
	}
	return nil, &RenderInputError{Message: fmt.Sprintf("wb_render has no handler for subset %s", pyReprStr(subset))}
}

func entriesDir(trialDir, subset, root string) ([]entry, error) {
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, nil
	}
	if _, err := admit(trialDir, root, subset); err != nil {
		return nil, err
	}
	var plain []entry
	var binaries []entry
	sizes := map[string]int{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		data, err := readBytes(trialDir, p, subset)
		if err != nil {
			return err
		}
		sizes[rel] = len(data)
		suf := strings.ToLower(pySuffixOf(rel))
		switch {
		case imageSuffixes[suf]:
			plain = append(plain, entry{rel, len(data), imageStub(rel, len(data)), false})
		case textSuffixes[suf]:
			plain = append(plain, entry{rel, len(data), textOf(data), true})
		case suf == ".xlsx" || suf == ".pptx":
			binaries = append(binaries, entry{Name: rel, Size: len(data), Body: p})
		default:
			plain = append(plain, entry{rel, len(data), binaryStub(rel, len(data)), false})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(binaries) > 0 {
		rendered, err := renderBinaries(trialDir, subset, binaries)
		if err != nil {
			return nil, err
		}
		for _, b := range binaries {
			plain = append(plain, entry{b.Name, sizes[b.Name], rendered[b.Name], true})
		}
	}
	sort.Slice(plain, func(i, j int) bool { return plain[i].Name < plain[j].Name })
	return plain, nil
}

func entriesTar(trialDir, subset, tb string) ([]entry, error) {
	if st, err := os.Stat(tb); err != nil || st.IsDir() {
		return nil, nil
	}
	if _, err := admit(trialDir, tb, subset); err != nil {
		return nil, err
	}
	members, err := tarMembers(tb)
	if err != nil {
		return nil, &RenderBackendError{Message: fmt.Sprintf("web workspace tarball unreadable: %s: %v", tb, err)}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Name < members[j].Name })
	var out []entry
	extra := map[string]bool{".mjs": true, ".cjs": true, ".ts": true, ".tsx": true, ".jsx": true, ".css": true}
	for _, m := range members {
		if !m.File {
			continue
		}
		suf := strings.ToLower(pySuffixOf(m.Name))
		if imageSuffixes[suf] {
			out = append(out, entry{m.Name, m.Size, imageStub(m.Name, m.Size), false})
			continue
		}
		if !textSuffixes[suf] && !extra[suf] {
			out = append(out, entry{m.Name, m.Size, binaryStub(m.Name, m.Size), false})
			continue
		}
		out = append(out, entry{m.Name, m.Size, textOf(m.Body), true})
	}
	return out, nil
}

func entriesPatch(trialDir, subset, patch string) ([]entry, error) {
	if st, err := os.Stat(patch); err != nil || st.IsDir() {
		return nil, nil
	}
	data, err := readBytes(trialDir, patch, subset)
	if err != nil {
		return nil, err
	}
	body := textOf(data)
	var touched []string
	for _, ln := range strings.Split(body, "\n") {
		ln = strings.TrimRight(ln, "\r")
		if strings.HasPrefix(ln, "diff --git ") && strings.Contains(ln, " b/") {
			_, after, _ := strings.Cut(ln, " b/")
			touched = append(touched, after)
		}
	}
	head := ""
	if len(touched) > 0 {
		var lines []string
		for _, t := range touched {
			lines = append(lines, "- "+t)
		}
		head = "## Files touched\n" + strings.Join(lines, "\n") + "\n\n"
	}
	return []entry{{"agent.patch", len(body), head + "## Diff\n" + body, true}}, nil
}

type tarMember struct {
	Name string
	Size int
	File bool
	Body []byte
}

func tarMembers(path string) ([]tarMember, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var out []tarMember
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if err := validateTarMemberName(hdr.Name); err != nil {
			return nil, err
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		out = append(out, tarMember{Name: hdr.Name, Size: int(hdr.Size), File: true, Body: body})
	}
	return out, nil
}

func validateTarMemberName(name string) error {
	norm := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(norm, "/") {
		return fmt.Errorf("unsafe tar member path %q", name)
	}
	if len(norm) >= 2 && norm[1] == ':' && ((norm[0] >= 'a' && norm[0] <= 'z') || (norm[0] >= 'A' && norm[0] <= 'Z')) {
		return fmt.Errorf("unsafe tar member path %q", name)
	}
	clean := path.Clean(norm)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("unsafe tar member path %q", name)
	}
	return nil
}

// renderBinaries renders every xlsx/pptx in items natively (zip + XML, stdlib
// only), failing loudly rather than degrading a workbook. The Python original
// used openpyxl / python-pptx through a subprocess bridge; this port reads the
// OOXML package directly, so no interpreter is needed.
func renderBinaries(trialDir, subset string, items []entry) (map[string]string, error) {
	out := map[string]string{}
	for _, it := range items {
		path := it.Body
		name := filepath.Base(path)
		ext := strings.ToLower(filepath.Ext(path))
		var text string
		var err error
		switch ext {
		case ".xlsx":
			text, err = xlsxText(path, name)
		case ".pptx":
			text, err = pptxText(path, name)
		default:
			continue
		}
		if err != nil {
			return nil, &RenderBackendError{Message: fmt.Sprintf("wb_render could not render %s: %v. Refusing to degrade a workbook to '(binary, not rendered)': that is indistinguishable from a rollout that produced nothing, and it would silently blank the evidence for the whole office subset.", path, err)}
		}
		out[it.Name] = text
	}
	return out, nil
}

// decodeUTF8Replace decodes bytes the way Python's bytes.decode("utf-8",
// errors="replace") does: invalid UTF-8 becomes one U+FFFD per maximal subpart
// of an ill-formed sequence. No newline translation is applied.
func decodeUTF8Replace(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var b strings.Builder
	b.Grow(len(data))
	for i := 0; i < len(data); {
		c := data[i]
		if c < 0x80 {
			b.WriteByte(c)
			i++
			continue
		}
		var need int
		var lo, hi byte = 0x80, 0xbf
		switch {
		case c >= 0xc2 && c <= 0xdf:
			need = 1
		case c == 0xe0:
			need, lo = 2, 0xa0
		case c >= 0xe1 && c <= 0xec:
			need = 2
		case c == 0xed:
			need, hi = 2, 0x9f
		case c >= 0xee && c <= 0xef:
			need = 2
		case c == 0xf0:
			need, lo = 3, 0x90
		case c >= 0xf1 && c <= 0xf3:
			need = 3
		case c == 0xf4:
			need, hi = 3, 0x8f
		default:
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		j := i + 1
		ok := true
		for k := 0; k < need; k++ {
			if j >= len(data) {
				ok = false
				break
			}
			d := data[j]
			if k == 0 {
				if d < lo || d > hi {
					ok = false
					break
				}
			} else if d < 0x80 || d > 0xbf {
				ok = false
				break
			}
			j++
		}
		if ok {
			b.Write(data[i:j])
		} else {
			b.WriteRune(utf8.RuneError)
		}
		i = j
	}
	return b.String()
}

// decodeTextFile mirrors Python's Path.read_text(encoding="utf-8",
// errors="replace"): replacement decoding plus universal-newline translation.
func decodeTextFile(data []byte) string {
	s := decodeUTF8Replace(data)
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// pySuffixOf mirrors Python's PurePath(name).suffix for a single path name:
// leading dots are stripped before looking for the last dot.
func pySuffixOf(name string) string {
	base := filepath.Base(name)
	trimmed := strings.TrimLeft(base, ".")
	if i := strings.LastIndexByte(trimmed, '.'); i != -1 {
		return trimmed[i:]
	}
	return ""
}

// firstRunes returns the first n characters (runes) of s.
func firstRunes(s string, n int) string {
	if n < 0 {
		return ""
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

// pyStrip mirrors Python's str.strip(): it removes Unicode whitespace,
// including the information separators U+001C..U+001F that Python treats as
// whitespace.
func pyStrip(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f)
	})
}

// pyPathLess compares relative slash-separated paths the way Python's
// sorted(Path) does: component-wise, case-insensitively on Windows.
func pyPathLess(a, b string) bool {
	ap := strings.Split(a, "/")
	bp := strings.Split(b, "/")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		x, y := ap[i], bp[i]
		if runtime.GOOS == "windows" {
			x, y = strings.ToLower(x), strings.ToLower(y)
		}
		if x != y {
			return x < y
		}
	}
	return len(ap) < len(bp)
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

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
