package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

//go:embed ui/*
var uiAssets embed.FS

const (
	uiCSPHeader       = "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'"
	maxAPIRequestBody = 1 << 20 // 1 MiB
	defaultGraphNodes = 200
	maxGraphNodesCap  = 500
	defaultAPILimit   = 20
)

var uiAssetTable = map[string]struct {
	file string
	mime string
}{
	"/ui/":           {file: "ui/index.html", mime: "text/html; charset=utf-8"},
	"/ui/index.html": {file: "ui/index.html", mime: "text/html; charset=utf-8"},
	"/ui/app.css":    {file: "ui/app.css", mime: "text/css; charset=utf-8"},
	"/ui/app.js":     {file: "ui/app.js", mime: "application/javascript; charset=utf-8"},
}

func setUISecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", uiCSPHeader)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func writeAPIJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAPIError(w http.ResponseWriter, status int, msg string) {
	writeAPIJSON(w, status, map[string]any{"error": msg})
}

func (h *mcpHTTPHandler) checkHostAndOrigin(w http.ResponseWriter, r *http.Request, checkOrigin bool) bool {
	if !h.allowRemote && !isAllowedLoopbackHostHeader(r.Host, h.boundPort) {
		writeAPIError(w, http.StatusForbidden, "forbidden host")
		return false
	}
	if checkOrigin {
		originVals := r.Header.Values("Origin")
		if len(originVals) > 1 {
			writeAPIError(w, http.StatusForbidden, "forbidden origin")
			return false
		}
		if len(originVals) == 1 && originVals[0] != "" && !isAllowedOrigin(originVals[0]) {
			writeAPIError(w, http.StatusForbidden, "forbidden origin")
			return false
		}
	}
	return true
}

func (h *mcpHTTPHandler) guardAPI(method string, fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.checkHostAndOrigin(w, r, true) {
			return
		}
		if h.hasAuth {
			got, ok := extractBearerToken(r.Header.Get("Authorization"))
			gotHash := sha256.Sum256([]byte(got))
			if !ok || subtle.ConstantTimeCompare(gotHash[:], h.authTokenHash[:]) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeAPIError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		fn(w, r)
	}
}

func (h *mcpHTTPHandler) readAPIJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if h.srv.readOnly {
		writeAPIError(w, http.StatusForbidden, "server is in --read-only mode")
		return false
	}
	ctVals := r.Header.Values("Content-Type")
	if len(ctVals) != 1 {
		writeAPIError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ctVals[0])
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeAPIError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAPIRequestBody)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeAPIError(w, http.StatusBadRequest, "failed to read request body")
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		writeAPIError(w, http.StatusBadRequest, "expected JSON object body")
		return false
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func (h *mcpHTTPHandler) registerUIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/", h.handleRootRedirect)
	mux.HandleFunc("/ui", h.handleUIRedirect)
	mux.HandleFunc("/ui/", h.handleUIAsset)

	mux.HandleFunc("/api/overview", h.guardAPI(http.MethodGet, h.handleAPIOverview))
	mux.HandleFunc("/api/search", h.guardAPI(http.MethodGet, h.handleAPISearch))
	mux.HandleFunc("/api/record", h.guardAPI(http.MethodGet, h.handleAPIRecord))
	mux.HandleFunc("/api/record/save", h.guardAPI(http.MethodPost, h.handleAPIRecordSave))
	mux.HandleFunc("/api/record/delete", h.guardAPI(http.MethodPost, h.handleAPIRecordDelete))
	mux.HandleFunc("/api/graph", h.guardAPI(http.MethodGet, h.handleAPIGraph))
	mux.HandleFunc("/api/consolidate", h.guardAPI(http.MethodGet, h.handleAPIConsolidateDryRun))
	mux.HandleFunc("/api/consolidate/apply", h.guardAPI(http.MethodPost, h.handleAPIConsolidateApply))
	mux.HandleFunc("/api/upgrade", h.guardAPI(http.MethodGet, h.handleAPIUpgradeDryRun))
	mux.HandleFunc("/api/upgrade/apply", h.guardAPI(http.MethodPost, h.handleAPIUpgradeApply))
	mux.HandleFunc("/api/autolink", h.guardAPI(http.MethodGet, h.handleAPIAutoLinkDryRun))
	mux.HandleFunc("/api/autolink/apply", h.guardAPI(http.MethodPost, h.handleAPIAutoLinkApply))
	mux.HandleFunc("/api/drift", h.guardAPI(http.MethodGet, h.handleAPIDrift))
	mux.HandleFunc("/api/feedback", h.guardAPI(http.MethodPost, h.handleAPIFeedback))
	mux.HandleFunc("/api/audit", h.guardAPI(http.MethodGet, h.handleAPIAudit))
	mux.HandleFunc("/api/plugins", h.guardAPI(http.MethodGet, h.handleAPIPlugins))
}

