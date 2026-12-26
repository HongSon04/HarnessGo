package workbuddy

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/tasks"
	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/runmark"
	"github.com/HongSon04/HarnessGo/v2/internal/substrate/codex"
	"github.com/HongSon04/HarnessGo/v2/internal/substrate/opencode"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// TrajMaxChars is TRAJ_MAX_CHARS.
const TrajMaxChars = 2_000_000

// EphemeralPrefix is EPHEMERAL_PREFIX.
const EphemeralPrefix = "_ab-"

const harborNameMax = 32

var trialRe = regexp.MustCompile(`^(.+)__[A-Za-z0-9]+$`)
var labelSanitizeRe = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// LabelSanitize is label_sanitize.
func LabelSanitize(s string) string {
	return labelSanitizeRe.ReplaceAllString(s, "-")
}

func harnessOC(fork bool) string {
	name := "opencode"
	if fork {
		name = "oc-harness"
	}
	return name + "/" + config.WBOCVersion
}

func harnessCX() string {
	return "codex-harness/" + config.WBCXVersion
}

func joinParts(parts ...string) string {
	var out []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n\n")
}

var nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)
var multiUnderscoreRe = regexp.MustCompile(`_+`)

func norm(value string) string {
	out := nonAlnumRe.ReplaceAllString(strings.ToLower(value), "_")
	out = multiUnderscoreRe.ReplaceAllString(out, "_")
	return strings.Trim(out, "_")
}

func lookup(table map[string]string, value string) string {
	if text, ok := table[value]; ok {
		return text
	}
	key := norm(value)
	for name, text := range table {
		if norm(name) == key {
			return text
		}
	}
	return ""
}

// WorkBuddyPrompts is workbuddy_prompts: the subset profile plus its
// role/category overlay.
func WorkBuddyPrompts(subset, domain string) (model.BenchPrompts, error) {
	key := norm(subset)
	base, ok := WorkBuddyBases[key]
	if !ok {
		return model.BenchPrompts{}, fmt.Errorf("unknown WorkBuddy subset %s; expected code, web or office", pyReprStr(subset))
	}
	guidance := lookup(WorkBuddyDomains[key], domain)
	base.DomainGuidance = joinParts(base.DomainGuidance, guidance)
	return base, nil
}

func unitFloat(v any) *float64 {
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case float32:
		f = float64(t)
	case int:
		f = float64(t)
	case int64:
		f = float64(t)
	case json.Number:
		got, err := t.Float64()
		if err != nil {
			return nil
		}
		f = got
	case bool:
		if t {
			f = 1
		}
	case string:
		got, ok := pyFloatFromString(t)
		if !ok {
			return nil
		}
		f = got
	default:
		return nil
	}
	if f >= 0 && f <= 1 {
		return &f
	}
	return nil
}

func intOrNone(v any) *int {
	switch t := v.(type) {
	case bool:
		n := 0
		if t {
			n = 1
		}
		return &n
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return nil
		}
		n := int(t)
		return &n
	case int:
		n := t
		return &n
	case int64:
		n := int(t)
		return &n
	case json.Number:
		if n, err := t.Int64(); err == nil {
			got := int(n)
			return &got
		}
		if f, err := t.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			got := int(f)
			return &got
		}
	case string:
		if n, ok := pyIntFromString(t); ok {
			return &n
		}
	}
	return nil
}

// ScoreFromPayload mirrors the bench scorer's precedence: reward > overall >
// test_pass_rate > tests_passed/tests_total. Values outside [0,1] are rejected,
// not clamped.
func ScoreFromPayload(payload map[string]any) *float64 {
	for _, key := range []string{"reward", "overall", "test_pass_rate"} {
		if sc := unitFloat(payload[key]); sc != nil {
			return sc
		}
	}
	passed := intOrNone(payload["tests_passed"])
	total := intOrNone(payload["tests_total"])
	if passed != nil && total != nil && *total > 0 {
		f := float64(*passed) / float64(*total)
		if f < 0 {
			f = 0
		}
		if f > 1 {
			f = 1
		}
		return &f
	}
	return nil
}

func trialFinished(trial string) bool {
	st, err := os.Stat(filepath.Join(trial, "verifier", "score.json"))
	return err == nil && !st.IsDir()
}

func jsonOrNone(p string) map[string]any {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		return nil
	}
	return got
}

func trialGraded(trial string) bool {
	payload := jsonOrNone(filepath.Join(trial, "verifier", "score.json"))
	if payload == nil {
		return false
	}
	return ScoreFromPayload(payload) != nil
}

