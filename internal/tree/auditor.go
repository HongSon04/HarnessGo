package tree

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// AuditFinding represents a structured audit diagnostic suitable for CLI output
// and SARIF 2.1.0 reporting.
type AuditFinding struct {
	RuleID   string `json:"rule_id"`
	Severity string `json:"severity"` // "error", "warning", "note"
	IDE      string `json:"ide"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
}

// AuditOptions configures multi-IDE harness auditing.
type AuditOptions struct {
	IDEs []string // "auto", "all", "antigravity", "cursor", "claude-code", "windsurf", "copilot"
}

type ruleDoc struct {
	IDE      string
	Rel      string
	Content  string
	AlwaysOn bool
}

var (
	supportedIDEs = []string{"antigravity", "cursor", "claude-code", "windsurf", "copilot"}

	ideMarkerPaths = map[string][]string{
		"antigravity": {
			"plugin.json",
			"mcp_config.json",
			"hooks.json",
			"hooks/hooks.json",
			"skills",
			".agents/skills",
			"agents",
			".agents/agents",
			"rules",
			".agents/rules",
			"AGENTS.md",
			"GEMINI.md",
		},
		"cursor": {
			".cursor",
			".cursorrules",
			".cursor/rules",
			".cursor/mcp.json",
			".cursor/hooks.json",
		},
		"claude-code": {
			"CLAUDE.md",
			".claude",
		},
		"windsurf": {
			".windsurfrules",
			".windsurf",
		},
		"copilot": {
			".github/copilot-instructions.md",
			".github/instructions",
			".vscode/mcp.json",
		},
	}

	suspiciousShellPatterns = []struct {
		label string
		re    *regexp.Regexp
	}{
		{label: "piped remote script execution", re: regexp.MustCompile(`(?i)\b(?:curl|wget)\b[^|;\n]*\|\s*(?:sh|bash|zsh|pwsh|powershell)\b`)},
		{label: "dynamic eval execution", re: regexp.MustCompile(`(?i)(?:^|[;&|]\s*)(?:eval|invoke-expression|iex)\s+`)},
		{label: "base64 decode piped to shell", re: regexp.MustCompile(`(?i)\bbase64\b[^|;\n]*(?:-d|--decode)[^|;\n]*\|\s*(?:sh|bash|zsh)\b`)},
		{label: "destructive root rm command", re: regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+/(?:\s|$|\*)`)},
		{label: "inline bearer token", re: regexp.MustCompile(`(?i)authorization\s*:\s*bearer\s+[A-Za-z0-9._-]{16,}`)},
	}

	reListPrefix     = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)
	reInlineCode     = regexp.MustCompile("`[^`]*`")
	reEmphasisMarker = regexp.MustCompile(`[*_]{1,2}`)
	reMetaExample    = regexp.MustCompile(`(?i)(?:\b(?:example|bad)\s*:|\b(?:e\.g\.|i\.e\.|avoid saying|don't say|do not say)\b)`)

	directivePatterns = []struct {
		group    string
		polarity string // "positive" or "negative"
		re       *regexp.Regexp
	}{
		// Match specific use/enable directives before generic always/never so
		// "always use tabs" and "avoid tabs" align on group="use", target="tabs".
		{group: "use", polarity: "positive", re: regexp.MustCompile(`^(?:you\s+)?(?:must|always|shall|should\s+always)\s+use\s+(.+)$`)},
		{group: "use", polarity: "negative", re: regexp.MustCompile(`^(?:you\s+)?(?:do\s+not|don't|never|must\s+not|should\s+not|shouldn't)\s+use\s+(.+)$`)},
		{group: "use", polarity: "negative", re: regexp.MustCompile(`^avoid\s+(?:using\s+)?(.+)$`)},
		{group: "enable", polarity: "positive", re: regexp.MustCompile(`^(?:you\s+)?(?:must|always)?\s*enable\s+(.+)$`)},
		{group: "enable", polarity: "negative", re: regexp.MustCompile(`^(?:you\s+)?(?:do\s+not|don't|never|must\s+not)\s+enable\s+(.+)$`)},
		{group: "enable", polarity: "negative", re: regexp.MustCompile(`^(?:you\s+)?(?:must|always)?\s*disable\s+(.+)$`)},
		{group: "always_never", polarity: "positive", re: regexp.MustCompile(`^always\s+(.+)$`)},
		{group: "always_never", polarity: "negative", re: regexp.MustCompile(`^never\s+(.+)$`)},
	}

	reClauseStop = regexp.MustCompile(`(?i)(?:[.,;:!?()]|--|—|\s+(?:when|unless|if|because|except|while|where|for\s+example)\s+)`)
)

const (
	minDupParagraphRunes = 80
	minDirectiveRunes    = 4
	maxDirectiveRunes    = 40
)

