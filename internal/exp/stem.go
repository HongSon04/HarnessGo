package exp

import (
	"strings"
	"unicode/utf8"
)

const (
	exactTokenWeight   = 1.0
	stemTokenWeight    = 0.70
	synonymTokenWeight = 0.55
)

type expandedTerm struct {
	token  string
	weight float64
	isStem bool
	isSyn  bool
}

// protectedStemWords lists technical terms, acronyms, and English words ending
// in suffixes (-s, -ss, -is, -os, -us, -e, -ed, -ing) that must not be altered
// by the lightweight technical stemmer.
var protectedStemWords = map[string]struct{}{
	"rss": {}, "css": {}, "pass": {}, "class": {}, "process": {}, "status": {},
	"redis": {}, "macos": {}, "https": {}, "windows": {}, "bytes": {}, "args": {},
	"opts": {}, "tls": {}, "dns": {}, "cors": {}, "grpc": {}, "json": {},
	"yaml": {}, "toml": {}, "wasm": {}, "mutex": {}, "regex": {}, "index": {},
	"unix": {}, "linux": {}, "posix": {}, "stress": {}, "access": {}, "address": {},
	"success": {}, "express": {}, "less": {}, "this": {}, "thus": {}, "plus": {},
	"alias": {}, "basis": {}, "axis": {}, "series": {}, "species": {}, "canvas": {},
	"docs": {}, "ops": {}, "aws": {}, "ios": {}, "k8s": {}, "ssh": {}, "ssl": {},
	"oom": {}, "eof": {}, "eol": {}, "utf8": {}, "crlf": {}, "chmod": {},
	"eacces": {}, "async": {}, "sync": {}, "panic": {}, "postgres": {},
	"postgresql": {}, "ingress": {}, "egress": {}, "bypass": {}, "harness": {},
	"loss": {}, "cross": {}, "focus": {}, "bus": {}, "gas": {}, "bias": {},
}

// stemToken applies conservative English suffix stripping suitable for
// technical identifiers and documentation prose. It skips tokens shorter than
// 4 runes, CJK tokens, tokens containing digits or separators, and protected
// technical words.
func stemToken(tok string) string {
	if tok == "" || hasCJKRune(tok) {
		return ""
	}
	if _, protected := protectedStemWords[tok]; protected {
		return tok
	}
	nRunes := utf8.RuneCountInString(tok)
	if nRunes < 3 {
		return ""
	}
	if nRunes < 4 {
		// Do not strip 3-char words, but return them unchanged so stems like
		// "running" -> "run" match the base token "run".
		return tok
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c < 'a' || c > 'z' {
			// Skip non-ASCII (e.g. Vietnamese folded already; remaining is non-Latin),
			// digits, underscores, and hyphens.
			return tok
		}
	}

	s := tok
	// Step 1: plural stripping.
	switch {
	case strings.HasSuffix(s, "sses") && len(s) > 5:
		s = s[:len(s)-2]
	case strings.HasSuffix(s, "ies") && len(s) > 4:
		s = s[:len(s)-3] + "i"
	case (strings.HasSuffix(s, "ches") || strings.HasSuffix(s, "shes") ||
		strings.HasSuffix(s, "xes") || strings.HasSuffix(s, "zes")) && len(s) > 5:
		s = s[:len(s)-2]
	case strings.HasSuffix(s, "s") && !strings.HasSuffix(s, "ss") &&
		!strings.HasSuffix(s, "us") && !strings.HasSuffix(s, "is") &&
		!strings.HasSuffix(s, "os") && len(s) > 4:
		// Guard words whose singular ends in -e like "caches" -> "cache" -> "cach" below.
		s = s[:len(s)-1]
	}

	// Re-check protected set after plural stripping (e.g. "processes" -> "process").
	if _, protected := protectedStemWords[s]; protected {
		return s
	}

	// Step 2: derivational and inflectional suffixes.
	changed := false
	switch {
	case strings.HasSuffix(s, "izing") && len(s) >= 7:
		s = s[:len(s)-3]
		changed = true
	case strings.HasSuffix(s, "ization") && len(s) >= 9:
		s = s[:len(s)-5]
		changed = true
	case strings.HasSuffix(s, "tion") && len(s) >= 6 && hasASCIIVowel(s[:len(s)-3]):
		// migration -> migrat, validation -> validat, connection -> connect
		s = s[:len(s)-3]
		changed = true
	case strings.HasSuffix(s, "sion") && len(s) >= 6 && hasASCIIVowel(s[:len(s)-3]):
		s = s[:len(s)-3]
		changed = true
	case strings.HasSuffix(s, "ing") && len(s) >= 6 && hasASCIIVowel(s[:len(s)-3]):
		// migrating -> migrat, locking -> lock, caching -> cach, retrying -> retry
		s = s[:len(s)-3]
		s = collapseDoubleConsonant(s)
		changed = true
	case strings.HasSuffix(s, "ied") && len(s) >= 5:
		// retried -> retri, queried -> queri
		s = s[:len(s)-3] + "i"
		changed = true
	case strings.HasSuffix(s, "ed") && len(s) >= 5 && hasASCIIVowel(s[:len(s)-2]):
		// locked -> lock, cached -> cach, migrated -> migrat
		s = s[:len(s)-2]
		s = collapseDoubleConsonant(s)
		changed = true
	case strings.HasSuffix(s, "ment") && len(s) >= 7 && hasASCIIVowel(s[:len(s)-4]):
		s = s[:len(s)-4]
		changed = true
	case strings.HasSuffix(s, "ness") && len(s) >= 7 && hasASCIIVowel(s[:len(s)-4]):
		s = s[:len(s)-4]
		changed = true
	}

	// Step 3: normalize trailing 'y' -> 'i' after consonant (retry -> retri, retrying -> retry -> retri).
	if len(s) >= 4 && s[len(s)-1] == 'y' && !isASCIIVowel(s[len(s)-2]) {
		s = s[:len(s)-1] + "i"
	}

	// Step 4: strip silent trailing 'e' so migrate/cache align with migrat/cach.
	if !changed && len(s) >= 5 && s[len(s)-1] == 'e' &&
		!isASCIIVowel(s[len(s)-2]) && hasASCIIVowel(s[:len(s)-1]) {
		s = s[:len(s)-1]
	}

	if len(s) < 3 {
		return tok
	}
	return s
}

