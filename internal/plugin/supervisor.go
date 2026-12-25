package plugin

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Configurable supervisor settings. Tests may lower them and restore their
// previous values afterward.
var (
	ToolsCacheTTL          = 30 * time.Second
	RestartBackoffBase     = 250 * time.Millisecond
	RestartBackoffMax      = 15 * time.Second
	RestartStabilityWindow = 5 * time.Second
)

// PluginHealth reports runtime supervision state for one registered plugin.
type PluginHealth struct {
	Name        string `json:"name"`
	External    bool   `json:"external"`
	Running     bool   `json:"running"`
	Alive       bool   `json:"alive"`
	Restarts    int    `json:"restarts"`
	FailCount   int    `json:"fail_count"`
	CachedTools int    `json:"cached_tools"`
	LastError   string `json:"last_error,omitempty"`
}

func restartBackoff(failCount int) time.Duration {
	if failCount <= 0 {
		return 0
	}
	base := RestartBackoffBase
	maxBackoff := RestartBackoffMax
	if base <= 0 || maxBackoff <= 0 {
		return 0
	}
	if base >= maxBackoff {
		return maxBackoff
	}
	if failCount == 1 {
		return base
	}
	d := base
	for i := 1; i < failCount; i++ {
		if d >= maxBackoff/2 {
			return maxBackoff
		}
		d *= 2
	}
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}

func deepCloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return map[string]any(nil)
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = deepCloneValue(val)
		}
		return out
	case []any:
		if x == nil {
			return []any(nil)
		}
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = deepCloneValue(val)
		}
		return out
	case []map[string]any:
		return deepCloneToolList(x)
	case []string:
		if x == nil {
			return []string(nil)
		}
		out := make([]string, len(x))
		copy(out, x)
		return out
	default:
		return v
	}
}

func deepCloneToolList(src []map[string]any) []map[string]any {
	if src == nil {
		return nil
	}
	out := make([]map[string]any, len(src))
	for i, m := range src {
		if m == nil {
			continue
		}
		out[i] = deepCloneValue(m).(map[string]any)
	}
	return out
}

func (l *loaded) invalidateToolsCache() {
	l.toolsMu.Lock()
	l.cachedTools = nil
	l.toolsCachedAt = time.Time{}
	l.toolsGen++
	l.toolsMu.Unlock()
}

func (l *loaded) toolsGeneration() uint64 {
	l.toolsMu.Lock()
	gen := l.toolsGen
	l.toolsMu.Unlock()
	return gen
}

func (l *loaded) getCachedTools() ([]map[string]any, bool) {
	ttl := ToolsCacheTTL
	if ttl <= 0 {
		return nil, false
	}
	l.toolsMu.Lock()
	defer l.toolsMu.Unlock()
	if l.cachedTools == nil || time.Since(l.toolsCachedAt) >= ttl {
		return nil, false
	}
	return deepCloneToolList(l.cachedTools), true
}

func (l *loaded) setCachedToolsIfGen(tools []map[string]any, gen uint64) {
	l.toolsMu.Lock()
	if l.toolsGen == gen {
		l.cachedTools = deepCloneToolList(tools)
		l.toolsCachedAt = time.Now()
	}
	l.toolsMu.Unlock()
}

func (l *loaded) cachedToolsCount() int {
	ttl := ToolsCacheTTL
	if ttl <= 0 {
		return 0
	}
	l.toolsMu.Lock()
	defer l.toolsMu.Unlock()
	if l.cachedTools == nil || time.Since(l.toolsCachedAt) >= ttl {
		return 0
	}
	return len(l.cachedTools)
}

func (l *loaded) recordStartFailure(err error) {
	l.failCount++
	l.startErr = err
	l.startErrAt = time.Now()
	l.backoffUntil = l.startErrAt.Add(restartBackoff(l.failCount))
}

func (l *loaded) recordDeadClientLocked(c *MCPClient) {
	c.setOnToolsChanged(nil)
	uptime := time.Duration(0)
	if !l.startedAt.IsZero() {
		uptime = time.Since(l.startedAt)
	}
	l.client = nil
	l.startedAt = time.Time{}
	l.invalidateToolsCache()
	l.restarts++
	if uptime < RestartStabilityWindow {
		l.failCount++
		now := time.Now()
		l.startErr = fmt.Errorf("plugin %q exited after %s", l.manifest.Name, uptime.Round(time.Millisecond))
		l.startErrAt = now
		l.backoffUntil = now.Add(restartBackoff(l.failCount))
	} else {
		l.failCount = 0
		l.startErr = nil
		l.startErrAt = time.Time{}
		l.backoffUntil = time.Time{}
	}
}

func (l *loaded) clearDeadClient(c *MCPClient) bool {
	if c == nil || c.Alive() {
		return false
	}
	l.startMu.Lock()
	if l.closed || l.client != c {
		l.startMu.Unlock()
		return false
	}
	l.recordDeadClientLocked(c)
	l.startMu.Unlock()
	_ = c.Close()
	return true
}

func (c *MCPClient) setOnToolsChanged(fn func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onToolsChanged = fn
	c.mu.Unlock()
}

