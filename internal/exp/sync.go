package exp

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// SyncOptions configures Store-to-Store synchronization behavior.
type SyncOptions struct {
	DryRun    bool   `json:"dry_run,omitempty"`
	Direction string `json:"direction,omitempty"` // "pull", "push", or "both" (default)
}

// SyncReport summarizes planned or applied actions from SyncStores.
type SyncReport struct {
	DryRun        bool     `json:"dry_run"`
	Direction     string   `json:"direction"`
	PulledAdded   int      `json:"pulled_added"`
	PulledUpdated int      `json:"pulled_updated"`
	PushedAdded   int      `json:"pushed_added"`
	PushedUpdated int      `json:"pushed_updated"`
	Unchanged     int      `json:"unchanged"`
	Rejected      int      `json:"rejected"`
	Actions       []string `json:"actions,omitempty"`
	Errors        []string `json:"errors,omitempty"`
}

// SyncStores performs a safe, idempotent CRDT/union merge between local and
// remote experience stores. Direction defaults to "both" and supports "pull",
// "push", and "both". DryRun computes exact counts and actions without mutating
// either store or creating lock files.
func SyncStores(local, remote *Store, opts SyncOptions) (SyncReport, error) {
	if local == nil || remote == nil {
		return SyncReport{}, errors.New("both local and remote stores are required")
	}
	localRoot := strings.TrimSpace(local.Root)
	remoteRoot := strings.TrimSpace(remote.Root)
	if localRoot == "" || remoteRoot == "" {
		return SyncReport{}, errors.New("both local and remote store roots are required")
	}

	dir := strings.ToLower(strings.TrimSpace(opts.Direction))
	if dir == "" {
		dir = "both"
	}
	switch dir {
	case "both", "pull", "push":
	default:
		return SyncReport{}, fmt.Errorf("invalid sync direction %q: must be pull, push, or both", opts.Direction)
	}

	absLocal, err := evalExistingSymlinks(localRoot)
	if err != nil {
		return SyncReport{}, fmt.Errorf("resolve local store root: %w", err)
	}
	absRemote, err := evalExistingSymlinks(remoteRoot)
	if err != nil {
		return SyncReport{}, fmt.Errorf("resolve remote store root: %w", err)
	}
	absLocal = filepath.Clean(absLocal)
	absRemote = filepath.Clean(absRemote)
	if rootsEqual(absLocal, absRemote) {
		return SyncReport{}, errors.New("local and remote stores must have distinct roots")
	}

	report := SyncReport{
		DryRun:    opts.DryRun,
		Direction: dir,
	}

	doPull := dir == "pull" || dir == "both"
	doPush := dir == "push" || dir == "both"

	// Acquire in-process and cross-process locks in canonical root order to
	// prevent deadlocks when two callers sync in opposite directions.
	first, second := local, remote
	if compareRootKeys(absRemote, absLocal) < 0 {
		first, second = remote, local
	}
	if opts.DryRun {
		first.mu.RLock()
		second.mu.RLock()
		defer second.mu.RUnlock()
		defer first.mu.RUnlock()
	} else {
		first.mu.Lock()
		second.mu.Lock()
		defer second.mu.Unlock()
		defer first.mu.Unlock()

		var firstLock, secondLock *fileLock
		if needWriteLock(first, local, remote, doPull, doPush) {
			firstLock, err = first.acquireFileLock()
			if err != nil {
				return report, err
			}
			defer firstLock.unlock()
		}
		if needWriteLock(second, local, remote, doPull, doPush) {
			secondLock, err = second.acquireFileLock()
			if err != nil {
				return report, err
			}
			defer secondLock.unlock()
		}
	}

	localBuckets, err := local.readAllDomainRecordsCachedLocked()
	if err != nil {
		return report, err
	}
	remoteBuckets, err := remote.readAllDomainRecordsCachedLocked()
	if err != nil {
		return report, err
	}

	localByDir := make(map[string]domainBucket, len(localBuckets))
	remoteByDir := make(map[string]domainBucket, len(remoteBuckets))
	dirSet := make(map[string]struct{}, len(localBuckets)+len(remoteBuckets))
	for _, b := range localBuckets {
		localByDir[b.dirName] = b
		dirSet[b.dirName] = struct{}{}
	}
	for _, b := range remoteBuckets {
		remoteByDir[b.dirName] = b
		dirSet[b.dirName] = struct{}{}
	}

	dirNames := make([]string, 0, len(dirSet))
	for dn := range dirSet {
		dirNames = append(dirNames, dn)
	}
	slices.Sort(dirNames)

	localAnyChanged := false
	remoteAnyChanged := false

	for _, dirName := range dirNames {
		lb, hasL := localByDir[dirName]
		rb, hasR := remoteByDir[dirName]

		localRecs := cloneRecords(lb.records)
		remoteRecs := cloneRecords(rb.records)
		displayDomain := strings.TrimSpace(lb.domain)
		if displayDomain == "" {
			displayDomain = strings.TrimSpace(rb.domain)
		}
		if displayDomain == "" {
			displayDomain = dirName
		}

		validLocal := make([]bool, len(localRecs))
		validRemote := make([]bool, len(remoteRecs))

		// Validate & secret-check records from each side participating as a source.
		if doPush {
			for i, rec := range localRecs {
				norm, _, _, vErr := remote.validateAndNormalizeRecord(rec)
				if vErr != nil {
					report.Rejected++
					report.Errors = append(report.Errors, fmt.Sprintf("push %s/%s: %v", displayDomain, safeRecordID(rec), vErr))
					continue
				}
				norm.CreatedAt = rec.CreatedAt
				norm.UpdatedAt = rec.UpdatedAt
				norm.LastRecalledAt = rec.LastRecalledAt
				norm.ValidFrom = rec.ValidFrom
				norm.ValidTo = rec.ValidTo
				localRecs[i] = norm
				validLocal[i] = true
			}
		} else {
			for i := range localRecs {
				validLocal[i] = true
			}
		}

		if doPull {
			for i, rec := range remoteRecs {
				norm, _, _, vErr := local.validateAndNormalizeRecord(rec)
				if vErr != nil {
					report.Rejected++
					report.Errors = append(report.Errors, fmt.Sprintf("pull %s/%s: %v", displayDomain, safeRecordID(rec), vErr))
					continue
				}
				norm.CreatedAt = rec.CreatedAt
				norm.UpdatedAt = rec.UpdatedAt
				norm.LastRecalledAt = rec.LastRecalledAt
				norm.ValidFrom = rec.ValidFrom
				norm.ValidTo = rec.ValidTo
				remoteRecs[i] = norm
				validRemote[i] = true
			}
		} else {
			for i := range remoteRecs {
				validRemote[i] = true
			}
		}

		localChanged := false
		remoteChanged := false

		// Build planned copies so validation errors never corrupt original slices.
		nextLocal := cloneRecords(lb.records)
		nextRemote := cloneRecords(rb.records)

		switch dir {
		case "pull":
			for ri, rRec := range remoteRecs {
				if !validRemote[ri] {
					continue
				}
				li := findSyncMatch(nextLocal, rRec.ID, rRec.Cue)
				if li < 0 {
					if len(nextLocal) >= maxRecordsPerDomain {
						report.Rejected++
						report.Errors = append(report.Errors, fmt.Sprintf("pull %s/%s: domain exceeds maximum limit of %d records", displayDomain, safeRecordID(rRec), maxRecordsPerDomain))
						continue
					}
					nextLocal = append(nextLocal, cloneRecord(rRec))
					report.PulledAdded++
					report.Actions = append(report.Actions, fmt.Sprintf("pull-add %s/%s", displayDomain, safeRecordID(rRec)))
					localChanged = true
					continue
				}
				merged := mergeSyncRecord(nextLocal[li], rRec)
				if !syncRecordsEqual(nextLocal[li], merged) {
					nextLocal[li] = merged
					report.PulledUpdated++
					report.Actions = append(report.Actions, fmt.Sprintf("pull-update %s/%s", displayDomain, safeRecordID(nextLocal[li])))
					localChanged = true
				} else {
					report.Unchanged++
				}
			}

		case "push":
			for li, lRec := range localRecs {
				if !validLocal[li] {
					continue
				}
				ri := findSyncMatch(nextRemote, lRec.ID, lRec.Cue)
				if ri < 0 {
					if len(nextRemote) >= maxRecordsPerDomain {
						report.Rejected++
						report.Errors = append(report.Errors, fmt.Sprintf("push %s/%s: domain exceeds maximum limit of %d records", displayDomain, safeRecordID(lRec), maxRecordsPerDomain))
						continue
					}
					nextRemote = append(nextRemote, cloneRecord(lRec))
					report.PushedAdded++
					report.Actions = append(report.Actions, fmt.Sprintf("push-add %s/%s", displayDomain, safeRecordID(lRec)))
					remoteChanged = true
					continue
				}
				merged := mergeSyncRecord(nextRemote[ri], lRec)
				if !syncRecordsEqual(nextRemote[ri], merged) {
					nextRemote[ri] = merged
					report.PushedUpdated++
					report.Actions = append(report.Actions, fmt.Sprintf("push-update %s/%s", displayDomain, safeRecordID(nextRemote[ri])))
					remoteChanged = true
				} else {
					report.Unchanged++
				}
			}

		case "both":
			matchedRemote := make([]bool, len(remoteRecs))
			for li, lRec := range localRecs {
				ri := findSyncMatch(remoteRecs, lRec.ID, lRec.Cue)
				if ri < 0 {
					if !validLocal[li] {
						continue
					}
					if len(nextRemote) >= maxRecordsPerDomain {
						report.Rejected++
						report.Errors = append(report.Errors, fmt.Sprintf("push %s/%s: domain exceeds maximum limit of %d records", displayDomain, safeRecordID(lRec), maxRecordsPerDomain))
						continue
					}
					nextRemote = append(nextRemote, cloneRecord(lRec))
					report.PushedAdded++
					report.Actions = append(report.Actions, fmt.Sprintf("push-add %s/%s", displayDomain, safeRecordID(lRec)))
					remoteChanged = true
					continue
				}
				matchedRemote[ri] = true
				if !validLocal[li] || !validRemote[ri] {
					continue
				}
				rRec := remoteRecs[ri]
				mergedLocal := mergeSyncRecord(nextLocal[li], rRec)
				mergedRemote := mergeSyncRecord(nextRemote[ri], lRec)
				lDiff := !syncRecordsEqual(nextLocal[li], mergedLocal)
				rDiff := !syncRecordsEqual(nextRemote[ri], mergedRemote)
				if lDiff {
					nextLocal[li] = mergedLocal
					report.PulledUpdated++
					report.Actions = append(report.Actions, fmt.Sprintf("pull-update %s/%s", displayDomain, safeRecordID(nextLocal[li])))
					localChanged = true
				}
				if rDiff {
					nextRemote[ri] = mergedRemote
					report.PushedUpdated++
					report.Actions = append(report.Actions, fmt.Sprintf("push-update %s/%s", displayDomain, safeRecordID(nextRemote[ri])))
					remoteChanged = true
				}
				if !lDiff && !rDiff {
					report.Unchanged++
				}
			}
			for ri, rRec := range remoteRecs {
				if matchedRemote[ri] || !validRemote[ri] {
					continue
				}
				if len(nextLocal) >= maxRecordsPerDomain {
					report.Rejected++
					report.Errors = append(report.Errors, fmt.Sprintf("pull %s/%s: domain exceeds maximum limit of %d records", displayDomain, safeRecordID(rRec), maxRecordsPerDomain))
					continue
				}
				nextLocal = append(nextLocal, cloneRecord(rRec))
				report.PulledAdded++
				report.Actions = append(report.Actions, fmt.Sprintf("pull-add %s/%s", displayDomain, safeRecordID(rRec)))
				localChanged = true
			}
		}

		if opts.DryRun {
			continue
		}

		if localChanged && (hasL || len(nextLocal) > 0) {
			domName := displayDomain
			if hasL && strings.TrimSpace(lb.domain) != "" {
				domName = lb.domain
			}
			dDir, dPath, rErr := local.resolveDomainDir(domName)
			if rErr != nil {
				return report, rErr
			}
			recPath := filepath.Join(dPath, recordsFileName)
			_, snap, sErr := readRecordsFileWithStat(recPath)
			if sErr != nil {
				return report, sErr
			}
			sortRecordsByUpdatedDesc(nextLocal)
			if wErr := local.writeDomainFiles(dDir, dPath, domName, nextLocal, &snap); wErr != nil {
				return report, wErr
			}
			local.setCachedDomain(dDir, nextLocal, recPath)
			localAnyChanged = true
		}

		if remoteChanged && (hasR || len(nextRemote) > 0) {
			domName := displayDomain
			if hasR && strings.TrimSpace(rb.domain) != "" {
				domName = rb.domain
			}
			dDir, dPath, rErr := remote.resolveDomainDir(domName)
			if rErr != nil {
				return report, rErr
			}
			recPath := filepath.Join(dPath, recordsFileName)
			_, snap, sErr := readRecordsFileWithStat(recPath)
			if sErr != nil {
				return report, sErr
			}
			sortRecordsByUpdatedDesc(nextRemote)
			if wErr := remote.writeDomainFiles(dDir, dPath, domName, nextRemote, &snap); wErr != nil {
				return report, wErr
			}
			remote.setCachedDomain(dDir, nextRemote, recPath)
			remoteAnyChanged = true
		}
	}

	if !opts.DryRun {
		if localAnyChanged {
			if err := local.rebuildIndexLocked(); err != nil {
				return report, err
			}
		}
		if remoteAnyChanged {
			if err := remote.rebuildIndexLocked(); err != nil {
				return report, err
			}
		}
	}

	return report, nil
}

