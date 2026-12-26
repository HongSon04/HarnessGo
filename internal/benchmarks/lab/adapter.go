package lab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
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

// ExtractSrc is _EXTRACT_SRC: the judge's own per-file reader, run in a
// subprocess inside the upstream repo.
const ExtractSrc = `
import json, sys
from pathlib import Path

# Imported at driver top, not inside extract(): a reader that cannot be imported at all
# must exit non-zero here so deliverable_files raises, rather than degrading per file.
from evaluation.scoring import _read_file_as_text

TEXT_SUFFIXES = {".md", ".txt", ".csv", ".json", ".xml", ".html", ".py",
                 ".yaml", ".yml", ".tsv"}
# The LAB judge's _read_file_as_text reads the WHOLE file, so a capped improver/selector
# view can be blinded to content the judge grades. CAP=0 means uncapped; the caller passes
# the cap (config.LAB_DELIV_CAP, fixed at 60_000).
CAP = int(sys.argv[2]) if len(sys.argv) > 2 else 0

def extract(p):
    try:
        return _read_file_as_text(p)
    except Exception:
        if p.suffix.lower() in TEXT_SUFFIXES:
            try:
                return p.read_text(encoding="utf-8", errors="replace")
            except OSError as exc:
                return f"(error reading {p.name}: {exc})"
        return f"(binary file: {p.name}, {p.stat().st_size} bytes)"

base = Path(sys.argv[1])
out = {}
if base.is_dir():
    for p in sorted(q for q in base.rglob("*") if q.is_file()):
        text = extract(p)
        if CAP and len(text) > CAP:
            text = text[:CAP] + f"\n\n... [truncated, {len(text) - CAP} more chars]"
        out[p.relative_to(base).as_posix()] = text
json.dump(out, sys.stdout)
`

// BaseBodySrc is _BASE_BODY_SRC: composes the opencode base body once per mode.
const BaseBodySrc = `
import sys
from harness.run import DEFAULT_SKILLS
from opencode.render import compose_prompt, ENV_DELTA
body = compose_prompt(list(DEFAULT_SKILLS), skill_mode=sys.argv[1])
delta = ENV_DELTA.rstrip()
if delta and body.rstrip().endswith(delta):
    body = body.rstrip()[: -len(delta)].rstrip() + "\n"
sys.stdout.write(body)
`

// RenderCheckSrc is _RENDER_CHECK_SRC: checks the rendered prompt invariants.
const RenderCheckSrc = `
import json, sys, tempfile
from pathlib import Path
try:
    from opencode.render import render_tree
    with tempfile.TemporaryDirectory() as td:
        rendered = render_tree(Path(td) / "ws", sys.argv[1], skill_mode=sys.argv[2])
    missing = [m for m in ("output/", "read_doc.py") if m not in rendered.prompt]
    print(json.dumps({"ok": not missing, "missing": missing, "error": ""}))
except Exception as exc:
    print(json.dumps({"ok": False, "missing": [],
                      "error": f"{type(exc).__name__}: {exc}"}))
`

