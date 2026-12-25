package exp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestStemmerAndSynonyms(t *testing.T) {
	pairs := [][2]string{
		{"migrating", "migration"},
		{"migrated", "migrate"},
		{"locking", "locked"},
		{"locks", "lock"},
		{"caching", "cached"},
		{"caches", "cache"},
		{"retries", "retrying"},
		{"retried", "retry"},
		{"running", "run"},
		{"stopped", "stop"},
	}
	for _, p := range pairs {
		sa, sb := stemToken(p[0]), stemToken(p[1])
		if sa == "" || sa != sb {
			t.Errorf("stem mismatch for %q (%q) vs %q (%q)", p[0], sa, p[1], sb)
		}
	}

	protected := []string{
		"rss", "css", "pass", "class", "process", "status", "redis", "macos",
		"https", "windows", "bytes", "args", "opts", "tls", "dns", "cors",
		"grpc", "json", "yaml", "toml", "wasm", "mutex", "regex", "index",
		"unix", "linux", "posix", "postgres",
	}
	for _, w := range protected {
		if got := stemToken(w); got != w {
			t.Errorf("protected word %q was stemmed to %q", w, got)
		}
	}
	if got := stemToken("go"); got != "" {
		t.Errorf("short word should return empty stem, got %q", got)
	}
	if got := stemToken("文字化け"); got != "" {
		t.Errorf("CJK token should return empty stem, got %q", got)
	}

	syns := expandQuerySynonyms([]string{"oom", "tls"})
	seen := make(map[string]float64, len(syns))
	for _, s := range syns {
		if s.token == "oom" || s.token == "tls" {
			t.Errorf("expandQuerySynonyms included exact token %q", s.token)
		}
		seen[s.token] = s.weight
	}
	for _, want := range []string{"rss", "memory", "heap", "ssl", "certificate", "https"} {
		if w, ok := seen[want]; !ok || w != synonymTokenWeight {
			t.Errorf("missing or misweighted synonym %q: ok=%v w=%.2f", want, ok, w)
		}
	}
}

