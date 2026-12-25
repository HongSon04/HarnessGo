package exp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFilesSymbolsValidationUpsertSyncAndMarkdown(t *testing.T) {
	s := NewStore(t.TempDir())

	// Slash normalization, ./ trimming, and dedup.
	added, err := s.Add(ExperienceRecord{
		ID:         "anchor-norm",
		Domain:     "backend",
		Project:    "harness2",
		Cue:        "Store lock ordering for atomic writes",
		Lesson:     "Acquire s.mu before cacheMu and hold .store.lock for writes.",
		Evidence:   "Race detector clean across 200 concurrent writers.",
		Confidence: "high",
		Files:      []string{`internal\exp\store.go`, "./internal/exp/store.go", "internal/exp/cache.go"},
		Symbols:    []string{"AddWithOptions", "AddWithOptions", "acquireFileLock"},
	})
	if err != nil {
		t.Fatalf("Add valid anchors: %v", err)
	}
	wantFiles := []string{"internal/exp/store.go", "internal/exp/cache.go"}
	if !slices.Equal(added.Files, wantFiles) {
		t.Fatalf("Files = %v, want %v", added.Files, wantFiles)
	}
	wantSyms := []string{"AddWithOptions", "acquireFileLock"}
	if !slices.Equal(added.Symbols, wantSyms) {
		t.Fatalf("Symbols = %v, want %v", added.Symbols, wantSyms)
	}

	// cloneRecord isolation: mutating returned slices must not mutate store cache.
	added.Files[0] = "mutated.go"
	added.Symbols[0] = "MutatedSym"
	got, ok, err := s.Get("backend", "anchor-norm")
	if err != nil || !ok {
		t.Fatalf("Get anchor-norm: ok=%v err=%v", ok, err)
	}
	if !slices.Equal(got.Files, wantFiles) || !slices.Equal(got.Symbols, wantSyms) {
		t.Fatalf("cache mutated via returned record: files=%v syms=%v", got.Files, got.Symbols)
	}

	// Reject unsafe file paths and secrets.
	fakeStripe := "sk_live_" + "0123456789" + "abcdefghijklmno"
	fakeGitHub := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz"
	badFileCases := []struct {
		name string
		file string
	}{
		{"null-byte", "internal/exp/sto\x00re.go"},
		{"newline", "internal/exp/store.go\nevil"},
		{"parent-traversal", "../secret.go"},
		{"nested-traversal", "internal/../../etc/passwd"},
		{"unix-abs", "/etc/passwd"},
		{"win-drive-backslash", `C:\Windows\win.ini`},
		{"win-drive-slash", "C:/Users/dev/secret.go"},
		{"unc-path", `\\server\share\file.go`},
		{"home-tilde", "~/secrets.json"},
		{"url", "https://example.com/app.go"},
		{"too-long", strings.Repeat("a", maxFileRunes+1) + ".go"},
		{"secret-in-file", "config/" + fakeStripe + ".json"},
	}
	for _, tc := range badFileCases {
		_, err := s.Add(ExperienceRecord{
			Domain:   "backend",
			Cue:      "Bad file case " + tc.name,
			Lesson:   "Lesson",
			Evidence: "Evidence",
			Files:    []string{tc.file},
		})
		if err == nil {
			t.Errorf("expected error for bad file %s (%q), got nil", tc.name, tc.file)
		}
	}

	// Reject > 30 files.
	manyFiles := make([]string, maxFilesCount+1)
	for i := range manyFiles {
		manyFiles[i] = fmt.Sprintf("pkg/file_%02d.go", i)
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:   "backend",
		Cue:      "Too many files",
		Lesson:   "Lesson",
		Evidence: "Evidence",
		Files:    manyFiles,
	}); err == nil {
		t.Error("expected error when Files exceeds maxFilesCount")
	}

	// Reject unsafe symbols and secrets.
	badSymCases := []struct {
		name string
		sym  string
	}{
		{"null-byte", "Bad\x00Sym"},
		{"newline", "Bad\nSym"},
		{"too-long", strings.Repeat("S", maxSymbolRunes+1)},
		{"secret-in-symbol", fakeGitHub},
	}
	for _, tc := range badSymCases {
		_, err := s.Add(ExperienceRecord{
			Domain:   "backend",
			Cue:      "Bad sym case " + tc.name,
			Lesson:   "Lesson",
			Evidence: "Evidence",
			Symbols:  []string{tc.sym},
		})
		if err == nil {
			t.Errorf("expected error for bad symbol %s, got nil", tc.name)
		}
	}

	// Reject > 30 symbols.
	manySyms := make([]string, maxSymbolsCount+1)
	for i := range manySyms {
		manySyms[i] = fmt.Sprintf("Symbol_%02d", i)
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:   "backend",
		Cue:      "Too many symbols",
		Lesson:   "Lesson",
		Evidence: "Evidence",
		Symbols:  manySyms,
	}); err == nil {
		t.Error("expected error when Symbols exceeds maxSymbolsCount")
	}

	// Upsert preserves existing anchors when omitted AND unions new anchors when provided.
	up1, err := s.Add(ExperienceRecord{
		ID:       "anchor-norm",
		Domain:   "backend",
		Cue:      "Store lock ordering for atomic writes",
		Lesson:   "Acquire s.mu before cacheMu and hold .store.lock for writes (updated).",
		Evidence: "Race detector clean across 200 concurrent writers.",
	})
	if err != nil {
		t.Fatalf("upsert preserve: %v", err)
	}
	if !slices.Equal(up1.Files, wantFiles) || !slices.Equal(up1.Symbols, wantSyms) {
		t.Fatalf("upsert failed to preserve anchors: files=%v syms=%v", up1.Files, up1.Symbols)
	}

	up2, err := s.Add(ExperienceRecord{
		ID:       "anchor-norm",
		Domain:   "backend",
		Cue:      "Store lock ordering for atomic writes",
		Lesson:   "Acquire s.mu before cacheMu and hold .store.lock for writes (v3).",
		Evidence: "Race detector clean across 300 concurrent writers.",
		Files:    []string{"internal/exp/sync.go", "internal/exp/store.go"},
		Symbols:  []string{"SyncStores", "AddWithOptions"},
	})
	if err != nil {
		t.Fatalf("upsert union: %v", err)
	}
	wantUnionFiles := []string{"internal/exp/store.go", "internal/exp/cache.go", "internal/exp/sync.go"}
	wantUnionSyms := []string{"AddWithOptions", "acquireFileLock", "SyncStores"}
	if !slices.Equal(up2.Files, wantUnionFiles) || !slices.Equal(up2.Symbols, wantUnionSyms) {
		t.Fatalf("upsert failed to union anchors: files=%v syms=%v", up2.Files, up2.Symbols)
	}

	// EXPERIENCE.md rendering includes single-line files and symbols bullets.
	mdBytes, err := os.ReadFile(filepath.Join(s.Root, "backend", experienceFileName))
	if err != nil {
		t.Fatalf("read EXPERIENCE.md: %v", err)
	}
	md := string(mdBytes)
	if !strings.Contains(md, "- **files**: internal/exp/store.go, internal/exp/cache.go, internal/exp/sync.go\n") {
		t.Fatalf("EXPERIENCE.md missing files line:\n%s", md)
	}
	if !strings.Contains(md, "- **symbols**: AddWithOptions, acquireFileLock, SyncStores\n") {
		t.Fatalf("EXPERIENCE.md missing symbols line:\n%s", md)
	}

	// CompactSearchResult carries Files/Symbols and omits them when empty.
	compact := ToCompact([]SearchResult{{Record: up2, Score: 9.5}})
	if !slices.Equal(compact[0].Files, wantUnionFiles) || !slices.Equal(compact[0].Symbols, wantUnionSyms) {
		t.Fatalf("ToCompact dropped files/symbols: %+v", compact[0])
	}
	emptyCompactJSON, err := json.Marshal(ToCompact([]SearchResult{{
		Record: ExperienceRecord{ID: "no-anchors", Domain: "d", Cue: "c", Lesson: "l", Confidence: "medium"},
		Score:  1.0,
	}})[0])
	if err != nil {
		t.Fatalf("marshal empty compact: %v", err)
	}
	if strings.Contains(string(emptyCompactJSON), `"files"`) || strings.Contains(string(emptyCompactJSON), `"symbols"`) {
		t.Fatalf("expected omitempty on empty files/symbols in compact JSON: %s", string(emptyCompactJSON))
	}

	// MergeDomain unions Files/Symbols.
	if _, err := s.Add(ExperienceRecord{
		ID:       "anchor-norm",
		Domain:   "legacy-backend",
		Cue:      "Store lock ordering for atomic writes",
		Lesson:   "Short lesson",
		Evidence: "Ev",
		Files:    []string{"internal/exp/anchors.go"},
		Symbols:  []string{"RecallForFiles"},
	}); err != nil {
		t.Fatalf("Add legacy-backend: %v", err)
	}
	mRep, err := s.MergeDomain("legacy-backend", "backend")
	if err != nil || mRep.Merged != 1 {
		t.Fatalf("MergeDomain: rep=%+v err=%v", mRep, err)
	}
	mergedRec, ok, err := s.Get("backend", "anchor-norm")
	if err != nil || !ok {
		t.Fatalf("Get merged: ok=%v err=%v", ok, err)
	}
	if !slices.Contains(mergedRec.Files, "internal/exp/anchors.go") || !slices.Contains(mergedRec.Symbols, "RecallForFiles") {
		t.Fatalf("MergeDomain did not union files/symbols: files=%v syms=%v", mergedRec.Files, mergedRec.Symbols)
	}

	// SyncStores unions Files/Symbols bidirectionally and is idempotent on 2nd run.
	remote := NewStore(t.TempDir())
	if _, err := remote.Add(ExperienceRecord{
		ID:       "anchor-norm",
		Domain:   "backend",
		Cue:      "Store lock ordering for atomic writes",
		Lesson:   "Remote lesson",
		Evidence: "Remote ev",
		Files:    []string{"internal/exp/autolink.go"},
		Symbols:  []string{"AutoLink"},
	}); err != nil {
		t.Fatalf("remote Add: %v", err)
	}
	syncRep1, err := SyncStores(s, remote, SyncOptions{Direction: "both"})
	if err != nil {
		t.Fatalf("SyncStores 1: %v", err)
	}
	if syncRep1.PulledUpdated == 0 || syncRep1.PushedUpdated == 0 {
		t.Fatalf("expected bidirectional union update, got %+v", syncRep1)
	}
	locAfter, _, _ := s.Get("backend", "anchor-norm")
	remAfter, _, _ := remote.Get("backend", "anchor-norm")
	if !slices.Contains(locAfter.Files, "internal/exp/autolink.go") || !slices.Contains(locAfter.Files, "internal/exp/store.go") {
		t.Fatalf("local missing unioned files after sync: %v", locAfter.Files)
	}
	if !slices.Contains(remAfter.Symbols, "AutoLink") || !slices.Contains(remAfter.Symbols, "AddWithOptions") {
		t.Fatalf("remote missing unioned symbols after sync: %v", remAfter.Symbols)
	}
	if !slices.Equal(locAfter.Files, remAfter.Files) || !slices.Equal(locAfter.Symbols, remAfter.Symbols) {
		t.Fatalf("sync did not converge files/symbols: local=(%v,%v) remote=(%v,%v)",
			locAfter.Files, locAfter.Symbols, remAfter.Files, remAfter.Symbols)
	}
	syncRep2, err := SyncStores(s, remote, SyncOptions{Direction: "both"})
	if err != nil {
		t.Fatalf("SyncStores 2: %v", err)
	}
	if syncRep2.PulledUpdated != 0 || syncRep2.PushedUpdated != 0 {
		t.Fatalf("2nd sync not idempotent: %+v", syncRep2)
	}
}