func needWriteLock(s, local, remote *Store, doPull, doPush bool) bool {
	if s == local && doPull {
		return true
	}
	if s == remote && doPush {
		return true
	}
	return false
}

func compareRootKeys(a, b string) int {
	if runtime.GOOS == "windows" {
		return cmp.Compare(strings.ToLower(a), strings.ToLower(b))
	}
	return cmp.Compare(a, b)
}

func rootsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func safeRecordID(rec ExperienceRecord) string {
	id := strings.TrimSpace(rec.ID)
	if id == "" {
		return "<unknown>"
	}
	return id
}

// findSyncMatch matches strictly by ID first, falling back to case-insensitive Cue.
func findSyncMatch(records []ExperienceRecord, id, cue string) int {
	trimmedID := strings.TrimSpace(id)
	if trimmedID != "" {
		for i, rec := range records {
			if strings.TrimSpace(rec.ID) == trimmedID {
				return i
			}
		}
	}
	trimmedCue := strings.TrimSpace(cue)
	if trimmedCue != "" {
		for i, rec := range records {
			if strings.EqualFold(strings.TrimSpace(rec.Cue), trimmedCue) {
				return i
			}
		}
	}
	return -1
}

// mergeSyncRecord performs an idempotent, convergent CRDT/union merge keeping
// dst's ID and Domain identity.
func mergeSyncRecord(dst, src ExperienceRecord) ExperienceRecord {
	merged := cloneRecord(dst)
	dstID := dst.ID
	dstDomain := dst.Domain

	srcNewer := isSrcNewerForSync(dst, src)
	if srcNewer {
		merged.Cue = src.Cue
		merged.Lesson = src.Lesson
		merged.Evidence = src.Evidence
		merged.Edits = src.Edits
		merged.Confidence = src.Confidence
		merged.Status = src.Status
		merged.ValidTo = src.ValidTo
		merged.SupersededBy = src.SupersededBy
		merged.UpdatedAt = src.UpdatedAt
		if strings.TrimSpace(src.Project) != "" {
			merged.Project = src.Project
		}
		if strings.TrimSpace(src.Task) != "" {
			merged.Task = src.Task
		}
	} else {
		if strings.TrimSpace(merged.Project) == "" && strings.TrimSpace(src.Project) != "" {
			merged.Project = src.Project
		}
		if strings.TrimSpace(merged.Task) == "" && strings.TrimSpace(src.Task) != "" {
			merged.Task = src.Task
		}
	}

	merged.ID = dstID
	merged.Domain = dstDomain
	merged.CreatedAt = earliestTimestamp(dst.CreatedAt, src.CreatedAt)
	merged.ValidFrom = earliestTimestamp(dst.ValidFrom, src.ValidFrom)
	merged.LastRecalledAt = latestTimestamp(dst.LastRecalledAt, src.LastRecalledAt)

	merged.Hits = maxInt(maxInt(dst.Hits, 0), maxInt(src.Hits, 0))
	merged.HelpfulCount = maxInt(maxInt(dst.HelpfulCount, 0), maxInt(src.HelpfulCount, 0))
	merged.StaleCount = maxInt(maxInt(dst.StaleCount, 0), maxInt(src.StaleCount, 0))

	merged.Tags = unionSortedCapped(dst.Tags, src.Tags, maxTagsCount)
	merged.Links = unionSortedCapped(dst.Links, src.Links, maxLinksCount)
	merged.Files = unionSortedExactCapped(filterSafeFiles(dst.Files), filterSafeFiles(src.Files), maxFilesCount)
	merged.Symbols = unionSortedExactCapped(filterSafeSymbols(dst.Symbols), filterSafeSymbols(src.Symbols), maxSymbolsCount)
	merged.Supersedes = unionSortedCapped(dst.Supersedes, src.Supersedes, maxLinksCount)
	return merged
}

