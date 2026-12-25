package tree

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// AuditStats summarizes the discovered components of an Antigravity harness.
type AuditStats struct {
	PluginJSON     bool `json:"plugin_json"`
	MCPConfig      bool `json:"mcp_config"`
	HooksJSON      bool `json:"hooks_json"`
	SkillCount     int  `json:"skill_count"`
	RuleCount      int  `json:"rule_count"`
	AgentCount     int  `json:"agent_count"`
	AlwaysOnChars  int  `json:"always_on_chars"`
	MCPServerCount int  `json:"mcp_server_count"`
}

// AuditReport holds the result of auditing a harness directory.
type AuditReport struct {
	Path                    string         `json:"path"`
	OK                      bool           `json:"ok"`
	IDEs                    []string       `json:"ides,omitempty"`
	Errors                  []string       `json:"errors"`
	Warnings                []string       `json:"warnings"`
	Findings                []AuditFinding `json:"findings,omitempty"`
	Stats                   AuditStats     `json:"stats"`
	EstimatedAlwaysOnTokens int            `json:"estimated_always_on_tokens,omitempty"`
}

var (
	utf8BOM            = []byte{0xef, 0xbb, 0xbf}
	reKebabName        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	reURLScheme        = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)
	knownPluginFields  = map[string]bool{
		"name":             true,
		"displayName":      true,
		"description":      true,
		"version":          true,
		"author":           true,
		"homepage":         true,
		"repository":       true,
		"logo":             true,
		"suggestedPrompts": true,
		"disabled":         true,
	}
	secretPatterns = []struct {
		label string
		re    *regexp.Regexp
	}{
		{label: "sk- API key", re: regexp.MustCompile(`sk-(?:proj|ant)-[A-Za-z0-9_-]{20,}`)},
		{label: "sk- API key", re: regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`)},
		{label: "AIza Google API key", re: regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`)},
		{label: "ghp_ GitHub token", re: regexp.MustCompile(`ghp_[A-Za-z0-9]{20,}`)},
		{label: "gho_/ghs_ GitHub token", re: regexp.MustCompile(`gh[os]_[A-Za-z0-9]{20,}`)},
		{label: "ghu_/ghr_ GitHub token", re: regexp.MustCompile(`gh[ur]_[A-Za-z0-9]{20,}`)},
		{label: "github_pat_ GitHub token", re: regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`)},
		{label: "AKIA AWS access key", re: regexp.MustCompile(`AKIA[0-9A-Z]{16}`)},
		{label: "ASIA AWS STS access key", re: regexp.MustCompile(`ASIA[0-9A-Z]{16}`)},
		{label: "JWT token", re: regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
		{label: "URL embedded credentials", re: regexp.MustCompile(`://[^/\s:@]+:[^/\s@]+@`)},
		{label: "private key header", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
		{label: "xox Slack token", re: regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`)},
		{label: "glpat- GitLab token", re: regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`)},
		{label: "hf_ HuggingFace token", re: regexp.MustCompile(`hf_[A-Za-z0-9]{20,}`)},
		{label: "sk_live_ Stripe key", re: regexp.MustCompile(`sk_live_[A-Za-z0-9]{20,}`)},
	}
)

const (
	maxSkillLines     = 300
	maxAlwaysOnChars  = 12000
	maxPrompts        = 3
	maxAuditFileBytes = 2 * 1024 * 1024
)

// AuditAntigravityHarness validates an Antigravity plugin or workspace harness directory.
func AuditAntigravityHarness(dir string) AuditReport {
	report := AuditReport{
		Path:     dir,
		Errors:   []string{},
		Warnings: []string{},
	}

	info, err := os.Stat(dir)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("directory %q does not exist or cannot be accessed: %v", dir, err))
		return report
	}
	if !info.IsDir() {
		report.Errors = append(report.Errors, fmt.Sprintf("path %q is not a directory", dir))
		return report
	}

	auditPluginJSON(dir, &report)
	auditMCPConfig(dir, &report)
	auditHooksJSON(dir, &report)
	auditSkills(dir, &report)
	auditAgents(dir, &report)
	auditRules(dir, &report)

	report.OK = len(report.Errors) == 0
	return report
}

