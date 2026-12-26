package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/demo"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/schedule"
)

var supportedMCPVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const (
	defaultMCPVersion         = "2024-11-05"
	defaultMCPMaxConcurrency  = 16
	minMCPMaxConcurrency      = 1
	maxMCPMaxConcurrencyLimit = 128
)

type mcpConfig struct {
	profileName    string
	maxConcurrency int
	readOnly       bool
	httpAddr       string
	authToken      string
	allowRemote    bool
	tlsCert        string
	tlsKey         string
}

func defaultMCPConfig() mcpConfig {
	return mcpConfig{
		maxConcurrency: defaultMCPMaxConcurrency,
	}
}

// cmdMCP runs a stdio or Streamable HTTP MCP server (JSON-RPC 2.0) exposing
// the operator surface and dynamically hosted external plugin tools.
func cmdMCP(args []string) int {
	cfg, err := parseMCPConfig(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	if cfg.httpAddr != "" {
		if err := validateMCPHTTPConfig(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		reg := plugin.NewRegistry()
		defer reg.Close()
		registerBuiltins(reg)

		prof, err := plugin.LoadProfile(cfg.profileName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		if _, err := reg.LoadProfileLazy(prof); err != nil {
			fmt.Fprintf(os.Stderr, "warning: loading profile %q plugins: %v\n", prof.Name, err)
		}
		plugin.SetDefaultBus(reg.Bus())
		defer plugin.SetDefaultBus(nil)

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return serveMCPHTTP(ctx, reg, cfg, os.Stderr)
	}

	// Capture real stdout once and permanently redirect os.Stdout to os.Stderr
	// for the entire lifetime of the MCP process so no library or concurrent
	// tool goroutine can ever corrupt the JSON-RPC frame stream.
	realStdout := os.Stdout
	os.Stdout = os.Stderr

	reg := plugin.NewRegistry()
	defer reg.Close()
	registerBuiltins(reg)

	prof, err := plugin.LoadProfile(cfg.profileName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if _, err := reg.LoadProfileLazy(prof); err != nil {
		fmt.Fprintf(os.Stderr, "warning: loading profile %q plugins: %v\n", prof.Name, err)
	}
	plugin.SetDefaultBus(reg.Bus())
	defer plugin.SetDefaultBus(nil)

	return serveMCPWithConfig(os.Stdin, realStdout, os.Stderr, reg, cfg)
}

func parseMCPArgs(args []string) (string, error) {
	cfg, err := parseMCPConfig(args)
	if err != nil {
		return "", err
	}
	return cfg.profileName, nil
}

func parseMCPConfig(args []string) (mcpConfig, error) {
	cfg := defaultMCPConfig()
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--profile":
			if i+1 >= len(args) || args[i+1] == "" {
				return cfg, fmt.Errorf("--profile requires a profile name")
			}
			cfg.profileName = args[i+1]
			i++
		case strings.HasPrefix(arg, "--profile="):
			val := strings.TrimPrefix(arg, "--profile=")
			if val == "" {
				return cfg, fmt.Errorf("--profile requires a profile name")
			}
			cfg.profileName = val
		case arg == "--max-concurrency":
			if i+1 >= len(args) || args[i+1] == "" {
				return cfg, fmt.Errorf("--max-concurrency requires an integer between %d and %d", minMCPMaxConcurrency, maxMCPMaxConcurrencyLimit)
			}
			n, err := parseMaxConcurrency(args[i+1])
			if err != nil {
				return cfg, err
			}
			cfg.maxConcurrency = n
			i++
		case strings.HasPrefix(arg, "--max-concurrency="):
			val := strings.TrimPrefix(arg, "--max-concurrency=")
			n, err := parseMaxConcurrency(val)
			if err != nil {
				return cfg, err
			}
			cfg.maxConcurrency = n
		case arg == "--read-only":
			cfg.readOnly = true
		case arg == "--http":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return cfg, fmt.Errorf("--http requires a host:port address")
			}
			cfg.httpAddr = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--http="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--http="))
			if val == "" {
				return cfg, fmt.Errorf("--http requires a host:port address")
			}
			cfg.httpAddr = val
		case arg == "--auth-token":
			if i+1 >= len(args) {
				return cfg, fmt.Errorf("--auth-token requires a non-empty token")
			}
			val := strings.TrimSpace(args[i+1])
			if val == "" {
				return cfg, fmt.Errorf("--auth-token requires a non-empty token")
			}
			cfg.authToken = val
			i++
		case strings.HasPrefix(arg, "--auth-token="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--auth-token="))
			if val == "" {
				return cfg, fmt.Errorf("--auth-token requires a non-empty token")
			}
			cfg.authToken = val
		case arg == "--allow-remote":
			cfg.allowRemote = true
		case arg == "--tls-cert":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return cfg, fmt.Errorf("--tls-cert requires a certificate file path")
			}
			cfg.tlsCert = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--tls-cert="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--tls-cert="))
			if val == "" {
				return cfg, fmt.Errorf("--tls-cert requires a certificate file path")
			}
			cfg.tlsCert = val
		case arg == "--tls-key":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return cfg, fmt.Errorf("--tls-key requires a private key file path")
			}
			cfg.tlsKey = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--tls-key="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--tls-key="))
			if val == "" {
				return cfg, fmt.Errorf("--tls-key requires a private key file path")
			}
			cfg.tlsKey = val
		default:
			return cfg, fmt.Errorf("unknown flag or argument %q (usage: harness2 mcp [--profile NAME] [--max-concurrency N] [--read-only] [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE])", arg)
		}
	}
	if (cfg.tlsCert != "") != (cfg.tlsKey != "") {
		return cfg, fmt.Errorf("--tls-cert and --tls-key must both be specified together")
	}
	if (cfg.tlsCert != "" || cfg.tlsKey != "") && cfg.httpAddr == "" {
		return cfg, fmt.Errorf("--tls-cert and --tls-key require --http")
	}
	if cfg.authToken == "" {
		cfg.authToken = strings.TrimSpace(os.Getenv("HARNESS2_MCP_TOKEN"))
	}
	return cfg, nil
}

