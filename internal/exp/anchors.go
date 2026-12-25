package exp

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxDriftFileBytes = 1 << 20 // 1 MiB

	fileMatchExactScore  = 10.0
	fileMatchBaseScore   = 6.0
	symbolMatchScore     = 5.0
	symbolLeafMatchScore = 4.0
	fileMatchDirScore    = 2.5

	legacyExactFileScore  = 7.5
	legacyBaseFileScore   = 4.0
	legacySymbolScore     = 3.0
)

var (
	anchorURLMaskRe        = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s)\]"'>` + "`" + `]+`)
	anchorEmailMaskRe      = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
	anchorWinAbsMaskRe     = regexp.MustCompile(`(?i)(?:^|[\s(\["'` + "`" + `=:,;])[A-Za-z]:[\\/][^\s)\]"'>` + "`" + `]+`)
	anchorUNCMaskRe        = regexp.MustCompile(`\\\\[^\s)\]"'>` + "`" + `]+`)
	anchorUnixAbsMaskRe    = regexp.MustCompile(`(?:^|[\s(\["'` + "`" + `=:,;])/[A-Za-z0-9._~+-]+(?:/[A-Za-z0-9._~+-]+)*`)
	anchorTildeMaskRe      = regexp.MustCompile(`(?:^|[\s(\["'` + "`" + `=:,;])~[\\/][^\s)\]"'>` + "`" + `]+`)
	anchorParentTravMaskRe = regexp.MustCompile(`[^\s(\["'` + "`" + `=:,;]*\.\.[\\/][^\s)\]"'>` + "`" + `]+`)
	trailingLineColRe      = regexp.MustCompile(`:\d+(?::\d+)?$`)

	backtickSpanRe = regexp.MustCompile("`([^`\\r\\n]{2,120})`")
	backtickSymRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(?:(?:\.|::)[A-Za-z_][A-Za-z0-9_]*)*$`)
	scopedSymRe    = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*(?:::[A-Za-z_][A-Za-z0-9_]*)+\b`)
	qualifiedSymRe = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]+){1,2}\b`)
	callSymRe      = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]{2,})\(\)`)
	camelSymRe     = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]*[a-z][A-Z][A-Za-z0-9]*\b`)
	snakeSymRe     = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]*(?:_[A-Za-z0-9]+)+\b`)
	digitsOnlyRe   = regexp.MustCompile(`^[0-9]+$`)

	knownSourceExts = map[string]struct{}{
		".go": {}, ".rs": {}, ".ts": {}, ".tsx": {}, ".js": {}, ".jsx": {},
		".py": {}, ".md": {}, ".json": {}, ".yaml": {}, ".yml": {}, ".toml": {},
		".sh": {}, ".ps1": {}, ".sql": {}, ".css": {}, ".html": {},
		".c": {}, ".h": {}, ".cpp": {}, ".java": {},
	}

	bareFrameworkNames = map[string]struct{}{
		"node.js": {}, "next.js": {}, "vue.js": {}, "react.js": {}, "express.js": {},
		"three.js": {}, "d3.js": {}, "chart.js": {}, "nuxt.js": {}, "svelte.js": {},
		"electron.js": {}, "bun.js": {}, "deno.js": {}, "astro.js": {},
	}

	nonSymbolDotSuffixes = map[string]struct{}{
		// File extensions
		"go": {}, "rs": {}, "ts": {}, "tsx": {}, "js": {}, "jsx": {},
		"py": {}, "md": {}, "json": {}, "yaml": {}, "yml": {}, "toml": {},
		"sh": {}, "ps1": {}, "sql": {}, "css": {}, "html": {},
		"c": {}, "h": {}, "cpp": {}, "hpp": {}, "java": {},
		"txt": {}, "log": {}, "lock": {}, "mod": {}, "sum": {}, "env": {},
		"pem": {}, "crt": {}, "key": {}, "csv": {}, "xml": {}, "ini": {},
		"cfg": {}, "conf": {}, "exe": {}, "dll": {}, "so": {}, "dmg": {},
		"service": {}, "tmp": {}, "bak": {}, "zip": {}, "tar": {}, "gz": {},
		// Common TLDs / host suffixes
		"com": {}, "org": {}, "net": {}, "io": {}, "dev": {}, "app": {},
		"ai": {}, "gov": {}, "edu": {}, "local": {}, "example": {}, "internal": {},
	}

	ignoredSymbolWords = map[string]struct{}{
		"func": {}, "function": {}, "return": {}, "const": {}, "var": {}, "let": {},
		"class": {}, "struct": {}, "type": {}, "interface": {}, "enum": {}, "trait": {},
		"impl": {}, "import": {}, "export": {}, "default": {}, "true": {}, "false": {},
		"null": {}, "nil": {}, "none": {}, "undefined": {}, "error": {}, "string": {},
		"int": {}, "bool": {}, "boolean": {}, "float": {}, "byte": {}, "bytes": {},
		"void": {}, "public": {}, "private": {}, "protected": {}, "static": {},
		"async": {}, "await": {}, "defer": {}, "package": {}, "module": {},
		"active": {}, "superseded": {}, "archived": {}, "high": {}, "medium": {}, "low": {},
		"todo": {}, "fixme": {}, "note": {}, "redacted": {},
	}

	ignoredBrandCamel = map[string]struct{}{
		"github": {}, "gitlab": {}, "powershell": {}, "postgresql": {}, "javascript": {},
		"typescript": {}, "openssl": {}, "macos": {}, "sqlite": {}, "mysql": {},
		"graphql": {}, "mongodb": {}, "cloudflare": {}, "devops": {}, "fastapi": {},
		"pytorch": {}, "numpy": {}, "websocket": {}, "websockets": {}, "oauth": {},
		"openai": {}, "anthropic": {}, "deepseek": {}, "chatgpt": {}, "linkedin": {},
		"youtube": {}, "whatsapp": {}, "iphone": {}, "ipad": {}, "onedrive": {},
		"sharepoint": {}, "workbuddy": {}, "harnessgo": {}, "antigravity": {},
	}
)

