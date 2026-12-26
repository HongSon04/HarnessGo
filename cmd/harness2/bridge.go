package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

var validBridgeModelID = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)

// liteLLMConfig is LITELLM_CONFIG: the litellm proxy config for the Codex
// Responses endpoint.
const liteLLMConfig = `model_list:
  - model_name: %s
    litellm_params:
      model: vertex_ai/%s
      vertex_project: os.environ/GOOGLE_CLOUD_PROJECT
      vertex_location: os.environ/GOOGLE_CLOUD_LOCATION
litellm_settings:
  drop_params: true
general_settings:
  master_key: os.environ/HARNESS2_BRIDGE_KEY
`

func freePort(host string) int {
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0
	}
	defer l.Close()
	if addr, ok := l.Addr().(*net.TCPAddr); ok {
		return addr.Port
	}
	return 0
}

// bridgeEndpoint reuses the saved port and key, so the Codex config written by
// setup stays valid.
func bridgeEndpoint(path, host string, port int) (map[string]any, error) {
	saved := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	p := port
	if p == 0 {
		if v, ok := saved["port"].(float64); ok {
			p = int(v)
		}
	}
	if p == 0 {
		p = freePort(host)
	}
	if p == 0 {
		return nil, fmt.Errorf("could not allocate a free TCP port on %s", host)
	}
	key, _ := saved["key"].(string)
	if key == "" {
		buf := make([]byte, 24)
		_, _ = rand.Read(buf)
		key = base64.RawURLEncoding.EncodeToString(buf)
	}
	endpoint := map[string]any{"port": p, "key": key}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	data, _ := json.Marshal(endpoint)
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return nil, err
	}
	return endpoint, nil
}

// cmdBridge implements `harness2 bridge`: serve a Responses-API endpoint on
// Vertex AI for the Codex executor.
func cmdBridge(args []string) int {
	modelID := config.SolverModelCX()
	host := "127.0.0.1"
	port := 0
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--model":
			if i+1 < len(args) {
				modelID = args[i+1]
				i++
			}
		case "--host":
			if i+1 < len(args) {
				host = args[i+1]
				i++
			}
		case "--port":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "error: --port requires a value")
				return 1
			}
			n, err := strconv.Atoi(strings.TrimSpace(args[i+1]))
			if err != nil || n < 1 || n > 65535 {
				fmt.Fprintf(os.Stderr, "error: --port must be an integer between 1 and 65535, got %q\n", args[i+1])
				return 1
			}
			port = n
			i++
		}
	}
	if !validBridgeModelID.MatchString(modelID) {
		fmt.Fprintf(os.Stderr, "error: invalid --model %q (must match ^[A-Za-z0-9._:/-]+$)\n", modelID)
		return 1
	}
	litellmName := "litellm"
	if runtime.GOOS == "windows" {
		litellmName = "litellm.exe"
	}
	litellm := ""
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), litellmName)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			litellm = cand
		}
	}
	if litellm == "" {
		if found, err := exec.LookPath("litellm"); err == nil {
			litellm = found
		}
	}
	if litellm == "" {
		fmt.Fprintln(os.Stderr, "LiteLLM is not installed; install litellm and ensure it is on PATH")
		return 1
	}
	if config.VertexProject() == "" {
		fmt.Fprintln(os.Stderr, "Set GOOGLE_CLOUD_PROJECT in .env")
		return 1
	}
	root := filepath.Join(config.Dependencies(), "codex")
	endpoint, err := bridgeEndpoint(filepath.Join(root, "bridge.json"), host, port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	p := endpoint["port"].(int)
	key := endpoint["key"].(string)
	litellmConfigPath := filepath.Join(root, "bridge.yaml")
	if err := os.WriteFile(litellmConfigPath, []byte(fmt.Sprintf(liteLLMConfig, modelID, modelID)), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "error writing %s: %v\n", litellmConfigPath, err)
		return 1
	}

	settings := map[string]string{
		"HARNESS2_CODEX_BASE_URL": fmt.Sprintf("http://127.0.0.1:%d/v1", p),
		"HARNESS2_CODEX_API_KEY":  key,
		"HARNESS2_CODEX_MODEL":    modelID,
	}
	if host != "127.0.0.1" {
		settings["HARNESS2_CODEX_CONTAINER_URL"] = fmt.Sprintf("http://host.docker.internal:%d/v1", p)
	}
	fmt.Println("Add these to .env, then run harness2 setup <bench> --substrate cx:")
	for name, value := range settings {
		fmt.Printf("%s=%s\n", name, value)
	}
	scrubbed := config.ScrubEnv(nil)
	scrubbed["HARNESS2_BRIDGE_KEY"] = key
	scrubbed["GOOGLE_CLOUD_PROJECT"] = config.VertexProject()
	scrubbed["GOOGLE_CLOUD_LOCATION"] = config.VertexRegion()
	env := make([]string, 0, len(scrubbed))
	for k, v := range scrubbed {
		env = append(env, k+"="+v)
	}
	cmd := exec.Command(litellm, "--config", litellmConfigPath, "--host", host, "--port", fmt.Sprintf("%d", p))
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