func parseMaxConcurrency(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < minMCPMaxConcurrency || n > maxMCPMaxConcurrencyLimit {
		return 0, fmt.Errorf("--max-concurrency must be an integer between %d and %d, got %q", minMCPMaxConcurrency, maxMCPMaxConcurrencyLimit, raw)
	}
	return n, nil
}

func isMutatingTool(name string) bool {
	if strings.HasPrefix(name, "plugin__") {
		return true
	}
	switch name {
	case "harness2_run", "harness2_judge", "harness2_demo",
		"harness2_exp_add", "harness2_exp_feedback", "harness2_exp_merge", "harness2_exp_forget",
		"harness2_plugin_call", "harness2_plugin_reload":
		return true
	}
	return false
}

type inflightEntry struct {
	gen    uint64
	cancel context.CancelFunc
}

type responseSink interface {
	sendResponse(resp *mcpResponse)
	sendNotification(method string, params any)
}

type stdioResponseSink struct {
	writeMu sync.Mutex
	out     *bufio.Writer
	errOut  io.Writer
}

func (w *stdioResponseSink) writeJSONLine(v any, label string) {
	data, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintf(w.errOut, "error: marshaling MCP %s: %v\n", label, err)
		return
	}
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if _, err := w.out.Write(data); err != nil {
		fmt.Fprintf(w.errOut, "error: writing MCP %s: %v\n", label, err)
		return
	}
	if err := w.out.WriteByte('\n'); err != nil {
		fmt.Fprintf(w.errOut, "error: writing MCP newline: %v\n", err)
		return
	}
	if err := w.out.Flush(); err != nil {
		fmt.Fprintf(w.errOut, "error: flushing MCP %s: %v\n", label, err)
	}
}

func (w *stdioResponseSink) sendResponse(resp *mcpResponse) {
	if resp == nil {
		return
	}
	w.writeJSONLine(resp, "response")
}

func (w *stdioResponseSink) sendNotification(method string, params any) {
	if strings.TrimSpace(method) == "" {
		return
	}
	w.writeJSONLine(&mcpNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}, "notification")
}

type dispatchOutcome int

const (
	dispatchResponded dispatchOutcome = iota
	dispatchNotification
	dispatchParseError
	dispatchInvalidReq
)

const mcpCompletionCacheTTL = 2 * time.Second

type completionCache struct {
	mu        sync.Mutex
	domains   []string
	projects  []string
	fetchedAt time.Time
}

