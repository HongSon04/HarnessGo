package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/benchmarks/tasks"
	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/selection"
)

// cmdSplitTasks partitions an installed benchmark, stratified by domain,
// using CPython-compatible MT19937 string-seeded shuffling.
func cmdSplitTasks(args []string) int {
	bench := ""
	subset := ""
	seed := 42
	trainFraction := 0.5
	output := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--bench":
			if i+1 < len(args) {
				bench = args[i+1]
				i++
			}
		case "--subset":
			if i+1 < len(args) {
				subset = args[i+1]
				i++
			}
		case "--seed":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --seed requires a value")
				return 1
			}
			n, err := strconv.Atoi(strings.TrimSpace(args[i+1]))
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: invalid --seed %q: %v\n", args[i+1], err)
				return 1
			}
			seed = n
			i++
		case "--train-fraction":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --train-fraction requires a value")
				return 1
			}
			f, err := strconv.ParseFloat(strings.TrimSpace(args[i+1]), 64)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: invalid --train-fraction %q: %v\n", args[i+1], err)
				return 1
			}
			trainFraction = f
			i++
		case "--output":
			if i+1 < len(args) {
				output = args[i+1]
				i++
			}
		}
	}
	if bench == "" || output == "" {
		fmt.Fprintln(os.Stderr, "usage: harness2 split --bench jb|lab|wb [--subset office|web|code] [--seed 42] [--train-fraction 0.5] --output FILE")
		return 1
	}
	if (bench == "wb") != (subset != "") {
		fmt.Fprintln(os.Stderr, "error: --subset is required for wb and only applies to wb")
		return 1
	}
	if !(trainFraction > 0 && trainFraction < 1) {
		fmt.Fprintln(os.Stderr, "error: --train-fraction must be between 0 and 1")
		return 1
	}
	discovered, err := tasks.Discover(bench, subset)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	byDomain := map[string][]string{}
	for task, domain := range discovered {
		byDomain[domain] = append(byDomain[domain], task)
	}
	domains := make([]string, 0, len(byDomain))
	for d := range byDomain {
		domains = append(domains, d)
	}
	sort.Strings(domains)
	var train, test []string
	for _, domain := range domains {
		ids := byDomain[domain]
		sort.Strings(ids)
		selection.ShuffleStringSeed(fmt.Sprintf("%d:%s", seed, domain), ids)
		n := int(float64(len(ids))*trainFraction + 1e-9)
		if n > len(ids) {
			n = len(ids)
		}
		train = append(train, ids[:n]...)
		test = append(test, ids[n:]...)
	}
	sort.Strings(train)
	sort.Strings(test)
	name := bench
	if subset != "" {
		name += "-" + subset
	}
	data := map[string]any{
		"benchmark":      name,
		"seed":           seed,
		"train_fraction": trainFraction,
		"train":          train,
		"test":           test,
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	b, _ := json.MarshalIndent(data, "", "  ")
	f, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if os.IsExist(err) {
			fmt.Fprintf(os.Stderr, "error: %s already exists; choose a new output path\n", output)
		} else {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		return 1
	}
	_, werr := f.Write(append(b, '\n'))
	cerr := f.Close()
	if werr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", werr)
		return 1
	}
	if cerr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", cerr)
		return 1
	}
	fmt.Printf("%s: %d train, %d test\n", output, len(train), len(test))
	return 0
}

// cmdProvenance verifies the release's runner and patch files against
// dependencies/ASSETS.json under the repository root.
func cmdProvenance(args []string) int {
	root := config.Root()
	data, err := os.ReadFile(filepath.Join(root, "dependencies", "ASSETS.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Provenance check failed: %v\n", err)
		return 1
	}
	expected := map[string]string{}
	if err := json.Unmarshal(data, &expected); err != nil {
		fmt.Fprintf(os.Stderr, "Provenance check failed: %v\n", err)
		return 1
	}
	var failures []string
	for name, digest := range expected {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			failures = append(failures, name)
			continue
		}
		if !bytes.ContainsRune(body, 0) {
			body = bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
		}
		sum := sha256.Sum256(body)
		if hex.EncodeToString(sum[:]) != digest {
			failures = append(failures, name)
		}
	}
	if len(failures) > 0 {
		sort.Strings(failures)
		fmt.Println("Changed or missing release assets: " + strings.Join(failures, ", "))
		return 1
	}
	fmt.Printf("PASS: %d release asset checksums\n", len(expected))
	return 0
}
