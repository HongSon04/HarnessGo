package exp

import (
	"fmt"
	"math"
	"testing"
)

type evalQuery struct {
	name       string
	category   string
	query      string
	domain     string
	limit      int
	spreadHops int
	// relevant maps "domain/id" -> graded relevance (1, 2, or 3).
	relevant map[string]float64
	negative bool
}

func seedEvalCorpus(t *testing.T, s *Store) {
	t.Helper()
	records := []ExperienceRecord{
		// 1. English exact & multi-field
		{
			ID:         "pg-pool-exhaust",
			Domain:     "database",
			Project:    "billing-api",
			Task:       "fix checkout latency spike",
			Cue:        "PostgreSQL connection pool exhaustion under burst checkout traffic",
			Lesson:     "Set MaxOpenConns below server max_connections and cap idle lifetime to prevent starved checkout workers.",
			Evidence:   "p99 latency dropped from 4.2s to 180ms during load replay with 200 concurrent buyers.",
			Confidence: "high",
			Tags:       []string{"postgres", "pool", "latency", "checkout"},
			Edits:      "Updated internal/db/pool.go connection limits",
		},
		{
			ID:         "grpc-keepalive",
			Domain:     "backend",
			Project:    "gateway",
			Task:       "stabilize streaming rpc",
			Cue:        "gRPC HTTP2 stream disconnects abruptly behind AWS NLB idle timer",
			Lesson:     "Enable client keepalive pings every 120s and permit matching server EnforcementPolicy intervals.",
			Evidence:   "Zero RST_STREAM frames observed over a 48h canary window.",
			Confidence: "high",
			Tags:       []string{"grpc", "http2", "nlb", "keepalive"},
			Edits:      "Configured keepalive.ClientParameters in cmd/gateway/dial.go",
		},
		{
			ID:         "react-hydration",
			Domain:     "frontend",
			Project:    "web-console",
			Task:       "fix ssr warning",
			Cue:        "React hydration mismatch on locale formatted timestamp badge",
			Lesson:     "Render timestamps in UTC on SSR or defer browser timezone formatting inside useEffect.",
			Evidence:   "Eliminated console mismatch errors across Safari and Chrome builds.",
			Confidence: "medium",
			Tags:       []string{"react", "ssr", "hydration", "timezone"},
			Edits:      "Updated TimeBadge.tsx to mount client locale lazily",
		},
		{
			ID:         "ci-artifact-hash",
			Domain:     "ci",
			Project:    "harness2",
			Task:       "fix flaky cache restore",
			Cue:        "GitHub Actions build cache misses after minor lockfile reorder",
			Lesson:     "Key restore-keys on the OS, Go version, and canonical hashFiles output for go.sum.",
			Evidence:   "CI median duration fell from 9m to 2m10s.",
			Confidence: "medium",
			Tags:       []string{"github-actions", "ci", "cache-key"},
			Edits:      "Adjusted .github/workflows/test.yml cache step",
		},
		// 2. Vietnamese (diacritics & ASCII folded)
		{
			ID:         "vi-encoding-bom",
			Domain:     "i18n",
			Project:    "doc-tool",
			Task:       "sửa lỗi đọc csv",
			Cue:        "Lỗi mã hóa tiếng Việt bị vỡ ký tự khi mở file CSV trên Excel",
			Lesson:     "Kiểm tra bảng mã nguồn và loại bỏ hoặc ghi đúng thứ tự byte khi xuất báo cáo tiếng Việt.",
			Evidence:   "Kiểm thử lại trên Excel Windows và Google Sheets đều hiển thị đúng dấu.",
			Confidence: "high",
			Tags:       []string{"vietnamese", "csv", "i18n"},
			Edits:      "Chuẩn hóa bộ ghi tệp báo cáo trong exporter.go",
		},
		{
			ID:         "vi-sync-queue",
			Domain:     "backend",
			Project:    "sync-svc",
			Task:       "sửa lỗi đồng bộ",
			Cue:        "Lỗi đồng bộ dữ liệu hai chiều giữa thiết bị di động và máy chủ trung tâm",
			Lesson:     "Dùng vector clock và idempotency key để tránh ghi đè bản ghi mới khi gửi lại gói tin.",
			Evidence:   "Chạy thử nghiệm 1000 thiết bị mất mạng rồi kết nối lại không mất bản ghi.",
			Confidence: "high",
			Tags:       []string{"sync", "offline", "mobile"},
			Edits:      "Thêm cột revision và kiểm tra xung đột trong sync_handler.go",
		},
		{
			ID:         "vi-file-perm",
			Domain:     "ops",
			Project:    "deployer",
			Task:       "sửa quyền thư mục",
			Cue:        "Lỗi phân quyền tệp cấu hình khi dịch vụ chạy dưới người dùng hệ thống",
			Lesson:     "Đặt chủ sở hữu đúng tài khoản dịch vụ và giới hạn chế độ đọc chỉ cho nhóm vận hành.",
			Evidence:   "Dịch vụ khởi động thành công sau khi áp dụng lại chính sách tệp.",
			Confidence: "medium",
			Tags:       []string{"linux", "ops", "acl"},
			Edits:      "Cập nhật script cài đặt init.sh",
		},
		// 3. CJK
		{
			ID:         "cjk-mojibake",
			Domain:     "i18n",
			Project:    "jp-import",
			Task:       "shift-jis fix",
			Cue:        "日本語CSVの取り込み時に文字化けが発生する問題",
			Lesson:     "入力ストリームのエンコーディングをShift_JISから厳密に検出して統一変換する。",
			Evidence:   "顧客データ5万件で文字化けゼロを確認。",
			Confidence: "high",
			Tags:       []string{"japanese", "csv", "shift-jis"},
			Edits:      "Updated csv_reader.go decoding pipeline",
		},
		{
			ID:         "cjk-sync-lock",
			Domain:     "rust",
			Project:    "audio-core",
			Task:       "fix audio stall",
			Cue:        "マルチスレッド同期ロックの競合で処理が停止する不具合",
			Lesson:     "共有状態への保持時間を最小化し、外部I/O前にスコープを閉じて解放する。",
			Evidence:   "高負荷ベンチマークで停止件数が0件に減少。",
			Confidence: "high",
			Tags:       []string{"rust", "concurrency"},
			Edits:      "Refactored buffer guard scope in mixer.rs",
		},
		{
			ID:         "cjk-zh-mem",
			Domain:     "ops",
			Project:    "worker-node",
			Task:       "fix container kill",
			Cue:        "高并发导入任务导致内存持续增长并被系统终止",
			Lesson:     "改用流式分批解析并限制队列容量，避免一次性将全部文档载入堆内。",
			Evidence:   "峰值占用从6GB下降至420MB。",
			Confidence: "medium",
			Tags:       []string{"streaming", "batch", "worker"},
			Edits:      "Switched importer to bounded channel batches",
		},
		// 4. Code identifiers
		{
			ID:         "code-scan-session",
			Domain:     "backend",
			Project:    "scanner",
			Task:       "fix ScanSession leak",
			Cue:        "ScanSession leaves open file descriptors when context cancels mid-walk",
			Lesson:     "Defer closing every directory handle inside ScanSession before checking ctx.Err().",
			Evidence:   "fd count stayed flat after 10k canceled scans.",
			Confidence: "high",
			Tags:       []string{"fd", "context", "scanner"},
			Edits:      "Fixed defer ordering in internal/scan/session.go",
		},
		{
			ID:         "code-speaker-conf",
			Domain:     "ml",
			Project:    "diarize",
			Task:       "calibrate score",
			Cue:        "speaker_confidence drops below threshold on overlapping two-party speech",
			Lesson:     "Apply sliding median smoothing over speaker_confidence frames before assigning labels.",
			Evidence:   "DER improved by 3.1 percentage points on meeting validation corpus.",
			Confidence: "high",
			Tags:       []string{"diarization", "audio", "ml"},
			Edits:      "Added smoothing window in pipeline/speaker.py",
		},
		{
			ID:         "code-oncelock",
			Domain:     "rust",
			Project:    "engine",
			Task:       "replace lazy_static",
			Cue:        "OnceLock::get_or_init panics recursively when initializer logs via global state",
			Lesson:     "Separate logger bootstrap from OnceLock::get_or_init so initialization stays acyclic.",
			Evidence:   "Startup stress test passed 500/500 parallel spawns.",
			Confidence: "high",
			Tags:       []string{"rust", "stdlib", "init"},
			Edits:      "Reordered init sequence in crates/engine/src/state.rs",
		},
		{
			ID:         "code-http-url",
			Domain:     "backend",
			Project:    "crawler",
			Task:       "fix redirect builder",
			Cue:        "getHTTPURL strips non-default ports when reconstructing callback addresses",
			Lesson:     "Preserve u.Host instead of u.Hostname() inside getHTTPURL when serializing endpoints.",
			Evidence:   "Unit tests cover :8080, :8443, and IPv6 literal hosts.",
			Confidence: "high",
			Tags:       []string{"url", "redirect", "go"},
			Edits:      "Changed Host formatting in netutil/url.go",
		},
		// 5. Morphological inflection targets (base/different inflection than query)
		{
			ID:         "morph-migration",
			Domain:     "database",
			Project:    "ledger",
			Task:       "zero-downtime schema change",
			Cue:        "Schema migration blocks live writes on large orders table",
			Lesson:     "Split backfill into batched migration phases and add nullable columns before constraints.",
			Evidence:   "Zero blocked writes during 40M-row rollout.",
			Confidence: "high",
			Tags:       []string{"schema", "postgres", "ddl"},
			Edits:      "Split 0042_add_tenant.sql into expand and contract steps",
		},
		{
			ID:         "morph-locked",
			Domain:     "database",
			Project:    "sqlite-app",
			Task:       "fix busy error",
			Cue:        "SQLite database stays locked during background checkpoint writer burst",
			Lesson:     "Enable WAL mode and set busy_timeout so readers avoid hitting locked transactions.",
			Evidence:   "SQLITE_BUSY errors dropped from 14/min to 0.",
			Confidence: "high",
			Tags:       []string{"sqlite", "wal"},
			Edits:      "Added PRAGMA journal_mode=WAL on open",
		},
		{
			ID:         "morph-cached",
			Domain:     "frontend",
			Project:    "portal",
			Task:       "fix stale asset",
			Cue:        "Immutable bundle stays cached in CDN after hotfix rollout",
			Lesson:     "Include content fingerprint hashes in asset filenames instead of mutating cached paths.",
			Evidence:   "Hotfix propagated globally in under 60s.",
			Confidence: "medium",
			Tags:       []string{"cdn", "asset", "deploy"},
			Edits:      "Enabled hash suffix in vite.config.ts",
		},
		{
			ID:         "morph-retrying",
			Domain:     "backend",
			Project:    "webhook",
			Task:       "fix duplicate dispatch",
			Cue:        "Worker keeps retrying webhook delivery on permanent HTTP 400 payload rejection",
			Lesson:     "Restrict retrying loops to transient 5xx and network errors; dead-letter 4xx immediately.",
			Evidence:   "Eliminated wasted egress and duplicate alert noise.",
			Confidence: "high",
			Tags:       []string{"webhook", "http", "queue"},
			Edits:      "Updated status classification in dispatcher.go",
		},
		// 6. Technical synonym targets (intentionally omit the query's synonym word!)
		{
			ID:         "syn-rss-memory",
			Domain:     "ops",
			Project:    "indexer",
			Task:       "fix pod eviction",
			Cue:        "Worker RSS memory climbs steadily above container heap ceiling",
			Lesson:     "Stream record batches and tune GOMEMLIMIT so RSS memory stays bounded during indexing.",
			Evidence:   "Heap profile stabilized at 512MB across 24h soak test.",
			Confidence: "high",
			Tags:       []string{"rss", "memory", "heap"},
			Edits:      "Added streaming reader and GOMEMLIMIT env var",
		},
		{
			ID:         "syn-hang-stall",
			Domain:     "rust",
			Project:    "broker",
			Task:       "fix consumer freeze",
			Cue:        "Broker event loop hangs and stalls permanently under shutdown signal",
			Lesson:     "Acquire locks in strict global order and bound channel sends so handlers never freeze or stall.",
			Evidence:   "Verified clean shutdown across 200 chaos restarts.",
			Confidence: "high",
			Tags:       []string{"hang", "stall", "freeze"},
			Edits:      "Reordered lock acquisition in broker/loop.rs",
		},
		{
			ID:         "syn-newline-eol",
			Domain:     "windows",
			Project:    "cli-kit",
			Task:       "fix shell script parser",
			Cue:        "Shell bootstrap fails with unexpected token due to Windows newline EOL bytes",
			Lesson:     "Enforce LF line endings via .gitattributes and strip trailing CR before parsing scripts.",
			Evidence:   "Scripts passed identically on Ubuntu and PowerShell hosts.",
			Confidence: "medium",
			Tags:       []string{"newline", "eol", "lf"},
			Edits:      "Added eol=lf rule for *.sh in .gitattributes",
		},
		{
			ID:         "syn-perm-denied",
			Domain:     "ops",
			Project:    "agent",
			Task:       "fix socket access",
			Cue:        "Daemon startup fails with permission denied reading Unix domain socket",
			Lesson:     "Verify group ownership and EACCES error paths when provisioning runtime socket directories.",
			Evidence:   "Non-root systemd unit connected cleanly after restart.",
			Confidence: "high",
			Tags:       []string{"permission", "denied", "eacces"},
			Edits:      "Fixed runtime dir mode in packaging/agent.service",
		},
		{
			ID:         "syn-429-ratelimit",
			Domain:     "backend",
			Project:    "ingester",
			Task:       "handle provider throttle",
			Cue:        "Upstream REST provider returns HTTP 429 rate limit spikes during nightly sync",
			Lesson:     "Honor Retry-After headers and apply jittered exponential intervals on 429 rate limit responses.",
			Evidence:   "Nightly sync completed with zero dropped pages.",
			Confidence: "high",
			Tags:       []string{"429", "ratelimit", "throttle"},
			Edits:      "Added jittered scheduler in client/throttle.go",
		},
		{
			ID:         "syn-ssl-cert",
			Domain:     "security",
			Project:    "edge",
			Task:       "fix handshake failure",
			Cue:        "Internal proxy rejects client SSL certificate chain signed by intermediate CA",
			Lesson:     "Serve fullchain bundle including intermediate SSL certificate authorities on ingress listeners.",
			Evidence:   "OpenSSL verify returned code 0 across all client runtimes.",
			Confidence: "high",
			Tags:       []string{"ssl", "certificate", "ca"},
			Edits:      "Updated ingress secret to fullchain.pem",
		},
		// 7. 1-hop & 2-hop causal chain (symptom -> root cause -> guardrail)
		{
			ID:         "chain-symptom",
			Domain:     "backend",
			Project:    "audio-api",
			Task:       "triage export jitter",
			Cue:        "Export endpoint exhibits sudden p95 latency spikes after nightly rotation",
			Lesson:     "Trace downstream writer queue pressure before raising HTTP handler timeouts.",
			Evidence:   "Flamegraphs showed requests waiting behind archival flusher.",
			Confidence: "high",
			Tags:       []string{"latency", "export", "jitter"},
			Links:      []string{"backend/chain-root"},
		},
		{
			ID:         "chain-root",
			Domain:     "backend",
			Project:    "audio-api",
			Task:       "root cause analysis",
			Cue:        "Synchronous fsync inside hot archival flusher starves worker goroutines",
			Lesson:     "Batch segment metadata updates and decouple disk durabilities onto an isolated writer lane.",
			Evidence:   "Queue wait fell from 1.9s to 12ms once detached.",
			Confidence: "high",
			Tags:       []string{"fsync", "flusher", "queue"},
			Links:      []string{"ops/chain-guardrail"},
		},
		{
			ID:         "chain-guardrail",
			Domain:     "ops",
			Project:    "audio-api",
			Task:       "add regression guard",
			Cue:        "Alert rule catches unbounded writer lane depth before customer SLO burn",
			Lesson:     "Emit lane depth histograms and page on sustained saturation over 80 percent capacity.",
			Evidence:   "Simulated stall triggered paging within 45 seconds.",
			Confidence: "medium",
			Tags:       []string{"alert", "slo", "histogram"},
		},
		// 8. Distractor / domain noise records
		{
			ID:         "win-ntfs-case",
			Domain:     "windows",
			Project:    "repo-sync",
			Task:       "fix checkout collision",
			Cue:        "Git checkout collides on NTFS volume with two paths differing only in letter case",
			Lesson:     "Rename colliding filenames canonically and enable pre-commit case collision checks.",
			Evidence:   "Clean clone succeeded on Windows 11 developer workstation.",
			Confidence: "medium",
			Tags:       []string{"ntfs", "git", "case"},
		},
		{
			ID:         "mac-apfs-xattr",
			Domain:     "macos",
			Project:    "packager",
			Task:       "fix codesign failure",
			Cue:        "macOS codesign fails because Finder attaches quarantine xattr metadata to bundle",
			Lesson:     "Strip extended attributes from build output directories before signing DMG artifacts.",
			Evidence:   "Notarization passed cleanly on CI runner.",
			Confidence: "medium",
			Tags:       []string{"codesign", "xattr", "dmg"},
		},
		{
			ID:         "sec-jwt-alg",
			Domain:     "security",
			Project:    "auth-gw",
			Task:       "harden verifier",
			Cue:        "JWT middleware must pin expected asymmetric signing algorithm during verification",
			Lesson:     "Reject tokens whose alg header disagrees with configured key type and require exp claims.",
			Evidence:   "Negative unit suite blocked forged algorithm-switch tokens.",
			Confidence: "high",
			Tags:       []string{"jwt", "auth", "verifier"},
		},
	}

	for i, rec := range records {
		if _, err := s.AddWithOptions(rec, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
			t.Fatalf("seed eval record %d (%s/%s): %v", i, rec.Domain, rec.ID, err)
		}
	}
}

