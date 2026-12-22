package exp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreAddAndUpsertDedup(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	first, err := s.Add(ExperienceRecord{
		Domain:   "backend",
		Task:     "task-1",
		Cue:      "Retry HTTP 429 with backoff",
		Lesson:   "Use exponential backoff with jitter",
		Evidence: "Dropped 429 errors from 18% to 0%",
		Tags:     []string{" HTTP ", "retry", "http", ""},
		Edits:    "Added backoff helper",
	})
	if err != nil {
		t.Fatalf("Add first: %v", err)
	}
	if len(first.ID) != 12 {
		t.Fatalf("expected 12-char hex ID, got %q", first.ID)
	}
	if first.Confidence != "medium" {
		t.Fatalf("expected default confidence medium, got %q", first.Confidence)
	}
	if len(first.Tags) != 2 || first.Tags[0] != "HTTP" || first.Tags[1] != "retry" {
		t.Fatalf("unexpected normalized tags: %#v", first.Tags)
	}
	if first.CreatedAt == "" || first.UpdatedAt == "" {
		t.Fatalf("expected timestamps to be set: %+v", first)
	}

	// Backdate existing record on disk so upsert UpdatedAt refresh is observable without sleeping.
	recordsPath := filepath.Join(root, DomainDir("backend"), recordsFileName)
	oldTime := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	recs, err := readRecordsFile(recordsPath)
	if err != nil {
		t.Fatalf("readRecordsFile: %v", err)
	}
	recs[0].CreatedAt = oldTime
	recs[0].UpdatedAt = oldTime
	raw, _ := json.MarshalIndent(recs, "", "  ")
	if err := os.WriteFile(recordsPath, raw, 0o644); err != nil {
		t.Fatalf("backdate records.json: %v", err)
	}

	// Upsert by case-insensitive Cue with empty ID.
	updated, err := s.Add(ExperienceRecord{
		Domain:     "backend",
		Cue:        "retry http 429 with backoff",
		Lesson:     "Honor Retry-After header before exponential backoff",
		Evidence:   "Zero rate-limit failures across 10k requests",
		Confidence: "HIGH",
		Tags:       []string{"retry", "rate-limit"},
	})
	if err != nil {
		t.Fatalf("Add upsert: %v", err)
	}
	if updated.ID != first.ID {
		t.Fatalf("expected upsert to preserve ID %q, got %q", first.ID, updated.ID)
	}
	if updated.CreatedAt != oldTime {
		t.Fatalf("expected CreatedAt %q preserved, got %q", oldTime, updated.CreatedAt)
	}
	if updated.UpdatedAt == oldTime {
		t.Fatalf("expected UpdatedAt to refresh past %q", oldTime)
	}
	if updated.Confidence != "high" {
		t.Fatalf("expected normalized confidence high, got %q", updated.Confidence)
	}

	listed, err := s.ListDomain("backend")
	if err != nil {
		t.Fatalf("ListDomain: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected 1 record after upsert, got %d", len(listed))
	}
	if listed[0].Lesson != "Honor Retry-After header before exponential backoff" {
		t.Fatalf("expected updated lesson, got %q", listed[0].Lesson)
	}

	// Upsert by explicit ID with changed cue.
	byID, err := s.Add(ExperienceRecord{
		ID:       first.ID,
		Domain:   "backend",
		Cue:      "Handle HTTP 429 rate limits",
		Lesson:   "Respect Retry-After and jitter",
		Evidence: "Verified in load test",
	})
	if err != nil {
		t.Fatalf("Add upsert by ID: %v", err)
	}
	if byID.ID != first.ID || byID.CreatedAt != oldTime {
		t.Fatalf("expected ID/CreatedAt preserved on ID upsert, got %+v", byID)
	}
	listed, err = s.ListDomain("backend")
	if err != nil {
		t.Fatalf("ListDomain after ID upsert: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected still 1 record after ID upsert, got %d", len(listed))
	}

	// Ensure written records.json is BOM-free UTF-8.
	diskBytes, err := os.ReadFile(recordsPath)
	if err != nil {
		t.Fatalf("ReadFile records.json: %v", err)
	}
	if bytes.HasPrefix(diskBytes, utf8BOM) {
		t.Fatalf("records.json must not contain UTF-8 BOM")
	}
}

