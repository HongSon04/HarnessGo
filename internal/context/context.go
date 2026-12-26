// Package context ports harness2/core/context.py: the evidence tree an agentic
// proposer reads. It is the only way evidence reaches a model.
//
// Layout written under the destination directory:
//
//	context/task.md                  the task as the agent received it
//	context/rollouts/<label>.md      full trajectory -- no prompt-budget truncation
//	context/deliverables/<label>.md  the artifact, via the judge's own extractor
//	context/harness/<rel>            the c1..c8 tree being edited
//	context/library/INDEX.md         earlier tasks in this domain + their full harnesses
//	context/pool/<label>/            candidate harness + its rollout (aggregate / select only)
//	MISSION.md                       what to do with all of it
package context

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// ContextTree is a built evidence tree, plus what actually landed in it.
type ContextTree struct {
	Root             string
	TaskID           string
	Rollouts         []string
	Deliverables     []string
	HarnessFiles     int
	Library          bool
	Pool             []string
	Failed           []string
	DeliverablesMode string
	SourceFiles      int
	Decisions        int
}

// Layout is the evidence-layout listing that goes in the mission; it only
// mentions what exists.
func (c *ContextTree) Layout() string {
	lines := []string{"context/task.md                  the task as the agent received it"}
	if c.SourceFiles > 0 {
		lines = append(lines, "context/source/                 task source materials")
	}
	if c.Decisions > 0 {
		lines = append(lines, "context/decisions/              earlier edits and composition decisions")
	}
	if len(c.Rollouts) > 0 {
		n := len(c.Rollouts)
		shown := c.Rollouts
		if n > 6 {
			shown = c.Rollouts[:6]
		}
		names := make([]string, 0, len(shown))
		for _, r := range shown {
			names = append(names, r+".md")
		}
		more := ""
		if n > 6 {
			more = fmt.Sprintf(" (+%d more)", n-6)
		}
		lines = append(lines, fmt.Sprintf("context/rollouts/               FULL trajectories: %s%s", strings.Join(names, ", "), more))
	}
	if len(c.Deliverables) > 0 {
		if c.DeliverablesMode == "names" {
			lines = append(lines, "context/deliverables/<label>/    INDEX.md lists WHICH files each rollout produced -- names only.")
			lines = append(lines, "                                 File contents are deliberately not provided on this benchmark; work from the trajectories and the file set itself.")
		} else {
			lines = append(lines, "context/deliverables/<label>/    the files each rollout produced, one per artifact (browse INDEX.md for the set)")
		}
	}
	if c.HarnessFiles > 0 {
		lines = append(lines, fmt.Sprintf("context/harness/                the harness you are editing (%d files)", c.HarnessFiles))
	}
	if len(c.Pool) > 0 {
		lines = append(lines, fmt.Sprintf("context/pool/                   %d candidates, each with its harness and its rollout", len(c.Pool)))
	}
	if c.Library {
		lines = append(lines, "context/library/                earlier tasks in this area -- browse INDEX.md first, then open what looks relevant")
	}
	return strings.Join(lines, "\n")
}

// PoolEntry is one pool candidate: its label, its harness directory, and its
// rollout when one exists.
type PoolEntry struct {
	Label string
	Dir   string
	Run   *model.RunView
}

// BuildOptions carries the optional inputs of Build.
type BuildOptions struct {
	HarnessDir string
	LibraryDir string
	Pool       []PoolEntry
	Decisions  map[string]string
	ObsTrunc   *int
}

