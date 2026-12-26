package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

const fakeMCPPluginEnv = "HARNESS2_TEST_FAKE_MCP_PLUGIN"

func TestMain(m *testing.M) {
	if os.Getenv(fakeMCPPluginEnv) == "1" {
		runFakeMCPPluginServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runFakeMCPPluginServer is a minimal stdio MCP server used when tests re-exec
// the test binary as an external plugin.
func runFakeMCPPluginServer() {
	mode := os.Getenv("FAKE_PLUGIN_MODE")
	scanner := bufio.NewScanner(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		if strings.HasPrefix(req.Method, "notifications/") || len(bytes.TrimSpace(req.ID)) == 0 {
			continue
		}
		var resp map[string]any
		switch req.Method {
		case "initialize":
			if mode == "broken-init" {
				os.Exit(2)
			}
			resp = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "fake-plugin", "version": "0.0.1"},
				},
			}
		case "tools/list":
			if mode == "broken-tools" {
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32000, "message": "tools boom"},
				}
			} else {
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{
								"name":        "echo",
								"description": "Echo input text.",
								"inputSchema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"text": map[string]any{"type": "string"},
									},
									"required": []string{"text"},
								},
							},
							{
								"name":        "slow",
								"description": "Sleep briefly to test concurrency/cancellation.",
							},
						},
					},
				}
			}
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.Name {
			case "echo":
				text, _ := p.Arguments["text"].(string)
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "echo:" + text}},
					},
				}
			case "slow":
				time.Sleep(300 * time.Millisecond)
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": "slow-done"}},
					},
				}
			default:
				resp = map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32602, "message": "unknown tool"},
				}
			}
		default:
			resp = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "method not found"},
			}
		}
		b, _ := json.Marshal(resp)
		_, _ = out.Write(b)
		_ = out.WriteByte('\n')
		_ = out.Flush()
	}
}

type testRPCResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  map[string]any  `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func runMCPLines(t *testing.T, reg *plugin.Registry, lines ...string) ([]testRPCResp, string, int) {
	t.Helper()
	resps, _, stderr, code := runMCPLinesWithConfig(t, reg, defaultMCPConfig(), lines...)
	return resps, stderr, code
}

func parseAndVerifyStdout(t *testing.T, stdout string) []testRPCResp {
	t.Helper()
	var resps []testRPCResp
	for i, raw := range strings.Split(stdout, "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var r testRPCResp
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatalf("stdout line %d is not valid JSON: %v\nline: %q", i+1, err, raw)
		}
		if r.JSONRPC != "2.0" {
			t.Fatalf("stdout line %d missing jsonrpc=2.0: %q", i+1, raw)
		}
		if len(bytes.TrimSpace(r.ID)) == 0 {
			t.Fatalf("stdout line %d missing id: %q", i+1, raw)
		}
		if r.Result == nil && r.Error == nil {
			t.Fatalf("stdout line %d has neither result nor error: %q", i+1, raw)
		}
		resps = append(resps, r)
	}
	return resps
}

func respByID(t *testing.T, resps []testRPCResp, wantID string) testRPCResp {
	t.Helper()
	for _, r := range resps {
		if strings.TrimSpace(string(r.ID)) == wantID {
			return r
		}
	}
	t.Fatalf("no response with id=%s in %+v", wantID, resps)
	return testRPCResp{}
}

func toolResultText(t *testing.T, r testRPCResp) (string, bool) {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("expected tool result, got JSON-RPC error %d: %s", r.Error.Code, r.Error.Message)
	}
	isErr, _ := r.Result["isError"].(bool)
	content, ok := r.Result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("missing content in tool result: %+v", r.Result)
	}
	first, ok := content[0].(map[string]any)
	if !ok {
		t.Fatalf("invalid content[0]: %+v", content[0])
	}
	text, _ := first["text"].(string)
	return text, isErr
}

func newTestRegistry(t *testing.T) *plugin.Registry {
	t.Helper()
	reg := plugin.NewRegistry()
	registerBuiltins(reg)
	t.Cleanup(func() { _ = reg.Close() })
	return reg
}

func writeFakePlugin(t *testing.T, pluginsDir, name, mode string, hooks []string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := filepath.Join(pluginsDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir plugin dir: %v", err)
	}
	manifest := map[string]any{
		"name":        name,
		"version":     "0.1.0",
		"description": "Fake MCP plugin for tests",
		"kind":        "tool",
		"entry":       exe,
		"config": map[string]any{
			fakeMCPPluginEnv:   "1",
			"FAKE_PLUGIN_MODE": mode,
		},
	}
	if len(hooks) > 0 {
		manifest["hooks"] = hooks
	}
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), b, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
}

func TestIsNotification(t *testing.T) {
	cases := []struct {
		id     string
		method string
		want   bool
	}{
		{"", "ping", true},
		{"   ", "ping", true},
		{"null", "ping", false},
		{"1", "notifications/initialized", true},
		{"1", "notifications/cancelled", true},
		{"null", "notifications/cancelled", true},
		{"1", "ping", false},
		{`"abc"`, "tools/list", false},
	}
	for _, tc := range cases {
		got := isNotification(json.RawMessage(tc.id), tc.method)
		if got != tc.want {
			t.Errorf("isNotification(%q, %q) = %v, want %v", tc.id, tc.method, got, tc.want)
		}
	}
}

func TestParseMCPArgs(t *testing.T) {
	p, err := parseMCPArgs(nil)
	if err != nil || p != "" {
		t.Fatalf("empty args: got (%q, %v)", p, err)
	}
	p, err = parseMCPArgs([]string{"--profile", "dev"})
	if err != nil || p != "dev" {
		t.Fatalf("--profile dev: got (%q, %v)", p, err)
	}
	p, err = parseMCPArgs([]string{"--profile=prod"})
	if err != nil || p != "prod" {
		t.Fatalf("--profile=prod: got (%q, %v)", p, err)
	}
	for _, bad := range [][]string{
		{"--profile"},
		{"--profile", ""},
		{"--profile="},
		{"--bogus"},
		{"positional"},
	} {
		if _, err := parseMCPArgs(bad); err == nil {
			t.Errorf("expected error for args %v", bad)
		}
	}
}

func TestMCPInitializeVersionNegotiation(t *testing.T) {
	reg := newTestRegistry(t)
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	for _, tc := range []struct {
		id   string
		want string
	}{
		{"1", "2025-06-18"},
		{"2", "2025-03-26"},
		{"3", "2024-11-05"},
	} {
		r := respByID(t, resps, tc.id)
		if got, _ := r.Result["protocolVersion"].(string); got != tc.want {
			t.Errorf("id=%s protocolVersion=%q, want %q", tc.id, got, tc.want)
		}
		if tc.id == "1" {
			instr, _ := r.Result["instructions"].(string)
			for _, tok := range []string{
				"harness2_version",
				"harness2_plugin_list",
				"harness2_plugin_call",
				"plugin__<plugin>__<tool>",
				"harness2_exp_search",
				"harness2_exp_add",
				"harness2_exp_list",
				"harness2_exp_forget",
				"harness2_audit_harness",
			} {
				if !strings.Contains(instr, tok) {
					t.Errorf("instructions missing %q: %q", tok, instr)
				}
			}
		}
	}
}

func TestMCPProtocolComplianceAndNotifications(t *testing.T) {
	reg := newTestRegistry(t)

	// Notifications must produce 0 bytes on stdout.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":99,"method":"notifications/cancelled","params":{"requestId":123}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	if len(resps) != 0 {
		t.Fatalf("expected 0 responses for notifications, got %+v", resps)
	}

	// Standard methods + JSON-RPC error cases.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"prompts/list"}`,
		`{not valid json`,
		`[1,2,3]`,
		`{"jsonrpc":"1.0","id":4,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":5,"method":""}`,
		`{"jsonrpc":"2.0","id":6,"method":"no/such/method"}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"no_such_tool"}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":"not-an-object"}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"harness2_version","arguments":"bad"}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"plugin__onlyone"}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}

	// Explicit "id": null request must NOT be silently dropped.
	nullResps, _, nullCode := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
	)
	if nullCode != 0 {
		t.Fatalf("null id ping exit code=%d", nullCode)
	}
	if len(nullResps) != 1 || nullResps[0].Error != nil || strings.TrimSpace(string(nullResps[0].ID)) != "null" {
		t.Fatalf("explicit id:null ping request was dropped or errored: %+v", nullResps)
	}

	if r := respByID(t, resps, "1"); r.Error != nil || r.Result == nil {
		t.Fatalf("ping failed: %+v", r)
	}
	if r := respByID(t, resps, "2"); r.Error != nil || r.Result["resources"] == nil {
		t.Fatalf("resources/list failed: %+v", r)
	}
	if r := respByID(t, resps, "3"); r.Error != nil || r.Result["prompts"] == nil {
		t.Fatalf("prompts/list failed: %+v", r)
	}

	// Parse error (-32700) with id:null.
	foundParseErr := false
	foundNonObjErr := false
	for _, r := range resps {
		if r.Error != nil && strings.TrimSpace(string(r.ID)) == "null" {
			if r.Error.Code == -32700 {
				foundParseErr = true
			}
			if r.Error.Code == -32600 {
				foundNonObjErr = true
			}
		}
	}
	if !foundParseErr {
		t.Fatalf("expected -32700 parse error with id:null")
	}
	if !foundNonObjErr {
		t.Fatalf("expected -32600 invalid request for non-object JSON")
	}

	for _, tc := range []struct {
		id   string
		code int
	}{
		{"4", -32600},
		{"5", -32600},
		{"6", -32601},
		{"7", -32602},
		{"8", -32602},
		{"9", -32602},
		{"10", -32602},
		{"11", -32602},
	} {
		r := respByID(t, resps, tc.id)
		if r.Error == nil || r.Error.Code != tc.code {
			t.Errorf("id=%s got error %+v, want code %d", tc.id, r.Error, tc.code)
		}
	}
}

func TestMCPBasicTools(t *testing.T) {
	reg := newTestRegistry(t)
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_version"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_tasks"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_plugin_list"}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}

	if txt, isErr := toolResultText(t, respByID(t, resps, "1")); isErr || !strings.Contains(txt, version) {
		t.Fatalf("harness2_version: isErr=%v text=%q", isErr, txt)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "2")); isErr || !strings.Contains(txt, "ledger-1") {
		t.Fatalf("harness2_tasks: isErr=%v text=%q", isErr, txt)
	}
	txt, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("harness2_plugin_list error: %s", txt)
	}
	var manifests []plugin.Manifest
	if err := json.Unmarshal([]byte(txt), &manifests); err != nil {
		t.Fatalf("harness2_plugin_list invalid JSON: %v", err)
	}
	if len(manifests) < 3 {
		t.Fatalf("expected >= 3 builtin plugins, got %+v", manifests)
	}
	foundExp := false
	for _, m := range manifests {
		if m.Name == "harness2-exp" {
			foundExp = true
			if m.Kind != plugin.KindTool {
				t.Errorf("harness2-exp kind = %q, want %q", m.Kind, plugin.KindTool)
			}
		}
	}
	if !foundExp {
		t.Fatalf("expected builtin plugin harness2-exp in %+v", manifests)
	}
}

func TestMCPDemoValidationAndSuccess(t *testing.T) {
	reg := newTestRegistry(t)
	outDir := filepath.Join(t.TempDir(), "demo-out")
	outJSON, _ := json.Marshal(outDir)

	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"k":"bad"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"k":11}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"k":1.5}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"output":"../../escape"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"mode":"invalid"}}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"output":%s,"k":1,"mode":"parallel"}}}`, string(outJSON)),
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}

	for _, id := range []string{"1", "2", "3", "4", "5"} {
		txt, isErr := toolResultText(t, respByID(t, resps, id))
		if !isErr {
			t.Errorf("id=%s expected isError=true, got ok: %s", id, txt)
		}
	}

	txt, isErr := toolResultText(t, respByID(t, resps, "6"))
	if isErr {
		t.Fatalf("demo k=1 failed: %s", txt)
	}
	if _, err := os.Stat(filepath.Join(outDir, "demo.json")); err != nil {
		t.Fatalf("expected demo.json in %s: %v", outDir, err)
	}
}

func TestMCPIntStrictAndStrHelpers(t *testing.T) {
	badCases := []map[string]any{
		{"k": "2"},
		{"k": 1.5},
		{"k": 0},
		{"k": -1},
		{"k": 0.0},
		{"k": true},
		{"k": 11.0},
		{"k": []any{1}},
	}
	for _, args := range badCases {
		if _, err := mcpIntStrict(args, "k", 2, 1, 10); err == nil {
			t.Errorf("mcpIntStrict(%#v) expected error", args)
		}
	}
	if v, err := mcpIntStrict(map[string]any{}, "k", 2, 1, 10); err != nil || v != 2 {
		t.Errorf("absent default: got (%d, %v)", v, err)
	}
	if v, err := mcpIntStrict(map[string]any{"k": nil}, "k", 2, 1, 10); err != nil || v != 2 {
		t.Errorf("nil default: got (%d, %v)", v, err)
	}
	if v, err := mcpIntStrict(map[string]any{"k": float64(3)}, "k", 2, 1, 10); err != nil || v != 3 {
		t.Errorf("float64 integer: got (%d, %v)", v, err)
	}
	if v, err := mcpIntStrict(map[string]any{"k": json.Number("4")}, "k", 2, 1, 10); err != nil || v != 4 {
		t.Errorf("json.Number: got (%d, %v)", v, err)
	}
	if _, err := mcpStr(map[string]any{"bench": 123}, "bench", ""); err == nil {
		t.Errorf("mcpStr expected error on non-string")
	}
	if v, err := mcpStr(map[string]any{"bench": nil}, "bench", "jb"); err != nil || v != "jb" {
		t.Errorf("mcpStr nil default: got (%q, %v)", v, err)
	}
}

func TestMCPDynamicPluginHostingAndBrokenPluginIsolation(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	t.Setenv("HARNESS2_HOME", home)

	writeFakePlugin(t, pluginsDir, "echoer", "ok", nil)
	writeFakePlugin(t, pluginsDir, "broken", "broken-tools", nil)

	reg := newTestRegistry(t)
	prof, err := plugin.LoadProfile("")
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if _, err := reg.LoadProfileLazy(prof); err != nil {
		t.Fatalf("LoadProfileLazy: %v", err)
	}

	resps, stderr, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_plugin_call","arguments":{"plugin":"echoer","tool":"echo","arguments":{"text":"hi"}}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"plugin__echoer__echo","arguments":{"text":"dyn"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"plugin__echoer__missing","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"plugin__unknown__echo","arguments":{}}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d stderr=%s", code, stderr)
	}
	if !strings.Contains(stderr, "broken") {
		t.Errorf("expected stderr warning about broken plugin, got %q", stderr)
	}

	listResp := respByID(t, resps, "1")
	rawTools, _ := listResp.Result["tools"].([]any)
	foundEcho := false
	foundSlow := false
	for _, item := range rawTools {
		tm, _ := item.(map[string]any)
		if tm["name"] == "plugin__echoer__echo" {
			foundEcho = true
		}
		if tm["name"] == "plugin__echoer__slow" {
			foundSlow = true
			if schema, _ := tm["inputSchema"].(map[string]any); schema["type"] != "object" {
				t.Errorf("expected default object inputSchema for slow, got %+v", tm["inputSchema"])
			}
		}
	}
	if !foundEcho || !foundSlow {
		t.Fatalf("dynamic tools missing in tools/list (echo=%v slow=%v)", foundEcho, foundSlow)
	}

	if txt, isErr := toolResultText(t, respByID(t, resps, "2")); isErr || txt != "echo:hi" {
		t.Errorf("harness2_plugin_call: isErr=%v text=%q", isErr, txt)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "3")); isErr || txt != "echo:dyn" {
		t.Errorf("plugin__echoer__echo: isErr=%v text=%q", isErr, txt)
	}
	if _, isErr := toolResultText(t, respByID(t, resps, "4")); !isErr {
		t.Errorf("plugin__echoer__missing expected isError=true")
	}
	if r := respByID(t, resps, "5"); r.Error == nil || r.Error.Code != -32602 {
		t.Errorf("plugin__unknown__echo expected -32602, got %+v", r)
	}
}