func (h *mcpHTTPHandler) handleRootRedirect(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if !h.allowRemote && !isAllowedLoopbackHostHeader(r.Host, h.boundPort) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setUISecurityHeaders(w)
	http.Redirect(w, r, "/ui/", http.StatusFound)
}

func (h *mcpHTTPHandler) handleUIRedirect(w http.ResponseWriter, r *http.Request) {
	if !h.allowRemote && !isAllowedLoopbackHostHeader(r.Host, h.boundPort) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setUISecurityHeaders(w)
	http.Redirect(w, r, "/ui/", http.StatusFound)
}

func (h *mcpHTTPHandler) handleUIAsset(w http.ResponseWriter, r *http.Request) {
	if !h.allowRemote && !isAllowedLoopbackHostHeader(r.Host, h.boundPort) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	entry, ok := uiAssetTable[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := uiAssets.ReadFile(entry.file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	setUISecurityHeaders(w)
	w.Header().Set("Content-Type", entry.mime)
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func parseQueryInt(raw string, def, minVal, maxVal int) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal || n > maxVal {
		return 0, false
	}
	return n, true
}

func parseQueryBool(raw string) (bool, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, true
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false
	}
	return b, true
}

func (h *mcpHTTPHandler) handleAPIOverview(w http.ResponseWriter, _ *http.Request) {
	store := expStore()
	stats, err := store.Stats()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "reading experience stats: "+err.Error())
		return
	}
	if stats.ByConfidence == nil {
		stats.ByConfidence = map[string]int{}
	}
	if stats.Domains == nil {
		stats.Domains = []exp.DomainSummary{}
	}

	pluginCount := 0
	pluginHealthy := 0
	if h.srv.reg != nil {
		health := h.srv.reg.Health()
		pluginCount = len(health)
		for _, ph := range health {
			if !ph.External {
				pluginHealthy++
				continue
			}
			if ph.FailCount == 0 && ph.LastError == "" && (!ph.Running || ph.Alive) {
				pluginHealthy++
			}
		}
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"version":         version,
		"read_only":       h.srv.readOnly,
		"auth_required":   h.hasAuth,
		"store_root":      store.Root,
		"stats":           stats,
		"plugin_count":    pluginCount,
		"plugin_healthy":  pluginHealthy,
		"active_sessions": h.activeSessionCount(),
		"watcher_active":  h.watcherActive.Load(),
	})
}

