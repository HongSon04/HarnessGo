package jobbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/tasks"
	"github.com/HongSon04/HarnessGo/v2/internal/config"
	installpkg "github.com/HongSon04/HarnessGo/v2/internal/install"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
	"github.com/HongSon04/HarnessGo/v2/internal/substrate/codex"
	"github.com/HongSon04/HarnessGo/v2/internal/substrate/opencode"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// Install modes per substrate.
var installMode = map[string]string{"oc": "workspace_agents_md", "cx": "codex_root"}

// DefaultTimeout is _DEFAULT_TIMEOUT per substrate.
var defaultTimeout = map[string]int{"oc": 2400, "cx": 3600}

// Runner paths.
func ocRunner() string {
	if p := goRunnerPath(); p != "" {
		return p
	}
	name := "harness2-jb-runner"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(config.Root(), name)
}
func cxRunner() string {
	return filepath.Join(config.ThirdParty(), "jb_runner", "run_benchmark_codex_cli_adapt.sh")
}
func ocBaseHarness() string {
	return filepath.Join(config.ThirdParty(), "jb_runner", "harness_baseline_oc")
}
func cxBaseHarness() string {
	return filepath.Join(config.ThirdParty(), "jb_runner", "codex_base_harness")
}

// Adapter is JobBench behind the BenchmarkAdapter protocol, on either
// substrate.
type Adapter struct {
	SplitFile string
	spec      *model.BenchSpec
	substrate model.Substrate
	timeout   int
	store     string
	subName   string
}

// New builds a JobBench adapter for one substrate ("oc" or "cx").
func New(substrate, splitFile, storeRoot string, timeout int) (*Adapter, error) {
	if substrate != "oc" && substrate != "cx" {
		return nil, fmt.Errorf("JobBench substrate must be 'oc' or 'cx', got %q", substrate)
	}
	a := &Adapter{SplitFile: splitFile, subName: substrate}
	a.spec = MakeSpec(substrate)
	if timeout <= 0 {
		timeout = defaultTimeout[substrate]
	}
	a.timeout = timeout
	if storeRoot != "" {
		a.store = storeRoot
	} else {
		a.store = filepath.Join(config.Runs(), "jb", "dataset")
	}
	if substrate == "oc" {
		a.substrate = &opencode.Substrate{Launcher: a.launchOpencode}
	} else {
		a.substrate = &codex.Substrate{Launcher: a.launchCodex}
	}
	return a, nil
}

// MakeSpec is make_spec: the BenchSpec for the jb cell.
func MakeSpec(substrate string) *model.BenchSpec {
	mode, ok := installMode[substrate]
	if !ok {
		mode = "workspace_agents_md"
	}
	ch := resolveChannel()
	return &model.BenchSpec{
		Name:                 "jb",
		RunsRoot:             filepath.Join(config.Runs(), "jb"),
		InstallMode:          mode,
		Prompts:              JobBenchPrompts("", ""),
		Channels:             map[string]model.ChannelSpec{"proposer": ch, "selector": ch},
		DomainWord:           "profession",
		LeakGlobs:            []string{"RUBRICS.json", "eval_result/**", "expected/**", "reference/**"},
		AllowSubagents:       substrate == "oc",
		ObsTrunc:             config.JBObsTrunc,
		ProposerDeliverables: "contents",
	}
}

func resolveChannel() model.ChannelSpec {
	return model.ChannelSpec{
		Kind:    config.DefaultProposerChannel,
		Model:   config.ImproverModel(),
		Effort:  "high",
		Steps:   120,
		Timeout: 3600,
	}
}

// Spec is the benchmark spec.
func (a *Adapter) Spec() *model.BenchSpec { return a.spec }

// Substrate is the agent framework this cell runs on.
func (a *Adapter) Substrate() model.Substrate { return a.substrate }

// Tasks lists the task ids for a split.
func (a *Adapter) Tasks(split string) []string {
	ids, err := a.TasksE(split)
	if err != nil {
		return nil
	}
	return ids
}