func TestMCPConcurrentDispatchAndCancel(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	t.Setenv("HARNESS2_HOME", home)
	writeFakePlugin(t, pluginsDir, "echoer", "ok", nil)

	reg := newTestRegistry(t)
	prof, err := plugin.LoadProfile("")
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if _, err := reg.LoadProfileLazy(prof); err != nil {
		t.Fatalf("LoadProfileLazy: %v", err)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- serveMCP(inR, outW, &errBuf, reg)
		_ = outW.Close()
	}()

	// Send slow tool call, then immediately send ping and cancellation.
	start := time.Now()
	_, _ = fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"plugin__echoer__slow","arguments":{}}}`)
	_, _ = fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)

	sc := bufio.NewScanner(outR)
	if !sc.Scan() {
		t.Fatalf("expected ping response")
	}
	pingLine := sc.Text()
	pingElapsed := time.Since(start)
	var pingResp testRPCResp
	if err := json.Unmarshal([]byte(pingLine), &pingResp); err != nil {
		t.Fatalf("invalid ping JSON: %v (%q)", err, pingLine)
	}
	if strings.TrimSpace(string(pingResp.ID)) != "2" {
		t.Fatalf("expected ping (id=2) to complete before slow call, got %q", pingLine)
	}
	// Cancel the slow call while it's in flight.
	_, _ = fmt.Fprintln(inW, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	_ = inW.Close()

	// Drain any remaining lines; cancelled request should emit no response.
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" {
			t.Errorf("unexpected response after cancelling id=1: %q", line)
		}
	}
	if code := <-done; code != 0 {
		t.Fatalf("serveMCP exit code=%d stderr=%s", code, errBuf.String())
	}
	if pingElapsed > 250*time.Millisecond && runtime.GOOS != "windows" {
		t.Logf("note: ping took %v", pingElapsed)
	}
}

func TestCmdMCPStdoutPurity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	outDir := filepath.Join(t.TempDir(), "demo-purity")
	outJSON, _ := json.Marshal(outDir)

	origIn, origOut, origErr := os.Stdin, os.Stdout, os.Stderr
	defer func() {
		os.Stdin, os.Stdout, os.Stderr = origIn, origOut, origErr
	}()

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}
	os.Stdin, os.Stdout, os.Stderr = inR, outW, errW

	_, _ = fmt.Fprintf(inW, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"harness2_demo\",\"arguments\":{\"output\":%s,\"k\":1,\"mode\":\"parallel\"}}}\n", string(outJSON))
	_ = inW.Close()

	code := cmdMCP(nil)
	_ = outW.Close()
	_ = errW.Close()

	stdoutBytes, _ := io.ReadAll(outR)
	stderrBytes, _ := io.ReadAll(errR)
	_ = inR.Close()
	_ = outR.Close()
	_ = errR.Close()

	if code != 0 {
		t.Fatalf("cmdMCP exit code=%d stderr=%s", code, string(stderrBytes))
	}
	resps := parseAndVerifyStdout(t, string(stdoutBytes))
	if len(resps) != 1 {
		t.Fatalf("expected 1 JSON-RPC response on stdout, got %d: %q", len(resps), string(stdoutBytes))
	}
	if _, isErr := toolResultText(t, resps[0]); isErr {
		t.Fatalf("harness2_demo failed: %+v", resps[0])
	}
	if !strings.Contains(string(stderrBytes), "ledger-1") {
		t.Errorf("expected demo progress output redirected to stderr, got %q", string(stderrBytes))
	}
	// os.Stdout must still be redirected to os.Stderr after cmdMCP returns.
	if os.Stdout != os.Stderr {
		t.Errorf("expected os.Stdout to remain permanently redirected to os.Stderr")
	}
}

func TestMCPToolsListIncludesNewTools(t *testing.T) {
	reg := newTestRegistry(t)
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	rawTools, _ := respByID(t, resps, "1").Result["tools"].([]any)
	names := map[string]bool{}
	for _, item := range rawTools {
		tm, _ := item.(map[string]any)
		if name, ok := tm["name"].(string); ok {
			names[name] = true
		}
	}
	want := []string{
		"harness2_exp_search",
		"harness2_exp_for_files",
		"harness2_exp_get",
		"harness2_exp_add",
		"harness2_exp_list",
		"harness2_exp_stats",
		"harness2_exp_feedback",
		"harness2_exp_merge",
		"harness2_exp_consolidate",
		"harness2_exp_auto_link",
		"harness2_exp_upgrade",
		"harness2_exp_graph",
		"harness2_exp_distill_git",
		"harness2_exp_capture_failure",
		"harness2_exp_forget",
		"harness2_plugin_doctor",
		"harness2_plugin_reload",
		"harness2_audit_harness",
	}
	for _, name := range want {
		if !names[name] {
			t.Errorf("tools/list missing %q", name)
		}
	}
	if len(rawTools) != 27 {
		t.Errorf("expected 27 static/extra tools with no external plugins, got %d: %v", len(rawTools), names)
	}
}

func TestMCPExperienceLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	reg := newTestRegistry(t)

	// 1. Add two records in the same domain and one in another domain.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"go-mcp","cue":"stdout corrupted by tool log","lesson":"Redirect os.Stdout to os.Stderr at MCP startup","evidence":"TestCmdMCPStdoutPurity passes","task":"mcp-purity","confidence":"high","tags":["mcp","stdio"]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"go-mcp","cue":"json number parsed as float64","lesson":"Use mcpIntStrict to reject non-integers","evidence":"TestMCPIntStrictAndStrHelpers passes","confidence":"low","tags":["json"]}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"plugins","cue":"UTF-8 BOM breaks SKILL.md frontmatter","lesson":"Save SKILL.md and plugin.json as BOM-free UTF-8","evidence":"audit reports clean","confidence":"medium"}}}`,
	)
	if code != 0 {
		t.Fatalf("add exit code=%d", code)
	}

	txt1, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("add #1 failed: %s", txt1)
	}
	var rec1 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(txt1), &rec1); err != nil {
		t.Fatalf("decode rec1: %v", err)
	}
	if rec1.ID == "" || rec1.Domain != "go-mcp" || rec1.Confidence != "high" {
		t.Fatalf("unexpected rec1: %+v", rec1)
	}

	txt2, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("add #2 failed: %s", txt2)
	}
	var rec2 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(txt2), &rec2); err != nil {
		t.Fatalf("decode rec2: %v", err)
	}

	if txt3, isErr := toolResultText(t, respByID(t, resps, "3")); isErr {
		t.Fatalf("add #3 failed: %s", txt3)
	}

	// 2. Search across domains and check ranking; list domains and single domain.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"query":"stdout mcp","limit":5}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_list","arguments":{"domain":"go-mcp"}}}`,
	)
	if code != 0 {
		t.Fatalf("search/list exit code=%d", code)
	}

	searchTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("search failed: %s", searchTxt)
	}
	var searchOut struct {
		StoreRoot string             `json:"store_root"`
		Results   []exp.SearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(searchTxt), &searchOut); err != nil {
		t.Fatalf("decode searchOut: %v", err)
	}
	if searchOut.StoreRoot != filepath.Join(home, "experience") {
		t.Errorf("store_root = %q, want %q", searchOut.StoreRoot, filepath.Join(home, "experience"))
	}
	if len(searchOut.Results) == 0 {
		t.Fatalf("expected non-empty search results")
	}
	if searchOut.Results[0].Record.ID != rec1.ID {
		t.Errorf("expected top result %s, got %s (%+v)", rec1.ID, searchOut.Results[0].Record.ID, searchOut.Results)
	}
	if len(searchOut.Results) > 1 && searchOut.Results[0].Score < searchOut.Results[1].Score {
		t.Errorf("results not sorted by score descending: %+v", searchOut.Results)
	}

	listAllTxt, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("list all failed: %s", listAllTxt)
	}
	var listAllOut struct {
		StoreRoot string              `json:"store_root"`
		Domains   []exp.DomainSummary `json:"domains"`
	}
	if err := json.Unmarshal([]byte(listAllTxt), &listAllOut); err != nil {
		t.Fatalf("decode listAllOut: %v", err)
	}
	if len(listAllOut.Domains) != 2 {
		t.Fatalf("expected 2 domains, got %+v", listAllOut.Domains)
	}

	listDomTxt, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("list domain failed: %s", listDomTxt)
	}
	var listDomOut struct {
		StoreRoot string                 `json:"store_root"`
		Domain    string                 `json:"domain"`
		Records   []exp.ExperienceRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(listDomTxt), &listDomOut); err != nil {
		t.Fatalf("decode listDomOut: %v", err)
	}
	if listDomOut.Domain != "go-mcp" || len(listDomOut.Records) != 2 {
		t.Fatalf("unexpected listDomOut: %+v", listDomOut)
	}

	// 3. Forget rec1 and verify removal (sequentially, since MCP dispatches lines concurrently).
	resps, _, code = runMCPLines(t, reg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_forget","arguments":{"domain":"go-mcp","id":%q}}}`, rec1.ID),
	)
	if code != 0 {
		t.Fatalf("forget #1 exit code=%d", code)
	}
	f1Txt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("forget #1 failed: %s", f1Txt)
	}
	var f1 struct {
		Removed bool   `json:"removed"`
		Domain  string `json:"domain"`
		ID      string `json:"id"`
	}
	if err := json.Unmarshal([]byte(f1Txt), &f1); err != nil {
		t.Fatalf("decode f1: %v", err)
	}
	if !f1.Removed || f1.Domain != "go-mcp" || f1.ID != rec1.ID {
		t.Fatalf("unexpected forget #1 result: %+v", f1)
	}

	// Idempotent second forget and list after removal.
	resps, _, code = runMCPLines(t, reg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_forget","arguments":{"domain":"go-mcp","id":%q}}}`, rec1.ID),
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_list","arguments":{"domain":"go-mcp"}}}`,
	)
	if code != 0 {
		t.Fatalf("forget #2/list exit code=%d", code)
	}

	f2Txt, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("forget #2 failed: %s", f2Txt)
	}
	var f2 struct {
		Removed bool `json:"removed"`
	}
	if err := json.Unmarshal([]byte(f2Txt), &f2); err != nil || f2.Removed {
		t.Fatalf("expected removed=false on second forget, got %s (err=%v)", f2Txt, err)
	}

	afterTxt, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("list after forget failed: %s", afterTxt)
	}
	var afterOut struct {
		Records []exp.ExperienceRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(afterTxt), &afterOut); err != nil {
		t.Fatalf("decode afterOut: %v", err)
	}
	if len(afterOut.Records) != 1 || afterOut.Records[0].ID != rec2.ID {
		t.Fatalf("expected only %s remaining, got %+v", rec2.ID, afterOut.Records)
	}
}

func TestMCPExperienceValidationAndSecrets(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)

	leakedKey := "sk-" + strings.Repeat("A", 24)
	resps, _, code := runMCPLines(t, reg,
		// Missing required fields
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"cue":"c","lesson":"l","evidence":"e"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"d","lesson":"l","evidence":"e"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"d","cue":"c","evidence":"e"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"d","cue":"c","lesson":"l"}}}`,
		// Secret leak rejected
		fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"d","cue":"c","lesson":%q,"evidence":"e"}}}`, "use "+leakedKey),
		// Invalid confidence
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"d","cue":"c","lesson":"l","evidence":"e","confidence":"urgent"}}}`,
		// Invalid tags (non-string item and non-array)
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"d","cue":"c","lesson":"l","evidence":"e","tags":["ok",42]}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"d","cue":"c","lesson":"l","evidence":"e","tags":"not-an-array"}}}`,
		// Strict limit validation on search
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"limit":"bad"}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"limit":0}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"limit":99}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"limit":1.5}}}`,
		// Forget missing required args
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"harness2_exp_forget","arguments":{"domain":"d"}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"harness2_exp_forget","arguments":{"id":"abc"}}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	for _, id := range []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "13", "14"} {
		txt, isErr := toolResultText(t, respByID(t, resps, id))
		if !isErr {
			t.Errorf("id=%s expected isError=true, got ok: %s", id, txt)
		}
		if id == "5" && strings.Contains(txt, leakedKey) {
			t.Errorf("secret error leaked raw key: %q", txt)
		}
	}
}

func TestMCPAuditHarness(t *testing.T) {
	reg := newTestRegistry(t)

	validDir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(validDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	mustWrite("plugin.json", `{"name":"sample-plugin","description":"Sample valid plugin"}`)
	mustWrite("rules/AGENTS.md", "# Rules\n\nKeep JSON BOM-free.\n")
	mustWrite("skills/sample-skill/SKILL.md", "---\nname: sample-skill\ndescription: A valid skill.\n---\n\n# Sample\n")

	brokenDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(brokenDir, "plugin.json"), []byte(`{"name":"BAD NAME"}`), 0o644); err != nil {
		t.Fatalf("write broken plugin.json: %v", err)
	}

	validJSON, _ := json.Marshal(validDir)
	brokenJSON, _ := json.Marshal(brokenDir)
	missingJSON, _ := json.Marshal(filepath.Join(t.TempDir(), "does-not-exist"))

	resps, _, code := runMCPLines(t, reg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_audit_harness","arguments":{"path":%s}}}`, string(validJSON)),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_audit_harness","arguments":{"path":%s}}}`, string(brokenJSON)),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_audit_harness","arguments":{"path":%s}}}`, string(missingJSON)),
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}

	vTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("audit valid failed: %s", vTxt)
	}
	var vRep tree.AuditReport
	if err := json.Unmarshal([]byte(vTxt), &vRep); err != nil {
		t.Fatalf("decode valid AuditReport: %v", err)
	}
	if !vRep.OK || len(vRep.Errors) != 0 || !vRep.Stats.PluginJSON || vRep.Stats.SkillCount != 1 {
		t.Fatalf("unexpected valid AuditReport: %+v", vRep)
	}

	bTxt, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("audit broken returned tool error instead of report: %s", bTxt)
	}
	var bRep tree.AuditReport
	if err := json.Unmarshal([]byte(bTxt), &bRep); err != nil {
		t.Fatalf("decode broken AuditReport: %v", err)
	}
	if bRep.OK || len(bRep.Errors) == 0 {
		t.Fatalf("expected ok=false with errors for broken dir, got %+v", bRep)
	}

	mTxt, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("audit missing returned tool error instead of report: %s", mTxt)
	}
	var mRep tree.AuditReport
	if err := json.Unmarshal([]byte(mTxt), &mRep); err != nil {
		t.Fatalf("decode missing AuditReport: %v", err)
	}
	if mRep.OK || len(mRep.Errors) == 0 {
		t.Fatalf("expected ok=false for missing dir, got %+v", mRep)
	}
}

func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	origOut := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = origOut }()

	code := fn()
	_ = w.Close()
	data, _ := io.ReadAll(r)
	_ = r.Close()
	return code, string(data)
}

func TestCLIExpAndAudit(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())

	code, out := captureStdout(t, func() int {
		return cmdExp([]string{"add", "--domain", "cli", "--cue", "bom error", "--lesson", "strip bom", "--evidence", "go test ok", "--tags", "utf8,json", "--confidence", "high"})
	})
	if code != 0 {
		t.Fatalf("cmdExp add exit=%d out=%s", code, out)
	}
	var rec exp.ExperienceRecord
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatalf("decode add output: %v (%s)", err, out)
	}

	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"search", "--domain", "cli", "--limit", "5", "strip bom"})
	})
	if code != 0 || !strings.Contains(out, rec.ID) {
		t.Fatalf("cmdExp search exit=%d out=%s", code, out)
	}

	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"list"})
	})
	if code != 0 || !strings.Contains(out, `"cli"`) {
		t.Fatalf("cmdExp list exit=%d out=%s", code, out)
	}

	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"forget", "--domain", "cli", "--id", rec.ID})
	})
	if code != 0 || !strings.Contains(out, `"removed": true`) {
		t.Fatalf("cmdExp forget exit=%d out=%s", code, out)
	}

	validDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(validDir, "plugin.json"), []byte(`{"name":"ok-plugin","description":"ok"}`), 0o644)
	code, out = captureStdout(t, func() int { return cmdAudit([]string{validDir}) })
	if code != 0 || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("cmdAudit valid exit=%d out=%s", code, out)
	}

	brokenDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(brokenDir, "plugin.json"), []byte(`{invalid`), 0o644)
	code, out = captureStdout(t, func() int { return cmdAudit([]string{brokenDir}) })
	if code != 1 || !strings.Contains(out, `"ok": false`) {
		t.Fatalf("cmdAudit broken exit=%d out=%s", code, out)
	}
}

type testRPCNotif struct {
	JSONRPC string         `json:"jsonrpc"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params"`
}

func runMCPLinesWithConfig(t *testing.T, reg *plugin.Registry, cfg mcpConfig, lines ...string) ([]testRPCResp, []testRPCNotif, string, int) {
	t.Helper()
	var in bytes.Buffer
	for _, l := range lines {
		in.WriteString(l)
		in.WriteByte('\n')
	}
	var out, errBuf bytes.Buffer
	code := serveMCPWithConfig(&in, &out, &errBuf, reg, cfg)
	var resps []testRPCResp
	var notifs []testRPCNotif
	for i, raw := range strings.Split(out.String(), "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var probe struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
		}
		if err := json.Unmarshal([]byte(raw), &probe); err != nil {
			t.Fatalf("stdout line %d is not valid JSON: %v\nline: %q", i+1, err, raw)
		}
		if probe.JSONRPC != "2.0" {
			t.Fatalf("stdout line %d missing jsonrpc=2.0: %q", i+1, raw)
		}
		if len(bytes.TrimSpace(probe.ID)) == 0 {
			if strings.TrimSpace(probe.Method) == "" {
				t.Fatalf("stdout line %d has neither id nor method: %q", i+1, raw)
			}
			var n testRPCNotif
			if err := json.Unmarshal([]byte(raw), &n); err != nil {
				t.Fatalf("decode notification line %d: %v", i+1, err)
			}
			notifs = append(notifs, n)
			continue
		}
		var r testRPCResp
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatalf("decode response line %d: %v", i+1, err)
		}
		if r.Result == nil && r.Error == nil {
			t.Fatalf("stdout line %d has neither result nor error: %q", i+1, raw)
		}
		resps = append(resps, r)
	}
	return resps, notifs, errBuf.String(), code
}

