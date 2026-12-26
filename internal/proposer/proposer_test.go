package proposer

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

func TestMain(m *testing.M) {
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe")
	if base == "claude" {
		stdin, _ := io.ReadAll(os.Stdin)
		mode := os.Getenv("HARNESS2_FAKE_CLAUDE_MODE")
		switch mode {
		case "error":
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"subtype":        "error_max_turns",
				"is_error":       true,
				"result":         "failed turn",
				"total_cost_usd": 0.25,
			})
			os.Exit(1)
		case "rc_fail":
			fmt.Fprintln(os.Stderr, "claude stderr failure")
			os.Exit(2)
		case "sys_check":
			hasBlock := strings.Contains(string(stdin), "# SYSTEM INSTRUCTIONS")
			hasFlag := strings.Contains(strings.Join(os.Args[1:], " "), "Follow the SYSTEM INSTRUCTIONS block")
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"subtype":        "success",
				"result":         fmt.Sprintf("block=%v flag=%v", hasBlock, hasFlag),
				"total_cost_usd": 0.12,
			})
			os.Exit(0)
		default:
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"subtype":        "success",
				"result":         "ok from fake claude",
				"total_cost_usd": 0.5,
			})
			os.Exit(0)
		}
	}
	if base == "bun" {
		mode := os.Getenv("HARNESS2_FAKE_BUN_MODE")
		switch mode {
		case "answer_file":
			_ = os.WriteFile(filepath.Join("output", "answer.md"), []byte("answer from file"), 0o644)
			fmt.Println(`{"part":{"type":"text","text":"final msg"},"cost":0.33}`)
			os.Exit(0)
		case "stdout_only":
			fmt.Println("Performing one time database migration")
			fmt.Println(`{"part":{"type":"text","text":"final from stdout"},"cost":0.15}`)
			os.Exit(0)
		case "err_event":
			fmt.Println(`{"type":"error","error":{"data":{"message":"oc boom"}},"cost":0.05}`)
			os.Exit(1)
		default:
			fmt.Fprintln(os.Stderr, "Database migration complete.\nstderr reason")
			os.Exit(3)
		}
	}
	if os.Getenv("HARNESS2_PROPOSER_HELPER") == "1" {
		switch os.Getenv("HARNESS2_HELPER_MODE") {
		case "echo":
			b, _ := io.ReadAll(os.Stdin)
			fmt.Fprint(os.Stdout, "in:"+string(b))
			fmt.Fprint(os.Stderr, "err:ok")
			os.Exit(0)
		case "exit7":
			fmt.Fprint(os.Stderr, "boom")
			os.Exit(7)
		case "sleep":
			time.Sleep(5 * time.Second)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

func linkOrCopySelf(t *testing.T, dst string) {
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

func TestNewProposerAndEnv(t *testing.T) {
	if _, err := NewProposer(model.ChannelSpec{Kind: "opencode", Model: "   "}, "", 0, "", ""); err == nil || !strings.Contains(err.Error(), "HARNESS2_IMPROVER_MODEL") {
		t.Fatalf("expected missing model error, got %v", err)
	}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "proj-env")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "us-central1")
	p, err := NewProposer(model.ChannelSpec{Kind: "opencode", Model: "openai/gpt-5", Effort: "high", Steps: 10, Timeout: 30}, "/audit", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Attempts != 2 || p.Project != "proj-env" || p.Region != "us-central1" || p.ChannelSpec().Model != "openai/gpt-5" || p.AuditDirectory() != "/audit" {
		t.Fatalf("unexpected proposer defaults: %+v", p)
	}

	fakeOpenAI := "sk-" + "fake-openai-key"
	fakeAnthropic := "sk-ant-" + "fake-anth-key"
	fakeGH := "ghp_" + "fake-github-token"
	t.Setenv("OPENAI_API_KEY", fakeOpenAI)
	t.Setenv("ANTHROPIC_API_KEY", fakeAnthropic)
	t.Setenv("GITHUB_TOKEN", fakeGH)

	ocEnv := p.Env()
	if ocEnv["OPENAI_API_KEY"] != fakeOpenAI {
		t.Fatalf("expected openai key preserved for openai model, got %q", ocEnv["OPENAI_API_KEY"])
	}
	if _, exists := ocEnv["ANTHROPIC_API_KEY"]; exists {
		t.Fatal("expected ANTHROPIC_API_KEY scrubbed")
	}
	if _, exists := ocEnv["GITHUB_TOKEN"]; exists {
		t.Fatal("expected GITHUB_TOKEN scrubbed")
	}
	if ocEnv["GOOGLE_VERTEX_PROJECT"] != "proj-env" || ocEnv["VERTEXAI_LOCATION"] != "us-central1" {
		t.Fatalf("missing vertex env vars: %+v", ocEnv)
	}

	cp, err := NewProposer(model.ChannelSpec{Kind: "claude_cli", Model: "claude-sonnet-4"}, "", 1, "proj-c", "global")
	if err != nil {
		t.Fatal(err)
	}
	cEnv := cp.Env()
	if _, exists := cEnv["OPENAI_API_KEY"]; exists {
		t.Fatal("expected claude_cli to scrub OPENAI_API_KEY")
	}
	if cEnv["CLAUDE_CODE_USE_VERTEX"] != "1" || cEnv["ANTHROPIC_VERTEX_PROJECT_ID"] != "proj-c" || cEnv["CLOUD_ML_REGION"] != "global" || cEnv["ANTHROPIC_MODEL"] != "claude-sonnet-4" {
		t.Fatalf("unexpected claude_cli env: %+v", cEnv)
	}
	if (&ProposerError{Message: "err msg"}).Error() != "err msg" {
		t.Fatal("ProposerError.Error mismatch")
	}
}

func TestParseJSONAndOpencodeParsers(t *testing.T) {
	if got := ParseJSON("   \n "); len(got) != 0 {
		t.Fatalf("expected empty map, got %+v", got)
	}
	if got := ParseJSON(`{"result":"direct","total_cost_usd":1.5}`); got["result"] != "direct" || num(got["total_cost_usd"]) != 1.5 {
		t.Fatalf("unexpected direct ParseJSON: %+v", got)
	}
	if got := ParseJSON("banner line\n{\"result\":\"last\"}\n"); got["result"] != "last" {
		t.Fatalf("unexpected trailing-line ParseJSON: %+v", got)
	}
	if got := ParseJSON("prefix {\n\"result\": \"multi\"\n} suffix"); got["result"] != "multi" {
		t.Fatalf("unexpected brace-slice ParseJSON: %+v", got)
	}
	if got := ParseJSON("plain text only"); got["result"] != "plain text only" {
		t.Fatalf("unexpected fallback ParseJSON: %+v", got)
	}
	if got := ParseJSON("broken { not json }"); got["result"] != "broken { not json }" {
		t.Fatalf("unexpected broken-braces ParseJSON: %+v", got)
	}

	banner := "Performing one time database migration from v1\nsqlite-migration:step 1\nDatabase migration complete.\nReal output\n"
	if got := strings.TrimSpace(StripOcBanner(banner)); got != "Real output" {
		t.Fatalf("StripOcBanner = %q", got)
	}

	if txt, errTxt := OpencodeStdout("sqlite-migration:1\nHello world\n"); txt != "Hello world" || errTxt != "" {
		t.Fatalf("unexpected plain OpencodeStdout: %q, %q", txt, errTxt)
	}
	jsonl := strings.Join([]string{
		"not json",
		"{bad json",
		`{"part":{"type":"text","text":"first"}}`,
		`{"part":{"type":"text","text":"   "}}`,
		`{"part":{"type":"text","text":"second"},"cost":0.1}`,
		`{"total_cost_usd":0.25}`,
		`{"part":{"cost":0.4}}`,
		`{"type":"error","error":{"data":{"message":"rate limited"}}}`,
		`{"type":"error","error":{"name":"AuthError"}}`,
		`{"type":"error","error":"string boom"}`,
	}, "\n")
	txt, errTxt := OpencodeStdout(jsonl)
	if txt != "first\n\nsecond" {
		t.Fatalf("unexpected joined text: %q", txt)
	}
	if errTxt != "rate limited; AuthError; string boom" {
		t.Fatalf("unexpected error text: %q", errTxt)
	}
	if cost := OpencodeCost(jsonl); cost != 0.4 {
		t.Fatalf("OpencodeCost = %v, want 0.4", cost)
	}
	if cost := OpencodeCost("no json\n{bad"); cost != 0 {
		t.Fatalf("expected 0 cost, got %v", cost)
	}
	// Error tail truncation to 300 bytes.
	longMsg := strings.Repeat("x", 350)
	_, longErr := OpencodeStdout(fmt.Sprintf(`{"type":"error","error":%q}`, longMsg))
	if len(longErr) != 300 {
		t.Fatalf("expected error truncated to 300 bytes, got %d", len(longErr))
	}
}

func TestOpencodeDir(t *testing.T) {
	fakeRepo := t.TempDir()
	_ = os.WriteFile(filepath.Join(fakeRepo, "go.mod"), []byte("module fake\n"), 0o644)
	t.Chdir(fakeRepo)

	if _, err := OpencodeDir(); err == nil || !strings.Contains(err.Error(), "no OpenCode checkout") {
		t.Fatalf("expected missing OpenCode checkout error, got %v", err)
	}
	idx := filepath.Join(fakeRepo, "dependencies", "opencode", "packages", "opencode", "src", "index.ts")
	if err := os.MkdirAll(filepath.Dir(idx), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(idx, []byte("export {}\n"), 0o644)
	got, err := OpencodeDir()
	if err != nil || !strings.HasSuffix(filepath.ToSlash(got), "dependencies/opencode") {
		t.Fatalf("unexpected OpencodeDir: %q err=%v", got, err)
	}
}

func TestAuditCacheHarvestAndFingerprint(t *testing.T) {
	ctxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ctxDir, "a.txt"), []byte("one"), 0o644)
	fp1 := callFingerprint("inv1.a1", "m", "s", ctxDir)
	fp2 := callFingerprint("inv1.a1", "m", "s", ctxDir)
	if fp1 != fp2 || len(fp1) != 16 {
		t.Fatalf("fingerprint not deterministic: %q vs %q", fp1, fp2)
	}
	if fp3 := callFingerprint("inv1.a2", "m", "s", ctxDir); fp3 == fp1 {
		t.Fatal("expected label change to change fingerprint")
	}
	_ = os.WriteFile(filepath.Join(ctxDir, "a.txt"), []byte("two"), 0o644)
	if fp4 := callFingerprint("inv1.a1", "m", "s", ctxDir); fp4 == fp1 {
		t.Fatal("expected file content change to change fingerprint")
	}
	if got := callFingerprint("x", "m", "", filepath.Join(ctxDir, "missing")); len(got) != 16 {
		t.Fatalf("unexpected missing-dir fingerprint: %q", got)
	}
	if got := safeLabel("inv/1:a b@c"); got != "inv_1_a_b_c" {
		t.Fatalf("safeLabel = %q", got)
	}

	// Empty AuditDir skips cache and audit writes cleanly.
	noAudit := &Proposer{Spec: model.ChannelSpec{Kind: "opencode", Model: "m"}}
	if noAudit.paths("l", "k") != nil || noAudit.cached("l", "k", false) != nil {
		t.Fatal("expected nil paths/cached with empty AuditDir")
	}
	dropWorkspace(nil)
	noAudit.writeAudit(&model.Reply{Label: "l", Text: "t"}, "m", "s", "k")

	// Harvest with empty AuditDir falls back to temp dir.
	srcTmp := t.TempDir()
	hSub := filepath.Join(srcTmp, "context", "harness")
	_ = os.MkdirAll(hSub, 0o755)
	_ = os.WriteFile(filepath.Join(hSub, "f.txt"), []byte("harvested"), 0o644)
	hd := noAudit.harvest(srcTmp, "context/harness", "lbl", "k1")
	if hd == "" {
		t.Fatal("expected harvest dir with empty AuditDir")
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(hd)) })
	if got := noAudit.harvest(srcTmp, "missing/sub", "lbl", "k1"); got != "" {
		t.Fatalf("expected empty harvest for missing dir, got %q", got)
	}

	// Populated AuditDir: writeAudit + cached hit + Call cache hit.
	auditDir := t.TempDir()
	p := &Proposer{Spec: model.ChannelSpec{Kind: "opencode", Model: "openai/gpt-5"}, AuditDir: auditDir, Attempts: 1}
	key := callFingerprint("lbl.1", "mission", "sys", ctxDir)
	r := model.Reply{Label: "lbl.1", Text: "cached reply", OK: true, Channel: "opencode", Attempts: 1, CostUSD: 1.2}
	p.writeAudit(&r, "mission", "sys", key)
	if r.Audit == "" {
		t.Fatal("expected Audit path set")
	}
	if _, err := os.Stat(p.paths("lbl.1", key)["system"]); err != nil {
		t.Fatalf("expected system audit file: %v", err)
	}
	// Missing workspace fails requireWorkspace=true.
	if c := p.cached("lbl.1", key, true); c != nil {
		t.Fatalf("expected nil cache when workspace required and absent, got %+v", c)
	}
	ws := p.harvest(srcTmp, "context/harness", "lbl.1", key)
	if ws == "" {
		t.Fatal("expected harvest workspace path")
	}
	got, err := p.Call("mission", ctxDir, "lbl.1", model.CallOptions{System: "sys", Harvest: "context/harness"})
	if err != nil || !got.Cached || got.CostUSD != 0 || got.Text != "cached reply" || got.Workspace != ws {
		t.Fatalf("unexpected cached Call reply: %+v err=%v", got, err)
	}
	if len(p.Calls) != 1 {
		t.Fatalf("expected cached call recorded in p.Calls, got %d", len(p.Calls))
	}
	dropWorkspace(p.paths("lbl.1", key))
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatal("expected dropWorkspace to delete workspace")
	}
}

