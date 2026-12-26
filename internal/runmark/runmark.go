// Package runmark ports harness2/core/runmark.py: trial identity for rollouts.
//
// Completion is recorded explicitly by the code that observed the run return;
// presence of output is not enough. The marker also fingerprints the harness
// that produced the rollout, and optionally the task inputs the rollout
// answered, so a rollout from a different configuration -- or one answering a
// task that has since been corrected -- is never reused.
//
// Documented deviations from the Python original (see docs/PORT_GO.md section 4):
//
//   - Relative paths are hashed with forward slashes and sorted by path
//     component, case-sensitively. Python used the OS separator and, on
//     Windows, a case-insensitive sort, so fingerprints are stable across OSes
//     here but not byte-identical to a Python-on-Windows run.
//   - Python's _ignored() checks the absolute path parts for "__pycache__", so
//     a harness that itself lives beneath a directory named __pycache__ digests
//     as empty there. Go checks the parts relative to the walked root, so the
//     digest depends only on the tree, not on where it is stored.
//   - MarkComplete writes the marker with "\n" line endings. Python's
//     Path.write_text used text mode, which wrote "\r\n" on Windows and "\n"
//     elsewhere; the JSON content is otherwise byte-identical.
package runmark

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

const (
	// MarkFile is the name of the completion marker written into a run
	// directory. Mirrors runmark.MARK / model.MarkFile.
	MarkFile = model.MarkFile
	// MarkVersion is the marker schema version this package writes and accepts.
	// Mirrors runmark.VERSION / model.MarkVersion.
	MarkVersion = model.MarkVersion
)

// MarkOptions are the inputs of MarkComplete. It mirrors the keyword arguments
// of runmark.mark_complete.
type MarkOptions struct {
	// RunID is the run identifier recorded in the marker.
	RunID string
	// HarnessDir is the harness tree the rollout used. The empty string means
	// "no harness directory" (Python's None) and digests to the shared value
	// "base".
	HarnessDir string
	// Inputs is the task-input digest from InputsFingerprint. A nil pointer
	// omits the "inputs" key from the marker entirely (Python's inputs=None),
	// so markers keep their previous shape for adapters that expose no task
	// inputs.
	Inputs *string
	// Extra holds additional top-level marker keys (for example an adapter's
	// cell identity). Like Python's **extra, it is merged after the base keys
	// and may override them; Inputs, when non-nil, is applied last.
	Extra map[string]any
}

// CompleteOptions are the inputs of IsComplete and WhyNot. It mirrors the
// keyword arguments of runmark.is_complete / runmark.why_not.
//
// Note the zero value: Python's match_harness defaults to True, but Go cannot
// give a bool field a non-zero default. Set MatchHarness to true to get
// Python's default behaviour; leaving it false skips the harness comparison
// exactly like Python's match_harness=False.
type CompleteOptions struct {
	// HarnessDir is the harness tree the caller expects. The empty string means
	// "no harness directory" and digests to "base".
	HarnessDir string
	// MatchHarness enables the harness fingerprint comparison. False skips it
	// (Python's match_harness=False).
	MatchHarness bool
	// Inputs is the task-input digest to compare against the marker. A nil
	// pointer keeps the previous behaviour of not comparing task inputs.
	Inputs *string
}

