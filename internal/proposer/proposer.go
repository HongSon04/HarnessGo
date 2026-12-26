// Package proposer ports harness2/core/proposer.py: improver sessions with file
// access in an isolated context workspace.
//
// OpenCode reads output/answer.md or the final message; the Claude CLI reads
// the final message. Prompts use stdin, and empty replies raise an error.
package proposer

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
)

// SystemArgMax is the argv ceiling above which the system prompt moves into
// stdin instead of --append-system-prompt.
const SystemArgMax = 120000

// ProposerError is a call that did not produce a usable reply. Never swallowed
// into an empty string.
type ProposerError struct {
	Message  string
	Attempts int
	CostUSD  float64
}

func (e *ProposerError) Error() string { return e.Message }

// Proposer runs agentic sessions on one channel, with an audit trail and a
// cache.
type Proposer struct {
	Spec     model.ChannelSpec
	AuditDir string
	Attempts int
	Project  string
	Region   string
	callsMu  sync.Mutex
	Calls    []model.Reply
}

// NewProposer builds a Proposer for one channel. It errors when the channel has
// no model configured.
func NewProposer(spec model.ChannelSpec, auditDir string, attempts int, project, region string) (*Proposer, error) {
	if strings.TrimSpace(spec.Model) == "" {
		return nil, errors.New("Set HARNESS2_IMPROVER_MODEL before starting model sessions")
	}
	if attempts <= 0 {
		attempts = 2
	}
	if project == "" {
		project = config.VertexProject()
	}
	if region == "" {
		region = config.VertexRegion()
	}
	return &Proposer{Spec: spec, AuditDir: auditDir, Attempts: attempts, Project: project, Region: region}, nil
}

// ChannelSpec is the channel this proposer runs on.
func (p *Proposer) ChannelSpec() model.ChannelSpec { return p.Spec }

// AuditDirectory is the audit trail directory.
func (p *Proposer) AuditDirectory() string { return p.AuditDir }

// Env is the scrubbed environment for one session, plus the channel-specific
// additions the CLI reads.
func (p *Proposer) Env() map[string]string {
	var keep []string
	if p.Spec.Kind != "claude_cli" {
		keep = config.ProviderKeys(p.Spec.Model)
	}
	e := config.ScrubEnv(nil, keep...)
	if p.Spec.Kind == "claude_cli" {
		e["CLAUDE_CODE_USE_VERTEX"] = "1"
		e["ANTHROPIC_VERTEX_PROJECT_ID"] = p.Project
		e["CLOUD_ML_REGION"] = p.Region
		e["ANTHROPIC_MODEL"] = p.Spec.Model
	} else {
		e["GOOGLE_VERTEX_PROJECT"] = p.Project
		e["GOOGLE_VERTEX_LOCATION"] = p.Region
		e["VERTEXAI_LOCATION"] = p.Region
	}
	return e
}

