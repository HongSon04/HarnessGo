package exp

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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

	defaultSearchLimit      = 10
	maxSearchLimit          = 50
	defaultSimilarThreshold = 0.65
	defaultSimilarLimit     = 5
	maxCueRunes             = 500
	maxBodyRunes            = 8192
	maxTaskRunes            = 200
	maxProjectRunes         = 100
	maxTagsCount            = 20
	maxTagRunes             = 64
	maxLinksCount           = 20
	maxLinkRunes            = 120
	maxFilesCount           = 30
	maxFileRunes            = 200
	maxSymbolsCount         = 30
	maxSymbolRunes          = 120
	maxRecordsPerDomain     = 1000
	maxRecordsFileBytes     = 32 << 20 // 32 MiB
	autoLinkMinSim          = 0.35
	autoLinkMaxSim          = 0.85
	autoLinkMaxCount        = 3
	conflictCueMinSim       = 0.45
	statusActive            = "active"
	statusSuperseded        = "superseded"
	statusArchived          = "archived"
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
		regexp.MustCompile(`ASIA[0-9A-Z]{16}`),
		regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
		regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`hf_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`sk_live_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
		regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`),
	}
)

// ExperienceRecord is one persistent, cross-session lesson stored in the
// experience library.
type ExperienceRecord struct {
	ID             string   `json:"id"`
	Domain         string   `json:"domain"`
	Project        string   `json:"project,omitempty"`
	Task           string   `json:"task,omitempty"`
	Cue            string   `json:"cue"`
	Lesson         string   `json:"lesson"`
	Evidence       string   `json:"evidence"`
	Confidence     string   `json:"confidence"`
	Tags           []string `json:"tags,omitempty"`
	Links          []string `json:"links,omitempty"`
	Files          []string `json:"files,omitempty"`
	Symbols        []string `json:"symbols,omitempty"`
	Edits          string   `json:"edits,omitempty"`
	Hits           int      `json:"hits,omitempty"`
	HelpfulCount   int      `json:"helpful_count,omitempty"`
	StaleCount     int      `json:"stale_count,omitempty"`
	LastRecalledAt string   `json:"last_recalled_at,omitempty"`
	Status         string   `json:"status,omitempty"`
	ValidFrom      string   `json:"valid_from,omitempty"`
	ValidTo        string   `json:"valid_to,omitempty"`
	SupersededBy   string   `json:"superseded_by,omitempty"`
	Supersedes     []string `json:"supersedes,omitempty"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

// SearchResult pairs a matched ExperienceRecord with its relevance score.
type SearchResult struct {
	Record  ExperienceRecord `json:"record"`
	Score   float64          `json:"score"`
	Details *ScoreDetails    `json:"details,omitempty"`
}

// CompactSearchResult is a token-efficient projection of SearchResult.
type CompactSearchResult struct {
	ID           string   `json:"id"`
	Domain       string   `json:"domain"`
	Project      string   `json:"project,omitempty"`
	Cue          string   `json:"cue"`
	Lesson       string   `json:"lesson"`
	Confidence   string   `json:"confidence"`
	Tags         []string `json:"tags,omitempty"`
	Score        float64  `json:"score"`
	Hits         int      `json:"hits,omitempty"`
	HelpfulCount int      `json:"helpful_count,omitempty"`
	StaleCount   int      `json:"stale_count,omitempty"`
	Status       string   `json:"status,omitempty"`
	Links        []string `json:"links,omitempty"`
	Files        []string `json:"files,omitempty"`
	Symbols      []string `json:"symbols,omitempty"`
	UpdatedAt    string   `json:"updated_at"`
}

// ToCompact converts full search results into compact projections.
func ToCompact(results []SearchResult) []CompactSearchResult {
	out := make([]CompactSearchResult, 0, len(results))
	for _, r := range results {
		out = append(out, CompactSearchResult{
			ID:           r.Record.ID,
			Domain:       r.Record.Domain,
			Project:      r.Record.Project,
			Cue:          r.Record.Cue,
			Lesson:       r.Record.Lesson,
			Confidence:   r.Record.Confidence,
			Tags:         cloneStrings(r.Record.Tags),
			Score:        r.Score,
			Hits:         r.Record.Hits,
			HelpfulCount: r.Record.HelpfulCount,
			StaleCount:   r.Record.StaleCount,
			Status:       r.Record.Status,
			Links:        cloneStrings(r.Record.Links),
			Files:        cloneStrings(r.Record.Files),
			Symbols:      cloneStrings(r.Record.Symbols),
			UpdatedAt:    r.Record.UpdatedAt,
		})
	}
	return out
}

// SearchOptions configures filtered searching across the experience library.
type SearchOptions struct {
	Query               string `json:"query,omitempty"`
	Domain              string `json:"domain,omitempty"`
	Project             string `json:"project,omitempty"`
	Tag                 string `json:"tag,omitempty"`
	MinConfidence       string `json:"min_confidence,omitempty"`
	Limit               int    `json:"limit,omitempty"`
	Compact             bool   `json:"compact,omitempty"`
	IncludeScoreDetails bool   `json:"include_score_details,omitempty"`
	IncludeSuperseded   bool   `json:"include_superseded,omitempty"`
	AsOf                string `json:"as_of,omitempty"`
	SpreadHops          int    `json:"spread_hops,omitempty"`
	BudgetChars         int    `json:"budget_chars,omitempty"`
	MaxTokens           int    `json:"max_tokens,omitempty"`
	SkipVectorWrite     bool   `json:"skip_vector_write,omitempty"`
}

// AddRecordOptions configures AddWithOptions behavior.
type AddRecordOptions struct {
	SkipSimilarCheck bool     `json:"skip_similar_check,omitempty"`
	AutoLink         bool     `json:"auto_link,omitempty"`
	Supersedes       []string `json:"supersedes,omitempty"`
}

// SimilarHint reports a potential near-duplicate record detected on write.
type SimilarHint struct {
	ID         string  `json:"id"`
	Domain     string  `json:"domain"`
	Cue        string  `json:"cue"`
	Similarity float64 `json:"similarity"`
}

// ConflictHint reports an active record with high cue overlap and an opposing
// directive compared to the newly added record.
type ConflictHint struct {
	ID         string  `json:"id"`
	Domain     string  `json:"domain"`
	Cue        string  `json:"cue"`
	Reason     string  `json:"reason"`
	Similarity float64 `json:"similarity"`
}

// AddResult summarizes the outcome of AddWithOptions.
type AddResult struct {
	Record    ExperienceRecord `json:"record"`
	Upserted  bool             `json:"upserted"`
	Similar   []SimilarHint    `json:"similar,omitempty"`
	Conflicts []ConflictHint   `json:"conflicts,omitempty"`
}

// MergeReport summarizes a MergeDomain operation.
type MergeReport struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Moved   int    `json:"moved"`
	Merged  int    `json:"merged"`
	Skipped int    `json:"skipped"`
}

// ImportReport summarizes a bulk Import operation.
type ImportReport struct {
	Added    int      `json:"added"`
	Updated  int      `json:"updated"`
	Skipped  int      `json:"skipped"`
	Rejected int      `json:"rejected"`
	Errors   []string `json:"errors,omitempty"`
}

// StoreStats summarizes overall counts and domain metadata for a Store.
type StoreStats struct {
	DomainCount  int             `json:"domain_count"`
	TotalRecords int             `json:"total_records"`
	ByConfidence map[string]int  `json:"by_confidence"`
	Projects     map[string]int  `json:"projects,omitempty"`
	TotalHits    int             `json:"total_hits"`
	TotalHelpful int             `json:"total_helpful"`
	TotalStale   int             `json:"total_stale"`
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
	Root         string
	mu           sync.RWMutex
	cacheMu      sync.Mutex // always acquired after mu, never before
	cache        map[string]*cachedDomain
	cachedDirs   []*cachedDomain
	corpusIdx    *corpusIndex
	cacheGen     uint64
	rootModTime  time.Time
	hasRootStat  bool
	hasExtraDirs bool
	cacheTTL     time.Duration
	lastCheck    time.Time
}

// NewStore creates a Store backed by root.
func NewStore(root string) *Store {
	return &Store{Root: root}
}

// Add validates, deduplicates (upsert by matching ID or case-insensitive Cue
// within the domain), and persists rec. It regenerates both the domain's
// EXPERIENCE.md and the root INDEX.md.
func (s *Store) Add(rec ExperienceRecord) (ExperienceRecord, error) {
	res, err := s.AddWithOptions(rec, AddRecordOptions{})
	return res.Record, err
}

