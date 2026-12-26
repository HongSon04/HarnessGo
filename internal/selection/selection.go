// Package selection ports harness2/core/selection.py: choose an existing
// anonymized final output, then reflect on its refinement evidence.
package selection

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/context"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/prompts"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
)

// Selection is the record of one blind selection.
type Selection struct {
	TaskID       string            `json:"task_id"`
	Mode         string            `json:"mode"`
	K            int               `json:"k"`
	ChosenID     string            `json:"chosen_id"`
	ChosenLabel  string            `json:"chosen_label"`
	ChosenRunID  string            `json:"chosen_run_id"`
	ChosenIsBase bool              `json:"chosen_is_base"`
	Why          string            `json:"why"`
	IDMap        map[string]string `json:"id_map"`
	Dropped      []string          `json:"dropped"`
	NCandidates  int               `json:"n_candidates"`
	OK           bool              `json:"ok"`
	Fallback     bool              `json:"fallback"`
	Error        string            `json:"error"`
	USD          float64           `json:"usd"`
	Experience   map[string]any    `json:"experience"`
	Trivial      bool              `json:"trivial"`
	Evidence     string            `json:"evidence"`
}

// ToDict renders the selection as a JSON-friendly map.
func (s *Selection) ToDict() map[string]any {
	b, _ := json.Marshal(s)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

var (
	choiceRe = regexp.MustCompile(`(?s)` + "```choice" + `\s*\n?\s*([A-Za-z0-9_-]+)\s*\n?\s*` + "```")
	whyRe    = regexp.MustCompile(`(?s)<why>(.*?)</why>`)
	expRe    = regexp.MustCompile(`(?s)<experience>(.*?)</experience>`)
	editsRe  = regexp.MustCompile(`(?s)<edits>(.*?)</edits>`)
)

// AssignIDs maps anon id -> label, by canonical sort then a seeded shuffle:
// stable across reruns.
func AssignIDs(labels []string, taskID string, k int, mode string) map[string]string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%s", taskID, k, mode)))
	seed := int64(0)
	for _, b := range h[:6] {
		seed = seed<<8 | int64(b)
	}
	ordered := append([]string(nil), labels...)
	sort.Strings(ordered)
	r := newPyRandomInt(seed)
	r.Shuffle(ordered)
	out := map[string]string{}
	for i, lbl := range ordered {
		out[AnonID(i)] = lbl
	}
	return out
}

// AnonID is A..Z, AA..AZ, BA... -- always accepted by the choice parser.
func AnonID(index int) string {
	out := ""
	n := index + 1
	for n > 0 {
		rem := (n - 1) % 26
		n = (n - 1) / 26
		out = string(rune('A'+rem)) + out
	}
	return out
}

func isBase(label string) bool { return strings.HasPrefix(label, "base") }

// SelectionPool is the one home for selection-pool construction: exactly the k
// finals of mode.
func SelectionPool(mode string, k int, rollouts map[string]model.RunView) map[string]model.RunView {
	var labels []string
	if mode == "agg" {
		for i := 1; i <= k; i++ {
			labels = append(labels, fmt.Sprintf("agg%d", i))
		}
	} else {
		for t := 1; t <= k; t++ {
			labels = append(labels, fmt.Sprintf("c%d", t))
		}
	}
	out := map[string]model.RunView{}
	for _, lbl := range labels {
		if rv, ok := rollouts[lbl]; ok {
			out[lbl] = rv
		}
	}
	return out
}

