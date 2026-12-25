package exp

import (
	"fmt"
	"hash/fnv"
	"math/bits"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultConsolidateMinSim    = 0.55
	defaultConsolidateMergeSim  = 0.80
	defaultConsolidateMaxLesson = 1200
	defaultConsolidateStaleMin  = 2
	simhashHammingThreshold     = 22
	fragmentedMinDomains        = 4
	fragmentedMaxAvgPerDomain   = 3.0
)

// ConsolidateOptions configures Store.Consolidate analysis and optional cleanup.
type ConsolidateOptions struct {
	DryRun         bool    `json:"dry_run,omitempty"`
	Project        string  `json:"project,omitempty"`
	Domain         string  `json:"domain,omitempty"`
	MinSimilarity  float64 `json:"min_similarity,omitempty"`
	MaxLessonRunes int     `json:"max_lesson_runes,omitempty"`
	StaleThreshold int     `json:"stale_threshold,omitempty"`
}

// DuplicateCluster groups near-duplicate records sharing a canonical keeper.
type DuplicateCluster struct {
	KeeperRef  string   `json:"keeper_ref"`
	MemberRefs []string `json:"member_refs"`
	SameDomain bool     `json:"same_domain"`
	Similarity float64  `json:"similarity"`
	AutoMerged bool     `json:"auto_merged,omitempty"`
}

// FragmentedProject flags a project spread thinly across many domains.
type FragmentedProject struct {
	Project     string   `json:"project"`
	DomainCount int      `json:"domain_count"`
	RecordCount int      `json:"record_count"`
	AvgPerDom   float64  `json:"avg_per_domain"`
	Domains     []string `json:"domains"`
}

// OversizedRecord flags a record whose lesson exceeds MaxLessonRunes.
type OversizedRecord struct {
	Ref         string `json:"ref"`
	LessonRunes int    `json:"lesson_runes"`
	Cue         string `json:"cue"`
}

// StaleCandidate flags a record with repeated or net-negative stale feedback.
type StaleCandidate struct {
	Ref          string `json:"ref"`
	StaleCount   int    `json:"stale_count"`
	HelpfulCount int    `json:"helpful_count"`
	Confidence   string `json:"confidence"`
	Archived     bool   `json:"archived,omitempty"`
}

// ConsolidateReport summarizes findings and mutations performed by Consolidate.
type ConsolidateReport struct {
	DryRun             bool                `json:"dry_run"`
	ScannedRecords     int                 `json:"scanned_records"`
	DuplicateClusters  []DuplicateCluster  `json:"duplicate_clusters,omitempty"`
	FragmentedProjects []FragmentedProject `json:"fragmented_projects,omitempty"`
	OversizedRecords   []OversizedRecord   `json:"oversized_records,omitempty"`
	StaleCandidates    []StaleCandidate    `json:"stale_candidates,omitempty"`
	MergedCount        int                 `json:"merged_count,omitempty"`
	SupersededCount    int                 `json:"superseded_count,omitempty"`
	ArchivedCount      int                 `json:"archived_count,omitempty"`
}

// simhash64 computes a 64-bit SimHash fingerprint over code-aware tokens.
func simhash64(tokens []string) uint64 {
	if len(tokens) == 0 {
		return 0
	}
	var weights [64]int
	h := fnv.New64a()
	for _, tok := range tokens {
		h.Reset()
		_, _ = h.Write([]byte(tok))
		v := h.Sum64()
		for b := 0; b < 64; b++ {
			if (v>>uint(b))&1 == 1 {
				weights[b]++
			} else {
				weights[b]--
			}
		}
	}
	var out uint64
	for b := 0; b < 64; b++ {
		if weights[b] > 0 {
			out |= 1 << uint(b)
		}
	}
	return out
}

func chooseKeeper(a, b ExperienceRecord) bool {
	if ca, cb := confidenceRank(a.Confidence), confidenceRank(b.Confidence); ca != cb {
		return ca > cb
	}
	na, nb := a.HelpfulCount-a.StaleCount, b.HelpfulCount-b.StaleCount
	if na != nb {
		return na > nb
	}
	if cmp := compareTimestampsDesc(a.UpdatedAt, b.UpdatedAt); cmp != 0 {
		return cmp < 0
	}
	if a.Domain != b.Domain {
		return a.Domain < b.Domain
	}
	return a.ID < b.ID
}