// judgeKeys is _JUDGE_KEYS: the scrubbed credentials the LAB judge needs for a
// model, by --judge-model prefix.
var judgeKeys = []struct {
	prefixes []string
	keys     []string
}{
	{[]string{"vertex/"}, nil},
	{[]string{"claude"}, []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL"}},
	{[]string{"gemini"}, []string{"GOOGLE_API_KEY", "GEMINI_API_KEY"}},
	{[]string{"gpt", "o1", "o3", "o4", "o5"}, []string{"OPENAI_API_KEY"}},
}

func judgeKeysFor(modelID string) []string {
	name := strings.ToLower(modelID)
	for _, entry := range judgeKeys {
		for _, p := range entry.prefixes {
			if strings.HasPrefix(name, p) {
				return entry.keys
			}
		}
	}
	return nil
}

var baseLock sync.Mutex
var baseBodyMu sync.Mutex
var baseDone = map[string]bool{}
var baseBodyCache = map[string]string{}

// Adapter is the BenchmarkAdapter surface for LAB, on either substrate.
type Adapter struct {
	SplitFile    string
	spec         *model.BenchSpec
	substrate    model.Substrate
	subName      string
	model        string
	resultsRoot  string
	timeout      int
	skillMode    string
	solverEffort string
	judgeModel   string
	deliverables map[string]map[string]string
	mu           sync.Mutex
}

// New builds a LAB adapter for one substrate ("oc" or "cx").
func New(substrate, modelID, splitFile, skillMode string, timeout int) (*Adapter, error) {
	if skillMode == "" {
		skillMode = "native"
	}
	if skillMode != "native" && skillMode != "inline" {
		return nil, fmt.Errorf("skill_mode must be 'native' or 'inline', got %s", pyRepr(skillMode))
	}
	if substrate != "oc" && substrate != "cx" {
		return nil, fmt.Errorf("substrate must be 'oc' or 'cx', got %s", pyRepr(substrate))
	}
	if m := config.ImproverModel(); strings.TrimSpace(m) != "" && !strings.Contains(m, "/") {
		return nil, fmt.Errorf("opencode channel needs a provider-prefixed model id in HARNESS2_IMPROVER_MODEL or HARNESS2_SOLVER_MODEL, got %s", pyRepr(m))
	}
	a := &Adapter{
		SplitFile:    splitFile,
		subName:      substrate,
		skillMode:    skillMode,
		solverEffort: "high",
		judgeModel:   config.LABJudgeModel(),
		deliverables: map[string]map[string]string{},
	}
	a.spec = LabSpec(substrate)
	if timeout == 0 {
		timeout = 3600
	}
	a.timeout = timeout
	if substrate == "oc" {
		a.substrate = &opencode.Substrate{Launcher: a.launchOC}
		if modelID == "" {
			modelID = config.SolverModelOC()
		}
		a.resultsRoot = filepath.Join(config.Runs(), "lab", "results", "oc")
	} else {
		a.substrate = &codex.Substrate{Launcher: a.launchCX}
		if modelID == "" {
			modelID = config.SolverModelCX()
		}
		a.resultsRoot = filepath.Join(config.Runs(), "lab", "results", "cx")
	}
	a.model = modelID
	return a, nil
}

// LabSpec is lab_spec: the LAB BenchSpec for one substrate cell.
func LabSpec(substrateName string) *model.BenchSpec {
	mode := "workspace_config"
	if substrateName != "oc" {
		mode = "codex_root"
	}
	ch := model.ChannelSpec{
		Kind:    config.DefaultProposerChannel,
		Model:   config.ImproverModel(),
		Effort:  "high",
		Steps:   120,
		Timeout: 3600,
	}
	reserved := []string{}
	if substrateName == "oc" {
		reserved = runtimeScripts()
	}
	return &model.BenchSpec{
		Name:                 "lab",
		RunsRoot:             filepath.Join(config.Runs(), "lab"),
		InstallMode:          mode,
		Prompts:              LABBase,
		Channels:             map[string]model.ChannelSpec{"proposer": ch, "selector": ch},
		DomainWord:           "practice area",
		LeakGlobs:            []string{"task.json"},
		AllowSubagents:       false,
		ReservedScripts:      reserved,
		ProposerDeliverables: "contents",
		ObsTrunc:             50000,
	}
}

// LabPrompts is lab_prompts: LAB-wide profile plus optional practice-area and
// work-type overlays.
func LabPrompts(practiceArea, workType string) model.BenchPrompts {
	parts := []string{LABBase.DomainGuidance, lookup(LABPracticeAreas, practiceArea), lookup(LABWorkTypes, workType)}
	var kept []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			kept = append(kept, s)
		}
	}
	bp := LABBase
	bp.DomainGuidance = strings.Join(kept, "\n\n")
	return bp
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)
var multiUnderscore = regexp.MustCompile(`_+`)

func norm(value string) string {
	out := nonAlnum.ReplaceAllString(strings.ToLower(value), "_")
	out = multiUnderscore.ReplaceAllString(out, "_")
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
	discovered, err := tasks.Discover("lab", "")
	if err != nil {
		return nil, err
	}
	return tasks.Select(discovered, split, a.SplitFile, "lab")
}

// DomainOf is the grouping unit: the practice-area prefix of the task id.
func (a *Adapter) DomainOf(taskID string) string {
	if i := strings.Index(taskID, "/"); i >= 0 {
		return taskID[:i]
	}
	return taskID
}