func TestCallErrorAndFakeClaudeCLI(t *testing.T) {
	// OpenCode missing checkout returns ProposerError immediately without sleeping.
	fakeRepo := t.TempDir()
	_ = os.WriteFile(filepath.Join(fakeRepo, "go.mod"), []byte("module fake\n"), 0o644)
	t.Chdir(fakeRepo)

	auditDir := t.TempDir()
	ocProp := &Proposer{Spec: model.ChannelSpec{Kind: "opencode", Model: "openai/gpt-5", Timeout: 5}, AuditDir: auditDir, Attempts: 1}
	_, err := ocProp.Call("m", t.TempDir(), "oc.fail", model.CallOptions{MaxAttempts: 1})
	pe, ok := err.(*ProposerError)
	if !ok || pe.Attempts != 1 || !strings.Contains(pe.Message, "no OpenCode checkout") {
		t.Fatalf("expected ProposerError on missing opencode, got %T %v", err, err)
	}

	// Fake claude binary via hardlink/copy of test executable.
	binDir := t.TempDir()
	claudeName := "claude"
	if runtime.GOOS == "windows" {
		claudeName = "claude.exe"
	}
	linkOrCopySelf(t, filepath.Join(binDir, claudeName))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cp := &Proposer{Spec: model.ChannelSpec{Kind: "claude_cli", Model: "claude-sonnet-4", Effort: "low", Timeout: 10}, Attempts: 1, Project: "p", Region: "global"}
	t.Setenv("HARNESS2_FAKE_CLAUDE_MODE", "ok")
	txt, cost, errTxt := cp.claudeCLI(t.TempDir(), "hi", "sys", 10)
	if txt != "ok from fake claude" || cost != 0.5 || errTxt != "" {
		t.Fatalf("unexpected fake claude ok: %q %v %q", txt, cost, errTxt)
	}

	t.Setenv("HARNESS2_FAKE_CLAUDE_MODE", "sys_check")
	longSys := strings.Repeat("S", SystemArgMax+10)
	txt, cost, errTxt = cp.claudeCLI(t.TempDir(), "hi", longSys, 10)
	if txt != "block=true flag=true" || cost != 0.12 || errTxt != "" {
		t.Fatalf("expected oversized system prompt routed to stdin, got %q %v %q", txt, cost, errTxt)
	}

	t.Setenv("HARNESS2_FAKE_CLAUDE_MODE", "error")
	txt, cost, errTxt = cp.claudeCLI(t.TempDir(), "hi", "", 10)
	if txt != "" || cost != 0.25 || !strings.Contains(errTxt, "CLI error: error_max_turns") {
		t.Fatalf("unexpected fake claude error: %q %v %q", txt, cost, errTxt)
	}

	t.Setenv("HARNESS2_FAKE_CLAUDE_MODE", "rc_fail")
	txt, _, errTxt = cp.claudeCLI(t.TempDir(), "hi", "", 10)
	if txt != "" || !strings.Contains(errTxt, "rc=2:") || !strings.Contains(errTxt, "claude stderr failure") {
		t.Fatalf("unexpected fake claude rc_fail: %q %q", txt, errTxt)
	}

	// Fake opencode (bun) checkout inside fakeRepo covers opencode() and full Call() success path.
	idx := filepath.Join(fakeRepo, "dependencies", "opencode", "packages", "opencode", "src", "index.ts")
	if err := os.MkdirAll(filepath.Dir(idx), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(idx, []byte("export {}\n"), 0o644)
	bunName := "bun"
	if runtime.GOOS == "windows" {
		bunName = "bun.exe"
	}
	linkOrCopySelf(t, filepath.Join(fakeRepo, "dependencies", "tools", "node_modules", ".bin", bunName))

	t.Setenv("HARNESS2_FAKE_BUN_MODE", "answer_file")
	ctxDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(ctxDir, "harness"), 0o755)
	_ = os.WriteFile(filepath.Join(ctxDir, "harness", "note.txt"), []byte("h"), 0o644)
	rep, err := ocProp.Call("mission", ctxDir, "oc.ok", model.CallOptions{System: "sys", Harvest: "context/harness", MaxAttempts: 1})
	if err != nil || !rep.OK || rep.Text != "answer from file" || rep.CostUSD != 0.33 || rep.Workspace == "" {
		t.Fatalf("unexpected fake opencode Call success: %+v err=%v", rep, err)
	}

	t.Setenv("HARNESS2_FAKE_BUN_MODE", "stdout_only")
	txt, cost, errTxt = ocProp.opencode(t.TempDir(), "m", "sys", 10)
	if txt != "final from stdout" || cost != 0.15 || errTxt != "" {
		t.Fatalf("unexpected opencode stdout_only: %q %v %q", txt, cost, errTxt)
	}

	t.Setenv("HARNESS2_FAKE_BUN_MODE", "err_event")
	txt, cost, errTxt = ocProp.opencode(t.TempDir(), "m", "", 10)
	if txt != "" || cost != 0.05 || errTxt != "oc boom" {
		t.Fatalf("unexpected opencode err_event: %q %v %q", txt, cost, errTxt)
	}

	t.Setenv("HARNESS2_FAKE_BUN_MODE", "empty")
	txt, _, errTxt = ocProp.opencode(t.TempDir(), "m", "", 10)
	if txt != "" || !strings.Contains(errTxt, "rc=3:") || !strings.Contains(errTxt, "stderr reason") {
		t.Fatalf("unexpected opencode empty: %q %q", txt, errTxt)
	}
}