// Fingerprint returns a stable digest of the harness tree that produced a
// rollout. An empty harnessDir means a base rollout on the inherited harness
// and digests to the shared value "base"; a path that is not an existing
// directory (including a plain file) digests to "absent".
//
// The digest is the first 16 hex characters of SHA-1 over, for each file in
// sorted relative-path order: the forward-slash relative path, a NUL byte, the
// file bytes (or the literal "<unreadable>" when the file cannot be read), and
// a NUL byte. Directories, files under a __pycache__ component, "*.pyc" files,
// ".DS_Store" and the marker file itself are skipped.
func Fingerprint(harnessDir string) string {
	if harnessDir == "" {
		return "base"
	}
	info, err := os.Stat(harnessDir)
	if err != nil || !info.IsDir() {
		return "absent"
	}
	h := sha1.New()
	for _, f := range walkFiles(harnessDir, true) {
		h.Write([]byte(strings.Join(f.relParts, "/")))
		h.Write([]byte{0})
		h.Write(fileBytes(f.abs))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// InputsFingerprint returns a stable digest of what the agent was asked and
// what it was given.
//
// taskPrompt is the model-visible task text (adapters already strip the answer
// key and the grading criteria from it, so those never enter the digest);
// filesDir is the source material from BenchmarkAdapter.task_files, walked in
// sorted order and hashed by relative path plus bytes. An empty filesDir, or
// one that is not an existing directory, contributes no files, so an adapter
// that exposes neither still digests to a stable value and callers need no
// special case.
//
// The digest is the first 16 hex characters of SHA-1 over "prompt", a NUL
// byte, the prompt, a NUL byte, then for each file in sorted relative-path
// order: the forward-slash relative path, a NUL byte, the file bytes (or
// "<unreadable>"), and a NUL byte. __pycache__ components, "*.pyc" files and
// ".DS_Store" are skipped; the marker file is not (Python does not skip it
// here either).
func InputsFingerprint(taskPrompt string, filesDir string) string {
	h := sha1.New()
	h.Write([]byte("prompt\x00"))
	h.Write([]byte(taskPrompt))
	h.Write([]byte{0})
	if filesDir != "" {
		if info, err := os.Stat(filesDir); err == nil && info.IsDir() {
			for _, f := range walkFiles(filesDir, false) {
				h.Write([]byte(strings.Join(f.relParts, "/")))
				h.Write([]byte{0})
				h.Write(fileBytes(f.abs))
				h.Write([]byte{0})
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// MarkComplete records that opts.RunID finished in the directory where. Call
// only after the runner returned normally.
//
// The marker is written as JSON with sorted keys and two-space indentation
// (the same bytes Python's json.dumps(indent=2, sort_keys=True) produces,
// apart from the line ending) to a temporary file named
// "<MarkFile>.<pid>.tmp" in where, then moved over the final marker. It
// returns the path of the final marker.
func MarkComplete(where string, opts MarkOptions) (string, error) {
	if err := os.MkdirAll(where, 0o755); err != nil {
		return "", err
	}
	payload := map[string]any{
		"version": MarkVersion,
		"run_id":  opts.RunID,
		"at":      nowUnix(),
		"harness": Fingerprint(opts.HarnessDir),
	}
	for k, v := range opts.Extra {
		payload[k] = v
	}
	if opts.Inputs != nil {
		payload["inputs"] = *opts.Inputs
	}

	tmp := filepath.Join(where, fmt.Sprintf("%s.%d.tmp", MarkFile, os.Getpid()))
	final := filepath.Join(where, MarkFile)
	if err := os.WriteFile(tmp, encodeMarkerJSON(payload), 0o644); err != nil {
		return "", err
	}
	if err := replaceFile(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return final, nil
}

// ReadMark returns the parsed marker in where, or nil when the marker is
// missing, unreadable, not valid JSON, or not a JSON object.
//
// Numbers decode the way Python's json.loads decodes them: an integer literal
// becomes int64 (when it fits in one) and any other number becomes float64.
// encoding/json alone would make every number a float64, which would change
// the text of the "marker version" sentence in WhyNot.
func ReadMark(where string) map[string]any {
	data, err := os.ReadFile(filepath.Join(where, MarkFile))
	if err != nil {
		return nil
	}
	m, err := decodePyJSON(data)
	if err != nil {
		return nil
	}
	return m
}

// IsComplete reports whether the artifacts at where may be reused: a current
// marker naming the same harness and the same task inputs, unless either
// comparison is off.
//
// opts.Inputs == nil keeps the previous behaviour of not comparing task
// inputs, and a marker written before input identity existed (no "inputs" key)
// stays reusable: rewriting identity for every in-flight run is a bigger
// decision than this check is worth.
func IsComplete(where string, opts CompleteOptions) bool {
	m := ReadMark(where)
	if len(m) == 0 || !versionMatches(m["version"]) {
		return false
	}
	if opts.Inputs != nil && !inputsMatch(m, opts.Inputs) {
		return false
	}
	if !opts.MatchHarness {
		return true
	}
	return harnessMatches(m, Fingerprint(opts.HarnessDir))
}

// WhyNot returns a sentence for a log line explaining why where is or is not
// reusable. It is "reusable" when the marker is current and matches the
// harness and (when opts.Inputs is non-nil) the task inputs; otherwise it is
// the same human sentence Python's why_not produces. opts.MatchHarness is not
// consulted, matching Python, whose why_not has no match_harness argument.
func WhyNot(where string, opts CompleteOptions) string {
	m := ReadMark(where)
	if len(m) == 0 {
		return fmt.Sprintf("no %s -- never finished, or finished before completion was recorded", MarkFile)
	}
	if !versionMatches(m["version"]) {
		return fmt.Sprintf("marker version %s != %d", pyStr(m["version"]), MarkVersion)
	}
	if !inputsMatch(m, opts.Inputs) {
		return fmt.Sprintf(
			"task inputs %s != %s -- the task prompt or its source files changed since this rollout finished",
			pyStr(m["inputs"]), pyStr(*opts.Inputs),
		)
	}
	want, got := Fingerprint(opts.HarnessDir), m["harness"]
	if !harnessMatches(m, want) {
		return fmt.Sprintf("harness fingerprint %s != %s -- produced by a different configuration", pyStr(got), want)
	}
	return "reusable"
}

// versionMatches reports whether a decoded marker "version" value equals
// MarkVersion. Python compares with ==, where 1 == 1.0 and True == 1 hold; the
// same equalities are honoured here.
func versionMatches(v any) bool {
	switch x := v.(type) {
	case float64:
		return x == float64(MarkVersion)
	case float32:
		return float64(x) == float64(MarkVersion)
	case int:
		return x == MarkVersion
	case int64:
		return x == int64(MarkVersion)
	case json.Number:
		f, err := x.Float64()
		return err == nil && f == float64(MarkVersion)
	case bool:
		return x && MarkVersion == 1
	default:
		return false
	}
}

// inputsMatch reports whether the marker's recorded inputs agree with the
// wanted digest. Legacy markers carry no input identity and are not
// invalidated by its arrival; a nil wanted digest disables the comparison.
func inputsMatch(m map[string]any, inputs *string) bool {
	recorded, ok := m["inputs"]
	if !ok || recorded == nil || inputs == nil {
		return true
	}
	s, ok := recorded.(string)
	return ok && s == *inputs
}

// harnessMatches reports whether the marker's recorded harness fingerprint
// equals want.
func harnessMatches(m map[string]any, want string) bool {
	got, ok := m["harness"].(string)
	return ok && got == want
}

// nowUnix returns the current time as fractional Unix seconds, the shape of
// Python's time.time().
func nowUnix() float64 {
	t := time.Now()
	return float64(t.Unix()) + float64(t.Nanosecond())/1e9
}

// fileEntry is one regular file found under a walked root.
type fileEntry struct {
	// relParts are the path components relative to the root, forward-slash
	// separated when joined.
	relParts []string
	// abs is the absolute or root-relative path used to read the file.
	abs string
}

// walkFiles returns the regular files under root in Python's sorted order
// (component-wise comparison of the relative path parts), skipping byproducts
// and, when skipMark is set, the marker file itself. Unreadable directories
// are skipped rather than failing the walk.
func walkFiles(root string, skipMark bool) []fileEntry {
	var out []fileEntry
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		isFile := d.Type().IsRegular()
		if d.Type()&fs.ModeSymlink != 0 {
			// Python's Path.is_file() follows symlinks; do the same for files.
			if info, statErr := os.Stat(path); statErr == nil {
				isFile = info.Mode().IsRegular()
			}
		}
		if !isFile {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if ignored(parts, d.Name()) {
			return nil
		}
		if skipMark && d.Name() == MarkFile {
			return nil
		}
		out = append(out, fileEntry{relParts: parts, abs: path})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return lessParts(out[i].relParts, out[j].relParts) })
	return out
}

// ignored reports whether a file is a byproduct that is not part of the
// harness and must not change its identity: any path component named
// __pycache__, a ".pyc" suffix, or the name ".DS_Store".
func ignored(parts []string, name string) bool {
	for _, p := range parts {
		if p == "__pycache__" {
			return true
		}
	}
	if name == ".DS_Store" {
		return true
	}
	return pySuffix(name) == ".pyc"
}

// pySuffix returns the final suffix of a file name exactly as Python's
// PurePath.suffix does: leading dots are stripped first, then everything from
// the last remaining dot is the suffix (so ".pyc" and "..pyc" have no suffix,
// "foo." has suffix ".").
func pySuffix(name string) string {
	trimmed := strings.TrimLeft(name, ".")
	if i := strings.LastIndexByte(trimmed, '.'); i != -1 {
		return trimmed[i:]
	}
	return ""
}

// lessParts orders two relative paths the way Python's sorted(root.rglob("*"))
// orders Path objects: component by component, with a shorter prefix first.
func lessParts(a, b []string) bool {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

// fileBytes returns the file's contents, or the literal "<unreadable>" when
// the file cannot be read, matching Python's OSError fallback.
func fileBytes(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return []byte("<unreadable>")
	}
	return data
}

// replaceFile moves tmp over final, replacing an existing destination.
//
// Python's os.replace is atomic on both POSIX and Windows. Go's os.Rename maps
// to MoveFileEx(MOVEFILE_REPLACE_EXISTING) on Windows and so also replaces an
// existing destination, but it fails when the destination is held open by
// another process (a scanner or indexer) or is read-only. The strategy here
// is: try the direct rename first (atomic, the normal path); on failure retry
// briefly with backoff to ride out transient sharing violations; only if that
// still fails remove the destination and rename once more. The remove+rename
// fallback is not atomic, so it is a last resort rather than the default.
func replaceFile(tmp, final string) error {
	err := os.Rename(tmp, final)
	if err == nil {
		return nil
	}
	for i := 0; i < 5; i++ {
		time.Sleep(time.Duration(10*(i+1)) * time.Millisecond)
		if err = os.Rename(tmp, final); err == nil {
			return nil
		}
	}
	if rmErr := os.Remove(final); rmErr != nil && !os.IsNotExist(rmErr) {
		return err
	}
	return os.Rename(tmp, final)
}

// pyStr formats a decoded marker value the way Python's str() does for the
// scalar types that appear in marker sentences (None, True/False, numbers,
// strings). Other types fall back to Go's default formatting.
func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case float64:
		return pyFloatRepr(x)
	case float32:
		return pyFloatRepr(float64(x))
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return string(x)
	default:
		return fmt.Sprintf("%v", v)
	}
}