// ReferenceDomainOrder is the sorted set of discovered domains.
func (a *Adapter) ReferenceDomainOrder() []string {
	discovered, err := tasks.Discover("lab", "")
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

// PromptsFor is the practice-area + work-type overlay; criteria stripped at the
// same read boundary.
func (a *Adapter) PromptsFor(taskID string) model.BenchPrompts {
	t := a.loadTask(taskID)
	workType := ""
	if v, ok := t.fields["work_type"]; ok {
		workType = pyStr(v)
	}
	return LabPrompts(a.DomainOf(taskID), workType)
}

// taskData is task.json WITHOUT `criteria`, plus the insertion order of the
// deliverables object (encoding/json maps do not preserve key order).
type taskData struct {
	fields           map[string]any
	deliverableOrder []string
}

// loadTask reads task.json WITHOUT `criteria` — the ONLY place this adapter
// reads a task.
func (a *Adapter) loadTask(taskID string) taskData {
	p := filepath.Join(config.LABRepo(), "tasks", filepath.FromSlash(taskID), "task.json")
	data, err := os.ReadFile(p)
	if err != nil {
		return taskData{fields: map[string]any{}}
	}
	doc, err := decodeJSONPy(data)
	if err != nil {
		return taskData{fields: map[string]any{}}
	}
	order := keyOrder(data, "deliverables")
	delete(doc, "criteria")
	return taskData{fields: doc, deliverableOrder: order}
}

// TaskPrompt is the answer-free markdown rendering of a task (the frozen
// tts_lab wording).
func (a *Adapter) TaskPrompt(taskID string) string {
	t := a.loadTask(taskID)
	return renderTaskPrompt(taskID, t.fields, t.deliverableOrder)
}

func renderTaskPrompt(taskID string, t map[string]any, deliverableOrder []string) string {
	strField := func(key string) string {
		if v, ok := t[key]; ok {
			return pyStr(v)
		}
		return ""
	}
	parts := []string{
		fmt.Sprintf("# TASK %s", taskID),
		fmt.Sprintf("**Title:** %s", strField("title")),
		fmt.Sprintf("**Work type:** %s", strField("work_type")),
	}
	if tags, ok := t["tags"].([]any); ok && len(tags) > 0 {
		items := make([]string, 0, len(tags))
		for _, x := range tags {
			items = append(items, pyStr(x))
		}
		parts = append(parts, "**Tags:** "+strings.Join(items, ", "))
	}
	parts = append(parts, "\n## Instructions\n"+strings.TrimSpace(strField("instructions")))
	if deliv, ok := t["deliverables"].(map[string]any); ok && len(deliv) > 0 {
		names := make([]string, 0, len(deliv))
		seen := make(map[string]bool, len(deliv))
		for _, name := range deliverableOrder {
			if _, ok := deliv[name]; ok && !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
		var rest []string
		for name := range deliv {
			if !seen[name] {
				rest = append(rest, name)
			}
		}
		sort.Strings(rest)
		names = append(names, rest...)
		var lines []string
		for _, name := range names {
			descVal := deliv[name]
			line := fmt.Sprintf("- `%s`", name)
			if pyTruthy(descVal) {
				if s, isStr := descVal.(string); !isStr || s != name {
					line += " — " + pyStr(descVal)
				}
			}
			lines = append(lines, line)
		}
		parts = append(parts, "\n## Deliverables\n"+strings.Join(lines, "\n"))
	}
	return truncateRunes(strings.Join(parts, "\n\n"), 12000)
}

// TaskFiles is the data room the work was done against.
func (a *Adapter) TaskFiles(taskID string) (string, bool) {
	d := filepath.Join(config.LABRepo(), "tasks", filepath.FromSlash(taskID), "documents")
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d, true
	}
	return "", false
}

func (a *Adapter) runDir(runID string) string {
	return filepath.Join(a.resultsRoot, filepath.FromSlash(runID))
}

// Execute runs one rollout.
func (a *Adapter) Execute(taskID string, harnessDir *string, runID string, timeout int) (string, error) {
	out := a.runDir(runID)
	filesDir := ""
	if d, ok := a.TaskFiles(taskID); ok {
		filesDir = d
	}
	inputs := runmark.InputsFingerprint(a.TaskPrompt(taskID), filesDir)
	hd := ""
	if harnessDir != nil {
		hd = *harnessDir
	}
	if runmark.IsComplete(out, runmark.CompleteOptions{HarnessDir: hd, MatchHarness: true, Inputs: &inputs}) && a.artifactsIntact(out) {
		if err := a.checkToolGate(out); err != nil {
			return "", err
		}
		return out, nil
	}
	if entries, err := os.ReadDir(out); err == nil && len(entries) > 0 {
		reason := runmark.WhyNot(out, runmark.CompleteOptions{HarnessDir: hd, Inputs: &inputs})
		if reason == "reusable" {
			reason = "output fingerprint missing or changed"
		}
		fmt.Printf("  [lab-%s] re-rolling %s: %s\n", a.subName, runID, reason)
		if err := a.safeRmtree(out); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	delete(a.deliverables, absPath(out))
	a.mu.Unlock()
	install, err := a.install(hd)
	if err != nil {
		return "", err
	}
	if timeout == 0 {
		timeout = a.timeout
	}
	_, execErr := a.substrate.Execute(taskID, install, []string{runID}, timeout)
	if install.Extras["harness"] == "staged" {
		_ = os.RemoveAll(install.StagingDir)
	}
	if execErr != nil {
		return "", execErr
	}
	if !isFile(filepath.Join(out, "metrics.json")) {
		return "", fmt.Errorf("LAB rollout did not produce metrics.json: %s — the runner refuses to write it when the session stream had no parseable events (dead chain / missing binary), so this failure must not be cached", out)
	}
	if err := a.checkToolGate(out); err != nil {
		return "", err
	}
	var fp any
	if a.Delivered(out) {
		fp = runmark.Fingerprint(filepath.Join(out, "output"))
	}
	if _, err := runmark.MarkComplete(out, runmark.MarkOptions{
		RunID:      runID,
		HarnessDir: hd,
		Inputs:     &inputs,
		Extra:      map[string]any{"output_fingerprint": fp},
	}); err != nil {
		return "", err
	}
	return out, nil
}

func (a *Adapter) install(harnessDir string) (model.Install, error) {
	if harnessDir == "" {
		d, err := a.baseHarness()
		if err != nil {
			return model.Install{}, err
		}
		return model.Install{StagingDir: d, Fingerprint: "base", Extras: map[string]string{"harness": "base"}}, nil
	}
	inst, err := a.substrate.Materialise(harnessDir, *a.spec, map[string]string{})
	if err != nil {
		return model.Install{}, err
	}
	if inst.Extras == nil {
		inst.Extras = map[string]string{}
	}
	inst.Extras["harness"] = "staged"
	return inst, nil
}

func (a *Adapter) launchOC(req model.RunRequest, install model.Install) ([]string, error) {
	runner := filepath.Join(config.LABRepo(), "opencode", "run_opencode.py")
	if err := requireRunner(runner); err != nil {
		return nil, err
	}
	var dirs []string
	for _, runID := range req.RunIDs {
		cmd := []string{
			config.LABPython(), "-u", runner,
			"--task", req.TaskRef,
			"--run-id", runID,
			"--results-root", a.resultsRoot,
			"--model", a.model,
			"--tool-mode", "base",
			"--reasoning-effort", a.solverEffort,
			"--skill-mode", a.skillMode,
			"--timeout", fmt.Sprintf("%d", req.Timeout),
			"--opencode-dir", config.OpencodeDir(),
			"--bun", config.Bun(),
		}
		if install.Extras["harness"] != "base" {
			cmd = append(cmd, "--harness-dir", install.StagingDir)
		}
		if err := runDetached(cmd, config.LABRepo(), labEnv(config.ProviderKeys(a.model)...), req.Timeout*2+600, ""); err != nil {
			if errors.Is(err, errTimeout) {
				fmt.Printf("  [lab-oc] runner wall-timeout for %s @ %s\n", req.TaskRef, runID)
			} else {
				return nil, err
			}
		}
		dirs = append(dirs, a.runDir(runID))
	}
	return dirs, nil
}

func (a *Adapter) launchCX(req model.RunRequest, install model.Install) ([]string, error) {
	runner := filepath.Join(config.LABRepo(), "external", "adapt_runs_cx", "run_codex_lab.py")
	if err := requireRunner(runner); err != nil {
		return nil, err
	}
	var dirs []string
	for _, runID := range req.RunIDs {
		cmd := []string{
			config.LABPython(), "-u", runner,
			"--task", req.TaskRef,
			"--run-id", runID,
			"--model", a.model,
			"--reasoning-effort", a.solverEffort,
			"--timeout", fmt.Sprintf("%d", req.Timeout),
			"--harness-dir", install.StagingDir,
		}
		env := labEnv()
		env["ADAPT_LABCX_CODEX_BIN"] = filepath.Join(config.CodexDist(), "codex")
		env["ADAPT_LABCX_RESULTS"] = a.resultsRoot
		scratch := os.Getenv("ADAPT_LABCX_SCRATCH")
		if scratch == "" {
			scratch = filepath.Join(config.Runs(), "lab", "scratch")
		}
		env["ADAPT_LABCX_SCRATCH"] = scratch
		baseURL := os.Getenv("ADAPT_LABCX_BASE_URL")
		if baseURL == "" {
			baseURL = config.CodexBaseURL()
		}
		env["ADAPT_LABCX_BASE_URL"] = baseURL
		if k := config.VertexProxyKey(); k != "" {
			env["VERTEX_PROXY_KEY"] = k
		}
		if err := runDetached(cmd, config.LABRepo(), env, req.Timeout+900, ""); err != nil {
			if errors.Is(err, errTimeout) {
				fmt.Printf("  [lab-cx] runner wall-timeout for %s @ %s\n", req.TaskRef, runID)
			} else {
				return nil, err
			}
		}
		dirs = append(dirs, a.runDir(runID))
	}
	return dirs, nil
}

func (a *Adapter) safeRmtree(d string) error {
	abs := absPath(d)
	root := absPath(a.resultsRoot)
	if abs != root && !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return fmt.Errorf("refusing to remove %s: outside the LAB results root %s", abs, root)
	}
	_ = os.RemoveAll(abs)
	return nil
}

// ArtifactsIntact reports whether the recorded output still matches disk.
func (a *Adapter) ArtifactsIntact(runDir string) bool { return a.artifactsIntact(runDir) }

func (a *Adapter) artifactsIntact(runDir string) bool {
	marker := runmark.ReadMark(runDir)
	if marker == nil {
		return false
	}
	if !isFile(filepath.Join(runDir, "metrics.json")) {
		return false
	}
	recorded, ok := marker["output_fingerprint"]
	if !ok {
		return false
	}
	if a.Delivered(runDir) {
		return recorded == runmark.Fingerprint(filepath.Join(runDir, "output"))
	}
	return recorded == nil
}

// Delivered reports whether the run produced any file under output/.
func (a *Adapter) Delivered(runDir string) bool {
	out := filepath.Join(runDir, "output")
	st, err := os.Stat(out)
	if err != nil || !st.IsDir() {
		return false
	}
	found := false
	_ = filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == out || d.IsDir() {
			return nil
		}
		if isFile(p) {
			found = true
		}
		return nil
	})
	return found
}