func (c *completionCache) lists() (domains, projects []string) {
	if c == nil {
		return completionDomains(), completionProjects()
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.fetchedAt.IsZero() && now.Sub(c.fetchedAt) < mcpCompletionCacheTTL {
		return c.domains, c.projects
	}
	c.domains = completionDomains()
	c.projects = completionProjects()
	c.fetchedAt = now
	return c.domains, c.projects
}

type mcpServer struct {
	reg         *plugin.Registry
	errOut      io.Writer
	profileName string
	readOnly    bool
	httpMode    bool
	sem         chan struct{}
	wg          sync.WaitGroup
	compCache   completionCache
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (sw *syncWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Write(p)
}

func newMCPServer(reg *plugin.Registry, errOut io.Writer, cfg mcpConfig) *mcpServer {
	if errOut == nil {
		errOut = io.Discard
	} else if errOut != io.Discard {
		if _, ok := errOut.(*syncWriter); !ok {
			errOut = &syncWriter{w: errOut}
		}
	}
	maxConc := cfg.maxConcurrency
	if maxConc < minMCPMaxConcurrency || maxConc > maxMCPMaxConcurrencyLimit {
		maxConc = defaultMCPMaxConcurrency
	}
	return &mcpServer{
		reg:         reg,
		errOut:      errOut,
		profileName: cfg.profileName,
		readOnly:    cfg.readOnly,
		sem:         make(chan struct{}, maxConc),
	}
}

type mcpSession struct {
	srv               *mcpServer
	defaultSink       responseSink
	negotiatedVersion atomic.Value
	minLogLevel       atomic.Int32

	inflightMu sync.Mutex
	nextGen    atomic.Uint64
	inflight   map[string]inflightEntry
}

func (s *mcpServer) newSession(defaultSink responseSink) *mcpSession {
	sess := &mcpSession{
		srv:         s,
		defaultSink: defaultSink,
		inflight:    map[string]inflightEntry{},
	}
	sess.negotiatedVersion.Store(defaultMCPVersion)
	sess.minLogLevel.Store(mcpLogLevelDisabled)
	return sess
}

func (sess *mcpSession) protocolVersion() string {
	if v, ok := sess.negotiatedVersion.Load().(string); ok && v != "" {
		return v
	}
	return defaultMCPVersion
}

func (sess *mcpSession) emitLog(sink responseSink, level string, data any) {
	minLvl := sess.minLogLevel.Load()
	if minLvl < 0 {
		return
	}
	lvl, ok := mcpLogLevels[level]
	if !ok || lvl < minLvl {
		return
	}
	if sink == nil {
		sink = sess.defaultSink
	}
	if sink == nil {
		return
	}
	sink.sendNotification("notifications/message", map[string]any{
		"level":  level,
		"logger": "harness2",
		"data":   data,
	})
}

func supportsStructuredContent(ver string) bool {
	return ver >= "2025-06-18"
}

func parseJSONObject(text string) map[string]any {
	trimmed := bytes.TrimSpace([]byte(text))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil
	}
	return obj
}

func serveMCP(in io.Reader, out io.Writer, errOut io.Writer, reg *plugin.Registry) int {
	return serveMCPWithConfig(in, out, errOut, reg, defaultMCPConfig())
}

func serveMCPWithConfig(in io.Reader, out io.Writer, errOut io.Writer, reg *plugin.Registry, cfg mcpConfig) int {
	if errOut == nil {
		errOut = io.Discard
	}
	srv := newMCPServer(reg, errOut, cfg)
	sink := &stdioResponseSink{
		out:    bufio.NewWriter(out),
		errOut: srv.errOut,
	}
	sess := srv.newSession(sink)

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)

	exitCode := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		sess.dispatchLine(context.Background(), line, sink)
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(srv.errOut, "error: reading MCP stdin: %v\n", err)
		exitCode = 1
	}

	srv.wg.Wait()
	return exitCode
}

type mcpNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

