package exp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultGitMaxDiffBytes = 128 * 1024
	hardGitMaxDiffBytes    = 512 * 1024
	gitShowTimeout         = 10 * time.Second
	gitMaxStderrBytes      = 8 * 1024
)

var (
	validGitRevRe = regexp.MustCompile(`^[A-Za-z0-9._/^~:@+-]+$`)

	privateKeyBlockRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	urlUserInfoRe     = regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)
	bearerTokenRe     = regexp.MustCompile(`(?i)\b(Bearer\s+)([A-Za-z0-9._~+/=-]{8,})`)
	basicTokenRe      = regexp.MustCompile(`(?i)\b(Basic\s+)([A-Za-z0-9+/=]{8,})`)
	jsonSecretRe      = regexp.MustCompile(`(?i)("(?:[a-z0-9]+[_-])*(?:api[_-]?key|apikey|secret|client[_-]?secret|auth[_-]?token|access[_-]?token|refresh[_-]?token|private[_-]?key|password|passwd|pwd|token)"\s*:\s*")([^"\r\n]{4,})(")`)
	kvSecretRe        = regexp.MustCompile(`(?i)\b((?:[a-z0-9]+[_-])*(?:api[_-]?key|apikey|secret|client[_-]?secret|auth[_-]?token|access[_-]?token|refresh[_-]?token|private[_-]?key|password|passwd|pwd|token)\s*[:=]\s*["']?)([^\s"',;\r\n]{4,})`)

	conventionalPrefixRe = regexp.MustCompile(`^([a-zA-Z]+)(?:\([^)]*\))?!?:\s*(.+)$`)
	diffHeaderRe         = regexp.MustCompile(`^diff --git a/(.+?) b/(.+)$`)
	statFileLineRe       = regexp.MustCompile(`^\s+([^|]+?)\s+\|\s+\d+`)

	// Hunk header / declaration symbol extractors (Go, JS/TS, Rust, Python, Java, C/C++).
	hunkGoMethodRe  = regexp.MustCompile(`^func\s*\([^)]+\)\s*([A-Za-z_][A-Za-z0-9_]*)`)
	hunkFuncRe      = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:async\s+)?func(?:tion)?\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	hunkRustFnRe    = regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(?:const\s+)?(?:async\s+)?(?:unsafe\s+)?(?:extern\s+"[^"]*"\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)`)
	hunkPyDefRe     = regexp.MustCompile(`^(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)`)
	hunkTypeDeclRe  = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:public|private|protected|internal|pub(?:\([^)]*\))?\s+)?(?:abstract\s+|final\s+|static\s+)?(?:type|class|struct|interface|enum|trait)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	hunkRustImplRe  = regexp.MustCompile(`^(?:unsafe\s+)?impl(?:<[^>]*>)?\s+(?:[A-Za-z_][A-Za-z0-9_:<>]*\s+for\s+)?([A-Za-z_][A-Za-z0-9_]*)`)

	cueKeywordList = []string{
		"panic", "race", "deadlock", "timeout", "overflow", "underflow",
		"injection", "csrf", "ssrf", "xss", "bom", "leak", "lock",
		"cache", "retry", "truncat", "escap", "validat", "sanitiz",
		"symlink", "traversal", "auth", "token", "secret", "redact",
		"nil", "crash", "bug", "error", "fail", "fix", "revert",
		"compat", "windows", "posix", "utf-8", "utf8", "encoding",
	}

	benignKVValues = map[string]struct{}{
		"true": {}, "false": {}, "null": {}, "none": {}, "nil": {},
		"undefined": {}, "string": {}, "number": {}, "bool": {}, "boolean": {},
		"object": {}, "array": {}, "bytes": {},
	}
)