func isASCIIVowel(b byte) bool {
	return b == 'a' || b == 'e' || b == 'i' || b == 'o' || b == 'u'
}

func hasASCIIVowel(s string) bool {
	for i := 0; i < len(s); i++ {
		if isASCIIVowel(s[i]) {
			return true
		}
	}
	return false
}

func collapseDoubleConsonant(s string) string {
	n := len(s)
	if n < 4 {
		return s
	}
	last := s[n-1]
	if last != s[n-2] {
		return s
	}
	switch last {
	case 'b', 'd', 'f', 'g', 'm', 'n', 'p', 'r', 't':
		return s[:n-1]
	default:
		return s
	}
}

// synonymClusters contains curated bidirectional engineering synonym groups.
// Generic stopwords and overly broad words are intentionally omitted to keep
// false positive rates low.
var synonymClusters = [][]string{
	{"oom", "rss", "memory", "heap"},
	{"deadlock", "hang", "stall", "freeze"},
	{"crlf", "eol", "newline", "lf"},
	{"bom", "utf8", "encoding"},
	{"perm", "permission", "chmod", "eacces", "denied"},
	{"race", "concurrent", "concurrency", "mutex"},
	{"timeout", "deadline"},
	{"retry", "backoff", "429", "ratelimit", "throttle"},
	{"symlink", "traversal", "escape", "realpath"},
	{"tls", "ssl", "cert", "certificate", "https"},
	{"cors", "origin", "preflight"},
	{"env", "dotenv", "environment"},
	{"leak", "goroutine", "handle"},
	{"cache", "stale", "invalidate"},
	{"crash", "panic", "segfault"},
	{"auth", "token", "bearer", "jwt", "oauth"},
	{"path", "filepath", "separator", "backslash"},
	{"json", "ndjson", "marshal", "unmarshal"},
	{"windows", "win32", "ntfs", "powershell"},
	{"macos", "darwin", "apfs"},
	{"diacritic", "vietnamese", "unicode", "accent"},
	{"duplicate", "dedup", "upsert", "merge"},
	{"latency", "p99", "p95", "jitter"},
	{"fd", "descriptor", "ulimit", "emfile"},
	{"postgres", "postgresql", "psql"},
	{"k8s", "kubernetes", "pod"},
}

var synonymMap = func() map[string][]string {
	m := make(map[string][]string, 128)
	for _, group := range synonymClusters {
		for _, word := range group {
			existing := m[word]
			for _, peer := range group {
				if peer == word {
					continue
				}
				found := false
				for _, prev := range existing {
					if prev == peer {
						found = true
						break
					}
				}
				if !found {
					existing = append(existing, peer)
				}
			}
			m[word] = existing
		}
	}
	return m
}()

// expandQuerySynonyms returns deduplicated synonym expansions for tokens.
// Exact tokens are excluded from the returned slice (callers add exact and stem
// terms with their higher weights).
func expandQuerySynonyms(tokens []string) []expandedTerm {
	if len(tokens) == 0 {
		return nil
	}
	var seen map[string]struct{}
	var out []expandedTerm
	for _, tok := range tokens {
		peers := synonymMap[tok]
		if len(peers) == 0 {
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{}, len(tokens)+8)
			for _, t := range tokens {
				seen[t] = struct{}{}
			}
		}
		for _, peer := range peers {
			if _, ok := seen[peer]; ok {
				continue
			}
			seen[peer] = struct{}{}
			out = append(out, expandedTerm{
				token:  peer,
				weight: synonymTokenWeight,
				isSyn:  true,
			})
		}
	}
	return out
}

// synonymPeers returns the bidirectional synonyms for tok without allocating.
func synonymPeers(tok string) []string {
	return synonymMap[tok]
}