func sendMCPError(sink responseSink, id json.RawMessage, code int, msg string) {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	sink.sendResponse(&mcpResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

func (sess *mcpSession) dispatchLine(parentCtx context.Context, line []byte, sink responseSink) dispatchOutcome {
	line = bytes.TrimSpace(line)
	if sink == nil {
		sink = sess.defaultSink
	}
	if !json.Valid(line) {
		sendMCPError(sink, json.RawMessage("null"), -32700, "parse error: invalid JSON")
		return dispatchParseError
	}
	if len(line) == 0 || line[0] != '{' {
		sendMCPError(sink, json.RawMessage("null"), -32600, "invalid request: expected JSON object")
		return dispatchInvalidReq
	}

	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &req); err != nil {
		sendMCPError(sink, json.RawMessage("null"), -32600, "invalid request: "+err.Error())
		return dispatchInvalidReq
	}

	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		sendMCPError(sink, req.ID, -32600, "invalid request: jsonrpc must be \"2.0\" and method must be non-empty")
		return dispatchInvalidReq
	}

	if isNotification(req.ID, req.Method) {
		if req.Method == "notifications/cancelled" {
			sess.handleCancel(req.Params)
		}
		return dispatchNotification
	}

	switch req.Method {
	case "initialize":
		ver := negotiateMCPVersion(req.Params)
		sess.negotiatedVersion.Store(ver)
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"protocolVersion": ver,
			"capabilities": map[string]any{
				"tools":       map[string]any{"listChanged": true},
				"prompts":     map[string]any{"listChanged": false},
				"resources":   map[string]any{"listChanged": true},
				"completions": map[string]any{},
				"logging":     map[string]any{},
			},
			"serverInfo":   map[string]any{"name": "harness2", "version": version},
			"instructions": "harness2: recursive agent harnessing (27 built-in tools, MCP 2025-11-25, Streamable HTTP + --tls-cert/--tls-key, harness2 daemon, /ui dashboard, harness2 doctor). Experience Library (hybrid BM25F+Trigram RRF+ACT-R search with stem/synonym/graph spreading, file/symbol anchors, compact: true, budget_chars, supersedes, auto_link, feedback/merge/consolidate/auto-link/upgrade, graph export, git commit distill, failure capture): harness2_exp_search, harness2_exp_for_files, harness2_exp_get, harness2_exp_add, harness2_exp_list, harness2_exp_stats, harness2_exp_feedback, harness2_exp_merge, harness2_exp_consolidate, harness2_exp_auto_link, harness2_exp_upgrade, harness2_exp_graph, harness2_exp_distill_git, harness2_exp_capture_failure, harness2_exp_forget. Harness Auditor: harness2_audit_harness. Plugin Host: harness2_plugin_list, harness2_plugin_call, harness2_plugin_doctor, harness2_plugin_reload, and dynamic plugin__<plugin>__<tool> tools. Core/benchmarks: harness2_version, harness2_demo, harness2_tasks, harness2_check, harness2_run, harness2_judge, harness2_report. MCP primitives: completion/complete, logging/setLevel, notifications/progress, notifications/resources/list_changed, notifications/tools/list_changed. MCP prompts: harness2_recall, harness2_distill, harness2_evolve. MCP resources: harness2://experience/index, harness2://experience/stats, harness2://experience/{domain}, harness2://plugins.",
		}})

	case "tools/list":
		sink.sendResponse(&mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": sess.srv.listAllTools()},
		})

	case "tools/call":
		sess.handleToolCall(parentCtx, req.ID, req.Params, sink)

	case "ping":
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})

	case "resources/list":
		res, errCode, errMsg := mcpResourcesList()
		if errCode != 0 {
			sendMCPError(sink, req.ID, errCode, errMsg)
			return dispatchResponded
		}
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})

	case "resources/templates/list":
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resourceTemplates": mcpResourceTemplatesList()}})

	case "resources/read":
		res, errCode, errMsg := mcpResourcesRead(sess.srv.reg, req.Params)
		if errCode != 0 {
			sendMCPError(sink, req.ID, errCode, errMsg)
			return dispatchResponded
		}
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})

	case "prompts/list":
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"prompts": mcpPromptsList()}})

	case "prompts/get":
		res, errCode, errMsg := mcpPromptsGet(req.Params)
		if errCode != 0 {
			sendMCPError(sink, req.ID, errCode, errMsg)
			return dispatchResponded
		}
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})

	case "completion/complete":
		select {
		case sess.srv.sem <- struct{}{}:
		default:
			sendMCPError(sink, req.ID, -32000, "server busy: max concurrency reached")
			return dispatchResponded
		}
		res, errCode, errMsg := func() (map[string]any, int, string) {
			defer func() { <-sess.srv.sem }()
			return mcpCompletionCompleteCached(req.Params, &sess.srv.compCache)
		}()
		if errCode != 0 {
			sendMCPError(sink, req.ID, errCode, errMsg)
			return dispatchResponded
		}
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})

	case "logging/setLevel":
		lvl, errCode, errMsg := parseMCPLogLevel(req.Params)
		if errCode != 0 {
			sendMCPError(sink, req.ID, errCode, errMsg)
			return dispatchResponded
		}
		sess.minLogLevel.Store(lvl)
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})

	default:
		sendMCPError(sink, req.ID, -32601, "method not found: "+req.Method)
	}
	return dispatchResponded
}

