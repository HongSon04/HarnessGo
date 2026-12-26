// Package install ports harness2/install.py: repeatable installation of
// benchmark tools and release-owned runner overlays.
package install

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// Patches maps a dependency name to its patch file under third_party/patches.
var Patches = map[string]string{
	"opencode":        "opencode-compat.diff",
	"job-bench-eval":  "job-bench-eval-judge.diff",
	"harvey-labs":     "harvey-labs-judge-vertex-anthropic.diff",
	"workbuddy-bench": "workbuddy-bench-runtime.diff",
}

// Runners are the third_party runner files setup needs.
var Runners = []string{
	"jb_runner/run_benchmark_codex_cli_adapt.sh",
	"lab_runner/opencode/run_opencode.py",
	"wb_runner/agents/oc_agent.py",
}

// MissingRunners explains which setup runners or patches are absent from
// third_party/, if any.
func MissingRunners() string {
	var need []string
	for _, name := range Patches {
		need = append(need, filepath.Join(config.ThirdParty(), "patches", name))
	}
	for _, name := range Runners {
		need = append(need, filepath.Join(config.ThirdParty(), filepath.FromSlash(name)))
	}
	var absent []string
	for _, p := range need {
		if _, err := os.Stat(p); err != nil {
			absent = append(absent, p)
		}
	}
	if len(absent) == 0 {
		return ""
	}
	return fmt.Sprintf("benchmark runners and patches are not included in this copy (%d of %d missing under third_party/); see third_party/README.md", len(absent), len(need))
}

// Run prints and runs a command.
func Run(cmd []string, cwd string, dryRun bool) error {
	if len(cmd) == 0 {
		return fmt.Errorf("empty command")
	}
	fmt.Printf("[%s] %s\n", cwd, strings.Join(cmd, " "))
	if dryRun {
		return nil
	}
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Dir = cwd
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	return c.Run()
}

// Clone checks out a dependency at its pinned commit.
func Clone(name string, dryRun bool) error {
	pin := config.DependencyPins()[name]
	origin := config.DependencyOrigins()[name]
	if pin == "" || origin == "" {
		return fmt.Errorf("unknown dependency %q", name)
	}
	repo := filepath.Join(config.Dependencies(), name)
	if _, err := os.Stat(filepath.Join(repo, ".git")); err == nil {
		rev := exec.Command("git", "-C", repo, "rev-parse", "--verify", "HEAD")
		out, err := rev.Output()
		if err == nil {
			head := strings.TrimSpace(string(out))
			if head == pin {
				return nil
			}
			return fmt.Errorf("%s is at %s, expected %s; move this checkout aside before setup", repo, head, pin)
		}
		o := exec.Command("git", "-C", repo, "remote", "get-url", "origin")
		our, _ := o.Output()
		if strings.TrimSpace(string(our)) != origin {
			return fmt.Errorf("Incomplete checkout at %s; move it aside before setup", repo)
		}
	} else {
		if entries, err := os.ReadDir(repo); err == nil && len(entries) > 0 {
			return fmt.Errorf("Refusing to overwrite nonempty %s", repo)
		}
		if err := Run([]string{"git", "init", "-q", repo}, "", dryRun); err != nil {
			return err
		}
		if err := Run([]string{"git", "-C", repo, "remote", "add", "origin", origin}, "", dryRun); err != nil {
			return err
		}
	}
	if err := Run([]string{"git", "-C", repo, "fetch", "--depth", "1", "origin", pin}, "", dryRun); err != nil {
		return err
	}
	return Run([]string{"git", "-C", repo, "checkout", "--detach", "FETCH_HEAD"}, "", dryRun)
}

// Patch applies the release patch for a dependency, idempotently.
func Patch(name string, dryRun bool) error {
	patchFile, ok := Patches[name]
	if !ok || patchFile == "" {
		return fmt.Errorf("unknown dependency %q", name)
	}
	repo := filepath.Join(config.Dependencies(), name)
	source := filepath.Join(config.ThirdParty(), "patches", patchFile)
	if dryRun {
		_ = Run([]string{"git", "-C", repo, "apply", "--check", source}, "", true)
		return Run([]string{"git", "-C", repo, "apply", source}, "", true)
	}
	check := exec.Command("git", "-C", repo, "apply", "--reverse", "--check", source)
	if check.Run() == nil {
		return nil
	}
	if err := Run([]string{"git", "-C", repo, "apply", "--check", source}, "", false); err != nil {
		return err
	}
	return Run([]string{"git", "-C", repo, "apply", source}, "", false)
}

// Overlays copies the release-owned runner assets into a dependency checkout.
func Overlays(name string, dryRun bool) error {
	assets := config.ThirdParty()
	repo := filepath.Join(config.Dependencies(), name)
	type pair struct{ src, dst string }
	var pairs []pair
	switch name {
	case "harvey-labs":
		pairs = []pair{
			{filepath.Join(assets, "lab_runner", "opencode"), filepath.Join(repo, "opencode")},
			{filepath.Join(assets, "lab_runner", "tts_lab"), filepath.Join(repo, "external", "tts_lab")},
			{filepath.Join(assets, "lab_runner", "adapt_runs_cx"), filepath.Join(repo, "external", "adapt_runs_cx")},
		}
	case "workbuddy-bench":
		pairs = []pair{
			{filepath.Join(assets, "wb_runner", "agents"), filepath.Join(repo, "src", "workbuddy_bench", "agents")},
			{filepath.Join(assets, "wb_runner", "configs", "harnesses"), filepath.Join(repo, "configs", "harnesses")},
		}
	}
	for _, p := range pairs {
		fmt.Printf("Copy runner assets: %s -> %s\n", p.src, p.dst)
		if dryRun {
			continue
		}
		if err := copyTree(p.src, p.dst); err != nil {
			return err
		}
	}
	return nil
}