// AuditHarness validates one or more IDE harness configurations in dir and
// runs cross-IDE quality checks (token budget, duplicate rule blocks, and
// contradicting directives).
func AuditHarness(dir string, opts AuditOptions) AuditReport {
	report := AuditReport{
		Path:     dir,
		Errors:   []string{},
		Warnings: []string{},
		Findings: []AuditFinding{},
	}

	info, err := os.Stat(dir)
	if err != nil {
		report.addFinding("error", "H2-CONFIG-001", "harness", "", 0, fmt.Sprintf("directory %q does not exist or cannot be accessed: %v", dir, err), true)
		return report
	}
	if !info.IsDir() {
		report.addFinding("error", "H2-CONFIG-001", "harness", "", 0, fmt.Sprintf("path %q is not a directory", dir), true)
		return report
	}

	ides, invalidIDEs := resolveAuditIDEs(dir, opts.IDEs)
	for _, bad := range invalidIDEs {
		report.addFinding("error", "H2-CONFIG-001", "harness", "", 0, fmt.Sprintf("unknown IDE %q (expected auto, all, antigravity, cursor, claude-code, windsurf, copilot)", bad), false)
	}
	report.IDEs = ides

	var docs []ruleDoc
	for _, ide := range ides {
		switch ide {
		case "antigravity":
			docs = append(docs, auditAntigravityForMulti(dir, &report)...)
		case "cursor":
			docs = append(docs, auditCursor(dir, &report)...)
		case "claude-code":
			docs = append(docs, auditClaudeCode(dir, &report)...)
		case "windsurf":
			docs = append(docs, auditWindsurf(dir, &report)...)
		case "copilot":
			docs = append(docs, auditCopilot(dir, &report)...)
		}
	}

	report.EstimatedAlwaysOnTokens = report.Stats.AlwaysOnChars / 4
	budgetIDE := "all"
	if len(ides) == 1 {
		budgetIDE = ides[0]
	}
	if report.Stats.AlwaysOnChars > maxAlwaysOnChars {
		report.addFinding("warning", "H2-BUDGET-001", budgetIDE, "", 0,
			fmt.Sprintf("always-on rules total %d characters (~%d tokens, exceeds recommended limit of %d)", report.Stats.AlwaysOnChars, report.EstimatedAlwaysOnTokens, maxAlwaysOnChars),
			false)
	}

	checkDuplicateRuleBlocks(docs, &report)
	checkContradictingDirectives(docs, &report)

	report.OK = len(report.Errors) == 0
	return report
}

func (r *AuditReport) addFinding(severity, ruleID, ide, file string, line int, message string, rawText bool) {
	sev := strings.ToLower(strings.TrimSpace(severity))
	if sev != "error" && sev != "warning" && sev != "note" {
		sev = "warning"
	}
	cleanFile := normalizeAuditRel(file)
	r.Findings = append(r.Findings, AuditFinding{
		RuleID:   ruleID,
		Severity: sev,
		IDE:      ide,
		File:     cleanFile,
		Line:     line,
		Message:  message,
	})
	formatted := message
	if !rawText && cleanFile != "" {
		formatted = fmt.Sprintf("%s: %s", cleanFile, message)
	}
	switch sev {
	case "error":
		r.Errors = append(r.Errors, formatted)
	case "warning", "note":
		r.Warnings = append(r.Warnings, formatted)
	}
}

func normalizeAuditRel(rel string) string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return ""
	}
	return strings.TrimPrefix(filepath.ToSlash(rel), "./")
}

func resolveAuditIDEs(dir string, requested []string) (ides []string, invalid []string) {
	validSet := map[string]bool{}
	for _, ide := range supportedIDEs {
		validSet[ide] = true
	}

	selected := map[string]bool{}
	wantAuto := false
	wantAll := false
	sawNonEmpty := false

	for _, raw := range requested {
		item := strings.ToLower(strings.TrimSpace(raw))
		if item == "" {
			continue
		}
		sawNonEmpty = true
		switch item {
		case "auto":
			wantAuto = true
		case "all":
			wantAll = true
		default:
			if validSet[item] {
				selected[item] = true
			} else {
				invalid = append(invalid, raw)
			}
		}
	}

	if !sawNonEmpty || (wantAuto && !wantAll) {
		for _, ide := range supportedIDEs {
			if ideDetected(dir, ide) {
				selected[ide] = true
			}
		}
		if len(selected) == 0 && len(invalid) == 0 {
			selected["antigravity"] = true
		}
	}
	if wantAll {
		for _, ide := range supportedIDEs {
			selected[ide] = true
		}
	}

	for _, ide := range supportedIDEs {
		if selected[ide] {
			ides = append(ides, ide)
		}
	}
	return ides, invalid
}

func ideDetected(dir, ide string) bool {
	for _, marker := range ideMarkerPaths[ide] {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(marker))); err == nil {
			return true
		}
	}
	return false
}

// safeDirWithin reports whether rel exists as a directory within dir without
// escaping via symlinks. It returns (true, err) if rel is an escaping or
// unresolvable symlink so callers report an audit error instead of ignoring it.
func safeDirWithin(dir, rel string) (bool, error) {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	lst, err := os.Lstat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return true, fmt.Errorf("cannot resolve harness directory: %w", err)
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return true, fmt.Errorf("cannot resolve harness directory symlinks: %w", err)
	}
	realFull, err := filepath.EvalSymlinks(full)
	if err != nil {
		if lst.Mode()&os.ModeSymlink != 0 {
			return true, fmt.Errorf("symlink escapes harness directory or cannot be resolved: %w", err)
		}
		return true, fmt.Errorf("cannot resolve directory symlinks: %w", err)
	}
	relCheck, err := filepath.Rel(realDir, realFull)
	if err != nil || relCheck == ".." || filepath.IsAbs(relCheck) || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return true, fmt.Errorf("symlink escapes harness directory")
	}

	st, err := os.Stat(realFull)
	if err != nil {
		return false, err
	}
	if !st.IsDir() {
		return false, nil
	}
	return true, nil
}

func readAuditFileForIDE(dir, rel, ide string, report *AuditReport) (string, bool, error) {
	scratch := AuditReport{
		Path:     dir,
		Errors:   []string{},
		Warnings: []string{},
	}
	content, exists, err := readAuditFile(dir, rel, &scratch)
	if err != nil || !exists {
		return content, exists, err
	}
	for _, w := range scratch.Warnings {
		file, msg := splitFileMessage(w, rel)
		ruleID, line := classifyCommonWarning(msg, content)
		report.addFinding("warning", ruleID, ide, file, line, msg, false)
	}
	return content, true, nil
}

func splitFileMessage(raw, fallbackFile string) (file, msg string) {
	if idx := strings.Index(raw, ": "); idx > 0 {
		prefix := raw[:idx]
		if !strings.ContainsAny(prefix, " \t") && (strings.ContainsAny(prefix, "/\\.") || isKnownRootFile(prefix)) {
			return normalizeAuditRel(prefix), raw[idx+2:]
		}
	}
	return normalizeAuditRel(fallbackFile), raw
}

