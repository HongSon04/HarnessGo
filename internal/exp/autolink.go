package exp

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	defaultAutoLinkMinSimilarity = 0.14
	defaultAutoLinkMaxPerRecord  = 4
	autoLinkContextMinBase       = 0.12
	autoLinkTokenWeight          = 0.55
	autoLinkTagWeight            = 0.20
	autoLinkAnchorWeight         = 0.25
	autoLinkSameProjectLift      = 0.08
	autoLinkSameDomainLift       = 0.05
)

// AutoLinkOptions configures Store.AutoLink.
type AutoLinkOptions struct {
	DryRun            bool    `json:"dry_run,omitempty"`
	Domain            string  `json:"domain,omitempty"`
	Project           string  `json:"project,omitempty"`
	MinSimilarity     float64 `json:"min_similarity,omitempty"`
	MaxLinksPerRecord int     `json:"max_links_per_record,omitempty"`
	SameDomainOnly    bool    `json:"same_domain_only,omitempty"`
}

// AutoLinkEdge represents one directed link edge proposed or applied by AutoLink.
type AutoLinkEdge struct {
	From   string  `json:"from"`
	To     string  `json:"to"`
	Score  float64 `json:"score"`
	Reason string  `json:"reason"`
}

// AutoLinkReport summarizes planned or applied edges from Store.AutoLink.
type AutoLinkReport struct {
	DryRun         bool           `json:"dry_run"`
	ScannedRecords int            `json:"scanned_records"`
	RecordsUpdated int            `json:"records_updated"`
	EdgesAdded     int            `json:"edges_added"`
	ProposedEdges  []AutoLinkEdge `json:"proposed_edges,omitempty"`
}

// UpgradeOptions configures Store.Upgrade for non-destructive legacy store
// modernization.
type UpgradeOptions struct {
	DryRun                bool    `json:"dry_run,omitempty"`
	IncludeConsolidate    bool    `json:"include_consolidate,omitempty"`
	AutoLinkMinSimilarity float64 `json:"auto_link_min_similarity,omitempty"`
	Domain                string  `json:"domain,omitempty"`
	Project               string  `json:"project,omitempty"`
}

// UpgradeReport summarizes planned or applied modernization actions from
// Store.Upgrade.
type UpgradeReport struct {
	DryRun              bool               `json:"dry_run"`
	ScannedRecords      int                `json:"scanned_records"`
	ValidFromBackfilled int                `json:"valid_from_backfilled"`
	AnchorsBackfilled   int                `json:"anchors_backfilled"`
	LinksAdded          int                `json:"links_added"`
	BOMsStripped        int                `json:"boms_stripped"`
	DomainsRewritten    int                `json:"domains_rewritten"`
	Consolidate         *ConsolidateReport `json:"consolidate,omitempty"`
	AutoLink            *AutoLinkReport    `json:"auto_link,omitempty"`
}

type freshDomainBucket struct {
	dirName string
	dirPath string
	domain  string
	records []ExperienceRecord
	snap    diskSnapshot
}