func TestMCP20251125NegotiationAndAnnotations(t *testing.T) {
	reg := newTestRegistry(t)
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}

	initRes := respByID(t, resps, "1").Result
	if got, _ := initRes["protocolVersion"].(string); got != "2025-11-25" {
		t.Fatalf("protocolVersion=%q, want 2025-11-25", got)
	}
	caps, _ := initRes["capabilities"].(map[string]any)
	toolsCap, _ := caps["tools"].(map[string]any)
	promptsCap, _ := caps["prompts"].(map[string]any)
	resourcesCap, _ := caps["resources"].(map[string]any)
	if lc, _ := toolsCap["listChanged"].(bool); !lc {
		t.Errorf("capabilities.tools.listChanged=%v, want true", toolsCap)
	}
	if promptsCap == nil || promptsCap["listChanged"] != false {
		t.Errorf("capabilities.prompts=%+v, want listChanged:false", promptsCap)
	}
	if lc, _ := resourcesCap["listChanged"].(bool); !lc {
		t.Errorf("capabilities.resources.listChanged=%v, want true", resourcesCap)
	}
	if _, ok := caps["completions"].(map[string]any); !ok {
		t.Errorf("capabilities.completions missing: %+v", caps)
	}
	if _, ok := caps["logging"].(map[string]any); !ok {
		t.Errorf("capabilities.logging missing: %+v", caps)
	}
	instr, _ := initRes["instructions"].(string)
	for _, tok := range []string{
		"27 built-in tools",
		"BM25F",
		"compact: true",
		"budget_chars",
		"supersedes",
		"auto_link",
		"harness2_exp_for_files",
		"harness2_exp_auto_link",
		"harness2_exp_upgrade",
		"harness2_exp_get",
		"harness2_exp_stats",
		"harness2_exp_feedback",
		"harness2_exp_merge",
		"harness2_exp_consolidate",
		"harness2_exp_graph",
		"harness2_exp_distill_git",
		"harness2_exp_capture_failure",
		"harness2_plugin_doctor",
		"harness2_plugin_reload",
		"harness2_recall",
		"harness2://experience/index",
		"completion/complete",
		"logging/setLevel",
		"notifications/progress",
		"Streamable HTTP",
		"--tls-cert/--tls-key",
		"daemon",
		"/ui",
		"harness2 doctor",
	} {
		if !strings.Contains(instr, tok) {
			t.Errorf("instructions missing %q: %q", tok, instr)
		}
	}

	rawTools, _ := respByID(t, resps, "2").Result["tools"].([]any)
	if len(rawTools) != 27 {
		t.Fatalf("expected 27 built-in tools, got %d", len(rawTools))
	}
	readOnlyByName := map[string]bool{}
	for _, item := range rawTools {
		tm, _ := item.(map[string]any)
		name, _ := tm["name"].(string)
		ann, ok := tm["annotations"].(map[string]any)
		if !ok || ann == nil {
			t.Fatalf("tool %q missing annotations", name)
		}
		if title, _ := ann["title"].(string); title == "" {
			t.Errorf("tool %q missing annotations.title", name)
		}
		for _, k := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
			if _, ok := ann[k].(bool); !ok {
				t.Errorf("tool %q annotation %q is not bool: %#v", name, k, ann[k])
			}
		}
		ro, _ := ann["readOnlyHint"].(bool)
		readOnlyByName[name] = ro
	}
	for _, roTool := range []string{"harness2_version", "harness2_tasks", "harness2_exp_for_files", "harness2_exp_get", "harness2_exp_stats", "harness2_exp_graph", "harness2_exp_distill_git", "harness2_exp_capture_failure", "harness2_plugin_doctor"} {
		if !readOnlyByName[roTool] {
			t.Errorf("expected %q to have readOnlyHint=true", roTool)
		}
	}
	for _, rwTool := range []string{"harness2_exp_add", "harness2_exp_feedback", "harness2_exp_merge", "harness2_exp_consolidate", "harness2_exp_auto_link", "harness2_exp_upgrade", "harness2_plugin_reload"} {
		if readOnlyByName[rwTool] {
			t.Errorf("expected %q to have readOnlyHint=false", rwTool)
		}
	}
}

func TestMCPStructuredContentByVersion(t *testing.T) {
	reg := newTestRegistry(t)
	for _, tc := range []struct {
		ver  string
		want bool
	}{
		{"2025-11-25", true},
		{"2025-06-18", true},
		{"2024-11-05", false},
	} {
		t.Run(tc.ver, func(t *testing.T) {
			resps, _, code := runMCPLines(t, reg,
				fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":%q}}`, tc.ver),
				`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_tasks"}}`,
				`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_version"}}`,
				`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_plugin_list"}}`,
			)
			if code != 0 {
				t.Fatalf("exit code=%d", code)
			}
			tasksRes := respByID(t, resps, "2").Result
			if _, isErr := toolResultText(t, respByID(t, resps, "2")); isErr {
				t.Fatalf("harness2_tasks returned error")
			}
			sc, hasSC := tasksRes["structuredContent"].(map[string]any)
			if hasSC != tc.want {
				t.Fatalf("ver=%s harness2_tasks structuredContent present=%v, want %v (result=%+v)", tc.ver, hasSC, tc.want, tasksRes)
			}
			if tc.want && sc["domain"] != "accounting" {
				t.Errorf("unexpected structuredContent: %+v", sc)
			}
			// Non-JSON text and JSON arrays must never emit structuredContent.
			if _, ok := respByID(t, resps, "3").Result["structuredContent"]; ok {
				t.Errorf("harness2_version (plain text) should omit structuredContent")
			}
			if _, ok := respByID(t, resps, "4").Result["structuredContent"]; ok {
				t.Errorf("harness2_plugin_list (JSON array) should omit structuredContent")
			}
		})
	}
}

func TestMCPReadOnlyModeNewTools(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.readOnly = true

	resps, _, _, code := runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_stats"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_get","arguments":{"id":"missing"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_plugin_doctor"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_feedback","arguments":{"id":"x","outcome":"helpful"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_exp_merge","arguments":{"from_domain":"a","to_domain":"b"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_plugin_reload"}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	for _, id := range []string{"1", "2", "3"} {
		if r := respByID(t, resps, id); r.Error != nil {
			t.Errorf("read-only allowed tool id=%s got JSON-RPC error %+v", id, r.Error)
		}
	}
	for _, id := range []string{"4", "5", "6"} {
		r := respByID(t, resps, id)
		if r.Error == nil || r.Error.Code != -32602 || !strings.Contains(r.Error.Message, "read-only") {
			t.Errorf("mutating tool id=%s expected -32602 read-only error, got %+v", id, r)
		}
	}
}

func TestMCPPromptsListAndGet(t *testing.T) {
	reg := newTestRegistry(t)
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"prompts/get","params":{"name":"harness2_recall","arguments":{"topic":"bom error","project":"harness2","domain":"go"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{"name":"harness2_distill","arguments":{"domain":"go","project":"harness2","summary":"strip bom"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"prompts/get","params":{"name":"harness2_evolve","arguments":{"path":".","domain":"go"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"prompts/get","params":{"name":"harness2_recall","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"prompts/get","params":{"name":"harness2_distill","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"prompts/get","params":{"name":"no_such_prompt"}}`,
		`{"jsonrpc":"2.0","id":8,"method":"prompts/get","params":"bad"}`,
		`{"jsonrpc":"2.0","id":9,"method":"prompts/get","params":{"name":"harness2_recall","arguments":{"topic":123}}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	prompts, _ := respByID(t, resps, "1").Result["prompts"].([]any)
	if len(prompts) != 3 {
		t.Fatalf("expected 3 prompts, got %d: %+v", len(prompts), prompts)
	}

	promptText := func(id string) string {
		r := respByID(t, resps, id)
		if r.Error != nil {
			t.Fatalf("id=%s unexpected error: %+v", id, r.Error)
		}
		msgs, _ := r.Result["messages"].([]any)
		if len(msgs) != 1 {
			t.Fatalf("id=%s expected 1 message, got %+v", id, msgs)
		}
		m, _ := msgs[0].(map[string]any)
		c, _ := m["content"].(map[string]any)
		txt, _ := c["text"].(string)
		return txt
	}
	if txt := promptText("2"); !strings.Contains(txt, "harness2_exp_search") || !strings.Contains(txt, "compact=true") || !strings.Contains(txt, "harness2_exp_get") || !strings.Contains(txt, "bom error") {
		t.Errorf("unexpected harness2_recall prompt: %s", txt)
	}
	if txt := promptText("3"); !strings.Contains(txt, "harness2_exp_add") || !strings.Contains(txt, "similar_hints") || !strings.Contains(txt, "strip bom") {
		t.Errorf("unexpected harness2_distill prompt: %s", txt)
	}
	if txt := promptText("4"); !strings.Contains(txt, "harness2_audit_harness") || !strings.Contains(txt, "Diagnose") || !strings.Contains(txt, "Propose") || !strings.Contains(txt, "Probe") || !strings.Contains(txt, "Distill") {
		t.Errorf("unexpected harness2_evolve prompt: %s", txt)
	}

	for _, id := range []string{"5", "6", "7", "8", "9"} {
		r := respByID(t, resps, id)
		if r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("id=%s expected -32602, got %+v", id, r)
		}
	}
}

func TestMCPResourcesListTemplatesAndRead(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)

	// Seed records first.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"go-mcp","project":"harness2","cue":"stdout noise","lesson":"Redirect os.Stdout to os.Stderr","evidence":"go test ok","confidence":"high","links":["cmd/harness2/mcp.go"]}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"plugins","cue":"bom in manifest","lesson":"Strip UTF-8 BOM","evidence":"doctor ok","confidence":"medium"}}}`,
	)
	if code != 0 {
		t.Fatalf("seed exit code=%d", code)
	}
	for _, id := range []string{"1", "2"} {
		if txt, isErr := toolResultText(t, respByID(t, resps, id)); isErr {
			t.Fatalf("seed id=%s failed: %s", id, txt)
		}
	}

	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/templates/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"harness2://experience/index"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"harness2://experience/stats"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"harness2://plugins"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"harness2://experience/go-mcp"}}`,
		`{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{"uri":"harness2://experience/../secret"}}`,
		`{"jsonrpc":"2.0","id":8,"method":"resources/read","params":{"uri":"harness2://experience/%2e%2e/secret"}}`,
		`{"jsonrpc":"2.0","id":9,"method":"resources/read","params":{"uri":"harness2://experience/go%00mcp"}}`,
		`{"jsonrpc":"2.0","id":10,"method":"resources/read","params":{"uri":"harness2://experience/does-not-exist"}}`,
		`{"jsonrpc":"2.0","id":11,"method":"resources/read","params":{"uri":"file:///etc/passwd"}}`,
	)
	if code != 0 {
		t.Fatalf("resources exit code=%d", code)
	}

	resources, _ := respByID(t, resps, "1").Result["resources"].([]any)
	uris := map[string]bool{}
	for _, item := range resources {
		rm, _ := item.(map[string]any)
		u, _ := rm["uri"].(string)
		uris[u] = true
	}
	for _, want := range []string{
		"harness2://experience/index",
		"harness2://experience/stats",
		"harness2://plugins",
		"harness2://experience/go-mcp",
		"harness2://experience/plugins",
	} {
		if !uris[want] {
			t.Errorf("resources/list missing %q: %+v", want, uris)
		}
	}

	templates, _ := respByID(t, resps, "2").Result["resourceTemplates"].([]any)
	if len(templates) != 1 {
		t.Fatalf("expected 1 resource template, got %+v", templates)
	}
	tmpl, _ := templates[0].(map[string]any)
	if tmpl["uriTemplate"] != "harness2://experience/{domain}" {
		t.Errorf("unexpected uriTemplate: %+v", tmpl)
	}

	readContent := func(id string) (string, string) {
		r := respByID(t, resps, id)
		if r.Error != nil {
			t.Fatalf("id=%s unexpected error: %+v", id, r.Error)
		}
		contents, _ := r.Result["contents"].([]any)
		if len(contents) != 1 {
			t.Fatalf("id=%s expected 1 content item, got %+v", id, contents)
		}
		c, _ := contents[0].(map[string]any)
		mt, _ := c["mimeType"].(string)
		txt, _ := c["text"].(string)
		return mt, txt
	}

	if mt, txt := readContent("3"); mt != "text/markdown" || !strings.Contains(txt, "go-mcp") || !strings.Contains(txt, "plugins") {
		t.Errorf("index read got mime=%q text=%q", mt, txt)
	}
	if mt, txt := readContent("4"); mt != "application/json" || !strings.Contains(txt, `"total_records": 2`) {
		t.Errorf("stats read got mime=%q text=%q", mt, txt)
	}
	if mt, txt := readContent("5"); mt != "application/json" || !strings.Contains(txt, `"harness2-exp"`) {
		t.Errorf("plugins read got mime=%q text=%q", mt, txt)
	}
	if mt, txt := readContent("6"); mt != "text/markdown" || !strings.Contains(txt, "stdout noise") || !strings.Contains(txt, "cmd/harness2/mcp.go") {
		t.Errorf("domain read got mime=%q text=%q", mt, txt)
	}

	for _, id := range []string{"7", "8", "9", "10", "11"} {
		r := respByID(t, resps, id)
		if r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("id=%s expected -32602, got %+v", id, r)
		}
	}
}

func TestMCPExperienceV2ToolsLifecycle(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)

	// Add primary record with project and links.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"dom-a","project":"Alpha","cue":"stdout corrupted by plugin print","lesson":"Redirect os.Stdout to os.Stderr","evidence":"TestCmdMCPStdoutPurity passes","confidence":"high","tags":["mcp","stdio"],"links":["cmd/harness2/mcp.go"]}}}`,
	)
	if code != 0 {
		t.Fatalf("add #1 exit code=%d", code)
	}
	txt1, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("add #1 failed: %s", txt1)
	}
	var add1 struct {
		exp.ExperienceRecord
		Upserted     bool              `json:"upserted"`
		SimilarHints []exp.SimilarHint `json:"similar_hints"`
	}
	if err := json.Unmarshal([]byte(txt1), &add1); err != nil {
		t.Fatalf("decode add1: %v", err)
	}
	if add1.Upserted || add1.Project != "Alpha" || len(add1.Links) != 1 {
		t.Fatalf("unexpected add1: %+v", add1)
	}

	// Add near-duplicate in dom-b to verify similar_hints, and upsert same cue in dom-a.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"dom-b","project":"Beta","cue":"stdout corrupted by plugin print","lesson":"Same root cause in dom-b","evidence":"verified","confidence":"medium","tags":["mcp"]}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"dom-a","project":"Alpha","cue":"stdout corrupted by plugin print","lesson":"Redirect os.Stdout to os.Stderr at startup","evidence":"TestCmdMCPStdoutPurity passes","confidence":"high","tags":["mcp","stdio"],"links":["cmd/harness2/mcp.go"]}}}`,
	)
	if code != 0 {
		t.Fatalf("add #2/#3 exit code=%d", code)
	}
	var add2 struct {
		exp.ExperienceRecord
		Upserted     bool              `json:"upserted"`
		SimilarHints []exp.SimilarHint `json:"similar_hints"`
	}
	txt2, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr || json.Unmarshal([]byte(txt2), &add2) != nil {
		t.Fatalf("add2 failed: isErr=%v txt=%s", isErr, txt2)
	}
	if len(add2.SimilarHints) == 0 || add2.SimilarHints[0].ID != add1.ID {
		t.Errorf("expected similar_hints referencing %s, got %+v", add1.ID, add2.SimilarHints)
	}
	var add3 struct {
		exp.ExperienceRecord
		Upserted bool `json:"upserted"`
	}
	txt3, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr || json.Unmarshal([]byte(txt3), &add3) != nil || !add3.Upserted {
		t.Fatalf("expected upsert=true on add3: isErr=%v txt=%s", isErr, txt3)
	}

	// Search compact + filters + score details, list with project filter, get.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"query":"stdout plugin","project":"alpha","tag":"STDIO","min_confidence":"high","compact":true}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"query":"stdout plugin","include_score_details":true}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_list","arguments":{"project":"alpha"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_list","arguments":{"domain":"dom-b","project":"alpha"}}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_exp_get","arguments":{"domain":"dom-a","id":%q}}}`, add1.ID),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_exp_get","arguments":{"id":%q}}}`, add2.ID),
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"harness2_exp_get","arguments":{"id":"nope"}}}`,
	)
	if code != 0 {
		t.Fatalf("search/list/get exit code=%d", code)
	}

	cTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("compact search failed: %s", cTxt)
	}
	var cOut struct {
		Compact bool                      `json:"compact"`
		Results []exp.CompactSearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(cTxt), &cOut); err != nil {
		t.Fatalf("decode compact search: %v", err)
	}
	if !cOut.Compact || len(cOut.Results) != 1 || cOut.Results[0].ID != add1.ID {
		t.Fatalf("unexpected compact search output: %+v", cOut)
	}
	if strings.Contains(cTxt, `"evidence"`) {
		t.Errorf("compact search should omit evidence field: %s", cTxt)
	}

	dTxt, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("details search failed: %s", dTxt)
	}
	var dOut struct {
		Results []exp.SearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(dTxt), &dOut); err != nil || len(dOut.Results) == 0 || dOut.Results[0].Details == nil {
		t.Fatalf("expected score details in search output: %s (err=%v)", dTxt, err)
	}

	lTxt, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("list project failed: %s", lTxt)
	}
	var lOut struct {
		Records []exp.ExperienceRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(lTxt), &lOut); err != nil || len(lOut.Records) != 1 || lOut.Records[0].ID != add1.ID {
		t.Fatalf("unexpected project list: %s (err=%v)", lTxt, err)
	}

	lbTxt, isErr := toolResultText(t, respByID(t, resps, "4"))
	if isErr {
		t.Fatalf("list dom-b/alpha failed: %s", lbTxt)
	}
	var lbOut struct {
		Records []exp.ExperienceRecord `json:"records"`
	}
	if err := json.Unmarshal([]byte(lbTxt), &lbOut); err != nil || len(lbOut.Records) != 0 {
		t.Fatalf("expected 0 records in dom-b for project alpha: %s (err=%v)", lbTxt, err)
	}

	if txt, isErr := toolResultText(t, respByID(t, resps, "5")); isErr || !strings.Contains(txt, add1.ID) {
		t.Fatalf("get dom-a failed: isErr=%v txt=%s", isErr, txt)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "6")); isErr || !strings.Contains(txt, add2.ID) {
		t.Fatalf("get cross-domain failed: isErr=%v txt=%s", isErr, txt)
	}
	if _, isErr := toolResultText(t, respByID(t, resps, "7")); !isErr {
		t.Fatalf("get missing should return isError=true")
	}

	// Feedback (sequentially) + stats + merge.
	for _, fb := range []struct {
		outcome string
		note    string
	}{
		{"helpful", "saved debugging time"},
		{"stale", "recheck after refactor"},
	} {
		resps, _, code = runMCPLines(t, reg,
			fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_feedback","arguments":{"domain":"dom-a","id":%q,"outcome":%q,"note":%q}}}`, add1.ID, fb.outcome, fb.note),
		)
		if code != 0 {
			t.Fatalf("feedback %s exit code=%d", fb.outcome, code)
		}
		if txt, isErr := toolResultText(t, respByID(t, resps, "1")); isErr {
			t.Fatalf("feedback %s failed: %s", fb.outcome, txt)
		}
	}

	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_stats"}}`,
	)
	if code != 0 {
		t.Fatalf("stats exit code=%d", code)
	}
	sTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("stats failed: %s", sTxt)
	}
	var stats exp.StoreStats
	if err := json.Unmarshal([]byte(sTxt), &stats); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if stats.DomainCount != 2 || stats.TotalRecords != 2 || stats.TotalHits != 2 || stats.TotalHelpful != 1 || stats.TotalStale != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_merge","arguments":{"from_domain":"dom-b","to_domain":"dom-a"}}}`,
	)
	if code != 0 {
		t.Fatalf("merge exit code=%d", code)
	}
	mTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("merge failed: %s", mTxt)
	}
	var mRep exp.MergeReport
	if err := json.Unmarshal([]byte(mTxt), &mRep); err != nil {
		t.Fatalf("decode merge report: %v", err)
	}
	if mRep.From != "dom-b" || mRep.To != "dom-a" || mRep.Merged != 1 {
		t.Fatalf("unexpected merge report: %+v", mRep)
	}

	// Confirm dom-b is gone after merge.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_stats"}}`,
	)
	if code != 0 {
		t.Fatalf("post-merge stats exit code=%d", code)
	}
	pmTxt, _ := toolResultText(t, respByID(t, resps, "1"))
	var pmStats exp.StoreStats
	if err := json.Unmarshal([]byte(pmTxt), &pmStats); err != nil || pmStats.DomainCount != 1 || pmStats.TotalRecords != 1 {
		t.Fatalf("expected 1 domain / 1 record after merge, got %s (err=%v)", pmTxt, err)
	}
}

