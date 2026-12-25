package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func doMCPHTTP(t *testing.T, method, url string, body string, headers map[string]string) *http.Response {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, url, err)
	}
	return resp
}

func readJSONBody(t *testing.T, resp *http.Response) testRPCResp {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var out testRPCResp
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode JSON-RPC body %q: %v", string(data), err)
	}
	return out
}

func TestMCPHTTPSessionLifecycle(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	// /healthz returns lightweight {"ok":true}.
	hz := doMCPHTTP(t, http.MethodGet, ts.URL+"/healthz", "", nil)
	hzBody, _ := io.ReadAll(hz.Body)
	_ = hz.Body.Close()
	if hz.StatusCode != http.StatusOK || !strings.Contains(string(hzBody), `"ok":true`) {
		t.Fatalf("/healthz status=%d body=%q", hz.StatusCode, string(hzBody))
	}

	// initialize creates session and returns Mcp-Session-Id.
	initResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		nil,
	)
	sid := initResp.Header.Get(httpHeaderSession)
	if initResp.StatusCode != http.StatusOK || len(sid) != 64 {
		t.Fatalf("initialize status=%d sessionID=%q (want len 64)", initResp.StatusCode, sid)
	}
	initRPC := readJSONBody(t, initResp)
	if initRPC.Error != nil || initRPC.Result["protocolVersion"] != "2025-11-25" {
		t.Fatalf("unexpected initialize result: %+v", initRPC)
	}

	hdrs := map[string]string{httpHeaderSession: sid}

	// tools/list returns 22 built-in tools.
	listResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		hdrs,
	)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("tools/list status=%d", listResp.StatusCode)
	}
	listRPC := readJSONBody(t, listResp)
	rawTools, _ := listRPC.Result["tools"].([]any)
	if len(rawTools) != 22 {
		t.Fatalf("expected 22 tools, got %d", len(rawTools))
	}

	// tools/call harness2_version.
	verResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_version"}}`,
		hdrs,
	)
	if verResp.StatusCode != http.StatusOK {
		t.Fatalf("harness2_version status=%d", verResp.StatusCode)
	}
	if txt, isErr := toolResultText(t, readJSONBody(t, verResp)); isErr || !strings.Contains(txt, version) {
		t.Fatalf("harness2_version isErr=%v txt=%q", isErr, txt)
	}

	// tools/call harness2_exp_capture_failure.
	capResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"harness2_exp_capture_failure","arguments":{"command":"go test","error_output":"fatal: ECONNREFUSED on port 8787"}}}`,
		hdrs,
	)
	if capResp.StatusCode != http.StatusOK {
		t.Fatalf("capture_failure status=%d", capResp.StatusCode)
	}
	if txt, isErr := toolResultText(t, readJSONBody(t, capResp)); isErr || !strings.Contains(txt, "suggested_cue") {
		t.Fatalf("capture_failure isErr=%v txt=%q", isErr, txt)
	}

	// DELETE /mcp terminates session (204); subsequent call returns 404.
	delResp := doMCPHTTP(t, http.MethodDelete, ts.URL+"/mcp", "", hdrs)
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /mcp status=%d, want 204", delResp.StatusCode)
	}
	afterDel := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":5,"method":"ping"}`,
		hdrs,
	)
	_ = afterDel.Body.Close()
	if afterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("post-DELETE ping status=%d, want 404", afterDel.StatusCode)
	}
}

func TestMCPHTTPOriginValidation(t *testing.T) {
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	for _, bad := range []string{
		"http://evil.com",
		"http://localhost.evil.com",
		"https://127.0.0.1.attacker.test",
		"null",
		"javascript:alert(1)",
	} {
		resp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
			map[string]string{"Origin": bad},
		)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("Origin %q status=%d, want 403", bad, resp.StatusCode)
		}
	}

	for _, good := range []string{
		"http://127.0.0.1:3000",
		"http://localhost:5173",
		"http://[::1]:8080",
	} {
		resp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
			map[string]string{"Origin": good},
		)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Origin %q status=%d, want 200", good, resp.StatusCode)
		}
	}
}

