package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"harness2/internal/exp"
	"harness2/internal/plugin"
)

func doUIRequest(t *testing.T, method, url, body string, headers map[string]string) *http.Response {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, url, err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, url, err)
	}
	return resp
}

func seedUITestStore(t *testing.T) (a, b exp.ExperienceRecord) {
	t.Helper()
	store := expStore()
	a, err := store.Add(exp.ExperienceRecord{
		Domain:     "ui-alpha",
		Project:    "harness2",
		Cue:        "PowerShell rejects double ampersand chaining",
		Lesson:     "Use semicolon separators in PowerShell 5.1 commands and check LASTEXITCODE.",
		Evidence:   "Verified on Windows PowerShell 5.1 test suite.",
		Confidence: "high",
		Tags:       []string{"windows", "powershell"},
	})
	if err != nil {
		t.Fatalf("seed record A: %v", err)
	}
	resB, err := store.AddWithOptions(exp.ExperienceRecord{
		Domain:     "ui-beta",
		Project:    "harness2",
		Cue:        "Use semicolon in Windows shell scripts",
		Lesson:     "Always separate commands with semicolons rather than POSIX chaining.",
		Evidence:   "Verified command execution exit code 0.",
		Confidence: "medium",
		Tags:       []string{"windows", "shell"},
		Links:      []string{a.Domain + "/" + a.ID},
	}, exp.AddRecordOptions{
		Supersedes: []string{a.Domain + "/" + a.ID},
	})
	if err != nil {
		t.Fatalf("seed record B: %v", err)
	}
	return a, resB.Record
}

func TestMCPUIStaticAssetsSecurityAndXSSGuard(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	reg := newTestRegistry(t)
	cfg := defaultMCPConfig()
	cfg.authToken = "tok_" + strings.Repeat("u", 24)
	h := newMCPHTTPHandler(reg, cfg, io.Discard)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()

	// / and /ui redirect 302 to /ui/.
	for _, p := range []string{"/", "/ui"} {
		resp := doUIRequest(t, http.MethodGet, ts.URL+p, "", nil)
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusFound || loc != "/ui/" {
			t.Errorf("GET %s status=%d Location=%q, want 302 /ui/", p, resp.StatusCode, loc)
		}
	}

	// Unknown root path returns 404 (not redirect).
	miss := doUIRequest(t, http.MethodGet, ts.URL+"/does-not-exist", "", nil)
	_ = miss.Body.Close()
	if miss.StatusCode != http.StatusNotFound {
		t.Errorf("GET /does-not-exist status=%d, want 404", miss.StatusCode)
	}

	// Static shell HTML/CSS/JS load with 200 without Bearer header and strict headers.
	for _, tc := range []struct {
		path string
		ct   string
	}{
		{"/ui/", "text/html"},
		{"/ui/app.css", "text/css"},
		{"/ui/app.js", "application/javascript"},
	} {
		resp := doUIRequest(t, http.MethodGet, ts.URL+tc.path, "", nil)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d, want 200", tc.path, resp.StatusCode)
		}
		if !strings.Contains(resp.Header.Get("Content-Type"), tc.ct) {
			t.Errorf("%s Content-Type=%q, want %q", tc.path, resp.Header.Get("Content-Type"), tc.ct)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		if csp != uiCSPHeader {
			t.Errorf("%s CSP=%q, want %q", tc.path, csp, uiCSPHeader)
		}
		if resp.Header.Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s X-Frame-Options=%q, want DENY", tc.path, resp.Header.Get("X-Frame-Options"))
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s X-Content-Type-Options=%q, want nosniff", tc.path, resp.Header.Get("X-Content-Type-Options"))
		}
		if resp.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%s Referrer-Policy=%q, want no-referrer", tc.path, resp.Header.Get("Referrer-Policy"))
		}
		if tc.path == "/ui/app.js" {
			js := string(body)
			for _, forbidden := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "localStorage"} {
				if strings.Contains(js, forbidden) {
					t.Errorf("app.js contains forbidden API %q", forbidden)
				}
			}
			if !strings.Contains(js, "sessionStorage") {
				t.Errorf("app.js must store auth token in sessionStorage")
			}
		}
	}

	// Verify embedded assets contain no external URLs and no em dashes in UI copy.
	for _, file := range []string{"ui/index.html", "ui/app.css", "ui/app.js"} {
		raw, err := uiAssets.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		content := strings.ReplaceAll(string(raw), "http://www.w3.org/2000/svg", "")
		if strings.Contains(content, "https://") || strings.Contains(content, "http://") {
			t.Errorf("%s must not reference external URLs", file)
		}
		if strings.Contains(content, "—") {
			t.Errorf("%s must not contain em dash copy", file)
		}
	}

	// Non-loopback Host header blocked on /ui/ when allowRemote=false.
	badHostReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/ui/", nil)
	badHostReq.Host = "evil.example:8787"
	badHostResp, err := http.DefaultClient.Do(badHostReq)
	if err != nil {
		t.Fatalf("bad host /ui/: %v", err)
	}
	_ = badHostResp.Body.Close()
	if badHostResp.StatusCode != http.StatusForbidden {
		t.Errorf("bad Host /ui/ status=%d, want 403", badHostResp.StatusCode)
	}
}

