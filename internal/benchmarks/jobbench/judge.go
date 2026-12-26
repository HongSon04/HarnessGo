package jobbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// MaxCharsPerFile is _MAX_CHARS_PER_FILE: the per-file clip in the raw extractor.
const MaxCharsPerFile = 200_000

// MaxVision is _MAX_VISION: the number of image paths the raw extractor keeps.
const MaxVision = 8

// visionExts is _VISION_EXTS.
var visionExts = map[string]bool{"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true}

// ExtractDriver is _EXTRACT_DRIVER: the judge's own extractor, run in a
// subprocess with `python -c`. Kept byte-identical to the Python original.
const ExtractDriver = `import importlib.util, json, sys
from pathlib import Path

judge_py, run_dir = sys.argv[1], Path(sys.argv[2])
spec = importlib.util.spec_from_file_location("_jb_judge_extractor", judge_py)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
files = {}
for f in sorted(p for p in run_dir.rglob("*") if p.is_file()):
    rel = str(f.relative_to(run_dir))
    try:
        files[rel] = str(mod.convert_file_to_text(f))
    except Exception as exc:                       # per-file tool failure, recorded in place
        files[rel] = f"(extraction failed: {type(exc).__name__}: {exc})"
print(json.dumps({
    "files": files,
    "flat": str(mod.extract_all_file_contents(run_dir)),
    "images": [str(p) for p in mod.collect_image_paths(run_dir)],
}))
`

// extractCache is _EXTRACT_CACHE: resolved run directory -> extractor result.
var (
	extractCacheMu sync.Mutex
	extractCache   = map[string]map[string]any{}
)

func cacheGet(key string) (map[string]any, bool) {
	extractCacheMu.Lock()
	defer extractCacheMu.Unlock()
	v, ok := extractCache[key]
	return v, ok
}

func cachePut(key string, v map[string]any) {
	extractCacheMu.Lock()
	defer extractCacheMu.Unlock()
	extractCache[key] = v
}

func cacheDrop(key string) {
	extractCacheMu.Lock()
	defer extractCacheMu.Unlock()
	delete(extractCache, key)
}

// extractorLacksDeps is _extractor_lacks_deps: true when judge.py's extractor
// ran without its optional file readers.
func extractorLacksDeps(got map[string]any) bool {
	files, _ := got["files"].(map[string]any)
	for _, v := range files {
		if s, ok := v.(string); ok && strings.HasPrefix(s, "[ERROR:") && strings.Contains(s, "not available") {
			return true
		}
	}
	return false
}

// judgeFailurePrefixes is _JUDGE_FAILURE_PREFIXES.
var judgeFailurePrefixes = []string{
	"opus judge failed",
	"failed after",
	"failed to get judge response",
	"judge raised an exception:",
}

// hasEvents is _has_events: true when the file holds at least one JSON event line.
func hasEvents(p string) bool {
	data, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	for _, ln := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(strings.TrimLeft(ln, " \t\r\n\v\f"), "{") {
			return true
		}
	}
	return false
}

// judgeFailed is _judge_failed: true when the JUDGE failed (a transport error,
// or an error-only report), as opposed to the run merely scoring badly.
func judgeFailed(got map[string]any) bool {
	if err, ok := got["error"].(string); ok && strings.TrimSpace(err) != "" {
		if !truthy(got["rubrics"]) && !truthy(got["details"]) {
			return true
		}
	}
	for _, key := range []string{"overall_reasoning", "reasoning", "error"} {
		if v, ok := got[key].(string); ok && strings.Contains(strings.ToLower(v), "judge failed") {
			return true
		}
	}
	var rows []any
	if r, ok := got["rubrics"].([]any); ok && truthy(r) {
		rows = r
	} else if d, ok := got["details"].([]any); ok {
		rows = d
	}
	for _, row := range rows {
		r, ok := row.(map[string]any)
		if !ok {
			continue
		}
		var reason any
		if res, ok := r["result"].(map[string]any); ok {
			reason = res["overall_reasoning"]
		}
		if !truthy(reason) {
			reason = r["overall_reasoning"]
		}
		s := ""
		if reason != nil {
			s = fmt.Sprintf("%v", reason)
		}
		low := strings.ToLower(s)
		for _, p := range judgeFailurePrefixes {
			if strings.HasPrefix(low, p) {
				return true
			}
		}
	}
	return false
}