// Build writes the evidence tree and returns what landed, so the mission
// describes only that.
func Build(dest string, adapter model.BenchmarkAdapter, taskID string, rollouts []model.RunView, opts BuildOptions) (*ContextTree, error) {
	if err := os.RemoveAll(dest); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, err
	}
	trunc := adapter.Spec().ObsTrunc
	if opts.ObsTrunc != nil {
		trunc = *opts.ObsTrunc
	}

	if err := os.WriteFile(filepath.Join(dest, "task.md"), []byte(adapter.TaskPrompt(taskID)), 0o644); err != nil {
		return nil, err
	}
	sourceFiles, err := CopySource(adapter, taskID, dest)
	if err != nil {
		return nil, err
	}
	for label, notes := range opts.Decisions {
		if notes == "" {
			notes = "No decision notes returned."
		}
		p := filepath.Join(dest, "decisions", label+".md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, []byte(notes), 0o644); err != nil {
			return nil, err
		}
	}

	gotR := []string{}
	gotD := []string{}
	failedR := []string{}
	if len(rollouts) > 0 {
		if err := os.MkdirAll(filepath.Join(dest, "rollouts"), 0o755); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Join(dest, "deliverables"), 0o755); err != nil {
			return nil, err
		}
	}
	namesOnly := adapter.Spec().ProposerDeliverables == "names"
	for _, r := range rollouts {
		failure := writeRollout(dest, r, adapter, trunc, namesOnly)
		if failure != "" {
			failedR = append(failedR, failure)
		} else {
			gotR = append(gotR, r.Label)
		}
		gotD = append(gotD, r.Label)
	}

	nH := 0
	if opts.HarnessDir != "" && isDir(opts.HarnessDir) {
		if err := AssertNoLeakPaths(opts.HarnessDir, adapter.Spec().LeakGlobs); err != nil {
			return nil, err
		}
		nH, err = copyTree(opts.HarnessDir, filepath.Join(dest, "harness"))
		if err != nil {
			return nil, err
		}
	}

	gotP, err := writePool(dest, opts.Pool, adapter, trunc, namesOnly)
	if err != nil {
		return nil, err
	}

	lib := false
	if opts.LibraryDir != "" && isDir(opts.LibraryDir) && dirNonEmpty(opts.LibraryDir) {
		if err := AssertNoLeakPaths(opts.LibraryDir, adapter.Spec().LeakGlobs); err != nil {
			return nil, err
		}
		if err := copyTreeAll(opts.LibraryDir, filepath.Join(dest, "library")); err != nil {
			return nil, err
		}
		lib = true
	}

	if err := AssertNoLeakPaths(dest, adapter.Spec().LeakGlobs); err != nil {
		return nil, err
	}
	if err := AssertNoGraderVerdicts(dest); err != nil {
		return nil, err
	}

	if len(rollouts) > 0 && len(gotR) == 0 {
		shown := failedR
		if len(shown) > 4 {
			shown = shown[:4]
		}
		return nil, fmt.Errorf("no trajectory could be rendered for ANY rollout -- the proposer would be adapting on nothing: %s", strings.Join(shown, "; "))
	}

	mode := "contents"
	if namesOnly {
		mode = "names"
	}
	return &ContextTree{
		Root:             dest,
		TaskID:           taskID,
		Rollouts:         gotR,
		Deliverables:     gotD,
		HarnessFiles:     nH,
		Library:          lib,
		Pool:             gotP,
		Failed:           failedR,
		DeliverablesMode: mode,
		SourceFiles:      sourceFiles,
		Decisions:        len(opts.Decisions),
	}, nil
}

// CopySource copies the task's source material under root, minus answer-key
// paths.
func CopySource(adapter model.BenchmarkAdapter, taskID, root string) (int, error) {
	provider, ok := adapter.(model.TaskFilesProvider)
	if !ok {
		return 0, nil
	}
	src, ok := provider.TaskFiles(taskID)
	if !ok || src == "" || !isDir(src) {
		return 0, nil
	}
	dst := filepath.Join(root, "source")
	srcN := 0
	files, err := walkFiles(src)
	if err != nil {
		return 0, err
	}
	for _, f := range files {
		rel := relSlash(src, f)
		if hasPycachePart(rel) {
			continue
		}
		if matchesLeak(rel, adapter.Spec().LeakGlobs) {
			continue
		}
		t := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return 0, err
		}
		if err := copyFile(f, t); err != nil {
			return 0, err
		}
		srcN++
	}
	if srcN > 0 {
		if err := AssertNoLeakPaths(dst, adapter.Spec().LeakGlobs); err != nil {
			return 0, err
		}
	}
	return srcN, nil
}