// TasksE lists the task ids for a split, returning the discovery error.
func (a *Adapter) TasksE(split string) ([]string, error) {
	discovered, err := tasks.Discover("jb", "")
	if err != nil {
		return nil, err
	}
	return tasks.Select(discovered, split, a.SplitFile, "jb")
}

// DomainOf is the grouping unit: the profession prefix of the task id.
func (a *Adapter) DomainOf(taskID string) string {
	if i := strings.Index(taskID, "/"); i >= 0 {
		return taskID[:i]
	}
	return taskID
}

// ReferenceDomainOrder is the sorted set of discovered domains.
func (a *Adapter) ReferenceDomainOrder() []string {
	discovered, err := tasks.Discover("jb", "")
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, d := range discovered {
		seen[d] = true
	}
	out := make([]string, 0, len(seen))
	for d := range seen {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// PromptsFor is the task-specific prompt profile.
func (a *Adapter) PromptsFor(taskID string) model.BenchPrompts {
	return JobBenchPrompts(a.DomainOf(taskID), a.DomainOf(taskID))
}

// TaskPrompt is TASK_INSTRUCTIONS.txt, as the agent received it.
func (a *Adapter) TaskPrompt(taskID string) string {
	p := filepath.Join(a.datasetTask(taskID), "task_folder", "TASK_INSTRUCTIONS.txt")
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(data)
}

// TaskFiles is the task's source material directory, when present.
func (a *Adapter) TaskFiles(taskID string) (string, bool) {
	d := filepath.Join(a.datasetTask(taskID), "task_folder")
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d, true
	}
	return "", false
}

func (a *Adapter) datasetTask(taskID string) string {
	return filepath.Join(config.JBRepo(), "dataset", "main", filepath.FromSlash(taskID))
}

func (a *Adapter) outDir(taskID, label string) string {
	return filepath.Join(a.store, filepath.FromSlash(taskID), "model_output", label)
}

func (a *Adapter) trajDir(taskID, label string) string {
	return filepath.Join(a.store, filepath.FromSlash(taskID), "model_traj", label)
}

// taskAndLabel maps a run directory back to (task_id, label).
func (a *Adapter) taskAndLabel(runDir string) (string, string, error) {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(runDir)), "/")
	idx := -1
	for i, p := range parts {
		if p == "model_output" {
			idx = i
			break
		}
	}
	if idx < 2 {
		return "", "", fmt.Errorf("%s is not a JobBench model_output run directory", runDir)
	}
	return strings.Join(parts[idx-2:idx], "/"), parts[len(parts)-1], nil
}