// Call runs one session. It returns a ProposerError when no usable reply is
// produced after the configured attempts.
func (p *Proposer) Call(mission, contextDir, label string, opts model.CallOptions) (ret model.Reply, retErr error) {
	if err := plugin.EmitDefault(plugin.EventBeforePropose, map[string]any{
		"label":   label,
		"channel": p.Spec.Kind,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "warning: hook %s: %v\n", plugin.EventBeforePropose, err)
	}
	defer func() {
		if err := plugin.EmitDefault(plugin.EventAfterPropose, map[string]any{
			"label":    label,
			"channel":  p.Spec.Kind,
			"ok":       retErr == nil && ret.OK,
			"cost_usd": ret.CostUSD,
			"attempts": ret.Attempts,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: hook %s: %v\n", plugin.EventAfterPropose, err)
		}
	}()
	cacheKey := callFingerprint(label, mission, opts.System, contextDir)
	if cached := p.cached(label, cacheKey, opts.Harvest != ""); cached != nil {
		p.callsMu.Lock()
		p.Calls = append(p.Calls, *cached)
		p.callsMu.Unlock()
		return *cached, nil
	}

	wall := opts.Timeout
	if wall <= 0 {
		wall = p.Spec.Timeout
	}
	tries := p.Attempts
	if opts.MaxAttempts > 0 {
		tries = opts.MaxAttempts
	}
	if tries < 1 {
		tries = 1
	}

	last := ""
	spentUSD := 0.0
	t0 := time.Now()
	for attempt := 1; attempt <= tries; attempt++ {
		if attempt > 1 {
			time.Sleep(time.Duration(10*(attempt-1)) * time.Second)
		}
		tmp, err := os.MkdirTemp("", "harness2-prop-")
		if err != nil {
			last = err.Error()
			continue
		}
		reply, ok := func() (model.Reply, bool) {
			defer os.RemoveAll(tmp)
			if contextDir != "" && isDir(contextDir) {
				_ = copyTree(contextDir, filepath.Join(tmp, "context"))
			}
			var text, errText string
			var cost float64
			if p.Spec.Kind == "claude_cli" {
				text, cost, errText = p.claudeCLI(tmp, mission, opts.System, wall)
			} else {
				text, cost, errText = p.opencode(tmp, mission, opts.System, wall)
			}
			spentUSD += cost
			if strings.TrimSpace(text) == "" {
				if errText == "" {
					errText = "empty reply"
				}
				last = errText
				return model.Reply{}, false
			}
			r := model.Reply{
				Label:    label,
				Text:     text,
				OK:       true,
				CostUSD:  spentUSD,
				WallS:    round1(time.Since(t0).Seconds()),
				Attempts: attempt,
				Channel:  p.Spec.Kind,
			}
			if opts.Harvest != "" {
				r.Workspace = p.harvest(tmp, opts.Harvest, label, cacheKey)
				if r.Workspace == "" {
					dropWorkspace(p.paths(label, cacheKey))
				}
			}
			p.writeAudit(&r, mission, opts.System, cacheKey)
			return r, true
		}()
		if ok {
			p.callsMu.Lock()
			p.Calls = append(p.Calls, reply)
			p.callsMu.Unlock()
			return reply, nil
		}
	}

	r := model.Reply{
		Label:    label,
		Text:     "",
		OK:       false,
		WallS:    round1(time.Since(t0).Seconds()),
		Attempts: tries,
		Channel:  p.Spec.Kind,
		Error:    last,
		CostUSD:  spentUSD,
	}
	p.callsMu.Lock()
	p.Calls = append(p.Calls, r)
	p.callsMu.Unlock()
	p.writeAudit(&r, mission, opts.System, cacheKey)
	return r, &ProposerError{
		Message:  fmt.Sprintf("[%s] %s/%s: %s", label, p.Spec.Kind, p.Spec.Model, last),
		Attempts: tries,
		CostUSD:  spentUSD,
	}
}

func (p *Proposer) claudeCLI(cwd, mission, system string, wall int) (string, float64, string) {
	cli, err := exec.LookPath("claude")
	if err != nil {
		cli = "claude"
	}
	cmd := []string{
		cli,
		"--dangerously-skip-permissions",
		"-p",
		"--output-format",
		"json",
		"--effort",
		p.Spec.Effort,
	}
	stdin := mission
	if system != "" {
		if len(system) > SystemArgMax {
			stdin = "# SYSTEM INSTRUCTIONS\n\n" + system + "\n\n# END\n\n" + mission
			cmd = append(cmd, "--append-system-prompt", "Follow the SYSTEM INSTRUCTIONS block at the top of the message.")
		} else {
			cmd = append(cmd, "--append-system-prompt", system)
		}
	}
	stdout, stderr, rc, err := runWithTimeout(cmd, cwd, p.Env(), stdin, wall)
	if err != nil {
		return "", 0, err.Error()
	}
	payload := ParseJSON(stdout)
	text := str(payload["result"])
	if text == "" {
		text = str(payload["text"])
	}
	errText := ""
	if truthy(payload["is_error"]) || (payload["subtype"] != nil && str(payload["subtype"]) != "success") {
		errText = fmt.Sprintf("CLI error: %s %s", str(payload["subtype"]), head(text, 200))
		text = ""
	} else if rc != 0 && strings.TrimSpace(text) == "" {
		errText = fmt.Sprintf("rc=%d: %s", rc, tail(stderr, 300))
	}
	return text, num(payload["total_cost_usd"]), errText
}

func (p *Proposer) opencode(cwd, mission, system string, wall int) (string, float64, string) {
	body := mission
	if system != "" {
		body = system + "\n\n---\n\n" + mission
	}
	_ = os.WriteFile(filepath.Join(cwd, "MISSION.md"), []byte(body), 0o644)
	out := filepath.Join(cwd, "output")
	_ = os.MkdirAll(out, 0o755)
	cfg, _ := json.Marshal(map[string]any{"agent": map[string]any{"build": map[string]any{"steps": p.Spec.Steps}}})
	_ = os.WriteFile(filepath.Join(cwd, "opencode.json"), cfg, 0o644)
	prompt := "Read MISSION.md first. Do what it asks. Reply with the requested output as your final message AND save it verbatim to output/answer.md."
	oc, err := OpencodeDir()
	if err != nil {
		return "", 0, err.Error()
	}

	env := p.Env()
	perm, _ := json.Marshal(map[string]any{
		"external_directory": map[string]string{
			"*":                           "deny",
			cwd:                           "allow",
			filepath.ToSlash(cwd) + "/**": "allow",
		},
	})
	env["OPENCODE_PERMISSION"] = string(perm)
	env["XDG_DATA_HOME"] = filepath.Join(cwd, ".ocdata")
	env["XDG_STATE_HOME"] = filepath.Join(cwd, ".ocstate")

	cmd := []string{
		config.Bun(),
		"run",
		"--cwd",
		filepath.Join(oc, "packages", "opencode"),
		"--conditions=browser",
		"src/index.ts",
		"run",
		prompt,
		"--dir",
		cwd,
		"--model",
		p.Spec.Model,
		"--format",
		"json",
	}
	if p.Spec.Effort != "" {
		cmd = append(cmd, "--variant", p.Spec.Effort)
	}
	stdout, stderr, rc, err := runWithTimeout(cmd, cwd, env, "", wall)
	if err != nil {
		return "", 0, err.Error()
	}
	cost := OpencodeCost(stdout)
	text, errText := OpencodeStdout(stdout)
	if errText != "" {
		return "", cost, errText
	}
	ans := filepath.Join(out, "answer.md")
	if data, err := os.ReadFile(ans); err == nil && strings.TrimSpace(string(data)) != "" {
		return string(data), cost, ""
	}
	if strings.TrimSpace(text) != "" {
		return text, cost, ""
	}
	t := tail(strings.TrimSpace(StripOcBanner(stderr)), 300)
	if errText != "" {
		t = errText
	}
	if t == "" {
		t = "empty reply"
	}
	return "", cost, fmt.Sprintf("rc=%d: %s", rc, t)
}

func (p *Proposer) harvest(tmp, sub, label, cacheKey string) string {
	src := filepath.Join(tmp, filepath.FromSlash(sub))
	if !isDir(src) {
		return ""
	}
	dest := p.AuditDir
	if dest == "" {
		d, err := os.MkdirTemp("", "harness2-harvest-")
		if err != nil {
			return ""
		}
		dest = d
	}
	safe := safeLabel(label)
	if cacheKey != "" {
		safe = safe + "." + cacheKey
	}
	dest = filepath.Join(dest, safe+".workspace")
	_ = os.RemoveAll(dest)
	if err := copyTree(src, dest); err != nil {
		return ""
	}
	return dest
}

func (p *Proposer) paths(label, cacheKey string) map[string]string {
	if p.AuditDir == "" {
		return nil
	}
	d := p.AuditDir
	_ = os.MkdirAll(d, 0o755)
	safe := safeLabel(label)
	if cacheKey != "" {
		safe = safe + "." + cacheKey
	}
	return map[string]string{
		"mission":   filepath.Join(d, safe+".mission.md"),
		"system":    filepath.Join(d, safe+".system.md"),
		"response":  filepath.Join(d, safe+".response.md"),
		"meta":      filepath.Join(d, safe+".meta.json"),
		"workspace": filepath.Join(d, safe+".workspace"),
	}
}

func (p *Proposer) cached(label, cacheKey string, requireWorkspace bool) *model.Reply {
	paths := p.paths(label, cacheKey)
	if paths == nil {
		return nil
	}
	data, err := os.ReadFile(paths["response"])
	if err != nil {
		return nil
	}
	if requireWorkspace && !isDir(paths["workspace"]) {
		return nil
	}
	txt := string(data)
	if strings.TrimSpace(txt) == "" {
		return nil
	}
	r := &model.Reply{
		Label:   label,
		Text:    txt,
		OK:      true,
		CostUSD: 0,
		Cached:  true,
		Channel: p.Spec.Kind,
		Audit:   paths["response"],
	}
	if isDir(paths["workspace"]) {
		r.Workspace = paths["workspace"]
	}
	return r
}

func (p *Proposer) writeAudit(r *model.Reply, mission, system, cacheKey string) {
	paths := p.paths(r.Label, cacheKey)
	if paths == nil {
		return
	}
	_ = os.WriteFile(paths["mission"], []byte(mission), 0o644)
	if system != "" {
		_ = os.WriteFile(paths["system"], []byte(system), 0o644)
	}
	_ = os.WriteFile(paths["response"], []byte(r.Text), 0o644)
	meta, _ := json.MarshalIndent(map[string]any{
		"label":    r.Label,
		"ok":       r.OK,
		"channel":  r.Channel,
		"model":    p.Spec.Model,
		"effort":   p.Spec.Effort,
		"attempts": r.Attempts,
		"wall_s":   r.WallS,
		"cost_usd": r.CostUSD,
		"error":    r.Error,
	}, "", "  ")
	_ = os.WriteFile(paths["meta"], meta, 0o644)
	r.Audit = paths["response"]
}

func dropWorkspace(paths map[string]string) {
	if paths != nil {
		_ = os.RemoveAll(paths["workspace"])
	}
}

// OpencodeDir is the upstream OpenCode checkout to run through bun.
func OpencodeDir() (string, error) {
	oc := config.OpencodeDir()
	if _, err := os.Stat(filepath.Join(oc, "packages", "opencode", "src", "index.ts")); err != nil {
		return "", fmt.Errorf("no OpenCode checkout at %s (config.OPENCODE_DIR); run harness2 setup <benchmark> to clone the pinned commit there", oc)
	}
	return oc, nil
}

// ParseJSON is the claude CLI's one JSON object, tolerating banners and
// trailing noise around it.
func ParseJSON(stdout string) map[string]any {
	s := strings.TrimSpace(stdout)
	if s == "" {
		return map[string]any{}
	}
	var direct map[string]any
	if err := json.Unmarshal([]byte(s), &direct); err == nil {
		return direct
	}
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			var got map[string]any
			if err := json.Unmarshal([]byte(line), &got); err == nil {
				return got
			}
		}
	}
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i >= 0 && i < j {
		var got map[string]any
		if err := json.Unmarshal([]byte(s[i:j+1]), &got); err == nil {
			return got
		}
	}
	return map[string]any{"result": s}
}