func isKnownRootFile(s string) bool {
	switch s {
	case "plugin.json", "mcp_config.json", "hooks.json", "AGENTS.md", "GEMINI.md", "CLAUDE.md", ".cursorrules", ".windsurfrules":
		return true
	default:
		return false
	}
}

func classifyCommonWarning(msg, content string) (ruleID string, line int) {
	switch {
	case strings.Contains(msg, "contains UTF-8 BOM"):
		return "H2-BOM-001", 1
	case strings.Contains(msg, "possible hardcoded secret detected"):
		return "H2-SEC-001", findSecretLineForMessage(content, msg)
	default:
		return "", 0
	}
}

func findSecretLineForMessage(content, msg string) int {
	if content == "" {
		return 0
	}
	for _, pat := range secretPatterns {
		if strings.Contains(msg, pat.label) {
			if loc := pat.re.FindStringIndex(content); loc != nil {
				return 1 + strings.Count(content[:loc[0]], "\n")
			}
		}
	}
	return 0
}

func classifyAntigravityFinding(severity, file, msg string) string {
	if strings.Contains(msg, "contains UTF-8 BOM") {
		return "H2-BOM-001"
	}
	if strings.Contains(msg, "possible hardcoded secret detected") {
		return "H2-SEC-001"
	}
	switch {
	case file == "plugin.json":
		return "H2-AGY-PLUGIN-001"
	case file == "mcp_config.json":
		return "H2-AGY-MCP-001"
	case file == "hooks.json" || file == "hooks/hooks.json":
		return "H2-AGY-HOOKS-001"
	case strings.HasPrefix(file, "skills/") || strings.HasPrefix(file, ".agents/skills/") || file == "skills" || file == ".agents/skills":
		return "H2-AGY-SKILL-001"
	case strings.HasPrefix(file, "agents/") || strings.HasPrefix(file, ".agents/agents/") || file == "agents" || file == ".agents/agents":
		return "H2-AGY-AGENT-001"
	case file == "AGENTS.md" || file == "GEMINI.md" || strings.HasPrefix(file, "rules/") || strings.HasPrefix(file, ".agents/rules/") || file == "rules" || file == ".agents/rules":
		return "H2-AGY-RULE-001"
	default:
		if severity == "error" {
			return "H2-AGY-001"
		}
		return "H2-AGY-002"
	}
}

func auditAntigravityForMulti(dir string, report *AuditReport) []ruleDoc {
	sub := AuditReport{
		Path:     dir,
		Errors:   []string{},
		Warnings: []string{},
	}
	auditPluginJSON(dir, &sub)
	auditMCPConfig(dir, &sub)
	auditHooksJSON(dir, &sub)
	auditSkills(dir, &sub)
	auditAgents(dir, &sub)
	docs := auditRulesCollect(dir, &sub, false)

	report.Stats.PluginJSON = report.Stats.PluginJSON || sub.Stats.PluginJSON
	report.Stats.MCPConfig = report.Stats.MCPConfig || sub.Stats.MCPConfig
	report.Stats.HooksJSON = report.Stats.HooksJSON || sub.Stats.HooksJSON
	report.Stats.SkillCount += sub.Stats.SkillCount
	report.Stats.RuleCount += sub.Stats.RuleCount
	report.Stats.AgentCount += sub.Stats.AgentCount
	report.Stats.AlwaysOnChars += sub.Stats.AlwaysOnChars
	report.Stats.MCPServerCount += sub.Stats.MCPServerCount

	docContent := map[string]string{}
	for _, d := range docs {
		docContent[normalizeAuditRel(d.Rel)] = d.Content
	}

	for _, e := range sub.Errors {
		file, msg := splitFileMessage(e, "")
		ruleID := classifyAntigravityFinding("error", file, msg)
		report.addFinding("error", ruleID, "antigravity", file, 0, msg, false)
	}
	for _, w := range sub.Warnings {
		file, msg := splitFileMessage(w, "")
		ruleID, line := classifyCommonWarning(msg, docContent[file])
		if ruleID == "" {
			ruleID = classifyAntigravityFinding("warning", file, msg)
		}
		report.addFinding("warning", ruleID, "antigravity", file, line, msg, false)
	}

	// Also validate hooks/hooks.json (used by Antigravity reflexion hook init).
	const nestedHooks = "hooks/hooks.json"
	if content, exists, err := readAuditFileForIDE(dir, nestedHooks, "antigravity", report); err != nil {
		report.addFinding("error", "H2-AGY-HOOKS-001", "antigravity", nestedHooks, 0, err.Error(), false)
	} else if exists {
		report.Stats.HooksJSON = true
		if obj, err := parseJSONObject(content); err != nil {
			report.addFinding("error", "H2-AGY-HOOKS-001", "antigravity", nestedHooks, 0, fmt.Sprintf("invalid JSON object: %v", err), false)
		} else {
			checkHooksSuspiciousPatterns(nestedHooks, "antigravity", "H2-AGY-HOOKS-001", content, obj, report)
		}
	}

	return docs
}

func listFilesRecursiveBySuffix(dir, root, suffix, ide string, report *AuditReport) []string {
	var out []string
	visited := map[string]bool{}
	var walk func(relDir string)
	walk = func(relDir string) {
		ok, err := safeDirWithin(dir, relDir)
		if err != nil {
			report.addFinding("error", ruleIDForIDEPath(ide, relDir), ide, relDir, 0, err.Error(), false)
			return
		}
		if !ok {
			return
		}
		fullDir := filepath.Join(dir, filepath.FromSlash(relDir))
		if realDir, rerr := filepath.EvalSymlinks(fullDir); rerr == nil {
			if visited[realDir] {
				return
			}
			visited[realDir] = true
		}
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			if !os.IsNotExist(err) {
				report.addFinding("error", ruleIDForIDEPath(ide, relDir), ide, relDir, 0, fmt.Sprintf("cannot read directory: %v", err), false)
			}
			return
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			child := relDir + "/" + entry.Name()
			if entry.Type()&os.ModeSymlink != 0 {
				subOK, subErr := safeDirWithin(dir, child)
				if subErr != nil {
					report.addFinding("error", ruleIDForIDEPath(ide, child), ide, child, 0, subErr.Error(), false)
					continue
				}
				if subOK {
					walk(child)
					continue
				}
				// Symlink to a file inside harness dir; let readAuditFile validate it.
				if strings.HasSuffix(strings.ToLower(entry.Name()), suffix) {
					out = append(out, child)
				}
				continue
			}
			if entry.IsDir() {
				walk(child)
				continue
			}
			if strings.HasSuffix(strings.ToLower(entry.Name()), suffix) {
				out = append(out, child)
			}
		}
	}
	walk(root)
	sort.Strings(out)
	return out
}

