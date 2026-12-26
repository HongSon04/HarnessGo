// Package preflight ports harness2/preflight.py: benchmark dependency and
// runtime readiness checks.
package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/install"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// Check runs the readiness checks for one adapter and returns the problems
// found (empty when ready).
func Check(adapter model.BenchmarkAdapter, judge bool) []string {
	if missing := install.MissingRunners(); missing != "" {
		return []string{missing}
	}
	var errors []string

	probe := func(label string, cmd []string, cwd, remedy string) bool {
		if remedy == "" {
			remedy = "run harness2 setup for this benchmark"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
		c.Dir = cwd
		c.WaitDelay = 2 * time.Second
		err := c.Run()
		if ctx.Err() == context.DeadlineExceeded {
			errors = append(errors, label+": timeout; see README.md")
			return false
		}
		if err != nil {
			errors = append(errors, label+" failed; "+remedy)
			return false
		}
		return true
	}

	if err := config.ValidateModels(judge); err != nil {
		errors = append(errors, err.Error())
	}
	_ = adapter.Tasks("all")
	if p, ok := adapter.(model.Preflighter); ok {
		if err := p.Preflight(); err != nil {
			errors = append(errors, err.Error())
		}
	}

	bench := strings.SplitN(adapter.Spec().Name, "-", 2)[0]
	name := map[string]string{"jb": "job-bench-eval", "lab": "harvey-labs", "wb": "workbuddy-bench"}[bench]
	for _, dependency := range []string{name, "opencode"} {
		target := filepath.Join(config.Dependencies(), dependency)
		if _, err := os.Stat(filepath.Join(target, ".git")); err == nil {
			out, err := exec.Command("git", "-C", target, "rev-parse", "HEAD").Output()
			if err != nil {
				errors = append(errors, dependency+": cannot read checkout revision")
			} else if strings.TrimSpace(string(out)) != config.DependencyPins()[dependency] {
				errors = append(errors, dependency+": checkout differs from the supported pin")
			}
		}
		patch := filepath.Join(config.ThirdParty(), "patches", install.Patches[dependency])
		probe(dependency+" patch", []string{"git", "-C", target, "apply", "--reverse", "--check", patch}, "", "")
	}
	if st, err := os.Stat(filepath.Join(config.OpencodeDir(), "node_modules")); err != nil || !st.IsDir() {
		errors = append(errors, fmt.Sprintf("OpenCode dependencies missing; run harness2 setup %s", bench))
	}

	if bench == "lab" {
		for _, binary := range []string{"pandoc", "pdftoppm"} {
			if _, err := exec.LookPath(binary); err != nil {
				errors = append(errors, binary+" missing; install pandoc and poppler-utils (README.md)")
			}
		}
		probe("LAB document and judge dependencies", []string{config.LABPython(), "-c", "import evaluation.scoring; import google.auth, anthropic"}, config.LABRepo(), "")
	} else if bench == "jb" && judge {
		probe("JobBench document and judge dependencies", []string{config.JBJudgePython(), "-c", "import pandas, openpyxl, docx, mammoth, pdfplumber, pptx, openai"}, "", "")
		if config.JBJudgeAPIBase() == "" {
			errors = append(errors, "Set GOOGLE_CLOUD_PROJECT or HARNESS2_JUDGE_BASE_URL for JobBench judging")
		}
		if config.JudgeModel() != "" && config.JBJudgeAPIKey() == "" && !strings.HasPrefix(config.JudgeModel(), "gemini") {
			errors = append(errors, "A non-Gemini JobBench judge requires HARNESS2_JUDGE_BASE_URL and HARNESS2_JUDGE_API_KEY")
		}
	} else if bench == "wb" {
		probe("Docker daemon", []string{"docker", "info", "--format", "{{.ServerVersion}}"}, "", "")
		if adapter.Spec().Name == "wb-office" {
			probe("WorkBuddy document rendering", []string{config.WBRenderPy(), "-c", "import openpyxl, pptx"}, "", "install openpyxl and python-pptx in HARNESS2_WB_RENDER_PY (or the active Python environment)")
		}
		probe("WorkBuddy runtime", []string{config.VenvPython(config.WBRepo()), "-c", "import harbor; from workbuddy_bench.runner.harness_adapters import HARNESS_ADAPTERS; assert all(k in HARNESS_ADAPTERS for k in ('opencode', 'oc-harness', 'codex-harness'))"}, config.WBRepo(), "")
		for _, role := range []struct{ name, expected string }{
			{"solver", strings.TrimPrefix(config.SolverModelOC(), "google-vertex/")},
			{"judge", config.JudgeModel()},
		} {
			path := filepath.Join(config.WBRepo(), "configs", "models", "harness2", role.name+".yaml")
			data, err := os.ReadFile(path)
			if err != nil {
				errors = append(errors, fmt.Sprintf("WorkBuddy %s configuration missing; rerun setup", role.name))
				continue
			}
			var doc struct {
				Model struct {
					Name string `json:"name"`
				} `json:"model"`
			}
			if err := json.Unmarshal(data, &doc); err != nil || doc.Model.Name != "google/"+role.expected {
				errors = append(errors, fmt.Sprintf("WorkBuddy %s configuration is stale; rerun setup", role.name))
			}
		}
	}
	return errors
}

// RequireReady raises before a caller spends anything when this benchmark is
// not ready to run.
func RequireReady(adapter model.BenchmarkAdapter, judge bool) error {
	errors := Check(adapter, judge)
	if len(errors) == 0 {
		return nil
	}
	return &config.ConfigError{Message: "Setup incomplete; nothing has run yet:\n  - " + strings.Join(errors, "\n  - ")}
}
