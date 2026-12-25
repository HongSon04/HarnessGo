package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chdirTempRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })
	return root
}

func TestRunAndMissingRunners(t *testing.T) {
	if err := Run(nil, "", false); err == nil {
		t.Fatal("expected error for empty command")
	}
	if err := Run([]string{"nonexistent-binary-xyz"}, "", true); err != nil {
		t.Fatalf("dry-run should succeed: %v", err)
	}
	if err := Run([]string{"go", "version"}, "", false); err != nil {
		t.Fatalf("Run go version failed: %v", err)
	}

	root := chdirTempRoot(t)
	if msg := MissingRunners(); !strings.Contains(msg, "7 of 7 missing") {
		t.Fatalf("unexpected MissingRunners message: %q", msg)
	}
	for _, p := range Patches {
		fp := filepath.Join(root, "third_party", "patches", p)
		_ = os.MkdirAll(filepath.Dir(fp), 0o755)
		_ = os.WriteFile(fp, []byte("diff"), 0o644)
	}
	for _, r := range Runners {
		fp := filepath.Join(root, "third_party", filepath.FromSlash(r))
		_ = os.MkdirAll(filepath.Dir(fp), 0o755)
		_ = os.WriteFile(fp, []byte("runner"), 0o644)
	}
	if msg := MissingRunners(); msg != "" {
		t.Fatalf("expected empty MissingRunners when all present, got %q", msg)
	}
}

func TestClonePatchAndOverlays(t *testing.T) {
	root := chdirTempRoot(t)

	// Invalid / traversal dependency names rejected.
	if err := Clone("../evil", true); err == nil || !strings.Contains(err.Error(), "unknown dependency") {
		t.Fatalf("expected unknown dependency error for Clone, got %v", err)
	}
	if err := Patch("../evil", true); err == nil || !strings.Contains(err.Error(), "unknown dependency") {
		t.Fatalf("expected unknown dependency error for Patch, got %v", err)
	}

	// Valid dry-run Clone and Patch.
	if err := Clone("opencode", true); err != nil {
		t.Fatalf("Clone dry-run failed: %v", err)
	}
	if err := Patch("opencode", true); err != nil {
		t.Fatalf("Patch dry-run failed: %v", err)
	}

	// Nonempty non-git dir refused.
	nonEmpty := filepath.Join(root, "dependencies", "opencode")
	_ = os.MkdirAll(nonEmpty, 0o755)
	_ = os.WriteFile(filepath.Join(nonEmpty, "keep.txt"), []byte("x"), 0o644)
	if err := Clone("opencode", false); err == nil || !strings.Contains(err.Error(), "nonempty") {
		t.Fatalf("expected nonempty error, got %v", err)
	}

	// Overlays dry-run and real copy (skipping __pycache__, .pyc, PROVENANCE.md).
	if err := Overlays("harvey-labs", true); err != nil {
		t.Fatalf("Overlays dry-run failed: %v", err)
	}
	if err := Overlays("workbuddy-bench", false); err == nil {
		t.Fatal("expected error when overlay source dir is missing")
	}
	for _, rel := range []string{
		"wb_runner/agents/oc_agent.py",
		"wb_runner/agents/PROVENANCE.md",
		"wb_runner/agents/__pycache__/x.pyc",
		"wb_runner/configs/harnesses/h.yaml",
	} {
		fp := filepath.Join(root, "third_party", filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(fp), 0o755)
		_ = os.WriteFile(fp, []byte("ok"), 0o644)
	}
	if err := Overlays("workbuddy-bench", false); err != nil {
		t.Fatalf("Overlays(workbuddy-bench) failed: %v", err)
	}
	wbAgents := filepath.Join(root, "dependencies", "workbuddy-bench", "src", "workbuddy_bench", "agents")
	if _, err := os.Stat(filepath.Join(wbAgents, "oc_agent.py")); err != nil {
		t.Fatalf("expected oc_agent.py copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wbAgents, "PROVENANCE.md")); !os.IsNotExist(err) {
		t.Fatal("expected PROVENANCE.md skipped")
	}
	if _, err := os.Stat(filepath.Join(wbAgents, "__pycache__")); !os.IsNotExist(err) {
		t.Fatal("expected __pycache__ skipped")
	}
}

func TestWorkbuddyModelsAndCodexConfig(t *testing.T) {
	root := chdirTempRoot(t)

	// Invalid models: dryRun returns nil, non-dryRun errors.
	t.Setenv("HARNESS2_SOLVER_MODEL", "openai/gpt-5")
	t.Setenv("HARNESS2_JUDGE_MODEL", "gpt-5")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	if err := WorkbuddyModels(true); err != nil {
		t.Fatalf("WorkbuddyModels dry-run should warn and return nil: %v", err)
	}
	if err := WorkbuddyModels(false); err == nil {
		t.Fatal("expected WorkbuddyModels error for non-vertex model")
	}

	// Valid models write solver.yaml and judge.yaml.
	t.Setenv("HARNESS2_SOLVER_MODEL", "google-vertex/gemini-2.5-pro")
	t.Setenv("HARNESS2_JUDGE_MODEL", "gemini-2.5-flash")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "proj-1")
	if err := WorkbuddyModels(true); err != nil {
		t.Fatalf("WorkbuddyModels valid dry-run failed: %v", err)
	}
	if err := WorkbuddyModels(false); err != nil {
		t.Fatalf("WorkbuddyModels valid failed: %v", err)
	}
	for _, role := range []string{"solver.yaml", "judge.yaml"} {
		p := filepath.Join(root, "dependencies", "workbuddy-bench", "configs", "models", "harness2", role)
		if _, err := os.Stat(p); err != nil {
			t.Errorf("missing generated %s: %v", role, err)
		}
	}

	// Codex config missing, write, ok, stale prefix, and empty URL checks.
	t.Setenv("HARNESS2_CODEX_BASE_URL", "")
	if err := ConfigureCodex(false); err == nil {
		t.Fatal("expected error when HARNESS2_CODEX_BASE_URL is empty")
	}
	if msg := CodexConfigError(); !strings.Contains(msg, "no readable config.toml") {
		t.Fatalf("unexpected missing config.toml message: %q", msg)
	}
	t.Setenv("HARNESS2_CODEX_BASE_URL", "https://api.example.com")
	t.Setenv("HARNESS2_CODEX_MODEL", "codex-1")
	if err := ConfigureCodex(true); err != nil {
		t.Fatalf("ConfigureCodex dry-run failed: %v", err)
	}
	if err := ConfigureCodex(false); err != nil {
		t.Fatalf("ConfigureCodex failed: %v", err)
	}
	if msg := CodexConfigError(); msg != "" {
		t.Fatalf("expected clean CodexConfigError, got %q", msg)
	}
	// Prefix mismatch regression: config says https://api.example, file has https://api.example.com.
	t.Setenv("HARNESS2_CODEX_BASE_URL", "https://api.example")
	if msg := CodexConfigError(); !strings.Contains(msg, "base_url is stale") {
		t.Fatalf("expected stale base_url error on prefix mismatch, got %q", msg)
	}
	// Empty config URL should also report stale (not match empty substring).
	t.Setenv("HARNESS2_CODEX_BASE_URL", "")
	if msg := CodexConfigError(); !strings.Contains(msg, "base_url is stale") {
		t.Fatalf("expected stale base_url error on empty URL, got %q", msg)
	}
}

