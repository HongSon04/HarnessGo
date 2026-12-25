package exp

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	bm25K1 = 1.2
	rrfK   = 60

	trigramMinQueryRunes = 4
	trigramDiceThreshold = 0.12
	trigramWordThreshold = 0.40

	phraseCueBonus    = 2.0
	phraseLessonBonus = 1.0
	projectMatchBonus = 1.2
	domainMatchBonus  = 1.5

	recencyFreshHours = 24.0
	recencyDecayHours = 90.0 * 24.0
	recencyMaxLift    = 0.06
)

type bm25Field struct {
	weight float64
	b      float64
}

var bm25Fields = [6]bm25Field{
	{weight: 3.5, b: 0.55}, // Cue
	{weight: 3.0, b: 0.35}, // Tags
	{weight: 2.2, b: 0.65}, // Lesson
	{weight: 1.8, b: 0.50}, // Edits
	{weight: 1.4, b: 0.40}, // Task
	{weight: 1.0, b: 0.70}, // Evidence
}

// ScoreDetails explains the component signals behind a SearchResult score.
type ScoreDetails struct {
	BM25F          float64 `json:"bm25f"`
	TrigramDice    float64 `json:"trigram_dice"`
	RRF            float64 `json:"rrf"`
	ConfidenceMult float64 `json:"confidence_mult"`
	FeedbackMult   float64 `json:"feedback_mult"`
	RecencyFreq    float64 `json:"recency_freq"`
	PhraseBonus    float64 `json:"phrase_bonus,omitempty"`
	ProjectBonus   float64 `json:"project_bonus,omitempty"`
	DomainBonus    float64 `json:"domain_bonus,omitempty"`
}

// Stopwords filtered out of BM25F queries only when at least one non-stopword
// token is present. Ambiguous folded Vietnamese words such as "ma" (code/mã),
// "do" (degree/độ), "de" (topic/đề), "tu" (word/từ), and "co" (mechanism/cơ)
// are intentionally excluded.
var stopwords = map[string]struct{}{
	// English
	"the": {}, "and": {}, "for": {}, "with": {}, "from": {}, "that": {},
	"this": {}, "when": {}, "into": {}, "not": {}, "are": {}, "was": {},
	"were": {}, "has": {}, "have": {}, "had": {}, "can": {}, "use": {},
	"using": {}, "how": {}, "why": {}, "what": {}, "where": {}, "which": {},
	"who": {}, "will": {}, "would": {}, "should": {}, "could": {}, "been": {},
	"being": {}, "does": {}, "did": {}, "but": {}, "its": {}, "our": {},
	"your": {}, "their": {}, "they": {}, "them": {}, "then": {}, "than": {},
	"there": {}, "here": {}, "about": {}, "also": {}, "only": {}, "just": {},
	"very": {}, "some": {}, "such": {}, "each": {}, "more": {}, "most": {},
	"other": {}, "over": {}, "under": {}, "again": {}, "is": {}, "in": {},
	"on": {}, "at": {}, "to": {}, "of": {}, "by": {}, "as": {}, "or": {},
	"it": {}, "be": {}, "an": {}, "if": {}, "we": {}, "no": {},
	// Vietnamese (folded)
	"cua": {}, "cho": {}, "voi": {}, "khi": {}, "trong": {}, "nhu": {},
	"nay": {}, "duoc": {}, "la": {}, "va": {}, "cac": {}, "mot": {},
	"khong": {}, "bi": {}, "nhung": {}, "theo": {}, "neu": {}, "thi": {},
	"hoac": {}, "ngay": {}, "khac": {}, "moi": {}, "nhat": {}, "giua": {},
	"tren": {}, "duoi": {},
}

// Common CS acronyms used solely for exact-cover splitting of long ALL-CAPS
// runs (e.g., getHTTPURL -> get, http, url) without splitting ordinary words.
var knownAcronyms = []string{
	"HTTPS", "HTTP", "GRPC", "HTML", "JSON", "YAML", "TOML", "SAML", "OIDC",
	"REST", "CORS", "CSRF", "UUID", "GUID", "URL", "URI", "API", "XML", "CSS",
	"UTF", "TCP", "UDP", "TLS", "SSL", "SSH", "DNS", "JWT", "EOF", "SQL", "RPC",
	"CLI", "GUI", "SDK", "AST", "CFG", "TTL", "LRU", "PID", "GID", "UID", "ENV",
	"SSE", "WASM", "CRUD", "RBAC", "SMTP", "LDAP",
}

