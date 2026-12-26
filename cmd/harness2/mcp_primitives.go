package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
)

const (
	resourceURIExpIndex  = "harness2://experience/index"
	resourceURIExpStats  = "harness2://experience/stats"
	resourceURIPlugins   = "harness2://plugins"
	resourcePrefixExpDom = "harness2://experience/"
	resourceTmplExpDom   = "harness2://experience/{domain}"

	mcpCompletionMaxValues = 100
	mcpLogLevelDisabled    = int32(-1)
)

// mcpLogLevels maps RFC 5424 MCP log level names to ascending severity order.
var mcpLogLevels = map[string]int32{
	"debug":     0,
	"info":      1,
	"notice":    2,
	"warning":   3,
	"error":     4,
	"critical":  5,
	"alert":     6,
	"emergency": 7,
}

func parseMCPLogLevel(params json.RawMessage) (int32, int, string) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, -32602, "invalid params: expected object with level"
	}
	var p struct {
		Level *string `json:"level"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return 0, -32602, "invalid params: " + err.Error()
	}
	if p.Level == nil {
		return 0, -32602, "invalid params: missing level"
	}
	lvlName := strings.TrimSpace(*p.Level)
	lvl, ok := mcpLogLevels[lvlName]
	if !ok {
		return 0, -32602, fmt.Sprintf("invalid params: unknown log level %q", *p.Level)
	}
	return lvl, 0, ""
}

func mcpCompletionComplete(params json.RawMessage) (map[string]any, int, string) {
	return mcpCompletionCompleteCached(params, nil)
}

func mcpCompletionCompleteCached(params json.RawMessage, cache *completionCache) (map[string]any, int, string) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, -32602, "invalid params: expected object with ref and argument"
	}
	var p struct {
		Ref *struct {
			Type string `json:"type"`
			Name string `json:"name"`
			URI  string `json:"uri"`
		} `json:"ref"`
		Argument *struct {
			Name  string  `json:"name"`
			Value *string `json:"value"`
		} `json:"argument"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return nil, -32602, "invalid params: " + err.Error()
	}
	if p.Ref == nil || p.Argument == nil {
		return nil, -32602, "invalid params: ref and argument are required"
	}
	refType := strings.TrimSpace(p.Ref.Type)
	argName := strings.TrimSpace(p.Argument.Name)
	if refType == "" || argName == "" || p.Argument.Value == nil {
		return nil, -32602, "invalid params: ref.type, argument.name, and string argument.value are required"
	}
	prefix := strings.ToLower(strings.TrimSpace(*p.Argument.Value))

	domainsList, projectsList := cache.lists()
	var candidates []string
	switch refType {
	case "ref/prompt":
		promptName := strings.TrimSpace(p.Ref.Name)
		if promptName == "" {
			return nil, -32602, "invalid params: ref/prompt requires name"
		}
		switch promptName {
		case "harness2_recall", "harness2_distill":
			switch argName {
			case "domain":
				candidates = domainsList
			case "project":
				candidates = projectsList
			}
		case "harness2_evolve":
			if argName == "domain" {
				candidates = domainsList
			}
		}

	case "ref/resource":
		uri := strings.TrimSpace(p.Ref.URI)
		if uri == "" {
			return nil, -32602, "invalid params: ref/resource requires uri"
		}
		if uri == resourceTmplExpDom && argName == "domain" {
			candidates = domainsList
		}

	default:
		return nil, -32602, fmt.Sprintf("invalid params: unknown ref.type %q", p.Ref.Type)
	}

	seen := make(map[string]struct{}, len(candidates))
	matches := make([]string, 0, len(candidates))
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(c), prefix) {
			continue
		}
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		matches = append(matches, c)
	}
	sort.Strings(matches)
	total := len(matches)
	hasMore := false
	if len(matches) > mcpCompletionMaxValues {
		matches = matches[:mcpCompletionMaxValues]
		hasMore = true
	}
	return map[string]any{
		"completion": map[string]any{
			"values":  matches,
			"total":   total,
			"hasMore": hasMore,
		},
	}, 0, ""
}

func completionDomains() []string {
	domains, err := expStore().ListDomains()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		out = append(out, d.Domain)
	}
	return out
}

func completionProjects() []string {
	stats, err := expStore().Stats()
	if err != nil || len(stats.Projects) == 0 {
		return nil
	}
	out := make([]string, 0, len(stats.Projects))
	for proj := range stats.Projects {
		out = append(out, proj)
	}
	return out
}

