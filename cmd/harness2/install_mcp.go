package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/plugins"
)

var tokenEnvNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type mcpInstallOptions struct {
	exe              string
	h2Home           string
	profile          string
	includeStdioType bool
	httpURL          string
	tokenEnv         string
	useServerURL     bool
	dryRun           bool
}

func validateMCPHTTPURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("--http requires a URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid --http URL %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported --http URL scheme %q (expected http or https)", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid --http URL %q: missing host", raw)
	}
	if u.User != nil {
		return nil, fmt.Errorf("invalid --http URL %q: must not embed credentials", raw)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("invalid --http URL %q: must not include a fragment", raw)
	}
	if scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return nil, fmt.Errorf("refusing non-loopback plaintext HTTP URL %q (use https:// or a loopback host)", raw)
	}
	return u, nil
}

func validateTokenEnvName(name string) error {
	if !tokenEnvNameRe.MatchString(name) {
		return fmt.Errorf("invalid --token-env %q (expected env var name matching ^[A-Za-z_][A-Za-z0-9_]*$)", name)
	}
	return nil
}

// cmdInstall wires `harness2 mcp` into one or all detected MCP clients in a
// single command, merging safely into existing JSON configs without clobbering
// other servers.
func cmdInstall(args []string) int {
	target := "all"
	dryRun := false
	uninstall := false
	listOnly := false
	withHooks := false
	profile := ""
	scope := "user"
	httpURL := ""
	tokenEnv := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--dry-run" || a == "-n":
			dryRun = true
		case a == "--uninstall":
			uninstall = true
		case a == "--list" || a == "-l":
			listOnly = true
		case a == "--with-hooks":
			withHooks = true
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
		case a == "--http":
			if i+1 >= len(args) || args[i+1] == "" {
				fmt.Fprintln(os.Stderr, "error: --http requires a URL")
				return 1
			}
			httpURL = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(a, "--http="):
			val := strings.TrimSpace(strings.TrimPrefix(a, "--http="))
			if val == "" {
				fmt.Fprintln(os.Stderr, "error: --http requires a URL")
				return 1
			}
			httpURL = val
		case a == "--token-env":
			if i+1 >= len(args) || args[i+1] == "" {
				fmt.Fprintln(os.Stderr, "error: --token-env requires an environment variable name")
				return 1
			}
			tokenEnv = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(a, "--token-env="):
			val := strings.TrimSpace(strings.TrimPrefix(a, "--token-env="))
			if val == "" {
				fmt.Fprintln(os.Stderr, "error: --token-env requires an environment variable name")
				return 1
			}
			tokenEnv = val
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
  --list, -l           show detected IDEs and their config paths without modifying anything
  --dry-run, -n        preview changes without writing files
  --uninstall          remove harness2 entry from target config(s)
  --profile NAME       pass --profile NAME to harness2 mcp
  --scope S            user (default) or project
  --http URL           configure Streamable HTTP transport instead of stdio (loopback http:// or https://)
  --token-env VARNAME  emit Authorization: Bearer ${VARNAME} header for --http entries
  --with-hooks         also run hooks init for antigravity, claude-code, or cursor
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
	if httpURL != "" {
		if _, err := validateMCPHTTPURL(httpURL); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
	}
	if tokenEnv != "" {
		if httpURL == "" {
			fmt.Fprintln(os.Stderr, "error: --token-env requires --http")
			return 1
		}
		if err := validateTokenEnvName(tokenEnv); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
	}

	exe, err := os.Executable()
	if err != nil && !uninstall && httpURL == "" {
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
		useServerURL     bool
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
				useServerURL:  true,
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
				useServerURL:  true,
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
	var hookTargets []struct {
		name string
		dir  string
	}
	want := func(name string) bool { return target == "all" || target == name }
	autoOnly := target == "all"
	hookDirFor := func(name string) string {
		if scope == "project" {
			return cwd
		}
		if name == "antigravity" {
			return filepath.Join(home, ".gemini", "config", "plugins", "harness2")
		}
		return home
	}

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
			opts := mcpInstallOptions{
				exe:              exe,
				h2Home:           h2Home,
				profile:          profile,
				includeStdioType: sp.includeStdioType,
				httpURL:          httpURL,
				tokenEnv:         tokenEnv,
				useServerURL:     sp.useServerURL,
				dryRun:           dryRun,
			}
			if err := mergeMCPJSONWithOptions(sp.path, sp.rootKey, opts); err != nil {
				failures = append(failures, sp.name+": "+err.Error())
			} else {
				if sp.name == "antigravity" {
					pluginDir := filepath.Dir(sp.path)
					if dryRun {
						fmt.Printf("[dry-run] would sync Antigravity plugin bundle into %s\n", pluginDir)
					} else if err := ensureAntigravityPluginBundle(pluginDir); err != nil {
						failures = append(failures, fmt.Sprintf("antigravity bundle: %v", err))
					}
				}
				if withHooks && (sp.name == "antigravity" || sp.name == "cursor") {
					hookTargets = append(hookTargets, struct {
						name string
						dir  string
					}{name: sp.name, dir: hookDirFor(sp.name)})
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
				var cmdArgs []string
				if httpURL != "" {
					cmdArgs = []string{"mcp", "add", "--transport", "http", "harness2", httpURL}
					if tokenEnv != "" {
						cmdArgs = append(cmdArgs, "--header", "Authorization: Bearer ${"+tokenEnv+"}")
					}
				} else {
					cmdArgs = []string{"mcp", "add", "harness2", "-e", "HARNESS2_HOME=" + h2Home, "--", exe, "mcp"}
					if profile != "" {
						cmdArgs = append(cmdArgs, "--profile", profile)
					}
				}
				if dryRun {
					fmt.Printf("[dry-run] %s %s\n", claudeBin, strings.Join(cmdArgs, " "))
					installed++
					if withHooks {
						hookTargets = append(hookTargets, struct {
							name string
							dir  string
						}{name: "claude-code", dir: hookDirFor("claude-code")})
					}
				} else if out, err := exec.Command(claudeBin, cmdArgs...).CombinedOutput(); err != nil {
					failures = append(failures, fmt.Sprintf("claude-code: %v (%s)", err, strings.TrimSpace(string(out))))
				} else {
					fmt.Println("installed -> claude-code (CLI)")
					installed++
					if withHooks {
						hookTargets = append(hookTargets, struct {
							name string
							dir  string
						}{name: "claude-code", dir: hookDirFor("claude-code")})
					}
				}
			}
		} else if !autoOnly {
			failures = append(failures, "claude-code: `claude` CLI not found on PATH")
		}
	} else if scope == "project" && withHooks && !uninstall && (target == "claude-code" || (target == "all" && dirExists(filepath.Join(cwd, ".claude")))) {
		hookTargets = append(hookTargets, struct {
			name string
			dir  string
		}{name: "claude-code", dir: hookDirFor("claude-code")})
	}

	if withHooks && !uninstall {
		for _, ht := range hookTargets {
			hArgs := []string{ht.name, "--output", ht.dir}
			if dryRun {
				hArgs = append(hArgs, "--dry-run")
			}
			if rc := cmdHooksInit(hArgs); rc != 0 {
				failures = append(failures, fmt.Sprintf("%s hooks init failed (exit %d)", ht.name, rc))
			}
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

func ensureAntigravityPluginBundle(pluginDir string) error {
	return fs.WalkDir(plugins.AntigravityFS, "antigravity", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(p, "antigravity/")
		if rel == "mcp_config.json" {
			// Managed separately by mergeMCPJSONWithOptions so the resolved
			// executable path, HARNESS2_HOME, --http, --token-env, --profile,
			// and sibling MCP servers are always preserved.
			return nil
		}
		data, err := plugins.AntigravityFS.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(pluginDir, filepath.FromSlash(rel))
		return writeFileAtomic(dst, data, 0o644)
	})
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
	return mergeMCPJSONWithOptions(path, rootKey, mcpInstallOptions{
		exe:              exe,
		h2Home:           h2Home,
		profile:          profile,
		includeStdioType: includeStdioType,
		dryRun:           dryRun,
	})
}

func mergeMCPJSONWithOptions(path, rootKey string, opts mcpInstallOptions) error {
	if opts.httpURL != "" {
		if _, err := validateMCPHTTPURL(opts.httpURL); err != nil {
			return err
		}
	}
	if opts.tokenEnv != "" {
		if opts.httpURL == "" {
			return fmt.Errorf("--token-env requires --http")
		}
		if err := validateTokenEnvName(opts.tokenEnv); err != nil {
			return err
		}
	}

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

	var (
		entry map[string]any
		desc  string
	)
	if opts.httpURL != "" {
		if opts.useServerURL {
			entry = map[string]any{
				"serverUrl": opts.httpURL,
			}
		} else {
			entry = map[string]any{
				"type": "http",
				"url":  opts.httpURL,
			}
		}
		if opts.tokenEnv != "" {
			entry["headers"] = map[string]string{
				"Authorization": "Bearer ${" + opts.tokenEnv + "}",
			}
		}
		desc = opts.httpURL
	} else {
		mcpArgs := []string{"mcp"}
		if opts.profile != "" {
			mcpArgs = append(mcpArgs, "--profile", opts.profile)
		}
		entry = map[string]any{
			"command": opts.exe,
			"args":    mcpArgs,
			"env": map[string]string{
				"HARNESS2_HOME": opts.h2Home,
			},
		}
		if opts.includeStdioType {
			entry["type"] = "stdio"
		}
		desc = opts.exe + " " + strings.Join(mcpArgs, " ")
	}
	servers["harness2"] = entry
	doc[rootKey] = servers

	if opts.dryRun {
		fmt.Printf("[dry-run] would write %s (%s.harness2 -> %s)\n", path, rootKey, desc)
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
