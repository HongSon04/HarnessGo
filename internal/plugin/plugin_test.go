package plugin

import (
	"bufio"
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
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("HARNESS2_TEST_MCP") == "1" {
		os.Exit(runFakeMCP())
	}
	os.Exit(m.Run())
}

// runFakeMCP is a tiny newline-delimited JSON-RPC 2.0 MCP server on stdio,
// used by re-executing the test binary. It also sends a server-initiated ping
// before the tools/list reply and counts the client's answer so the test can
// verify request handling in the client loop.
func runFakeMCP() int {
	if marker := os.Getenv("HARNESS2_TEST_SPAWN_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("spawned"), 0o644)
	}
	if spawnLog := os.Getenv("HARNESS2_TEST_SPAWN_LOG"); spawnLog != "" {
		if f, err := os.OpenFile(spawnLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
		}
	}
	mode := os.Getenv("HARNESS2_TEST_MCP_MODE")
	if mode == "hang" {
		_, _ = fmt.Fprintln(os.Stderr, "fake hang stderr message")
		time.Sleep(30 * time.Second)
		return 0
	}
	if mode == "fail_init" {
		_, _ = fmt.Fprintln(os.Stderr, "fake init failure")
		return 1
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	out := bufio.NewWriter(os.Stdout)
	write := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = out.Write(append(b, '\n'))
		_ = out.Flush()
	}
	respond := func(id any, result any) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}
	respondErr := func(id any, code int, message string) {
		write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
	}
	pingReplies := 0
	unsupportedErrCode := 0
	listCount := 0
	sentPing := false
	for in.Scan() {
		rawLine := append([]byte(nil), in.Bytes()...)
		var msg map[string]any
		if err := json.Unmarshal(rawLine, &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		id, hasID := msg["id"]
		if method == "" {
			// A response from the client (e.g. to our ping or unsupported request).
			if _, ok := msg["result"]; ok {
				pingReplies++
			}
			if eobj, ok := msg["error"].(map[string]any); ok {
				if c, ok := eobj["code"].(float64); ok {
					unsupportedErrCode = int(c)
				}
			}
			continue
		}
		switch method {
		case "initialize":
			respond(id, map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "fake", "version": "1"},
			})
		case "notifications/initialized":
			// notifications carry no id and get no reply
		case "harness2/hook":
			if hookFile := os.Getenv("HARNESS2_TEST_HOOK_FILE"); hookFile != "" {
				if f, err := os.OpenFile(hookFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
					_, _ = f.Write(append(rawLine, '\n'))
					_ = f.Close()
				}
			}
		case "ping":
			respond(id, map[string]any{})
		case "tools/list":
			listCount++
			if !sentPing {
				sentPing = true
				write(map[string]any{"jsonrpc": "2.0", "id": 777, "method": "ping"})
				write(map[string]any{"jsonrpc": "2.0", "id": 778, "method": "sampling/unsupported"})
			}
			respond(id, map[string]any{"tools": []any{
				map[string]any{"name": "echo", "description": "Echo text", "inputSchema": map[string]any{"type": "object"}},
				map[string]any{"name": "fail", "description": "Always fails"},
			}})
		case "tools/call":
			params, _ := msg["params"].(map[string]any)
			name, _ := params["name"].(string)
			switch name {
			case "echo":
				b, _ := json.Marshal(params["arguments"])
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo: " + string(b)}}})
			case "fail":
				respond(id, map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "boom"}},
					"isError": true,
				})
			case "pingcount":
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("%d", pingReplies)}}})
			case "unsupportedcode":
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("%d", unsupportedErrCode)}}})
			case "listcount":
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": strconv.Itoa(listCount)}}})
			case "pid":
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": strconv.Itoa(os.Getpid())}}})
			case "crash":
				os.Exit(2)
			case "exit_after_reply":
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "bye"}}})
				os.Exit(0)
			case "notify_tools_changed":
				write(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}})
			case "sleep":
				ms := 500
				if args, ok := params["arguments"].(map[string]any); ok {
					if v, ok := args["ms"].(float64); ok && v > 0 {
						ms = int(v)
					}
				}
				if ms > 5000 {
					ms = 5000
				}
				time.Sleep(time.Duration(ms) * time.Millisecond)
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": "slept"}}})
			case "getenv":
				args, _ := params["arguments"].(map[string]any)
				k, _ := args["key"].(string)
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": os.Getenv(k)}}})
			case "getwd":
				wd, _ := os.Getwd()
				respond(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": wd}}})
			default:
				respondErr(id, -32601, "unknown tool "+name)
			}
		default:
			if hasID {
				respondErr(id, -32601, "unknown method "+method)
			}
		}
	}
	return 0
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMCPClientFakeServer(t *testing.T) {
	c, err := StartMCPClient(os.Args[0], nil, map[string]any{"HARNESS2_TEST_MCP": "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	tools, err := c.ListTools()
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || tools[0]["name"] != "echo" || tools[1]["name"] != "fail" {
		t.Fatalf("tools: %#v", tools)
	}

	// The fake server sent a ping request before the tools/list response; the
	// client loop must have answered it.
	got, err := c.CallTool("pingcount", map[string]any{})
	if err != nil || got != "1" {
		t.Fatalf("ping reply count: %q err=%v", got, err)
	}

	got, err = c.CallTool("echo", map[string]any{"msg": "hi", "n": 1})
	if err != nil || got != `echo: {"msg":"hi","n":1}` {
		t.Fatalf("echo: %q err=%v", got, err)
	}

	got, err = c.CallTool("fail", map[string]any{})
	if err == nil || err.Error() != "tool fail failed: boom" || got != "" {
		t.Fatalf("isError: got %q err=%v", got, err)
	}

	_, err = c.CallTool("missing", nil)
	if err == nil || err.Error() != "unknown tool missing" {
		t.Fatalf("rpc error: %v", err)
	}
}

func TestMCPClientStartFailure(t *testing.T) {
	if _, err := StartMCPClient(filepath.Join(t.TempDir(), "no-such-binary"), nil, nil); err == nil {
		t.Fatal("expected start error")
	}
}

func TestHookBus(t *testing.T) {
	bus := NewHookBus()
	var order []string
	bus.On("ev", "p1", func(payload map[string]any) error {
		order = append(order, "p1:"+fmt.Sprint(payload["x"]))
		return fmt.Errorf("boom")
	})
	bus.On("ev", "p2", func(payload map[string]any) error {
		order = append(order, "p2")
		return nil
	})
	err := bus.Emit("ev", map[string]any{"x": 1})
	if err == nil || err.Error() != "p1: boom" {
		t.Fatalf("emit error: %v", err)
	}
	if !reflect.DeepEqual(order, []string{"p1:1", "p2"}) {
		t.Fatalf("order: %v", order)
	}
	if err := bus.Emit("other", nil); err != nil {
		t.Fatalf("no handlers: %v", err)
	}
}

func TestRegistryBuiltin(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(Manifest{}, &FuncPlugin{}); err == nil || err.Error() != "plugin manifest needs a name" {
		t.Fatalf("empty name: %v", err)
	}
	disposed := false
	p := &FuncPlugin{DisposeFn: func() error { disposed = true; return nil }}
	if err := r.Register(Manifest{Name: "builtin", Kind: KindTool}, p); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(Manifest{Name: "builtin"}, p); err == nil || err.Error() != `plugin "builtin" is already registered` {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := r.CallTool("builtin", "t", nil); err == nil || err.Error() != `plugin "builtin" is builtin; it has no MCP tools` {
		t.Fatalf("call builtin: %v", err)
	}
	if tools, err := r.Tools("builtin"); err != nil || tools != nil {
		t.Fatalf("tools builtin: %v %v", tools, err)
	}
	if _, err := r.CallTool("nope", "t", nil); err == nil || err.Error() != `no plugin "nope"` {
		t.Fatalf("call unknown: %v", err)
	}
	if _, ok := r.Get("builtin"); !ok {
		t.Fatal("Get builtin")
	}
	if got := r.List(); len(got) != 1 || got[0].Name != "builtin" {
		t.Fatalf("List: %v", got)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if !disposed {
		t.Fatal("Dispose not called")
	}
	if _, ok := r.Get("builtin"); ok {
		t.Fatal("registry not cleared after Close")
	}
}

func makeBundleSrc(t *testing.T, name string) string {
	t.Helper()
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "bundle.json"), fmt.Sprintf(`{"name":%q,"version":"1.0","plugins":["plugins/alpha","plugins/beta"]}`, name))
	writeFile(t, filepath.Join(src, "plugins", "alpha", "plugin.json"),
		fmt.Sprintf(`{"name":"alpha","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"},"hooks":["after_task"]}`, os.Args[0]))
	writeFile(t, filepath.Join(src, "plugins", "alpha", "data.txt"), "data")
	writeFile(t, filepath.Join(src, "plugins", "beta", "plugin.json"),
		fmt.Sprintf(`{"name":"beta","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`, os.Args[0]))
	return src
}

func TestInstallBundleAndLoadDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	if PluginsDir() != filepath.Join(home, "plugins") {
		t.Fatalf("PluginsDir = %q", PluginsDir())
	}
	src := makeBundleSrc(t, "mybundle")
	r := NewRegistry()
	defer r.Close()

	b, err := r.InstallBundle(src)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "mybundle" || !reflect.DeepEqual(b.Plugins, []string{"plugins/alpha", "plugins/beta"}) {
		t.Fatalf("bundle: %+v", b)
	}
	dest := filepath.Join(PluginsDir(), "mybundle")
	if data, err := os.ReadFile(filepath.Join(dest, "plugins", "alpha", "data.txt")); err != nil || string(data) != "data" {
		t.Fatalf("copied plugin data: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "bundle.json")); err != nil {
		t.Fatalf("bundle.json not written: %v", err)
	}

	names, err := r.LoadDir(PluginsDir())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(names, []string{"alpha", "beta"}) {
		t.Fatalf("LoadDir names: %v", names)
	}
	listed := r.List()
	if len(listed) != 2 || listed[0].Name != "alpha" || listed[1].Name != "beta" {
		t.Fatalf("List: %+v", listed)
	}
	m, ok := r.Get("alpha")
	if !ok || m.Dir != filepath.Join(dest, "plugins", "alpha") {
		t.Fatalf("manifest dir: %+v ok=%v", m, ok)
	}

	tools, err := r.Tools("alpha")
	if err != nil || len(tools) != 2 {
		t.Fatalf("Tools: %v %v", tools, err)
	}
	got, err := r.CallTool("alpha", "echo", map[string]any{"a": "b"})
	if err != nil || got != `echo: {"a":"b"}` {
		t.Fatalf("CallTool: %q %v", got, err)
	}
	if _, err := r.CallTool("alpha", "fail", nil); err == nil || err.Error() != "tool fail failed: boom" {
		t.Fatalf("CallTool isError: %v", err)
	}
	// The manifest's "hooks" list subscribed the external plugin on the bus.
	if err := r.Bus().Emit(EventAfterTask, map[string]any{"ok": true}); err != nil {
		t.Fatalf("hook emit: %v", err)
	}
}

func TestLoadDirMissingRootAndErrors(t *testing.T) {
	r := NewRegistry()
	names, err := r.LoadDir(filepath.Join(t.TempDir(), "missing"))
	if err != nil || names != nil {
		t.Fatalf("missing root: %v %v", names, err)
	}

	root := t.TempDir()
	writeFile(t, filepath.Join(root, "bad", "plugin.json"), `{"name":"bad","kind":"tool"}`)
	names, err = r.LoadDir(root)
	if err == nil || !strings.HasPrefix(err.Error(), "plugin bad: ") || len(names) != 0 {
		t.Fatalf("no entry: names=%v err=%v", names, err)
	}

	// A directory with an unreadable/invalid plugin.json is silently skipped.
	writeFile(t, filepath.Join(root, "skipme", "plugin.json"), `{not json`)
	names, err = r.LoadDir(root)
	if err == nil || len(names) != 0 {
		t.Fatalf("second load: names=%v err=%v", names, err)
	}
}

func TestInstallBundleErrors(t *testing.T) {
	t.Setenv("HARNESS2_HOME", t.TempDir())
	r := NewRegistry()

	empty := t.TempDir()
	if _, err := r.InstallBundle(empty); err == nil || !strings.Contains(err.Error(), "no usable bundle.json in ") {
		t.Fatalf("missing bundle.json: %v", err)
	}

	noName := t.TempDir()
	writeFile(t, filepath.Join(noName, "bundle.json"), `{"plugins":["p"]}`)
	if _, err := r.InstallBundle(noName); err == nil || !strings.Contains(err.Error(), "bundle.json needs a name") {
		t.Fatalf("missing name: %v", err)
	}

	noPlugins := t.TempDir()
	writeFile(t, filepath.Join(noPlugins, "bundle.json"), `{"name":"b","plugins":[]}`)
	if _, err := r.InstallBundle(noPlugins); err == nil || err.Error() != `bundle "b" lists no plugins` {
		t.Fatalf("no plugins: %v", err)
	}

	badDir := t.TempDir()
	writeFile(t, filepath.Join(badDir, "bundle.json"), `{"name":"b","plugins":["p"]}`)
	if _, err := r.InstallBundle(badDir); err == nil || err.Error() != `bundle "b": plugin dir "p" has no plugin.json` {
		t.Fatalf("missing plugin.json: %v", err)
	}
}

func TestProfiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)

	p, err := LoadProfile("")
	if err != nil || p.Name != "default" || !reflect.DeepEqual(p.Plugins, []string{"*"}) {
		t.Fatalf("default profile: %+v %v", p, err)
	}
	if err := SaveProfile(Profile{}); err == nil || err.Error() != "profile needs a name" {
		t.Fatalf("save unnamed: %v", err)
	}
	if err := SaveProfile(Profile{Name: "mine", Plugins: []string{"ext"}, Config: map[string]any{"k": "v"}}); err != nil {
		t.Fatal(err)
	}
	if got := ListProfiles(); !reflect.DeepEqual(got, []string{"mine"}) {
		t.Fatalf("ListProfiles: %v", got)
	}
	got, err := LoadProfile("mine")
	if err != nil || got.Name != "mine" || got.Config["k"] != "v" {
		t.Fatalf("LoadProfile: %+v %v", got, err)
	}
	if _, err := LoadProfile("absent"); err == nil || !strings.Contains(err.Error(), `profile "absent" not found`) {
		t.Fatalf("missing profile: %v", err)
	}

	// LoadProfilePlugins with an explicit entry and with "*".
	ext := filepath.Join(PluginsDir(), "ext")
	writeFile(t, filepath.Join(ext, "plugin.json"),
		fmt.Sprintf(`{"name":"extname","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`, os.Args[0]))
	r := NewRegistry()
	defer r.Close()
	names, err := r.LoadProfilePlugins(Profile{Name: "mine", Plugins: []string{"ext"}})
	if err != nil || !reflect.DeepEqual(names, []string{"extname"}) {
		t.Fatalf("explicit profile plugins: %v %v", names, err)
	}
	if _, err := r.LoadProfilePlugins(Profile{Name: "bad", Plugins: []string{"nope"}}); err == nil || !strings.Contains(err.Error(), `plugin "nope":`) {
		t.Fatalf("missing plugin dir: %v", err)
	}
	r2 := NewRegistry()
	defer r2.Close()
	names, err = r2.LoadProfilePlugins(Profile{Name: "all", Plugins: []string{"*"}})
	if err != nil || !reflect.DeepEqual(names, []string{"extname"}) {
		t.Fatalf("star profile plugins: %v %v", names, err)
	}
}

