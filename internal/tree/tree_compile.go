package tree

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// nan returns a NaN value (Python's float('nan')).
func nan() float64 { return math.NaN() }

// inf returns +Inf or -Inf (Python's float('inf') / float('-inf')).
func inf(sign int) float64 { return math.Inf(sign) }

// pyCompileScript is the child-process program: it compiles the file named by
// sys.argv[1] as Python source, exactly as Python's compile(src, rel, "exec")
// does, and prints nothing on success.
const pyCompileScript = `import sys; compile(open(sys.argv[1]).read(), sys.argv[1], 'exec')`

// reCompileErr matches the last line of a Python traceback for a SyntaxError
// subclass: "SyntaxError: invalid syntax", "IndentationError: ...", "TabError: ...".
// Other exception types are not compile failures and are ignored.
var reCompileErr = regexp.MustCompile(`(?m)^(SyntaxError|IndentationError|TabError): (.*)$`)

// reCompileLine matches the "  File "<path>", line N" frame that precedes the
// error line in a SyntaxError traceback.
var reCompileLine = regexp.MustCompile(`File "[^"]*", line (\d+)`)

// pyCompiles syntax-checks a proposed script the way Python's _py_compiles does
// and returns the detail string Python would put after "<rel> does not compile: "
// (already truncated to 160 code points), or "" when the source compiles or when
// no Python interpreter is available on PATH.
//
// The check runs "python -c <pyCompileScript> <tempfile>" in a child process.
// The temp file is named after the script's basename so the traceback reads the
// same way, and the "  File ..., line N" frame is folded into Python's
// "<Type>: <msg> (line <N>)" shape.
func pyCompiles(src string) string {
	if strings.ContainsRune(src, 0) {
		// Python's compile() raises SyntaxError("source code string cannot contain
		// null bytes") with lineno None, so the detail reads "(line None)".
		return "SyntaxError: source code string cannot contain null bytes (line None)"
	}
	if v, ok := pyCompileCache.Load(src); ok {
		return v.(string)
	}
	detail := runPyCompile(src)
	pyCompileCache.Store(src, detail)
	return detail
}

// runPyCompile runs the interpreter once for src and formats its failure.
func runPyCompile(src string) string {
	interp := pyInterp()
	if interp == "" {
		return ""
	}
	dir, err := os.MkdirTemp("", "harness2-tree-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "script.py")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		return ""
	}
	cmd := exec.Command(interp, "-c", pyCompileScript, path)
	// UTF-8 mode makes open() read the script as UTF-8 regardless of the Windows
	// locale code page, matching Python's compile() on an already-decoded str.
	envMap := config.ScrubEnv(nil)
	envMap["PYTHONUTF8"] = "1"
	envMap["PYTHONIOENCODING"] = "utf-8"
	cmd.Env = make([]string, 0, len(envMap))
	for k, v := range envMap {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	sort.Strings(cmd.Env)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return ""
	}
	return formatCompileFailure(string(out))
}

// formatCompileFailure turns a Python traceback into Python's
// "<Type>: <msg> (line <N>)" detail string.
func formatCompileFailure(stderr string) string {
	lines := strings.Split(strings.ReplaceAll(stderr, "\r\n", "\n"), "\n")
	// Find the last non-empty line, which is "<Type>: <msg>".
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			last = lines[i]
			break
		}
	}
	m := reCompileErr.FindStringSubmatch(last)
	if m == nil {
		// Not a SyntaxError-shaped traceback (the interpreter could not start, or
		// the child failed for an environmental reason): skip the check silently,
		// as when no interpreter is found.
		return ""
	}
	typ, msg := m[1], m[2]
	lineno := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if lm := reCompileLine.FindStringSubmatch(lines[i]); lm != nil {
			lineno = lm[1]
			break
		}
	}
	if lineno == "" {
		return typ + ": " + msg
	}
	return typ + ": " + msg + " (line " + lineno + ")"
}