// GitDistillOptions configures DistillGitCommit.
type GitDistillOptions struct {
	RepoDir      string `json:"repo_dir,omitempty"`
	Rev          string `json:"rev,omitempty"`
	Domain       string `json:"domain,omitempty"`
	Project      string `json:"project,omitempty"`
	MaxDiffBytes int    `json:"max_diff_bytes,omitempty"`
}

// GitDistillDraft holds a secret-scrubbed draft experience record derived from
// a single git commit.
type GitDistillDraft struct {
	Rev               string           `json:"rev"`
	ShortRev          string           `json:"short_rev"`
	Subject           string           `json:"subject"`
	AuthorDate        string           `json:"author_date"`
	FilesChanged      []string         `json:"files_changed"`
	SuggestedDomain   string           `json:"suggested_domain"`
	SuggestedProject  string           `json:"suggested_project"`
	SuggestedCue      string           `json:"suggested_cue"`
	SuggestedLesson   string           `json:"suggested_lesson"`
	SuggestedEvidence string           `json:"suggested_evidence"`
	SuggestedEdits    string           `json:"suggested_edits"`
	SuggestedTags     []string         `json:"suggested_tags,omitempty"`
	Record            ExperienceRecord `json:"record"`
	SecretsScrubbed   int              `json:"secrets_scrubbed"`
}

// DistillGitCommit inspects a single git commit, scrubs secrets from the commit
// metadata and diff before parsing, and produces a draft ExperienceRecord ready
// to pass directly to Store.Add.
func DistillGitCommit(opts GitDistillOptions) (GitDistillDraft, error) {
	repoDir := strings.TrimSpace(opts.RepoDir)
	if repoDir == "" {
		repoDir = "."
	}
	rev := strings.TrimSpace(opts.Rev)
	if rev == "" {
		rev = "HEAD"
	}
	if err := validateGitRev(rev); err != nil {
		return GitDistillDraft{}, err
	}

	maxDiff := opts.MaxDiffBytes
	if maxDiff <= 0 {
		maxDiff = defaultGitMaxDiffBytes
	} else if maxDiff > hardGitMaxDiffBytes {
		maxDiff = hardGitMaxDiffBytes
	}

	absRepoDir, err := filepath.Abs(repoDir)
	if err != nil {
		return GitDistillDraft{}, fmt.Errorf("resolve repo dir: %w", err)
	}

	rawOut, truncated, err := runGitShow(absRepoDir, rev, maxDiff)
	if err != nil {
		return GitDistillDraft{}, err
	}

	scrubbed, scrubbedCount := scrubGitSecrets(string(rawOut))
	parsed := parseGitShowOutput(scrubbed, rev)

	if truncated {
		parsed.body = strings.TrimSpace(parsed.body + "\n[diff truncated]")
	}

	suggestedProject := strings.TrimSpace(opts.Project)
	if suggestedProject == "" {
		base := filepath.Base(absRepoDir)
		if base == "" || base == "." || base == string(filepath.Separator) {
			base = "repo"
		}
		suggestedProject = truncateRunes(base, maxProjectRunes)
	}
	suggestedDomain := strings.TrimSpace(opts.Domain)
	if suggestedDomain == "" {
		suggestedDomain = inferDomainFromFiles(parsed.filesChanged)
	}
	suggestedDomain = DomainDir(suggestedDomain)

	suggestedCue := buildSuggestedCue(parsed.subject, parsed.body, parsed.diffHighlights)
	suggestedLesson := buildSuggestedLesson(parsed.subject, parsed.body, parsed.filesChanged, parsed.addedLines, parsed.removedLines, parsed.diffHighlights)
	suggestedEvidence := buildSuggestedEvidence(parsed.shortRev, parsed.subject, parsed.filesChanged)
	suggestedEdits := truncateRunes(strings.Join(parsed.filesChanged, ", "), maxBodyRunes)
	suggestedTags := buildSuggestedTags(parsed.subject, suggestedDomain, parsed.filesChanged)
	safeFiles := filterSafeFiles(parsed.filesChanged)
	safeSymbols := filterSafeSymbols(parsed.hunkSymbols)

	rec := ExperienceRecord{
		Domain:     suggestedDomain,
		Project:    suggestedProject,
		Task:       truncateRunes("commit "+parsed.shortRev, maxTaskRunes),
		Cue:        suggestedCue,
		Lesson:     suggestedLesson,
		Evidence:   suggestedEvidence,
		Confidence: "medium",
		Tags:       cloneStrings(suggestedTags),
		Files:      safeFiles,
		Symbols:    safeSymbols,
		Edits:      suggestedEdits,
		Status:     statusActive,
	}

	return GitDistillDraft{
		Rev:               parsed.fullRev,
		ShortRev:          parsed.shortRev,
		Subject:           parsed.subject,
		AuthorDate:        parsed.authorDate,
		FilesChanged:      parsed.filesChanged,
		SuggestedDomain:   suggestedDomain,
		SuggestedProject:  suggestedProject,
		SuggestedCue:      suggestedCue,
		SuggestedLesson:   suggestedLesson,
		SuggestedEvidence: suggestedEvidence,
		SuggestedEdits:    suggestedEdits,
		SuggestedTags:     suggestedTags,
		Record:            rec,
		SecretsScrubbed:   scrubbedCount,
	}, nil
}

