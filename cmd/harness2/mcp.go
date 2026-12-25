package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"harness2/internal/config"
	"harness2/internal/demo"
	"harness2/internal/plugin"
	"harness2/internal/schedule"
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
}

func defaultMCPConfig() mcpConfig {
	return mcpConfig{
		maxConcurrency: defaultMCPMaxConcurrency,
	}
}

// cmdMCP runs a stdio MCP server (JSON-RPC 2.0, newline-delimited) exposing the
// operator surface and dynamically hosted external plugin tools.
func cmdMCP(args []string) int {
	cfg, err := parseMCPConfig(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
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
		default:
			return cfg, fmt.Errorf("unknown flag or argument %q (usage: harness2 mcp [--profile NAME] [--max-concurrency N] [--read-only])", arg)
		}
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

type mcpServer struct {
	reg               *plugin.Registry
	errOut            io.Writer
	profileName       string
	readOnly          bool
	sem               chan struct{}
	negotiatedVersion atomic.Value

	writeMu sync.Mutex
	out     *bufio.Writer

	wg         sync.WaitGroup
	inflightMu sync.Mutex
	nextGen    atomic.Uint64
	inflight   map[string]inflightEntry
}

func (s *mcpServer) protocolVersion() string {
	if v, ok := s.negotiatedVersion.Load().(string); ok && v != "" {
		return v
	}
	return defaultMCPVersion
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
	maxConc := cfg.maxConcurrency
	if maxConc < minMCPMaxConcurrency || maxConc > maxMCPMaxConcurrencyLimit {
		maxConc = defaultMCPMaxConcurrency
	}
	srv := &mcpServer{
		reg:         reg,
		errOut:      errOut,
		profileName: cfg.profileName,
		readOnly:    cfg.readOnly,
		sem:         make(chan struct{}, maxConc),
		out:         bufio.NewWriter(out),
		inflight:    map[string]inflightEntry{},
	}
	srv.negotiatedVersion.Store(defaultMCPVersion)

	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)

	exitCode := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		srv.handleLine(line)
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

func (s *mcpServer) writeJSONLine(v any, label string) {
	data, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintf(s.errOut, "error: marshaling MCP %s: %v\n", label, err)
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.out.Write(data); err != nil {
		fmt.Fprintf(s.errOut, "error: writing MCP %s: %v\n", label, err)
		return
	}
	if err := s.out.WriteByte('\n'); err != nil {
		fmt.Fprintf(s.errOut, "error: writing MCP newline: %v\n", err)
		return
	}
	if err := s.out.Flush(); err != nil {
		fmt.Fprintf(s.errOut, "error: flushing MCP %s: %v\n", label, err)
	}
}

func (s *mcpServer) writeResponse(resp *mcpResponse) {
	if resp == nil {
		return
	}
	s.writeJSONLine(resp, "response")
}

func (s *mcpServer) writeNotification(method string, params any) {
	if strings.TrimSpace(method) == "" {
		return
	}
	s.writeJSONLine(&mcpNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}, "notification")
}