// truthy mirrors Python truthiness for the JSON values that appear here.
func truthy(v any) bool {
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
	case int64:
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

// pyInt converts a JSON value the way Python's int(v) does for the scalar
// types that appear in judge details.
func pyInt(v any) (int, error) {
	switch t := v.(type) {
	case nil:
		return 0, nil
	case bool:
		if t {
			return 1, nil
		}
		return 0, nil
	case float64:
		return int(t), nil
	case int:
		return t, nil
	case int64:
		return int(t), nil
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return 0, err
		}
		return int(f), nil
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(t), "%d", &n); err != nil {
			return 0, err
		}
		return n, nil
	}
	return 0, fmt.Errorf("int() argument must be a number, not %T", v)
}

// pyFloat converts a JSON value the way Python's float(v) does for the scalar
// types that appear in judge details.
func pyFloat(v any) (float64, error) {
	switch t := v.(type) {
	case nil:
		return 0, nil
	case bool:
		if t {
			return 1, nil
		}
		return 0, nil
	case float64:
		return t, nil
	case int:
		return float64(t), nil
	case int64:
		return float64(t), nil
	case json.Number:
		return t.Float64()
	case string:
		var f float64
		if _, err := fmt.Sscanf(strings.TrimSpace(t), "%g", &f); err != nil {
			return 0, err
		}
		return f, nil
	}
	return 0, fmt.Errorf("float() argument must be a number, not %T", v)
}

// parseDetails is _parse_details: weighted total_score / max_score, with a
// labelled unweighted fallback. A nil result means the details are unusable.
func parseDetails(got map[string]any) map[string]any {
	rubrics, _ := got["rubrics"].([]any)
	nC, nP := 0, 0
	for _, item := range rubrics {
		r, ok := item.(map[string]any)
		if !ok {
			return nil
		}
		res, _ := r["result"].(map[string]any)
		if res == nil {
			res = map[string]any{}
		}
		c, err := pyInt(res["criteria_count"])
		if err != nil {
			return nil
		}
		p, err := pyInt(res["criteria_passed"])
		if err != nil {
			return nil
		}
		nC += c
		nP += p
	}
	total, err := pyFloat(got["total_score"])
	if err != nil {
		return nil
	}
	mx, err := pyFloat(got["max_score"])
	if err != nil {
		return nil
	}
	if mx == 0 {
		if nC <= 0 {
			return nil
		}
		return map[string]any{
			"n_passed":   nP,
			"n_criteria": nC,
			"all_pass":   nP == nC,
			"metric":     "unweighted-fallback",
		}
	}
	return map[string]any{
		"n_passed":        total,
		"n_criteria":      mx,
		"all_pass":        nC > 0 && nP == nC,
		"metric":          "weighted",
		"criteria_passed": nP,
		"criteria_count":  nC,
		"judge_model":     strOf(got["judge_model"]),
	}
}

// strOf is Python's str(v or "") for the scalar JSON values used here.
func strOf(v any) string {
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
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%v", t)
	case int:
		return fmt.Sprintf("%d", t)
	case int64:
		return fmt.Sprintf("%d", t)
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

// pyReadText reads a file the way Python's Path.read_text(encoding="utf-8",
// errors="replace") does: "\r\n" and lone "\r" become "\n", and every byte that
// is not part of a valid UTF-8 sequence becomes one U+FFFD.
func pyReadText(p string) (string, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return decodePyText(data), nil
}

// decodePyText decodes bytes with Python's utf-8 errors="replace" semantics and
// universal newlines.
func decodePyText(data []byte) string {
	var b strings.Builder
	b.Grow(len(data))
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		if r == '\r' {
			b.WriteByte('\n')
			i += size
			if i < len(data) && data[i] == '\n' {
				i++
			}
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}

// rawExtract is _raw_extract: read every file under d as text, with the
// per-file clip and the image list, without the judge's readers.
func rawExtract(d string) map[string]any {
	files := map[string]any{}
	var parts []string
	var images []string
	var paths []string
	_ = filepath.WalkDir(d, func(p string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		paths = append(paths, p)
		return nil
	})
	sort.Slice(paths, func(i, j int) bool { return paths[i] < paths[j] })
	for _, f := range paths {
		rel, err := filepath.Rel(d, f)
		if err != nil {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(f)), ".")
		if visionExts[ext] {
			images = append(images, f)
		}
		text, readErr := pyReadText(f)
		if readErr != nil {
			text = fmt.Sprintf("(unreadable: %v)", readErr)
		}
		files[relSlash] = text
		clipped := text
		if r := []rune(text); len(r) > MaxCharsPerFile {
			clipped = string(r[:MaxCharsPerFile]) + fmt.Sprintf("\n... [Content truncated at %d characters]", MaxCharsPerFile)
		}
		parts = append(parts, fmt.Sprintf("=== FILE: %s ===\n%s\n", filepath.Base(f), clipped))
	}
	if len(images) > MaxVision {
		images = images[:MaxVision]
	}
	if images == nil {
		images = []string{}
	}
	return map[string]any{"files": files, "flat": strings.Join(parts, "\n"), "images": images}
}

// runCmd runs argv with env and a wall timeout, capturing stdout and stderr.
// A timeout is reported as context.DeadlineExceeded.
func runCmd(argv []string, env map[string]string, timeout time.Duration) (stdout, stderr string, exitCode int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if env != nil {
		cmd.Env = envList(env)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), errb.String(), -1, context.DeadlineExceeded
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return out.String(), errb.String(), ee.ExitCode(), nil
		}
		return out.String(), errb.String(), -1, runErr
	}
	return out.String(), errb.String(), 0, nil
}