// ensureStoreTask copies the clean task inputs from the dataset into the run
// store, once.
func (a *Adapter) ensureStoreTask(taskID string) (string, error) {
	dst := filepath.Join(a.store, filepath.FromSlash(taskID), "task_folder")
	if st, err := os.Stat(dst); err == nil && st.IsDir() {
		return dst, nil
	}
	src := filepath.Join(a.datasetTask(taskID), "task_folder")
	if st, err := os.Stat(src); err != nil || !st.IsDir() {
		return "", fmt.Errorf("dataset task inputs missing: %s — re-materialise dependencies/job-bench-eval (recipe in dependencies/PINNED.md)", src)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if err := copyTree(src, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Execute runs one rollout. The label carries the whole namespace (run_id, /
// rewritten __).
func (a *Adapter) Execute(taskID string, harnessDir *string, runID string, timeout int) (string, error) {
	label := strings.ReplaceAll(runID, "/", "__")
	out := a.outDir(taskID, label)
	mark := a.trajDir(taskID, label)
	prompt := a.TaskPrompt(taskID)
	filesDir := ""
	if d, ok := a.TaskFiles(taskID); ok {
		filesDir = d
	}
	inputs := runmark.InputsFingerprint(prompt, filesDir)
	hd := ""
	if harnessDir != nil {
		hd = *harnessDir
	}
	if runmark.IsComplete(mark, runmark.CompleteOptions{HarnessDir: hd, MatchHarness: true, Inputs: &inputs}) && a.artifactsIntact(out) {
		_ = os.MkdirAll(out, 0o755)
		return out, nil
	}
	if st, err := os.Stat(out); err == nil && st.IsDir() {
		reason := runmark.WhyNot(mark, runmark.CompleteOptions{HarnessDir: hd, Inputs: &inputs})
		if reason == "reusable" {
			reason = "output fingerprint missing or changed"
		}
		fmt.Printf("  [jb-%s] re-rolling %s: %s\n", a.subName, label, reason)
	}
	_ = os.RemoveAll(out)
	_ = os.RemoveAll(mark)
	cacheDrop(absPath(out))
	reporting, own := a.detailsCandidates(taskID, label)
	if reporting != "" {
		_ = os.Remove(reporting)
	}
	_ = os.RemoveAll(filepath.Dir(own))
	if _, err := a.ensureStoreTask(taskID); err != nil {
		return "", err
	}
	src := a.BaseHarness()
	if hd != "" {
		src = hd
	}
	install, err := a.substrate.Materialise(src, *a.spec, map[string]string{})
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(install.StagingDir)
	if timeout <= 0 {
		timeout = a.timeout
	}
	dirs, err := a.substrate.Execute(taskID, install, []string{runID}, timeout)
	if err != nil {
		return "", err
	}
	_ = os.MkdirAll(out, 0o755)
	fp := ""
	if a.Delivered(out) {
		fp = runmark.Fingerprint(out)
	}
	_, _ = runmark.MarkComplete(mark, runmark.MarkOptions{
		RunID:      runID,
		HarnessDir: hd,
		Inputs:     &inputs,
		Extra:      map[string]any{"output_fingerprint": fp},
	})
	if len(dirs) == 0 {
		return out, nil
	}
	return dirs[0], nil
}

func (a *Adapter) outputFingerprint(runDir string) string {
	if !a.Delivered(runDir) {
		return ""
	}
	return runmark.Fingerprint(runDir)
}

// ArtifactsIntact reports whether the recorded output still matches disk.
func (a *Adapter) ArtifactsIntact(runDir string) bool { return a.artifactsIntact(runDir) }

func (a *Adapter) artifactsIntact(runDir string) bool {
	taskID, label, err := a.taskAndLabel(runDir)
	if err != nil {
		return false
	}
	marker := runmark.ReadMark(a.trajDir(taskID, label))
	if marker == nil {
		return false
	}
	recorded, ok := marker["output_fingerprint"].(string)
	if !ok || recorded != a.outputFingerprint(runDir) {
		return false
	}
	if a.Delivered(runDir) {
		return true
	}
	matches, _ := filepath.Glob(filepath.Join(a.trajDir(taskID, label), "*.jsonl"))
	for _, p := range matches {
		if hasEvents(p) {
			return true
		}
	}
	return false
}

// Delivered reports whether the run produced any file.
func (a *Adapter) Delivered(runDir string) bool {
	st, err := os.Stat(runDir)
	if err != nil || !st.IsDir() {
		return false
	}
	found := false
	_ = filepath.WalkDir(runDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = true
		}
		return nil
	})
	return found
}

func (a *Adapter) launchCommon(req model.RunRequest) (string, string, int, error) {
	if len(req.RunIDs) != 1 {
		return "", "", 0, fmt.Errorf("JobBench rolls one run per invocation (no batch substrate here); got %d run ids", len(req.RunIDs))
	}
	return req.TaskRef, strings.ReplaceAll(req.RunIDs[0], "/", "__"), req.Timeout, nil
}

func (a *Adapter) launchOpencode(req model.RunRequest, install model.Install) ([]string, error) {
	taskID, label, t, err := a.launchCommon(req)
	if err != nil {
		return nil, err
	}
	if err := a.substrate.Preflight(); err != nil {
		return nil, err
	}
	renderDir, err := os.MkdirTemp("", "hrender_"+label+"_")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(renderDir)
	if err := RenderOpencodeTree(install.StagingDir, renderDir, renderCtx(a.DomainOf(taskID))); err != nil {
		return nil, err
	}
	env := config.ScrubEnv(nil, config.ProviderKeys(config.SolverModelOC())...)
	env["TASK_IDS"] = taskID
	env["LABEL"] = label
	env["HARNESS_RENDER_DIR"] = renderDir
	env["AGENT_NAME"] = ""
	env["TASKS_BASE_DIR"] = a.store
	env["OPENCODE_DIR"] = config.OpencodeDir()
	env["MODEL_ID"] = config.SolverModelOC()
	env["TIMEOUT_PER_TASK"] = fmt.Sprintf("%d", t)
	env["MAX_RETRIES"] = "2"
	env["MAX_CONCURRENT"] = "1"
	env["OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX"] = fmt.Sprintf("%d", opencode.OutputTokenMax)
	if err := a.runRunner(ocRunner(), env, 2*t+600, label); err != nil {
		return nil, err
	}
	out, err := a.requireArtifacts(taskID, label)
	if err != nil {
		return nil, err
	}
	return []string{out}, nil
}

func (a *Adapter) launchCodex(req model.RunRequest, install model.Install) ([]string, error) {
	taskID, label, t, err := a.launchCommon(req)
	if err != nil {
		return nil, err
	}
	if err := a.substrate.Preflight(); err != nil {
		return nil, err
	}
	codexHome := config.CodexHomeDir()
	if stale := installpkg.CodexConfigError(); stale != "" {
		return nil, fmt.Errorf("%s", stale)
	}
	env := codex.ExecEnv(nil, codexHome)
	env["HARNESS2_CODEX_BIN"] = filepath.Join(config.CodexDist(), "codex")
	env["TASK_IDS"] = taskID
	env["LABEL"] = label
	env["HARNESS_RENDER_DIR"] = install.StagingDir
	env["TASKS_BASE_DIR"] = a.store
	env["BENCHMARK_MODELS"] = config.SolverModelCX()
	env["MAX_CONCURRENT_PER_MODEL"] = "1"
	env["TIMEOUT_PER_TASK"] = fmt.Sprintf("%d", t)
	env["VERTEX_PROXY_KEY"] = config.VertexProxyKey()
	if err := a.runRunner(cxRunner(), env, t+600, label); err != nil {
		return nil, err
	}
	out, err := a.requireArtifacts(taskID, label)
	if err != nil {
		return nil, err
	}
	return []string{out}, nil
}

func (a *Adapter) runRunner(runner string, env map[string]string, wall int, label string) error {
	argv, err := runnerArgv(runner)
	if err != nil {
		return err
	}
	path := filepath.Dir(config.JBJudgePython()) + string(os.PathListSeparator) + filepath.Dir(config.Bun()) + string(os.PathListSeparator) + env["PATH"]
	env["PATH"] = path
	if err := runDetached(argv, env, wall); err != nil {
		if errors.Is(err, errWallTimeout) {
			return fmt.Errorf("runner wall-timeout (%ds) for %s; artifacts left UNMARKED so the next attempt re-rolls instead of adopting a truncated rollout", wall, label)
		}
		return err
	}
	return nil
}

// goRunnerPath is the Go replacement for jb_opencode_runner.py
// (harness2-jb-runner[.exe]); empty when it has not been built next to this
// binary or at the repository root.
func goRunnerPath() string {
	name := "harness2-jb-runner"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), name))
	}
	candidates = append(candidates, filepath.Join(config.Root(), name))
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// runnerArgv builds the command for one runner path: a .sh runs through bash,
// the native Go JobBench OpenCode runner runs directly, and any other script
// runs with the judge interpreter.
func runnerArgv(runner string) ([]string, error) {
	base := filepath.Base(runner)
	if base == "harness2-jb-runner" || base == "harness2-jb-runner.exe" {
		if goRunner := goRunnerPath(); goRunner != "" {
			return []string{goRunner}, nil
		}
		if _, err := os.Stat(runner); err != nil {
			return nil, fmt.Errorf("JobBench Go runner missing at %s; build it with `go build -o %s ./cmd/harness2-jb-runner`", runner, base)
		}
		return []string{runner}, nil
	}
	if _, err := os.Stat(runner); err != nil {
		return nil, fmt.Errorf("JobBench runner missing: %s", runner)
	}
	if strings.HasSuffix(runner, ".sh") {
		bash, err := exec.LookPath("bash")
		if err != nil {
			return nil, fmt.Errorf("JobBench runner %s needs bash, which is not on PATH", runner)
		}
		return []string{bash, runner}, nil
	}
	py := config.JBJudgePython()
	if _, err := os.Stat(py); err != nil {
		py = "python"
	}
	return []string{py, runner}, nil
}