func renderPool(candidates map[string]model.RunView, adapter model.BenchmarkAdapter, sel *Selection) (map[string]model.RunView, map[string]string) {
	pool := map[string]model.RunView{}
	artifacts := map[string]string{}
	labels := sortedKeys(candidates)
	for _, lbl := range labels {
		rv := candidates[lbl]
		if !(rv.OK && rv.Delivered) {
			sel.Dropped = append(sel.Dropped, lbl)
			continue
		}
		rendered := safeDeliverable(adapter, rv.RunDir)
		if strings.TrimSpace(rendered) == "" {
			sel.Dropped = append(sel.Dropped, lbl)
			continue
		}
		pool[lbl] = rv
		artifacts[lbl] = rendered
	}
	if len(pool) == 0 && len(candidates) > 0 && adapter.Spec().StateDeliverable {
		for _, lbl := range labels {
			rv := candidates[lbl]
			if !rv.OK {
				continue
			}
			body := safeTrajectory(adapter, rv.RunDir, adapter.Spec().ObsTrunc)
			if strings.TrimSpace(body) == "" || strings.HasPrefix(body, "(no trajectory") {
				continue
			}
			pool[lbl] = rv
			artifacts[lbl] = "(this task produced no file deliverable; the candidate is shown as its own session transcript)\n\n" + body
		}
		if len(pool) > 0 {
			sel.Evidence = "trajectory"
			var kept []string
			for _, d := range sel.Dropped {
				if _, in := pool[d]; !in {
					kept = append(kept, d)
				}
			}
			sel.Dropped = kept
		}
	}
	return pool, artifacts
}

const defaultAssetsNote = "     Rendered evidence for this candidate is in `%s/`: %s. OPEN THESE -- they show what the artifact actually does when run, which its source alone does not tell you.\n"
const defaultAssetsLine = "    context/candidates/<id>/     RENDERED EVIDENCE for that candidate (%s) -- what the\n                                artifact actually DOES when run. Source alone does not show this.\n"

func assetsNote(adapter model.BenchmarkAdapter, anon string, names []string) string {
	if p, ok := adapter.(model.DeliverableAssetsNoteProvider); ok {
		return strings.ReplaceAll(p.DeliverableAssetsNote(names), "{anon}", anon)
	}
	return fmt.Sprintf(defaultAssetsNote, anon, strings.Join(names, ", "))
}

func assetsLine(adapter model.BenchmarkAdapter, shown string) string {
	if p, ok := adapter.(model.DeliverableAssetsLineProvider); ok {
		return p.DeliverableAssetsLine(shown)
	}
	return fmt.Sprintf(defaultAssetsLine, shown)
}

func writeCandidates(sel *Selection, artifacts map[string]string, pool map[string]model.RunView, candDir string, adapter model.BenchmarkAdapter) map[string]bool {
	assetNames := map[string]bool{}
	anonIDs := make([]string, 0, len(sel.IDMap))
	for a := range sel.IDMap {
		anonIDs = append(anonIDs, a)
	}
	sort.Strings(anonIDs)
	for _, anon := range anonIDs {
		lbl := sel.IDMap[anon]
		text := artifacts[lbl]
		var assets []string
		if p, ok := adapter.(model.DeliverableAssetsProvider); ok {
			for _, a := range p.DeliverableAssets(pool[lbl].RunDir) {
				if st, err := os.Stat(a); err == nil && !st.IsDir() {
					assets = append(assets, a)
				}
			}
		}
		note := ""
		if len(assets) > 0 {
			adir := filepath.Join(candDir, anon)
			_ = os.MkdirAll(adir, 0o755)
			var names []string
			for _, a := range assets {
				data, err := os.ReadFile(a)
				if err != nil {
					continue
				}
				_ = os.WriteFile(filepath.Join(adir, filepath.Base(a)), data, 0o644)
				names = append(names, filepath.Base(a))
				assetNames[filepath.Base(a)] = true
			}
			note = assetsNote(adapter, anon, names)
		}
		header := fmt.Sprintf("<!-- candidate %s: %s chars, %s lines. COMPLETE -- nothing trimmed. Navigate with grep/offsets; evaluating a candidate means opening the part that determines whether it works.\n%s-->\n",
			anon, commaInt(len(text)), commaInt(strings.Count(text, "\n")+1), note)
		_ = os.WriteFile(filepath.Join(candDir, anon+".md"), []byte(header+text), 0o644)
	}
	return assetNames
}

