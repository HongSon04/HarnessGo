// Package config is the native Go port of harness2/config.py: deployment
// settings, dependency pins and model defaults. Shell values override .env.
//
// # Design: no package-level environment reads
//
// The Python original reads os.environ at import time to build module-level
// constants (RUNS, VERTEX_PROJECT, SOLVER_MODEL_OC, JB_JUDGE_MODEL, ...). Go
// packages have no safe import-time hook for that, and global init order bugs
// are easy to introduce. This port therefore:
//
//   - exposes pure constants as consts (MethodVersion, PhaseWidth,
//     CodexVersion, ...) and pure tables as functions returning fresh copies
//     (DependencyPins, DependencyOrigins, WBMaxJobs, WBMaxTrials, ...);
//   - exposes every value derived from the environment as a lazy function
//     (VertexProject, SolverModelOC, Runs, JBJudgeAPIBase, ...) that reads
//     os.Getenv on each call, so a value that changes after startup is
//     observed;
//   - provides Load, which the caller invokes once at startup. Load is the
//     replacement for the Python module's import-time side effects: it loads
//     Root()/.env into the process environment with setdefault semantics and
//     then defaults GOOGLE_CLOUD_PROJECT / GOOGLE_CLOUD_LOCATION the way
//     config.py does at import time.
//
// Call Load before reading any environment-derived value if you want .env
// values to be visible. Accessors never cache, so tests can use t.Setenv.
//
// # Documented deviations from the Python original
//
//   - Root: a compiled binary has no __file__, so the repository root is the
//     nearest ancestor of the executable's directory (then of the working
//     directory) containing pyproject.toml, else the working directory.
//   - Pkg is Root()/harness2.
//   - PythonExe and VenvPython replace the hardcoded ".venv/bin/python" at
//     config.py:133 and :138 with Scripts/python.exe on Windows and bin/python
//     elsewhere. LABPython and JBJudgePython use them.
//   - WBRenderPy resolves HARNESS2_WB_RENDER_PY, then WB/Root venvs, then
//     python3/python on PATH.
//   - Runs makes the path absolute and cleans it, and resolves symlinks only
//     when the path exists (Python's Path.resolve is non-strict).
//   - ConfigError is a Go error value rather than a RuntimeError subclass.
//   - The Python frozenset SCRUB_ENV is ScrubEnvNames (a set map); the
//     provider_keys table is returned as a []string copy.
package config

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// Constants mirrored from config.py.
const (
	// MethodVersion is the on-disk method version (config.METHOD_VERSION).
	MethodVersion = model.MethodVersion

	// PhaseWidth is the zero-padded width of phase numbers (config.PHASE_WIDTH).
	PhaseWidth = model.PhaseWidth

	// TransportAttempts is the number of transport attempts per call
	// (config.TRANSPORT_ATTEMPTS).
	TransportAttempts = model.TransportTrys

	// ProposerConcurrency is the default proposer concurrency
	// (config.PROPOSER_CONCURRENCY).
	ProposerConcurrency = model.ProposerConc

	// DefaultProposerChannel is the channel used when none is given
	// (config.DEFAULT_PROPOSER_CHANNEL).
	DefaultProposerChannel = "opencode"

	// CodexVersion is the pinned Codex CLI version (config.CODEX_VERSION).
	CodexVersion = "0.144.6"

	// WBSolverModel is the WorkBuddy solver model name (config.WB_SOLVER_MODEL).
	WBSolverModel = "harness2/solver"

	// WBWebJudge is the WorkBuddy judge model name (config.WB_WEB_JUDGE).
	WBWebJudge = "harness2/judge"

	// WBOCVersion is the pinned OpenCode harness version for WorkBuddy
	// (config.WB_OC_HARNESS_VER).
	WBOCVersion = "1.14.18"

	// WBCXVersion is the pinned Codex harness version for WorkBuddy
	// (config.WB_CX_HARNESS_VER).
	WBCXVersion = CodexVersion

	// WBModelConnection is the WorkBuddy model connection mode
	// (config.WB_MODEL_CONNECTION).
	WBModelConnection = "local_proxy"

	// JBJudgeReasoningEffort is the JobBench judge reasoning effort
	// (config.JB_JUDGE_REASONING_EFFORT).
	JBJudgeReasoningEffort = "low"

	// JBReportingJudgeDetails is the JobBench reporting-judge detail setting
	// (config.JB_REPORTING_JUDGE_DETAILS).
	JBReportingJudgeDetails = ""

	// JBObsTrunc is the JobBench observation truncation limit
	// (config.JB_OBS_TRUNC).
	JBObsTrunc = 50000

	// LABDelivCap is the LAB deliverable character cap (config.LAB_DELIV_CAP).
	LABDelivCap = 60000

	// ObsTrunc is the default observation truncation limit
	// (model.ObsTruncDef, config.JB_OBS_TRUNC).
	ObsTrunc = model.ObsTruncDef
)