func TestExtrasDownloadAndHFAllowedTraversal(t *testing.T) {
	root := chdirTempRoot(t)

	// Path traversal regression checks on hfAllowed.
	cases := []struct {
		p     string
		allow []string
		want  bool
	}{
		{"dataset/task/a.txt", []string{"dataset/**"}, true},
		{"dataset", []string{"dataset/**"}, true},
		{"dataset/../../evil.txt", []string{"dataset/**"}, false},
		{`dataset\..\..\evil.txt`, []string{"dataset/**"}, false},
		{"/dataset/a.txt", []string{"dataset/**"}, false},
		{"C:/dataset/a.txt", []string{"dataset/**"}, false},
		{"other/a.txt", []string{"dataset/**"}, false},
		{"exact.txt", []string{"exact.txt"}, true},
		{"", []string{"dataset/**"}, false},
	}
	for _, tc := range cases {
		if got := hfAllowed(tc.p, tc.allow); got != tc.want {
			t.Errorf("hfAllowed(%q) = %v, want %v", tc.p, got, tc.want)
		}
	}

	// ShareWithContainers is safe (no-op on Windows).
	sample := filepath.Join(root, "share_me")
	_ = os.MkdirAll(sample, 0o755)
	_ = os.WriteFile(filepath.Join(sample, "f.txt"), []byte("hi"), 0o644)
	ShareWithContainers(sample)

	// DownloadJobbench: dry-run, nonempty refusal, and marker short-circuit.
	if err := DownloadJobbench(true); err != nil {
		t.Fatalf("DownloadJobbench dry-run failed: %v", err)
	}
	dest := filepath.Join(root, "dependencies", "job-bench-eval", "dataset", "main")
	_ = os.MkdirAll(dest, 0o755)
	_ = os.WriteFile(filepath.Join(dest, "existing.txt"), []byte("x"), 0o644)
	if err := DownloadJobbench(false); err == nil || !strings.Contains(err.Error(), "without a download record") {
		t.Fatalf("expected nonempty without download record error, got %v", err)
	}
	_ = os.WriteFile(filepath.Join(dest, ".harness2-download.json"), []byte(`{"revision":"abc"}`), 0o644)
	if err := DownloadJobbench(false); err != nil {
		t.Fatalf("expected short-circuit when download record exists, got %v", err)
	}
}
