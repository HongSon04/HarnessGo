package exp

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVectorQuantizationAccuracy(t *testing.T) {
	a := []float32{0.82, -0.31, 0.44, 0.05, -0.77, 0.19, 0.63, -0.12}
	b := []float32{0.79, -0.28, 0.48, 0.01, -0.75, 0.22, 0.60, -0.15}

	scale, q := quantizeVector(b)
	deq := dequantizeVector(scale, q)
	if len(deq) != len(b) {
		t.Fatalf("len mismatch: %d vs %d", len(deq), len(b))
	}

	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	exactCos := dot / (math.Sqrt(na) * math.Sqrt(nb))
	qCos := cosineSimQuantized(a, q)
	if math.Abs(exactCos-qCos) > 0.01 {
		t.Fatalf("quantized cosine error too large: exact=%.6f quantized=%.6f", exactCos, qCos)
	}
}

func TestVectorSSRFProtection(t *testing.T) {
	blocked := []string{
		"http://169.254.169.254/latest/meta-data",
		"https://169.254.169.254/v1/embeddings",
		"http://10.0.0.1:8080/v1/embeddings",
		"https://10.0.0.1/v1/embeddings",
		"https://172.16.0.5/v1/embeddings",
		"https://192.168.1.10/v1/embeddings",
		"https://100.64.0.1/v1/embeddings",
		"https://[fe80::1]/v1/embeddings",
		"https://[fc00::1]/v1/embeddings",
		"http://[::ffff:169.254.169.254]/v1/embeddings",
		"https://[::ffff:169.254.169.254]/v1/embeddings",
		"http://example.com/v1/embeddings",
		"ftp://127.0.0.1/v1/embeddings",
	}
	ctx := context.Background()
	for _, raw := range blocked {
		if _, err := validateEmbedURL(ctx, raw, false); err == nil {
			t.Errorf("expected SSRF block for %q, got nil", raw)
		}
	}

	allowed := []string{
		"http://127.0.0.1:11434/v1/embeddings",
		"http://localhost:11434/v1/embeddings",
		"http://[::1]:11434/v1/embeddings",
		"https://127.0.0.1:8443/v1/embeddings",
	}
	for _, raw := range allowed {
		if _, err := validateEmbedURL(ctx, raw, false); err != nil {
			t.Errorf("expected loopback allowed for %q, got %v", raw, err)
		}
	}

	// Redirect from loopback to metadata IP must be blocked.
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirSrv.Close()

	_, err := fetchEmbeddings(ctx, embedConfig{
		endpoint:     redirSrv.URL,
		model:        "test-model",
		allowPrivate: false,
	}, []string{"hello"})
	if err == nil {
		t.Fatal("expected redirect to metadata IP to be blocked")
	}
}

