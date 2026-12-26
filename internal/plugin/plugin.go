// Package plugin implements an "everything is a plugin" layer for the native
// Go port of Harness², modelled on the Cordis kernel that DeepSeek Harness is
// built on.
//
// The idea is the same: nothing is hard-coded into a main loop. A capability is
// a plugin that declares a manifest, registers what it does through Apply(ctx),
// and cleans up when unloaded (Dispose). A plugin can be:
//
//   - builtin: registered in code (see Register), or
//   - external: a directory with a plugin.json manifest whose entry is an MCP
//     server (JSON-RPC 2.0 over stdio). The harness is the client, so any MCP
//     server is already a harness2 plugin.
//
// Profiles and bundles mirror dsh: a profile is a named composition of plugins
// plus config; a bundle is a manifest that names the plugins it stacks.
package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// Kind is what a plugin provides.
type Kind string

const (
	KindTool      Kind = "tool"
	KindProposer  Kind = "proposer"
	KindSubstrate Kind = "substrate"
	KindBenchmark Kind = "benchmark"
	KindJudge     Kind = "judge"
	KindHook      Kind = "hook"
)

// Default timeouts for MCP JSON-RPC calls. Tests may override them to run
// faster; callers should restore the previous values after modifying.
var (
	MCPInitTimeout     = 15 * time.Second
	MCPRequestTimeout  = 60 * time.Second
	MCPNotifyTimeout   = 5 * time.Second
	CloseReaderTimeout = 2 * time.Second
)

const (
	maxStderrBytes = 8 * 1024
	maxPendingRPC  = 256
)

var (
	defaultBusMu sync.RWMutex
	defaultBus   *HookBus
)

// SetDefaultBus installs the process-wide default HookBus used by EmitDefault.
// Passing nil clears it.
func SetDefaultBus(b *HookBus) {
	defaultBusMu.Lock()
	defaultBus = b
	defaultBusMu.Unlock()
}

// EmitDefault emits an event on the default HookBus if one has been installed.
// When no default bus is set, it is a no-op returning nil.
func EmitDefault(event string, payload map[string]any) error {
	defaultBusMu.RLock()
	b := defaultBus
	defaultBusMu.RUnlock()
	if b == nil {
		return nil
	}
	return b.Emit(event, payload)
}

func stripUTF8BOM(data []byte) []byte {
	return bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
}

// Manifest is the dsh.bundle-style descriptor: what a plugin is, how to start
// it, and what it subscribes to.
type Manifest struct {
	Name        string         `json:"name"`
	Version     string         `json:"version,omitempty"`
	Description string         `json:"description,omitempty"`
	Kind        Kind           `json:"kind"`
	Entry       string         `json:"entry,omitempty"`
	Args        []string       `json:"args,omitempty"`
	Config      map[string]any `json:"config,omitempty"`
	Hooks       []string       `json:"hooks,omitempty"`
	Dir         string         `json:"-"`
}

// Context is what Apply receives: the plugin's own config, the hook bus, and a
// logger. It is the Go equivalent of Cordis's ctx.
type Context struct {
	Name   string
	Config map[string]any
	Hooks  *HookBus
	Log    func(format string, args ...any)
}

// Plugin is one unit of capability. Apply registers side effects; Dispose
// reverses them (Cordis's reversible side effects).
type Plugin interface {
	Apply(ctx *Context) error
	Dispose() error
}

// FuncPlugin adapts a function pair to Plugin.
type FuncPlugin struct {
	ApplyFn   func(ctx *Context) error
	DisposeFn func() error
}

// Apply runs the plugin's registration.
func (f *FuncPlugin) Apply(ctx *Context) error {
	if f.ApplyFn == nil {
		return nil
	}
	return f.ApplyFn(ctx)
}

// Dispose reverses the plugin's registration.
func (f *FuncPlugin) Dispose() error {
	if f.DisposeFn == nil {
		return nil
	}
	return f.DisposeFn()
}

// HookBus is a tiny event bus. A plugin subscribes to a named event and gets
// called when the harness emits it. Handlers run in registration order and a
// handler error or panic is collected, not fatal.
type HookBus struct {
	mu       sync.RWMutex
	handlers map[string][]hookHandler
}

type hookHandler struct {
	plugin string
	fn     func(payload map[string]any) error
}

// NewHookBus builds an empty bus.
func NewHookBus() *HookBus {
	return &HookBus{handlers: map[string][]hookHandler{}}
}

// On subscribes a handler to one event.
func (b *HookBus) On(event, pluginName string, fn func(payload map[string]any) error) {
	if fn == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[event] = append(b.handlers[event], hookHandler{plugin: pluginName, fn: fn})
}

// Off removes all handlers registered by pluginName for a single event.
func (b *HookBus) Off(event, pluginName string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	hs := b.handlers[event]
	if len(hs) == 0 {
		return
	}
	kept := hs[:0]
	for _, h := range hs {
		if h.plugin != pluginName {
			kept = append(kept, h)
		}
	}
	if len(kept) == 0 {
		delete(b.handlers, event)
		return
	}
	b.handlers[event] = kept
}

