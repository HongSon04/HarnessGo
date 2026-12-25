package exp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	envEmbedURL          = "HARNESS2_EMBED_URL"
	envEmbedModel        = "HARNESS2_EMBED_MODEL"
	envEmbedAPIKey       = "HARNESS2_EMBED_API_KEY"
	envEmbedAllowPrivate = "HARNESS2_EMBED_ALLOW_PRIVATE"

	defaultEmbedModel   = "nomic-embed-text"
	vectorCacheFile     = ".vectors.json"
	maxEmbedRespBytes   = 4 << 20  // 4 MiB
	maxVectorCacheBytes = 16 << 20 // 16 MiB
	embedQueryTimeout   = 2 * time.Second
	embedBatchTimeout   = 5 * time.Second
	embedMinCosineSim   = 0.25
	embedBatchMaxItems  = 64
)

var (
	vectorCacheMu sync.Mutex

	blockedEmbedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),          // "This network" (RFC 1122 / Linux loopback alias)
		netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT (RFC 6598)
		netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking (RFC 2544)
		netip.MustParsePrefix("255.255.255.255/32"), // Limited broadcast
		netip.MustParsePrefix("fc00::/7"),           // IPv6 ULA
		netip.MustParsePrefix("64:ff9b::/96"),       // NAT64 (RFC 6052)
		netip.MustParsePrefix("2002::/16"),          // 6to4 (RFC 3056)
		netip.MustParsePrefix("2001::/32"),          // Teredo (RFC 4380)
	}
)

type embedConfig struct {
	endpoint     string
	model        string
	apiKey       string
	allowPrivate bool
}

func loadEmbedConfig() (embedConfig, bool) {
	rawURL := strings.TrimSpace(os.Getenv(envEmbedURL))
	if rawURL == "" {
		return embedConfig{}, false
	}
	model := strings.TrimSpace(os.Getenv(envEmbedModel))
	if model == "" {
		model = defaultEmbedModel
	}
	return embedConfig{
		endpoint:     rawURL,
		model:        model,
		apiKey:       strings.TrimSpace(os.Getenv(envEmbedAPIKey)),
		allowPrivate: strings.TrimSpace(os.Getenv(envEmbedAllowPrivate)) == "1",
	}, true
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

func isBlockedEmbedAddr(addr netip.Addr) bool {
	a := addr.Unmap()
	if !a.IsValid() {
		return true
	}
	if a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsPrivate() {
		return true
	}
	for _, prefix := range blockedEmbedPrefixes {
		if prefix.Contains(a) {
			return true
		}
	}
	return false
}

func urlOrigin(u *url.URL) (scheme, host, port string) {
	if u == nil {
		return "", "", ""
	}
	scheme = strings.ToLower(u.Scheme)
	host = strings.ToLower(u.Hostname())
	port = u.Port()
	if port == "" {
		switch scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return scheme, host, port
}

func sameOrigin(a, b *url.URL) bool {
	sa, ha, pa := urlOrigin(a)
	sb, hb, pb := urlOrigin(b)
	return sa != "" && sa == sb && ha == hb && pa == pb
}

// validateEmbedURL enforces SSRF protections on embedding endpoints and redirect
// targets. Loopback hosts are allowed on http/https; non-loopback hosts must
// use https and resolve only to public unicast IPs unless allowPrivate is true.
func validateEmbedURL(ctx context.Context, rawURL string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("invalid embedding URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("disallowed embedding URL scheme %q", scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("embedding URL missing host")
	}
	if allowPrivate {
		return u, nil
	}

	if isLoopbackHost(host) {
		return u, nil
	}
	if scheme != "https" {
		return nil, errors.New("non-loopback embedding endpoint must use https")
	}

	if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
		if isBlockedEmbedAddr(addr) || addr.Unmap().IsLoopback() {
			return nil, fmt.Errorf("disallowed embedding endpoint IP %q", host)
		}
		return u, nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, errors.New("failed to resolve embedding endpoint host")
	}
	if len(ips) == 0 {
		return nil, errors.New("embedding endpoint host resolved to no addresses")
	}
	for _, ipAddr := range ips {
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok {
			return nil, errors.New("invalid resolved address for embedding endpoint")
		}
		if isBlockedEmbedAddr(addr) || addr.Unmap().IsLoopback() {
			return nil, errors.New("embedding endpoint resolved to disallowed private or link-local address")
		}
	}
	return u, nil
}

func newEmbedHTTPClient(allowPrivate bool) *http.Client {
	baseDialer := &net.Dialer{Timeout: embedQueryTimeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if allowPrivate {
				return baseDialer.DialContext(ctx, network, address)
			}
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if isLoopbackHost(host) {
				return baseDialer.DialContext(ctx, network, address)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("failed to resolve embedding host")
			}
			for _, ipAddr := range ips {
				addr, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok || isBlockedEmbedAddr(addr) || addr.Unmap().IsLoopback() {
					return nil, errors.New("blocked embedding dial target")
				}
			}
			// Dial the validated IP directly to mitigate DNS rebinding.
			safeAddr := net.JoinHostPort(ips[0].IP.String(), port)
			return baseDialer.DialContext(ctx, network, safeAddr)
		},
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if !allowPrivate {
				for _, prev := range via {
					if !isLoopbackHost(prev.URL.Hostname()) && isLoopbackHost(req.URL.Hostname()) {
						return errors.New("disallowed redirect from non-loopback host to loopback host")
					}
				}
			}
			if _, err := validateEmbedURL(req.Context(), req.URL.String(), allowPrivate); err != nil {
				return err
			}
			for _, prev := range via {
				if !sameOrigin(prev.URL, req.URL) {
					req.Header.Del("Authorization")
					break
				}
			}
			return nil
		},
	}
}

