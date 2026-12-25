package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const daemonTestHelperEnv = "HARNESS2_DAEMON_TEST_HELPER"

// TestDaemonHelperProcess re-execs the test binary as a real detached child
// running cmdMCP (or immediately exiting for stale-PID tests) without requiring
// a separate `go build`.
func TestDaemonHelperProcess(t *testing.T) {
	mode := os.Getenv(daemonTestHelperEnv)
	if mode == "" {
		return
	}
	if mode == "exit" {
		os.Exit(0)
	}
	if mode != "1" {
		return
	}
	idx := -1
	for i, arg := range os.Args {
		if arg == "--" {
			idx = i
			break
		}
	}
	if idx < 0 {
		os.Exit(2)
	}
	os.Exit(cmdMCP(os.Args[idx+1:]))
}

func installDaemonTestHelper(t *testing.T, capturedArgs *[][]string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	orig := buildDaemonCmd
	buildDaemonCmd = func(mcpArgs []string) (*exec.Cmd, error) {
		if capturedArgs != nil {
			cp := append([]string(nil), mcpArgs...)
			*capturedArgs = append(*capturedArgs, cp)
		}
		args := make([]string, 0, 2+len(mcpArgs))
		args = append(args, "-test.run=^TestDaemonHelperProcess$", "--")
		args = append(args, mcpArgs...)
		cmd := exec.Command(exe, args...)
		cmd.Env = append(os.Environ(), daemonTestHelperEnv+"=1")
		return cmd, nil
	}
	t.Cleanup(func() {
		buildDaemonCmd = orig
	})
}

func reserveFreeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func spawnExitedPID(t *testing.T) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestDaemonHelperProcess$")
	cmd.Env = append(os.Environ(), daemonTestHelperEnv+"=exit")
	if err := cmd.Run(); err != nil {
		t.Fatalf("spawnExitedPID helper failed: %v", err)
	}
	pid := cmd.Process.Pid
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && isDaemonProcessAlive(pid) {
		time.Sleep(20 * time.Millisecond)
	}
	return pid
}

func cleanupDaemonInTest(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		var out, errBuf bytes.Buffer
		_ = runDaemon([]string{"stop"}, &out, &errBuf)
		if st, found, err := readDaemonState(daemonStatePath()); found && err == nil && st.PID > 0 {
			_ = terminateDaemonProcess(st.PID)
			_ = os.Remove(daemonStatePath())
		}
	})
}

