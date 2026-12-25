package exp

const (
	spreadHop1Decay   = 0.35
	spreadHop2Decay   = 0.12
	spreadOutDirMult  = 1.0
	spreadInDirMult   = 0.7
	spreadMaxCapRatio = 0.85
	spreadMaxSeeds    = 10
)

type spreadEntry struct {
	boost   float64
	viaRef  string
	seedCap float64
}

// applySpreadingActivation propagates scores over resolved outLinks (1.0x) and
// inLinks (0.7x) for 1 or 2 hops. hops == 0 defaults to 1; hops < 0 disables
// spreading; hops > 2 is clamped to 2. Only nodes satisfying allowed are
// emitted or traversed.
func applySpreadingActivation(
	candidates []scoredCandidate,
	idx *corpusIndex,
	docToCandPos map[int]int,
	allowed func(docIdx int, d *indexedRecord) bool,
	hops int,
) []scoredCandidate {
	if idx == nil || len(candidates) == 0 || hops < 0 {
		return candidates
	}
	if hops == 0 {
		hops = 1
	} else if hops > 2 {
		hops = 2
	}

	// Collect top direct hits as seeds without allocating ref strings for non-seeds.
	type seedInfo struct {
		docIdx int
		score  float64
		ref    string
	}
	var topSeeds [spreadMaxSeeds]seedInfo
	nSeeds := 0
	for _, c := range candidates {
		if c.finalScore <= 0 || c.docIdx < 0 {
			continue
		}
		if nSeeds < spreadMaxSeeds {
			topSeeds[nSeeds] = seedInfo{docIdx: c.docIdx, score: c.finalScore}
			nSeeds++
			// Maintain ascending order at tail or find min lazily when full.
			continue
		}
		minPos := 0
		for i := 1; i < spreadMaxSeeds; i++ {
			if topSeeds[i].score < topSeeds[minPos].score {
				minPos = i
			}
		}
		if c.finalScore > topSeeds[minPos].score {
			topSeeds[minPos] = seedInfo{docIdx: c.docIdx, score: c.finalScore}
		}
	}
	if nSeeds == 0 {
		return candidates
	}
	seeds := topSeeds[:nSeeds]
	for i := range seeds {
		d := idx.docs[seeds[i].docIdx]
		seeds[i].ref = d.rec.Domain + "/" + d.rec.ID
	}

	// Track best spread boost per target docIdx.
	var bestSpread map[int]spreadEntry
	recordSpread := func(targetIdx int, boost float64, viaRef string, seedScore float64) {
		if boost <= 0 || targetIdx < 0 || targetIdx >= len(idx.docs) {
			return
		}
		if allowed != nil && !allowed(targetIdx, idx.docs[targetIdx]) {
			return
		}
		capScore := seedScore * spreadMaxCapRatio
		if boost > capScore {
			boost = capScore
		}
		if bestSpread == nil {
			bestSpread = make(map[int]spreadEntry, 16)
		}
		prev, exists := bestSpread[targetIdx]
		if !exists || boost > prev.boost {
			bestSpread[targetIdx] = spreadEntry{
				boost:   boost,
				viaRef:  viaRef,
				seedCap: capScore,
			}
		}
	}

	for _, seed := range seeds {
		hop1Seen := make(map[int]float64, len(idx.outLinks[seed.docIdx])+len(idx.inLinks[seed.docIdx]))
		expand := func(srcIdx int, decay float64, viaRef string, parentDir float64, isHop1 bool) {
			for _, nb := range idx.outLinks[srcIdx] {
				if nb == seed.docIdx {
					continue
				}
				if allowed != nil && !allowed(nb, idx.docs[nb]) {
					continue
				}
				dir := spreadOutDirMult
				boost := seed.score * decay * dir
				if !isHop1 {
					boost = seed.score * decay * parentDir * dir
				}
				recordSpread(nb, boost, viaRef, seed.score)
				if isHop1 && hops >= 2 {
					if dir > hop1Seen[nb] {
						hop1Seen[nb] = dir
					}
				}
			}
			for _, nb := range idx.inLinks[srcIdx] {
				if nb == seed.docIdx {
					continue
				}
				if allowed != nil && !allowed(nb, idx.docs[nb]) {
					continue
				}
				dir := spreadInDirMult
				boost := seed.score * decay * dir
				if !isHop1 {
					boost = seed.score * decay * parentDir * dir
				}
				recordSpread(nb, boost, viaRef, seed.score)
				if isHop1 && hops >= 2 {
					if dir > hop1Seen[nb] {
						hop1Seen[nb] = dir
					}
				}
			}
		}

		expand(seed.docIdx, spreadHop1Decay, seed.ref, 1.0, true)
		if hops >= 2 && len(hop1Seen) > 0 {
			for h1Idx, h1Dir := range hop1Seen {
				h1Ref := idx.docs[h1Idx].rec.Domain + "/" + idx.docs[h1Idx].rec.ID
				expand(h1Idx, spreadHop2Decay, h1Ref, h1Dir, false)
			}
		}
	}

	if len(bestSpread) == 0 {
		return candidates
	}

	for targetIdx, sp := range bestSpread {
		if pos, isDirect := docToCandPos[targetIdx]; isDirect {
			c := &candidates[pos]
			// Direct hit gets a modest spread signal boost while preserving score sanity.
			c.spreadBoost = roundScore(sp.boost)
			c.viaLink = sp.viaRef
			continue
		}
		d := idx.docs[targetIdx]
		score := roundScore(minFloat(sp.boost, sp.seedCap))
		if score <= 0 {
			continue
		}
		// Keep suppressed records penalized if surfaced through IncludeSuperseded.
		if d.isSuperseded {
			score = roundScore(score * supersededScoreFactor)
		}
		candidates = append(candidates, scoredCandidate{
			doc:         d,
			docIdx:      targetIdx,
			finalScore:  score,
			spreadBoost: score,
			viaLink:     sp.viaRef,
		})
	}
	return candidates
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