var maxJobs = config.WBMaxJobs()
var maxTrials = config.WBMaxTrials()

var slotMu sync.Mutex
var slots = map[string]chan struct{}{
	"oc": make(chan struct{}, max(1, maxJobs["oc"])),
	"cx": make(chan struct{}, max(1, maxJobs["cx"])),
}

var labelLocksMu sync.Mutex
var labelLocks = map[string]*sync.Mutex{}

func labelLock(label string) *sync.Mutex {
	labelLocksMu.Lock()
	defer labelLocksMu.Unlock()
	if l, ok := labelLocks[label]; ok {
		return l
	}
	l := &sync.Mutex{}
	labelLocks[label] = l
	return l
}

func conc(substrate string) int {
	j := maxJobs[substrate]
	if j == 0 {
		j = 1
	}
	return max(1, maxTrials[substrate]/j)
}

func logf(msg string) {
	fmt.Printf("[%s] wb | %s\n", time.Now().Format("15:04:05"), msg)
}

// SweepOrphans deletes ephemeral job YAMLs left by a killed run; scoped to our
// own prefix.
func SweepOrphans(maxAgeS int) int {
	jobsDir := filepath.Join(config.WBRepo(), "configs", "jobs")
	matches, _ := filepath.Glob(filepath.Join(jobsDir, EphemeralPrefix+"*.yaml"))
	n := 0
	now := time.Now()
	for _, f := range matches {
		st, err := os.Stat(f)
		if err != nil {
			continue
		}
		if now.Sub(st.ModTime()).Seconds() > float64(maxAgeS) {
			if os.Remove(f) == nil {
				n++
			}
		}
	}
	return n
}

