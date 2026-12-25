package exp

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const (
	storeLockFileName = ".store.lock"
	staleLockAge      = 30 * time.Second
	lockWaitTimeout   = 5 * time.Second
)

var lockTokenSeq atomic.Uint64

// cachedDomain stores immutable pre-indexed records for one domain directory.
// Any update or reload constructs a new *cachedDomain and replaces the map entry.
type cachedDomain struct {
	dirName  string
	domain   string
	docs     []indexedRecord
	sumLen   [6]float64
	nonEmpty [6]int
	modTime  time.Time
	size     int64
}

func newCachedDomain(dirName string, records []ExperienceRecord, modTime time.Time, size int64) *cachedDomain {
	docs := make([]indexedRecord, len(records))
	var sumLen [6]float64
	var nonEmpty [6]int
	for i, rec := range records {
		d := buildIndexedRecord(rec)
		for f := 0; f < 6; f++ {
			if d.fieldLen[f] > 0 {
				sumLen[f] += float64(d.fieldLen[f])
				nonEmpty[f]++
			}
		}
		docs[i] = d
	}
	displayDomain := dirName
	if len(records) > 0 {
		if d := strings.TrimSpace(records[0].Domain); d != "" {
			displayDomain = d
		}
	}
	return &cachedDomain{
		dirName:  dirName,
		domain:   displayDomain,
		docs:     docs,
		sumLen:   sumLen,
		nonEmpty: nonEmpty,
		modTime:  modTime,
		size:     size,
	}
}

type diskSnapshot struct {
	exists  bool
	modTime time.Time
	size    int64
}

type fileLock struct {
	path  string
	token string
}

func (s *Store) lockPath() string {
	return filepath.Join(s.Root, storeLockFileName)
}

// acquireFileLock creates <root>/.store.lock exclusively using O_CREATE|O_EXCL,
// reclaims stale locks older than 30s, and retries with bounded backoff.
func (s *Store) acquireFileLock() (*fileLock, error) {
	if strings.TrimSpace(s.Root) == "" {
		return nil, fmt.Errorf("store root is required")
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return nil, fmt.Errorf("create store root: %w", err)
	}
	lp := s.lockPath()
	token := fmt.Sprintf("%d-%d-%d", os.Getpid(), time.Now().UnixNano(), lockTokenSeq.Add(1))
	deadline := time.Now().Add(lockWaitTimeout)
	backoff := 2 * time.Millisecond

	for {
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, writeErr := f.WriteString(token)
			closeErr := f.Close()
			if writeErr != nil || closeErr != nil {
				_ = os.Remove(lp)
				if writeErr != nil {
					return nil, fmt.Errorf("write store lock: %w", writeErr)
				}
				return nil, fmt.Errorf("close store lock: %w", closeErr)
			}
			return &fileLock{path: lp, token: token}, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("acquire store lock: %w", err)
		}

		// Reclaim abandoned locks older than staleLockAge after re-verifying stat.
		if info, statErr := os.Stat(lp); statErr == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > staleLockAge {
			if info2, statErr2 := os.Stat(lp); statErr2 == nil && info2.Mode().IsRegular() &&
				os.SameFile(info, info2) && info2.ModTime().Equal(info.ModTime()) && time.Since(info2.ModTime()) > staleLockAge {
				if rmErr := os.Remove(lp); rmErr == nil || os.IsNotExist(rmErr) {
					continue
				}
			}
		}

		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timeout waiting for store lock %s", lp)
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > 50*time.Millisecond {
			backoff = 50 * time.Millisecond
		}
	}
}

func (l *fileLock) unlock() {
	if l == nil {
		return
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	if strings.TrimSpace(string(data)) == l.token {
		_ = os.Remove(l.path)
	}
}

func readRecordsFileWithStat(path string) ([]ExperienceRecord, diskSnapshot, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []ExperienceRecord{}, diskSnapshot{exists: false}, nil
		}
		return nil, diskSnapshot{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, diskSnapshot{}, fmt.Errorf("refusing non-regular file %s", path)
	}
	records, err := readRecordsFile(path)
	if err != nil {
		return nil, diskSnapshot{}, err
	}
	return records, diskSnapshot{
		exists:  true,
		modTime: info.ModTime(),
		size:    info.Size(),
	}, nil
}

