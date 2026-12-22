// A minimal external harness2 plugin: an MCP server (JSON-RPC 2.0 over stdio)
// that counts words. Build it and point a plugin.json at the binary.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

var supportedProtocolVersions = map[string]bool{
	"2025-06-18": true,
	"2025-03-26": true,
	"2024-11-05": true,
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func writeJSON(out *bufio.Writer, v any) {
	data, _ := json.Marshal(v)
	_, _ = out.Write(data)
	_ = out.WriteByte('\n')
	_ = out.Flush()
}

func writeError(out *bufio.Writer, id json.RawMessage, code int, message string) {
	writeJSON(out, map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 1024*1024), 8*1024*1024)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			writeError(out, json.RawMessage("null"), -32700, "Parse error")
			continue
		}

		// Silently ignore notifications and harness2/hook events.
		if strings.HasPrefix(req.Method, "notifications/") || req.Method == "harness2/hook" {
			continue
		}

		// Any message with a missing/empty id is a notification (do not drop explicit "id": null).
		trimmedID := strings.TrimSpace(string(req.ID))
		if trimmedID == "" {
			continue
		}

		var result any
		switch req.Method {
		case "initialize":
			proto := "2024-11-05"
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) == nil {
				if supportedProtocolVersions[p.ProtocolVersion] {
					proto = p.ProtocolVersion
				}
			}
			result = map[string]any{
				"protocolVersion": proto,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "wordcount", "version": "0.1.0"},
			}
		case "ping":
			result = map[string]any{}
		case "resources/list":
			result = map[string]any{"resources": []any{}}
		case "prompts/list":
			result = map[string]any{"prompts": []any{}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{
				"name":        "wordcount",
				"description": "Count words in the given text.",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
				},
			}}}
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				writeError(out, req.ID, -32602, "invalid params: "+err.Error())
				continue
			}
			if p.Name != "wordcount" {
				writeError(out, req.ID, -32602, "unknown tool "+p.Name)
				continue
			}
			text, _ := p.Arguments["text"].(string)
			n := len(strings.Fields(text))
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("%d", n)}}}
		default:
			writeError(out, req.ID, -32601, "method not found: "+req.Method)
			continue
		}

		writeJSON(out, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
}
