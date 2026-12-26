package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
)

func seedHooksTestStore(t *testing.T) {
	t.Helper()
	t.Setenv("HARNESS2_HOME", t.TempDir())
	store := expStore()
	_, err := store.Add(exp.ExperienceRecord{
		Domain:     "golang",
		Project:    "harness2",
		Cue:        "windows rename access denied in concurrent test",
		Lesson:     "Serialize per-store writes on a shared mutex to prevent Windows os.Rename access denied errors.",
		Evidence:   "go test -race ./internal/exp",
		Confidence: "high",
		Tags:       []string{"windows", "rename", "concurrency"},
	})
	if err != nil {
		t.Fatalf("seed record 1: %v", err)
	}
	_, err = store.Add(exp.ExperienceRecord{
		Domain:     "json",
		Project:    "harness2",
		Cue:        "invalid character looking for beginning of value bom",
		Lesson:     "Strip UTF-8 BOM prefix before json.Unmarshal when reading PowerShell-written configs.",
		Evidence:   "go test ./internal/tree",
		Confidence: "high",
		Tags:       []string{"bom", "json", "powershell"},
	})
	if err != nil {
		t.Fatalf("seed record 2: %v", err)
	}
	_, err = store.Add(exp.ExperienceRecord{
		Domain:     "sqlite",
		Project:    "other",
		Cue:        "database locked panic during migration",
		Lesson:     "Enable WAL mode and busy_timeout before running concurrent schema migrations.",
		Evidence:   "integration test passed",
		Confidence: "medium",
		Tags:       []string{"sqlite", "migration"},
	})
	if err != nil {
		t.Fatalf("seed record 3: %v", err)
	}
}