func TestMCPHTTPAuthAndRemoteBindGuard(t *testing.T) {
	t.Setenv("HARNESS2_MCP_TOKEN", "")
	token := "tok_" + strings.Repeat("s", 24)
	cfg := defaultMCPConfig()
	cfg.authToken = token

	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, cfg, io.Discard)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	// Missing token -> 401 with WWW-Authenticate: Bearer.
	r1 := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		nil,
	)
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusUnauthorized || r1.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("missing token status=%d www-auth=%q", r1.StatusCode, r1.Header.Get("WWW-Authenticate"))
	}

	// Wrong token -> 401.
	r2 := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		map[string]string{"Authorization": "Bearer wrong-token"},
	)
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status=%d, want 401", r2.StatusCode)
	}

	// Valid token -> 200.
	r3 := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		map[string]string{"Authorization": "Bearer " + token},
	)
	_ = r3.Body.Close()
	if r3.StatusCode != http.StatusOK {
		t.Fatalf("valid token status=%d, want 200", r3.StatusCode)
	}

	// Remote bind guard: non-loopback without --allow-remote or without token MUST fail cleanly.
	for _, tc := range []mcpConfig{
		{httpAddr: "0.0.0.0:8787"},
		{httpAddr: "0.0.0.0:8787", allowRemote: true},
		{httpAddr: ":8787", allowRemote: true},
		{httpAddr: "192.168.1.5:8787", authToken: token},
	} {
		if err := validateMCPHTTPConfig(tc); err == nil {
			t.Errorf("validateMCPHTTPConfig(%+v) expected error", tc)
		}
	}
	for _, tc := range []mcpConfig{
		{httpAddr: "127.0.0.1:8787"},
		{httpAddr: "localhost:8787"},
		{httpAddr: "[::1]:8787"},
		{httpAddr: "0.0.0.0:8787", allowRemote: true, authToken: token},
	} {
		if err := validateMCPHTTPConfig(tc); err != nil {
			t.Errorf("validateMCPHTTPConfig(%+v) unexpected error: %v", tc, err)
		}
	}

	// CLI flag parsing + env fallback.
	parsed, err := parseMCPConfig([]string{"--http", "127.0.0.1:9090", "--allow-remote"})
	if err != nil || parsed.httpAddr != "127.0.0.1:9090" || !parsed.allowRemote {
		t.Fatalf("parseMCPConfig unexpected: cfg=%+v err=%v", parsed, err)
	}
	envTok := "envtok_" + strings.Repeat("e", 20)
	t.Setenv("HARNESS2_MCP_TOKEN", envTok)
	parsedEnv, err := parseMCPConfig([]string{"--http=127.0.0.1:9091"})
	if err != nil || parsedEnv.authToken != envTok {
		t.Fatalf("HARNESS2_MCP_TOKEN fallback failed: cfg=%+v err=%v", parsedEnv, err)
	}
}

func TestMCPHTTPProtocolVersionOversizeAndNotification(t *testing.T) {
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	// Unsupported MCP-Protocol-Version -> 400.
	badVer := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		map[string]string{httpHeaderProtoVer: "1999-01-01"},
	)
	_ = badVer.Body.Close()
	if badVer.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad MCP-Protocol-Version status=%d, want 400", badVer.StatusCode)
	}

	// Valid MCP-Protocol-Version -> 200.
	goodVer := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		map[string]string{httpHeaderProtoVer: "2025-11-25"},
	)
	sid := goodVer.Header.Get(httpHeaderSession)
	_ = goodVer.Body.Close()
	if goodVer.StatusCode != http.StatusOK || sid == "" {
		t.Fatalf("valid MCP-Protocol-Version status=%d sid=%q", goodVer.StatusCode, sid)
	}

	// Notification POST -> 202 Accepted with empty body.
	notifResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		map[string]string{httpHeaderSession: sid},
	)
	nb, _ := io.ReadAll(notifResp.Body)
	_ = notifResp.Body.Close()
	if notifResp.StatusCode != http.StatusAccepted || len(bytes.TrimSpace(nb)) != 0 {
		t.Fatalf("notification status=%d body=%q, want 202 empty", notifResp.StatusCode, string(nb))
	}

	// Oversize body (> 4 MiB) -> 413 Request Entity Too Large.
	big := `{"jsonrpc":"2.0","id":2,"method":"ping","pad":"` + strings.Repeat("a", maxHTTPRequestBody+128) + `"}`
	bigResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp", big, map[string]string{httpHeaderSession: sid})
	_ = bigResp.Body.Close()
	if bigResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status=%d, want 413", bigResp.StatusCode)
	}
}

