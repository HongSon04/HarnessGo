package plugin

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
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
	if os.Getenv("HARNESS2_TEST_MCP_MODE") == "hang" {
		_, _ = fmt.Fprintln(os.Stderr, "fake hang stderr message")
		time.Sleep(30 * time.Second)
		return 0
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
	sentPing := false
	for in.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(in.Bytes(), &msg); err != nil {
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
		case "notifications/initialized", "harness2/hook":
			// notifications carry no id and get no reply
		case "tools/list":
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

	r.mu.RLock()
	keepBefore := r.plugins["keep"].client
	updateBefore := r.plugins["update"].client
	dropBefore := r.plugins["drop"].client
	r.mu.RUnlock()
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
	r.mu.RLock()
	keepAfterSame := r.plugins["keep"].client
	r.mu.RUnlock()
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
	keepAfter := r.plugins["keep"].client
	updateLoaded := r.plugins["update"]
	addedLoaded := r.plugins["added"]
	_, hasDrop := r.plugins["drop"]
	_, hasBuiltin := r.plugins["builtin-tool"]
	r.mu.RUnlock()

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
	if updateLoaded.client != nil {
		t.Fatal("changed plugin should be re-registered lazily")
	}
	if addedLoaded == nil || addedLoaded.client != nil {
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