func isSrcNewerForSync(dst, src ExperienceRecord) bool {
	if strings.TrimSpace(src.UpdatedAt) == "" {
		return false
	}
	if strings.TrimSpace(dst.UpdatedAt) == "" {
		return true
	}
	c := compareTimestampsDesc(src.UpdatedAt, dst.UpdatedAt)
	if c < 0 {
		return true
	}
	if c > 0 {
		return false
	}
	// Deterministic tie-breaker so bidirectional sync converges identically.
	for _, pair := range [][2]string{
		{src.Cue, dst.Cue},
		{src.Lesson, dst.Lesson},
		{src.Evidence, dst.Evidence},
		{src.Edits, dst.Edits},
		{src.Confidence, dst.Confidence},
		{src.Status, dst.Status},
		{src.ValidTo, dst.ValidTo},
		{src.SupersededBy, dst.SupersededBy},
	} {
		if d := cmp.Compare(pair[0], pair[1]); d != 0 {
			return d > 0
		}
	}
	return false
}

func earliestTimestamp(a, b string) string {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if compareTimestampsDesc(b, a) > 0 {
		return b
	}
	return a
}

func latestTimestamp(a, b string) string {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if compareTimestampsDesc(b, a) < 0 {
		return b
	}
	return a
}

func unionSortedCapped(a, b []string, capN int) []string {
	combined := make([]string, 0, len(a)+len(b))
	combined = append(combined, a...)
	combined = append(combined, b...)
	uniq := normalizeUniqueStrings(combined)
	if len(uniq) == 0 {
		return nil
	}
	slices.SortFunc(uniq, func(x, y string) int {
		if c := cmp.Compare(strings.ToLower(x), strings.ToLower(y)); c != 0 {
			return c
		}
		return cmp.Compare(x, y)
	})
	if len(uniq) > capN {
		uniq = uniq[:capN]
	}
	return uniq
}