// Trajectory is the substrate's ONE renderer over the raw session stream.
func (a *Adapter) Trajectory(runDir string, obsTrunc int) string {
	name := "opencode_session.jsonl"
	argsTrunc := 400
	if a.subName != "oc" {
		name = "codex_session.jsonl"
		argsTrunc = 2000
	}
	stream := filepath.Join(runDir, name)
	if !isFile(stream) {
		return fmt.Sprintf("(no trajectory recorded for %s)", filepath.Base(runDir))
	}
	text, _ := a.substrate.ReadTrajectory(stream, obsTrunc, 1_000_000_000, argsTrunc)
	return text
}

// DeliverableFiles is filename -> extracted text via the JUDGE's own reader.
func (a *Adapter) DeliverableFiles(runDir string) map[string]string {
	key := absPath(runDir)
	a.mu.Lock()
	if cached, ok := a.deliverables[key]; ok {
		out := copyStringMap(cached)
		a.mu.Unlock()
		return out
	}
	a.mu.Unlock()
	cmd := []string{config.LABPython(), "-c", ExtractSrc, filepath.Join(runDir, "output"), fmt.Sprintf("%d", config.LABDelivCap)}
	stdout, stderr, code, err := runCmd(cmd, config.LABRepo(), labEnv(), 600*time.Second)
	if err != nil {
		return map[string]string{}
	}
	if code != 0 {
		fmt.Fprintf(os.Stderr, "deliverable extraction failed for %s (rc=%d): %s\n", runDir, code, tail(strings.TrimSpace(stderr), 500))
		return map[string]string{}
	}
	files := map[string]string{}
	if err := json.Unmarshal([]byte(stdout), &files); err != nil {
		return map[string]string{}
	}
	a.mu.Lock()
	a.deliverables[key] = files
	a.mu.Unlock()
	return copyStringMap(files)
}

