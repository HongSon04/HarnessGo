package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
)

const (
	maxHTTPSessions          = 256
	maxSubscribersPerSession = 4
	maxHTTPRequestBody       = 4 * 1024 * 1024
	httpSessionIdleTTL       = 30 * time.Minute
	httpSSEKeepalive         = 15 * time.Second
	httpReadTimeout          = 30 * time.Second
	httpSSEWriteTimeout      = 10 * time.Second
	httpHeaderSession        = "Mcp-Session-Id"
	httpHeaderProtoVer       = "MCP-Protocol-Version"
	httpNotifBufSize         = 256
	httpSSEBufSize           = 64
)

var (
	errHTTPSessionClosed     = errors.New("session not found")
	errTooManySSESubscribers = errors.New("too many SSE subscribers for session")
)

func isLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateRegularReadableFile(flagName, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s %q: %w", flagName, path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s %q is not a regular file", flagName, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%s %q is not readable: %w", flagName, path, err)
	}
	_ = f.Close()
	return nil
}

func validateMCPHTTPConfig(cfg mcpConfig) error {
	if strings.TrimSpace(cfg.httpAddr) == "" {
		return fmt.Errorf("--http requires a host:port address")
	}
	host, port, err := net.SplitHostPort(cfg.httpAddr)
	if err != nil {
		return fmt.Errorf("invalid --http address %q: %w", cfg.httpAddr, err)
	}
	if strings.TrimSpace(port) == "" {
		return fmt.Errorf("invalid --http address %q: missing port", cfg.httpAddr)
	}
	if !isLoopbackHost(host) {
		if !cfg.allowRemote {
			return fmt.Errorf("refusing to bind non-loopback address %q without --allow-remote", cfg.httpAddr)
		}
		if strings.TrimSpace(cfg.authToken) == "" {
			return fmt.Errorf("refusing to bind non-loopback address %q without --auth-token or HARNESS2_MCP_TOKEN", cfg.httpAddr)
		}
	}
	certPath := strings.TrimSpace(cfg.tlsCert)
	keyPath := strings.TrimSpace(cfg.tlsKey)
	if (certPath != "") != (keyPath != "") {
		return fmt.Errorf("--tls-cert and --tls-key must both be specified together")
	}
	if certPath != "" {
		if err := validateRegularReadableFile("--tls-cert", certPath); err != nil {
			return err
		}
		if err := validateRegularReadableFile("--tls-key", keyPath); err != nil {
			return err
		}
	}
	return nil
}

func isAllowedLoopbackHostHeader(hostHeader, boundPort string) bool {
	hostHeader = strings.TrimSpace(hostHeader)
	if hostHeader == "" || strings.HasSuffix(hostHeader, ":") {
		return false
	}
	var host, port string
	if h, p, err := net.SplitHostPort(hostHeader); err == nil {
		host, port = h, p
	} else if strings.HasPrefix(hostHeader, "[") && strings.HasSuffix(hostHeader, "]") {
		host = hostHeader[1 : len(hostHeader)-1]
	} else if strings.Contains(hostHeader, ":") {
		if ip := net.ParseIP(hostHeader); ip == nil {
			return false
		}
		host = hostHeader
	} else {
		host = hostHeader
	}
	if !isLoopbackHost(host) {
		return false
	}
	if boundPort != "" && boundPort != "0" && port != "" && port != boundPort {
		return false
	}
	return true
}

