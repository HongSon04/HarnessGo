package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
)

const (
	defaultDaemonHTTPAddr     = "127.0.0.1:8787"
	daemonStateFileName       = "daemon.json"
	daemonLogFileName         = "daemon.log"
	daemonStopTimeout         = 5 * time.Second
	daemonGracefulStopTimeout = 3500 * time.Millisecond
	daemonForceStopTimeout    = 1500 * time.Millisecond
	daemonHealthProbeTimeout  = 1 * time.Second
	daemonLogTailMaxBytes     = 2048
)

var (
	daemonStartTimeout = 5 * time.Second
	daemonListenRe     = regexp.MustCompile(`listening on https?://([^/\s]+)/mcp`)

	buildDaemonCmd = func(mcpArgs []string) (*exec.Cmd, error) {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolving harness2 executable: %w", err)
		}
		args := make([]string, 0, 1+len(mcpArgs))
		args = append(args, "mcp")
		args = append(args, mcpArgs...)
		return exec.Command(exe, args...), nil
	}
)

type daemonState struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	TLS       bool   `json:"tls"`
	URL       string `json:"url"`
	UIURL     string `json:"ui_url"`
	ReadOnly  bool   `json:"read_only"`
	Profile   string `json:"profile"`
	StartedAt string `json:"started_at"`
	Version   string `json:"version"`
	LogPath   string `json:"log_path"`
}

type daemonStatusReport struct {
	Running  bool   `json:"running"`
	Stale    bool   `json:"stale"`
	Healthy  bool   `json:"healthy"`
	PID      int    `json:"pid"`
	Addr     string `json:"addr"`
	URL      string `json:"url"`
	UIURL    string `json:"ui_url"`
	TLS      bool   `json:"tls"`
	ReadOnly bool   `json:"read_only"`
	LogPath  string `json:"log_path"`
}

type daemonStartReport struct {
	Running        bool   `json:"running"`
	Healthy        bool   `json:"healthy"`
	AlreadyRunning bool   `json:"already_running"`
	PID            int    `json:"pid"`
	Addr           string `json:"addr"`
	TLS            bool   `json:"tls"`
	URL            string `json:"url"`
	UIURL          string `json:"ui_url"`
	ReadOnly       bool   `json:"read_only"`
	Profile        string `json:"profile"`
	StartedAt      string `json:"started_at"`
	Version        string `json:"version"`
	LogPath        string `json:"log_path"`
}

type daemonStopReport struct {
	Stopped    bool   `json:"stopped"`
	WasRunning bool   `json:"was_running"`
	PID        int    `json:"pid,omitempty"`
	LogPath    string `json:"log_path"`
}

func daemonStatePath() string {
	return filepath.Join(plugin.HomeDir(), daemonStateFileName)
}

func daemonLogPath() string {
	return filepath.Join(plugin.HomeDir(), daemonLogFileName)
}

func cmdDaemon(args []string) int {
	return runDaemon(args, os.Stdout, os.Stderr)
}

func daemonUsage(w io.Writer) {
	fmt.Fprint(w, `usage: harness2 daemon <start|stop|status> [flags]

  start [--http ADDR] [--auth-token TOKEN] [--allow-remote] [--tls-cert FILE --tls-key FILE] [--profile NAME] [--read-only] [--json]
      start the background Streamable HTTP MCP daemon (default --http 127.0.0.1:8787)
  status [--json]
      show daemon process and /healthz status
  stop [--json]
      stop the running background daemon and clean up state
`)
}

func runDaemon(args []string, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		daemonUsage(stderr)
		return 1
	}

	// Support optional leading --json before the subcommand.
	leadingJSON := false
	subIdx := 0
	for subIdx < len(args) && args[subIdx] == "--json" {
		leadingJSON = true
		subIdx++
	}
	if subIdx >= len(args) {
		daemonUsage(stderr)
		return 1
	}

	sub := args[subIdx]
	rest := args[subIdx+1:]
	if leadingJSON {
		rest = append([]string{"--json"}, rest...)
	}

	switch sub {
	case "start":
		return runDaemonStart(rest, stdout, stderr)
	case "status":
		return runDaemonStatus(rest, stdout, stderr)
	case "stop":
		return runDaemonStop(rest, stdout, stderr)
	case "help", "--help", "-h":
		daemonUsage(stderr)
		return 0
	default:
		fmt.Fprintf(stderr, "error: unknown daemon subcommand %q\n", sub)
		daemonUsage(stderr)
		return 1
	}
}