func readAuditFile(dir, rel string, report *AuditReport) (string, bool, error) {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	lst, lerr := os.Lstat(full)
	if lerr != nil {
		if os.IsNotExist(lerr) {
			return "", false, nil
		}
		return "", false, lerr
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", true, fmt.Errorf("cannot resolve harness directory: %w", err)
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return "", true, fmt.Errorf("cannot resolve harness directory symlinks: %w", err)
	}
	realFull, err := filepath.EvalSymlinks(full)
	if err != nil {
		if lst.Mode()&os.ModeSymlink != 0 {
			return "", true, fmt.Errorf("symlink escapes harness directory or cannot be resolved: %w", err)
		}
		return "", true, fmt.Errorf("cannot resolve file symlinks: %w", err)
	}
	relCheck, err := filepath.Rel(realDir, realFull)
	if err != nil || relCheck == ".." || filepath.IsAbs(relCheck) || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return "", true, fmt.Errorf("symlink escapes harness directory")
	}

	st, err := os.Stat(realFull)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if st.IsDir() {
		return "", false, fmt.Errorf("expected file, found directory")
	}
	if !st.Mode().IsRegular() {
		return "", true, fmt.Errorf("expected regular file, got mode %s", st.Mode().Type())
	}
	if st.Size() > maxAuditFileBytes {
		return "", true, fmt.Errorf("file size %d exceeds limit of %d bytes", st.Size(), maxAuditFileBytes)
	}

	raw, err := os.ReadFile(realFull)
	if err != nil {
		return "", true, err
	}

	if bytes.HasPrefix(raw, utf8BOM) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("%s: contains UTF-8 BOM (stripped before parsing)", rel))
		raw = bytes.TrimPrefix(raw, utf8BOM)
	}

	content := string(raw)
	scanSecrets(rel, content, report)
	return content, true, nil
}

// StripBOMs finds and strips UTF-8 BOM prefixes from .json and .md files under
// dir (skipping symlinks and .git directories). It returns the slash-normalized
// relative paths of modified files.
func StripBOMs(dir string) ([]string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("path %q is not a directory", dir)
	}

	stripped := []string{}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		lower := strings.ToLower(d.Name())
		if !strings.HasSuffix(lower, ".json") && !strings.HasSuffix(lower, ".md") {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Size() > maxAuditFileBytes {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(data, utf8BOM) {
			return nil
		}
		if err := os.WriteFile(path, bytes.TrimPrefix(data, utf8BOM), fi.Mode().Perm()); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			rel = path
		}
		stripped = append(stripped, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(stripped)
	return stripped, nil
}

func scanSecrets(rel, content string, report *AuditReport) {
	for _, pat := range secretPatterns {
		if pat.re.MatchString(content) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: possible hardcoded secret detected (%s)", rel, pat.label))
		}
	}
}

func parseJSONObject(content string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("expected JSON object, got null")
	}
	return obj, nil
}