func TestDaemonLifecycleAuthIsolationAndIdempotency(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	t.Setenv("HARNESS2_MCP_TOKEN", "")

	var spawnedArgs [][]string
	installDaemonTestHelper(t, &spawnedArgs)
	cleanupDaemonInTest(t)

	addr := reserveFreeLoopbackAddr(t)
	secretTok := "tok_daemon_" + strings.Repeat("x", 24)

	// 1. Start daemon with --auth-token and --read-only.
	var startOut, startErr bytes.Buffer
	rc := runDaemon([]string{"start", "--http", addr, "--auth-token", secretTok, "--read-only", "--json"}, &startOut, &startErr)
	if rc != 0 {
		t.Fatalf("daemon start failed rc=%d stderr=%q stdout=%q", rc, startErr.String(), startOut.String())
	}
	var startRep daemonStartReport
	if err := json.Unmarshal(startOut.Bytes(), &startRep); err != nil {
		t.Fatalf("decode start JSON %q: %v", startOut.String(), err)
	}
	if !startRep.Running || !startRep.Healthy || startRep.AlreadyRunning || startRep.PID <= 0 || !startRep.ReadOnly {
		t.Fatalf("unexpected start report: %+v", startRep)
	}
	if startRep.URL != "http://"+addr+"/mcp" || startRep.UIURL != "http://"+addr+"/ui/" {
		t.Fatalf("unexpected URLs: %+v", startRep)
	}

	// SECURITY: verify auth token was NOT passed in child command-line args.
	if len(spawnedArgs) != 1 {
		t.Fatalf("expected 1 spawned daemon process, got %d", len(spawnedArgs))
	}
	for _, a := range spawnedArgs[0] {
		if strings.Contains(a, "auth-token") || strings.Contains(a, secretTok) {
			t.Fatalf("auth token leaked into child CLI args: %v", spawnedArgs[0])
		}
	}

	// SECURITY: verify daemon.json exists, is BOM-free, and does NOT contain auth token.
	rawState, err := os.ReadFile(daemonStatePath())
	if err != nil {
		t.Fatalf("read daemon.json: %v", err)
	}
	if bytes.HasPrefix(rawState, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("daemon.json must not have UTF-8 BOM")
	}
	if strings.Contains(string(rawState), secretTok) {
		t.Fatalf("SECURITY FAILURE: daemon.json contains auth token!")
	}
	var persisted daemonState
	if err := json.Unmarshal(rawState, &persisted); err != nil {
		t.Fatalf("parse daemon.json: %v", err)
	}
	if persisted.PID != startRep.PID || persisted.Addr != addr || persisted.Version != version || !persisted.ReadOnly {
		t.Fatalf("unexpected daemon.json contents: %+v", persisted)
	}

	// Verify child received HARNESS2_MCP_TOKEN via env and enforces Bearer auth on /mcp.
	unauthResp := doMCPHTTP(t, http.MethodPost, startRep.URL,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`, nil)
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Bearer token, got %d", unauthResp.StatusCode)
	}
	authResp := doMCPHTTP(t, http.MethodPost, startRep.URL,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		map[string]string{"Authorization": "Bearer " + secretTok})
	_ = authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with Bearer token, got %d", authResp.StatusCode)
	}

	// 2. Status reports running & healthy.
	var stOut, stErr bytes.Buffer
	if rc := runDaemon([]string{"status", "--json"}, &stOut, &stErr); rc != 0 {
		t.Fatalf("daemon status failed rc=%d stderr=%q", rc, stErr.String())
	}
	var stRep daemonStatusReport
	if err := json.Unmarshal(stOut.Bytes(), &stRep); err != nil {
		t.Fatalf("decode status JSON %q: %v", stOut.String(), err)
	}
	if !stRep.Running || stRep.Stale || !stRep.Healthy || stRep.PID != startRep.PID || stRep.TLS || !stRep.ReadOnly {
		t.Fatalf("unexpected status report: %+v", stRep)
	}

	// 3. Idempotent 2nd start reports already running without spawning another process.
	var start2Out, start2Err bytes.Buffer
	if rc := runDaemon([]string{"start", "--http", addr, "--json"}, &start2Out, &start2Err); rc != 0 {
		t.Fatalf("2nd daemon start failed rc=%d stderr=%q", rc, start2Err.String())
	}
	var start2Rep daemonStartReport
	if err := json.Unmarshal(start2Out.Bytes(), &start2Rep); err != nil {
		t.Fatalf("decode 2nd start JSON: %v", err)
	}
	if !start2Rep.AlreadyRunning || start2Rep.PID != startRep.PID || len(spawnedArgs) != 1 {
		t.Fatalf("2nd start was not idempotent: rep=%+v spawns=%d", start2Rep, len(spawnedArgs))
	}

	// 4. Stop terminates process and removes daemon.json.
	var stopOut, stopErr bytes.Buffer
	if rc := runDaemon([]string{"stop", "--json"}, &stopOut, &stopErr); rc != 0 {
		t.Fatalf("daemon stop failed rc=%d stderr=%q", rc, stopErr.String())
	}
	var stopRep daemonStopReport
	if err := json.Unmarshal(stopOut.Bytes(), &stopRep); err != nil {
		t.Fatalf("decode stop JSON: %v", err)
	}
	if !stopRep.Stopped || !stopRep.WasRunning || stopRep.PID != startRep.PID {
		t.Fatalf("unexpected stop report: %+v", stopRep)
	}
	if _, err := os.Stat(daemonStatePath()); !os.IsNotExist(err) {
		t.Fatalf("daemon.json still exists after stop: err=%v", err)
	}
	if isDaemonProcessAlive(startRep.PID) {
		t.Fatalf("daemon pid %d still alive after stop", startRep.PID)
	}

	// 5. Status after stop reports stopped.
	var stAfterOut, stAfterErr bytes.Buffer
	if rc := runDaemon([]string{"status", "--json"}, &stAfterOut, &stAfterErr); rc != 0 {
		t.Fatalf("status after stop failed rc=%d", rc)
	}
	var stAfter daemonStatusReport
	if err := json.Unmarshal(stAfterOut.Bytes(), &stAfter); err != nil {
		t.Fatalf("decode post-stop status JSON: %v", err)
	}
	if stAfter.Running || stAfter.Stale || stAfter.Healthy || stAfter.PID != 0 {
		t.Fatalf("expected stopped status, got %+v", stAfter)
	}

	// 6. Second stop is idempotent.
	var stop2Out, stop2Err bytes.Buffer
	if rc := runDaemon([]string{"stop", "--json"}, &stop2Out, &stop2Err); rc != 0 {
		t.Fatalf("idempotent 2nd stop failed rc=%d stderr=%q", rc, stop2Err.String())
	}
	var stop2Rep daemonStopReport
	if err := json.Unmarshal(stop2Out.Bytes(), &stop2Rep); err != nil {
		t.Fatalf("decode 2nd stop JSON: %v", err)
	}
	if !stop2Rep.Stopped || stop2Rep.WasRunning {
		t.Fatalf("expected idempotent already-stopped report, got %+v", stop2Rep)
	}
}

func TestDaemonStalePIDCleanupAndRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	t.Setenv("HARNESS2_MCP_TOKEN", "")
	installDaemonTestHelper(t, nil)
	cleanupDaemonInTest(t)

	deadPID := spawnExitedPID(t)
	staleAddr := reserveFreeLoopbackAddr(t)
	if err := writeDaemonState(daemonStatePath(), daemonState{
		PID:       deadPID,
		Addr:      staleAddr,
		URL:       "http://" + staleAddr + "/mcp",
		UIURL:     "http://" + staleAddr + "/ui/",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Version:   version,
		LogPath:   daemonLogPath(),
	}); err != nil {
		t.Fatalf("write stale daemon.json: %v", err)
	}

	// Status must detect stale state.
	var stOut, stErr bytes.Buffer
	if rc := runDaemon([]string{"status", "--json"}, &stOut, &stErr); rc != 0 {
		t.Fatalf("status on stale state failed rc=%d", rc)
	}
	var stRep daemonStatusReport
	if err := json.Unmarshal(stOut.Bytes(), &stRep); err != nil {
		t.Fatalf("decode stale status JSON: %v", err)
	}
	if stRep.Running || !stRep.Stale || stRep.Healthy || stRep.PID != deadPID {
		t.Fatalf("expected stale status for dead pid %d, got %+v", deadPID, stRep)
	}

	// Start cleans up stale daemon.json and launches a healthy replacement.
	freshAddr := reserveFreeLoopbackAddr(t)
	var startOut, startErr bytes.Buffer
	if rc := runDaemon([]string{"start", "--http", freshAddr, "--json"}, &startOut, &startErr); rc != 0 {
		t.Fatalf("start after stale state failed rc=%d stderr=%q", rc, startErr.String())
	}
	var startRep daemonStartReport
	if err := json.Unmarshal(startOut.Bytes(), &startRep); err != nil {
		t.Fatalf("decode fresh start JSON: %v", err)
	}
	if !startRep.Running || !startRep.Healthy || startRep.AlreadyRunning || startRep.PID == deadPID {
		t.Fatalf("expected fresh running daemon, got %+v", startRep)
	}

	// Clean stop.
	var stopOut, stopErr bytes.Buffer
	if rc := runDaemon([]string{"stop"}, &stopOut, &stopErr); rc != 0 {
		t.Fatalf("stop failed rc=%d stderr=%q", rc, stopErr.String())
	}
}

func TestDaemonTLSStartStatusStop(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	t.Setenv("HARNESS2_MCP_TOKEN", "")
	installDaemonTestHelper(t, nil)
	cleanupDaemonInTest(t)

	certPath, keyPath, _ := generateTestLocalhostTLS(t, t.TempDir())
	addr := reserveFreeLoopbackAddr(t)

	var startOut, startErr bytes.Buffer
	rc := runDaemon([]string{"start", "--http", addr, "--tls-cert", certPath, "--tls-key", keyPath, "--json"}, &startOut, &startErr)
	if rc != 0 {
		t.Fatalf("TLS daemon start failed rc=%d stderr=%q", rc, startErr.String())
	}
	var startRep daemonStartReport
	if err := json.Unmarshal(startOut.Bytes(), &startRep); err != nil {
		t.Fatalf("decode TLS start JSON: %v", err)
	}
	if !startRep.Running || !startRep.Healthy || !startRep.TLS || !strings.HasPrefix(startRep.URL, "https://") || !strings.HasPrefix(startRep.UIURL, "https://") {
		t.Fatalf("unexpected TLS start report: %+v", startRep)
	}

	var stOut, stErr bytes.Buffer
	if rc := runDaemon([]string{"status", "--json"}, &stOut, &stErr); rc != 0 {
		t.Fatalf("TLS status failed rc=%d stderr=%q", rc, stErr.String())
	}
	var stRep daemonStatusReport
	if err := json.Unmarshal(stOut.Bytes(), &stRep); err != nil {
		t.Fatalf("decode TLS status JSON: %v", err)
	}
	if !stRep.Running || !stRep.Healthy || !stRep.TLS {
		t.Fatalf("unexpected TLS status report: %+v", stRep)
	}

	var stopOut, stopErr bytes.Buffer
	if rc := runDaemon([]string{"stop", "--json"}, &stopOut, &stopErr); rc != 0 {
		t.Fatalf("TLS stop failed rc=%d stderr=%q", rc, stopErr.String())
	}
}

func TestDaemonStartupFailureAndFlagValidation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HARNESS2_HOME", home)
	t.Setenv("HARNESS2_MCP_TOKEN", "")
	installDaemonTestHelper(t, nil)
	cleanupDaemonInTest(t)

	// Invalid subcommands / flags must fail cleanly.
	for _, args := range [][]string{
		{},
		{"bogus"},
		{"start", "--unknown-flag"},
		{"start", "--http", "0.0.0.0:8787"},
		{"start", "--tls-cert", filepath.Join(home, "missing.crt")},
		{"status", "--bogus"},
		{"stop", "--bogus"},
	} {
		var out, errBuf bytes.Buffer
		if rc := runDaemon(args, &out, &errBuf); rc == 0 {
			t.Errorf("runDaemon(%v) expected non-zero exit", args)
		}
	}

	// Startup failure when port is already occupied prints daemon.log tail and leaves no daemon.json.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy port: %v", err)
	}
	defer ln.Close()

	var out, errBuf bytes.Buffer
	rc := runDaemon([]string{"start", "--http", ln.Addr().String()}, &out, &errBuf)
	if rc == 0 {
		t.Fatalf("expected startup failure on occupied port, got rc=0")
	}
	if !strings.Contains(errBuf.String(), "daemon.log tail") {
		t.Fatalf("expected daemon.log tail in stderr on startup failure, got %q", errBuf.String())
	}
	if _, statErr := os.Stat(daemonStatePath()); !os.IsNotExist(statErr) {
		t.Fatalf("daemon.json must not exist after failed startup")
	}
}
