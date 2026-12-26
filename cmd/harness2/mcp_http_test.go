package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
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

	// tools/list returns 27 built-in tools.
	listResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		hdrs,
	)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("tools/list status=%d", listResp.StatusCode)
	}
	listRPC := readJSONBody(t, listResp)
	rawTools, _ := listRPC.Result["tools"].([]any)
	if len(rawTools) != 27 {
		t.Fatalf("expected 27 tools, got %d", len(rawTools))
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

func TestMCPHTTPHostMultiOriginAndContentType(t *testing.T) {
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.httpAddr = "127.0.0.1:8787"
	h := newMCPHTTPHandler(reg, cfg, io.Discard)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`

	// Multi-Origin header -> 403.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Add("Origin", "http://localhost:3000")
	req.Header.Add("Origin", "http://127.0.0.1:3000")
	req.Host = "127.0.0.1:8787"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("multi-origin POST: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("multi-Origin status=%d, want 403", resp.StatusCode)
	}

	// DNS-rebinding / mismatched port Host headers -> 403.
	for _, badHost := range []string{"evil.com:8787", "localhost.evil.com:8787", "127.0.0.1:9999", "evil.com"} {
		r, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initBody))
		r.Header.Set("Content-Type", "application/json")
		r.Host = badHost
		rs, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatalf("Host %q POST: %v", badHost, err)
		}
		_ = rs.Body.Close()
		if rs.StatusCode != http.StatusForbidden {
			t.Errorf("Host %q status=%d, want 403", badHost, rs.StatusCode)
		}
	}

	// Valid loopback hosts matching bound port -> 200.
	for _, goodHost := range []string{"127.0.0.1:8787", "localhost:8787", "[::1]:8787"} {
		r, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initBody))
		r.Header.Set("Content-Type", "application/json")
		r.Host = goodHost
		rs, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatalf("Host %q POST: %v", goodHost, err)
		}
		_ = rs.Body.Close()
		if rs.StatusCode != http.StatusOK {
			t.Errorf("Host %q status=%d, want 200", goodHost, rs.StatusCode)
		}
	}

	// Non-JSON / missing / duplicate Content-Type -> 415.
	for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
		r, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initBody))
		r.Host = "127.0.0.1:8787"
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		rs, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatalf("CT %q POST: %v", ct, err)
		}
		_ = rs.Body.Close()
		if rs.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q status=%d, want 415", ct, rs.StatusCode)
		}
	}
	dupReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initBody))
	dupReq.Host = "127.0.0.1:8787"
	dupReq.Header.Add("Content-Type", "application/json")
	dupReq.Header.Add("Content-Type", "text/plain")
	dupResp, err := http.DefaultClient.Do(dupReq)
	if err != nil {
		t.Fatalf("dup CT POST: %v", err)
	}
	_ = dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("duplicate Content-Type status=%d, want 415", dupResp.StatusCode)
	}

	// application/json; charset=utf-8 -> 200.
	charsetReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initBody))
	charsetReq.Host = "127.0.0.1:8787"
	charsetReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	charsetResp, err := http.DefaultClient.Do(charsetReq)
	if err != nil {
		t.Fatalf("charset CT POST: %v", err)
	}
	_ = charsetResp.Body.Close()
	if charsetResp.StatusCode != http.StatusOK {
		t.Errorf("charset Content-Type status=%d, want 200", charsetResp.StatusCode)
	}
}

func TestMCPHTTPSSEKeepaliveNoTouchAndSubscriberCap(t *testing.T) {
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
	h.keepalive = 20 * time.Millisecond
	h.idleTTL = 100 * time.Millisecond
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

	// Open maxSubscribersPerSession SSE streams.
	cancels := make([]context.CancelFunc, 0, maxSubscribersPerSession)
	resps := make([]*http.Response, 0, maxSubscribersPerSession)
	defer func() {
		for _, c := range cancels {
			c()
		}
		for _, r := range resps {
			_ = r.Body.Close()
		}
	}()
	for i := 0; i < maxSubscribersPerSession; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/mcp", nil)
		req.Header.Set(httpHeaderSession, sid)
		rs, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("SSE open #%d: %v", i, err)
		}
		if rs.StatusCode != http.StatusOK {
			cancel()
			_ = rs.Body.Close()
			t.Fatalf("SSE open #%d status=%d, want 200", i, rs.StatusCode)
		}
		cancels = append(cancels, cancel)
		resps = append(resps, rs)
	}

	// 5th subscriber exceeds cap -> 429 Too Many Requests.
	extraReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/mcp", nil)
	extraReq.Header.Set(httpHeaderSession, sid)
	extraResp, err := http.DefaultClient.Do(extraReq)
	if err != nil {
		t.Fatalf("5th SSE open: %v", err)
	}
	_ = extraResp.Body.Close()
	if extraResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("5th SSE status=%d, want 429", extraResp.StatusCode)
	}

	// Wait past idleTTL while keepalive ticks fire; keepalives must NOT keep the session alive.
	time.Sleep(180 * time.Millisecond)
	afterIdle := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		map[string]string{httpHeaderSession: sid},
	)
	_ = afterIdle.Body.Close()
	if afterIdle.StatusCode != http.StatusNotFound {
		t.Fatalf("session survived idleTTL via SSE keepalives: status=%d, want 404", afterIdle.StatusCode)
	}
}

func TestServeMCPHTTPRemoteWarning(t *testing.T) {
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.httpAddr = "192.0.2.1:0" // TEST-NET-1: fails bind cleanly without firewall prompt
	cfg.allowRemote = true
	cfg.authToken = "tok_" + strings.Repeat("r", 20)

	var errBuf bytes.Buffer
	_ = serveMCPHTTP(t.Context(), reg, cfg, &errBuf)
	if !strings.Contains(errBuf.String(), "cleartext HTTP") || !strings.Contains(errBuf.String(), "TLS") {
		t.Fatalf("expected cleartext HTTP / TLS reverse proxy warning, got %q", errBuf.String())
	}
}

func TestMCPHTTPAuditHarnessPathScope(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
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
	hdrs := map[string]string{httpHeaderSession: sid}

	// Path inside os.TempDir() -> allowed.
	allowedDir := t.TempDir()
	allowedJSON, _ := json.Marshal(allowedDir)
	okResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_audit_harness","arguments":{"path":%s}}}`, string(allowedJSON)),
		hdrs,
	)
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("allowed audit status=%d", okResp.StatusCode)
	}
	if txt, isErr := toolResultText(t, readJSONBody(t, okResp)); isErr {
		t.Fatalf("allowed audit failed: %s", txt)
	}

	// Path outside allowed roots -> rejected.
	outside := "/etc"
	if runtime.GOOS == "windows" {
		outside = `C:\Windows\System32`
	}
	outsideJSON, _ := json.Marshal(outside)
	badResp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp",
		fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"harness2_audit_harness","arguments":{"path":%s}}}`, string(outsideJSON)),
		hdrs,
	)
	if badResp.StatusCode != http.StatusOK {
		t.Fatalf("outside audit HTTP status=%d", badResp.StatusCode)
	}
	if txt, isErr := toolResultText(t, readJSONBody(t, badResp)); !isErr {
		t.Fatalf("expected outside audit path rejected in HTTP mode, got ok: %s", txt)
	}
}

func TestMCPHTTPInitializeRequiresID(t *testing.T) {
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":null,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":"","method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		`{"jsonrpc":"2.0","id":"   ","method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
	} {
		resp := doMCPHTTP(t, http.MethodPost, ts.URL+"/mcp", body, nil)
		sid := resp.Header.Get(httpHeaderSession)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || sid != "" {
			t.Errorf("initialize %s got status=%d sid=%q, want 400 with empty sid", body, resp.StatusCode, sid)
		}
	}
	h.mu.Lock()
	count := len(h.sessions)
	h.mu.Unlock()
	if count != 0 {
		t.Fatalf("expected 0 sessions created for invalid initialize calls, got %d", count)
	}
}