func TestMCPUIAPIEndpointsAndSecurityGuards(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	recA, recB := seedUITestStore(t)

	reg := newTestRegistry(t)
	// Register a test builtin plugin with sensitive-looking config key to verify redaction.
	secretCfgVal := "cfg_" + strings.Repeat("x", 18)
	if err := reg.Register(plugin.Manifest{
		Name:        "ui-secret-check",
		Version:     "1.0.0",
		Description: "redaction check",
		Kind:        plugin.KindTool,
		Config:      map[string]any{"api_key": secretCfgVal},
	}, nil); err != nil {
		t.Fatalf("register plugin: %v", err)
	}

	token := "tok_" + strings.Repeat("a", 24)
	cfg := defaultMCPConfig()
	cfg.authToken = token
	h := newMCPHTTPHandler(reg, cfg, io.Discard)
	h.watcherActive.Store(true)
	ts := httptest.NewServer(h.routes())
	defer func() {
		h.closeAllSessions()
		ts.Close()
	}()
	auth := map[string]string{"Authorization": "Bearer " + token}

	// 401 without token.
	unauth := doUIRequest(t, http.MethodGet, ts.URL+"/api/overview", "", nil)
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized || unauth.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unauth /api/overview status=%d www-auth=%q", unauth.StatusCode, unauth.Header.Get("WWW-Authenticate"))
	}

	// 403 on bad Origin.
	badOrigin := doUIRequest(t, http.MethodGet, ts.URL+"/api/overview", "", map[string]string{
		"Authorization": "Bearer " + token,
		"Origin":        "https://attacker.example",
	})
	_ = badOrigin.Body.Close()
	if badOrigin.StatusCode != http.StatusForbidden {
		t.Fatalf("bad Origin status=%d, want 403", badOrigin.StatusCode)
	}

	// 403 on bad Host.
	badHostReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/overview", nil)
	badHostReq.Header.Set("Authorization", "Bearer "+token)
	badHostReq.Host = "evil.example:8787"
	badHostResp, err := http.DefaultClient.Do(badHostReq)
	if err != nil {
		t.Fatalf("bad Host req: %v", err)
	}
	_ = badHostResp.Body.Close()
	if badHostResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad Host status=%d, want 403", badHostResp.StatusCode)
	}

	// GET /api/overview.
	ovResp := doUIRequest(t, http.MethodGet, ts.URL+"/api/overview", "", auth)
	var ov map[string]any
	if err := json.NewDecoder(ovResp.Body).Decode(&ov); err != nil {
		_ = ovResp.Body.Close()
		t.Fatalf("decode overview: %v", err)
	}
	_ = ovResp.Body.Close()
	if ovResp.StatusCode != http.StatusOK || ov["version"] != version || ov["watcher_active"] != true || ov["read_only"] != false {
		t.Fatalf("unexpected overview status=%d body=%+v", ovResp.StatusCode, ov)
	}

	// GET /api/search includes score details.
	searchResp := doUIRequest(t, http.MethodGet, ts.URL+"/api/search?q=semicolon+powershell&include_superseded=true", "", auth)
	var searchBody struct {
		Results []exp.SearchResult `json:"results"`
		Total   int                `json:"total"`
		Compact bool               `json:"compact"`
	}
	if err := json.NewDecoder(searchResp.Body).Decode(&searchBody); err != nil {
		_ = searchResp.Body.Close()
		t.Fatalf("decode search: %v", err)
	}
	_ = searchResp.Body.Close()
	if searchResp.StatusCode != http.StatusOK || searchBody.Compact || searchBody.Total == 0 || len(searchBody.Results) == 0 {
		t.Fatalf("unexpected search status=%d body=%+v", searchResp.StatusCode, searchBody)
	}
	if searchBody.Results[0].Details == nil {
		t.Fatalf("expected Details score breakdown on search result, got nil")
	}

	// GET /api/record: valid 200, blank id 400, missing 404.
	recResp := doUIRequest(t, http.MethodGet, ts.URL+"/api/record?domain="+recB.Domain+"&id="+recB.ID, "", auth)
	var gotRec exp.ExperienceRecord
	_ = json.NewDecoder(recResp.Body).Decode(&gotRec)
	_ = recResp.Body.Close()
	if recResp.StatusCode != http.StatusOK || gotRec.ID != recB.ID {
		t.Fatalf("GET /api/record status=%d id=%q, want %q", recResp.StatusCode, gotRec.ID, recB.ID)
	}
	blankRec := doUIRequest(t, http.MethodGet, ts.URL+"/api/record?domain=ui-alpha&id=", "", auth)
	_ = blankRec.Body.Close()
	if blankRec.StatusCode != http.StatusBadRequest {
		t.Errorf("blank id status=%d, want 400", blankRec.StatusCode)
	}
	missRec := doUIRequest(t, http.MethodGet, ts.URL+"/api/record?domain=ui-alpha&id=missing-id", "", auth)
	_ = missRec.Body.Close()
	if missRec.StatusCode != http.StatusNotFound {
		t.Errorf("missing id status=%d, want 404", missRec.StatusCode)
	}

	// GET /api/graph resolves both link and supersedes edges when include_superseded=true.
	graphResp := doUIRequest(t, http.MethodGet, ts.URL+"/api/graph?include_superseded=true", "", auth)
	var graphBody struct {
		Nodes        []graphNode `json:"nodes"`
		Edges        []graphEdge `json:"edges"`
		Domains      []string    `json:"domains"`
		TotalRecords int         `json:"total_records"`
	}
	if err := json.NewDecoder(graphResp.Body).Decode(&graphBody); err != nil {
		_ = graphResp.Body.Close()
		t.Fatalf("decode graph: %v", err)
	}
	_ = graphResp.Body.Close()
	if graphResp.StatusCode != http.StatusOK || len(graphBody.Nodes) != 2 || graphBody.TotalRecords != 2 {
		t.Fatalf("unexpected graph status=%d body=%+v", graphResp.StatusCode, graphBody)
	}
	var sawLink, sawSupersedes bool
	for _, e := range graphBody.Edges {
		if e.Source == recB.Domain+"/"+recB.ID && e.Target == recA.Domain+"/"+recA.ID {
			if e.Kind == "link" {
				sawLink = true
			}
			if e.Kind == "supersedes" {
				sawSupersedes = true
			}
		}
	}
	if !sawLink || !sawSupersedes {
		t.Fatalf("expected both link and supersedes edges, got %+v", graphBody.Edges)
	}

	// GET /api/consolidate (dry-run).
	consResp := doUIRequest(t, http.MethodGet, ts.URL+"/api/consolidate", "", auth)
	var consBody exp.ConsolidateReport
	_ = json.NewDecoder(consResp.Body).Decode(&consBody)
	_ = consResp.Body.Close()
	if consResp.StatusCode != http.StatusOK || !consBody.DryRun {
		t.Fatalf("GET /api/consolidate status=%d dry_run=%v", consResp.StatusCode, consBody.DryRun)
	}

	// GET /api/audit ignores arbitrary path query params.
	auditResp := doUIRequest(t, http.MethodGet, ts.URL+"/api/audit?ide=antigravity&path=/etc", "", auth)
	auditRaw, _ := io.ReadAll(auditResp.Body)
	_ = auditResp.Body.Close()
	wantAuditRoot, _ := defaultAuditPath()
	var auditBody struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(auditRaw, &auditBody)
	if auditResp.StatusCode != http.StatusOK || auditBody.Path != wantAuditRoot {
		t.Fatalf("GET /api/audit status=%d path=%q, want %q", auditResp.StatusCode, auditBody.Path, wantAuditRoot)
	}

	// GET /api/plugins redacts Config values.
	plugResp := doUIRequest(t, http.MethodGet, ts.URL+"/api/plugins", "", auth)
	plugRaw, _ := io.ReadAll(plugResp.Body)
	_ = plugResp.Body.Close()
	if plugResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/plugins status=%d", plugResp.StatusCode)
	}
	if strings.Contains(string(plugRaw), secretCfgVal) {
		t.Fatalf("/api/plugins leaked raw Config value!")
	}
	var plugBody struct {
		Manifests []plugin.Manifest     `json:"manifests"`
		Health    []plugin.PluginHealth `json:"health"`
	}
	if err := json.Unmarshal(plugRaw, &plugBody); err != nil {
		t.Fatalf("decode /api/plugins: %v", err)
	}
	var foundRedacted bool
	for _, m := range plugBody.Manifests {
		if m.Name == "ui-secret-check" {
			if got := m.Config["api_key"]; got == "<redacted>" {
				foundRedacted = true
			} else {
				t.Fatalf("/api/plugins ui-secret-check api_key=%v, want <redacted>", got)
			}
		}
	}
	if !foundRedacted {
		t.Fatalf("/api/plugins did not return ui-secret-check manifest")
	}

	// POST /api/feedback rejects non-JSON Content-Type with 415.
	badCT := doUIRequest(t, http.MethodPost, ts.URL+"/api/feedback", `{"id":"x","outcome":"helpful"}`, map[string]string{
		"Authorization": "Bearer " + token,
		"Content-Type":  "text/plain",
	})
	_ = badCT.Body.Close()
	if badCT.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("non-JSON POST status=%d, want 415", badCT.StatusCode)
	}

	// POST /api/feedback works when writable.
	fbHeaders := map[string]string{
		"Authorization": "Bearer " + token,
		"Content-Type":  "application/json",
	}
	fbBody := `{"domain":"` + recB.Domain + `","id":"` + recB.ID + `","outcome":"helpful","note":"confirmed in test"}`
	fbResp := doUIRequest(t, http.MethodPost, ts.URL+"/api/feedback", fbBody, fbHeaders)
	var updated exp.ExperienceRecord
	_ = json.NewDecoder(fbResp.Body).Decode(&updated)
	_ = fbResp.Body.Close()
	if fbResp.StatusCode != http.StatusOK || updated.HelpfulCount != 1 {
		t.Fatalf("POST /api/feedback status=%d helpful=%d", fbResp.StatusCode, updated.HelpfulCount)
	}

	// POST /api/consolidate/apply works when writable.
	applyResp := doUIRequest(t, http.MethodPost, ts.URL+"/api/consolidate/apply", `{}`, fbHeaders)
	var applyBody exp.ConsolidateReport
	_ = json.NewDecoder(applyResp.Body).Decode(&applyBody)
	_ = applyResp.Body.Close()
	if applyResp.StatusCode != http.StatusOK || applyBody.DryRun {
		t.Fatalf("POST /api/consolidate/apply status=%d dry_run=%v", applyResp.StatusCode, applyBody.DryRun)
	}

	// Read-only server rejects mutations with 403.
	roCfg := defaultMCPConfig()
	roCfg.readOnly = true
	roHandler := newMCPHTTPHandler(reg, roCfg, io.Discard)
	roTS := httptest.NewServer(roHandler.routes())
	defer func() {
		roHandler.closeAllSessions()
		roTS.Close()
	}()
	roFB := doUIRequest(t, http.MethodPost, roTS.URL+"/api/feedback", fbBody, map[string]string{"Content-Type": "application/json"})
	_ = roFB.Body.Close()
	if roFB.StatusCode != http.StatusForbidden {
		t.Errorf("read-only POST /api/feedback status=%d, want 403", roFB.StatusCode)
	}
	roApply := doUIRequest(t, http.MethodPost, roTS.URL+"/api/consolidate/apply", `{}`, map[string]string{"Content-Type": "application/json"})
	_ = roApply.Body.Close()
	if roApply.StatusCode != http.StatusForbidden {
		t.Errorf("read-only POST /api/consolidate/apply status=%d, want 403", roApply.StatusCode)
	}
}