type daemonStartOptions struct {
	mcp      mcpConfig
	jsonOut  bool
	showHelp bool
}

func parseDaemonStartArgs(args []string) (daemonStartOptions, error) {
	opts := daemonStartOptions{
		mcp: defaultMCPConfig(),
	}
	opts.mcp.httpAddr = defaultDaemonHTTPAddr

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			opts.showHelp = true
			return opts, nil
		case arg == "--json":
			opts.jsonOut = true
		case arg == "--allow-remote":
			opts.mcp.allowRemote = true
		case arg == "--read-only":
			opts.mcp.readOnly = true
		case arg == "--http":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("--http requires a host:port address")
			}
			opts.mcp.httpAddr = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--http="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--http="))
			if val == "" {
				return opts, fmt.Errorf("--http requires a host:port address")
			}
			opts.mcp.httpAddr = val
		case arg == "--auth-token":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("--auth-token requires a non-empty token")
			}
			opts.mcp.authToken = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--auth-token="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--auth-token="))
			if val == "" {
				return opts, fmt.Errorf("--auth-token requires a non-empty token")
			}
			opts.mcp.authToken = val
		case arg == "--tls-cert":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("--tls-cert requires a certificate file path")
			}
			opts.mcp.tlsCert = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--tls-cert="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--tls-cert="))
			if val == "" {
				return opts, fmt.Errorf("--tls-cert requires a certificate file path")
			}
			opts.mcp.tlsCert = val
		case arg == "--tls-key":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("--tls-key requires a private key file path")
			}
			opts.mcp.tlsKey = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--tls-key="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--tls-key="))
			if val == "" {
				return opts, fmt.Errorf("--tls-key requires a private key file path")
			}
			opts.mcp.tlsKey = val
		case arg == "--profile":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return opts, fmt.Errorf("--profile requires a profile name")
			}
			opts.mcp.profileName = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--profile="):
			val := strings.TrimSpace(strings.TrimPrefix(arg, "--profile="))
			if val == "" {
				return opts, fmt.Errorf("--profile requires a profile name")
			}
			opts.mcp.profileName = val
		default:
			return opts, fmt.Errorf("unknown flag or argument %q", arg)
		}
	}

	if opts.mcp.authToken == "" {
		opts.mcp.authToken = strings.TrimSpace(os.Getenv("HARNESS2_MCP_TOKEN"))
	}
	return opts, nil
}

func parseDaemonSimpleFlags(args []string) (jsonOut, showHelp bool, err error) {
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOut = true
		case "--help", "-h":
			return jsonOut, true, nil
		default:
			return false, false, fmt.Errorf("unknown flag or argument %q", arg)
		}
	}
	return jsonOut, false, nil
}