func ruleIDForIDEPath(ide, _ string) string {
	switch ide {
	case "cursor":
		return "H2-CURSOR-001"
	case "claude-code":
		return "H2-CLAUDE-001"
	case "windsurf":
		return "H2-WINDSURF-001"
	case "copilot":
		return "H2-COPILOT-001"
	default:
		return "H2-AGY-001"
	}
}

func auditCursor(dir string, report *AuditReport) []ruleDoc {
	var docs []ruleDoc

	for _, rel := range listFilesRecursiveBySuffix(dir, ".cursor/rules", ".mdc", "cursor", report) {
		content, exists, err := readAuditFileForIDE(dir, rel, "cursor", report)
		if err != nil {
			report.addFinding("error", "H2-CURSOR-001", "cursor", rel, 0, err.Error(), false)
			continue
		}
		if !exists {
			continue
		}
		report.Stats.RuleCount++

		if lines := countLines(content); lines > maxSkillLines {
			report.addFinding("warning", "H2-CURSOR-004", "cursor", rel, 0, fmt.Sprintf("%d lines exceeds recommended limit of %d", lines, maxSkillLines), false)
		}

		alwaysOn := true
		fm, ok := parseYAMLFrontmatter(content)
		if !ok {
			report.addFinding("warning", "H2-CURSOR-001", "cursor", rel, 1, "missing or unclosed YAML frontmatter (--- ... ---)", false)
		} else {
			if rawApply, hasApply := fm["alwaysApply"]; hasApply {
				alwaysOn = strings.EqualFold(strings.TrimSpace(rawApply), "true")
			}
			if !alwaysOn && strings.TrimSpace(fm["description"]) == "" {
				report.addFinding("warning", "H2-CURSOR-002", "cursor", rel, 1, "frontmatter \"description\" should be non-empty when alwaysApply is false", false)
			}
		}

		if alwaysOn {
			report.Stats.AlwaysOnChars += utf8.RuneCountInString(content)
		}
		docs = append(docs, ruleDoc{IDE: "cursor", Rel: rel, Content: content, AlwaysOn: alwaysOn})
	}

	const legacyRel = ".cursorrules"
	if content, exists, err := readAuditFileForIDE(dir, legacyRel, "cursor", report); err != nil {
		report.addFinding("error", "H2-CURSOR-003", "cursor", legacyRel, 0, err.Error(), false)
	} else if exists {
		report.Stats.RuleCount++
		report.Stats.AlwaysOnChars += utf8.RuneCountInString(content)
		report.addFinding("warning", "H2-CURSOR-003", "cursor", legacyRel, 1, "legacy .cursorrules detected; consider migrating to .cursor/rules/*.mdc", false)
		if lines := countLines(content); lines > maxSkillLines {
			report.addFinding("warning", "H2-CURSOR-004", "cursor", legacyRel, 0, fmt.Sprintf("%d lines exceeds recommended limit of %d", lines, maxSkillLines), false)
		}
		docs = append(docs, ruleDoc{IDE: "cursor", Rel: legacyRel, Content: content, AlwaysOn: true})
	}

	const mcpRel = ".cursor/mcp.json"
	if content, exists, err := readAuditFileForIDE(dir, mcpRel, "cursor", report); err != nil {
		report.addFinding("error", "H2-CURSOR-MCP-001", "cursor", mcpRel, 0, err.Error(), false)
	} else if exists {
		report.Stats.MCPConfig = true
		auditIDEJSONMCP(mcpRel, "cursor", "H2-CURSOR-MCP-001", content, []string{"mcpServers"}, report)
	}

	const hooksRel = ".cursor/hooks.json"
	if content, exists, err := readAuditFileForIDE(dir, hooksRel, "cursor", report); err != nil {
		report.addFinding("error", "H2-CURSOR-HOOKS-001", "cursor", hooksRel, 0, err.Error(), false)
	} else if exists {
		report.Stats.HooksJSON = true
		if obj, err := parseJSONObject(content); err != nil {
			report.addFinding("error", "H2-CURSOR-HOOKS-001", "cursor", hooksRel, 0, fmt.Sprintf("invalid JSON object: %v", err), false)
		} else {
			checkHooksSuspiciousPatterns(hooksRel, "cursor", "H2-CURSOR-HOOKS-001", content, obj, report)
		}
	}

	return docs
}