func TestMCPPluginDoctorAndHotReload(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
		t.Fatalf("mkdir pluginsDir: %v", err)
	}
	t.Setenv("HARNESS2_HOME", home)

	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()

	// 1. Empty profile: doctor ok=true with 0 entries; reload emits no notification.
	resps, notifs, _, code := runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_plugin_doctor"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_plugin_reload"}}`,
	)
	if code != 0 {
		t.Fatalf("step 1 exit code=%d", code)
	}
	if len(notifs) != 0 {
		t.Fatalf("expected 0 notifications when nothing changed, got %+v", notifs)
	}
	doc1Txt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr || !strings.Contains(doc1Txt, `"ok": true`) {
		t.Fatalf("step 1 doctor unexpected: isErr=%v txt=%s", isErr, doc1Txt)
	}

	// 2. Add fake plugin alpha -> reload must emit notifications/tools/list_changed.
	writeFakePlugin(t, pluginsDir, "alpha", "ok", nil)
	resps, notifs, _, code = runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_plugin_reload"}}`,
	)
	if code != 0 {
		t.Fatalf("step 2 exit code=%d", code)
	}
	if len(notifs) != 1 || notifs[0].Method != "notifications/tools/list_changed" {
		t.Fatalf("expected notifications/tools/list_changed after adding alpha, got %+v", notifs)
	}
	rel2Txt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("step 2 reload failed: %s", rel2Txt)
	}
	var rel2 plugin.ReloadResult
	if err := json.Unmarshal([]byte(rel2Txt), &rel2); err != nil || len(rel2.Added) != 1 || rel2.Added[0] != "alpha" {
		t.Fatalf("unexpected reload #2 result: %s (err=%v)", rel2Txt, err)
	}

	// 3. Reload with no changes emits no notification; tools/list exposes alpha; doctor flags missing binary.
	badDir := filepath.Join(pluginsDir, "missing-bin")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("mkdir badDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "plugin.json"), []byte(`{"name":"missing-bin","kind":"tool","entry":"definitely-no-such-binary-xyz"}`), 0o644); err != nil {
		t.Fatalf("write bad manifest: %v", err)
	}
	resps, _, _, code = runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_plugin_doctor"}}`,
	)
	if code != 0 {
		t.Fatalf("step 3 exit code=%d", code)
	}
	rawTools, _ := respByID(t, resps, "1").Result["tools"].([]any)
	foundAlphaEcho := false
	for _, item := range rawTools {
		tm, _ := item.(map[string]any)
		if tm["name"] == "plugin__alpha__echo" {
			foundAlphaEcho = true
		}
	}
	if !foundAlphaEcho {
		t.Fatalf("expected plugin__alpha__echo after reload")
	}
	doc3Txt, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("step 3 doctor returned tool error: %s", doc3Txt)
	}
	var doc3 struct {
		OK      bool                  `json:"ok"`
		Entries []plugin.DoctorEntry  `json:"entries"`
		Health  []plugin.PluginHealth `json:"health"`
	}
	if err := json.Unmarshal([]byte(doc3Txt), &doc3); err != nil || doc3.OK || len(doc3.Entries) != 2 {
		t.Fatalf("expected ok=false with 2 doctor entries, got %s (err=%v)", doc3Txt, err)
	}
	if len(doc3.Health) == 0 {
		t.Fatalf("expected doctor health snapshots, got %s", doc3Txt)
	}

	// 4. Remove plugin manifests (on Windows the directory itself is locked as
	// the running subprocess cwd until reload closes it), then reload and
	// verify the directory can be removed cleanly.
	if err := os.Remove(filepath.Join(pluginsDir, "alpha", "plugin.json")); err != nil {
		t.Fatalf("remove alpha plugin.json: %v", err)
	}
	if err := os.RemoveAll(badDir); err != nil {
		t.Fatalf("remove missing-bin: %v", err)
	}
	resps, notifs, _, code = runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_plugin_reload"}}`,
	)
	if code != 0 {
		t.Fatalf("step 4 exit code=%d", code)
	}
	if len(notifs) != 1 || notifs[0].Method != "notifications/tools/list_changed" {
		t.Fatalf("expected notifications/tools/list_changed after removing alpha, got %+v", notifs)
	}
	rel4Txt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("step 4 reload failed: %s", rel4Txt)
	}
	var rel4 plugin.ReloadResult
	if err := json.Unmarshal([]byte(rel4Txt), &rel4); err != nil || len(rel4.Removed) != 1 || rel4.Removed[0] != "alpha" {
		t.Fatalf("unexpected reload #4 result: %s (err=%v)", rel4Txt, err)
	}
	if err := os.RemoveAll(filepath.Join(pluginsDir, "alpha")); err != nil {
		t.Fatalf("alpha directory still locked after reload: %v", err)
	}

	// 5. Idempotent reload with no changes emits no notification.
	_, notifs, _, code = runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_plugin_reload"}}`,
	)
	if code != 0 {
		t.Fatalf("step 5 exit code=%d", code)
	}
	if len(notifs) != 0 {
		t.Fatalf("expected 0 notifications on unchanged reload, got %+v", notifs)
	}
}

func TestMCPExpV05SearchAddConsolidate(t *testing.T) {
	if version != "2.3.0" {
		t.Fatalf("version = %q, want 2.3.0", version)
	}
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)

	// 1. Seed initial record, then add related record with auto_link + opposing directive conflict.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"net","cue":"timeout retry backoff policy","lesson":"Always enable exponential backoff on HTTP 429","evidence":"load test ok","confidence":"high"}}}`,
	)
	if code != 0 {
		t.Fatalf("seed add exit=%d", code)
	}
	txt1, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("seed add failed: %s", txt1)
	}
	var add1 struct {
		exp.ExperienceRecord
	}
	if err := json.Unmarshal([]byte(txt1), &add1); err != nil {
		t.Fatalf("decode add1: %v", err)
	}

	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"net","cue":"timeout retry jitter policy","lesson":"Never enable retry loops on non-idempotent POST","evidence":"incident review","confidence":"medium","auto_link":true}}}`,
	)
	if code != 0 {
		t.Fatalf("auto_link add exit=%d", code)
	}
	txt2, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("auto_link add failed: %s", txt2)
	}
	var add2 struct {
		exp.ExperienceRecord
		Conflicts []exp.ConflictHint `json:"conflicts"`
	}
	if err := json.Unmarshal([]byte(txt2), &add2); err != nil {
		t.Fatalf("decode add2: %v", err)
	}
	wantLink := "net/" + add1.ID
	foundLink := false
	for _, l := range add2.Links {
		if l == wantLink {
			foundLink = true
		}
	}
	if !foundLink {
		t.Errorf("expected auto_link %q in %+v", wantLink, add2.Links)
	}
	if len(add2.Conflicts) == 0 || add2.Conflicts[0].ID != add1.ID {
		t.Errorf("expected conflict hint referencing %s, got %+v", add1.ID, add2.Conflicts)
	}

	// 2. Capture timestamp before superseding add1 with a replacement record.
	time.Sleep(25 * time.Millisecond)
	asOfBefore := time.Now().UTC().Format(time.RFC3339Nano)
	time.Sleep(25 * time.Millisecond)

	resps, _, code = runMCPLines(t, reg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"net","cue":"timeout retry backoff v2 policy","lesson":"Always honor Retry-After header before backoff","evidence":"rfc9110","confidence":"high","supersedes":[%q]}}}`, add1.ID),
	)
	if code != 0 {
		t.Fatalf("supersede add exit=%d", code)
	}
	txt3, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("supersede add failed: %s", txt3)
	}
	var add3 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(txt3), &add3); err != nil {
		t.Fatalf("decode add3: %v", err)
	}

	// 3. Search: default hides superseded, include_superseded shows it, as_of sees past state.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"domain":"net","query":"backoff policy","limit":10}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"domain":"net","query":"backoff policy","include_superseded":true,"limit":10}}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"domain":"net","query":"backoff policy","as_of":%q,"limit":10}}}`, asOfBefore),
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"domain":"net","query":"jitter","spread_hops":-1,"limit":10}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"domain":"net","query":"jitter","spread_hops":1,"include_superseded":true,"limit":10}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"domain":"net","query":"policy","budget_chars":300,"compact":true}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"domain":"net","query":"policy","max_tokens":80,"compact":true}}}`,
	)
	if code != 0 {
		t.Fatalf("search matrix exit=%d", code)
	}
	decodeSearchIDs := func(id string) map[string]bool {
		t.Helper()
		txt, isErr := toolResultText(t, respByID(t, resps, id))
		if isErr {
			t.Fatalf("search id=%s failed: %s", id, txt)
		}
		var out struct {
			Results []struct {
				ID     string               `json:"id"`
				Record exp.ExperienceRecord `json:"record"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(txt), &out); err != nil {
			t.Fatalf("decode search id=%s: %v (%s)", id, err, txt)
		}
		ids := map[string]bool{}
		for _, r := range out.Results {
			if r.ID != "" {
				ids[r.ID] = true
			} else if r.Record.ID != "" {
				ids[r.Record.ID] = true
			}
		}
		return ids
	}

	defIDs := decodeSearchIDs("1")
	if defIDs[add1.ID] || !defIDs[add3.ID] {
		t.Errorf("default search expected %s hidden and %s visible, got %v", add1.ID, add3.ID, defIDs)
	}
	supIDs := decodeSearchIDs("2")
	if !supIDs[add1.ID] || !supIDs[add3.ID] {
		t.Errorf("include_superseded expected both %s and %s, got %v", add1.ID, add3.ID, supIDs)
	}
	pastIDs := decodeSearchIDs("3")
	if !pastIDs[add1.ID] || pastIDs[add3.ID] {
		t.Errorf("as_of before supersede expected %s visible and %s hidden, got %v", add1.ID, add3.ID, pastIDs)
	}
	noSpreadIDs := decodeSearchIDs("4")
	if noSpreadIDs[add1.ID] {
		t.Errorf("spread_hops=-1 should not surface linked neighbor %s: %v", add1.ID, noSpreadIDs)
	}
	spreadIDs := decodeSearchIDs("5")
	if !spreadIDs[add2.ID] || !spreadIDs[add1.ID] {
		t.Errorf("spread_hops=1 should surface seed %s and linked neighbor %s, got %v", add2.ID, add1.ID, spreadIDs)
	}
	txtBudget, isErr := toolResultText(t, respByID(t, resps, "6"))
	if isErr {
		t.Fatalf("budget_chars search failed: %s", txtBudget)
	}
	var bOut struct {
		Results []exp.CompactSearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(txtBudget), &bOut); err != nil {
		t.Fatalf("decode budget_chars: %v", err)
	}
	if rawRes, err := json.Marshal(bOut.Results); err != nil || len(rawRes) > 300 {
		t.Errorf("budget_chars=300 exceeded: len=%d err=%v body=%s", len(rawRes), err, string(rawRes))
	}
	txtTok, isErr := toolResultText(t, respByID(t, resps, "7"))
	if isErr {
		t.Fatalf("max_tokens search failed: %s", txtTok)
	}
	var tOut struct {
		Results []exp.CompactSearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(txtTok), &tOut); err != nil {
		t.Fatalf("decode max_tokens: %v", err)
	}
	if rawRes, err := json.Marshal(tOut.Results); err != nil || len(rawRes) > 320 {
		t.Errorf("max_tokens=80 (320 chars) exceeded: len=%d err=%v body=%s", len(rawRes), err, string(rawRes))
	}

	// 4. Add a duplicate record and a stale record, then test consolidate dry-run/read-only/apply.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"ops","cue":"cache flush stale lock cleanup","lesson":"Remove lock file after timeout","evidence":"ops check","confidence":"medium"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"ops","cue":"cache flush stale lock cleanups","lesson":"Remove lock file after timeout","evidence":"ops check 2","confidence":"low"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"ops","cue":"old deprecated flag warning","lesson":"Ignore deprecated flag","evidence":"legacy","confidence":"medium"}}}`,
	)
	if code != 0 {
		t.Fatalf("ops seed exit=%d", code)
	}
	var staleRec exp.ExperienceRecord
	sTxt, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr || json.Unmarshal([]byte(sTxt), &staleRec) != nil {
		t.Fatalf("ops stale seed failed: isErr=%v txt=%s", isErr, sTxt)
	}
	for i := 0; i < 3; i++ {
		resps, _, code = runMCPLines(t, reg,
			fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_feedback","arguments":{"domain":"ops","id":%q,"outcome":"stale"}}}`, staleRec.ID),
		)
		if code != 0 {
			t.Fatalf("stale feedback %d exit=%d", i, code)
		}
		if txt, isErr := toolResultText(t, respByID(t, resps, "1")); isErr {
			t.Fatalf("stale feedback %d failed: %s", i, txt)
		}
	}

	roCfg := defaultMCPConfig()
	roCfg.readOnly = true
	resps, _, _, code = runMCPLinesWithConfig(t, reg, roCfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{"domain":"ops"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{"domain":"ops","apply":true}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{"domain":"ops","apply":false,"min_similarity":0.5,"max_lesson_runes":200,"stale_threshold":1}}}`,
	)
	if code != 0 {
		t.Fatalf("read-only consolidate exit=%d", code)
	}
	dryTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("read-only dry-run consolidate failed: %s", dryTxt)
	}
	var dryRep exp.ConsolidateReport
	if err := json.Unmarshal([]byte(dryTxt), &dryRep); err != nil {
		t.Fatalf("decode dryRep: %v", err)
	}
	if !dryRep.DryRun || dryRep.ArchivedCount != 0 || dryRep.MergedCount != 0 || len(dryRep.StaleCandidates) == 0 {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	if r := respByID(t, resps, "2"); r.Error == nil || r.Error.Code != -32602 || !strings.Contains(r.Error.Message, "read-only") {
		t.Fatalf("expected apply:true blocked in read-only mode, got %+v", r)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "3")); isErr || !strings.Contains(txt, `"dry_run": true`) {
		t.Fatalf("apply:false should succeed in read-only mode: isErr=%v txt=%s", isErr, txt)
	}

	// Writable apply archives stale record and merges high-similarity duplicates.
	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{"domain":"ops","apply":true,"min_similarity":0.5}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"budget_chars":0}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"max_tokens":50001}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_search","arguments":{"spread_hops":3}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{"min_similarity":0.05}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{"max_lesson_runes":50}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{"stale_threshold":0}}}`,
	)
	if code != 0 {
		t.Fatalf("apply/validation exit=%d", code)
	}
	applyTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("apply consolidate failed: %s", applyTxt)
	}
	var applyRep exp.ConsolidateReport
	if err := json.Unmarshal([]byte(applyTxt), &applyRep); err != nil {
		t.Fatalf("decode applyRep: %v", err)
	}
	if applyRep.DryRun || applyRep.ArchivedCount != 1 {
		t.Fatalf("expected apply to archive 1 stale record, got %+v", applyRep)
	}
	for _, id := range []string{"2", "3", "4", "5", "6", "7"} {
		if txt, isErr := toolResultText(t, respByID(t, resps, id)); !isErr {
			t.Errorf("validation id=%s expected isError=true, got ok: %s", id, txt)
		}
	}

	// Archived record still exists (never hard-deleted).
	gotStale, found, err := expStore().Get("ops", staleRec.ID)
	if err != nil || !found || gotStale.Status != "archived" {
		t.Fatalf("expected stale record %s archived (not deleted), got found=%v status=%q err=%v", staleRec.ID, found, gotStale.Status, err)
	}
}

