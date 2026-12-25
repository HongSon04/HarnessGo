package exp

import (
	"cmp"
	"slices"
	"strings"
)

type termPosting struct {
	docIdx uint32
	tf     [6]uint16
}

// corpusIndex is an immutable snapshot of inverted BM25F, stem, trigram, and
// causal link adjacency indexes built from cached domain entries.
type corpusIndex struct {
	docs         []*indexedRecord
	byRef        map[string]int
	outLinks     [][]int
	inLinks      [][]int
	postings     map[string][]termPosting
	stemPostings map[string][]termPosting
	triPostings  map[trigram][]uint32
	sumLen        [6]float64
	nonEmpty      [6]int
	avgLen        [6]float64
	allActive     bool
	noArchived    bool
	hasLinks      bool
	fieldCoeff    [][6]float32 // weight / fieldNorm per doc & field
}

func buildCorpusIndex(entries []*cachedDomain) *corpusIndex {
	total := 0
	for _, e := range entries {
		total += len(e.docs)
	}
	idx := &corpusIndex{
		docs:         make([]*indexedRecord, 0, total),
		byRef:        make(map[string]int, total*2),
		postings:     make(map[string][]termPosting, total*8),
		stemPostings: make(map[string][]termPosting, total*6),
		triPostings:  make(map[trigram][]uint32, total*8),
		allActive:    true,
		noArchived:   true,
	}
	if total == 0 {
		return idx
	}

	bareIDCount := make(map[string]int, total)
	for _, e := range entries {
		for f := 0; f < 6; f++ {
			idx.sumLen[f] += e.sumLen[f]
			idx.nonEmpty[f] += e.nonEmpty[f]
		}
		for i := range e.docs {
			d := &e.docs[i]
			if !d.isActive {
				idx.allActive = false
			}
			if d.isArchived {
				idx.noArchived = false
			}
			docIdx := len(idx.docs)
			idx.docs = append(idx.docs, d)

			fullKey := strings.ToLower(strings.TrimSpace(d.rec.Domain) + "/" + strings.TrimSpace(d.rec.ID))
			idx.byRef[fullKey] = docIdx
			dirKey := strings.ToLower(e.dirName + "/" + strings.TrimSpace(d.rec.ID))
			idx.byRef[dirKey] = docIdx

			bareKey := strings.ToLower(strings.TrimSpace(d.rec.ID))
			if bareKey != "" {
				bareIDCount[bareKey]++
				if bareIDCount[bareKey] == 1 {
					idx.byRef[bareKey] = docIdx
				} else {
					idx.byRef[bareKey] = -1 // ambiguous bare ID
				}
			}
		}
	}

	for f := 0; f < 6; f++ {
		if idx.nonEmpty[f] > 0 {
			idx.avgLen[f] = idx.sumLen[f] / float64(idx.nonEmpty[f])
		}
	}

	idx.fieldCoeff = make([][6]float32, total)
	for docIdx, d := range idx.docs {
		var coeff [6]float32
		for f := 0; f < 6; f++ {
			if d.fieldLen[f] == 0 {
				continue
			}
			fieldNorm := 1.0
			if idx.avgLen[f] > 0 {
				fieldNorm = 1.0 - bm25Fields[f].b + bm25Fields[f].b*(float64(d.fieldLen[f])/idx.avgLen[f])
				if fieldNorm < 0.1 {
					fieldNorm = 0.1
				}
			}
			coeff[f] = float32(bm25Fields[f].weight / fieldNorm)
		}
		idx.fieldCoeff[docIdx] = coeff
	}

	// Build exact, stem, and trigram inverted posting lists in ascending docIdx order.
	seenTri := make(map[trigram]int, 128)
	var docStemTF map[string][6]uint16

	for docIdx, d := range idx.docs {
		docID := uint32(docIdx)
		var docExact map[string][6]uint16
		clear(seenTri)

		for f := 0; f < 6; f++ {
			fm := d.tf[f]
			if len(fm) == 0 {
				continue
			}
			if docExact == nil {
				docExact = make(map[string][6]uint16, 32)
			}
			for tok, cnt := range fm {
				if cnt <= 0 {
					continue
				}
				c := uint16(minInt(cnt, 65535))
				arr := docExact[tok]
				arr[f] = c
				docExact[tok] = arr

				if st := stemToken(tok); st != "" {
					if docStemTF == nil {
						docStemTF = make(map[string][6]uint16, 32)
					}
					sarr := docStemTF[st]
					if int(sarr[f])+int(c) > 65535 {
						sarr[f] = 65535
					} else {
						sarr[f] += c
					}
					docStemTF[st] = sarr
				}
			}
		}

		for tok, tfArr := range docExact {
			idx.postings[tok] = append(idx.postings[tok], termPosting{docIdx: docID, tf: tfArr})
		}
		if len(docStemTF) > 0 {
			for st, tfArr := range docStemTF {
				idx.stemPostings[st] = append(idx.stemPostings[st], termPosting{docIdx: docID, tf: tfArr})
			}
			clear(docStemTF)
		}

		addTris := func(list []trigram) {
			for _, tri := range list {
				if seenTri[tri] == docIdx+1 {
					continue
				}
				seenTri[tri] = docIdx + 1
				idx.triPostings[tri] = append(idx.triPostings[tri], docID)
			}
		}
		addTris(d.combinedTri)
		addTris(d.cueTri)
		addTris(d.tagsTri)
		addTris(d.lessonTri)
		for _, tl := range d.tagTri {
			addTris(tl)
		}
		for _, wl := range d.wordTri {
			addTris(wl)
		}
	}

	// Build resolved link adjacency lists (deduped, no self-loops).
	idx.outLinks = make([][]int, total)
	idx.inLinks = make([][]int, total)
	for docIdx, d := range idx.docs {
		if len(d.rec.Links) == 0 {
			continue
		}
		var out []int
		for _, rawLink := range d.rec.Links {
			targetIdx := idx.resolveLink(d.rec.Domain, rawLink)
			if targetIdx < 0 || targetIdx == docIdx {
				continue
			}
			if slices.Contains(out, targetIdx) {
				continue
			}
			out = append(out, targetIdx)
			idx.inLinks[targetIdx] = append(idx.inLinks[targetIdx], docIdx)
		}
		if len(out) > 0 {
			slices.Sort(out)
			idx.outLinks[docIdx] = out
			idx.hasLinks = true
		}
	}
	for i := range idx.inLinks {
		if len(idx.inLinks[i]) > 1 {
			slices.Sort(idx.inLinks[i])
		}
	}

	return idx
}

func (idx *corpusIndex) resolveLink(srcDomain, rawRef string) int {
	key := strings.ToLower(strings.TrimSpace(rawRef))
	if key == "" {
		return -1
	}
	if pos, ok := idx.byRef[key]; ok && pos >= 0 {
		return pos
	}
	if !strings.Contains(key, "/") && srcDomain != "" {
		scoped := strings.ToLower(strings.TrimSpace(srcDomain)) + "/" + key
		if pos, ok := idx.byRef[scoped]; ok && pos >= 0 {
			return pos
		}
	}
	return -1
}

// buildSingleDomainIndex constructs a compact corpusIndex for a single cached domain.
func buildSingleDomainIndex(entry *cachedDomain) *corpusIndex {
	if entry == nil || len(entry.docs) == 0 {
		return &corpusIndex{}
	}
	return buildCorpusIndex([]*cachedDomain{entry})
}

func compareDocsByID(a, b *indexedRecord) int {
	if c := compareIndexedTimestampsDesc(a, b); c != 0 {
		return c
	}
	return cmp.Compare(a.rec.ID, b.rec.ID)
}