func TestVectorThreeWayRRFAndCacheAndFallback(t *testing.T) {
	var calls atomic.Int32
	var batchCalls atomic.Int32
	var gotAuth string
	fakeKey := "sk_test_" + "dummy_embed_key_00001"

	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotAuth = r.Header.Get("Authorization")
		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(req.Input) > 1 {
			batchCalls.Add(1)
		}
		type item struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		}
		resp := struct {
			Data []item `json:"data"`
		}{Data: make([]item, len(req.Input))}
		for i, text := range req.Input {
			vec := []float32{0.05, 0.99, 0.01, 0.0}
			lower := strings.ToLower(text)
			if strings.Contains(lower, "semantic needle") || strings.Contains(lower, "completely orthogonal concept") {
				vec = []float32{0.99, 0.05, 0.0, 0.0}
			}
			resp.Data[i] = item{Embedding: vec, Index: i}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer embedSrv.Close()

	t.Setenv(envEmbedURL, embedSrv.URL)
	t.Setenv(envEmbedModel, "mock-embed-v1")
	t.Setenv(envEmbedAPIKey, fakeKey)

	root := t.TempDir()
	s := NewStore(root)
	target, err := s.Add(ExperienceRecord{
		Domain:   "arch",
		Cue:      "Completely orthogonal concept in storage",
		Lesson:   "Use ring buffer batching for high throughput pipelines",
		Evidence: "Verified in production soak test",
	})
	if err != nil {
		t.Fatalf("Add target: %v", err)
	}
	if _, err := s.Add(ExperienceRecord{
		Domain:   "arch",
		Cue:      "Unrelated UI stylesheet color tweak",
		Lesson:   "Keep dark theme contrast ratios above WCAG AA",
		Evidence: "Checked with axe audit",
	}); err != nil {
		t.Fatalf("Add distractor: %v", err)
	}

	// First search populates .vectors.json and boosts target despite zero lexical overlap.
	res1, err := s.SearchWithOptions(SearchOptions{
		Query:               "semantic needle",
		IncludeScoreDetails: true,
	})
	if err != nil {
		t.Fatalf("Search1: %v", err)
	}
	if len(res1) == 0 || res1[0].Record.ID != target.ID {
		t.Fatalf("expected target %s via 3-way RRF, got %+v", target.ID, res1)
	}
	if res1[0].Details == nil || res1[0].Details.VectorSim < 0.90 {
		t.Fatalf("expected VectorSim >= 0.90, got %+v", res1[0].Details)
	}
	if gotAuth != "Bearer "+fakeKey {
		t.Fatalf("expected Bearer auth header, got %q", gotAuth)
	}

	// Cache file must exist and must never contain the API key.
	cacheBytes, err := os.ReadFile(filepath.Join(root, vectorCacheFile))
	if err != nil {
		t.Fatalf("ReadFile vector cache: %v", err)
	}
	if strings.Contains(string(cacheBytes), fakeKey) {
		t.Fatal("vector cache leaked API key")
	}

	// Second search hits cache: only 1 query embedding call, 0 new batch calls.
	prevBatches := batchCalls.Load()
	prevCalls := calls.Load()
	res2, err := s.SearchWithOptions(SearchOptions{
		Query:               "semantic needle",
		IncludeScoreDetails: true,
	})
	if err != nil || len(res2) == 0 || res2[0].Record.ID != target.ID {
		t.Fatalf("Search2 cached: res=%+v err=%v", res2, err)
	}
	if batchCalls.Load() != prevBatches {
		t.Fatalf("expected 0 batch calls on cache hit, got delta %d", batchCalls.Load()-prevBatches)
	}
	if calls.Load() != prevCalls+1 {
		t.Fatalf("expected exactly 1 query call on cache hit, got delta %d", calls.Load()-prevCalls)
	}

	// HTTP 500 fallback: search falls back cleanly to 2-Way RRF with no error and no leaked key.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal error "+fakeKey, http.StatusInternalServerError)
	}))
	defer failSrv.Close()
	t.Setenv(envEmbedURL, failSrv.URL)

	resFail, err := s.SearchWithOptions(SearchOptions{
		Query: "ring buffer batching",
	})
	if err != nil {
		t.Fatalf("expected silent fallback on HTTP 500, got error: %v", err)
	}
	if len(resFail) == 0 || resFail[0].Record.ID != target.ID {
		t.Fatalf("expected lexical fallback to find target, got %+v", resFail)
	}

	// Slow server timeout fallback must not hang beyond embedQueryTimeout.
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()
	t.Setenv(envEmbedURL, slowSrv.URL)

	start := time.Now()
	resSlow, err := s.Search("ring buffer batching", "", 5)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected silent fallback on timeout, got %v", err)
	}
	if len(resSlow) == 0 || resSlow[0].Record.ID != target.ID {
		t.Fatalf("expected lexical fallback after timeout, got %+v", resSlow)
	}
	if elapsed > 3500*time.Millisecond {
		t.Fatalf("timeout fallback took too long: %v", elapsed)
	}
}