func TestMCPPluginCallTimeoutAndDoctorHealth(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	t.Setenv("HARNESS2_HOME", home)
	writeFakePlugin(t, pluginsDir, "echoer", "ok", nil)

	reg := newTestRegistry(t)
	prof, err := plugin.LoadProfile("")
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if _, err := reg.LoadProfileLazy(prof); err != nil {
		t.Fatalf("LoadProfileLazy: %v", err)
	}

	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_plugin_call","arguments":{"plugin":"echoer","tool":"echo","arguments":{"text":"timed"},"timeout_ms":5000}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_plugin_call","arguments":{"plugin":"echoer","tool":"slow","arguments":{},"timeout_ms":100}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_plugin_call","arguments":{"plugin":"echoer","tool":"echo","arguments":{"text":"x"},"timeout_ms":50}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_plugin_doctor"}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "1")); isErr || txt != "echo:timed" {
		t.Errorf("timeout_ms=5000 echo failed: isErr=%v txt=%q", isErr, txt)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "2")); !isErr {
		t.Errorf("timeout_ms=100 slow expected timeout error, got ok: %q", txt)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "3")); !isErr {
		t.Errorf("timeout_ms=50 expected range error, got ok: %q", txt)
	}
	docTxt, isErr := toolResultText(t, respByID(t, resps, "4"))
	if isErr {
		t.Fatalf("doctor failed: %s", docTxt)
	}
	var doc struct {
		OK     bool                  `json:"ok"`
		Health []plugin.PluginHealth `json:"health"`
	}
	if err := json.Unmarshal([]byte(docTxt), &doc); err != nil {
		t.Fatalf("decode doctor: %v", err)
	}
	foundEchoer := false
	for _, h := range doc.Health {
		if h.Name == "echoer" && h.External {
			foundEchoer = true
		}
	}
	if !foundEchoer {
		t.Fatalf("expected echoer in doctor health: %+v", doc.Health)
	}
}

func TestCLIV05ExpAndPluginFlags(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	t.Setenv("HARNESS2_HOME", home)
	writeFakePlugin(t, pluginsDir, "echoer", "ok", nil)

	code, out := captureStdout(t, func() int {
		return cmdExp([]string{"add", "--domain", "cli2", "--cue", "timeout retry backoff policy", "--lesson", "Always retry idempotent GET", "--evidence", "ok", "--confidence", "high"})
	})
	if code != 0 {
		t.Fatalf("cli add #1 exit=%d out=%s", code, out)
	}
	var rec1 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(out), &rec1); err != nil {
		t.Fatalf("decode rec1: %v", err)
	}

	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"add", "--domain", "cli2", "--cue", "timeout retry jitter policy", "--lesson", "Never retry non-idempotent POST", "--evidence", "ok", "--auto-link"})
	})
	if code != 0 {
		t.Fatalf("cli add #2 exit=%d out=%s", code, out)
	}
	if !strings.Contains(out, `"conflicts"`) {
		t.Errorf("expected conflicts in cli add output, got %s", out)
	}
	var rec2 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(out), &rec2); err != nil {
		t.Fatalf("decode rec2: %v", err)
	}
	if len(rec2.Links) == 0 {
		t.Errorf("expected --auto-link to populate links on rec2: %+v", rec2)
	}

	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"add", "--domain", "cli2", "--cue", "timeout retry backoff v2 policy", "--lesson", "Always respect Retry-After header", "--evidence", "ok", "--supersedes", rec1.ID})
	})
	if code != 0 {
		t.Fatalf("cli add #3 supersede exit=%d out=%s", code, out)
	}
	var rec3 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(out), &rec3); err != nil {
		t.Fatalf("decode rec3: %v", err)
	}
	if len(rec3.Supersedes) != 1 || rec3.Supersedes[0] != rec1.ID {
		t.Errorf("expected supersedes=[%s] on rec3, got %+v", rec1.ID, rec3.Supersedes)
	}

	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"search", "--domain", "cli2", "--include-superseded", "--budget-chars", "500", "--max-tokens", "200", "--spread-hops", "-1", "--as-of", time.Now().UTC().Add(time.Second).Format(time.RFC3339), "backoff"})
	})
	if code != 0 || !strings.Contains(out, rec1.ID) {
		t.Fatalf("cli search v0.5 flags exit=%d out=%s", code, out)
	}

	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"consolidate", "--domain", "cli2", "--min-similarity", "0.5", "--max-lesson-runes", "200", "--stale-threshold", "1"})
	})
	if code != 0 || !strings.Contains(out, `"dry_run": true`) {
		t.Fatalf("cli consolidate dry-run exit=%d out=%s", code, out)
	}
	code, out = captureStdout(t, func() int {
		return cmdExp([]string{"consolidate", "--domain", "cli2", "--apply"})
	})
	if code != 0 || !strings.Contains(out, `"dry_run": false`) {
		t.Fatalf("cli consolidate --apply exit=%d out=%s", code, out)
	}

	for _, bad := range [][]string{
		{"consolidate", "--dry-run", "--apply"},
		{"consolidate", "--min-similarity", "0"},
		{"consolidate", "--min-similarity", "1.5"},
		{"consolidate", "--max-lesson-runes", "99"},
		{"consolidate", "--stale-threshold", "0"},
		{"search", "--budget-chars", "0"},
		{"search", "--max-tokens", "0"},
		{"search", "--spread-hops", "3"},
	} {
		if rc := cmdExp(bad); rc == 0 {
			t.Errorf("cmdExp(%v) expected non-zero exit", bad)
		}
	}

	code, out = captureStdout(t, func() int {
		return cmdPlugin([]string{"health"})
	})
	if code != 0 || !strings.Contains(out, `"echoer"`) {
		t.Fatalf("cmdPlugin health exit=%d out=%s", code, out)
	}
	code, out = captureStdout(t, func() int {
		return cmdPlugin([]string{"call", "--timeout=5s", "echoer", "echo", `{"text":"cli-ok"}`})
	})
	if code != 0 || strings.TrimSpace(out) != "echo:cli-ok" {
		t.Fatalf("cmdPlugin call --timeout=5s exit=%d out=%q", code, out)
	}
	if rc := cmdPlugin([]string{"call", "--timeout", "100ms", "echoer", "slow", `{}`}); rc == 0 {
		t.Errorf("cmdPlugin call --timeout 100ms slow expected timeout error")
	}
	for _, bad := range [][]string{
		{"call", "--timeout", "0s", "echoer", "echo", `{}`},
		{"call", "--timeout", "bogus", "echoer", "echo", `{}`},
	} {
		if rc := cmdPlugin(bad); rc == 0 {
			t.Errorf("cmdPlugin(%v) expected non-zero exit", bad)
		}
	}
}

func TestMCPOutputSchemasOnCoreTools(t *testing.T) {
	reg := newTestRegistry(t)
	resps, _, code := runMCPLines(t, reg, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if code != 0 {
		t.Fatalf("tools/list exit=%d", code)
	}
	rawTools, _ := respByID(t, resps, "1").Result["tools"].([]any)
	byName := map[string]map[string]any{}
	for _, item := range rawTools {
		tm, _ := item.(map[string]any)
		if name, ok := tm["name"].(string); ok {
			byName[name] = tm
		}
	}
	coreTools := []string{
		"harness2_exp_search",
		"harness2_exp_for_files",
		"harness2_exp_add",
		"harness2_exp_stats",
		"harness2_exp_consolidate",
		"harness2_exp_auto_link",
		"harness2_exp_upgrade",
		"harness2_exp_capture_failure",
		"harness2_audit_harness",
		"harness2_plugin_doctor",
		"harness2_plugin_reload",
	}
	for _, name := range coreTools {
		tm, ok := byName[name]
		if !ok {
			t.Fatalf("missing tool %q", name)
		}
		schema, ok := tm["outputSchema"].(map[string]any)
		if !ok || schema == nil {
			t.Fatalf("tool %q missing outputSchema", name)
		}
		if schema["type"] != "object" {
			t.Errorf("tool %q outputSchema.type = %#v, want \"object\"", name, schema["type"])
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok || len(props) == 0 {
			t.Errorf("tool %q outputSchema.properties empty or invalid: %#v", name, schema["properties"])
		}
		if reqs, ok := schema["required"].([]any); ok {
			for _, r := range reqs {
				rk, _ := r.(string)
				if _, exists := props[rk]; !exists {
					t.Errorf("tool %q outputSchema.required %q missing from properties", name, rk)
				}
			}
		}
	}
}

func TestMCPCompletionComplete(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)

	// Seed domains and projects.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"go-mcp","project":"AlphaApp","cue":"cue one","lesson":"lesson one","evidence":"ev one"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"go-http","project":"BetaApp","cue":"cue two","lesson":"lesson two","evidence":"ev two"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"plugins","project":"alpha-tools","cue":"cue three","lesson":"lesson three","evidence":"ev three"}}}`,
	)
	if code != 0 {
		t.Fatalf("seed exit=%d", code)
	}
	for _, id := range []string{"1", "2", "3"} {
		if txt, isErr := toolResultText(t, respByID(t, resps, id)); isErr {
			t.Fatalf("seed id=%s failed: %s", id, txt)
		}
	}

	resps, _, code = runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"completion/complete","params":{"ref":{"type":"ref/prompt","name":"harness2_recall"},"argument":{"name":"domain","value":"GO"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"completion/complete","params":{"ref":{"type":"ref/prompt","name":"harness2_distill"},"argument":{"name":"project","value":"alpha"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"completion/complete","params":{"ref":{"type":"ref/resource","uri":"harness2://experience/{domain}"},"argument":{"name":"domain","value":"pl"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"completion/complete","params":{"ref":{"type":"ref/prompt","name":"harness2_evolve"},"argument":{"name":"project","value":"alpha"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"completion/complete","params":{"ref":{"type":"ref/prompt","name":"unknown_prompt"},"argument":{"name":"domain","value":""}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"completion/complete","params":{"ref":{"type":"ref/bogus","name":"x"},"argument":{"name":"domain","value":""}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"completion/complete","params":"bad"}`,
		`{"jsonrpc":"2.0","id":8,"method":"completion/complete","params":{"ref":{"type":"ref/prompt"},"argument":{"name":"domain","value":""}}}`,
	)
	if code != 0 {
		t.Fatalf("completion exit=%d", code)
	}

	getValues := func(id string) ([]string, int, bool) {
		t.Helper()
		r := respByID(t, resps, id)
		if r.Error != nil {
			t.Fatalf("id=%s unexpected error: %+v", id, r.Error)
		}
		comp, _ := r.Result["completion"].(map[string]any)
		rawVals, _ := comp["values"].([]any)
		vals := make([]string, 0, len(rawVals))
		for _, v := range rawVals {
			if s, ok := v.(string); ok {
				vals = append(vals, s)
			}
		}
		total, _ := comp["total"].(float64)
		hasMore, _ := comp["hasMore"].(bool)
		return vals, int(total), hasMore
	}

	if vals, total, hasMore := getValues("1"); total != 2 || hasMore || len(vals) != 2 || vals[0] != "go-http" || vals[1] != "go-mcp" {
		t.Errorf("prompt domain completion got vals=%v total=%d hasMore=%v", vals, total, hasMore)
	}
	if vals, total, hasMore := getValues("2"); total != 2 || hasMore || len(vals) != 2 || vals[0] != "AlphaApp" || vals[1] != "alpha-tools" {
		t.Errorf("prompt project completion got vals=%v total=%d hasMore=%v", vals, total, hasMore)
	}
	if vals, total, hasMore := getValues("3"); total != 1 || hasMore || len(vals) != 1 || vals[0] != "plugins" {
		t.Errorf("resource domain completion got vals=%v total=%d hasMore=%v", vals, total, hasMore)
	}
	if vals, total, _ := getValues("4"); total != 0 || len(vals) != 0 {
		t.Errorf("evolve project completion expected empty, got %v", vals)
	}
	if vals, total, _ := getValues("5"); total != 0 || len(vals) != 0 {
		t.Errorf("unknown prompt completion expected empty, got %v", vals)
	}
	for _, id := range []string{"6", "7", "8"} {
		if r := respByID(t, resps, id); r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("id=%s expected -32602, got %+v", id, r)
		}
	}
}

func TestMCPLoggingSetLevelAndEmission(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()

	// Before logging/setLevel: no notifications/message emitted.
	_, notifs, _, code := runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{}}}`,
	)
	if code != 0 {
		t.Fatalf("baseline exit=%d", code)
	}
	for _, n := range notifs {
		if n.Method == "notifications/message" {
			t.Fatalf("unexpected unsolicited log notification before logging/setLevel: %+v", n)
		}
	}

	// Invalid level returns -32602; setting "warning" suppresses "info"; setting "info" emits info messages.
	resps, notifs, _, code := runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"logging/setLevel","params":{"level":"verbose"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"logging/setLevel","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"logging/setLevel","params":{"level":"info"}}`,
	)
	if code != 0 {
		t.Fatalf("setLevel exit=%d", code)
	}
	if r := respByID(t, resps, "1"); r.Error == nil || r.Error.Code != -32602 {
		t.Errorf("invalid level expected -32602, got %+v", r)
	}
	if r := respByID(t, resps, "2"); r.Error == nil || r.Error.Code != -32602 {
		t.Errorf("missing level expected -32602, got %+v", r)
	}
	if r := respByID(t, resps, "3"); r.Error != nil {
		t.Fatalf("valid level failed: %+v", r.Error)
	}
	if len(notifs) != 0 {
		t.Fatalf("unexpected notifs on setLevel: %+v", notifs)
	}

	// Use one live pipe session so logging/setLevel completes before tools/call starts.
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- serveMCPWithConfig(inR, outW, &errBuf, reg, cfg)
		_ = outW.Close()
	}()
	sc := bufio.NewScanner(outR)
	readLine := func() string {
		t.Helper()
		if !sc.Scan() {
			t.Fatalf("unexpected EOF reading MCP output")
		}
		return sc.Text()
	}

	_, _ = fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":1,"method":"logging/setLevel","params":{"level":"info"}}`)
	_ = readLine() // setLevel ack
	_, _ = fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{}}}`)
	_ = inW.Close()

	var logMsgs []testRPCNotif
	for sc.Scan() {
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var n testRPCNotif
		if json.Unmarshal([]byte(raw), &n) == nil && n.Method == "notifications/message" {
			logMsgs = append(logMsgs, n)
		}
	}
	if rc := <-done; rc != 0 {
		t.Fatalf("serveMCP exit=%d stderr=%s", rc, errBuf.String())
	}
	if len(logMsgs) == 0 {
		t.Fatalf("expected notifications/message after logging/setLevel=info")
	}
	if logMsgs[0].Params["logger"] != "harness2" || logMsgs[0].Params["level"] != "info" {
		t.Errorf("unexpected log notification payload: %+v", logMsgs[0])
	}
}

func TestMCPProgressNotifications(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	outDir := filepath.Join(t.TempDir(), "demo-prog")
	outJSON, _ := json.Marshal(outDir)

	resps, notifs, _, code := runMCPLinesWithConfig(t, reg, cfg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"output":%s,"k":1,"mode":"parallel"},"_meta":{"progressToken":"demo-tok"}}}`, string(outJSON)),
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_consolidate","arguments":{},"_meta":{"progressToken":42}}}`,
	)
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}
	for _, id := range []string{"1", "2"} {
		if txt, isErr := toolResultText(t, respByID(t, resps, id)); isErr {
			t.Fatalf("tool id=%s failed: %s", id, txt)
		}
	}

	var demoProgs, consProgs int
	for _, n := range notifs {
		if n.Method != "notifications/progress" {
			continue
		}
		switch tok := n.Params["progressToken"].(type) {
		case string:
			if tok == "demo-tok" {
				demoProgs++
			}
		case float64:
			if tok == 42 {
				consProgs++
			}
		}
	}
	if demoProgs < 2 {
		t.Errorf("expected >=2 demo progress notifications for string token, got %d (%+v)", demoProgs, notifs)
	}
	if consProgs < 2 {
		t.Errorf("expected >=2 consolidate progress notifications for int token 42, got %d (%+v)", consProgs, notifs)
	}
}

func TestMCPResourcesListChangedNotifications(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()

	// Add new domain -> emit notifications/resources/list_changed.
	resps, notifs, _, code := runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"ephemeral","cue":"temp cue","lesson":"temp lesson","evidence":"ok"}}}`,
	)
	if code != 0 {
		t.Fatalf("add #1 exit=%d", code)
	}
	txt1, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("add #1 failed: %s", txt1)
	}
	var rec1 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(txt1), &rec1); err != nil {
		t.Fatalf("decode rec1: %v", err)
	}
	foundChanged := false
	for _, n := range notifs {
		if n.Method == "notifications/resources/list_changed" {
			foundChanged = true
		}
	}
	if !foundChanged {
		t.Fatalf("expected notifications/resources/list_changed on new domain add, got %+v", notifs)
	}

	// Adding a second record in the same domain must NOT emit list_changed.
	resps, notifs, _, code = runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"ephemeral","cue":"temp cue 2","lesson":"temp lesson 2","evidence":"ok"}}}`,
	)
	if code != 0 {
		t.Fatalf("add #2 exit=%d", code)
	}
	txt2, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("add #2 failed: %s", txt2)
	}
	var rec2 exp.ExperienceRecord
	if err := json.Unmarshal([]byte(txt2), &rec2); err != nil {
		t.Fatalf("decode rec2: %v", err)
	}
	if len(notifs) != 0 {
		t.Fatalf("expected 0 notifications adding to existing domain, got %+v", notifs)
	}

	// Forget rec1 (domain still has rec2) -> no notification.
	_, notifs, _, code = runMCPLinesWithConfig(t, reg, cfg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_forget","arguments":{"domain":"ephemeral","id":%q}}}`, rec1.ID),
	)
	if code != 0 || len(notifs) != 0 {
		t.Fatalf("forget #1 code=%d expected 0 notifs, got %+v", code, notifs)
	}

	// Forget rec2 (removes last record / domain) -> emits notifications/resources/list_changed.
	_, notifs, _, code = runMCPLinesWithConfig(t, reg, cfg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_forget","arguments":{"domain":"ephemeral","id":%q}}}`, rec2.ID),
	)
	if code != 0 {
		t.Fatalf("forget #2 exit=%d", code)
	}
	foundRemoved := false
	for _, n := range notifs {
		if n.Method == "notifications/resources/list_changed" {
			foundRemoved = true
		}
	}
	if !foundRemoved {
		t.Fatalf("expected notifications/resources/list_changed on removing last record in domain, got %+v", notifs)
	}
}

