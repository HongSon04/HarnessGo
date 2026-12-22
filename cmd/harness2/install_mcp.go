package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"harness2/internal/config"
)

// cmdInstall wires `harness2 mcp` into one or all detected MCP clients in a
// single command, merging safely into existing JSON configs without clobbering
// other servers.
func cmdInstall(args []string) int {
	target := "all"
	dryRun := false
	uninstall := false
	listOnly := false
	profile := ""
	scope := "user"
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--dry-run" || a == "-n":
			dryRun = true
		case a == "--uninstall":
			uninstall = true
		case a == "--list" || a == "-l":
			listOnly = true
		case a == "--profile":
			if i+1 >= len(args) || args[i+1] == "" {
				fmt.Fprintln(os.Stderr, "error: --profile requires a profile name")
				return 1
			}
			profile = args[i+1]
			i++
		case strings.HasPrefix(a, "--profile="):
			val := strings.TrimPrefix(a, "--profile=")
			if val == "" {
				fmt.Fprintln(os.Stderr, "error: --profile requires a profile name")
				return 1
			}
			profile = val
		case a == "--scope":
			if i+1 >= len(args) || args[i+1] == "" {
				fmt.Fprintln(os.Stderr, "error: --scope requires user or project")
				return 1
			}
			scope = strings.ToLower(args[i+1])
			i++
		case strings.HasPrefix(a, "--scope="):
			scope = strings.ToLower(strings.TrimPrefix(a, "--scope="))
		case a == "-h" || a == "--help" || a == "help":
			fmt.Fprint(os.Stderr, `usage: harness2 install [target] [flags]

Targets:
  all (default)    auto-detect and configure every installed IDE/client
  antigravity      Antigravity App & agy CLI (~/.gemini/config/plugins/harness2/)
  cursor           Cursor (~/.cursor/mcp.json)
  windsurf         Windsurf (~/.codeium/windsurf/mcp_config.json)
  vscode           VS Code (.vscode/mcp.json in current directory)
  cline            Cline VS Code extension
  roo-code         Roo Code VS Code extension
  claude-desktop   Claude Desktop
  claude-code      Claude Code CLI
  perch            Perch Terminal (.perch/mcp.json in current directory)

Flags:
  --list, -l       show detected IDEs and their config paths without modifying anything
  --dry-run, -n    preview changes without writing files
  --uninstall      remove harness2 entry from target config(s)
  --profile NAME   pass --profile NAME to harness2 mcp
  --scope S        user (default) or project
`)
			return 0
		default:
			if strings.HasPrefix(a, "-") {
				fmt.Fprintf(os.Stderr, "error: unknown flag %q\n", a)
				return 1
			}
			target = strings.ToLower(a)
		}
	}
	if scope != "user" && scope != "project" {
		fmt.Fprintf(os.Stderr, "error: invalid --scope %q (expected user|project)\n", scope)
		return 1
	}

	exe, err := os.Executable()
	if err != nil && !uninstall {
		fmt.Fprintf(os.Stderr, "error: cannot resolve executable path: %v\n", err)
		return 1
	}
	if exe != "" {
		exe, _ = filepath.Abs(exe)
	}
	home, err := os.UserHomeDir()
	if err != nil && scope == "user" {
		fmt.Fprintf(os.Stderr, "error: cannot resolve home directory: %v\n", err)
		return 1
	}
	cwd, err := os.Getwd()
	if err != nil && (scope == "project" || target == "vscode") {
		fmt.Fprintf(os.Stderr, "error: cannot resolve working directory: %v\n", err)
		return 1
	}
	h2Home := filepath.Join(config.Root(), ".harness2")
	if st, err := os.Stat(h2Home); err != nil || !st.IsDir() {
		h2Home = filepath.Join(home, ".harness2")
	}
	if !dryRun && !uninstall && !listOnly {
		_ = os.MkdirAll(filepath.Join(h2Home, "plugins"), 0o755)
	}

	type clientSpec struct {
		name             string
		path             string
		rootKey          string
		includeStdioType bool
		autoDetectDir    string
		explicitOnly     bool
	}
	var specs []clientSpec
	if scope == "project" {
		specs = []clientSpec{
			{
				name:          "antigravity",
				path:          filepath.Join(cwd, ".gemini", "config", "plugins", "harness2", "mcp_config.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(cwd, ".gemini"),
			},
			{
				name:          "cursor",
				path:          filepath.Join(cwd, ".cursor", "mcp.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(cwd, ".cursor"),
			},
			{
				name:          "windsurf",
				path:          filepath.Join(cwd, ".codeium", "windsurf", "mcp_config.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(cwd, ".codeium"),
			},
			{
				name:             "vscode",
				path:             filepath.Join(cwd, ".vscode", "mcp.json"),
				rootKey:          "servers",
				includeStdioType: true,
				autoDetectDir:    filepath.Join(cwd, ".vscode"),
			},
			{
				name:          "perch",
				path:          filepath.Join(cwd, ".perch", "mcp.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(cwd, ".perch"),
			},
		}
	} else {
		specs = []clientSpec{
			{
				name:          "antigravity",
				path:          filepath.Join(home, ".gemini", "config", "plugins", "harness2", "mcp_config.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(home, ".gemini", "config"),
			},
			{
				name:          "cursor",
				path:          filepath.Join(home, ".cursor", "mcp.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(home, ".cursor"),
			},
			{
				name:          "windsurf",
				path:          filepath.Join(home, ".codeium", "windsurf", "mcp_config.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(home, ".codeium", "windsurf"),
			},
			{
				name:             "vscode",
				path:             filepath.Join(cwd, ".vscode", "mcp.json"),
				rootKey:          "servers",
				includeStdioType: true,
				explicitOnly:     true,
			},
			{
				name:          "perch",
				path:          filepath.Join(cwd, ".perch", "mcp.json"),
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Join(cwd, ".perch"),
			},
		}
		if p := vscodeGlobalStoragePath(home, "saoudrizwan.claude-dev", "settings", "cline_mcp_settings.json"); p != "" {
			specs = append(specs, clientSpec{
				name:          "cline",
				path:          p,
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Dir(filepath.Dir(p)),
			})
		}
		if p := vscodeGlobalStoragePath(home, "rooveterinaryinc.roo-cline", "settings", "cline_mcp_settings.json"); p != "" {
			specs = append(specs, clientSpec{
				name:          "roo-code",
				path:          p,
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Dir(filepath.Dir(p)),
			})
		}
		if p := claudeDesktopConfigPath(home); p != "" {
			specs = append(specs, clientSpec{
				name:          "claude-desktop",
				path:          p,
				rootKey:       "mcpServers",
				autoDetectDir: filepath.Dir(p),
			})
		}
	}

	if listOnly {
		for _, sp := range specs {
			status := "NOT FOUND"
			if sp.autoDetectDir != "" && dirExists(sp.autoDetectDir) {
				status = "FOUND"
			} else if _, err := os.Stat(sp.path); err == nil {
				status = "FOUND"
			}
			fmt.Printf("  %-16s %-10s %s\n", sp.name, status, sp.path)
		}
		if scope == "user" {
			status := "NOT FOUND"
			loc := "claude (PATH)"
			if p, err := exec.LookPath("claude"); err == nil {
				status = "FOUND"
				loc = p
			}
			fmt.Printf("  %-16s %-10s %s\n", "claude-code", status, loc)
		}
		return 0
	}

	installed := 0
	var failures []string
	want := func(name string) bool { return target == "all" || target == name }
	autoOnly := target == "all"

	for _, sp := range specs {
		if !want(sp.name) {
			continue
		}
		if autoOnly && (sp.explicitOnly || !dirExists(sp.autoDetectDir)) {
			continue
		}
		if uninstall {
			if err := uninstallMCPJSON(sp.path, sp.rootKey, dryRun); err != nil {
				failures = append(failures, sp.name+": "+err.Error())
			} else {
				installed++
			}
		} else {
			if err := mergeMCPJSONWithProfile(sp.path, sp.rootKey, exe, h2Home, profile, sp.includeStdioType, dryRun); err != nil {
				failures = append(failures, sp.name+": "+err.Error())
			} else {
				if sp.name == "antigravity" && !dryRun {
					_ = ensureAntigravityPluginManifest(filepath.Dir(sp.path))
				}
				installed++
			}
		}
	}

	// Claude Code CLI (user scope only)
	if scope == "user" && want("claude-code") {
		if claudeBin, err := exec.LookPath("claude"); err == nil {
			if uninstall {
				cmdArgs := []string{"mcp", "remove", "harness2"}
				if dryRun {
					fmt.Printf("[dry-run] %s %s\n", claudeBin, strings.Join(cmdArgs, " "))
					installed++
				} else if out, err := exec.Command(claudeBin, cmdArgs...).CombinedOutput(); err != nil {
					failures = append(failures, fmt.Sprintf("claude-code: %v (%s)", err, strings.TrimSpace(string(out))))
				} else {
					fmt.Println("uninstalled -> claude-code (CLI)")
					installed++
				}
			} else {
				cmdArgs := []string{"mcp", "add", "harness2", "-e", "HARNESS2_HOME=" + h2Home, "--", exe, "mcp"}
				if profile != "" {
					cmdArgs = append(cmdArgs, "--profile", profile)
				}
				if dryRun {
					fmt.Printf("[dry-run] %s %s\n", claudeBin, strings.Join(cmdArgs, " "))
					installed++
				} else if out, err := exec.Command(claudeBin, cmdArgs...).CombinedOutput(); err != nil {
					failures = append(failures, fmt.Sprintf("claude-code: %v (%s)", err, strings.TrimSpace(string(out))))
				} else {
					fmt.Println("installed -> claude-code (CLI)")
					installed++
				}
			}
		} else if !autoOnly {
			failures = append(failures, "claude-code: `claude` CLI not found on PATH")
		}
	}

	switch target {
	case "all", "antigravity", "cursor", "windsurf", "vscode", "cline", "roo-code", "claude-desktop", "claude-code", "perch":
	default:
		fmt.Fprintf(os.Stderr, "error: unknown target %q (expected all|antigravity|cursor|windsurf|vscode|cline|roo-code|claude-desktop|claude-code|perch)\n", target)
		return 1
	}

	for _, f := range failures {
		fmt.Fprintf(os.Stderr, "error: %s\n", f)
	}
	if len(failures) > 0 {
		return 1
	}
	if installed == 0 {
		fmt.Println("no supported MCP clients detected; specify one explicitly (e.g. `harness2 install cursor`)")
		return 0
	}
	if uninstall {
		fmt.Printf("done: removed harness2 from %d client(s).\n", installed)
	} else {
		fmt.Printf("done: wired %d client(s). Restart your IDE(s) to load harness2.\n", installed)
	}
	return 0
}

func claudeDesktopConfigPath(home string) string {
	switch runtime.GOOS {
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "Claude", "claude_desktop_config.json")
		}
		return filepath.Join(home, "AppData", "Roaming", "Claude", "claude_desktop_config.json")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
	default:
		return filepath.Join(home, ".config", "Claude", "claude_desktop_config.json")
	}
}

func vscodeGlobalStoragePath(home string, parts ...string) string {
	var base string
	switch runtime.GOOS {
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			base = filepath.Join(appData, "Code", "User", "globalStorage")
		} else {
			base = filepath.Join(home, "AppData", "Roaming", "Code", "User", "globalStorage")
		}
	case "darwin":
		base = filepath.Join(home, "Library", "Application Support", "Code", "User", "globalStorage")
	default:
		base = filepath.Join(home, ".config", "Code", "User", "globalStorage")
	}
	elems := append([]string{base}, parts...)
	return filepath.Join(elems...)
}

func ensureAntigravityPluginManifest(pluginDir string) error {
	p := filepath.Join(pluginDir, "plugin.json")
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	manifest := map[string]any{
		"name":        "harness2",
		"displayName": "HarnessGo",
		"version":     version,
		"description": "Recursive agent harnessing: cross-session Experience Library, harness auditor, and dynamic MCP micro-plugin host.",
	}
	out, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, append(out, '\n'), 0o644)
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// mergeMCPJSON inserts or updates the "harness2" server entry inside rootKey
// ("mcpServers" or "servers") without removing sibling entries.
func mergeMCPJSON(path, rootKey, exe, h2Home string, includeStdioType, dryRun bool) error {
	return mergeMCPJSONWithProfile(path, rootKey, exe, h2Home, "", includeStdioType, dryRun)
}

func mergeMCPJSONWithProfile(path, rootKey, exe, h2Home, profile string, includeStdioType, dryRun bool) error {
	doc := map[string]any{}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
		if len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &doc); err != nil {
				return fmt.Errorf("invalid existing JSON at %s: %w", path, err)
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	servers, ok := doc[rootKey].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
	}
	mcpArgs := []string{"mcp"}
	if profile != "" {
		mcpArgs = append(mcpArgs, "--profile", profile)
	}
	entry := map[string]any{
		"command": exe,
		"args":    mcpArgs,
		"env": map[string]string{
			"HARNESS2_HOME": h2Home,
		},
	}
	if includeStdioType {
		entry["type"] = "stdio"
	}
	servers["harness2"] = entry
	doc[rootKey] = servers

	if dryRun {
		fmt.Printf("[dry-run] would write %s (%s.harness2 -> %s %s)\n", path, rootKey, exe, strings.Join(mcpArgs, " "))
		return nil
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, append(out, '\n'), mode); err != nil {
		return err
	}
	fmt.Printf("installed -> %s\n", path)
	return nil
}

// uninstallMCPJSON removes the "harness2" entry from rootKey without touching
// sibling servers.
func uninstallMCPJSON(path, rootKey string, dryRun bool) error {
	st, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	doc := map[string]any{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("invalid existing JSON at %s: %w", path, err)
		}
	}
	servers, ok := doc[rootKey].(map[string]any)
	if !ok || servers == nil {
		return nil
	}
	if _, exists := servers["harness2"]; !exists {
		return nil
	}
	if dryRun {
		fmt.Printf("[dry-run] would remove %s.harness2 from %s\n", rootKey, path)
		return nil
	}
	delete(servers, "harness2")
	doc[rootKey] = servers
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, append(out, '\n'), st.Mode().Perm()); err != nil {
		return err
	}
	fmt.Printf("uninstalled -> %s\n", path)
	return nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".harness2-mcp-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