func TestStoreValidationErrors(t *testing.T) {
	s := NewStore(t.TempDir())

	valid := ExperienceRecord{
		Domain:   "sec",
		Cue:      "Check token validation",
		Lesson:   "Verify signature and expiry",
		Evidence: "Blocked forged token in test",
	}

	cases := []struct {
		name string
		rec  ExperienceRecord
	}{
		{name: "empty domain", rec: func() ExperienceRecord { r := valid; r.Domain = "   "; return r }()},
		{name: "dot domain", rec: func() ExperienceRecord { r := valid; r.Domain = "."; return r }()},
		{name: "dotdot domain", rec: func() ExperienceRecord { r := valid; r.Domain = ".."; return r }()},
		{name: "traversal domain unix", rec: func() ExperienceRecord { r := valid; r.Domain = "../evil"; return r }()},
		{name: "traversal domain win", rec: func() ExperienceRecord { r := valid; r.Domain = `..\evil`; return r }()},
		{name: "nested traversal domain", rec: func() ExperienceRecord { r := valid; r.Domain = "a/../../evil"; return r }()},
		{name: "abs domain", rec: func() ExperienceRecord { r := valid; r.Domain = "/etc/passwd"; return r }()},
		{name: "missing cue", rec: func() ExperienceRecord { r := valid; r.Cue = ""; return r }()},
		{name: "missing lesson", rec: func() ExperienceRecord { r := valid; r.Lesson = "  "; return r }()},
		{name: "missing evidence", rec: func() ExperienceRecord { r := valid; r.Evidence = ""; return r }()},
		{name: "bad confidence", rec: func() ExperienceRecord { r := valid; r.Confidence = "certain"; return r }()},
		{name: "openai secret in cue", rec: func() ExperienceRecord { r := valid; r.Cue = "sk-1234567890abcdefghij1234"; return r }()},
		{name: "google secret in lesson", rec: func() ExperienceRecord { r := valid; r.Lesson = "AIzaSyA1234567890_abcdefghij"; return r }()},
		{name: "github secret in evidence", rec: func() ExperienceRecord { r := valid; r.Evidence = "ghp_1234567890abcdefghij1234"; return r }()},
		{name: "aws secret in edits", rec: func() ExperienceRecord { r := valid; r.Edits = "AKIA1234567890ABCDEF"; return r }()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.Add(tc.rec); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	if _, err := s.Search("test", "../escape", 5); err == nil {
		t.Fatalf("expected Search error for traversal domain")
	}
	if _, err := s.ListDomain("../escape"); err == nil {
		t.Fatalf("expected ListDomain error for traversal domain")
	}
	if _, err := s.Forget("../escape", "abc"); err == nil {
		t.Fatalf("expected Forget error for traversal domain")
	}
}

func TestStoreSearchRankingAndUnicode(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	cueMatch, err := s.Add(ExperienceRecord{
		Domain:     "backend",
		Cue:        "Deadlock in postgres migration",
		Lesson:     "Lock rows in primary key order",
		Evidence:   "Eliminated intermittent hangs",
		Confidence: "high",
	})
	if err != nil {
		t.Fatalf("Add cueMatch: %v", err)
	}

	evMatch, err := s.Add(ExperienceRecord{
		Domain:     "backend",
		Cue:        "Refactor batch worker",
		Lesson:     "Keep transactions short",
		Evidence:   "Avoided deadlock during postgres batching",
		Confidence: "medium",
	})
	if err != nil {
		t.Fatalf("Add evMatch: %v", err)
	}

	vnRec, err := s.Add(ExperienceRecord{
		Domain:     "nlp",
		Cue:        "Xử lý tiếng Việt có dấu",
		Lesson:     "Chuẩn hóa Unicode NFC trước khi tách từ",
		Evidence:   "Tăng độ chính xác tìm kiếm",
		Tags:       []string{"tiếng-việt", "unicode"},
		Confidence: "high",
	})
	if err != nil {
		t.Fatalf("Add vnRec: %v", err)
	}

	// Cue match must outrank evidence-only match.
	res, err := s.Search("deadlock postgres", "backend", 10)
	if err != nil {
		t.Fatalf("Search backend: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("expected 2 results, got %d", len(res))
	}
	if res[0].Record.ID != cueMatch.ID || res[1].Record.ID != evMatch.ID {
		t.Fatalf("unexpected ranking order: got [%s (%.2f), %s (%.2f)]",
			res[0].Record.ID, res[0].Score, res[1].Record.ID, res[1].Score)
	}
	if res[0].Score <= res[1].Score {
		t.Fatalf("expected cue match score > evidence match score")
	}

	// Single-domain search excludes other domains and returns empty for missing domain.
	nlpOnly, err := s.Search("tiếng việt", "nlp", 10)
	if err != nil {
		t.Fatalf("Search nlp: %v", err)
	}
	if len(nlpOnly) != 1 || nlpOnly[0].Record.ID != vnRec.ID {
		t.Fatalf("expected Vietnamese record in nlp search, got %+v", nlpOnly)
	}
	missing, err := s.Search("deadlock", "nonexistent", 10)
	if err != nil {
		t.Fatalf("Search nonexistent: %v", err)
	}
	if missing == nil || len(missing) != 0 {
		t.Fatalf("expected non-nil empty slice for missing domain, got %#v", missing)
	}

	// Cross-domain search finds records across all domains.
	cross, err := s.Search("unicode", "", 10)
	if err != nil {
		t.Fatalf("Search cross-domain: %v", err)
	}
	if len(cross) != 1 || cross[0].Record.ID != vnRec.ID {
		t.Fatalf("expected Vietnamese record in cross-domain search, got %+v", cross)
	}

	// Empty query returns newest-first with score 1.0.
	base := time.Now().UTC().Add(-3 * time.Hour)
	setRecordTimestamps(t, filepath.Join(root, DomainDir("backend"), recordsFileName), map[string]string{
		evMatch.ID:  base.Add(1 * time.Hour).Format(time.RFC3339),
		cueMatch.ID: base.Add(2 * time.Hour).Format(time.RFC3339),
	})
	setRecordTimestamps(t, filepath.Join(root, DomainDir("nlp"), recordsFileName), map[string]string{
		vnRec.ID: base.Add(3 * time.Hour).Format(time.RFC3339),
	})

	newest, err := s.Search("", "", 2)
	if err != nil {
		t.Fatalf("Search empty query: %v", err)
	}
	if len(newest) != 2 {
		t.Fatalf("expected limit 2, got %d", len(newest))
	}
	if newest[0].Record.ID != vnRec.ID || newest[1].Record.ID != cueMatch.ID {
		t.Fatalf("expected newest-first [vnRec, cueMatch], got [%s, %s]", newest[0].Record.ID, newest[1].Record.ID)
	}
	if newest[0].Score != 1.0 || newest[1].Score != 1.0 {
		t.Fatalf("expected score 1.0 for empty query, got %.2f, %.2f", newest[0].Score, newest[1].Score)
	}

	// Verify limit capping at 50.
	for i := 0; i < 55; i++ {
		if _, err := s.Add(ExperienceRecord{
			Domain:   "bulk",
			Cue:      "Bulk cue " + time.Unix(int64(i), 0).UTC().Format("150405"),
			Lesson:   "Lesson " + strings.Repeat("x", i+1),
			Evidence: "Evidence " + strings.Repeat("y", i+1),
		}); err != nil {
			t.Fatalf("Add bulk %d: %v", i, err)
		}
	}
	capped, err := s.Search("", "bulk", 200)
	if err != nil {
		t.Fatalf("Search capped: %v", err)
	}
	if len(capped) != 50 {
		t.Fatalf("expected cap at 50, got %d", len(capped))
	}
}

func TestStoreListAndForgetAndGeneratedMarkdown(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	domains, err := s.ListDomains()
	if err != nil {
		t.Fatalf("ListDomains empty: %v", err)
	}
	if domains == nil || len(domains) != 0 {
		t.Fatalf("expected non-nil empty ListDomains, got %#v", domains)
	}

	r1, err := s.Add(ExperienceRecord{
		Domain:   "frontend",
		Cue:      "Avoid layout shift on images",
		Lesson:   "Always set explicit width and height",
		Evidence: "CLS dropped to 0.01",
	})
	if err != nil {
		t.Fatalf("Add r1: %v", err)
	}
	r2, err := s.Add(ExperienceRecord{
		Domain:   "frontend",
		Cue:      "Memoize expensive table rows",
		Lesson:   "Use keyed virtual rows for >500 items",
		Evidence: "Scroll frame time under 8ms",
	})
	if err != nil {
		t.Fatalf("Add r2: %v", err)
	}
	r3, err := s.Add(ExperienceRecord{
		Domain:   "frontend",
		Cue:      "Debounce search input",
		Lesson:   "Wait 200ms before firing API requests",
		Evidence: "Cut API traffic by 70%",
	})
	if err != nil {
		t.Fatalf("Add r3: %v", err)
	}
	r4, err := s.Add(ExperienceRecord{
		Domain:   "frontend",
		Cue:      "Preload critical fonts",
		Lesson:   "Avoid FOIT on hero headline",
		Evidence: "FCP improved by 220ms",
	})
	if err != nil {
		t.Fatalf("Add r4: %v", err)
	}
	rAPI, err := s.Add(ExperienceRecord{
		Domain:   "api",
		Cue:      "Validate pagination cursors",
		Lesson:   "Reject malformed base64 cursors with 400",
		Evidence: "Removed 500 error spike",
	})
	if err != nil {
		t.Fatalf("Add rAPI: %v", err)
	}

	// Set deterministic ordering for TopCues check.
	base := time.Now().UTC().Add(-10 * time.Minute)
	setRecordTimestamps(t, filepath.Join(root, DomainDir("frontend"), recordsFileName), map[string]string{
		r1.ID: base.Add(1 * time.Minute).Format(time.RFC3339),
		r2.ID: base.Add(2 * time.Minute).Format(time.RFC3339),
		r3.ID: base.Add(3 * time.Minute).Format(time.RFC3339),
		r4.ID: base.Add(4 * time.Minute).Format(time.RFC3339),
	})

	domains, err = s.ListDomains()
	if err != nil {
		t.Fatalf("ListDomains: %v", err)
	}
	if len(domains) != 2 || domains[0].Domain != "api" || domains[1].Domain != "frontend" {
		t.Fatalf("unexpected ListDomains: %+v", domains)
	}
	if domains[1].Count != 4 || len(domains[1].TopCues) != 3 {
		t.Fatalf("expected frontend count 4 and 3 top cues, got %+v", domains[1])
	}
	if domains[1].TopCues[0] != r4.Cue || domains[1].TopCues[1] != r3.Cue || domains[1].TopCues[2] != r2.Cue {
		t.Fatalf("unexpected TopCues ordering: %#v", domains[1].TopCues)
	}

	// Check generated EXPERIENCE.md and INDEX.md contents.
	expMD, err := os.ReadFile(filepath.Join(root, DomainDir("frontend"), experienceFileName))
	if err != nil {
		t.Fatalf("ReadFile EXPERIENCE.md: %v", err)
	}
	if !strings.Contains(string(expMD), r4.Cue) || !strings.Contains(string(expMD), r4.Lesson) || !strings.Contains(string(expMD), r4.Evidence) {
		t.Fatalf("EXPERIENCE.md missing expected record content:\n%s", string(expMD))
	}
	idxMD, err := os.ReadFile(filepath.Join(root, indexFileName))
	if err != nil {
		t.Fatalf("ReadFile INDEX.md: %v", err)
	}
	if !strings.Contains(string(idxMD), "## api") || !strings.Contains(string(idxMD), "## frontend") {
		t.Fatalf("INDEX.md missing domain sections:\n%s", string(idxMD))
	}

	// Forget middle record in frontend.
	removed, err := s.Forget("frontend", r2.ID)
	if err != nil || !removed {
		t.Fatalf("Forget r2: removed=%v err=%v", removed, err)
	}
	removedAgain, err := s.Forget("frontend", r2.ID)
	if err != nil || removedAgain {
		t.Fatalf("Forget r2 again: removed=%v err=%v", removedAgain, err)
	}
	feList, err := s.ListDomain("frontend")
	if err != nil {
		t.Fatalf("ListDomain frontend: %v", err)
	}
	if len(feList) != 3 {
		t.Fatalf("expected 3 frontend records, got %d", len(feList))
	}

	// Forget last record in api -> domain dir removed cleanly and INDEX.md updated.
	removed, err = s.Forget("api", rAPI.ID)
	if err != nil || !removed {
		t.Fatalf("Forget rAPI: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(root, DomainDir("api"))); !os.IsNotExist(err) {
		t.Fatalf("expected empty api domain dir to be removed, stat err=%v", err)
	}
	idxMD, err = os.ReadFile(filepath.Join(root, indexFileName))
	if err != nil {
		t.Fatalf("ReadFile INDEX.md after forget: %v", err)
	}
	if strings.Contains(string(idxMD), "## api") {
		t.Fatalf("INDEX.md should not list removed api domain:\n%s", string(idxMD))
	}
}

func TestStoreStripsUTF8BOM(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	added, err := s.Add(ExperienceRecord{
		Domain:   "ops",
		Cue:      "Check disk space before deploy",
		Lesson:   "Prune old build artifacts",
		Evidence: "Prevented failed rollout",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	recordsPath := filepath.Join(root, DomainDir("ops"), recordsFileName)
	data, err := os.ReadFile(recordsPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	bomData := append(append([]byte{}, utf8BOM...), data...)
	if err := os.WriteFile(recordsPath, bomData, 0o644); err != nil {
		t.Fatalf("WriteFile BOM: %v", err)
	}

	listed, err := s.ListDomain("ops")
	if err != nil {
		t.Fatalf("ListDomain with BOM: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != added.ID {
		t.Fatalf("unexpected records after BOM read: %+v", listed)
	}

	res, err := s.Search("disk space", "ops", 5)
	if err != nil {
		t.Fatalf("Search with BOM: %v", err)
	}
	if len(res) != 1 || res[0].Record.ID != added.ID {
		t.Fatalf("unexpected search results after BOM read: %+v", res)
	}
}

func TestStoreFixesCJKWordBoundaryDomainBonusTimestampsIDSecrets(t *testing.T) {
	t.Run("CJK tokenization and search", func(t *testing.T) {
		s := NewStore(t.TempDir())
		pluginRec, err := s.Add(ExperienceRecord{
			Domain:   "tooling",
			Cue:      "安装插件失败时检查权限",
			Lesson:   "确保插件目录可写并清理缓存",
			Evidence: "修复本地插件加载错误",
		})
		if err != nil {
			t.Fatalf("Add pluginRec: %v", err)
		}
		deadlockRec, err := s.Add(ExperienceRecord{
			Domain:   "backend",
			Cue:      "高并发死锁排查",
			Lesson:   "统一加锁顺序避免并发死锁",
			Evidence: "压测无死锁",
		})
		if err != nil {
			t.Fatalf("Add deadlockRec: %v", err)
		}
		memRec, err := s.Add(ExperienceRecord{
			Domain:   "agent",
			Cue:      "跨会话记忆检索",
			Lesson:   "使用简洁的 cue 提高记忆命中率",
			Evidence: "检索准确率提升",
		})
		if err != nil {
			t.Fatalf("Add memRec: %v", err)
		}

		for _, tc := range []struct {
			query  string
			wantID string
		}{
			{"插件", pluginRec.ID},
			{"记忆", memRec.ID},
			{"并发死锁", deadlockRec.ID},
		} {
			res, err := s.Search(tc.query, "", 5)
			if err != nil {
				t.Fatalf("Search %q: %v", tc.query, err)
			}
			if len(res) != 1 || res[0].Record.ID != tc.wantID {
				t.Fatalf("Search %q: got %+v, want ID %s", tc.query, res, tc.wantID)
			}
		}
	})

	t.Run("word boundary matching and domain bonus", func(t *testing.T) {
		s := NewStore(t.TempDir())
		googleRec, err := s.Add(ExperienceRecord{
			Domain:   "cloud",
			Cue:      "Configure Google OAuth credentials",
			Lesson:   "Keep client secret out of repo",
			Evidence: "Passed validation check",
		})
		if err != nil {
			t.Fatalf("Add googleRec: %v", err)
		}
		goRec, err := s.Add(ExperienceRecord{
			Domain:   "go",
			Cue:      "Use Go modules cleanly",
			Lesson:   "Run go test before commit",
			Evidence: "All packages green",
		})
		if err != nil {
			t.Fatalf("Add goRec: %v", err)
		}

		// "go" must NOT match "google" or trigger domain bonus for "google" query.
		resGo, err := s.Search("go", "", 10)
		if err != nil {
			t.Fatalf("Search go: %v", err)
		}
		if len(resGo) != 1 || resGo[0].Record.ID != goRec.ID {
			t.Fatalf("expected only goRec for query 'go', got %+v", resGo)
		}

		// "id" must NOT match "valid" or "validation".
		resID, err := s.Search("id", "", 10)
		if err != nil {
			t.Fatalf("Search id: %v", err)
		}
		if len(resID) != 0 {
			t.Fatalf("expected 0 results for query 'id', got %+v", resID)
		}

		// "google" must NOT give domain bonus to domain "go".
		resGoogle, err := s.Search("google", "", 10)
		if err != nil {
			t.Fatalf("Search google: %v", err)
		}
		if len(resGoogle) != 1 || resGoogle[0].Record.ID != googleRec.ID {
			t.Fatalf("expected only googleRec for query 'google', got %+v", resGoogle)
		}

		// Single filtered domain must NOT add the constant +1.5 domain bonus.
		// goRec: cue token "go" (+3.0) + lesson token "go" (+2.0) + cue phrase "go" (+2.0) + lesson phrase "go" (+1.0) = 8.0.
		filtered, err := s.Search("go", "go", 10)
		if err != nil {
			t.Fatalf("Search go in domain go: %v", err)
		}
		if len(filtered) != 1 {
			t.Fatalf("expected 1 filtered result, got %d", len(filtered))
		}
		if filtered[0].Score != 8.0 {
			t.Fatalf("filtered single-domain score = %.2f, want 8.00 (no +1.5 constant bonus)", filtered[0].Score)
		}
	})

	t.Run("RFC3339Nano same-second ordering and RFC3339 fallback", func(t *testing.T) {
		root := t.TempDir()
		s := NewStore(root)
		r1, err := s.Add(ExperienceRecord{
			Domain:   "perf",
			Cue:      "First cue",
			Lesson:   "First lesson",
			Evidence: "First evidence",
		})
		if err != nil {
			t.Fatalf("Add r1: %v", err)
		}
		if _, err := time.Parse(time.RFC3339Nano, r1.CreatedAt); err != nil {
			t.Fatalf("CreatedAt %q is not valid RFC3339Nano: %v", r1.CreatedAt, err)
		}
		r2, err := s.Add(ExperienceRecord{
			Domain:   "perf",
			Cue:      "Second cue",
			Lesson:   "Second lesson",
			Evidence: "Second evidence",
		})
		if err != nil {
			t.Fatalf("Add r2: %v", err)
		}
		r3, err := s.Add(ExperienceRecord{
			Domain:   "perf",
			Cue:      "Third cue",
			Lesson:   "Third lesson",
			Evidence: "Third evidence",
		})
		if err != nil {
			t.Fatalf("Add r3: %v", err)
		}

		// Force same-second nanosecond timestamps plus an RFC3339 timestamp without nanos.
		setRecordTimestamps(t, filepath.Join(root, DomainDir("perf"), recordsFileName), map[string]string{
			r1.ID: "2026-01-01T12:00:00Z",
			r2.ID: "2026-01-01T12:00:00.250000000Z",
			r3.ID: "2026-01-01T12:00:00.750000000Z",
		})

		listed, err := s.ListDomain("perf")
		if err != nil {
			t.Fatalf("ListDomain: %v", err)
		}
		if len(listed) != 3 || listed[0].ID != r3.ID || listed[1].ID != r2.ID || listed[2].ID != r1.ID {
			t.Fatalf("unexpected same-second ordering: [%s, %s, %s]", listed[0].ID, listed[1].ID, listed[2].ID)
		}
	})

	t.Run("generateRecordID normalizes domain case and whitespace", func(t *testing.T) {
		id1 := generateRecordID("Backend", "Retry 429")
		id2 := generateRecordID("  backend  ", "  retry 429  ")
		if id1 != id2 {
			t.Fatalf("expected identical IDs for domain case/whitespace variants: %q != %q", id1, id2)
		}
	})

	t.Run("expanded secretPatterns", func(t *testing.T) {
		s := NewStore(t.TempDir())
		secrets := []struct {
			name string
			val  string
		}{
			{"sk-proj-", "sk-proj-1234567890_abcdefghij-1234"},
			{"sk-ant-", "sk-ant-1234567890_abcdefghij-1234"},
			{"gho_", "gho_1234567890abcdefghij1234"},
			{"ghs_", "ghs_1234567890abcdefghij1234"},
			{"github_pat_", "github_pat_1234567890_abcdefghij"},
		}
		for _, tc := range secrets {
			if _, err := s.Add(ExperienceRecord{
				Domain:   "sec",
				Cue:      "Avoid committing keys",
				Lesson:   "Use env vars instead of " + tc.val,
				Evidence: "Blocked by scanner",
			}); err == nil {
				t.Errorf("expected secret %s to be rejected", tc.name)
			}
		}
	})
}

func TestStoreSymlinkDomainEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	s := NewStore(root)

	linkPath := filepath.Join(root, DomainDir("escape"))
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlinks unavailable in this environment: %v", err)
	}

	rec := ExperienceRecord{
		Domain:   "escape",
		Cue:      "Try writing outside root",
		Lesson:   "Should be rejected",
		Evidence: "Blocked by symlink check",
	}
	if _, err := s.Add(rec); err == nil {
		t.Fatalf("expected Add to reject symlinked domain dir escaping root")
	}
	if _, err := s.Search("test", "escape", 5); err == nil {
		t.Fatalf("expected Search to reject symlinked domain dir escaping root")
	}
	if _, err := s.ListDomain("escape"); err == nil {
		t.Fatalf("expected ListDomain to reject symlinked domain dir escaping root")
	}
	if _, err := s.Forget("escape", "abc"); err == nil {
		t.Fatalf("expected Forget to reject symlinked domain dir escaping root")
	}
	if _, err := s.ForgetDomain("escape"); err == nil {
		t.Fatalf("expected ForgetDomain to reject symlinked domain dir escaping root")
	}
}

func TestStoreExpandedSecretsAndFields(t *testing.T) {
	s := NewStore(t.TempDir())
	secrets := []struct {
		name string
		val  string
	}{
		{"private key", "-----BEGIN RSA PRIVATE KEY-----"},
		{"slack", "xoxb-1234567890-abcdefghij"},
		{"gitlab", "glpat-1234567890_abcdefghij"},
		{"ghu_", "ghu_1234567890abcdefghij1234"},
		{"ghr_", "ghr_1234567890abcdefghij1234"},
		{"huggingface", "hf_1234567890abcdefghij1234"},
		{"stripe", "sk_live_" + "1234567890abcdefghij1234"},
	}
	for _, tc := range secrets {
		t.Run(tc.name+"_in_lesson", func(t *testing.T) {
			if _, err := s.Add(ExperienceRecord{
				Domain:   "sec",
				Cue:      "Avoid committing secrets",
				Lesson:   tc.val,
				Evidence: "Blocked by scanner",
			}); err == nil {
				t.Fatalf("expected secret %s in lesson to be rejected", tc.name)
			}
		})
	}

	if _, err := s.Add(ExperienceRecord{
		Domain:   "sec",
		Task:     "rotate " + "sk_live_" + "1234567890abcdefghij1234",
		Cue:      "Secret in task",
		Lesson:   "Should fail",
		Evidence: "Scanner test",
	}); err == nil {
		t.Fatalf("expected secret in task to be rejected")
	}

	if _, err := s.Add(ExperienceRecord{
		Domain:   "sec",
		Cue:      "Secret in tag",
		Lesson:   "Should fail",
		Evidence: "Scanner test",
		Tags:     []string{"safe", "hf_1234567890abcdefghij1234"},
	}); err == nil {
		t.Fatalf("expected secret in tag to be rejected")
	}
}

func TestStoreSizeCaps(t *testing.T) {
	s := NewStore(t.TempDir())
	valid := ExperienceRecord{
		Domain:   "limits",
		Cue:      "Normal cue",
		Lesson:   "Normal lesson",
		Evidence: "Normal evidence",
	}

	tooManyTags := make([]string, maxTagsCount+1)
	for i := range tooManyTags {
		tooManyTags[i] = "tag-" + string(rune('a'+i%26)) + string(rune('0'+i/26))
	}

	cases := []struct {
		name string
		rec  ExperienceRecord
	}{
		{"cue too long", func() ExperienceRecord { r := valid; r.Cue = strings.Repeat("c", maxCueRunes+1); return r }()},
		{"lesson too long", func() ExperienceRecord { r := valid; r.Lesson = strings.Repeat("l", maxBodyRunes+1); return r }()},
		{"evidence too long", func() ExperienceRecord { r := valid; r.Evidence = strings.Repeat("e", maxBodyRunes+1); return r }()},
		{"edits too long", func() ExperienceRecord { r := valid; r.Edits = strings.Repeat("d", maxBodyRunes+1); return r }()},
		{"task too long", func() ExperienceRecord { r := valid; r.Task = strings.Repeat("t", maxTaskRunes+1); return r }()},
		{"too many tags", func() ExperienceRecord { r := valid; r.Tags = tooManyTags; return r }()},
		{"tag too long", func() ExperienceRecord { r := valid; r.Tags = []string{strings.Repeat("g", maxTagRunes+1)}; return r }()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.Add(tc.rec); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	// Seed maxRecordsPerDomain records directly on disk, then verify new insert fails while upsert succeeds.
	root := t.TempDir()
	sCap := NewStore(root)
	dirPath := filepath.Join(root, DomainDir("capped"))
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	recs := make([]ExperienceRecord, maxRecordsPerDomain)
	for i := range recs {
		recs[i] = ExperienceRecord{
			ID:         generateRecordID("capped", strings.Repeat("x", 1)+string(rune(i))),
			Domain:     "capped",
			Cue:        "cue-" + string(rune(i/100+'0')) + string(rune((i/10)%10+'0')) + string(rune(i%10+'0')),
			Lesson:     "lesson",
			Evidence:   "evidence",
			Confidence: "medium",
			CreatedAt:  "2026-01-01T00:00:00Z",
			UpdatedAt:  "2026-01-01T00:00:00Z",
		}
	}
	recs[0].ID = "existing-001"
	recs[0].Cue = "existing cue"
	raw, err := json.Marshal(recs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, recordsFileName), raw, 0o644); err != nil {
		t.Fatalf("write records.json: %v", err)
	}

	if _, err := sCap.Add(ExperienceRecord{
		Domain:   "capped",
		Cue:      "one too many",
		Lesson:   "lesson",
		Evidence: "evidence",
	}); err == nil {
		t.Fatalf("expected error when exceeding max records per domain")
	}

	// Updating an existing record at the cap must still succeed.
	if _, err := sCap.Add(ExperienceRecord{
		ID:       "existing-001",
		Domain:   "capped",
		Cue:      "existing cue updated",
		Lesson:   "updated lesson",
		Evidence: "updated evidence",
	}); err != nil {
		t.Fatalf("expected upsert at cap to succeed, got: %v", err)
	}
}

func TestStoreMarkdownNewlineInjection(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	if _, err := s.Add(ExperienceRecord{
		Domain:   "ops",
		Task:     "line1\nline2\rline3",
		Cue:      "Check\r\n## FakeHeading\rCue",
		Lesson:   "Keep single-line headers safe",
		Evidence: "Verified rendered markdown",
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}

	expMD, err := os.ReadFile(filepath.Join(root, DomainDir("ops"), experienceFileName))
	if err != nil {
		t.Fatalf("ReadFile EXPERIENCE.md: %v", err)
	}
	expStr := string(expMD)
	if strings.Contains(expStr, "\n## FakeHeading") {
		t.Fatalf("EXPERIENCE.md contains injected heading:\n%s", expStr)
	}
	if !strings.Contains(expStr, "## Check ## FakeHeading Cue\n") {
		t.Fatalf("EXPERIENCE.md did not collapse cue newlines:\n%s", expStr)
	}
	if !strings.Contains(expStr, "- **task**: line1 line2 line3\n") {
		t.Fatalf("EXPERIENCE.md did not collapse task newlines:\n%s", expStr)
	}

	idxMD, err := os.ReadFile(filepath.Join(root, indexFileName))
	if err != nil {
		t.Fatalf("ReadFile INDEX.md: %v", err)
	}
	idxStr := string(idxMD)
	if strings.Contains(idxStr, "\n## FakeHeading") {
		t.Fatalf("INDEX.md contains injected heading:\n%s", idxStr)
	}

	// Verify Domain newline collapsing directly (control chars cannot appear in Windows directory names).
	rec := ExperienceRecord{
		ID:         "id1",
		Domain:     "ops\r\n# Injected",
		Cue:        "c1\nr2",
		Task:       "t1\r\nt2",
		Lesson:     "l",
		Evidence:   "e",
		Confidence: "medium",
		UpdatedAt:  "2026-01-01T00:00:00Z",
	}
	renderedExp := renderExperienceMD(rec.Domain, []ExperienceRecord{rec})
	if strings.Contains(renderedExp, "\n# Injected") || !strings.Contains(renderedExp, "# Experience — ops # Injected\n") {
		t.Fatalf("renderExperienceMD did not collapse domain newlines:\n%s", renderedExp)
	}
	renderedIdx := renderIndexMD([]domainBucket{{dirName: "ops", domain: rec.Domain, records: []ExperienceRecord{rec}}})
	if strings.Contains(renderedIdx, "\n# Injected") || !strings.Contains(renderedIdx, "## ops # Injected\n") {
		t.Fatalf("renderIndexMD did not collapse domain newlines:\n%s", renderedIdx)
	}
}

func TestStoreSearchWithOptions(t *testing.T) {
	s := NewStore(t.TempDir())
	rHigh, err := s.Add(ExperienceRecord{
		Domain:     "backend",
		Cue:        "Cache stampede prevention",
		Lesson:     "Use singleflight",
		Evidence:   "Cut DB spikes",
		Confidence: "high",
		Tags:       []string{"cache", "perf"},
	})
	if err != nil {
		t.Fatalf("Add rHigh: %v", err)
	}
	rMed, err := s.Add(ExperienceRecord{
		Domain:     "backend",
		Cue:        "Cache key versioning",
		Lesson:     "Include schema hash",
		Evidence:   "Zero stale reads",
		Confidence: "medium",
		Tags:       []string{"CACHE"},
	})
	if err != nil {
		t.Fatalf("Add rMed: %v", err)
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:     "backend",
		Cue:        "Cache warm script",
		Lesson:     "Warm top routes",
		Evidence:   "Minor improvement",
		Confidence: "low",
		Tags:       []string{"ops"},
	}); err != nil {
		t.Fatalf("Add rLow: %v", err)
	}

	// Filter by tag (case-insensitive) and min confidence high.
	res, err := s.SearchWithOptions(SearchOptions{
		Query:         "cache",
		Tag:           "CaChE",
		MinConfidence: "high",
	})
	if err != nil {
		t.Fatalf("SearchWithOptions: %v", err)
	}
	if len(res) != 1 || res[0].Record.ID != rHigh.ID {
		t.Fatalf("expected only rHigh, got %+v", res)
	}

	// Empty query with min confidence medium returns high + medium (2 records).
	medUp, err := s.SearchWithOptions(SearchOptions{
		Tag:           "cache",
		MinConfidence: "medium",
	})
	if err != nil {
		t.Fatalf("SearchWithOptions medUp: %v", err)
	}
	if len(medUp) != 2 {
		t.Fatalf("expected 2 records for tag=cache min=medium, got %d (%+v)", len(medUp), medUp)
	}
	ids := map[string]bool{medUp[0].Record.ID: true, medUp[1].Record.ID: true}
	if !ids[rHigh.ID] || !ids[rMed.ID] {
		t.Fatalf("unexpected records returned: %+v", medUp)
	}

	// Invalid MinConfidence must error.
	if _, err := s.SearchWithOptions(SearchOptions{MinConfidence: "bogus"}); err == nil {
		t.Fatalf("expected error for invalid MinConfidence")
	}
}

func TestStoreStatsAndForgetDomain(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)

	empty, err := s.Stats()
	if err != nil {
		t.Fatalf("Stats empty: %v", err)
	}
	if empty.DomainCount != 0 || empty.TotalRecords != 0 || empty.Domains == nil || len(empty.Domains) != 0 {
		t.Fatalf("unexpected empty stats: %+v", empty)
	}

	if _, err := s.Add(ExperienceRecord{
		Domain:     "alpha",
		Cue:        "a1",
		Lesson:     "l1",
		Evidence:   "e1",
		Confidence: "high",
	}); err != nil {
		t.Fatalf("Add a1: %v", err)
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:     "alpha",
		Cue:        "a2",
		Lesson:     "l2",
		Evidence:   "e2",
		Confidence: "low",
	}); err != nil {
		t.Fatalf("Add a2: %v", err)
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:     "beta",
		Cue:        "b1",
		Lesson:     "l3",
		Evidence:   "e3",
		Confidence: "medium",
	}); err != nil {
		t.Fatalf("Add b1: %v", err)
	}

	stats, err := s.Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.DomainCount != 2 || stats.TotalRecords != 3 {
		t.Fatalf("unexpected counts: %+v", stats)
	}
	if stats.ByConfidence["high"] != 1 || stats.ByConfidence["medium"] != 1 || stats.ByConfidence["low"] != 1 {
		t.Fatalf("unexpected ByConfidence: %+v", stats.ByConfidence)
	}
	if len(stats.Domains) != 2 || stats.Domains[0].Domain != "alpha" || stats.Domains[1].Domain != "beta" {
		t.Fatalf("unexpected Domains: %+v", stats.Domains)
	}

	n, err := s.ForgetDomain("alpha")
	if err != nil || n != 2 {
		t.Fatalf("ForgetDomain alpha: n=%d err=%v, want 2, nil", n, err)
	}
	n2, err := s.ForgetDomain("alpha")
	if err != nil || n2 != 0 {
		t.Fatalf("ForgetDomain alpha again: n=%d err=%v, want 0, nil", n2, err)
	}
	if _, err := os.Stat(filepath.Join(root, DomainDir("alpha"))); !os.IsNotExist(err) {
		t.Fatalf("expected alpha dir removed, stat err=%v", err)
	}
	idxMD, err := os.ReadFile(filepath.Join(root, indexFileName))
	if err != nil {
		t.Fatalf("ReadFile INDEX.md: %v", err)
	}
	if strings.Contains(string(idxMD), "## alpha") || !strings.Contains(string(idxMD), "## beta") {
		t.Fatalf("unexpected INDEX.md after ForgetDomain:\n%s", string(idxMD))
	}
}

func setRecordTimestamps(t *testing.T, path string, updates map[string]string) {
	t.Helper()
	recs, err := readRecordsFile(path)
	if err != nil {
		t.Fatalf("readRecordsFile %s: %v", path, err)
	}
	for i := range recs {
		if ts, ok := updates[recs[i].ID]; ok {
			recs[i].UpdatedAt = ts
		}
	}
	raw, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}