func jobYAML(subset Subset, substrate, label string, taskList []string, ws string, k int, jobsDirAbs string) string {
	var selLines []string
	for _, t := range taskList {
		selLines = append(selLines, "    - "+t)
	}
	sel := strings.Join(selLines, "\n")
	var extra string
	var harness string
	if substrate == "oc" {
		fork := ws != ""
		harness = harnessOC(fork)
		hp := map[string]string{"OPENCODE_VARIANT": "high"}
		if ws != "" {
			hp["WB_HARNESS_WS"] = resolveAbs(ws)
			composed := filepath.Join(ws, "_composed", "prompt.j2")
			if st, err := os.Stat(composed); err == nil && !st.IsDir() {
				hp["prompt_template_path"] = resolveAbs(composed)
			}
		}
		keys := make([]string, 0, len(hp))
		for key := range hp {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var hpLines []string
		for _, key := range keys {
			hpLines = append(hpLines, fmt.Sprintf("  %s: %s", key, pyJSONStringASCII(hp[key])))
		}
		extra = "harness_params_override:\n" + strings.Join(hpLines, "\n") + "\n"
	} else {
		harness = harnessCX()
		hp := map[string]string{"CODEX_MODEL": config.SolverModelCX()}
		if ws != "" {
			hp["WB_HARNESS_WS"] = resolveAbs(ws)
		}
		keys := make([]string, 0, len(hp))
		for key := range hp {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var hpLines []string
		for _, key := range keys {
			hpLines = append(hpLines, fmt.Sprintf("  %s: %s", key, pyJSONStringASCII(hp[key])))
		}
		hpBlock := ""
		if len(hp) > 0 {
			hpBlock = "harness_params_override:\n" + strings.Join(hpLines, "\n") + "\n"
		}
		proxyKey := pyJSONStringASCII(config.VertexProxyKey())
		containerURL := pyJSONStringASCII(config.CodexContainerURL())
		extra = "extra_allowed_hosts:\n" +
			"  - host.docker.internal\n" +
			"environment_override:\n" +
			"  mounts:\n" +
			"    - type: bind\n" +
			"      source: " + config.CodexDist() + "\n" +
			"      target: /opt/codex\n" +
			"      read_only: true\n" +
			"env_override:\n" +
			"  VERTEX_PROXY_KEY: " + proxyKey + "\n" +
			"  VERTEXAI_LOCATION: " + config.VertexRegion() + "\n" +
			"  CODEX_BRIDGE_URL: " + containerURL + "\n" +
			hpBlock
	}
	judge := ""
	if subset.LLMJudgeModel != "" {
		judge = "llm_judge_override:\n  model: " + subset.LLMJudgeModel + "\n"
	}
	head := fmt.Sprintf("# GENERATED by harness2 (workbuddy adapter) -- ephemeral, safe to delete. label=%s\n", label)
	return head + fmt.Sprintf(`model: %s
harness: %s
dataset: datasets/%s/tasks
harness_backend: local
model_connection: %s
n_attempts: %d
jobs_dir: %s
task_selection:
  mode: name
  names:
%s
orchestrator_override:
  n_concurrent_trials: %d
%s%s`, config.WBSolverModel, harness, subset.DatasetID, config.WBModelConnection, k, jobsDirAbs, sel, conc(substrate), extra, judge)
}

func runDirs(labelDir string) []string {
	entries, err := os.ReadDir(labelDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, filepath.Join(labelDir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func trialsIn(runDirsList []string, taskID, subset string) []string {
	var out []string
	for _, run := range runDirsList {
		entries, err := os.ReadDir(run)
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			d := filepath.Join(run, name)
			st, err := os.Stat(d)
			if err != nil || !st.IsDir() {
				continue
			}
			m := trialRe.FindStringSubmatch(name)
			if m == nil {
				continue
			}
			resolved, err := ResolveTask(m[1], subset)
			if err == nil && resolved == taskID {
				out = append(out, d)
			}
		}
	}
	return out
}

// RunBatch rolls tasks k times each under harness workspace ws, returning the
// run dirs THIS invocation created.
func RunBatch(subset Subset, substrate, labelDir, label string, taskList []string, ws string, k int, done func(string) bool, need func(string) int, timeoutS int) []string {
	lock := labelLock(label)
	lock.Lock()
	defer lock.Unlock()

	var todo []string
	for _, t := range taskList {
		if !done(t) {
			todo = append(todo, t)
		}
	}
	if len(todo) == 0 {
		logf(fmt.Sprintf("%s: all %d task(s) already complete -- skipping", label, len(taskList)))
		return nil
	}
	if len(todo) < len(taskList) {
		logf(fmt.Sprintf("%s: resuming, %d of %d already done", label, len(taskList)-len(todo), len(taskList)))
	}
	if need != nil {
		short := 1
		for _, t := range todo {
			if n := need(t); n > short {
				short = n
			}
		}
		if short != k {
			logf(fmt.Sprintf("%s: partial resume, asking for %d attempt(s) not %d", label, short, k))
		}
		k = short
	}

	before := map[string]bool{}
	for _, d := range runDirs(labelDir) {
		before[d] = true
	}
	sortedTodo := append([]string(nil), todo...)
	sort.Strings(sortedTodo)
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%s|%s", label, subset.Name, pyReprList(sortedTodo))))
	digest := hex.EncodeToString(h[:])[:8]
	sanitized := LabelSanitize(label)
	if rs := []rune(sanitized); len(rs) > 40 {
		sanitized = string(rs[:40])
	}
	slug := fmt.Sprintf("%s%s-%s", EphemeralPrefix, sanitized, digest)
	yamlPath := filepath.Join(config.WBRepo(), "configs", "jobs", slug+".yaml")
	if err := os.MkdirAll(labelDir, 0o755); err != nil {
		logf(fmt.Sprintf("%s: could not create label dir %s: %v", label, labelDir, err))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(yamlPath), 0o755); err != nil {
		logf(fmt.Sprintf("%s: could not create jobs dir %s: %v", label, filepath.Dir(yamlPath), err))
		return nil
	}
	if err := os.WriteFile(yamlPath, []byte(jobYAML(subset, substrate, label, todo, ws, k, labelDir)), 0o644); err != nil {
		logf(fmt.Sprintf("%s: could not write job YAML %s: %v", label, yamlPath, err))
		return nil
	}

	if timeoutS <= 0 {
		timeoutS = int(float64(len(todo)*k)/float64(conc(substrate))*3600*1.2 + 900)
	}
	env := config.ScrubEnv(nil)
	env["NO_FORCE_BUILD"] = "1"
	env["HARNESS2_WB_VERTEX_URL"] = config.VertexOpenAIURL() + "/chat/completions"

	slot, ok := slots[substrate]
	if !ok {
		_ = os.Remove(yamlPath)
		logf(fmt.Sprintf("%s: unknown substrate %q", label, substrate))
		return nil
	}
	slot <- struct{}{}
	defer func() { <-slot }()
	logf(fmt.Sprintf("%s: %d task(s) x k=%d [%s]", label, len(todo), k, substrate))
	cmd := exec.Command("uv", "run", "./scripts/run.sh", "--job", slug)
	cmd.Dir = config.WBRepo()
	cmd.Env = envList(env)
	setDetached(cmd)
	var out, errBuf strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	runErr := runCommandWithTimeout(cmd, label, timeoutS, &errBuf)
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			logf(fmt.Sprintf("%s: run.sh exit %d (partial results are still usable) :: %s", label, ee.ExitCode(), tail(errBuf.String(), 300)))
		}
	}
	_ = os.Remove(yamlPath)
	var created []string
	for _, d := range runDirs(labelDir) {
		if !before[d] {
			created = append(created, d)
		}
	}
	sort.Strings(created)
	return created
}

// runCommandWithTimeout runs cmd with Python run_batch's timeout contract:
// on expiry the whole process group gets SIGTERM, a 180s grace, then SIGKILL.
func runCommandWithTimeout(cmd *exec.Cmd, label string, timeoutS int, errBuf *strings.Builder) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(time.Duration(timeoutS) * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		logf(fmt.Sprintf("%s: TIMEOUT after %ds -- stopping the job group", label, timeoutS))
		terminateGroup(cmd)
		var err error
		select {
		case err = <-done:
		case <-time.After(180 * time.Second):
			killGroup(cmd)
			select {
			case err = <-done:
			case <-time.After(180 * time.Second):
				err = <-done
			}
		}
		errBuf.Reset()
		errBuf.WriteString("[timeout: job group killed]")
		return err
	}
}

// SpecFor is spec_for: the BenchSpec for one (subset, substrate) cell.
func SpecFor(subset, substrate string) *model.BenchSpec {
	s := Subsets[subset]
	ch := model.ChannelSpec{
		Kind:    config.DefaultProposerChannel,
		Model:   config.ImproverModel(),
		Effort:  "high",
		Steps:   120,
		Timeout: 3600,
	}
	mode := "home_dir_jinja"
	if substrate != "oc" {
		mode = "codex_root"
	}
	deliverables := "contents"
	if subset == "code" {
		deliverables = "names"
	}
	prompts, _ := WorkBuddyPrompts(subset, "")
	return &model.BenchSpec{
		Name:                 "wb-" + subset,
		RunsRoot:             filepath.Join(config.Runs(), "wb", subset),
		InstallMode:          mode,
		Prompts:              prompts,
		Channels:             map[string]model.ChannelSpec{"proposer": ch, "selector": ch},
		DomainWord:           "category",
		LeakGlobs:            s.LeakGlobs,
		AllowSubagents:       substrate == "oc",
		ObsTrunc:             50000,
		ProposerDeliverables: deliverables,
		StateDeliverable:     true,
	}
}

// Adapter is one (subset, substrate) cell of WB-Bench.
type Adapter struct {
	SplitFile  string
	subset     string
	subsetInfo Subset
	spec       *model.BenchSpec
	substrate  model.Substrate
	subName    string
}

// New builds a WorkBuddy adapter for one (subset, substrate) cell.
func New(subset, substrate, splitFile string) (*Adapter, error) {
	info, ok := Subsets[subset]
	if !ok {
		return nil, fmt.Errorf("unknown subset %s; one of %s", pyReprStr(subset), pyReprList([]string{"code", "office", "web"}))
	}
	if substrate != "oc" && substrate != "cx" {
		return nil, fmt.Errorf("unknown substrate %s; one of %s", pyReprStr(substrate), pyReprList([]string{"cx", "oc"}))
	}
	a := &Adapter{SplitFile: splitFile, subset: subset, subsetInfo: info, subName: substrate}
	a.spec = SpecFor(subset, substrate)
	if substrate == "oc" {
		a.substrate = &opencode.Substrate{Launcher: a.launch}
	} else {
		a.substrate = &codex.Substrate{Launcher: a.launch}
	}
	return a, nil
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
	discovered, err := tasks.Discover("wb", a.subset)
	if err != nil {
		return nil, err
	}
	return tasks.Select(discovered, split, a.SplitFile, "wb-"+a.subset)
}

// DomainOf is the grouping unit: the dataset-provided role/category.
func (a *Adapter) DomainOf(taskID string) string {
	discovered, err := tasks.Discover("wb", a.subset)
	if err != nil {
		return ""
	}
	return discovered[taskID]
}

// ReferenceDomainOrder is the sorted set of discovered domains.
func (a *Adapter) ReferenceDomainOrder() []string {
	discovered, err := tasks.Discover("wb", a.subset)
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

// PromptsFor is the subset profile plus its role/category overlay.
func (a *Adapter) PromptsFor(taskID string) model.BenchPrompts {
	bp, _ := WorkBuddyPrompts(a.subset, a.DomainOf(taskID))
	return bp
}

// TaskPrompt is instruction.md verbatim.
func (a *Adapter) TaskPrompt(taskID string) string {
	p := filepath.Join(a.subsetInfo.TasksDir(), filepath.FromSlash(taskID), "instruction.md")
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return decodeTextFile(data)
}

// TaskFiles is the task directory; spec.leak_globs strips the answer key before
// any copy.
func (a *Adapter) TaskFiles(taskID string) (string, bool) {
	d := filepath.Join(a.subsetInfo.TasksDir(), filepath.FromSlash(taskID))
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d, true
	}
	return "", false
}

func (a *Adapter) label(runID string, n int) (string, error) {
	label := strings.ReplaceAll(runID, "/", "__")
	if n > 1 {
		label += fmt.Sprintf("__x%d", n)
	}
	prefix := a.spec.Name + "-" + a.substrate.Name() + "-"
	if !strings.HasPrefix(label, prefix) {
		return "", fmt.Errorf("run id %s does not belong to this cell (expected a namespace starting %s); labels are constructed by core.schedule.ns only", pyReprStr(runID), pyReprStr(prefix))
	}
	return label, nil
}

func (a *Adapter) labelDir(label string) string {
	return filepath.Join(a.spec.RunsRoot, "rollouts", LabelSanitize(label))
}

func (a *Adapter) trials(label, taskID string) []string {
	return trialsIn(runDirs(a.labelDir(label)), taskID, a.subset)
}

func (a *Adapter) rank(trials []string) []string {
	newest := append([]string(nil), trials...)
	sort.SliceStable(newest, func(i, j int) bool {
		si, _ := os.Stat(newest[i])
		sj, _ := os.Stat(newest[j])
		if si == nil || sj == nil {
			return false
		}
		return si.ModTime().After(sj.ModTime())
	})
	graded := []string{}
	ungraded := []string{}
	for _, t := range newest {
		if trialGraded(t) {
			graded = append(graded, t)
		} else {
			ungraded = append(ungraded, t)
		}
	}
	return append(graded, ungraded...)
}

func (a *Adapter) cellIdentity() map[string]string {
	solver := config.SolverModelOC()
	if a.subName != "oc" {
		solver = config.SolverModelCX()
	}
	return map[string]string{
		"solver":     solver,
		"oc_ver":     config.WBOCVersion,
		"connection": config.WBModelConnection,
	}
}

func (a *Adapter) identityMatches(trial string) bool {
	m := runmark.ReadMark(trial)
	if m == nil {
		return false
	}
	for key, val := range a.cellIdentity() {
		if got, ok := m[key].(string); !ok || got != val {
			return false
		}
	}
	return true
}

func (a *Adapter) reusable(trial string, harnessDir *string) bool {
	if !trialFinished(trial) {
		return false
	}
	hd := ""
	if harnessDir != nil {
		hd = *harnessDir
	}
	if !runmark.IsComplete(trial, runmark.CompleteOptions{HarnessDir: hd, MatchHarness: true}) {
		return false
	}
	return a.identityMatches(trial)
}

func (a *Adapter) install(harnessDir *string) (model.Install, error) {
	if harnessDir == nil {
		return model.Install{StagingDir: a.spec.RunsRoot, Fingerprint: "base", Extras: map[string]string{"install_mode": "none"}}, nil
	}
	return a.substrate.Materialise(*harnessDir, *a.spec, map[string]string{})
}

func dropStaging(install model.Install) {
	if install.Fingerprint != "base" {
		_ = os.RemoveAll(install.StagingDir)
	}
}

func (a *Adapter) launch(req model.RunRequest, install model.Install) ([]string, error) {
	ws := ""
	if install.Fingerprint != "base" {
		ws = install.StagingDir
	}
	k := len(req.RunIDs)
	if k == 0 {
		return nil, fmt.Errorf("no run ids provided")
	}
	label, err := a.label(req.RunIDs[0], k)
	if err != nil {
		return nil, err
	}
	if a.subName == "cx" {
		if p, ok := a.substrate.(*codex.Substrate); ok {
			if err := p.Preflight(); err != nil {
				return nil, err
			}
		}
		if err := requireCodexBridge(); err != nil {
			return nil, err
		}
	}
	have := func(taskID string) int {
		n := 0
		for _, t := range a.trials(label, taskID) {
			if trialFinished(t) && markMatches(t, install.Fingerprint) && a.identityMatches(t) {
				n++
			}
		}
		return n
	}
	newDirs := RunBatch(a.subsetInfo, a.subName, a.labelDir(label), label, []string{req.TaskRef}, ws, k,
		func(tid string) bool { return have(tid) >= k },
		func(tid string) int { return k - have(tid) },
		req.Timeout)
	var fresh []string
	for _, t := range trialsIn(newDirs, req.TaskRef, a.subset) {
		if trialFinished(t) {
			fresh = append(fresh, t)
		}
	}
	return a.rank(fresh), nil
}

// Execute runs one rollout = a one-task Harbor batch, idempotent by run id and
// harness id.
func (a *Adapter) Execute(taskID string, harnessDir *string, runID string, timeout int) (string, error) {
	label, err := a.label(runID, 1)
	if err != nil {
		return "", err
	}
	var usable []string
	for _, t := range a.trials(label, taskID) {
		if a.reusable(t, harnessDir) {
			usable = append(usable, t)
		}
	}
	if len(usable) > 0 {
		best := usable[0]
		var bestTime time.Time
		for _, t := range usable {
			st, _ := os.Stat(t)
			if st != nil && st.ModTime().After(bestTime) {
				best = t
				bestTime = st.ModTime()
			}
		}
		return best, nil
	}
	install, err := a.install(harnessDir)
	if err != nil {
		return "", err
	}
	defer dropStaging(install)
	fresh, err := a.substrate.Execute(taskID, install, []string{runID}, timeout)
	if err != nil {
		return "", err
	}
	if len(fresh) == 0 {
		return "", fmt.Errorf("Harbor produced no finished trial for %s / %s", label, taskID)
	}
	chosen := fresh[0]
	extra := map[string]any{}
	for k, v := range a.cellIdentity() {
		extra[k] = v
	}
	hd := ""
	if harnessDir != nil {
		hd = *harnessDir
	}
	if _, err := runmark.MarkComplete(chosen, runmark.MarkOptions{RunID: runID, HarnessDir: hd, Extra: extra}); err != nil {
		return "", err
	}
	return chosen, nil
}

// ExecuteMany runs k replicates in ONE batch.
func (a *Adapter) ExecuteMany(taskID string, harnessDir *string, runIDs []string) ([]string, error) {
	if len(runIDs) == 0 {
		return nil, nil
	}
	k := len(runIDs)
	label, err := a.label(runIDs[0], k)
	if err != nil {
		return nil, err
	}
	mine := func() []string {
		var out []string
		for _, t := range a.trials(label, taskID) {
			if a.reusable(t, harnessDir) {
				out = append(out, t)
			}
		}
		return out
	}
	got := mine()
	if len(got) < k {
		install, err := a.install(harnessDir)
		if err != nil {
			return nil, err
		}
		defer dropStaging(install)
		fresh, err := a.substrate.Execute(taskID, install, runIDs, 0)
		if err != nil {
			return nil, err
		}
		extra := map[string]any{}
		for key, v := range a.cellIdentity() {
			extra[key] = v
		}
		hd := ""
		if harnessDir != nil {
			hd = *harnessDir
		}
		for _, t := range fresh {
			if runmark.ReadMark(t) == nil {
				if _, err := runmark.MarkComplete(t, runmark.MarkOptions{RunID: runIDs[0], HarnessDir: hd, Extra: extra}); err != nil {
					return nil, err
				}
			}
		}
		got = mine()
	}
	ranked := a.rank(got)
	if len(ranked) > k {
		ranked = ranked[:k]
	}
	return ranked, nil
}

// Delivered reports whether this rollout produced an artifact, counted over
// artifact BODIES only.
func (a *Adapter) Delivered(runDir string) bool {
	n, err := BodyChars(runDir, a.subset)
	if err != nil {
		return false
	}
	return n >= 200
}

// TrajectoryPath is the capture stream path.
func (a *Adapter) TrajectoryPath(runDir string) string {
	stream := "oc-output.txt"
	if a.subName != "oc" {
		stream = "codex-output.jsonl"
	}
	return filepath.Join(runDir, "agent", stream)
}

// Trajectory renders the capture stream in the shared grammar.
func (a *Adapter) Trajectory(runDir string, obsTrunc int) string {
	f := a.TrajectoryPath(runDir)
	if st, err := os.Stat(f); err != nil || st.IsDir() {
		return "(no trajectory)"
	}
	argsTrunc := 400
	if a.subName != "oc" {
		argsTrunc = 2000
	}
	text, _ := a.substrate.ReadTrajectory(f, obsTrunc, TrajMaxChars, argsTrunc)
	return text
}

// DeliverableFiles is filename -> our rendering of the agent's own bytes.
func (a *Adapter) DeliverableFiles(runDir string) map[string]string {
	files, _ := Render(runDir, a.subset)
	if files == nil {
		return map[string]string{}
	}
	return files
}

// DeliverableListing is the deliverable NAMES only.
func (a *Adapter) DeliverableListing(runDir string) []string {
	names, _ := Listing(runDir, a.subset)
	return names
}

// DeliverableText is the rendered artifact as one document.
func (a *Adapter) DeliverableText(runDir string) string {
	text, _ := FlatText(runDir, a.subset)
	return text
}

// DeliverableAssets lists the raw binary artifacts for office.
func (a *Adapter) DeliverableAssets(runDir string) []string {
	if a.subset != "office" {
		return []string{}
	}
	raw, _ := RawFiles(runDir, a.subset)
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.Path)
	}
	return out
}