func TestVectorSSRFRedirectsAndBlockedRanges(t *testing.T) {
	ctx := context.Background()
	blocked := []string{
		"https://0.0.0.0/v1/embeddings",
		"https://0.1.2.3/v1/embeddings",
		"https://[::ffff:0.1.2.3]/v1/embeddings",
		"https://198.18.0.1/v1/embeddings",
		"https://198.19.255.254/v1/embeddings",
		"https://[::ffff:198.18.0.1]/v1/embeddings",
		"https://255.255.255.255/v1/embeddings",
		"https://[64:ff9b::127.0.0.1]/v1/embeddings",
		"https://[2002:7f00:1::]/v1/embeddings",
		"https://[2001:0000:4136:e378:8000:63bf:3fff:fdd2]/v1/embeddings",
	}
	for _, raw := range blocked {
		if _, err := validateEmbedURL(ctx, raw, false); err == nil {
			t.Errorf("expected SSRF block for %q, got nil", raw)
		}
	}

	client := newEmbedHTTPClient(false)
	mustReq := func(raw string) *http.Request {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, raw, nil)
		if err != nil {
			t.Fatalf("NewRequest %q: %v", raw, err)
		}
		return r
	}

	// Non-loopback -> loopback redirect must be blocked.
	for _, target := range []string{
		"http://127.0.0.1:8787/mcp",
		"http://localhost:8787/mcp",
		"https://[::1]:8443/v1/embeddings",
	} {
		err := client.CheckRedirect(mustReq(target), []*http.Request{mustReq("https://8.8.8.8/v1/embeddings")})
		if err == nil {
			t.Errorf("expected non-loopback -> loopback redirect to %q to be blocked", target)
		}
	}

	// >3 redirects (and len(via) >= 3) must be rejected.
	if err := client.CheckRedirect(mustReq("http://127.0.0.1:1/d"), []*http.Request{
		mustReq("http://127.0.0.1:1/a"),
		mustReq("http://127.0.0.1:1/b"),
		mustReq("http://127.0.0.1:1/c"),
	}); err == nil {
		t.Fatal("expected redirect chain >= 3 to be rejected")
	}

	// Cross-origin redirect must strip Authorization header (port change and scheme change).
	fakeKey := "sk_test_" + "dummy_redir_key_00001"
	portReq := mustReq("http://127.0.0.1:2222/v1/embeddings")
	portReq.Header.Set("Authorization", "Bearer "+fakeKey)
	if err := client.CheckRedirect(portReq, []*http.Request{mustReq("http://127.0.0.1:1111/v1/embeddings")}); err != nil {
		t.Fatalf("unexpected loopback->loopback redirect error: %v", err)
	}
	if got := portReq.Header.Get("Authorization"); got != "" {
		t.Fatalf("expected Authorization stripped on port change redirect, got %q", got)
	}

	// Same-origin redirect keeps Authorization.
	sameReq := mustReq("http://127.0.0.1:1111/v2/embeddings")
	sameReq.Header.Set("Authorization", "Bearer "+fakeKey)
	if err := client.CheckRedirect(sameReq, []*http.Request{mustReq("http://127.0.0.1:1111/v1/embeddings")}); err != nil {
		t.Fatalf("unexpected same-origin redirect error: %v", err)
	}
	if got := sameReq.Header.Get("Authorization"); got != "Bearer "+fakeKey {
		t.Fatalf("expected Authorization preserved on same-origin redirect, got %q", got)
	}

	// End-to-end cross-origin redirect between two loopback httptest servers strips Authorization.
	var targetAuth atomic.Value
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.9,0.1],"index":0}]}`))
	}))
	defer targetSrv.Close()

	srcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL, http.StatusTemporaryRedirect)
	}))
	defer srcSrv.Close()

	vecs, err := fetchEmbeddings(ctx, embedConfig{
		endpoint: srcSrv.URL,
		model:    "test-model",
		apiKey:   fakeKey,
	}, []string{"hello"})
	if err != nil || len(vecs) != 1 {
		t.Fatalf("cross-origin loopback redirect failed: vecs=%v err=%v", vecs, err)
	}
	if got, _ := targetAuth.Load().(string); got != "" {
		t.Fatalf("expected target to receive empty Authorization header, got %q", got)
	}
}

func TestVectorCacheSecurityLockingAndSkipWrite(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var blockQuery atomic.Bool
	blockQuery.Store(true)

	embedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req embedRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if blockQuery.Load() && len(req.Input) == 1 {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
		type item struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		}
		resp := struct {
			Data []item `json:"data"`
		}{Data: make([]item, len(req.Input))}
		for i := range req.Input {
			resp.Data[i] = item{Embedding: []float32{0.9, 0.1, 0.0, 0.0}, Index: i}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer embedSrv.Close()

	t.Setenv(envEmbedURL, embedSrv.URL)
	t.Setenv(envEmbedModel, "mock-embed-v1")
	t.Setenv(envEmbedAPIKey, "")

	root := t.TempDir()
	s := NewStore(root)
	r1, err := s.Add(ExperienceRecord{
		Domain:   "alpha",
		Cue:      "First semantic vector record",
		Lesson:   "Lesson one",
		Evidence: "Evidence one",
	})
	if err != nil {
		t.Fatalf("Add r1: %v", err)
	}

	// Verify SearchWithOptions releases s.mu.RLock before outbound HTTP embedding call.
	searchDone := make(chan error, 1)
	go func() {
		_, err := s.SearchWithOptions(SearchOptions{
			Query:           "first vector",
			SkipVectorWrite: true,
		})
		searchDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("embedding server was not reached")
	}

	// Must not block waiting for SearchWithOptions's HTTP request.
	addDone := make(chan error, 1)
	var r2 ExperienceRecord
	go func() {
		var addErr error
		r2, addErr = s.Add(ExperienceRecord{
			Domain:   "alpha",
			Cue:      "Second semantic vector record",
			Lesson:   "Lesson two",
			Evidence: "Evidence two",
		})
		addDone <- addErr
	}()
	select {
	case err := <-addDone:
		if err != nil {
			close(release)
			t.Fatalf("concurrent Add while embedding in-flight failed: %v", err)
		}
	case <-time.After(1500 * time.Millisecond):
		close(release)
		t.Fatal("s.Add blocked while embedding HTTP request was in-flight (RLock held across I/O)")
	}
	close(release)
	if err := <-searchDone; err != nil {
		t.Fatalf("SearchWithOptions SkipVectorWrite failed: %v", err)
	}

	// SkipVectorWrite must not create .vectors.json.
	cachePath := filepath.Join(root, vectorCacheFile)
	if _, err := os.Lstat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("expected no .vectors.json with SkipVectorWrite=true, stat err=%v", err)
	}

	// Normal search creates .vectors.json with both records (and 0600 on Unix).
	blockQuery.Store(false)
	if _, err := s.SearchWithOptions(SearchOptions{Query: "semantic vector"}); err != nil {
		t.Fatalf("Search populate cache: %v", err)
	}
	info, err := os.Lstat(cachePath)
	if err != nil {
		t.Fatalf("expected .vectors.json created: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected .vectors.json perms 0600, got %o", info.Mode().Perm())
	}

	// Forget r2 and run full-corpus search -> r2 pruned from .vectors.json.
	if removed, err := s.Forget("alpha", r2.ID); err != nil || !removed {
		t.Fatalf("Forget r2: removed=%v err=%v", removed, err)
	}
	if _, err := s.SearchWithOptions(SearchOptions{Query: "semantic vector"}); err != nil {
		t.Fatalf("Search prune cache: %v", err)
	}
	vc := loadVectorCache(root)
	if _, ok := vc.Entries[r1.Domain+"/"+r1.ID]; !ok {
		t.Fatalf("expected surviving key %s/%s in cache, got %+v", r1.Domain, r1.ID, vc.Entries)
	}
	if _, ok := vc.Entries[r2.Domain+"/"+r2.ID]; ok {
		t.Fatalf("expected deleted key %s/%s pruned from cache", r2.Domain, r2.ID)
	}

	// Oversized vector cache file is rejected cleanly by loadVectorCache.
	bigRoot := t.TempDir()
	bigPath := filepath.Join(bigRoot, vectorCacheFile)
	bigFile, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create big vector cache: %v", err)
	}
	if err := bigFile.Truncate(maxVectorCacheBytes + 1); err != nil {
		_ = bigFile.Close()
		t.Fatalf("truncate big vector cache: %v", err)
	}
	_ = bigFile.Close()
	if got := loadVectorCache(bigRoot); len(got.Entries) != 0 {
		t.Fatalf("expected empty cache for oversize .vectors.json, got %d entries", len(got.Entries))
	}

	// Symlink vector cache is rejected on load and never overwritten on save.
	symRoot := t.TempDir()
	outside := filepath.Join(t.TempDir(), "victim.json")
	if err := os.WriteFile(outside, []byte(`{"entries":{"ext/1":{"model":"m","hash":"h","scale":1,"vec":"AQ=="}}}`), 0o600); err != nil {
		t.Fatalf("write victim: %v", err)
	}
	symPath := filepath.Join(symRoot, vectorCacheFile)
	if err := os.Symlink(outside, symPath); err != nil {
		t.Skipf("symlinks unavailable in this environment: %v", err)
	}
	if got := loadVectorCache(symRoot); len(got.Entries) != 0 {
		t.Fatalf("expected symlinked .vectors.json rejected on load, got %d entries", len(got.Entries))
	}
	saveVectorCache(symRoot, map[string]quantizedVector{
		"a/b": {Model: "m", Hash: "h", Scale: 1, Vec: []byte{1}},
	}, nil)
	victimBytes, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("read victim: %v", err)
	}
	if strings.Contains(string(victimBytes), `"a/b"`) {
		t.Fatal("saveVectorCache followed symlink target and modified outside file")
	}
}