func TestMCPExpCaptureFailureScrubbingAndRecall(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)

	// Seed a known lesson.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"build","project":"harness2","cue":"go test EACCES permission denied locked binary","lesson":"Stop stale test binary process before rerunning go test","evidence":"verified locally","confidence":"high","tags":["windows","EACCES","go-test"]}}}`,
	)
	if code != 0 {
		t.Fatalf("seed exit=%d", code)
	}
	if txt, isErr := toolResultText(t, respByID(t, resps, "1")); isErr {
		t.Fatalf("seed failed: %s", txt)
	}

	fakeStripe := "sk_live_" + strings.Repeat("9", 24)
	fakeGH := "ghp_" + strings.Repeat("a", 24)
	fakeAWS := "AKIA" + strings.Repeat("B", 16)
	errLog := fmt.Sprintf(
		"open C:\\Users\\dev\\AppData\\Local\\Temp\\run123\\out.exe: EACCES permission denied at main.go:42:9\nAuthorization: Bearer my-super-secret-jwt-value\ntoken=%s api_key=%s aws=%s\n/tmp/build-999/artifact.go:108",
		fakeGH, fakeStripe, fakeAWS,
	)
	errLogJSON, _ := json.Marshal(errLog)

	resps, _, code = runMCPLines(t, reg,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_capture_failure","arguments":{"command":"go test ./cmd/harness2","error_output":%s,"budget_chars":2000}}}`, string(errLogJSON)),
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_capture_failure","arguments":{"error_output":"totally unrelated xyzzyspoon error","budget_chars":256}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_capture_failure","arguments":{"error_output":""}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_capture_failure","arguments":{"error_output":"boom","budget_chars":100}}}`,
	)
	if code != 0 {
		t.Fatalf("capture_failure exit=%d", code)
	}

	r1 := respByID(t, resps, "1")
	txt1, isErr := toolResultText(t, r1)
	if isErr {
		t.Fatalf("capture_failure #1 failed: %s", txt1)
	}
	for _, secret := range []string{fakeStripe, fakeGH, fakeAWS, "my-super-secret-jwt-value", "main.go:42", "run123", "build-999"} {
		if strings.Contains(txt1, secret) {
			t.Errorf("capture_failure output leaked secret/ephemeral noise %q: %s", secret, txt1)
		}
	}
	var out1 struct {
		ExtractedQuery  string                    `json:"extracted_query"`
		MatchedLessons  []exp.CompactSearchResult `json:"matched_lessons"`
		IsRepeatFailure bool                      `json:"is_repeat_failure"`
		SuggestedCue    string                    `json:"suggested_cue"`
		DistillHint     string                    `json:"distill_hint"`
	}
	if err := json.Unmarshal([]byte(txt1), &out1); err != nil {
		t.Fatalf("decode out1: %v", err)
	}
	if out1.ExtractedQuery == "" || out1.SuggestedCue == "" || out1.DistillHint == "" {
		t.Errorf("expected non-empty query/cue/hint: %+v", out1)
	}
	if !out1.IsRepeatFailure || len(out1.MatchedLessons) == 0 {
		t.Errorf("expected repeat failure match, got %+v", out1)
	}

	// Verify budget packing on #2 and validation errors on #3/#4.
	txt2, isErr := toolResultText(t, respByID(t, resps, "2"))
	if isErr {
		t.Fatalf("capture_failure #2 failed: %s", txt2)
	}
	var out2 struct {
		MatchedLessons  []exp.CompactSearchResult `json:"matched_lessons"`
		IsRepeatFailure bool                      `json:"is_repeat_failure"`
	}
	if err := json.Unmarshal([]byte(txt2), &out2); err != nil {
		t.Fatalf("decode out2: %v", err)
	}
	if raw, _ := json.Marshal(out2.MatchedLessons); len(raw) > 256 {
		t.Errorf("matched_lessons exceeded budget_chars=256: len=%d", len(raw))
	}
	if out2.IsRepeatFailure {
		t.Errorf("expected unrelated error not flagged as repeat failure: %+v", out2)
	}
	for _, id := range []string{"3", "4"} {
		if txt, isErr := toolResultText(t, respByID(t, resps, id)); !isErr {
			t.Errorf("capture_failure id=%s expected isError=true, got ok: %s", id, txt)
		}
	}
}

func TestMCPPluginConfigRedacted(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	t.Setenv("HARNESS2_HOME", home)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := filepath.Join(pluginsDir, "secret-plug")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	secretVal := "sk_live_" + strings.Repeat("z", 24)
	manifest := map[string]any{
		"name":        "secret-plug",
		"version":     "0.1.0",
		"description": "plugin with config secret",
		"kind":        "tool",
		"entry":       exe,
		"config": map[string]any{
			fakeMCPPluginEnv: "1",
			"API_SECRET":     secretVal,
		},
	}
	b, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), b, 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}

	reg := newTestRegistry(t)
	prof, err := plugin.LoadProfile("")
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if _, err := reg.LoadProfileLazy(prof); err != nil {
		t.Fatalf("LoadProfileLazy: %v", err)
	}

	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_plugin_list"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"harness2://plugins"}}`,
	)
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}

	toolTxt, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("plugin_list failed: %s", toolTxt)
	}
	r2 := respByID(t, resps, "2")
	if r2.Error != nil {
		t.Fatalf("resources/read plugins failed: %+v", r2.Error)
	}
	resTxt, _ := r2.Result["contents"].([]any)[0].(map[string]any)["text"].(string)

	for label, txt := range map[string]string{"tool": toolTxt, "resource": resTxt} {
		if strings.Contains(txt, secretVal) {
			t.Errorf("%s leaked secret config value: %s", label, txt)
		}
		var list []plugin.Manifest
		if err := json.Unmarshal([]byte(txt), &list); err != nil {
			t.Fatalf("%s decode failed: %v", label, err)
		}
		found := false
		for _, m := range list {
			if m.Name == "secret-plug" {
				found = true
				if got := m.Config["API_SECRET"]; got != "<redacted>" {
					t.Errorf("%s API_SECRET=%v, want <redacted>", label, got)
				}
			}
		}
		if !found {
			t.Errorf("%s missing secret-plug", label)
		}
	}

	// Underlying registry manifest must remain unmodified.
	orig, ok := reg.Get("secret-plug")
	if !ok || orig.Config["API_SECRET"] != secretVal {
		t.Fatalf("underlying manifest config was mutated: %+v", orig.Config)
	}
}

func TestMCPCaptureFailureExpandedScrubAndBounds(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)

	jsonKey := "jsn_" + strings.Repeat("k", 18)
	clientSec := "cli_" + strings.Repeat("c", 18)
	authTok := "aut_" + strings.Repeat("a", 18)
	accessTok := "acc_" + strings.Repeat("x", 18)
	privVal := "prv_" + strings.Repeat("p", 18)
	passVal := "pwd_" + strings.Repeat("w", 18)
	passwdVal := "pswd_" + strings.Repeat("d", 18)
	standaloneBearer := "brr_" + strings.Repeat("b", 18)
	standaloneBasic := "dXNlcjp" + "wYXNzMTIzNA=="
	fakeJWT := "eyJhbGciOiJIUzI1NiJ9" + "." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0" + "." + "c2lnbmF0dXJlX3ZhbHVlXzEyMw"
	urlPass := "hunt" + "er2pass99"
	fakeSTS := "ASIA" + strings.Repeat("Q", 16)
	beyondCap := "OVERCAP_" + strings.Repeat("Z", 20)

	errOut := fmt.Sprintf(
		`{"api_key": "%s"} client_secret=%s auth_token=%s access_token=%s private_key=%s password=%s passwd=%s token=%s Bearer %s Basic %s jwt=%s postgres://alice:%s@db.local:5432/app sts=%s`,
		jsonKey, clientSec, authTok, accessTok, privVal, passVal, passwdVal, "tok_"+strings.Repeat("t", 16), standaloneBearer, standaloneBasic, fakeJWT, urlPass, fakeSTS,
	)
	bigCmd := "go test " + strings.Repeat("a", captureFailureMaxCommandBytes+256)
	bigErr := errOut + "\n" + strings.Repeat("e", captureFailureMaxErrorBytes) + "\n" + beyondCap

	var logs []string
	env := mcpExtraEnv{
		emitLog: func(level string, data any) {
			logs = append(logs, fmt.Sprintf("%s:%v", level, data))
		},
	}
	txt, handled, err := mcpCallExtra(t.Context(), reg, env, "harness2_exp_capture_failure", map[string]any{
		"command":      bigCmd,
		"error_output": bigErr,
	})
	if !handled || err != nil {
		t.Fatalf("capture_failure handled=%v err=%v", handled, err)
	}
	for _, secret := range []string{
		jsonKey, clientSec, authTok, accessTok, privVal, passVal, passwdVal,
		"tok_" + strings.Repeat("t", 16), standaloneBearer, standaloneBasic, fakeJWT, "alice:" + urlPass, urlPass, fakeSTS, beyondCap,
	} {
		if strings.Contains(txt, secret) {
			t.Errorf("capture_failure leaked %q", secret)
		}
	}
	var out struct {
		Truncated   bool   `json:"truncated"`
		DistillHint string `json:"distill_hint"`
	}
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if !out.Truncated || !strings.Contains(out.DistillHint, "truncated") {
		t.Errorf("expected truncated=true and note in distill_hint, got %+v", out)
	}
	if len(logs) != 1 {
		t.Fatalf("expected 1 log entry, got %v", logs)
	}
	if strings.Contains(logs[0], "query=") || strings.Contains(logs[0], "client_secret") || strings.Contains(logs[0], "postgres") {
		t.Errorf("log entry leaked raw query/error_output: %q", logs[0])
	}
	if !strings.Contains(logs[0], "cmd_bytes=") || !strings.Contains(logs[0], "err_bytes=") {
		t.Errorf("log entry missing size fields: %q", logs[0])
	}
}

func TestMCPReadOnlyToolsListSkipsUnstartedPlugins(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	t.Setenv("HARNESS2_HOME", home)
	writeFakePlugin(t, pluginsDir, "echoer", "ok", nil)

	reg := newTestRegistry(t)
	prof, err := plugin.LoadProfile("")
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if _, err := reg.LoadProfileLazy(prof); err != nil {
		t.Fatalf("LoadProfileLazy: %v", err)
	}

	roCfg := defaultMCPConfig()
	roCfg.readOnly = true
	resps, _, _, code := runMCPLinesWithConfig(t, reg, roCfg,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
	)
	if code != 0 {
		t.Fatalf("exit=%d", code)
	}
	rawTools, _ := respByID(t, resps, "1").Result["tools"].([]any)
	for _, item := range rawTools {
		tm, _ := item.(map[string]any)
		if name, _ := tm["name"].(string); strings.HasPrefix(name, "plugin__echoer__") {
			t.Errorf("read-only tools/list unexpectedly spawned echoer and exposed %q", name)
		}
	}
	for _, h := range reg.Health() {
		if h.Name == "echoer" && h.Running {
			t.Fatalf("echoer should not be running after read-only tools/list")
		}
	}
}

func TestMCPPluginCallCancelledStopsPlugin(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, "plugins")
	t.Setenv("HARNESS2_HOME", home)
	writeFakePlugin(t, pluginsDir, "echoer", "ok", nil)

	reg := newTestRegistry(t)
	prof, err := plugin.LoadProfile("")
	if err != nil {
		t.Fatalf("LoadProfile: %v", err)
	}
	if _, err := reg.LoadProfileLazy(prof); err != nil {
		t.Fatalf("LoadProfileLazy: %v", err)
	}
	// Warm up plugin so spawn overhead doesn't skew cancellation timing.
	if _, err := reg.Tools("echoer"); err != nil {
		t.Fatalf("warm Tools: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, handled, err := mcpCallExtra(ctx, reg, mcpExtraEnv{}, "harness2_plugin_call", map[string]any{
		"plugin": "echoer",
		"tool":   "slow",
	})
	elapsed := time.Since(start)
	if !handled || err == nil {
		t.Fatalf("expected cancellation error, got handled=%v err=%v", handled, err)
	}
	if elapsed >= 250*time.Millisecond {
		t.Errorf("cancelled plugin call took %v, expected prompt cancellation (<250ms)", elapsed)
	}
}

func TestMCPCompletionConcurrencyCapAndCache(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.maxConcurrency = 1
	srv := newMCPServer(reg, io.Discard, cfg)

	// Saturate semaphore slot.
	srv.sem <- struct{}{}
	var got *mcpResponse
	sink := &testCaptureSink{onResp: func(r *mcpResponse) { got = r }}
	sess := srv.newSession(sink)
	sess.dispatchLine(t.Context(), []byte(`{"jsonrpc":"2.0","id":1,"method":"completion/complete","params":{"ref":{"type":"ref/prompt","name":"harness2_recall"},"argument":{"name":"domain","value":""}}}`), sink)
	<-srv.sem

	if got == nil || got.Error == nil {
		t.Fatalf("expected busy error when sem saturated, got %+v", got)
	}
	errObj, _ := got.Error.(map[string]any)
	if code, _ := errObj["code"].(int); code != -32000 {
		t.Fatalf("expected -32000 busy, got %+v", errObj)
	}

	// Verify 2s cache caches results across back-to-back calls.
	if _, err := expStore().Add(exp.ExperienceRecord{Domain: "cache-one", Cue: "c", Lesson: "l", Evidence: "e"}); err != nil {
		t.Fatalf("seed cache-one: %v", err)
	}
	res1, ec, em := mcpCompletionCompleteCached([]byte(`{"ref":{"type":"ref/prompt","name":"harness2_recall"},"argument":{"name":"domain","value":""}}`), &srv.compCache)
	if ec != 0 {
		t.Fatalf("first completion failed: %d %s", ec, em)
	}
	if _, err := expStore().Add(exp.ExperienceRecord{Domain: "cache-two", Cue: "c", Lesson: "l", Evidence: "e"}); err != nil {
		t.Fatalf("seed cache-two: %v", err)
	}
	res2, ec, em := mcpCompletionCompleteCached([]byte(`{"ref":{"type":"ref/prompt","name":"harness2_recall"},"argument":{"name":"domain","value":""}}`), &srv.compCache)
	if ec != 0 {
		t.Fatalf("second completion failed: %d %s", ec, em)
	}
	v1 := res1["completion"].(map[string]any)["values"].([]string)
	v2 := res2["completion"].(map[string]any)["values"].([]string)
	if len(v1) != 1 || len(v2) != 1 || v2[0] != "cache-one" {
		t.Errorf("expected cached domain list [cache-one], got first=%v second=%v", v1, v2)
	}
}

type testCaptureSink struct {
	onResp func(*mcpResponse)
}

func (s *testCaptureSink) sendResponse(r *mcpResponse)        { s.onResp(r) }
func (s *testCaptureSink) sendNotification(string, any)       {}