// toolAnnotations constructs standard MCP ToolAnnotations metadata.
func toolAnnotations(title string, readOnly, destructive, idempotent, openWorld bool) map[string]any {
	return map[string]any{
		"title":           title,
		"readOnlyHint":    readOnly,
		"destructiveHint": destructive,
		"idempotentHint":  idempotent,
		"openWorldHint":   openWorld,
	}
}

func mcpPromptsList() []map[string]any {
	return []map[string]any{
		{
			"name":        "harness2_recall",
			"description": "Recall relevant verified lessons from the Experience Library using hybrid BM25F+Trigram RRF+ACT-R search.",
			"arguments": []map[string]any{
				{
					"name":        "topic",
					"description": "Problem, symptom, error text, or keyword to recall",
					"required":    true,
				},
				{
					"name":        "project",
					"description": "Optional project scope filter",
					"required":    false,
				},
				{
					"name":        "domain",
					"description": "Optional domain filter",
					"required":    false,
				},
			},
		},
		{
			"name":        "harness2_distill",
			"description": "Distill a verified root cause and fix into an atomic cue/lesson/evidence experience record.",
			"arguments": []map[string]any{
				{
					"name":        "domain",
					"description": "Target Experience Library domain name",
					"required":    true,
				},
				{
					"name":        "project",
					"description": "Optional project name",
					"required":    false,
				},
				{
					"name":        "summary",
					"description": "Optional brief summary of the root cause, fix, and verification evidence",
					"required":    false,
				},
			},
		},
		{
			"name":        "harness2_evolve",
			"description": "Run the 5-step Harness² Contrastive Evolution Loop (Audit & Recall -> Diagnose -> Propose -> Probe -> Distill).",
			"arguments": []map[string]any{
				{
					"name":        "path",
					"description": "Optional Antigravity plugin or workspace harness directory path",
					"required":    false,
				},
				{
					"name":        "domain",
					"description": "Optional experience domain to consult and update",
					"required":    false,
				},
			},
		},
	}
}