func (h *mcpHTTPHandler) handleAPISearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	queryStr := q.Get("q")
	domain := strings.TrimSpace(q.Get("domain"))
	project := strings.TrimSpace(q.Get("project"))
	tag := strings.TrimSpace(q.Get("tag"))
	minConf := strings.TrimSpace(q.Get("min_confidence"))

	limit, ok := parseQueryInt(q.Get("limit"), defaultAPILimit, 1, expMaxSearchLimit)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "limit must be an integer between 1 and 50")
		return
	}
	spreadHops, ok := parseQueryInt(q.Get("spread_hops"), 0, -1, 2)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "spread_hops must be an integer between -1 and 2")
		return
	}
	budgetChars, ok := parseQueryInt(q.Get("budget_chars"), 0, 0, 200000)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "budget_chars must be an integer between 0 and 200000")
		return
	}
	includeSuperseded, ok := parseQueryBool(q.Get("include_superseded"))
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "include_superseded must be a boolean")
		return
	}

	store := expStore()
	results, err := store.SearchWithOptions(exp.SearchOptions{
		Query:               queryStr,
		Domain:              domain,
		Project:             project,
		Tag:                 tag,
		MinConfidence:       minConf,
		Limit:               limit,
		Compact:             false,
		IncludeScoreDetails: true,
		IncludeSuperseded:   includeSuperseded,
		SpreadHops:          spreadHops,
		BudgetChars:         budgetChars,
		SkipVectorWrite:     h.srv.readOnly,
	})
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if results == nil {
		results = []exp.SearchResult{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"results":    results,
		"total":      len(results),
		"query":      queryStr,
		"compact":    false,
		"store_root": store.Root,
	})
}

func (h *mcpHTTPHandler) handleAPIRecord(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	domain := strings.TrimSpace(q.Get("domain"))
	id := strings.TrimSpace(q.Get("id"))
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "id is required")
		return
	}
	if domain != "" {
		if _, err := validateResourceDomain(domain); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid domain: "+err.Error())
			return
		}
	}
	rec, found, err := expStore().Get(domain, id)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !found {
		writeAPIError(w, http.StatusNotFound, "record not found")
		return
	}
	writeAPIJSON(w, http.StatusOK, rec)
}

func (h *mcpHTTPHandler) handleAPIRecordSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID         string   `json:"id"`
		Domain     string   `json:"domain"`
		Project    string   `json:"project"`
		Task       string   `json:"task"`
		Cue        string   `json:"cue"`
		Lesson     string   `json:"lesson"`
		Evidence   string   `json:"evidence"`
		Edits      string   `json:"edits"`
		Confidence string   `json:"confidence"`
		Tags       []string `json:"tags"`
		Links      []string `json:"links"`
		Files      []string `json:"files"`
		Symbols    []string `json:"symbols"`
		Supersedes []string `json:"supersedes"`
		AutoLink   bool     `json:"auto_link"`
	}
	if !h.readAPIJSONBody(w, r, &body) {
		return
	}
	rec := exp.ExperienceRecord{
		ID:         body.ID,
		Domain:     body.Domain,
		Project:    body.Project,
		Task:       body.Task,
		Cue:        body.Cue,
		Lesson:     body.Lesson,
		Evidence:   body.Evidence,
		Edits:      body.Edits,
		Confidence: body.Confidence,
		Tags:       body.Tags,
		Links:      body.Links,
		Files:      body.Files,
		Symbols:    body.Symbols,
	}
	res, err := expStore().AddWithOptions(rec, exp.AddRecordOptions{
		AutoLink:   body.AutoLink,
		Supersedes: body.Supersedes,
	})
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	similar := res.Similar
	if similar == nil {
		similar = []exp.SimilarHint{}
	}
	conflicts := res.Conflicts
	if conflicts == nil {
		conflicts = []exp.ConflictHint{}
	}
	h.broadcastNotification("notifications/resources/list_changed", nil)
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"record":        res.Record,
		"upserted":      res.Upserted,
		"similar_hints": similar,
		"conflicts":     conflicts,
	})
}

func (h *mcpHTTPHandler) handleAPIRecordDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Domain string `json:"domain"`
		ID     string `json:"id"`
	}
	if !h.readAPIJSONBody(w, r, &body) {
		return
	}
	domain := strings.TrimSpace(body.Domain)
	id := strings.TrimSpace(body.ID)
	if domain == "" || id == "" {
		writeAPIError(w, http.StatusBadRequest, "domain and id are required")
		return
	}
	deleted, err := expStore().Forget(domain, id)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !deleted {
		writeAPIError(w, http.StatusNotFound, "record not found")
		return
	}
	h.broadcastNotification("notifications/resources/list_changed", nil)
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"domain":  domain,
		"id":      id,
	})
}