// AutoLink analyzes active records and adds high-precision bidirectional
// causal/related links without duplicating existing links or exceeding
// maxLinksCount. DryRun computes exact counts and proposed edges with zero
// disk writes. Applying AutoLink is strictly idempotent on subsequent runs.
func (s *Store) AutoLink(opts AutoLinkOptions) (AutoLinkReport, error) {
	if opts.DryRun {
		s.mu.RLock()
		defer s.mu.RUnlock()
		buckets, err := s.readFreshDomainBucketsLocked(opts.Domain)
		if err != nil {
			return AutoLinkReport{}, err
		}
		report, _ := computeAutoLinkOnBuckets(buckets, opts)
		return report, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fl, err := s.acquireFileLock()
	if err != nil {
		return AutoLinkReport{}, err
	}
	defer fl.unlock()

	buckets, err := s.readFreshDomainBucketsLocked(opts.Domain)
	if err != nil {
		return AutoLinkReport{}, err
	}
	report, modified := computeAutoLinkOnBuckets(buckets, opts)
	if len(modified) == 0 {
		return report, nil
	}

	for bi := range buckets {
		if !modified[bi] {
			continue
		}
		b := buckets[bi]
		sortRecordsByUpdatedDesc(b.records)
		displayDomain := b.domain
		if len(b.records) > 0 && strings.TrimSpace(b.records[0].Domain) != "" {
			displayDomain = b.records[0].Domain
		}
		if err := s.writeDomainFiles(b.dirName, b.dirPath, displayDomain, b.records, &b.snap); err != nil {
			return report, fmt.Errorf("autolink write domain %s: %w", b.dirName, err)
		}
		s.setCachedDomain(b.dirName, b.records, filepath.Join(b.dirPath, recordsFileName))
	}
	if err := s.rebuildIndexLocked(); err != nil {
		return report, err
	}
	return report, nil
}

// Upgrade non-destructively modernizes legacy v0.1.0-v2.0.0 experience stores:
// strips UTF-8 BOMs, backfills ValidFrom and code anchors (Files/Symbols),
// runs AutoLink, rewrites clean EXPERIENCE.md and INDEX.md, and optionally
// runs Consolidate. Records are never hard-deleted.
func (s *Store) Upgrade(opts UpgradeOptions) (UpgradeReport, error) {
	if opts.DryRun {
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.upgradeLocked(opts, true)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	fl, err := s.acquireFileLock()
	if err != nil {
		return UpgradeReport{}, err
	}
	defer fl.unlock()

	return s.upgradeLocked(opts, false)
}

func (s *Store) upgradeLocked(opts UpgradeOptions, dryRun bool) (UpgradeReport, error) {
	report := UpgradeReport{DryRun: dryRun}

	filterDom := strings.TrimSpace(opts.Domain)
	filterProj := strings.TrimSpace(opts.Project)

	indexPath := filepath.Join(s.Root, indexFileName)
	indexHadBOM := fileHasUTF8BOM(indexPath)
	if indexHadBOM {
		report.BOMsStripped++
	}

	buckets, err := s.readFreshDomainBucketsLocked(filterDom)
	if err != nil {
		return report, err
	}

	if len(buckets) == 0 {
		if !dryRun && indexHadBOM {
			if err := s.rebuildIndexLocked(); err != nil {
				return report, err
			}
		}
		return report, nil
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	dirtyDomains := make(map[int]bool)

	for bi := range buckets {
		b := &buckets[bi]
		recPath := filepath.Join(b.dirPath, recordsFileName)
		expPath := filepath.Join(b.dirPath, experienceFileName)

		if fileHasUTF8BOM(recPath) {
			report.BOMsStripped++
			dirtyDomains[bi] = true
		}
		if fileHasUTF8BOM(expPath) {
			report.BOMsStripped++
			dirtyDomains[bi] = true
		}

		for ri := range b.records {
			rec := &b.records[ri]
			if filterProj != "" && !strings.EqualFold(strings.TrimSpace(rec.Project), filterProj) {
				continue
			}
			report.ScannedRecords++

			if strings.TrimSpace(rec.ValidFrom) == "" {
				vf := strings.TrimSpace(rec.CreatedAt)
				if vf == "" {
					vf = strings.TrimSpace(rec.UpdatedAt)
				}
				if vf == "" {
					vf = now
				} else if _, pErr := parseTimestamp(vf); pErr != nil {
					if u := strings.TrimSpace(rec.UpdatedAt); u != "" {
						if _, uErr := parseTimestamp(u); uErr == nil {
							vf = u
						} else {
							vf = now
						}
					} else {
						vf = now
					}
				}
				rec.ValidFrom = vf
				report.ValidFromBackfilled++
				dirtyDomains[bi] = true
			}

			if len(rec.Files) == 0 || len(rec.Symbols) == 0 {
				extFiles, extSymbols := ExtractCodeAnchors(rec.Cue, rec.Lesson, rec.Edits, rec.Evidence)
				safeFiles := filterSafeFiles(extFiles)
				safeSymbols := filterSafeSymbols(extSymbols)
				anchored := false
				if len(rec.Files) == 0 && len(safeFiles) > 0 {
					rec.Files = safeFiles
					anchored = true
				}
				if len(rec.Symbols) == 0 && len(safeSymbols) > 0 {
					rec.Symbols = safeSymbols
					anchored = true
				}
				if anchored {
					report.AnchorsBackfilled++
					dirtyDomains[bi] = true
				}
			}
		}
	}

	// Run AutoLink on in-memory upgraded buckets so DryRun sees backfilled anchors too.
	autoOpts := AutoLinkOptions{
		DryRun:        dryRun,
		Domain:        filterDom,
		Project:       filterProj,
		MinSimilarity: opts.AutoLinkMinSimilarity,
	}
	autoRep, linkModified := computeAutoLinkOnBuckets(buckets, autoOpts)
	report.AutoLink = &autoRep
	report.LinksAdded = autoRep.EdgesAdded
	for bi := range linkModified {
		dirtyDomains[bi] = true
	}

	// Also mark domains whose EXPERIENCE.md is missing or out-of-date with modern rendering.
	for bi := range buckets {
		if dirtyDomains[bi] {
			continue
		}
		b := buckets[bi]
		displayDomain := b.domain
		if len(b.records) > 0 && strings.TrimSpace(b.records[0].Domain) != "" {
			displayDomain = b.records[0].Domain
		}
		sorted := cloneRecords(b.records)
		sortRecordsByUpdatedDesc(sorted)
		expectedMD := renderExperienceMD(displayDomain, sorted)
		expPath := filepath.Join(b.dirPath, experienceFileName)
		existingMD, rErr := os.ReadFile(expPath)
		if rErr != nil || !bytes.Equal(existingMD, []byte(expectedMD)) {
			dirtyDomains[bi] = true
		}
	}

	report.DomainsRewritten = len(dirtyDomains)

	if !dryRun {
		for bi := range buckets {
			if !dirtyDomains[bi] {
				continue
			}
			b := buckets[bi]
			sortRecordsByUpdatedDesc(b.records)
			displayDomain := b.domain
			if len(b.records) > 0 && strings.TrimSpace(b.records[0].Domain) != "" {
				displayDomain = b.records[0].Domain
			}
			if err := s.writeDomainFiles(b.dirName, b.dirPath, displayDomain, b.records, &b.snap); err != nil {
				return report, fmt.Errorf("upgrade write domain %s: %w", b.dirName, err)
			}
			s.setCachedDomain(b.dirName, b.records, filepath.Join(b.dirPath, recordsFileName))
		}

		needIndex := len(dirtyDomains) > 0 || indexHadBOM
		if !needIndex {
			if _, statErr := os.Stat(indexPath); os.IsNotExist(statErr) {
				needIndex = true
			}
		}
		if needIndex {
			if err := s.rebuildIndexLocked(); err != nil {
				return report, err
			}
		}
	}

	if opts.IncludeConsolidate {
		consOpts := ConsolidateOptions{
			DryRun:  dryRun,
			Domain:  filterDom,
			Project: filterProj,
		}
		consRep, err := s.consolidateLocked(
			consOpts,
			defaultConsolidateMinSim,
			defaultConsolidateMaxLesson,
			defaultConsolidateStaleMin,
			filterProj,
			filterDom,
			dryRun,
		)
		if err != nil {
			return report, err
		}
		report.Consolidate = &consRep
	}

	return report, nil
}

func (s *Store) readFreshDomainBucketsLocked(filterDomain string) ([]freshDomainBucket, error) {
	trimmed := strings.TrimSpace(filterDomain)
	if trimmed != "" {
		dirName, dirPath, err := s.resolveDomainDir(trimmed)
		if err != nil {
			return nil, err
		}
		recPath := filepath.Join(dirPath, recordsFileName)
		recs, snap, err := readRecordsFileWithStat(recPath)
		if err != nil {
			return nil, err
		}
		if !snap.exists || len(recs) == 0 {
			return nil, nil
		}
		displayDom := strings.TrimSpace(recs[0].Domain)
		if displayDom == "" {
			displayDom = trimmed
		}
		return []freshDomainBucket{{
			dirName: dirName,
			dirPath: dirPath,
			domain:  displayDom,
			records: recs,
			snap:    snap,
		}}, nil
	}

	entries, err := os.ReadDir(s.Root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var buckets []freshDomainBucket
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		dirPath := filepath.Join(s.Root, dirName)
		recPath := filepath.Join(dirPath, recordsFileName)
		recs, snap, err := readRecordsFileWithStat(recPath)
		if err != nil {
			return nil, err
		}
		if !snap.exists || len(recs) == 0 {
			continue
		}
		displayDom := strings.TrimSpace(recs[0].Domain)
		if displayDom == "" {
			displayDom = dirName
		}
		buckets = append(buckets, freshDomainBucket{
			dirName: dirName,
			dirPath: dirPath,
			domain:  displayDom,
			records: recs,
			snap:    snap,
		})
	}
	slices.SortFunc(buckets, func(a, b freshDomainBucket) int {
		if c := cmp.Compare(strings.ToLower(a.domain), strings.ToLower(b.domain)); c != 0 {
			return c
		}
		return cmp.Compare(a.dirName, b.dirName)
	})
	return buckets, nil
}

func fileHasUTF8BOM(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < int64(len(utf8BOM)) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [3]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil || n < 3 {
		return false
	}
	return bytes.Equal(buf[:], utf8BOM)
}

func computeAutoLinkOnBuckets(buckets []freshDomainBucket, opts AutoLinkOptions) (AutoLinkReport, map[int]bool) {
	minSim := opts.MinSimilarity
	if minSim <= 0 {
		minSim = defaultAutoLinkMinSimilarity
	}
	maxPerRec := opts.MaxLinksPerRecord
	if maxPerRec <= 0 {
		maxPerRec = defaultAutoLinkMaxPerRecord
	}
	if maxPerRec > maxLinksCount {
		maxPerRec = maxLinksCount
	}
	filterProj := strings.TrimSpace(opts.Project)

	type linkNode struct {
		bucketIdx     int
		recIdx        int
		ref           string
		refLower      string
		domLower      string
		dirLower      string
		idLower       string
		projLower     string
		tokSet        map[string]struct{}
		tagSet        map[string]struct{}
		anchorSet     map[string]struct{}
		existingLinks map[string]struct{}
		curLinkCount  int
	}

	var nodes []linkNode
	for bi, b := range buckets {
		for ri, rec := range b.records {
			if !isRecordActive(rec) {
				continue
			}
			if filterProj != "" && !strings.EqualFold(strings.TrimSpace(rec.Project), filterProj) {
				continue
			}
			dom := strings.TrimSpace(rec.Domain)
			if dom == "" {
				dom = b.domain
			}
			id := strings.TrimSpace(rec.ID)
			if id == "" {
				continue
			}
			ref := dom + "/" + id
			domLower := strings.ToLower(dom)
			dirLower := strings.ToLower(b.dirName)
			idLower := strings.ToLower(id)

			tokSet := autoLinkTokenSet(rec.Cue, rec.Tags, rec.Lesson)
			tagSet := autoLinkTagSet(rec.Tags)
			anchorSet := autoLinkAnchorSet(rec.Files, rec.Symbols)

			existing := make(map[string]struct{}, len(rec.Links)*2)
			for _, rawLink := range rec.Links {
				lk := strings.ToLower(strings.TrimSpace(rawLink))
				if lk == "" {
					continue
				}
				existing[lk] = struct{}{}
				if !strings.Contains(lk, "/") {
					existing[domLower+"/"+lk] = struct{}{}
					existing[dirLower+"/"+lk] = struct{}{}
				} else if d, lid, ok := strings.Cut(lk, "/"); ok {
					existing[strings.ToLower(DomainDir(d))+"/"+strings.TrimSpace(lid)] = struct{}{}
				}
			}

			nodes = append(nodes, linkNode{
				bucketIdx:     bi,
				recIdx:        ri,
				ref:           ref,
				refLower:      strings.ToLower(ref),
				domLower:      domLower,
				dirLower:      dirLower,
				idLower:       idLower,
				projLower:     strings.ToLower(strings.TrimSpace(rec.Project)),
				tokSet:        tokSet,
				tagSet:        tagSet,
				anchorSet:     anchorSet,
				existingLinks: existing,
				curLinkCount:  len(rec.Links),
			})
		}
	}

	// Deterministic ordering of nodes by ref.
	slices.SortFunc(nodes, func(a, b linkNode) int {
		if c := cmp.Compare(a.refLower, b.refLower); c != 0 {
			return c
		}
		return cmp.Compare(a.ref, b.ref)
	})

	report := AutoLinkReport{
		DryRun:         opts.DryRun,
		ScannedRecords: len(nodes),
	}
	modifiedBuckets := make(map[int]bool)
	n := len(nodes)
	if n < 2 {
		return report, modifiedBuckets
	}

	type neighbor struct {
		peerIdx int
		score   float64
		reason  string
	}
	neighbors := make([][]neighbor, n)

	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if opts.SameDomainOnly && nodes[i].domLower != nodes[j].domLower {
				continue
			}
			score, reason := autoLinkSimilarity(
				nodes[i].tokSet, nodes[j].tokSet,
				nodes[i].tagSet, nodes[j].tagSet,
				nodes[i].anchorSet, nodes[j].anchorSet,
				nodes[i].projLower, nodes[j].projLower,
				nodes[i].domLower, nodes[j].domLower,
			)
			if score < minSim {
				continue
			}
			rs := roundScore(score)
			neighbors[i] = append(neighbors[i], neighbor{peerIdx: j, score: rs, reason: reason})
			neighbors[j] = append(neighbors[j], neighbor{peerIdx: i, score: rs, reason: reason})
		}
	}

	// Retain each record's top-K strongest peers purely from content similarity
	// so AutoLink is strictly idempotent on subsequent runs.
	topK := make([]map[int]neighbor, n)
	for i := 0; i < n; i++ {
		if len(neighbors[i]) == 0 {
			continue
		}
		slices.SortFunc(neighbors[i], func(a, b neighbor) int {
			if a.score != b.score {
				if a.score > b.score {
					return -1
				}
				return 1
			}
			return cmp.Compare(nodes[a.peerIdx].ref, nodes[b.peerIdx].ref)
		})
		capK := minInt(maxPerRec, len(neighbors[i]))
		topK[i] = make(map[int]neighbor, capK)
		for k := 0; k < capK; k++ {
			nb := neighbors[i][k]
			topK[i][nb.peerIdx] = nb
		}
	}

	type dirEdgeCand struct {
		fromIdx int
		toIdx   int
		score   float64
		reason  string
		inTopK  bool
	}
	var cands []dirEdgeCand
	for i := 0; i < n; i++ {
		for j, nb := range topK[i] {
			cands = append(cands, dirEdgeCand{
				fromIdx: i,
				toIdx:   j,
				score:   nb.score,
				reason:  nb.reason,
				inTopK:  true,
			})
			// Symmetric reverse candidate when peer is not already in topK[j].
			if _, revInTopK := topK[j][i]; !revInTopK {
				cands = append(cands, dirEdgeCand{
					fromIdx: j,
					toIdx:   i,
					score:   nb.score,
					reason:  nb.reason,
					inTopK:  false,
				})
			}
		}
	}

	slices.SortFunc(cands, func(a, b dirEdgeCand) int {
		if a.inTopK != b.inTopK {
			if a.inTopK {
				return -1
			}
			return 1
		}
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(nodes[a.fromIdx].ref, nodes[b.fromIdx].ref); c != 0 {
			return c
		}
		return cmp.Compare(nodes[a.toIdx].ref, nodes[b.toIdx].ref)
	})

	isLinked := func(from, to int) bool {
		t := &nodes[to]
		if _, ok := nodes[from].existingLinks[t.refLower]; ok {
			return true
		}
		if _, ok := nodes[from].existingLinks[t.dirLower+"/"+t.idLower]; ok {
			return true
		}
		return false
	}

	updatedNodes := make(map[int]bool)
	additions := make([][]string, n)

	for _, c := range cands {
		from := &nodes[c.fromIdx]
		to := &nodes[c.toIdx]
		if c.fromIdx == c.toIdx {
			continue
		}
		if isLinked(c.fromIdx, c.toIdx) {
			continue
		}
		if from.curLinkCount >= maxLinksCount {
			continue
		}
		if !c.inTopK && from.curLinkCount >= maxPerRec {
			continue
		}

		from.existingLinks[to.refLower] = struct{}{}
		from.existingLinks[to.dirLower+"/"+to.idLower] = struct{}{}
		from.curLinkCount++
		additions[c.fromIdx] = append(additions[c.fromIdx], to.ref)
		updatedNodes[c.fromIdx] = true

		report.ProposedEdges = append(report.ProposedEdges, AutoLinkEdge{
			From:   from.ref,
			To:     to.ref,
			Score:  c.score,
			Reason: c.reason,
		})
	}

	slices.SortFunc(report.ProposedEdges, func(a, b AutoLinkEdge) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.From, b.From); c != 0 {
			return c
		}
		return cmp.Compare(a.To, b.To)
	})

	report.EdgesAdded = len(report.ProposedEdges)
	report.RecordsUpdated = len(updatedNodes)

	if len(updatedNodes) > 0 {
		for idx := range updatedNodes {
			nd := nodes[idx]
			rec := &buckets[nd.bucketIdx].records[nd.recIdx]
			combined := normalizeLinks(append(append([]string{}, rec.Links...), additions[idx]...))
			if len(combined) > maxLinksCount {
				combined = combined[:maxLinksCount]
			}
			rec.Links = combined
			modifiedBuckets[nd.bucketIdx] = true
		}
	}

	return report, modifiedBuckets
}

