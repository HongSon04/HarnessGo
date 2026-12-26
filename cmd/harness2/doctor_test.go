package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
)

func TestDoctorHealthyTempEnvAndJSON(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	storeRoot := filepath.Join(home, ".harness2", "experience")
	t.Setenv("HARNESS2_HOME", filepath.Join(home, ".harness2"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("HARNESS2_EMBED_URL", "")
	t.Setenv("HARNESS2_EMBED_API_KEY", "")

	store := exp.NewStore(storeRoot)
	if _, err := store.Add(exp.ExperienceRecord{
		Domain:     "go",
		Cue:        "check doctor healthy store",
		Lesson:     "Keep store records concise and BOM-free for reliable diagnostics.",
		Evidence:   "doctor unit test",
		Confidence: "high",
	}); err != nil {
		t.Fatalf("seed store: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cursorCfg := filepath.Join(home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cursorCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	rawCfg, _ := json.Marshal(map[string]any{
		"mcpServers": map[string]any{
			"harness2": map[string]any{
				"command": exe,
				"args":    []string{"mcp"},
			},
		},
	})
	if err := os.WriteFile(cursorCfg, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	var jsonBuf bytes.Buffer
	report := runDoctor(doctorOptions{
		jsonOut:   true,
		homeDir:   home,
		cwd:       cwd,
		storeRoot: storeRoot,
	}, &jsonBuf)
	if !report.OK || report.Errors != 0 {
		t.Fatalf("expected healthy doctor report, got errors=%d warnings=%d checks=%+v", report.Errors, report.Warnings, report.Checks)
	}
	if len(report.Checks) != 6 {
		t.Fatalf("expected 6 doctor checks, got %d", len(report.Checks))
	}
	if report.Checks[5].Name != "code_drift" {
		t.Fatalf("expected 6th check to be code_drift, got %q", report.Checks[5].Name)
	}
	var parsed doctorReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid doctor JSON %q: %v", jsonBuf.String(), err)
	}
	if !parsed.OK {
		t.Fatalf("parsed JSON report OK=false: %s", jsonBuf.String())
	}

	// Verify text format output too.
	var textBuf bytes.Buffer
	_ = runDoctor(doctorOptions{
		homeDir:   home,
		cwd:       cwd,
		storeRoot: storeRoot,
	}, &textBuf)
	if !strings.Contains(textBuf.String(), "harness2 doctor: OK") {
		t.Fatalf("unexpected text doctor output: %s", textBuf.String())
	}
}

func TestDoctorFixStaleLockAndBOM(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	storeRoot := filepath.Join(home, ".harness2", "experience")
	t.Setenv("HARNESS2_HOME", filepath.Join(home, ".harness2"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("HARNESS2_EMBED_URL", "")
	t.Setenv("HARNESS2_EMBED_API_KEY", "")

	store := exp.NewStore(storeRoot)
	if _, err := store.Add(exp.ExperienceRecord{
		Domain:     "ops",
		Cue:        "stale lock cleanup test",
		Lesson:     "Reclaim abandoned store lock files older than 30 seconds.",
		Evidence:   "doctor fix test",
		Confidence: "high",
	}); err != nil {
		t.Fatalf("seed store: %v", err)
	}

	// Plant stale .store.lock (>30s old).
	lockPath := filepath.Join(storeRoot, ".store.lock")
	if err := os.WriteFile(lockPath, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(lockPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	// Plant UTF-8 BOM on INDEX.md.
	indexPath := filepath.Join(storeRoot, "INDEX.md")
	origIdx, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	bom := []byte{0xEF, 0xBB, 0xBF}
	if err := os.WriteFile(indexPath, append(bom, origIdx...), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without --fix: warns and leaves files untouched.
	var warnOut bytes.Buffer
	warnRep := runDoctor(doctorOptions{
		homeDir:   home,
		cwd:       cwd,
		storeRoot: storeRoot,
	}, &warnOut)
	if !warnRep.OK || warnRep.Warnings == 0 {
		t.Fatalf("expected OK with warnings before --fix, got %+v", warnRep)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("expected lock to remain without --fix: %v", err)
	}
	rawIdx, _ := os.ReadFile(indexPath)
	if !bytes.HasPrefix(rawIdx, bom) {
		t.Fatalf("expected BOM to remain without --fix")
	}

	// With --fix: reclaims stale lock and strips BOM.
	var fixOut bytes.Buffer
	fixRep := runDoctor(doctorOptions{
		fix:       true,
		homeDir:   home,
		cwd:       cwd,
		storeRoot: storeRoot,
	}, &fixOut)
	if !fixRep.OK || fixRep.Errors != 0 {
		t.Fatalf("expected OK after --fix, got %+v", fixRep)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("expected stale lock removed by --fix, stat err=%v", err)
	}
	rawIdx, _ = os.ReadFile(indexPath)
	if bytes.HasPrefix(rawIdx, bom) {
		t.Fatalf("expected BOM stripped by --fix")
	}
	if len(fixRep.Checks[1].Fixed) < 2 {
		t.Fatalf("expected >=2 fixed entries in experience_store check, got %+v", fixRep.Checks[1].Fixed)
	}
}

func TestDoctorDetectsBrokenIDEConfigAndRedactsEmbedSecret(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	storeRoot := filepath.Join(home, ".harness2", "experience")
	t.Setenv("HARNESS2_HOME", filepath.Join(home, ".harness2"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))

	secretKey := "sk_live_" + "supersecretkey9876543210"
	t.Setenv("HARNESS2_EMBED_URL", "https://embeddings.example.com/v1/embeddings?api_key=ignore")
	t.Setenv("HARNESS2_EMBED_API_KEY", secretKey)

	// Invalid JSON in cursor config + missing binary in perch config.
	cursorCfg := filepath.Join(home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cursorCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorCfg, []byte(`{invalid-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	perchCfg := filepath.Join(cwd, ".perch", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(perchCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(perchCfg, []byte(`{"mcpServers":{"harness2":{"command":"/nonexistent/path/to/harness2-missing"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	rep := runDoctor(doctorOptions{
		jsonOut:   true,
		homeDir:   home,
		cwd:       cwd,
		storeRoot: storeRoot,
	}, &buf)
	if rep.OK || rep.Errors == 0 {
		t.Fatalf("expected doctor errors on broken IDE configs, got %+v", rep)
	}
	output := buf.String()
	if strings.Contains(output, secretKey) || strings.Contains(output, "api_key=ignore") {
		t.Fatalf("doctor output leaked embedding secret or query param: %s", output)
	}
	if !strings.Contains(output, `"api_key_configured": true`) {
		t.Fatalf("expected api_key_configured=true in output: %s", output)
	}

	// Verify cmdDoctor returns 0 with --help and 1 on broken profile.
	if rc := cmdDoctor([]string{"--help"}); rc != 0 {
		t.Fatalf("cmdDoctor --help exit=%d", rc)
	}
	if rc := cmdDoctor([]string{"--profile", "definitely-missing-profile"}); rc != 1 {
		t.Fatalf("cmdDoctor missing profile exit=%d, want 1", rc)
	}
}

func TestDoctorCodeDriftCheck(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(repo, "internal", "auth", "verify.go")
	if err := os.MkdirAll(filepath.Dir(srcFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcFile, []byte("package auth\nfunc VerifyToken() bool { return true }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	storeRoot := filepath.Join(home, ".harness2", "experience")
	t.Setenv("HARNESS2_HOME", filepath.Join(home, ".harness2"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("HARNESS2_EMBED_URL", "")
	t.Setenv("HARNESS2_EMBED_API_KEY", "")

	store := exp.NewStore(storeRoot)
	if _, err := store.Add(exp.ExperienceRecord{
		Domain:     "auth",
		Cue:        "verify bearer token in constant time",
		Lesson:     "Use subtle.ConstantTimeCompare inside VerifyToken.",
		Evidence:   "go test ./internal/auth",
		Confidence: "high",
		Files:      []string{"internal/auth/verify.go"},
		Symbols:    []string{"VerifyToken"},
	}); err != nil {
		t.Fatalf("seed anchored record: %v", err)
	}

	// Clean repo: code_drift reports ok with anchored_records=1, drifted_count=0.
	cleanRep := runDoctor(doctorOptions{
		homeDir:   home,
		cwd:       repo,
		storeRoot: storeRoot,
	}, nil)
	if !cleanRep.OK || cleanRep.Errors != 0 || cleanRep.Warnings != 0 {
		t.Fatalf("expected clean doctor report, got errors=%d warnings=%d checks=%+v", cleanRep.Errors, cleanRep.Warnings, cleanRep.Checks)
	}
	driftCheck := cleanRep.Checks[5]
	if driftCheck.Name != "code_drift" || driftCheck.Status != "ok" {
		t.Fatalf("expected code_drift ok, got %+v", driftCheck)
	}
	if driftCheck.Details["anchored_records"] != 1 || driftCheck.Details["drifted_count"] != 0 {
		t.Fatalf("unexpected clean code_drift details: %+v", driftCheck.Details)
	}

	// Remove anchored source file -> code_drift warns (never errors!), OK stays true.
	if err := os.Remove(srcFile); err != nil {
		t.Fatal(err)
	}
	var jsonBuf bytes.Buffer
	driftedRep := runDoctor(doctorOptions{
		jsonOut:   true,
		homeDir:   home,
		cwd:       repo,
		storeRoot: storeRoot,
	}, &jsonBuf)
	if !driftedRep.OK || driftedRep.Errors != 0 || driftedRep.Warnings != 1 {
		t.Fatalf("expected OK=true errors=0 warnings=1 on code drift, got %+v", driftedRep)
	}
	driftCheck = driftedRep.Checks[5]
	if driftCheck.Name != "code_drift" || driftCheck.Status != "warn" {
		t.Fatalf("expected code_drift warn, got %+v", driftCheck)
	}
	if driftCheck.Details["anchored_records"] != 1 || driftCheck.Details["drifted_count"] != 1 {
		t.Fatalf("unexpected drifted code_drift details: %+v", driftCheck.Details)
	}
	if len(driftCheck.Issues) == 0 || !strings.Contains(driftCheck.Issues[0], "internal/auth/verify.go") {
		t.Fatalf("expected missing file issue in code_drift, got %+v", driftCheck.Issues)
	}
}