type graphNode struct {
	ID           string `json:"id"`
	RecordID     string `json:"record_id"`
	Domain       string `json:"domain"`
	Project      string `json:"project,omitempty"`
	Cue          string `json:"cue"`
	Confidence   string `json:"confidence"`
	Status       string `json:"status"`
	Hits         int    `json:"hits"`
	HelpfulCount int    `json:"helpful_count"`
	StaleCount   int    `json:"stale_count"`
	LinkCount    int    `json:"link_count"`
	UpdatedAt    string `json:"updated_at"`
}

type graphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"` // "link" | "supersedes"
}

func splitGraphRef(raw, defaultDomain string) (dom, id string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if idx := strings.LastIndexAny(trimmed, "/\\"); idx >= 0 {
		return strings.TrimSpace(trimmed[:idx]), strings.TrimSpace(trimmed[idx+1:])
	}
	return strings.TrimSpace(defaultDomain), trimmed
}

func (h *mcpHTTPHandler) handleAPIGraph(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filterDomain := strings.TrimSpace(q.Get("domain"))
	filterProject := strings.TrimSpace(q.Get("project"))
	includeSuperseded, ok := parseQueryBool(q.Get("include_superseded"))
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "include_superseded must be a boolean")
		return
	}
	maxNodesRaw := strings.TrimSpace(q.Get("max_nodes"))
	maxNodes := defaultGraphNodes
	if maxNodesRaw != "" {
		n, err := strconv.Atoi(maxNodesRaw)
		if err != nil || n < 1 {
			writeAPIError(w, http.StatusBadRequest, "max_nodes must be a positive integer")
			return
		}
		if n > maxGraphNodesCap {
			n = maxGraphNodesCap
		}
		maxNodes = n
	}

	store := expStore()
	var records []exp.ExperienceRecord
	if filterDomain != "" {
		if _, err := validateResourceDomain(filterDomain); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid domain: "+err.Error())
			return
		}
		recs, err := store.ListDomain(filterDomain)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		records = append(records, recs...)
	} else {
		doms, err := store.ListDomains()
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "listing domains: "+err.Error())
			return
		}
		for _, d := range doms {
			recs, err := store.ListDomain(d.Domain)
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "listing domain "+d.Domain+": "+err.Error())
				return
			}
			records = append(records, recs...)
		}
	}

	filtered := make([]exp.ExperienceRecord, 0, len(records))
	for _, rec := range records {
		if filterProject != "" && !strings.EqualFold(strings.TrimSpace(rec.Project), filterProject) {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(rec.Status))
		if status == "" {
			status = "active"
		}
		if status == "archived" {
			continue
		}
		if status == "superseded" && !includeSuperseded {
			continue
		}
		filtered = append(filtered, rec)
	}

	totalRecords := len(filtered)
	// Prioritize recently updated records deterministically before capping.
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].UpdatedAt != filtered[j].UpdatedAt {
			return filtered[i].UpdatedAt > filtered[j].UpdatedAt
		}
		if filtered[i].Domain != filtered[j].Domain {
			return filtered[i].Domain < filtered[j].Domain
		}
		return filtered[i].ID < filtered[j].ID
	})
	if len(filtered) > maxNodes {
		filtered = filtered[:maxNodes]
	}

	// Deterministic node ordering and edge resolution index.
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Domain != filtered[j].Domain {
			return filtered[i].Domain < filtered[j].Domain
		}
		return filtered[i].ID < filtered[j].ID
	})

	byCanonical := make(map[string]string, len(filtered))
	byID := make(map[string][]string, len(filtered))
	domainSet := make(map[string]struct{})
	nodes := make([]graphNode, 0, len(filtered))

	for _, rec := range filtered {
		nodeID := rec.Domain + "/" + rec.ID
		status := strings.ToLower(strings.TrimSpace(rec.Status))
		if status == "" {
			status = "active"
		}
		key := strings.ToLower(rec.Domain) + "/" + rec.ID
		byCanonical[key] = nodeID
		byID[rec.ID] = append(byID[rec.ID], nodeID)
		domainSet[rec.Domain] = struct{}{}
		nodes = append(nodes, graphNode{
			ID:           nodeID,
			RecordID:     rec.ID,
			Domain:       rec.Domain,
			Project:      rec.Project,
			Cue:          rec.Cue,
			Confidence:   rec.Confidence,
			Status:       status,
			Hits:         rec.Hits,
			HelpfulCount: rec.HelpfulCount,
			StaleCount:   rec.StaleCount,
			LinkCount:    len(rec.Links),
			UpdatedAt:    rec.UpdatedAt,
		})
	}

	resolveRef := func(raw, defaultDom string) (string, bool) {
		dom, id := splitGraphRef(raw, defaultDom)
		if id == "" {
			return "", false
		}
		if dom != "" {
			if target, ok := byCanonical[strings.ToLower(dom)+"/"+id]; ok {
				return target, true
			}
		}
		if candidates := byID[id]; len(candidates) == 1 {
			return candidates[0], true
		}
		return "", false
	}

	type edgeKey struct {
		source string
		target string
		kind   string
	}
	seenEdges := make(map[edgeKey]struct{})
	edges := make([]graphEdge, 0)
	addEdge := func(src, dst, kind string) {
		if src == "" || dst == "" || src == dst {
			return
		}
		ek := edgeKey{source: src, target: dst, kind: kind}
		if _, dup := seenEdges[ek]; dup {
			return
		}
		seenEdges[ek] = struct{}{}
		edges = append(edges, graphEdge{Source: src, Target: dst, Kind: kind})
	}

	for _, rec := range filtered {
		srcID := rec.Domain + "/" + rec.ID
		for _, rawLink := range rec.Links {
			if dstID, ok := resolveRef(rawLink, rec.Domain); ok {
				addEdge(srcID, dstID, "link")
			}
		}
		for _, rawSup := range rec.Supersedes {
			if dstID, ok := resolveRef(rawSup, rec.Domain); ok {
				addEdge(srcID, dstID, "supersedes")
			}
		}
		if rec.SupersededBy != "" {
			if supersederID, ok := resolveRef(rec.SupersededBy, rec.Domain); ok {
				addEdge(supersederID, srcID, "supersedes")
			}
		}
	}

	sort.Slice(edges, func(i, j int) bool {
		if edges[i].Source != edges[j].Source {
			return edges[i].Source < edges[j].Source
		}
		if edges[i].Target != edges[j].Target {
			return edges[i].Target < edges[j].Target
		}
		return edges[i].Kind < edges[j].Kind
	})

	domains := make([]string, 0, len(domainSet))
	for d := range domainSet {
		domains = append(domains, d)
	}
	sort.Strings(domains)

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"nodes":         nodes,
		"edges":         edges,
		"domains":       domains,
		"total_records": totalRecords,
	})
}