// envList renders an environment map as KEY=VALUE entries.
func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// findPython returns the interpreter to run the extractor driver with: the
// JobBench judge virtualenv interpreter when it exists, else the first "python"
// on PATH, else "".
func findPython() string {
	py := config.JBJudgePython()
	if isFile(py) {
		return py
	}
	if p, err := exec.LookPath("python"); err == nil {
		return p
	}
	return ""
}

// extract is _extract: the judge's own extractor in a subprocess; raw text
// reads as the visible fallback.
func (a *Adapter) extract(runDir string) map[string]any {
	key := absPath(runDir)
	if hit, ok := cacheGet(key); ok {
		return hit
	}
	judgePy := filepath.Join(config.JBRepo(), "eval", "judge.py")
	var got map[string]any
	if isFile(judgePy) {
		if py := findPython(); py != "" {
			stdout, _, code, err := runCmd(
				[]string{py, "-c", ExtractDriver, judgePy, key},
				config.ScrubEnv(nil), 900*time.Second,
			)
			if err == nil && code == 0 {
				var parsed map[string]any
				if json.Unmarshal([]byte(stdout), &parsed) == nil && parsed != nil {
					if !extractorLacksDeps(parsed) {
						got = parsed
					}
				}
			}
		}
	}
	if got == nil {
		if _, ok := got["files"]; !ok || got == nil {
			fmt.Printf("  [jb] judge extractor unavailable for %s; serving raw text reads\n", key)
			got = rawExtract(runDir)
		}
	}
	if _, ok := got["files"]; !ok {
		fmt.Printf("  [jb] judge extractor unavailable for %s; serving raw text reads\n", key)
		got = rawExtract(runDir)
	}
	cachePut(key, got)
	return got
}

// absPath resolves p to an absolute, symlink-resolved path when possible.
func absPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// readDetails is _read_details: the parsed judge details, or nil when the file
// is missing, unreadable, judge-failed (quarantined to *.judge_failed) or
// partial.
func (a *Adapter) readDetails(details string) map[string]any {
	if !isFile(details) {
		return nil
	}
	text, err := pyReadText(details)
	if err != nil {
		return nil
	}
	var got map[string]any
	if json.Unmarshal([]byte(text), &got) != nil || got == nil {
		return nil
	}
	if judgeFailed(got) {
		q := details + ".judge_failed"
		// Python uses os.replace, which overwrites; os.Rename on Windows
		// refuses an existing destination.
		_ = os.Remove(q)
		if err := os.Rename(details, q); err != nil {
			fmt.Printf("  [jb] could not quarantine judge-failed details %s: %v\n", details, err)
		}
		return nil
	}
	rubrics, isList := got["rubrics"].([]any)
	tc, isInt := jsonInt(got["total_count"])
	if isList && isInt && tc > 0 && len(rubrics) < tc {
		fmt.Printf("  [jb] partial judge details (%d/%d rubrics) at %s; not served, judge will resume\n",
			len(rubrics), tc, details)
		return nil
	}
	return got
}

