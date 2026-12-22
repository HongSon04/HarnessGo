package exp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	recordsFileName    = "records.json"
	experienceFileName = "EXPERIENCE.md"
	indexFileName      = "INDEX.md"

	defaultSearchLimit  = 10
	maxSearchLimit      = 50
	maxCueRunes         = 500
	maxBodyRunes        = 8192
	maxTaskRunes        = 200
	maxTagsCount        = 20
	maxTagRunes         = 64
	maxRecordsPerDomain = 1000
)

var (
	utf8BOM = []byte{0xEF, 0xBB, 0xBF}

	rawSepSplitRe = regexp.MustCompile(`[/\\]`)

	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`sk-(?:proj|ant)-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`),
		regexp.MustCompile(`gh[opurs]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
		regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`hf_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`sk_live_[A-Za-z0-9]{20,}`),
	}
)

// ExperienceRecord is one persistent, cross-session lesson stored in the
// experience library.
type ExperienceRecord struct {
	ID         string   `json:"id"`
	Domain     string   `json:"domain"`
	Task       string   `json:"task,omitempty"`
	Cue        string   `json:"cue"`
	Lesson     string   `json:"lesson"`
	Evidence   string   `json:"evidence"`
	Confidence string   `json:"confidence"`
	Tags       []string `json:"tags,omitempty"`
	Edits      string   `json:"edits,omitempty"`
	CreatedAt  string   `json:"created_at"`
	UpdatedAt  string   `json:"updated_at"`
}

// SearchResult pairs a matched ExperienceRecord with its relevance score.
type SearchResult struct {
	Record ExperienceRecord `json:"record"`
	Score  float64          `json:"score"`
}