func isAllowedOrigin(origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func isSupportedMCPVersion(ver string) bool {
	for _, v := range supportedMCPVersions {
		if ver == v {
			return true
		}
	}
	return false
}

func acceptIncludesSSE(accept string) bool {
	for _, part := range strings.Split(accept, ",") {
		media := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if strings.EqualFold(media, "text/event-stream") {
			return true
		}
	}
	return false
}

func extractBearerToken(header string) (string, bool) {
	if header == "" {
		return "", false
	}
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}

func generateSessionID() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

type httpSession struct {
	id         string
	mcp        *mcpSession
	lastActive atomic.Int64

	sseMu  sync.Mutex
	closed bool
	subs   map[chan []byte]struct{}
}

func newHTTPSession(srv *mcpServer, id string) *httpSession {
	hs := &httpSession{
		id:   id,
		subs: map[chan []byte]struct{}{},
	}
	hs.touch()
	hs.mcp = srv.newSession(&httpBroadcastSink{sess: hs, errOut: srv.errOut})
	return hs
}

func (hs *httpSession) touch() {
	hs.lastActive.Store(time.Now().UnixNano())
}

func (hs *httpSession) idleFor(now time.Time) time.Duration {
	last := hs.lastActive.Load()
	return now.Sub(time.Unix(0, last))
}

func (hs *httpSession) subscribe() (chan []byte, error) {
	ch := make(chan []byte, httpSSEBufSize)
	hs.sseMu.Lock()
	defer hs.sseMu.Unlock()
	if hs.closed {
		return nil, errHTTPSessionClosed
	}
	if len(hs.subs) >= maxSubscribersPerSession {
		return nil, errTooManySSESubscribers
	}
	hs.subs[ch] = struct{}{}
	return ch, nil
}

func (hs *httpSession) unsubscribe(ch chan []byte) {
	hs.sseMu.Lock()
	defer hs.sseMu.Unlock()
	if _, ok := hs.subs[ch]; ok {
		delete(hs.subs, ch)
		close(ch)
	}
}

func (hs *httpSession) close() {
	hs.sseMu.Lock()
	if hs.closed {
		hs.sseMu.Unlock()
		return
	}
	hs.closed = true
	for ch := range hs.subs {
		delete(hs.subs, ch)
		close(ch)
	}
	hs.sseMu.Unlock()

	hs.mcp.inflightMu.Lock()
	for _, entry := range hs.mcp.inflight {
		if entry.cancel != nil {
			entry.cancel()
		}
	}
	hs.mcp.inflightMu.Unlock()
}

func (hs *httpSession) broadcastNotificationBytes(data []byte) {
	hs.sseMu.Lock()
	defer hs.sseMu.Unlock()
	if hs.closed {
		return
	}
	for ch := range hs.subs {
		select {
		case ch <- data:
		default:
		}
	}
}

type httpBroadcastSink struct {
	sess   *httpSession
	errOut io.Writer
}

func (b *httpBroadcastSink) sendResponse(*mcpResponse) {}

func (b *httpBroadcastSink) sendNotification(method string, params any) {
	if strings.TrimSpace(method) == "" {
		return
	}
	data, err := json.Marshal(&mcpNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		fmt.Fprintf(b.errOut, "error: marshaling MCP notification: %v\n", err)
		return
	}
	b.sess.broadcastNotificationBytes(data)
}

type httpRequestSink struct {
	sess     *httpSession
	wantsSSE bool
	errOut   io.Writer
	notifCh  chan []byte
	respCh   chan *mcpResponse
	doneCh   chan struct{}
	doneOnce sync.Once
}

func newHTTPRequestSink(sess *httpSession, wantsSSE bool, errOut io.Writer) *httpRequestSink {
	return &httpRequestSink{
		sess:     sess,
		wantsSSE: wantsSSE,
		errOut:   errOut,
		notifCh:  make(chan []byte, httpNotifBufSize),
		respCh:   make(chan *mcpResponse, 1),
		doneCh:   make(chan struct{}),
	}
}

func (c *httpRequestSink) sendResponse(resp *mcpResponse) {
	if resp == nil {
		c.finish()
		return
	}
	select {
	case c.respCh <- resp:
	default:
	}
	c.finish()
}

func (c *httpRequestSink) sendNotification(method string, params any) {
	if strings.TrimSpace(method) == "" {
		return
	}
	data, err := json.Marshal(&mcpNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		fmt.Fprintf(c.errOut, "error: marshaling MCP notification: %v\n", err)
		return
	}
	if c.wantsSSE {
		select {
		case c.notifCh <- data:
		default:
		}
	}
	// Request-scoped progress notifications go only to the originating POST SSE
	// stream; server/session notifications fan out to GET /mcp listeners too.
	if method != "notifications/progress" && c.sess != nil {
		c.sess.broadcastNotificationBytes(data)
	}
}

func (c *httpRequestSink) finish() {
	c.doneOnce.Do(func() { close(c.doneCh) })
}

type mcpHTTPHandler struct {
	srv           *mcpServer
	hasAuth       bool
	authTokenHash [sha256.Size]byte
	allowRemote   bool
	boundPort     string
	maxSessions   int
	idleTTL       time.Duration
	keepalive     time.Duration

	mu            sync.Mutex
	sessions      map[string]*httpSession
	watcherActive atomic.Bool
}

func newMCPHTTPHandler(reg *plugin.Registry, cfg mcpConfig, errOut io.Writer) *mcpHTTPHandler {
	srv := newMCPServer(reg, errOut, cfg)
	srv.httpMode = true
	tok := strings.TrimSpace(cfg.authToken)
	var tokHash [sha256.Size]byte
	hasAuth := tok != ""
	if hasAuth {
		tokHash = sha256.Sum256([]byte(tok))
	}
	var boundPort string
	if strings.TrimSpace(cfg.httpAddr) != "" {
		if _, p, err := net.SplitHostPort(cfg.httpAddr); err == nil {
			boundPort = p
		}
	}
	return &mcpHTTPHandler{
		srv:           srv,
		hasAuth:       hasAuth,
		authTokenHash: tokHash,
		allowRemote:   cfg.allowRemote,
		boundPort:     boundPort,
		maxSessions:   maxHTTPSessions,
		idleTTL:       httpSessionIdleTTL,
		keepalive:     httpSSEKeepalive,
		sessions:      map[string]*httpSession{},
	}
}

func (h *mcpHTTPHandler) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", h.handleHealthz)
	mux.HandleFunc("/mcp", h.handleMCP)
	h.registerUIRoutes(mux)
	return mux
}