func TestIsWithinDirFailClosed(t *testing.T) {
	base := t.TempDir()
	missingBase := filepath.Join(base, "no-such-base")
	if isWithinDir(missingBase, filepath.Join(missingBase, "child")) {
		t.Errorf("expected isWithinDir to fail closed when base does not exist")
	}
	if !isWithinDir(base, filepath.Join(base, "future", "demo")) {
		t.Errorf("expected nonexistent child under valid base to be allowed")
	}
	if isWithinDir(base, base) {
		t.Errorf("expected isWithinDir to reject base == target")
	}
	if !isWithinDirMode(base, base, true) {
		t.Errorf("expected isWithinDirMode(allowEqual=true) to accept base == target")
	}
	if _, err := resolveAuditPath(base); err != nil {
		t.Errorf("expected resolveAuditPath(base) allowed, got %v", err)
	}
	if _, err := resolveDemoOutput(os.TempDir()); err == nil {
		t.Errorf("expected resolveDemoOutput(os.TempDir()) rejected (exact root)")
	}
	if _, err := resolveAuditPath(os.TempDir()); err != nil {
		t.Errorf("expected resolveAuditPath(os.TempDir()) allowed, got %v", err)
	}

	// Dangling symlink inside base pointing to a nonexistent external path must fail closed.
	outsideTarget := filepath.Join(t.TempDir(), "does-not-exist-outside")
	linkPath := filepath.Join(base, "dangling")
	if err := os.Symlink(outsideTarget, linkPath); err == nil {
		if isWithinDir(base, linkPath) {
			t.Errorf("expected dangling symlink %s -> %s to fail closed", linkPath, outsideTarget)
		}
	} else {
		t.Logf("symlink creation unavailable on this host: %v", err)
	}
}

func TestParseMCPConfigAuthTokenTrimAndReject(t *testing.T) {
	for _, bad := range [][]string{
		{"--auth-token", "   "},
		{"--auth-token=   "},
		{"--auth-token", "\t\n"},
	} {
		if _, err := parseMCPConfig(bad); err == nil {
			t.Errorf("parseMCPConfig(%v) expected error for whitespace-only token", bad)
		}
	}
	cfg, err := parseMCPConfig([]string{"--auth-token", "  tok_trimmed  "})
	if err != nil || cfg.authToken != "tok_trimmed" {
		t.Fatalf("expected trimmed token, got cfg=%+v err=%v", cfg, err)
	}
}

func captureStdoutForTest(t *testing.T, fn func() int) (string, int) {
	t.Helper()
	origOut := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	rc := fn()
	_ = w.Close()
	os.Stdout = origOut
	out := <-done
	_ = r.Close()
	return out, rc
}

func initTempGitRepoForTest(t *testing.T, fileName, fileBody, commitMsg string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary unavailable")
	}
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.invalid")
	runGit("config", "commit.gpgsign", "false")
	fullPath := filepath.Join(repo, filepath.FromSlash(fileName))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(fullPath), err)
	}
	if err := os.WriteFile(fullPath, []byte(fileBody), 0o644); err != nil {
		t.Fatalf("write %s: %v", fullPath, err)
	}
	runGit("add", ".")
	runGit("commit", "-m", commitMsg)
	return repo
}

func TestMCPExpGraphFormatsAndValidation(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	store := expStore()
	if _, err := store.Add(exp.ExperienceRecord{
		ID:         "n1",
		Domain:     "arch",
		Project:    "proj-a",
		Cue:        "first cue",
		Lesson:     "first lesson",
		Evidence:   "ev1",
		Confidence: "high",
	}); err != nil {
		t.Fatalf("seed n1: %v", err)
	}
	if _, err := store.Add(exp.ExperienceRecord{
		ID:         "n2",
		Domain:     "arch",
		Project:    "proj-a",
		Cue:        "second cue",
		Lesson:     "second lesson",
		Evidence:   "ev2",
		Confidence: "medium",
		Links:      []string{"arch/n1"},
	}); err != nil {
		t.Fatalf("seed n2: %v", err)
	}
	if _, err := store.AddWithOptions(exp.ExperienceRecord{
		ID:         "n3",
		Domain:     "arch",
		Project:    "proj-a",
		Cue:        "third cue",
		Lesson:     "third lesson",
		Evidence:   "ev3",
		Confidence: "high",
	}, exp.AddRecordOptions{
		Supersedes: []string{"arch/n1"},
	}); err != nil {
		t.Fatalf("seed n3: %v", err)
	}

	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.readOnly = true
	resps, _, _, code := runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_graph","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_graph","arguments":{"include_superseded":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_graph","arguments":{"format":"mermaid","include_superseded":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_exp_graph","arguments":{"format":"dot","include_superseded":true}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_exp_graph","arguments":{"max_nodes":1,"include_superseded":true}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"harness2_exp_graph","arguments":{"format":"xml"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"harness2_exp_graph","arguments":{"max_nodes":0}}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}

	// Default JSON omits superseded node n1.
	r2 := respByID(t, resps, "2")
	txt2, isErr := toolResultText(t, r2)
	if isErr {
		t.Fatalf("graph json failed: %s", txt2)
	}
	var g2 exp.GraphData
	if err := json.Unmarshal([]byte(txt2), &g2); err != nil {
		t.Fatalf("decode GraphData: %v", err)
	}
	if len(g2.Nodes) != 2 || g2.TotalRecords != 2 {
		t.Fatalf("expected 2 active nodes, got nodes=%d total=%d", len(g2.Nodes), g2.TotalRecords)
	}
	if sc, ok := r2.Result["structuredContent"].(map[string]any); !ok || sc["nodes"] == nil {
		t.Fatalf("expected structuredContent object for json graph, got %#v", r2.Result["structuredContent"])
	}

	// include_superseded=true returns 3 nodes and both link + supersedes edges.
	txt3, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("graph include_superseded failed: %s", txt3)
	}
	var g3 exp.GraphData
	if err := json.Unmarshal([]byte(txt3), &g3); err != nil {
		t.Fatalf("decode g3: %v", err)
	}
	if len(g3.Nodes) != 3 || len(g3.Edges) != 2 {
		t.Fatalf("expected 3 nodes and 2 edges, got nodes=%d edges=%d", len(g3.Nodes), len(g3.Edges))
	}

	// Mermaid returns object-typed structuredContent with diagram.
	r4 := respByID(t, resps, "4")
	txt4, isErr := toolResultText(t, r4)
	if isErr {
		t.Fatalf("graph mermaid failed: %s", txt4)
	}
	var env4 struct {
		Format  string `json:"format"`
		Nodes   int    `json:"nodes"`
		Edges   int    `json:"edges"`
		Diagram string `json:"diagram"`
	}
	if err := json.Unmarshal([]byte(txt4), &env4); err != nil {
		t.Fatalf("decode mermaid envelope: %v", err)
	}
	if env4.Format != "mermaid" || env4.Nodes != 3 || env4.Edges != 2 || !strings.HasPrefix(env4.Diagram, "flowchart LR") {
		t.Fatalf("unexpected mermaid envelope: %+v", env4)
	}
	if sc, ok := r4.Result["structuredContent"].(map[string]any); !ok || sc["format"] != "mermaid" {
		t.Fatalf("expected object structuredContent for mermaid, got %#v", r4.Result["structuredContent"])
	}

	// DOT returns object-typed structuredContent with diagram.
	r5 := respByID(t, resps, "5")
	txt5, isErr := toolResultText(t, r5)
	if isErr {
		t.Fatalf("graph dot failed: %s", txt5)
	}
	var env5 struct {
		Format  string `json:"format"`
		Nodes   int    `json:"nodes"`
		Edges   int    `json:"edges"`
		Diagram string `json:"diagram"`
	}
	if err := json.Unmarshal([]byte(txt5), &env5); err != nil {
		t.Fatalf("decode dot envelope: %v", err)
	}
	if env5.Format != "dot" || env5.Nodes != 3 || env5.Edges != 2 || !strings.HasPrefix(env5.Diagram, "digraph harness2") {
		t.Fatalf("unexpected dot envelope: %+v", env5)
	}
	if sc, ok := r5.Result["structuredContent"].(map[string]any); !ok || sc["format"] != "dot" {
		t.Fatalf("expected object structuredContent for dot, got %#v", r5.Result["structuredContent"])
	}

	// max_nodes=1 caps returned nodes.
	txt6, isErr := toolResultText(t, respByID(t, resps, "6"))
	if isErr {
		t.Fatalf("graph max_nodes=1 failed: %s", txt6)
	}
	var g6 exp.GraphData
	if err := json.Unmarshal([]byte(txt6), &g6); err != nil {
		t.Fatalf("decode g6: %v", err)
	}
	if len(g6.Nodes) != 1 || g6.TotalRecords != 3 {
		t.Fatalf("expected 1 node out of 3 total, got nodes=%d total=%d", len(g6.Nodes), g6.TotalRecords)
	}

	for _, id := range []string{"7", "8"} {
		if _, isErr := toolResultText(t, respByID(t, resps, id)); !isErr {
			t.Errorf("id=%s expected isError=true", id)
		}
	}
}

func TestMCPExpDistillGit(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	fakeLive := "sk_live_" + "1234567890abcdefghijklmnop"
	fakeKV := "supersecret" + "value999"
	body := fmt.Sprintf("package auth\n// %s\nconst k = %q\n", fakeLive, "api_key="+fakeKV)
	repo := initTempGitRepoForTest(t, "internal/auth/token.go", body, "fix(auth): scrub leaked token on timeout")
	repoJSON, _ := json.Marshal(repo)

	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.readOnly = true
	resps, _, _, code := runMCPLinesWithConfig(t, reg, cfg,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_distill_git","arguments":{"repo_dir":%s,"rev":"HEAD","domain":"security","project":"demo-proj"}}}`, string(repoJSON)),
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_distill_git","arguments":{"repo_dir":%s,"rev":"--output=pwn"}}}`, string(repoJSON)),
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_distill_git","arguments":{"repo_dir":"../../outside-escape","rev":"HEAD"}}}`,
	)
	if code != 0 {
		t.Fatalf("exit code=%d", code)
	}

	r2 := respByID(t, resps, "2")
	txt2, isErr := toolResultText(t, r2)
	if isErr {
		t.Fatalf("distill_git failed: %s", txt2)
	}
	if strings.Contains(txt2, fakeLive) || strings.Contains(txt2, fakeKV) {
		t.Fatalf("distill_git leaked unredacted secret in output: %s", txt2)
	}
	var draft exp.GitDistillDraft
	if err := json.Unmarshal([]byte(txt2), &draft); err != nil {
		t.Fatalf("decode GitDistillDraft: %v", err)
	}
	if draft.SecretsScrubbed == 0 {
		t.Errorf("expected secrets_scrubbed > 0, got %+v", draft)
	}
	if draft.SuggestedDomain != "security" || draft.SuggestedProject != "demo-proj" {
		t.Errorf("unexpected domain/project override: domain=%q project=%q", draft.SuggestedDomain, draft.SuggestedProject)
	}
	if draft.Record.Cue == "" || draft.Record.Lesson == "" || draft.Record.Evidence == "" {
		t.Errorf("expected populated draft record, got %+v", draft.Record)
	}
	if sc, ok := r2.Result["structuredContent"].(map[string]any); !ok || sc["short_rev"] == nil {
		t.Fatalf("expected structuredContent for distill_git, got %#v", r2.Result["structuredContent"])
	}

	if txt3, isErr := toolResultText(t, respByID(t, resps, "3")); !isErr {
		t.Errorf("expected rev injection error, got ok: %s", txt3)
	}
	if txt4, isErr := toolResultText(t, respByID(t, resps, "4")); !isErr {
		t.Errorf("expected out-of-root repo_dir error, got ok: %s", txt4)
	}
}

func TestCLIExpGraphSyncDistillGit(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	local := expStore()
	if _, err := local.Add(exp.ExperienceRecord{
		ID:         "loc-1",
		Domain:     "cli",
		Cue:        "local cue",
		Lesson:     "local lesson",
		Evidence:   "local ev",
		Confidence: "high",
	}); err != nil {
		t.Fatalf("seed local: %v", err)
	}

	// cmdExpGraph formats & validation.
	out, rc := captureStdoutForTest(t, func() int { return cmdExpGraph([]string{"--format", "json"}) })
	if rc != 0 {
		t.Fatalf("cmdExpGraph json rc=%d", rc)
	}
	var gd exp.GraphData
	if err := json.Unmarshal([]byte(out), &gd); err != nil || len(gd.Nodes) != 1 {
		t.Fatalf("unexpected graph json out=%q err=%v", out, err)
	}
	out, rc = captureStdoutForTest(t, func() int { return cmdExpGraph([]string{"--format", "mermaid"}) })
	if rc != 0 || !strings.HasPrefix(out, "flowchart LR") {
		t.Fatalf("cmdExpGraph mermaid rc=%d out=%q", rc, out)
	}
	out, rc = captureStdoutForTest(t, func() int { return cmdExpGraph([]string{"--format", "dot"}) })
	if rc != 0 || !strings.HasPrefix(out, "digraph harness2") {
		t.Fatalf("cmdExpGraph dot rc=%d out=%q", rc, out)
	}
	if rc := cmdExpGraph([]string{"--format", "yaml"}); rc == 0 {
		t.Errorf("expected error for invalid graph format")
	}
	if rc := cmdExpGraph([]string{"--max-nodes", "0"}); rc == 0 {
		t.Errorf("expected error for --max-nodes 0")
	}

	// cmdExpSync validation + dry-run / apply.
	remoteDir := t.TempDir()
	remote := exp.NewStore(remoteDir)
	if _, err := remote.Add(exp.ExperienceRecord{
		ID:         "rem-1",
		Domain:     "cli",
		Cue:        "remote cue",
		Lesson:     "remote lesson",
		Evidence:   "remote ev",
		Confidence: "medium",
	}); err != nil {
		t.Fatalf("seed remote: %v", err)
	}
	if rc := cmdExpSync(nil); rc == 0 {
		t.Errorf("expected error when --remote omitted")
	}
	if rc := cmdExpSync([]string{"--remote", remoteDir, "--dry-run", "--apply"}); rc == 0 {
		t.Errorf("expected error when both --dry-run and --apply supplied")
	}
	if rc := cmdExpSync([]string{"--remote", remoteDir, "--direction", "sideways"}); rc == 0 {
		t.Errorf("expected error for invalid --direction")
	}

	out, rc = captureStdoutForTest(t, func() int { return cmdExpSync([]string{"--remote", remoteDir}) })
	if rc != 0 {
		t.Fatalf("cmdExpSync default dry-run rc=%d", rc)
	}
	var dryRep exp.SyncReport
	if err := json.Unmarshal([]byte(out), &dryRep); err != nil {
		t.Fatalf("decode dry sync report: %v (%q)", err, out)
	}
	if !dryRep.DryRun || dryRep.PulledAdded != 1 || dryRep.PushedAdded != 1 {
		t.Fatalf("unexpected dry sync report: %+v", dryRep)
	}
	recs, err := local.ListDomain("cli")
	if err != nil || len(recs) != 1 {
		t.Fatalf("dry-run mutated local store: len=%d err=%v", len(recs), err)
	}

	out, rc = captureStdoutForTest(t, func() int { return cmdExpSync([]string{"--remote", remoteDir, "--apply"}) })
	if rc != 0 {
		t.Fatalf("cmdExpSync --apply rc=%d", rc)
	}
	var applyRep exp.SyncReport
	if err := json.Unmarshal([]byte(out), &applyRep); err != nil {
		t.Fatalf("decode apply sync report: %v (%q)", err, out)
	}
	if applyRep.DryRun || applyRep.PulledAdded != 1 || applyRep.PushedAdded != 1 {
		t.Fatalf("unexpected apply sync report: %+v", applyRep)
	}
	localRecs, _ := local.ListDomain("cli")
	remoteRecs, _ := remote.ListDomain("cli")
	if len(localRecs) != 2 || len(remoteRecs) != 2 {
		t.Fatalf("expected 2 records in both stores after --apply, got local=%d remote=%d", len(localRecs), len(remoteRecs))
	}

	out, rc = captureStdoutForTest(t, func() int {
		return cmdExpSync([]string{"--remote", remoteDir, "--direction", "pull", "--dry-run"})
	})
	if rc != 0 {
		t.Fatalf("cmdExpSync pull dry-run rc=%d", rc)
	}
	var pullRep exp.SyncReport
	if err := json.Unmarshal([]byte(out), &pullRep); err != nil || pullRep.Unchanged != 2 {
		t.Fatalf("expected unchanged=2 after sync, got rep=%+v err=%v", pullRep, err)
	}

	// cmdExpDistillGit draft vs --save.
	repo := initTempGitRepoForTest(t, "pkg/cache/evict.go", "package cache\n// fix race on evict\n", "fix(cache): avoid race during eviction")
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExpDistillGit([]string{"--repo", repo, "--rev", "HEAD", "--domain", "vcs", "--project", "p1"})
	})
	if rc != 0 {
		t.Fatalf("cmdExpDistillGit draft rc=%d", rc)
	}
	var draft exp.GitDistillDraft
	if err := json.Unmarshal([]byte(out), &draft); err != nil || draft.SuggestedDomain != "vcs" || draft.SuggestedProject != "p1" {
		t.Fatalf("unexpected draft: %+v err=%v", draft, err)
	}
	if vcsRecs, _ := local.ListDomain("vcs"); len(vcsRecs) != 0 {
		t.Fatalf("expected draft mode not to persist record, got %d", len(vcsRecs))
	}

	out, rc = captureStdoutForTest(t, func() int {
		return cmdExpDistillGit([]string{"--repo", repo, "--rev", "HEAD", "--domain", "vcs", "--project", "p1", "--save"})
	})
	if rc != 0 {
		t.Fatalf("cmdExpDistillGit --save rc=%d", rc)
	}
	var addRes exp.AddResult
	if err := json.Unmarshal([]byte(out), &addRes); err != nil || addRes.Record.Domain != "vcs" || addRes.Record.ID == "" {
		t.Fatalf("unexpected AddResult: %+v err=%v", addRes, err)
	}
	if vcsRecs, _ := local.ListDomain("vcs"); len(vcsRecs) != 1 {
		t.Fatalf("expected --save to persist 1 record, got %d", len(vcsRecs))
	}
}