func parseConsolidateParams(project, domain string, minSim float64, maxLesson, staleMin int) (exp.ConsolidateOptions, string) {
	if minSim != 0 {
		if math.IsNaN(minSim) || math.IsInf(minSim, 0) || minSim < 0.1 || minSim > 1.0 {
			return exp.ConsolidateOptions{}, "min_similarity must be between 0.1 and 1.0"
		}
	}
	if maxLesson != 0 && (maxLesson < 100 || maxLesson > 8192) {
		return exp.ConsolidateOptions{}, "max_lesson_runes must be between 100 and 8192"
	}
	if staleMin != 0 && (staleMin < 1 || staleMin > 100) {
		return exp.ConsolidateOptions{}, "stale_threshold must be between 1 and 100"
	}
	return exp.ConsolidateOptions{
		Project:        strings.TrimSpace(project),
		Domain:         strings.TrimSpace(domain),
		MinSimilarity:  minSim,
		MaxLessonRunes: maxLesson,
		StaleThreshold: staleMin,
	}, ""
}

func (h *mcpHTTPHandler) handleAPIConsolidateDryRun(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var minSim float64
	if raw := strings.TrimSpace(q.Get("min_similarity")); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid min_similarity")
			return
		}
		minSim = v
	}
	maxLesson, ok := parseQueryInt(q.Get("max_lesson_runes"), 0, 0, 8192)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "max_lesson_runes must be between 100 and 8192")
		return
	}
	staleMin, ok := parseQueryInt(q.Get("stale_threshold"), 0, 0, 100)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "stale_threshold must be between 1 and 100")
		return
	}
	opts, errMsg := parseConsolidateParams(q.Get("project"), q.Get("domain"), minSim, maxLesson, staleMin)
	if errMsg != "" {
		writeAPIError(w, http.StatusBadRequest, errMsg)
		return
	}
	opts.DryRun = true
	rep, err := expStore().Consolidate(opts)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, rep)
}