func TestRunWithTimeoutAndSmallHelpers(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"HARNESS2_PROPOSER_HELPER": "1", "HARNESS2_HELPER_MODE": "echo"}
	out, errOut, rc, err := runWithTimeout([]string{exe}, t.TempDir(), env, "hello", 5)
	// Note: under `go test -cover`, the child binary appends a GOCOVERDIR warning on stderr.
	if err != nil || rc != 0 || out != "in:hello" || !strings.Contains(errOut, "err:ok") {
		t.Fatalf("unexpected echo runWithTimeout: out=%q errOut=%q rc=%d err=%v", out, errOut, rc, err)
	}

	env["HARNESS2_HELPER_MODE"] = "exit7"
	_, errOut, rc, err = runWithTimeout([]string{exe}, t.TempDir(), env, "", 5)
	if err != nil || rc != 7 || !strings.Contains(errOut, "boom") {
		t.Fatalf("unexpected exit7 runWithTimeout: errOut=%q rc=%d err=%v", errOut, rc, err)
	}

	env["HARNESS2_HELPER_MODE"] = "sleep"
	_, _, rc, err = runWithTimeout([]string{exe}, t.TempDir(), env, "", 1)
	if err == nil || rc != -1 || !strings.Contains(err.Error(), "timeout after 1s") {
		t.Fatalf("expected timeout error, got rc=%d err=%v", rc, err)
	}

	if got := envSlice(map[string]string{"B": "2", "A": "1"}); strings.Join(got, ",") != "A=1,B=2" {
		t.Fatalf("unexpected envSlice: %v", got)
	}
	if str(nil) != "" || str(true) != "true" || str(2.5) != "2.5" || str(42) != "42" {
		t.Fatal("str helper mismatch")
	}
	if num(3) != 3 || num("1.25") != 1.25 || num(nil) != 0 {
		t.Fatal("num helper mismatch")
	}
	if !truthy(true) || !truthy("x") || !truthy(1.0) || truthy("") || truthy(0.0) || truthy(nil) {
		t.Fatal("truthy helper mismatch")
	}
	if head("abcdef", 3) != "abc" || head("ab", 5) != "ab" || tail("abcdef", 3) != "def" || tail("ab", 5) != "ab" {
		t.Fatal("head/tail helper mismatch")
	}
	if round1(1.26) != 1.3 || round1(1.24) != 1.2 {
		t.Fatal("round1 helper mismatch")
	}
	if len(obj(map[string]any{}, "missing")) != 0 {
		t.Fatal("obj helper mismatch")
	}
}