// OffPlugin removes all handlers registered by pluginName across every event.
func (b *HookBus) OffPlugin(pluginName string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ev, hs := range b.handlers {
		kept := hs[:0]
		for _, h := range hs {
			if h.plugin != pluginName {
				kept = append(kept, h)
			}
		}
		if len(kept) == 0 {
			delete(b.handlers, ev)
		} else {
			b.handlers[ev] = kept
		}
	}
}

func callHookHandler(fn func(payload map[string]any) error, payload map[string]any) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("panic: %v", rec)
		}
	}()
	return fn(payload)
}

// Emit calls every handler for an event and returns the errors joined.
// Panics inside handlers are recovered and reported as errors.
func (b *HookBus) Emit(event string, payload map[string]any) error {
	b.mu.RLock()
	hs := append([]hookHandler(nil), b.handlers[event]...)
	b.mu.RUnlock()
	var errs []string
	for _, h := range hs {
		if err := callHookHandler(h.fn, payload); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", h.plugin, err))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Events the harness emits. External plugins can subscribe by naming them in
// their manifest's "hooks" list; the harness forwards them as MCP notifications.
const (
	EventBeforeTask     = "before_task"
	EventAfterTask      = "after_task"
	EventAfterRollout   = "after_rollout"
	EventAfterSelection = "after_selection"
	EventBeforePropose  = "before_propose"
	EventAfterPropose   = "after_propose"
)

// Registry holds every loaded plugin.
type Registry struct {
	mu      sync.RWMutex
	plugins map[string]*loaded
	order   []string
	bus     *HookBus
}

type loaded struct {
	manifest Manifest
	plugin   Plugin
	external bool
	env      map[string]string

	startMu      sync.Mutex
	client       *MCPClient // non-nil once an external MCP plugin has started
	startedAt    time.Time
	closed       bool
	startErr     error
	startErrAt   time.Time
	backoffUntil time.Time
	failCount    int
	restarts     int

	toolsMu       sync.Mutex
	cachedTools   []map[string]any
	toolsCachedAt time.Time
	toolsGen      uint64
}

func (l *loaded) ensureStarted() (*MCPClient, error) {
	l.startMu.Lock()
	defer l.startMu.Unlock()
	if l.closed {
		return nil, fmt.Errorf("plugin %q is closed", l.manifest.Name)
	}
	var deadClient *MCPClient
	if l.client != nil {
		if l.client.Alive() {
			if !l.startedAt.IsZero() && time.Since(l.startedAt) >= RestartStabilityWindow {
				l.failCount = 0
				l.backoffUntil = time.Time{}
			}
			return l.client, nil
		}
		deadClient = l.client
		l.recordDeadClientLocked(deadClient)
	}
	if l.startErr != nil && time.Now().Before(l.backoffUntil) {
		if deadClient != nil {
			_ = deadClient.Close()
		}
		return nil, l.startErr
	}
	if deadClient != nil {
		_ = deadClient.Close()
	}
	if l.manifest.Entry == "" {
		return nil, errors.New("external plugin needs an entry command")
	}
	entry, err := resolveEntry(l.manifest)
	if err != nil {
		l.recordStartFailure(err)
		return nil, err
	}
	client, err := startMCPClientWithOptions(entry, l.manifest.Args, l.manifest.Dir, l.manifest.Config, l.env, nil)
	if err != nil {
		l.recordStartFailure(err)
		return nil, err
	}
	client.setOnToolsChanged(func() {
		l.startMu.Lock()
		current := l.client == client && !l.closed
		l.startMu.Unlock()
		if current {
			l.invalidateToolsCache()
		}
	})
	l.startErr = nil
	l.startErrAt = time.Time{}
	l.client = client
	l.startedAt = time.Now()
	return client, nil
}

// NewRegistry builds an empty registry.
func NewRegistry() *Registry {
	return &Registry{plugins: map[string]*loaded{}, bus: NewHookBus()}
}

// Bus is the hook bus.
func (r *Registry) Bus() *HookBus { return r.bus }

// Register adds a builtin plugin under a manifest and invokes its Apply method.
// If Apply fails, the plugin is rolled back and its hook subscriptions removed.
func (r *Registry) Register(m Manifest, p Plugin) error {
	if m.Name == "" {
		return errors.New("plugin manifest needs a name")
	}
	if err := validateName("plugin", m.Name); err != nil {
		return err
	}
	r.mu.Lock()
	if _, dup := r.plugins[m.Name]; dup {
		r.mu.Unlock()
		return fmt.Errorf("plugin %q is already registered", m.Name)
	}
	r.plugins[m.Name] = &loaded{manifest: m, plugin: p}
	r.order = append(r.order, m.Name)
	r.mu.Unlock()

	if p != nil {
		ctx := &Context{
			Name:   m.Name,
			Config: m.Config,
			Hooks:  r.bus,
			Log: func(format string, args ...any) {
				fmt.Fprintf(os.Stderr, "[plugin:%s] "+format+"\n", append([]any{m.Name}, args...)...)
			},
		}
		if err := p.Apply(ctx); err != nil {
			r.mu.Lock()
			delete(r.plugins, m.Name)
			r.removeOrderLocked(m.Name)
			r.mu.Unlock()
			r.bus.OffPlugin(m.Name)
			return fmt.Errorf("plugin %q apply: %w", m.Name, err)
		}
	}
	return nil
}

func (r *Registry) removeOrderLocked(name string) {
	for i, n := range r.order {
		if n == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			return
		}
	}
}

// DiscoverDir reads plugin manifests under root without spawning subprocesses.
// Every subdirectory holding a plugin.json is discovered, and a directory
// holding a bundle.json discovers the contained plugin directories it lists.
func DiscoverDir(root string) ([]Manifest, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Manifest
	var firstErr error
	addOne := func(dir string) {
		m, err := ReadManifest(dir)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("plugin %s: %w", filepath.Base(dir), err)
			}
			return
		}
		out = append(out, m)
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".install-") || strings.HasPrefix(e.Name(), ".backup-") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if _, err := os.Stat(filepath.Join(dir, "plugin.json")); err == nil {
			addOne(dir)
			continue
		}
		if b, err := readBundle(filepath.Join(dir, "bundle.json")); err == nil {
			for _, rel := range b.Plugins {
				target, err := resolveContainedPath(dir, rel)
				if err != nil {
					if firstErr == nil {
						firstErr = fmt.Errorf("bundle %s: %w", b.Name, err)
					}
					continue
				}
				addOne(target)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, firstErr
}

// LoadDir discovers plugins under a plugins root: every subdirectory holding a
// plugin.json is loaded, and a directory holding a bundle.json (as written by
// InstallBundle) loads the plugin directories that bundle lists. External
// plugins are started as MCP servers.
func (r *Registry) LoadDir(root string) ([]string, error) {
	manifests, firstErr := DiscoverDir(root)
	var names []string
	for _, m := range manifests {
		if err := r.loadExternal(m); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("plugin %s: %w", m.Name, err)
			}
			continue
		}
		names = append(names, m.Name)
	}
	sort.Strings(names)
	return names, firstErr
}

