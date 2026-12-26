package tree

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// ReadTree returns rel -> content for every file on the editable surface under
// dir, README stubs excluded and __pycache__ skipped. Keys use forward slashes
// on every OS. When rejected is non-nil, paths that exist on disk but are off
// the surface are appended to it. A missing or non-directory dir yields an
// empty tree and no error.
func ReadTree(s model.SurfaceSpec, dir string, rejected *[]string) (model.Tree, error) {
	out := model.Tree{}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return out, nil
	}
	stubs := stubPaths(s)
	files, err := walkFiles(dir)
	if err != nil {
		return out, err
	}
	for _, rel := range files {
		if hasPycachePart(rel) {
			continue
		}
		if stubs[rel] {
			continue
		}
		if !IsAllowed(s, rel) {
			if rejected != nil {
				*rejected = append(*rejected, rel)
			}
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return out, err
		}
		out[rel] = pyDecodeText(data)
	}
	return out, nil
}

// hasPycachePart reports whether any path component is __pycache__.
func hasPycachePart(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if part == "__pycache__" {
			return true
		}
	}
	return false
}

// walkFiles lists every regular file under root as a forward-slash relative path,
// in Python's sorted(Path.rglob("*")) order on Windows: paths compared part by
// part, each part case-folded.
func walkFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return pyPathLess(out[i], out[j]) })
	return out, nil
}

// pyPathLess compares two relative paths the way Python's PurePath.__lt__ does on
// Windows: split on "/", case-fold each part, compare the part lists
// lexicographically (a prefix sorts first).
func pyPathLess(a, b string) bool {
	ap := strings.Split(a, "/")
	bp := strings.Split(b, "/")
	for i := 0; i < len(ap) && i < len(bp); i++ {
		x, y := strings.ToLower(ap[i]), strings.ToLower(bp[i])
		if x != y {
			return x < y
		}
	}
	return len(ap) < len(bp)
}

// WriteTree materialises an exact editable tree at dest, with always-on files
// and optional README stubs present. Files outside the editable surface are
// preserved; editable files and stubs already there are removed first. It
// returns dest. An always-on file that is not in the tree is created empty only
// when it does not already exist.
func WriteTree(s model.SurfaceSpec, t model.Tree, dest string, stubs bool) (string, error) {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return dest, err
	}
	stubSet := stubPaths(s)
	files, err := walkFiles(dest)
	if err != nil {
		return dest, err
	}
	for _, rel := range files {
		if IsAllowed(s, rel) || stubSet[rel] {
			if err := os.Remove(filepath.Join(dest, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
				return dest, err
			}
		}
	}
	for _, a := range s.AlwaysOn {
		p := filepath.Join(dest, filepath.FromSlash(a))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return dest, err
		}
		if _, ok := t[a]; !ok {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				if err := os.WriteFile(p, nil, 0o644); err != nil {
					return dest, err
				}
			}
		}
	}
	for rel, content := range t {
		n, err := NormalizeRel(rel)
		if err != nil {
			return dest, err
		}
		p := filepath.Join(dest, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return dest, err
		}
		if err := os.WriteFile(p, []byte(pyEncodeText(content)), 0o644); err != nil {
			return dest, err
		}
	}
	if stubs {
		for _, st := range s.Stubs {
			p := filepath.Join(dest, filepath.FromSlash(st[0]))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return dest, err
			}
			if _, err := os.Stat(p); os.IsNotExist(err) {
				if err := os.WriteFile(p, []byte(pyEncodeText(st[1])), 0o644); err != nil {
					return dest, err
				}
			}
		}
	}
	return dest, nil
}

// pyDecodeText decodes file bytes the way Python's
// Path.read_text(encoding="utf-8", errors="replace") does: invalid UTF-8 becomes
// one U+FFFD per maximal subpart of an ill-formed sequence, and universal
// newlines turn "\r\n" and lone "\r" into "\n".
func pyDecodeText(data []byte) string {
	if utf8.Valid(data) {
		return normalizeNewlines(string(data))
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
		// Determine the byte range allowed for each continuation byte of the
		// sequence introduced by c, and how many continuation bytes it needs.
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
			// Invalid lead byte: one replacement, one byte consumed.
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		// Consume the longest prefix that could still be a valid sequence.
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
	return normalizeNewlines(b.String())
}

// normalizeNewlines is Python's universal-newline translation: "\r\n" and "\r"
// become "\n".
func normalizeNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// pyEncodeText encodes text the way Python's Path.write_text does on Windows:
// every "\n" is written as "\r\n" (os.linesep), with no special case for an
// existing "\r\n" pair.
func pyEncodeText(s string) string {
	if os.PathSeparator != '\\' {
		return s
	}
	return strings.ReplaceAll(s, "\n", "\r\n")
}