func (c *MCPClient) readerError() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	err := c.readerErr
	c.mu.Unlock()
	return err
}

// Alive reports whether the client process is still open and its stdout reader
// loop has not exited or errored.
func (c *MCPClient) Alive() bool {
	if c == nil || c.closed.Load() {
		return false
	}
	if c.readerDone != nil {
		select {
		case <-c.readerDone:
			return false
		default:
		}
	}
	return c.readerError() == nil
}

// Ping sends an MCP "ping" request with the given timeout. When timeout <= 0,
// MCPNotifyTimeout is used.
func (c *MCPClient) Ping(timeout time.Duration) error {
	if c == nil {
		return errors.New("plugin client is nil")
	}
	if timeout <= 0 {
		timeout = MCPNotifyTimeout
	}
	_, err := c.requestObjectCtx(context.Background(), "ping", nil, timeout)
	return err
}

// ListToolsWithTimeout asks the plugin for its tool list, honoring both ctx
// cancellation and timeout.
func (c *MCPClient) ListToolsWithTimeout(ctx context.Context, timeout time.Duration) ([]map[string]any, error) {
	if c == nil {
		return nil, errors.New("plugin client is nil")
	}
	res, err := c.requestObjectCtx(ctx, "tools/list", map[string]any{}, timeout)
	if err != nil {
		return nil, err
	}
	raw, _ := res["tools"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, t := range raw {
		if m, ok := t.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// CallToolWithTimeout invokes one tool on the plugin, honoring both ctx
// cancellation and timeout.
func (c *MCPClient) CallToolWithTimeout(ctx context.Context, tool string, args map[string]any, timeout time.Duration) (string, error) {
	if c == nil {
		return "", errors.New("plugin client is nil")
	}
	res, err := c.requestObjectCtx(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, timeout)
	if err != nil {
		return "", err
	}
	content, _ := res["content"].([]any)
	var parts []string
	for _, item := range content {
		if m, ok := item.(map[string]any); ok {
			if text, ok := m["text"].(string); ok {
				parts = append(parts, text)
			}
		}
	}
	text := strings.Join(parts, "\n")
	if isErr, _ := res["isError"].(bool); isErr {
		return "", fmt.Errorf("tool %s failed: %s", tool, text)
	}
	return text, nil
}

// CallToolWithTimeout invokes a tool on an external plugin with explicit context
// and timeout control. If the child was dead before the call, ensureStarted
// restarts it lazily. If the child dies during the call, the call error is
// returned without retrying (tool calls may not be idempotent), and the dead
// client is cleared and reaped so the next call restarts cleanly.
func (r *Registry) CallToolWithTimeout(ctx context.Context, name, tool string, args map[string]any, timeout time.Duration) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.RLock()
	l, ok := r.plugins[name]
	r.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("no plugin %q", name)
	}
	if !l.external {
		return "", fmt.Errorf("plugin %q is builtin; it has no MCP tools", name)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	client, err := l.ensureStarted()
	if err != nil {
		return "", err
	}
	out, err := client.CallToolWithTimeout(ctx, tool, args, timeout)
	if err != nil && ctx.Err() == nil && !client.Alive() {
		l.clearDeadClient(client)
	}
	return out, err
}

// Health returns runtime supervision snapshots for every registered plugin,
// sorted by name, without spawning any subprocesses.
func (r *Registry) Health() []PluginHealth {
	r.mu.RLock()
	items := make([]*loaded, 0, len(r.plugins))
	for _, l := range r.plugins {
		items = append(items, l)
	}
	r.mu.RUnlock()

	out := make([]PluginHealth, 0, len(items))
	for _, l := range items {
		h := PluginHealth{
			Name:     l.manifest.Name,
			External: l.external,
		}
		if l.external {
			l.startMu.Lock()
			client := l.client
			if client != nil && client.Alive() && !l.startedAt.IsZero() && time.Since(l.startedAt) >= RestartStabilityWindow {
				l.failCount = 0
				l.backoffUntil = time.Time{}
			}
			h.Restarts = l.restarts
			h.FailCount = l.failCount
			if l.startErr != nil {
				h.LastError = l.startErr.Error()
			}
			l.startMu.Unlock()

			h.Running = client != nil
			h.Alive = client != nil && client.Alive()
			if h.LastError == "" && client != nil {
				if rerr := client.readerError(); rerr != nil {
					h.LastError = rerr.Error()
				}
			}
			h.CachedTools = l.cachedToolsCount()
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// InvalidateToolsCache clears cached tools/list results for the named plugin,
// or for all registered plugins when name is empty.
func (r *Registry) InvalidateToolsCache(name string) {
	r.mu.RLock()
	if name != "" {
		l := r.plugins[name]
		r.mu.RUnlock()
		if l != nil {
			l.invalidateToolsCache()
		}
		return
	}
	items := make([]*loaded, 0, len(r.plugins))
	for _, l := range r.plugins {
		items = append(items, l)
	}
	r.mu.RUnlock()
	for _, l := range items {
		l.invalidateToolsCache()
	}
}