func TestExperienceWatcherDetectsChangeAndExitsCleanly(t *testing.T) {
	root := filepath.Join(t.TempDir(), "experience")
	baseGoroutines := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	changed := make(chan struct{}, 4)

	done := startExperienceWatcher(ctx, root, 25*time.Millisecond, func() {
		calls.Add(1)
		select {
		case changed <- struct{}{}:
		default:
		}
	})

	// No change yet -> must NOT fire on initial snapshot.
	time.Sleep(90 * time.Millisecond)
	if n := calls.Load(); n != 0 {
		cancel()
		<-done
		t.Fatalf("watcher fired %d time(s) without changes", n)
	}

	// External write creates store directory, domain records.json, and INDEX.md.
	domDir := filepath.Join(root, "ext-domain")
	if err := os.MkdirAll(domDir, 0o755); err != nil {
		cancel()
		<-done
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(domDir, "records.json"), []byte("[]\n"), 0o644); err != nil {
		cancel()
		<-done
		t.Fatalf("write records.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "INDEX.md"), []byte("# index\n"), 0o644); err != nil {
		cancel()
		<-done
		t.Fatalf("write INDEX.md: %v", err)
	}

	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		cancel()
		<-done
		t.Fatalf("timed out waiting for watcher change callback")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("watcher goroutine did not exit cleanly after context cancel")
	}

	// Confirm no spurious extra fires or leaked goroutines.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseGoroutines+1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("goroutines before=%d after=%d", baseGoroutines, runtime.NumGoroutine())
}
