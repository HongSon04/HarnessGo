package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/install"
)

// cmdSetup implements `harness2 setup <benchmark>`: install a benchmark's
// pinned tools, runner overlays, dependencies, and data.
func cmdSetup(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: harness2 setup jb|lab|wb [--subset office|web|code] [--substrate oc|cx] [--dry-run]")
		return 1
	}
	bench := args[0]
	if bench != "jb" && bench != "lab" && bench != "wb" {
		fmt.Fprintf(os.Stderr, "error: unknown benchmark %q; expected jb, lab or wb\n", bench)
		return 1
	}
	subset := ""
	substrate := "oc"
	dry := false
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--subset":
			if i+1 < len(args) {
				subset = args[i+1]
				i++
			}
		case "--substrate":
			if i+1 < len(args) {
				substrate = args[i+1]
				i++
			}
		case "--dry-run":
			dry = true
		}
	}
	if subset != "" && bench != "wb" {
		fmt.Fprintln(os.Stderr, "error: --subset only applies to wb")
		return 1
	}
	missing := install.MissingRunners()
	if missing != "" && !dry {
		fmt.Fprintf(os.Stderr, "setup failed: %s\n", missing)
		return 1
	}
	if missing != "" {
		fmt.Printf("Note: %s\n", missing)
	}
	name := map[string]string{"jb": "job-bench-eval", "lab": "harvey-labs", "wb": "workbuddy-bench"}[bench]
	if !dry {
		need := []string{"git", "uv", "npm"}
		if bench == "wb" {
			need = append(need, "docker", "curl")
		}
		for _, binary := range need {
			if _, err := exec.LookPath(binary); err != nil {
				fmt.Fprintf(os.Stderr, "setup failed: Missing %s; see README.md\n", binary)
				return 1
			}
		}
	}
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "setup failed: %v\n", err)
		return 1
	}
	if err := install.Clone("opencode", dry); err != nil {
		return fail(err)
	}
	if err := install.Patch("opencode", dry); err != nil {
		return fail(err)
	}
	if err := install.Run([]string{"npm", "install", "--prefix", filepath.Join(config.Dependencies(), "tools"), "bun@1.3.11"}, "", dry); err != nil {
		return fail(err)
	}
	if err := install.Run([]string{config.Bun(), "install", "--frozen-lockfile", "--ignore-scripts"}, config.OpencodeDir(), dry); err != nil {
		return fail(err)
	}
	if err := install.Clone(name, dry); err != nil {
		return fail(err)
	}
	if err := install.Patch(name, dry); err != nil {
		return fail(err)
	}
	if err := install.Overlays(name, dry); err != nil {
		return fail(err)
	}
	repo := filepath.Join(config.Dependencies(), name)
	if err := install.Run([]string{"uv", "sync", "--locked", "--python", "3.12"}, repo, dry); err != nil {
		return fail(err)
	}
	switch bench {
	case "jb":
		if err := install.Run([]string{"uv", "pip", "install", "--python", config.VenvPython(repo), "python-docx"}, "", dry); err != nil {
			return fail(err)
		}
	case "lab":
		if err := install.Run([]string{"uv", "pip", "install", "--python", config.VenvPython(repo), "google-auth[requests]"}, "", dry); err != nil {
			return fail(err)
		}
	case "wb":
		if err := install.WorkbuddyModels(dry); err != nil {
			return fail(err)
		}
		subsets := []string{"office", "web", "code"}
		if subset != "" {
			subsets = []string{subset}
		}
		if err := install.Run(append([]string{"bash", "scripts/dataset/fetch-dataset.sh"}, subsets...), repo, dry); err != nil {
			return fail(err)
		}
		if substrate == "oc" {
			if err := install.Run([]string{"uv", "run", "--no-sync", "bash", "scripts/harness/build-harness-mounts.sh", "--harness", "opencode/1.14.18"}, repo, dry); err != nil {
				return fail(err)
			}
		}
	}
	if substrate == "cx" {
		if err := install.Codex(dry); err != nil {
			return fail(err)
		}
	}
	if dry {
		fmt.Println("Setup plan complete.")
	} else {
		fmt.Println("Installation complete. Run harness2-check before an experiment.")
	}
	return 0
}

// cmdCheck implements `harness2 check --bench jb|lab|wb`: check one installed
// benchmark before running adaptation and judging.
func cmdCheck(args []string) int {
	opts := parseCellArgs(args)
	if opts.bench == "" {
		fmt.Fprintln(os.Stderr, "usage: harness2 check --bench jb|lab|wb [--subset office|web|code] [--substrate oc|cx]")
		return 1
	}
	adapter, err := makeAdapter(opts)
	if err != nil {
		fmt.Printf("FAIL: %v\n", err)
		fmt.Println("Setup incomplete: 1 issue(s). See docs/BENCHMARKS.md.")
		return 1
	}
	errors := preflightCheck(adapter)
	for _, e := range errors {
		fmt.Printf("FAIL: %s\n", e)
	}
	if len(errors) > 0 {
		fmt.Printf("Setup incomplete: %d issue(s). See docs/BENCHMARKS.md.\n", len(errors))
		return 1
	}
	fmt.Printf("Ready: %s/%s; %d tasks. Model access is not exercised; the first real run is the first model call.\n",
		adapter.Spec().Name, opts.substrate, len(adapter.Tasks("all")))
	return 0
}

var _ = strings.TrimSpace