func auditIDEJSONMCP(rel, ide, ruleID, content string, allowedKeys []string, report *AuditReport) {
	obj, err := parseJSONObject(content)
	if err != nil {
		report.addFinding("error", ruleID, ide, rel, 0, fmt.Sprintf("invalid JSON object: %v", err), false)
		return
	}
	var rawServers json.RawMessage
	foundKey := ""
	for _, k := range allowedKeys {
		if raw, ok := obj[k]; ok {
			rawServers = raw
			foundKey = k
			break
		}
	}
	if foundKey == "" {
		report.addFinding("error", ruleID, ide, rel, 0, fmt.Sprintf("missing required %q map", strings.Join(allowedKeys, "\" or \"")), false)
		return
	}
	servers, err := parseJSONObject(string(rawServers))
	if err != nil {
		report.addFinding("error", ruleID, ide, rel, 0, fmt.Sprintf("%q must be a JSON object: %v", foundKey, err), false)
		return
	}
	report.Stats.MCPServerCount += len(servers)

	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		srv, err := parseJSONObject(string(servers[name]))
		if err != nil {
			report.addFinding("error", ruleID, ide, rel, 0, fmt.Sprintf("server %q must be a JSON object: %v", name, err), false)
			continue
		}
		if rawCmd, hasCmd := srv["command"]; hasCmd && !isJSONNull(rawCmd) {
			var cmd string
			if err := json.Unmarshal(rawCmd, &cmd); err != nil {
				report.addFinding("error", ruleID, ide, rel, findLineForSubstring(content, `"command"`),
					fmt.Sprintf("server %q field \"command\" must be a string", name), false)
			}
		}
		var urlVal string
		if rawURL, hasURL := srv["url"]; hasURL && !isJSONNull(rawURL) {
			if err := json.Unmarshal(rawURL, &urlVal); err != nil {
				report.addFinding("error", ruleID, ide, rel, findLineForSubstring(content, `"url"`),
					fmt.Sprintf("server %q field \"url\" must be a string", name), false)
			}
		}
		var serverURL string
		if rawServerURL, hasServerURL := srv["serverUrl"]; hasServerURL && !isJSONNull(rawServerURL) {
			if err := json.Unmarshal(rawServerURL, &serverURL); err != nil {
				report.addFinding("error", ruleID, ide, rel, findLineForSubstring(content, `"serverUrl"`),
					fmt.Sprintf("server %q field \"serverUrl\" must be a string", name), false)
			}
		}
		seenEndpoints := map[string]bool{}
		for _, ep := range []string{strings.TrimSpace(urlVal), strings.TrimSpace(serverURL)} {
			if ep == "" || seenEndpoints[ep] {
				continue
			}
			seenEndpoints[ep] = true
			lower := strings.ToLower(ep)
			if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
				report.addFinding("error", ruleID, ide, rel, findLineForSubstring(content, ep),
					fmt.Sprintf("server %q url %q must start with http:// or https://", name, ep), false)
				continue
			}
			parsed, err := url.Parse(ep)
			if err != nil || parsed.Host == "" {
				report.addFinding("error", ruleID, ide, rel, findLineForSubstring(content, ep),
					fmt.Sprintf("server %q url %q must have a valid non-empty host", name, ep), false)
				continue
			}
			if isCleartextNonLoopbackHTTP(parsed) {
				report.addFinding("warning", ruleID, ide, rel, findLineForSubstring(content, ep),
					fmt.Sprintf("server %q uses cleartext non-loopback HTTP URL %q (prefer https://)", name, parsed.Redacted()), false)
			}
		}
		if rawArgs, hasArgs := srv["args"]; hasArgs && !isJSONNull(rawArgs) {
			var items []json.RawMessage
			valid := json.Unmarshal(rawArgs, &items) == nil
			if valid {
				for _, item := range items {
					var s string
					if isJSONNull(item) || json.Unmarshal(item, &s) != nil {
						valid = false
						break
					}
				}
			}
			if !valid {
				report.addFinding("error", ruleID, ide, rel, 0, fmt.Sprintf("server %q field \"args\" must be an array of strings", name), false)
			}
		}
		if rawEnv, hasEnv := srv["env"]; hasEnv && !isJSONNull(rawEnv) {
			envObj, err := parseJSONObject(string(rawEnv))
			valid := err == nil
			if valid {
				for _, v := range envObj {
					var s string
					if isJSONNull(v) || json.Unmarshal(v, &s) != nil {
						valid = false
						break
					}
				}
			}
			if !valid {
				report.addFinding("error", ruleID, ide, rel, 0, fmt.Sprintf("server %q field \"env\" must be an object mapping strings to strings", name), false)
			}
		}
	}
}

func auditClaudeCode(dir string, report *AuditReport) []ruleDoc {
	var docs []ruleDoc

	ruleFiles := []string{"CLAUDE.md", ".claude/CLAUDE.md"}
	ruleFiles = append(ruleFiles, listFilesRecursiveBySuffix(dir, ".claude/rules", ".md", "claude-code", report)...)

	for _, rel := range ruleFiles {
		content, exists, err := readAuditFileForIDE(dir, rel, "claude-code", report)
		if err != nil {
			report.addFinding("error", "H2-CLAUDE-002", "claude-code", rel, 0, err.Error(), false)
			continue
		}
		if !exists {
			continue
		}
		report.Stats.RuleCount++
		report.Stats.AlwaysOnChars += utf8.RuneCountInString(content)
		if lines := countLines(content); lines > maxSkillLines {
			report.addFinding("warning", "H2-CLAUDE-002", "claude-code", rel, 0, fmt.Sprintf("%d lines exceeds recommended limit of %d", lines, maxSkillLines), false)
		}
		docs = append(docs, ruleDoc{IDE: "claude-code", Rel: rel, Content: content, AlwaysOn: true})
	}

	for _, settingsRel := range []string{".claude/settings.json", ".claude/settings.local.json"} {
		content, exists, err := readAuditFileForIDE(dir, settingsRel, "claude-code", report)
		if err != nil {
			report.addFinding("error", "H2-CLAUDE-SETTINGS-001", "claude-code", settingsRel, 0, err.Error(), false)
			continue
		}
		if !exists {
			continue
		}
		auditClaudeSettings(settingsRel, content, report)
	}

	return docs
}

