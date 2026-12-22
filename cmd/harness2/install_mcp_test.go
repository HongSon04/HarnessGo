package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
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