func auditPluginJSON(dir string, report *AuditReport) {
	const rel = "plugin.json"
	content, exists, err := readAuditFile(dir, rel, report)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", rel, err))
		return
	}
	if !exists {
		return
	}
	report.Stats.PluginJSON = true

	obj, err := parseJSONObject(content)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: invalid JSON object: %v", rel, err))
		return
	}

	name, ok := jsonStringField(obj, "name")
	if !ok || !reKebabName.MatchString(name) {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"name\" must be lowercase kebab-case matching %s", rel, reKebabName.String()))
	}

	desc, ok := jsonStringField(obj, "description")
	if !ok || strings.TrimSpace(desc) == "" {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"description\" must be a non-empty string", rel))
	}

	if rawLogo, hasLogo := obj["logo"]; hasLogo && !isJSONNull(rawLogo) {
		var logo string
		if err := json.Unmarshal(rawLogo, &logo); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" must be a string", rel))
		} else if strings.TrimSpace(logo) != "" {
			validatePluginLogo(dir, rel, logo, report)
		}
	}

	if rawPrompts, hasPrompts := obj["suggestedPrompts"]; hasPrompts && !isJSONNull(rawPrompts) {
		var prompts []json.RawMessage
		if err := json.Unmarshal(rawPrompts, &prompts); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"suggestedPrompts\" must be an array", rel))
		} else if len(prompts) > maxPrompts {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: \"suggestedPrompts\" has %d items (max recommended is %d)", rel, len(prompts), maxPrompts))
		}
	}

	var unknown []string
	for k := range obj {
		if !knownPluginFields[k] {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		report.Warnings = append(report.Warnings, fmt.Sprintf("%s: unknown top-level field %q", rel, k))
	}
}