func writeRollout(dest string, r model.RunView, adapter model.BenchmarkAdapter, trunc int, namesOnly bool) string {
	failure := ""
	trajPath := filepath.Join(dest, "rollouts", r.Label+".md")
	traj, err := safeTrajectory(adapter, r.RunDir, trunc)
	if err != nil {
		_ = os.WriteFile(trajPath, []byte(fmt.Sprintf("(trajectory unavailable: %v)", err)), 0o644)
		failure = fmt.Sprintf("%s: %v", r.Label, err)
	} else {
		_ = os.WriteFile(trajPath, []byte(traj), 0o644)
	}

	perFile := map[string]string{}
	if namesOnly {
		writeListing(filepath.Join(dest, "deliverables", r.Label), r.Label, listing(adapter, r.RunDir))
	} else if provider, ok := adapter.(model.DeliverableFilesProvider); ok {
		perFile = provider.DeliverableFiles(r.RunDir)
	}
	if len(perFile) == 0 {
		if !namesOnly {
			text := "(no deliverable produced)"
			if t, err := safeDeliverable(adapter, r.RunDir); err == nil {
				if t != "" {
					text = t
				}
			} else {
				text = fmt.Sprintf("(deliverable unavailable: %v)", err)
			}
			_ = os.WriteFile(filepath.Join(dest, "deliverables", r.Label+".md"), []byte(text), 0o644)
		}
		return failure
	}

	d := filepath.Join(dest, "deliverables", r.Label)
	_ = os.MkdirAll(d, 0o755)
	imgs := images(adapter, r.RunDir)
	if len(imgs) > 8 {
		imgs = imgs[:8]
	}
	for _, img := range imgs {
		t := filepath.Join(d, "images", filepath.Base(img))
		_ = os.MkdirAll(filepath.Dir(t), 0o755)
		_ = copyFile(img, t)
	}
	names := make([]string, 0, len(perFile))
	for name := range perFile {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		body := perFile[name]
		safe := strings.ReplaceAll(name, "/", "__")
		if safe == "" {
			safe = "unnamed"
		}
		suffix := ""
		if !strings.HasSuffix(safe, ".txt") {
			suffix = ".txt"
		}
		_ = os.WriteFile(filepath.Join(d, safe+suffix), []byte(body), 0o644)
	}
	rawNames := []string{}
	if provider, ok := adapter.(model.DeliverableAssetsProvider); ok {
		for _, src := range provider.DeliverableAssets(r.RunDir) {
			t := filepath.Join(d, "raw", filepath.Base(src))
			_ = os.MkdirAll(filepath.Dir(t), 0o755)
			if err := copyFile(src, t); err == nil {
				rawNames = append(rawNames, filepath.Base(src))
			}
		}
	}
	rawNote := ""
	if len(rawNames) > 0 {
		rawNote = "\n\n`raw/` holds the binary originals of the artifacts above (same names). The rendered\n`.txt` view is CANONICAL -- it reads each artifact the way the grader does (a formula\nwith no cached value renders as the empty cell the grader sees, even though the raw\nworkbook computes it on open). Open a raw file only for detail the rendering flattened,\nnever to overrule it.\n"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s produced %d file(s)\n\n", r.Label, len(perFile))
	for _, name := range names {
		fmt.Fprintf(&sb, "- `%s`  (%d chars extracted)\n", name, len(perFile[name]))
	}
	sb.WriteString("\n\nEach `.txt` is the artifact converted to text by the SAME reader the work\nis assessed through, so reason about correctness from these -- an artifact\nthat does not survive that conversion is treated as unreadable however good\nit looks. `images/` holds any images from the same set, which are also part\nof how the work is read.\n")
	sb.WriteString(rawNote)
	_ = os.WriteFile(filepath.Join(d, "INDEX.md"), []byte(sb.String()), 0o644)
	return failure
}

func writePool(dest string, pool []PoolEntry, adapter model.BenchmarkAdapter, trunc int, namesOnly bool) ([]string, error) {
	got := []string{}
	for _, entry := range pool {
		d := filepath.Join(dest, "pool", entry.Label)
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
		if entry.Dir != "" && isDir(entry.Dir) {
			if err := AssertNoLeakPaths(entry.Dir, adapter.Spec().LeakGlobs); err != nil {
				return nil, err
			}
			if _, err := copyTree(entry.Dir, filepath.Join(d, "harness")); err != nil {
				return nil, err
			}
			surface := adapter.Substrate().Surface()
			reference, _ := tree.ReadTree(surface, filepath.Join(dest, "harness"), nil)
			candidate, _ := tree.ReadTree(surface, entry.Dir, nil)
			keys := map[string]bool{}
			for k := range reference {
				keys[k] = true
			}
			for k := range candidate {
				keys[k] = true
			}
			sorted := make([]string, 0, len(keys))
			for k := range keys {
				sorted = append(sorted, k)
			}
			sort.Strings(sorted)
			var diff strings.Builder
			for _, name := range sorted {
				diff.WriteString(unifiedDiff(reference[name], candidate[name], "current/"+name, entry.Label+"/"+name))
			}
			_ = os.WriteFile(filepath.Join(d, "harness.diff"), []byte(diff.String()), 0o644)
		}
		if entry.Run != nil {
			traj, err := safeTrajectory(adapter, entry.Run.RunDir, trunc)
			if err != nil {
				_ = os.WriteFile(filepath.Join(d, "rollout.md"), []byte(fmt.Sprintf("(unavailable: %v)", err)), 0o644)
			} else {
				_ = os.WriteFile(filepath.Join(d, "rollout.md"), []byte(traj), 0o644)
				produced := "(nothing produced)"
				if namesOnly {
					produced = listingMd(entry.Label, listing(adapter, entry.Run.RunDir))
				} else if t, err := safeDeliverable(adapter, entry.Run.RunDir); err == nil && t != "" {
					produced = t
				}
				_ = os.WriteFile(filepath.Join(d, "produced.md"), []byte(produced), 0o644)
			}
		}
		got = append(got, entry.Label)
	}
	return got, nil
}

func listing(adapter model.BenchmarkAdapter, runDir string) []string {
	provider, ok := adapter.(model.DeliverableListingProvider)
	if !ok {
		return []string{"(this adapter declares proposer_deliverables='names' but implements no deliverable_listing -- nothing can be listed)"}
	}
	return provider.DeliverableListing(runDir)
}

const withheldNote = "CONTENTS ARE WITHHELD ON THIS PATH, DELIBERATELY. You are shown WHICH files the rollout\nproduced and not what is inside them. This is not an oversight and not a size budget:\non this benchmark the extracted-deliverable tree lives inside the same trial directory as\nthe grader's own output, so serving file bodies here once served the grader's pass rate\nand failed-check names along with them. Reason about the work from the TRAJECTORY -- what\nwas attempted, what was observed, what the run did with what it saw -- and from the file\nset itself, which is evidence in its own right: the task names the artifacts it expects,\nso a missing or misnamed file is a finding. Do not ask for the contents and do not infer\nthat an unlisted file is empty.\n"

func listingMd(label string, names []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s produced %d file(s)\n\n", label, len(names))
	fmt.Fprintf(&sb, "%s: %s\n\n", label, pyListRepr(names))
	for _, n := range names {
		fmt.Fprintf(&sb, "- `%s`\n", n)
	}
	sb.WriteString("\n" + withheldNote)
	return sb.String()
}

func writeListing(d, label string, names []string) {
	_ = os.MkdirAll(d, 0o755)
	_ = os.WriteFile(filepath.Join(d, "INDEX.md"), []byte(listingMd(label, names)), 0o644)
}

func images(adapter model.BenchmarkAdapter, runDir string) []string {
	provider, ok := adapter.(model.DeliverableImagesProvider)
	if !ok {
		return nil
	}
	return provider.DeliverableImages(runDir)
}

func copyTree(src, dst string) (int, error) {
	n := 0
	files, err := walkFiles(src)
	if err != nil {
		return 0, err
	}
	for _, p := range files {
		rel := relSlash(src, p)
		if hasPycachePart(rel) || strings.HasSuffix(rel, ".pyc") {
			continue
		}
		t := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return n, err
		}
		if err := copyFile(p, t); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func copyTreeAll(src, dst string) error {
	files, err := walkFiles(src)
	if err != nil {
		return err
	}
	for _, p := range files {
		rel := relSlash(src, p)
		t := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return err
		}
		if err := copyFile(p, t); err != nil {
			return err
		}
	}
	return nil
}

// AssertNoLeakPaths rejects benchmark-declared answer-key paths before a
// context reaches a model.
func AssertNoLeakPaths(root string, patterns []string) error {
	if len(patterns) == 0 || !isDir(root) {
		return nil
	}
	files, err := walkFiles(root)
	if err != nil {
		return err
	}
	hits := []string{}
	for _, p := range files {
		rel := relSlash(root, p)
		for _, pattern := range patterns {
			pat := strings.ReplaceAll(pattern, "\\", "/")
			pat = strings.TrimPrefix(pat, "./")
			if fnmatch(rel, pat) || fnmatch(rel, "*/"+pat) {
				hits = append(hits, rel)
				break
			}
		}
	}
	if len(hits) > 0 {
		sort.Strings(hits)
		if len(hits) > 8 {
			hits = hits[:8]
		}
		return fmt.Errorf("answer-key path(s) would enter model context: %s", strings.Join(hits, ", "))
	}
	return nil
}

// GraderVerdictMarkers are the strings that must never reach a model.
var GraderVerdictMarkers = []string{
	"deterministic_eval_summary",
	"deterministic_eval_result",
	"judge_scope_and_deterministic_status",
	"Judge findings on the rendered result",
	`"passed_count"`,
	`"pass_rate"`,
	`"test_pass_rate"`,
}

var markerScanSuffixes = map[string]bool{
	".md": true, ".txt": true, ".json": true, ".csv": true, ".tsv": true,
	".yaml": true, ".yml": true, ".html": true, ".htm": true, ".log": true,
	".py": true, ".js": true, ".sh": true, ".xml": true, ".ini": true,
	".toml": true, ".patch": true, ".diff": true, "": true,
}

// AssertNoGraderVerdicts refuses a context tree containing the grader's own
// output, by file name and by content.
func AssertNoGraderVerdicts(root string) error {
	if !isDir(root) {
		return nil
	}
	files, err := walkFiles(root)
	if err != nil {
		return err
	}
	for _, p := range files {
		rel := relSlash(root, p)
		for _, m := range GraderVerdictMarkers {
			if strings.Contains(rel, m) {
				return fmt.Errorf("grader verdict would enter model context: %q matched marker %q in its NAME. The tripwire in core.context fired -- this is a leak, not a false positive to widen around. Find the read path that produced it.", rel, m)
			}
		}
		if !markerScanSuffixes[strings.ToLower(filepath.Ext(p))] {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		body := string(data)
		for _, m := range GraderVerdictMarkers {
			if i := strings.Index(body, m); i >= 0 {
				lo := i - 60
				if lo < 0 {
					lo = 0
				}
				hi := i + 120
				if hi > len(body) {
					hi = len(body)
				}
				return fmt.Errorf("grader verdict would enter model context: %q contains marker %q at offset %d (%q). The tripwire in core.context fired -- this is a leak, not a false positive to widen around. Find the read path that produced it.", rel, m, i, body[lo:hi])
			}
		}
	}
	return nil
}

// AssertTreeHasNoGraderVerdicts is the same tripwire on an agent-authored
// harness tree (rel -> body), before it can be rolled or stored.
func AssertTreeHasNoGraderVerdicts(t model.Tree) error {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rel := range keys {
		for _, m := range GraderVerdictMarkers {
			if strings.Contains(rel, m) {
				return fmt.Errorf("harness file %q has grader-verdict marker %q in its NAME; rename it -- files carrying these strings cannot be served as evidence to later tasks", rel, m)
			}
		}
		if !markerScanSuffixes[strings.ToLower(path.Ext(rel))] {
			continue
		}
		body := t[rel]
		for _, m := range GraderVerdictMarkers {
			if i := strings.Index(body, m); i >= 0 {
				lo := i - 60
				if lo < 0 {
					lo = 0
				}
				hi := i + 120
				if hi > len(body) {
					hi = len(body)
				}
				return fmt.Errorf("harness file %q contains grader-verdict marker %q at offset %d (%q); remove or rename that string -- files carrying it cannot be served as evidence to later tasks", rel, m, i, body[lo:hi])
			}
		}
	}
	return nil
}

// Mission is the short pointer to the evidence on disk: the job, where the
// evidence is, and the instruction to open it.
func Mission(c *ContextTree, job string) string {
	parts := []string{
		strings.TrimSpace(job),
		"",
		"# YOUR EVIDENCE",
		"",
		"It is on disk, in `context/`. Read it -- do not answer from this message alone.",
		"",
		c.Layout(),
		"",
		"Every trajectory EVENT is present: the trajectory was not clipped to fit this mission. An individual observation may contain an explicit renderer-truncation marker; that marker is ours, not behavior by the solver. Do not diagnose it as a solver failure.",
		"",
		"Read `task.md` and the current harness first. Inventory every available rollout or candidate and inspect each at least once before deciding. For a candidate, compare what changed from its editing baseline, what behavior changed in its rollout, what improved, and what regressed or remained unresolved. Then deep-read the evidence relevant to any edit. Cite the specific trajectory moment behind every change; one you cannot trace to a moment is speculation.",
	}
	return strings.Join(parts, "\n")
}

// --- helpers ---

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func dirNonEmpty(p string) bool {
	entries, err := os.ReadDir(p)
	return err == nil && len(entries) > 0
}

func relSlash(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

func hasPycachePart(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if part == "__pycache__" {
			return true
		}
	}
	return false
}

func walkFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		out = append(out, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

func safeTrajectory(adapter model.BenchmarkAdapter, runDir string, trunc int) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	return adapter.Trajectory(runDir, trunc), nil
}

func safeDeliverable(adapter model.BenchmarkAdapter, runDir string) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	return adapter.DeliverableText(runDir), nil
}

// matchesLeak reports whether rel matches any leak glob, either directly or
// under any directory prefix.
func matchesLeak(rel string, globs []string) bool {
	for _, g := range globs {
		pat := strings.TrimPrefix(strings.ReplaceAll(g, "\\", "/"), "./")
		if fnmatch(rel, pat) || fnmatch(rel, "*/"+pat) {
			return true
		}
	}
	return false
}

// fnmatch is a small Python-fnmatch-compatible matcher: `*` matches any run of
// characters including `/`, `?` matches one character, `[seq]` a character
// class. Matching is case-insensitive on Windows, like os.path.normcase.
func fnmatch(name, pat string) bool {
	if isWindows {
		name = strings.ToLower(name)
		pat = strings.ToLower(pat)
	}
	return fnmatchAt(name, pat)
}

var isWindows = os.PathSeparator == '\\'

func fnmatchAt(name, pat string) bool {
	// Iterative backtracking matcher.
	ni, pi := 0, 0
	starPi, starNi := -1, -1
	for ni < len(name) {
		if pi < len(pat) {
			switch pat[pi] {
			case '*':
				starPi = pi
				starNi = ni
				pi++
				continue
			case '?':
				pi++
				ni++
				continue
			case '[':
				if end := strings.IndexByte(pat[pi:], ']'); end > 0 {
					set := pat[pi+1 : pi+end]
					if matchClass(name[ni], set) {
						pi += end + 1
						ni++
						continue
					}
				} else if pat[pi] == name[ni] {
					pi++
					ni++
					continue
				}
			default:
				if pat[pi] == name[ni] {
					pi++
					ni++
					continue
				}
			}
		}
		if starPi >= 0 {
			pi = starPi + 1
			starNi++
			ni = starNi
			continue
		}
		return false
	}
	for pi < len(pat) && pat[pi] == '*' {
		pi++
	}
	return pi == len(pat)
}

func matchClass(c byte, set string) bool {
	neg := false
	if len(set) > 0 && (set[0] == '!' || set[0] == '^') {
		neg = true
		set = set[1:]
	}
	matched := false
	for i := 0; i < len(set); i++ {
		if i+2 < len(set) && set[i+1] == '-' {
			if c >= set[i] && c <= set[i+2] {
				matched = true
			}
			i += 2
			continue
		}
		if set[i] == c {
			matched = true
		}
	}
	if neg {
		return !matched
	}
	return matched
}

// unifiedDiff renders a Python difflib.unified_diff-shaped diff over lines.
func unifiedDiff(a, b, fromfile, tofile string) string {
	al := splitLinesKeep(a)
	bl := splitLinesKeep(b)
	if equalLines(al, bl) {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", fromfile, tofile)
	ops := diffOps(al, bl)
	// Group ops into hunks with 3 lines of context.
	type op = diffOp
	var flat []op
	flat = append(flat, ops...)
	const ctx = 3
	i := 0
	for i < len(flat) {
		if flat[i].kind == ' ' {
			i++
			continue
		}
		start := i - ctx
		if start < 0 {
			start = 0
		}
		end := i
		for end < len(flat) {
			if flat[end].kind != ' ' {
				end++
				continue
			}
			// look ahead for another change within ctx
			j := end
			for j < len(flat) && flat[j].kind == ' ' && j-end < ctx {
				j++
			}
			if j < len(flat) && flat[j].kind != ' ' {
				end = j
				continue
			}
			end += ctx
			if end > len(flat) {
				end = len(flat)
			}
			break
		}
		if end > len(flat) {
			end = len(flat)
		}
		aStart, bStart := 0, 0
		for k := 0; k < start; k++ {
			if flat[k].kind != '+' {
				aStart++
			}
			if flat[k].kind != '-' {
				bStart++
			}
		}
		aCount, bCount := 0, 0
		for k := start; k < end; k++ {
			if flat[k].kind != '+' {
				aCount++
			}
			if flat[k].kind != '-' {
				bCount++
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", aStart+1, aCount, bStart+1, bCount)
		for k := start; k < end; k++ {
			sb.WriteByte(flat[k].kind)
			sb.WriteString(flat[k].line)
			if !strings.HasSuffix(flat[k].line, "\n") {
				sb.WriteString("\n\\ No newline at end of file\n")
			}
		}
		i = end
	}
	return sb.String()
}

type diffOp struct {
	kind byte
	line string
}

func diffOps(a, b []string) []diffOp {
	// LCS table
	n, m := len(a), len(b)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	var out []diffOp
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, diffOp{' ', a[i]})
			i++
			j++
		} else if lcs[i+1][j] >= lcs[i][j+1] {
			out = append(out, diffOp{'-', a[i]})
			i++
		} else {
			out = append(out, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffOp{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, diffOp{'+', b[j]})
	}
	return out
}

func splitLinesKeep(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func pyListRepr(items []string) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, pyStrRepr(it))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func pyStrRepr(s string) string {
	quote := byte('\'')
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var sb strings.Builder
	sb.WriteByte(quote)
	for _, r := range s {
		switch r {
		case '\\':
			sb.WriteString(`\\`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		default:
			if r == rune(quote) {
				sb.WriteByte('\\')
			}
			sb.WriteRune(r)
		}
	}
	sb.WriteByte(quote)
	return sb.String()
}