// DeliverableText is the CONTENTS, not the file names.
func (a *Adapter) DeliverableText(runDir string) string {
	files := a.DeliverableFiles(runDir)
	if len(files) == 0 {
		return "(this run produced NO deliverables)"
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sortPyStrings(names)
	var parts []string
	for _, name := range names {
		body := strings.TrimSpace(files[name])
		if body == "" {
			body = "(empty file)"
		}
		parts = append(parts, fmt.Sprintf("----- FILE: %s -----\n%s", name, body))
	}
	return strings.Join(parts, "\n\n")
}

// DeliverableImages lists the images under output/ or workspace/output/.
func (a *Adapter) DeliverableImages(runDir string) []string {
	exts := map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}
	for _, sub := range []string{"output", "workspace/output"} {
		d := filepath.Join(runDir, filepath.FromSlash(sub))
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			continue
		}
		var out []string
		_ = filepath.WalkDir(d, func(p string, de os.DirEntry, err error) error {
			if err == nil && p != d && !de.IsDir() && isFile(p) && exts[pySuffix(de.Name())] {
				out = append(out, p)
			}
			return nil
		})
		sortPyStrings(out)
		if len(out) > 8 {
			out = out[:8]
		}
		if out == nil {
			out = []string{}
		}
		return out
	}
	return []string{}
}

// BaseHarness is the unmodified tree this cell starts from, materialised once
// per process.
func (a *Adapter) BaseHarness() string {
	d, err := a.baseHarness()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
	}
	return d
}

func (a *Adapter) baseHarness() (string, error) {
	var d string
	if a.subName == "oc" {
		d = filepath.Join(a.spec.RunsRoot, fmt.Sprintf("_base_harness_%s_%d", a.skillMode, os.Getpid()))
	} else {
		d = filepath.Join(a.spec.RunsRoot, fmt.Sprintf("_base_harness_cx_%d", os.Getpid()))
	}
	baseLock.Lock()
	defer baseLock.Unlock()
	if baseDone[d] {
		return d, nil
	}
	if a.subName == "oc" {
		body, err := a.opencodeBaseBody()
		if err != nil {
			return d, err
		}
		t := model.Tree{
			"systemprompt.md":                    body,
			"guardrails.md":                      "",
			"LongTermMEMORY.md":                  "",
			"tool_descriptions/tool_guidance.md": "",
		}
		if _, err := tree.WriteTree(opencode.Surface, t, d, true); err != nil {
			return d, err
		}
	} else {
		if _, err := tree.WriteTree(codex.Surface, model.Tree{"AGENTS.md": CodexBaseBody}, d, true); err != nil {
			return d, err
		}
	}
	baseDone[d] = true
	return d, nil
}