func evalQueries() []evalQuery {
	return []evalQuery{
		// 1. English exact & multi-field
		{name: "en-pg-pool", category: "en-exact", query: "PostgreSQL connection pool exhaustion", limit: 5,
			relevant: map[string]float64{"database/pg-pool-exhaust": 3}},
		{name: "en-grpc-nlb", category: "en-exact", query: "gRPC keepalive AWS NLB", limit: 5,
			relevant: map[string]float64{"backend/grpc-keepalive": 3}},
		{name: "en-react-ssr", category: "en-exact", query: "hydration mismatch timestamp", limit: 5,
			relevant: map[string]float64{"frontend/react-hydration": 3}},
		{name: "en-ci-cache", category: "en-exact", query: "Actions cache restore lockfile", limit: 5,
			relevant: map[string]float64{"ci/ci-artifact-hash": 3}},
		// 2. Vietnamese diacritics & ASCII folded
		{name: "vi-diacritic-enc", category: "vi", query: "lỗi mã hóa", limit: 5,
			relevant: map[string]float64{"i18n/vi-encoding-bom": 3}},
		{name: "vi-folded-enc", category: "vi", query: "loi ma hoa", limit: 5,
			relevant: map[string]float64{"i18n/vi-encoding-bom": 3}},
		{name: "vi-diacritic-sync", category: "vi", query: "đồng bộ", limit: 5,
			relevant: map[string]float64{"backend/vi-sync-queue": 3}},
		{name: "vi-folded-sync", category: "vi", query: "dong bo", limit: 5,
			relevant: map[string]float64{"backend/vi-sync-queue": 3}},
		// 3. CJK
		{name: "cjk-mojibake", category: "cjk", query: "文字化け", limit: 5,
			relevant: map[string]float64{"i18n/cjk-mojibake": 3}},
		{name: "cjk-sync-lock", category: "cjk", query: "同期ロック", limit: 5,
			relevant: map[string]float64{"rust/cjk-sync-lock": 3}},
		// 4. Code identifiers
		{name: "code-scan-session", category: "code-id", query: "ScanSession", limit: 5,
			relevant: map[string]float64{"backend/code-scan-session": 3}},
		{name: "code-speaker-conf", category: "code-id", query: "speaker_confidence", limit: 5,
			relevant: map[string]float64{"ml/code-speaker-conf": 3}},
		{name: "code-oncelock", category: "code-id", query: "OnceLock::get_or_init", limit: 5,
			relevant: map[string]float64{"rust/code-oncelock": 3}},
		{name: "code-http-url", category: "code-id", query: "getHTTPURL", limit: 5,
			relevant: map[string]float64{"backend/code-http-url": 3}},
		// 5. Typos (1-2 char edits)
		{name: "typo-scan-session", category: "typo", query: "ScnaSession", limit: 5,
			relevant: map[string]float64{"backend/code-scan-session": 3}},
		{name: "typo-speaker-conf", category: "typo", query: "speker_confidnce", limit: 5,
			relevant: map[string]float64{"ml/code-speaker-conf": 3}},
		{name: "typo-hydration", category: "typo", query: "hydraton mismtach", limit: 5,
			relevant: map[string]float64{"frontend/react-hydration": 3}},
		// 6. Morphological inflections
		{name: "morph-migrating", category: "morph", query: "migrating orders table", limit: 5,
			relevant: map[string]float64{"database/morph-migration": 3}},
		{name: "morph-locking", category: "morph", query: "sqlite locking checkpoint", limit: 5,
			relevant: map[string]float64{"database/morph-locked": 3}},
		{name: "morph-caching", category: "morph", query: "cdn caching hotfix", limit: 5,
			relevant: map[string]float64{"frontend/morph-cached": 3}},
		{name: "morph-retries", category: "morph", query: "webhook retries permanent", limit: 5,
			relevant: map[string]float64{"backend/morph-retrying": 3}},
		// 7. Technical synonyms
		{name: "syn-oom", category: "synonym", query: "oom", limit: 5,
			relevant: map[string]float64{"ops/syn-rss-memory": 3}},
		{name: "syn-deadlock", category: "synonym", query: "deadlock", limit: 5,
			relevant: map[string]float64{"rust/syn-hang-stall": 3}},
		{name: "syn-crlf", category: "synonym", query: "crlf", limit: 5,
			relevant: map[string]float64{"windows/syn-newline-eol": 3}},
		{name: "syn-chmod", category: "synonym", query: "chmod", limit: 5,
			relevant: map[string]float64{"ops/syn-perm-denied": 3}},
		{name: "syn-backoff", category: "synonym", query: "backoff", limit: 5,
			relevant: map[string]float64{"backend/syn-429-ratelimit": 3}},
		{name: "syn-tls", category: "synonym", query: "tls", limit: 5,
			relevant: map[string]float64{"security/syn-ssl-cert": 3}},
		// 8. 1-hop & 2-hop causal chains
		{name: "chain-1hop", category: "graph", query: "export endpoint sudden jitter", limit: 5,
			relevant: map[string]float64{
				"backend/chain-symptom": 3,
				"backend/chain-root":    2,
			}},
		{name: "chain-2hop", category: "graph", query: "export endpoint sudden jitter", limit: 5, spreadHops: 2,
			relevant: map[string]float64{
				"backend/chain-symptom": 3,
				"backend/chain-root":    2,
				"ops/chain-guardrail":   1,
			}},
		// 9. Negative queries (must return 0 hits)
		{name: "neg-quantum", category: "negative", query: "qubit entanglement superconductivity", limit: 5, negative: true},
		{name: "neg-coffee", category: "negative", query: "espresso tamper portafilter", limit: 5, negative: true},
		{name: "neg-origami", category: "negative", query: "origami crane fold paper", limit: 5, negative: true},
		{name: "neg-vulkan", category: "negative", query: "vulkan spirv swapchain", limit: 5, negative: true},
	}
}