// jsonInt reports whether v is a JSON integer (Python's isinstance(v, int),
// which excludes floats and bools) and returns its value.
func jsonInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		if t == float64(int64(t)) {
			return int(t), true
		}
		return 0, false
	case int:
		return t, true
	case int64:
		return int(t), true
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n), true
		}
		return 0, false
	}
	return 0, false
}

// noOutputScore is _no_output_score: a run that delivered nothing is a real
// zero, built from the rubric weights. nil means the rubrics are unusable.
func (a *Adapter) noOutputScore(taskID string) map[string]any {
	rp := filepath.Join(a.datasetTask(taskID), "RUBRICS.json")
	text, err := pyReadText(rp)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if json.Unmarshal([]byte(text), &doc) != nil || doc == nil {
		return nil
	}
	rubrics, _ := doc["rubrics"].([]any)
	mx, nC := 0.0, 0
	for _, item := range rubrics {
		r, ok := item.(map[string]any)
		if !ok {
			continue
		}
		w, err := pyFloat(r["weight"])
		if err != nil {
			continue
		}
		mx += w
		crit, present := r["criterion"]
		if !present {
			crit = []any{}
		}
		if _, isStr := crit.(string); isStr {
			nC++
		} else if list, ok := crit.([]any); ok {
			nC += len(list)
		}
	}
	if mx == 0 {
		return nil
	}
	return map[string]any{
		"n_passed":        0.0,
		"n_criteria":      mx,
		"all_pass":        false,
		"metric":          "weighted",
		"criteria_passed": 0,
		"criteria_count":  nC,
		"no_output":       true,
	}
}

// runJudge is _run_judge: invoke the upstream judge CLI in a subprocess; false
// on any failure.
func (a *Adapter) runJudge(taskID, label, runDir string) bool {
	judgePy := filepath.Join(config.JBRepo(), "eval", "judge.py")
	rubrics := filepath.Join(a.datasetTask(taskID), "RUBRICS.json")
	for _, need := range []struct{ path, what string }{
		{judgePy, "upstream judge"},
		{rubrics, "task rubrics"},
	} {
		if !isFile(need.path) {
			fmt.Printf("  [jb] %s missing (%s); judge not run\n", need.what, need.path)
			return false
		}
	}
	py := config.JBJudgePython()
	if !isFile(py) {
		fmt.Printf("  [jb] judge interpreter missing (%s); run harness2 setup jb "+
			"to a python with pandas/openpyxl/python-docx/mammoth/pdfplumber -- judge "+
			"not run (None, never 0)\n", py)
		return false
	}
	apiBase := config.JBJudgeAPIBase()
	token := config.JBJudgeAPIKey()
	if token == "" {
		if gcloud, err := exec.LookPath("gcloud"); err == nil {
			if stdout, _, _, err := runCmd([]string{gcloud, "auth", "application-default", "print-access-token"}, nil, 60*time.Second); err == nil {
				token = strings.TrimSpace(stdout)
			}
		}
	}
	if token == "" {
		fmt.Printf("  [jb] no Vertex access token (gcloud auth print-access-token); judge not run\n")
		return false
	}
	_, own := a.detailsCandidates(taskID, label)
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		fmt.Printf("  [jb] judge subprocess failed for %s: %v\n", label, err)
		return false
	}
	cmd := []string{
		py,
		judgePy,
		"--output-dir", runDir,
		"--rubrics-file", rubrics,
		"--details-file", own,
		"--judge-model", config.JBJudgeModel(),
		"--api-base", apiBase,
		"--max-workers", "8",
		"--max-retries", "3",
		"--timeout-per-rubric", "240",
		"--evaluated-model", label,
	}
	env := config.ScrubEnv(nil)
	env["JUDGE_API_KEY"] = token
	env["JUDGE_REASONING_EFFORT"] = config.JBJudgeReasoningEffort
	env["VERTEXAI_LOCATION"] = config.VertexRegion()
	_, stderr, code, err := runCmd(cmd, env, 1800*time.Second)
	if err != nil {
		fmt.Printf("  [jb] judge subprocess failed for %s: %v\n", label, err)
		return false
	}
	if code != 0 {
		msg := stderr
		if r := []rune(msg); len(r) > 300 {
			msg = string(r[len(r)-300:])
		}
		fmt.Printf("  [jb] judge exited %d for %s: %s\n", code, label, msg)
		return false
	}
	return true
}