func (s *mcpServer) writeError(id json.RawMessage, code int, msg string) {
	if len(bytes.TrimSpace(id)) == 0 {
		id = json.RawMessage("null")
	}
	s.writeResponse(&mcpResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

func (s *mcpServer) handleLine(line []byte) {
	if !json.Valid(line) {
		s.writeError(json.RawMessage("null"), -32700, "parse error: invalid JSON")
		return
	}
	if line[0] != '{' {
		s.writeError(json.RawMessage("null"), -32600, "invalid request: expected JSON object")
		return
	}

	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeError(json.RawMessage("null"), -32600, "invalid request: "+err.Error())
		return
	}

	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		s.writeError(req.ID, -32600, "invalid request: jsonrpc must be \"2.0\" and method must be non-empty")
		return
	}

	if isNotification(req.ID, req.Method) {
		if req.Method == "notifications/cancelled" {
			s.handleCancel(req.Params)
		}
		return
	}

	switch req.Method {
	case "initialize":
		ver := negotiateMCPVersion(req.Params)
		s.negotiatedVersion.Store(ver)
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"protocolVersion": ver,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": true},
				"prompts":   map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false},
			},
			"serverInfo":   map[string]any{"name": "harness2", "version": version},
			"instructions": "harness2: recursive agent harnessing (21 built-in tools, MCP 2025-11-25). Experience Library (hybrid BM25F+Trigram RRF+ACT-R search with stem/synonym/graph spreading, compact: true, budget_chars, supersedes, auto_link, feedback/merge/consolidate): harness2_exp_search, harness2_exp_get, harness2_exp_add, harness2_exp_list, harness2_exp_stats, harness2_exp_feedback, harness2_exp_merge, harness2_exp_consolidate, harness2_exp_forget. Harness Auditor: harness2_audit_harness. Plugin Host: harness2_plugin_list, harness2_plugin_call, harness2_plugin_doctor, harness2_plugin_reload, and dynamic plugin__<plugin>__<tool> tools. Core/benchmarks: harness2_version, harness2_demo, harness2_tasks, harness2_check, harness2_run, harness2_judge, harness2_report. MCP prompts: harness2_recall, harness2_distill, harness2_evolve. MCP resources: harness2://experience/index, harness2://experience/stats, harness2://experience/{domain}, harness2://plugins.",
		}})

	case "tools/list":
		s.writeResponse(&mcpResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": s.listAllTools()},
		})

	case "tools/call":
		s.handleToolCall(req.ID, req.Params)

	case "ping":
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})

	case "resources/list":
		res, errCode, errMsg := mcpResourcesList()
		if errCode != 0 {
			s.writeError(req.ID, errCode, errMsg)
			return
		}
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})

	case "resources/templates/list":
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resourceTemplates": mcpResourceTemplatesList()}})

	case "resources/read":
		res, errCode, errMsg := mcpResourcesRead(s.reg, req.Params)
		if errCode != 0 {
			s.writeError(req.ID, errCode, errMsg)
			return
		}
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})

	case "prompts/list":
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"prompts": mcpPromptsList()}})

	case "prompts/get":
		res, errCode, errMsg := mcpPromptsGet(req.Params)
		if errCode != 0 {
			s.writeError(req.ID, errCode, errMsg)
			return
		}
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: res})

	default:
		s.writeError(req.ID, -32601, "method not found: "+req.Method)
	}
}

func (s *mcpServer) handleCancel(params json.RawMessage) {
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
	s.inflightMu.Lock()
	entry, found := s.inflight[key]
	s.inflightMu.Unlock()
	if found && entry.cancel != nil {
		entry.cancel()
	}
}