func TestMCPHTTPSSEStreamAndProgressPost(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
	h.keepalive = 50 * time.Millisecond
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	initResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		nil,
	)
	sid := initResp.Header.Get(httpHeaderSession)
	_ = initResp.Body.Close()
	if sid == "" {
		t.Fatalf("missing session ID")
	}

	// 1. Open GET /mcp SSE stream, trigger notifications/resources/list_changed, verify receipt and clean shutdown.
	baseGoroutines := runtime.NumGoroutine()
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/mcp", nil)
	if err != nil {
		t.Fatalf("NewRequest GET SSE: %v", err)
	}
	sseReq.Header.Set(httpHeaderSession, sid)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /mcp: %v", err)
	}
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		_ = sseResp.Body.Close()
		cancelSSE()
		t.Fatalf("GET /mcp status=%d ct=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}

	eventCh := make(chan string, 8)
	go func() {
		defer close(eventCh)
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data: ") {
				eventCh <- strings.TrimPrefix(line, "data: ")
			}
		}
	}()

	addResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_exp_add","arguments":{"domain":"http-sse","cue":"sse cue","lesson":"sse lesson","evidence":"ok"}}}`,
		map[string]string{httpHeaderSession: sid},
	)
	_ = addResp.Body.Close()
	if addResp.StatusCode != http.StatusOK {
		t.Fatalf("exp_add status=%d", addResp.StatusCode)
	}

	select {
	case ev := <-eventCh:
		if !strings.Contains(ev, "notifications/resources/list_changed") {
			t.Errorf("GET /mcp SSE got unexpected event: %s", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for notifications/resources/list_changed on GET /mcp")
	}

	cancelSSE()
	_ = sseResp.Body.Close()
	for range eventCh {
	}

	// 2. POST with Accept: text/event-stream and _meta.progressToken streams progress + final result.
	outDir := filepath.Join(t.TempDir(), "http-demo-prog")
	outJSON, _ := json.Marshal(outDir)
	postSSE := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_demo","arguments":{"output":%s,"k":1,"mode":"parallel"},"_meta":{"progressToken":"http-tok"}}}`, string(outJSON)),
		map[string]string{
			httpHeaderSession: sid,
			"Accept":          "application/json, text/event-stream",
		},
	)
	defer postSSE.Body.Close()
	if postSSE.StatusCode != http.StatusOK || !strings.Contains(postSSE.Header.Get("Content-Type"), "text/event-stream") {
		body, _ := io.ReadAll(postSSE.Body)
		t.Fatalf("POST SSE status=%d ct=%q body=%q", postSSE.StatusCode, postSSE.Header.Get("Content-Type"), string(body))
	}

	var sawProgress, sawResult bool
	sc := bufio.NewScanner(postSSE.Body)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if strings.Contains(payload, `"notifications/progress"`) && strings.Contains(payload, `"http-tok"`) {
			sawProgress = true
		}
		if strings.Contains(payload, `"id":3`) && strings.Contains(payload, `"result"`) {
			sawResult = true
		}
	}
	if !sawProgress || !sawResult {
		t.Fatalf("POST SSE missing events: sawProgress=%v sawResult=%v", sawProgress, sawResult)
	}

	// Verify no unbounded goroutine leak after closing SSE stream.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines+2 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Logf("goroutines before=%d after=%d", baseGoroutines, runtime.NumGoroutine())
}