func TestMCPExpV21ForFilesAutoLinkUpgradeAndReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	reg := newTestRegistry(t)

	// 1. Add anchored records via harness2_exp_add with files & symbols.
	resps, _, code := runMCPLines(t, reg,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"http-tls","project":"harness2","cue":"validate tls cert and key before tcp bind","lesson":"Stat both cert and key files as regular files before net.Listen.","evidence":"go test ./cmd/harness2","confidence":"high","tags":["tls","http","listener"],"files":["cmd/harness2/mcp_http.go"],"symbols":["validateMCPHTTPConfig"]}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"http-tls","project":"harness2","cue":"enforce tls min version 1.2 on mcp listener","lesson":"Configure tls.Config MinVersion tls.VersionTLS12 for http listener.","evidence":"TestMCPHTTPTLSServeEndToEnd","confidence":"high","tags":["tls","http","listener"],"files":["cmd/harness2/mcp_http.go"],"symbols":["serveMCPHTTP"]}}}`,
	)
	if code != 0 {
		t.Fatalf("seed add exit=%d", code)
	}
	r2 := respByID(t, resps, "2")
	txt2, isErr := toolResultText(t, r2)
	if isErr {
		t.Fatalf("exp_add with files/symbols failed: %s", txt2)
	}
	var addOut mcpExpAddOutput
	if err := json.Unmarshal([]byte(txt2), &addOut); err != nil {
		t.Fatalf("decode addOut: %v", err)
	}
	if len(addOut.Files) != 1 || addOut.Files[0] != "cmd/harness2/mcp_http.go" || len(addOut.Symbols) != 1 || addOut.Symbols[0] != "validateMCPHTTPConfig" {
		t.Fatalf("expected files/symbols persisted, got files=%v symbols=%v", addOut.Files, addOut.Symbols)
	}

	// 2. Test harness2_exp_for_files (full, compact, symbols, validation) + --read-only mode.
	roCfg := defaultMCPConfig()
	roCfg.readOnly = true
	resps, notifs, _, code := runMCPLinesWithConfig(t, reg, roCfg,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_for_files","arguments":{"files":["cmd/harness2/mcp_http.go"],"limit":5,"spread_hops":1}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_exp_for_files","arguments":{"symbols":["validateMCPHTTPConfig"],"compact":true,"budget_chars":2000}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_for_files","arguments":{"files":["cmd/harness2/mcp_http.go"],"limit":0}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"harness2_exp_auto_link","arguments":{"domain":"http-tls"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"harness2_exp_auto_link","arguments":{"domain":"http-tls","apply":true}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"harness2_exp_upgrade","arguments":{"domain":"http-tls"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"harness2_exp_upgrade","arguments":{"domain":"http-tls","apply":true}}}`,
	)
	if code != 0 {
		t.Fatalf("read-only batch exit=%d", code)
	}
	if len(notifs) != 0 {
		t.Fatalf("expected 0 notifications during read-only dry-runs, got %+v", notifs)
	}

	// #2: full for_files
	rForFull := respByID(t, resps, "2")
	txtFull, isErr := toolResultText(t, rForFull)
	if isErr {
		t.Fatalf("for_files full failed: %s", txtFull)
	}
	var fullRes struct {
		StoreRoot string             `json:"store_root"`
		Compact   bool               `json:"compact"`
		Results   []exp.SearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(txtFull), &fullRes); err != nil {
		t.Fatalf("decode fullRes: %v", err)
	}
	if fullRes.StoreRoot == "" || fullRes.Compact || len(fullRes.Results) != 2 {
		t.Fatalf("unexpected fullRes: %+v", fullRes)
	}
	if sc, ok := rForFull.Result["structuredContent"].(map[string]any); !ok || sc["store_root"] == nil || sc["results"] == nil {
		t.Fatalf("missing structuredContent for harness2_exp_for_files: %#v", rForFull.Result["structuredContent"])
	}

	// #3: compact symbol recall
	txtComp, isErr := toolResultText(t, respByID(t, resps, "3"))
	if isErr {
		t.Fatalf("for_files compact failed: %s", txtComp)
	}
	var compRes struct {
		StoreRoot string                    `json:"store_root"`
		Compact   bool                      `json:"compact"`
		Results   []exp.CompactSearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(txtComp), &compRes); err != nil {
		t.Fatalf("decode compRes: %v", err)
	}
	if !compRes.Compact || len(compRes.Results) != 1 || compRes.Results[0].ID != addOut.ID {
		t.Fatalf("unexpected compRes: %+v", compRes)
	}

	// #4: invalid limit -> isError=true
	if _, isErr := toolResultText(t, respByID(t, resps, "4")); !isErr {
		t.Errorf("expected isError=true for limit=0")
	}

	// #5: auto_link dry-run allowed in --read-only and proposes edges.
	txtALDry, isErr := toolResultText(t, respByID(t, resps, "5"))
	if isErr {
		t.Fatalf("auto_link dry-run failed in read-only: %s", txtALDry)
	}
	var alDry exp.AutoLinkReport
	if err := json.Unmarshal([]byte(txtALDry), &alDry); err != nil {
		t.Fatalf("decode alDry: %v", err)
	}
	if !alDry.DryRun || alDry.EdgesAdded == 0 {
		t.Fatalf("expected dry-run proposed edges > 0, got %+v", alDry)
	}

	// #6: auto_link apply=true rejected in --read-only with -32602.
	if r6 := respByID(t, resps, "6"); r6.Error == nil || r6.Error.Code != -32602 {
		t.Fatalf("expected -32602 for auto_link apply=true in --read-only, got %+v", r6)
	}

	// #7: upgrade dry-run allowed in --read-only.
	txtUpDry, isErr := toolResultText(t, respByID(t, resps, "7"))
	if isErr {
		t.Fatalf("upgrade dry-run failed in read-only: %s", txtUpDry)
	}
	var upDry exp.UpgradeReport
	if err := json.Unmarshal([]byte(txtUpDry), &upDry); err != nil || !upDry.DryRun {
		t.Fatalf("unexpected upgrade dry-run: %+v err=%v", upDry, err)
	}

	// #8: upgrade apply=true rejected in --read-only with -32602.
	if r8 := respByID(t, resps, "8"); r8.Error == nil || r8.Error.Code != -32602 {
		t.Fatalf("expected -32602 for upgrade apply=true in --read-only, got %+v", r8)
	}

	// 3. Apply auto_link in RW mode -> emits notifications/resources/list_changed, then second run is idempotent with 0 notifs.
	resps, notifs, _, code = runMCPLinesWithConfig(t, reg, defaultMCPConfig(),
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_auto_link","arguments":{"domain":"http-tls","apply":true,"min_similarity":0.2,"max_links_per_record":4,"same_domain_only":true}}}`,
	)
	if code != 0 {
		t.Fatalf("auto_link apply exit=%d", code)
	}
	txtALApply, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("auto_link apply failed: %s", txtALApply)
	}
	var alApply exp.AutoLinkReport
	if err := json.Unmarshal([]byte(txtALApply), &alApply); err != nil {
		t.Fatalf("decode alApply: %v", err)
	}
	if alApply.DryRun || alApply.EdgesAdded == 0 || alApply.RecordsUpdated != 2 {
		t.Fatalf("unexpected alApply: %+v", alApply)
	}
	sawResChanged := false
	for _, n := range notifs {
		if n.Method == "notifications/resources/list_changed" {
			sawResChanged = true
		}
	}
	if !sawResChanged {
		t.Fatalf("expected notifications/resources/list_changed on auto_link apply, got %+v", notifs)
	}

	resps, notifs, _, code = runMCPLinesWithConfig(t, reg, defaultMCPConfig(),
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_auto_link","arguments":{"domain":"http-tls","apply":true}}}`,
	)
	if code != 0 {
		t.Fatalf("second auto_link apply exit=%d", code)
	}
	txtALSecond, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("second auto_link failed: %s", txtALSecond)
	}
	var alSecond exp.AutoLinkReport
	if err := json.Unmarshal([]byte(txtALSecond), &alSecond); err != nil || alSecond.EdgesAdded != 0 {
		t.Fatalf("expected idempotent 0 edges on second auto_link, got %+v err=%v", alSecond, err)
	}
	if len(notifs) != 0 {
		t.Fatalf("expected 0 notifications when auto_link adds 0 edges, got %+v", notifs)
	}

	// 4. Plant a legacy BOM-prefixed domain file with missing valid_from & anchors, then run harness2_exp_upgrade.
	legacyDir := filepath.Join(expStore().Root, "legacy-mod")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyJSON := `[{"id":"leg-1","domain":"legacy-mod","cue":"check ValidateOrigin in cmd/harness2/mcp_http.go","lesson":"Reject multi-origin headers in ValidateOrigin.","evidence":"unit test","confidence":"high","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`
	bom := []byte{0xEF, 0xBB, 0xBF}
	if err := os.WriteFile(filepath.Join(legacyDir, "records.json"), append(bom, []byte(legacyJSON)...), 0o644); err != nil {
		t.Fatal(err)
	}

	resps, notifs, _, code = runMCPLinesWithConfig(t, reg, defaultMCPConfig(),
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"harness2_exp_upgrade","arguments":{"domain":"legacy-mod","apply":true,"include_consolidate":true}}}`,
	)
	if code != 0 {
		t.Fatalf("upgrade apply exit=%d", code)
	}
	txtUpApply, isErr := toolResultText(t, respByID(t, resps, "1"))
	if isErr {
		t.Fatalf("upgrade apply failed: %s", txtUpApply)
	}
	var upApply exp.UpgradeReport
	if err := json.Unmarshal([]byte(txtUpApply), &upApply); err != nil {
		t.Fatalf("decode upApply: %v", err)
	}
	if upApply.DryRun || upApply.BOMsStripped == 0 || upApply.ValidFromBackfilled != 1 || upApply.AnchorsBackfilled != 1 || upApply.DomainsRewritten == 0 || upApply.Consolidate == nil {
		t.Fatalf("unexpected upApply: %+v", upApply)
	}
	sawResChanged = false
	for _, n := range notifs {
		if n.Method == "notifications/resources/list_changed" {
			sawResChanged = true
		}
	}
	if !sawResChanged {
		t.Fatalf("expected notifications/resources/list_changed on upgrade apply, got %+v", notifs)
	}
}

func TestCLIExpV21ForFilesDriftAutoLinkUpgrade(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())

	// 1. cmdExpAdd with --files and --symbols.
	out, rc := captureStdoutForTest(t, func() int {
		return cmdExp([]string{
			"add",
			"--domain", "anchors",
			"--project", "demo",
			"--cue", "retry idempotent sqlite writes",
			"--lesson", "Wrap write transaction in RetryWrite helper.",
			"--evidence", "go test ./pkg/db",
			"--confidence", "high",
			"--tags", "sqlite,retry,tx",
			"--files", "pkg/db/sqlite.go,pkg/db/tx.go",
			"--symbols", "RetryWrite,OpenDB",
		})
	})
	if rc != 0 {
		t.Fatalf("cmdExp add with files/symbols rc=%d out=%q", rc, out)
	}
	var added exp.ExperienceRecord
	if err := json.Unmarshal([]byte(out), &added); err != nil {
		t.Fatalf("decode added: %v", err)
	}
	if len(added.Files) != 2 || len(added.Symbols) != 2 {
		t.Fatalf("expected 2 files & 2 symbols, got files=%v symbols=%v", added.Files, added.Symbols)
	}

	// Add second related record for auto-link testing.
	if _, rc := captureStdoutForTest(t, func() int {
		return cmdExp([]string{
			"add",
			"--domain", "anchors",
			"--project", "demo",
			"--cue", "busy timeout on sqlite writes",
			"--lesson", "Set busy_timeout pragma when opening sqlite connection.",
			"--evidence", "go test ./pkg/db",
			"--confidence", "high",
			"--tags", "sqlite,retry,tx",
			"--files", "pkg/db/sqlite.go",
			"--symbols", "OpenDB",
		})
	}); rc != 0 {
		t.Fatalf("seed second record rc=%d", rc)
	}

	// 2. cmdExpForFiles (positional, --files, --symbols, --compact, validation errors).
	if rc := cmdExp([]string{"for-files"}); rc == 0 {
		t.Errorf("expected error when for-files has no files or symbols")
	}
	if rc := cmdExp([]string{"for-files", "--limit", "0", "pkg/db/sqlite.go"}); rc == 0 {
		t.Errorf("expected error for --limit 0")
	}
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExp([]string{"for-files", "--symbols", "RetryWrite", "--compact", "--budget-chars", "2000", "--spread-hops", "1", "pkg/db/sqlite.go"})
	})
	if rc != 0 {
		t.Fatalf("cmdExp for-files rc=%d", rc)
	}
	var ffOut struct {
		StoreRoot string                    `json:"store_root"`
		Compact   bool                      `json:"compact"`
		Results   []exp.CompactSearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(out), &ffOut); err != nil || !ffOut.Compact || len(ffOut.Results) == 0 {
		t.Fatalf("unexpected cmdExp for-files output: out=%q err=%v", out, err)
	}

	// 3. cmdExpDrift against temp repo.
	repo := t.TempDir()
	dbFile := filepath.Join(repo, "pkg", "db", "sqlite.go")
	txFile := filepath.Join(repo, "pkg", "db", "tx.go")
	if err := os.MkdirAll(filepath.Dir(dbFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbFile, []byte("package db\nfunc OpenDB() {}\nfunc RetryWrite() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txFile, []byte("package db\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExp([]string{"drift", "--repo", repo, "--domain", "anchors"})
	})
	if rc != 0 {
		t.Fatalf("cmdExp drift clean rc=%d", rc)
	}
	var driftClean exp.DriftReport
	if err := json.Unmarshal([]byte(out), &driftClean); err != nil || driftClean.AnchoredRecords != 2 || driftClean.DriftedCount != 0 {
		t.Fatalf("expected 0 drift, got %+v err=%v", driftClean, err)
	}
	if err := os.Remove(txFile); err != nil {
		t.Fatal(err)
	}
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExp([]string{"drift", "--repo", repo, "--domain", "anchors"})
	})
	if rc != 0 {
		t.Fatalf("cmdExp drift missing file rc=%d", rc)
	}
	var driftHit exp.DriftReport
	if err := json.Unmarshal([]byte(out), &driftHit); err != nil || driftHit.DriftedCount != 1 {
		t.Fatalf("expected 1 drift after removing tx.go, got %+v err=%v", driftHit, err)
	}

	// 4. cmdExpAutoLink (rejects both flags, default dry-run, --apply).
	if rc := cmdExp([]string{"auto-link", "--dry-run", "--apply"}); rc == 0 {
		t.Errorf("expected error when both --dry-run and --apply supplied to auto-link")
	}
	if rc := cmdExp([]string{"auto-link", "--max-links", "0"}); rc == 0 {
		t.Errorf("expected error for --max-links 0")
	}
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExp([]string{"auto-link", "--domain", "anchors", "--same-domain-only", "--max-links", "4"})
	})
	if rc != 0 {
		t.Fatalf("cmdExp auto-link dry-run rc=%d", rc)
	}
	var cliALDry exp.AutoLinkReport
	if err := json.Unmarshal([]byte(out), &cliALDry); err != nil || !cliALDry.DryRun || cliALDry.EdgesAdded == 0 {
		t.Fatalf("unexpected cli auto-link dry-run: %+v err=%v", cliALDry, err)
	}
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExp([]string{"auto-link", "--apply", "--domain", "anchors"})
	})
	if rc != 0 {
		t.Fatalf("cmdExp auto-link --apply rc=%d", rc)
	}
	var cliALApply exp.AutoLinkReport
	if err := json.Unmarshal([]byte(out), &cliALApply); err != nil || cliALApply.DryRun || cliALApply.EdgesAdded == 0 {
		t.Fatalf("unexpected cli auto-link --apply: %+v err=%v", cliALApply, err)
	}

	// 5. cmdExpUpgrade (rejects both flags, default dry-run, --apply --consolidate).
	if rc := cmdExp([]string{"upgrade", "--dry-run", "--apply"}); rc == 0 {
		t.Errorf("expected error when both --dry-run and --apply supplied to upgrade")
	}
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExp([]string{"upgrade", "--domain", "anchors", "--consolidate"})
	})
	if rc != 0 {
		t.Fatalf("cmdExp upgrade dry-run rc=%d", rc)
	}
	var cliUpDry exp.UpgradeReport
	if err := json.Unmarshal([]byte(out), &cliUpDry); err != nil || !cliUpDry.DryRun || cliUpDry.Consolidate == nil {
		t.Fatalf("unexpected cli upgrade dry-run: %+v err=%v", cliUpDry, err)
	}
	out, rc = captureStdoutForTest(t, func() int {
		return cmdExp([]string{"upgrade", "--apply", "--domain", "anchors"})
	})
	if rc != 0 {
		t.Fatalf("cmdExp upgrade --apply rc=%d", rc)
	}
	var cliUpApply exp.UpgradeReport
	if err := json.Unmarshal([]byte(out), &cliUpApply); err != nil || cliUpApply.DryRun {
		t.Fatalf("unexpected cli upgrade --apply: %+v err=%v", cliUpApply, err)
	}
}