func evidenceBlock(assetNames map[string]bool, adapter model.BenchmarkAdapter, referenceOnly bool) (string, string) {
	if len(assetNames) == 0 {
		return "", ""
	}
	names := make([]string, 0, len(assetNames))
	for n := range assetNames {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) > 4 {
		names = names[:4]
	}
	shown := strings.Join(names, ", ")
	kind := "rendered evidence per candidate"
	if referenceOnly {
		kind = "raw originals per candidate"
	}
	aEvid := "context/candidates/<id>/        " + kind + ": " + shown + "\n"
	return assetsLine(adapter, shown), aEvid
}

func fallback(sel *Selection, pool map[string]model.RunView, poolKind string, err error) bool {
	var base []string
	for label := range pool {
		if isBase(label) {
			base = append(base, label)
		}
	}
	sort.Strings(base)
	if len(base) > 0 {
		sel.ChosenLabel = base[0]
	} else if poolKind == "finals" {
		labels := sortedKeys(pool)
		if len(labels) == 0 {
			sel.Error = truncate(err.Error(), 350) + "; no delivered base artifact was available for a neutral fallback"
			return false
		}
		sel.ChosenLabel = labels[0]
	} else {
		sel.Error = truncate(err.Error(), 350) + "; no delivered base artifact was available for a neutral fallback"
		return false
	}
	for a, label := range sel.IDMap {
		if label == sel.ChosenLabel {
			sel.ChosenID = a
			break
		}
	}
	sel.Fallback = true
	sel.Error = truncate(err.Error(), 400)
	return true
}

func persist(sel *Selection, root, runDir string) {
	rec := sel.ToDict()
	rec["chosen_run_dir"] = runDir
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		sel.OK = false
		sel.Error = truncate(sel.Error+" | could not persist selection: "+err.Error(), 400)
		return
	}
	if err := os.WriteFile(filepath.Join(root, "selection.json"), b, 0o644); err != nil {
		sel.OK = false
		sel.Error = truncate(sel.Error+" | could not persist selection: "+err.Error(), 400)
	}
}