func unionSortedExactCapped(a, b []string, capN int) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	uniq := make([]string, 0, len(a)+len(b))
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
			uniq = append(uniq, item)
		}
	}
	if len(uniq) == 0 {
		return nil
	}
	slices.SortFunc(uniq, func(x, y string) int {
		if c := cmp.Compare(strings.ToLower(x), strings.ToLower(y)); c != 0 {
			return c
		}
		return cmp.Compare(x, y)
	})
	if len(uniq) > capN {
		uniq = uniq[:capN]
	}
	return uniq
}

func syncRecordsEqual(a, b ExperienceRecord) bool {
	return a.ID == b.ID &&
		a.Domain == b.Domain &&
		a.Project == b.Project &&
		a.Task == b.Task &&
		a.Cue == b.Cue &&
		a.Lesson == b.Lesson &&
		a.Evidence == b.Evidence &&
		a.Confidence == b.Confidence &&
		a.Edits == b.Edits &&
		a.Hits == b.Hits &&
		a.HelpfulCount == b.HelpfulCount &&
		a.StaleCount == b.StaleCount &&
		a.LastRecalledAt == b.LastRecalledAt &&
		a.Status == b.Status &&
		a.ValidFrom == b.ValidFrom &&
		a.ValidTo == b.ValidTo &&
		a.SupersededBy == b.SupersededBy &&
		a.CreatedAt == b.CreatedAt &&
		a.UpdatedAt == b.UpdatedAt &&
		slices.Equal(a.Tags, b.Tags) &&
		slices.Equal(a.Links, b.Links) &&
		slices.Equal(a.Files, b.Files) &&
		slices.Equal(a.Symbols, b.Symbols) &&
		slices.Equal(a.Supersedes, b.Supersedes)
}