// AddWithOptions validates, upserts, and persists rec under both in-process
// and cross-process locks, optionally handling auto-linking, superseding,
// near-duplicate hints, and opposing-directive conflict hints.
func (s *Store) AddWithOptions(rec ExperienceRecord, opts AddRecordOptions) (AddResult, error) {
	if len(opts.Supersedes) > 0 {
		rec.Supersedes = append(cloneStrings(rec.Supersedes), opts.Supersedes...)
	}
	normRec, dirName, dirPath, err := s.validateAndNormalizeRecord(rec)
	if err != nil {
		return AddResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fl, err := s.acquireFileLock()
	if err != nil {
		return AddResult{}, err
	}
	defer fl.unlock()

	recPath := filepath.Join(dirPath, recordsFileName)
	records, snap, err := readRecordsFileWithStat(recPath)
	if err != nil {
		return AddResult{}, err
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	matchIdx := findMatchingRecord(records, normRec.ID, normRec.Cue)
	upserted := matchIdx >= 0

	if upserted {
		existing := records[matchIdx]
		normRec.ID = existing.ID
		if strings.TrimSpace(existing.CreatedAt) != "" {
			normRec.CreatedAt = existing.CreatedAt
		} else {
			normRec.CreatedAt = now
		}
		normRec.UpdatedAt = now
		if normRec.ValidFrom == "" {
			if strings.TrimSpace(existing.ValidFrom) != "" {
				normRec.ValidFrom = existing.ValidFrom
			} else {
				normRec.ValidFrom = normRec.CreatedAt
			}
		}
		if normRec.Project == "" {
			normRec.Project = existing.Project
		}
		if len(normRec.Links) == 0 && len(existing.Links) > 0 {
			normRec.Links = cloneStrings(existing.Links)
		}
		if len(existing.Files) > 0 || len(normRec.Files) > 0 {
			normRec.Files = unionExactCapped(filterSafeFiles(existing.Files), normRec.Files, maxFilesCount)
		}
		if len(existing.Symbols) > 0 || len(normRec.Symbols) > 0 {
			normRec.Symbols = unionExactCapped(filterSafeSymbols(existing.Symbols), normRec.Symbols, maxSymbolsCount)
		}
		if len(normRec.Supersedes) == 0 && len(existing.Supersedes) > 0 {
			normRec.Supersedes = cloneStrings(existing.Supersedes)
		}
		normRec.Hits = maxInt(normRec.Hits, existing.Hits)
		normRec.HelpfulCount = maxInt(normRec.HelpfulCount, existing.HelpfulCount)
		normRec.StaleCount = maxInt(normRec.StaleCount, existing.StaleCount)
		if normRec.LastRecalledAt == "" {
			normRec.LastRecalledAt = existing.LastRecalledAt
		}
		records[matchIdx] = normRec
	} else {
		if len(records) >= maxRecordsPerDomain {
			return AddResult{}, fmt.Errorf("domain %q exceeds maximum limit of %d records", normRec.Domain, maxRecordsPerDomain)
		}
		normRec.CreatedAt = now
		normRec.UpdatedAt = now
		if normRec.ValidFrom == "" {
			normRec.ValidFrom = normRec.CreatedAt
		}
		records = append(records, normRec)
		matchIdx = len(records) - 1
	}

	// Atomically mark superseded targets in same domain (and collect cross-domain targets).
	newRef := normRec.Domain + "/" + normRec.ID
	var crossDomainTargets []struct {
		domain string
		id     string
	}
	if len(normRec.Supersedes) > 0 {
		for _, rawTarget := range normRec.Supersedes {
			tDom, tID := splitRecordRef(rawTarget, normRec.Domain)
			if tID == "" {
				continue
			}
			tdName, _, rErr := s.resolveDomainDir(tDom)
			if rErr != nil {
				continue
			}
			if strings.EqualFold(tdName, dirName) {
				if tID == normRec.ID {
					continue
				}
				for i := range records {
					if records[i].ID == tID {
						records[i].Status = statusSuperseded
						records[i].ValidTo = now
						records[i].SupersededBy = newRef
						records[i].UpdatedAt = now
					}
				}
			} else {
				crossDomainTargets = append(crossDomainTargets, struct {
					domain string
					id     string
				}{domain: tDom, id: tID})
			}
		}
	}

	// AutoLink attaches up to 3 related active "domain/id" refs (0.35 <= sim < 0.85).
	if opts.AutoLink {
		autoLinks, err := s.findAutoLinksLocked(dirName, normRec.ID, normRec.Cue, normRec.Links)
		if err != nil {
			return AddResult{}, err
		}
		if len(autoLinks) > 0 {
			combined := normalizeLinks(append(append([]string{}, normRec.Links...), autoLinks...))
			if len(combined) > maxLinksCount {
				combined = combined[:maxLinksCount]
			}
			normRec.Links = combined
			records[matchIdx].Links = cloneStrings(combined)
		}
	}

	sortRecordsByUpdatedDesc(records)

	if err := s.writeDomainFiles(dirName, dirPath, normRec.Domain, records, &snap); err != nil {
		return AddResult{}, err
	}
	s.setCachedDomain(dirName, records, recPath)

	// Persist cross-domain supersede mutations under the same file lock.
	if len(crossDomainTargets) > 0 {
		byDir := make(map[string][]string)
		dirPaths := make(map[string]string)
		for _, tgt := range crossDomainTargets {
			tdName, tdPath, rErr := s.resolveDomainDir(tgt.domain)
			if rErr != nil {
				continue
			}
			byDir[tdName] = append(byDir[tdName], tgt.id)
			dirPaths[tdName] = tdPath
		}
		for tdName, ids := range byDir {
			tdPath := dirPaths[tdName]
			tRecPath := filepath.Join(tdPath, recordsFileName)
			tRecs, tSnap, lErr := readRecordsFileWithStat(tRecPath)
			if lErr != nil {
				return AddResult{}, lErr
			}
			changed := false
			for i := range tRecs {
				if strings.EqualFold(tdName, dirName) && tRecs[i].ID == normRec.ID {
					continue
				}
				if slices.Contains(ids, tRecs[i].ID) {
					tRecs[i].Status = statusSuperseded
					tRecs[i].ValidTo = now
					tRecs[i].SupersededBy = newRef
					tRecs[i].UpdatedAt = now
					changed = true
				}
			}
			if changed {
				sortRecordsByUpdatedDesc(tRecs)
				displayDom := tRecs[0].Domain
				if strings.TrimSpace(displayDom) == "" {
					displayDom = tdName
				}
				if err := s.writeDomainFiles(tdName, tdPath, displayDom, tRecs, &tSnap); err != nil {
					return AddResult{}, err
				}
				s.setCachedDomain(tdName, tRecs, tRecPath)
			}
		}
	}

	if err := s.rebuildIndexLocked(); err != nil {
		return AddResult{}, err
	}

	res := AddResult{
		Record:   cloneRecord(normRec),
		Upserted: upserted,
	}
	if !opts.SkipSimilarCheck {
		hints, conflicts, err := s.findSimilarAndConflictsLocked(dirName, normRec, defaultSimilarThreshold, defaultSimilarLimit)
		if err != nil {
			return AddResult{}, err
		}
		res.Similar = hints
		res.Conflicts = conflicts
	}
	return res, nil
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

// SearchWithOptions searches records applying optional domain, project, tag,
// minimum confidence, bi-temporal status/as_of, causal spreading activation,
// optional dense vector RRF fusion, and strict output budget packing.
func (s *Store) SearchWithOptions(opts SearchOptions) ([]SearchResult, error) {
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
	var asOfTime time.Time
	hasAsOf := strings.TrimSpace(opts.AsOf) != ""
	if hasAsOf {
		parsed, err := parseTimestamp(strings.TrimSpace(opts.AsOf))
		if err != nil {
			return nil, fmt.Errorf("invalid as_of timestamp %q: must be RFC3339", opts.AsOf)
		}
		asOfTime = parsed
	}
	filterTag := strings.ToLower(strings.TrimSpace(opts.Tag))
	filterProject := strings.TrimSpace(opts.Project)
	budgetChars := opts.BudgetChars
	if budgetChars <= 0 && opts.MaxTokens > 0 {
		budgetChars = opts.MaxTokens * 4
	}

	trimmedDomain := strings.TrimSpace(opts.Domain)
	var targetDirName string
	var entries []*cachedDomain
	var idx *corpusIndex
	var root string

	s.mu.RLock()
	root = s.Root
	if trimmedDomain != "" {
		dirName, dirPath, err := s.resolveDomainDir(trimmedDomain)
		if err != nil {
			s.mu.RUnlock()
			return nil, err
		}
		targetDirName = dirName
		entry, err := s.loadDomainCachedEntry(dirName, filepath.Join(dirPath, recordsFileName))
		if err != nil {
			s.mu.RUnlock()
			return nil, err
		}
		if entry == nil || len(entry.docs) == 0 {
			s.mu.RUnlock()
			return []SearchResult{}, nil
		}
		entries = []*cachedDomain{entry}
		idx = buildSingleDomainIndex(entry)
	} else {
		var err error
		entries, idx, err = s.readAllDomainEntriesAndIndexLocked()
		if err != nil {
			s.mu.RUnlock()
			return nil, err
		}
		if len(entries) == 0 || idx == nil || len(idx.docs) == 0 {
			s.mu.RUnlock()
			return []SearchResult{}, nil
		}
	}
	// Release read lock before ranking / outbound HTTP embedding calls.
	// entries and idx are immutable snapshots after construction.
	s.mu.RUnlock()

	allowed := func(_ int, d *indexedRecord) bool {
		if minConfRank > 0 && d.confRank < minConfRank {
			return false
		}
		if filterProject != "" && !strings.EqualFold(d.projectTrim, filterProject) {
			return false
		}
		if filterTag != "" && !d.hasTagLower(filterTag) {
			return false
		}
		if hasAsOf {
			return d.visibleAsOf(asOfTime)
		}
		if opts.IncludeSuperseded {
			return !d.isArchived
		}
		return d.isActive
	}
	statusFiltered := hasAsOf || (!opts.IncludeSuperseded && !idx.allActive) || (opts.IncludeSuperseded && !idx.noArchived)
	hasFilter := filterTag != "" || filterProject != "" || minConfRank > 0 || statusFiltered

	qTrim := strings.TrimSpace(opts.Query)
	if qTrim == "" {
		var docs []*indexedRecord
		if !hasFilter && len(entries) == 1 {
			rawDocs := entries[0].docs
			outN := minInt(limit, len(rawDocs))
			results := make([]SearchResult, outN)
			for i := 0; i < outN; i++ {
				results[i] = SearchResult{
					Record: cloneRecord(rawDocs[i].rec),
					Score:  1.0,
				}
			}
			if budgetChars > 0 {
				results = packResultsToBudget(results, budgetChars, opts.Compact)
			}
			return results, nil
		}
		docs = make([]*indexedRecord, 0, len(idx.docs))
		for i, d := range idx.docs {
			if !hasFilter || allowed(i, d) {
				docs = append(docs, d)
			}
		}
		if len(docs) == 0 {
			return []SearchResult{}, nil
		}
		slices.SortStableFunc(docs, func(a, b *indexedRecord) int {
			if c := compareIndexedTimestampsDesc(a, b); c != 0 {
				return c
			}
			return cmp.Compare(a.rec.ID, b.rec.ID)
		})
		outN := minInt(limit, len(docs))
		results := make([]SearchResult, outN)
		for i := 0; i < outN; i++ {
			results[i] = SearchResult{
				Record: cloneRecord(docs[i].rec),
				Score:  1.0,
			}
		}
		if budgetChars > 0 {
			results = packResultsToBudget(results, budgetChars, opts.Compact)
		}
		return results, nil
	}

	results := rankCorpusHybrid(root, idx, allowed, hasFilter, opts.IncludeSuperseded && !hasAsOf, opts.SpreadHops, qTrim, targetDirName, limit, opts.IncludeScoreDetails, opts.SkipVectorWrite)
	if budgetChars > 0 {
		results = packResultsToBudget(results, budgetChars, opts.Compact)
	}
	return results, nil
}

// Get retrieves a single record by id within domain (or across all domains
// when domain is empty).
func (s *Store) Get(domain, id string) (ExperienceRecord, bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ExperienceRecord{}, false, errors.New("id is required")
	}
	trimmedDomain := strings.TrimSpace(domain)

	s.mu.RLock()
	defer s.mu.RUnlock()

	if trimmedDomain != "" {
		dirName, dirPath, err := s.resolveDomainDir(trimmedDomain)
		if err != nil {
			return ExperienceRecord{}, false, err
		}
		entry, err := s.loadDomainCachedEntry(dirName, filepath.Join(dirPath, recordsFileName))
		if err != nil {
			return ExperienceRecord{}, false, err
		}
		if entry != nil {
			for i := range entry.docs {
				if entry.docs[i].rec.ID == id {
					return cloneRecord(entry.docs[i].rec), true, nil
				}
			}
		}
		return ExperienceRecord{}, false, nil
	}

	entries, err := s.readAllDomainEntriesCachedLocked()
	if err != nil {
		return ExperienceRecord{}, false, err
	}
	for _, e := range entries {
		for i := range e.docs {
			if e.docs[i].rec.ID == id {
				return cloneRecord(e.docs[i].rec), true, nil
			}
		}
	}
	return ExperienceRecord{}, false, nil
}

// Feedback records recall/utility feedback ("helpful", "stale", or "recalled")
// for a record, adjusting ACT-R usage counters and auto-demoting confidence on
// repeated stale feedback.
func (s *Store) Feedback(domain, id, outcome, note string) (ExperienceRecord, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ExperienceRecord{}, errors.New("id is required")
	}
	outcome = strings.ToLower(strings.TrimSpace(outcome))
	switch outcome {
	case "helpful", "stale", "recalled":
	default:
		return ExperienceRecord{}, fmt.Errorf("invalid feedback outcome %q: must be helpful, stale, or recalled", outcome)
	}
	note = strings.TrimSpace(note)
	if err := rejectSecrets("note", note); err != nil {
		return ExperienceRecord{}, err
	}

	trimmedDomain := strings.TrimSpace(domain)
	var preDirName, preDirPath string
	if trimmedDomain != "" {
		var err error
		preDirName, preDirPath, err = s.resolveDomainDir(trimmedDomain)
		if err != nil {
			return ExperienceRecord{}, err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if trimmedDomain != "" {
		if _, err := os.Stat(filepath.Join(preDirPath, recordsFileName)); os.IsNotExist(err) {
			return ExperienceRecord{}, fmt.Errorf("record %q not found in domain %q", id, trimmedDomain)
		}
	} else {
		if _, err := os.Stat(s.Root); os.IsNotExist(err) {
			return ExperienceRecord{}, fmt.Errorf("record %q not found", id)
		}
	}

	fl, err := s.acquireFileLock()
	if err != nil {
		return ExperienceRecord{}, err
	}
	defer fl.unlock()

	var targetDirName, targetDirPath string
	var records []ExperienceRecord
	var snap diskSnapshot
	matchIdx := -1

	if trimmedDomain != "" {
		targetDirName, targetDirPath = preDirName, preDirPath
		records, snap, err = readRecordsFileWithStat(filepath.Join(targetDirPath, recordsFileName))
		if err != nil {
			return ExperienceRecord{}, err
		}
		for i, rec := range records {
			if rec.ID == id {
				matchIdx = i
				break
			}
		}
	} else {
		entries, readErr := os.ReadDir(s.Root)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				return ExperienceRecord{}, fmt.Errorf("record %q not found", id)
			}
			return ExperienceRecord{}, readErr
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dName := entry.Name()
			dPath := filepath.Join(s.Root, dName)
			recs, dSnap, loadErr := readRecordsFileWithStat(filepath.Join(dPath, recordsFileName))
			if loadErr != nil {
				return ExperienceRecord{}, loadErr
			}
			for i, rec := range recs {
				if rec.ID == id {
					targetDirName, targetDirPath = dName, dPath
					records, snap, matchIdx = recs, dSnap, i
					break
				}
			}
			if matchIdx >= 0 {
				break
			}
		}
	}

	if matchIdx < 0 {
		if trimmedDomain != "" {
			return ExperienceRecord{}, fmt.Errorf("record %q not found in domain %q", id, trimmedDomain)
		}
		return ExperienceRecord{}, fmt.Errorf("record %q not found", id)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	rec := records[matchIdx]
	rec.Hits++
	rec.LastRecalledAt = now
	switch outcome {
	case "helpful":
		rec.HelpfulCount++
	case "stale":
		rec.StaleCount++
		if rec.StaleCount >= 3 {
			rec.Confidence = "low"
		} else if rec.StaleCount >= 2 && strings.EqualFold(strings.TrimSpace(rec.Confidence), "high") {
			rec.Confidence = "medium"
		}
	}

	if note != "" {
		appended := rec.Evidence + "\n[feedback:" + outcome + "] " + singleLine(note)
		if utf8.RuneCountInString(appended) <= maxBodyRunes {
			rec.Evidence = appended
		}
	}
	records[matchIdx] = rec

	displayDomain := strings.TrimSpace(records[0].Domain)
	if displayDomain == "" {
		displayDomain = strings.TrimSpace(rec.Domain)
	}
	if displayDomain == "" {
		displayDomain = targetDirName
	}

	recPath := filepath.Join(targetDirPath, recordsFileName)
	if err := s.writeDomainFiles(targetDirName, targetDirPath, displayDomain, records, &snap); err != nil {
		return ExperienceRecord{}, err
	}
	s.setCachedDomain(targetDirName, records, recPath)
	if err := s.rebuildIndexLocked(); err != nil {
		return ExperienceRecord{}, err
	}
	return cloneRecord(rec), nil
}

// MergeDomain merges records from fromDomain into toDomain, consolidating
// matching ID or case-insensitive Cue entries and removing fromDomain if empty.
func (s *Store) MergeDomain(fromDomain, toDomain string) (MergeReport, error) {
	fromClean := strings.TrimSpace(fromDomain)
	toClean := strings.TrimSpace(toDomain)
	fromDir, fromPath, err := s.resolveDomainDir(fromClean)
	if err != nil {
		return MergeReport{}, err
	}
	toDir, toPath, err := s.resolveDomainDir(toClean)
	if err != nil {
		return MergeReport{}, err
	}
	if fromDir == toDir {
		return MergeReport{}, fmt.Errorf("cannot merge domain %q into itself", fromClean)
	}

	report := MergeReport{From: fromClean, To: toClean}

	s.mu.Lock()
	defer s.mu.Unlock()

	fromRecPath := filepath.Join(fromPath, recordsFileName)
	if _, err := os.Stat(fromRecPath); os.IsNotExist(err) {
		return report, nil
	}

	fl, err := s.acquireFileLock()
	if err != nil {
		return MergeReport{}, err
	}
	defer fl.unlock()

	fromRecs, fromSnap, err := readRecordsFileWithStat(fromRecPath)
	if err != nil {
		return MergeReport{}, err
	}
	if len(fromRecs) == 0 {
		return report, nil
	}

	toRecPath := filepath.Join(toPath, recordsFileName)
	toRecs, toSnap, err := readRecordsFileWithStat(toRecPath)
	if err != nil {
		return MergeReport{}, err
	}

	keptFrom := make([]ExperienceRecord, 0)
	for _, src := range fromRecs {
		matchIdx := findMatchingRecord(toRecs, src.ID, src.Cue)
		if matchIdx >= 0 {
			toRecs[matchIdx] = mergeRecord(toRecs[matchIdx], src, toClean)
			report.Merged++
			continue
		}
		if len(toRecs) >= maxRecordsPerDomain {
			keptFrom = append(keptFrom, src)
			report.Skipped++
			continue
		}
		moved := cloneRecord(src)
		moved.Domain = toClean
		toRecs = append(toRecs, moved)
		report.Moved++
	}

	if report.Moved > 0 || report.Merged > 0 {
		sortRecordsByUpdatedDesc(toRecs)
		if err := s.writeDomainFiles(toDir, toPath, toClean, toRecs, &toSnap); err != nil {
			return MergeReport{}, err
		}
		s.setCachedDomain(toDir, toRecs, toRecPath)
	}

	if len(keptFrom) == 0 {
		if err := verifyDiskSnapshot(fromRecPath, fromSnap); err != nil {
			return MergeReport{}, err
		}
		if err := s.removeDomainFiles(fromDir, fromPath); err != nil {
			return MergeReport{}, err
		}
	} else if len(keptFrom) != len(fromRecs) {
		sortRecordsByUpdatedDesc(keptFrom)
		if err := s.writeDomainFiles(fromDir, fromPath, fromClean, keptFrom, &fromSnap); err != nil {
			return MergeReport{}, err
		}
		s.setCachedDomain(fromDir, keptFrom, fromRecPath)
	}

	if err := s.rebuildIndexLocked(); err != nil {
		return MergeReport{}, err
	}
	return report, nil
}

// FindSimilar finds records whose Cue has Jaccard token similarity >= threshold
// against cue, using code-aware diacritic-folded tokens.
func (s *Store) FindSimilar(domain, cue string, threshold float64, limit int) ([]SearchResult, error) {
	if threshold <= 0 {
		threshold = defaultSimilarThreshold
	}
	if limit <= 0 {
		limit = defaultSimilarLimit
	} else if limit > maxSearchLimit {
		limit = maxSearchLimit
	}
	qSet := tokenSet(tokenizeCodeAware(cue))
	if len(qSet) == 0 {
		return []SearchResult{}, nil
	}

	trimmedDomain := strings.TrimSpace(domain)

	s.mu.RLock()
	defer s.mu.RUnlock()

	var records []ExperienceRecord
	if trimmedDomain != "" {
		dirName, dirPath, err := s.resolveDomainDir(trimmedDomain)
		if err != nil {
			return nil, err
		}
		records, err = s.loadDomainCached(dirName, filepath.Join(dirPath, recordsFileName))
		if err != nil {
			return nil, err
		}
	} else {
		buckets, err := s.readAllDomainRecordsCachedLocked()
		if err != nil {
			return nil, err
		}
		for _, b := range buckets {
			records = append(records, b.records...)
		}
	}

	results := make([]SearchResult, 0)
	for _, rec := range records {
		sim := jaccardSimilarity(qSet, tokenSet(tokenizeCodeAware(rec.Cue)))
		if sim >= threshold {
			results = append(results, SearchResult{
				Record: cloneRecord(rec),
				Score:  roundScore(sim),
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

// Import validates and secret-checks records in bulk, inserting new entries and
// skipping existing ID/Cue matches unless overwrite is true.
func (s *Store) Import(records []ExperienceRecord, overwrite bool) (ImportReport, error) {
	var report ImportReport
	if len(records) == 0 {
		return report, nil
	}

	type validatedEntry struct {
		rec     ExperienceRecord
		dirName string
		dirPath string
	}
	grouped := make(map[string][]validatedEntry)
	var dirOrder []string

	for i, raw := range records {
		normRec, dirName, dirPath, err := s.validateAndNormalizeRecord(raw)
		if err != nil {
			report.Rejected++
			report.Errors = append(report.Errors, fmt.Sprintf("record %d: %v", i, err))
			continue
		}
		if _, exists := grouped[dirName]; !exists {
			dirOrder = append(dirOrder, dirName)
		}
		grouped[dirName] = append(grouped[dirName], validatedEntry{
			rec:     normRec,
			dirName: dirName,
			dirPath: dirPath,
		})
	}

	if len(dirOrder) == 0 {
		return report, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fl, err := s.acquireFileLock()
	if err != nil {
		return report, err
	}
	defer fl.unlock()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	anyChanged := false

	for _, dirName := range dirOrder {
		entries := grouped[dirName]
		dirPath := entries[0].dirPath
		recPath := filepath.Join(dirPath, recordsFileName)
		existing, snap, err := readRecordsFileWithStat(recPath)
		if err != nil {
			return report, err
		}

		domainChanged := false
		for _, entry := range entries {
			in := entry.rec
			matchIdx := findMatchingRecord(existing, in.ID, in.Cue)
			if matchIdx >= 0 {
				if !overwrite {
					report.Skipped++
					continue
				}
				old := existing[matchIdx]
				in.ID = old.ID
				if strings.TrimSpace(in.CreatedAt) == "" {
					if strings.TrimSpace(old.CreatedAt) != "" {
						in.CreatedAt = old.CreatedAt
					} else {
						in.CreatedAt = now
					}
				}
				if _, parseErr := parseTimestamp(in.UpdatedAt); parseErr != nil {
					in.UpdatedAt = now
				}
				if in.Hits == 0 {
					in.Hits = old.Hits
				}
				if in.HelpfulCount == 0 {
					in.HelpfulCount = old.HelpfulCount
				}
				if in.StaleCount == 0 {
					in.StaleCount = old.StaleCount
				}
				if in.LastRecalledAt == "" {
					in.LastRecalledAt = old.LastRecalledAt
				}
				existing[matchIdx] = in
				report.Updated++
				domainChanged = true
				continue
			}

			if len(existing) >= maxRecordsPerDomain {
				report.Rejected++
				report.Errors = append(report.Errors, fmt.Sprintf("domain %q exceeds maximum limit of %d records", in.Domain, maxRecordsPerDomain))
				continue
			}
			if _, parseErr := parseTimestamp(in.CreatedAt); parseErr != nil {
				in.CreatedAt = now
			}
			if _, parseErr := parseTimestamp(in.UpdatedAt); parseErr != nil {
				in.UpdatedAt = now
			}
			existing = append(existing, in)
			report.Added++
			domainChanged = true
		}

		if domainChanged {
			sortRecordsByUpdatedDesc(existing)
			displayDomain := strings.TrimSpace(existing[0].Domain)
			if displayDomain == "" {
				displayDomain = dirName
			}
			if err := s.writeDomainFiles(dirName, dirPath, displayDomain, existing, &snap); err != nil {
				return report, err
			}
			s.setCachedDomain(dirName, existing, recPath)
			anyChanged = true
		}
	}

	if anyChanged {
		if err := s.rebuildIndexLocked(); err != nil {
			return report, err
		}
	}
	return report, nil
}

// Stats returns aggregate statistics across all domains in the store.
func (s *Store) Stats() (StoreStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	buckets, err := s.readAllDomainRecordsCachedLocked()
	if err != nil {
		return StoreStats{}, err
	}
	byConf := map[string]int{
		"high":   0,
		"medium": 0,
		"low":    0,
	}
	var projects map[string]int
	total := 0
	totalHits := 0
	totalHelpful := 0
	totalStale := 0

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
			if p := strings.TrimSpace(rec.Project); p != "" {
				if projects == nil {
					projects = make(map[string]int)
				}
				projects[p]++
			}
			if isRecordActive(rec) {
				totalHits += rec.Hits
				totalHelpful += rec.HelpfulCount
				totalStale += rec.StaleCount
			}
		}
	}
	return StoreStats{
		DomainCount:  len(buckets),
		TotalRecords: total,
		ByConfidence: byConf,
		Projects:     projects,
		TotalHits:    totalHits,
		TotalHelpful: totalHelpful,
		TotalStale:   totalStale,
		Domains:      buildDomainSummaries(buckets),
	}, nil
}

// ListDomains returns summaries for all non-empty domains, sorted by domain
// name. It returns a non-nil empty slice when the store is empty or missing.
func (s *Store) ListDomains() ([]DomainSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	buckets, err := s.readAllDomainRecordsCachedLocked()
	if err != nil {
		return nil, err
	}
	return buildDomainSummaries(buckets), nil
}

// ListDomainNames returns sorted non-empty domain names from cached entries
// without cloning full ExperienceRecord payloads.
func (s *Store) ListDomainNames() ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := s.readAllDomainEntriesCachedLocked()
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.domain
	}
	return names, nil
}

// ListProjectNames returns sorted unique project names from cached entries
// without cloning full ExperienceRecord payloads.
func (s *Store) ListProjectNames() ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := s.readAllDomainEntriesCachedLocked()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	var names []string
	for _, e := range entries {
		for i := range e.docs {
			p := e.docs[i].projectTrim
			if p == "" {
				continue
			}
			key := strings.ToLower(p)
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				names = append(names, p)
			}
		}
	}
	slices.Sort(names)
	if names == nil {
		return []string{}, nil
	}
	return names, nil
}

// ListDomain returns all records in domain sorted by UpdatedAt descending. It
// returns a non-nil empty slice when the domain has no records or does not
// exist yet.
func (s *Store) ListDomain(domain string) ([]ExperienceRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	dirName, dirPath, err := s.resolveDomainDir(domain)
	if err != nil {
		return nil, err
	}
	records, err := s.loadDomainCached(dirName, filepath.Join(dirPath, recordsFileName))
	if err != nil {
		return nil, err
	}
	if records == nil {
		return []ExperienceRecord{}, nil
	}
	return records, nil
}

// Forget removes the record with the given id from domain, rewrites the domain
// files (or removes the domain directory cleanly if empty), and regenerates
// INDEX.md. It returns true when a record was removed.
func (s *Store) Forget(domain, id string) (bool, error) {
	dirName, dirPath, err := s.resolveDomainDir(domain)
	if err != nil {
		return false, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false, errors.New("id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	recordsPath := filepath.Join(dirPath, recordsFileName)
	if _, err := os.Stat(recordsPath); os.IsNotExist(err) {
		return false, nil
	}

	fl, err := s.acquireFileLock()
	if err != nil {
		return false, err
	}
	defer fl.unlock()

	records, snap, err := readRecordsFileWithStat(recordsPath)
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
		if err := verifyDiskSnapshot(recordsPath, snap); err != nil {
			return false, err
		}
		if err := s.removeDomainFiles(dirName, dirPath); err != nil {
			return false, err
		}
	} else {
		sortRecordsByUpdatedDesc(kept)
		displayDomain := kept[0].Domain
		if strings.TrimSpace(displayDomain) == "" {
			displayDomain = strings.TrimSpace(domain)
		}
		if err := s.writeDomainFiles(dirName, dirPath, displayDomain, kept, &snap); err != nil {
			return false, err
		}
		s.setCachedDomain(dirName, kept, recordsPath)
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
	dirName, dirPath, err := s.resolveDomainDir(domain)
	if err != nil {
		return 0, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	recordsPath := filepath.Join(dirPath, recordsFileName)
	if _, err := os.Stat(recordsPath); os.IsNotExist(err) {
		return 0, nil
	}

	fl, err := s.acquireFileLock()
	if err != nil {
		return 0, err
	}
	defer fl.unlock()

	records, snap, err := readRecordsFileWithStat(recordsPath)
	if err != nil {
		return 0, err
	}
	if len(records) == 0 {
		return 0, nil
	}

	if err := verifyDiskSnapshot(recordsPath, snap); err != nil {
		return 0, err
	}
	if err := s.removeDomainFiles(dirName, dirPath); err != nil {
		return 0, err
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

func (s *Store) validateAndNormalizeRecord(rec ExperienceRecord) (ExperienceRecord, string, string, error) {
	rec.ID = strings.TrimSpace(rec.ID)
	rec.Domain = strings.TrimSpace(rec.Domain)
	rec.Project = strings.TrimSpace(rec.Project)
	rec.Task = strings.TrimSpace(rec.Task)
	rec.Cue = strings.TrimSpace(rec.Cue)
	rec.Lesson = strings.TrimSpace(rec.Lesson)
	rec.Evidence = strings.TrimSpace(rec.Evidence)
	rec.Edits = strings.TrimSpace(rec.Edits)
	rec.LastRecalledAt = strings.TrimSpace(rec.LastRecalledAt)
	rec.Hits = maxInt(rec.Hits, 0)
	rec.HelpfulCount = maxInt(rec.HelpfulCount, 0)
	rec.StaleCount = maxInt(rec.StaleCount, 0)

	dirName, dirPath, err := s.resolveDomainDir(rec.Domain)
	if err != nil {
		return ExperienceRecord{}, "", "", err
	}
	if rec.Cue == "" {
		return ExperienceRecord{}, "", "", errors.New("cue is required")
	}
	if rec.Lesson == "" {
		return ExperienceRecord{}, "", "", errors.New("lesson is required")
	}
	if rec.Evidence == "" {
		return ExperienceRecord{}, "", "", errors.New("evidence is required")
	}

	if utf8.RuneCountInString(rec.Cue) > maxCueRunes {
		return ExperienceRecord{}, "", "", fmt.Errorf("cue exceeds maximum length of %d characters", maxCueRunes)
	}
	if utf8.RuneCountInString(rec.Lesson) > maxBodyRunes {
		return ExperienceRecord{}, "", "", fmt.Errorf("lesson exceeds maximum length of %d characters", maxBodyRunes)
	}
	if utf8.RuneCountInString(rec.Evidence) > maxBodyRunes {
		return ExperienceRecord{}, "", "", fmt.Errorf("evidence exceeds maximum length of %d characters", maxBodyRunes)
	}
	if utf8.RuneCountInString(rec.Edits) > maxBodyRunes {
		return ExperienceRecord{}, "", "", fmt.Errorf("edits exceeds maximum length of %d characters", maxBodyRunes)
	}
	if utf8.RuneCountInString(rec.Task) > maxTaskRunes {
		return ExperienceRecord{}, "", "", fmt.Errorf("task exceeds maximum length of %d characters", maxTaskRunes)
	}
	if utf8.RuneCountInString(rec.Project) > maxProjectRunes {
		return ExperienceRecord{}, "", "", fmt.Errorf("project exceeds maximum length of %d characters", maxProjectRunes)
	}

	if err := rejectSecrets("project", rec.Project); err != nil {
		return ExperienceRecord{}, "", "", err
	}
	if err := rejectSecrets("task", rec.Task); err != nil {
		return ExperienceRecord{}, "", "", err
	}
	if err := rejectSecrets("cue", rec.Cue); err != nil {
		return ExperienceRecord{}, "", "", err
	}
	if err := rejectSecrets("lesson", rec.Lesson); err != nil {
		return ExperienceRecord{}, "", "", err
	}
	if err := rejectSecrets("evidence", rec.Evidence); err != nil {
		return ExperienceRecord{}, "", "", err
	}
	if err := rejectSecrets("edits", rec.Edits); err != nil {
		return ExperienceRecord{}, "", "", err
	}

	conf, err := normalizeConfidence(rec.Confidence)
	if err != nil {
		return ExperienceRecord{}, "", "", err
	}
	rec.Confidence = conf

	status, err := normalizeStatus(rec.Status)
	if err != nil {
		return ExperienceRecord{}, "", "", err
	}
	rec.Status = status
	rec.ValidFrom = strings.TrimSpace(rec.ValidFrom)
	if rec.ValidFrom != "" {
		if _, err := parseTimestamp(rec.ValidFrom); err != nil {
			return ExperienceRecord{}, "", "", fmt.Errorf("invalid valid_from timestamp %q: must be RFC3339", rec.ValidFrom)
		}
	}
	rec.ValidTo = strings.TrimSpace(rec.ValidTo)
	if rec.ValidTo != "" {
		if _, err := parseTimestamp(rec.ValidTo); err != nil {
			return ExperienceRecord{}, "", "", fmt.Errorf("invalid valid_to timestamp %q: must be RFC3339", rec.ValidTo)
		}
	}
	rec.SupersededBy = strings.TrimSpace(rec.SupersededBy)
	if err := rejectSecrets("superseded_by", rec.SupersededBy); err != nil {
		return ExperienceRecord{}, "", "", err
	}

	rec.Supersedes = normalizeLinks(rec.Supersedes)
	if len(rec.Supersedes) > maxLinksCount {
		return ExperienceRecord{}, "", "", fmt.Errorf("supersedes exceeds maximum count of %d items", maxLinksCount)
	}
	for _, sup := range rec.Supersedes {
		if utf8.RuneCountInString(sup) > maxLinkRunes {
			return ExperienceRecord{}, "", "", fmt.Errorf("supersedes entry exceeds maximum length of %d characters", maxLinkRunes)
		}
		if err := rejectSecrets("supersedes", sup); err != nil {
			return ExperienceRecord{}, "", "", err
		}
	}

	rec.Tags = normalizeTags(rec.Tags)
	if len(rec.Tags) > maxTagsCount {
		return ExperienceRecord{}, "", "", fmt.Errorf("tags exceeds maximum count of %d items", maxTagsCount)
	}
	for _, tag := range rec.Tags {
		if utf8.RuneCountInString(tag) > maxTagRunes {
			return ExperienceRecord{}, "", "", fmt.Errorf("tag exceeds maximum length of %d characters", maxTagRunes)
		}
		if err := rejectSecrets("tag", tag); err != nil {
			return ExperienceRecord{}, "", "", err
		}
	}

	rec.Links = normalizeLinks(rec.Links)
	if len(rec.Links) > maxLinksCount {
		return ExperienceRecord{}, "", "", fmt.Errorf("links exceeds maximum count of %d items", maxLinksCount)
	}
	for _, link := range rec.Links {
		if utf8.RuneCountInString(link) > maxLinkRunes {
			return ExperienceRecord{}, "", "", fmt.Errorf("link exceeds maximum length of %d characters", maxLinkRunes)
		}
		if err := rejectSecrets("link", link); err != nil {
			return ExperienceRecord{}, "", "", err
		}
	}

	normFiles, err := normalizeFiles(rec.Files)
	if err != nil {
		return ExperienceRecord{}, "", "", err
	}
	rec.Files = normFiles

	normSymbols, err := normalizeSymbols(rec.Symbols)
	if err != nil {
		return ExperienceRecord{}, "", "", err
	}
	rec.Symbols = normSymbols

	if rec.ID == "" {
		rec.ID = generateRecordID(rec.Domain, rec.Cue)
	}
	return rec, dirName, dirPath, nil
}

func findMatchingRecord(records []ExperienceRecord, id, cue string) int {
	trimmedCue := strings.TrimSpace(cue)
	for i, existing := range records {
		if existing.ID == id || strings.EqualFold(strings.TrimSpace(existing.Cue), trimmedCue) {
			return i
		}
	}
	return -1
}

func mergeRecord(dst, src ExperienceRecord, toDomain string) ExperienceRecord {
	merged := cloneRecord(dst)
	merged.Domain = toDomain
	if src.CreatedAt != "" && (merged.CreatedAt == "" || compareTimestampsDesc(src.CreatedAt, merged.CreatedAt) > 0) {
		merged.CreatedAt = src.CreatedAt
	}
	if src.UpdatedAt != "" && (merged.UpdatedAt == "" || compareTimestampsDesc(src.UpdatedAt, merged.UpdatedAt) < 0) {
		merged.UpdatedAt = src.UpdatedAt
	}
	if src.LastRecalledAt != "" && (merged.LastRecalledAt == "" || compareTimestampsDesc(src.LastRecalledAt, merged.LastRecalledAt) < 0) {
		merged.LastRecalledAt = src.LastRecalledAt
	}
	merged.Hits += maxInt(src.Hits, 0)
	merged.HelpfulCount += maxInt(src.HelpfulCount, 0)
	merged.StaleCount += maxInt(src.StaleCount, 0)

	if confidenceRank(src.Confidence) > confidenceRank(merged.Confidence) {
		merged.Confidence = src.Confidence
	}
	if merged.Project == "" && src.Project != "" {
		merged.Project = src.Project
	}
	if merged.Task == "" && src.Task != "" {
		merged.Task = src.Task
	}
	if utf8.RuneCountInString(src.Lesson) > utf8.RuneCountInString(merged.Lesson) {
		merged.Lesson = src.Lesson
	}
	if utf8.RuneCountInString(src.Evidence) > utf8.RuneCountInString(merged.Evidence) {
		merged.Evidence = src.Evidence
	}
	if utf8.RuneCountInString(src.Edits) > utf8.RuneCountInString(merged.Edits) {
		merged.Edits = src.Edits
	}
	tags := normalizeTags(append(append([]string{}, merged.Tags...), src.Tags...))
	if len(tags) > maxTagsCount {
		tags = tags[:maxTagsCount]
	}
	merged.Tags = tags
	links := normalizeLinks(append(append([]string{}, merged.Links...), src.Links...))
	if len(links) > maxLinksCount {
		links = links[:maxLinksCount]
	}
	merged.Links = links
	merged.Files = unionExactCapped(filterSafeFiles(merged.Files), filterSafeFiles(src.Files), maxFilesCount)
	merged.Symbols = unionExactCapped(filterSafeSymbols(merged.Symbols), filterSafeSymbols(src.Symbols), maxSymbolsCount)
	sups := normalizeLinks(append(append([]string{}, merged.Supersedes...), src.Supersedes...))
	if len(sups) > maxLinksCount {
		sups = sups[:maxLinksCount]
	}
	merged.Supersedes = sups
	if merged.ValidFrom == "" || (src.ValidFrom != "" && compareTimestampsDesc(src.ValidFrom, merged.ValidFrom) > 0) {
		merged.ValidFrom = src.ValidFrom
	}
	return merged
}

func (s *Store) findAutoLinksLocked(selfDir, selfID, cue string, existingLinks []string) ([]string, error) {
	qSet := tokenSet(tokenizeCodeAware(cue))
	if len(qSet) == 0 {
		return nil, nil
	}
	existing := make(map[string]struct{}, len(existingLinks))
	for _, l := range existingLinks {
		existing[strings.ToLower(strings.TrimSpace(l))] = struct{}{}
	}
	entries, err := s.readAllDomainEntriesCachedLocked()
	if err != nil {
		return nil, err
	}
	type linkCand struct {
		ref string
		sim float64
	}
	var cands []linkCand
	for _, e := range entries {
		for i := range e.docs {
			d := &e.docs[i]
			if !d.isActive {
				continue
			}
			if e.dirName == selfDir && d.rec.ID == selfID {
				continue
			}
			ref := d.rec.Domain + "/" + d.rec.ID
			if _, ok := existing[strings.ToLower(ref)]; ok {
				continue
			}
			sim := jaccardSimilarity(qSet, tokenSet(tokenizeCodeAware(d.rec.Cue)))
			if sim >= autoLinkMinSim && sim < autoLinkMaxSim {
				cands = append(cands, linkCand{ref: ref, sim: sim})
			}
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].sim != cands[j].sim {
			return cands[i].sim > cands[j].sim
		}
		return cands[i].ref < cands[j].ref
	})
	if len(cands) > autoLinkMaxCount {
		cands = cands[:autoLinkMaxCount]
	}
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.ref
	}
	return out, nil
}

func (s *Store) findSimilarAndConflictsLocked(excludeDir string, rec ExperienceRecord, threshold float64, limit int) ([]SimilarHint, []ConflictHint, error) {
	qSet := tokenSet(tokenizeCodeAware(rec.Cue))
	if len(qSet) == 0 {
		return nil, nil, nil
	}
	recBody := foldDiacritics(rec.Cue + " " + rec.Lesson)
	entries, err := s.readAllDomainEntriesCachedLocked()
	if err != nil {
		return nil, nil, err
	}
	var hints []SimilarHint
	var conflicts []ConflictHint
	for _, e := range entries {
		for i := range e.docs {
			d := &e.docs[i]
			if e.dirName == excludeDir && d.rec.ID == rec.ID {
				continue
			}
			sim := jaccardSimilarity(qSet, tokenSet(tokenizeCodeAware(d.rec.Cue)))
			if sim >= threshold {
				hints = append(hints, SimilarHint{
					ID:         d.rec.ID,
					Domain:     d.rec.Domain,
					Cue:        d.rec.Cue,
					Similarity: roundScore(sim),
				})
			}
			if d.isActive && sim >= conflictCueMinSim {
				candBody := d.cueF + " " + d.lessonF
				if reason := detectOpposingDirective(recBody, candBody); reason != "" {
					conflicts = append(conflicts, ConflictHint{
						ID:         d.rec.ID,
						Domain:     d.rec.Domain,
						Cue:        d.rec.Cue,
						Reason:     reason,
						Similarity: roundScore(sim),
					})
				}
			}
		}
	}
	if len(hints) > 0 {
		sort.SliceStable(hints, func(i, j int) bool {
			if hints[i].Similarity != hints[j].Similarity {
				return hints[i].Similarity > hints[j].Similarity
			}
			if hints[i].Domain != hints[j].Domain {
				return hints[i].Domain < hints[j].Domain
			}
			return hints[i].ID < hints[j].ID
		})
		if len(hints) > limit {
			hints = hints[:limit]
		}
	}
	if len(conflicts) > 0 {
		sort.SliceStable(conflicts, func(i, j int) bool {
			if conflicts[i].Similarity != conflicts[j].Similarity {
				return conflicts[i].Similarity > conflicts[j].Similarity
			}
			if conflicts[i].Domain != conflicts[j].Domain {
				return conflicts[i].Domain < conflicts[j].Domain
			}
			return conflicts[i].ID < conflicts[j].ID
		})
		if len(conflicts) > limit {
			conflicts = conflicts[:limit]
		}
	}
	return hints, conflicts, nil
}

func detectOpposingDirective(aFolded, bFolded string) string {
	type dirPair struct {
		pos   []string
		neg   []string
		label string
	}
	pairs := []dirPair{
		{pos: []string{"always"}, neg: []string{"never"}, label: "opposing directive: always vs never"},
		{pos: []string{"use"}, neg: []string{"avoid", "do not", "dont"}, label: "opposing directive: use vs avoid/do not"},
		{pos: []string{"enable"}, neg: []string{"disable"}, label: "opposing directive: enable vs disable"},
		{pos: []string{"sync", "synchronous"}, neg: []string{"async", "asynchronous"}, label: "opposing directive: sync vs async"},
	}
	hasAny := func(text string, terms []string) bool {
		for _, term := range terms {
			if containsMatch(text, term) {
				return true
			}
		}
		return false
	}
	for _, p := range pairs {
		if (hasAny(aFolded, p.pos) && hasAny(bFolded, p.neg)) ||
			(hasAny(aFolded, p.neg) && hasAny(bFolded, p.pos)) {
			return p.label
		}
	}
	return ""
}

func splitRecordRef(rawRef, defaultDomain string) (string, string) {
	ref := strings.TrimSpace(rawRef)
	if ref == "" {
		return "", ""
	}
	if dom, id, ok := strings.Cut(ref, "/"); ok {
		return strings.TrimSpace(dom), strings.TrimSpace(id)
	}
	return strings.TrimSpace(defaultDomain), ref
}

func normalizeStatus(raw string) (string, error) {
	st := strings.ToLower(strings.TrimSpace(raw))
	switch st {
	case "", statusActive:
		return st, nil
	case statusSuperseded, statusArchived:
		return st, nil
	default:
		return "", fmt.Errorf("invalid status %q: must be active, superseded, or archived", raw)
	}
}

func isRecordActive(rec ExperienceRecord) bool {
	st := strings.ToLower(strings.TrimSpace(rec.Status))
	return st == "" || st == statusActive
}

func (s *Store) removeDomainFiles(dirName, dirPath string) error {
	recordsPath := filepath.Join(dirPath, recordsFileName)
	if err := removeIfExists(recordsPath); err != nil {
		return err
	}
	if err := removeIfExists(filepath.Join(dirPath, experienceFileName)); err != nil {
		return err
	}
	s.deleteCachedDomain(dirName)
	if err := os.Remove(dirPath); err != nil && !os.IsNotExist(err) {
		// Leave directory if it contains unrelated files (e.g. legacy Library entries).
		if entries, readErr := os.ReadDir(dirPath); readErr != nil || len(entries) == 0 {
			return err
		}
	}
	return nil
}

func isWindowsReservedName(name string) bool {
	base := name
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func validateDomainSegment(rawDomain, seg string) error {
	if seg == "" || seg == "." || seg == ".." {
		return fmt.Errorf("invalid domain %q: unsafe path segment", rawDomain)
	}
	if strings.ContainsRune(seg, ':') {
		return fmt.Errorf("invalid domain %q: colon is not allowed", rawDomain)
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return fmt.Errorf("invalid domain %q: trailing dot or space is not allowed", rawDomain)
	}
	if isWindowsReservedName(seg) {
		return fmt.Errorf("invalid domain %q: reserved device name", rawDomain)
	}
	return nil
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
			if err := validateDomainSegment(rawDomain, strings.TrimSpace(seg)); err != nil {
				return "", "", err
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
	if err := validateDomainSegment(rawDomain, dirName); err != nil {
		return "", "", err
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

func normalizeUniqueStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeTags(tags []string) []string {
	return normalizeUniqueStrings(tags)
}

func normalizeLinks(links []string) []string {
	return normalizeUniqueStrings(links)
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r == 0 || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func normalizeFileAnchor(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("invalid file %q: contains null byte", raw)
	}
	if hasControlRune(s) {
		return "", fmt.Errorf("invalid file %q: contains control character", raw)
	}
	if err := rejectSecrets("file", s); err != nil {
		return "", err
	}
	if strings.Contains(s, "://") {
		return "", fmt.Errorf("invalid file %q: URLs are not allowed", raw)
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) {
		return "", fmt.Errorf("invalid file %q: absolute path is not allowed", raw)
	}
	if len(s) >= 2 && isASCIIAlpha(s[0]) && s[1] == ':' {
		return "", fmt.Errorf("invalid file %q: drive-qualified path is not allowed", raw)
	}
	if filepath.IsAbs(s) || filepath.VolumeName(s) != "" {
		return "", fmt.Errorf("invalid file %q: absolute path is not allowed", raw)
	}
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		return "", fmt.Errorf("invalid file %q: home-relative path is not allowed", raw)
	}

	norm := strings.ReplaceAll(s, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", fmt.Errorf("invalid file %q: parent traversal '..' is not allowed", raw)
		}
		if strings.ContainsRune(seg, ':') {
			return "", fmt.Errorf("invalid file %q: colon is not allowed in path segment", raw)
		}
	}

	cleaned := path.Clean(norm)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("invalid file %q: unsafe path", raw)
	}
	if utf8.RuneCountInString(cleaned) > maxFileRunes {
		return "", fmt.Errorf("file exceeds maximum length of %d characters", maxFileRunes)
	}
	if err := rejectSecrets("file", cleaned); err != nil {
		return "", err
	}
	return cleaned, nil
}

func normalizeFiles(files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	for _, raw := range files {
		norm, err := normalizeFileAnchor(raw)
		if err != nil {
			return nil, err
		}
		if norm == "" {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) > maxFilesCount {
		return nil, fmt.Errorf("files exceeds maximum count of %d items", maxFilesCount)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func filterSafeFiles(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, minInt(len(files), maxFilesCount))
	for _, raw := range files {
		norm, err := normalizeFileAnchor(raw)
		if err != nil || norm == "" {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
		if len(out) >= maxFilesCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeSymbolAnchor(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("invalid symbol %q: contains null byte", raw)
	}
	if hasControlRune(s) {
		return "", fmt.Errorf("invalid symbol %q: contains control character", raw)
	}
	if utf8.RuneCountInString(s) > maxSymbolRunes {
		return "", fmt.Errorf("symbol exceeds maximum length of %d characters", maxSymbolRunes)
	}
	if err := rejectSecrets("symbol", s); err != nil {
		return "", err
	}
	return s, nil
}

func normalizeSymbols(symbols []string) ([]string, error) {
	if len(symbols) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(symbols))
	out := make([]string, 0, len(symbols))
	for _, raw := range symbols {
		norm, err := normalizeSymbolAnchor(raw)
		if err != nil {
			return nil, err
		}
		if norm == "" {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	if len(out) > maxSymbolsCount {
		return nil, fmt.Errorf("symbols exceeds maximum count of %d items", maxSymbolsCount)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func filterSafeSymbols(symbols []string) []string {
	if len(symbols) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(symbols))
	out := make([]string, 0, minInt(len(symbols), maxSymbolsCount))
	for _, raw := range symbols {
		norm, err := normalizeSymbolAnchor(raw)
		if err != nil || norm == "" {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
		if len(out) >= maxSymbolsCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func unionExactCapped(a, b []string, capN int) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, minInt(len(a)+len(b), capN))
	for _, src := range [][]string{a, b} {
		for _, raw := range src {
			item := strings.TrimSpace(raw)
			if item == "" {
				continue
			}
			if _, exists := seen[item]; exists {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
			if len(out) >= capN {
				return out
			}
		}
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

func readFileLimitedRegular(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file %s", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file %s exceeds maximum size of %d bytes", path, maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fInfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fInfo.Mode().IsRegular() || !os.SameFile(info, fInfo) {
		return nil, fmt.Errorf("refusing non-regular or replaced file %s", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds maximum size of %d bytes", path, maxBytes)
	}
	return data, nil
}

func readRecordsFile(path string) ([]ExperienceRecord, error) {
	data, err := readFileLimitedRegular(path, maxRecordsFileBytes)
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
	return writeFileAtomicMode(path, data, 0o644)
}

func writeFileAtomicMode(path string, data []byte, perm os.FileMode) error {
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
	if err := os.Chmod(tmpPath, perm); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

func (s *Store) writeDomainFiles(dirName, dirPath, domain string, records []ExperienceRecord, expected *diskSnapshot) error {
	_ = dirName
	recPath := filepath.Join(dirPath, recordsFileName)
	if expected != nil {
		if err := verifyDiskSnapshot(recPath, *expected); err != nil {
			return err
		}
	}
	payload, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("encode records: %w", err)
	}
	payload = append(payload, '\n')
	if err := writeFileAtomic(recPath, payload); err != nil {
		return err
	}
	md := renderExperienceMD(domain, records)
	return writeFileAtomic(filepath.Join(dirPath, experienceFileName), []byte(md))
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
	buckets, err := s.readAllDomainRecordsCachedLocked()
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
		if st := singleLine(rec.Status); st != "" && st != statusActive {
			b.WriteString(fmt.Sprintf("- **status**: %s\n", st))
		}
		if vf := singleLine(rec.ValidFrom); vf != "" {
			b.WriteString(fmt.Sprintf("- **valid_from**: %s\n", vf))
		}
		if vt := singleLine(rec.ValidTo); vt != "" {
			b.WriteString(fmt.Sprintf("- **valid_to**: %s\n", vt))
		}
		if sb := singleLine(rec.SupersededBy); sb != "" {
			b.WriteString(fmt.Sprintf("- **superseded_by**: %s\n", sb))
		}
		if len(rec.Supersedes) > 0 {
			safeSup := make([]string, len(rec.Supersedes))
			for i, sp := range rec.Supersedes {
				safeSup[i] = singleLine(sp)
			}
			b.WriteString(fmt.Sprintf("- **supersedes**: %s\n", strings.Join(safeSup, ", ")))
		}
		b.WriteString(fmt.Sprintf("- **updated_at**: %s\n", rec.UpdatedAt))
		if rec.Project != "" {
			b.WriteString(fmt.Sprintf("- **project**: %s\n", singleLine(rec.Project)))
		}
		if rec.Task != "" {
			b.WriteString(fmt.Sprintf("- **task**: %s\n", singleLine(rec.Task)))
		}
		if len(rec.Tags) > 0 {
			safeTags := make([]string, len(rec.Tags))
			for i, t := range rec.Tags {
				safeTags[i] = singleLine(t)
			}
			b.WriteString(fmt.Sprintf("- **tags**: %s\n", strings.Join(safeTags, ", ")))
		}
		if len(rec.Links) > 0 {
			safeLinks := make([]string, len(rec.Links))
			for i, l := range rec.Links {
				safeLinks[i] = singleLine(l)
			}
			b.WriteString(fmt.Sprintf("- **links**: %s\n", strings.Join(safeLinks, ", ")))
		}
		if len(rec.Files) > 0 {
			safeFiles := make([]string, len(rec.Files))
			for i, f := range rec.Files {
				safeFiles[i] = singleLine(f)
			}
			b.WriteString(fmt.Sprintf("- **files**: %s\n", strings.Join(safeFiles, ", ")))
		}
		if len(rec.Symbols) > 0 {
			safeSymbols := make([]string, len(rec.Symbols))
			for i, sym := range rec.Symbols {
				safeSymbols[i] = singleLine(sym)
			}
			b.WriteString(fmt.Sprintf("- **symbols**: %s\n", strings.Join(safeSymbols, ", ")))
		}
		if rec.Hits > 0 || rec.HelpfulCount > 0 || rec.StaleCount > 0 {
			b.WriteString(fmt.Sprintf("- **stats**: hits=%d, helpful=%d, stale=%d\n", rec.Hits, rec.HelpfulCount, rec.StaleCount))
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

		var hits, helpful, stale int
		seenProj := make(map[string]struct{})
		var projects []string
		for _, rec := range b.records {
			hits += rec.Hits
			helpful += rec.HelpfulCount
			stale += rec.StaleCount
			if p := singleLine(rec.Project); p != "" {
				key := strings.ToLower(p)
				if _, ok := seenProj[key]; !ok {
					seenProj[key] = struct{}{}
					projects = append(projects, p)
				}
			}
		}
		if len(projects) > 0 {
			sort.Strings(projects)
			out.WriteString(fmt.Sprintf("- projects: %s\n", strings.Join(projects, ", ")))
		}
		if hits > 0 || helpful > 0 || stale > 0 {
			out.WriteString(fmt.Sprintf("- stats: hits=%d, helpful=%d, stale=%d\n", hits, helpful, stale))
		}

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
	if r < 0x1100 {
		return false
	}
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func hasCJKRune(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			for _, r := range s[i:] {
				if isCJKRune(r) {
					return true
				}
			}
			return false
		}
	}
	return false
}

func isWordChar(r rune) bool {
	if r < utf8.RuneSelf {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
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
