package tree

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
)

const (
	sarifSchemaURL = "https://json.schemastore.org/sarif-2.1.0.json"
	sarifVersion   = "2.1.0"
	sarifToolName  = "HarnessGo"
	sarifToolURI   = "https://github.com/HongSon04/HarnessGo"
)

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version,omitempty"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID                   string             `json:"id"`
	ShortDescription     sarifMessage       `json:"shortDescription"`
	DefaultConfiguration sarifConfiguration `json:"defaultConfiguration"`
}

type sarifConfiguration struct {
	Level string `json:"level"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"`
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           *sarifRegion          `json:"region,omitempty"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

// FormatSARIF encodes an AuditReport as BOM-free, indented SARIF 2.1.0 JSON
// compatible with GitHub Code Scanning.
func FormatSARIF(report AuditReport, toolVersion string) ([]byte, error) {
	findings := report.Findings
	if len(findings) == 0 && (len(report.Errors) > 0 || len(report.Warnings) > 0) {
		findings = make([]AuditFinding, 0, len(report.Errors)+len(report.Warnings))
		for _, e := range report.Errors {
			file, msg := splitFileMessage(e, "")
			findings = append(findings, AuditFinding{
				RuleID:   "H2-ERROR",
				Severity: "error",
				IDE:      "harness",
				File:     file,
				Message:  msg,
			})
		}
		for _, w := range report.Warnings {
			file, msg := splitFileMessage(w, "")
			findings = append(findings, AuditFinding{
				RuleID:   "H2-WARNING",
				Severity: "warning",
				IDE:      "harness",
				File:     file,
				Message:  msg,
			})
		}
	}

	ruleLevels := map[string]string{}
	results := make([]sarifResult, 0, len(findings))

	for _, f := range findings {
		ruleID := strings.TrimSpace(f.RuleID)
		if ruleID == "" {
			ruleID = "H2-GENERAL"
		}
		level := normalizeSARIFLevel(f.Severity)
		if prev, exists := ruleLevels[ruleID]; !exists || sarifLevelRank(level) > sarifLevelRank(prev) {
			ruleLevels[ruleID] = level
		}

		uri := encodeSARIFURI(f.File)

		var region *sarifRegion
		if f.Line > 0 {
			region = &sarifRegion{StartLine: f.Line}
		}

		results = append(results, sarifResult{
			RuleID:  ruleID,
			Level:   level,
			Message: sarifMessage{Text: f.Message},
			Locations: []sarifLocation{
				{
					PhysicalLocation: sarifPhysicalLocation{
						ArtifactLocation: sarifArtifactLocation{URI: uri},
						Region:           region,
					},
				},
			},
		})
	}

	ruleIDs := make([]string, 0, len(ruleLevels))
	for id := range ruleLevels {
		ruleIDs = append(ruleIDs, id)
	}
	sort.Strings(ruleIDs)

	rules := make([]sarifRule, 0, len(ruleIDs))
	for _, id := range ruleIDs {
		rules = append(rules, sarifRule{
			ID:                   id,
			ShortDescription:     sarifMessage{Text: sarifRuleShortDescription(id)},
			DefaultConfiguration: sarifConfiguration{Level: ruleLevels[id]},
		})
	}

	log := sarifLog{
		Schema:  sarifSchemaURL,
		Version: sarifVersion,
		Runs: []sarifRun{
			{
				Tool: sarifTool{
					Driver: sarifDriver{
						Name:           sarifToolName,
						Version:        strings.TrimSpace(toolVersion),
						InformationURI: sarifToolURI,
						Rules:          rules,
					},
				},
				Results: results,
			},
		},
	}

	data, err := json.MarshalIndent(log, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func encodeSARIFURI(raw string) string {
	uri := strings.TrimSpace(raw)
	uri = strings.ReplaceAll(uri, "\\", "/")
	uri = filepath.ToSlash(uri)
	uri = strings.TrimPrefix(uri, "./")
	if uri == "" || uri == "." {
		return "."
	}
	parts := strings.Split(uri, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func normalizeSARIFLevel(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "error":
		return "error"
	case "note":
		return "note"
	default:
		return "warning"
	}
}

func sarifLevelRank(level string) int {
	switch level {
	case "error":
		return 3
	case "warning":
		return 2
	case "note":
		return 1
	default:
		return 0
	}
}

func sarifRuleShortDescription(ruleID string) string {
	switch ruleID {
	case "H2-CONFIG-001":
		return "Invalid harness audit configuration or target directory"
	case "H2-BOM-001":
		return "File contains a UTF-8 byte order mark"
	case "H2-SEC-001":
		return "Possible hardcoded secret detected in harness file"
	case "H2-BUDGET-001":
		return "Always-on instructions exceed recommended token budget"
	case "H2-DUP-001":
		return "Duplicate rule paragraph appears in multiple instruction files"
	case "H2-CONFLICT-001":
		return "Contradicting imperative directives detected across rules"
	case "H2-AGY-PLUGIN-001":
		return "Invalid Antigravity plugin.json manifest"
	case "H2-AGY-MCP-001":
		return "Invalid Antigravity mcp_config.json configuration"
	case "H2-AGY-HOOKS-001":
		return "Invalid Antigravity hooks configuration"
	case "H2-AGY-SKILL-001":
		return "Invalid or oversized Antigravity skill definition"
	case "H2-AGY-AGENT-001":
		return "Invalid Antigravity agent file"
	case "H2-AGY-RULE-001":
		return "Invalid Antigravity rule file"
	case "H2-CURSOR-001":
		return "Cursor rule missing or unclosed YAML frontmatter"
	case "H2-CURSOR-002":
		return "Cursor rule missing description when alwaysApply is false"
	case "H2-CURSOR-003":
		return "Legacy .cursorrules file should migrate to .cursor/rules/*.mdc"
	case "H2-CURSOR-004":
		return "Cursor rule exceeds recommended line limit"
	case "H2-CURSOR-MCP-001":
		return "Invalid Cursor .cursor/mcp.json configuration"
	case "H2-CURSOR-HOOKS-001":
		return "Invalid Cursor .cursor/hooks.json configuration"
	case "H2-CLAUDE-001":
		return "Unsafe or malformed Claude Code hook configuration"
	case "H2-CLAUDE-002":
		return "Claude Code instruction file invalid or exceeds line limit"
	case "H2-CLAUDE-SETTINGS-001":
		return "Invalid Claude Code settings JSON file"
	case "H2-WINDSURF-001":
		return "Windsurf rule file invalid or exceeds line limit"
	case "H2-COPILOT-001":
		return "GitHub Copilot instruction file invalid or exceeds line limit"
	case "H2-COPILOT-MCP-001":
		return "Invalid VS Code/Copilot .vscode/mcp.json configuration"
	case "H2-ERROR":
		return "Harness audit error"
	case "H2-WARNING":
		return "Harness audit warning"
	default:
		return "HarnessGo audit finding " + ruleID
	}
}