func TestApplyInvocationRollbackAndLIFO(t *testing.T) {
	r := NewRegistry()
	var events []string
	applyCalled := false
	err := r.Register(Manifest{Name: "p1", Kind: KindTool, Config: map[string]any{"k": "v"}}, &FuncPlugin{
		ApplyFn: func(ctx *Context) error {
			applyCalled = true
			if ctx.Name != "p1" || ctx.Config["k"] != "v" || ctx.Hooks == nil || ctx.Log == nil {
				return fmt.Errorf("unexpected context: %+v", ctx)
			}
			ctx.Hooks.On("ev", "p1", func(payload map[string]any) error {
				events = append(events, "p1")
				return nil
			})
			return nil
		},
		DisposeFn: func() error {
			events = append(events, "dispose:p1")
			return nil
		},
	})
	if err != nil || !applyCalled {
		t.Fatalf("p1 apply: called=%v err=%v", applyCalled, err)
	}

	// Apply failure rolls back registration and removes hooks registered during Apply.
	wantErr := errors.New("apply boom")
	err = r.Register(Manifest{Name: "bad", Kind: KindTool}, &FuncPlugin{
		ApplyFn: func(ctx *Context) error {
			ctx.Hooks.On("ev", "bad", func(payload map[string]any) error {
				events = append(events, "bad")
				return nil
			})
			return wantErr
		},
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected apply error, got %v", err)
	}
	if _, ok := r.Get("bad"); ok {
		t.Fatal("failed plugin should not remain registered")
	}

	// Register p2 so we can verify reverse (LIFO) Close order.
	if err := r.Register(Manifest{Name: "p2", Kind: KindTool}, &FuncPlugin{
		DisposeFn: func() error {
			events = append(events, "dispose:p2")
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Bus().Emit("ev", nil); err != nil {
		t.Fatalf("emit: %v", err)
	}
	if !reflect.DeepEqual(events, []string{"p1"}) {
		t.Fatalf("expected only p1 hook, got %v", events)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(events, []string{"p1", "dispose:p2", "dispose:p1"}) {
		t.Fatalf("expected LIFO dispose order, got %v", events)
	}
	// Hooks are removed on Close.
	events = nil
	if err := r.Bus().Emit("ev", nil); err != nil {
		t.Fatalf("emit after close: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("expected no hooks after close, got %v", events)
	}
}

func TestHookBusOffAndPanicRecovery(t *testing.T) {
	bus := NewHookBus()
	var seen []string
	bus.On("e1", "a", func(payload map[string]any) error {
		seen = append(seen, "a:e1")
		return nil
	})
	bus.On("e2", "a", func(payload map[string]any) error {
		seen = append(seen, "a:e2")
		return nil
	})
	bus.On("e1", "panicker", func(payload map[string]any) error {
		panic("kaboom")
	})
	bus.On("e1", "b", func(payload map[string]any) error {
		seen = append(seen, "b:e1")
		return nil
	})

	err := bus.Emit("e1", nil)
	if err == nil || !strings.Contains(err.Error(), "panicker: panic: kaboom") {
		t.Fatalf("expected recovered panic error, got %v", err)
	}
	if !reflect.DeepEqual(seen, []string{"a:e1", "b:e1"}) {
		t.Fatalf("expected remaining handlers to run, got %v", seen)
	}

	seen = nil
	bus.Off("e1", "panicker")
	bus.Off("e1", "a")
	if err := bus.Emit("e1", nil); err != nil {
		t.Fatalf("emit after Off: %v", err)
	}
	if !reflect.DeepEqual(seen, []string{"b:e1"}) {
		t.Fatalf("after Off e1/a: %v", seen)
	}
	// a's e2 handler should still be active until OffPlugin.
	seen = nil
	if err := bus.Emit("e2", nil); err != nil {
		t.Fatalf("emit e2: %v", err)
	}
	if !reflect.DeepEqual(seen, []string{"a:e2"}) {
		t.Fatalf("expected a:e2 still active, got %v", seen)
	}
	seen = nil
	bus.OffPlugin("a")
	if err := bus.Emit("e2", nil); err != nil {
		t.Fatalf("emit e2 after OffPlugin: %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("expected no handlers after OffPlugin, got %v", seen)
	}
}

func TestDefaultBus(t *testing.T) {
	SetDefaultBus(nil)
	defer SetDefaultBus(nil)

	if err := EmitDefault(EventBeforeTask, map[string]any{"id": 1}); err != nil {
		t.Fatalf("EmitDefault nil bus: %v", err)
	}
	bus := NewHookBus()
	got := false
	bus.On(EventBeforeTask, "listener", func(payload map[string]any) error {
		got = payload["id"] == 42
		return nil
	})
	SetDefaultBus(bus)
	if err := EmitDefault(EventBeforeTask, map[string]any{"id": 42}); err != nil {
		t.Fatalf("EmitDefault: %v", err)
	}
	if !got {
		t.Fatal("default bus handler did not run")
	}
}

func TestDiscoverProfileAndLoadProfileLazy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	marker := filepath.Join(t.TempDir(), "spawned")

	extDir := filepath.Join(PluginsDir(), "lazyplug")
	writeFile(t, filepath.Join(extDir, "plugin.json"), fmt.Sprintf(
		`{"name":"lazyplug","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1","HARNESS2_TEST_SPAWN_MARKER":%q},"hooks":["after_task"]}`,
		os.Args[0], marker,
	))

	p := Profile{
		Name:    "lazy",
		Plugins: []string{"lazyplug"},
		Config: map[string]any{
			"lazyplug": map[string]any{"CUSTOM_INT": 123, "CUSTOM_BOOL": true},
		},
		Env: map[string]string{"PROFILE_ENV": "from-profile"},
	}
	manifests, err := DiscoverProfile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifests) != 1 || manifests[0].Name != "lazyplug" || manifests[0].Config["CUSTOM_INT"] != 123 {
		t.Fatalf("DiscoverProfile: %+v", manifests)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("DiscoverProfile spawned subprocess")
	}

	r := NewRegistry()
	defer r.Close()
	names, err := r.LoadProfileLazy(p)
	if err != nil || !reflect.DeepEqual(names, []string{"lazyplug"}) {
		t.Fatalf("LoadProfileLazy: %v %v", names, err)
	}
	if got := r.List(); len(got) != 1 || got[0].Name != "lazyplug" {
		t.Fatalf("List after lazy load: %+v", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("LoadProfileLazy spawned subprocess before use")
	}

	// First CallTool lazily starts the subprocess and applies merged env/config.
	val, err := r.CallTool("lazyplug", "getenv", map[string]any{"key": "PROFILE_ENV"})
	if err != nil || val != "from-profile" {
		t.Fatalf("PROFILE_ENV: %q err=%v", val, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("expected spawn marker after CallTool: %v", err)
	}
	intVal, err := r.CallTool("lazyplug", "getenv", map[string]any{"key": "CUSTOM_INT"})
	if err != nil || intVal != "123" {
		t.Fatalf("CUSTOM_INT: %q err=%v", intVal, err)
	}
	boolVal, err := r.CallTool("lazyplug", "getenv", map[string]any{"key": "CUSTOM_BOOL"})
	if err != nil || boolVal != "true" {
		t.Fatalf("CUSTOM_BOOL: %q err=%v", boolVal, err)
	}
}

func TestRelativeEntryAndEnvScrubbing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	t.Setenv("OPENAI_API_KEY", "super-secret-parent-key")

	extDir := filepath.Join(PluginsDir(), "relplug")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "fake-server"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	copyTestBinary(t, os.Args[0], filepath.Join(extDir, binName))
	writeFile(t, filepath.Join(extDir, "plugin.json"), fmt.Sprintf(
		`{"name":"relplug","kind":"tool","entry":"./%s","config":{"HARNESS2_TEST_MCP":"1"}}`, binName,
	))

	r := NewRegistry()
	defer r.Close()
	names, err := r.LoadDir(PluginsDir())
	if err != nil || !reflect.DeepEqual(names, []string{"relplug"}) {
		t.Fatalf("LoadDir relative entry: %v %v", names, err)
	}
	wd, err := r.CallTool("relplug", "getwd", nil)
	if err != nil {
		t.Fatal(err)
	}
	absExt, _ := filepath.Abs(extDir)
	absWD, _ := filepath.Abs(wd)
	if r, err := filepath.EvalSymlinks(absExt); err == nil {
		absExt = r
	}
	if r, err := filepath.EvalSymlinks(absWD); err == nil {
		absWD = r
	}
	if !strings.EqualFold(absWD, absExt) {
		t.Fatalf("cmd.Dir = %q, want %q", absWD, absExt)
	}
	leaked, err := r.CallTool("relplug", "getenv", map[string]any{"key": "OPENAI_API_KEY"})
	if err != nil || leaked != "" {
		t.Fatalf("expected OPENAI_API_KEY scrubbed, got %q err=%v", leaked, err)
	}
	// Verify server-initiated unsupported request received JSON-RPC -32601.
	if _, err := r.Tools("relplug"); err != nil {
		t.Fatal(err)
	}
	code, err := r.CallTool("relplug", "unsupportedcode", nil)
	if err != nil || code != "-32601" {
		t.Fatalf("expected -32601 reply to unsupported server request, got %q err=%v", code, err)
	}
}

func copyTestBinary(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUTF8BOMStripping(t *testing.T) {
	bom := "\xef\xbb\xbf"
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)

	plugDir := filepath.Join(PluginsDir(), "bomplug")
	writeFile(t, filepath.Join(plugDir, "plugin.json"), bom+`{"name":"bomplug","kind":"tool","entry":"echo"}`)
	m, err := ReadManifest(plugDir)
	if err != nil || m.Name != "bomplug" {
		t.Fatalf("ReadManifest BOM: %+v err=%v", m, err)
	}

	writeFile(t, filepath.Join(plugDir, "bundle.json"), bom+`{"name":"bombundle","plugins":["."]}`)
	if _, err := readBundle(filepath.Join(plugDir, "bundle.json")); err != nil {
		t.Fatalf("readBundle BOM: %v", err)
	}

	writeFile(t, filepath.Join(ProfilesDir(), "bomprof.json"), bom+`{"name":"bomprof","plugins":["bomplug"]}`)
	p, err := LoadProfile("bomprof")
	if err != nil || p.Name != "bomprof" {
		t.Fatalf("LoadProfile BOM: %+v err=%v", p, err)
	}

	emptyNameDir := t.TempDir()
	writeFile(t, filepath.Join(emptyNameDir, "plugin.json"), `{"kind":"tool","entry":"echo"}`)
	if _, err := ReadManifest(emptyNameDir); err == nil {
		t.Fatal("expected ReadManifest to reject empty name")
	}
}

func TestPathTraversalRejection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	r := NewRegistry()

	if _, err := LoadProfile("../evil"); err == nil {
		t.Fatal("expected LoadProfile traversal error")
	}
	if err := SaveProfile(Profile{Name: "../evil", Plugins: []string{"*"}}); err == nil {
		t.Fatal("expected SaveProfile traversal error")
	}
	if _, err := r.LoadProfilePlugins(Profile{Name: "p", Plugins: []string{"../evil"}}); err == nil {
		t.Fatal("expected LoadProfilePlugins traversal error")
	}
	if _, err := DiscoverProfile(Profile{Name: "p", Plugins: []string{"../evil"}}); err == nil {
		t.Fatal("expected DiscoverProfile traversal error")
	}
	if _, err := r.LoadProfileLazy(Profile{Name: "p", Plugins: []string{"../evil"}}); err == nil {
		t.Fatal("expected LoadProfileLazy traversal error")
	}

	// Bundle with traversal path in plugins list.
	badBundle := t.TempDir()
	writeFile(t, filepath.Join(badBundle, "bundle.json"), `{"name":"good","plugins":["../escape"]}`)
	if _, err := r.InstallBundle(badBundle); err == nil {
		t.Fatal("expected InstallBundle traversal error")
	}
	// Bundle with traversal in name.
	badNameBundle := t.TempDir()
	writeFile(t, filepath.Join(badNameBundle, "bundle.json"), `{"name":"../escape","plugins":["p"]}`)
	if _, err := r.InstallBundle(badNameBundle); err == nil {
		t.Fatal("expected InstallBundle name traversal error")
	}

	// LoadDir with bundle.json referencing escaping path.
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "evilbundle", "bundle.json"), `{"name":"evilbundle","plugins":["../escape"]}`)
	if _, err := r.LoadDir(root); err == nil {
		t.Fatal("expected LoadDir bundle traversal error")
	}
}

func TestMCPClientInitTimeout(t *testing.T) {
	oldInit := MCPInitTimeout
	MCPInitTimeout = 300 * time.Millisecond
	t.Cleanup(func() { MCPInitTimeout = oldInit })

	start := time.Now()
	_, err := StartMCPClient(os.Args[0], nil, map[string]any{
		"HARNESS2_TEST_MCP":      "1",
		"HARNESS2_TEST_MCP_MODE": "hang",
	})
	if err == nil {
		t.Fatal("expected timeout error from hung server")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout message, got %v", err)
	}
	if !strings.Contains(err.Error(), "fake hang stderr message") {
		t.Fatalf("expected captured stderr in error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestInstallBundleSinglePlugin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)

	src := t.TempDir()
	writeFile(t, filepath.Join(src, "plugin.json"), fmt.Sprintf(
		`{"name":"solo","version":"2.0","description":"single plugin","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`,
		os.Args[0],
	))
	writeFile(t, filepath.Join(src, "extra.txt"), "hello")

	r := NewRegistry()
	defer r.Close()
	b, err := r.InstallBundle(src)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "solo" || b.Version != "2.0" || b.Description != "single plugin" || !reflect.DeepEqual(b.Plugins, []string{"."}) {
		t.Fatalf("single plugin bundle: %+v", b)
	}
	if data, err := os.ReadFile(filepath.Join(PluginsDir(), "solo", "extra.txt")); err != nil || string(data) != "hello" {
		t.Fatalf("extra.txt not copied: %q %v", data, err)
	}
	names, err := r.LoadDir(PluginsDir())
	if err != nil || !reflect.DeepEqual(names, []string{"solo"}) {
		t.Fatalf("LoadDir after single install: %v %v", names, err)
	}
}

func TestRegistryReloadProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)

	r := NewRegistry()
	defer r.Close()

	builtinDisposed := false
	if err := r.Register(Manifest{Name: "builtin-tool", Kind: KindTool}, &FuncPlugin{
		DisposeFn: func() error {
			builtinDisposed = true
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(PluginsDir(), "keep", "plugin.json"), fmt.Sprintf(
		`{"name":"keep","version":"1.0","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`,
		os.Args[0],
	))
	writeFile(t, filepath.Join(PluginsDir(), "update", "plugin.json"), fmt.Sprintf(
		`{"name":"update","version":"1.0","kind":"tool","entry":%q,"args":["--v1"],"config":{"HARNESS2_TEST_MCP":"1"},"hooks":["after_task"]}`,
		os.Args[0],
	))
	writeFile(t, filepath.Join(PluginsDir(), "drop", "plugin.json"), fmt.Sprintf(
		`{"name":"drop","version":"1.0","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`,
		os.Args[0],
	))

	p := Profile{
		Name:    "default",
		Plugins: []string{"*"},
		Config: map[string]any{
			"update": map[string]any{"OVERRIDE_ENV": "yes"},
		},
		Env: map[string]string{"RELOAD_ENV": "v1"},
	}

	if _, err := r.LoadProfileLazy(p); err != nil {
		t.Fatal(err)
	}

	// Start all three external plugins so we can verify live *MCPClient handling.
	for _, name := range []string{"keep", "update", "drop"} {
		if _, err := r.Tools(name); err != nil {
			t.Fatalf("start %s: %v", name, err)
		}
	}

	keepBefore := loadedClient(t, r, "keep")
	updateBefore := loadedClient(t, r, "update")
	dropBefore := loadedClient(t, r, "drop")
	if keepBefore == nil || updateBefore == nil || dropBefore == nil {
		t.Fatalf("expected live clients: keep=%v update=%v drop=%v", keepBefore, updateBefore, dropBefore)
	}

	// Unchanged reload keeps every external plugin live and emits non-nil empty slices.
	sameRes, err := r.ReloadProfile(p)
	if err != nil {
		t.Fatalf("unchanged ReloadProfile: %v", err)
	}
	if sameRes.Added == nil || sameRes.Removed == nil || sameRes.Kept == nil {
		t.Fatalf("expected non-nil slices in ReloadResult: %+v", sameRes)
	}
	if len(sameRes.Added) != 0 || len(sameRes.Removed) != 0 || !reflect.DeepEqual(sameRes.Kept, []string{"drop", "keep", "update"}) {
		t.Fatalf("unexpected unchanged ReloadResult: %+v", sameRes)
	}
	rawJSON, err := json.Marshal(sameRes)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawJSON), `"added":[]`) || !strings.Contains(string(rawJSON), `"removed":[]`) {
		t.Fatalf("expected empty JSON arrays, got %s", rawJSON)
	}
	keepAfterSame := loadedClient(t, r, "keep")
	if keepAfterSame != keepBefore {
		t.Fatal("unchanged reload replaced keep *MCPClient pointer")
	}

	// Mutate disk: update "update", remove "drop", add "added" (with spawn marker).
	writeFile(t, filepath.Join(PluginsDir(), "update", "plugin.json"), fmt.Sprintf(
		`{"name":"update","version":"2.0","kind":"tool","entry":%q,"args":["--v2"],"config":{"HARNESS2_TEST_MCP":"1"},"hooks":["after_task"]}`,
		os.Args[0],
	))
	if err := os.Remove(filepath.Join(PluginsDir(), "drop", "plugin.json")); err != nil {
		t.Fatal(err)
	}
	addedMarker := filepath.Join(t.TempDir(), "added-spawned")
	writeFile(t, filepath.Join(PluginsDir(), "added", "plugin.json"), fmt.Sprintf(
		`{"name":"added","version":"1.0","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1","HARNESS2_TEST_SPAWN_MARKER":%q}}`,
		os.Args[0], addedMarker,
	))

	res, err := r.ReloadProfile(p)
	if err != nil {
		t.Fatalf("ReloadProfile: %v", err)
	}
	if !reflect.DeepEqual(res.Added, []string{"added", "update"}) {
		t.Fatalf("Added = %v, want [added update]", res.Added)
	}
	if !reflect.DeepEqual(res.Removed, []string{"drop"}) {
		t.Fatalf("Removed = %v, want [drop]", res.Removed)
	}
	if !reflect.DeepEqual(res.Kept, []string{"keep"}) {
		t.Fatalf("Kept = %v, want [keep]", res.Kept)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("Errors = %v, want none", res.Errors)
	}

	// Verify live client identity & closures.
	r.mu.RLock()
	keepLoaded := r.plugins["keep"]
	updateLoaded := r.plugins["update"]
	addedLoaded := r.plugins["added"]
	_, hasDrop := r.plugins["drop"]
	_, hasBuiltin := r.plugins["builtin-tool"]
	r.mu.RUnlock()
	var keepAfter, updateAfter, addedAfter *MCPClient
	if keepLoaded != nil {
		keepLoaded.startMu.Lock()
		keepAfter = keepLoaded.client
		keepLoaded.startMu.Unlock()
	}
	if updateLoaded != nil {
		updateLoaded.startMu.Lock()
		updateAfter = updateLoaded.client
		updateLoaded.startMu.Unlock()
	}
	if addedLoaded != nil {
		addedLoaded.startMu.Lock()
		addedAfter = addedLoaded.client
		addedLoaded.startMu.Unlock()
	}

	if keepAfter != keepBefore {
		t.Fatal("keep *MCPClient pointer changed across reload")
	}
	if keepAfter.closed.Load() {
		t.Fatal("keep *MCPClient should remain open")
	}
	if !updateBefore.closed.Load() {
		t.Fatal("old update *MCPClient was not closed")
	}
	if !dropBefore.closed.Load() {
		t.Fatal("drop *MCPClient was not closed")
	}
	if err := os.RemoveAll(filepath.Join(PluginsDir(), "drop")); err != nil {
		t.Fatalf("drop directory still locked after reload: %v", err)
	}
	if hasDrop {
		t.Fatal("drop should have been removed from registry")
	}
	if !hasBuiltin || builtinDisposed {
		t.Fatalf("builtin plugin touched: hasBuiltin=%v disposed=%v", hasBuiltin, builtinDisposed)
	}
	if updateLoaded == nil || updateLoaded.manifest.Version != "2.0" || !reflect.DeepEqual(updateLoaded.manifest.Args, []string{"--v2"}) {
		t.Fatalf("updated manifest not applied: %+v", updateLoaded)
	}
	if updateAfter != nil {
		t.Fatal("changed plugin should be re-registered lazily")
	}
	if addedLoaded == nil || addedAfter != nil {
		t.Fatalf("added plugin should be registered lazily: %+v", addedLoaded)
	}
	if _, err := os.Stat(addedMarker); err == nil {
		t.Fatal("ReloadProfile spawned subprocess for added plugin")
	}

	// Confirm profile env and per-plugin config overrides apply on lazy start.
	val, err := r.CallTool("update", "getenv", map[string]any{"key": "OVERRIDE_ENV"})
	if err != nil || val != "yes" {
		t.Fatalf("OVERRIDE_ENV = %q err=%v", val, err)
	}
	envVal, err := r.CallTool("update", "getenv", map[string]any{"key": "RELOAD_ENV"})
	if err != nil || envVal != "v1" {
		t.Fatalf("RELOAD_ENV = %q err=%v", envVal, err)
	}

	// A malformed unrelated manifest records an error without tearing down valid plugins.
	writeFile(t, filepath.Join(PluginsDir(), "broken", "plugin.json"), `{not json`)
	errRes, err := r.ReloadProfile(p)
	if err != nil {
		t.Fatalf("ReloadProfile with broken manifest returned err: %v", err)
	}
	if len(errRes.Errors) == 0 {
		t.Fatalf("expected discovery error recorded in Errors: %+v", errRes)
	}
	if len(errRes.Removed) != 0 || errRes.Removed == nil {
		t.Fatalf("expected no plugins removed on discovery error: %+v", errRes)
	}
	if !reflect.DeepEqual(errRes.Kept, []string{"added", "keep", "update"}) {
		t.Fatalf("Kept on error = %v, want [added keep update]", errRes.Kept)
	}
	if _, ok := r.Get("builtin-tool"); !ok {
		t.Fatal("builtin plugin disappeared after discovery error")
	}
}

func TestDoctorProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)

	// Empty plugins directory returns non-nil empty slice.
	emptyEntries, err := DoctorProfile(Profile{Name: "empty", Plugins: []string{"*"}})
	if err != nil {
		t.Fatalf("empty DoctorProfile: %v", err)
	}
	if emptyEntries == nil || len(emptyEntries) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", emptyEntries)
	}

	writeFile(t, filepath.Join(PluginsDir(), "alpha-valid", "plugin.json"), fmt.Sprintf(
		`{"name":"alpha-valid","kind":"tool","entry":%q}`,
		os.Args[0],
	))
	writeFile(t, filepath.Join(PluginsDir(), "beta-missing-bin", "plugin.json"),
		`{"name":"beta-missing-bin","kind":"tool","entry":"harness2-nonexistent-binary-xyz-99999"}`,
	)
	writeFile(t, filepath.Join(PluginsDir(), "delta-dir-entry", "plugin.json"),
		`{"name":"delta-dir-entry","kind":"tool","entry":"./subdir"}`,
	)
	if err := os.MkdirAll(filepath.Join(PluginsDir(), "delta-dir-entry", "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(PluginsDir(), "epsilon-missing-fields", "plugin.json"),
		`{"name":"epsilon-missing-fields"}`,
	)
	writeFile(t, filepath.Join(PluginsDir(), "eta-rel-valid", "plugin.json"),
		`{"name":"eta-rel-valid","kind":"tool","entry":"./helper.bin"}`,
	)
	writeFile(t, filepath.Join(PluginsDir(), "eta-rel-valid", "helper.bin"), "stub")
	writeFile(t, filepath.Join(PluginsDir(), "gamma-traversal", "plugin.json"),
		`{"name":"gamma-traversal","kind":"tool","entry":"../../evil"}`,
	)
	writeFile(t, filepath.Join(PluginsDir(), "zeta-rel-missing", "plugin.json"),
		`{"name":"zeta-rel-missing","kind":"tool","entry":"./no-such-file"}`,
	)

	entries, err := DoctorProfile(Profile{Name: "doc", Plugins: []string{"*"}})
	if err != nil {
		t.Fatalf("DoctorProfile: %v", err)
	}
	byName := make(map[string]DoctorEntry, len(entries))
	var names []string
	for _, e := range entries {
		if e.Issues == nil {
			t.Fatalf("entry %q has nil Issues slice", e.Name)
		}
		names = append(names, e.Name)
		byName[e.Name] = e
	}
	wantOrder := []string{
		"alpha-valid",
		"beta-missing-bin",
		"delta-dir-entry",
		"epsilon-missing-fields",
		"eta-rel-valid",
		"gamma-traversal",
		"zeta-rel-missing",
	}
	if !reflect.DeepEqual(names, wantOrder) {
		t.Fatalf("order = %v, want %v", names, wantOrder)
	}

	alpha := byName["alpha-valid"]
	if !alpha.OK || len(alpha.Issues) != 0 {
		t.Fatalf("alpha-valid = %+v", alpha)
	}
	alphaJSON, err := json.Marshal(alpha)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(alphaJSON), `"issues":[]`) {
		t.Fatalf("expected non-null empty issues JSON, got %s", alphaJSON)
	}

	eta := byName["eta-rel-valid"]
	if !eta.OK || len(eta.Issues) != 0 {
		t.Fatalf("eta-rel-valid = %+v", eta)
	}

	beta := byName["beta-missing-bin"]
	if beta.OK || len(beta.Issues) == 0 {
		t.Fatalf("beta-missing-bin = %+v", beta)
	}

	gamma := byName["gamma-traversal"]
	if gamma.OK || len(gamma.Issues) == 0 || !strings.Contains(gamma.Issues[0], "escapes base directory") {
		t.Fatalf("gamma-traversal = %+v", gamma)
	}

	delta := byName["delta-dir-entry"]
	if delta.OK || len(delta.Issues) == 0 || !strings.Contains(delta.Issues[0], "directory") {
		t.Fatalf("delta-dir-entry = %+v", delta)
	}

	epsilon := byName["epsilon-missing-fields"]
	if epsilon.OK || len(epsilon.Issues) != 2 {
		t.Fatalf("epsilon-missing-fields = %+v", epsilon)
	}

	zeta := byName["zeta-rel-missing"]
	if zeta.OK || len(zeta.Issues) == 0 {
		t.Fatalf("zeta-rel-missing = %+v", zeta)
	}
}