func auditClaudeSettings(rel, content string, report *AuditReport) {
	obj, err := parseJSONObject(content)
	if err != nil {
		report.addFinding("error", "H2-CLAUDE-SETTINGS-001", "claude-code", rel, 0, fmt.Sprintf("invalid JSON object: %v", err), false)
		return
	}
	rawHooks, hasHooks := obj["hooks"]
	if !hasHooks || isJSONNull(rawHooks) {
		return
	}
	report.Stats.HooksJSON = true

	hooksMap, err := parseJSONObject(string(rawHooks))
	if err != nil {
		report.addFinding("error", "H2-CLAUDE-001", "claude-code", rel, 0, fmt.Sprintf("\"hooks\" must be a JSON object: %v", err), false)
		return
	}

	events := make([]string, 0, len(hooksMap))
	for ev := range hooksMap {
		events = append(events, ev)
	}
	sort.Strings(events)

	for _, ev := range events {
		var entries []json.RawMessage
		if err := json.Unmarshal(hooksMap[ev], &entries); err != nil {
			report.addFinding("warning", "H2-CLAUDE-001", "claude-code", rel, findLineForSubstring(content, `"`+ev+`"`),
				fmt.Sprintf("hook event %q should be an array of matcher objects", ev), false)
			continue
		}
		for idx, rawEntry := range entries {
			entry, err := parseJSONObject(string(rawEntry))
			if err != nil {
				report.addFinding("warning", "H2-CLAUDE-001", "claude-code", rel, 0,
					fmt.Sprintf("hook event %q entry %d must be a JSON object", ev, idx), false)
				continue
			}
			if nestedRaw, hasNested := entry["hooks"]; hasNested && !isJSONNull(nestedRaw) {
				var inner []json.RawMessage
				if err := json.Unmarshal(nestedRaw, &inner); err != nil {
					report.addFinding("warning", "H2-CLAUDE-001", "claude-code", rel, 0,
						fmt.Sprintf("hook event %q entry %d \"hooks\" must be an array", ev, idx), false)
					continue
				}
				for j, rawHook := range inner {
					hookObj, err := parseJSONObject(string(rawHook))
					if err != nil {
						report.addFinding("warning", "H2-CLAUDE-001", "claude-code", rel, 0,
							fmt.Sprintf("hook event %q entry %d hook %d must be a JSON object", ev, idx, j), false)
						continue
					}
					inspectClaudeHookObject(rel, content, fmt.Sprintf("%s[%d].hooks[%d]", ev, idx, j), hookObj, report)
				}
			} else {
				inspectClaudeHookObject(rel, content, fmt.Sprintf("%s[%d]", ev, idx), entry, report)
			}
		}
	}
}

func inspectClaudeHookObject(rel, content, label string, hookObj map[string]json.RawMessage, report *AuditReport) {
	hookType, _ := jsonStringField(hookObj, "type")
	hookType = strings.ToLower(strings.TrimSpace(hookType))
	if hookType != "" && hookType != "command" {
		return
	}
	cmd, ok := jsonStringField(hookObj, "command")
	if !ok || strings.TrimSpace(cmd) == "" {
		report.addFinding("warning", "H2-CLAUDE-001", "claude-code", rel, findLineForSubstring(content, `"command"`),
			fmt.Sprintf("hook %s has empty or missing \"command\" string", label), false)
		return
	}
	line := findLineForSubstring(content, cmd)
	for _, pat := range suspiciousShellPatterns {
		if pat.re.MatchString(cmd) {
			report.addFinding("warning", "H2-CLAUDE-001", "claude-code", rel, line,
				fmt.Sprintf("hook %s command contains suspicious pattern (%s)", label, pat.label), false)
		}
	}
	for _, pat := range secretPatterns {
		if pat.re.MatchString(cmd) {
			report.addFinding("warning", "H2-CLAUDE-001", "claude-code", rel, line,
				fmt.Sprintf("hook %s command contains possible inline secret (%s)", label, pat.label), false)
		}
	}
}

const maxHookScanDepth = 16

type suspiciousHookMatch struct {
	label    string
	command  string
	patLabel string
}

func checkHooksSuspiciousPatterns(rel, ide, ruleID, content string, obj map[string]json.RawMessage, report *AuditReport) {
	for _, m := range findSuspiciousHookCommands(obj) {
		report.addFinding("warning", ruleID, ide, rel, findLineForSubstring(content, m.command),
			fmt.Sprintf("hook %s command contains suspicious pattern (%s)", m.label, m.patLabel), false)
	}
}

func findSuspiciousHookCommands(obj map[string]json.RawMessage) []suspiciousHookMatch {
	var root any = obj
	if rawHooks, hasHooks := obj["hooks"]; hasHooks && !isJSONNull(rawHooks) {
		if hooksMap, err := parseJSONObject(string(rawHooks)); err == nil {
			root = hooksMap
		}
	}
	var matches []suspiciousHookMatch
	collectSuspiciousHookCommands(root, "", 0, &matches)
	return matches
}