type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embedResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
		Index     int       `json:"index"`
	} `json:"data"`
	Embeddings [][]float32 `json:"embeddings"`
	Embedding  []float32   `json:"embedding"`
}

func fetchEmbeddings(ctx context.Context, cfg embedConfig, inputs []string) ([][]float32, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if _, err := validateEmbedURL(ctx, cfg.endpoint, cfg.allowPrivate); err != nil {
		return nil, err
	}

	body, err := json.Marshal(embedRequest{
		Model: cfg.model,
		Input: inputs,
	})
	if err != nil {
		return nil, errors.New("encode embedding request failed")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("create embedding request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.apiKey)
	}

	client := newEmbedHTTPClient(cfg.allowPrivate)
	resp, err := client.Do(req)
	if err != nil {
		// Never include cfg.apiKey or raw upstream response details.
		return nil, errors.New("embedding request failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("embedding endpoint returned HTTP %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxEmbedRespBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, errors.New("read embedding response failed")
	}
	if len(raw) > maxEmbedRespBytes {
		return nil, errors.New("embedding response exceeded size limit")
	}

	var parsed embedResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errors.New("decode embedding response failed")
	}

	if len(parsed.Data) > 0 {
		out := make([][]float32, len(inputs))
		for i, item := range parsed.Data {
			idx := item.Index
			if idx < 0 || idx >= len(inputs) || (i > 0 && idx == 0 && len(parsed.Data[0].Embedding) > 0 && len(out[0]) > 0) {
				idx = i
			}
			if idx < len(out) && len(item.Embedding) > 0 {
				out[idx] = item.Embedding
			}
		}
		return out, nil
	}
	if len(parsed.Embeddings) > 0 {
		out := make([][]float32, len(inputs))
		for i := 0; i < len(inputs) && i < len(parsed.Embeddings); i++ {
			out[i] = parsed.Embeddings[i]
		}
		return out, nil
	}
	if len(parsed.Embedding) > 0 && len(inputs) == 1 {
		return [][]float32{parsed.Embedding}, nil
	}
	return nil, errors.New("embedding response contained no vectors")
}

// quantizedVector stores a unit-ish float vector using symmetric int8
// quantization for compact on-disk caching.
type quantizedVector struct {
	Model string  `json:"model"`
	Hash  string  `json:"hash"`
	Scale float32 `json:"scale"`
	Vec   []byte  `json:"vec"` // raw two's-complement int8 bytes, base64-encoded by encoding/json
}

func quantizeVector(v []float32) (scale float32, q []byte) {
	if len(v) == 0 {
		return 0, nil
	}
	var maxAbs float64
	for _, x := range v {
		a := math.Abs(float64(x))
		if a > maxAbs {
			maxAbs = a
		}
	}
	q = make([]byte, len(v))
	if maxAbs == 0 {
		return 0, q
	}
	s := maxAbs / 127.0
	for i, x := range v {
		qv := int(math.Round(float64(x) / s))
		if qv > 127 {
			qv = 127
		} else if qv < -127 {
			qv = -127
		}
		q[i] = byte(int8(qv))
	}
	return float32(s), q
}

func dequantizeVector(scale float32, q []byte) []float32 {
	out := make([]float32, len(q))
	for i, b := range q {
		out[i] = float32(int8(b)) * scale
	}
	return out
}

func cosineSimQuantized(query []float32, q []byte) float64 {
	n := len(query)
	if n == 0 || len(q) != n {
		return 0
	}
	var dot, normQ, normD float64
	for i := 0; i < n; i++ {
		qv := float64(query[i])
		dv := float64(int8(q[i]))
		dot += qv * dv
		normQ += qv * qv
		normD += dv * dv
	}
	if normQ == 0 || normD == 0 {
		return 0
	}
	return dot / (math.Sqrt(normQ) * math.Sqrt(normD))
}

func docEmbedText(rec ExperienceRecord) string {
	var b strings.Builder
	b.WriteString(rec.Cue)
	if len(rec.Tags) > 0 {
		b.WriteByte('\n')
		b.WriteString(strings.Join(rec.Tags, ", "))
	}
	if rec.Lesson != "" {
		b.WriteByte('\n')
		b.WriteString(rec.Lesson)
	}
	return b.String()
}

func docEmbedHash(rec ExperienceRecord) string {
	sum := sha256.Sum256([]byte(docEmbedText(rec)))
	return hex.EncodeToString(sum[:16])
}

type vectorCache struct {
	Entries map[string]quantizedVector `json:"entries"`
}

func loadVectorCache(root string) *vectorCache {
	path := filepath.Join(root, vectorCacheFile)
	data, err := readFileLimitedRegular(path, maxVectorCacheBytes)
	if err != nil {
		return &vectorCache{Entries: make(map[string]quantizedVector)}
	}
	var vc vectorCache
	if err := json.Unmarshal(data, &vc); err != nil || vc.Entries == nil {
		return &vectorCache{Entries: make(map[string]quantizedVector)}
	}
	return &vc
}

func saveVectorCache(root string, updates map[string]quantizedVector, validKeys map[string]struct{}) {
	if root == "" {
		return
	}
	vectorCacheMu.Lock()
	defer vectorCacheMu.Unlock()

	path := filepath.Join(root, vectorCacheFile)
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return
	}

	vc := loadVectorCache(root)
	dirty := false
	if validKeys != nil {
		for k := range vc.Entries {
			if _, ok := validKeys[k]; !ok {
				delete(vc.Entries, k)
				dirty = true
			}
		}
	}
	for k, v := range updates {
		if validKeys != nil {
			if _, ok := validKeys[k]; !ok {
				continue
			}
		}
		vc.Entries[k] = v
		dirty = true
	}
	if !dirty {
		return
	}
	data, err := json.Marshal(vc)
	if err != nil {
		return
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return
	}
	_ = writeFileAtomicMode(path, data, 0o600)
}