// FileRecallOptions configures Store.RecallForFiles.
type FileRecallOptions struct {
	Files             []string `json:"files,omitempty"`
	Symbols           []string `json:"symbols,omitempty"`
	Domain            string   `json:"domain,omitempty"`
	Project           string   `json:"project,omitempty"`
	Limit             int      `json:"limit,omitempty"`
	BudgetChars       int      `json:"budget_chars,omitempty"`
	IncludeSuperseded bool     `json:"include_superseded,omitempty"`
	SpreadHops        int      `json:"spread_hops,omitempty"`
}

// DriftOptions configures Store.DetectDrift filtering.
type DriftOptions struct {
	Domain  string `json:"domain,omitempty"`
	Project string `json:"project,omitempty"`
}

// DriftItem reports a single stale code anchor detected against a repository.
// Kind is either "missing_file" or "missing_symbol".
type DriftItem struct {
	Ref    string `json:"ref"`
	Domain string `json:"domain"`
	ID     string `json:"id"`
	Cue    string `json:"cue"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Detail string `json:"detail"`
}

// DriftReport summarizes anchor drift detected across active experience records.
type DriftReport struct {
	RepoRoot        string      `json:"repo_root"`
	ScannedRecords  int         `json:"scanned_records"`
	AnchoredRecords int         `json:"anchored_records"`
	DriftedCount    int         `json:"drifted_count"`
	Items           []DriftItem `json:"items,omitempty"`
}

// ExtractCodeAnchors heuristically extracts safe, relative source file paths
// and code symbols from experience record text fields. URLs, absolute OS paths,
// traversal segments, common English stopwords/brands, and secret literals are
// ignored. Output slices are deterministic, deduplicated, and capped at
// maxFilesCount / maxSymbolsCount.
func ExtractCodeAnchors(cue, lesson, edits, evidence string) (files []string, symbols []string) {
	fileSources := []string{edits, cue, lesson, evidence}
	fileSeen := make(map[string]struct{})
	matchedRawFiles := make([]string, 0)

	for _, src := range fileSources {
		if strings.TrimSpace(src) == "" {
			continue
		}
		masked := maskUnsafeAnchorSpans(src)
		for _, tok := range splitAnchorTokens(masked) {
			rawCand, normFile, ok := parseRelativeFileToken(tok)
			if !ok {
				continue
			}
			matchedRawFiles = append(matchedRawFiles, rawCand)
			if _, exists := fileSeen[normFile]; exists {
				continue
			}
			if len(files) >= maxFilesCount {
				continue
			}
			fileSeen[normFile] = struct{}{}
			files = append(files, normFile)
		}
	}

	symSources := []string{cue, lesson, edits, evidence}
	symSeen := make(map[string]struct{})
	addSym := func(cand string) {
		if len(symbols) >= maxSymbolsCount {
			return
		}
		norm, err := normalizeSymbolAnchor(cand)
		if err != nil || norm == "" {
			return
		}
		if isIgnoredSymbol(norm) {
			return
		}
		if _, exists := symSeen[norm]; exists {
			return
		}
		symSeen[norm] = struct{}{}
		symbols = append(symbols, norm)
	}

	for _, src := range symSources {
		if strings.TrimSpace(src) == "" {
			continue
		}
		masked := maskUnsafeAnchorSpans(src)
		// Strip matched file paths so filenames like mcp_http.go or store.go
		// are not falsely emitted as snake_case or pkg.Func symbols.
		symText := stripMatchedFileTokens(masked, matchedRawFiles)

		// 1. Backticked code spans.
		for _, m := range backtickSpanRe.FindAllStringSubmatch(symText, -1) {
			if len(m) < 2 {
				continue
			}
			raw := strings.TrimSpace(m[1])
			hadCall := strings.HasSuffix(raw, "()")
			raw = strings.TrimSuffix(raw, "()")
			raw = strings.TrimSpace(raw)
			if !isValidBacktickSymbol(raw, hadCall) {
				continue
			}
			addSym(raw)
		}

		// 2. Scoped Type::method / mod::Type.
		for _, m := range scopedSymRe.FindAllString(symText, -1) {
			addSym(m)
		}

		// 3. Qualified pkg.Func / obj.Method.
		for _, m := range qualifiedSymRe.FindAllString(symText, -1) {
			if isValidQualifiedSymbol(m) {
				addSym(m)
			}
		}

		// 4. Explicit function calls ident().
		for _, m := range callSymRe.FindAllStringSubmatch(symText, -1) {
			if len(m) >= 2 {
				addSym(m[1])
			}
		}

		// 5. camelCase / multi-hump PascalCase identifiers.
		for _, m := range camelSymRe.FindAllString(symText, -1) {
			if _, isBrand := ignoredBrandCamel[strings.ToLower(m)]; isBrand {
				continue
			}
			addSym(m)
		}

		// 6. snake_case / SCREAMING_SNAKE_CASE identifiers.
		for _, m := range snakeSymRe.FindAllString(symText, -1) {
			if isValidSnakeSymbol(m) {
				addSym(m)
			}
		}
	}

	return files, symbols
}

func maskUnsafeAnchorSpans(s string) string {
	out := s
	out = anchorURLMaskRe.ReplaceAllString(out, " ")
	out = anchorEmailMaskRe.ReplaceAllString(out, " ")
	out = anchorWinAbsMaskRe.ReplaceAllString(out, " ")
	out = anchorUNCMaskRe.ReplaceAllString(out, " ")
	out = anchorUnixAbsMaskRe.ReplaceAllString(out, " ")
	out = anchorTildeMaskRe.ReplaceAllString(out, " ")
	out = anchorParentTravMaskRe.ReplaceAllString(out, " ")
	for _, re := range secretPatterns {
		out = re.ReplaceAllString(out, " ")
	}
	return out
}

func splitAnchorTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		if unicode.IsSpace(r) {
			return true
		}
		switch r {
		case '`', '"', '\'', '(', ')', '[', ']', '{', '}', '<', '>', ',', ';', '=':
			return true
		default:
			return false
		}
	})
}