func TestDistillGitCommitPopulatesFilesAndHunkSymbols(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}

	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.email", "dev@example.com")
	runGit("config", "user.name", "Dev")

	goPath := filepath.Join(repo, "internal", "worker", "runner.go")
	pyPath := filepath.Join(repo, "scripts", "ingest.py")
	rsPath := filepath.Join(repo, "crates", "core", "src", "cache.rs")
	for _, p := range []string{goPath, pyPath, rsPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}

	goV1 := `package worker

type Runner struct {
	limit int
}

func (r *Runner) ExecuteBatch(items []string) error {
	// padding line 1
	// padding line 2
	// padding line 3
	// padding line 4
	if len(items) == 0 {
		return nil
	}
	return nil
}
`
	pyV1 := `class DataLoader:
    pass

def parse_payload(raw):
    # line 1
    # line 2
    # line 3
    # line 4
    return raw.strip()
`
	rsV1 := `pub struct RingCache {
    cap: usize,
}

impl RingCache {
    // line 1
    // line 2
    // line 3
    // line 4
    pub fn capacity(&self) -> usize {
        self.cap
    }
}

pub fn evict_oldest(cap: usize) -> usize {
    // line 1
    // line 2
    // line 3
    // line 4
    cap
}
`
	if err := os.WriteFile(goPath, []byte(goV1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pyPath, []byte(pyV1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rsPath, []byte(rsV1), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat: initial worker and cache")

	// Modify inside the body of each declaration so git emits @@ ... @@ hunk headers!
	goV2 := strings.Replace(goV1, "if len(items) == 0 {", "if len(items) == 0 || r.limit <= 0 {", 1)
	pyV2 := strings.Replace(pyV1, "return raw.strip()", "return raw.strip() if raw else ''", 1)
	rsV2 := strings.Replace(rsV1, "self.cap", "self.cap.max(1)", 1)
	rsV2 = strings.Replace(rsV2, "    cap\n", "    cap.saturating_sub(1)\n", 1)

	if err := os.WriteFile(goPath, []byte(goV2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pyPath, []byte(pyV2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rsPath, []byte(rsV2), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "fix(worker): guard empty batch and cache underflow")

	draft, err := DistillGitCommit(GitDistillOptions{RepoDir: repo, Rev: "HEAD"})
	if err != nil {
		t.Fatalf("DistillGitCommit: %v", err)
	}

	for _, wantFile := range []string{"internal/worker/runner.go", "scripts/ingest.py", "crates/core/src/cache.rs"} {
		if !slices.Contains(draft.Record.Files, wantFile) {
			t.Errorf("Record.Files missing %q; got %v", wantFile, draft.Record.Files)
		}
	}
	for _, wantSym := range []string{"ExecuteBatch", "parse_payload", "RingCache", "evict_oldest"} {
		if !slices.Contains(draft.Record.Symbols, wantSym) {
			t.Errorf("Record.Symbols missing %q; got %v", wantSym, draft.Record.Symbols)
		}
	}

	// Must also pass Store.Add directly.
	st := NewStore(t.TempDir())
	saved, err := st.Add(draft.Record)
	if err != nil {
		t.Fatalf("Store.Add(draft.Record): %v", err)
	}
	if len(saved.Files) != 3 || len(saved.Symbols) < 3 {
		t.Fatalf("saved anchors incomplete: files=%v syms=%v", saved.Files, saved.Symbols)
	}
}

func TestExtractCodeAnchors(t *testing.T) {
	fakeKey := "sk_live_" + "9876543210" + "abcdefghijklmnop"
	cue := "Fix `pkg.ValidateToken` and `OnceLock::get_or_init` race in cmd/harness2/mcp_http.go:42"
	lesson := "Avoid reading C:\\Windows\\system32\\config.json, /etc/nginx/site.conf, ../secret.yaml, or https://example.com/src/app.ts. " +
		"Update internal\\exp\\store.go, src/app.ts, .github/workflows/test.yml, and a.h. " +
		"In PowerShell and GitHub Actions with Next.js, call `AddWithOptions`, speaker_confidence, data.handle(), and mu.Lock."
	edits := "Edited internal/exp/store.go and crates/core/src/state.rs (ignored secret " + fakeKey + ")"
	evidence := "Verified ScanSession and `Store` in TimeBadge.tsx without regressions."

	files, symbols := ExtractCodeAnchors(cue, lesson, edits, evidence)

	for _, want := range []string{
		"internal/exp/store.go",
		"crates/core/src/state.rs",
		"cmd/harness2/mcp_http.go",
		"src/app.ts",
		".github/workflows/test.yml",
		"a.h",
		"TimeBadge.tsx",
	} {
		if !slices.Contains(files, want) {
			t.Errorf("expected file %q in %v", want, files)
		}
	}
	for _, forbid := range []string{
		"config.json",
		"C:/Windows/system32/config.json",
		"/etc/nginx/site.conf",
		"site.conf",
		"../secret.yaml",
		"secret.yaml",
		"Next.js",
	} {
		if slices.Contains(files, forbid) {
			t.Errorf("forbidden file %q leaked into %v", forbid, files)
		}
	}

	for _, want := range []string{
		"pkg.ValidateToken",
		"OnceLock::get_or_init",
		"AddWithOptions",
		"speaker_confidence",
		"data.handle",
		"mu.Lock",
		"ScanSession",
		"Store",
	} {
		if !slices.Contains(symbols, want) {
			t.Errorf("expected symbol %q in %v", want, symbols)
		}
	}
	for _, forbid := range []string{
		"mcp_http",
		"store.go",
		"PowerShell",
		"GitHub",
		fakeKey,
		"the",
		"and",
	} {
		if slices.Contains(symbols, forbid) {
			t.Errorf("forbidden symbol %q leaked into %v", forbid, symbols)
		}
	}

	// Deterministic across repeated invocations.
	files2, symbols2 := ExtractCodeAnchors(cue, lesson, edits, evidence)
	if !slices.Equal(files, files2) || !slices.Equal(symbols, symbols2) {
		t.Fatalf("ExtractCodeAnchors not deterministic: (%v,%v) vs (%v,%v)", files, symbols, files2, symbols2)
	}
}

func TestRecallForFilesRankingLegacySpreadAndBudget(t *testing.T) {
	s := NewStore(t.TempDir())

	records := []ExperienceRecord{
		{
			ID:         "exact-hit",
			Domain:     "exp",
			Project:    "harness2",
			Cue:        "Exact path match on store.go",
			Lesson:     "Always acquire s.mu before cacheMu when mutating store.go.",
			Evidence:   "Verified under -race.",
			Confidence: "medium",
			Files:      []string{"internal/exp/store.go"},
			Links:      []string{"ops/linked-guardrail"},
		},
		{
			ID:         "base-hit",
			Domain:     "exp",
			Project:    "harness2",
			Cue:        "Basename match on another store.go",
			Lesson:     "Close file handles cleanly in pkg/legacy/store.go.",
			Evidence:   "Unit tests.",
			Confidence: "medium",
			Files:      []string{"pkg/legacy/store.go"},
		},
		{
			ID:         "sym-hit",
			Domain:     "exp",
			Project:    "harness2",
			Cue:        "Symbol match on AddWithOptions",
			Lesson:     "Keep AddWithOptions idempotent for upsert.",
			Evidence:   "Unit tests.",
			Confidence: "medium",
			Symbols:    []string{"AddWithOptions"},
		},
		{
			ID:         "dir-hit",
			Domain:     "exp",
			Project:    "harness2",
			Cue:        "Sibling file in internal/exp",
			Lesson:     "Invalidate corpusIdx on cache write in internal/exp/cache.go.",
			Evidence:   "Benchmarks.",
			Confidence: "medium",
			Files:      []string{"internal/exp/cache.go"},
		},
		{
			ID:         "legacy-hit",
			Domain:     "exp",
			Project:    "harness2",
			Cue:        "Un-upgraded legacy note",
			Lesson:     "Check BOM stripping before unmarshaling JSON.",
			Evidence:   "Legacy bug report.",
			Confidence: "medium",
			Edits:      "Patched internal/exp/store.go JSON decoder",
		},
		{
			ID:         "linked-guardrail",
			Domain:     "ops",
			Project:    "harness2",
			Cue:        "Cross-process lock guardrail",
			Lesson:     "Never bypass .store.lock during concurrent store mutations.",
			Evidence:   "Multi-process stress test.",
			Confidence: "high",
		},
		{
			ID:         "superseded-hit",
			Domain:     "exp",
			Project:    "harness2",
			Cue:        "Old store.go pattern",
			Lesson:     "Obsolete sync approach.",
			Evidence:   "Replaced.",
			Confidence: "medium",
			Status:     statusSuperseded,
			Files:      []string{"internal/exp/store.go"},
		},
		{
			ID:         "other-project",
			Domain:     "exp",
			Project:    "other-app",
			Cue:        "Other project store.go",
			Lesson:     "Unrelated project note.",
			Evidence:   "Other repo.",
			Confidence: "high",
			Files:      []string{"internal/exp/store.go"},
		},
	}

	for _, rec := range records {
		if _, err := s.AddWithOptions(rec, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
			t.Fatalf("seed %s: %v", rec.ID, err)
		}
	}

	// Test strict ranking: exact path > legacy exact > basename > symbol > dir (with spread disabled first).
	noSpread, err := s.RecallForFiles(FileRecallOptions{
		Files:      []string{`internal\exp\store.go`},
		Symbols:    []string{"AddWithOptions"},
		Project:    "harness2",
		SpreadHops: -1,
	})
	if err != nil {
		t.Fatalf("RecallForFiles noSpread: %v", err)
	}
	gotIDs := make([]string, len(noSpread))
	for i, r := range noSpread {
		gotIDs[i] = r.Record.ID
	}
	wantOrder := []string{"exact-hit", "legacy-hit", "base-hit", "sym-hit", "dir-hit"}
	if !slices.Equal(gotIDs, wantOrder) {
		t.Fatalf("ranking order = %v (scores: %+v), want %v", gotIDs, noSpread, wantOrder)
	}

	// With default SpreadHops (0 -> 1 hop), linked-guardrail must appear!
	withSpread, err := s.RecallForFiles(FileRecallOptions{
		Files:   []string{"internal/exp/store.go"},
		Symbols: []string{"AddWithOptions"},
		Project: "harness2",
	})
	if err != nil {
		t.Fatalf("RecallForFiles withSpread: %v", err)
	}
	foundGuardrail := false
	for _, r := range withSpread {
		if r.Record.ID == "linked-guardrail" {
			foundGuardrail = true
		}
		if r.Record.ID == "superseded-hit" || r.Record.ID == "other-project" {
			t.Errorf("unexpected filtered record in results: %s", r.Record.ID)
		}
	}
	if !foundGuardrail {
		t.Fatalf("expected 1-hop linked-guardrail in spread results, got %+v", withSpread)
	}

	// IncludeSuperseded surfaces superseded-hit with penalized score below exact-hit.
	incSup, err := s.RecallForFiles(FileRecallOptions{
		Files:             []string{"internal/exp/store.go"},
		Project:           "harness2",
		IncludeSuperseded: true,
		SpreadHops:        -1,
	})
	if err != nil {
		t.Fatalf("RecallForFiles IncludeSuperseded: %v", err)
	}
	var exactScore, supScore float64
	for _, r := range incSup {
		if r.Record.ID == "exact-hit" {
			exactScore = r.Score
		}
		if r.Record.ID == "superseded-hit" {
			supScore = r.Score
		}
	}
	if supScore <= 0 || supScore >= exactScore {
		t.Fatalf("expected penalized superseded score (0 < %.4f < %.4f)", supScore, exactScore)
	}

	// BudgetChars strictly packs serialized JSON within budget.
	const budget = 750
	budgeted, err := s.RecallForFiles(FileRecallOptions{
		Files:       []string{"internal/exp/store.go"},
		Symbols:     []string{"AddWithOptions"},
		Project:     "harness2",
		BudgetChars: budget,
	})
	if err != nil {
		t.Fatalf("RecallForFiles BudgetChars: %v", err)
	}
	if len(budgeted) == 0 {
		t.Fatal("expected >= 1 result within budget")
	}
	rawJSON, err := json.Marshal(budgeted)
	if err != nil {
		t.Fatalf("marshal budgeted: %v", err)
	}
	if len(rawJSON) > budget {
		t.Fatalf("budget exceeded: len(json)=%d > %d", len(rawJSON), budget)
	}
}

func TestDetectDrift(t *testing.T) {
	repo := t.TempDir()
	outside := t.TempDir()

	// Create existing source file inside repo.
	liveFile := filepath.Join(repo, "internal", "auth", "token.go")
	if err := os.MkdirAll(filepath.Dir(liveFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(liveFile, []byte("package auth\n\ntype Verifier struct{}\nfunc (v *Verifier) VerifyToken() error { return nil }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create an outside file that MUST NEVER be read even via symlink or traversal.
	secretOutside := filepath.Join(outside, "escape.go")
	if err := os.WriteFile(secretOutside, []byte("package outside\nfunc EscapeFunc() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Optionally create a symlink inside repo pointing outside (skip silently if OS denies symlink privilege).
	symlinkPath := filepath.Join(repo, "internal", "auth", "escaped_link.go")
	symlinkCreated := os.Symlink(secretOutside, symlinkPath) == nil

	s := NewStore(t.TempDir())
	seed := []ExperienceRecord{
		{
			ID:       "healthy",
			Domain:   "auth",
			Project:  "svc",
			Cue:      "VerifyToken checks exp claim",
			Lesson:   "Require exp claim in Verifier.VerifyToken.",
			Evidence: "Test suite.",
			Files:    []string{"internal/auth/token.go"},
			Symbols:  []string{"Verifier.VerifyToken"},
		},
		{
			ID:       "deleted-file",
			Domain:   "auth",
			Project:  "svc",
			Cue:      "Old session cleanup",
			Lesson:   "Cleanup old sessions in internal/auth/removed.go.",
			Evidence: "Legacy incident.",
			Files:    []string{"internal/auth/removed.go"},
			Symbols:  []string{"CleanupSessions"},
		},
		{
			ID:       "missing-sym",
			Domain:   "auth",
			Project:  "svc",
			Cue:      "Removed function anchor",
			Lesson:   "Watch out for LegacyDecodeJWT in internal/auth/token.go.",
			Evidence: "Old review.",
			Files:    []string{"internal/auth/token.go"},
			Symbols:  []string{"LegacyDecodeJWT"},
		},
		{
			ID:       "other-proj",
			Domain:   "auth",
			Project:  "other",
			Cue:      "Other project deleted file",
			Lesson:   "Other project note.",
			Evidence: "Other.",
			Files:    []string{"internal/other/gone.go"},
		},
	}
	if symlinkCreated {
		seed = append(seed, ExperienceRecord{
			ID:       "symlink-escape",
			Domain:   "auth",
			Project:  "svc",
			Cue:      "Symlink pointing outside repo root",
			Lesson:   "Should be safely skipped without escaping repoRoot.",
			Evidence: "Security test.",
			Files:    []string{"internal/auth/escaped_link.go"},
			Symbols:  []string{"MissingOutsideSymbol"},
		})
	}
	for _, rec := range seed {
		if _, err := s.AddWithOptions(rec, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
			t.Fatalf("seed %s: %v", rec.ID, err)
		}
	}

	// Inject a raw legacy record with a "../" path escape directly into records.json to test DetectDrift defense-in-depth.
	recPath := filepath.Join(s.Root, "auth", recordsFileName)
	rawRecs, err := readRecordsFile(recPath)
	if err != nil {
		t.Fatalf("readRecordsFile: %v", err)
	}
	rawRecs = append(rawRecs, ExperienceRecord{
		ID:         "raw-escape",
		Domain:     "auth",
		Project:    "svc",
		Cue:        "Legacy raw traversal record",
		Lesson:     "Must be skipped by DetectDrift.",
		Evidence:   "Security test.",
		Confidence: "medium",
		Files:      []string{"../../outside/escape.go"},
		Symbols:    []string{"NonExistentSym"},
		CreatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
	})
	payload, _ := json.MarshalIndent(rawRecs, "", "  ")
	if err := os.WriteFile(recPath, payload, 0o644); err != nil {
		t.Fatalf("write raw traversal record: %v", err)
	}
	s.clearCache()

	rep, err := s.DetectDrift(repo, DriftOptions{Project: "svc"})
	if err != nil {
		t.Fatalf("DetectDrift: %v", err)
	}
	if rep.DriftedCount != 2 || len(rep.Items) != 2 {
		t.Fatalf("expected exactly 2 drift items (missing_file + missing_symbol), got %+v (symlinkCreated=%v goos=%s)", rep, symlinkCreated, runtime.GOOS)
	}

	byID := make(map[string]DriftItem, len(rep.Items))
	for _, it := range rep.Items {
		byID[it.ID] = it
	}
	if mf, ok := byID["deleted-file"]; !ok || mf.Kind != "missing_file" || mf.Target != "internal/auth/removed.go" {
		t.Fatalf("unexpected missing_file item: %+v", byID)
	}
	if ms, ok := byID["missing-sym"]; !ok || ms.Kind != "missing_symbol" || !strings.Contains(ms.Target, "LegacyDecodeJWT") {
		t.Fatalf("unexpected missing_symbol item: %+v", byID)
	}
	if _, leaked := byID["healthy"]; leaked {
		t.Fatalf("healthy record falsely reported as drifted: %+v", byID["healthy"])
	}
	if _, leaked := byID["raw-escape"]; leaked {
		t.Fatalf("raw traversal record should have been skipped: %+v", byID["raw-escape"])
	}
	if _, leaked := byID["symlink-escape"]; leaked {
		t.Fatalf("symlink escape record should have been skipped: %+v", byID["symlink-escape"])
	}
}

func TestAutoLinkDryRunApplyIdempotentCapAndNoFalseLinks(t *testing.T) {
	s := NewStore(t.TempDir())

	// Two strongly related cross-domain records sharing tokens, tags, and code anchors.
	r1, err := s.AddWithOptions(ExperienceRecord{
		ID:       "pool-exhaust",
		Domain:   "database",
		Project:  "billing",
		Cue:      "PostgreSQL connection pool exhaustion during checkout burst",
		Lesson:   "Cap MaxOpenConns and idle lifetime in internal/db/pool.go to prevent connection starvation.",
		Evidence: "Load replay confirmed.",
		Tags:     []string{"postgres", "pool", "checkout"},
		Files:    []string{"internal/db/pool.go"},
		Symbols:  []string{"MaxOpenConns"},
	}, AddRecordOptions{SkipSimilarCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.AddWithOptions(ExperienceRecord{
		ID:       "pool-metrics",
		Domain:   "ops",
		Project:  "billing",
		Cue:      "PostgreSQL connection pool saturation alerts during checkout traffic",
		Lesson:   "Alert when pool wait count spikes in internal/db/pool.go near MaxOpenConns ceiling.",
		Evidence: "SLO dashboard verified.",
		Tags:     []string{"postgres", "pool", "alerts"},
		Files:    []string{"internal/db/pool.go"},
		Symbols:  []string{"MaxOpenConns"},
	}, AddRecordOptions{SkipSimilarCheck: true})
	if err != nil {
		t.Fatal(err)
	}

	// Completely unrelated record in the SAME project and SAME domain as r1 -> MUST NEVER LINK!
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:       "unrelated-same-proj",
		Domain:   "database",
		Project:  "billing",
		Cue:      "CSV unicode diacritic export formatting on Excel",
		Lesson:   "Normalize UTF-8 output encoding when exporting monthly tax invoices.",
		Evidence: "Manual Excel verification.",
		Tags:     []string{"csv", "excel", "unicode"},
		Files:    []string{"internal/export/csv.go"},
		Symbols:  []string{"FormatInvoiceCSV"},
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatal(err)
	}

	// Superseded record closely matching r1 -> MUST NEVER LINK!
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:       "superseded-pool",
		Domain:   "database",
		Project:  "billing",
		Cue:      "Old PostgreSQL connection pool exhaustion note",
		Lesson:   "Obsolete MaxOpenConns note in internal/db/pool.go.",
		Evidence: "Old note.",
		Status:   statusSuperseded,
		Tags:     []string{"postgres", "pool"},
		Files:    []string{"internal/db/pool.go"},
		Symbols:  []string{"MaxOpenConns"},
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatal(err)
	}

	// DryRun must make zero disk writes and propose bidirectional links ONLY between r1 and r2.
	dbRecPath := filepath.Join(s.Root, "database", recordsFileName)
	beforeBytes, err := os.ReadFile(dbRecPath)
	if err != nil {
		t.Fatal(err)
	}
	dryRep, err := s.AutoLink(AutoLinkOptions{DryRun: true})
	if err != nil {
		t.Fatalf("AutoLink dry-run: %v", err)
	}
	if !dryRep.DryRun || dryRep.EdgesAdded != 2 || dryRep.RecordsUpdated != 2 {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	afterDryBytes, _ := os.ReadFile(dbRecPath)
	if !bytes.Equal(beforeBytes, afterDryBytes) {
		t.Fatal("AutoLink DryRun modified records.json on disk")
	}

	// SameDomainOnly skips the cross-domain database <-> ops edge.
	sameDomDry, err := s.AutoLink(AutoLinkOptions{DryRun: true, SameDomainOnly: true})
	if err != nil {
		t.Fatalf("AutoLink SameDomainOnly: %v", err)
	}
	if sameDomDry.EdgesAdded != 0 {
		t.Fatalf("expected 0 edges with SameDomainOnly (and no false link with unrelated record), got %+v", sameDomDry)
	}

	// Apply AutoLink.
	applyRep, err := s.AutoLink(AutoLinkOptions{DryRun: false})
	if err != nil {
		t.Fatalf("AutoLink apply: %v", err)
	}
	if applyRep.EdgesAdded != 2 || applyRep.RecordsUpdated != 2 {
		t.Fatalf("unexpected apply report: %+v", applyRep)
	}

	got1, ok1, _ := s.Get("database", "pool-exhaust")
	got2, ok2, _ := s.Get("ops", "pool-metrics")
	gotUnrel, _, _ := s.Get("database", "unrelated-same-proj")
	if !ok1 || !ok2 {
		t.Fatalf("records missing after AutoLink: ok1=%v ok2=%v", ok1, ok2)
	}
	if got1.CreatedAt != r1.Record.CreatedAt || got2.CreatedAt != r2.Record.CreatedAt {
		t.Fatalf("AutoLink lost CreatedAt: got1=%q want=%q", got1.CreatedAt, r1.Record.CreatedAt)
	}
	if !slices.Contains(got1.Links, "ops/pool-metrics") || !slices.Contains(got2.Links, "database/pool-exhaust") {
		t.Fatalf("expected bidirectional links: got1=%v got2=%v", got1.Links, got2.Links)
	}
	if len(gotUnrel.Links) != 0 {
		t.Fatalf("unrelated same-project record received false links: %v", gotUnrel.Links)
	}

	// 2nd run must be strictly idempotent (EdgesAdded == 0).
	secondRep, err := s.AutoLink(AutoLinkOptions{DryRun: false})
	if err != nil {
		t.Fatalf("AutoLink 2nd run: %v", err)
	}
	if secondRep.EdgesAdded != 0 || secondRep.RecordsUpdated != 0 {
		t.Fatalf("2nd AutoLink run not idempotent: %+v", secondRep)
	}

	// Verify maxLinksCount (20) cap AND idempotency when candidates exceed MaxLinksPerRecord.
	sCap := NewStore(t.TempDir())
	existingLinks := make([]string, maxLinksCount-1)
	for i := range existingLinks {
		existingLinks[i] = fmt.Sprintf("manual/ref-%02d", i)
	}
	if _, err := sCap.AddWithOptions(ExperienceRecord{
		ID:       "hub",
		Domain:   "net",
		Cue:      "TLS handshake certificate timeout retry policy",
		Lesson:   "Configure TLS handshake timeout and fullchain certificate bundle in net/tls.go.",
		Evidence: "Verified.",
		Tags:     []string{"tls", "cert", "timeout"},
		Files:    []string{"net/tls.go"},
		Links:    existingLinks,
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := sCap.AddWithOptions(ExperienceRecord{
			ID:       fmt.Sprintf("peer-%d", i),
			Domain:   "net",
			Cue:      fmt.Sprintf("TLS handshake certificate timeout variant %d", i),
			Lesson:   "Configure TLS handshake timeout and fullchain certificate bundle in net/tls.go.",
			Evidence: "Verified.",
			Tags:     []string{"tls", "cert", "timeout"},
			Files:    []string{"net/tls.go"},
		}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
			t.Fatal(err)
		}
	}
	capRep1, err := sCap.AutoLink(AutoLinkOptions{MaxLinksPerRecord: 3})
	if err != nil {
		t.Fatalf("AutoLink cap run 1: %v", err)
	}
	if capRep1.EdgesAdded == 0 {
		t.Fatal("expected edges added in cap test")
	}
	hubAfter, _, _ := sCap.Get("net", "hub")
	if len(hubAfter.Links) != maxLinksCount {
		t.Fatalf("expected hub capped at %d links, got %d (%v)", maxLinksCount, len(hubAfter.Links), hubAfter.Links)
	}
	capRep2, err := sCap.AutoLink(AutoLinkOptions{MaxLinksPerRecord: 3})
	if err != nil {
		t.Fatalf("AutoLink cap run 2: %v", err)
	}
	if capRep2.EdgesAdded != 0 || capRep2.RecordsUpdated != 0 {
		t.Fatalf("AutoLink not idempotent when peers > MaxLinksPerRecord: %+v", capRep2)
	}
}

func TestUpgradeLegacyV010StoreDryRunApplyAndIdempotency(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	// Construct a synthetic legacy v0.1.0 store:
	// - No valid_from, status, links, files, symbols
	// - UTF-8 BOM on records.json, EXPERIENCE.md, and INDEX.md
	domDir := filepath.Join(root, "backend")
	if err := os.MkdirAll(domDir, 0o755); err != nil {
		t.Fatal(err)
	}

	legacyJSON := `[
  {
    "id": "leg-retry-1",
    "domain": "backend",
    "project": "gateway",
    "cue": "HTTP webhook retry storm in cmd/gateway/dispatcher.go",
    "lesson": "Restrict DispatchWebhook retries to 5xx errors and honor Retry-After headers.",
    "evidence": "Eliminated duplicate deliveries on 400 responses.",
    "confidence": "high",
    "tags": ["webhook", "retry", "http"],
    "edits": "Updated cmd/gateway/dispatcher.go",
    "created_at": "2025-01-10T08:00:00Z",
    "updated_at": "2025-01-10T09:00:00Z"
  },
  {
    "id": "leg-retry-2",
    "domain": "backend",
    "project": "gateway",
    "cue": "Webhook retry queue backpressure in cmd/gateway/dispatcher.go",
    "lesson": "Bound DispatchWebhook worker concurrency and dead-letter permanent HTTP 4xx payloads.",
    "evidence": "Queue depth stayed under 50 during upstream outage.",
    "confidence": "high",
    "tags": ["webhook", "retry", "queue"],
    "edits": "Tuned queue limits in cmd/gateway/dispatcher.go",
    "created_at": "2025-01-11T08:00:00Z",
    "updated_at": "2025-01-11T09:00:00Z"
  },
  {
    "id": "leg-unrelated",
    "domain": "backend",
    "project": "gateway",
    "cue": "Legacy plain prose note without code paths",
    "lesson": "Always double check release notes before publishing a tag.",
    "evidence": "Saved a manual rollback once.",
    "confidence": "medium",
    "tags": ["release"],
    "created_at": "2025-01-12T08:00:00Z",
    "updated_at": "2025-01-12T09:00:00Z"
  }
]
`
	recPath := filepath.Join(domDir, recordsFileName)
	expPath := filepath.Join(domDir, experienceFileName)
	idxPath := filepath.Join(root, indexFileName)

	rawRecWithBOM := append(append([]byte{}, utf8BOM...), []byte(legacyJSON)...)
	rawExpWithBOM := append(append([]byte{}, utf8BOM...), []byte("# Legacy Experience\n")...)
	rawIdxWithBOM := append(append([]byte{}, utf8BOM...), []byte("# Legacy Index\n")...)

	if err := os.WriteFile(recPath, rawRecWithBOM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(expPath, rawExpWithBOM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(idxPath, rawIdxWithBOM, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Dry-run must NOT mutate any file on disk (BOMs remain untouched!).
	dryRep, err := s.Upgrade(UpgradeOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Upgrade dry-run: %v", err)
	}
	if !dryRep.DryRun {
		t.Fatal("expected DryRun=true")
	}
	if dryRep.ScannedRecords != 3 {
		t.Fatalf("ScannedRecords = %d, want 3", dryRep.ScannedRecords)
	}
	if dryRep.BOMsStripped != 3 {
		t.Fatalf("BOMsStripped = %d, want 3", dryRep.BOMsStripped)
	}
	if dryRep.ValidFromBackfilled != 3 {
		t.Fatalf("ValidFromBackfilled = %d, want 3", dryRep.ValidFromBackfilled)
	}
	if dryRep.AnchorsBackfilled != 2 {
		t.Fatalf("AnchorsBackfilled = %d, want 2", dryRep.AnchorsBackfilled)
	}
	if dryRep.LinksAdded < 2 || dryRep.AutoLink == nil || dryRep.AutoLink.EdgesAdded < 2 {
		t.Fatalf("expected >= 2 proposed links in dry-run, got %+v", dryRep)
	}
	if dryRep.DomainsRewritten != 1 {
		t.Fatalf("DomainsRewritten = %d, want 1", dryRep.DomainsRewritten)
	}

	// Confirm zero disk mutation during dry-run.
	for _, pair := range []struct {
		path string
		want []byte
	}{
		{recPath, rawRecWithBOM},
		{expPath, rawExpWithBOM},
		{idxPath, rawIdxWithBOM},
	} {
		gotBytes, err := os.ReadFile(pair.path)
		if err != nil {
			t.Fatalf("read %s after dry-run: %v", pair.path, err)
		}
		if !bytes.Equal(gotBytes, pair.want) {
			t.Fatalf("Upgrade DryRun mutated %s", pair.path)
		}
	}

	// 2. Apply Upgrade (with IncludeConsolidate: true).
	applyRep, err := s.Upgrade(UpgradeOptions{
		DryRun:             false,
		IncludeConsolidate: true,
	})
	if err != nil {
		t.Fatalf("Upgrade apply: %v", err)
	}
	if applyRep.DryRun || applyRep.ScannedRecords != 3 || applyRep.ValidFromBackfilled != 3 ||
		applyRep.AnchorsBackfilled != 2 || applyRep.BOMsStripped != 3 || applyRep.LinksAdded < 2 ||
		applyRep.DomainsRewritten != 1 || applyRep.Consolidate == nil {
		t.Fatalf("unexpected apply UpgradeReport: %+v", applyRep)
	}

	// Confirm all BOMs stripped on disk.
	for _, p := range []string{recPath, expPath, idxPath} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if bytes.HasPrefix(data, utf8BOM) {
			t.Errorf("UTF-8 BOM still present in %s", p)
		}
	}

	// Confirm zero record loss, valid_from backfilled, anchors backfilled, links created.
	recs, err := s.ListDomain("backend")
	if err != nil {
		t.Fatalf("ListDomain: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("expected 3 records preserved (0 loss), got %d", len(recs))
	}
	byID := make(map[string]ExperienceRecord, len(recs))
	for _, r := range recs {
		byID[r.ID] = r
		if r.ValidFrom != r.CreatedAt {
			t.Errorf("record %s ValidFrom=%q != CreatedAt=%q", r.ID, r.ValidFrom, r.CreatedAt)
		}
	}
	r1 := byID["leg-retry-1"]
	r2 := byID["leg-retry-2"]
	if !slices.Contains(r1.Files, "cmd/gateway/dispatcher.go") || !slices.Contains(r1.Symbols, "DispatchWebhook") {
		t.Fatalf("leg-retry-1 missing backfilled anchors: files=%v syms=%v", r1.Files, r1.Symbols)
	}
	if !slices.Contains(r1.Links, "backend/leg-retry-2") || !slices.Contains(r2.Links, "backend/leg-retry-1") {
		t.Fatalf("expected bidirectional links between retry records: r1=%v r2=%v", r1.Links, r2.Links)
	}
	if len(byID["leg-unrelated"].Links) != 0 {
		t.Fatalf("unrelated record received false links: %v", byID["leg-unrelated"].Links)
	}

	expMD, _ := os.ReadFile(expPath)
	for _, marker := range []string{"- **valid_from**:", "- **files**:", "- **symbols**:", "- **links**:"} {
		if !strings.Contains(string(expMD), marker) {
			t.Errorf("upgraded EXPERIENCE.md missing %q:\n%s", marker, string(expMD))
		}
	}

	// 3. 2nd Upgrade run must be strictly idempotent.
	secondRep, err := s.Upgrade(UpgradeOptions{DryRun: false})
	if err != nil {
		t.Fatalf("Upgrade 2nd run: %v", err)
	}
	if secondRep.BOMsStripped != 0 || secondRep.ValidFromBackfilled != 0 ||
		secondRep.AnchorsBackfilled != 0 || secondRep.LinksAdded != 0 ||
		secondRep.DomainsRewritten != 0 {
		t.Fatalf("2nd Upgrade run not idempotent: %+v", secondRep)
	}
}