func computeNDCGAtK(results []SearchResult, relevant map[string]float64, k int) float64 {
	if len(relevant) == 0 {
		return 1.0
	}
	dcg := 0.0
	limit := k
	if len(results) < limit {
		limit = len(results)
	}
	for i := 0; i < limit; i++ {
		ref := results[i].Record.Domain + "/" + results[i].Record.ID
		rel := relevant[ref]
		if rel > 0 {
			dcg += (math.Pow(2, rel) - 1) / math.Log2(float64(i+2))
		}
	}
	rels := make([]float64, 0, len(relevant))
	for _, r := range relevant {
		rels = append(rels, r)
	}
	// Sort descending (small slice).
	for i := 0; i < len(rels); i++ {
		for j := i + 1; j < len(rels); j++ {
			if rels[j] > rels[i] {
				rels[i], rels[j] = rels[j], rels[i]
			}
		}
	}
	idcg := 0.0
	idLimit := k
	if len(rels) < idLimit {
		idLimit = len(rels)
	}
	for i := 0; i < idLimit; i++ {
		idcg += (math.Pow(2, rels[i]) - 1) / math.Log2(float64(i+2))
	}
	if idcg == 0 {
		return 0
	}
	return dcg / idcg
}

func TestRetrievalEval(t *testing.T) {
	s := NewStore(t.TempDir())
	seedEvalCorpus(t, s)

	queries := evalQueries()
	var sumNDCG, sumMRR, sumRecall float64
	var posCount, negCount, negFP int

	type catAgg struct {
		n      int
		ndcg   float64
		mrr    float64
		recall float64
	}
	byCat := make(map[string]*catAgg)

	for _, eq := range queries {
		res, err := s.SearchWithOptions(SearchOptions{
			Query:      eq.query,
			Domain:     eq.domain,
			Limit:      eq.limit,
			SpreadHops: eq.spreadHops,
		})
		if err != nil {
			t.Fatalf("query %s (%q): %v", eq.name, eq.query, err)
		}
		if eq.negative {
			negCount++
			if len(res) > 0 {
				negFP++
				t.Logf("FALSE_POSITIVE %s (%q): got %d hits, top=%s/%s score=%.4f",
					eq.name, eq.query, len(res), res[0].Record.Domain, res[0].Record.ID, res[0].Score)
			}
			continue
		}

		posCount++
		ndcg := computeNDCGAtK(res, eq.relevant, 5)
		rr := 0.0
		found := 0
		for i, r := range res {
			ref := r.Record.Domain + "/" + r.Record.ID
			if eq.relevant[ref] > 0 {
				found++
				if rr == 0 {
					rr = 1.0 / float64(i+1)
				}
			}
		}
		recall := float64(found) / float64(len(eq.relevant))
		sumNDCG += ndcg
		sumMRR += rr
		sumRecall += recall

		agg := byCat[eq.category]
		if agg == nil {
			agg = &catAgg{}
			byCat[eq.category] = agg
		}
		agg.n++
		agg.ndcg += ndcg
		agg.mrr += rr
		agg.recall += recall

		if recall < 1.0 || ndcg < 0.99 {
			t.Logf("MISS/PARTIAL [%s] %s (%q): NDCG@5=%.3f RR=%.3f Recall@5=%.3f got=%d",
				eq.category, eq.name, eq.query, ndcg, rr, recall, len(res))
		}
	}

	avgNDCG := sumNDCG / float64(posCount)
	avgMRR := sumMRR / float64(posCount)
	avgRecall := sumRecall / float64(posCount)
	fpr := 0.0
	if negCount > 0 {
		fpr = float64(negFP) / float64(negCount)
	}
	t.Logf("OVERALL (pos=%d, neg=%d): NDCG@5=%.4f MRR=%.4f Recall@5=%.4f FalsePositiveRate=%.4f",
		posCount, negCount, avgNDCG, avgMRR, avgRecall, fpr)
	for _, cat := range []string{"en-exact", "vi", "cjk", "code-id", "typo", "morph", "synonym", "graph"} {
		if agg := byCat[cat]; agg != nil {
			t.Logf("  cat=%-8s n=%d NDCG@5=%.4f MRR=%.4f Recall@5=%.4f",
				cat, agg.n, agg.ndcg/float64(agg.n), agg.mrr/float64(agg.n), agg.recall/float64(agg.n))
		}
	}
}