func TestBiTemporalSupersedeAsOfAndMarkdown(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	// Invalid status must fail validation.
	if _, err := s.Add(ExperienceRecord{
		Domain:   "policy",
		Cue:      "Bad status test",
		Lesson:   "Lesson",
		Evidence: "Evidence",
		Status:   "deleted",
	}); err == nil {
		t.Fatal("expected error for invalid status")
	}

	oldRec, err := s.Add(ExperienceRecord{
		ID:         "retry-v1",
		Domain:     "policy",
		Cue:        "API client retry timeout policy",
		Lesson:     "Always retry HTTP 500 up to five times synchronously",
		Evidence:   "Initial incident note",
		Confidence: "high",
	})
	if err != nil {
		t.Fatalf("Add oldRec: %v", err)
	}
	if oldRec.ValidFrom == "" {
		t.Fatal("expected ValidFrom populated on new record")
	}

	t1 := time.Now().UTC()
	time.Sleep(15 * time.Millisecond)

	// Cross-domain record that will also be superseded.
	crossRec, err := s.Add(ExperienceRecord{
		ID:       "legacy-backoff",
		Domain:   "ops",
		Cue:      "Legacy backoff tuning",
		Lesson:   "Use fixed 1s sleep backoff",
		Evidence: "Old runbook",
	})
	if err != nil {
		t.Fatalf("Add crossRec: %v", err)
	}
	time.Sleep(15 * time.Millisecond)

	newRes, err := s.AddWithOptions(ExperienceRecord{
		ID:         "retry-v2",
		Domain:     "policy",
		Cue:        "API client retry timeout configuration",
		Lesson:     "Never retry synchronously; use async jittered backoff",
		Evidence:   "Updated postmortem",
		Confidence: "high",
	}, AddRecordOptions{
		Supersedes: []string{"retry-v1", "ops/legacy-backoff"},
	})
	if err != nil {
		t.Fatalf("Add newRes: %v", err)
	}
	if newRes.Record.ValidFrom == "" {
		t.Fatal("expected ValidFrom on newRes")
	}

	// Verify both targeted records were marked superseded atomically.
	gotOld, ok, err := s.Get("policy", oldRec.ID)
	if err != nil || !ok {
		t.Fatalf("Get oldRec: ok=%v err=%v", ok, err)
	}
	if gotOld.Status != statusSuperseded || gotOld.ValidTo == "" || gotOld.SupersededBy != "policy/retry-v2" {
		t.Fatalf("oldRec not properly superseded: %+v", gotOld)
	}
	gotCross, ok, err := s.Get("ops", crossRec.ID)
	if err != nil || !ok || gotCross.Status != statusSuperseded || gotCross.SupersededBy != "policy/retry-v2" {
		t.Fatalf("crossRec not properly superseded: %+v ok=%v err=%v", gotCross, ok, err)
	}

	// Default search excludes superseded records.
	defRes, err := s.SearchWithOptions(SearchOptions{Query: "API client retry timeout", Domain: "policy"})
	if err != nil {
		t.Fatalf("Search default: %v", err)
	}
	if len(defRes) != 1 || defRes[0].Record.ID != "retry-v2" {
		t.Fatalf("expected only retry-v2 in default search, got %+v", defRes)
	}

	// IncludeSuperseded surfaces superseded records with 0.5x penalty.
	incRes, err := s.SearchWithOptions(SearchOptions{
		Query:             "API client retry timeout",
		Domain:            "policy",
		IncludeSuperseded: true,
	})
	if err != nil {
		t.Fatalf("Search IncludeSuperseded: %v", err)
	}
	if len(incRes) != 2 || incRes[0].Record.ID != "retry-v2" || incRes[1].Record.ID != "retry-v1" {
		t.Fatalf("expected [retry-v2, retry-v1], got %+v", incRes)
	}
	if incRes[1].Score >= incRes[0].Score {
		t.Fatalf("expected superseded score (%.4f) < active score (%.4f)", incRes[1].Score, incRes[0].Score)
	}

	// Point-in-time AsOf recall at t1 returns retry-v1, NOT retry-v2.
	histRes, err := s.SearchWithOptions(SearchOptions{
		Query:  "API client retry timeout",
		Domain: "policy",
		AsOf:   t1.Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("Search AsOf: %v", err)
	}
	if len(histRes) != 1 || histRes[0].Record.ID != "retry-v1" {
		t.Fatalf("expected only retry-v1 at AsOf t1, got %+v", histRes)
	}

	// Compact projection preserves Status and Links.
	comp := ToCompact(incRes)
	if comp[1].Status != statusSuperseded {
		t.Fatalf("expected CompactSearchResult.Status=superseded, got %+v", comp[1])
	}

	// EXPERIENCE.md renders bi-temporal metadata cleanly.
	md, err := os.ReadFile(filepath.Join(root, DomainDir("policy"), experienceFileName))
	if err != nil {
		t.Fatalf("ReadFile EXPERIENCE.md: %v", err)
	}
	mdStr := string(md)
	for _, want := range []string{"- **status**: superseded", "- **superseded_by**: policy/retry-v2", "- **valid_to**:", "- **supersedes**:"} {
		if !strings.Contains(mdStr, want) {
			t.Errorf("EXPERIENCE.md missing %q:\n%s", want, mdStr)
		}
	}

	// Invalid AsOf returns error.
	if _, err := s.SearchWithOptions(SearchOptions{AsOf: "not-a-date"}); err == nil {
		t.Fatal("expected error for invalid AsOf timestamp")
	}
}

func TestAutoLinkAndConflictHint(t *testing.T) {
	s := NewStore(t.TempDir())
	if _, err := s.Add(ExperienceRecord{
		ID:       "r1",
		Domain:   "api",
		Cue:      "REST handler cache header configuration",
		Lesson:   "Always enable strict cache validation headers on responses",
		Evidence: "Prevented stale client reads",
	}); err != nil {
		t.Fatalf("Add r1: %v", err)
	}
	res, err := s.AddWithOptions(ExperienceRecord{
		ID:       "r2",
		Domain:   "api",
		Cue:      "REST handler cache header timeout policy",
		Lesson:   "Never disable cache headers; avoid stale proxies",
		Evidence: "Observed in edge gateway",
	}, AddRecordOptions{AutoLink: true})
	if err != nil {
		t.Fatalf("Add r2: %v", err)
	}
	if len(res.Record.Links) != 1 || res.Record.Links[0] != "api/r1" {
		t.Fatalf("expected AutoLink [api/r1], got %+v", res.Record.Links)
	}
	if len(res.Conflicts) == 0 {
		t.Fatalf("expected ConflictHint for opposing always/never or enable/disable, got none")
	}
	if !strings.Contains(res.Conflicts[0].Reason, "opposing directive") {
		t.Fatalf("unexpected conflict reason: %+v", res.Conflicts[0])
	}
}

func TestSpreadingActivationControlsAndFilters(t *testing.T) {
	s := NewStore(t.TempDir())
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:       "seed",
		Domain:   "backend",
		Cue:      "UniqueAlphaSeed symptom trigger",
		Lesson:   "Inspect downstream queue",
		Evidence: "Trace log",
		Links:    []string{"backend/hop1"},
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add seed: %v", err)
	}
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:       "hop1",
		Domain:   "backend",
		Cue:      "Completely disjoint root cause record",
		Lesson:   "Flush batcher asynchronously",
		Evidence: "Bench result",
		Tags:     []string{"root"},
		Links:    []string{"ops/hop2"},
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add hop1: %v", err)
	}
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:       "hop2",
		Domain:   "ops",
		Cue:      "Distinct monitoring guardrail alert",
		Lesson:   "Page on queue saturation",
		Evidence: "Alert test",
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add hop2: %v", err)
	}

	// Default SpreadHops=0 => 1-hop only.
	r1, err := s.SearchWithOptions(SearchOptions{Query: "UniqueAlphaSeed", IncludeScoreDetails: true})
	if err != nil {
		t.Fatalf("Search default: %v", err)
	}
	if len(r1) != 2 || r1[0].Record.ID != "seed" || r1[1].Record.ID != "hop1" {
		t.Fatalf("expected [seed, hop1] on default 1-hop, got %+v", r1)
	}
	if r1[1].Details == nil || r1[1].Details.SpreadBoost <= 0 || r1[1].Details.ViaLink != "backend/seed" {
		t.Fatalf("expected SpreadBoost and ViaLink on hop1, got %+v", r1[1].Details)
	}
	if r1[1].Score >= 0.85*r1[0].Score {
		t.Fatalf("expected hop1 score (%.4f) < 0.85 * seed score (%.4f)", r1[1].Score, r1[0].Score)
	}

	// SpreadHops=2 includes hop2.
	r2, err := s.SearchWithOptions(SearchOptions{Query: "UniqueAlphaSeed", SpreadHops: 2})
	if err != nil {
		t.Fatalf("Search 2-hop: %v", err)
	}
	if len(r2) != 3 || r2[2].Record.ID != "hop2" {
		t.Fatalf("expected [seed, hop1, hop2] on 2-hop, got %+v", r2)
	}

	// SpreadHops=-1 disables spreading.
	rOff, err := s.SearchWithOptions(SearchOptions{Query: "UniqueAlphaSeed", SpreadHops: -1})
	if err != nil {
		t.Fatalf("Search disabled: %v", err)
	}
	if len(rOff) != 1 || rOff[0].Record.ID != "seed" {
		t.Fatalf("expected only [seed] when SpreadHops=-1, got %+v", rOff)
	}

	// Active filters must block spread hops that don't match.
	rFilt, err := s.SearchWithOptions(SearchOptions{Query: "UniqueAlphaSeed", SpreadHops: 2, Domain: "backend"})
	if err != nil {
		t.Fatalf("Search domain filter: %v", err)
	}
	if len(rFilt) != 2 || rFilt[0].Record.ID != "seed" || rFilt[1].Record.ID != "hop1" {
		t.Fatalf("expected domain filter to exclude ops/hop2, got %+v", rFilt)
	}

	// Reverse inLink propagation uses 0.7x direction multiplier.
	rIn, err := s.SearchWithOptions(SearchOptions{Query: "Completely disjoint root cause", SpreadHops: 1, IncludeScoreDetails: true})
	if err != nil {
		t.Fatalf("Search reverse: %v", err)
	}
	foundSeed := false
	for _, r := range rIn {
		if r.Record.ID == "seed" {
			foundSeed = true
			if r.Details == nil || r.Details.ViaLink != "backend/hop1" {
				t.Fatalf("expected reverse ViaLink backend/hop1, got %+v", r.Details)
			}
		}
	}
	if !foundSeed {
		t.Fatalf("expected reverse inLink propagation to surface seed, got %+v", rIn)
	}
}