// readBundle reads <dir>/bundle.json.
func readBundle(path string) (Bundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Bundle{}, err
	}
	var b Bundle
	if err := json.Unmarshal(stripUTF8BOM(data), &b); err != nil {
		return Bundle{}, err
	}
	if b.Name == "" {
		return Bundle{}, fmt.Errorf("bundle.json needs a name")
	}
	if err := validateName("bundle", b.Name); err != nil {
		return Bundle{}, err
	}
	return b, nil
}

func resolveEntry(m Manifest) (string, error) {
	if m.Entry == "" || filepath.IsAbs(m.Entry) || m.Dir == "" {
		return m.Entry, nil
	}
	cand, err := resolveContainedPath(m.Dir, m.Entry)
	if err != nil {
		return "", fmt.Errorf("plugin entry %q: %w", m.Entry, err)
	}
	if _, err := os.Stat(cand); err == nil {
		return cand, nil
	}
	return m.Entry, nil
}

func (r *Registry) loadExternal(m Manifest) error {
	return r.loadExternalWithEnv(m, nil)
}

func (r *Registry) loadExternalWithEnv(m Manifest, env map[string]string) error {
	if err := validateName("plugin", m.Name); err != nil {
		return err
	}
	if m.Entry == "" {
		return errors.New("external plugin needs an entry command")
	}
	r.mu.Lock()
	if _, dup := r.plugins[m.Name]; dup {
		r.mu.Unlock()
		return fmt.Errorf("plugin %q is already registered", m.Name)
	}
	entry := &loaded{manifest: m, external: true, env: cloneStringMap(env)}
	r.plugins[m.Name] = entry
	r.order = append(r.order, m.Name)
	r.mu.Unlock()

	_, err := entry.ensureStarted()
	if err != nil {
		r.mu.Lock()
		delete(r.plugins, m.Name)
		r.removeOrderLocked(m.Name)
		r.mu.Unlock()
		return err
	}
	r.subscribeExternalHooks(m.Name, m.Hooks, entry)
	return nil
}

func (r *Registry) registerExternalLazy(m Manifest, env map[string]string) error {
	if err := validateName("plugin", m.Name); err != nil {
		return err
	}
	if m.Entry == "" {
		return errors.New("external plugin needs an entry command")
	}
	r.mu.Lock()
	if _, dup := r.plugins[m.Name]; dup {
		r.mu.Unlock()
		return fmt.Errorf("plugin %q is already registered", m.Name)
	}
	entry := &loaded{manifest: m, external: true, env: cloneStringMap(env)}
	r.plugins[m.Name] = entry
	r.order = append(r.order, m.Name)
	r.mu.Unlock()

	r.subscribeExternalHooks(m.Name, m.Hooks, entry)
	return nil
}