func mcpPromptsGet(params json.RawMessage) (map[string]any, int, string) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, -32602, "invalid params: expected object with prompt name"
	}
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return nil, -32602, "invalid params: " + err.Error()
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, -32602, "invalid params: missing prompt name"
	}

	rawArgs := map[string]any{}
	argBytes := bytes.TrimSpace(p.Arguments)
	if len(argBytes) > 0 && !bytes.Equal(argBytes, []byte("null")) {
		if argBytes[0] != '{' {
			return nil, -32602, "invalid params: arguments must be an object"
		}
		if err := json.Unmarshal(argBytes, &rawArgs); err != nil {
			return nil, -32602, "invalid params: malformed arguments: " + err.Error()
		}
	}

	argStr := func(key string) (string, error) {
		val, err := mcpStr(rawArgs, key, "")
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(val), nil
	}

	var desc, text string
	switch name {
	case "harness2_recall":
		topic, err := argStr("topic")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}
		if topic == "" {
			return nil, -32602, "invalid params: missing required argument \"topic\""
		}
		project, err := argStr("project")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}
		domain, err := argStr("domain")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}

		args := []string{fmt.Sprintf("query=%q", topic), "compact=true"}
		if project != "" {
			args = append(args, fmt.Sprintf("project=%q", project))
		}
		if domain != "" {
			args = append(args, fmt.Sprintf("domain=%q", domain))
		}
		desc = "Recall relevant verified lessons from the Experience Library."
		text = fmt.Sprintf(
			"Recall prior verified experience before acting on %q.\n\n"+
				"1. Call `harness2_exp_search(%s)` (uses hybrid BM25F + Trigram RRF + ACT-R ranking).\n"+
				"2. Scan the compact hits (`cue`, `lesson`, `confidence`, `score`) and call `harness2_exp_get(domain=..., id=...)` on every relevant hit to inspect full `evidence`, `edits`, and `links`.\n"+
				"3. If a recalled lesson helps solve the task, call `harness2_exp_feedback(domain=..., id=..., outcome=\"helpful\")`; if outdated or contradicted, call `outcome=\"stale\"` with a brief `note`.\n"+
				"4. Summarize which prior lessons apply and any gaps worth checking.",
			topic, strings.Join(args, ", "),
		)

	case "harness2_distill":
		domain, err := argStr("domain")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}
		if domain == "" {
			return nil, -32602, "invalid params: missing required argument \"domain\""
		}
		project, err := argStr("project")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}
		summary, err := argStr("summary")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}

		extras := []string{fmt.Sprintf("domain=%q", domain)}
		if project != "" {
			extras = append(extras, fmt.Sprintf("project=%q", project))
		}
		summaryLine := ""
		if summary != "" {
			summaryLine = fmt.Sprintf("\nContext summary:\n%s\n", summary)
		}
		desc = "Distill a verified lesson into an atomic Experience Library record."
		text = fmt.Sprintf(
			"Distill what was verified into the Experience Library (%s).%s\n"+
				"Rules:\n"+
				"- Enforce 1 root cause = 1 atomic record (split unrelated lessons into separate calls).\n"+
				"- Never include API keys, tokens, passwords, or private keys.\n"+
				"- Provide concrete verification in `evidence` (command, test name, or observed output).\n\n"+
				"Steps:\n"+
				"1. Call `harness2_exp_add(%s, cue=..., lesson=..., evidence=..., confidence=\"high\"|\"medium\"|\"low\", tags=[...], links=[...])`.\n"+
				"2. Inspect `upserted` and `similar_hints` in the response. If a near-duplicate already exists in the same or another domain, update the existing record ID or consolidate with `harness2_exp_merge`.\n"+
				"3. Report the saved record `id`, `domain`, and whether it was newly created or upserted.",
			strings.Join(extras, ", "), summaryLine, strings.Join(extras, ", "),
		)

	case "harness2_evolve":
		path, err := argStr("path")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}
		domain, err := argStr("domain")
		if err != nil {
			return nil, -32602, "invalid params: " + err.Error()
		}

		auditCall := "harness2_audit_harness()"
		if path != "" {
			auditCall = fmt.Sprintf("harness2_audit_harness(path=%q)", path)
		}
		searchCall := "harness2_exp_search(query=\"<failure or goal>\", compact=true)"
		if domain != "" {
			searchCall = fmt.Sprintf("harness2_exp_search(query=\"<failure or goal>\", domain=%q, compact=true)", domain)
		}
		desc = "Execute the 5-step Harness² Contrastive Evolution Loop."
		text = fmt.Sprintf(
			"Run the 5-step Harness² Contrastive Evolution Loop:\n\n"+
				"1. **Audit & Recall**: Run `%s` and `%s` (then `harness2_exp_get` on relevant hits). Check `harness2://experience/stats` or `harness2_exp_stats` if you need a store overview.\n"+
				"2. **Diagnose**: Contrast the observed failure or hygiene gap against the desired behavior; isolate one concrete root cause.\n"+
				"3. **Propose**: Formulate the smallest reversible edit to skills, rules, hooks, plugins, or code that addresses that root cause.\n"+
				"4. **Probe**: Execute a deterministic check, test, dry-run, or re-audit to verify the improvement (use `harness2_plugin_doctor` / `harness2_plugin_reload` if plugin manifests changed).\n"+
				"5. **Distill**: Persist the verified cue/lesson/evidence via `harness2_exp_add` (inspecting `similar_hints`), and record `harness2_exp_feedback` on any prior lesson you relied upon.",
			auditCall, searchCall,
		)

	default:
		return nil, -32602, "unknown prompt: " + name
	}

	return map[string]any{
		"description": desc,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": map[string]any{
					"type": "text",
					"text": text,
				},
			},
		},
	}, 0, ""
}

func mcpResourcesList() (map[string]any, int, string) {
	resources := []map[string]any{
		{
			"uri":         resourceURIExpIndex,
			"name":        "experience-index",
			"title":       "Experience Library Index",
			"description": "Rendered Markdown overview of all domains, counts, projects, and top cues.",
			"mimeType":    "text/markdown",
		},
		{
			"uri":         resourceURIExpStats,
			"name":        "experience-stats",
			"title":       "Experience Library Stats",
			"description": "Aggregate JSON statistics for the Experience Library.",
			"mimeType":    "application/json",
		},
		{
			"uri":         resourceURIPlugins,
			"name":        "plugins",
			"title":       "Loaded Plugins",
			"description": "JSON list of loaded builtin and external MCP plugins.",
			"mimeType":    "application/json",
		},
	}

	domains, err := expStore().ListDomains()
	if err != nil {
		return nil, -32603, "listing experience domains: " + err.Error()
	}
	for _, d := range domains {
		uriPath := url.PathEscape(d.Domain)
		resources = append(resources, map[string]any{
			"uri":         resourcePrefixExpDom + uriPath,
			"name":        "experience-" + d.Domain,
			"title":       "Experience Domain: " + d.Domain,
			"description": fmt.Sprintf("%d verified record(s) in domain %q.", d.Count, d.Domain),
			"mimeType":    "text/markdown",
		})
	}
	return map[string]any{"resources": resources}, 0, ""
}