// SearchOptions configures filtered searching across the experience library.
type SearchOptions struct {
	Query         string `json:"query,omitempty"`
	Domain        string `json:"domain,omitempty"`
	Tag           string `json:"tag,omitempty"`
	MinConfidence string `json:"min_confidence,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// StoreStats summarizes overall counts and domain metadata for a Store.
type StoreStats struct {
	DomainCount  int             `json:"domain_count"`
	TotalRecords int             `json:"total_records"`
	ByConfidence map[string]int  `json:"by_confidence"`
	Domains      []DomainSummary `json:"domains"`
}

// DomainSummary summarizes one domain stored in the experience library.
type DomainSummary struct {
	Domain    string   `json:"domain"`
	Count     int      `json:"count"`
	UpdatedAt string   `json:"updated_at"`
	TopCues   []string `json:"top_cues"`
}

// Store is a thread-safe, persistent, cross-session experience library rooted
// at Root.
//
// Layout:
//
//	<root>/INDEX.md
//	<root>/<domainDir>/records.json
//	<root>/<domainDir>/EXPERIENCE.md
type Store struct {
	Root string
	mu   sync.Mutex
}

// NewStore creates a Store backed by root.
func NewStore(root string) *Store {
	return &Store{Root: root}
}

// Add validates, deduplicates (upsert by matching ID or case-insensitive Cue
// within the domain), and persists rec. It regenerates both the domain's
// EXPERIENCE.md and the root INDEX.md.
func (s *Store) Add(rec ExperienceRecord) (ExperienceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec.ID = strings.TrimSpace(rec.ID)
	rec.Domain = strings.TrimSpace(rec.Domain)
	rec.Task = strings.TrimSpace(rec.Task)
	rec.Cue = strings.TrimSpace(rec.Cue)
	rec.Lesson = strings.TrimSpace(rec.Lesson)
	rec.Evidence = strings.TrimSpace(rec.Evidence)
	rec.Edits = strings.TrimSpace(rec.Edits)

	dirName, dirPath, err := s.resolveDomainDir(rec.Domain)
	if err != nil {
		return ExperienceRecord{}, err
	}
	if rec.Cue == "" {
		return ExperienceRecord{}, errors.New("cue is required")
	}
	if rec.Lesson == "" {
		return ExperienceRecord{}, errors.New("lesson is required")
	}
	if rec.Evidence == "" {
		return ExperienceRecord{}, errors.New("evidence is required")
	}

	if utf8.RuneCountInString(rec.Cue) > maxCueRunes {
		return ExperienceRecord{}, fmt.Errorf("cue exceeds maximum length of %d characters", maxCueRunes)
	}
	if utf8.RuneCountInString(rec.Lesson) > maxBodyRunes {
		return ExperienceRecord{}, fmt.Errorf("lesson exceeds maximum length of %d characters", maxBodyRunes)
	}
	if utf8.RuneCountInString(rec.Evidence) > maxBodyRunes {
		return ExperienceRecord{}, fmt.Errorf("evidence exceeds maximum length of %d characters", maxBodyRunes)
	}
	if utf8.RuneCountInString(rec.Edits) > maxBodyRunes {
		return ExperienceRecord{}, fmt.Errorf("edits exceeds maximum length of %d characters", maxBodyRunes)
	}
	if utf8.RuneCountInString(rec.Task) > maxTaskRunes {
		return ExperienceRecord{}, fmt.Errorf("task exceeds maximum length of %d characters", maxTaskRunes)
	}

	if err := rejectSecrets("task", rec.Task); err != nil {
		return ExperienceRecord{}, err
	}
	if err := rejectSecrets("cue", rec.Cue); err != nil {
		return ExperienceRecord{}, err
	}
	if err := rejectSecrets("lesson", rec.Lesson); err != nil {
		return ExperienceRecord{}, err
	}
	if err := rejectSecrets("evidence", rec.Evidence); err != nil {
		return ExperienceRecord{}, err
	}
	if err := rejectSecrets("edits", rec.Edits); err != nil {
		return ExperienceRecord{}, err
	}

	conf, err := normalizeConfidence(rec.Confidence)
	if err != nil {
		return ExperienceRecord{}, err
	}
	rec.Confidence = conf
	rec.Tags = normalizeTags(rec.Tags)
	if len(rec.Tags) > maxTagsCount {
		return ExperienceRecord{}, fmt.Errorf("tags exceeds maximum count of %d items", maxTagsCount)
	}
	for _, tag := range rec.Tags {
		if utf8.RuneCountInString(tag) > maxTagRunes {
			return ExperienceRecord{}, fmt.Errorf("tag exceeds maximum length of %d characters", maxTagRunes)
		}
		if err := rejectSecrets("tag", tag); err != nil {
			return ExperienceRecord{}, err
		}
	}

	if rec.ID == "" {
		rec.ID = generateRecordID(rec.Domain, rec.Cue)
	}

	records, err := readRecordsFile(filepath.Join(dirPath, recordsFileName))
	if err != nil {
		return ExperienceRecord{}, err
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	matchIdx := -1
	for i, existing := range records {
		if existing.ID == rec.ID || strings.EqualFold(strings.TrimSpace(existing.Cue), rec.Cue) {
			matchIdx = i
			break
		}
	}

	if matchIdx >= 0 {
		existing := records[matchIdx]
		rec.ID = existing.ID
		if strings.TrimSpace(existing.CreatedAt) != "" {
			rec.CreatedAt = existing.CreatedAt
		} else {
			rec.CreatedAt = now
		}
		rec.UpdatedAt = now
		records[matchIdx] = rec
	} else {
		if len(records) >= maxRecordsPerDomain {
			return ExperienceRecord{}, fmt.Errorf("domain %q exceeds maximum limit of %d records", rec.Domain, maxRecordsPerDomain)
		}
		rec.CreatedAt = now
		rec.UpdatedAt = now
		records = append(records, rec)
	}

	sortRecordsByUpdatedDesc(records)

	if err := s.writeDomainFiles(dirName, dirPath, rec.Domain, records); err != nil {
		return ExperienceRecord{}, err
	}
	if err := s.rebuildIndexLocked(); err != nil {
		return ExperienceRecord{}, err
	}
	return rec, nil
}

// Search searches records in domain (or across all domains if domain is empty)
// and returns up to limit results.
func (s *Store) Search(query, domain string, limit int) ([]SearchResult, error) {
	return s.SearchWithOptions(SearchOptions{
		Query:  query,
		Domain: domain,
		Limit:  limit,
	})
}

// SearchWithOptions searches records applying optional domain, tag, and
// minimum confidence filters.
func (s *Store) SearchWithOptions(opts SearchOptions) ([]SearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	} else if limit > maxSearchLimit {
		limit = maxSearchLimit
	}

	var minConfRank int
	if strings.TrimSpace(opts.MinConfidence) != "" {
		normConf, err := normalizeConfidence(opts.MinConfidence)
		if err != nil {
			return nil, err
		}
		minConfRank = confidenceRank(normConf)
	}
	filterTag := strings.ToLower(strings.TrimSpace(opts.Tag))

	trimmedDomain := strings.TrimSpace(opts.Domain)
	var targetDirName string
	var records []ExperienceRecord

	if trimmedDomain != "" {
		dirName, dirPath, err := s.resolveDomainDir(trimmedDomain)
		if err != nil {
			return nil, err
		}
		targetDirName = dirName
		recs, err := readRecordsFile(filepath.Join(dirPath, recordsFileName))
		if err != nil {
			return nil, err
		}
		records = recs
	} else {
		all, err := s.readAllDomainRecordsLocked()
		if err != nil {
			return nil, err
		}
		for _, entry := range all {
			records = append(records, entry.records...)
		}
	}

	if filterTag != "" || minConfRank > 0 {
		filtered := make([]ExperienceRecord, 0, len(records))
		for _, rec := range records {
			if minConfRank > 0 && confidenceRank(rec.Confidence) < minConfRank {
				continue
			}
			if filterTag != "" && !recordHasTag(rec, filterTag) {
				continue
			}
			filtered = append(filtered, rec)
		}
		records = filtered
	}

	qNorm := strings.ToLower(strings.TrimSpace(opts.Query))
	if qNorm == "" {
		sortRecordsByUpdatedDesc(records)
		results := make([]SearchResult, 0, minInt(limit, len(records)))
		for i := 0; i < len(records) && i < limit; i++ {
			results = append(results, SearchResult{
				Record: records[i],
				Score:  1.0,
			})
		}
		return results, nil
	}

	tokens := tokenize(qNorm)
	results := make([]SearchResult, 0)
	for _, rec := range records {
		score := scoreRecord(rec, qNorm, tokens, targetDirName)
		if score > 0 {
			results = append(results, SearchResult{
				Record: rec,
				Score:  score,
			})
		}
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score != results[j].Score {
			return results[i].Score > results[j].Score
		}
		if cmp := compareTimestampsDesc(results[i].Record.UpdatedAt, results[j].Record.UpdatedAt); cmp != 0 {
			return cmp < 0
		}
		return results[i].Record.ID < results[j].Record.ID
	})

	if len(results) > limit {
		results = results[:limit]
	}
	return results, nil
}

// Stats returns aggregate statistics across all domains in the store.
func (s *Store) Stats() (StoreStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	buckets, err := s.readAllDomainRecordsLocked()
	if err != nil {
		return StoreStats{}, err
	}
	byConf := map[string]int{
		"high":   0,
		"medium": 0,
		"low":    0,
	}
	total := 0
	for _, b := range buckets {
		total += len(b.records)
		for _, rec := range b.records {
			c := strings.ToLower(strings.TrimSpace(rec.Confidence))
			switch c {
			case "high", "medium", "low":
				byConf[c]++
			default:
				byConf["medium"]++
			}
		}
	}
	return StoreStats{
		DomainCount:  len(buckets),
		TotalRecords: total,
		ByConfidence: byConf,
		Domains:      buildDomainSummaries(buckets),
	}, nil
}

// ListDomains returns summaries for all non-empty domains, sorted by domain
// name. It returns a non-nil empty slice when the store is empty or missing.
func (s *Store) ListDomains() ([]DomainSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.listDomainsLocked()
}

// ListDomain returns all records in domain sorted by UpdatedAt descending. It
// returns a non-nil empty slice when the domain has no records or does not
// exist yet.
func (s *Store) ListDomain(domain string) ([]ExperienceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, dirPath, err := s.resolveDomainDir(domain)
	if err != nil {
		return nil, err
	}
	records, err := readRecordsFile(filepath.Join(dirPath, recordsFileName))
	if err != nil {
		return nil, err
	}
	sortRecordsByUpdatedDesc(records)
	if records == nil {
		return []ExperienceRecord{}, nil
	}
	return records, nil
}

// Forget removes the record with the given id from domain, rewrites the domain
// files (or removes the domain directory cleanly if empty), and regenerates
// INDEX.md. It returns true when a record was removed.
func (s *Store) Forget(domain, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dirName, dirPath, err := s.resolveDomainDir(domain)
	if err != nil {
		return false, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false, errors.New("id is required")
	}

	recordsPath := filepath.Join(dirPath, recordsFileName)
	records, err := readRecordsFile(recordsPath)
	if err != nil {
		return false, err
	}
	if len(records) == 0 {
		return false, nil
	}

	kept := make([]ExperienceRecord, 0, len(records))
	removed := false
	for _, rec := range records {
		if rec.ID == id {
			removed = true
			continue
		}
		kept = append(kept, rec)
	}
	if !removed {
		return false, nil
	}

	if len(kept) == 0 {
		if err := removeIfExists(recordsPath); err != nil {
			return false, err
		}
		if err := removeIfExists(filepath.Join(dirPath, experienceFileName)); err != nil {
			return false, err
		}
		if err := os.Remove(dirPath); err != nil && !os.IsNotExist(err) {
			// Leave directory if it contains unrelated files (e.g. legacy Library entries).
			if entries, readErr := os.ReadDir(dirPath); readErr != nil || len(entries) == 0 {
				return false, err
			}
		}
	} else {
		sortRecordsByUpdatedDesc(kept)
		displayDomain := kept[0].Domain
		if strings.TrimSpace(displayDomain) == "" {
			displayDomain = strings.TrimSpace(domain)
		}
		if err := s.writeDomainFiles(dirName, dirPath, displayDomain, kept); err != nil {
			return false, err
		}
	}

	if err := s.rebuildIndexLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// ForgetDomain removes all records in domain, cleans up the domain directory
// when empty, and regenerates INDEX.md. It returns the number of removed
// records.
func (s *Store) ForgetDomain(domain string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, dirPath, err := s.resolveDomainDir(domain)
	if err != nil {
		return 0, err
	}

	recordsPath := filepath.Join(dirPath, recordsFileName)
	records, err := readRecordsFile(recordsPath)
	if err != nil {
		return 0, err
	}
	if len(records) == 0 {
		return 0, nil
	}

	if err := removeIfExists(recordsPath); err != nil {
		return 0, err
	}
	if err := removeIfExists(filepath.Join(dirPath, experienceFileName)); err != nil {
		return 0, err
	}
	if err := os.Remove(dirPath); err != nil && !os.IsNotExist(err) {
		if entries, readErr := os.ReadDir(dirPath); readErr != nil || len(entries) == 0 {
			return 0, err
		}
	}
	if err := s.rebuildIndexLocked(); err != nil {
		return 0, err
	}
	return len(records), nil
}

type domainBucket struct {
	dirName string
	domain  string
	records []ExperienceRecord
}

func (s *Store) resolveDomainDir(rawDomain string) (string, string, error) {
	root := strings.TrimSpace(s.Root)
	if root == "" {
		return "", "", errors.New("store root is required")
	}

	trimmed := strings.TrimSpace(rawDomain)
	if trimmed == "" {
		return "", "", errors.New("domain is required")
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", "", fmt.Errorf("invalid domain %q: contains null byte", rawDomain)
	}
	if trimmed == "." || trimmed == ".." {
		return "", "", fmt.Errorf("invalid domain %q", rawDomain)
	}
	if filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) {
		return "", "", fmt.Errorf("invalid domain %q: path must not be absolute", rawDomain)
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", "", fmt.Errorf("resolve store root: %w", err)
	}

	if strings.ContainsAny(trimmed, `/\`) {
		segments := rawSepSplitRe.Split(trimmed, -1)
		for _, seg := range segments {
			seg = strings.TrimSpace(seg)
			if seg == "" || seg == "." || seg == ".." {
				return "", "", fmt.Errorf("invalid domain %q: unsafe path segment", rawDomain)
			}
		}
		rawJoined := filepath.Join(absRoot, trimmed)
		if !isStrictSubpath(absRoot, rawJoined) {
			return "", "", fmt.Errorf("invalid domain %q: escapes store root", rawDomain)
		}
	}

	dirName := DomainDir(trimmed)
	if dirName == "" || dirName == "." || dirName == ".." || strings.ContainsAny(dirName, `/\`) {
		return "", "", fmt.Errorf("invalid domain %q", rawDomain)
	}

	absDir, err := filepath.Abs(filepath.Join(absRoot, dirName))
	if err != nil {
		return "", "", fmt.Errorf("resolve domain dir: %w", err)
	}
	if !isStrictSubpath(absRoot, absDir) {
		return "", "", fmt.Errorf("invalid domain %q: escapes store root", rawDomain)
	}

	realRoot, err := evalExistingSymlinks(absRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve store root symlinks: %w", err)
	}
	if fi, err := os.Lstat(absDir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		realDir, err := filepath.EvalSymlinks(absDir)
		if err != nil {
			return "", "", fmt.Errorf("invalid domain %q: symlink target cannot be resolved: %w", rawDomain, err)
		}
		if !isStrictSubpath(realRoot, realDir) {
			return "", "", fmt.Errorf("invalid domain %q: escapes store root", rawDomain)
		}
	} else {
		realDir, err := evalExistingSymlinks(absDir)
		if err != nil {
			return "", "", fmt.Errorf("resolve domain dir symlinks: %w", err)
		}
		if !isStrictSubpath(realRoot, realDir) {
			return "", "", fmt.Errorf("invalid domain %q: escapes store root", rawDomain)
		}
	}

	return dirName, absDir, nil
}

func evalExistingSymlinks(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	var missing []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				real = filepath.Join(real, missing[i])
			}
			return real, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
	}
}

func isStrictSubpath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	if filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func rejectSecrets(field, value string) error {
	if value == "" {
		return nil
	}
	for _, re := range secretPatterns {
		if re.MatchString(value) {
			return fmt.Errorf("potential secret detected in %s", field)
		}
	}
	return nil
}

func confidenceRank(c string) int {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "high":
		return 3
	case "low":
		return 1
	default:
		return 2
	}
}

func recordHasTag(rec ExperienceRecord, tagLower string) bool {
	for _, t := range rec.Tags {
		if strings.ToLower(strings.TrimSpace(t)) == tagLower {
			return true
		}
	}
	return false
}

func singleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func normalizeConfidence(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	if c == "" {
		return "medium", nil
	}
	switch c {
	case "high", "medium", "low":
		return c, nil
	default:
		return "", fmt.Errorf("invalid confidence %q: must be high, medium, or low", raw)
	}
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		key := strings.ToLower(tag)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, tag)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func generateRecordID(domain, cue string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(domain)) + "|" + strings.ToLower(strings.TrimSpace(cue))))
	return hex.EncodeToString(sum[:])[:12]
}

func readRecordsFile(path string) ([]ExperienceRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []ExperienceRecord{}, nil
		}
		return nil, err
	}
	data = bytes.TrimPrefix(data, utf8BOM)
	if len(bytes.TrimSpace(data)) == 0 {
		return []ExperienceRecord{}, nil
	}
	var records []ExperienceRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if records == nil {
		return []ExperienceRecord{}, nil
	}
	return records, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data = bytes.TrimPrefix(data, utf8BOM)

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpPath)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

func (s *Store) writeDomainFiles(dirName, dirPath, domain string, records []ExperienceRecord) error {
	_ = dirName
	payload, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("encode records: %w", err)
	}
	payload = append(payload, '\n')
	if err := writeFileAtomic(filepath.Join(dirPath, recordsFileName), payload); err != nil {
		return err
	}
	md := renderExperienceMD(domain, records)
	return writeFileAtomic(filepath.Join(dirPath, experienceFileName), []byte(md))
}

func (s *Store) readAllDomainRecordsLocked() ([]domainBucket, error) {
	entries, err := os.ReadDir(s.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return []domainBucket{}, nil
		}
		return nil, err
	}

	buckets := make([]domainBucket, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		recPath := filepath.Join(s.Root, dirName, recordsFileName)
		if _, err := os.Stat(recPath); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		records, err := readRecordsFile(recPath)
		if err != nil {
			return nil, err
		}
		if len(records) == 0 {
			continue
		}
		sortRecordsByUpdatedDesc(records)
		displayDomain := strings.TrimSpace(records[0].Domain)
		if displayDomain == "" {
			displayDomain = dirName
		}
		buckets = append(buckets, domainBucket{
			dirName: dirName,
			domain:  displayDomain,
			records: records,
		})
	}
	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].domain < buckets[j].domain
	})
	return buckets, nil
}

func (s *Store) listDomainsLocked() ([]DomainSummary, error) {
	buckets, err := s.readAllDomainRecordsLocked()
	if err != nil {
		return nil, err
	}
	return buildDomainSummaries(buckets), nil
}

func buildDomainSummaries(buckets []domainBucket) []DomainSummary {
	summaries := make([]DomainSummary, 0, len(buckets))
	for _, b := range buckets {
		topCues := make([]string, 0, 3)
		for _, rec := range b.records {
			cue := strings.TrimSpace(rec.Cue)
			if cue == "" {
				continue
			}
			topCues = append(topCues, cue)
			if len(topCues) == 3 {
				break
			}
		}
		summaries = append(summaries, DomainSummary{
			Domain:    b.domain,
			Count:     len(b.records),
			UpdatedAt: b.records[0].UpdatedAt,
			TopCues:   topCues,
		})
	}
	return summaries
}

func (s *Store) rebuildIndexLocked() error {
	if strings.TrimSpace(s.Root) == "" {
		return errors.New("store root is required")
	}
	buckets, err := s.readAllDomainRecordsLocked()
	if err != nil {
		return err
	}
	md := renderIndexMD(buckets)
	return writeFileAtomic(filepath.Join(s.Root, indexFileName), []byte(md))
}

func renderExperienceMD(domain string, records []ExperienceRecord) string {
	var b strings.Builder
	b.WriteString("# Experience — ")
	b.WriteString(singleLine(domain))
	b.WriteString("\n\n")
	if len(records) == 0 {
		b.WriteString("_(empty)_\n")
		return b.String()
	}
	b.WriteString(fmt.Sprintf("- records: %d\n", len(records)))
	b.WriteString(fmt.Sprintf("- updated_at: %s\n\n", records[0].UpdatedAt))

	for _, rec := range records {
		b.WriteString("## ")
		b.WriteString(singleLine(rec.Cue))
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("- **id**: `%s`\n", rec.ID))
		b.WriteString(fmt.Sprintf("- **confidence**: %s\n", rec.Confidence))
		b.WriteString(fmt.Sprintf("- **updated_at**: %s\n", rec.UpdatedAt))
		if rec.Task != "" {
			b.WriteString(fmt.Sprintf("- **task**: %s\n", singleLine(rec.Task)))
		}
		if len(rec.Tags) > 0 {
			b.WriteString(fmt.Sprintf("- **tags**: %s\n", strings.Join(rec.Tags, ", ")))
		}
		b.WriteString(fmt.Sprintf("- **lesson**: %s\n", rec.Lesson))
		b.WriteString(fmt.Sprintf("- **evidence**: %s\n", rec.Evidence))
		if rec.Edits != "" {
			b.WriteString(fmt.Sprintf("- **edits**: %s\n", rec.Edits))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func renderIndexMD(buckets []domainBucket) string {
	totalRecords := 0
	for _, b := range buckets {
		totalRecords += len(b.records)
	}

	var out strings.Builder
	out.WriteString("# Experience Library Index\n\n")
	out.WriteString(fmt.Sprintf("- domains: %d\n", len(buckets)))
	out.WriteString(fmt.Sprintf("- records: %d\n\n", totalRecords))

	if len(buckets) == 0 {
		out.WriteString("_(empty — no experience records yet)_\n")
		return out.String()
	}

	for _, b := range buckets {
		out.WriteString("## ")
		out.WriteString(singleLine(b.domain))
		out.WriteString("\n\n")
		out.WriteString(fmt.Sprintf("- records: %d\n", len(b.records)))
		out.WriteString(fmt.Sprintf("- updated_at: %s\n", b.records[0].UpdatedAt))
		out.WriteString(fmt.Sprintf("- file: `%s/%s`\n", b.dirName, experienceFileName))
		cues := make([]string, 0, 3)
		for _, rec := range b.records {
			if c := singleLine(rec.Cue); c != "" {
				cues = append(cues, c)
				if len(cues) == 3 {
					break
				}
			}
		}
		if len(cues) > 0 {
			out.WriteString("- top_cues:\n")
			for _, cue := range cues {
				out.WriteString("  - ")
				out.WriteString(cue)
				out.WriteString("\n")
			}
		}
		out.WriteString("\n")
	}
	return out.String()
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func hasCJKRune(s string) bool {
	for _, r := range s {
		if isCJKRune(r) {
			return true
		}
	}
	return false
}

func isWordChar(r rune) bool {
	if isCJKRune(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func isWordBoundary(s string, idx int, before bool) bool {
	if before {
		if idx <= 0 {
			return true
		}
		r, _ := utf8.DecodeLastRuneInString(s[:idx])
		return !isWordChar(r)
	}
	if idx >= len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[idx:])
	return !isWordChar(r)
}

func containsMatch(text, tok string) bool {
	if text == "" || tok == "" {
		return false
	}
	if hasCJKRune(tok) {
		return strings.Contains(text, tok)
	}
	offset := 0
	for {
		idx := strings.Index(text[offset:], tok)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(tok)
		if isWordBoundary(text, start, true) && isWordBoundary(text, end, false) {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		offset = start + size
	}
}

func tokenize(s string) []string {
	s = strings.ToLower(s)
	var tokens []string
	seen := make(map[string]struct{})
	var cur strings.Builder
	var cjk []rune

	add := func(tok string) {
		if tok == "" {
			return
		}
		if _, exists := seen[tok]; exists {
			return
		}
		seen[tok] = struct{}{}
		tokens = append(tokens, tok)
	}

	flushWord := func() {
		if cur.Len() == 0 {
			return
		}
		tok := strings.Trim(cur.String(), "_-")
		cur.Reset()
		if utf8.RuneCountInString(tok) < 2 {
			return
		}
		add(tok)
	}

	flushCJK := func() {
		if len(cjk) == 0 {
			return
		}
		if len(cjk) == 1 {
			add(string(cjk))
		} else {
			for i := 0; i < len(cjk)-1; i++ {
				add(string(cjk[i : i+2]))
			}
		}
		cjk = cjk[:0]
	}

	for _, r := range s {
		if isCJKRune(r) {
			flushWord()
			cjk = append(cjk, r)
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			flushCJK()
			cur.WriteRune(r)
		} else {
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func scoreRecord(rec ExperienceRecord, qNorm string, tokens []string, targetDirName string) float64 {
	cueL := strings.ToLower(rec.Cue)
	lessonL := strings.ToLower(rec.Lesson)
	taskL := strings.ToLower(rec.Task)
	evidenceL := strings.ToLower(rec.Evidence)
	tagsL := strings.ToLower(strings.Join(rec.Tags, " "))
	domainL := strings.ToLower(strings.TrimSpace(rec.Domain))

	var score float64
	for _, tok := range tokens {
		if containsMatch(cueL, tok) {
			score += 3.0
		}
		if tagsL != "" && containsMatch(tagsL, tok) {
			score += 2.5
		}
		if containsMatch(lessonL, tok) {
			score += 2.0
		}
		if taskL != "" && containsMatch(taskL, tok) {
			score += 1.5
		}
		if containsMatch(evidenceL, tok) {
			score += 1.0
		}
	}

	if qNorm != "" {
		if containsMatch(cueL, qNorm) {
			score += 2.0
		}
		if containsMatch(lessonL, qNorm) {
			score += 1.0
		}
	}

	if targetDirName == "" && domainL != "" && qNorm != "" && (qNorm == domainL || containsMatch(qNorm, domainL)) {
		score += 1.5
	}

	if score == 0 {
		return 0
	}

	switch strings.ToLower(strings.TrimSpace(rec.Confidence)) {
	case "high":
		score *= 1.2
	case "low":
		score *= 0.85
	default:
		score *= 1.0
	}
	return score
}

func sortRecordsByUpdatedDesc(records []ExperienceRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		if cmp := compareTimestampsDesc(records[i].UpdatedAt, records[j].UpdatedAt); cmp != 0 {
			return cmp < 0
		}
		return records[i].ID < records[j].ID
	})
}

func parseTimestamp(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, s)
}

func compareTimestampsDesc(a, b string) int {
	ta, errA := parseTimestamp(a)
	tb, errB := parseTimestamp(b)
	if errA == nil && errB == nil {
		if ta.After(tb) {
			return -1
		}
		if ta.Before(tb) {
			return 1
		}
		return 0
	}
	if a > b {
		return -1
	}
	if a < b {
		return 1
	}
	return 0
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