// foldDiacritics lowercases s and folds Vietnamese (including đ/Đ -> d) and
// common Latin diacritics (plus NFD combining marks) to ASCII equivalents.
func foldDiacritics(s string) string {
	if s == "" {
		return ""
	}
	fast := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf || (c >= 'A' && c <= 'Z') {
			fast = false
			break
		}
	}
	if fast {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < utf8.RuneSelf {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			b.WriteByte(byte(r))
			continue
		}
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if r == 'Đ' || r == 'đ' {
			b.WriteByte('d')
			continue
		}
		lr := unicode.ToLower(r)
		if mapped := foldRune(lr); mapped != "" {
			b.WriteString(mapped)
		} else {
			b.WriteRune(lr)
		}
	}
	return b.String()
}

func foldRune(r rune) string {
	switch r {
	case 'đ':
		return "d"
	// Vietnamese & Latin a / ă / â
	case 'à', 'á', 'ả', 'ã', 'ạ',
		'ă', 'ằ', 'ắ', 'ẳ', 'ẵ', 'ặ',
		'â', 'ầ', 'ấ', 'ẩ', 'ẫ', 'ậ',
		'ä', 'å', 'ā':
		return "a"
	case 'æ':
		return "ae"
	case 'ç', 'ć', 'č':
		return "c"
	// Vietnamese & Latin e / ê
	case 'è', 'é', 'ẻ', 'ẽ', 'ẹ',
		'ê', 'ề', 'ế', 'ể', 'ễ', 'ệ',
		'ë', 'ē':
		return "e"
	case 'ğ':
		return "g"
	// Vietnamese & Latin i
	case 'ì', 'í', 'ỉ', 'ĩ', 'ị',
		'î', 'ï', 'ī', 'ı':
		return "i"
	case 'ł':
		return "l"
	case 'ñ', 'ń':
		return "n"
	// Vietnamese & Latin o / ô / ơ
	case 'ò', 'ó', 'ỏ', 'õ', 'ọ',
		'ô', 'ồ', 'ố', 'ổ', 'ỗ', 'ộ',
		'ơ', 'ờ', 'ớ', 'ở', 'ỡ', 'ợ',
		'ö', 'ø', 'ō':
		return "o"
	case 'œ':
		return "oe"
	case 'ś', 'š', 'ş', 'ș':
		return "s"
	case 'ß':
		return "ss"
	case 'ț':
		return "t"
	// Vietnamese & Latin u / ư
	case 'ù', 'ú', 'ủ', 'ũ', 'ụ',
		'ư', 'ừ', 'ứ', 'ử', 'ữ', 'ự',
		'û', 'ü', 'ū':
		return "u"
	// Vietnamese & Latin y
	case 'ỳ', 'ý', 'ỷ', 'ỹ', 'ỵ',
		'ÿ':
		return "y"
	case 'ź', 'ż', 'ž':
		return "z"
	default:
		return ""
	}
}

