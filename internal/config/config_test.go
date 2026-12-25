package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// unsetenv removes name for the duration of the test and restores its prior
// state afterwards.
func unsetenv(t *testing.T, name string) {
	t.Helper()
	old, had := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(name, old)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

func TestLoadDotenv(t *testing.T) {
	tests := []struct {
		name    string
		content string
		preset  map[string]string
		want    map[string]string
		absent  []string
	}{
		{
			name:    "blank lines and comments are ignored",
			content: "\n# comment\n   \nKEY_A=1\n",
			want:    map[string]string{"KEY_A": "1"},
		},
		{
			name:    "shell wins over file",
			content: "KEY_A=from-file\n",
			preset:  map[string]string{"KEY_A": "from-shell"},
			want:    map[string]string{"KEY_A": "from-shell"},
		},
		{
			name:    "set-but-empty in shell still wins",
			content: "KEY_A=from-file\n",
			preset:  map[string]string{"KEY_A": ""},
			want:    map[string]string{"KEY_A": ""},
		},
		{
			name:    "export prefix",
			content: "export KEY_A=1\nexport   KEY_B = 2\n",
			want:    map[string]string{"KEY_A": "1", "KEY_B": "2"},
		},
		{
			name:    "double quoted value keeps inner spaces and hash",
			content: "KEY_A=\"hello world # not a comment\"\n",
			want:    map[string]string{"KEY_A": "hello world # not a comment"},
		},
		{
			name:    "single quoted value",
			content: "KEY_A='a b'\n",
			want:    map[string]string{"KEY_A": "a b"},
		},
		{
			name:    "trailing comment stripped from unquoted value",
			content: "KEY_A=value # trailing\n",
			want:    map[string]string{"KEY_A": "value"},
		},
		{
			name:    "hash without leading space is kept",
			content: "KEY_A=value#notcomment\n",
			want:    map[string]string{"KEY_A": "value#notcomment"},
		},
		{
			name:    "empty value",
			content: "KEY_A=\n",
			want:    map[string]string{"KEY_A": ""},
		},
		{
			name:    "value may contain equals",
			content: "KEY_A=a=b=c\n",
			want:    map[string]string{"KEY_A": "a=b=c"},
		},
		{
			name:    "invalid key is skipped",
			content: "BAD-KEY=1\nBAD KEY=2\n=3\nKEY_A=ok\n",
			want:    map[string]string{"KEY_A": "ok"},
			absent:  []string{"BAD-KEY", "BAD KEY"},
		},
		{
			name:    "line without equals is skipped",
			content: "JUSTTEXT\nKEY_A=1\n",
			want:    map[string]string{"KEY_A": "1"},
		},
		{
			name:    "crlf line endings",
			content: "KEY_A=1\r\nKEY_B=2\r\n",
			want:    map[string]string{"KEY_A": "1", "KEY_B": "2"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".env")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			// Clear every name the case touches before loading.
			for k := range tc.want {
				unsetenv(t, k)
			}
			for _, k := range tc.absent {
				unsetenv(t, k)
			}
			for k, v := range tc.preset {
				t.Setenv(k, v)
			}
			if err := LoadDotenv(path); err != nil {
				t.Fatalf("LoadDotenv: %v", err)
			}
			for k, want := range tc.want {
				if got, ok := os.LookupEnv(k); !ok || got != want {
					t.Errorf("%s = %q (present=%v), want %q", k, got, ok, want)
				}
			}
			for _, k := range tc.absent {
				if _, ok := os.LookupEnv(k); ok {
					t.Errorf("%s should not be set", k)
				}
			}
		})
	}
}

func TestLoadDotenvMissingFileIsNotAnError(t *testing.T) {
	if err := LoadDotenv(filepath.Join(t.TempDir(), "does-not-exist.env")); err != nil {
		t.Fatalf("missing file returned %v, want nil", err)
	}
}

