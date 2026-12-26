package preflight

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/install"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

func TestMain(m *testing.M) {
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe")
	switch base {
	case "git":
		args := strings.Join(os.Args[1:], " ")
		if strings.Contains(args, "rev-parse HEAD") {
			if os.Getenv("FAKE_GIT_REV_FAIL") == "1" {
				os.Exit(1)
			}
			fmt.Println(os.Getenv("FAKE_GIT_HEAD"))
			os.Exit(0)
		}
		if strings.Contains(args, "apply --reverse --check") {
			for _, sub := range strings.Split(os.Getenv("FAKE_PATCH_FAIL"), ",") {
				if sub != "" && strings.Contains(args, sub) {
					os.Exit(1)
				}
			}
			os.Exit(0)
		}
		os.Exit(0)
	case "docker", "pandoc", "pdftoppm", "python", "python3":
		code := os.Getenv("FAKE_FAIL_" + strings.ToUpper(base))
		if code == "1" {
			os.Exit(1)
		}
		if base == "python" || base == "python3" {
			args := strings.Join(os.Args[1:], " ")
			for _, sub := range strings.Split(os.Getenv("FAKE_PY_FAIL"), ",") {
				if sub != "" && strings.Contains(args, sub) {
					os.Exit(1)
				}
			}
		}
		if base == "docker" {
			fmt.Println("27.0.0")
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeAdapter struct {
	name         string
	preflightErr error
	tasksCalled  bool
}

func (a *fakeAdapter) Spec() *model.BenchSpec                          { return &model.BenchSpec{Name: a.name} }
func (a *fakeAdapter) Substrate() model.Substrate                      { return nil }
func (a *fakeAdapter) Tasks(string) []string                           { a.tasksCalled = true; return []string{"t1"} }
func (a *fakeAdapter) DomainOf(string) string                          { return "dom" }
func (a *fakeAdapter) TaskPrompt(string) string                        { return "prompt" }
func (a *fakeAdapter) Execute(string, *string, string, int) (string, error) { return "", nil }
func (a *fakeAdapter) Delivered(string) bool                           { return false }
func (a *fakeAdapter) Trajectory(string, int) string                   { return "" }
func (a *fakeAdapter) DeliverableText(string) string                   { return "" }
func (a *fakeAdapter) BaseHarness() string                             { return "" }
func (a *fakeAdapter) ValidateTree(model.Tree) error                   { return nil }
func (a *fakeAdapter) Score(string, string) (map[string]any, error)    { return nil, nil }
func (a *fakeAdapter) Preflight() error                                { return a.preflightErr }

func linkOrCopyExe(t *testing.T, dst string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(exe, dst); err == nil {
		return
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func setupFakeRepo(t *testing.T, depName string, withTools bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module fake\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, patch := range install.Patches {
		p := filepath.Join(root, "third_party", "patches", patch)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("diff"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, runner := range install.Runners {
		p := filepath.Join(root, "third_party", filepath.FromSlash(runner))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# runner"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{depName, "opencode"} {
		if err := os.MkdirAll(filepath.Join(root, "dependencies", d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "dependencies", "opencode", "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}

	binDir := filepath.Join(root, "bin")
	if withTools {
		for _, tool := range []string{"git", "docker", "pandoc", "pdftoppm", "python"} {
			linkOrCopyExe(t, filepath.Join(binDir, exeName(tool)))
		}
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	} else {
		linkOrCopyExe(t, filepath.Join(binDir, exeName("git")))
		t.Setenv("PATH", binDir)
	}
	t.Chdir(root)
	return root, binDir
}

func setValidModels(t *testing.T, solver, judge string) {
	t.Helper()
	t.Setenv("HARNESS2_SOLVER_MODEL", solver)
	t.Setenv("HARNESS2_IMPROVER_MODEL", solver)
	t.Setenv("HARNESS2_JUDGE_MODEL", judge)
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-proj")
	t.Setenv("HARNESS2_JUDGE_BASE_URL", "")
	t.Setenv("HARNESS2_JUDGE_API_KEY", "")
	t.Setenv("FAKE_GIT_REV_FAIL", "")
	t.Setenv("FAKE_PATCH_FAIL", "")
	t.Setenv("FAKE_PY_FAIL", "")
	t.Setenv("FAKE_FAIL_DOCKER", "")
}

func writeWBModelYAML(t *testing.T, repo, role, modelName string) {
	t.Helper()
	p := filepath.Join(repo, "configs", "models", "harness2", role+".yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"model": map[string]any{"name": modelName}})
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckMissingRunners(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module fake\n"), 0o644)
	t.Chdir(root)

	a := &fakeAdapter{name: "lab-oc"}
	errs := Check(a, false)
	if len(errs) != 1 || !strings.Contains(errs[0], "third_party/") {
		t.Fatalf("expected missing runners error, got %v", errs)
	}
	err := RequireReady(a, false)
	var cfgErr *config.ConfigError
	if !errors.As(err, &cfgErr) || !strings.Contains(cfgErr.Message, "Setup incomplete; nothing has run yet:") {
		t.Fatalf("expected *config.ConfigError, got %T %v", err, err)
	}
}

func TestCheckLABReadyAndErrors(t *testing.T) {
	root, _ := setupFakeRepo(t, "harvey-labs", true)
	linkOrCopyExe(t, config.LABPython())
	setValidModels(t, "google-vertex/gemini-2.5-pro", "gemini-2.5-flash")
	t.Setenv("FAKE_GIT_HEAD", config.DependencyPins()["harvey-labs"])

	// Force opencode pin mismatch and inspect all other passing checks first.
	// Note: our fake git returns one FAKE_GIT_HEAD; use a single matching pin check via LAB?
	// Wait: check opencode pin separately by inspecting expected mismatch behavior.
	a := &fakeAdapter{name: "lab-oc"}
	errs := Check(a, false)
	if !a.tasksCalled {
		t.Fatal("expected adapter.Tasks(\"all\") to be called")
	}
	// opencode pin differs from harvey-labs pin, so exactly 1 pin error is expected.
	if len(errs) != 1 || !strings.Contains(errs[0], "opencode: checkout differs from the supported pin") {
		t.Fatalf("expected only opencode pin mismatch, got %v", errs)
	}

	// Remove .git dirs so revision pin check is skipped -> completely ready state!
	_ = os.RemoveAll(filepath.Join(root, "dependencies", "harvey-labs", ".git"))
	_ = os.RemoveAll(filepath.Join(root, "dependencies", "opencode", ".git"))
	if errs := Check(a, false); len(errs) != 0 {
		t.Fatalf("expected ready state, got %v", errs)
	}
	if err := RequireReady(a, false); err != nil {
		t.Fatalf("expected RequireReady nil, got %v", err)
	}

	// Failure paths: model validation, adapter Preflight, missing node_modules, patch failure, LAB python failure.
	a.preflightErr = errors.New("adapter preflight failed")
	t.Setenv("HARNESS2_SOLVER_MODEL", "")
	t.Setenv("FAKE_PATCH_FAIL", "opencode-compat.diff")
	t.Setenv("FAKE_PY_FAIL", "evaluation.scoring")
	_ = os.RemoveAll(filepath.Join(root, "dependencies", "opencode", "node_modules"))
	errs = Check(a, true)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{
		"HARNESS2_SOLVER_MODEL",
		"adapter preflight failed",
		"opencode patch failed",
		"OpenCode dependencies missing",
		"LAB document and judge dependencies failed",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected LAB error %q in:\n%s", want, joined)
		}
	}

	// Missing pandoc/pdftoppm binaries.
	setupFakeRepo(t, "harvey-labs", false)
	linkOrCopyExe(t, config.LABPython())
	setValidModels(t, "openai/gpt-5", "gpt-5")
	_ = os.RemoveAll(filepath.Join(config.Dependencies(), "harvey-labs", ".git"))
	_ = os.RemoveAll(filepath.Join(config.Dependencies(), "opencode", ".git"))
	errs = Check(&fakeAdapter{name: "lab-oc"}, false)
	joined = strings.Join(errs, "\n")
	if !strings.Contains(joined, "pandoc missing") || !strings.Contains(joined, "pdftoppm missing") {
		t.Fatalf("expected missing pandoc/pdftoppm errors, got:\n%s", joined)
	}
}

func TestCheckJBReadyAndJudgeErrors(t *testing.T) {
	root, _ := setupFakeRepo(t, "job-bench-eval", true)
	_ = os.RemoveAll(filepath.Join(root, "dependencies", "job-bench-eval", ".git"))
	_ = os.RemoveAll(filepath.Join(root, "dependencies", "opencode", ".git"))
	linkOrCopyExe(t, config.JBJudgePython())
	setValidModels(t, "openai/gpt-5", "gemini-2.5-flash")

	a := &fakeAdapter{name: "jb-oc"}
	if errs := Check(a, true); len(errs) != 0 {
		t.Fatalf("expected JB ready state, got %v", errs)
	}

	// Non-Gemini judge without base URL or API key + failing JB python probe.
	setValidModels(t, "openai/gpt-5", "gpt-5")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("HARNESS2_VERTEX_PROJECT", "")
	t.Setenv("FAKE_PY_FAIL", "pdfplumber")
	errs := Check(a, true)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{
		"JobBench document and judge dependencies failed",
		"Set GOOGLE_CLOUD_PROJECT or HARNESS2_JUDGE_BASE_URL",
		"non-Gemini JobBench judge requires",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected JB error %q in:\n%s", want, joined)
		}
	}

	// judge=false skips judge checks.
	if errs := Check(a, false); len(errs) != 0 {
		t.Fatalf("expected judge=false to skip JB judge errors, got %v", errs)
	}
}

func TestCheckWBReadyAndErrors(t *testing.T) {
	root, binDir := setupFakeRepo(t, "workbuddy-bench", true)
	_ = os.RemoveAll(filepath.Join(root, "dependencies", "opencode", ".git"))
	wbRepo := config.WBRepo()
	linkOrCopyExe(t, config.VenvPython(wbRepo))
	t.Setenv("HARNESS2_WB_RENDER_PY", filepath.Join(binDir, exeName("python")))
	setValidModels(t, "google-vertex/gemini-2.5-pro", "gemini-2.5-flash")
	t.Setenv("FAKE_GIT_REV_FAIL", "1")

	// Corrupt .git triggers "cannot read checkout revision".
	writeWBModelYAML(t, wbRepo, "solver", "google/gemini-2.5-pro")
	writeWBModelYAML(t, wbRepo, "judge", "google/gemini-2.5-flash")
	errs := Check(&fakeAdapter{name: "wb-office"}, true)
	if len(errs) != 1 || !strings.Contains(errs[0], "cannot read checkout revision") {
		t.Fatalf("expected git rev-parse failure error, got %v", errs)
	}

	_ = os.RemoveAll(filepath.Join(root, "dependencies", "workbuddy-bench", ".git"))
	if errs := Check(&fakeAdapter{name: "wb-office"}, true); len(errs) != 0 {
		t.Fatalf("expected wb-office ready, got %v", errs)
	}

	// Missing solver yaml, stale judge yaml, failing docker, render, and runtime probes.
	_ = os.Remove(filepath.Join(wbRepo, "configs", "models", "harness2", "solver.yaml"))
	writeWBModelYAML(t, wbRepo, "judge", "google/wrong-model")
	t.Setenv("FAKE_FAIL_DOCKER", "1")
	t.Setenv("FAKE_PY_FAIL", "openpyxl,HARNESS_ADAPTERS")
	errs = Check(&fakeAdapter{name: "wb-office"}, true)
	joined := strings.Join(errs, "\n")
	for _, want := range []string{
		"Docker daemon failed",
		"WorkBuddy document rendering failed",
		"WorkBuddy runtime failed",
		"WorkBuddy solver configuration missing",
		"WorkBuddy judge configuration is stale",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected WB error %q in:\n%s", want, joined)
		}
	}

	// Non-office wb adapter skips document rendering check.
	errs = Check(&fakeAdapter{name: "wb-web"}, true)
	if strings.Contains(strings.Join(errs, "\n"), "WorkBuddy document rendering failed") {
		t.Fatalf("wb-web should skip document rendering check, got %v", errs)
	}
}