func verifyDiskSnapshot(path string, snap diskSnapshot) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			if snap.exists {
				return fmt.Errorf("concurrent modification detected: %s was removed", path)
			}
			return nil
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("concurrent modification detected: %s is no longer a regular file", path)
	}
	if !snap.exists {
		return fmt.Errorf("concurrent modification detected: %s was created externally", path)
	}
	if !info.ModTime().Equal(snap.modTime) || info.Size() != snap.size {
		return fmt.Errorf("concurrent modification detected: %s changed externally", path)
	}
	return nil
}

// SetCacheTTL configures an optional freshness TTL during which cached corpus
// snapshots may be reused without statting domain files. The default (0) always
// verifies root mtime and cached domain records.json mtime/size on every read.
func (s *Store) SetCacheTTL(d time.Duration) {
	if d < 0 {
		d = 0
	}
	s.cacheMu.Lock()
	s.cacheTTL = d
	s.cacheMu.Unlock()
}

func (s *Store) ensureCacheLocked() {
	if s.cache == nil {
		s.cache = make(map[string]*cachedDomain)
	}
}

func (s *Store) invalidateSnapshotLocked() {
	s.cachedDirs = nil
	s.corpusIdx = nil
	s.cacheGen++
	s.hasRootStat = false
	s.hasExtraDirs = false
	s.lastCheck = time.Time{}
}

func (s *Store) setCachedDomain(dirName string, records []ExperienceRecord, recPath string) {
	info, err := os.Stat(recPath)
	if err != nil {
		s.deleteCachedDomain(dirName)
		return
	}
	entry := newCachedDomain(dirName, cloneRecords(records), info.ModTime(), info.Size())
	s.cacheMu.Lock()
	s.ensureCacheLocked()
	s.cache[dirName] = entry
	s.invalidateSnapshotLocked()
	s.cacheMu.Unlock()
}

func (s *Store) deleteCachedDomain(dirName string) {
	s.cacheMu.Lock()
	if s.cache != nil {
		delete(s.cache, dirName)
	}
	s.invalidateSnapshotLocked()
	s.cacheMu.Unlock()
}

func (s *Store) clearCache() {
	s.cacheMu.Lock()
	s.cache = nil
	s.invalidateSnapshotLocked()
	s.cacheMu.Unlock()
}

// loadDomainCachedEntry returns the immutable cached domain entry for dirName,
// reloading and re-indexing only when records.json mtime or size changes.
// Callers must hold s.mu.RLock() or s.mu.Lock().
func (s *Store) loadDomainCachedEntry(dirName, recPath string) (*cachedDomain, error) {
	entry, _, _, err := s.loadDomainCachedEntryGen(dirName, recPath)
	return entry, err
}

func (s *Store) loadDomainCachedEntryGen(dirName, recPath string) (*cachedDomain, uint64, bool, error) {
	info, err := os.Lstat(recPath)
	if err != nil {
		if os.IsNotExist(err) {
			var gen uint64
			s.cacheMu.Lock()
			had := s.cache != nil && s.cache[dirName] != nil
			if had {
				delete(s.cache, dirName)
				s.invalidateSnapshotLocked()
				gen = s.cacheGen
			}
			s.cacheMu.Unlock()
			return nil, gen, had, nil
		}
		return nil, 0, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("refusing non-regular file %s", recPath)
	}

	s.cacheMu.Lock()
	entry := s.cache[dirName]
	s.cacheMu.Unlock()
	if entry != nil && entry.modTime.Equal(info.ModTime()) && entry.size == info.Size() {
		return entry, 0, false, nil
	}

	records, err := readRecordsFile(recPath)
	if err != nil {
		return nil, 0, false, err
	}
	sortRecordsByUpdatedDesc(records)

	entry = newCachedDomain(dirName, records, info.ModTime(), info.Size())
	s.cacheMu.Lock()
	s.ensureCacheLocked()
	s.cache[dirName] = entry
	s.invalidateSnapshotLocked()
	gen := s.cacheGen
	s.cacheMu.Unlock()

	return entry, gen, true, nil
}