func TestEnv(t *testing.T) {
	const name = "HARNESS2_TEST_ENV"
	tests := []struct {
		name  string
		set   bool
		value string
		def   string
		want  string
	}{
		{name: "unset uses default", set: false, def: "d", want: "d"},
		{name: "set-but-empty uses default", set: true, value: "", def: "d", want: "d"},
		{name: "set uses value", set: true, value: "v", def: "d", want: "v"},
		{name: "unset with empty default", set: false, def: "", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(name, tc.value)
			} else {
				unsetenv(t, name)
			}
			if got := Env(name, tc.def); got != tc.want {
				t.Errorf("Env = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEnvInt(t *testing.T) {
	const name = "HARNESS2_TEST_INT"
	tests := []struct {
		name    string
		set     bool
		value   string
		def     int
		want    int
		wantErr string
	}{
		{name: "unset uses default", def: 7, want: 7},
		{name: "empty uses default", set: true, value: "", def: 7, want: 7},
		{name: "integer", set: true, value: "42", def: 7, want: 42},
		{name: "negative", set: true, value: "-3", def: 7, want: -3},
		{name: "plus sign", set: true, value: "+5", def: 7, want: 5},
		{name: "surrounding spaces", set: true, value: " 12 ", def: 7, want: 12},
		{name: "underscore separator", set: true, value: "1_000", def: 7, want: 1000},
		{name: "not an integer", set: true, value: "abc", def: 7, wantErr: "HARNESS2_TEST_INT must be an integer, got 'abc'"},
		{name: "float is not an integer", set: true, value: "1.5", def: 7, wantErr: "HARNESS2_TEST_INT must be an integer, got '1.5'"},
		{name: "bad underscore", set: true, value: "1__0", def: 7, wantErr: "HARNESS2_TEST_INT must be an integer, got '1__0'"},
		{name: "quote in value uses double quotes in repr", set: true, value: "it's", def: 7, wantErr: `HARNESS2_TEST_INT must be an integer, got "it's"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(name, tc.value)
			} else {
				unsetenv(t, name)
			}
			got, err := EnvInt(name, tc.def)
			if tc.wantErr != "" {
				var ce ConfigError
				if !errors.As(err, &ce) {
					t.Fatalf("err = %v, want ConfigError", err)
				}
				if err.Error() != tc.wantErr {
					t.Errorf("err = %q, want %q", err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("EnvInt = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRequire(t *testing.T) {
	const name = "HARNESS2_TEST_REQ"
	t.Run("present", func(t *testing.T) {
		t.Setenv(name, "value")
		got, err := Require(name, "testing")
		if err != nil || got != "value" {
			t.Fatalf("Require = %q, %v; want value, nil", got, err)
		}
	})
	for _, tc := range []struct {
		name string
		set  bool
		val  string
	}{
		{name: "unset"},
		{name: "empty", set: true, val: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(name, tc.val)
			} else {
				unsetenv(t, name)
			}
			got, err := Require(name, "benchmark judging")
			if got != "" {
				t.Errorf("got %q, want empty", got)
			}
			want := "HARNESS2_TEST_REQ is required for benchmark judging; set it in .env or the shell (see .env.example)"
			var ce ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want ConfigError", err)
			}
			if err.Error() != want {
				t.Errorf("err = %q, want %q", err.Error(), want)
			}
		})
	}
}

func TestPaths(t *testing.T) {
	t.Run("runs default is root/runs", func(t *testing.T) {
		unsetenv(t, "HARNESS2_RUNS_DIR")
		want := filepath.Join(Root(), "runs")
		if got := Runs(); got != want {
			t.Errorf("Runs = %q, want %q", got, want)
		}
	})
	t.Run("runs override is absolute and clean", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("HARNESS2_RUNS_DIR", filepath.Join(dir, "a", "..", "b"))
		want := filepath.Join(dir, "b")
		if got := Runs(); got != want {
			t.Errorf("Runs = %q, want %q", got, want)
		}
	})
	t.Run("runs expands tilde", func(t *testing.T) {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skip("no home directory")
		}
		t.Setenv("HARNESS2_RUNS_DIR", "~/harness2-runs-test")
		want := filepath.Join(home, "harness2-runs-test")
		if got := Runs(); got != want {
			t.Errorf("Runs = %q, want %q", got, want)
		}
	})
	t.Run("derived directories", func(t *testing.T) {
		root := Root()
		cases := map[string]struct{ got, want string }{
			"ThirdParty":   {ThirdParty(), filepath.Join(root, "third_party")},
			"Dependencies": {Dependencies(), filepath.Join(root, "dependencies")},
			"JBRepo":       {JBRepo(), filepath.Join(root, "dependencies", "job-bench-eval")},
			"WBRepo":       {WBRepo(), filepath.Join(root, "dependencies", "workbuddy-bench")},
			"LABRepo":      {LABRepo(), filepath.Join(root, "dependencies", "harvey-labs")},
			"OpencodeDir":  {OpencodeDir(), filepath.Join(root, "dependencies", "opencode")},
			"Bun":          {Bun(), filepath.Join(root, "dependencies", "tools", "node_modules", ".bin", "bun")},
			"CodexDist":    {CodexDist(), filepath.Join(root, "dependencies", "codex", "dist")},
			"CodexHomeDir": {CodexHomeDir(), filepath.Join(root, "dependencies", "codex", "home")},
		}
		for name, c := range cases {
			if c.got != c.want {
				t.Errorf("%s = %q, want %q", name, c.got, c.want)
			}
		}
	})
}

func TestPythonExe(t *testing.T) {
	venv := filepath.Join("repo", ".venv")
	want := filepath.Join(venv, "bin", "python")
	if runtime.GOOS == "windows" {
		want = filepath.Join(venv, "Scripts", "python.exe")
	}
	if got := PythonExe(venv); got != want {
		t.Errorf("PythonExe = %q, want %q", got, want)
	}
	if got, want := VenvPython("repo"), PythonExe(filepath.Join("repo", ".venv")); got != want {
		t.Errorf("VenvPython = %q, want %q", got, want)
	}
	if got, want := LABPython(), PythonExe(filepath.Join(LABRepo(), ".venv")); got != want {
		t.Errorf("LABPython = %q, want %q", got, want)
	}
	if got, want := JBJudgePython(), PythonExe(filepath.Join(JBRepo(), ".venv")); got != want {
		t.Errorf("JBJudgePython = %q, want %q", got, want)
	}
}

func TestVertex(t *testing.T) {
	tests := []struct {
		name       string
		project    *string
		altProject *string
		location   *string
		wantProj   string
		wantRegion string
		wantURL    string
	}{
		{
			name:       "defaults",
			wantRegion: "global",
			wantURL:    "https://aiplatform.googleapis.com/v1/projects//locations/global/endpoints/openapi",
		},
		{
			name:       "project and global region",
			project:    strptr("my-proj"),
			wantProj:   "my-proj",
			wantRegion: "global",
			wantURL:    "https://aiplatform.googleapis.com/v1/projects/my-proj/locations/global/endpoints/openapi",
		},
		{
			name:       "regional host",
			project:    strptr("my-proj"),
			location:   strptr("us-central1"),
			wantProj:   "my-proj",
			wantRegion: "us-central1",
			wantURL:    "https://us-central1-aiplatform.googleapis.com/v1/projects/my-proj/locations/us-central1/endpoints/openapi",
		},
		{
			name:       "GOOGLE_CLOUD_PROJECT wins over HARNESS2_VERTEX_PROJECT",
			project:    strptr("primary"),
			altProject: strptr("fallback"),
			wantProj:   "primary",
			wantRegion: "global",
			wantURL:    "https://aiplatform.googleapis.com/v1/projects/primary/locations/global/endpoints/openapi",
		},
		{
			name:       "HARNESS2_VERTEX_PROJECT fallback",
			altProject: strptr("fallback"),
			wantProj:   "fallback",
			wantRegion: "global",
			wantURL:    "https://aiplatform.googleapis.com/v1/projects/fallback/locations/global/endpoints/openapi",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setOrUnset(t, "GOOGLE_CLOUD_PROJECT", tc.project)
			setOrUnset(t, "HARNESS2_VERTEX_PROJECT", tc.altProject)
			setOrUnset(t, "GOOGLE_CLOUD_LOCATION", tc.location)
			if got := VertexProject(); got != tc.wantProj {
				t.Errorf("VertexProject = %q, want %q", got, tc.wantProj)
			}
			if got := VertexRegion(); got != tc.wantRegion {
				t.Errorf("VertexRegion = %q, want %q", got, tc.wantRegion)
			}
			if got := VertexOpenAIURL(); got != tc.wantURL {
				t.Errorf("VertexOpenAIURL = %q, want %q", got, tc.wantURL)
			}
		})
	}
}

func strptr(s string) *string { return &s }

// setOrUnset sets name to *v, or removes it when v is nil.
func setOrUnset(t *testing.T, name string, v *string) {
	t.Helper()
	if v == nil {
		unsetenv(t, name)
		return
	}
	t.Setenv(name, *v)
}

func TestModels(t *testing.T) {
	tests := []struct {
		name        string
		env         map[string]string
		wantSolver  string
		wantCX      string
		wantImprove string
		wantJudge   string
		wantLAB     string
		wantJB      string
		wantAPIBase string
	}{
		{
			name:    "all unset",
			wantLAB: "", wantJB: "", wantAPIBase: "",
		},
		{
			name: "solver only",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL": "google-vertex/gemini-2.5-pro",
			},
			wantSolver:  "google-vertex/gemini-2.5-pro",
			wantCX:      "gemini-2.5-pro",
			wantImprove: "google-vertex/gemini-2.5-pro",
		},
		{
			name: "codex model override",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL": "openai/gpt-5",
				"HARNESS2_CODEX_MODEL":  "gpt-5-codex",
			},
			wantSolver:  "openai/gpt-5",
			wantCX:      "gpt-5-codex",
			wantImprove: "openai/gpt-5",
		},
		{
			name: "improver override",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL":   "openai/gpt-5",
				"HARNESS2_IMPROVER_MODEL": "anthropic/claude-sonnet-4",
			},
			wantSolver:  "openai/gpt-5",
			wantCX:      "gpt-5",
			wantImprove: "anthropic/claude-sonnet-4",
		},
		{
			name: "claude judge gets vertex prefix in LAB only",
			env: map[string]string{
				"HARNESS2_JUDGE_MODEL": "claude-sonnet-4",
			},
			wantJudge: "claude-sonnet-4",
			wantLAB:   "vertex/claude-sonnet-4",
			wantJB:    "claude-sonnet-4",
		},
		{
			name: "gemini judge gets google prefix in JB without base url",
			env: map[string]string{
				"HARNESS2_JUDGE_MODEL": "gemini-2.5-pro",
			},
			wantJudge: "gemini-2.5-pro",
			wantLAB:   "vertex/gemini-2.5-pro",
			wantJB:    "google/gemini-2.5-pro",
		},
		{
			name: "gemini judge keeps bare id in JB with base url",
			env: map[string]string{
				"HARNESS2_JUDGE_MODEL":    "gemini-2.5-pro",
				"HARNESS2_JUDGE_BASE_URL": "http://localhost:4000/v1",
				"HARNESS2_JUDGE_API_KEY":  "secret",
				"GOOGLE_CLOUD_PROJECT":    "proj",
				"GOOGLE_CLOUD_LOCATION":   "europe-west4",
				"HARNESS2_VERTEX_PROJECT": "",
			},
			wantJudge:   "gemini-2.5-pro",
			wantLAB:     "vertex/gemini-2.5-pro",
			wantJB:      "gemini-2.5-pro",
			wantAPIBase: "http://localhost:4000/v1",
		},
		{
			name: "jb api base defaults to vertex url when project set",
			env: map[string]string{
				"GOOGLE_CLOUD_PROJECT":  "proj",
				"GOOGLE_CLOUD_LOCATION": "us-central1",
			},
			wantAPIBase: "https://us-central1-aiplatform.googleapis.com/v1/projects/proj/locations/us-central1/endpoints/openapi",
		},
		{
			name: "other judge model untouched",
			env: map[string]string{
				"HARNESS2_JUDGE_MODEL": "openai/gpt-5",
			},
			wantJudge: "openai/gpt-5",
			wantLAB:   "openai/gpt-5",
			wantJB:    "openai/gpt-5",
		},
	}
	names := []string{
		"HARNESS2_SOLVER_MODEL", "HARNESS2_CODEX_MODEL", "HARNESS2_IMPROVER_MODEL",
		"HARNESS2_JUDGE_MODEL", "HARNESS2_JUDGE_BASE_URL", "HARNESS2_JUDGE_API_KEY",
		"GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION", "HARNESS2_VERTEX_PROJECT",
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, n := range names {
				if v, ok := tc.env[n]; ok {
					t.Setenv(n, v)
				} else {
					unsetenv(t, n)
				}
			}
			if got := SolverModelOC(); got != tc.wantSolver {
				t.Errorf("SolverModelOC = %q, want %q", got, tc.wantSolver)
			}
			if got := SolverModelCX(); got != tc.wantCX {
				t.Errorf("SolverModelCX = %q, want %q", got, tc.wantCX)
			}
			if got := ImproverModel(); got != tc.wantImprove {
				t.Errorf("ImproverModel = %q, want %q", got, tc.wantImprove)
			}
			if got := JudgeModel(); got != tc.wantJudge {
				t.Errorf("JudgeModel = %q, want %q", got, tc.wantJudge)
			}
			if got := LABJudgeModel(); got != tc.wantLAB {
				t.Errorf("LABJudgeModel = %q, want %q", got, tc.wantLAB)
			}
			if got := JBJudgeModel(); got != tc.wantJB {
				t.Errorf("JBJudgeModel = %q, want %q", got, tc.wantJB)
			}
			if got := JBJudgeAPIBase(); got != tc.wantAPIBase {
				t.Errorf("JBJudgeAPIBase = %q, want %q", got, tc.wantAPIBase)
			}
			wantKey := tc.env["HARNESS2_JUDGE_API_KEY"]
			if got := JBJudgeAPIKey(); got != wantKey {
				t.Errorf("JBJudgeAPIKey = %q, want %q", got, wantKey)
			}
		})
	}
}

func TestCodexSettings(t *testing.T) {
	t.Run("container url defaults to base url", func(t *testing.T) {
		t.Setenv("HARNESS2_CODEX_BASE_URL", "http://127.0.0.1:9000/v1")
		unsetenv(t, "HARNESS2_CODEX_CONTAINER_URL")
		if got := CodexBaseURL(); got != "http://127.0.0.1:9000/v1" {
			t.Errorf("CodexBaseURL = %q", got)
		}
		if got := CodexContainerURL(); got != "http://127.0.0.1:9000/v1" {
			t.Errorf("CodexContainerURL = %q", got)
		}
	})
	t.Run("container url override", func(t *testing.T) {
		t.Setenv("HARNESS2_CODEX_BASE_URL", "http://127.0.0.1:9000/v1")
		t.Setenv("HARNESS2_CODEX_CONTAINER_URL", "http://host.docker.internal:9000/v1")
		if got := CodexContainerURL(); got != "http://host.docker.internal:9000/v1" {
			t.Errorf("CodexContainerURL = %q", got)
		}
	})
	t.Run("proxy key", func(t *testing.T) {
		t.Setenv("HARNESS2_CODEX_API_KEY", "k")
		if got := VertexProxyKey(); got != "k" {
			t.Errorf("VertexProxyKey = %q", got)
		}
	})
}

func TestScrubEnv(t *testing.T) {
	base := map[string]string{
		"PATH":                   "/usr/bin",
		"HOME":                   "/home/u",
		"OPENAI_API_KEY":         "o",
		"ANTHROPIC_API_KEY":      "a",
		"ANTHROPIC_BASE_URL":     "b",
		"AWS_SESSION_TOKEN":      "s",
		"HARNESS2_JUDGE_API_KEY": "j",
		"HARNESS2_SOLVER_MODEL":  "x/y",
	}
	tests := []struct {
		name string
		keep []string
		want map[string]string
	}{
		{
			name: "drops all secrets by default",
			want: map[string]string{
				"PATH":                  "/usr/bin",
				"HOME":                  "/home/u",
				"HARNESS2_SOLVER_MODEL": "x/y",
			},
		},
		{
			name: "keep restores named secrets",
			keep: []string{"OPENAI_API_KEY", "AWS_SESSION_TOKEN"},
			want: map[string]string{
				"PATH":                  "/usr/bin",
				"HOME":                  "/home/u",
				"OPENAI_API_KEY":        "o",
				"AWS_SESSION_TOKEN":     "s",
				"HARNESS2_SOLVER_MODEL": "x/y",
			},
		},
		{
			name: "keep of a non-secret is harmless",
			keep: []string{"PATH"},
			want: map[string]string{
				"PATH":                  "/usr/bin",
				"HOME":                  "/home/u",
				"HARNESS2_SOLVER_MODEL": "x/y",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubEnv(base, tc.keep...)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ScrubEnv = %v, want %v", got, tc.want)
			}
			// The input map must not be mutated.
			if len(base) != 8 {
				t.Errorf("base map was mutated: %v", base)
			}
		})
	}
	t.Run("nil base reads the process environment", func(t *testing.T) {
		t.Setenv("HARNESS2_TEST_SCRUB_KEEP", "yes")
		t.Setenv("OPENAI_API_KEY", "secret")
		got := ScrubEnv(nil)
		if got["HARNESS2_TEST_SCRUB_KEEP"] != "yes" {
			t.Errorf("expected process env value to be kept, got %v", got)
		}
		if _, ok := got["OPENAI_API_KEY"]; ok {
			t.Errorf("OPENAI_API_KEY should be scrubbed")
		}
	})
}

func TestScrubEnvNames(t *testing.T) {
	want := []string{
		"HARNESS2_JUDGE_API_KEY", "HARNESS2_BRIDGE_KEY", "HARNESS2_CODEX_API_KEY",
		"HARNESS2_MCP_TOKEN", "HARNESS2_EMBED_API_KEY",
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
		"ANTHROPIC_BEDROCK_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "OPENAI_API_KEY",
		"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY",
		"GITHUB_TOKEN", "GH_TOKEN", "HF_TOKEN", "GITLAB_TOKEN", "GL_TOKEN",
		"NPM_TOKEN", "DATABASE_URL", "DOCKER_AUTH_CONFIG",
		"SLACK_BOT_TOKEN", "SLACK_WEBHOOK_URL",
		"JIRA_API_TOKEN", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY",
		"AWS_SESSION_TOKEN", "AWS_BEARER_TOKEN_BEDROCK",
	}
	if len(ScrubEnvNames) != len(want) {
		t.Fatalf("ScrubEnvNames has %d entries, want %d", len(ScrubEnvNames), len(want))
	}
	for _, n := range want {
		if _, ok := ScrubEnvNames[n]; !ok {
			t.Errorf("ScrubEnvNames missing %s", n)
		}
	}
}

func TestProviderKeys(t *testing.T) {
	tests := []struct {
		model string
		want  []string
	}{
		{"openai/gpt-5", []string{"OPENAI_API_KEY"}},
		{"anthropic/claude-sonnet-4", []string{"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL"}},
		{"google/gemini-2.5-pro", []string{"GOOGLE_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY", "GEMINI_API_KEY"}},
		{"amazon-bedrock/anthropic.claude", []string{
			"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_BEARER_TOKEN_BEDROCK",
		}},
		{"google-vertex/gemini-2.5-pro", nil},
		{"openrouter/openai/gpt-5", nil},
		{"bare-model", nil},
		{"", nil},
	}
	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			got := ProviderKeys(tc.model)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ProviderKeys(%q) = %v, want %v", tc.model, got, tc.want)
			}
		})
	}
	t.Run("returns a copy", func(t *testing.T) {
		got := ProviderKeys("openai/gpt-5")
		got[0] = "MUTATED"
		if again := ProviderKeys("openai/gpt-5"); again[0] != "OPENAI_API_KEY" {
			t.Errorf("ProviderKeys table was mutated: %v", again)
		}
	})
}

func TestValidateModels(t *testing.T) {
	names := []string{
		"HARNESS2_SOLVER_MODEL", "HARNESS2_IMPROVER_MODEL", "HARNESS2_JUDGE_MODEL",
		"GOOGLE_CLOUD_PROJECT", "HARNESS2_VERTEX_PROJECT",
	}
	tests := []struct {
		name    string
		env     map[string]string
		judge   bool
		wantErr string
	}{
		{
			name:    "solver missing",
			wantErr: "HARNESS2_SOLVER_MODEL is required for executor rollouts; set it in .env or the shell (see .env.example)",
		},
		{
			name:    "solver without provider slash",
			env:     map[string]string{"HARNESS2_SOLVER_MODEL": "gpt-5"},
			wantErr: "Executor and improver models must use OpenCode's provider/model syntax",
		},
		{
			name: "improver without provider slash",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL":   "openai/gpt-5",
				"HARNESS2_IMPROVER_MODEL": "gpt-5",
			},
			wantErr: "Executor and improver models must use OpenCode's provider/model syntax",
		},
		{
			name: "vertex solver without project",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL": "google-vertex/gemini-2.5-pro",
			},
			wantErr: "Set GOOGLE_CLOUD_PROJECT for Vertex AI",
		},
		{
			name: "vertex improver without project",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL":   "openai/gpt-5",
				"HARNESS2_IMPROVER_MODEL": "google-vertex/gemini-2.5-pro",
			},
			wantErr: "Set GOOGLE_CLOUD_PROJECT for Vertex AI",
		},
		{
			name: "vertex with project is fine",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL": "google-vertex/gemini-2.5-pro",
				"GOOGLE_CLOUD_PROJECT":  "proj",
			},
		},
		{
			name: "judge required when judge is true",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL": "openai/gpt-5",
			},
			judge:   true,
			wantErr: "HARNESS2_JUDGE_MODEL is required for benchmark judging; set it in .env or the shell (see .env.example)",
		},
		{
			name: "judge not required when judge is false",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL": "openai/gpt-5",
			},
		},
		{
			name: "judge present",
			env: map[string]string{
				"HARNESS2_SOLVER_MODEL": "openai/gpt-5",
				"HARNESS2_JUDGE_MODEL":  "gemini-2.5-pro",
			},
			judge: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, n := range names {
				if v, ok := tc.env[n]; ok {
					t.Setenv(n, v)
				} else {
					unsetenv(t, n)
				}
			}
			err := ValidateModels(tc.judge)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want error %q, got nil", tc.wantErr)
			}
			var ce ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %T, want ConfigError", err)
			}
			if err.Error() != tc.wantErr {
				t.Errorf("err = %q, want %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestDependencyTables(t *testing.T) {
	pins := DependencyPins()
	if len(pins) != 4 {
		t.Errorf("DependencyPins has %d entries, want 4", len(pins))
	}
	if pins["job-bench-eval"] != "fa03a17f9ff662f136798a274e10011c3aa00fd0" {
		t.Errorf("job-bench-eval pin = %q", pins["job-bench-eval"])
	}
	origins := DependencyOrigins()
	if len(origins) != 4 {
		t.Errorf("DependencyOrigins has %d entries, want 4", len(origins))
	}
	if origins["harvey-labs"] != "https://github.com/harveyai/harvey-labs.git" {
		t.Errorf("harvey-labs origin = %q", origins["harvey-labs"])
	}
	// Fresh copies: mutating one call must not affect the next.
	pins["job-bench-eval"] = "x"
	if DependencyPins()["job-bench-eval"] == "x" {
		t.Error("DependencyPins returned a shared map")
	}
	origins["opencode"] = "x"
	if DependencyOrigins()["opencode"] == "x" {
		t.Error("DependencyOrigins returned a shared map")
	}
}

func TestWorkBuddyTables(t *testing.T) {
	if got, want := WBMaxJobs(), map[string]int{"oc": 1, "cx": 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("WBMaxJobs = %v, want %v", got, want)
	}
	if got, want := WBMaxTrials(), map[string]int{"oc": 2, "cx": 2}; !reflect.DeepEqual(got, want) {
		t.Errorf("WBMaxTrials = %v, want %v", got, want)
	}
	t.Setenv("HARNESS2_IMPROVER_MODEL", "anthropic/claude-sonnet-4")
	want := map[string]string{"opencode": "anthropic/claude-sonnet-4", "claude_cli": "anthropic/claude-sonnet-4"}
	if got := ProposerModelByChannel(); !reflect.DeepEqual(got, want) {
		t.Errorf("ProposerModelByChannel = %v, want %v", got, want)
	}
}

func TestConstants(t *testing.T) {
	if MethodVersion != 2 || PhaseWidth != 2 || TransportAttempts != 2 || ProposerConcurrency != 2 {
		t.Errorf("method constants drifted: %d %d %d %d",
			MethodVersion, PhaseWidth, TransportAttempts, ProposerConcurrency)
	}
	if DefaultProposerChannel != "opencode" {
		t.Errorf("DefaultProposerChannel = %q", DefaultProposerChannel)
	}
	if CodexVersion != "0.144.6" || WBCXVersion != CodexVersion || WBOCVersion != "1.14.18" {
		t.Errorf("version constants drifted: %q %q %q", CodexVersion, WBCXVersion, WBOCVersion)
	}
	if WBSolverModel != "harness2/solver" || WBWebJudge != "harness2/judge" || WBModelConnection != "local_proxy" {
		t.Errorf("workbuddy constants drifted")
	}
	if JBJudgeReasoningEffort != "low" || JBReportingJudgeDetails != "" || JBObsTrunc != 50000 {
		t.Errorf("jobbench constants drifted")
	}
	if LABDelivCap != 60000 || ObsTrunc != 50000 {
		t.Errorf("cap constants drifted: %d %d", LABDelivCap, ObsTrunc)
	}
}

func TestLoad(t *testing.T) {
	// Load must not fail and must leave GOOGLE_CLOUD_LOCATION defaulted to
	// "global" when nothing else set it.
	unsetenv(t, "GOOGLE_CLOUD_LOCATION")
	if err := Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := os.Getenv("GOOGLE_CLOUD_LOCATION"); got != "global" {
		t.Errorf("GOOGLE_CLOUD_LOCATION = %q after Load, want global", got)
	}
}

func TestWBRenderPy(t *testing.T) {
	unsetenv(t, "HARNESS2_WB_RENDER_PY")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	got := WBRenderPy()
	if got == exe {
		t.Fatalf("WBRenderPy returned os.Executable() (%q)", got)
	}
	if got != "" {
		if !filepath.IsAbs(got) {
			t.Errorf("WBRenderPy = %q, want an absolute path", got)
		}
		if strings.ContainsRune(got, '\n') {
			t.Errorf("WBRenderPy contains a newline: %q", got)
		}
	}
	t.Run("env override", func(t *testing.T) {
		want := filepath.Join(t.TempDir(), "custom-python")
		t.Setenv("HARNESS2_WB_RENDER_PY", want)
		if got := WBRenderPy(); got != want {
			t.Errorf("WBRenderPy = %q, want %q", got, want)
		}
	})
}