// computeVectorSimilarities returns cosine similarities keyed by doc index for
// documents meeting embedMinCosineSim. On unset env var, network failure,
// timeout, or SSRF block it returns nil silently so search falls back cleanly
// to 2-Way RRF.
func computeVectorSimilarities(root, query string, docs []*indexedRecord, allowed func(int, *indexedRecord) bool, pruneStale bool, skipWrite bool) map[int]float64 {
	cfg, ok := loadEmbedConfig()
	if !ok || strings.TrimSpace(query) == "" || len(docs) == 0 {
		return nil
	}

	qCtx, qCancel := context.WithTimeout(context.Background(), embedQueryTimeout)
	defer qCancel()
	qVecs, err := fetchEmbeddings(qCtx, cfg, []string{query})
	if err != nil || len(qVecs) != 1 || len(qVecs[0]) == 0 {
		return nil
	}
	qVec := qVecs[0]

	vc := loadVectorCache(root)
	var validKeys map[string]struct{}
	if pruneStale {
		validKeys = make(map[string]struct{}, len(docs))
		for _, d := range docs {
			validKeys[d.rec.Domain+"/"+d.rec.ID] = struct{}{}
		}
	}
	needsPrune := false
	if validKeys != nil {
		for k := range vc.Entries {
			if _, exists := validKeys[k]; !exists {
				needsPrune = true
				break
			}
		}
	}

	type missingDoc struct {
		docIdx int
		key    string
		hash   string
		text   string
	}
	var missing []missingDoc
	for i, d := range docs {
		if allowed != nil && !allowed(i, d) {
			continue
		}
		key := d.rec.Domain + "/" + d.rec.ID
		hash := docEmbedHash(d.rec)
		entry, exists := vc.Entries[key]
		if !exists || entry.Model != cfg.model || entry.Hash != hash || len(entry.Vec) != len(qVec) {
			missing = append(missing, missingDoc{
				docIdx: i,
				key:    key,
				hash:   hash,
				text:   docEmbedText(d.rec),
			})
		}
	}

	var updates map[string]quantizedVector
	if len(missing) > 0 {
		bCtx, bCancel := context.WithTimeout(context.Background(), embedBatchTimeout)
		defer bCancel()
		for start := 0; start < len(missing); start += embedBatchMaxItems {
			end := start + embedBatchMaxItems
			if end > len(missing) {
				end = len(missing)
			}
			batch := missing[start:end]
			inputs := make([]string, len(batch))
			for i, m := range batch {
				inputs[i] = m.text
			}
			vecs, err := fetchEmbeddings(bCtx, cfg, inputs)
			if err != nil || len(vecs) != len(batch) {
				break
			}
			for i, vec := range vecs {
				if len(vec) != len(qVec) {
					continue
				}
				scale, q := quantizeVector(vec)
				qv := quantizedVector{
					Model: cfg.model,
					Hash:  batch[i].hash,
					Scale: scale,
					Vec:   q,
				}
				vc.Entries[batch[i].key] = qv
				if updates == nil {
					updates = make(map[string]quantizedVector, len(missing))
				}
				updates[batch[i].key] = qv
			}
		}
	}
	if !skipWrite && (len(updates) > 0 || needsPrune) {
		saveVectorCache(root, updates, validKeys)
	}

	sims := make(map[int]float64)
	for i, d := range docs {
		if allowed != nil && !allowed(i, d) {
			continue
		}
		key := d.rec.Domain + "/" + d.rec.ID
		entry, exists := vc.Entries[key]
		if !exists || entry.Model != cfg.model || len(entry.Vec) != len(qVec) {
			continue
		}
		sim := cosineSimQuantized(qVec, entry.Vec)
		if sim >= embedMinCosineSim {
			sims[i] = sim
		}
	}
	if len(sims) == 0 {
		return nil
	}
	return sims
}
