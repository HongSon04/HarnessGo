package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/schedule"
)

// checkIdentity is _check_identity: prevent a resumed run or library from
// silently mixing models or task partitions.
func checkIdentity(adapter model.BenchmarkAdapter, opts cellOptions, namespaceDir string, stream []string) error {
	executor := config.SolverModelOC()
	if opts.substrate == "cx" {
		executor = config.SolverModelCX()
	}
	endpoint := ""
	if opts.substrate == "cx" {
		endpoint = config.CodexBaseURL()
	}
	identity := map[string]any{
		"method_version": config.MethodVersion,
		"executor":       executor,
		"improver":       config.ImproverModel(),
		"judge":          config.JudgeModel(),
		"project":        config.VertexProject(),
		"location":       config.VertexRegion(),
		"judge_endpoint": config.JBJudgeAPIBase(),
		"endpoint":       endpoint,
		"split":          opts.split,
		"tasks":          stream,
		"max_tasks":      opts.maxTasks,
		"domains":        sortedStrings(opts.onlyDomains),
		"seed":           opts.seed,
	}
	if err := os.MkdirAll(namespaceDir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(namespaceDir, "config.json")
	if data, err := os.ReadFile(path); err == nil {
		var existing map[string]any
		if json.Unmarshal(data, &existing) == nil {
			want, _ := json.Marshal(identity)
			var wantMap map[string]any
			_ = json.Unmarshal(want, &wantMap)
			got, _ := json.Marshal(existing)
			var gotMap map[string]any
			_ = json.Unmarshal(got, &gotMap)
			if !jsonEqual(wantMap, gotMap) {
				return fmt.Errorf("This run directory belongs to different models or tasks. Choose a new HARNESS2_RUNS_DIR for a new experiment.")
			}
		}
		return nil
	}
	data, _ := json.MarshalIndent(identity, "", "  ")
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func jsonEqual(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

var _ = schedule.Modes