func seedBenchmarkStore(b *testing.B, total int, domainCount int) *Store {
	b.Helper()
	s := NewStore(b.TempDir())
	domains := make([]string, domainCount)
	for i := 0; i < domainCount; i++ {
		domains[i] = fmt.Sprintf("domain-%02d", i)
	}
	confs := []string{"high", "medium", "low"}
	if total > 1000 {
		// Batch via Import so 10k-record setup builds the exact same 10x1000
		// store without 10,000 quadratic disk rewrites on Windows NTFS.
		recs := make([]ExperienceRecord, total)
		for i := 0; i < total; i++ {
			d := domains[i%domainCount]
			recs[i] = ExperienceRecord{
				Domain:     d,
				Project:    "harness2",
				Cue:        fmt.Sprintf("Handle ScanSession speaker_confidence timeout case %s %04d", d, i),
				Lesson:     "Use OnceLock::get_or_init and backoff for postgres migration deadlock recovery lỗi mã hóa Đ/đ",
				Evidence:   fmt.Sprintf("Reduced error rate across production workload run %04d with clean metrics", i),
				Tags:       []string{d, "perf", "reliability"},
				Edits:      "Updated re-engine XMLParser getHTTPURL helper",
				Confidence: confs[i%3],
			}
		}
		rep, err := s.Import(recs, true)
		if err != nil || rep.Added != total {
			b.Fatalf("seed import: rep=%+v err=%v", rep, err)
		}
		return s
	}
	for i := 0; i < total; i++ {
		d := domains[i%domainCount]
		if _, err := s.AddWithOptions(ExperienceRecord{
			Domain:     d,
			Project:    "harness2",
			Cue:        fmt.Sprintf("Handle ScanSession speaker_confidence timeout case %s %04d", d, i),
			Lesson:     "Use OnceLock::get_or_init and backoff for postgres migration deadlock recovery lỗi mã hóa Đ/đ",
			Evidence:   fmt.Sprintf("Reduced error rate across production workload run %04d with clean metrics", i),
			Tags:       []string{d, "perf", "reliability"},
			Edits:      "Updated re-engine XMLParser getHTTPURL helper",
			Confidence: confs[i%3],
		}, AddRecordOptions{SkipSimilarCheck: true}); err != nil {
			b.Fatalf("seed %d: %v", i, err)
		}
	}
	return s
}

func BenchmarkStoreSearch1000Records(b *testing.B) {
	s := seedBenchmarkStore(b, 1000, 10)
	if _, err := s.Search("ScanSession postgres", "", 10); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	for b.Loop() {
		if _, err := s.Search("ScanSession postgres loi ma hoa", "", 10); err != nil {
			b.Fatalf("Search: %v", err)
		}
	}
}

func BenchmarkStoreSearch10000Records(b *testing.B) {
	s := seedBenchmarkStore(b, 10000, 10)
	if _, err := s.Search("ScanSession postgres", "", 10); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	for b.Loop() {
		if _, err := s.Search("ScanSession postgres loi ma hoa", "", 10); err != nil {
			b.Fatalf("Search: %v", err)
		}
	}
}

func BenchmarkStoreSearch10000Selective(b *testing.B) {
	s := seedBenchmarkStore(b, 10000, 10)
	if _, err := s.Search("0423", "", 10); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	for b.Loop() {
		if _, err := s.Search("0423", "", 10); err != nil {
			b.Fatalf("Search: %v", err)
		}
	}
}