// WorkbuddyModels generates the two Vertex routes from the user's model IDs,
// never credentials.
func WorkbuddyModels(dryRun bool) error {
	solver := strings.TrimPrefix(config.SolverModelOC(), "google-vertex/")
	judge := config.JudgeModel()
	problem := ""
	if !strings.HasPrefix(config.SolverModelOC(), "google-vertex/gemini") || !strings.HasPrefix(judge, "gemini") {
		problem = "WorkBuddy setup requires a google-vertex/gemini... executor and a gemini... judge; choose IDs available in your project"
	} else if config.VertexProject() == "" {
		problem = "Set GOOGLE_CLOUD_PROJECT for WorkBuddy's Vertex routes"
	}
	if problem != "" {
		if !dryRun {
			return &config.ConfigError{Message: problem}
		}
		fmt.Printf("Configure WorkBuddy solver and judge routes -- %s\n", problem)
		return nil
	}
	for _, role := range []struct{ name, model string }{{"solver", solver}, {"judge", judge}} {
		maxOut := 16384
		effort := "low"
		if role.name == "solver" {
			maxOut = 64000
			effort = "high"
		}
		payload := map[string]any{
			"model": map[string]any{
				"name":                       "google/" + role.model,
				"protocols":                  []string{"openai"},
				"backend_url_env":            "HARNESS2_WB_VERTEX_URL",
				"backend_key_command":        "gcloud auth application-default print-access-token",
				"backend_key_ttl":            1800,
				"thought_signature_passback": true,
				"params": map[string]any{
					"max_output_tokens": maxOut,
					"extra_body":        map[string]any{"reasoning_effort": effort},
				},
			},
		}
		path := filepath.Join(config.WBRepo(), "configs", "models", "harness2", role.name+".yaml")
		fmt.Printf("Configure WorkBuddy %s: %s\n", role.name, role.model)
		if dryRun {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		data, _ := json.MarshalIndent(payload, "", "  ")
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Codex installs the codex CLI and writes its config.
func Codex(dryRun bool) error {
	root := filepath.Join(config.Dependencies(), "codex")
	if err := Run([]string{"npm", "install", "--prefix", root, "@openai/codex@" + config.CodexVersion}, "", dryRun); err != nil {
		return err
	}
	if !dryRun {
		matches, _ := filepath.Glob(filepath.Join(root, "node_modules", "@openai", "**", "bin", "codex"))
		if len(matches) != 1 {
			return fmt.Errorf("Expected one native Codex binary in %s; found %d", root, len(matches))
		}
		dest := config.CodexDist()
		platform := filepath.Dir(filepath.Dir(matches[0]))
		if err := copyTree(platform, dest); err != nil {
			return err
		}
	}
	return ConfigureCodex(dryRun)
}

// ConfigureCodex writes CODEX_HOME/config.toml from the live environment.
func ConfigureCodex(dryRun bool) error {
	if _, err := config.Require("HARNESS2_CODEX_BASE_URL", "Codex setup"); err != nil {
		return err
	}
	modelJSON, _ := json.Marshal(config.SolverModelCX())
	baseJSON, _ := json.Marshal(config.CodexBaseURL())
	body := fmt.Sprintf("model = %s\nmodel_provider = %q\n[model_providers.%s]\nname = \"Configured Responses endpoint\"\nbase_url = %s\nwire_api = \"responses\"\nenv_key = \"VERTEX_PROXY_KEY\"\n",
		modelJSON, "harness2", "harness2", baseJSON)
	if dryRun {
		return nil
	}
	if err := os.MkdirAll(config.CodexHomeDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(config.CodexHomeDir(), "config.toml"), []byte(body), 0o644)
}

// CodexConfigError reports why CODEX_HOME/config.toml no longer matches the
// live Codex configuration, or "" when it agrees.
func CodexConfigError() string {
	path := filepath.Join(config.CodexHomeDir(), "config.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("CODEX_HOME has no readable config.toml: %s -- the configured provider block there routes Codex to your Responses endpoint; rerun harness2 setup <bench> --substrate cx", path)
	}
	body := string(data)
	remedy := "rerun harness2 setup <bench> --substrate cx"
	baseURL := config.CodexBaseURL()
	modelCX := config.SolverModelCX()
	baseJSON, _ := json.Marshal(baseURL)
	modelJSON, _ := json.Marshal(modelCX)
	var stale []string
	if baseURL == "" || !strings.Contains(body, string(baseJSON)) {
		stale = append(stale, fmt.Sprintf("base_url is stale, configuration says %q", baseURL))
	}
	if modelCX == "" || !strings.Contains(body, string(modelJSON)) {
		stale = append(stale, fmt.Sprintf("model is stale, configuration says %q", modelCX))
	}
	if len(stale) > 0 {
		return fmt.Sprintf("%s is stale (%s); %s", path, strings.Join(stale, "; "), remedy)
	}
	return ""
}

func copyTree(src, dst string) error {
	if _, err := os.Stat(src); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		if strings.Contains(rel, "__pycache__") || strings.HasSuffix(rel, ".pyc") || filepath.Base(p) == "PROVENANCE.md" {
			return nil
		}
		t := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return err
		}
		return os.WriteFile(t, data, 0o644)
	})
}