func (s *mcpServer) handleToolCall(id json.RawMessage, params json.RawMessage) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		s.writeError(id, -32602, "invalid params: expected object with name")
		return
	}
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(trimmed, &p); err != nil {
		s.writeError(id, -32602, "invalid params: "+err.Error())
		return
	}
	if strings.TrimSpace(p.Name) == "" {
		s.writeError(id, -32602, "invalid params: missing tool name")
		return
	}
	callArgs := map[string]any{}
	argBytes := bytes.TrimSpace(p.Arguments)
	if len(argBytes) > 0 && !bytes.Equal(argBytes, []byte("null")) {
		if argBytes[0] != '{' {
			s.writeError(id, -32602, "invalid params: arguments must be an object")
			return
		}
		if err := json.Unmarshal(argBytes, &callArgs); err != nil {
			s.writeError(id, -32602, "invalid params: malformed arguments: "+err.Error())
			return
		}
	}

	if s.readOnly {
		if isMutatingTool(p.Name) {
			s.writeError(id, -32602, "tool disabled in --read-only mode")
			return
		}
		if p.Name == "harness2_exp_consolidate" {
			if apply, err := mcpBool(callArgs, "apply"); err == nil && apply {
				s.writeError(id, -32602, "tool disabled in --read-only mode")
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
			s.writeError(id, -32602, "unknown tool: "+p.Name)
			return
		}
		if s.reg == nil {
			s.writeError(id, -32602, "unknown tool: "+p.Name)
			return
		}
		m, ok := s.reg.Get(parts[1])
		if !ok || m.Entry == "" {
			s.writeError(id, -32602, "unknown tool: "+p.Name)
			return
		}
		isPluginTool = true
		pluginName = parts[1]
		pluginTool = parts[2]
	} else if !isStaticTool(p.Name) && !isExtraTool(p.Name) {
		s.writeError(id, -32602, "unknown tool: "+p.Name)
		return
	}

	select {
	case s.sem <- struct{}{}:
	default:
		s.writeError(id, -32000, "server busy: max concurrency reached")
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	key, track := normalizeRequestID(id)
	var gen uint64
	if track {
		gen = s.nextGen.Add(1)
		s.inflightMu.Lock()
		s.inflight[key] = inflightEntry{gen: gen, cancel: cancel}
		s.inflightMu.Unlock()
	}

	protoVer := s.protocolVersion()
	extraEnv := mcpExtraEnv{
		profileName: s.profileName,
		notifyToolsChange: func() {
			s.writeNotification("notifications/tools/list_changed", nil)
		},
	}

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() { <-s.sem }()
		defer cancel()
		if track {
			defer func() {
				s.inflightMu.Lock()
				if cur, ok := s.inflight[key]; ok && cur.gen == gen {
					delete(s.inflight, key)
				}
				s.inflightMu.Unlock()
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
				text, err = callToolSafe(ctx, p.Name, callArgs)
			}
		}

		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{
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
		s.writeResponse(&mcpResponse{JSONRPC: "2.0", ID: id, Result: result})
	}()
}

func (s *mcpServer) listAllTools() []map[string]any {
	out := append([]map[string]any(nil), tools()...)
	out = append(out, mcpToolsExtra()...)
	if s.reg == nil {
		return out
	}
	for _, m := range s.reg.List() {
		if m.Entry == "" {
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
	return s.reg.CallTool(pluginName, toolName, args)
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
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tool %s panicked: %v", name, r)
		}
	}()
	return callTool(ctx, name, args)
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

func resolveDemoOutput(output string) (string, error) {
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
			if isWithinDir(root, absTarget) {
				return absTarget, nil
			}
		}
		return "", fmt.Errorf("output path %q is outside allowed roots (workspace, cwd, temp dir)", output)
	}

	absTarget, err := filepath.Abs(filepath.Join(absBase, filepath.FromSlash(output)))
	if err != nil {
		return "", err
	}
	if !isWithinDir(absBase, absTarget) {
		return "", fmt.Errorf("output path %q escapes base directory %q", output, absBase)
	}
	return absTarget, nil
}

func isWithinDir(base, target string) bool {
	absBase, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || filepath.IsAbs(rel) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	if realBase, err := filepath.EvalSymlinks(absBase); err == nil {
		if realTarget, err := evalExistingSymlinks(absTarget); err == nil {
			realRel, err := filepath.Rel(realBase, realTarget)
			if err != nil || filepath.IsAbs(realRel) || realRel == "." || realRel == ".." || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) {
				return false
			}
		}
	}
	return true
}

func evalExistingSymlinks(p string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved, nil
	}
	cur := p
	var suffix []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, os.ErrNotExist
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, suffix...)
			return filepath.Join(parts...), nil
		}
	}
}

func callTool(ctx context.Context, name string, args map[string]any) (string, error) {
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
		adapter, err := demo.New(root)
		if err != nil {
			return "", err
		}
		prop := demo.NewProposer(adapter.Spec().Channels["proposer"])
		libRoot := filepath.Join(root, "library", fmt.Sprintf("k%d", k))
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
		if failed, _ := result["failed"].(int); failed > 0 {
			return "", fmt.Errorf("local demo: %d task(s) failed; see %s", failed, report)
		}
		return string(data), nil
	}
	return "", fmt.Errorf("unknown tool %q", name)
}