func (a *Adapter) requireArtifacts(taskID, label string) (string, error) {
	out := a.outDir(taskID, label)
	traj := a.trajDir(taskID, label)
	hasOut := false
	if entries, err := os.ReadDir(out); err == nil && len(entries) > 0 {
		hasOut = true
	}
	if !hasOut {
		hasTraj := false
		if matches, _ := filepath.Glob(filepath.Join(traj, "*.jsonl")); len(matches) > 0 {
			for _, p := range matches {
				if hasEvents(p) {
					hasTraj = true
				}
			}
		}
		kind := "dead agent"
		if hasTraj {
			kind = "trajectory without deliverables"
		}
		return "", fmt.Errorf("JobBench produced no output for %s @ %s (%s: proxy/auth/binary) -- left UNMARKED so the next attempt re-rolls instead of serving an empty rollout as evidence", taskID, label, kind)
	}
	return out, nil
}

// Trajectory renders the newest attempt's event stream via the substrate's
// renderer.
func (a *Adapter) Trajectory(runDir string, obsTrunc int) string {
	taskID, label, err := a.taskAndLabel(runDir)
	if err != nil {
		return fmt.Sprintf("(no trajectory for %s)", runDir)
	}
	td := a.trajDir(taskID, label)
	matches, _ := filepath.Glob(filepath.Join(td, "*.jsonl"))
	if len(matches) == 0 {
		return fmt.Sprintf("(no trajectory for %s @ %s)", taskID, label)
	}
	sort.Slice(matches, func(i, j int) bool {
		si, _ := os.Stat(matches[i])
		sj, _ := os.Stat(matches[j])
		if si == nil || sj == nil {
			return false
		}
		return si.ModTime().After(sj.ModTime())
	})
	// Python calls read_trajectory(files[0], obs_trunc=..., max_chars=8_000_000)
	// without args_trunc, so each substrate's own default applies: oc 400,
	// cx 2000.
	argsTrunc := 400
	if a.subName == "cx" {
		argsTrunc = 2000
	}
	text, _ := a.substrate.ReadTrajectory(matches[0], obsTrunc, 8_000_000, argsTrunc)
	return text
}