func TestBudgetCharsAndMaxTokensPacking(t *testing.T) {
	s := NewStore(t.TempDir())
	for i := 0; i < 4; i++ {
		if _, err := s.AddWithOptions(ExperienceRecord{
			Domain:   "budget",
			Cue:      "Budget packing query token " + string(rune('A'+i)),
			Lesson:   "Lesson detail " + strings.Repeat("alpha ", 60),
			Evidence: "Evidence detail " + strings.Repeat("beta ", 120),
			Edits:    "Edits detail " + strings.Repeat("gamma ", 80),
		}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
	}

	// Tight budget >= 256 must still trim and fit 1 result strictly under budget.
	packed, err := s.SearchWithOptions(SearchOptions{
		Query:       "Budget packing query token",
		BudgetChars: 420,
	})
	if err != nil {
		t.Fatalf("Search BudgetChars: %v", err)
	}
	if len(packed) != 1 {
		t.Fatalf("expected exactly 1 trimmed result for BudgetChars=420, got %d", len(packed))
	}
	raw, err := json.Marshal(packed)
	if err != nil {
		t.Fatalf("Marshal packed: %v", err)
	}
	if len(raw) > 420 {
		t.Fatalf("packed JSON exceeded budget: len=%d > 420\n%s", len(raw), string(raw))
	}

	// MaxTokens converts to BudgetChars = MaxTokens * 4 when BudgetChars == 0.
	compPacked, err := s.SearchWithOptions(SearchOptions{
		Query:     "Budget packing query token",
		MaxTokens: 150, // 600 chars
		Compact:   true,
	})
	if err != nil {
		t.Fatalf("Search MaxTokens compact: %v", err)
	}
	if len(compPacked) < 1 {
		t.Fatal("expected at least 1 compact result under MaxTokens=150")
	}
	cRaw, err := json.Marshal(ToCompact(compPacked))
	if err != nil {
		t.Fatalf("Marshal compact: %v", err)
	}
	if len(cRaw) > 600 {
		t.Fatalf("compact packed JSON exceeded MaxTokens*4 budget: len=%d > 600", len(cRaw))
	}
}

func TestConsolidateDryRunAndApply(t *testing.T) {
	s := NewStore(t.TempDir())

	// Same-domain very high-similarity duplicates (>= 0.80).
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:           "dup-old",
		Domain:       "db",
		Project:      "frag-proj",
		Cue:          "Postgres connection pool exhausted checkout latency spike",
		Lesson:       "Set max open conns carefully",
		Evidence:     "Old run",
		Confidence:   "medium",
		Hits:         2,
		HelpfulCount: 1,
		Tags:         []string{"postgres"},
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add dup-old: %v", err)
	}
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:           "dup-new",
		Domain:       "db",
		Project:      "frag-proj",
		Cue:          "Postgres connection pool exhausted checkout latency",
		Lesson:       "Set max open conns and idle lifetime carefully",
		Evidence:     "Newer benchmark run with lower p99",
		Confidence:   "high",
		Hits:         3,
		HelpfulCount: 2,
		Tags:         []string{"pool"},
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add dup-new: %v", err)
	}

	// Fragmented project spread across 4 domains with avg <= 3 records/domain + oversized lesson + stale record.
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:       "oversized-1",
		Domain:   "ops",
		Project:  "frag-proj",
		Cue:      "Very verbose ops runbook",
		Lesson:   strings.Repeat("Detailed step ", 120), // > 1200 runes
		Evidence: "Long evidence",
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add oversized: %v", err)
	}
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:         "stale-1",
		Domain:     "ci",
		Project:    "frag-proj",
		Cue:        "Obsolete CI flag workaround",
		Lesson:     "Deprecated old flag",
		Evidence:   "No longer applies",
		StaleCount: 3,
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add stale-1: %v", err)
	}
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:       "misc-1",
		Domain:   "frontend",
		Project:  "frag-proj",
		Cue:      "CSS sticky header z-index",
		Lesson:   "Use stacking context token",
		Evidence: "Verified on Safari",
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add misc-1: %v", err)
	}

	// DryRun reports all issues without mutating disk.
	dry, err := s.Consolidate(ConsolidateOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Consolidate DryRun: %v", err)
	}
	if !dry.DryRun || len(dry.DuplicateClusters) != 1 || len(dry.FragmentedProjects) != 1 ||
		len(dry.OversizedRecords) != 1 || len(dry.StaleCandidates) != 1 {
		t.Fatalf("unexpected DryRun report: %+v", dry)
	}
	if gotOld, ok, _ := s.Get("db", "dup-old"); !ok || gotOld.Status != "" {
		t.Fatalf("DryRun mutated dup-old: %+v", gotOld)
	}
	if gotStale, ok, _ := s.Get("ci", "stale-1"); !ok || gotStale.Status != "" {
		t.Fatalf("DryRun mutated stale-1: %+v", gotStale)
	}

	// Apply merges dup-old into dup-new (marking dup-old superseded) and archives stale-1 (never hard-deletes).
	applied, err := s.Consolidate(ConsolidateOptions{DryRun: false})
	if err != nil {
		t.Fatalf("Consolidate apply: %v", err)
	}
	if applied.MergedCount != 1 || applied.SupersededCount != 1 || applied.ArchivedCount != 1 {
		t.Fatalf("unexpected apply counts: %+v", applied)
	}
	keeper, ok, _ := s.Get("db", "dup-new")
	if !ok || keeper.Hits != 5 || keeper.HelpfulCount != 3 {
		t.Fatalf("keeper counters not summed: %+v", keeper)
	}
	oldAfter, ok, _ := s.Get("db", "dup-old")
	if !ok || oldAfter.Status != statusSuperseded || oldAfter.SupersededBy != "db/dup-new" {
		t.Fatalf("dup-old not superseded cleanly (must not hard-delete): %+v ok=%v", oldAfter, ok)
	}
	staleAfter, ok, _ := s.Get("ci", "stale-1")
	if !ok || staleAfter.Status != statusArchived || staleAfter.ValidTo == "" {
		t.Fatalf("stale-1 not archived cleanly (must not hard-delete): %+v ok=%v", staleAfter, ok)
	}
}