func validateGitRev(rev string) error {
	if rev == "" {
		return errors.New("git revision is required")
	}
	if strings.HasPrefix(rev, "-") {
		return fmt.Errorf("invalid git revision %q: must not start with '-'", rev)
	}
	if !validGitRevRe.MatchString(rev) {
		return fmt.Errorf("invalid git revision %q: contains disallowed characters", rev)
	}
	return nil
}

func runGitShow(absRepoDir, rev string, maxBytes int) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitShowTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "git", "-C", absRepoDir,
		"show", "--no-ext-diff", "--no-color", "--format=fuller", "--stat", "--patch", "-n", "1", rev)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, fmt.Errorf("git stdout pipe: %w", err)
	}
	var stderrBuf limitedWriter
	stderrBuf.limit = gitMaxStderrBytes
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("start git show: %w", err)
	}

	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(maxBytes)+1))
	truncated := len(data) > maxBytes
	if truncated {
		data = data[:maxBytes]
		_ = stdout.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	waitErr := cmd.Wait()

	if readErr != nil && !truncated {
		return nil, false, fmt.Errorf("read git show output: %w", readErr)
	}
	if !truncated {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, false, fmt.Errorf("git show timed out after %s", gitShowTimeout)
		}
		if waitErr != nil {
			errMsg, _ := scrubGitSecrets(strings.TrimSpace(stderrBuf.buf.String()))
			if errMsg == "" {
				return nil, false, fmt.Errorf("git show failed: %w", waitErr)
			}
			return nil, false, fmt.Errorf("git show failed: %s", singleLine(errMsg))
		}
	}
	return data, truncated, nil
}