// Consolidate inspects active experience records for near-duplicates,
// fragmented projects, oversized lessons, and stale feedback. When DryRun is
// false, very high-similarity same-domain duplicates (>= 0.80) are merged with
// older records marked status="superseded", and clearly stale records
// (StaleCount >= 3 && HelpfulCount == 0) are marked status="archived". Records
// are never hard-deleted.
func (s *Store) Consolidate(opts ConsolidateOptions) (ConsolidateReport, error) {
	minSim := opts.MinSimilarity
	if minSim <= 0 {
		minSim = defaultConsolidateMinSim
	}
	maxLesson := opts.MaxLessonRunes
	if maxLesson <= 0 {
		maxLesson = defaultConsolidateMaxLesson
	}
	staleMin := opts.StaleThreshold
	if staleMin <= 0 {
		staleMin = defaultConsolidateStaleMin
	}
	filterProj := strings.TrimSpace(opts.Project)
	filterDom := strings.TrimSpace(opts.Domain)

	if opts.DryRun {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.consolidateLocked(opts, minSim, maxLesson, staleMin, filterProj, filterDom, true)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fl, err := s.acquireFileLock()
	if err != nil {
		return ConsolidateReport{}, err
	}
	defer fl.unlock()

	return s.consolidateLocked(opts, minSim, maxLesson, staleMin, filterProj, filterDom, false)
}

func (s *Store) consolidateLocked(
	opts ConsolidateOptions,
	minSim float64,
	maxLesson int,
	staleMin int,
	filterProj string,
	filterDom string,
	dryRun bool,
) (ConsolidateReport, error) {
	report := ConsolidateReport{DryRun: dryRun}

	var buckets []domainBucket
	var err error
	if filterDom != "" {
		dirName, dirPath, rErr := s.resolveDomainDir(filterDom)
		if rErr != nil {
			return report, rErr
		}
		recs, lErr := s.loadDomainCached(dirName, filepath.Join(dirPath, recordsFileName))
		if lErr != nil {
			return report, lErr
		}
		if len(recs) > 0 {
			buckets = []domainBucket{{dirName: dirName, domain: recs[0].Domain, records: recs}}
		}
	} else {
		buckets, err = s.readAllDomainRecordsCachedLocked()
		if err != nil {
			return report, err
		}
	}
	if len(buckets) == 0 {
		return report, nil
	}

	type item struct {
		bucketIdx int
		recIdx    int
		rec       ExperienceRecord
		ref       string
		tokens    []string
		tset      map[string]struct{}
		hash      uint64
	}
	var items []item
	projDomains := make(map[string]map[string]struct{})
	projCounts := make(map[string]int)

	for bi, b := range buckets {
		for ri, rec := range b.records {
			if !isRecordActive(rec) {
				continue
			}
			if filterProj != "" && !strings.EqualFold(strings.TrimSpace(rec.Project), filterProj) {
				continue
			}
			toks := tokenizeCodeAware(rec.Cue)
			ref := rec.Domain + "/" + rec.ID
			items = append(items, item{
				bucketIdx: bi,
				recIdx:    ri,
				rec:       rec,
				ref:       ref,
				tokens:    toks,
				tset:      tokenSet(toks),
				hash:      simhash64(toks),
			})
			if p := strings.TrimSpace(rec.Project); p != "" {
				if projDomains[p] == nil {
					projDomains[p] = make(map[string]struct{})
				}
				projDomains[p][rec.Domain] = struct{}{}
				projCounts[p]++
			}
			if lr := utf8.RuneCountInString(rec.Lesson); lr > maxLesson {
				report.OversizedRecords = append(report.OversizedRecords, OversizedRecord{
					Ref:         ref,
					LessonRunes: lr,
					Cue:         rec.Cue,
				})
			}
		}
	}
	report.ScannedRecords = len(items)

	// Fragmented projects: >= 4 domains with avg <= 3 records per domain.
	for proj, domSet := range projDomains {
		dc := len(domSet)
		rc := projCounts[proj]
		avg := float64(rc) / float64(dc)
		if dc >= fragmentedMinDomains && avg <= fragmentedMaxAvgPerDomain {
			doms := make([]string, 0, dc)
			for d := range domSet {
				doms = append(doms, d)
			}
			sort.Strings(doms)
			report.FragmentedProjects = append(report.FragmentedProjects, FragmentedProject{
				Project:     proj,
				DomainCount: dc,
				RecordCount: rc,
				AvgPerDom:   roundScore(avg),
				Domains:     doms,
			})
		}
	}
	sort.Slice(report.FragmentedProjects, func(i, j int) bool {
		return report.FragmentedProjects[i].Project < report.FragmentedProjects[j].Project
	})

	// Near-duplicate detection via SimHash Hamming filter + exact Jaccard.
	n := len(items)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	maxPairSim := make(map[[2]int]float64)

	for i := 0; i < n; i++ {
		if len(items[i].tset) == 0 {
			continue
		}
		for j := i + 1; j < n; j++ {
			if len(items[j].tset) == 0 {
				continue
			}
			if n > 200 && bits.OnesCount64(items[i].hash^items[j].hash) > simhashHammingThreshold {
				continue
			}
			sim := jaccardSimilarity(items[i].tset, items[j].tset)
			if sim >= minSim {
				union(i, j)
				maxPairSim[[2]int{i, j}] = sim
			}
		}
	}

	groups := make(map[int][]int)
	for i := 0; i < n; i++ {
		r := find(i)
		groups[r] = append(groups[r], i)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	modifiedBuckets := make(map[int]bool)
	mergedKeepers := make(map[[2]int]bool)

	var groupKeys []int
	for root, members := range groups {
		if len(members) > 1 {
			groupKeys = append(groupKeys, root)
		}
	}
	sort.Ints(groupKeys)

	for _, root := range groupKeys {
		members := groups[root]
		keeperPos := members[0]
		for _, m := range members[1:] {
			if chooseKeeper(items[m].rec, items[keeperPos].rec) {
				keeperPos = m
			}
		}
		sameDom := true
		minClusterSim := 1.0
		keeperDom := items[keeperPos].rec.Domain
		memberRefs := make([]string, 0, len(members)-1)
		var maxSim float64
		for _, m := range members {
			if m == keeperPos {
				continue
			}
			if items[m].rec.Domain != keeperDom {
				sameDom = false
			}
			memberRefs = append(memberRefs, items[m].ref)
			a, b := keeperPos, m
			if a > b {
				a, b = b, a
			}
			sim := maxPairSim[[2]int{a, b}]
			if sim == 0 {
				sim = jaccardSimilarity(items[keeperPos].tset, items[m].tset)
			}
			if sim > maxSim {
				maxSim = sim
			}
			if sim < minClusterSim {
				minClusterSim = sim
			}
		}
		sort.Strings(memberRefs)
		cluster := DuplicateCluster{
			KeeperRef:  items[keeperPos].ref,
			MemberRefs: memberRefs,
			SameDomain: sameDom,
			Similarity: roundScore(maxSim),
		}

		// Auto-merge only very high-similarity same-domain duplicates.
		if !dryRun && sameDom && minClusterSim >= defaultConsolidateMergeSim {
			kb := items[keeperPos].bucketIdx
			kr := items[keeperPos].recIdx
			keeper := buckets[kb].records[kr]
			keeperRef := items[keeperPos].ref
			for _, m := range members {
				if m == keeperPos {
					continue
				}
				mb := items[m].bucketIdx
				mr := items[m].recIdx
				dup := buckets[mb].records[mr]
				keeper = mergeRecord(keeper, dup, keeper.Domain)
				dup.Status = statusSuperseded
				dup.ValidTo = now
				dup.SupersededBy = keeperRef
				dup.UpdatedAt = now
				buckets[mb].records[mr] = dup
				modifiedBuckets[mb] = true
				report.MergedCount++
				report.SupersededCount++
			}
			keeper.UpdatedAt = now
			buckets[kb].records[kr] = keeper
			modifiedBuckets[kb] = true
			mergedKeepers[[2]int{kb, kr}] = true
			cluster.AutoMerged = true
		}

		report.DuplicateClusters = append(report.DuplicateClusters, cluster)
	}

	// Stale detection and safe archiving (never hard-delete).
	for _, it := range items {
		rec := buckets[it.bucketIdx].records[it.recIdx]
		if !isRecordActive(rec) {
			continue
		}
		if rec.StaleCount >= staleMin || rec.StaleCount > rec.HelpfulCount {
			cand := StaleCandidate{
				Ref:          it.ref,
				StaleCount:   rec.StaleCount,
				HelpfulCount: rec.HelpfulCount,
				Confidence:   rec.Confidence,
			}
			if !dryRun && rec.StaleCount >= 3 && rec.HelpfulCount == 0 && !mergedKeepers[[2]int{it.bucketIdx, it.recIdx}] {
				rec.Status = statusArchived
				rec.ValidTo = now
				rec.UpdatedAt = now
				buckets[it.bucketIdx].records[it.recIdx] = rec
				modifiedBuckets[it.bucketIdx] = true
				cand.Archived = true
				report.ArchivedCount++
			}
			report.StaleCandidates = append(report.StaleCandidates, cand)
		}
	}

	if !dryRun && len(modifiedBuckets) > 0 {
		for bi := range modifiedBuckets {
			b := buckets[bi]
			dirPath := filepath.Join(s.Root, b.dirName)
			recPath := filepath.Join(dirPath, recordsFileName)
			sortRecordsByUpdatedDesc(b.records)
			displayDomain := b.domain
			if len(b.records) > 0 && strings.TrimSpace(b.records[0].Domain) != "" {
				displayDomain = b.records[0].Domain
			}
			if err := s.writeDomainFiles(b.dirName, dirPath, displayDomain, b.records, nil); err != nil {
				return report, fmt.Errorf("consolidate write domain %s: %w", b.dirName, err)
			}
			s.setCachedDomain(b.dirName, b.records, recPath)
		}
		if err := s.rebuildIndexLocked(); err != nil {
			return report, err
		}
	}

	_ = opts
	return report, nil
}