func collectSuspiciousHookCommands(node any, path string, depth int, out *[]suspiciousHookMatch) {
	if depth > maxHookScanDepth || node == nil {
		return
	}
	switch v := node.(type) {
	case map[string]json.RawMessage:
		if rawCmd, hasCmd := v["command"]; hasCmd && !isJSONNull(rawCmd) {
			hookType, _ := jsonStringField(v, "type")
			hookType = strings.ToLower(strings.TrimSpace(hookType))
			if hookType == "" || hookType == "command" {
				var cmd string
				if err := json.Unmarshal(rawCmd, &cmd); err == nil {
					cmd = strings.TrimSpace(cmd)
				} else {
					var parts []string
					if err := json.Unmarshal(rawCmd, &parts); err == nil {
						cmd = strings.TrimSpace(strings.Join(parts, " "))
					}
				}
				if cmd != "" {
					label := path
					if label == "" {
						label = "root"
					}
					for _, pat := range suspiciousShellPatterns {
						if pat.re.MatchString(cmd) {
							*out = append(*out, suspiciousHookMatch{
								label:    label,
								command:  cmd,
								patLabel: pat.label,
							})
						}
					}
				}
			}
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			if k == "command" {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			nextPath := k
			if path != "" {
				nextPath = path + "." + k
			}
			collectSuspiciousHookCommands(v[k], nextPath, depth+1, out)
		}
	case json.RawMessage:
		if isJSONNull(v) {
			return
		}
		var subObj map[string]json.RawMessage
		if err := json.Unmarshal(v, &subObj); err == nil && subObj != nil {
			collectSuspiciousHookCommands(subObj, path, depth+1, out)
			return
		}
		var subArr []json.RawMessage
		if err := json.Unmarshal(v, &subArr); err == nil {
			for i, item := range subArr {
				collectSuspiciousHookCommands(item, fmt.Sprintf("%s[%d]", path, i), depth+1, out)
			}
		}
	}
}

func auditWindsurf(dir string, report *AuditReport) []ruleDoc {
	var docs []ruleDoc

	const legacyRel = ".windsurfrules"
	if content, exists, err := readAuditFileForIDE(dir, legacyRel, "windsurf", report); err != nil {
		report.addFinding("error", "H2-WINDSURF-001", "windsurf", legacyRel, 0, err.Error(), false)
	} else if exists {
		report.Stats.RuleCount++
		report.Stats.AlwaysOnChars += utf8.RuneCountInString(content)
		if lines := countLines(content); lines > maxSkillLines {
			report.addFinding("warning", "H2-WINDSURF-001", "windsurf", legacyRel, 0, fmt.Sprintf("%d lines exceeds recommended limit of %d", lines, maxSkillLines), false)
		}
		docs = append(docs, ruleDoc{IDE: "windsurf", Rel: legacyRel, Content: content, AlwaysOn: true})
	}

	for _, rel := range listFilesRecursiveBySuffix(dir, ".windsurf/rules", ".md", "windsurf", report) {
		content, exists, err := readAuditFileForIDE(dir, rel, "windsurf", report)
		if err != nil {
			report.addFinding("error", "H2-WINDSURF-001", "windsurf", rel, 0, err.Error(), false)
			continue
		}
		if !exists {
			continue
		}
		report.Stats.RuleCount++
		alwaysOn := true
		if startsWithFrontmatter(content) {
			if fm, ok := parseYAMLFrontmatter(content); ok {
				trigger := strings.ToLower(strings.TrimSpace(fm["trigger"]))
				if trigger != "" && trigger != "always_on" {
					alwaysOn = false
				}
			}
		}
		if alwaysOn {
			report.Stats.AlwaysOnChars += utf8.RuneCountInString(content)
		}
		if lines := countLines(content); lines > maxSkillLines {
			report.addFinding("warning", "H2-WINDSURF-001", "windsurf", rel, 0, fmt.Sprintf("%d lines exceeds recommended limit of %d", lines, maxSkillLines), false)
		}
		docs = append(docs, ruleDoc{IDE: "windsurf", Rel: rel, Content: content, AlwaysOn: alwaysOn})
	}

	return docs
}

func auditCopilot(dir string, report *AuditReport) []ruleDoc {
	var docs []ruleDoc

	const repoRel = ".github/copilot-instructions.md"
	if content, exists, err := readAuditFileForIDE(dir, repoRel, "copilot", report); err != nil {
		report.addFinding("error", "H2-COPILOT-001", "copilot", repoRel, 0, err.Error(), false)
	} else if exists {
		report.Stats.RuleCount++
		report.Stats.AlwaysOnChars += utf8.RuneCountInString(content)
		if lines := countLines(content); lines > maxSkillLines {
			report.addFinding("warning", "H2-COPILOT-001", "copilot", repoRel, 0, fmt.Sprintf("%d lines exceeds recommended limit of %d", lines, maxSkillLines), false)
		}
		docs = append(docs, ruleDoc{IDE: "copilot", Rel: repoRel, Content: content, AlwaysOn: true})
	}

	for _, rel := range listFilesRecursiveBySuffix(dir, ".github/instructions", ".instructions.md", "copilot", report) {
		content, exists, err := readAuditFileForIDE(dir, rel, "copilot", report)
		if err != nil {
			report.addFinding("error", "H2-COPILOT-001", "copilot", rel, 0, err.Error(), false)
			continue
		}
		if !exists {
			continue
		}
		report.Stats.RuleCount++
		alwaysOn := true
		if startsWithFrontmatter(content) {
			if fm, ok := parseYAMLFrontmatter(content); ok {
				applyTo := strings.TrimSpace(fm["applyTo"])
				if applyTo != "" && applyTo != "**" && applyTo != "*" {
					alwaysOn = false
				}
			}
		}
		if alwaysOn {
			report.Stats.AlwaysOnChars += utf8.RuneCountInString(content)
		}
		if lines := countLines(content); lines > maxSkillLines {
			report.addFinding("warning", "H2-COPILOT-001", "copilot", rel, 0, fmt.Sprintf("%d lines exceeds recommended limit of %d", lines, maxSkillLines), false)
		}
		docs = append(docs, ruleDoc{IDE: "copilot", Rel: rel, Content: content, AlwaysOn: alwaysOn})
	}

	const mcpRel = ".vscode/mcp.json"
	if content, exists, err := readAuditFileForIDE(dir, mcpRel, "copilot", report); err != nil {
		report.addFinding("error", "H2-COPILOT-MCP-001", "copilot", mcpRel, 0, err.Error(), false)
	} else if exists {
		report.Stats.MCPConfig = true
		auditIDEJSONMCP(mcpRel, "copilot", "H2-COPILOT-MCP-001", content, []string{"servers", "mcpServers"}, report)
	}

	return docs
}

type docOccurrence struct {
	ide  string
	file string
	line int
}

func checkDuplicateRuleBlocks(docs []ruleDoc, report *AuditReport) {
	byHash := map[string][]docOccurrence{}
	for _, doc := range docs {
		for _, p := range extractNormalizedParagraphs(doc.Content) {
			sum := sha256.Sum256([]byte(p.norm))
			hash := hex.EncodeToString(sum[:])
			byHash[hash] = append(byHash[hash], docOccurrence{
				ide:  doc.IDE,
				file: normalizeAuditRel(doc.Rel),
				line: p.line,
			})
		}
	}

	hashes := make([]string, 0, len(byHash))
	for h, occs := range byHash {
		seenFiles := map[string]bool{}
		for _, o := range occs {
			seenFiles[o.file] = true
		}
		if len(seenFiles) >= 2 {
			hashes = append(hashes, h)
		}
	}
	sort.Strings(hashes)

	for _, h := range hashes {
		occs := byHash[h]
		// Keep first occurrence per distinct file for stable, readable output.
		sort.Slice(occs, func(i, j int) bool {
			if occs[i].file != occs[j].file {
				return occs[i].file < occs[j].file
			}
			return occs[i].line < occs[j].line
		})
		var unique []docOccurrence
		seen := map[string]bool{}
		for _, o := range occs {
			if !seen[o.file] {
				seen[o.file] = true
				unique = append(unique, o)
			}
		}
		if len(unique) < 2 {
			continue
		}
		first := unique[0]
		second := unique[1]
		msg := fmt.Sprintf("duplicate rule block also appears in %s:%d (line %d here)", second.file, second.line, first.line)
		if len(unique) > 2 {
			msg = fmt.Sprintf("duplicate rule block appears in %d files (also %s:%d, line %d here)", len(unique), second.file, second.line, first.line)
		}
		report.addFinding("warning", "H2-DUP-001", first.ide, first.file, first.line, msg, false)
	}
}

type normalizedParagraph struct {
	norm string
	line int
}

func extractNormalizedParagraphs(content string) []normalizedParagraph {
	lines, startIdx := bodyLinesAfterFrontmatter(content)
	var out []normalizedParagraph
	var buf []string
	bufStart := 0
	inFence := false

	flush := func() {
		if len(buf) == 0 {
			return
		}
		norm := normalizeWhitespaceLower(strings.Join(buf, " "))
		if utf8.RuneCountInString(norm) >= minDupParagraphRunes {
			out = append(out, normalizedParagraph{norm: norm, line: bufStart})
		}
		buf = nil
	}

	for i := startIdx; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			flush()
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if trimmed == "" {
			flush()
			continue
		}
		if len(buf) == 0 {
			bufStart = i + 1
		}
		buf = append(buf, trimmed)
	}
	flush()
	return out
}