func (h *mcpHTTPHandler) handleAPIConsolidateApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project        string  `json:"project"`
		Domain         string  `json:"domain"`
		MinSimilarity  float64 `json:"min_similarity"`
		MaxLessonRunes int     `json:"max_lesson_runes"`
		StaleThreshold int     `json:"stale_threshold"`
	}
	if !h.readAPIJSONBody(w, r, &body) {
		return
	}
	opts, errMsg := parseConsolidateParams(body.Project, body.Domain, body.MinSimilarity, body.MaxLessonRunes, body.StaleThreshold)
	if errMsg != "" {
		writeAPIError(w, http.StatusBadRequest, errMsg)
		return
	}
	opts.DryRun = false

	beforeDomains, beforeOK := listDomainNames()
	rep, err := expStore().Consolidate(opts)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	afterDomains, afterOK := listDomainNames()
	domainsChanged := beforeOK && afterOK && !slices.Equal(beforeDomains, afterDomains)
	if domainsChanged || rep.MergedCount > 0 || rep.SupersededCount > 0 || rep.ArchivedCount > 0 {
		h.broadcastNotification("notifications/resources/list_changed", nil)
	}
	writeAPIJSON(w, http.StatusOK, rep)
}

func validateSimilarityThreshold(v float64, minVal float64) string {
	if v == 0 {
		return ""
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < minVal || v > 1.0 {
		return "min_similarity must be between " + strconv.FormatFloat(minVal, 'f', -1, 64) + " and 1.0"
	}
	return ""
}

func validateOptionalFilterDomain(domain string) (string, string) {
	trimmed := strings.TrimSpace(domain)
	if trimmed == "" {
		return "", ""
	}
	if _, err := validateResourceDomain(trimmed); err != nil {
		return "", "invalid domain: " + err.Error()
	}
	return trimmed, ""
}

func normalizeAutoLinkReport(rep *exp.AutoLinkReport) {
	if rep != nil && rep.ProposedEdges == nil {
		rep.ProposedEdges = []exp.AutoLinkEdge{}
	}
}

func (h *mcpHTTPHandler) handleAPIUpgradeDryRun(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	includeCons, ok := parseQueryBool(q.Get("include_consolidate"))
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "include_consolidate must be a boolean")
		return
	}
	var minSim float64
	if raw := strings.TrimSpace(q.Get("min_similarity")); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid min_similarity")
			return
		}
		minSim = v
	}
	if errMsg := validateSimilarityThreshold(minSim, 0.05); errMsg != "" {
		writeAPIError(w, http.StatusBadRequest, errMsg)
		return
	}
	domain, domErr := validateOptionalFilterDomain(q.Get("domain"))
	if domErr != "" {
		writeAPIError(w, http.StatusBadRequest, domErr)
		return
	}
	rep, err := expStore().Upgrade(exp.UpgradeOptions{
		DryRun:                true,
		IncludeConsolidate:    includeCons,
		AutoLinkMinSimilarity: minSim,
		Domain:                domain,
		Project:               strings.TrimSpace(q.Get("project")),
	})
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	normalizeAutoLinkReport(rep.AutoLink)
	writeAPIJSON(w, http.StatusOK, rep)
}