func TestHooksRunAlwaysExitsZeroOnBadOrEmptyInput(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	cases := []struct {
		name  string
		args  []string
		input string
	}{
		{"empty stdin", []string{"--ide", "claude-code", "--event", "PostToolUse"}, ""},
		{"whitespace stdin", []string{"--ide", "generic", "--event", "PostToolUse"}, "   \n\t "},
		{"malformed json", []string{"--ide", "cursor", "--event", "PostToolUse"}, "{not-valid-json"},
		{"non-object json", []string{"--ide", "antigravity", "--event", "PostToolUse"}, "[1,2,3]"},
		{"unknown event", []string{"--ide", "generic", "--event", "UnknownEvent"}, `{"error":"boom"}`},
		{"missing event flag", []string{"--ide", "generic"}, `{"stderr":"fatal: something"}`},
		{"bad budget flag", []string{"--ide", "generic", "--event", "PostToolUse", "--budget-chars", "abc"}, `{"stderr":"error: bom"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			rc := runHooks(strings.NewReader(tc.input), &out, tc.args)
			if rc != 0 {
				t.Fatalf("runHooks exit=%d, want 0", rc)
			}
			if out.Len() != 0 {
				t.Fatalf("expected empty stdout for %s, got %q", tc.name, out.String())
			}
		})
	}
}

func TestHooksRunFailureRecallClaudeAndGeneric(t *testing.T) {
	seedHooksTestStore(t)

	// Claude Code format with secret in stderr (must be scrubbed and not echoed).
	fakeSecret := "sk_live_" + "abcdefghijklmnopqrstuvwxyz1234"
	payload := `{"tool_name":"Bash","tool_input":{"command":"go test ./..."},"tool_response":{"exit_code":1,"stderr":"FAIL: rename access denied on windows token=` + fakeSecret + `"}}`

	var ccOut bytes.Buffer
	rc := runHooks(strings.NewReader(payload), &ccOut, []string{
		"--ide", "claude-code",
		"--event", "PostToolUse",
		"--budget-chars", "1000",
	})
	if rc != 0 {
		t.Fatalf("claude-code PostToolUse exit=%d", rc)
	}
	if strings.Contains(ccOut.String(), fakeSecret) {
		t.Fatalf("hook output leaked secret from stderr: %s", ccOut.String())
	}
	var ccDoc struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(ccOut.Bytes(), &ccDoc); err != nil {
		t.Fatalf("invalid claude-code JSON %q: %v", ccOut.String(), err)
	}
	if ccDoc.HookSpecificOutput.HookEventName != "PostToolUse" {
		t.Fatalf("hookEventName=%q, want PostToolUse", ccDoc.HookSpecificOutput.HookEventName)
	}
	if !strings.Contains(ccDoc.HookSpecificOutput.AdditionalContext, "os.Rename") {
		t.Fatalf("expected matched windows rename lesson, got %q", ccDoc.HookSpecificOutput.AdditionalContext)
	}
	if len(ccDoc.HookSpecificOutput.AdditionalContext) > 1000 {
		t.Fatalf("additionalContext exceeded budget: %d", len(ccDoc.HookSpecificOutput.AdditionalContext))
	}

	// Generic/Antigravity/Cursor format.
	for _, ide := range []string{"antigravity", "cursor", "generic"} {
		var out bytes.Buffer
		rc := runHooks(strings.NewReader(payload), &out, []string{
			"--ide", ide,
			"--event", "post_tool_use",
			"--domain", "golang",
			"--project", "harness2",
		})
		if rc != 0 {
			t.Fatalf("%s post_tool_use exit=%d", ide, rc)
		}
		var doc struct {
			Event          string                    `json:"event"`
			MatchedLessons []exp.CompactSearchResult `json:"matched_lessons"`
			Hint           string                    `json:"hint"`
		}
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatalf("%s invalid JSON %q: %v", ide, out.String(), err)
		}
		if doc.Event != "PostToolUse" || len(doc.MatchedLessons) == 0 || doc.Hint == "" {
			t.Fatalf("%s unexpected output: %s", ide, out.String())
		}
		if doc.MatchedLessons[0].Domain != "golang" {
			t.Fatalf("%s expected golang domain filter hit, got %+v", ide, doc.MatchedLessons)
		}
	}

	// Benign success tool output emits nothing.
	var okOut bytes.Buffer
	okPayload := `{"tool_name":"Bash","tool_input":{"command":"go test ./..."},"tool_response":{"exit_code":0,"stdout":"PASS\nok harness2/internal/exp 0.2s\n"}}`
	if rc := runHooks(strings.NewReader(okPayload), &okOut, []string{"--ide", "claude-code", "--event", "PostToolUse"}); rc != 0 {
		t.Fatalf("success PostToolUse exit=%d", rc)
	}
	if okOut.Len() != 0 {
		t.Fatalf("expected zero noise on passing tool output, got %q", okOut.String())
	}

	// Failure with no matching lessons emits nothing.
	var noHitOut bytes.Buffer
	noHitPayload := `{"tool_name":"Bash","tool_response":{"exit_code":2,"stderr":"error: zzzqxjkv completely unknown token"}}`
	if rc := runHooks(strings.NewReader(noHitPayload), &noHitOut, []string{"--ide", "generic", "--event", "PostToolUse"}); rc != 0 {
		t.Fatalf("no-hit PostToolUse exit=%d", rc)
	}
	if noHitOut.Len() != 0 {
		t.Fatalf("expected empty output when no lessons match, got %q", noHitOut.String())
	}
}

func TestHooksRunPromptAndStopEvents(t *testing.T) {
	seedHooksTestStore(t)

	if got := clampHookBudget(120); got != 256 {
		t.Fatalf("clampHookBudget(120)=%d, want 256", got)
	}
	if got := clampHookBudget(99999); got != 16000 {
		t.Fatalf("clampHookBudget(99999)=%d, want 16000", got)
	}

	// Prompt recall (limit <= 3).
	promptPayload := `{"prompt":"Fix JSON invalid character BOM when reading PowerShell files"}`
	var pOut bytes.Buffer
	rc := runHooks(strings.NewReader(promptPayload), &pOut, []string{
		"--ide", "cursor",
		"--event", "beforeSubmitPrompt",
		"--budget-chars", "600",
	})
	if rc != 0 {
		t.Fatalf("beforeSubmitPrompt exit=%d", rc)
	}
	var pDoc struct {
		Event          string                    `json:"event"`
		MatchedLessons []exp.CompactSearchResult `json:"matched_lessons"`
	}
	if err := json.Unmarshal(pOut.Bytes(), &pDoc); err != nil {
		t.Fatalf("prompt JSON invalid %q: %v", pOut.String(), err)
	}
	if pDoc.Event != "beforeSubmitPrompt" || len(pDoc.MatchedLessons) == 0 || len(pDoc.MatchedLessons) > 3 {
		t.Fatalf("unexpected prompt recall output: %s", pOut.String())
	}
	if pDoc.MatchedLessons[0].Domain != "json" {
		t.Fatalf("expected json BOM lesson first, got %+v", pDoc.MatchedLessons[0])
	}

	// Stop emits concise 1-line reminder mentioning harness2_exp_add and distill-git.
	var stopCC bytes.Buffer
	if rc := runHooks(strings.NewReader(`{}`), &stopCC, []string{"--ide", "claude-code", "--event", "Stop"}); rc != 0 {
		t.Fatalf("claude-code Stop exit=%d", rc)
	}
	rawStopCC := strings.TrimSpace(stopCC.String())
	if strings.Contains(rawStopCC, "\n") {
		t.Fatalf("Stop output should be a single line, got %q", rawStopCC)
	}
	if !strings.Contains(rawStopCC, "harness2_exp_add") || !strings.Contains(rawStopCC, "harness2 exp distill-git") {
		t.Fatalf("Stop reminder missing expected commands: %q", rawStopCC)
	}

	var stopGen bytes.Buffer
	if rc := runHooks(nil, &stopGen, []string{"--ide", "antigravity", "--event", "stop"}); rc != 0 {
		t.Fatalf("antigravity Stop exit=%d", rc)
	}
	rawStopGen := strings.TrimSpace(stopGen.String())
	if strings.Contains(rawStopGen, "\n") {
		t.Fatalf("Stop output should be a single line, got %q", rawStopGen)
	}
	if !strings.Contains(rawStopGen, "harness2_exp_add") || !strings.Contains(rawStopGen, "harness2 exp distill-git") {
		t.Fatalf("Stop reminder missing expected commands: %q", rawStopGen)
	}
}

func TestHooksRunExtractTargetFiles(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd: %v", err)
	}
	absInCwd := filepath.Join(cwd, "cmd", "harness2", "mcp_http.go")
	fakeSecret := "sk_live_" + "abcdefghijklmnopqrstuvwxyz1234"

	// Extracts across Claude Code / Cursor / Antigravity keys, relativizes cwd paths,
	// deduplicates slash/backslash variants, ignores URLs/secrets, and bounds depth to 4.
	payload := map[string]any{
		"tool_name": "Edit",
		"file_path": absInCwd,
		"tool_input": map[string]any{
			"TargetFile":  `.\cmd\harness2\mcp_http.go`, // duplicate of absInCwd
			"filePath":    `internal\exp\store.go`,
			"target_file": "https://example.com/api/secret.go", // URL ignored
			"path":        "token=" + fakeSecret,               // secret ignored
			"paths": []any{
				"cmd/harness2/daemon.go",
				"http://127.0.0.1:8787/mcp",
				"internal/plugin/" + fakeSecret + ".go",
				"cmd/harness2/hooks_run.go",
			},
			"nested1": map[string]any{
				"nested2": map[string]any{
					"nested3": map[string]any{
						"path": "depth4/ok.go", // depth 4: included
						"nested4": map[string]any{
							"path": "depth5/ignored.go", // depth 5: ignored
						},
					},
				},
			},
		},
		"tool_response": map[string]any{
			"file_path": "should/not/extract_from_response.go",
		},
	}

	got := extractTargetFiles(payload)
	for _, want := range []string{
		"cmd/harness2/mcp_http.go",
		"internal/exp/store.go",
		"cmd/harness2/daemon.go",
		"cmd/harness2/hooks_run.go",
		"depth4/ok.go",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("extractTargetFiles missing %q; got %v", want, got)
		}
	}
	if len(got) != 5 {
		t.Fatalf("expected exactly 5 deduplicated files, got %d: %v", len(got), got)
	}
	for _, f := range got {
		if strings.Contains(f, "example.com") || strings.Contains(f, "127.0.0.1") || strings.Contains(f, fakeSecret) || strings.Contains(f, "depth5") || strings.Contains(f, "extract_from_response") {
			t.Errorf("unexpected extracted path %q", f)
		}
	}

	// Verify max 10 cap.
	many := make([]any, 0, 15)
	for i := 0; i < 15; i++ {
		many = append(many, "pkg/mod/file_"+string(rune('a'+i))+".go")
	}
	capped := extractTargetFiles(map[string]any{
		"tool_input": map[string]any{"paths": many},
	})
	if len(capped) != maxHookTargetFiles {
		t.Fatalf("expected cap of %d files, got %d: %v", maxHookTargetFiles, len(capped), capped)
	}
}

func TestHooksRunPreToolUseFileContextRecall(t *testing.T) {
	seedHooksTestStore(t)
	if _, err := expStore().Add(exp.ExperienceRecord{
		Domain:     "http-tls",
		Project:    "harness2",
		Cue:        "mcp_http.go TLS certificate validation and Origin header checks",
		Lesson:     "Always verify both --tls-cert and --tls-key are regular readable files before binding TCP in mcp_http.go.",
		Evidence:   "go test ./cmd/harness2",
		Confidence: "high",
		Tags:       []string{"mcp_http.go", "tls", "http"},
	}); err != nil {
		t.Fatalf("seed mcp_http record: %v", err)
	}

	// Antigravity/Claude PreToolUse editing cmd/harness2/mcp_http.go with NO prompt text.
	payload := `{"tool_name":"Edit","tool_input":{"TargetFile":"cmd\\harness2\\mcp_http.go"}}`
	var out bytes.Buffer
	rc := runHooks(strings.NewReader(payload), &out, []string{
		"--ide", "claude-code",
		"--event", "PreToolUse",
	})
	if rc != 0 {
		t.Fatalf("PreToolUse exit=%d", rc)
	}
	var doc struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("PreToolUse invalid JSON %q: %v", out.String(), err)
	}
	if doc.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("hookEventName=%q, want PreToolUse", doc.HookSpecificOutput.HookEventName)
	}
	if !strings.Contains(doc.HookSpecificOutput.AdditionalContext, "mcp_http.go") {
		t.Fatalf("expected mcp_http.go lesson recalled, got %q", doc.HookSpecificOutput.AdditionalContext)
	}

	// PreToolUse editing an unrelated file produces zero noise.
	var emptyOut bytes.Buffer
	unrelated := `{"tool_name":"Read","tool_input":{"file_path":"cmd/app/zzz_unrelated_unknown_file.go"}}`
	if rc := runHooks(strings.NewReader(unrelated), &emptyOut, []string{"--ide", "generic", "--event", "PreToolUse"}); rc != 0 {
		t.Fatalf("unrelated PreToolUse exit=%d", rc)
	}
	if emptyOut.Len() != 0 {
		t.Fatalf("expected no output for unrelated file PreToolUse, got %q", emptyOut.String())
	}
}

func TestHooksRunPreToolUseAnchoredRecallForFiles(t *testing.T) {
	seedHooksTestStore(t)
	store := expStore()

	// Seed a linked 1-hop guardrail record first.
	guard, err := store.Add(exp.ExperienceRecord{
		ID:         "tax-rounding-guard",
		Domain:     "billing",
		Project:    "harness2",
		Cue:        "currency ledger rounding invariant",
		Lesson:     "Always round half-to-even at ledger settlement boundary.",
		Evidence:   "billing unit tests pass",
		Confidence: "high",
	})
	if err != nil {
		t.Fatalf("seed guardrail record: %v", err)
	}

	// Seed an explicitly file-anchored record whose cue/lesson/tags NEVER mention the filename.
	if _, err := store.Add(exp.ExperienceRecord{
		ID:         "minor-units-rule",
		Domain:     "billing",
		Project:    "harness2",
		Cue:        "avoid floating point drift in tax totals",
		Lesson:     "Store amounts in integer minor units before formatting display strings.",
		Evidence:   "go test ./internal/billing",
		Confidence: "high",
		Files:      []string{"internal/billing/invoice.go"},
		Symbols:    []string{"ComputeTax"},
		Links:      []string{"billing/" + guard.ID},
	}); err != nil {
		t.Fatalf("seed anchored record: %v", err)
	}

	// Claude Code PreToolUse Edit event targeting internal/billing/invoice.go triggers RecallForFiles + 1-hop spread.
	payload := `{"tool_name":"Edit","tool_input":{"file_path":"internal/billing/invoice.go"}}`
	var ccOut bytes.Buffer
	rc := runHooks(strings.NewReader(payload), &ccOut, []string{
		"--ide", "claude-code",
		"--event", "PreToolUse",
	})
	if rc != 0 {
		t.Fatalf("PreToolUse Edit exit=%d", rc)
	}
	var doc struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(ccOut.Bytes(), &doc); err != nil {
		t.Fatalf("PreToolUse invalid JSON %q: %v", ccOut.String(), err)
	}
	if doc.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("hookEventName=%q, want PreToolUse", doc.HookSpecificOutput.HookEventName)
	}
	ctx := doc.HookSpecificOutput.AdditionalContext
	if !strings.Contains(ctx, "integer minor units") {
		t.Fatalf("expected file-anchored lesson from RecallForFiles, got %q", ctx)
	}
	if !strings.Contains(ctx, "half-to-even") {
		t.Fatalf("expected 1-hop linked guardrail via SpreadHops=1, got %q", ctx)
	}

	// Unanchored file with meaningful prompt text falls back to SearchWithOptions.
	fallbackPayload := `{"tool_name":"Edit","tool_input":{"file_path":"pkg/unanchored/new_file.go"},"prompt":"Fix JSON invalid character BOM in PowerShell config"}`
	var fbOut bytes.Buffer
	if rc := runHooks(strings.NewReader(fallbackPayload), &fbOut, []string{
		"--ide", "generic",
		"--event", "PreToolUse",
	}); rc != 0 {
		t.Fatalf("fallback PreToolUse exit=%d", rc)
	}
	var fbDoc struct {
		Event          string                    `json:"event"`
		MatchedLessons []exp.CompactSearchResult `json:"matched_lessons"`
	}
	if err := json.Unmarshal(fbOut.Bytes(), &fbDoc); err != nil {
		t.Fatalf("fallback invalid JSON %q: %v", fbOut.String(), err)
	}
	if len(fbDoc.MatchedLessons) == 0 || fbDoc.MatchedLessons[0].Domain != "json" {
		t.Fatalf("expected fallback SearchWithOptions hit in json domain, got %+v", fbDoc.MatchedLessons)
	}
}