// ConfigError reports a missing or malformed deployment value; its message
// carries the remediation. Port of config.ConfigError.
type ConfigError struct {
	// Message is the user-facing error text.
	Message string
}

// Error implements the error interface.
func (e ConfigError) Error() string { return e.Message }

// lineBreaks normalises every line separator Python's str.splitlines breaks on
// into "\n".
var lineBreaks = strings.NewReplacer(
	"\r\n", "\n",
	"\r", "\n",
	"\v", "\n",
	"\f", "\n",
	"\x1c", "\n",
	"\x1d", "\n",
	"\x1e", "\n",
	"\u0085", "\n",
	"\u2028", "\n",
	"\u2029", "\n",
)

// LoadDotenv loads KEY=VALUE lines from path into the process environment with
// setdefault semantics: a variable already present in the environment (even if
// set to the empty string) is left untouched, so the shell wins over the file.
//
// Blank lines, `#` comments, an optional `export ` prefix, single- or
// double-quoted values and trailing ` # comment` text are accepted. A missing
// or unreadable file is not an error. Port of config.load_dotenv.
//
// The error result is always nil; the signature exists so callers can treat
// loading as fallible.
func LoadDotenv(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	// Strip UTF-8 BOM (upstream PR #295).
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	text := lineBreaks.Replace(string(raw))
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimLeftFunc(line[len("export "):], unicode.IsSpace)
		}
		key, value, _ := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if key == "" || !validEnvKey(key) {
			continue
		}
		value = strings.TrimSpace(value)
		// Handle quoted values with optional trailing inline comment (upstream PR #288).
		if len(value) >= 1 && (value[0] == '\'' || value[0] == '"') {
			q := value[0]
			if end := strings.IndexByte(value[1:], q); end >= 0 {
				rest := strings.TrimSpace(value[end+2:])
				if rest == "" || strings.HasPrefix(rest, "#") {
					value = value[1 : end+1]
				}
			}
		} else if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimRightFunc(value[:i], unicode.IsSpace)
		}
		setDefaultEnv(key, value)
	}
	return nil
}

// validEnvKey reports whether every rune of key is alphanumeric or '_', the
// same test as config.py's `all(c.isalnum() or c == "_" for c in key)`.
func validEnvKey(key string) bool {
	for _, r := range key {
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsNumber(r) {
			continue
		}
		return false
	}
	return true
}

// setDefaultEnv sets key=value only when key is absent from the environment.
func setDefaultEnv(key, value string) {
	if _, ok := os.LookupEnv(key); !ok {
		_ = os.Setenv(key, value)
	}
}

// Load performs the Python module's import-time side effects explicitly: it
// loads Root()/.env into the process environment with setdefault semantics,
// then defaults GOOGLE_CLOUD_PROJECT to VertexProject() when that is non-empty
// and GOOGLE_CLOUD_LOCATION to VertexRegion(). Call it once at startup, before
// reading any environment-derived accessor. It is safe to call more than once.
func Load() error {
	if err := LoadDotenv(filepath.Join(Root(), ".env")); err != nil {
		return err
	}
	ensureVertexEnv()
	return nil
}