func (sess *mcpSession) handleCancel(params json.RawMessage) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return
	}
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return
	}
	key, ok := normalizeRequestID(p.RequestID)
	if !ok {
		return
	}
	sess.inflightMu.Lock()
	entry, found := sess.inflight[key]
	sess.inflightMu.Unlock()
	if found && entry.cancel != nil {
		entry.cancel()
	}
}

func parseProgressToken(meta json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(meta)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var m struct {
		ProgressToken json.RawMessage `json:"progressToken"`
	}
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return nil, false
	}
	tok := bytes.TrimSpace(m.ProgressToken)
	if len(tok) == 0 || bytes.Equal(tok, []byte("null")) {
		return nil, false
	}
	if tok[0] == '"' {
		var s string
		if err := json.Unmarshal(tok, &s); err == nil {
			return append(json.RawMessage(nil), tok...), true
		}
		return nil, false
	}
	// Accept exact integer JSON tokens without losing formatting/precision.
	raw := string(tok)
	start := 0
	if raw[0] == '-' {
		if len(raw) == 1 {
			return nil, false
		}
		start = 1
	}
	for i := start; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return nil, false
		}
	}
	return append(json.RawMessage(nil), tok...), true
}

func (sess *mcpSession) handleToolCall(parentCtx context.Context, id json.RawMessage, params json.RawMessage, sink responseSink) {
	s := sess.srv
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		sendMCPError(sink, id, -32602, "invalid params: expected object with name")
		return
	}
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		sendMCPError(sink, id, -32602, "invalid params: "+err.Error())
		return
	}
	if strings.TrimSpace(p.Name) == "" {
		sendMCPError(sink, id, -32602, "invalid params: missing tool name")
		return
	}
	callArgs := map[string]any{}
	argBytes := bytes.TrimSpace(p.Arguments)
	if len(argBytes) > 0 && !bytes.Equal(argBytes, []byte("null")) {
		if argBytes[0] != '{' {
			sendMCPError(sink, id, -32602, "invalid params: arguments must be an object")
			return
		}
		if err := json.Unmarshal(argBytes, &callArgs); err != nil {
			sendMCPError(sink, id, -32602, "invalid params: malformed arguments: "+err.Error())
			return
		}
	}

	if s.readOnly {
		if isMutatingTool(p.Name) {
			sendMCPError(sink, id, -32602, "tool disabled in --read-only mode")
			return
		}
		if p.Name == "harness2_exp_consolidate" || p.Name == "harness2_exp_auto_link" || p.Name == "harness2_exp_upgrade" {
			if apply, err := mcpBool(callArgs, "apply"); err == nil && apply {
				sendMCPError(sink, id, -32602, "tool disabled in --read-only mode")
				return
			}
		}
	}

	var (
		isPluginTool bool
		pluginName   string
		pluginTool   string
	)
	if strings.HasPrefix(p.Name, "plugin__") {
		parts := strings.SplitN(p.Name, "__", 3)
		if len(parts) != 3 || parts[1] == "" || parts[2] == "" {
			sendMCPError(sink, id, -32602, "unknown tool: "+p.Name)
			return
		}
		if s.reg == nil {
			sendMCPError(sink, id, -32602, "unknown tool: "+p.Name)
			return
		}
		m, ok := s.reg.Get(parts[1])
		if !ok || m.Entry == "" {
			sendMCPError(sink, id, -32602, "unknown tool: "+p.Name)
			return
		}
		isPluginTool = true
		pluginName = parts[1]
		pluginTool = parts[2]
	} else if !isStaticTool(p.Name) && !isExtraTool(p.Name) {
		sendMCPError(sink, id, -32602, "unknown tool: "+p.Name)
		return
	}

	select {
	case s.sem <- struct{}{}:
	default:
		sendMCPError(sink, id, -32000, "server busy: max concurrency reached")
		return
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	key, track := normalizeRequestID(id)
	var gen uint64
	if track {
		gen = sess.nextGen.Add(1)
		sess.inflightMu.Lock()
		sess.inflight[key] = inflightEntry{gen: gen, cancel: cancel}
		sess.inflightMu.Unlock()
	}

	progressToken, hasProgress := parseProgressToken(p.Meta)
	var reportProgress func(progress, total float64, message string)
	if hasProgress {
		reportProgress = func(progress, total float64, message string) {
			params := map[string]any{
				"progressToken": progressToken,
				"progress":      progress,
			}
			if total > 0 {
				params["total"] = total
			}
			if message != "" {
				params["message"] = message
			}
			sink.sendNotification("notifications/progress", params)
		}
	}

	protoVer := sess.protocolVersion()
	extraEnv := mcpExtraEnv{
		profileName: s.profileName,
		httpMode:    s.httpMode,
		readOnly:    s.readOnly,
		notifyToolsChange: func() {
			sink.sendNotification("notifications/tools/list_changed", nil)
		},
		notifyResourcesChange: func() {
			sink.sendNotification("notifications/resources/list_changed", nil)
		},
		reportProgress: reportProgress,
		emitLog: func(level string, data any) {
			sess.emitLog(sink, level, data)
		},
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if f, ok := sink.(interface{ finish() }); ok {
				f.finish()
			}
		}()
		defer func() { <-s.sem }()
		defer cancel()
		if track {
			defer func() {
				sess.inflightMu.Lock()
				if cur, ok := sess.inflight[key]; ok && cur.gen == gen {
					delete(sess.inflight, key)
				}
				sess.inflightMu.Unlock()
			}()
		}

		var (
			text string
			err  error
		)
		if isPluginTool {
			text, err = s.callPluginToolSafe(ctx, pluginName, pluginTool, callArgs)
		} else {
			var handled bool
			text, handled, err = mcpCallExtraSafe(ctx, s.reg, extraEnv, p.Name, callArgs)
			if !handled {
				text, err = callToolSafeWithProgress(ctx, p.Name, callArgs, reportProgress, extraEnv.emitLog)
			}
		}

		if ctx.Err() != nil {
			sess.emitLog(sink, "debug", fmt.Sprintf("tool %s cancelled", p.Name))
			return
		}
		if err != nil {
			sess.emitLog(sink, "error", fmt.Sprintf("tool %s failed: %v", p.Name, err))
			sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": "error: " + err.Error()}},
				"isError": true,
			}})
			return
		}
		result := map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
		}
		if supportsStructuredContent(protoVer) {
			if obj := parseJSONObject(text); obj != nil {
				result["structuredContent"] = obj
			}
		}
		sink.sendResponse(&mcpResponse{JSONRPC: "2.0", ID: id, Result: result})
	}()
}