func (a *Adapter) opencodeBaseBody() (string, error) {
	baseBodyMu.Lock()
	defer baseBodyMu.Unlock()
	if cached, ok := baseBodyCache[a.skillMode]; ok {
		return cached, nil
	}
	if err := requireRunner(filepath.Join(config.LABRepo(), "opencode", "render.py")); err != nil {
		return "", err
	}
	cmd := []string{config.LABPython(), "-c", BaseBodySrc, a.skillMode}
	stdout, stderr, code, err := runCmd(cmd, config.LABRepo(), labEnv(), 300*time.Second)
	if err != nil {
		return "", fmt.Errorf("base-body compose failed to run: %v", err)
	}
	if code != 0 || strings.TrimSpace(stdout) == "" {
		return "", fmt.Errorf("base-body compose failed under %s (rc=%d): %s", config.LABPython(), code, tail(strings.TrimSpace(stderr), 800))
	}
	baseBodyCache[a.skillMode] = stdout
	return stdout, nil
}

// ValidateTree enforces LAB environment invariants: deliverables go to output/,
// binary documents are read via scripts/read_doc.py.
func (a *Adapter) ValidateTree(t model.Tree) error {
	if a.subName == "oc" {
		return a.validateOC(t)
	}
	return a.validateCX(t)
}