func TestMCPHTTPExperienceWatcherBroadcastsSSE(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	h := newMCPHTTPHandler(reg, defaultMCPConfig(), io.Discard)
	ts := httptest.NewServer(h.routes())
	watchCtx, cancelWatch := context.WithCancel(context.Background())
	watchDone := startExperienceWatcher(watchCtx, expStore().Root, 25*time.Millisecond, func() {
		h.broadcastNotification("notifications/resources/list_changed", nil)
	})
	defer func() {
		cancelWatch()
		<-watchDone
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

	sseCtx, cancelSSE := context.WithCancel(context.Background())
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/mcp", nil)
	if err != nil {
		t.Fatalf("NewRequest GET SSE: %v", err)
	}
	sseReq.Header.Set(httpHeaderSession, sid)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		cancelSSE()
		t.Fatalf("GET /mcp: %v", err)
	}
	if sseResp.StatusCode != http.StatusOK {
		_ = sseResp.Body.Close()
		cancelSSE()
		t.Fatalf("GET /mcp status=%d, want 200", sseResp.StatusCode)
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

	// Write directly to the experience store (simulating an external CLI/IDE write).
	if _, err := expStore().Add(exp.ExperienceRecord{
		Domain:     "watch-ext",
		Cue:        "external write cue",
		Lesson:     "external write lesson",
		Evidence:   "ok",
		Confidence: "high",
	}); err != nil {
		cancelSSE()
		_ = sseResp.Body.Close()
		t.Fatalf("external expStore.Add: %v", err)
	}

	select {
	case ev := <-eventCh:
		if !strings.Contains(ev, "notifications/resources/list_changed") {
			t.Errorf("SSE received unexpected event: %s", ev)
		}
	case <-time.After(3 * time.Second):
		cancelSSE()
		_ = sseResp.Body.Close()
		t.Fatalf("timed out waiting for watcher SSE broadcast")
	}

	cancelSSE()
	_ = sseResp.Body.Close()
	for range eventCh {
	}
}

func generateTestLocalhostTLS(t *testing.T, dir string) (certPath, keyPath string, certPEM []byte) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		t.Fatalf("rand.Int: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("x509.CreateCertificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatalf("x509.MarshalECPrivateKey: %v", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	certPath = filepath.Join(dir, "localhost.crt")
	keyPath = filepath.Join(dir, "localhost.key")
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certPath, keyPath, certPEM
}

type syncLogBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	updated chan struct{}
}

func newSyncLogBuffer() *syncLogBuffer {
	return &syncLogBuffer{updated: make(chan struct{}, 1)}
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	n, err := b.buf.Write(p)
	b.mu.Unlock()
	select {
	case b.updated <- struct{}{}:
	default:
	}
	return n, err
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestParseMCPConfigTLSValidation(t *testing.T) {
	t.Setenv("HARNESS2_MCP_TOKEN", "")

	// Valid space and = forms with --http.
	cfg1, err := parseMCPConfig([]string{"--http", "127.0.0.1:8787", "--tls-cert", "/a/cert.pem", "--tls-key", "/a/key.pem"})
	if err != nil || cfg1.tlsCert != "/a/cert.pem" || cfg1.tlsKey != "/a/key.pem" {
		t.Fatalf("valid space TLS flags failed: cfg=%+v err=%v", cfg1, err)
	}
	cfg2, err := parseMCPConfig([]string{"--http=127.0.0.1:8787", "--tls-cert=/b/cert.pem", "--tls-key=/b/key.pem"})
	if err != nil || cfg2.tlsCert != "/b/cert.pem" || cfg2.tlsKey != "/b/key.pem" {
		t.Fatalf("valid = TLS flags failed: cfg=%+v err=%v", cfg2, err)
	}

	// Reject mismatched pair, empty values, or TLS without --http.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"cert without key", []string{"--http", "127.0.0.1:8787", "--tls-cert", "cert.pem"}},
		{"key without cert", []string{"--http", "127.0.0.1:8787", "--tls-key", "key.pem"}},
		{"tls without http", []string{"--tls-cert", "cert.pem", "--tls-key", "key.pem"}},
		{"empty tls-cert", []string{"--http", "127.0.0.1:8787", "--tls-cert", "   ", "--tls-key", "key.pem"}},
		{"empty tls-cert=", []string{"--http", "127.0.0.1:8787", "--tls-cert=", "--tls-key=key.pem"}},
		{"empty tls-key", []string{"--http", "127.0.0.1:8787", "--tls-cert", "cert.pem", "--tls-key", ""}},
		{"empty tls-key=", []string{"--http", "127.0.0.1:8787", "--tls-cert=cert.pem", "--tls-key="}},
	} {
		if _, err := parseMCPConfig(tc.args); err == nil {
			t.Errorf("%s: expected error for %v", tc.name, tc.args)
		}
	}
}

func TestMCPHTTPTLSValidationAndRemoteWarningSuppression(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath, _ := generateTestLocalhostTLS(t, dir)
	missing := filepath.Join(dir, "does-not-exist.pem")

	// Missing cert or key or non-regular directory must fail before binding.
	for _, tc := range []struct {
		name string
		cfg  mcpConfig
	}{
		{"cert without key", mcpConfig{httpAddr: "127.0.0.1:0", tlsCert: certPath}},
		{"key without cert", mcpConfig{httpAddr: "127.0.0.1:0", tlsKey: keyPath}},
		{"missing cert file", mcpConfig{httpAddr: "127.0.0.1:0", tlsCert: missing, tlsKey: keyPath}},
		{"missing key file", mcpConfig{httpAddr: "127.0.0.1:0", tlsCert: certPath, tlsKey: missing}},
		{"dir as cert file", mcpConfig{httpAddr: "127.0.0.1:0", tlsCert: dir, tlsKey: keyPath}},
		{"dir as key file", mcpConfig{httpAddr: "127.0.0.1:0", tlsCert: certPath, tlsKey: dir}},
	} {
		if err := validateMCPHTTPConfig(tc.cfg); err == nil {
			t.Errorf("%s: expected validateMCPHTTPConfig error", tc.name)
		}
	}

	// Remote bind WITH TLS suppresses the cleartext HTTP warning.
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.httpAddr = "192.0.2.1:0" // TEST-NET-1: fails bind cleanly after warning check
	cfg.allowRemote = true
	cfg.authToken = "tok_" + strings.Repeat("t", 20)
	cfg.tlsCert = certPath
	cfg.tlsKey = keyPath

	var errBuf bytes.Buffer
	rc := serveMCPHTTP(t.Context(), reg, cfg, &errBuf)
	if rc == 0 {
		t.Fatalf("expected bind failure on TEST-NET-1, got rc=0")
	}
	if strings.Contains(errBuf.String(), "cleartext HTTP") {
		t.Fatalf("expected cleartext HTTP warning suppressed when TLS is configured, got %q", errBuf.String())
	}
}

func TestMCPHTTPTLSServeEndToEnd(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	certPath, keyPath, certPEM := generateTestLocalhostTLS(t, t.TempDir())

	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.httpAddr = "127.0.0.1:0"
	cfg.tlsCert = certPath
	cfg.tlsKey = keyPath

	ctx, cancel := context.WithCancel(context.Background())
	logBuf := newSyncLogBuffer()
	doneCh := make(chan int, 1)
	go func() {
		doneCh <- serveMCPHTTP(ctx, reg, cfg, logBuf)
	}()
	defer func() {
		cancel()
		<-doneCh
	}()

	var baseURL string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if m := daemonListenRe.FindStringSubmatch(logBuf.String()); len(m) == 2 {
			baseURL = "https://" + m[1]
			break
		}
		select {
		case rc := <-doneCh:
			t.Fatalf("serveMCPHTTP exited early with rc=%d log=%q", rc, logBuf.String())
		case <-logBuf.updated:
		case <-time.After(25 * time.Millisecond):
		}
	}
	if baseURL == "" {
		t.Fatalf("timed out waiting for HTTPS listener; log=%q", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "https://") {
		t.Fatalf("expected https:// startup log, got %q", logBuf.String())
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatalf("failed to load generated cert into CertPool")
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}

	// Verify TLS < 1.2 is rejected by server MinVersion=TLS1.2.
	oldTr := &http.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    pool,
			MaxVersion: tls.VersionTLS11,
		},
	}
	defer oldTr.CloseIdleConnections()
	oldClient := &http.Client{Transport: oldTr, Timeout: 2 * time.Second}
	if resp, err := oldClient.Get(baseURL + "/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected TLS 1.1 handshake rejected, but succeeded with status %d", resp.StatusCode)
	}

	// 1. POST /mcp initialize over HTTPS.
	initReq, err := http.NewRequest(http.MethodPost, baseURL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`))
	if err != nil {
		t.Fatalf("NewRequest initialize: %v", err)
	}
	initReq.Header.Set("Content-Type", "application/json")
	initResp, err := client.Do(initReq)
	if err != nil {
		t.Fatalf("HTTPS initialize: %v", err)
	}
	if initResp.TLS == nil || initResp.TLS.Version < tls.VersionTLS12 {
		_ = initResp.Body.Close()
		t.Fatalf("expected TLS 1.2+, got %+v", initResp.TLS)
	}
	sid := initResp.Header.Get(httpHeaderSession)
	initRPC := readJSONBody(t, initResp)
	if initResp.StatusCode != http.StatusOK || len(sid) != 64 || initRPC.Error != nil {
		t.Fatalf("HTTPS initialize failed: status=%d sid=%q rpc=%+v", initResp.StatusCode, sid, initRPC)
	}

	// 2. POST /mcp tools/call harness2_version over HTTPS.
	callReq, err := http.NewRequest(http.MethodPost, baseURL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"harness2_version"}}`))
	if err != nil {
		t.Fatalf("NewRequest tools/call: %v", err)
	}
	callReq.Header.Set("Content-Type", "application/json")
	callReq.Header.Set(httpHeaderSession, sid)
	callResp, err := client.Do(callReq)
	if err != nil {
		t.Fatalf("HTTPS tools/call: %v", err)
	}
	if callResp.StatusCode != http.StatusOK {
		_ = callResp.Body.Close()
		t.Fatalf("HTTPS tools/call status=%d", callResp.StatusCode)
	}
	if txt, isErr := toolResultText(t, readJSONBody(t, callResp)); isErr || !strings.Contains(txt, version) {
		t.Fatalf("HTTPS harness2_version unexpected: isErr=%v txt=%q", isErr, txt)
	}

	// 3. GET /ui/ over HTTPS.
	uiResp, err := client.Get(baseURL + "/ui/")
	if err != nil {
		t.Fatalf("HTTPS GET /ui/: %v", err)
	}
	uiBody, _ := io.ReadAll(uiResp.Body)
	_ = uiResp.Body.Close()
	if uiResp.StatusCode != http.StatusOK || !strings.Contains(uiResp.Header.Get("Content-Type"), "text/html") || len(uiBody) == 0 {
		t.Fatalf("HTTPS GET /ui/ failed: status=%d ct=%q len=%d", uiResp.StatusCode, uiResp.Header.Get("Content-Type"), len(uiBody))
	}
}