// ensureVertexEnv is the port of config.py lines 95-97.
func ensureVertexEnv() {
	if project := VertexProject(); project != "" {
		setDefaultEnv("GOOGLE_CLOUD_PROJECT", project)
	}
	setDefaultEnv("GOOGLE_CLOUD_LOCATION", VertexRegion())
}

// Env returns the value of name, or def when name is unset or set to the empty
// string. Port of config.env.
func Env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// EnvInt returns the integer value of name, or def when name is unset or
// empty. A value that is not an integer yields a ConfigError. Port of
// config.env_int.
func EnvInt(name string, def int) (int, error) {
	v := Env(name, "")
	if v == "" {
		return def, nil
	}
	n, err := parsePyInt(v)
	if err != nil {
		return 0, ConfigError{Message: fmt.Sprintf("%s must be an integer, got %s", name, pyRepr(v))}
	}
	return n, nil
}

// parsePyInt parses an integer the way Python's int(str) does for base 10:
// surrounding whitespace, an optional sign and single underscores between
// digits are accepted.
func parsePyInt(s string) (int, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, strconv.ErrSyntax
	}
	sign := ""
	body := t
	if body[0] == '+' || body[0] == '-' {
		sign = body[:1]
		body = body[1:]
	}
	if body == "" {
		return 0, strconv.ErrSyntax
	}
	var digits strings.Builder
	prevDigit := false
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case c >= '0' && c <= '9':
			digits.WriteByte(c)
			prevDigit = true
		case c == '_':
			if !prevDigit || i+1 >= len(body) || body[i+1] < '0' || body[i+1] > '9' {
				return 0, strconv.ErrSyntax
			}
			prevDigit = false
		default:
			return 0, strconv.ErrSyntax
		}
	}
	n, err := strconv.ParseInt(sign+digits.String(), 10, 0)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