var ocBanner = regexp.MustCompile(`(?m)^(?:Performing one time database migration[^\n]*|sqlite-migration:[^\n]*|Database migration complete\.)[ \t]*$`)

// StripOcBanner drops the migration banner lines from OpenCode output.
func StripOcBanner(s string) string {
	return ocBanner.ReplaceAllString(s, "")
}

// OpencodeStdout folds `opencode run --format json` into (final assistant text,
// error text).
func OpencodeStdout(stdout string) (string, string) {
	var texts, errs []string
	sawJSON := false
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		sawJSON = true
		part := obj(ev, "part")
		ptype := str(part["type"])
		if ptype == "" {
			ptype = str(ev["type"])
		}
		switch ptype {
		case "text":
			if t, ok := part["text"].(string); ok && strings.TrimSpace(t) != "" {
				texts = append(texts, t)
			}
		case "error":
			e := ev["error"]
			msg := ""
			if m, ok := e.(map[string]any); ok {
				msg = strings.TrimSpace(str(obj(m, "data")["message"]))
				if msg == "" {
					msg = strings.TrimSpace(str(m["name"]))
				}
			} else {
				msg = strings.TrimSpace(str(e))
			}
			if msg != "" {
				errs = append(errs, msg)
			}
		}
	}
	if !sawJSON {
		return strings.TrimSpace(StripOcBanner(stdout)), ""
	}
	joined := strings.Join(texts, "\n\n")
	errText := tail(strings.Join(errs, "; "), 300)
	return joined, errText
}

