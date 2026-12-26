package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
)

// extractProfileFlag pulls --profile <name> or --profile=<name> out of args,
// returning the profile name, the remaining arguments in order, and any error.
func extractProfileFlag(args []string) (string, []string, error) {
	var profileName string
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--profile" {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("--profile requires a profile name")
			}
			profileName = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(a, "--profile=") {
			val := strings.TrimPrefix(a, "--profile=")
			if val == "" {
				return "", nil, fmt.Errorf("--profile requires a profile name")
			}
			profileName = val
			continue
		}
		rest = append(rest, a)
	}
	return profileName, rest, nil
}

// cmdPlugin implements the plugin subcommand: list, info, add, remove, doctor, health, profile, call.
func cmdPlugin(args []string) int {
	profileName, args, err := extractProfileFlag(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, `usage: harness2 plugin [--profile NAME] <list|info|add|remove|doctor|health|profile|call> ...

  list [--profile NAME]                                      list plugins (builtin + discovered external)
  info [--profile NAME] <name>                               show one plugin's manifest and tools
  add <dir>                                                  install a plugin or bundle directory into the plugin home
  remove <name>                                              remove an installed external plugin from the plugin home
  doctor [--profile NAME]                                    check discovered plugins' manifests and entry executables
  health [--profile NAME]                                    print runtime supervision health JSON without spawning subprocesses
  profile [name]                                             show a profile, or the default profile
  call [--profile NAME] [--timeout DUR] <plugin> <tool> [json]   call a tool on an external MCP plugin
`)
		return 1
	}
	reg := plugin.NewRegistry()
	defer reg.Close()
	// Builtin plugins are registered by the CLI itself.
	registerBuiltins(reg)

	switch args[0] {
	case "list":
		prof, err := plugin.LoadProfile(profileName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		discovered, err := plugin.DiscoverProfile(prof)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v\n", err)
		}
		seen := map[string]plugin.Manifest{}
		for _, m := range reg.List() {
			seen[m.Name] = m
		}
		for _, m := range discovered {
			seen[m.Name] = m
		}
		manifests := make([]plugin.Manifest, 0, len(seen))
		for _, m := range seen {
			manifests = append(manifests, m)
		}
		sort.Slice(manifests, func(i, j int) bool {
			return manifests[i].Name < manifests[j].Name
		})
		fmt.Printf("%d plugin(s) available (%d external)\n", len(manifests), len(discovered))
		for _, m := range manifests {
			kind := m.Kind
			if kind == "" {
				kind = "builtin"
			}
			fmt.Printf("  %-24s %-10s %s\n", m.Name, kind, truncateRunes(m.Description, 70))
		}
		return 0

	case "info":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: harness2 plugin info [--profile NAME] <name>")
			return 1
		}
		prof, err := plugin.LoadProfile(profileName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if _, err := reg.LoadProfileLazy(prof); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v\n", err)
		}
		m, ok := reg.Get(args[1])
		if !ok {
			fmt.Fprintf(os.Stderr, "error: no plugin %q\n", args[1])
			return 1
		}
		data, _ := json.MarshalIndent(m, "", "  ")
		fmt.Println(string(data))
		tools, err := reg.Tools(args[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: listing tools for %q: %v\n", args[1], err)
		} else if len(tools) > 0 {
			fmt.Printf("\ntools (%d):\n", len(tools))
			for _, t := range tools {
				fmt.Printf("  - %v: %v\n", t["name"], t["description"])
			}
		}
		return 0

	case "add":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: harness2 plugin add <plugin-or-bundle-dir>")
			return 1
		}
		b, err := reg.InstallBundle(args[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if len(b.Plugins) == 1 && b.Plugins[0] == "." {
			fmt.Printf("installed plugin %s into %s\n", b.Name, plugin.PluginsDir())
		} else {
			fmt.Printf("installed bundle %s (%d plugins) into %s\n", b.Name, len(b.Plugins), plugin.PluginsDir())
		}
		return 0

	case "remove":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: harness2 plugin remove <name>")
			return 1
		}
		return cmdPluginRemove(args[1])

	case "doctor":
		return cmdPluginDoctor(profileName)

	case "health":
		prof, err := plugin.LoadProfile(profileName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if _, err := reg.LoadProfileLazy(prof); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v\n", err)
		}
		return printJSON(reg.Health())

	case "profile":
		name := ""
		if len(args) > 1 {
			name = args[1]
		}
		p, err := plugin.LoadProfile(name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		data, _ := json.MarshalIndent(p, "", "  ")
		fmt.Println(string(data))
		if saved := plugin.ListProfiles(); len(saved) > 0 {
			fmt.Printf("\nsaved profiles: %s\n", strings.Join(saved, ", "))
		}
		return 0

	case "call":
		var (
			timeout time.Duration
			pos     []string
		)
		for i := 1; i < len(args); i++ {
			if val, ni, ok, err := nextFlagValue(args, i, "--timeout"); ok {
				if err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					return 1
				}
				d, parseErr := time.ParseDuration(strings.TrimSpace(val))
				if parseErr != nil || d <= 0 {
					fmt.Fprintf(os.Stderr, "error: --timeout must be a positive duration (e.g. 30s, 5000ms), got %q\n", val)
					return 1
				}
				timeout, i = d, ni
				continue
			}
			if strings.HasPrefix(args[i], "-") && args[i] != "-" {
				fmt.Fprintf(os.Stderr, "error: unknown flag %q\n", args[i])
				return 1
			}
			pos = append(pos, args[i])
		}
		if len(pos) < 2 {
			fmt.Fprintln(os.Stderr, "usage: harness2 plugin call [--profile NAME] [--timeout DUR] <plugin> <tool> [json-args]")
			return 1
		}
		if len(pos) > 3 {
			fmt.Fprintf(os.Stderr, "error: unexpected argument %q\n", pos[3])
			return 1
		}
		prof, err := plugin.LoadProfile(profileName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if _, err := reg.LoadProfileLazy(prof); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v\n", err)
		}
		callArgs := map[string]any{}
		if len(pos) > 2 {
			if err := json.Unmarshal([]byte(pos[2]), &callArgs); err != nil {
				fmt.Fprintf(os.Stderr, "error: invalid JSON arguments: %v\n", err)
				return 1
			}
		}
		var out string
		if timeout > 0 {
			out, err = reg.CallToolWithTimeout(context.Background(), pos[0], pos[1], callArgs, timeout)
		} else {
			out, err = reg.CallTool(pos[0], pos[1], callArgs)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Println(out)
		return 0
	}
	fmt.Fprintf(os.Stderr, "error: unknown plugin subcommand %q\n", args[0])
	return 1
}