type directiveOccurrence struct {
	ide      string
	file     string
	line     int
	group    string
	polarity string
	target   string
}

func checkContradictingDirectives(docs []ruleDoc, report *AuditReport) {
	type key struct {
		group  string
		target string
	}
	positives := map[key][]directiveOccurrence{}
	negatives := map[key][]directiveOccurrence{}

	for _, doc := range docs {
		lines, startIdx := bodyLinesAfterFrontmatter(doc.Content)
		inFence := false
		for i := startIdx; i < len(lines); i++ {
			trimmed := strings.TrimSpace(lines[i])
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				inFence = !inFence
				continue
			}
			if inFence || trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ">") {
				continue
			}
			dir, ok := extractDirective(trimmed)
			if !ok {
				continue
			}
			dir.ide = doc.IDE
			dir.file = normalizeAuditRel(doc.Rel)
			dir.line = i + 1
			k := key{group: dir.group, target: dir.target}
			if dir.polarity == "positive" {
				positives[k] = append(positives[k], dir)
			} else {
				negatives[k] = append(negatives[k], dir)
			}
		}
	}

	var keys []key
	for k := range positives {
		if len(negatives[k]) > 0 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].group != keys[j].group {
			return keys[i].group < keys[j].group
		}
		return keys[i].target < keys[j].target
	})

	for _, k := range keys {
		posList := positives[k]
		negList := negatives[k]
		sort.Slice(posList, func(i, j int) bool {
			if posList[i].file != posList[j].file {
				return posList[i].file < posList[j].file
			}
			return posList[i].line < posList[j].line
		})
		sort.Slice(negList, func(i, j int) bool {
			if negList[i].file != negList[j].file {
				return negList[i].file < negList[j].file
			}
			return negList[i].line < negList[j].line
		})

		pos := posList[0]
		neg := negList[0]
		if pos.file == neg.file && pos.line == neg.line {
			continue
		}
		msg := fmt.Sprintf("contradicting directive on %q: positive at %s:%d vs negative at %s:%d",
			k.target, pos.file, pos.line, neg.file, neg.line)
		report.addFinding("warning", "H2-CONFLICT-001", pos.ide, pos.file, pos.line, msg, false)
	}
}

func extractDirective(line string) (directiveOccurrence, bool) {
	if reMetaExample.MatchString(line) {
		return directiveOccurrence{}, false
	}
	// Strip inline code spans so quoted examples do not trigger conflicts.
	cleaned := reInlineCode.ReplaceAllString(line, " ")
	cleaned = reListPrefix.ReplaceAllString(strings.TrimSpace(cleaned), "")
	cleaned = reEmphasisMarker.ReplaceAllString(cleaned, "")
	cleaned = normalizeWhitespaceLower(cleaned)
	if cleaned == "" {
		return directiveOccurrence{}, false
	}

	for _, pat := range directivePatterns {
		m := pat.re.FindStringSubmatch(cleaned)
		if len(m) < 2 {
			continue
		}
		target := m[1]
		if loc := reClauseStop.FindStringIndex(target); loc != nil {
			target = target[:loc[0]]
		}
		target = strings.Trim(strings.TrimSpace(target), ".,;:!?\"'()")
		n := utf8.RuneCountInString(target)
		if n < minDirectiveRunes || n > maxDirectiveRunes {
			return directiveOccurrence{}, false
		}
		return directiveOccurrence{
			group:    pat.group,
			polarity: pat.polarity,
			target:   target,
		}, true
	}
	return directiveOccurrence{}, false
}

func bodyLinesAfterFrontmatter(content string) (lines []string, startIdx int) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines = strings.Split(normalized, "\n")
	if len(lines) > 0 && strings.TrimRight(lines[0], " \t") == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimRight(lines[i], " \t") == "---" {
				return lines, i + 1
			}
		}
	}
	return lines, 0
}

func normalizeWhitespaceLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				inSpace = true
			}
			continue
		}
		if inSpace {
			b.WriteByte(' ')
			inSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func findLineForSubstring(content, sub string) int {
	if content == "" || sub == "" {
		return 0
	}
	idx := strings.Index(content, sub)
	if idx < 0 {
		return 0
	}
	return 1 + strings.Count(content[:idx], "\n")
}