// OpencodeCost reads the session cost from the JSONL stream, last value wins.
func OpencodeCost(stdout string) float64 {
	total := 0.0
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		for _, key := range []string{"cost", "total_cost_usd"} {
			if v, ok := ev[key]; ok {
				if f, ok := v.(float64); ok {
					total = f
				}
			}
		}
		if part := obj(ev, "part"); part != nil {
			if v, ok := part["cost"]; ok {
				if f, ok := v.(float64); ok {
					total = f
				}
			}
		}
	}
	return total
}

// --- helpers ---

var safeLabelRe = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func safeLabel(label string) string {
	return safeLabelRe.ReplaceAllString(label, "_")
}

func callFingerprint(label, mission, system, contextDir string) string {
	h := sha1.New()
	h.Write([]byte(label))
	h.Write([]byte{0})
	h.Write([]byte(mission))
	h.Write([]byte{0})
	h.Write([]byte(system))
	h.Write([]byte{0})
	if contextDir != "" && isDir(contextDir) {
		var files []string
		_ = filepath.WalkDir(contextDir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			files = append(files, p)
			return nil
		})
		sortStrings(files)
		for _, p := range files {
			rel, _ := filepath.Rel(contextDir, p)
			h.Write([]byte(filepath.ToSlash(rel)))
			h.Write([]byte{0})
			if data, err := os.ReadFile(p); err == nil {
				h.Write(data)
			}
			h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func runWithTimeout(argv []string, cwd string, env map[string]string, stdin string, wall int) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(wall)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = envSlice(env)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	setProcAttrs(cmd)
	cmd.Cancel = func() error {
		killTree(cmd)
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), errBuf.String(), -1, fmt.Errorf("timeout after %ds", wall)
	}
	rc := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			rc = ee.ExitCode()
		} else {
			return out.String(), errBuf.String(), -1, err
		}
	}
	return out.String(), errBuf.String(), rc, nil
}

func envSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sortStrings(out)
	return out
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		return os.WriteFile(t, data, 0o644)
	})
}

func obj(d map[string]any, key string) map[string]any {
	if v, ok := d[key].(map[string]any); ok {
		return v
	}
	return map[string]any{}
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func num(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case string:
		f, _ := strconv.ParseFloat(t, 64)
		return f
	}
	return 0
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	}
	return false
}

func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func round1(x float64) float64 {
	return float64(int64(x*10+0.5)) / 10
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// proc_unix.go / proc_windows.go provide setProcAttrs and killTree.
var _ = runtime.GOOS