func mcpResourceTemplatesList() []map[string]any {
	return []map[string]any{
		{
			"uriTemplate": "harness2://experience/{domain}",
			"name":        "experience-domain",
			"title":       "Experience Domain",
			"description": "Rendered Markdown view of all verified lessons in one Experience Library domain.",
			"mimeType":    "text/markdown",
		},
	}
}

func redactPluginManifests(in []plugin.Manifest) []plugin.Manifest {
	if in == nil {
		return []plugin.Manifest{}
	}
	out := make([]plugin.Manifest, len(in))
	for i, m := range in {
		out[i] = m
		if len(m.Args) > 0 {
			out[i].Args = append([]string(nil), m.Args...)
		}
		if len(m.Hooks) > 0 {
			out[i].Hooks = append([]string(nil), m.Hooks...)
		}
		if len(m.Config) > 0 {
			redacted := make(map[string]any, len(m.Config))
			for k := range m.Config {
				redacted[k] = "<redacted>"
			}
			out[i].Config = redacted
		} else {
			out[i].Config = nil
		}
	}
	return out
}

func mcpResourcesRead(reg *plugin.Registry, params json.RawMessage) (map[string]any, int, string) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, -32602, "invalid params: expected object with uri"
	}
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return nil, -32602, "invalid params: " + err.Error()
	}
	uri := strings.TrimSpace(p.URI)
	if uri == "" {
		return nil, -32602, "invalid params: missing resource uri"
	}
	if strings.ContainsRune(uri, 0) {
		return nil, -32602, "invalid resource uri: contains null byte"
	}

	var mimeType, text string
	switch uri {
	case resourceURIExpIndex:
		stats, err := expStore().Stats()
		if err != nil {
			return nil, -32603, "reading experience index: " + err.Error()
		}
		mimeType = "text/markdown"
		text = renderResourceIndexMD(stats)

	case resourceURIExpStats:
		stats, err := expStore().Stats()
		if err != nil {
			return nil, -32603, "reading experience stats: " + err.Error()
		}
		data, err := json.MarshalIndent(stats, "", "  ")
		if err != nil {
			return nil, -32603, "encoding experience stats: " + err.Error()
		}
		mimeType = "application/json"
		text = string(data)

	case resourceURIPlugins:
		manifests := []plugin.Manifest{}
		if reg != nil {
			manifests = redactPluginManifests(reg.List())
		}
		data, err := json.MarshalIndent(manifests, "", "  ")
		if err != nil {
			return nil, -32603, "encoding plugin list: " + err.Error()
		}
		mimeType = "application/json"
		text = string(data)

	default:
		if !strings.HasPrefix(uri, resourcePrefixExpDom) {
			return nil, -32602, "unknown resource uri: " + uri
		}
		rawDomain := strings.TrimPrefix(uri, resourcePrefixExpDom)
		domain, err := validateResourceDomain(rawDomain)
		if err != nil {
			return nil, -32602, fmt.Sprintf("invalid resource uri %q: %v", uri, err)
		}
		records, err := expStore().ListDomain(domain)
		if err != nil {
			return nil, -32602, fmt.Sprintf("invalid resource uri %q: %v", uri, err)
		}
		if len(records) == 0 {
			return nil, -32602, "unknown experience domain resource: " + uri
		}
		displayDomain := records[0].Domain
		if strings.TrimSpace(displayDomain) == "" {
			displayDomain = domain
		}
		mimeType = "text/markdown"
		text = renderResourceDomainMD(displayDomain, records)
	}

	return map[string]any{
		"contents": []map[string]any{
			{
				"uri":      uri,
				"mimeType": mimeType,
				"text":     text,
			},
		},
	}, 0, ""
}

func validateResourceDomain(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("empty domain")
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsAny(raw, `\?#`) || strings.Contains(raw, "..") {
		return "", fmt.Errorf("unsafe path component")
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return "", fmt.Errorf("malformed uri escape: %w", err)
	}
	if decoded == "" || strings.ContainsRune(decoded, 0) || strings.ContainsAny(decoded, `\?#`) || strings.Contains(decoded, "..") {
		return "", fmt.Errorf("unsafe path component")
	}
	if strings.HasPrefix(decoded, "/") || decoded == "." {
		return "", fmt.Errorf("unsafe path component")
	}
	for _, seg := range strings.Split(decoded, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("unsafe path segment")
		}
	}
	return decoded, nil
}