func countLines(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

func waitForCondition(t *testing.T, timeout time.Duration, fn func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func loadedClient(t *testing.T, r *Registry, name string) *MCPClient {
	t.Helper()
	r.mu.RLock()
	l := r.plugins[name]
	r.mu.RUnlock()
	if l == nil {
		return nil
	}
	l.startMu.Lock()
	defer l.startMu.Unlock()
	return l.client
}

func healthByName(t *testing.T, r *Registry, name string) PluginHealth {
	t.Helper()
	for _, h := range r.Health() {
		if h.Name == name {
			return h
		}
	}
	t.Fatalf("plugin %q not found in Health()", name)
	return PluginHealth{}
}

func TestMCPClientAliveAndPing(t *testing.T) {
	var nilClient *MCPClient
	if nilClient.Alive() {
		t.Fatal("nil client should not be Alive")
	}
	if err := nilClient.Ping(50 * time.Millisecond); err == nil {
		t.Fatal("expected error pinging nil client")
	}

	c, err := StartMCPClient(os.Args[0], nil, map[string]any{"HARNESS2_TEST_MCP": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Alive() {
		t.Fatal("expected started client to be Alive")
	}
	if err := c.Ping(time.Second); err != nil {
		t.Fatalf("Ping(1s): %v", err)
	}
	if err := c.Ping(0); err != nil {
		t.Fatalf("Ping(default): %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if c.Alive() {
		t.Fatal("closed client should not be Alive")
	}
	if err := c.Ping(500 * time.Millisecond); err == nil {
		t.Fatal("expected error pinging closed client")
	}

	// Child crash marks client non-alive without calling Close.
	c2, err := StartMCPClient(os.Args[0], nil, map[string]any{"HARNESS2_TEST_MCP": "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if _, err := c2.CallTool("crash", nil); err == nil {
		t.Fatal("expected error from crashing tool")
	}
	if c2.Alive() {
		t.Fatal("crashed client should not be Alive")
	}
}

func TestCrashAndAutoRestart(t *testing.T) {
	oldWindow := RestartStabilityWindow
	RestartStabilityWindow = 0
	t.Cleanup(func() { RestartStabilityWindow = oldWindow })

	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	spawnLog := filepath.Join(t.TempDir(), "spawns.log")
	hookFile := filepath.Join(t.TempDir(), "hooks.jsonl")

	writeFile(t, filepath.Join(PluginsDir(), "sup", "plugin.json"), fmt.Sprintf(
		`{"name":"sup","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1","HARNESS2_TEST_SPAWN_LOG":%q,"HARNESS2_TEST_HOOK_FILE":%q},"hooks":["after_task"]}`,
		os.Args[0], spawnLog, hookFile,
	))

	r := NewRegistry()
	defer r.Close()
	if err := r.Register(Manifest{Name: "a-builtin", Kind: KindTool}, &FuncPlugin{}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LoadProfileLazy(Profile{Name: "sup", Plugins: []string{"sup"}}); err != nil {
		t.Fatal(err)
	}

	// Health must stay sorted and must not spawn lazy plugins.
	allHealth := r.Health()
	if len(allHealth) != 2 || allHealth[0].Name != "a-builtin" || allHealth[1].Name != "sup" {
		t.Fatalf("unexpected Health order: %+v", allHealth)
	}
	if allHealth[0].External || allHealth[0].Running || allHealth[0].Alive {
		t.Fatalf("unexpected builtin health: %+v", allHealth[0])
	}
	if !allHealth[1].External || allHealth[1].Running || allHealth[1].Alive || allHealth[1].Restarts != 0 || allHealth[1].FailCount != 0 {
		t.Fatalf("unexpected lazy health: %+v", allHealth[1])
	}
	if got := countLines(spawnLog); got != 0 {
		t.Fatalf("Health() spawned %d subprocesses", got)
	}

	// First start.
	pid1, err := r.CallTool("sup", "pid", nil)
	if err != nil || pid1 == "" {
		t.Fatalf("first pid: %q err=%v", pid1, err)
	}
	tools, err := r.Tools("sup")
	if err != nil || len(tools) != 2 {
		t.Fatalf("Tools: %v err=%v", tools, err)
	}
	if h := healthByName(t, r, "sup"); !h.Running || !h.Alive || h.Restarts != 0 || h.CachedTools != 2 {
		t.Fatalf("health after start: %+v", h)
	}

	// Mid-call crash returns an error without retrying, clears dead client and cache.
	if _, err := r.CallTool("sup", "crash", nil); err == nil {
		t.Fatal("expected error on mid-call crash")
	}
	if h := healthByName(t, r, "sup"); h.Running || h.Alive || h.Restarts != 1 || h.CachedTools != 0 {
		t.Fatalf("health after mid-call crash: %+v", h)
	}

	// Next CallTool restarts cleanly into a new PID.
	pid2, err := r.CallTool("sup", "pid", nil)
	if err != nil || pid2 == "" || pid2 == pid1 {
		t.Fatalf("restarted pid: pid1=%q pid2=%q err=%v", pid1, pid2, err)
	}
	if h := healthByName(t, r, "sup"); !h.Running || !h.Alive || h.Restarts != 1 {
		t.Fatalf("health after restart: %+v", h)
	}

	// Idle crash after reply: Tools() restarts automatically and succeeds.
	client2 := loadedClient(t, r, "sup")
	if got, err := r.CallTool("sup", "exit_after_reply", nil); err != nil || got != "bye" {
		t.Fatalf("exit_after_reply: %q err=%v", got, err)
	}
	waitForCondition(t, 2*time.Second, func() bool { return !client2.Alive() }, "child exit after reply")

	tools, err = r.Tools("sup")
	if err != nil || len(tools) != 2 {
		t.Fatalf("Tools after idle exit: %v err=%v", tools, err)
	}
	pid3, err := r.CallTool("sup", "pid", nil)
	if err != nil || pid3 == "" || pid3 == pid2 {
		t.Fatalf("pid after idle exit restart: pid2=%q pid3=%q err=%v", pid2, pid3, err)
	}
	if h := healthByName(t, r, "sup"); !h.Running || !h.Alive || h.Restarts < 2 {
		t.Fatalf("health after idle restart: %+v", h)
	}

	// Crash again, then emit a hook: subscribeExternalHooks must restart and deliver to the new client.
	if _, err := r.CallTool("sup", "crash", nil); err == nil {
		t.Fatal("expected error on second crash")
	}
	payload := AfterTaskPayload{Domain: "swe", TaskID: "t1", K: 2, Modes: []string{"agg"}, OK: true, Status: "ok"}
	if err := r.Bus().Emit(EventAfterTask, payload.ToMap()); err != nil {
		t.Fatalf("hook emit after crash: %v", err)
	}
	waitForCondition(t, 2*time.Second, func() bool { return countLines(hookFile) >= 1 }, "hook delivery after restart")
	hookBytes, err := os.ReadFile(hookFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hookBytes), `"event":"after_task"`) || !strings.Contains(string(hookBytes), `"task_id":"t1"`) {
		t.Fatalf("unexpected hook log: %s", hookBytes)
	}
	if got := countLines(spawnLog); got != 4 {
		t.Fatalf("spawn count = %d, want 4", got)
	}
}

func TestRestartBackoff(t *testing.T) {
	oldBase, oldMax := RestartBackoffBase, RestartBackoffMax
	t.Cleanup(func() {
		RestartBackoffBase = oldBase
		RestartBackoffMax = oldMax
	})

	RestartBackoffBase = 100 * time.Millisecond
	RestartBackoffMax = 350 * time.Millisecond
	want := map[int]time.Duration{
		0:   0,
		1:   100 * time.Millisecond,
		2:   200 * time.Millisecond,
		3:   350 * time.Millisecond,
		4:   350 * time.Millisecond,
		999: 350 * time.Millisecond,
	}
	for fc, wd := range want {
		if got := restartBackoff(fc); got != wd {
			t.Fatalf("restartBackoff(%d) = %s, want %s", fc, got, wd)
		}
	}
	RestartBackoffBase = 0
	if got := restartBackoff(1); got != 0 {
		t.Fatalf("restartBackoff with zero base = %s, want 0", got)
	}
	RestartBackoffBase = 500 * time.Millisecond
	RestartBackoffMax = 120 * time.Millisecond
	if got := restartBackoff(1); got != 120*time.Millisecond {
		t.Fatalf("restartBackoff with base > max = %s, want 120ms", got)
	}

	// Integration: failing lazy plugin uses exponential backoff and caches error inside window.
	RestartBackoffBase = 120 * time.Millisecond
	RestartBackoffMax = 500 * time.Millisecond
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	spawnLog := filepath.Join(t.TempDir(), "fail-spawns.log")

	writeFile(t, filepath.Join(PluginsDir(), "flaky", "plugin.json"), fmt.Sprintf(
		`{"name":"flaky","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1","HARNESS2_TEST_MCP_MODE":"fail_init","HARNESS2_TEST_SPAWN_LOG":%q}}`,
		os.Args[0], spawnLog,
	))

	r := NewRegistry()
	defer r.Close()
	if _, err := r.LoadProfileLazy(Profile{Name: "flaky", Plugins: []string{"flaky"}}); err != nil {
		t.Fatal(err)
	}

	// Attempt 1 -> failCount=1, backoff=120ms.
	_, err1 := r.CallTool("flaky", "pid", nil)
	if err1 == nil {
		t.Fatal("expected start failure")
	}
	if spawns := countLines(spawnLog); spawns != 1 {
		t.Fatalf("spawns after attempt 1 = %d, want 1", spawns)
	}
	if h := healthByName(t, r, "flaky"); h.FailCount != 1 || h.LastError == "" {
		t.Fatalf("health after attempt 1: %+v", h)
	}

	// Immediate retry inside 120ms backoff window returns cached error without spawning.
	_, errCached := r.CallTool("flaky", "pid", nil)
	if errCached == nil || errCached.Error() != err1.Error() {
		t.Fatalf("expected cached error %v, got %v", err1, errCached)
	}
	if spawns := countLines(spawnLog); spawns != 1 {
		t.Fatalf("spawns inside backoff 1 = %d, want 1", spawns)
	}

	// Wait past 120ms -> attempt 2 spawns, failCount=2, backoff=240ms.
	time.Sleep(160 * time.Millisecond)
	if _, err := r.CallTool("flaky", "pid", nil); err == nil {
		t.Fatal("expected start failure on attempt 2")
	}
	if spawns := countLines(spawnLog); spawns != 2 {
		t.Fatalf("spawns after attempt 2 = %d, want 2", spawns)
	}
	if h := healthByName(t, r, "flaky"); h.FailCount != 2 {
		t.Fatalf("FailCount after attempt 2 = %d, want 2", h.FailCount)
	}

	// After 150ms we are still inside the doubled 240ms backoff window.
	time.Sleep(150 * time.Millisecond)
	if _, err := r.CallTool("flaky", "pid", nil); err == nil {
		t.Fatal("expected cached start failure inside doubled backoff")
	}
	if spawns := countLines(spawnLog); spawns != 2 {
		t.Fatalf("spawns inside doubled backoff = %d, want 2", spawns)
	}

	// Wait past remaining 240ms window -> attempt 3 spawns, failCount=3.
	time.Sleep(140 * time.Millisecond)
	if _, err := r.CallTool("flaky", "pid", nil); err == nil {
		t.Fatal("expected start failure on attempt 3")
	}
	if spawns := countLines(spawnLog); spawns != 3 {
		t.Fatalf("spawns after attempt 3 = %d, want 3", spawns)
	}
	if h := healthByName(t, r, "flaky"); h.FailCount != 3 {
		t.Fatalf("FailCount after attempt 3 = %d, want 3", h.FailCount)
	}
}

func TestToolsCacheTTLAndInvalidation(t *testing.T) {
	oldTTL := ToolsCacheTTL
	ToolsCacheTTL = 250 * time.Millisecond
	t.Cleanup(func() { ToolsCacheTTL = oldTTL })

	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	manifestPath := filepath.Join(PluginsDir(), "cached", "plugin.json")
	writeFile(t, manifestPath, fmt.Sprintf(
		`{"name":"cached","version":"1.0","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`,
		os.Args[0],
	))

	p := Profile{Name: "cache", Plugins: []string{"cached"}}
	r := NewRegistry()
	defer r.Close()
	if _, err := r.LoadProfileLazy(p); err != nil {
		t.Fatal(err)
	}

	// First Tools() populates cache; second hits cache without another RPC.
	tools1, err := r.Tools("cached")
	if err != nil || len(tools1) != 2 {
		t.Fatalf("tools1: %v err=%v", tools1, err)
	}
	// Mutate returned map and nested schema to verify deep cloning.
	tools1[0]["name"] = "corrupted"
	tools1[0]["inputSchema"].(map[string]any)["type"] = "array"

	tools2, err := r.Tools("cached")
	if err != nil || len(tools2) != 2 {
		t.Fatalf("tools2: %v err=%v", tools2, err)
	}
	if tools2[0]["name"] != "echo" || tools2[0]["inputSchema"].(map[string]any)["type"] != "object" {
		t.Fatalf("cache corrupted by caller mutation: %#v", tools2[0])
	}
	if cnt, err := r.CallTool("cached", "listcount", nil); err != nil || cnt != "1" {
		t.Fatalf("listcount after cache hit = %q err=%v, want 1", cnt, err)
	}

	// Explicit invalidation by name.
	r.InvalidateToolsCache("cached")
	if h := healthByName(t, r, "cached"); h.CachedTools != 0 {
		t.Fatalf("expected 0 cached tools after invalidate, got %d", h.CachedTools)
	}
	if _, err := r.Tools("cached"); err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.CallTool("cached", "listcount", nil); err != nil || cnt != "2" {
		t.Fatalf("listcount after named invalidate = %q err=%v, want 2", cnt, err)
	}

	// Explicit invalidation for all plugins.
	r.InvalidateToolsCache("")
	if _, err := r.Tools("cached"); err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.CallTool("cached", "listcount", nil); err != nil || cnt != "3" {
		t.Fatalf("listcount after global invalidate = %q err=%v, want 3", cnt, err)
	}

	// Server-sent notifications/tools/list_changed invalidates cache.
	if res, err := r.CallTool("cached", "notify_tools_changed", nil); err != nil || res != "ok" {
		t.Fatalf("notify_tools_changed: %q err=%v", res, err)
	}
	waitForCondition(t, 2*time.Second, func() bool {
		return healthByName(t, r, "cached").CachedTools == 0
	}, "tools cache invalidation from notification")
	if _, err := r.Tools("cached"); err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.CallTool("cached", "listcount", nil); err != nil || cnt != "4" {
		t.Fatalf("listcount after notification = %q err=%v, want 4", cnt, err)
	}

	// TTL expiration triggers refresh.
	time.Sleep(300 * time.Millisecond)
	if _, err := r.Tools("cached"); err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.CallTool("cached", "listcount", nil); err != nil || cnt != "5" {
		t.Fatalf("listcount after TTL expiry = %q err=%v, want 5", cnt, err)
	}

	// ReloadProfile clears cached tools when plugin manifest changes.
	writeFile(t, manifestPath, fmt.Sprintf(
		`{"name":"cached","version":"2.0","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`,
		os.Args[0],
	))
	if _, err := r.ReloadProfile(p); err != nil {
		t.Fatalf("ReloadProfile: %v", err)
	}
	if h := healthByName(t, r, "cached"); h.CachedTools != 0 {
		t.Fatalf("expected 0 cached tools after ReloadProfile, got %d", h.CachedTools)
	}
	if _, err := r.Tools("cached"); err != nil {
		t.Fatal(err)
	}
	if cnt, err := r.CallTool("cached", "listcount", nil); err != nil || cnt != "1" {
		t.Fatalf("listcount after ReloadProfile restart = %q err=%v, want 1", cnt, err)
	}
}

func TestCallToolWithTimeoutAndCancel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	spawnLog := filepath.Join(t.TempDir(), "timeout-spawns.log")

	writeFile(t, filepath.Join(PluginsDir(), "slow", "plugin.json"), fmt.Sprintf(
		`{"name":"slow","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1","HARNESS2_TEST_SPAWN_LOG":%q}}`,
		os.Args[0], spawnLog,
	))

	r := NewRegistry()
	defer r.Close()
	if err := r.Register(Manifest{Name: "b", Kind: KindTool}, &FuncPlugin{}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LoadProfileLazy(Profile{Name: "slow", Plugins: []string{"slow"}}); err != nil {
		t.Fatal(err)
	}

	// Builtin and unknown errors.
	if _, err := r.CallToolWithTimeout(context.Background(), "missing", "t", nil, time.Second); err == nil {
		t.Fatal("expected error for missing plugin")
	}
	if _, err := r.CallToolWithTimeout(context.Background(), "b", "t", nil, time.Second); err == nil {
		t.Fatal("expected error for builtin plugin")
	}

	// Pre-canceled context does not spawn lazy plugin.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if _, err := r.CallToolWithTimeout(preCtx, "slow", "pid", nil, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if got := countLines(spawnLog); got != 0 {
		t.Fatalf("pre-canceled call spawned %d subprocesses", got)
	}

	// Timeout returns timeout error and cleans up pending entry.
	start := time.Now()
	_, err := r.CallToolWithTimeout(context.Background(), "slow", "sleep", map[string]any{"ms": 1500}, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}

	client := loadedClient(t, r, "slow")
	if client == nil || !client.Alive() {
		t.Fatal("expected client to remain alive after request timeout")
	}
	client.mu.Lock()
	pendingAfterTimeout := len(client.pending)
	client.mu.Unlock()
	if pendingAfterTimeout != 0 {
		t.Fatalf("pending leaked after timeout: %d", pendingAfterTimeout)
	}

	// Context cancellation returns context.Canceled and cleans up pending entry.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	_, err = r.CallToolWithTimeout(ctx, "slow", "sleep", map[string]any{"ms": 1500}, 5*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	client.mu.Lock()
	pendingAfterCancel := len(client.pending)
	client.mu.Unlock()
	if pendingAfterCancel != 0 {
		t.Fatalf("pending leaked after cancel: %d", pendingAfterCancel)
	}

	// ListToolsWithTimeout honors canceled context.
	if _, err := client.ListToolsWithTimeout(preCtx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListToolsWithTimeout pre-canceled = %v, want context.Canceled", err)
	}
}

func TestTypedHookPayloads(t *testing.T) {
	wantEvents := []string{
		EventBeforeTask,
		EventAfterTask,
		EventAfterRollout,
		EventAfterSelection,
		EventBeforePropose,
		EventAfterPropose,
	}
	events := ValidHookEvents()
	if !reflect.DeepEqual(events, wantEvents) {
		t.Fatalf("ValidHookEvents() = %v, want %v", events, wantEvents)
	}
	events[0] = "mutated"
	if got := ValidHookEvents(); got[0] != EventBeforeTask {
		t.Fatalf("ValidHookEvents() returned shared slice: %v", got)
	}
	for _, ev := range wantEvents {
		if !IsValidHookEvent(ev) {
			t.Fatalf("expected IsValidHookEvent(%q) = true", ev)
		}
	}
	for _, bad := range []string{"", "unknown", "BEFORE_TASK"} {
		if IsValidHookEvent(bad) {
			t.Fatalf("expected IsValidHookEvent(%q) = false", bad)
		}
	}

	modes := []string{"agg", "seq"}
	bt := (BeforeTaskPayload{Domain: "d", TaskID: "t1", K: 3, Modes: modes}).ToMap()
	modes[0] = "changed"
	if !reflect.DeepEqual(bt, map[string]any{"domain": "d", "task_id": "t1", "k": 3, "modes": []string{"agg", "seq"}}) {
		t.Fatalf("BeforeTaskPayload.ToMap() = %#v", bt)
	}
	at := (AfterTaskPayload{Domain: "d", TaskID: "t1", K: 3, Modes: []string{"agg"}, OK: true, Status: "ok"}).ToMap()
	if !reflect.DeepEqual(at, map[string]any{"domain": "d", "task_id": "t1", "k": 3, "modes": []string{"agg"}, "ok": true, "status": "ok"}) {
		t.Fatalf("AfterTaskPayload.ToMap() = %#v", at)
	}
	ar := (AfterRolloutPayload{TaskID: "t1", Label: "r0", OK: false, RunID: "run-1"}).ToMap()
	if !reflect.DeepEqual(ar, map[string]any{"task_id": "t1", "label": "r0", "ok": false, "run_id": "run-1"}) {
		t.Fatalf("AfterRolloutPayload.ToMap() = %#v", ar)
	}
	as := (AfterSelectionPayload{TaskID: "t1", Mode: "agg", K: 2, ChosenLabel: "c1", OK: true}).ToMap()
	if !reflect.DeepEqual(as, map[string]any{"task_id": "t1", "mode": "agg", "k": 2, "chosen_label": "c1", "ok": true}) {
		t.Fatalf("AfterSelectionPayload.ToMap() = %#v", as)
	}
	bp := (BeforeProposePayload{Label: "p0", Channel: "api"}).ToMap()
	if !reflect.DeepEqual(bp, map[string]any{"label": "p0", "channel": "api"}) {
		t.Fatalf("BeforeProposePayload.ToMap() = %#v", bp)
	}
	ap := (AfterProposePayload{Label: "p0", Channel: "api", OK: true, CostUSD: 0.25, Attempts: 2}).ToMap()
	if !reflect.DeepEqual(ap, map[string]any{"label": "p0", "channel": "api", "ok": true, "cost_usd": 0.25, "attempts": 2}) {
		t.Fatalf("AfterProposePayload.ToMap() = %#v", ap)
	}
}

func TestBuildPluginEnvValidationAndProtected(t *testing.T) {
	scrubKeys := []string{
		"HARNESS2_MCP_TOKEN", "HARNESS2_EMBED_API_KEY", "HF_TOKEN",
		"GITLAB_TOKEN", "GL_TOKEN", "NPM_TOKEN", "DATABASE_URL", "DOCKER_AUTH_CONFIG",
	}
	for _, k := range scrubKeys {
		t.Setenv(k, "dummy-"+"val")
	}
	protectedKeys := []string{
		"PATHEXT", "PYTHONSTARTUP", "PYTHONHOME", "GOFLAGS", "JAVA_TOOL_OPTIONS",
		"LD_AUDIT", "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "GIT_CONFIG_GLOBAL",
		"GIT_EXEC_PATH", "DYLD_FRAMEWORK_PATH", "SHELL", "IFS",
	}
	cfg := map[string]any{
		"VALID_CFG_1":  "ok",
		"LD_PRELOAD=X": "evil",
		"BAD\x00KEY":   "evil",
		"1LEADING":     "evil",
		"BAD-KEY":      "evil",
		"BAD KEY":      "evil",
		"NEWLINE\n":    "evil",
		"":             "evil",
	}
	extra := map[string]string{
		"_VALID_EXTRA": "yes",
		"FOO=BAR":      "evil",
		"NULL\x00NAME": "evil",
	}
	for _, k := range protectedKeys {
		cfg[strings.ToLower(k)] = "injected-cfg"
		extra[k] = "injected-extra"
	}

	envMap := make(map[string]string)
	for _, kv := range buildPluginEnv(cfg, extra) {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed env entry: %q", kv)
		}
		if strings.ContainsAny(k, "=\x00") {
			t.Fatalf("env key contains '=' or NUL: %q", k)
		}
		envMap[k] = v
	}

	if envMap["VALID_CFG_1"] != "ok" || envMap["_VALID_EXTRA"] != "yes" {
		t.Fatalf("valid keys missing: VALID_CFG_1=%q _VALID_EXTRA=%q", envMap["VALID_CFG_1"], envMap["_VALID_EXTRA"])
	}
	for _, k := range scrubKeys {
		if _, exists := envMap[k]; exists {
			t.Fatalf("secret env var %q leaked into plugin env", k)
		}
	}
	for _, k := range protectedKeys {
		if v := envMap[k]; v == "injected-cfg" || v == "injected-extra" {
			t.Fatalf("protected env var %q was overridden with %q", k, v)
		}
	}
	for _, bad := range []string{"LD_PRELOAD=X", "BAD\x00KEY", "1LEADING", "BAD-KEY", "BAD KEY", "NEWLINE\n", "", "FOO=BAR", "NULL\x00NAME"} {
		if _, exists := envMap[bad]; exists {
			t.Fatalf("invalid env key %q leaked into plugin env", bad)
		}
	}
	for _, bad := range []string{"LD_PRELOAD", "FOO", "BAD", "BAD-KEY", "BAD KEY", "1LEADING", "NEWLINE", "NULL"} {
		if envMap[bad] == "evil" {
			t.Fatalf("malformed key %q injected into plugin env", bad)
		}
	}
}

func TestWriteJSONCtxCancelUnblocksWriterAndReaps(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	c := &MCPClient{
		stdinPipe: pw,
		stdin:     bufio.NewWriterSize(pw, 1),
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := c.writeJSONCtx(ctx, map[string]any{"msg": strings.Repeat("a", 64)}, time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("writeJSONCtx cancel took too long: %s", elapsed)
	}
	if !c.closed.Load() {
		t.Fatal("expected client marked closed after writeJSONCtx cancel")
	}
	waitForCondition(t, time.Second, func() bool {
		if c.writeMu.TryLock() {
			c.writeMu.Unlock()
			return true
		}
		return false
	}, "writeMu released after canceled write")

	// Verify Notify timeout kills and asynchronously reaps the stalled child process.
	oldNotify := MCPNotifyTimeout
	MCPNotifyTimeout = 80 * time.Millisecond
	t.Cleanup(func() { MCPNotifyTimeout = oldNotify })

	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "HARNESS2_TEST_MCP=1", "HARNESS2_TEST_MCP_MODE=hang")
	setPluginProcAttrs(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		t.Fatal(err)
	}
	hangClient := &MCPClient{
		cmd:        cmd,
		stdinPipe:  stdin,
		stdin:      bufio.NewWriter(stdin),
		stderr:     newTailBuffer(maxStderrBytes),
		pending:    map[string]chan rpcResponse{},
		readerDone: make(chan struct{}),
	}
	defer hangClient.Close()
	go hangClient.readLoop(stdout)

	err = hangClient.Notify("big", map[string]any{"data": strings.Repeat("x", 2<<20)})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected Notify timeout error, got %v", err)
	}
	if !hangClient.closed.Load() {
		t.Fatal("expected hangClient closed after Notify timeout")
	}
	waitForCondition(t, 5*time.Second, func() bool {
		return hangClient.reaped.Load()
	}, "killed child reaped after Notify timeout")
}

func TestCloseBoundsReaderDoneWait(t *testing.T) {
	oldTimeout := CloseReaderTimeout
	CloseReaderTimeout = 80 * time.Millisecond
	t.Cleanup(func() { CloseReaderTimeout = oldTimeout })

	c := &MCPClient{
		readerDone: make(chan struct{}), // never closed, simulating grandchild holding stdout open
	}
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Close hung waiting on readerDone for %s", elapsed)
	}
	if !c.closed.Load() {
		t.Fatal("expected client marked closed after Close")
	}
}

func TestRestartStormBackoff(t *testing.T) {
	oldWindow := RestartStabilityWindow
	oldBase := RestartBackoffBase
	oldMax := RestartBackoffMax
	RestartStabilityWindow = 500 * time.Millisecond
	RestartBackoffBase = time.Second
	RestartBackoffMax = 3 * time.Second
	t.Cleanup(func() {
		RestartStabilityWindow = oldWindow
		RestartBackoffBase = oldBase
		RestartBackoffMax = oldMax
	})

	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	spawnLog := filepath.Join(t.TempDir(), "storm-spawns.log")

	writeFile(t, filepath.Join(PluginsDir(), "storm", "plugin.json"), fmt.Sprintf(
		`{"name":"storm","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1","HARNESS2_TEST_SPAWN_LOG":%q}}`,
		os.Args[0], spawnLog,
	))

	r := NewRegistry()
	defer r.Close()
	if _, err := r.LoadProfileLazy(Profile{Name: "storm", Plugins: []string{"storm"}}); err != nil {
		t.Fatal(err)
	}

	backoffWindow := func() (time.Duration, time.Time) {
		r.mu.RLock()
		l := r.plugins["storm"]
		r.mu.RUnlock()
		l.startMu.Lock()
		defer l.startMu.Unlock()
		return l.backoffUntil.Sub(l.startErrAt), l.backoffUntil
	}

	// Start attempt 1 and crash before stability window -> failCount=1, backoff=1s.
	if _, err := r.CallTool("storm", "pid", nil); err != nil {
		t.Fatalf("start 1: %v", err)
	}
	if _, err := r.CallTool("storm", "crash", nil); err == nil {
		t.Fatal("expected crash 1 error")
	}
	if h := healthByName(t, r, "storm"); h.FailCount != 1 {
		t.Fatalf("FailCount after crash 1 = %d, want 1", h.FailCount)
	}
	d1, until1 := backoffWindow()
	if d1 != RestartBackoffBase {
		t.Fatalf("backoff duration after crash 1 = %s, want %s", d1, RestartBackoffBase)
	}
	if _, err := r.CallTool("storm", "pid", nil); err == nil {
		t.Fatal("expected backoff error immediately after crash 1")
	}
	if spawns := countLines(spawnLog); spawns != 1 {
		t.Fatalf("spawns inside backoff 1 = %d, want 1", spawns)
	}

	// Wait past backoff 1 -> attempt 2 initializes, failCount must NOT reset yet.
	if wait := time.Until(until1) + 40*time.Millisecond; wait > 0 {
		time.Sleep(wait)
	}
	if _, err := r.CallTool("storm", "pid", nil); err != nil {
		t.Fatalf("start 2: %v", err)
	}
	if spawns := countLines(spawnLog); spawns != 2 {
		t.Fatalf("spawns after start 2 = %d, want 2", spawns)
	}
	if h := healthByName(t, r, "storm"); h.FailCount != 1 {
		t.Fatalf("FailCount reset prematurely after initialize: %+v", h)
	}

	// Crash attempt 2 quickly -> failCount=2, backoff=2s.
	if _, err := r.CallTool("storm", "crash", nil); err == nil {
		t.Fatal("expected crash 2 error")
	}
	if h := healthByName(t, r, "storm"); h.FailCount != 2 {
		t.Fatalf("FailCount after crash 2 = %d, want 2", h.FailCount)
	}
	d2, until2 := backoffWindow()
	if d2 != 2*RestartBackoffBase {
		t.Fatalf("backoff duration after crash 2 = %s, want %s", d2, 2*RestartBackoffBase)
	}
	if _, err := r.CallTool("storm", "pid", nil); err == nil {
		t.Fatal("expected backoff error inside doubled 2s window")
	}
	if spawns := countLines(spawnLog); spawns != 2 {
		t.Fatalf("spawns inside backoff 2 = %d, want 2", spawns)
	}

	// Wait past remaining backoff -> attempt 3 stays alive past stability window, resetting failCount.
	if wait := time.Until(until2) + 40*time.Millisecond; wait > 0 {
		time.Sleep(wait)
	}
	if _, err := r.CallTool("storm", "pid", nil); err != nil {
		t.Fatalf("start 3: %v", err)
	}
	time.Sleep(RestartStabilityWindow + 50*time.Millisecond)
	if h := healthByName(t, r, "storm"); h.FailCount != 0 || !h.Alive {
		t.Fatalf("expected FailCount reset after stability window, got %+v", h)
	}

	// Crash after stability window resets state and allows immediate restart.
	if _, err := r.CallTool("storm", "crash", nil); err == nil {
		t.Fatal("expected crash 3 error")
	}
	if h := healthByName(t, r, "storm"); h.FailCount != 0 {
		t.Fatalf("expected FailCount 0 after stable crash, got %+v", h)
	}
	if _, err := r.CallTool("storm", "pid", nil); err != nil {
		t.Fatalf("immediate restart after stable crash failed: %v", err)
	}
	if spawns := countLines(spawnLog); spawns != 4 {
		t.Fatalf("spawns after restart = %d, want 4", spawns)
	}
}

func TestStaleOnToolsChangedClearedAndGuarded(t *testing.T) {
	oldWindow := RestartStabilityWindow
	RestartStabilityWindow = 0
	t.Cleanup(func() { RestartStabilityWindow = oldWindow })

	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	writeFile(t, filepath.Join(PluginsDir(), "cbplug", "plugin.json"), fmt.Sprintf(
		`{"name":"cbplug","kind":"tool","entry":%q,"config":{"HARNESS2_TEST_MCP":"1"}}`,
		os.Args[0],
	))

	r := NewRegistry()
	defer r.Close()
	if _, err := r.LoadProfileLazy(Profile{Name: "cbplug", Plugins: []string{"cbplug"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Tools("cbplug"); err != nil {
		t.Fatal(err)
	}
	client1 := loadedClient(t, r, "cbplug")
	client1.mu.Lock()
	staleCB := client1.onToolsChanged
	client1.mu.Unlock()
	if staleCB == nil {
		t.Fatal("expected onToolsChanged callback set on client1")
	}

	// Crash client1 and restart into client2 with fresh tools cache.
	if _, err := r.CallTool("cbplug", "crash", nil); err == nil {
		t.Fatal("expected crash error")
	}
	client1.mu.Lock()
	afterCB := client1.onToolsChanged
	client1.mu.Unlock()
	if afterCB != nil {
		t.Fatal("expected client1.onToolsChanged cleared in clearDeadClient")
	}

	if _, err := r.Tools("cbplug"); err != nil {
		t.Fatal(err)
	}
	if h := healthByName(t, r, "cbplug"); h.CachedTools != 2 {
		t.Fatalf("expected 2 cached tools on client2, got %d", h.CachedTools)
	}

	// Invoking the captured stale callback from client1 must not invalidate client2's cache.
	staleCB()
	if h := healthByName(t, r, "cbplug"); h.CachedTools != 2 {
		t.Fatalf("stale callback invalidated client2 tools cache: got %d", h.CachedTools)
	}
}

func TestKillPluginTreeGuardsInvalidPID(t *testing.T) {
	killPluginTree(nil)
	killPluginTree(&exec.Cmd{})
	killPluginTree(&exec.Cmd{Process: &os.Process{Pid: 0}})
	killPluginTree(&exec.Cmd{Process: &os.Process{Pid: -1}})
}