func listDomainNames() ([]string, bool) {
	domains, err := expStore().ListDomains()
	if err != nil {
		return nil, false
	}
	names := make([]string, 0, len(domains))
	for _, d := range domains {
		names = append(names, strings.ToLower(strings.TrimSpace(d.Domain)))
	}
	slices.Sort(names)
	return names, true
}

func (s *mcpServer) listAllTools() []map[string]any {
	out := append([]map[string]any(nil), tools()...)
	out = append(out, mcpToolsExtra()...)
	if s.reg == nil {
		return out
	}
	var running map[string]bool
	if s.readOnly {
		health := s.reg.Health()
		running = make(map[string]bool, len(health))
		for _, h := range health {
			if h.Running {
				running[h.Name] = true
			}
		}
	}
	for _, m := range s.reg.List() {
		if m.Entry == "" {
			continue
		}
		if s.readOnly && !running[m.Name] {
			continue
		}
		ptools, err := s.reg.Tools(m.Name)
		if err != nil {
			fmt.Fprintf(s.errOut, "warning: listing tools for plugin %q: %v\n", m.Name, err)
			continue
		}
		for _, t := range ptools {
			tname, _ := t["name"].(string)
			if tname == "" {
				continue
			}
			desc, _ := t["description"].(string)
			schema, ok := t["inputSchema"].(map[string]any)
			if !ok || schema == nil {
				schema = map[string]any{"type": "object"}
			}
			entry := map[string]any{
				"name":        "plugin__" + m.Name + "__" + tname,
				"description": desc,
				"inputSchema": schema,
			}
			if ann, ok := t["annotations"].(map[string]any); ok && ann != nil {
				entry["annotations"] = ann
			}
			out = append(out, entry)
		}
	}
	return out
}