func validatePluginLogo(dir, rel, logo string, report *AuditReport) {
	if strings.ContainsRune(logo, 0) {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" must not contain null bytes", rel))
		return
	}
	lower := strings.ToLower(logo)
	if reURLScheme.MatchString(logo) || strings.HasPrefix(lower, "data:") {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" must be a relative file path, not a URL (%q)", rel, logo))
		return
	}
	if filepath.IsAbs(logo) || filepath.VolumeName(logo) != "" || strings.HasPrefix(logo, "/") || strings.HasPrefix(logo, `\`) {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" must be a relative path (%q)", rel, logo))
		return
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: cannot resolve harness directory: %v", rel, err))
		return
	}
	target := filepath.Join(absDir, filepath.FromSlash(logo))
	relCheck, err := filepath.Rel(absDir, target)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" escapes harness directory (%q)", rel, logo))
		return
	}

	st, err := os.Stat(target)
	if err != nil || st.IsDir() {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" path %q does not exist on disk", rel, logo))
		return
	}

	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: cannot resolve harness directory symlinks: %v", rel, err))
		return
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" path %q cannot be resolved: %v", rel, logo, err))
		return
	}
	realRel, err := filepath.Rel(realDir, realTarget)
	if err != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: field \"logo\" symlink escapes harness directory (%q)", rel, logo))
	}
}

func auditMCPConfig(dir string, report *AuditReport) {
	const rel = "mcp_config.json"
	content, exists, err := readAuditFile(dir, rel, report)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", rel, err))
		return
	}
	if !exists {
		return
	}
	report.Stats.MCPConfig = true

	obj, err := parseJSONObject(content)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: invalid JSON object: %v", rel, err))
		return
	}

	rawServers, ok := obj["mcpServers"]
	if !ok {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: missing required \"mcpServers\" map", rel))
		return
	}
	servers, err := parseJSONObject(string(rawServers))
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: \"mcpServers\" must be a JSON object: %v", rel, err))
		return
	}
	report.Stats.MCPServerCount = len(servers)

	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		srv, err := parseJSONObject(string(servers[name]))
		if err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q must be a JSON object: %v", rel, name, err))
			continue
		}

		cmd, _ := jsonStringField(srv, "command")
		cmd = strings.TrimSpace(cmd)
		urlVal, _ := jsonStringField(srv, "url")
		urlVal = strings.TrimSpace(urlVal)
		serverURL, _ := jsonStringField(srv, "serverUrl")
		serverURL = strings.TrimSpace(serverURL)

		if rawArgs, hasArgs := srv["args"]; hasArgs && !isJSONNull(rawArgs) {
			var rawItems []json.RawMessage
			valid := json.Unmarshal(rawArgs, &rawItems) == nil
			if valid {
				for _, item := range rawItems {
					if isJSONNull(item) {
						valid = false
						break
					}
					var s string
					if err := json.Unmarshal(item, &s); err != nil {
						valid = false
						break
					}
				}
			}
			if !valid {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q field \"args\" must be an array of strings", rel, name))
			}
		}

		if rawEnv, hasEnv := srv["env"]; hasEnv && !isJSONNull(rawEnv) {
			rawMap, err := parseJSONObject(string(rawEnv))
			valid := err == nil
			if valid {
				for _, v := range rawMap {
					if isJSONNull(v) {
						valid = false
						break
					}
					var s string
					if err := json.Unmarshal(v, &s); err != nil {
						valid = false
						break
					}
				}
			}
			if !valid {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q field \"env\" must be an object mapping strings to strings", rel, name))
			}
		}

		endpoint := urlVal
		if endpoint == "" {
			endpoint = serverURL
		}

		if cmd != "" && endpoint != "" {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: server %q defines both \"command\" and \"url\"/\"serverUrl\"", rel, name))
		}

		if cmd != "" {
			if warning, err := checkMCPCommand(dir, cmd); warning != "" {
				report.Warnings = append(report.Warnings, fmt.Sprintf("%s: server %q %s", rel, name, warning))
				if err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q command %q not found: %v", rel, name, cmd, err))
				}
			} else if err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q command %q not found: %v", rel, name, cmd, err))
			}
			if endpoint == "" {
				continue
			}
		}

		if endpoint == "" {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q requires either non-empty \"command\" or \"url\"/\"serverUrl\"", rel, name))
			continue
		}
		seenEndpoints := map[string]bool{}
		for _, ep := range []string{urlVal, serverURL} {
			if ep == "" || seenEndpoints[ep] {
				continue
			}
			seenEndpoints[ep] = true
			lower := strings.ToLower(ep)
			if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q url %q must start with http:// or https://", rel, name, ep))
				continue
			}
			parsed, err := url.Parse(ep)
			if err != nil || parsed.Host == "" {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: server %q url %q must have a valid non-empty host", rel, name, ep))
				continue
			}
			if isCleartextNonLoopbackHTTP(parsed) {
				report.Warnings = append(report.Warnings, fmt.Sprintf("%s: server %q uses cleartext non-loopback HTTP URL %q (prefer https://)", rel, name, parsed.Redacted()))
			}
		}
	}
}

func isCleartextNonLoopbackHTTP(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	return !isLoopbackHostname(u.Hostname())
}

func isLoopbackHostname(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func checkMCPCommand(dir, cmd string) (string, error) {
	if filepath.IsAbs(cmd) || strings.ContainsAny(cmd, `/\`) || strings.HasPrefix(cmd, ".") {
		var warning string
		candidate := cmd
		if !filepath.IsAbs(cmd) {
			candidate = filepath.Join(dir, filepath.FromSlash(cmd))
			absDir, dirErr := filepath.Abs(dir)
			absCandidate, candErr := filepath.Abs(candidate)
			if dirErr == nil && candErr == nil {
				if relCheck, relErr := filepath.Rel(absDir, absCandidate); relErr == nil && (relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator))) {
					warning = fmt.Sprintf("relative command %q escapes harness directory", cmd)
				}
			}
		}
		st, err := os.Stat(candidate)
		if err != nil {
			return warning, err
		}
		if st.IsDir() {
			return warning, fmt.Errorf("path is a directory")
		}
		return warning, nil
	}
	_, err := exec.LookPath(cmd)
	return "", err
}

func auditHooksJSON(dir string, report *AuditReport) {
	const rel = "hooks.json"
	content, exists, err := readAuditFile(dir, rel, report)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", rel, err))
		return
	}
	if !exists {
		return
	}
	report.Stats.HooksJSON = true

	obj, err := parseJSONObject(content)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: invalid JSON object: %v", rel, err))
		return
	}
	for _, m := range findSuspiciousHookCommands(obj) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("%s: hook %s command contains suspicious pattern (%s)", rel, m.label, m.patLabel))
	}
}

func auditSkills(dir string, report *AuditReport) {
	roots := []string{"skills", ".agents/skills"}
	seenNames := map[string]string{}

	for _, root := range roots {
		ok, err := safeDirWithin(dir, root)
		if err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", root, err))
			continue
		}
		if !ok {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(root)))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			report.Errors = append(report.Errors, fmt.Sprintf("%s: cannot read directory: %v", root, err))
			continue
		}

		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

		for _, entry := range entries {
			folderName := entry.Name()
			subRoot := root + "/" + folderName
			if entry.Type()&os.ModeSymlink != 0 {
				subOK, subErr := safeDirWithin(dir, subRoot)
				if subErr != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", subRoot, subErr))
					continue
				}
				if !subOK {
					continue
				}
			} else if !entry.IsDir() {
				continue
			}
			rel := subRoot + "/SKILL.md"
			content, exists, err := readAuditFile(dir, rel, report)
			if err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", rel, err))
				continue
			}
			if !exists {
				continue
			}

			report.Stats.SkillCount++

			if lines := countLines(content); lines > maxSkillLines {
				report.Warnings = append(report.Warnings, fmt.Sprintf("%s: %d lines exceeds recommended limit of %d", rel, lines, maxSkillLines))
			}

			fm, ok := parseYAMLFrontmatter(content)
			if !ok {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: missing or unclosed YAML frontmatter (--- ... ---)", rel))
				continue
			}

			name := strings.TrimSpace(fm["name"])
			if !reKebabName.MatchString(name) {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: frontmatter \"name\" (%q) must be lowercase kebab-case matching %s", rel, name, reKebabName.String()))
			} else {
				if prev, dup := seenNames[name]; dup {
					report.Errors = append(report.Errors, fmt.Sprintf("%s: duplicate skill name %q (already defined in %s)", rel, name, prev))
				} else {
					seenNames[name] = rel
				}
				if folderName != name {
					report.Warnings = append(report.Warnings, fmt.Sprintf("%s: folder name %q differs from frontmatter name %q", rel, folderName, name))
				}
			}

			desc := strings.TrimSpace(fm["description"])
			if desc == "" {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: frontmatter \"description\" must be non-empty", rel))
			}
		}
	}
}

func auditAgents(dir string, report *AuditReport) {
	roots := []string{"agents", ".agents/agents"}
	for _, root := range roots {
		for _, rel := range listMarkdownFiles(dir, root, report) {
			if _, exists, err := readAuditFile(dir, rel, report); err != nil {
				report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", rel, err))
				continue
			} else if !exists {
				continue
			}
			report.Stats.AgentCount++
		}
	}
}

func auditRules(dir string, report *AuditReport) {
	auditRulesCollect(dir, report, true)
}

func auditRulesCollect(dir string, report *AuditReport, checkBudget bool) []ruleDoc {
	var ruleFiles []string
	ruleFiles = append(ruleFiles, "AGENTS.md", "GEMINI.md")
	ruleFiles = append(ruleFiles, listMarkdownFiles(dir, "rules", report)...)
	ruleFiles = append(ruleFiles, listMarkdownFiles(dir, ".agents/rules", report)...)

	var docs []ruleDoc
	for _, rel := range ruleFiles {
		content, exists, err := readAuditFile(dir, rel, report)
		if err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", rel, err))
			continue
		}
		if !exists {
			continue
		}

		report.Stats.RuleCount++
		hasFM := startsWithFrontmatter(content)
		alwaysOn := true
		if hasFM {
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
		docs = append(docs, ruleDoc{
			IDE:      "antigravity",
			Rel:      rel,
			Content:  content,
			AlwaysOn: alwaysOn,
		})

		if report.Stats.PluginJSON && rel == "rules/AGENTS.md" && hasFM {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s: plugin rules/AGENTS.md should be plain markdown with no YAML frontmatter", rel))
		}
	}

	if checkBudget && report.Stats.AlwaysOnChars > maxAlwaysOnChars {
		report.Warnings = append(report.Warnings, fmt.Sprintf("always-on rules total %d characters (exceeds recommended limit of %d)", report.Stats.AlwaysOnChars, maxAlwaysOnChars))
	}
	return docs
}

func listMarkdownFiles(dir, root string, report *AuditReport) []string {
	ok, err := safeDirWithin(dir, root)
	if err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", root, err))
		return nil
	}
	if !ok {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(root)))
	if err != nil {
		if !os.IsNotExist(err) {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: cannot read directory: %v", root, err))
		}
		return nil
	}

	var out []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			out = append(out, root+"/"+entry.Name())
		}
	}
	sort.Strings(out)
	return out
}

func startsWithFrontmatter(content string) bool {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	firstLine, _, _ := strings.Cut(normalized, "\n")
	return strings.TrimRight(firstLine, " \t") == "---"
}

func parseYAMLFrontmatter(content string) (map[string]string, bool) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---") {
		return nil, false
	}

	lines := strings.Split(normalized, "\n")
	if strings.TrimRight(lines[0], " \t") != "---" {
		return nil, false
	}

	endIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == "---" {
			endIdx = i
			break
		}
	}
	if endIdx == -1 {
		return nil, false
	}

	fields := map[string]string{}
	for i := 1; i < endIdx; i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		val := strings.TrimSpace(line[colon+1:])

		if isYAMLBlockScalar(val) {
			var block []string
			for j := i + 1; j < endIdx; j++ {
				next := lines[j]
				if strings.TrimSpace(next) == "" {
					block = append(block, "")
					continue
				}
				if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
					break
				}
				block = append(block, strings.TrimSpace(next))
				i = j
			}
			isLiteral := strings.HasPrefix(val, "|")
			sep := " "
			if isLiteral {
				sep = "\n"
			}
			joined := strings.Join(block, sep)
			switch val {
			case "|-":
				fields[key] = strings.TrimRight(joined, "\n")
			case "|+":
				fields[key] = joined
			case "|":
				t := strings.TrimRight(joined, "\n")
				if t != "" {
					fields[key] = t + "\n"
				} else {
					fields[key] = ""
				}
			default:
				fields[key] = strings.TrimSpace(joined)
			}
			continue
		}

		fields[key] = unquoteYAMLValue(val)
	}
	return fields, true
}

func isYAMLBlockScalar(v string) bool {
	switch v {
	case "|", "|-", "|+", ">", ">-", ">+":
		return true
	default:
		return false
	}
}

func isEmptyOrYAMLComment(s string) bool {
	trimmed := strings.TrimSpace(s)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

func unquoteYAMLValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if v[0] == '"' {
		var b strings.Builder
		for i := 1; i < len(v); i++ {
			c := v[i]
			if c == '\\' && i+1 < len(v) {
				i++
				switch v[i] {
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				case 'r':
					b.WriteByte('\r')
				default:
					b.WriteByte('\\')
					b.WriteByte(v[i])
				}
				continue
			}
			if c == '"' {
				if isEmptyOrYAMLComment(v[i+1:]) {
					return b.String()
				}
				break
			}
			b.WriteByte(c)
		}
		return v
	}
	if v[0] == '\'' {
		var b strings.Builder
		for i := 1; i < len(v); i++ {
			if v[i] == '\'' {
				if i+1 < len(v) && v[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				if isEmptyOrYAMLComment(v[i+1:]) {
					return b.String()
				}
				break
			}
			b.WriteByte(v[i])
		}
		return v
	}
	for i := 0; i < len(v); i++ {
		if v[i] == '#' && (i == 0 || v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func countLines(content string) int {
	if content == "" {
		return 0
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	n := strings.Count(normalized, "\n") + 1
	if strings.HasSuffix(normalized, "\n") {
		n--
	}
	return n
}

func jsonStringField(obj map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := obj[key]
	if !ok || isJSONNull(raw) {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