func (a *Adapter) validateOC(t model.Tree) error {
	td, err := os.MkdirTemp("", "lab-validate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(td)
	d, err := tree.WriteTree(opencode.Surface, t, filepath.Join(td, "h"), false)
	if err != nil {
		return err
	}
	cmd := []string{config.LABPython(), "-c", RenderCheckSrc, d, a.skillMode}
	stdout, _, _, err := runCmd(cmd, config.LABRepo(), labEnv(), 300*time.Second)
	if err != nil {
		return fmt.Errorf("harness does not render: %v", err)
	}
	var got struct {
		OK      bool     `json:"ok"`
		Missing []string `json:"missing"`
		Error   string   `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		return fmt.Errorf("harness does not render: %v", err)
	}
	if got.Error != "" {
		return fmt.Errorf("harness does not render: %s", got.Error)
	}
	missing := map[string]bool{}
	for _, m := range got.Missing {
		missing[m] = true
	}
	var errs []string
	if missing["output/"] {
		errs = append(errs, "the rendered prompt must say deliverables go to `output/<filename>` explicitly -- relative write/edit paths are NOT auto-routed and anything outside output/ is invisible to grading")
	}
	if missing["read_doc.py"] {
		errs = append(errs, "the rendered prompt must say .docx/.pdf/.pptx/.xlsx are readable only via `python3 scripts/read_doc.py <path>` -- the `read` tool cannot parse them and the agent will silently 'read' binary noise")
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, " | "))
	}
	return nil
}

func (a *Adapter) validateCX(t model.Tree) error {
	body := tree.AlwaysOnText(codex.Surface, t)
	var errs []string
	if !strings.Contains(body, "output/") {
		errs = append(errs, "AGENTS.md must say deliverables go to `output/<filename>` explicitly -- under codex nothing routes relative paths, and anything left outside output/ is invisible to grading. Add the output/ rule back to AGENTS.md.")
	}
	if !strings.Contains(body, "read_doc.py") {
		errs = append(errs, "AGENTS.md must say .docx/.pdf/.pptx/.xlsx are readable only via `python3 scripts/read_doc.py <path>` -- shell reads of binary documents return noise, silently. Add the read_doc.py rule back to AGENTS.md.")
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, " | "))
	}
	return nil
}

func (a *Adapter) toolGateProblems(runDir string) []string {
	cfg := filepath.Join(runDir, "workspace", "opencode.json")
	if !isFile(cfg) {
		return nil
	}
	data, err := os.ReadFile(cfg)
	if err != nil {
		return nil
	}
	c, err := decodeJSONPy(data)
	if err != nil {
		return nil
	}
	perm, _ := c["permission"].(map[string]any)
	tools, _ := c["tools"].(map[string]any)
	if len(tools) == 0 {
		return nil
	}
	names := keyOrder(data, "tools")
	seen := map[string]bool{}
	var rest []string
	for name := range tools {
		if !containsString(names, name) {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	names = append(names, rest...)
	var problems []string
	for _, name := range names {
		if seen[name] {
			continue
		}
		enabled, ok := tools[name]
		if !ok {
			continue
		}
		seen[name] = true
		want := "deny"
		if pyTruthy(enabled) {
			want = "allow"
		}
		pv := perm[name]
		if s, isStr := pv.(string); !isStr || s != want {
			problems = append(problems, fmt.Sprintf("tool gate conflict for %s: tools=%s, permission=%s; expected %s",
				pyRepr(name), pyRepr(enabled), pyRepr(pv), pyRepr(want)))
		}
	}
	return problems
}

func (a *Adapter) checkToolGate(runDir string) error {
	if problems := a.toolGateProblems(runDir); len(problems) > 0 {
		return errors.New(strings.Join(problems, " | "))
	}
	return nil
}

// Preflight checks everything money-adjacent before a rollout is paid for.
func (a *Adapter) Preflight() error {
	if err := a.substrate.Preflight(); err != nil {
		return err
	}
	if !isFile(config.LABPython()) {
		return fmt.Errorf("LAB interpreter missing at %s; run harness2 setup lab", config.LABPython())
	}
	if a.subName == "oc" {
		if err := requireRunner(filepath.Join(config.LABRepo(), "opencode", "run_opencode.py")); err != nil {
			return err
		}
		if len(runtimeScripts()) == 0 {
			skills := filepath.Join(config.LABRepo(), "harness", "skills")
			return fmt.Errorf("no skill scripts under %s — an empty exemption set is precisely the condition this derivation exists to prevent, and it fails silently as mass fell_back rather than as an error; materialise the LAB checkout with harness2 setup lab", skills)
		}
	} else if err := requireRunner(filepath.Join(config.LABRepo(), "external", "adapt_runs_cx", "run_codex_lab.py")); err != nil {
		return err
	}
	cmd := []string{config.LABPython(), "-c", "import evaluation.scoring"}
	_, stderr, code, err := runCmd(cmd, config.LABRepo(), labEnv(), 120*time.Second)
	if err != nil {
		return fmt.Errorf("could not probe the LAB judge reader: %v", err)
	}
	if code != 0 {
		return fmt.Errorf("`import evaluation.scoring` fails under %s (%s) — run harness2 setup lab to install its dependency environment", config.LABPython(), lastLine(stderr))
	}
	return nil
}

// Score is LAB's own judge (evaluation.run_eval). Judge failure => nil, NEVER 0.
func (a *Adapter) Score(runDir, taskID string) (map[string]any, error) {
	p := filepath.Join(runDir, "scores.json")
	if !isFile(p) {
		cmd := []string{
			config.LABPython(), "-u", "-m", "evaluation.run_eval",
			"--run-id", absPath(runDir),
			"--task", taskID,
			"--judge-model", a.judgeModel,
		}
		logPath := filepath.Join(runDir, "judge.log")
		if err := runDetachedToFile(cmd, config.LABRepo(), labEnv(judgeKeysFor(a.judgeModel)...), 3600, logPath); err != nil {
			if errors.Is(err, errTimeout) {
				return nil, nil
			}
			var re runnerExitError
			if errors.As(err, &re) {
				return nil, fmt.Errorf("%s; see %s", err, logPath)
			}
			return nil, nil
		}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, nil
	}
	s, err := decodeJSONPy(data)
	if err != nil {
		return nil, nil
	}
	return map[string]any{
		"n_passed":   s["n_passed"],
		"n_criteria": s["n_criteria"],
		"all_pass":   s["all_pass"],
	}, nil
}

// runnerExitError mirrors run_detached's RuntimeError for a runner that exited
// with a non-zero status.
type runnerExitError struct{ code int }

func (e runnerExitError) Error() string {
	return fmt.Sprintf("Benchmark runner exited with status %d", e.code)
}

// runnerWaitError converts a non-zero Wait result into runnerExitError, the
// Go counterpart of run_detached's RuntimeError.
func runnerWaitError(err error) error {
	if err == nil {
		return nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return runnerExitError{code: ee.ExitCode()}
	}
	return err
}

// errTimeout is the shared wall-timeout error for the detached runners.
var errTimeout = errors.New("runner wall-timeout")

// --- helpers ---

func runtimeScripts() []string {
	skills := filepath.Join(config.LABRepo(), "harness", "skills")
	matches, _ := filepath.Glob(filepath.Join(skills, "*", "scripts", "*.py"))
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		name := filepath.Base(m)
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func requireRunner(path string) error {
	if !isFile(path) {
		return fmt.Errorf("upstream LAB runner missing: %s. The upstream clone does not track it at the pinned commit; it ships as the tracked overlay third_party/lab_runner/ — run harness2 setup lab to copy it into place.", path)
	}
	return nil
}

func labEnv(keep ...string) map[string]string {
	env := config.ScrubEnv(nil, keep...)
	env["PYTHONPATH"] = config.LABRepo()
	env["PATH"] = filepath.Dir(config.LABPython()) + string(os.PathListSeparator) + filepath.Dir(config.Bun()) + string(os.PathListSeparator) + filepath.Join(config.CodexDist(), "codex-path") + string(os.PathListSeparator) + os.Getenv("PATH")
	return env
}

func absPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

func tail(s string, n int) string {
	if n <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "no output"
	}
	lines := strings.Split(s, "\n")
	return strings.TrimSuffix(lines[len(lines)-1], "\r")
}

func runCmd(argv []string, cwd string, env map[string]string, timeout time.Duration) (string, string, int, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = envList(env)
	var out, errBuf strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		return "", "", -1, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				return out.String(), errBuf.String(), -1, err
			}
		}
		return out.String(), errBuf.String(), code, nil
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return out.String(), errBuf.String(), -1, fmt.Errorf("timeout after %v", timeout)
	}
}

func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// --- Python-fidelity helpers ---

// decodeJSONPy decodes a JSON object the way Python's json.loads does for the
// scalar types used by task.json and opencode.json: integer literals become
// int64 and other numbers become float64.
func decodeJSONPy(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("extra data")
		}
		return nil, err
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("JSON root is not an object")
	}
	return normalizePyNumbers(obj).(map[string]any), nil
}

func normalizePyNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		s := string(x)
		if !strings.ContainsAny(s, ".eE") {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				return n
			}
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return s
	case map[string]any:
		for k, val := range x {
			x[k] = normalizePyNumbers(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = normalizePyNumbers(val)
		}
		return x
	default:
		return v
	}
}

// keyOrder returns the insertion order of the keys of the object at topKey in
// data. Python's json.loads preserves document order for dicts; Go maps do not.
func keyOrder(data []byte, topKey string) []string {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil
	}
	var lastRaw json.RawMessage
	found := false
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil
		}
		key, ok := kt.(string)
		if !ok {
			return nil
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil
		}
		if key == topKey {
			lastRaw = raw
			found = true
		}
	}
	if !found {
		return nil
	}
	return objectKeyOrder(lastRaw)
}

func objectKeyOrder(raw []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil
	}
	var keys []string
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil
		}
		k, ok := kt.(string)
		if !ok {
			return nil
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return nil
		}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

func containsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func copyStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func truncateRunes(s string, n int) string {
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

func pyTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case int:
		return x != 0
	case int64:
		return x != 0
	case float64:
		return x != 0
	case float32:
		return x != 0
	case json.Number:
		f, err := x.Float64()
		return err == nil && f != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

// pyStr formats a JSON scalar the way Python's str() does.
func pyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return pyFloatRepr(x)
	case float32:
		return pyFloatRepr(float64(x))
	case json.Number:
		return string(x)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// pyRepr formats a JSON scalar the way Python's repr() does.
func pyRepr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}
		return "False"
	case string:
		return pyReprString(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return pyFloatRepr(x)
	case float32:
		return pyFloatRepr(float64(x))
	case json.Number:
		return string(x)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func pyReprString(s string) string {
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

// pyFloatRepr formats a finite float the way Python's repr()/str() does.
func pyFloatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	neg := math.Signbit(f)
	if f == 0 {
		if neg {
			return "-0.0"
		}
		return "0.0"
	}
	sci := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	ePos := strings.IndexByte(sci, 'e')
	mant := sci[:ePos]
	exp, _ := strconv.Atoi(sci[ePos+1:])
	digits := strings.Replace(mant, ".", "", 1)
	var out string
	if exp < -4 || exp >= 16 {
		if len(digits) > 1 {
			out = digits[:1] + "." + digits[1:]
		} else {
			out = digits
		}
		sign := "+"
		e := exp
		if e < 0 {
			sign = "-"
			e = -e
		}
		es := strconv.Itoa(e)
		if len(es) < 2 {
			es = "0" + es
		}
		out += "e" + sign + es
	} else {
		var intPart, fracPart string
		if exp >= 0 {
			if len(digits) > exp+1 {
				intPart = digits[:exp+1]
				fracPart = digits[exp+1:]
			} else {
				intPart = digits + strings.Repeat("0", exp+1-len(digits))
				fracPart = "0"
			}
		} else {
			intPart = "0"
			fracPart = strings.Repeat("0", -exp-1) + digits
		}
		out = intPart + "." + fracPart
	}
	if neg {
		return "-" + out
	}
	return out
}

// pySuffix returns the final suffix of a file name as Python's PurePath.suffix
// does: leading dots are ignored, so ".png" has no suffix.
func pySuffix(name string) string {
	trimmed := strings.TrimLeft(name, ".")
	if i := strings.LastIndexByte(trimmed, '.'); i != -1 {
		return strings.ToLower(trimmed[i:])
	}
	return ""
}

// pyPathLess orders paths the way Python's sorted(Path) does: component by
// component, case-folded on Windows.
func pyPathLess(a, b string) bool {
	ap := strings.Split(filepath.ToSlash(a), "/")
	bp := strings.Split(filepath.ToSlash(b), "/")
	fold := runtime.GOOS == "windows"
	n := len(ap)
	if len(bp) < n {
		n = len(bp)
	}
	for i := 0; i < n; i++ {
		x, y := ap[i], bp[i]
		if fold {
			x, y = strings.ToLower(x), strings.ToLower(y)
		}
		if x != y {
			return x < y
		}
	}
	return len(ap) < len(bp)
}

func sortPyStrings(xs []string) {
	sort.SliceStable(xs, func(i, j int) bool { return pyPathLess(xs[i], xs[j]) })
}