func (s *mcpServer) callPluginToolSafe(ctx context.Context, pluginName, toolName string, args map[string]any) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("plugin tool %s/%s panicked: %v", pluginName, toolName, r)
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.reg.CallToolWithTimeout(ctx, pluginName, toolName, args, plugin.MCPRequestTimeout)
}

func negotiateMCPVersion(params json.RawMessage) string {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return defaultMCPVersion
	}
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return defaultMCPVersion
	}
	for _, v := range supportedMCPVersions {
		if p.ProtocolVersion == v {
			return v
		}
	}
	return defaultMCPVersion
}

func normalizeRequestID(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return "s:" + s, true
		}
	}
	return "r:" + string(trimmed), true
}

// isNotification reports whether a message is a JSON-RPC notification: a
// notifications/* method or an omitted id. Explicit "id": null is NOT treated
// as a notification.
func isNotification(id json.RawMessage, method string) bool {
	if strings.HasPrefix(method, "notifications/") {
		return true
	}
	return len(bytes.TrimSpace(id)) == 0
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   any             `json:"error,omitempty"`
}

// callToolSafe and mcpCallExtraSafe keep one failing tool from taking the
// whole MCP session down.
func callToolSafe(ctx context.Context, name string, args map[string]any) (text string, err error) {
	return callToolSafeWithProgress(ctx, name, args, nil, nil)
}

func callToolSafeWithProgress(
	ctx context.Context,
	name string,
	args map[string]any,
	reportProgress func(progress, total float64, message string),
	emitLog func(level string, data any),
) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tool %s panicked: %v", name, r)
		}
	}()
	return callToolWithProgress(ctx, name, args, reportProgress, emitLog)
}

func mcpCallExtraSafe(ctx context.Context, reg *plugin.Registry, env mcpExtraEnv, name string, args map[string]any) (text string, handled bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			handled, err = true, fmt.Errorf("tool %s panicked: %v", name, r)
		}
	}()
	return mcpCallExtra(ctx, reg, env, name, args)
}

func isStaticTool(name string) bool {
	switch name {
	case "harness2_demo", "harness2_tasks", "harness2_version":
		return true
	}
	return false
}

func tools() []map[string]any {
	return []map[string]any{
		{
			"name":        "harness2_demo",
			"description": "Run the deterministic local demo of the Harness² recursion workflow (no model credentials needed).",
			"annotations": toolAnnotations("Run Local Demo", false, false, false, false),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"output": map[string]any{"type": "string", "description": "output directory"},
					"k":      map[string]any{"type": "integer", "minimum": 1, "maximum": 10, "description": "recursion scale k (1..10)"},
					"mode":   map[string]any{"type": "string", "enum": []string{"both", "parallel", "sequential"}},
				},
			},
		},
		{
			"name":        "harness2_tasks",
			"description": "List the demo tasks and their domain.",
			"annotations": toolAnnotations("List Demo Tasks", true, false, true, false),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "harness2_version",
			"description": "Return the harness2 build version.",
			"annotations": toolAnnotations("Get Version", true, false, true, false),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

func resolveAuditPath(path string) (string, error) {
	return resolveAllowedPath(path, true)
}

func resolveDemoOutput(output string) (string, error) {
	return resolveAllowedPath(output, false)
}

func resolveAllowedPath(output string, allowEqual bool) (string, error) {
	if strings.ContainsRune(output, 0) {
		return "", fmt.Errorf("output path contains null byte")
	}
	base := config.Root()
	if base == "" {
		var err error
		base, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("cannot determine base directory: %w", err)
		}
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}

	if filepath.VolumeName(output) != "" && !filepath.IsAbs(output) {
		return "", fmt.Errorf("output path %q is not allowed", output)
	}

	if filepath.IsAbs(output) {
		absTarget := filepath.Clean(output)
		allowed := []string{absBase, os.TempDir()}
		if cwd, err := os.Getwd(); err == nil {
			allowed = append(allowed, cwd)
		}
		for _, root := range allowed {
			if isWithinDirMode(root, absTarget, allowEqual) {
				return absTarget, nil
			}
		}
		return "", fmt.Errorf("output path %q is outside allowed roots (workspace, cwd, temp dir)", output)
	}

	absTarget, err := filepath.Abs(filepath.Join(absBase, filepath.FromSlash(output)))
	if err != nil {
		return "", err
	}
	if !isWithinDirMode(absBase, absTarget, allowEqual) {
		return "", fmt.Errorf("output path %q escapes base directory %q", output, absBase)
	}
	return absTarget, nil
}