// loadDomainCached returns a cloned copy of records for dirName, reusing the
// in-memory cache when records.json mtime and size are unchanged.
// Callers must hold s.mu.RLock() or s.mu.Lock().
func (s *Store) loadDomainCached(dirName, recPath string) ([]ExperienceRecord, error) {
	entry, err := s.loadDomainCachedEntry(dirName, recPath)
	if err != nil {
		return nil, err
	}
	if entry == nil || len(entry.docs) == 0 {
		return []ExperienceRecord{}, nil
	}
	return cloneRecordsFromDocs(entry.docs), nil
}

// readAllDomainEntriesAndIndexLocked returns immutable cached domain entries
// sorted by display domain together with the immutable *corpusIndex.
// When s.Root's mtime is unchanged and cached domains stat cleanly with intact
// mtime/size, os.ReadDir and index rebuilds are skipped entirely.
// Callers must hold s.mu.RLock() or s.mu.Lock().
func (s *Store) readAllDomainEntriesAndIndexLocked() ([]*cachedDomain, *corpusIndex, error) {
	s.cacheMu.Lock()
	ttl := s.cacheTTL
	lastCheck := s.lastCheck
	cachedDirs := s.cachedDirs
	cachedIdx := s.corpusIdx
	observedGen := s.cacheGen
	hasRoot := s.hasRootStat
	prevRootMod := s.rootModTime
	hasExtra := s.hasExtraDirs
	s.cacheMu.Unlock()

	// Opt-in TTL fast path (default 0 skips this check).
	if ttl > 0 && cachedIdx != nil && cachedDirs != nil && !lastCheck.IsZero() && time.Since(lastCheck) < ttl {
		return cachedDirs, cachedIdx, nil
	}

	rootInfo, err := os.Stat(s.Root)
	if err != nil {
		if os.IsNotExist(err) {
			s.clearCache()
			return nil, nil, nil
		}
		return nil, nil, err
	}

	// Fast path: root mtime unchanged, no unindexed subdirs, stat only cached records.json files.
	if hasRoot && !hasExtra && cachedDirs != nil && rootInfo.ModTime().Equal(prevRootMod) {
		fresh := true
		for _, e := range cachedDirs {
			recPath := filepath.Join(s.Root, e.dirName, recordsFileName)
			info, statErr := os.Lstat(recPath)
			if statErr != nil || !info.Mode().IsRegular() || !info.ModTime().Equal(e.modTime) || info.Size() != e.size {
				fresh = false
				break
			}
		}
		if fresh {
			if cachedIdx == nil {
				cachedIdx = buildCorpusIndex(cachedDirs)
			}
			s.cacheMu.Lock()
			// Only publish snapshot fields if cache generation is unchanged.
			if s.cacheGen == observedGen {
				s.corpusIdx = cachedIdx
				if ttl > 0 {
					s.lastCheck = time.Now()
				}
			}
			s.cacheMu.Unlock()
			return cachedDirs, cachedIdx, nil
		}
	}

	// Full directory scan fallback: reloads only changed/new domains, drops deleted ones.
	dirEntries, err := os.ReadDir(s.Root)
	if err != nil {
		if os.IsNotExist(err) {
			s.clearCache()
			return nil, nil, nil
		}
		return nil, nil, err
	}

	result := make([]*cachedDomain, 0, len(dirEntries))
	extraDir := false
	expectedGen := observedGen
	for _, dirEntry := range dirEntries {
		if !dirEntry.IsDir() {
			continue
		}
		dirName := dirEntry.Name()
		recPath := filepath.Join(s.Root, dirName, recordsFileName)
		entry, reloadedGen, reloaded, err := s.loadDomainCachedEntryGen(dirName, recPath)
		if err != nil {
			return nil, nil, err
		}
		if reloaded && reloadedGen == expectedGen+1 {
			expectedGen = reloadedGen
		}
		if entry == nil || len(entry.docs) == 0 {
			extraDir = true
			continue
		}
		result = append(result, entry)
	}

	slices.SortFunc(result, func(a, b *cachedDomain) int {
		return cmp.Compare(a.domain, b.domain)
	})
	idx := buildCorpusIndex(result)

	s.cacheMu.Lock()
	if s.cacheGen == expectedGen {
		s.ensureCacheLocked()
		if len(s.cache) > len(result) {
			for dirName := range s.cache {
				if !entriesContainDir(result, dirName) {
					delete(s.cache, dirName)
				}
			}
		}
		s.cachedDirs = result
		s.corpusIdx = idx
		s.cacheGen++
		s.rootModTime = rootInfo.ModTime()
		s.hasRootStat = true
		s.hasExtraDirs = extraDir
		if ttl > 0 {
			s.lastCheck = time.Now()
		} else {
			s.lastCheck = time.Time{}
		}
	}
	s.cacheMu.Unlock()

	return result, idx, nil
}