func cmdPluginRemove(name string) int {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." || strings.ContainsAny(trimmed, `/\`) || strings.ContainsRune(trimmed, 0) {
		fmt.Fprintf(os.Stderr, "error: invalid plugin name %q\n", name)
		return 1
	}
	base, err := filepath.Abs(plugin.PluginsDir())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	target, err := filepath.Abs(filepath.Join(base, trimmed))
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || filepath.IsAbs(rel) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || strings.ContainsAny(rel, `/\`) {
		fmt.Fprintf(os.Stderr, "error: plugin path %q escapes plugins directory\n", name)
		return 1
	}
	st, err := os.Stat(target)
	if os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "error: plugin %q not found in %s\n", name, base)
		return 1
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if !st.IsDir() {
		fmt.Fprintf(os.Stderr, "error: plugin %q is not a directory\n", name)
		return 1
	}
	if err := os.RemoveAll(target); err != nil {
		fmt.Fprintf(os.Stderr, "error: removing plugin %q: %v\n", name, err)
		return 1
	}
	fmt.Printf("removed plugin %s from %s\n", trimmed, base)
	return 0
}

func cmdPluginDoctor(profileName string) int {
	prof, err := plugin.LoadProfile(profileName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	entries, err := plugin.DoctorProfile(prof)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
	}
	if len(entries) == 0 {
		fmt.Println("no external plugins discovered")
		return 0
	}
	failed := 0
	for _, e := range entries {
		if !e.OK {
			failed++
			fmt.Printf("FAIL  %-24s %s\n", e.Name, strings.Join(e.Issues, "; "))
		} else {
			fmt.Printf("OK    %-24s %s\n", e.Name, e.Entry)
		}
	}
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "plugin doctor: %d/%d plugin(s) failed\n", failed, len(entries))
		return 1
	}
	fmt.Printf("plugin doctor: %d/%d plugin(s) OK\n", len(entries), len(entries))
	return 0
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

// registerBuiltins registers the harness's own capabilities as plugins, so the
// plugin list is the whole surface ("everything is a plugin").
func registerBuiltins(reg *plugin.Registry) {
	_ = reg.Register(plugin.Manifest{
		Name:        "harness2-demo",
		Version:     version,
		Description: "Deterministic local demo of the recursion workflow (no model credentials).",
		Kind:        plugin.KindTool,
		Hooks:       []string{plugin.EventAfterTask},
	}, &plugin.FuncPlugin{
		ApplyFn: func(ctx *plugin.Context) error {
			ctx.Log("harness2-demo plugin ready")
			return nil
		},
	})
	_ = reg.Register(plugin.Manifest{
		Name:        "harness2-hooks",
		Version:     version,
		Description: "Built-in hook bus: before/after task, rollout, selection, propose.",
		Kind:        plugin.KindHook,
	}, &plugin.FuncPlugin{
		ApplyFn: func(ctx *plugin.Context) error {
			ctx.Log("harness2-hooks plugin ready")
			return nil
		},
	})
	_ = reg.Register(plugin.Manifest{
		Name:        "harness2-exp",
		Version:     version,
		Description: "Cross-session Experience Library (cue/lesson/evidence) and Antigravity harness auditor.",
		Kind:        plugin.KindTool,
	}, &plugin.FuncPlugin{
		ApplyFn: func(ctx *plugin.Context) error {
			ctx.Log("harness2-exp plugin ready")
			return nil
		},
	})
}