type limitedWriter struct {
	buf   bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	rem := w.limit - w.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func scrubGitSecrets(input string) (string, int) {
	if input == "" {
		return "", 0
	}
	out := input
	count := 0

	// 1. Full multi-line private key blocks before single-line header patterns.
	out = privateKeyBlockRe.ReplaceAllStringFunc(out, func(_ string) string {
		count++
		return "[REDACTED_PRIVATE_KEY]"
	})

	// 2. Shared store.go secret patterns.
	for _, re := range secretPatterns {
		if re.String() == urlUserInfoRe.String() {
			out = re.ReplaceAllStringFunc(out, func(_ string) string {
				count++
				return "://[REDACTED]@"
			})
			continue
		}
		out = re.ReplaceAllStringFunc(out, func(_ string) string {
			count++
			return "[REDACTED]"
		})
	}

	// 3. Bearer / Basic tokens.
	out = bearerTokenRe.ReplaceAllStringFunc(out, func(m string) string {
		parts := bearerTokenRe.FindStringSubmatch(m)
		if len(parts) != 3 {
			return m
		}
		count++
		return parts[1] + "[REDACTED]"
	})
	out = basicTokenRe.ReplaceAllStringFunc(out, func(m string) string {
		parts := basicTokenRe.FindStringSubmatch(m)
		if len(parts) != 3 {
			return m
		}
		count++
		return parts[1] + "[REDACTED]"
	})

	// 4. JSON key-value secrets.
	out = jsonSecretRe.ReplaceAllStringFunc(out, func(m string) string {
		parts := jsonSecretRe.FindStringSubmatch(m)
		if len(parts) != 4 {
			return m
		}
		val := strings.TrimSpace(parts[2])
		if isAlreadyRedactedOrBenign(val) {
			return m
		}
		count++
		return parts[1] + "[REDACTED]" + parts[3]
	})

	// 5. Generic key=value / key: value secrets.
	out = kvSecretRe.ReplaceAllStringFunc(out, func(m string) string {
		parts := kvSecretRe.FindStringSubmatch(m)
		if len(parts) != 3 {
			return m
		}
		val := strings.TrimSpace(parts[2])
		if isAlreadyRedactedOrBenign(val) {
			return m
		}
		count++
		return parts[1] + "[REDACTED]"
	})

	return out, count
}

func isAlreadyRedactedOrBenign(val string) bool {
	if val == "" || strings.HasPrefix(val, "[REDACTED") {
		return true
	}
	low := strings.ToLower(strings.Trim(val, `"'`))
	if _, benign := benignKVValues[low]; benign {
		return true
	}
	return false
}

type parsedGitCommit struct {
	fullRev        string
	shortRev       string
	authorDate     string
	subject        string
	body           string
	filesChanged   []string
	hunkSymbols    []string
	addedLines     int
	removedLines   int
	diffHighlights []string
}

func parseGitShowOutput(out, fallbackRev string) parsedGitCommit {
	var p parsedGitCommit
	lines := strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n")

	section := "header" // header -> message -> body/diff
	var msgLines []string
	fileSeen := make(map[string]struct{})
	addFile := func(f string) {
		f = strings.TrimSpace(f)
		f = strings.Trim(f, `"`)
		if f == "" || f == "/dev/null" {
			return
		}
		if _, ok := fileSeen[f]; !ok {
			fileSeen[f] = struct{}{}
			p.filesChanged = append(p.filesChanged, f)
		}
	}
	symSeen := make(map[string]struct{})
	addSymbol := func(sym string) {
		sym = strings.TrimSpace(sym)
		if sym == "" || strings.Contains(sym, "REDACTED") {
			return
		}
		if _, ok := symSeen[sym]; !ok {
			symSeen[sym] = struct{}{}
			p.hunkSymbols = append(p.hunkSymbols, sym)
		}
	}

	inPatch := false
	for _, line := range lines {
		switch section {
		case "header":
			if line == "" {
				section = "message"
				continue
			}
			if strings.HasPrefix(line, "commit ") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					p.fullRev = fields[1]
				}
			} else if strings.HasPrefix(line, "AuthorDate:") {
				p.authorDate = strings.TrimSpace(strings.TrimPrefix(line, "AuthorDate:"))
			} else if p.authorDate == "" && strings.HasPrefix(line, "CommitDate:") {
				p.authorDate = strings.TrimSpace(strings.TrimPrefix(line, "CommitDate:"))
			}

		case "message":
			if strings.HasPrefix(line, "    ") || line == "" {
				msgLines = append(msgLines, strings.TrimPrefix(line, "    "))
				continue
			}
			section = "stat"
			fallthrough

		case "stat":
			if m := diffHeaderRe.FindStringSubmatch(line); len(m) == 3 {
				inPatch = true
				addFile(m[2])
				continue
			}
			if !inPatch {
				if m := statFileLineRe.FindStringSubmatch(line); len(m) == 2 {
					addFile(strings.TrimSpace(m[1]))
				}
				continue
			}
			if strings.HasPrefix(line, "@@") {
				if sym := extractSymbolFromHunkHeader(line); sym != "" {
					addSymbol(sym)
				}
				continue
			}
			if strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "index ") {
				continue
			}
			if strings.HasPrefix(line, "+") {
				p.addedLines++
				rawAdded := strings.TrimPrefix(line, "+")
				trimmed := strings.TrimSpace(rawAdded)
				if sym := extractSymbolFromDeclLine(trimmed); sym != "" {
					addSymbol(sym)
				}
				if len(p.diffHighlights) < 6 {
					if trimmed != "" && utf8.RuneCountInString(trimmed) <= 120 {
						p.diffHighlights = append(p.diffHighlights, "+ "+trimmed)
					}
				}
			} else if strings.HasPrefix(line, "-") {
				p.removedLines++
			}
		}
	}

	// Split msgLines into subject and body.
	for len(msgLines) > 0 && strings.TrimSpace(msgLines[0]) == "" {
		msgLines = msgLines[1:]
	}
	for len(msgLines) > 0 && strings.TrimSpace(msgLines[len(msgLines)-1]) == "" {
		msgLines = msgLines[:len(msgLines)-1]
	}
	if len(msgLines) > 0 {
		p.subject = strings.TrimSpace(msgLines[0])
		if len(msgLines) > 1 {
			p.body = strings.TrimSpace(strings.Join(msgLines[1:], "\n"))
		}
	}
	if p.fullRev == "" {
		p.fullRev = fallbackRev
	}
	if len(p.fullRev) > 12 {
		p.shortRev = p.fullRev[:12]
	} else {
		p.shortRev = p.fullRev
	}
	if p.subject == "" {
		p.subject = "commit " + p.shortRev
	}
	if p.filesChanged == nil {
		p.filesChanged = []string{}
	}
	return p
}