// DeliverableFiles is filename -> extracted text.
func (a *Adapter) DeliverableFiles(runDir string) map[string]string {
	if st, err := os.Stat(runDir); err != nil || !st.IsDir() {
		return map[string]string{}
	}
	got := a.extract(runDir)
	files, _ := got["files"].(map[string]any)
	out := map[string]string{}
	for k, v := range files {
		out[k] = strOf(v)
	}
	return out
}

// DeliverableImages lists the image paths the judge's reader would pick up.
func (a *Adapter) DeliverableImages(runDir string) []string {
	if st, err := os.Stat(runDir); err != nil || !st.IsDir() {
		return nil
	}
	got := a.extract(runDir)
	switch raw := got["images"].(type) {
	case []string:
		out := make([]string, len(raw))
		copy(out, raw)
		return out
	case []any:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			out = append(out, strOf(item))
		}
		return out
	default:
		return []string{}
	}
}

// DeliverableText is the deliverable CONTENTS (the judge's flat rendering).
func (a *Adapter) DeliverableText(runDir string) string {
	if st, err := os.Stat(runDir); err != nil || !st.IsDir() {
		return ""
	}
	got := a.extract(runDir)
	return strOf(got["flat"])
}

// BaseHarness is the unmodified starting harness for this substrate.
func (a *Adapter) BaseHarness() string {
	base := ocBaseHarness()
	if a.subName == "cx" {
		base = cxBaseHarness()
	}
	return base
}