func runDaemonStart(args []string, stdout, stderr io.Writer) int {
	opts, err := parseDaemonStartArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if opts.showHelp {
		daemonUsage(stderr)
		return 0
	}

	if opts.mcp.tlsCert != "" {
		absCert, absErr := filepath.Abs(opts.mcp.tlsCert)
		if absErr != nil {
			fmt.Fprintf(stderr, "error: resolving --tls-cert: %v\n", absErr)
			return 1
		}
		opts.mcp.tlsCert = absCert
	}
	if opts.mcp.tlsKey != "" {
		absKey, absErr := filepath.Abs(opts.mcp.tlsKey)
		if absErr != nil {
			fmt.Fprintf(stderr, "error: resolving --tls-key: %v\n", absErr)
			return 1
		}
		opts.mcp.tlsKey = absKey
	}

	if err := validateMCPHTTPConfig(opts.mcp); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	statePath := daemonStatePath()
	logPath := daemonLogPath()

	if existing, found, readErr := readDaemonState(statePath); found {
		if readErr == nil && isDaemonProcessAlive(existing.PID) && checkDaemonHealth(existing.Addr, existing.TLS, daemonHealthProbeTimeout) {
			if existing.LogPath == "" {
				existing.LogPath = logPath
			}
			if opts.jsonOut {
				return writeDaemonJSON(stdout, stderr, daemonStartReport{
					Running:        true,
					Healthy:        true,
					AlreadyRunning: true,
					PID:            existing.PID,
					Addr:           existing.Addr,
					TLS:            existing.TLS,
					URL:            existing.URL,
					UIURL:          existing.UIURL,
					ReadOnly:       existing.ReadOnly,
					Profile:        existing.Profile,
					StartedAt:      existing.StartedAt,
					Version:        existing.Version,
					LogPath:        existing.LogPath,
				})
			}
			fmt.Fprintf(stdout, "harness2 daemon already running (pid %d)\n  mcp: %s\n  ui:  %s\n  log: %s\n",
				existing.PID, existing.URL, existing.UIURL, existing.LogPath)
			return 0
		}
		// Stale or corrupt daemon.json — remove before starting a fresh daemon.
		_ = os.Remove(statePath)
	}

	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		fmt.Fprintf(stderr, "error: creating daemon directory: %v\n", err)
		return 1
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "error: opening daemon log %s: %v\n", logPath, err)
		return 1
	}
	var logStartOffset int64
	if st, statErr := logFile.Stat(); statErr == nil {
		logStartOffset = st.Size()
	}

	useTLS := opts.mcp.tlsCert != "" && opts.mcp.tlsKey != ""
	// SECURITY: never pass --auth-token or the secret token on child command-line args.
	mcpArgs := []string{"--http", opts.mcp.httpAddr}
	if opts.mcp.allowRemote {
		mcpArgs = append(mcpArgs, "--allow-remote")
	}
	if opts.mcp.readOnly {
		mcpArgs = append(mcpArgs, "--read-only")
	}
	if opts.mcp.profileName != "" {
		mcpArgs = append(mcpArgs, "--profile", opts.mcp.profileName)
	}
	if useTLS {
		mcpArgs = append(mcpArgs, "--tls-cert", opts.mcp.tlsCert, "--tls-key", opts.mcp.tlsKey)
	}

	cmd, err := buildDaemonCmd(mcpArgs)
	if err != nil {
		_ = logFile.Close()
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = withDaemonEnv(cmd.Env, opts.mcp.authToken)
	setDaemonDetached(cmd)

	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		fmt.Fprintf(stderr, "error: starting daemon process: %v\n", err)
		return 1
	}
	_ = logFile.Close()

	pid := cmd.Process.Pid
	// Reap the child if it exits while this process is still alive (prevents
	// zombies in long-lived callers/tests and gives instant startup crash detection).
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	actualAddr := opts.mcp.httpAddr
	_, reqPort, _ := net.SplitHostPort(opts.mcp.httpAddr)
	deadline := time.Now().Add(daemonStartTimeout)
	ready := false
	var exitErr error
	exited := false

	for time.Now().Before(deadline) {
		select {
		case exitErr = <-waitCh:
			exited = true
		default:
		}
		if exited {
			break
		}
		if reqPort == "0" {
			if bound := parseBoundAddrFromLog(logPath, logStartOffset); bound != "" {
				actualAddr = bound
			}
		}
		if reqPort != "0" || actualAddr != opts.mcp.httpAddr {
			if checkDaemonHealth(actualAddr, useTLS, 400*time.Millisecond) {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	if !ready {
		if !exited {
			_ = terminateDaemonProcess(pid)
		}
		tail := readDaemonLogTail(logPath, logStartOffset, daemonLogTailMaxBytes)
		if exited {
			fmt.Fprintf(stderr, "error: daemon exited during startup (pid %d): %v\n", pid, exitErr)
		} else {
			fmt.Fprintf(stderr, "error: daemon failed to become healthy within %s (pid %d)\n", daemonStartTimeout, pid)
		}
		if tail != "" {
			fmt.Fprintf(stderr, "--- daemon.log tail ---\n%s\n", tail)
		}
		return 1
	}

	mcpURL, uiURL, _ := daemonURLs(actualAddr, useTLS)
	state := daemonState{
		PID:       pid,
		Addr:      actualAddr,
		TLS:       useTLS,
		URL:       mcpURL,
		UIURL:     uiURL,
		ReadOnly:  opts.mcp.readOnly,
		Profile:   opts.mcp.profileName,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Version:   version,
		LogPath:   logPath,
	}
	if err := writeDaemonState(statePath, state); err != nil {
		_ = terminateDaemonProcess(pid)
		fmt.Fprintf(stderr, "error: writing %s: %v\n", statePath, err)
		return 1
	}

	if opts.jsonOut {
		return writeDaemonJSON(stdout, stderr, daemonStartReport{
			Running:        true,
			Healthy:        true,
			AlreadyRunning: false,
			PID:            state.PID,
			Addr:           state.Addr,
			TLS:            state.TLS,
			URL:            state.URL,
			UIURL:          state.UIURL,
			ReadOnly:       state.ReadOnly,
			Profile:        state.Profile,
			StartedAt:      state.StartedAt,
			Version:        state.Version,
			LogPath:        state.LogPath,
		})
	}
	fmt.Fprintf(stdout, "harness2 daemon started (pid %d)\n  mcp: %s\n  ui:  %s\n  log: %s\n",
		state.PID, state.URL, state.UIURL, state.LogPath)
	return 0
}

func runDaemonStatus(args []string, stdout, stderr io.Writer) int {
	jsonOut, showHelp, err := parseDaemonSimpleFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if showHelp {
		daemonUsage(stderr)
		return 0
	}

	statePath := daemonStatePath()
	logPath := daemonLogPath()
	report := daemonStatusReport{
		LogPath: logPath,
	}

	st, found, readErr := readDaemonState(statePath)
	if found {
		if readErr != nil {
			report.Stale = true
		} else {
			alive := isDaemonProcessAlive(st.PID)
			healthy := alive && checkDaemonHealth(st.Addr, st.TLS, daemonHealthProbeTimeout)
			report.Running = alive
			report.Stale = !alive
			report.Healthy = healthy
			report.PID = st.PID
			report.Addr = st.Addr
			report.URL = st.URL
			report.UIURL = st.UIURL
			report.TLS = st.TLS
			report.ReadOnly = st.ReadOnly
			if st.LogPath != "" {
				report.LogPath = st.LogPath
			}
		}
	}

	if jsonOut {
		return writeDaemonJSON(stdout, stderr, report)
	}
	switch {
	case report.Running && report.Healthy:
		fmt.Fprintf(stdout, "harness2 daemon is running and healthy (pid %d)\n  mcp: %s\n  ui:  %s\n  log: %s\n",
			report.PID, report.URL, report.UIURL, report.LogPath)
	case report.Running:
		fmt.Fprintf(stdout, "harness2 daemon is running but unhealthy (pid %d, addr %s)\n  log: %s\n",
			report.PID, report.Addr, report.LogPath)
	case report.Stale:
		fmt.Fprintf(stdout, "harness2 daemon is not running (stale state file for pid %d)\n  log: %s\n",
			report.PID, report.LogPath)
	default:
		fmt.Fprintf(stdout, "harness2 daemon is stopped\n")
	}
	return 0
}

func runDaemonStop(args []string, stdout, stderr io.Writer) int {
	jsonOut, showHelp, err := parseDaemonSimpleFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if showHelp {
		daemonUsage(stderr)
		return 0
	}

	statePath := daemonStatePath()
	logPath := daemonLogPath()

	st, found, readErr := readDaemonState(statePath)
	if !found {
		if jsonOut {
			return writeDaemonJSON(stdout, stderr, daemonStopReport{
				Stopped:    true,
				WasRunning: false,
				LogPath:    logPath,
			})
		}
		fmt.Fprintf(stdout, "harness2 daemon is already stopped\n")
		return 0
	}
	if readErr != nil {
		_ = os.Remove(statePath)
		if jsonOut {
			return writeDaemonJSON(stdout, stderr, daemonStopReport{
				Stopped:    true,
				WasRunning: false,
				LogPath:    logPath,
			})
		}
		fmt.Fprintf(stdout, "harness2 daemon stopped (removed stale state file)\n")
		return 0
	}

	if st.LogPath != "" {
		logPath = st.LogPath
	}
	wasRunning := isDaemonProcessAlive(st.PID)
	if wasRunning {
		if err := terminateDaemonProcess(st.PID); err != nil {
			fmt.Fprintf(stderr, "error: stopping daemon pid %d: %v\n", st.PID, err)
			return 1
		}
	}
	if err := os.Remove(statePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "error: removing %s: %v\n", statePath, err)
		return 1
	}

	if jsonOut {
		return writeDaemonJSON(stdout, stderr, daemonStopReport{
			Stopped:    true,
			WasRunning: wasRunning,
			PID:        st.PID,
			LogPath:    logPath,
		})
	}
	if wasRunning {
		fmt.Fprintf(stdout, "harness2 daemon stopped (pid %d)\n", st.PID)
	} else {
		fmt.Fprintf(stdout, "harness2 daemon was not running (cleaned up stale state for pid %d)\n", st.PID)
	}
	return 0
}

func readDaemonState(path string) (daemonState, bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return daemonState{}, false, nil
		}
		return daemonState{}, true, err
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return daemonState{}, true, fmt.Errorf("empty daemon state file")
	}
	var st daemonState
	if err := json.Unmarshal(trimmed, &st); err != nil {
		return daemonState{}, true, err
	}
	return st, true, nil
}