func extractSymbolFromHunkHeader(line string) string {
	rest := strings.TrimPrefix(line, "@@")
	_, after, ok := strings.Cut(rest, "@@")
	if !ok {
		return ""
	}
	return extractSymbolFromDeclLine(strings.TrimSpace(after))
}

func extractSymbolFromDeclLine(decl string) string {
	if decl == "" || strings.Contains(decl, "REDACTED") {
		return ""
	}
	for _, re := range []*regexp.Regexp{
		hunkGoMethodRe,
		hunkFuncRe,
		hunkRustFnRe,
		hunkPyDefRe,
		hunkTypeDeclRe,
		hunkRustImplRe,
	} {
		if m := re.FindStringSubmatch(decl); len(m) >= 2 {
			sym := strings.TrimSpace(m[1])
			if sym != "" && sym != "_" {
				return sym
			}
		}
	}
	return ""
}

func inferDomainFromFiles(files []string) string {
	if len(files) == 0 {
		return "general"
	}
	counts := make(map[string]int)
	for _, f := range files {
		norm := strings.ReplaceAll(strings.TrimSpace(f), `\`, "/")
		parts := strings.Split(norm, "/")
		var candidate string
		if len(parts) >= 3 && isContainerDir(parts[0]) {
			candidate = parts[1]
		} else if len(parts) >= 2 {
			candidate = parts[0]
		} else {
			candidate = inferDomainFromExt(parts[0])
		}
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		if candidate != "" {
			counts[candidate]++
		}
	}
	best := "general"
	bestCount := 0
	for k, c := range counts {
		if c > bestCount || (c == bestCount && k < best) {
			best = k
			bestCount = c
		}
	}
	return best
}

func isContainerDir(seg string) bool {
	switch strings.ToLower(seg) {
	case "internal", "pkg", "cmd", "src", "lib", "app", "apps", "services", "packages":
		return true
	default:
		return false
	}
}

func inferDomainFromExt(filename string) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".go":
		return "go"
	case ".ts", ".tsx", ".js", ".jsx":
		return "frontend"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	case ".md":
		return "docs"
	case ".json", ".yaml", ".yml", ".toml":
		return "config"
	default:
		return "general"
	}
}

func buildSuggestedCue(subject, body string, highlights []string) string {
	subj := singleLine(subject)
	corpus := strings.ToLower(subj + " " + body + " " + strings.Join(highlights, " "))
	var found []string
	for _, kw := range cueKeywordList {
		if strings.Contains(corpus, kw) && !strings.Contains(strings.ToLower(subj), kw) {
			found = append(found, kw)
			if len(found) == 3 {
				break
			}
		}
	}
	cue := subj
	if len(found) > 0 {
		cue = fmt.Sprintf("%s (%s)", subj, strings.Join(found, ", "))
	}
	return truncateRunes(cue, maxCueRunes)
}

func buildSuggestedLesson(subject, body string, files []string, added, removed int, highlights []string) string {
	var parts []string
	if strings.TrimSpace(body) != "" {
		parts = append(parts, strings.TrimSpace(body))
	} else {
		parts = append(parts, singleLine(subject))
	}
	if len(files) > 0 {
		parts = append(parts, fmt.Sprintf("Changed %d file(s) (+%d/-%d lines): %s",
			len(files), added, removed, strings.Join(previewStrings(files, 5), ", ")))
	}
	if len(highlights) > 0 {
		parts = append(parts, "Key diff additions:\n"+strings.Join(highlights, "\n"))
	}
	return truncateRunes(strings.Join(parts, "\n\n"), maxBodyRunes)
}

func buildSuggestedEvidence(shortRev, subject string, files []string) string {
	ev := fmt.Sprintf("commit %s: %s", shortRev, singleLine(subject))
	if len(files) > 0 {
		ev += "; files: " + strings.Join(previewStrings(files, 8), ", ")
	}
	return truncateRunes(ev, maxBodyRunes)
}

func buildSuggestedTags(subject, domain string, files []string) []string {
	var tags []string
	if m := conventionalPrefixRe.FindStringSubmatch(subject); len(m) == 3 {
		typ := strings.ToLower(strings.TrimSpace(m[1]))
		if typ == "sec" {
			typ = "security"
		}
		tags = append(tags, typ)
	} else if strings.Contains(strings.ToLower(subject), "fix") || strings.Contains(strings.ToLower(subject), "bug") {
		tags = append(tags, "fix")
	}
	if d := strings.ToLower(strings.TrimSpace(domain)); d != "" && d != "general" {
		tags = append(tags, truncateRunes(d, maxTagRunes))
	}
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(f)) {
		case ".go":
			tags = append(tags, "go")
		case ".ts", ".tsx":
			tags = append(tags, "typescript")
		case ".js", ".jsx":
			tags = append(tags, "javascript")
		case ".py":
			tags = append(tags, "python")
		case ".rs":
			tags = append(tags, "rust")
		case ".md":
			tags = append(tags, "docs")
		case ".json", ".yaml", ".yml", ".toml":
			tags = append(tags, "config")
		case ".sh", ".ps1":
			tags = append(tags, "shell")
		case ".sql":
			tags = append(tags, "sql")
		}
	}
	tags = append(tags, "git-distill")
	uniq := normalizeTags(tags)
	slices.Sort(uniq)
	if len(uniq) > maxTagsCount {
		uniq = uniq[:maxTagsCount]
	}
	return uniq
}

func previewStrings(items []string, limit int) []string {
	if len(items) <= limit {
		return items
	}
	out := make([]string, 0, limit+1)
	out = append(out, items[:limit]...)
	out = append(out, fmt.Sprintf("...(+%d more)", len(items)-limit))
	return out
}