func isWithinDir(base, target string) bool {
	return isWithinDirMode(base, target, false)
}

func isWithinDirMode(base, target string, allowEqual bool) bool {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || filepath.IsAbs(rel) || (!allowEqual && rel == ".") || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return false
	}
	realTarget, err := evalExistingSymlinks(absTarget)
	if err != nil {
		return false
	}
	realRel, err := filepath.Rel(realBase, realTarget)
	if err != nil || filepath.IsAbs(realRel) || (!allowEqual && realRel == ".") || realRel == ".." || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}

func evalExistingSymlinks(p string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	} else if _, lerr := os.Lstat(p); lerr == nil {
		return "", err
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return "", lerr
	}
	cur := p
	var suffix []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		cur = parent
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			parts := append([]string{resolved}, suffix...)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", err
		} else if !errors.Is(lerr, os.ErrNotExist) {
			return "", lerr
		}
	}
}

func callTool(ctx context.Context, name string, args map[string]any) (string, error) {
	return callToolWithProgress(ctx, name, args, nil, nil)
}

func callToolWithProgress(
	ctx context.Context,
	name string,
	args map[string]any,
	reportProgress func(progress, total float64, message string),
	emitLog func(level string, data any),
) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch name {
	case "harness2_version":
		return fmt.Sprintf("harness2 %s (native go)", version), nil
	case "harness2_tasks":
		// Pure read: listing tasks must not lay down runs/demo in whatever
		// working directory the MCP client happened to start us in.
		out, err := json.MarshalIndent(map[string]any{
			"tasks":  []string{"ledger-1", "ledger-2"},
			"domain": "accounting",
		}, "", "  ")
		if err != nil {
			return "", err
		}
		return string(out), nil
	case "harness2_demo":
		output, err := mcpStr(args, "output", "runs/demo")
		if err != nil {
			return "", err
		}
		k, err := mcpIntStrict(args, "k", 2, 1, 10)
		if err != nil {
			return "", err
		}
		mode, err := mcpStr(args, "mode", "both")
		if err != nil {
			return "", err
		}
		var modes []string
		switch mode {
		case "both":
			modes = []string{"agg", "seq"}
		case "parallel", "agg":
			modes = []string{"agg"}
		case "sequential", "seq":
			modes = []string{"seq"}
		default:
			return "", fmt.Errorf("unknown mode %q; expected both, parallel or sequential", mode)
		}
		root, err := resolveDemoOutput(output)
		if err != nil {
			return "", err
		}
		if reportProgress != nil {
			reportProgress(0, 2, "starting local demo")
		}
		if emitLog != nil {
			emitLog("info", fmt.Sprintf("starting local demo (k=%d, mode=%s)", k, mode))
		}
		adapter, err := demo.New(root)
		if err != nil {
			return "", err
		}
		prop := demo.NewProposer(adapter.Spec().Channels["proposer"])
		libRoot := filepath.Join(root, "library", fmt.Sprintf("k%d", k))
		if reportProgress != nil {
			reportProgress(1, 2, "running accounting domain")
		}
		result := schedule.RunDomain("accounting", adapter.Tasks("all"), k, adapter, prop, adapter.Spec().RunsRoot, libRoot, modes, nil, "", nil, "finals")
		result["execution_count"] = adapter.ExecutionCount
		result["editor_calls"] = len(prop.Calls)
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return "", err
		}
		report := filepath.Join(root, "demo.json")
		if err := os.WriteFile(report, append(data, '\n'), 0o644); err != nil {
			return "", fmt.Errorf("writing demo report %s: %w", report, err)
		}
		if reportProgress != nil {
			reportProgress(2, 2, "demo complete")
		}
		if emitLog != nil {
			emitLog("info", fmt.Sprintf("local demo complete (k=%d, mode=%s)", k, mode))
		}
		if failed, _ := result["failed"].(int); failed > 0 {
			return "", fmt.Errorf("local demo: %d task(s) failed; see %s", failed, report)
		}
		return string(data), nil
	}
	return "", fmt.Errorf("unknown tool %q", name)
}