func autoLinkTokenSet(cue string, tags []string, lesson string) map[string]struct{} {
	combined := cue + " " + strings.Join(tags, " ") + " " + lesson
	raw := tokenizeCodeAware(combined)
	if len(raw) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(raw))
	for _, tok := range raw {
		if isStopword(tok) {
			continue
		}
		set[tok] = struct{}{}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func autoLinkTagSet(tags []string) map[string]struct{} {
	if len(tags) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(tags))
	for _, t := range tags {
		lt := strings.ToLower(strings.TrimSpace(t))
		if lt != "" {
			set[lt] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func autoLinkAnchorSet(files, symbols []string) map[string]struct{} {
	if len(files) == 0 && len(symbols) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(files)+len(symbols))
	for _, f := range files {
		nf, err := normalizeFileAnchor(f)
		if err == nil && nf != "" {
			set["file:"+strings.ToLower(nf)] = struct{}{}
		}
	}
	for _, sym := range symbols {
		ls := strings.ToLower(strings.TrimSpace(sym))
		if ls != "" {
			set["sym:"+ls] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func autoLinkSimilarity(
	tokA, tokB map[string]struct{},
	tagA, tagB map[string]struct{},
	ancA, ancB map[string]struct{},
	projA, projB string,
	domA, domB string,
) (float64, string) {
	tokSim := jaccardSimilarity(tokA, tokB)
	tagSim := jaccardSimilarity(tagA, tagB)
	ancSim := jaccardSimilarity(ancA, ancB)

	base := autoLinkTokenWeight*tokSim + autoLinkTagWeight*tagSim + autoLinkAnchorWeight*ancSim
	score := base

	var parts []string
	if tokSim > 0 {
		parts = append(parts, fmt.Sprintf("tokens=%.2f", tokSim))
	}
	if tagSim > 0 {
		parts = append(parts, fmt.Sprintf("tags=%.2f", tagSim))
	}
	if ancSim > 0 {
		parts = append(parts, fmt.Sprintf("anchors=%.2f", ancSim))
	}

	if base > autoLinkContextMinBase {
		if projA != "" && projA == projB {
			score += autoLinkSameProjectLift
			parts = append(parts, "same_project")
		}
		if domA != "" && domA == domB {
			score += autoLinkSameDomainLift
			parts = append(parts, "same_domain")
		}
	}

	if score > 1.0 {
		score = 1.0
	}
	return score, strings.Join(parts, ", ")
}