// pyRepr formats s the way Python's repr(str) does: single quotes unless the
// string contains a single quote and no double quote.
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
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case !unicode.IsPrint(r):
			if r > 0xffff {
				fmt.Fprintf(&b, `\U%08x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// Require returns the value of name, or a ConfigError carrying the remediation
// line when name is unset or empty. neededBy names the feature that needs the
// value. Port of config.require.
func Require(name, neededBy string) (string, error) {
	v := Env(name, "")
	if v == "" {
		return "", ConfigError{Message: fmt.Sprintf(
			"%s is required for %s; set it in .env or the shell (see .env.example)",
			name, neededBy)}
	}
	return v, nil
}

// Root returns the repository root: the nearest ancestor containing go.mod
// (checked first from the running executable's directory, then the working
// directory), falling back to the working directory.
func Root() string {
	if exe, err := os.Executable(); err == nil {
		if dir, ok := findUp(filepath.Dir(exe), "go.mod"); ok {
			return dir
		}
	}
	if wd, err := os.Getwd(); err == nil {
		if dir, ok := findUp(wd, "go.mod"); ok {
			return dir
		}
		return wd
	}
	return "."
}

// findUp walks from start towards the filesystem root and returns the first
// directory that contains marker as a regular file.
func findUp(start, marker string) (string, bool) {
	dir := filepath.Clean(start)
	for {
		if fi, err := os.Stat(filepath.Join(dir, marker)); err == nil && !fi.IsDir() {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// ThirdParty returns Root()/third_party. Port of config.THIRD_PARTY.
func ThirdParty() string { return filepath.Join(Root(), "third_party") }

// Dependencies returns Root()/dependencies. Port of config.DEPENDENCIES.
func Dependencies() string { return filepath.Join(Root(), "dependencies") }

// Runs returns the output root: HARNESS2_RUNS_DIR (default Root()/runs), with
// a leading "~" expanded and the result made absolute and cleaned. Port of
// config.RUNS.
func Runs() string {
	def := filepath.Join(Root(), "runs")
	return resolvePath(Env("HARNESS2_RUNS_DIR", def))
}

// expandUser expands a leading "~" or "~/" (also "~\" on Windows) to the
// current user's home directory. Port of Path.expanduser for the "~" form.
func expandUser(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// resolvePath expands "~", makes p absolute and cleans it, and resolves
// symlinks when the path exists. Port of Path.expanduser().resolve().
func resolvePath(p string) string {
	p = expandUser(p)
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// VertexProject returns the Google Cloud project: GOOGLE_CLOUD_PROJECT, then
// HARNESS2_VERTEX_PROJECT, then "". Port of config.VERTEX_PROJECT.
func VertexProject() string {
	return Env("GOOGLE_CLOUD_PROJECT", Env("HARNESS2_VERTEX_PROJECT", ""))
}

// VertexRegion returns the Vertex AI region: GOOGLE_CLOUD_LOCATION, default
// "global". Port of config.VERTEX_REGION.
func VertexRegion() string {
	return Env("GOOGLE_CLOUD_LOCATION", "global")
}

// VertexOpenAIURL returns the Vertex AI OpenAI-compatible endpoint URL built
// from VertexProject and VertexRegion. Port of config.VERTEX_OPENAI_URL.
func VertexOpenAIURL() string {
	region := VertexRegion()
	host := "aiplatform.googleapis.com"
	if region != "global" {
		host = region + "-aiplatform.googleapis.com"
	}
	return fmt.Sprintf("https://%s/v1/projects/%s/locations/%s/endpoints/openapi",
		host, VertexProject(), region)
}

// SolverModelOC returns the OpenCode executor model: HARNESS2_SOLVER_MODEL,
// default "". Port of config.SOLVER_MODEL_OC.
func SolverModelOC() string {
	return Env("HARNESS2_SOLVER_MODEL", "")
}

// SolverModelCX returns the Codex executor model: HARNESS2_CODEX_MODEL, default
// the SolverModelOC value with its leading "provider/" stripped. Port of
// config.SOLVER_MODEL_CX.
func SolverModelCX() string {
	solver := SolverModelOC()
	_, bare, _ := strings.Cut(solver, "/")
	return Env("HARNESS2_CODEX_MODEL", bare)
}

// ImproverModel returns the improver model: HARNESS2_IMPROVER_MODEL, default
// SolverModelOC. Port of config.IMPROVER_MODEL.
func ImproverModel() string {
	return Env("HARNESS2_IMPROVER_MODEL", SolverModelOC())
}

// JudgeModel returns the bare judge model id: HARNESS2_JUDGE_MODEL, default "".
// Port of config.JUDGE_MODEL.
func JudgeModel() string {
	return Env("HARNESS2_JUDGE_MODEL", "")
}

// LABJudgeModel returns the judge model in LAB's syntax: "vertex/" + JudgeModel
// when the judge model starts with "claude" or "gemini", else JudgeModel. Port
// of config.LAB_JUDGE_MODEL.
func LABJudgeModel() string {
	judge := JudgeModel()
	if strings.HasPrefix(judge, "claude") || strings.HasPrefix(judge, "gemini") {
		return "vertex/" + judge
	}
	return judge
}

// JBJudgeModel returns the judge model in JobBench's syntax: "google/" +
// JudgeModel when the judge model starts with "gemini" and
// HARNESS2_JUDGE_BASE_URL is unset/empty, else JudgeModel. Port of
// config.JB_JUDGE_MODEL.
func JBJudgeModel() string {
	judge := JudgeModel()
	if strings.HasPrefix(judge, "gemini") && Env("HARNESS2_JUDGE_BASE_URL", "") == "" {
		return "google/" + judge
	}
	return judge
}

// JBJudgeAPIBase returns the JobBench judge endpoint: HARNESS2_JUDGE_BASE_URL,
// default VertexOpenAIURL() when VertexProject is non-empty, else "". Port of
// config.JB_JUDGE_API_BASE.
func JBJudgeAPIBase() string {
	def := ""
	if VertexProject() != "" {
		def = VertexOpenAIURL()
	}
	return Env("HARNESS2_JUDGE_BASE_URL", def)
}

// JBJudgeAPIKey returns the JobBench judge access key: HARNESS2_JUDGE_API_KEY,
// default "". Port of config.JB_JUDGE_API_KEY.
func JBJudgeAPIKey() string {
	return Env("HARNESS2_JUDGE_API_KEY", "")
}

// DependencyPins returns the pinned commit for each benchmark dependency. Port
// of config.DEPENDENCY_PINS. The returned map is a fresh copy.
func DependencyPins() map[string]string {
	return map[string]string{
		"job-bench-eval":  "fa03a17f9ff662f136798a274e10011c3aa00fd0",
		"workbuddy-bench": "b516950be5b56eb3be406c2f76ee1c5111dcb57f",
		"harvey-labs":     "b58a28ae9fde5ee4b810e53b4fd0a1915325a35d",
		"opencode":        "23fb5e0516c99ac04a1aa46c193efda2e1b9bb24",
	}
}

// DependencyOrigins returns the clone URL for each benchmark dependency. Port
// of config.DEPENDENCY_ORIGINS. The returned map is a fresh copy.
func DependencyOrigins() map[string]string {
	return map[string]string{
		"job-bench-eval":  "https://github.com/Job-Bench/job-bench-eval.git",
		"workbuddy-bench": "https://github.com/Tencent/workbuddy-bench.git",
		"harvey-labs":     "https://github.com/harveyai/harvey-labs.git",
		"opencode":        "https://github.com/anomalyco/opencode.git",
	}
}

// JBRepo returns the job-bench-eval checkout directory. Port of config.jb_repo.
func JBRepo() string { return filepath.Join(Dependencies(), "job-bench-eval") }

// WBRepo returns the workbuddy-bench checkout directory. Port of config.wb_repo.
func WBRepo() string { return filepath.Join(Dependencies(), "workbuddy-bench") }

// LABRepo returns the harvey-labs checkout directory. Port of config.lab_repo.
func LABRepo() string { return filepath.Join(Dependencies(), "harvey-labs") }

// OpencodeDir returns the opencode checkout directory. Port of
// config.OPENCODE_DIR.
func OpencodeDir() string { return filepath.Join(Dependencies(), "opencode") }

// Bun returns the bun launcher under dependencies/tools. Port of config.BUN.
func Bun() string {
	bin := filepath.Join(Dependencies(), "tools", "node_modules", ".bin", "bun")
	if runtime.GOOS == "windows" {
		for _, ext := range []string{".exe", ".cmd"} {
			if st, err := os.Stat(bin + ext); err == nil && !st.IsDir() {
				return bin + ext
			}
		}
	}
	return bin
}

// PythonExe returns the Python interpreter path inside a virtualenv directory:
// <venvDir>/Scripts/python.exe on Windows and <venvDir>/bin/python elsewhere.
// This replaces the hardcoded ".venv/bin/python" in the Python original
// (config.py:133 and :138).
func PythonExe(venvDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(venvDir, "Scripts", "python.exe")
	}
	return filepath.Join(venvDir, "bin", "python")
}

// VenvPython returns the interpreter of the ".venv" virtualenv inside repoDir,
// i.e. PythonExe(filepath.Join(repoDir, ".venv")).
func VenvPython(repoDir string) string {
	return PythonExe(filepath.Join(repoDir, ".venv"))
}

// LABPython returns the LAB virtualenv interpreter. Port of config.LAB_PYTHON,
// with the interpreter path made portable by VenvPython.
func LABPython() string { return VenvPython(LABRepo()) }

// JBJudgePython returns the JobBench virtualenv interpreter. Port of
// config.JB_JUDGE_PYTHON, with the interpreter path made portable by
// VenvPython.
func JBJudgePython() string { return VenvPython(JBRepo()) }

// CodexDist returns the directory holding the installed Codex distribution.
// Port of config.CODEX_DIST (which Python exposes as a string).
func CodexDist() string { return filepath.Join(Dependencies(), "codex", "dist") }

// CodexHomeDir returns the Codex home directory. Port of config.CODEX_HOME_DIR.
func CodexHomeDir() string { return filepath.Join(Dependencies(), "codex", "home") }

// CodexBaseURL returns the Codex Responses API base URL: HARNESS2_CODEX_BASE_URL,
// default "". Port of config.CODEX_BASE_URL.
func CodexBaseURL() string { return Env("HARNESS2_CODEX_BASE_URL", "") }

// CodexContainerURL returns the Codex base URL as seen from a container:
// HARNESS2_CODEX_CONTAINER_URL, default CodexBaseURL. Port of
// config.CODEX_CONTAINER_URL.
func CodexContainerURL() string {
	return Env("HARNESS2_CODEX_CONTAINER_URL", CodexBaseURL())
}

// VertexProxyKey returns the Codex proxy key: HARNESS2_CODEX_API_KEY, default
// "". Port of config.VERTEX_PROXY_KEY.
func VertexProxyKey() string { return Env("HARNESS2_CODEX_API_KEY", "") }

// WBRenderPy returns the Python interpreter for WorkBuddy document rendering
// (config.WB_RENDER_PY). It checks HARNESS2_WB_RENDER_PY, then the WorkBuddy
// and root virtualenvs, then python3/python on PATH. It returns "" if none is
// found.
func WBRenderPy() string {
	if v := Env("HARNESS2_WB_RENDER_PY", ""); v != "" {
		return v
	}
	for _, repo := range []string{WBRepo(), Root()} {
		py := VenvPython(repo)
		if st, err := os.Stat(py); err == nil && !st.IsDir() {
			return py
		}
	}
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// WBMaxJobs returns the WorkBuddy per-substrate job limits. Port of
// config.WB_MAX_JOBS. The returned map is a fresh copy.
func WBMaxJobs() map[string]int {
	return map[string]int{"oc": 1, "cx": 1}
}

// WBMaxTrials returns the WorkBuddy per-substrate trial limits. Port of
// config.WB_MAX_TRIALS. The returned map is a fresh copy.
func WBMaxTrials() map[string]int {
	return map[string]int{"oc": 2, "cx": 2}
}

// ProposerModelByChannel returns the proposer model for each channel. Port of
// config.PROPOSER_MODEL_BY_CHANNEL. The returned map is a fresh copy.
func ProposerModelByChannel() map[string]string {
	improver := ImproverModel()
	return map[string]string{"opencode": improver, "claude_cli": improver}
}

// ValidateModels checks that the configured executor, improver and (when judge
// is true) judge models are usable. Port of config.validate_models.
func ValidateModels(judge bool) error {
	if _, err := Require("HARNESS2_SOLVER_MODEL", "executor rollouts"); err != nil {
		return err
	}
	solver := SolverModelOC()
	improver := ImproverModel()
	if !strings.Contains(solver, "/") || !strings.Contains(improver, "/") {
		return ConfigError{Message: "Executor and improver models must use OpenCode's provider/model syntax"}
	}
	if strings.HasPrefix(solver, "google-vertex") || strings.HasPrefix(improver, "google-vertex") {
		if VertexProject() == "" {
			return ConfigError{Message: "Set GOOGLE_CLOUD_PROJECT for Vertex AI"}
		}
	}
	if judge {
		if _, err := Require("HARNESS2_JUDGE_MODEL", "benchmark judging"); err != nil {
			return err
		}
	}
	return nil
}

// ScrubEnvNames is the port of config.SCRUB_ENV: the runner and host secret
// environment variable names removed from subprocess environments. Treat it as
// read-only.
var ScrubEnvNames = map[string]struct{}{
	"HARNESS2_JUDGE_API_KEY":       {},
	"HARNESS2_BRIDGE_KEY":          {},
	"HARNESS2_CODEX_API_KEY":       {},
	"HARNESS2_MCP_TOKEN":           {},
	"HARNESS2_EMBED_API_KEY":       {},
	"ANTHROPIC_API_KEY":            {},
	"ANTHROPIC_AUTH_TOKEN":         {},
	"ANTHROPIC_BASE_URL":           {},
	"ANTHROPIC_BEDROCK_BASE_URL":   {},
	"CLAUDE_CODE_USE_BEDROCK":      {},
	"OPENAI_API_KEY":               {},
	"GEMINI_API_KEY":               {},
	"GOOGLE_API_KEY":               {},
	"GOOGLE_GENERATIVE_AI_API_KEY": {},
	"GITHUB_TOKEN":                 {},
	"GH_TOKEN":                     {},
	"GITLAB_TOKEN":                 {},
	"GL_TOKEN":                     {},
	"HF_TOKEN":                     {},
	"NPM_TOKEN":                    {},
	"SLACK_BOT_TOKEN":              {},
	"SLACK_WEBHOOK_URL":            {},
	"JIRA_API_TOKEN":               {},
	"DATABASE_URL":                 {},
	"DOCKER_AUTH_CONFIG":           {},
	"AWS_ACCESS_KEY_ID":            {},
	"AWS_SECRET_ACCESS_KEY":        {},
	"AWS_SESSION_TOKEN":            {},
	"AWS_BEARER_TOKEN_BEDROCK":     {},
}

// ScrubEnv returns a copy of base with the ScrubEnvNames removed, except the
// names listed in keep. A nil base means the current process environment. Port
// of config.scrub_env.
func ScrubEnv(base map[string]string, keep ...string) map[string]string {
	src := base
	if src == nil {
		src = make(map[string]string)
		for _, kv := range os.Environ() {
			if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
				src[k] = v
			}
		}
	}
	kept := make(map[string]struct{}, len(keep))
	for _, k := range keep {
		if runtime.GOOS == "windows" {
			k = strings.ToUpper(k)
		}
		kept[k] = struct{}{}
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		if runtime.GOOS == "windows" {
			// Python's os.environ is case-insensitive on Windows and reports
			// upper-cased names (the ambient key is "Path", not "PATH").
			// Normalize so lookups like env["PATH"] and the scrub list work.
			k = strings.ToUpper(k)
		}
		if _, drop := ScrubEnvNames[k]; drop {
			if _, ok := kept[k]; !ok {
				continue
			}
		}
		out[k] = v
	}
	return out
}

// providerKeys is the port of config._PROVIDER_KEYS: the scrubbed credentials
// an OpenCode provider reads for its own credentials.
var providerKeys = map[string][]string{
	"openai": {"OPENAI_API_KEY"},
	"anthropic": {
		"ANTHROPIC_API_KEY",
		"ANTHROPIC_BASE_URL",
	},
	"google": {
		"GOOGLE_API_KEY",
		"GOOGLE_GENERATIVE_AI_API_KEY",
		"GEMINI_API_KEY",
	},
	"amazon-bedrock": {
		"AWS_ACCESS_KEY_ID",
		"AWS_SECRET_ACCESS_KEY",
		"AWS_SESSION_TOKEN",
		"AWS_BEARER_TOKEN_BEDROCK",
	},
}

// ProviderKeys returns the scrubbed credentials an OpenCode "provider/model"
// needs; nil for Vertex and every other provider. Port of config.provider_keys.
func ProviderKeys(model string) []string {
	provider, _, _ := strings.Cut(model, "/")
	keys, ok := providerKeys[provider]
	if !ok {
		return nil
	}
	return slices.Clone(keys)
}
