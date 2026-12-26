package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

func TestMergeMCPJSONPreservesExistingServers(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mcp.json")
	existing := `{"mcpServers":{"other":{"command":"node","args":["s.js"]}}}`
	if err := os.WriteFile(p, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mergeMCPJSON(p, "mcpServers", "/bin/harness2", "/tmp/.harness2", false, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.MCPServers["other"]; !ok {
		t.Fatalf("existing server clobbered: %s", data)
	}
	if doc.MCPServers["harness2"]["command"] != "/bin/harness2" {
		t.Fatalf("unexpected harness2 entry: %+v", doc.MCPServers["harness2"])
	}
}

func TestMergeMCPJSONVSCodeTypeStdio(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".vscode", "mcp.json")
	if err := mergeMCPJSON(p, "servers", "/bin/harness2", "/tmp/.harness2", true, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers map[string]map[string]any `json:"servers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Servers["harness2"]["type"] != "stdio" {
		t.Fatalf("expected type=stdio, got %+v", doc.Servers["harness2"])
	}
}

func TestMergeMCPJSONWithProfileAndUninstall(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "mcp.json")
	existing := `{"mcpServers":{"other":{"command":"node","args":["s.js"]}}}`
	if err := os.WriteFile(p, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mergeMCPJSONWithProfile(p, "mcpServers", "/bin/harness2", "/tmp/.harness2", "dev", false, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	rawArgs, ok := doc.MCPServers["harness2"]["args"].([]any)
	if !ok || len(rawArgs) != 3 || rawArgs[0] != "mcp" || rawArgs[1] != "--profile" || rawArgs[2] != "dev" {
		t.Fatalf("unexpected args: %#v", doc.MCPServers["harness2"]["args"])
	}

	if err := uninstallMCPJSON(p, "mcpServers", false); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	doc.MCPServers = nil
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.MCPServers["harness2"]; ok {
		t.Fatalf("expected harness2 to be removed: %s", data)
	}
	if _, ok := doc.MCPServers["other"]; !ok {
		t.Fatalf("expected sibling server 'other' to remain: %s", data)
	}
	// Missing file uninstall should succeed cleanly.
	if err := uninstallMCPJSON(filepath.Join(dir, "missing.json"), "mcpServers", false); err != nil {
		t.Fatalf("uninstall missing file: %v", err)
	}
}

func TestCmdInstallProjectScopeAndUninstall(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	if rc := cmdInstall([]string{"cursor", "--scope", "project", "--profile", "sec"}); rc != 0 {
		t.Fatalf("cmdInstall project cursor failed: rc=%d", rc)
	}
	p := filepath.Join(proj, ".cursor", "mcp.json")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("expected project cursor config at %s: %v", p, err)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	rawArgs, _ := doc.MCPServers["harness2"]["args"].([]any)
	if len(rawArgs) != 3 || rawArgs[1] != "--profile" || rawArgs[2] != "sec" {
		t.Fatalf("unexpected project args: %#v", rawArgs)
	}

	if rc := cmdInstall([]string{"cursor", "--scope", "project", "--uninstall"}); rc != 0 {
		t.Fatalf("cmdInstall uninstall failed: rc=%d", rc)
	}
	data, err = os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	doc.MCPServers = nil
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.MCPServers["harness2"]; ok {
		t.Fatalf("expected harness2 removed after --uninstall: %s", data)
	}
}

func TestCmdInstallHTTPAndTokenEnvAndRejections(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	// Loopback HTTP with --token-env for cursor.
	rc, _ := captureStdout(t, func() int {
		return cmdInstall([]string{"cursor", "--scope", "project", "--http", "http://127.0.0.1:8765/mcp", "--token-env", "HARNESS2_MCP_TOKEN"})
	})
	if rc != 0 {
		t.Fatalf("cursor --http failed: rc=%d", rc)
	}
	cursorPath := filepath.Join(proj, ".cursor", "mcp.json")
	data, err := os.ReadFile(cursorPath)
	if err != nil {
		t.Fatalf("read %s: %v", cursorPath, err)
	}
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("cursor config must be BOM-free")
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	entry := doc.MCPServers["harness2"]
	if entry["type"] != "http" || entry["url"] != "http://127.0.0.1:8765/mcp" {
		t.Fatalf("unexpected http entry: %+v", entry)
	}
	headers, _ := entry["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer ${HARNESS2_MCP_TOKEN}" {
		t.Fatalf("unexpected Authorization header: %+v", headers)
	}

	// Windsurf uses serverUrl over https.
	rc, _ = captureStdout(t, func() int {
		return cmdInstall([]string{"windsurf", "--scope", "project", "--http", "https://mcp.example.com/mcp", "--token-env", "API_TOKEN"})
	})
	if rc != 0 {
		t.Fatalf("windsurf --http failed: rc=%d", rc)
	}
	wsPath := filepath.Join(proj, ".codeium", "windsurf", "mcp_config.json")
	wsData, err := os.ReadFile(wsPath)
	if err != nil {
		t.Fatalf("read %s: %v", wsPath, err)
	}
	if bytes.HasPrefix(wsData, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("windsurf config must be BOM-free")
	}
	var wsDoc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(wsData, &wsDoc); err != nil {
		t.Fatalf("invalid windsurf JSON: %v", err)
	}
	if wsDoc.MCPServers["harness2"]["serverUrl"] != "https://mcp.example.com/mcp" {
		t.Fatalf("expected windsurf serverUrl, got %+v", wsDoc.MCPServers["harness2"])
	}

	// Invalid URLs and invalid --token-env names must be rejected.
	badArgs := [][]string{
		{"cursor", "--scope", "project", "--http", "javascript:alert(1)"},
		{"cursor", "--scope", "project", "--http", "file:///etc/passwd"},
		{"cursor", "--scope", "project", "--http", "http://example.com/mcp"},
		{"cursor", "--scope", "project", "--http", "http://user:pass@127.0.0.1:8765/mcp"},
		{"cursor", "--scope", "project", "--http", "http://127.0.0.1:8765/mcp", "--token-env", "bad-name"},
		{"cursor", "--scope", "project", "--http", "http://127.0.0.1:8765/mcp", "--token-env", "1BAD"},
		{"cursor", "--scope", "project", "--token-env", "ONLY_TOKEN"},
	}
	for _, args := range badArgs {
		if rc := cmdInstall(args); rc == 0 {
			t.Fatalf("expected cmdInstall(%v) to fail, got rc=0", args)
		}
	}
}

func TestCmdInstallWithHooksAndDryRun(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	// Dry-run must create nothing.
	rc, _ := captureStdout(t, func() int {
		return cmdInstall([]string{"cursor", "--scope", "project", "--with-hooks", "--dry-run"})
	})
	if rc != 0 {
		t.Fatalf("dry-run --with-hooks failed: rc=%d", rc)
	}
	for _, rel := range []string{".cursor/mcp.json", ".cursor/hooks.json", ".cursor/rules/harness2-reflexion.mdc"} {
		if _, err := os.Stat(filepath.Join(proj, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("dry-run should not have created %s", rel)
		}
	}

	// Real install creates MCP config + hooks + rules cleanly without BOM.
	rc, _ = captureStdout(t, func() int {
		return cmdInstall([]string{"antigravity", "--scope", "project", "--with-hooks"})
	})
	if rc != 0 {
		t.Fatalf("antigravity --with-hooks failed: rc=%d", rc)
	}
	for _, rel := range []string{
		".gemini/config/plugins/harness2/mcp_config.json",
		"hooks/hooks.json",
		"rules/reflexion.md",
	} {
		raw, err := os.ReadFile(filepath.Join(proj, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("%s must not contain UTF-8 BOM", rel)
		}
	}
	// Uninstall removes harness2 entry from antigravity config.
	rc, _ = captureStdout(t, func() int {
		return cmdInstall([]string{"antigravity", "--scope", "project", "--uninstall"})
	})
	if rc != 0 {
		t.Fatalf("antigravity --uninstall failed: rc=%d", rc)
	}
	agyCfg, err := os.ReadFile(filepath.Join(proj, ".gemini", "config", "plugins", "harness2", "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(agyCfg, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.MCPServers["harness2"]; ok {
		t.Fatalf("expected harness2 removed from antigravity config: %s", agyCfg)
	}

	// Project-scope claude-code --with-hooks creates .claude/settings.json + rule.
	rc, _ = captureStdout(t, func() int {
		return cmdInstall([]string{"claude-code", "--scope", "project", "--with-hooks"})
	})
	if rc != 0 {
		t.Fatalf("claude-code project --with-hooks failed: rc=%d", rc)
	}
	if _, err := os.Stat(filepath.Join(proj, ".claude", "settings.json")); err != nil {
		t.Fatalf("expected .claude/settings.json: %v", err)
	}
}

func TestCmdInstallAntigravityBundleAndAudit(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	if err := os.Chdir(proj); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origDir) }()

	pluginDir := filepath.Join(proj, ".gemini", "config", "plugins", "harness2")
	expected := []string{
		"mcp_config.json",
		"plugin.json",
		"README.md",
		"rules/AGENTS.md",
		"skills/harness2/SKILL.md",
		"skills/harness2-evolve/SKILL.md",
		"assets/logo.jpg",
	}

	// Dry-run must write none of the bundle files.
	rc, out := captureStdout(t, func() int {
		return cmdInstall([]string{"antigravity", "--scope", "project", "--dry-run"})
	})
	if rc != 0 {
		t.Fatalf("dry-run antigravity failed: rc=%d out=%s", rc, out)
	}
	for _, rel := range expected {
		if _, err := os.Stat(filepath.Join(pluginDir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("dry-run should not create %s", rel)
		}
	}

	// Real install unpacks the full embedded bundle and writes a valid mcp_config.json.
	rc, out = captureStdout(t, func() int {
		return cmdInstall([]string{"antigravity", "--scope", "project"})
	})
	if rc != 0 {
		t.Fatalf("install antigravity failed: rc=%d out=%s", rc, out)
	}
	for _, rel := range expected {
		full := filepath.Join(pluginDir, filepath.FromSlash(rel))
		raw, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("expected %s to exist: %v", rel, err)
		}
		if len(raw) == 0 {
			t.Fatalf("expected %s to be non-empty", rel)
		}
		if filepath.Ext(rel) != ".jpg" && bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("%s must not contain UTF-8 BOM", rel)
		}
	}

	rawManifest, err := os.ReadFile(filepath.Join(pluginDir, "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		t.Fatalf("invalid plugin.json: %v", err)
	}
	if manifest.Name != "harness2" || manifest.Version != "2.3.0" {
		t.Fatalf("unexpected plugin manifest: %+v", manifest)
	}

	report := tree.AuditAntigravityHarness(pluginDir)
	if !report.OK || len(report.Errors) > 0 || len(report.Warnings) > 0 {
		t.Fatalf("AuditAntigravityHarness(%s) failed: ok=%v errors=%v warnings=%v", pluginDir, report.OK, report.Errors, report.Warnings)
	}
}