func isIdentRune(r rune) bool {
	if isCJKRune(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || r == '_' || r == '-'
}

// tokenizeCodeAware folds diacritics, splits snake_case/kebab-case/camelCase
// (including acronym transitions) on original casing before lowercasing, handles
// CJK unigrams/bigrams, and returns deduplicated tokens preserving order.
func tokenizeCodeAware(s string) []string {
	raw := tokenizeCodeAwareStream(s, true)
	if len(raw) == 0 {
		return nil
	}
	return raw
}

// tokenizeCodeAwareTF returns the code-aware token stream preserving term
// multiplicity for BM25F term frequency and field length computation.
func tokenizeCodeAwareTF(s string) []string {
	return tokenizeCodeAwareStream(s, false)
}

func tokenizeCodeAwareStream(s string, dedupeAll bool) []string {
	if s == "" {
		return nil
	}
	var tokens []string
	var seen map[string]struct{}
	if dedupeAll {
		seen = make(map[string]struct{})
	}
	var cur []rune
	var cjk []rune

	emit := func(tok string) {
		if tok == "" {
			return
		}
		if dedupeAll {
			if _, exists := seen[tok]; exists {
				return
			}
			seen[tok] = struct{}{}
		}
		tokens = append(tokens, tok)
	}

	flushWord := func() {
		if len(cur) == 0 {
			return
		}
		start, end := 0, len(cur)
		for start < end && (cur[start] == '_' || cur[start] == '-') {
			start++
		}
		for end > start && (cur[end-1] == '_' || cur[end-1] == '-') {
			end--
		}
		word := cur[start:end]
		cur = cur[:0]
		if len(word) == 0 {
			return
		}

		// Within a single identifier occurrence, avoid double-emitting the exact
		// same token when a sub-part equals the whole word.
		var localSeen map[string]struct{}
		if !dedupeAll {
			localSeen = make(map[string]struct{}, 4)
		}
		emitWord := func(tok string) {
			if utf8.RuneCountInString(tok) < 2 {
				return
			}
			if !dedupeAll {
				if _, exists := localSeen[tok]; exists {
					return
				}
				localSeen[tok] = struct{}{}
			}
			emit(tok)
		}

		wholeFolded := foldDiacritics(string(word))
		emitWord(wholeFolded)

		// Split on '_' and '-' first, then split camelCase/acronyms on original case.
		segStart := 0
		for i := 0; i <= len(word); i++ {
			if i == len(word) || word[i] == '_' || word[i] == '-' {
				seg := word[segStart:i]
				segStart = i + 1
				if len(seg) == 0 {
					continue
				}
				segFolded := foldDiacritics(string(seg))
				emitWord(segFolded)
				for _, part := range splitCamelAndAcronyms(seg) {
					emitWord(foldDiacritics(string(part)))
				}
			}
		}
	}

	flushCJK := func() {
		if len(cjk) == 0 {
			return
		}
		if len(cjk) == 1 {
			emit(string(cjk))
		} else {
			for i := 0; i < len(cjk)-1; i++ {
				emit(string(cjk[i : i+2]))
			}
		}
		cjk = cjk[:0]
	}

	for _, r := range s {
		if isCJKRune(r) {
			flushWord()
			cjk = append(cjk, r)
		} else if isIdentRune(r) {
			flushCJK()
			cur = append(cur, r)
		} else {
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func splitCamelAndAcronyms(runes []rune) [][]rune {
	if len(runes) < 2 {
		return nil
	}
	var parts [][]rune
	start := 0
	for i := 1; i < len(runes); i++ {
		prev := runes[i-1]
		curr := runes[i]
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		split := false
		if (unicode.IsLower(prev) || unicode.Is(unicode.Mn, prev)) && unicode.IsUpper(curr) {
			split = true
		} else if unicode.IsUpper(prev) && unicode.IsUpper(curr) && next != 0 && unicode.IsLower(next) {
			split = true
		} else if unicode.IsDigit(prev) != unicode.IsDigit(curr) && !unicode.Is(unicode.Mn, curr) && !unicode.Is(unicode.Mn, prev) {
			split = true
		}
		if split {
			parts = append(parts, runes[start:i])
			start = i
		}
	}
	parts = append(parts, runes[start:])

	var out [][]rune
	for _, p := range parts {
		if acr := splitAllCapsAcronyms(p); len(acr) > 1 {
			out = append(out, acr...)
		} else {
			out = append(out, p)
		}
	}
	if len(out) <= 1 {
		return nil
	}
	return out
}

// splitAllCapsAcronyms decomposes an uppercase ASCII run only when the entire
// run partitions cleanly into known CS acronyms (e.g. HTTPURL -> HTTP, URL).
func splitAllCapsAcronyms(runes []rune) [][]rune {
	if len(runes) < 5 {
		return nil
	}
	for _, r := range runes {
		if r < 'A' || r > 'Z' {
			return nil
		}
	}
	s := string(runes)
	n := len(s)
	// dp[i] holds the index of the next split from i, or -1 if unreachable.
	next := make([]int, n+1)
	for i := range next {
		next[i] = -1
	}
	next[n] = n
	for i := n - 1; i >= 0; i-- {
		for _, acr := range knownAcronyms {
			l := len(acr)
			if i+l <= n && s[i:i+l] == acr && next[i+l] != -1 {
				next[i] = i + l
				break
			}
		}
	}
	if next[0] == -1 {
		return nil
	}
	var res [][]rune
	for i := 0; i < n; i = next[i] {
		res = append(res, runes[i:next[i]])
	}
	return res
}

func filterQueryStopwords(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if _, isStop := stopwords[tok]; !isStop {
			filtered = append(filtered, tok)
		}
	}
	if len(filtered) == 0 {
		return tokens
	}
	return filtered
}

func isStopword(tok string) bool {
	_, ok := stopwords[tok]
	return ok
}

type trigram uint64

func makeTrigram(a, b, c rune) trigram {
	return (trigram(uint32(a)&0x1FFFFF) << 42) |
		(trigram(uint32(b)&0x1FFFFF) << 21) |
		trigram(uint32(c)&0x1FFFFF)
}

func normalizeSpacesFolded(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	out := b.String()
	return strings.TrimSuffix(out, " ")
}

func extractSortedTrigrams(s string) []trigram {
	if len(s) < 3 {
		return nil
	}
	runes := []rune(s)
	if len(runes) < 3 {
		return nil
	}
	out := make([]trigram, len(runes)-2)
	for i := 0; i <= len(runes)-3; i++ {
		out[i] = makeTrigram(runes[i], runes[i+1], runes[i+2])
	}
	slices.Sort(out)
	w := 1
	for i := 1; i < len(out); i++ {
		if out[i] != out[w-1] {
			out[w] = out[i]
			w++
		}
	}
	return out[:w]
}

func diceTrigramOverlapSorted(q, d []trigram, minDice float64, requireTwo bool, best float64) float64 {
	m, n := len(q), len(d)
	if m == 0 || n == 0 {
		return 0
	}
	minLen := m
	if n < minLen {
		minLen = n
	}
	if requireTwo && minLen < 2 {
		return 0
	}
	denom := float64(m + n)
	upper := (2.0 * float64(minLen)) / denom
	if upper < minDice || upper <= best {
		return 0
	}
	if q[m-1] < d[0] || d[n-1] < q[0] {
		return 0
	}
	i, j, shared := 0, 0, 0
	for i < m && j < n {
		qa, db := q[i], d[j]
		if qa == db {
			shared++
			i++
			j++
		} else if qa < db {
			i++
		} else {
			j++
		}
	}
	if shared == 0 || (requireTwo && shared < 2) {
		return 0
	}
	dice := (2.0 * float64(shared)) / denom
	if dice < minDice {
		return 0
	}
	return dice
}

func maxTrigramDiceIndexed(q []trigram, d *indexedRecord) float64 {
	qLen := len(q)
	if qLen == 0 {
		return 0
	}
	requireTwo := qLen >= 4
	best := 0.0
	if d := diceTrigramOverlapSorted(q, d.combinedTri, trigramDiceThreshold, requireTwo, best); d > best {
		best = d
	}
	if d := diceTrigramOverlapSorted(q, d.cueTri, trigramDiceThreshold, requireTwo, best); d > best {
		best = d
	}
	if d := diceTrigramOverlapSorted(q, d.tagsTri, trigramDiceThreshold, requireTwo, best); d > best {
		best = d
	}
	if d := diceTrigramOverlapSorted(q, d.lessonTri, trigramDiceThreshold, requireTwo, best); d > best {
		best = d
	}
	for _, tri := range d.tagTri {
		if d := diceTrigramOverlapSorted(q, tri, trigramDiceThreshold, requireTwo, best); d > best {
			best = d
		}
	}
	// Per-word Dice prevents long fields from drowning out a 1-2 char typo in a
	// single identifier, gated strictly to avoid accidental 1-trigram hits.
	if qLen >= 3 {
		for _, tri := range d.wordTri {
			if d := diceTrigramOverlapSorted(q, tri, trigramWordThreshold, true, best); d > best {
				best = d
			}
		}
	}
	return best
}

// indexedRecord holds pre-folded strings, BM25F term frequencies, sorted
// deduplicated trigrams, and parsed timestamps computed once per cache load.
// It is immutable after construction.
type indexedRecord struct {
	rec           ExperienceRecord
	cueF          string
	tagsF         string
	lessonF       string
	editsF        string
	taskF         string
	evidenceF     string
	projectTrim   string
	projectF      string
	domainF       string
	tagsLower     []string
	confRank      int
	fieldLen      [6]int
	tf            [6]map[string]int
	combinedTri   []trigram
	cueTri        []trigram
	tagsTri       []trigram
	lessonTri     []trigram
	tagTri        [][]trigram
	wordTri       [][]trigram
	updatedAtTime time.Time
	hasUpdatedAt  bool
	latestTime    time.Time
	confMult      float64
	fbMult        float64
	freqTerm      float64
}

func buildIndexedRecord(rec ExperienceRecord) indexedRecord {
	tagsJoined := strings.Join(rec.Tags, " ")
	cueF := foldDiacritics(rec.Cue)
	tagsF := foldDiacritics(tagsJoined)
	lessonF := foldDiacritics(rec.Lesson)
	editsF := foldDiacritics(rec.Edits)
	taskF := foldDiacritics(rec.Task)
	evidenceF := foldDiacritics(rec.Evidence)
	projectTrim := strings.TrimSpace(rec.Project)

	var tagsLower []string
	var tagTri [][]trigram
	if len(rec.Tags) > 0 {
		tagsLower = make([]string, len(rec.Tags))
		seenTag := make(map[string]struct{}, len(rec.Tags))
		for i, t := range rec.Tags {
			tagsLower[i] = strings.ToLower(strings.TrimSpace(t))
			ft := normalizeSpacesFolded(foldDiacritics(t))
			if ft == "" {
				continue
			}
			if _, ok := seenTag[ft]; ok {
				continue
			}
			seenTag[ft] = struct{}{}
			if tri := extractSortedTrigrams(ft); len(tri) > 0 {
				tagTri = append(tagTri, tri)
			}
		}
	}

	var wordTri [][]trigram
	seenWord := make(map[string]struct{})
	for _, field := range [3]string{cueF, tagsF, lessonF} {
		for _, w := range strings.FieldsFunc(field, func(r rune) bool {
			return !isIdentRune(r) && !isCJKRune(r)
		}) {
			w = strings.Trim(w, "_-")
			if utf8.RuneCountInString(w) < 4 {
				continue
			}
			if _, ok := seenWord[w]; ok {
				continue
			}
			seenWord[w] = struct{}{}
			if tri := extractSortedTrigrams(w); len(tri) >= 2 {
				wordTri = append(wordTri, tri)
			}
		}
	}

	d := indexedRecord{
		rec:         rec,
		cueF:        cueF,
		tagsF:       tagsF,
		lessonF:     lessonF,
		editsF:      editsF,
		taskF:       taskF,
		evidenceF:   evidenceF,
		projectTrim: projectTrim,
		projectF:    foldDiacritics(projectTrim),
		domainF:     foldDiacritics(strings.TrimSpace(rec.Domain)),
		tagsLower:   tagsLower,
		confRank:    confidenceRank(rec.Confidence),
		combinedTri: extractSortedTrigrams(normalizeSpacesFolded(strings.TrimSpace(cueF + " " + tagsF + " " + lessonF))),
		cueTri:      extractSortedTrigrams(normalizeSpacesFolded(cueF)),
		tagsTri:     extractSortedTrigrams(normalizeSpacesFolded(tagsF)),
		lessonTri:   extractSortedTrigrams(normalizeSpacesFolded(lessonF)),
		tagTri:      tagTri,
		wordTri:     wordTri,
		latestTime:  laterTimestamp(rec.UpdatedAt, rec.LastRecalledAt),
		confMult:    confidenceMultiplier(rec.Confidence),
		fbMult:      feedbackMultiplier(rec.HelpfulCount, rec.StaleCount),
		freqTerm:    0.03 * math.Log1p(float64(maxInt(rec.Hits, 0))),
	}
	if t, err := parseTimestamp(rec.UpdatedAt); err == nil {
		d.updatedAtTime = t
		d.hasUpdatedAt = true
	}

	rawFields := [6]string{rec.Cue, tagsJoined, rec.Lesson, rec.Edits, rec.Task, rec.Evidence}
	for f := 0; f < 6; f++ {
		if rawFields[f] == "" {
			continue
		}
		toks := tokenizeCodeAwareTF(rawFields[f])
		if len(toks) == 0 {
			continue
		}
		d.fieldLen[f] = len(toks)
		counts := make(map[string]int, len(toks))
		for _, tok := range toks {
			counts[tok]++
		}
		d.tf[f] = counts
	}
	return d
}

func (d *indexedRecord) hasTagLower(tagLower string) bool {
	for _, t := range d.tagsLower {
		if t == tagLower {
			return true
		}
	}
	return false
}

func (d *indexedRecord) fieldFolded(f int) string {
	switch f {
	case 0:
		return d.cueF
	case 1:
		return d.tagsF
	case 2:
		return d.lessonF
	case 3:
		return d.editsF
	case 4:
		return d.taskF
	default:
		return d.evidenceF
	}
}

func (d *indexedRecord) termCount(f int, tok string, singleCJK bool) int {
	if singleCJK {
		return strings.Count(d.fieldFolded(f), tok)
	}
	if d.tf[f] == nil {
		return 0
	}
	return d.tf[f][tok]
}

func compareIndexedTimestampsDesc(a, b *indexedRecord) int {
	if a.hasUpdatedAt && b.hasUpdatedAt {
		if a.updatedAtTime.After(b.updatedAtTime) {
			return -1
		}
		if a.updatedAtTime.Before(b.updatedAtTime) {
			return 1
		}
		return 0
	}
	if a.rec.UpdatedAt > b.rec.UpdatedAt {
		return -1
	}
	if a.rec.UpdatedAt < b.rec.UpdatedAt {
		return 1
	}
	return 0
}

type scoredCandidate struct {
	doc         *indexedRecord
	bm25Raw     float64
	bm25Core    float64
	phraseBonus float64
	projBonus   float64
	domBonus    float64
	trigramDice float64
	rrf         float64
	finalScore  float64
	actrBoost   float64
	rankA       int
	rankB       int
}

func rankIndexedHybrid(entries []*cachedDomain, filtered []*indexedRecord, useFiltered bool, rawQuery, targetDirName string, limit int, includeDetails bool) []SearchResult {
	var nDocs int
	var sumLen [6]float64
	var nonEmptyCount [6]int
	if useFiltered {
		nDocs = len(filtered)
		for _, d := range filtered {
			for f := 0; f < 6; f++ {
				if d.fieldLen[f] > 0 {
					sumLen[f] += float64(d.fieldLen[f])
					nonEmptyCount[f]++
				}
			}
		}
	} else {
		for _, e := range entries {
			nDocs += len(e.docs)
			for f := 0; f < 6; f++ {
				sumLen[f] += e.sumLen[f]
				nonEmptyCount[f] += e.nonEmpty[f]
			}
		}
	}
	if nDocs == 0 {
		return []SearchResult{}
	}

	var avgLen [6]float64
	for f := 0; f < 6; f++ {
		if nonEmptyCount[f] > 0 {
			avgLen[f] = sumLen[f] / float64(nonEmptyCount[f])
		}
	}

	now := time.Now().UTC()
	trimmedQuery := strings.TrimSpace(rawQuery)
	qFolded := normalizeSpacesFolded(foldDiacritics(trimmedQuery))
	qTokens := filterQueryStopwords(tokenizeCodeAware(trimmedQuery))

	var cjkBuf [16]bool
	var dfBuf [16]int
	var idfBuf [16]float64
	var qTokenCJK []bool
	var df []int
	var idf []float64
	if len(qTokens) <= len(cjkBuf) {
		qTokenCJK = cjkBuf[:len(qTokens)]
		df = dfBuf[:len(qTokens)]
		idf = idfBuf[:len(qTokens)]
	} else {
		qTokenCJK = make([]bool, len(qTokens))
		df = make([]int, len(qTokens))
		idf = make([]float64, len(qTokens))
	}
	for i, tok := range qTokens {
		qTokenCJK[i] = hasCJKRune(tok) && utf8.RuneCountInString(tok) == 1
	}

	var qTrigrams []trigram
	if utf8.RuneCountInString(qFolded) >= trigramMinQueryRunes {
		qTrigrams = extractSortedTrigrams(qFolded)
	}

	// Accumulate DF in a single pass over documents (zero extra allocations).
	countDocDF := func(d *indexedRecord) {
		for ti, tok := range qTokens {
			singleCJK := qTokenCJK[ti]
			for f := 0; f < 6; f++ {
				if d.termCount(f, tok, singleCJK) > 0 {
					df[ti]++
					break
				}
			}
		}
	}
	if useFiltered {
		for _, d := range filtered {
			countDocDF(d)
		}
	} else {
		for _, e := range entries {
			for i := range e.docs {
				countDocDF(&e.docs[i])
			}
		}
	}
	for ti := range qTokens {
		idf[ti] = math.Log(1.0 + (float64(nDocs)-float64(df[ti])+0.5)/(float64(df[ti])+0.5))
	}

	candidates := make([]scoredCandidate, 0, nDocs)
	var bm25Order []int
	var triOrder []int

	scoreDoc := func(d *indexedRecord) {
		bm25Core := 0.0
		for ti, tok := range qTokens {
			if df[ti] == 0 {
				continue
			}
			singleCJK := qTokenCJK[ti]
			pseudoTF := 0.0
			for f := 0; f < 6; f++ {
				cnt := d.termCount(f, tok, singleCJK)
				if cnt == 0 {
					continue
				}
				fieldNorm := 1.0
				if avgLen[f] > 0 {
					effLen := float64(d.fieldLen[f])
					if singleCJK && effLen == 0 {
						effLen = float64(utf8.RuneCountInString(d.fieldFolded(f)))
					}
					fieldNorm = 1.0 - bm25Fields[f].b + bm25Fields[f].b*(effLen/avgLen[f])
					if fieldNorm < 0.1 {
						fieldNorm = 0.1
					}
				}
				pseudoTF += bm25Fields[f].weight * (float64(cnt) / fieldNorm)
			}
			if pseudoTF > 0 {
				bm25Core += idf[ti] * ((pseudoTF * (bm25K1 + 1.0)) / (pseudoTF + bm25K1))
			}
		}

		phraseBonus := 0.0
		if qFolded != "" {
			if containsMatch(d.cueF, qFolded) {
				phraseBonus += phraseCueBonus
			}
			if containsMatch(d.lessonF, qFolded) {
				phraseBonus += phraseLessonBonus
			}
		}

		projBonus := 0.0
		if qFolded != "" && d.projectF != "" && projectMatchesQuery(d.projectF, qFolded, qTokens) {
			projBonus = projectMatchBonus
		}

		domBonus := 0.0
		if targetDirName == "" && qFolded != "" && d.domainF != "" &&
			(qFolded == d.domainF || containsMatch(qFolded, d.domainF)) {
			domBonus = domainMatchBonus
		}

		bm25Raw := bm25Core + phraseBonus + projBonus + domBonus
		triDice := 0.0
		if len(qTrigrams) > 0 {
			triDice = maxTrigramDiceIndexed(qTrigrams, d)
		}

		if bm25Raw == 0 && triDice == 0 {
			return
		}

		pos := len(candidates)
		candidates = append(candidates, scoredCandidate{
			doc:         d,
			bm25Raw:     bm25Raw,
			bm25Core:    bm25Core,
			phraseBonus: phraseBonus,
			projBonus:   projBonus,
			domBonus:    domBonus,
			trigramDice: triDice,
		})
		if bm25Raw > 0 {
			bm25Order = append(bm25Order, pos)
		}
		if triDice > 0 {
			triOrder = append(triOrder, pos)
		}
	}

	if useFiltered {
		for _, d := range filtered {
			scoreDoc(d)
		}
	} else {
		for _, e := range entries {
			for i := range e.docs {
				scoreDoc(&e.docs[i])
			}
		}
	}

	if len(candidates) == 0 {
		return []SearchResult{}
	}

	slices.SortStableFunc(bm25Order, func(a, b int) int {
		ca, cb := candidates[a], candidates[b]
		if ca.bm25Raw != cb.bm25Raw {
			if ca.bm25Raw > cb.bm25Raw {
				return -1
			}
			return 1
		}
		if ca.trigramDice != cb.trigramDice {
			if ca.trigramDice > cb.trigramDice {
				return -1
			}
			return 1
		}
		if c := compareIndexedTimestampsDesc(ca.doc, cb.doc); c != 0 {
			return c
		}
		return cmp.Compare(ca.doc.rec.ID, cb.doc.rec.ID)
	})
	for rank, pos := range bm25Order {
		candidates[pos].rankA = rank + 1
	}

	slices.SortStableFunc(triOrder, func(a, b int) int {
		ca, cb := candidates[a], candidates[b]
		if ca.trigramDice != cb.trigramDice {
			if ca.trigramDice > cb.trigramDice {
				return -1
			}
			return 1
		}
		if ca.bm25Raw != cb.bm25Raw {
			if ca.bm25Raw > cb.bm25Raw {
				return -1
			}
			return 1
		}
		if c := compareIndexedTimestampsDesc(ca.doc, cb.doc); c != 0 {
			return c
		}
		return cmp.Compare(ca.doc.rec.ID, cb.doc.rec.ID)
	})
	for rank, pos := range triOrder {
		candidates[pos].rankB = rank + 1
	}

	for i := range candidates {
		c := &candidates[i]
		rrf := 0.0
		if c.rankA > 0 {
			rrf += 1.0 / float64(rrfK+c.rankA)
		}
		if c.rankB > 0 {
			rrf += 1.0 / float64(rrfK+c.rankB)
		}
		c.rrf = rrf

		// Blended RRF + BM25F ensures exact/rare BM25F hits strongly outrank
		// fuzzy-only hits while typo-only matches still surface with Score > 0.
		var base float64
		if c.bm25Raw > 0 {
			base = c.bm25Raw * (1.0 + 30.0*rrf)
		} else {
			base = c.trigramDice * (30.0 * rrf)
		}

		d := c.doc
		actrBoost := 1.0 + math.Min(0.15, d.freqTerm+recencyLiftTime(now, d.latestTime))
		c.actrBoost = actrBoost
		c.finalScore = roundScore(base * d.confMult * d.fbMult * actrBoost)
	}

	slices.SortStableFunc(candidates, func(a, b scoredCandidate) int {
		if a.finalScore != b.finalScore {
			if a.finalScore > b.finalScore {
				return -1
			}
			return 1
		}
		if c := compareIndexedTimestampsDesc(a.doc, b.doc); c != 0 {
			return c
		}
		return cmp.Compare(a.doc.rec.ID, b.doc.rec.ID)
	})

	outN := len(candidates)
	if limit > 0 && outN > limit {
		outN = limit
	}
	results := make([]SearchResult, outN)
	for i := 0; i < outN; i++ {
		c := &candidates[i]
		d := c.doc
		res := SearchResult{
			Record: cloneRecord(d.rec),
			Score:  c.finalScore,
		}
		if includeDetails {
			res.Details = &ScoreDetails{
				BM25F:          roundScore(c.bm25Core),
				TrigramDice:    roundScore(c.trigramDice),
				RRF:            roundScore(c.rrf),
				ConfidenceMult: roundScore(d.confMult),
				FeedbackMult:   roundScore(d.fbMult),
				RecencyFreq:    roundScore(c.actrBoost),
				PhraseBonus:    roundScore(c.phraseBonus),
				ProjectBonus:   roundScore(c.projBonus),
				DomainBonus:    roundScore(c.domBonus),
			}
		}
		results[i] = res
	}
	return results
}

func projectMatchesQuery(projFolded, qFolded string, qTokens []string) bool {
	if qFolded == projFolded || containsMatch(qFolded, projFolded) {
		return true
	}
	for _, tok := range qTokens {
		if isStopword(tok) {
			continue
		}
		if containsMatch(projFolded, tok) {
			return true
		}
	}
	return false
}

func confidenceMultiplier(conf string) float64 {
	switch strings.ToLower(strings.TrimSpace(conf)) {
	case "high":
		return 1.20
	case "low":
		return 0.85
	default:
		return 1.00
	}
}

func feedbackMultiplier(helpful, stale int) float64 {
	h := minInt(maxInt(helpful, 0), 5)
	st := minInt(maxInt(stale, 0), 4)
	val := 1.0 + 0.08*float64(h) - 0.15*float64(st)
	if val < 0.4 {
		return 0.4
	}
	if val > 1.4 {
		return 1.4
	}
	return val
}

func recencyLiftTime(now, latest time.Time) float64 {
	if latest.IsZero() {
		return 0
	}
	ageHours := now.Sub(latest).Hours()
	if ageHours <= recencyFreshHours {
		return recencyMaxLift
	}
	if ageHours >= recencyDecayHours {
		return 0
	}
	frac := (ageHours - recencyFreshHours) / (recencyDecayHours - recencyFreshHours)
	return recencyMaxLift * (1.0 - frac)
}

func laterTimestamp(a, b string) time.Time {
	ta, errA := parseTimestamp(a)
	tb, errB := parseTimestamp(b)
	switch {
	case errA == nil && errB == nil:
		if tb.After(ta) {
			return tb
		}
		return ta
	case errA == nil:
		return ta
	case errB == nil:
		return tb
	default:
		return time.Time{}
	}
}

func roundScore(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func tokenSet(tokens []string) map[string]struct{} {
	if len(tokens) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(tokens))
	for _, tok := range tokens {
		set[tok] = struct{}{}
	}
	return set
}

func jaccardSimilarity(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	small, large := a, b
	if len(b) < len(a) {
		small, large = b, a
	}
	inter := 0
	for tok := range small {
		if _, ok := large[tok]; ok {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