func (r *Registry) subscribeExternalHooks(name string, hooks []string, entry *loaded) {
	for _, ev := range hooks {
		ev := ev
		r.bus.On(ev, name, func(payload map[string]any) error {
			client, err := entry.ensureStarted()
			if err != nil {
				return err
			}
			return client.Notify("harness2/hook", map[string]any{"event": ev, "payload": payload})
		})
	}
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// ReadManifest reads <dir>/plugin.json.
func ReadManifest(dir string) (Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(stripUTF8BOM(data), &m); err != nil {
		return Manifest{}, err
	}
	if m.Name == "" {
		return Manifest{}, errors.New("plugin.json needs a name")
	}
	if err := validateName("plugin", m.Name); err != nil {
		return Manifest{}, err
	}
	m.Dir = dir
	return m, nil
}

// List returns every registered manifest (builtin and external, whether started
// or lazily registered), sorted by name.
func (r *Registry) List() []Manifest {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Manifest, 0, len(r.plugins))
	for _, l := range r.plugins {
		out = append(out, l.manifest)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns one manifest.
func (r *Registry) Get(name string) (Manifest, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	l, ok := r.plugins[name]
	if !ok {
		return Manifest{}, false
	}
	return l.manifest, true
}

// CallTool invokes a tool on an external plugin (an MCP server), lazily
// starting it if registered via LoadProfileLazy.
func (r *Registry) CallTool(name, tool string, args map[string]any) (string, error) {
	return r.CallToolWithTimeout(context.Background(), name, tool, args, MCPRequestTimeout)
}

// Tools lists the tools an external plugin exposes, lazily starting it if
// registered via LoadProfileLazy. Results are cached for ToolsCacheTTL and
// deep-cloned on return; if the child died mid-request, Tools restarts it once
// and retries (tools/list is idempotent).
func (r *Registry) Tools(name string) ([]map[string]any, error) {
	r.mu.RLock()
	l, ok := r.plugins[name]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("no plugin %q", name)
	}
	if !l.external {
		return nil, nil
	}
	if cached, hit := l.getCachedTools(); hit {
		return cached, nil
	}
	client, err := l.ensureStarted()
	if err != nil {
		return nil, err
	}
	gen := l.toolsGeneration()
	tools, err := client.ListToolsWithTimeout(context.Background(), MCPRequestTimeout)
	if err != nil && !client.Alive() {
		if l.clearDeadClient(client) {
			client, err = l.ensureStarted()
			if err != nil {
				return nil, err
			}
			gen = l.toolsGeneration()
			tools, err = client.ListToolsWithTimeout(context.Background(), MCPRequestTimeout)
		}
	}
	if err != nil {
		return nil, err
	}
	l.setCachedToolsIfGen(tools, gen)
	return deepCloneToolList(tools), nil
}

// Close disposes every plugin and stops external clients in reverse (LIFO)
// registration order, removing all hook subscriptions.
func (r *Registry) Close() error {
	r.mu.Lock()
	order := append([]string(nil), r.order...)
	plugins := r.plugins
	r.plugins = map[string]*loaded{}
	r.order = nil
	r.mu.Unlock()

	var errs []string
	for i := len(order) - 1; i >= 0; i-- {
		name := order[i]
		l, ok := plugins[name]
		if !ok {
			continue
		}
		r.bus.OffPlugin(name)
		if l.external {
			l.startMu.Lock()
			l.closed = true
			client := l.client
			l.client = nil
			l.startedAt = time.Time{}
			if client != nil {
				client.setOnToolsChanged(nil)
			}
			l.invalidateToolsCache()
			l.startMu.Unlock()
			if client != nil {
				if err := client.Close(); err != nil {
					errs = append(errs, fmt.Sprintf("%s: %v", name, err))
				}
			}
			continue
		}
		if l.plugin != nil {
			if err := l.plugin.Dispose(); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			}
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// ReloadResult summarizes what ReloadProfile changed in the registry.
type ReloadResult struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"`
	Errors  []string `json:"errors,omitempty"`
}

// DoctorEntry reports health checks for a single discovered plugin manifest.
type DoctorEntry struct {
	Name   string   `json:"name"`
	Kind   Kind     `json:"kind"`
	Dir    string   `json:"dir,omitempty"`
	Entry  string   `json:"entry,omitempty"`
	OK     bool     `json:"ok"`
	Issues []string `json:"issues"`
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sortedStringSlicesEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	ca := append([]string(nil), a...)
	cb := append([]string(nil), b...)
	sort.Strings(ca)
	sort.Strings(cb)
	return stringSlicesEqual(ca, cb)
}

func configMapsEqual(a, b map[string]any) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	ba, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA == nil && errB == nil {
		return bytes.Equal(ba, bb)
	}
	return reflect.DeepEqual(a, b)
}

func cleanDir(d string) string {
	if d == "" {
		return ""
	}
	return filepath.Clean(d)
}

func externalManifestsEqual(a, b Manifest) bool {
	return cleanDir(a.Dir) == cleanDir(b.Dir) &&
		a.Entry == b.Entry &&
		a.Kind == b.Kind &&
		a.Version == b.Version &&
		stringSlicesEqual(a.Args, b.Args) &&
		sortedStringSlicesEqual(a.Hooks, b.Hooks) &&
		configMapsEqual(a.Config, b.Config)
}

// ReloadProfile re-reads manifests for profile p from disk without spawning
// subprocesses and reconciles currently registered external plugins. Builtin
// plugins (entry == "") are never modified. Unchanged external plugins keep
// their live MCPClient intact; removed plugins are closed and deregistered;
// added and changed plugins are registered lazily with p.Env and per-plugin
// config overrides applied.
func (r *Registry) ReloadProfile(p Profile) (ReloadResult, error) {
	res := ReloadResult{
		Added:   []string{},
		Removed: []string{},
		Kept:    []string{},
	}

	manifests, discoverErr := DiscoverProfile(p)
	if discoverErr != nil {
		res.Errors = append(res.Errors, discoverErr.Error())
	}

	want := make(map[string]Manifest, len(manifests))
	for _, m := range manifests {
		if _, dup := want[m.Name]; !dup {
			want[m.Name] = m
		}
	}

	type closeItem struct {
		name    string
		loaded  *loaded
		removed bool
	}
	var toClose []closeItem
	var toRegister []Manifest
	changedSet := map[string]bool{}

	r.mu.Lock()
	for name, l := range r.plugins {
		if !l.external || l.manifest.Entry == "" {
			// Never touch builtin plugins.
			continue
		}
		if next, ok := want[name]; ok {
			if externalManifestsEqual(l.manifest, next) {
				res.Kept = append(res.Kept, name)
			} else {
				toClose = append(toClose, closeItem{name: name, loaded: l, removed: false})
				toRegister = append(toRegister, next)
				changedSet[name] = true
				delete(r.plugins, name)
				r.removeOrderLocked(name)
			}
			delete(want, name)
			continue
		}
		if discoverErr != nil {
			// Do not tear down valid plugins when discovery encountered an error.
			res.Kept = append(res.Kept, name)
			continue
		}
		toClose = append(toClose, closeItem{name: name, loaded: l, removed: true})
		delete(r.plugins, name)
		r.removeOrderLocked(name)
	}
	for name, next := range want {
		if _, dup := r.plugins[name]; dup {
			res.Errors = append(res.Errors, fmt.Sprintf("plugin %q: conflicts with registered builtin plugin", name))
			continue
		}
		toRegister = append(toRegister, next)
	}
	r.mu.Unlock()

	sort.Slice(toClose, func(i, j int) bool { return toClose[i].name < toClose[j].name })
	for _, item := range toClose {
		r.bus.OffPlugin(item.name)
		item.loaded.startMu.Lock()
		item.loaded.closed = true
		client := item.loaded.client
		item.loaded.client = nil
		item.loaded.startedAt = time.Time{}
		if client != nil {
			client.setOnToolsChanged(nil)
		}
		item.loaded.invalidateToolsCache()
		item.loaded.startMu.Unlock()
		if client != nil {
			if err := client.Close(); err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("plugin %q close: %v", item.name, err))
			}
		}
		if item.removed {
			res.Removed = append(res.Removed, item.name)
		}
	}

	sort.Slice(toRegister, func(i, j int) bool { return toRegister[i].Name < toRegister[j].Name })
	for _, m := range toRegister {
		if err := r.registerExternalLazy(m, p.Env); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("plugin %q: %v", m.Name, err))
			if changedSet[m.Name] {
				if _, stillThere := r.Get(m.Name); !stillThere {
					res.Removed = append(res.Removed, m.Name)
				}
			}
			continue
		}
		res.Added = append(res.Added, m.Name)
	}

	sort.Strings(res.Added)
	sort.Strings(res.Removed)
	sort.Strings(res.Kept)
	return res, nil
}