var baseMu sync.Mutex
var baseDone = map[string]bool{}

// BaseHarness is H0, the starting harness the improvement pass edits,
// materialised once per process.
func (a *Adapter) BaseHarness() string {
	d := filepath.Join(a.spec.RunsRoot, fmt.Sprintf("_base_harness_%s_%d", a.subName, os.Getpid()))
	baseMu.Lock()
	defer baseMu.Unlock()
	if !baseDone[d] {
		if a.subName == "oc" {
			_, _ = tree.WriteTree(opencode.Surface, model.Tree{
				"systemprompt.md":                    "",
				"guardrails.md":                      "",
				"LongTermMEMORY.md":                  "",
				"tool_descriptions/tool_guidance.md": "",
			}, d, true)
		} else {
			_, _ = tree.WriteTree(codex.Surface, model.Tree{
				"AGENTS.md": "Follow the task instructions and complete the requested work in the workspace, writing every deliverable where the instructions say.",
			}, d, true)
		}
		baseDone[d] = true
	}
	return d
}

// ValidateTree checks the Jinja invariant on the composed template for oc;
// nothing for cx.
func (a *Adapter) ValidateTree(t model.Tree) error {
	if a.subName != "oc" {
		return nil
	}
	td, err := os.MkdirTemp("", "wb-validate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(td)
	staged, err := tree.WriteTree(opencode.Surface, t, filepath.Join(td, "h"), true)
	if err != nil {
		return err
	}
	return opencode.AssertJinjaSafe(opencode.ComposePrompt(staged))
}

// Preflight checks the benchmark checkout and executor before starting
// containers.
func (a *Adapter) Preflight() error {
	if _, err := exec.LookPath("uv"); err != nil {
		return fmt.Errorf("`uv` is not on PATH; WB batches run as `uv run ./scripts/run.sh` inside the benchmark repo (see docs/BENCHMARKS.md)")
	}
	repo := config.WBRepo()
	if st, err := os.Stat(filepath.Join(repo, "scripts", "run.sh")); err != nil || st.IsDir() {
		return fmt.Errorf("the WorkBuddy-Bench checkout at %s has no scripts/run.sh \u2014 run harness2 setup wb", repo)
	}
	var slugs []string
	if a.subName == "oc" {
		slugs = []string{harnessOC(false), harnessOC(true)}
	} else {
		slugs = []string{harnessCX()}
	}
	for _, slug := range slugs {
		family, ver, _ := strings.Cut(slug, "/")
		entry := filepath.Join(repo, "configs", "harnesses", family, "versions", ver+".yaml")
		if st, err := os.Stat(entry); err != nil || st.IsDir() {
			return fmt.Errorf("harness entry %s is missing at %s \u2014 the harness configs ship as third_party/wb_runner/configs/harnesses/; run harness2 setup wb", pyReprStr(slug), entry)
		}
	}
	if a.subName == "cx" {
		if p, ok := a.substrate.(*codex.Substrate); ok {
			if err := p.Preflight(); err != nil {
				return err
			}
		}
		return requireCodexBridge()
	}
	if p, ok := a.substrate.(*opencode.Substrate); ok {
		return p.Preflight()
	}
	return nil
}

func (a *Adapter) killed(runDir string) bool {
	data, err := os.ReadFile(a.TrajectoryPath(runDir))
	if err != nil {
		return false
	}
	lines := strings.Split(decodeTextFile(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		ln := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(ln, "{") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			return false
		}
		if t, _ := ev["type"].(string); t == "error" {
			return true
		}
		if _, ok := ev["error"].(map[string]any); ok {
			return true
		}
		return false
	}
	return false
}

// Score reads the verifier's own score.json; missing or unparseable is a JUDGE
// failure and returns nil, never 0.
func (a *Adapter) Score(runDir, taskID string) (map[string]any, error) {
	if !a.Delivered(runDir) && a.killed(runDir) {
		return nil, nil
	}
	payload := jsonOrNone(filepath.Join(runDir, "verifier", "score.json"))
	if payload == nil {
		return nil, nil
	}
	sc := ScoreFromPayload(payload)
	if sc == nil {
		return nil, nil
	}
	return map[string]any{
		"n_passed":   int(math.RoundToEven(*sc * 100)),
		"n_criteria": 100,
		"all_pass":   *sc >= 1.0,
		"raw_score":  *sc,
	}, nil
}

func markMatches(trial, fingerprint string) bool {
	m := runmark.ReadMark(trial)
	if len(m) == 0 {
		return false
	}
	if !pyVersionEquals(m["version"], runmark.MarkVersion) {
		return false
	}
	h, ok := m["harness"].(string)
	return ok && h == fingerprint
}

// TasksDir is the subset's task directory.
func (s Subset) TasksDir() string {
	return filepath.Join(config.WBRepo(), "datasets", s.DatasetID, "tasks")
}

// ResolveTask maps a trial name to a task id, or "" when it matches nothing.
func ResolveTask(name, subset string) (string, error) {
	discovered, err := tasks.Discover("wb", subset)
	if err != nil {
		return "", err
	}
	if _, ok := discovered[name]; ok {
		return name, nil
	}
	tids := make([]string, 0, len(discovered))
	for tid := range discovered {
		tids = append(tids, tid)
	}
	sort.Strings(tids)
	if len(name) >= harborNameMax {
		for _, tid := range tids {
			if len(tid) >= harborNameMax && tid[:harborNameMax] == name {
				return tid, nil
			}
		}
	}
	var cands []string
	for _, tid := range tids {
		if strings.HasPrefix(tid, name) {
			cands = append(cands, tid)
		}
	}
	if len(cands) == 1 {
		return cands[0], nil
	}
	if len(cands) > 1 {
		shown := cands
		if len(shown) > 3 {
			shown = shown[:3]
		}
		return "", fmt.Errorf("trial name %s is ambiguous across %d tasks: %s", pyReprStr(name), len(cands), pyReprList(shown))
	}
	return "", nil
}

func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

func tail(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func requireCodexBridge() error {
	if config.CodexContainerURL() == "" {
		return fmt.Errorf("Set HARNESS2_CODEX_CONTAINER_URL to a container-accessible Responses endpoint")
	}
	return nil
}

func resolveAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// pyReprStr formats a string like Python's repr(str).
func pyReprStr(s string) string {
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
			switch {
			case r <= 0xff:
				fmt.Fprintf(&b, `\x%02x`, r)
			case r <= 0xffff:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				fmt.Fprintf(&b, `\U%08x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}

// pyReprList formats a []string like Python's repr(list).
func pyReprList(items []string) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = pyReprStr(it)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// pyJSONStringASCII encodes a string like Python's json.dumps(str) with
// ensure_ascii=True: mandatory escapes only, everything outside printable ASCII
// escaped as \uXXXX (surrogate pairs above the BMP).
func pyJSONStringASCII(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			switch {
			case r >= 0x20 && r <= 0x7e:
				b.WriteRune(r)
			case r <= 0xffff:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				r -= 0x10000
				fmt.Fprintf(&b, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func pyVersionEquals(v any, want int) bool {
	switch x := v.(type) {
	case float64:
		return x == float64(want)
	case float32:
		return float64(x) == float64(want)
	case int:
		return x == want
	case int64:
		return x == int64(want)
	case json.Number:
		f, err := x.Float64()
		return err == nil && f == float64(want)
	case bool:
		return x && want == 1
	default:
		return false
	}
}

func stripPyUnderscores(s string) (string, bool) {
	if !strings.ContainsRune(s, '_') {
		return s, true
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' {
			if i == 0 || i+1 >= len(s) || s[i-1] < '0' || s[i-1] > '9' || s[i+1] < '0' || s[i+1] > '9' {
				return "", false
			}
			continue
		}
		b.WriteByte(c)
	}
	return b.String(), true
}

func pyFloatFromString(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	clean, ok := stripPyUnderscores(s)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(clean, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func pyIntFromString(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	sign := ""
	body := s
	if body[0] == '+' || body[0] == '-' {
		sign = body[:1]
		body = body[1:]
	}
	if body == "" {
		return 0, false
	}
	var b strings.Builder
	prevDigit := false
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c >= '0' && c <= '9' {
			b.WriteByte(c)
			prevDigit = true
		} else if c == '_' {
			if !prevDigit || i+1 >= len(body) || body[i+1] < '0' || body[i+1] > '9' {
				return 0, false
			}
			prevDigit = false
		} else {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(sign+b.String(), 10, 0)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