func (h *mcpHTTPHandler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "{\"ok\":true}\n")
}

func (h *mcpHTTPHandler) handleMCP(w http.ResponseWriter, r *http.Request) {
	if !h.allowRemote && !isAllowedLoopbackHostHeader(r.Host, h.boundPort) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}

	if originVals := r.Header.Values("Origin"); len(originVals) > 1 {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	} else if len(originVals) == 1 && originVals[0] != "" && !isAllowedOrigin(originVals[0]) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}

	if h.hasAuth {
		got, ok := extractBearerToken(r.Header.Get("Authorization"))
		gotHash := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(gotHash[:], h.authTokenHash[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	if vals := r.Header.Values(httpHeaderProtoVer); len(vals) > 0 {
		ver := strings.TrimSpace(vals[0])
		if len(vals) != 1 || !isSupportedMCPVersion(ver) {
			http.Error(w, "unsupported MCP-Protocol-Version", http.StatusBadRequest)
			return
		}
	}

	switch r.Method {
	case http.MethodPost:
		h.handlePost(w, r)
	case http.MethodGet:
		h.handleGet(w, r)
	case http.MethodDelete:
		h.handleDelete(w, r)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *mcpHTTPHandler) evictExpiredLocked(now time.Time) []*httpSession {
	var expired []*httpSession
	for id, hs := range h.sessions {
		if hs.idleFor(now) > h.idleTTL {
			delete(h.sessions, id)
			expired = append(expired, hs)
		}
	}
	return expired
}

func (h *mcpHTTPHandler) createSession() (*httpSession, int, error) {
	id, err := generateSessionID()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	now := time.Now()
	h.mu.Lock()
	expired := h.evictExpiredLocked(now)
	if len(h.sessions) >= h.maxSessions {
		h.mu.Unlock()
		for _, hs := range expired {
			hs.close()
		}
		return nil, http.StatusServiceUnavailable, errors.New("maximum HTTP sessions reached")
	}
	hs := newHTTPSession(h.srv, id)
	h.sessions[id] = hs
	h.mu.Unlock()
	for _, old := range expired {
		old.close()
	}
	return hs, http.StatusOK, nil
}

func (h *mcpHTTPHandler) lookupSession(id string) (*httpSession, bool) {
	now := time.Now()
	h.mu.Lock()
	expired := h.evictExpiredLocked(now)
	hs, ok := h.sessions[id]
	if ok {
		hs.touch()
	}
	h.mu.Unlock()
	for _, old := range expired {
		old.close()
	}
	return hs, ok
}

func (h *mcpHTTPHandler) deleteSession(id string) bool {
	h.mu.Lock()
	hs, ok := h.sessions[id]
	if ok {
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	if ok {
		hs.close()
	}
	return ok
}

func (h *mcpHTTPHandler) closeAllSessions() {
	h.mu.Lock()
	all := make([]*httpSession, 0, len(h.sessions))
	for id, hs := range h.sessions {
		delete(h.sessions, id)
		all = append(all, hs)
	}
	h.mu.Unlock()
	for _, hs := range all {
		hs.close()
	}
}

func (h *mcpHTTPHandler) activeSessionCount() int {
	h.mu.Lock()
	n := len(h.sessions)
	h.mu.Unlock()
	return n
}

func (h *mcpHTTPHandler) broadcastNotification(method string, params any) {
	if strings.TrimSpace(method) == "" {
		return
	}
	data, err := json.Marshal(&mcpNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		fmt.Fprintf(h.srv.errOut, "error: marshaling MCP notification: %v\n", err)
		return
	}
	h.mu.Lock()
	sessions := make([]*httpSession, 0, len(h.sessions))
	for _, hs := range h.sessions {
		sessions = append(sessions, hs)
	}
	h.mu.Unlock()
	for _, hs := range sessions {
		hs.broadcastNotificationBytes(data)
	}
}

func (h *mcpHTTPHandler) startJanitor(ctx context.Context) {
	interval := h.idleTTL / 4
	if interval < time.Second {
		interval = time.Second
	}
	if interval > time.Minute {
		interval = time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				h.mu.Lock()
				expired := h.evictExpiredLocked(now)
				h.mu.Unlock()
				for _, hs := range expired {
					hs.close()
				}
			}
		}
	}()
}

func writeJSONRPCErrorHTTP(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string) {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(&mcpResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

func writeJSONResponseHTTP(w http.ResponseWriter, resp *mcpResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		writeJSONRPCErrorHTTP(w, http.StatusInternalServerError, nil, -32603, "internal error: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	_, _ = w.Write([]byte{'\n'})
}

func setSSEWriteDeadline(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(httpSSEWriteTimeout))
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, payload []byte) error {
	setSSEWriteDeadline(w)
	if _, err := w.Write([]byte("event: message\ndata: ")); err != nil {
		return err
	}
	if _, err := w.Write(payload); err != nil {
		return err
	}
	if _, err := w.Write([]byte("\n\n")); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func writeSSEKeepalive(w http.ResponseWriter, flusher http.Flusher) error {
	setSSEWriteDeadline(w)
	if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func hasNonEmptyRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return strings.TrimSpace(s) != ""
		}
		return false
	}
	return true
}

func (h *mcpHTTPHandler) handlePost(w http.ResponseWriter, r *http.Request) {
	ctVals := r.Header.Values("Content-Type")
	if len(ctVals) != 1 {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	mediaType, _, err := mime.ParseMediaType(ctVals[0])
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxHTTPRequestBody)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		writeJSONRPCErrorHTTP(w, http.StatusBadRequest, nil, -32700, "parse error: "+err.Error())
		return
	}
	body := bytes.TrimSpace(rawBody)
	if !json.Valid(body) {
		writeJSONRPCErrorHTTP(w, http.StatusBadRequest, nil, -32700, "parse error: invalid JSON")
		return
	}
	if len(body) == 0 || body[0] != '{' {
		writeJSONRPCErrorHTTP(w, http.StatusBadRequest, nil, -32600, "invalid request: expected JSON object")
		return
	}

	var envelope struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		writeJSONRPCErrorHTTP(w, http.StatusBadRequest, nil, -32600, "invalid request: "+err.Error())
		return
	}
	if envelope.JSONRPC != "2.0" || strings.TrimSpace(envelope.Method) == "" {
		writeJSONRPCErrorHTTP(w, http.StatusBadRequest, envelope.ID, -32600, "invalid request: jsonrpc must be \"2.0\" and method must be non-empty")
		return
	}

	reqSessionID := strings.TrimSpace(r.Header.Get(httpHeaderSession))
	var hs *httpSession
	if envelope.Method == "initialize" {
		if !hasNonEmptyRPCID(envelope.ID) {
			writeJSONRPCErrorHTTP(w, http.StatusBadRequest, envelope.ID, -32600, "invalid request: initialize requires a non-empty id")
			return
		}
		var status int
		hs, status, err = h.createSession()
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		w.Header().Set(httpHeaderSession, hs.id)
	} else {
		if reqSessionID == "" {
			http.Error(w, "missing Mcp-Session-Id header", http.StatusBadRequest)
			return
		}
		var ok bool
		hs, ok = h.lookupSession(reqSessionID)
		if !ok {
			http.Error(w, "session not found", http.StatusNotFound)
			return
		}
	}

	wantsSSE := acceptIncludesSSE(r.Header.Get("Accept"))
	callSink := newHTTPRequestSink(hs, wantsSSE, h.srv.errOut)

	outcome := hs.mcp.dispatchLine(r.Context(), body, callSink)
	switch outcome {
	case dispatchNotification:
		w.WriteHeader(http.StatusAccepted)
		return
	case dispatchParseError, dispatchInvalidReq:
		select {
		case resp := <-callSink.respCh:
			data, _ := json.Marshal(resp)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(data)
			_, _ = w.Write([]byte{'\n'})
		default:
			writeJSONRPCErrorHTTP(w, http.StatusBadRequest, envelope.ID, -32600, "invalid request")
		}
		return
	}

	if !wantsSSE {
		select {
		case resp := <-callSink.respCh:
			writeJSONResponseHTTP(w, resp)
		case <-callSink.doneCh:
			select {
			case resp := <-callSink.respCh:
				writeJSONResponseHTTP(w, resp)
			default:
				if r.Context().Err() == nil {
					w.WriteHeader(http.StatusNoContent)
				}
			}
		case <-r.Context().Done():
		}
		return
	}

	flusher, canFlush := w.(http.Flusher)
	if !canFlush {
		select {
		case resp := <-callSink.respCh:
			writeJSONResponseHTTP(w, resp)
		case <-callSink.doneCh:
			select {
			case resp := <-callSink.respCh:
				writeJSONResponseHTTP(w, resp)
			default:
				if r.Context().Err() == nil {
					w.WriteHeader(http.StatusNoContent)
				}
			}
		case <-r.Context().Done():
		}
		return
	}

	sseStarted := false
	startSSE := func() {
		if sseStarted {
			return
		}
		sseStarted = true
		setSSEWriteDeadline(w)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
	}
	drainNotifs := func() bool {
		for {
			select {
			case msg := <-callSink.notifCh:
				if err := writeSSEEvent(w, flusher, msg); err != nil {
					return false
				}
			default:
				return true
			}
		}
	}
	writeSSEResp := func(resp *mcpResponse) {
		data, err := json.Marshal(resp)
		if err != nil {
			return
		}
		_ = writeSSEEvent(w, flusher, data)
	}

	for {
		select {
		case msg := <-callSink.notifCh:
			startSSE()
			if err := writeSSEEvent(w, flusher, msg); err != nil {
				return
			}
		case resp := <-callSink.respCh:
			if sseStarted || len(callSink.notifCh) > 0 {
				startSSE()
				if !drainNotifs() {
					return
				}
				writeSSEResp(resp)
				return
			}
			writeJSONResponseHTTP(w, resp)
			return
		case <-callSink.doneCh:
			if len(callSink.notifCh) > 0 {
				startSSE()
				if !drainNotifs() {
					return
				}
			}
			select {
			case resp := <-callSink.respCh:
				if sseStarted {
					writeSSEResp(resp)
				} else {
					writeJSONResponseHTTP(w, resp)
				}
			default:
				if !sseStarted && r.Context().Err() == nil {
					w.WriteHeader(http.StatusNoContent)
				}
			}
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (h *mcpHTTPHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.Header.Get(httpHeaderSession))
	if sessionID == "" {
		http.Error(w, "missing Mcp-Session-Id header", http.StatusBadRequest)
		return
	}
	hs, ok := h.lookupSession(sessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch, err := hs.subscribe()
	if err != nil {
		if errors.Is(err, errTooManySSESubscribers) {
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		}
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	defer hs.unsubscribe(ch)

	setSSEWriteDeadline(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	keepalive := h.keepalive
	if keepalive <= 0 {
		keepalive = httpSSEKeepalive
	}
	ticker := time.NewTicker(keepalive)
	defer ticker.Stop()

	for {
		select {
		case msg, open := <-ch:
			if !open {
				return
			}
			if err := writeSSEEvent(w, flusher, msg); err != nil {
				return
			}
		case <-ticker.C:
			if err := writeSSEKeepalive(w, flusher); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}

func (h *mcpHTTPHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.Header.Get(httpHeaderSession))
	if sessionID == "" {
		http.Error(w, "missing Mcp-Session-Id header", http.StatusBadRequest)
		return
	}
	if !h.deleteSession(sessionID) {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func serveMCPHTTP(ctx context.Context, reg *plugin.Registry, cfg mcpConfig, errOut io.Writer) int {
	if errOut == nil {
		errOut = io.Discard
	}
	if err := validateMCPHTTPConfig(cfg); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return 1
	}
	useTLS := strings.TrimSpace(cfg.tlsCert) != "" && strings.TrimSpace(cfg.tlsKey) != ""
	if host, _, err := net.SplitHostPort(cfg.httpAddr); err == nil && cfg.allowRemote && !isLoopbackHost(host) && !useTLS {
		fmt.Fprintf(errOut, "warning: serving MCP over cleartext HTTP on non-loopback address %s; place it behind a TLS reverse proxy (Caddy, nginx, or WireGuard) or pass --tls-cert/--tls-key\n", cfg.httpAddr)
	}
	handler := newMCPHTTPHandler(reg, cfg, errOut)
	janitorCtx, stopJanitor := context.WithCancel(ctx)
	defer stopJanitor()
	handler.startJanitor(janitorCtx)

	watchDone := startExperienceWatcher(janitorCtx, expStore().Root, defaultWatcherInterval, func() {
		handler.broadcastNotification("notifications/resources/list_changed", nil)
	})
	handler.watcherActive.Store(true)
	defer func() {
		handler.watcherActive.Store(false)
		stopJanitor()
		<-watchDone
	}()

	ln, err := net.Listen("tcp", cfg.httpAddr)
	if err != nil {
		fmt.Fprintf(errOut, "error: listening on %s: %v\n", cfg.httpAddr, err)
		return 1
	}
	if _, port, err := net.SplitHostPort(ln.Addr().String()); err == nil {
		handler.boundPort = port
	}
	srv := &http.Server{
		Handler:           handler.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       httpReadTimeout,
		IdleTimeout:       120 * time.Second,
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
		srv.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Fprintf(errOut, "harness2 MCP Streamable HTTP listening on %s://%s/mcp (dashboard: %s://%s/ui/)\n", scheme, ln.Addr().String(), scheme, ln.Addr().String())
		var serveErr error
		if useTLS {
			serveErr = srv.ServeTLS(ln, cfg.tlsCert, cfg.tlsKey)
		} else {
			serveErr = srv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			fmt.Fprintf(errOut, "error: HTTP server: %v\n", err)
			handler.closeAllSessions()
			handler.srv.wg.Wait()
			return 1
		}
	case <-ctx.Done():
	}

	handler.closeAllSessions()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	handler.srv.wg.Wait()
	return 0
}