func parseRelativeFileToken(tok string) (rawCand string, norm string, ok bool) {
	cleaned := strings.TrimRight(tok, ".!?:")
	cleaned = trailingLineColRe.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimRight(cleaned, ".!?:")
	if cleaned == "" {
		return "", "", false
	}

	slash := strings.ReplaceAll(cleaned, `\`, "/")
	base := path.Base(slash)
	ext := strings.ToLower(path.Ext(base))
	if _, known := knownSourceExts[ext]; !known {
		return "", "", false
	}

	stem := strings.TrimSuffix(base, path.Ext(base))
	if stem == "" || !containsASCIIAlnum(stem) {
		return "", "", false
	}

	normPath, err := normalizeFileAnchor(cleaned)
	if err != nil || normPath == "" {
		return "", "", false
	}

	// Skip bare framework names like Node.js / Next.js when not part of a path.
	if !strings.Contains(normPath, "/") {
		if _, fw := bareFrameworkNames[strings.ToLower(normPath)]; fw {
			return "", "", false
		}
	}

	return cleaned, normPath, true
}

func containsASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}

func stripMatchedFileTokens(text string, rawFiles []string) string {
	if len(rawFiles) == 0 {
		return text
	}
	// Replace longest matches first so full paths are removed before basenames.
	uniq := make([]string, 0, len(rawFiles))
	seen := make(map[string]struct{}, len(rawFiles))
	for _, rf := range rawFiles {
		if rf == "" {
			continue
		}
		if _, ok := seen[rf]; ok {
			continue
		}
		seen[rf] = struct{}{}
		uniq = append(uniq, rf)
	}
	slices.SortFunc(uniq, func(a, b string) int {
		if len(a) != len(b) {
			if len(a) > len(b) {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	out := text
	for _, rf := range uniq {
		out = replacePathTokenExact(out, rf)
	}
	return out
}

func replacePathTokenExact(text, needle string) string {
	if text == "" || needle == "" {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	offset := 0
	for {
		idx := strings.Index(text[offset:], needle)
		if idx < 0 {
			b.WriteString(text[offset:])
			break
		}
		start := offset + idx
		end := start + len(needle)
		beforeOK := start == 0
		if !beforeOK {
			r, _ := utf8.DecodeLastRuneInString(text[:start])
			beforeOK = !isPathTokenChar(r)
		}
		afterOK := end >= len(text)
		if !afterOK {
			r, _ := utf8.DecodeRuneInString(text[end:])
			afterOK = !isPathTokenChar(r) || (r == '.' && (end+1 >= len(text) || !isPathTokenChar(rune(text[end+1]))))
		}
		if beforeOK && afterOK {
			b.WriteString(text[offset:start])
			b.WriteByte(' ')
			offset = end
		} else {
			b.WriteString(text[offset : start+1])
			offset = start + 1
		}
	}
	return b.String()
}

func isValidBacktickSymbol(s string, hadCall bool) bool {
	if len(s) < 2 || !backtickSymRe.MatchString(s) {
		return false
	}
	if strings.Contains(s, ".") {
		return isValidQualifiedSymbol(s)
	}
	if strings.Contains(s, "::") {
		return true
	}
	if strings.Contains(s, "_") {
		return isValidSnakeSymbol(s)
	}
	if hadCall {
		return len(s) >= 2 && !isIgnoredSymbol(s)
	}
	// Accept camelCase / PascalCase (including capitalized type names like Store).
	hasUpper := false
	hasLower := false
	for _, r := range s {
		if unicode.IsUpper(r) {
			hasUpper = true
		} else if unicode.IsLower(r) {
			hasLower = true
		}
	}
	if hasUpper && hasLower {
		if _, isBrand := ignoredBrandCamel[strings.ToLower(s)]; isBrand {
			return false
		}
		return len(s) >= 3
	}
	// Reject plain all-lowercase words in backticks (e.g. `active`, `true`, `go`).
	return false
}

func isAllUpperASCII(s string) bool {
	if s == "" {
		return false
	}
	hasAlpha := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			return false
		}
		if c >= 'A' && c <= 'Z' {
			hasAlpha = true
		}
	}
	return hasAlpha
}

func isValidQualifiedSymbol(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	last := parts[len(parts)-1]
	lastLower := strings.ToLower(last)
	isCamelCap := len(last) >= 2 && last[0] >= 'A' && last[0] <= 'Z' && !isAllUpperASCII(last)
	if !isCamelCap {
		if _, nonSym := nonSymbolDotSuffixes[lastLower]; nonSym {
			return false
		}
	}
	hasLongSeg := false
	for _, p := range parts {
		if p == "" {
			return false
		}
		if p[0] >= '0' && p[0] <= '9' {
			return false
		}
		if len(p) >= 2 {
			hasLongSeg = true
		}
	}
	if !hasLongSeg {
		return false
	}
	// Avoid sentence fragments accidentally joined by a dot (all lowercase common stopwords).
	allStop := true
	for _, p := range parts {
		if !isStopword(strings.ToLower(p)) {
			allStop = false
			break
		}
	}
	return !allStop
}

func isValidSnakeSymbol(s string) bool {
	if len(s) < 4 {
		return false
	}
	if strings.Contains(strings.ToUpper(s), "REDACTED") {
		return false
	}
	parts := strings.Split(s, "_")
	nonDigitParts := 0
	for _, p := range parts {
		if p == "" {
			continue
		}
		if !digitsOnlyRe.MatchString(p) {
			nonDigitParts++
		}
	}
	return nonDigitParts >= 2
}

func isIgnoredSymbol(sym string) bool {
	low := strings.ToLower(strings.TrimSpace(sym))
	if low == "" || len(low) < 2 {
		return true
	}
	if strings.Contains(low, "redacted") {
		return true
	}
	if isStopword(low) {
		return true
	}
	if _, ignored := ignoredSymbolWords[low]; ignored {
		return true
	}
	return false
}

// RecallForFiles retrieves active (or superseded when IncludeSuperseded is set)
// experience records anchored to opts.Files and/or opts.Symbols, with a light
// legacy fallback against Edits/Cue for un-upgraded records, optional 1-hop
// linked guardrails via spreading activation, and optional BudgetChars packing.
func (s *Store) RecallForFiles(opts FileRecallOptions) ([]SearchResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	} else if limit > maxSearchLimit {
		limit = maxSearchLimit
	}

	targetFiles := filterSafeFiles(opts.Files)
	targetSymbols := filterSafeSymbols(opts.Symbols)
	if len(targetFiles) == 0 && len(targetSymbols) == 0 {
		return []SearchResult{}, nil
	}

	type parsedTargetFile struct {
		lower string
		base  string
		dir   string
	}
	tFiles := make([]parsedTargetFile, len(targetFiles))
	for i, f := range targetFiles {
		fl := strings.ToLower(f)
		tFiles[i] = parsedTargetFile{
			lower: fl,
			base:  path.Base(fl),
			dir:   path.Dir(fl),
		}
	}

	type parsedTargetSym struct {
		lower  string
		folded string
		leaf   string
	}
	tSyms := make([]parsedTargetSym, len(targetSymbols))
	for i, sym := range targetSymbols {
		sl := strings.ToLower(sym)
		tSyms[i] = parsedTargetSym{
			lower:  sl,
			folded: foldDiacritics(sym),
			leaf:   strings.ToLower(symbolLeaf(sym)),
		}
	}

	filterProject := strings.TrimSpace(opts.Project)
	trimmedDomain := strings.TrimSpace(opts.Domain)

	var idx *corpusIndex
	s.mu.RLock()
	if trimmedDomain != "" {
		dirName, dirPath, err := s.resolveDomainDir(trimmedDomain)
		if err != nil {
			s.mu.RUnlock()
			return nil, err
		}
		entry, err := s.loadDomainCachedEntry(dirName, filepath.Join(dirPath, recordsFileName))
		if err != nil {
			s.mu.RUnlock()
			return nil, err
		}
		if entry == nil || len(entry.docs) == 0 {
			s.mu.RUnlock()
			return []SearchResult{}, nil
		}
		idx = buildSingleDomainIndex(entry)
	} else {
		var err error
		_, idx, err = s.readAllDomainEntriesAndIndexLocked()
		if err != nil {
			s.mu.RUnlock()
			return nil, err
		}
		if idx == nil || len(idx.docs) == 0 {
			s.mu.RUnlock()
			return []SearchResult{}, nil
		}
	}
	s.mu.RUnlock()

	allowed := func(_ int, d *indexedRecord) bool {
		if filterProject != "" && !strings.EqualFold(d.projectTrim, filterProject) {
			return false
		}
		if opts.IncludeSuperseded {
			return !d.isArchived
		}
		return d.isActive
	}

	now := time.Now().UTC()
	candidates := make([]scoredCandidate, 0)

	for docIdx, d := range idx.docs {
		if !allowed(docIdx, d) {
			continue
		}

		recFiles := d.rec.Files
		recSyms := d.rec.Symbols
		var normRecFiles []parsedTargetFile
		if len(recFiles) > 0 {
			normRecFiles = make([]parsedTargetFile, 0, len(recFiles))
			for _, rf := range recFiles {
				nf, err := normalizeFileAnchor(rf)
				if err != nil || nf == "" {
					continue
				}
				nfl := strings.ToLower(nf)
				normRecFiles = append(normRecFiles, parsedTargetFile{
					lower: nfl,
					base:  path.Base(nfl),
					dir:   path.Dir(nfl),
				})
			}
		}

		var legacyText string
		legacyLoaded := false
		getLegacyText := func() string {
			if !legacyLoaded {
				legacyLoaded = true
				legacyText = strings.ReplaceAll(strings.ToLower(d.rec.Edits+" "+d.rec.Cue), `\`, "/")
			}
			return legacyText
		}

		baseScore := 0.0

		for _, tf := range tFiles {
			bestFile := 0.0
			for _, rf := range normRecFiles {
				switch {
				case rf.lower == tf.lower:
					if fileMatchExactScore > bestFile {
						bestFile = fileMatchExactScore
					}
				case strings.HasSuffix(rf.lower, "/"+tf.lower) || strings.HasSuffix(tf.lower, "/"+rf.lower) || rf.base == tf.base:
					if fileMatchBaseScore > bestFile {
						bestFile = fileMatchBaseScore
					}
				case tf.dir != "." && tf.dir != "" && rf.dir != "." && rf.dir != "" && rf.dir == tf.dir:
					if fileMatchDirScore > bestFile {
						bestFile = fileMatchDirScore
					}
				}
			}
			// Light fallback for un-upgraded legacy records mentioning explicit filenames in Edits/Cue.
			if bestFile == 0 {
				lt := getLegacyText()
				if lt != "" {
					if containsPathToken(lt, tf.lower) {
						bestFile = legacyExactFileScore
					} else if strings.Contains(tf.base, ".") && containsPathToken(lt, tf.base) {
						bestFile = legacyBaseFileScore
					}
				}
			}
			baseScore += bestFile
		}

		for _, ts := range tSyms {
			bestSym := 0.0
			for _, rs := range recSyms {
				rsl := strings.ToLower(strings.TrimSpace(rs))
				if rsl == "" {
					continue
				}
				if rsl == ts.lower {
					bestSym = symbolMatchScore
					break
				}
				rsLeaf := strings.ToLower(symbolLeaf(rs))
				if ts.leaf != "" && rsLeaf != "" && len(ts.leaf) >= 2 && (rsLeaf == ts.lower || ts.leaf == rsl || rsLeaf == ts.leaf) {
					if symbolLeafMatchScore > bestSym {
						bestSym = symbolLeafMatchScore
					}
				}
			}
			if bestSym == 0 && len(recSyms) == 0 && len(ts.folded) >= 3 {
				if containsMatch(d.cueF, ts.folded) || containsMatch(d.editsF, ts.folded) {
					bestSym = legacySymbolScore
				}
			}
			baseScore += bestSym
		}

		if baseScore <= 0 {
			continue
		}

		actrBoost := 1.0 + math.Min(0.15, d.freqTerm+recencyLiftTime(now, d.latestTime))
		score := baseScore * d.confMult * d.fbMult * actrBoost
		if opts.IncludeSuperseded && d.isSuperseded {
			score *= supersededScoreFactor
		}
		candidates = append(candidates, scoredCandidate{
			doc:        d,
			docIdx:     docIdx,
			finalScore: roundScore(score),
			actrBoost:  actrBoost,
		})
	}

	if len(candidates) == 0 {
		return []SearchResult{}, nil
	}

	if opts.SpreadHops >= 0 && idx.hasLinks {
		docToCand := make(map[int]int, len(candidates))
		for pos, c := range candidates {
			docToCand[c.docIdx] = pos
		}
		candidates = applySpreadingActivation(candidates, idx, docToCand, allowed, opts.SpreadHops)
	}

	slices.SortStableFunc(candidates, func(a, b scoredCandidate) int {
		if a.finalScore != b.finalScore {
			if a.finalScore > b.finalScore {
				return -1
			}
			return 1
		}
		return compareDocsByID(a.doc, b.doc)
	})

	outN := minInt(limit, len(candidates))
	results := make([]SearchResult, outN)
	for i := 0; i < outN; i++ {
		results[i] = SearchResult{
			Record: cloneRecord(candidates[i].doc.rec),
			Score:  candidates[i].finalScore,
		}
	}
	if opts.BudgetChars > 0 {
		results = packResultsToBudget(results, opts.BudgetChars, false)
	}
	return results, nil
}

func isPathTokenChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == '/'
}

func containsPathToken(text, needle string) bool {
	if text == "" || needle == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(text[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		beforeOK := start == 0
		if !beforeOK {
			r, _ := utf8.DecodeLastRuneInString(text[:start])
			beforeOK = !isPathTokenChar(r)
		}
		afterOK := end >= len(text)
		if !afterOK {
			r, _ := utf8.DecodeRuneInString(text[end:])
			// Allow trailing punctuation like "." at sentence end, or ":42".
			afterOK = !isPathTokenChar(r) || (r == '.' && (end+1 >= len(text) || !isPathTokenChar(rune(text[end+1]))))
		}
		if beforeOK && afterOK {
			return true
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		offset = start + size
	}
}

func symbolLeaf(sym string) string {
	s := strings.TrimSpace(sym)
	if idx := strings.LastIndex(s, "::"); idx >= 0 {
		return s[idx+2:]
	}
	if idx := strings.LastIndex(s, "."); idx >= 0 {
		return s[idx+1:]
	}
	return s
}

func isASCIIIdentRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
}

func containsIdentToken(content, token string) bool {
	if content == "" || token == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(content[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		beforeOK := start == 0
		if !beforeOK {
			r, _ := utf8.DecodeLastRuneInString(content[:start])
			beforeOK = !isASCIIIdentRune(r)
		}
		afterOK := end >= len(content)
		if !afterOK {
			r, _ := utf8.DecodeRuneInString(content[end:])
			afterOK = !isASCIIIdentRune(r)
		}
		if beforeOK && afterOK {
			return true
		}
		_, size := utf8.DecodeRuneInString(content[start:])
		offset = start + size
	}
}

func symbolPresentInSource(content, sym string) bool {
	s := strings.TrimSpace(sym)
	if s == "" || content == "" {
		return false
	}
	if containsIdentToken(content, s) {
		return true
	}
	// Support qualified symbols like Store.AddWithOptions or OnceLock::get_or_init
	// whose definition appears as separate receiver/type + leaf identifier.
	if strings.Contains(s, ".") || strings.Contains(s, "::") {
		leaf := symbolLeaf(s)
		if len(leaf) >= 2 && containsIdentToken(content, leaf) {
			return true
		}
	}
	return false
}

// DetectDrift checks active experience records' Files and Symbols against
// repoRoot, reporting missing files and missing symbols without ever accessing
// paths outside repoRoot (symlink-safe containment).
func (s *Store) DetectDrift(repoRoot string, opts DriftOptions) (DriftReport, error) {
	trimmedRoot := strings.TrimSpace(repoRoot)
	if trimmedRoot == "" {
		return DriftReport{}, errors.New("repo root is required")
	}
	absRoot, err := filepath.Abs(trimmedRoot)
	if err != nil {
		return DriftReport{}, fmt.Errorf("resolve repo root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return DriftReport{}, fmt.Errorf("resolve repo root symlinks: %w", err)
	}
	rootInfo, err := os.Stat(realRoot)
	if err != nil {
		return DriftReport{}, fmt.Errorf("stat repo root: %w", err)
	}
	if !rootInfo.IsDir() {
		return DriftReport{}, fmt.Errorf("repo root %q is not a directory", repoRoot)
	}

	filterDomain := strings.TrimSpace(opts.Domain)
	filterProject := strings.TrimSpace(opts.Project)

	var records []ExperienceRecord
	s.mu.RLock()
	if filterDomain != "" {
		dirName, dirPath, rErr := s.resolveDomainDir(filterDomain)
		if rErr != nil {
			s.mu.RUnlock()
			return DriftReport{}, rErr
		}
		recs, lErr := s.loadDomainCached(dirName, filepath.Join(dirPath, recordsFileName))
		if lErr != nil {
			s.mu.RUnlock()
			return DriftReport{}, lErr
		}
		records = recs
	} else {
		buckets, lErr := s.readAllDomainRecordsCachedLocked()
		if lErr != nil {
			s.mu.RUnlock()
			return DriftReport{}, lErr
		}
		for _, b := range buckets {
			records = append(records, b.records...)
		}
	}
	s.mu.RUnlock()

	active := make([]ExperienceRecord, 0, len(records))
	for _, rec := range records {
		if !isRecordActive(rec) {
			continue
		}
		if filterProject != "" && !strings.EqualFold(strings.TrimSpace(rec.Project), filterProject) {
			continue
		}
		active = append(active, rec)
	}
	slices.SortFunc(active, func(a, b ExperienceRecord) int {
		if c := strings.Compare(strings.ToLower(a.Domain), strings.ToLower(b.Domain)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	report := DriftReport{
		RepoRoot:       realRoot,
		ScannedRecords: len(active),
	}

	for _, rec := range active {
		if len(rec.Files) == 0 && len(rec.Symbols) == 0 {
			continue
		}
		report.AnchoredRecords++
		if len(rec.Files) == 0 {
			continue
		}

		ref := strings.TrimSpace(rec.Domain) + "/" + strings.TrimSpace(rec.ID)
		var existingContents []string
		var existingFiles []string
		skippedOversized := false

		for _, rawFile := range rec.Files {
			normFile, fErr := normalizeFileAnchor(rawFile)
			if fErr != nil || normFile == "" {
				continue
			}
			candidate := filepath.Join(realRoot, filepath.FromSlash(normFile))
			if !isStrictSubpath(realRoot, candidate) {
				continue
			}

			info, statErr := os.Lstat(candidate)
			if statErr != nil {
				if os.IsNotExist(statErr) {
					// Confirm parent path does not resolve outside repoRoot via symlink.
					if resolvedMissing, rErr := evalExistingSymlinks(candidate); rErr != nil || !isStrictSubpath(realRoot, resolvedMissing) {
						continue
					}
					report.Items = append(report.Items, DriftItem{
						Ref:    ref,
						Domain: rec.Domain,
						ID:     rec.ID,
						Cue:    rec.Cue,
						Kind:   "missing_file",
						Target: normFile,
						Detail: fmt.Sprintf("anchored file %q not found under repo root", normFile),
					})
				}
				continue
			}

			// Symlink-safe containment: resolve candidate and confirm it stays strictly inside repoRoot.
			realTarget, rErr := filepath.EvalSymlinks(candidate)
			if rErr != nil {
				continue
			}
			if !isStrictSubpath(realRoot, realTarget) {
				continue
			}

			targetInfo := info
			if info.Mode()&os.ModeSymlink != 0 {
				tInfo, tErr := os.Lstat(realTarget)
				if tErr != nil {
					continue
				}
				targetInfo = tInfo
			}
			if !targetInfo.Mode().IsRegular() {
				continue
			}

			existingFiles = append(existingFiles, normFile)
			if targetInfo.Size() > maxDriftFileBytes {
				skippedOversized = true
				continue
			}
			data, readErr := readFileLimitedRegular(realTarget, maxDriftFileBytes)
			if readErr != nil {
				continue
			}
			existingContents = append(existingContents, string(data))
		}

		if len(rec.Symbols) > 0 && len(existingContents) > 0 && !skippedOversized {
			foundAny := false
			for _, sym := range rec.Symbols {
				for _, content := range existingContents {
					if symbolPresentInSource(content, sym) {
						foundAny = true
						break
					}
				}
				if foundAny {
					break
				}
			}
			if !foundAny {
				symSummary := strings.Join(rec.Symbols, ", ")
				report.Items = append(report.Items, DriftItem{
					Ref:    ref,
					Domain: rec.Domain,
					ID:     rec.ID,
					Cue:    rec.Cue,
					Kind:   "missing_symbol",
					Target: symSummary,
					Detail: fmt.Sprintf("none of anchored symbols [%s] found in %s", symSummary, strings.Join(existingFiles, ", ")),
				})
			}
		}
	}

	report.DriftedCount = len(report.Items)
	return report, nil
}