// RunSelection picks one output. A selector failure falls back to a delivered
// base and never raises; an adapter bug does raise, because it is a bug and not
// a selection outcome.
func RunSelection(taskID string, k int, mode string, candidates map[string]model.RunView, adapter model.BenchmarkAdapter, prop model.Proposer, workDir, poolKind string) *Selection {
	sel := &Selection{TaskID: taskID, Mode: mode, K: k, IDMap: map[string]string{}, Dropped: []string{}}
	defer func() {
		if err := plugin.EmitDefault(plugin.EventAfterSelection, map[string]any{
			"task_id":      taskID,
			"mode":         mode,
			"k":            k,
			"chosen_label": sel.ChosenLabel,
			"ok":           sel.OK,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: hook %s: %v\n", plugin.EventAfterSelection, err)
		}
	}()
	bp := resolvePrompts(adapter, taskID)

	pool, artifacts := renderPool(candidates, adapter, sel)
	sel.NCandidates = len(pool)
	if len(pool) == 0 {
		sel.Error = "no candidate produced an artifact"
		return sel
	}

	sel.IDMap = AssignIDs(sortedKeys(pool), taskID, k, mode)

	root := filepath.Join(workDir, "selection", fmt.Sprintf("%s%d", mode, k))
	_ = os.RemoveAll(root)
	_ = os.MkdirAll(root, 0o755)
	_ = os.WriteFile(filepath.Join(root, "task.md"), []byte(adapter.TaskPrompt(taskID)), 0o644)
	if _, err := context.CopySource(adapter, taskID, root); err != nil {
		sel.Error = err.Error()
		return sel
	}

	candDir := filepath.Join(root, "candidates")
	_ = os.MkdirAll(candDir, 0o755)
	assetNames := writeCandidates(sel, artifacts, pool, candDir, adapter)

	ids := make([]string, 0, len(sel.IDMap))
	for a := range sel.IDMap {
		ids = append(ids, a)
	}
	sort.Strings(ids)
	idsJoined := strings.Join(ids, ", ")
	referenceOnly := false
	if p, ok := adapter.(model.DeliverableAssetsReferenceOnlyProvider); ok {
		referenceOnly = p.DeliverableAssetsReferenceOnly()
	}
	aLine, aEvid := evidenceBlock(assetNames, adapter, referenceOnly)
	selectPrompt, err := prompts.Select(bp, len(pool), poolKind, aLine)
	if err != nil {
		sel.Error = err.Error()
		return sel
	}
	mission := strings.Join([]string{
		selectPrompt,
		"# YOUR EVIDENCE\n\nIt is on disk. Read it -- do not answer from this message alone.\n\n" +
			"context/task.md                 the instructions\n" +
			"context/source/                 task source materials, when supplied\n" +
			"context/candidates/<id>.md      one file per candidate: " + idsJoined + "\n" +
			aEvid +
			"\nOpen every candidate before choosing" +
			openAssetsClause(assetNames, referenceOnly) +
			". Choose exactly one of: " + idsJoined + ".",
	}, "\n\n")

	if err := context.AssertNoGraderVerdicts(root); err != nil {
		sel.Error = err.Error()
		return sel
	}

	reply, callErr := prop.Call(mission, root, fmt.Sprintf("select.%s%d", mode, k), model.CallOptions{})
	sel.USD += reply.CostUSD
	if callErr != nil {
		if pe, ok := callErr.(*proposer.ProposerError); ok && reply.CostUSD == 0 {
			sel.USD += pe.CostUSD
		}
		if !fallback(sel, pool, poolKind, callErr) {
			return sel
		}
	} else {
		m := choiceRe.FindStringSubmatch(reply.Text)
		if m == nil {
			if !fallback(sel, pool, poolKind, fmt.Errorf("no ```choice block in the reply")) {
				return sel
			}
		} else {
			anon := strings.TrimSpace(m[1])
			if _, ok := sel.IDMap[anon]; !ok {
				if !fallback(sel, pool, poolKind, fmt.Errorf("chose %q, which is not one of %s", anon, idsJoined)) {
					return sel
				}
			} else {
				if w := whyRe.FindStringSubmatch(reply.Text); w != nil {
					sel.Why = truncate(strings.TrimSpace(w[1]), 2000)
				}
				sel.ChosenID = anon
				sel.ChosenLabel = sel.IDMap[anon]
				sel.OK = true
			}
		}
	}

	if chosen, ok := pool[sel.ChosenLabel]; ok {
		sel.ChosenRunID = chosen.RunID
		sel.ChosenIsBase = isBase(sel.ChosenLabel)
		persist(sel, root, chosen.RunDir)
	} else {
		sel.ChosenIsBase = isBase(sel.ChosenLabel)
		persist(sel, root, "")
	}
	return sel
}

func openAssetsClause(assetNames map[string]bool, referenceOnly bool) string {
	if len(assetNames) > 0 && !referenceOnly {
		return ", INCLUDING the rendered evidence in its directory"
	}
	return ""
}

// TrivialSelection delivers the single k=1 final without a selector session.
func TrivialSelection(taskID string, k int, mode string, candidates map[string]model.RunView, adapter model.BenchmarkAdapter, workDir string) *Selection {
	sel := &Selection{TaskID: taskID, Mode: mode, K: k, Trivial: true, IDMap: map[string]string{}, Dropped: []string{}}
	defer func() {
		if err := plugin.EmitDefault(plugin.EventAfterSelection, map[string]any{
			"task_id":      taskID,
			"mode":         mode,
			"k":            k,
			"chosen_label": sel.ChosenLabel,
			"ok":           sel.OK,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: hook %s: %v\n", plugin.EventAfterSelection, err)
		}
	}()
	if len(candidates) > 1 {
		sel.Error = fmt.Sprintf("trivial_selection expects at most one candidate (the k=1 final), got %v", sortedKeys(candidates))
		return sel
	}
	pool, _ := renderPool(candidates, adapter, sel)
	sel.NCandidates = len(pool)
	if len(pool) == 0 {
		sel.Error = "no candidate produced an artifact (finals-only pool has no base fallback)"
		return sel
	}
	label := sortedKeys(pool)[0]
	sel.OK = true
	sel.ChosenID = "A"
	sel.ChosenLabel = label
	sel.IDMap = map[string]string{"A": label}
	sel.ChosenRunID = pool[label].RunID
	sel.ChosenIsBase = isBase(label)
	sel.Why = "trivial pool: single final at k=1; delivered without a selector session"

	root := filepath.Join(workDir, "selection", fmt.Sprintf("%s%d", mode, k))
	_ = os.RemoveAll(root)
	_ = os.MkdirAll(root, 0o755)
	persist(sel, root, pool[label].RunDir)
	return sel
}

// ReflectAdoption learns from harness edits, decisions, trajectories, and
// deliverables after adoption.
func ReflectAdoption(taskID string, sel *Selection, candidates map[string]model.RunView, adapter model.BenchmarkAdapter, prop model.Proposer, workDir string, decisions map[string]string) map[string]any {
	if sel == nil || !sel.OK {
		return map[string]any{}
	}
	chosen, ok := candidates[sel.ChosenLabel]
	if !ok {
		return map[string]any{}
	}
	root := filepath.Join(workDir, "reflection", fmt.Sprintf("%s%d", sel.Mode, sel.K))
	harnesses := filepath.Join(workDir, "harnesses")
	var pool []context.PoolEntry
	for _, label := range sortedKeys(candidates) {
		if strings.HasPrefix(label, "base") {
			continue
		}
		rv := candidates[label]
		pool = append(pool, context.PoolEntry{Label: label, Dir: filepath.Join(harnesses, label), Run: &rv})
	}
	evidence, err := context.Build(root, adapter, taskID, sortedRunViews(candidates), context.BuildOptions{
		HarnessDir: filepath.Join(harnesses, sel.ChosenLabel),
		Pool:       pool,
		Decisions:  decisions,
	})
	if err != nil {
		return map[string]any{}
	}
	_ = copyTree(adapter.BaseHarness(), filepath.Join(root, "base_harness"))
	adoption, _ := json.MarshalIndent(map[string]any{
		"chosen_label":  sel.ChosenLabel,
		"candidate_ids": sel.IDMap,
		"reason":        sel.Why,
	}, "", "  ")
	_ = os.WriteFile(filepath.Join(root, "adoption.json"), append(adoption, '\n'), 0o644)
	if err := context.AssertNoLeakPaths(root, adapter.Spec().LeakGlobs); err != nil {
		return map[string]any{}
	}
	if err := context.AssertNoGraderVerdicts(root); err != nil {
		return map[string]any{}
	}
	experience := distil(taskID, sel, candidates, adapter, prop, root, evidence.Layout())
	sel.Experience = experience
	persist(sel, filepath.Join(workDir, "selection", fmt.Sprintf("%s%d", sel.Mode, sel.K)), chosen.RunDir)
	return experience
}

func distil(taskID string, sel *Selection, pool map[string]model.RunView, adapter model.BenchmarkAdapter, prop model.Proposer, root, layout string) map[string]any {
	bp := resolvePrompts(adapter, taskID)
	expPrompt, err := prompts.Experience(bp)
	if err != nil {
		return map[string]any{}
	}
	mission := strings.Join([]string{
		expPrompt,
		"# WHAT HAPPENED\n\n" +
			fmt.Sprintf("Harness %s was adopted. The selection reasoning was:\n\n%s\n\n", sel.ChosenLabel, sel.Why) +
			"context/adoption.json maps any anonymous IDs in that reasoning to rollout labels. Compare context/harness/ with context/base_harness/ and the candidates in context/pool/. Read the decisions and execution contrasts before writing.\n\n" +
			layout,
	}, "\n\n")
	expRoot := root + ".experience"
	_ = os.RemoveAll(expRoot)
	_ = copyTree(root, expRoot)
	if err := context.AssertNoGraderVerdicts(expRoot); err != nil {
		return map[string]any{}
	}
	reply, callErr := prop.Call(mission, expRoot, fmt.Sprintf("experience.%s%d", sel.Mode, sel.K), model.CallOptions{})
	if callErr != nil {
		if pe, ok := callErr.(*proposer.ProposerError); ok {
			sel.USD += pe.CostUSD
		}
		return map[string]any{}
	}
	sel.USD += reply.CostUSD
	var edits string
	if m := editsRe.FindStringSubmatch(reply.Text); m != nil {
		edits = strings.TrimSpace(m[1])
		_ = os.WriteFile(filepath.Join(root, "edits.md"), []byte(edits+"\n"), 0o644)
	}
	m := expRe.FindStringSubmatch(reply.Text)
	if m == nil {
		return map[string]any{}
	}
	out := map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(m[1]), "\n") {
		trimmed := strings.TrimSpace(line)
		isFormatted := false
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
			trimmed = strings.TrimSpace(trimmed[2:])
			isFormatted = true
		}
		if !strings.Contains(trimmed, ":") {
			continue
		}
		key, val, _ := strings.Cut(trimmed, ":")
		rawKey := strings.ToLower(strings.TrimSpace(key))
		normKey := strings.TrimSpace(strings.Trim(rawKey, "*_`"))
		if rawKey != normKey {
			isFormatted = true
		}
		if strings.HasPrefix(rawKey, "**") && !strings.HasSuffix(rawKey, "**") {
			val = strings.TrimPrefix(val, "**")
		} else if strings.HasPrefix(rawKey, "__") && !strings.HasSuffix(rawKey, "__") {
			val = strings.TrimPrefix(val, "__")
		}
		switch normKey {
		case "cue", "lesson", "evidence", "confidence":
			if _, exists := out[normKey]; exists && isFormatted {
				continue
			}
			out[normKey] = strings.TrimSpace(val)
		}
	}
	for _, key := range []string{"cue", "lesson", "evidence"} {
		if v, ok := out[key].(string); !ok || v == "" {
			return map[string]any{}
		}
	}
	if edits != "" {
		out["edits"] = edits
	}
	var rawParts []string
	for _, k := range []string{"cue", "lesson", "evidence", "confidence", "edits"} {
		if v, ok := out[k].(string); ok {
			rawParts = append(rawParts, v)
		}
	}
	doc, _ := json.Marshal(out)
	rawParts = append(rawParts, string(doc))
	if err := context.AssertTreeHasNoGraderVerdicts(model.Tree{"EXPERIENCE.md": strings.Join(rawParts, "\n")}); err != nil {
		return map[string]any{}
	}
	return out
}

// --- helpers ---

func resolvePrompts(adapter model.BenchmarkAdapter, taskID string) model.BenchPrompts {
	if p, ok := adapter.(model.PromptsProvider); ok {
		return p.PromptsFor(taskID)
	}
	return adapter.Spec().Prompts
}

func sortedKeys(m map[string]model.RunView) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedRunViews(m map[string]model.RunView) []model.RunView {
	out := make([]model.RunView, 0, len(m))
	for _, k := range sortedKeys(m) {
		out = append(out, m[k])
	}
	return out
}

func safeDeliverable(adapter model.BenchmarkAdapter, runDir string) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = ""
		}
	}()
	return adapter.DeliverableText(runDir)
}

func safeTrajectory(adapter model.BenchmarkAdapter, runDir string, trunc int) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = ""
		}
	}()
	return adapter.Trajectory(runDir, trunc)
}

func truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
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

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return err
		}
		return os.WriteFile(t, data, 0o644)
	})
}
