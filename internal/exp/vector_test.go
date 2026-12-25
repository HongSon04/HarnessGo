package exp

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
