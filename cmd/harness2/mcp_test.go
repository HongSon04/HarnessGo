package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"harness2/internal/exp"
	"harness2/internal/plugin"
	"harness2/internal/tree"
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
	var in bytes.Buffer
	for _, l := range lines {
		in.WriteString(l)
		in.WriteByte('\n')
	}
	var out, errBuf bytes.Buffer
	code := serveMCP(&in, &out, &errBuf, reg)
	return parseAndVerifyStdout(t, out.String()), errBuf.String(), code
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
		"harness2_exp_add",
		"harness2_exp_list",
		"harness2_exp_forget",
		"harness2_audit_harness",
	}
	for _, name := range want {
		if !names[name] {
			t.Errorf("tools/list missing %q", name)
		}
	}
	if len(rawTools) != 14 {
		t.Errorf("expected 14 static/extra tools with no external plugins, got %d: %v", len(rawTools), names)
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