func TestSetCacheTTL(t *testing.T) {
	s := NewStore(t.TempDir())
	s.SetCacheTTL(50 * time.Millisecond)
	if _, err := s.Add(ExperienceRecord{
		Domain:   "ttl",
		Cue:      "TTL cache probe",
		Lesson:   "Reuse snapshot within TTL",
		Evidence: "Verified",
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	res, err := s.Search("TTL cache probe", "", 5)
	if err != nil || len(res) != 1 {
		t.Fatalf("Search1: res=%+v err=%v", res, err)
	}
	res2, err := s.Search("TTL cache probe", "", 5)
	if err != nil || len(res2) != 1 {
		t.Fatalf("Search2 cached: res=%+v err=%v", res2, err)
	}
	s.SetCacheTTL(0)
}

func TestSearchQueryCapAndTriHitsSaturation(t *testing.T) {
	// Rune-safe byte truncation never splits multi-byte UTF-8 characters.
	vn := strings.Repeat("tiếng", 900) // > 4096 bytes with multi-byte rune
	capped := truncateUTF8Bytes(vn, maxQueryBytes)
	if len(capped) > maxQueryBytes {
		t.Fatalf("truncateUTF8Bytes exceeded cap: %d > %d", len(capped), maxQueryBytes)
	}
	if !utf8.ValidString(capped) {
		t.Fatal("truncateUTF8Bytes produced invalid UTF-8")
	}

	s := NewStore(t.TempDir())
	rec, err := s.Add(ExperienceRecord{
		Domain:   "search",
		Cue:      "alpha000unique marker record",
		Lesson:   "Ensure long queries remain bounded and fast",
		Evidence: "Verified with regression test",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	// Build a >5000-byte query containing >600 distinct trigrams.
	var sb strings.Builder
	sb.WriteString("alpha000unique ")
	for i := 0; i < 700; i++ {
		sb.WriteString("q")
		sb.WriteRune(rune('a' + (i / 26) % 26))
		sb.WriteRune(rune('a' + i%26))
		sb.WriteRune(rune('0' + (i % 10)))
		sb.WriteString("xyz ")
	}
	longQ := sb.String()
	if len(longQ) <= maxQueryBytes {
		t.Fatalf("expected long query > %d bytes, got %d", maxQueryBytes, len(longQ))
	}
	res, err := s.Search(longQ, "", 5)
	if err != nil {
		t.Fatalf("Search long query: %v", err)
	}
	if len(res) == 0 || res[0].Record.ID != rec.ID {
		t.Fatalf("expected rec %s for long query, got %+v", rec.ID, res)
	}
}

func TestSelfSupersedeViaDomainAliasBlocked(t *testing.T) {
	s := NewStore(t.TempDir())
	other, err := s.Add(ExperienceRecord{
		ID:       "other-id",
		Domain:   "a/b",
		Cue:      "Old alias target record",
		Lesson:   "Old lesson",
		Evidence: "Old evidence",
	})
	if err != nil {
		t.Fatalf("Add other: %v", err)
	}

	res, err := s.AddWithOptions(ExperienceRecord{
		ID:       "self-id",
		Domain:   "a/b",
		Cue:      "New alias record",
		Lesson:   "Should not supersede itself",
		Evidence: "Verified alias handling",
	}, AddRecordOptions{
		Supersedes: []string{"a__b/self-id", "a__b/" + other.ID},
	})
	if err != nil {
		t.Fatalf("AddWithOptions self-id: %v", err)
	}

	gotSelf, ok, err := s.Get("a/b", res.Record.ID)
	if err != nil || !ok {
		t.Fatalf("Get self: ok=%v err=%v", ok, err)
	}
	if gotSelf.Status == statusSuperseded || gotSelf.SupersededBy != "" {
		t.Fatalf("record superseded itself via domain alias: %+v", gotSelf)
	}

	gotOther, ok, err := s.Get("a/b", other.ID)
	if err != nil || !ok {
		t.Fatalf("Get other: ok=%v err=%v", ok, err)
	}
	if gotOther.Status != statusSuperseded || gotOther.SupersededBy != "a/b/self-id" {
		t.Fatalf("expected alias target other-id to be superseded, got %+v", gotOther)
	}
}

func TestConsolidateMergedKeeperNotArchivedAndStatsNoDoubleCount(t *testing.T) {
	s := NewStore(t.TempDir())
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:         "keeper",
		Domain:     "ops",
		Cue:        "Redis cluster failover timeout retry backoff",
		Lesson:     "Tune cluster node timeout and jitter",
		Evidence:   "Run one",
		Confidence: "high",
		Hits:       3,
		StaleCount: 2,
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add keeper: %v", err)
	}
	if _, err := s.AddWithOptions(ExperienceRecord{
		ID:         "dup",
		Domain:     "ops",
		Cue:        "Redis cluster failover timeout retry",
		Lesson:     "Tune cluster node timeout and jitter carefully",
		Evidence:   "Run two",
		Confidence: "medium",
		Hits:       4,
		StaleCount: 2,
	}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
		t.Fatalf("Add dup: %v", err)
	}

	report, err := s.Consolidate(ConsolidateOptions{DryRun: false})
	if err != nil {
		t.Fatalf("Consolidate: %v", err)
	}
	if report.MergedCount != 1 || report.SupersededCount != 1 {
		t.Fatalf("expected 1 merge/supersede, got %+v", report)
	}
	if report.ArchivedCount != 0 {
		t.Fatalf("merged keeper must not be archived in same pass, got report=%+v", report)
	}

	gotKeeper, ok, err := s.Get("ops", "keeper")
	if err != nil || !ok {
		t.Fatalf("Get keeper: ok=%v err=%v", ok, err)
	}
	if gotKeeper.Status == statusArchived {
		t.Fatalf("keeper was immediately archived after merge: %+v", gotKeeper)
	}
	if gotKeeper.Hits != 7 || gotKeeper.StaleCount != 4 {
		t.Fatalf("expected merged counters hits=7 stale=4, got %+v", gotKeeper)
	}

	stats, err := s.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	// Superseded dup counters must NOT be double-counted alongside active keeper.
	if stats.TotalHits != 7 || stats.TotalStale != 4 || stats.TotalHelpful != 0 {
		t.Fatalf("Stats double-counted superseded record: %+v", stats)
	}
}

func TestRecordsFileSecurityAndWindowsReservedDomains(t *testing.T) {
	s := NewStore(t.TempDir())
	badDomains := []string{
		"CON", "con.txt", "PRN", "AUX", "NUL",
		"COM1", "com9", "LPT1", "lpt9.json",
		"foo:bar", "foo.", "a/CON", "a./b",
	}
	for _, dom := range badDomains {
		if _, err := s.Add(ExperienceRecord{
			Domain:   dom,
			Cue:      "Bad domain cue",
			Lesson:   "Should fail",
			Evidence: "Blocked by resolveDomainDir",
		}); err == nil {
			t.Errorf("expected domain %q to be rejected, got nil", dom)
		}
	}

	// Expanded secretPatterns: AWS STS ASIA..., JWT eyJ..., URL userinfo.
	secrets := []struct {
		name string
		val  string
	}{
		{"aws_sts", "ASIA" + "1234567890ABCDEF"},
		{"jwt", "eyJ" + "hbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0" + "." + "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"},
		{"url_userinfo", "postgres://" + "appuser" + ":" + "s3cr3tpw" + "@db.internal:5432/prod"},
	}
	for _, tc := range secrets {
		if _, err := s.Add(ExperienceRecord{
			Domain:   "sec",
			Cue:      "Secret check " + tc.name,
			Lesson:   tc.val,
			Evidence: "Blocked",
		}); err == nil {
			t.Errorf("expected secret %s to be rejected, got nil", tc.name)
		}
	}

	// Oversized records.json (> 32 MiB) rejected cleanly.
	bigPath := filepath.Join(t.TempDir(), recordsFileName)
	bigFile, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create big records.json: %v", err)
	}
	if err := bigFile.Truncate(maxRecordsFileBytes + 1); err != nil {
		_ = bigFile.Close()
		t.Fatalf("truncate big records.json: %v", err)
	}
	_ = bigFile.Close()
	if _, err := readRecordsFile(bigPath); err == nil {
		t.Fatal("expected oversize records.json to be rejected")
	}

	// Symlinked records.json rejected cleanly.
	targetPath := filepath.Join(t.TempDir(), "real.json")
	if err := os.WriteFile(targetPath, []byte("[]"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	symPath := filepath.Join(t.TempDir(), recordsFileName)
	if err := os.Symlink(targetPath, symPath); err != nil {
		t.Skipf("symlinks unavailable in this environment: %v", err)
	}
	if _, err := readRecordsFile(symPath); err == nil {
		t.Fatal("expected symlinked records.json to be rejected")
	}
}

func TestCacheGenAndListNames(t *testing.T) {
	s := NewStore(t.TempDir())
	if _, err := s.Add(ExperienceRecord{
		Domain:   "zeta",
		Project:  "proj-b",
		Cue:      "Zeta cue",
		Lesson:   "Zeta lesson",
		Evidence: "Zeta ev",
	}); err != nil {
		t.Fatalf("Add zeta: %v", err)
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:   "alpha",
		Project:  "proj-a",
		Cue:      "Alpha cue",
		Lesson:   "Alpha lesson",
		Evidence: "Alpha ev",
	}); err != nil {
		t.Fatalf("Add alpha: %v", err)
	}

	domains, err := s.ListDomainNames()
	if err != nil {
		t.Fatalf("ListDomainNames: %v", err)
	}
	if strings.Join(domains, ",") != "alpha,zeta" {
		t.Fatalf("unexpected ListDomainNames: %v", domains)
	}

	projects, err := s.ListProjectNames()
	if err != nil {
		t.Fatalf("ListProjectNames: %v", err)
	}
	if strings.Join(projects, ",") != "proj-a,proj-b" {
		t.Fatalf("unexpected ListProjectNames: %v", projects)
	}

	s.cacheMu.Lock()
	gen1 := s.cacheGen
	s.cacheMu.Unlock()
	if gen1 == 0 {
		t.Fatal("expected cacheGen > 0 after writes and scans")
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:   "beta",
		Project:  "proj-a",
		Cue:      "Beta cue",
		Lesson:   "Beta lesson",
		Evidence: "Beta ev",
	}); err != nil {
		t.Fatalf("Add beta: %v", err)
	}
	s.cacheMu.Lock()
	gen2 := s.cacheGen
	s.cacheMu.Unlock()
	if gen2 <= gen1 {
		t.Fatalf("expected cacheGen to increase: gen1=%d gen2=%d", gen1, gen2)
	}
}