func writeDaemonState(path string, st daemonState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

func withDaemonEnv(base []string, authToken string) []string {
	if len(base) == 0 {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		key, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(key, "HARNESS2_MCP_TOKEN") {
			continue
		}
		out = append(out, kv)
	}
	if authToken != "" {
		out = append(out, "HARNESS2_MCP_TOKEN="+authToken)
	}
	return out
}

func daemonProbeHostPort(addr string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return strings.TrimSpace(addr)
	}
	host = strings.TrimSpace(host)
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}

func daemonURLs(addr string, useTLS bool) (mcpURL, uiURL, healthzURL string) {
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	base := scheme + "://" + daemonProbeHostPort(addr)
	return base + "/mcp", base + "/ui/", base + "/healthz"
}

func checkDaemonHealth(addr string, useTLS bool, timeout time.Duration) bool {
	if strings.TrimSpace(addr) == "" {
		return false
	}
	_, _, hzURL := daemonURLs(addr, useTLS)
	tr := &http.Transport{
		DisableKeepAlives: true,
	}
	if useTLS {
		// InsecureSkipVerify is scoped strictly to the local loopback health probe
		// so self-signed certificates work cleanly during daemon startup/status.
		tr.TLSClientConfig = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, //nolint:gosec // local self-signed daemon /healthz probe only
		}
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
	req, err := http.NewRequest(http.MethodGet, hzURL, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	return resp.StatusCode == http.StatusOK
}

func parseBoundAddrFromLog(logPath string, offset int64) string {
	f, err := os.Open(logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return ""
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, 8192))
	if err != nil || len(buf) == 0 {
		return ""
	}
	m := daemonListenRe.FindSubmatch(buf)
	if len(m) < 2 {
		return ""
	}
	return string(m[1])
}

func readDaemonLogTail(logPath string, startOffset int64, maxBytes int) string {
	f, err := os.Open(logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return ""
	}
	size := st.Size()
	readFrom := startOffset
	if readFrom < 0 || readFrom >= size {
		readFrom = 0
	}
	if size-readFrom > int64(maxBytes) {
		readFrom = size - int64(maxBytes)
	}
	if _, err := f.Seek(readFrom, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func writeDaemonJSON(stdout, stderr io.Writer, v any) int {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "error: encoding JSON: %v\n", err)
		return 1
	}
	_, _ = stdout.Write(append(data, '\n'))
	return 0
}