// readAllDomainEntriesCachedLocked returns immutable entries sorted by display
// domain without cloning records.
// Callers must hold s.mu.RLock() or s.mu.Lock().
func (s *Store) readAllDomainEntriesCachedLocked() ([]*cachedDomain, error) {
	entries, _, err := s.readAllDomainEntriesAndIndexLocked()
	return entries, err
}

func entriesContainDir(entries []*cachedDomain, dirName string) bool {
	for _, e := range entries {
		if e.dirName == dirName {
			return true
		}
	}
	return false
}

// readAllDomainRecordsCachedLocked scans s.Root, reloads only changed or new
// domains, drops deleted domains from cache, and returns sorted buckets.
// Callers must hold s.mu.RLock() or s.mu.Lock().
func (s *Store) readAllDomainRecordsCachedLocked() ([]domainBucket, error) {
	entries, err := s.readAllDomainEntriesCachedLocked()
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return []domainBucket{}, nil
	}
	buckets := make([]domainBucket, len(entries))
	for i, e := range entries {
		buckets[i] = domainBucket{
			dirName: e.dirName,
			domain:  e.domain,
			records: cloneRecordsFromDocs(e.docs),
		}
	}
	sort.Slice(buckets, func(i, j int) bool {
		return buckets[i].domain < buckets[j].domain
	})
	return buckets, nil
}

func cloneRecordsFromDocs(docs []indexedRecord) []ExperienceRecord {
	if len(docs) == 0 {
		return []ExperienceRecord{}
	}
	dst := make([]ExperienceRecord, len(docs))
	for i := range docs {
		dst[i] = cloneRecord(docs[i].rec)
	}
	return dst
}

func cloneStrings(src []string) []string {
	if src == nil {
		return nil
	}
	dst := make([]string, len(src))
	copy(dst, src)
	return dst
}

func cloneRecord(rec ExperienceRecord) ExperienceRecord {
	rec.Tags = cloneStrings(rec.Tags)
	rec.Links = cloneStrings(rec.Links)
	rec.Files = cloneStrings(rec.Files)
	rec.Symbols = cloneStrings(rec.Symbols)
	rec.Supersedes = cloneStrings(rec.Supersedes)
	return rec
}

func cloneRecords(src []ExperienceRecord) []ExperienceRecord {
	if src == nil {
		return []ExperienceRecord{}
	}
	dst := make([]ExperienceRecord, len(src))
	for i := range src {
		dst[i] = cloneRecord(src[i])
	}
	return dst
}