func singleLineMD(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

func renderResourceIndexMD(stats exp.StoreStats) string {
	var out strings.Builder
	out.WriteString("# Experience Library Index\n\n")
	out.WriteString(fmt.Sprintf("- domains: %d\n", stats.DomainCount))
	out.WriteString(fmt.Sprintf("- records: %d\n", stats.TotalRecords))
	if stats.TotalHits > 0 || stats.TotalHelpful > 0 || stats.TotalStale > 0 {
		out.WriteString(fmt.Sprintf("- stats: hits=%d, helpful=%d, stale=%d\n", stats.TotalHits, stats.TotalHelpful, stats.TotalStale))
	}
	if len(stats.Projects) > 0 {
		projects := make([]string, 0, len(stats.Projects))
		for p := range stats.Projects {
			projects = append(projects, singleLineMD(p))
		}
		sort.Strings(projects)
		out.WriteString(fmt.Sprintf("- projects: %s\n", strings.Join(projects, ", ")))
	}
	out.WriteString("\n")
	if len(stats.Domains) == 0 {
		out.WriteString("_(empty — no experience records yet)_\n")
		return out.String()
	}
	for _, d := range stats.Domains {
		out.WriteString("## ")
		out.WriteString(singleLineMD(d.Domain))
		out.WriteString("\n\n")
		out.WriteString(fmt.Sprintf("- records: %d\n", d.Count))
		out.WriteString(fmt.Sprintf("- updated_at: %s\n", d.UpdatedAt))
		out.WriteString(fmt.Sprintf("- resource: `%s%s`\n", resourcePrefixExpDom, url.PathEscape(d.Domain)))
		if len(d.TopCues) > 0 {
			out.WriteString("- top_cues:\n")
			for _, cue := range d.TopCues {
				out.WriteString("  - ")
				out.WriteString(singleLineMD(cue))
				out.WriteString("\n")
			}
		}
		out.WriteString("\n")
	}
	return out.String()
}

func renderResourceDomainMD(domain string, records []exp.ExperienceRecord) string {
	var b strings.Builder
	b.WriteString("# Experience — ")
	b.WriteString(singleLineMD(domain))
	b.WriteString("\n\n")
	if len(records) == 0 {
		b.WriteString("_(empty)_\n")
		return b.String()
	}
	b.WriteString(fmt.Sprintf("- records: %d\n", len(records)))
	b.WriteString(fmt.Sprintf("- updated_at: %s\n\n", records[0].UpdatedAt))
	for _, rec := range records {
		b.WriteString("## ")
		b.WriteString(singleLineMD(rec.Cue))
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("- **id**: `%s`\n", rec.ID))
		b.WriteString(fmt.Sprintf("- **confidence**: %s\n", rec.Confidence))
		b.WriteString(fmt.Sprintf("- **updated_at**: %s\n", rec.UpdatedAt))
		if rec.Project != "" {
			b.WriteString(fmt.Sprintf("- **project**: %s\n", singleLineMD(rec.Project)))
		}
		if rec.Task != "" {
			b.WriteString(fmt.Sprintf("- **task**: %s\n", singleLineMD(rec.Task)))
		}
		if len(rec.Tags) > 0 {
			safeTags := make([]string, len(rec.Tags))
			for i, t := range rec.Tags {
				safeTags[i] = singleLineMD(t)
			}
			b.WriteString(fmt.Sprintf("- **tags**: %s\n", strings.Join(safeTags, ", ")))
		}
		if len(rec.Links) > 0 {
			safeLinks := make([]string, len(rec.Links))
			for i, l := range rec.Links {
				safeLinks[i] = singleLineMD(l)
			}
			b.WriteString(fmt.Sprintf("- **links**: %s\n", strings.Join(safeLinks, ", ")))
		}
		if rec.Hits > 0 || rec.HelpfulCount > 0 || rec.StaleCount > 0 {
			b.WriteString(fmt.Sprintf("- **stats**: hits=%d, helpful=%d, stale=%d\n", rec.Hits, rec.HelpfulCount, rec.StaleCount))
		}
		b.WriteString(fmt.Sprintf("- **lesson**: %s\n", rec.Lesson))
		b.WriteString(fmt.Sprintf("- **evidence**: %s\n", rec.Evidence))
		if rec.Edits != "" {
			b.WriteString(fmt.Sprintf("- **edits**: %s\n", rec.Edits))
		}
		b.WriteString("\n")
	}
	return b.String()
}
