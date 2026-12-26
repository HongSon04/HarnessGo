// Command harness2 is the native Go CLI for Harness².
//
// Subcommands:
//
//	harness2 demo --output runs/demo --k 2 --mode both
//	harness2 version
//	harness2 mcp            (stdio MCP server)
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/demo"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/schedule"
)

func main() {
	// Python's config.py loads ROOT/.env at import time; Load is its Go
	// replacement. Without it a .env-only setup (the documented workflow)
	// would be ignored by every subcommand, including `harness2 mcp` when DSH
	// strips credential-shaped variables from the child environment.
	_ = config.Load()
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 1
	}
	switch args[0] {
	case "demo":
		return cmdDemo(args[1:])
	case "version", "--version", "-v":
		fmt.Printf("harness2 %s (native go, %s)\n", version, goos())
		return 0
	case "mcp":
		return cmdMCP(args[1:])
	case "daemon":
		return cmdDaemon(args[1:])
	case "install":
		return cmdInstall(args[1:])
	case "plugin":
		return cmdPlugin(args[1:])
	case "exp":
		return cmdExp(args[1:])
	case "audit":
		return cmdAudit(args[1:])
	case "doctor":
		return cmdDoctor(args[1:])
	case "hooks":
		return cmdHooks(args[1:])
	case "judge":
		return cmdJudge(args[1:])
	case "report":
		return cmdReport(args[1:])
	case "run":
		return cmdRun(args[1:])
	case "setup":
		return cmdSetup(args[1:])
	case "check":
		return cmdCheck(args[1:])
	case "bridge":
		return cmdBridge(args[1:])
	case "split":
		return cmdSplitTasks(args[1:])
	case "provenance":
		return cmdProvenance(args[1:])
	case "help", "--help", "-h":
		usage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "error: unknown command %q\n", args[0])
		usage()
		return 1
	}
}

const version = "2.3.0"

func usage() {
	fmt.Fprint(os.Stderr, `harness2 — native Go port of Harness²

  harness2 demo [--output DIR] [--k N] [--mode both|parallel|sequential] [--profile NAME]
  harness2 mcp [--profile NAME] [--read-only] [--max-concurrency N] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE]  (also serves /ui dashboard + /api/* + SSE watcher)
  harness2 daemon <start|stop|status> [flags]  manage background Streamable HTTP MCP daemon
  harness2 install [all|cursor|windsurf|vscode|antigravity|claude-desktop|claude-code] [--dry-run] [--uninstall] [--profile NAME] [--scope user|project] [--http URL] [--token-env VAR] [--with-hooks]
  harness2 doctor [--fix] [--json] [--profile NAME]  check installation, plugins, hooks, and experience store health
  harness2 plugin [--profile NAME] <cmd>   plugin registry: list|info|add|remove|doctor|health|profile|call [--timeout DUR]
  harness2 exp <search|add|get|list|forget|feedback|merge|consolidate|graph|sync|distill-git|for-files|drift|auto-link|upgrade|stats|export|import>  cross-session experience library
  harness2 audit [path] [--ide LIST] [--strict] [--fix] [--format json|text|sarif]  audit harness directories (multi-IDE + SARIF 2.1.0)
  harness2 hooks <init|run> ...            generate or run IDE reflexion hooks
  harness2 judge --bench ..    score selected runs, cache judged.json
  harness2 report --bench ..   render the score report
  harness2 run --bench .. [--profile NAME] run one adaptation sweep
  harness2 setup jb|lab|wb     install a benchmark
  harness2 check --bench ..    check one installed benchmark
  harness2 bridge              serve a Responses endpoint for codex
  harness2 split --bench ..    partition a benchmark by domain
  harness2 provenance          verify release asset checksums
  harness2 version
`)
}

func cmdDemo(args []string) int {
	profileName, args, err := extractProfileFlag(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	output := "runs/demo"
	k := 2
	mode := "both"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--output", "-o":
			if i+1 < len(args) {
				output = args[i+1]
				i++
			}
		case "--k":
			if i+1 < len(args) {
				fmt.Sscanf(args[i+1], "%d", &k)
				i++
			}
		case "--mode":
			if i+1 < len(args) {
				mode = args[i+1]
				i++
			}
		}
	}
	if k < 1 {
		fmt.Fprintln(os.Stderr, "error: --k must be positive")
		return 1
	}
	root, err := filepath.Abs(output)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	adapter, err := demo.New(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	prop := demo.NewProposer(adapter.Spec().Channels["proposer"])
	var modes []string
	switch mode {
	case "both":
		modes = []string{"agg", "seq"}
	case "parallel", "agg":
		modes = []string{"agg"}
	case "sequential", "seq":
		modes = []string{"seq"}
	default:
		fmt.Fprintf(os.Stderr, "error: unknown mode %q\n", mode)
		return 1
	}
	reg := plugin.NewRegistry()
	defer reg.Close()
	registerBuiltins(reg)
	if prof, err := plugin.LoadProfile(profileName); err != nil {
		fmt.Fprintf(os.Stderr, "warning: profile %q: %v\n", profileName, err)
	} else if _, err := reg.LoadProfileLazy(prof); err != nil {
		fmt.Fprintf(os.Stderr, "warning: loading profile %q: %v\n", prof.Name, err)
	}
	plugin.SetDefaultBus(reg.Bus())
	defer plugin.SetDefaultBus(nil)

	libRoot := filepath.Join(root, "library", fmt.Sprintf("k%d", k))
	result := schedule.RunDomain("accounting", adapter.Tasks("all"), k, adapter, prop, adapter.Spec().RunsRoot, libRoot, modes, nil, "", nil, "finals")
	result["execution_count"] = adapter.ExecutionCount
	result["editor_calls"] = len(prop.Calls)
	report := filepath.Join(root, "demo.json")
	data, _ := json.MarshalIndent(result, "", "  ")
	_ = os.WriteFile(report, append(data, '\n'), 0o644)
	done, _ := result["done"].(int)
	failed, _ := result["failed"].(int)
	fmt.Printf("Local demo: %d tasks completed; %d failed. %s\n", done, failed, report)
	if failed > 0 {
		return 1
	}
	return 0
}

func goos() string {
	return runtime.GOOS
}

var _ = config.MethodVersion
var _ = model.MethodVersion
var _ = strings.TrimSpace