func (h *mcpHTTPHandler) handleAPIUpgradeApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IncludeConsolidate bool    `json:"include_consolidate"`
		MinSimilarity      float64 `json:"min_similarity"`
		Domain             string  `json:"domain"`
		Project            string  `json:"project"`
	}
	if !h.readAPIJSONBody(w, r, &body) {
		return
	}
	if errMsg := validateSimilarityThreshold(body.MinSimilarity, 0.05); errMsg != "" {
		writeAPIError(w, http.StatusBadRequest, errMsg)
		return
	}
	domain, domErr := validateOptionalFilterDomain(body.Domain)
	if domErr != "" {
		writeAPIError(w, http.StatusBadRequest, domErr)
		return
	}
	rep, err := expStore().Upgrade(exp.UpgradeOptions{
		DryRun:                false,
		IncludeConsolidate:    body.IncludeConsolidate,
		AutoLinkMinSimilarity: body.MinSimilarity,
		Domain:                domain,
		Project:               strings.TrimSpace(body.Project),
	})
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	normalizeAutoLinkReport(rep.AutoLink)
	if rep.DomainsRewritten > 0 || rep.LinksAdded > 0 {
		h.broadcastNotification("notifications/resources/list_changed", nil)
	}
	writeAPIJSON(w, http.StatusOK, rep)
}

func (h *mcpHTTPHandler) handleAPIAutoLinkDryRun(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var minSim float64
	if raw := strings.TrimSpace(q.Get("min_similarity")); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid min_similarity")
			return
		}
		minSim = v
	}
	if errMsg := validateSimilarityThreshold(minSim, 0.05); errMsg != "" {
		writeAPIError(w, http.StatusBadRequest, errMsg)
		return
	}
	maxLinks, ok := parseQueryInt(q.Get("max_links_per_record"), 0, 0, 20)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "max_links_per_record must be an integer between 1 and 20")
		return
	}
	sameDomainOnly, ok := parseQueryBool(q.Get("same_domain_only"))
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "same_domain_only must be a boolean")
		return
	}
	domain, domErr := validateOptionalFilterDomain(q.Get("domain"))
	if domErr != "" {
		writeAPIError(w, http.StatusBadRequest, domErr)
		return
	}
	rep, err := expStore().AutoLink(exp.AutoLinkOptions{
		DryRun:            true,
		MinSimilarity:     minSim,
		MaxLinksPerRecord: maxLinks,
		SameDomainOnly:    sameDomainOnly,
		Domain:            domain,
		Project:           strings.TrimSpace(q.Get("project")),
	})
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	normalizeAutoLinkReport(&rep)
	writeAPIJSON(w, http.StatusOK, rep)
}