// ValidateTree: JobBench adds no environment invariant beyond the framework
// rules.
func (a *Adapter) ValidateTree(t model.Tree) error { return nil }

// Preflight checks everything money-adjacent before a rollout is paid for.
func (a *Adapter) Preflight() error {
	if err := a.substrate.Preflight(); err != nil {
		return err
	}
	judgePy := filepath.Join(config.JBRepo(), "eval", "judge.py")
	if _, err := os.Stat(judgePy); err != nil {
		return fmt.Errorf("upstream JobBench judge missing at %s; run harness2 setup jb", judgePy)
	}
	if a.subName == "cx" {
		if _, err := config.Require("HARNESS2_CODEX_API_KEY", "JB codex cells"); err != nil {
			return err
		}
		// The rollout reads the endpoint from CODEX_HOME/config.toml, not from
		// the environment; refuse to report ready for an endpoint the run
		// would never contact.
		if stale := installpkg.CodexConfigError(); stale != "" {
			return fmt.Errorf("%s", stale)
		}
	}
	py := config.JBJudgePython()
	if _, err := os.Stat(py); err != nil {
		return fmt.Errorf("JB judge interpreter missing at %s; run harness2 setup jb", py)
	}
	return nil
}

func (a *Adapter) detailsCandidates(taskID, label string) (string, string) {
	er := filepath.Join(a.store, filepath.FromSlash(taskID), "eval_result")
	safe := strings.ReplaceAll(strings.Split(config.JBJudgeModel(), "/")[len(strings.Split(config.JBJudgeModel(), "/"))-1], ".", "-")
	reporting := ""
	if pattern := config.JBReportingJudgeDetails; pattern != "" {
		reporting = filepath.Join(er, strings.ReplaceAll(pattern, "{label}", label))
	}
	return reporting, filepath.Join(er, "eval_"+label, safe+"_judge.json")
}

// Score judges one run. nil means the judge FAILED, which is not a zero.
func (a *Adapter) Score(runDir, taskID string) (map[string]any, error) {
	label := filepath.Base(runDir)
	reporting, own := a.detailsCandidates(taskID, label)
	for _, details := range []string{reporting, own} {
		if details == "" {
			continue
		}
		if got := a.readDetails(details); got != nil {
			return parseDetails(got), nil
		}
	}
	if !a.Delivered(runDir) {
		return a.noOutputScore(taskID), nil
	}
	if !a.runJudge(taskID, label, runDir) {
		return nil, nil
	}
	if got := a.readDetails(own); got != nil {
		return parseDetails(got), nil
	}
	return nil, nil
}

// errWallTimeout marks a runDetached call that hit its wall timeout (as
// opposed to a runner that exited non-zero or failed to start).
var errWallTimeout = errors.New("wall timeout")

// runDetached runs a command in its own process group and kills the group on a
// wall timeout.
func runDetached(argv []string, env map[string]string, timeout int) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = envList(env)
	setDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(time.Duration(timeout) * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return fmt.Errorf("Benchmark runner exited with status %d", ee.ExitCode())
			}
			return fmt.Errorf("Benchmark runner exited with status %v", err)
		}
		return nil
	case <-timer.C:
		killDetached(cmd)
		<-done
		return fmt.Errorf("%w after %ds", errWallTimeout, timeout)
	}
}

var _ = sync.Once{}
var _ = json.Marshal
var _ = tree.IsTree