// DoctorProfile discovers the manifests referenced by profile p and validates
// each manifest's required fields and entry resolution without spawning any
// plugin subprocesses. Entries are returned sorted by plugin name.
func DoctorProfile(p Profile) ([]DoctorEntry, error) {
	manifests, discoverErr := DiscoverProfile(p)
	sort.Slice(manifests, func(i, j int) bool { return manifests[i].Name < manifests[j].Name })
	entries := make([]DoctorEntry, 0, len(manifests))
	for _, m := range manifests {
		e := DoctorEntry{
			Name:   m.Name,
			Kind:   m.Kind,
			Dir:    m.Dir,
			Entry:  m.Entry,
			Issues: []string{},
		}
		if strings.TrimSpace(m.Name) == "" {
			e.Issues = append(e.Issues, "missing plugin name")
		}
		if strings.TrimSpace(string(m.Kind)) == "" {
			e.Issues = append(e.Issues, "missing plugin kind")
		}
		if strings.TrimSpace(m.Entry) == "" {
			e.Issues = append(e.Issues, "missing plugin entry")
		} else if resolved, err := resolveEntry(m); err != nil {
			e.Issues = append(e.Issues, err.Error())
		} else {
			checkPath := resolved
			if !filepath.IsAbs(checkPath) && strings.ContainsAny(checkPath, `/\`) && m.Dir != "" {
				checkPath = filepath.Join(m.Dir, filepath.FromSlash(checkPath))
			}
			if filepath.IsAbs(checkPath) || strings.ContainsAny(resolved, `/\`) {
				info, statErr := os.Stat(checkPath)
				if statErr != nil {
					e.Issues = append(e.Issues, fmt.Sprintf("plugin entry %q not accessible: %v", m.Entry, statErr))
				} else if info.IsDir() {
					e.Issues = append(e.Issues, fmt.Sprintf("plugin entry %q is a directory", m.Entry))
				}
			} else if _, lookErr := exec.LookPath(resolved); lookErr != nil {
				e.Issues = append(e.Issues, fmt.Sprintf("plugin entry %q not found in PATH: %v", m.Entry, lookErr))
			}
		}
		e.OK = len(e.Issues) == 0
		entries = append(entries, e)
	}
	return entries, discoverErr
}

// --- MCP client for external plugins ---

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newTailBuffer(max int) *tailBuffer {
	return &tailBuffer{max: max}
}

func (tb *tailBuffer) Write(p []byte) (int, error) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if len(p) >= tb.max {
		tb.buf = append(tb.buf[:0], p[len(p)-tb.max:]...)
		return len(p), nil
	}
	tb.buf = append(tb.buf, p...)
	if len(tb.buf) > tb.max {
		drop := len(tb.buf) - tb.max
		copy(tb.buf, tb.buf[drop:])
		tb.buf = tb.buf[:tb.max]
	}
	return len(p), nil
}

func (tb *tailBuffer) String() string {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	return strings.TrimSpace(string(tb.buf))
}

type rpcResponse struct {
	result json.RawMessage
	err    error
}

// MCPClient is a minimal MCP (JSON-RPC 2.0, newline-delimited) client over a
// child process's stdio. Any MCP server is a harness2 plugin.
type MCPClient struct {
	cmd       *exec.Cmd
	stdinPipe io.WriteCloser
	stderr    *tailBuffer

	writeMu sync.Mutex
	stdin   *bufio.Writer
	closed  atomic.Bool

	mu             sync.Mutex
	nextID         int
	pending        map[string]chan rpcResponse
	readerErr      error
	onToolsChanged func()

	readerDone chan struct{}
	stopOnce   sync.Once
	closeOnce  sync.Once
	reaped     atomic.Bool
}

func stringifyEnvValue(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	switch val := v.(type) {
	case string:
		return val, true
	case bool:
		return strconv.FormatBool(val), true
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64), true
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(val), true
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprint(val), true
		}
		return string(b), true
	}
}

var protectedPluginEnv = map[string]struct{}{
	"PATH":                  {},
	"PATHEXT":               {},
	"HOME":                  {},
	"USERPROFILE":           {},
	"LD_PRELOAD":            {},
	"LD_LIBRARY_PATH":       {},
	"LD_AUDIT":              {},
	"DYLD_INSERT_LIBRARIES": {},
	"DYLD_LIBRARY_PATH":     {},
	"DYLD_FRAMEWORK_PATH":   {},
	"NODE_OPTIONS":          {},
	"NODE_EXTRA_CA_CERTS":   {},
	"PYTHONPATH":            {},
	"PYTHONSTARTUP":         {},
	"PYTHONHOME":            {},
	"RUBYOPT":               {},
	"PERL5OPT":              {},
	"GOFLAGS":               {},
	"JAVA_TOOL_OPTIONS":     {},
	"SSL_CERT_FILE":         {},
	"BASH_ENV":              {},
	"ENV":                   {},
	"SHELL":                 {},
	"IFS":                   {},
	"GIT_SSH_COMMAND":       {},
	"GIT_CONFIG_GLOBAL":     {},
	"GIT_EXEC_PATH":         {},
	"COMSPEC":               {},
	"SYSTEMROOT":            {},
}

func isValidPluginEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if c == '=' || c == 0 {
			return false
		}
		if i == 0 {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
				return false
			}
		} else {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
				return false
			}
		}
	}
	return true
}

func buildPluginEnv(cfg map[string]any, extraEnv map[string]string) []string {
	envMap := config.ScrubEnv(nil)
	set := func(k, v string) {
		if !isValidPluginEnvKey(k) {
			return
		}
		if _, blocked := protectedPluginEnv[strings.ToUpper(k)]; blocked {
			return
		}
		if runtime.GOOS == "windows" {
			k = strings.ToUpper(k)
		}
		envMap[k] = v
	}
	for k, v := range cfg {
		if s, ok := stringifyEnvValue(v); ok {
			set(k, s)
		}
	}
	for k, v := range extraEnv {
		set(k, v)
	}
	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// StartMCPClient starts an external plugin process and initializes the session.
func StartMCPClient(entry string, args []string, config map[string]any) (*MCPClient, error) {
	return startMCPClientWithOptions(entry, args, "", config, nil, nil)
}

func startMCPClientWithOptions(entry string, args []string, dir string, cfg map[string]any, extraEnv map[string]string, onToolsChanged func()) (*MCPClient, error) {
	cmd := exec.Command(entry, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = buildPluginEnv(cfg, extraEnv)
	setPluginProcAttrs(cmd)
	stderr := newTailBuffer(maxStderrBytes)
	cmd.Stderr = stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	c := &MCPClient{
		cmd:            cmd,
		stdinPipe:      stdin,
		stdin:          bufio.NewWriter(stdin),
		stderr:         stderr,
		pending:        map[string]chan rpcResponse{},
		onToolsChanged: onToolsChanged,
		readerDone:     make(chan struct{}),
	}
	go c.readLoop(stdout)

	if _, err := c.requestObject("initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "harness2", "version": "0.1.0-go"},
	}, MCPInitTimeout); err != nil {
		_ = c.Close()
		return nil, err
	}
	if err := c.Notify("notifications/initialized", nil); err != nil {
		fmt.Fprintf(os.Stderr, "warning: plugin %s: notifications/initialized failed: %v\n", entry, err)
	}
	return c, nil
}

func (c *MCPClient) attachStderr(err error) error {
	if err == nil {
		return nil
	}
	if tail := c.stderr.String(); tail != "" {
		return fmt.Errorf("%w (stderr: %s)", err, tail)
	}
	return err
}

func (c *MCPClient) writeJSON(msg any, timeout time.Duration) error {
	return c.writeJSONCtx(context.Background(), msg, timeout)
}

func (c *MCPClient) writeJSONCtx(ctx context.Context, msg any, timeout time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return errors.New("plugin client is closed")
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if c.closed.Load() {
		return errors.New("plugin client is closed")
	}
	line := append(data, '\n')
	if timeout <= 0 {
		timeout = MCPNotifyTimeout
	}
	done := make(chan error, 1)
	go func() {
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
		if c.closed.Load() {
			done <- errors.New("plugin client is closed")
			return
		}
		if _, err := c.stdin.Write(line); err != nil {
			done <- err
			return
		}
		done <- c.stdin.Flush()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		select {
		case err := <-done:
			return err
		default:
		}
		c.abortWrite()
		return ctx.Err()
	case <-timer.C:
		select {
		case err := <-done:
			return err
		default:
		}
		c.abortWrite()
		return fmt.Errorf("plugin stdin write timed out after %s", timeout)
	}
}

func (c *MCPClient) stopProcess() {
	c.closed.Store(true)
	c.stopOnce.Do(func() {
		if c.stdinPipe != nil {
			_ = c.stdinPipe.Close()
		}
		if c.cmd != nil && c.cmd.Process != nil {
			killPluginTree(c.cmd)
		}
	})
}

func (c *MCPClient) abortWrite() {
	c.stopProcess()
	go func() { _ = c.Close() }()
}

func (c *MCPClient) writeJSONSync(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if c.closed.Load() {
		return errors.New("plugin client is closed")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return errors.New("plugin client is closed")
	}
	if _, err := c.stdin.Write(append(data, '\n')); err != nil {
		return err
	}
	return c.stdin.Flush()
}

func (c *MCPClient) readLoop(stdout io.ReadCloser) {
	defer close(c.readerDone)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		var resp struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			continue
		}
		idStr := strings.TrimSpace(string(resp.ID))
		// Server-initiated request: answer ping, reject unsupported methods with -32601.
		if resp.Method != "" && len(idStr) > 0 && idStr != "null" {
			idCopy := append(json.RawMessage(nil), resp.ID...)
			var reply map[string]any
			if resp.Method == "ping" {
				reply = map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"result":  map[string]any{},
				}
			} else {
				reply = map[string]any{
					"jsonrpc": "2.0",
					"id":      idCopy,
					"error": map[string]any{
						"code":    -32601,
						"message": "method not found: " + resp.Method,
					},
				}
			}
			// writeJSON enforces MCPNotifyTimeout and closes the pipe on stall,
			// so replying inline preserves FIFO ordering without indefinite deadlock.
			_ = c.writeJSON(reply, MCPNotifyTimeout)
			continue
		}
		if idStr == "" || idStr == "null" {
			if resp.Method == "notifications/tools/list_changed" {
				c.mu.Lock()
				cb := c.onToolsChanged
				c.mu.Unlock()
				if cb != nil {
					cb()
				}
			}
			continue
		}
		c.mu.Lock()
		ch, ok := c.pending[idStr]
		if ok {
			delete(c.pending, idStr)
		}
		c.mu.Unlock()
		if !ok {
			continue
		}
		var rr rpcResponse
		if resp.Error != nil {
			msg := resp.Error.Message
			if msg == "" {
				msg = fmt.Sprintf("RPC error %d", resp.Error.Code)
			}
			rr.err = errors.New(msg)
		} else {
			rr.result = resp.Result
		}
		ch <- rr
	}
	var eofErr error
	if serr := scanner.Err(); serr != nil {
		eofErr = fmt.Errorf("plugin stdout read error: %w", serr)
	} else {
		eofErr = errors.New("plugin closed stdout")
	}
	eofErr = c.attachStderr(eofErr)

	c.mu.Lock()
	c.readerErr = eofErr
	for id, ch := range c.pending {
		ch <- rpcResponse{err: eofErr}
		delete(c.pending, id)
	}
	c.mu.Unlock()
}

func (c *MCPClient) requestRaw(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	return c.requestRawCtx(context.Background(), method, params, timeout)
}

func (c *MCPClient) requestRawCtx(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = MCPRequestTimeout
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	c.mu.Lock()
	if c.readerErr != nil {
		err := c.readerErr
		c.mu.Unlock()
		return nil, err
	}
	if len(c.pending) >= maxPendingRPC {
		c.mu.Unlock()
		return nil, fmt.Errorf("too many pending MCP requests (%d)", len(c.pending))
	}
	c.nextID++
	id := c.nextID
	idKey := strconv.Itoa(id)
	ch := make(chan rpcResponse, 1)
	c.pending[idKey] = ch
	c.mu.Unlock()

	removePending := func() {
		c.mu.Lock()
		delete(c.pending, idKey)
		c.mu.Unlock()
	}

	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	writeTimeout := time.Until(deadline)
	if writeTimeout <= 0 {
		writeTimeout = time.Millisecond
	}
	if err := c.writeJSONCtx(ctx, msg, writeTimeout); err != nil {
		removePending()
		return nil, c.attachStderr(err)
	}

	remaining := time.Until(deadline)
	if remaining <= 0 {
		select {
		case resp := <-ch:
			return resp.result, resp.err
		default:
			removePending()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, c.attachStderr(fmt.Errorf("MCP request %q timed out after %s", method, timeout))
		}
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case resp := <-ch:
		return resp.result, resp.err
	case <-ctx.Done():
		removePending()
		return nil, ctx.Err()
	case <-timer.C:
		removePending()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, c.attachStderr(fmt.Errorf("MCP request %q timed out after %s", method, timeout))
	}
}

func (c *MCPClient) requestObject(method string, params any, timeout time.Duration) (map[string]any, error) {
	return c.requestObjectCtx(context.Background(), method, params, timeout)
}

func (c *MCPClient) requestObjectCtx(ctx context.Context, method string, params any, timeout time.Duration) (map[string]any, error) {
	raw, err := c.requestRawCtx(ctx, method, params, timeout)
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]any{}, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, fmt.Errorf("MCP %q returned non-object result: %s", method, string(trimmed))
	}
	if obj == nil {
		obj = map[string]any{}
	}
	return obj, nil
}

// Notify sends a one-way notification.
func (c *MCPClient) Notify(method string, params any) error {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return c.writeJSON(msg, MCPNotifyTimeout)
}

// ListTools asks the plugin for its tool list.
func (c *MCPClient) ListTools() ([]map[string]any, error) {
	return c.ListToolsWithTimeout(context.Background(), MCPRequestTimeout)
}

// CallTool invokes one tool on the plugin.
func (c *MCPClient) CallTool(tool string, args map[string]any) (string, error) {
	return c.CallToolWithTimeout(context.Background(), tool, args, MCPRequestTimeout)
}

// Close stops the plugin process tree, waits for the reader goroutine to exit
// (bounded by CloseReaderTimeout), and reaps the child process without
// calling cmd.Wait concurrently with readLoop reading stdout.
func (c *MCPClient) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.stopProcess()
		readerExited := true
		if c.readerDone != nil {
			timeout := CloseReaderTimeout
			if timeout <= 0 {
				timeout = 2 * time.Second
			}
			timer := time.NewTimer(timeout)
			select {
			case <-c.readerDone:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			case <-timer.C:
				readerExited = false
			}
		}
		if c.cmd == nil || c.cmd.Process == nil {
			c.reaped.Store(true)
			return
		}
		if readerExited {
			// The process was killed on purpose: its non-zero exit status is expected.
			_ = c.cmd.Wait()
			c.reaped.Store(true)
			return
		}
		// A grandchild may still hold stdout open; wait until readLoop exits
		// before calling Wait to satisfy os/exec.Cmd.StdoutPipe's contract.
		go func() {
			<-c.readerDone
			_ = c.cmd.Wait()
			c.reaped.Store(true)
		}()
	})
	return nil
}