func (h *mcpHTTPHandler) handleAPIAutoLinkApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MinSimilarity     float64 `json:"min_similarity"`
		MaxLinksPerRecord int     `json:"max_links_per_record"`
		SameDomainOnly    bool    `json:"same_domain_only"`
		Domain            string  `json:"domain"`
		Project           string  `json:"project"`
	}
	if !h.readAPIJSONBody(w, r, &body) {
		return
	}
	if errMsg := validateSimilarityThreshold(body.MinSimilarity, 0.05); errMsg != "" {
		writeAPIError(w, http.StatusBadRequest, errMsg)
		return
	}
	if body.MaxLinksPerRecord != 0 && (body.MaxLinksPerRecord < 1 || body.MaxLinksPerRecord > 20) {
		writeAPIError(w, http.StatusBadRequest, "max_links_per_record must be an integer between 1 and 20")
		return
	}
	domain, domErr := validateOptionalFilterDomain(body.Domain)
	if domErr != "" {
		writeAPIError(w, http.StatusBadRequest, domErr)
		return
	}
	rep, err := expStore().AutoLink(exp.AutoLinkOptions{
		DryRun:            false,
		MinSimilarity:     body.MinSimilarity,
		MaxLinksPerRecord: body.MaxLinksPerRecord,
		SameDomainOnly:    body.SameDomainOnly,
		Domain:            domain,
		Project:           strings.TrimSpace(body.Project),
	})
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	normalizeAutoLinkReport(&rep)
	if rep.EdgesAdded > 0 {
		h.broadcastNotification("notifications/resources/list_changed", nil)
	}
	writeAPIJSON(w, http.StatusOK, rep)
}

func (h *mcpHTTPHandler) handleAPIDrift(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	domain, domErr := validateOptionalFilterDomain(q.Get("domain"))
	if domErr != "" {
		writeAPIError(w, http.StatusBadRequest, domErr)
		return
	}
	// Strictly scope to defaultAuditPath(); ignore any caller-supplied repo param.
	repoRoot, err := defaultAuditPath()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rep, err := expStore().DetectDrift(repoRoot, exp.DriftOptions{
		Domain:  domain,
		Project: strings.TrimSpace(q.Get("project")),
	})
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rep.Items == nil {
		rep.Items = []exp.DriftItem{}
	}
	writeAPIJSON(w, http.StatusOK, rep)
}

func (h *mcpHTTPHandler) handleAPIFeedback(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Domain  string `json:"domain"`
		ID      string `json:"id"`
		Outcome string `json:"outcome"`
		Note    string `json:"note"`
	}
	if !h.readAPIJSONBody(w, r, &body) {
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "id is required")
		return
	}
	outcome := strings.ToLower(strings.TrimSpace(body.Outcome))
	if outcome != "helpful" && outcome != "stale" {
		writeAPIError(w, http.StatusBadRequest, "outcome must be helpful or stale")
		return
	}
	rec, err := expStore().Feedback(body.Domain, id, outcome, body.Note)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			writeAPIError(w, http.StatusNotFound, err.Error())
			return
		}
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, rec)
}

func (h *mcpHTTPHandler) handleAPIAudit(w http.ResponseWriter, r *http.Request) {
	ideRaw := strings.TrimSpace(r.URL.Query().Get("ide"))
	if ideRaw == "" {
		ideRaw = "auto"
	}
	var ides []string
	for _, part := range strings.Split(ideRaw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			ides = append(ides, p)
		}
	}
	// Strictly scope to defaultAuditPath(); never accept an arbitrary host path param.
	absPath, err := defaultAuditPath()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rep := tree.AuditHarness(absPath, tree.AuditOptions{IDEs: ides})
	if rep.Errors == nil {
		rep.Errors = []string{}
	}
	if rep.Warnings == nil {
		rep.Warnings = []string{}
	}
	if rep.Findings == nil {
		rep.Findings = []tree.AuditFinding{}
	}
	if rep.IDEs == nil {
		rep.IDEs = []string{}
	}
	writeAPIJSON(w, http.StatusOK, rep)
}

func (h *mcpHTTPHandler) handleAPIPlugins(w http.ResponseWriter, _ *http.Request) {
	manifests := []plugin.Manifest{}
	health := []plugin.PluginHealth{}
	if h.srv.reg != nil {
		manifests = redactPluginManifests(h.srv.reg.List())
		if got := h.srv.reg.Health(); got != nil {
			health = got
		}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"manifests": manifests,
		"health":    health,
	})
}
