package jobbench

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// configOpencodeDir is config.OpencodeDir().
func configOpencodeDir() string { return config.OpencodeDir() }

// configJBRepo is config.JBRepo().
func configJBRepo() string { return config.JBRepo() }

// configScrubEnv is config.ScrubEnv over a KEY=VALUE slice.
func configScrubEnv(env []string) map[string]string {
	base := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			base[k] = v
		}
	}
	return config.ScrubEnv(base)
}

// envSlice renders a map back to KEY=VALUE strings.
func envSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

var _ = os.Getenv
var _ = filepath.Join
