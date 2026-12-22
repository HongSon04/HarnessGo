package jobbench

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// TempBase is TEMP_BASE: the per-rollout workspace root. Python hardcoded
// /tmp/hevo_ws; this port uses the OS temp dir so it works on Windows.
func TempBase() string {
	return filepath.Join(os.TempDir(), "hevo_ws")
}

// TrajDirName is TRAJ_DIR_NAME.
const TrajDirName = "model_traj"

// EventPrefix is EVENT_PREFIX.
const EventPrefix = `{"type":`

// RunnerPrompt is PROMPT: the task prompt the JobBench opencode runner sends.
const RunnerPrompt = `=== TASK FOLDER ===
{task_folder}

=== INSTRUCTIONS ===
1. Read the TASK_INSTRUCTIONS.txt file in the task folder above
2. Based on the Reference Files section in TASK_INSTRUCTIONS.txt, read the corresponding files from the same task folder using appropriate tools.
3. Complete the task as specified in TASK_INSTRUCTIONS.txt
4. Only save the final deliverables to the output directory specified below. Do not save any intermediate or temporary files.

=== OUTPUT DIRECTORY ===
{output_dir}

IMPORTANT:
- All reference files are in the task folder: {task_folder}
- Only save the final deliverables to the output directory {output_dir}. Do not save any intermediate or temporary files.
- You MUST only access files within {workspace} or search online for new reference files if you find needed. Do NOT access any files or directories in this system outside of this path.
- If you encounter ambiguous or conflicting information, analyze the conflict, explain your reasoning, and justify the approach you choose.
- If a file cannot be read directly (e.g., .xlsx, .docx, .db, .pptx), use appropriate tools, MCP servers, or code to extract and process its contents.`

// RunnerSettings is Settings: the environment contract the adapter writes.
type RunnerSettings struct {
	TaskIDs        []string
	Label          string
	RenderDir      string
	TasksBase      string
	OpencodeDir    string
	ModelID        string
	AgentName      string
	Variant        string
	AgentSteps     string
	TimeoutPerTask string
	MaxRetries     int
	LogDir         string
}

// RunnerSettingsFromEnv resolves the environment contract; a bad one returns an
// error naming the missing variable.
func RunnerSettingsFromEnv() (*RunnerSettings, error) {
	env := os.Environ()
	get := func(name string) string {
		for _, kv := range env {
			if strings.HasPrefix(kv, name+"=") {
				return kv[len(name)+1:]
			}
		}
		return ""
	}
	var missing []string
	for _, n := range []string{"MODEL_ID", "LABEL", "HARNESS_RENDER_DIR", "TASK_IDS"} {
		if get(n) == "" {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("unset: %s", strings.Join(missing, ", "))
	}
	renderDir := get("HARNESS_RENDER_DIR")
	if st, err := os.Stat(filepath.Join(renderDir, ".opencode")); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("HARNESS_RENDER_DIR has no .opencode/: %s", renderDir)
	}
	opencodeDir := get("OPENCODE_DIR")
	if opencodeDir == "" {
		opencodeDir = configOpencodeDir()
	}
	if st, err := os.Stat(filepath.Join(opencodeDir, "packages", "opencode")); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("OpenCode not installed at %s", opencodeDir)
	}
	tasksBase := get("TASKS_BASE_DIR")
	if tasksBase == "" {
		tasksBase = filepath.Join(configJBRepo(), "dataset", "main")
	}
	maxRetries := 2
	if v := get("MAX_RETRIES"); v != "" {
		fmt.Sscanf(v, "%d", &maxRetries)
	}
	timeout := get("TIMEOUT_PER_TASK")
	if timeout == "" {
		timeout = "3600"
	}
	return &RunnerSettings{
		TaskIDs:        strings.Fields(get("TASK_IDS")),
		Label:          get("LABEL"),
		RenderDir:      renderDir,
		TasksBase:      tasksBase,
		OpencodeDir:    opencodeDir,
		ModelID:        get("MODEL_ID"),
		AgentName:      get("AGENT_NAME"),
		Variant:        get("VARIANT"),
		AgentSteps:     get("AGENT_STEPS"),
		TimeoutPerTask: timeout,
		MaxRetries:     maxRetries,
		LogDir:         filepath.Join(tasksBase, ".harness2-logs"),
	}, nil
}

func hms() string   { return time.Now().Format("15:04:05") }
func stamp() string { return time.Now().Format("20060102_150405") }

func nonEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) > 0
}

func appendLog(logFile, line string) {
	fmt.Println(line)
	f, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

func sandboxOf(workspace string) string {
	h := sha1.Sum([]byte(filepath.Base(workspace)))
	return filepath.Join(filepath.Dir(workspace), "sb-"+hex.EncodeToString(h[:])[:12])
}

func permissionJSON(workspace string) string {
	sandbox := sandboxOf(workspace)
	allow := map[string]string{
		"*":                "deny",
		"/tmp":             "allow",
		"/tmp/*":           "allow",
		"/tmp/**":          "allow",
		TempBase() + "/*":  "allow",
		TempBase() + "/**": "deny",
		sandbox + "/**":    "allow",
		workspace + "/**":  "allow",
	}
	doc := map[string]any{"external_directory": allow}
	b, _ := json.Marshal(doc)
	return string(b)
}

func stageSandbox(workspace string) {
	sandbox := sandboxOf(workspace)
	_ = os.RemoveAll(sandbox)
	for _, name := range []string{"npm-global", "python-user", "tmp"} {
		_ = os.MkdirAll(filepath.Join(sandbox, name), 0o755)
	}
}

func isolationEnv(workspace, path string) map[string]string {
	sandbox := sandboxOf(workspace)
	npm := filepath.Join(sandbox, "npm-global")
	user := filepath.Join(sandbox, "python-user")
	parts := []string{filepath.Join(npm, "bin"), filepath.Join(user, "bin"), path}
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return map[string]string{
		"NPM_CONFIG_PREFIX": npm,
		"PYTHONUSERBASE":    user,
		"TMPDIR":            filepath.Join(sandbox, "tmp"),
		"PATH":              strings.Join(kept, string(os.PathListSeparator)),
	}
}

func resetTask(taskDir, workspace string) {
	_ = os.RemoveAll(filepath.Join(workspace, "task_folder"))
	_ = os.RemoveAll(filepath.Join(workspace, "output"))
	_ = copyTree(taskDir, filepath.Join(workspace, "task_folder"))
	_ = os.MkdirAll(filepath.Join(workspace, "output"), 0o755)
}

func stageTask(taskDir, renderDir, workspace string) {
	_ = os.RemoveAll(workspace)
	_ = os.MkdirAll(filepath.Join(workspace, "output"), 0o755)
	_ = copyTree(taskDir, filepath.Join(workspace, "task_folder"))
	_ = copyTree(filepath.Join(renderDir, ".opencode"), filepath.Join(workspace, ".opencode"))
	if st, err := os.Stat(filepath.Join(renderDir, "AGENTS.md")); err == nil && !st.IsDir() {
		data, _ := os.ReadFile(filepath.Join(renderDir, "AGENTS.md"))
		_ = os.WriteFile(filepath.Join(workspace, "AGENTS.md"), data, 0o644)
	}
	if st, err := os.Stat(filepath.Join(renderDir, "scripts")); err == nil && st.IsDir() {
		_ = copyTree(filepath.Join(renderDir, "scripts"), filepath.Join(workspace, "scripts"))
	}
}

func runnerCommand(cfg *RunnerSettings, workspace, prompt, title string) []string {
	cmd := []string{
		"bun", "run",
		"--cwd", filepath.Join(cfg.OpencodeDir, "packages", "opencode"),
		"--conditions=browser",
		"src/index.ts", "run", prompt,
		"--dir", workspace,
	}
	if cfg.AgentName != "" {
		cmd = append(cmd, "--agent", cfg.AgentName)
	}
	if cfg.Variant != "" {
		cmd = append(cmd, "--variant", cfg.Variant)
	}
	return append(cmd, "--model", cfg.ModelID, "--title", title, "--format", "json")
}

func attempt(cfg *RunnerSettings, workspace, trajFile, logFile, taskName string, attemptNo int) int {
	if cfg.AgentSteps != "" {
		opencodeJSON := filepath.Join(workspace, "opencode.json")
		if _, err := os.Stat(opencodeJSON); err != nil {
			var steps any
			if err := json.Unmarshal([]byte(cfg.AgentSteps), &steps); err == nil {
				doc := map[string]any{"agent": map[string]any{"build": map[string]any{"steps": steps}}}
				b, _ := json.Marshal(doc)
				_ = os.WriteFile(opencodeJSON, append(b, '\n'), 0o644)
			}
		}
	}
	prompt := strings.NewReplacer(
		"{task_folder}", filepath.Join(workspace, "task_folder"),
		"{output_dir}", filepath.Join(workspace, "output"),
		"{workspace}", workspace,
	).Replace(RunnerPrompt)
	title := fmt.Sprintf("%s | %s | a%d", taskName, cfg.Label, attemptNo)
	raw := filepath.Join(filepath.Dir(trajFile), fmt.Sprintf(".%s_a%d.stdout.%d", taskName, attemptNo, os.Getpid()))

	outF, _ := os.Create(raw)
	errF, _ := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	// The runner hands its environment to OpenCode as-is (Python:
	// `{**os.environ, **_isolation_env(...)}`): the adapter already scrubbed
	// it and kept exactly the provider keys the solver model needs, so
	// scrubbing again here would strip the solver's own credentials.
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			setEnv(env, k, v)
		}
	}
	for k, v := range isolationEnv(workspace, envValue(env, "PATH")) {
		setEnv(env, k, v)
	}
	env["OPENCODE_PERMISSION"] = permissionJSON(workspace)
	argv := runnerCommand(cfg, workspace, prompt, title)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = cfg.OpencodeDir
	cmd.Env = envSlice(env)
	cmd.Stdout = outF
	cmd.Stderr = errF
	setDetached(cmd)
	code := runWithTimeout(cmd, cfg.TimeoutPerTask)
	_ = outF.Close()
	_ = errF.Close()

	rawData, _ := os.ReadFile(raw)
	// Keep the newlines between events: the renderers parse one JSON object
	// per line, so joining lines without "\n" would glue the whole stream
	// into a single unparseable line.
	var kept strings.Builder
	rawText := string(rawData)
	for len(rawText) > 0 {
		i := strings.IndexByte(rawText, '\n')
		var line string
		if i < 0 {
			line = rawText
			rawText = ""
		} else {
			line = rawText[:i+1]
			rawText = rawText[i+1:]
		}
		if strings.HasPrefix(line, EventPrefix) {
			kept.WriteString(line)
		}
	}
	_ = os.WriteFile(trajFile, []byte(kept.String()), 0o644)
	_ = os.Remove(raw)
	return code
}

// runWithTimeout runs cmd (already started via cmd.Start inside) and kills
// its process group when the per-attempt limit expires. It replaces the GNU
// `timeout --kill-after=30s <limit>` wrapper the Python runner puts around
// OpenCode: on expiry the exit code is 124, the code the timeout(1) wrapper
// reports and noteExit explains.
func runWithTimeout(cmd *exec.Cmd, limit string) int {
	if err := cmd.Start(); err != nil {
		return 1
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	secs, err := strconv.Atoi(strings.TrimSpace(limit))
	if err != nil || secs <= 0 {
		secs = 3600
	}
	timer := time.NewTimer(time.Duration(secs) * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		return 1
	case <-timer.C:
		killDetached(cmd)
		<-done
		return 124
	}
}

// setEnv stores k=v in env, dropping any differently-cased duplicate key on
// Windows (where e.g. "Path" and "PATH" refer to the same variable).
func setEnv(env map[string]string, k, v string) {
	if runtime.GOOS == "windows" {
		for existing := range env {
			if existing != k && strings.EqualFold(existing, k) {
				delete(env, existing)
			}
		}
	}
	env[k] = v
}

// movePath moves src to dst using os.Rename, falling back to recursive copy
// (preserving file modes) plus os.RemoveAll(src) when Rename fails (e.g.
// cross-device moves or overwriting an existing directory on Windows).
func movePath(src, dst string) error {
	if filepath.Clean(src) == filepath.Clean(dst) {
		return nil
	}
	linfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to move symlink %q", src)
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
		err = filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to copy symlink %q", p)
			}
			rel, err := filepath.Rel(src, p)
			if err != nil {
				return err
			}
			target := filepath.Join(absDst, rel)
			relCheck, err := filepath.Rel(absDst, target)
			if err != nil || filepath.IsAbs(relCheck) || relCheck == ".." ||
				strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
				return fmt.Errorf("copy target %q escapes destination %q", target, dst)
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if d.IsDir() {
				if err := os.MkdirAll(target, fi.Mode().Perm()); err != nil {
					return err
				}
				return os.Chmod(target, fi.Mode().Perm())
			}
			return copyFileMode(p, target, fi.Mode().Perm())
		})
		if err != nil {
			return err
		}
	} else {
		if st, err := os.Stat(dst); err == nil && st.IsDir() {
			if err := os.RemoveAll(dst); err != nil {
				return err
			}
		}
		if err := copyFileMode(src, absDst, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return os.RemoveAll(src)
}

func copyFileMode(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}

// envValue reads key from an environment map case-insensitively (Windows
// spells the ambient variable "Path").
func envValue(env map[string]string, key string) string {
	if v, ok := env[key]; ok {
		return v
	}
	for k, v := range env {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

func noteExit(trajFile, logFile string, code int, limit string, kept bool) {
	if code == 0 {
		return
	}
	span := limit + " s"
	if _, err := strconv.Atoi(limit); err != nil {
		span = limit
	}
	var why string
	switch {
	case code == 124:
		why = fmt.Sprintf("was stopped at the %s time limit (exit 124)", span)
	case code == -9 || code == 137:
		why = fmt.Sprintf("was killed with SIGKILL (%d), after the %s time limit or by the system", code, span)
	case code < 0:
		why = fmt.Sprintf("was killed by signal %d", -code)
	default:
		why = fmt.Sprintf("exited with status %d", code)
	}
	outcome := "the output directory was empty"
	if kept {
		outcome = "files already in the output directory were kept as the deliverable"
	}
	message := fmt.Sprintf("Rollout runner: the executor %s; %s.", why, outcome)
	event := map[string]any{
		"type":      "error",
		"timestamp": time.Now().UnixMilli(),
		"error":     map[string]any{"name": "RunnerExit", "data": map[string]any{"message": message}},
	}
	b, _ := json.Marshal(event)
	f, err := os.OpenFile(trajFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = f.WriteString("\n" + string(b) + "\n")
		_ = f.Close()
	}
	appendLog(logFile, fmt.Sprintf("[%s] EXIT %d: %s", hms(), code, message))
}

func validateTaskID(taskID string) error {
	if taskID == "" || strings.ContainsRune(taskID, 0) || filepath.IsAbs(taskID) || filepath.VolumeName(taskID) != "" {
		return fmt.Errorf("invalid taskID %q", taskID)
	}
	for _, seg := range strings.FieldsFunc(taskID, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("invalid taskID %q", taskID)
		}
	}
	return nil
}

func validateLabel(label string) error {
	if label == "" || label == "." || label == ".." || strings.ContainsRune(label, 0) ||
		strings.ContainsAny(label, `/\`) || filepath.IsAbs(label) || filepath.VolumeName(label) != "" {
		return fmt.Errorf("invalid label %q", label)
	}
	return nil
}

// RunOne rolls one task; the existing-output skip mirrors the adapter's resume.
func RunOne(cfg *RunnerSettings, taskID string) bool {
	if err := validateTaskID(taskID); err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
		return false
	}
	if err := validateLabel(cfg.Label); err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
		return false
	}
	taskParent := filepath.Join(cfg.TasksBase, filepath.FromSlash(taskID))
	taskDir := filepath.Join(taskParent, "task_folder")
	taskName := strings.ReplaceAll(taskID, "/", "_")
	finalOutputDir := filepath.Join(taskParent, "model_output", cfg.Label)
	trajDir := filepath.Join(taskParent, TrajDirName, cfg.Label)
	logFile := filepath.Join(cfg.LogDir, fmt.Sprintf("hevo_%s_%s_%s.log", taskName, cfg.Label, stamp()))

	if st, err := os.Stat(taskDir); err != nil || !st.IsDir() {
		appendLog(logFile, fmt.Sprintf("[ERROR] no task_folder: %s", taskDir))
		return false
	}
	if nonEmpty(finalOutputDir) {
		fmt.Printf("[%s] SKIP (done): %s (%s)\n", hms(), taskID, cfg.Label)
		return true
	}
	_ = os.MkdirAll(trajDir, 0o755)

	workspace := filepath.Join(TempBase(), fmt.Sprintf("%s_%s_%d", taskName, cfg.Label, os.Getpid()))
	outputDir := filepath.Join(workspace, "output")
	stageTask(taskDir, cfg.RenderDir, workspace)
	stageSandbox(workspace)

	for attemptNo := 1; attemptNo <= cfg.MaxRetries; attemptNo++ {
		if attemptNo > 1 {
			resetTask(taskDir, workspace)
			stageSandbox(workspace)
		}
		trajFile := filepath.Join(trajDir, fmt.Sprintf("%s_%s_attempt%d_%s.jsonl", taskName, cfg.Label, attemptNo, stamp()))
		appendLog(logFile, fmt.Sprintf("[%s] run %s (%s) attempt %d -> %s", hms(), taskID, cfg.Label, attemptNo, trajFile))
		code := attempt(cfg, workspace, trajFile, logFile, taskName, attemptNo)
		noteExit(trajFile, logFile, code, cfg.TimeoutPerTask, nonEmpty(outputDir))
		if nonEmpty(outputDir) {
			break
		}
		if code == 124 || code == 137 {
			appendLog(logFile, fmt.Sprintf("[%s] TIMEOUT %s attempt %d", hms(), taskID, attemptNo))
		}
	}

	delivered := nonEmpty(outputDir)
	moveErrs := 0
	if delivered {
		_ = os.MkdirAll(finalOutputDir, 0o755)
		entries, _ := os.ReadDir(outputDir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			src := filepath.Join(outputDir, e.Name())
			dst := filepath.Join(finalOutputDir, e.Name())
			if err := movePath(src, dst); err != nil {
				moveErrs++
				appendLog(logFile, fmt.Sprintf("[ERROR] move %s -> %s: %v", src, dst, err))
			}
		}
		if moveErrs == 0 {
			appendLog(logFile, fmt.Sprintf("[%s] output -> %s", hms(), finalOutputDir))
		}
	} else {
		appendLog(logFile, fmt.Sprintf("[%s] NO OUTPUT for %s (%s)", hms(), taskID, cfg.Label))
	}
	if moveErrs == 0 {
		_ = os.RemoveAll(workspace)
		_ = os.RemoveAll(sandboxOf(workspace))
	}
	return delivered && moveErrs == 0 && nonEmpty(finalOutputDir)
}

// RunJobBenchOpencode is main(): run every task in TASK_IDS.
func RunJobBenchOpencode() int {
	cfg, err := RunnerSettingsFromEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
		return 2
	}
	fmt.Printf("=== harness eval: LABEL=%s MODEL=%s AGENT=%s ===\n", cfg.Label, cfg.ModelID, cfg.AgentName)
	fmt.Printf("render: %s\n", cfg.RenderDir)
	_ = os.MkdirAll(cfg.LogDir, 0o755)
	_ = os.MkdirAll(TempBase(), 0o755)
	var failed []string
	for _, taskID := range cfg.TaskIDs {
		if !RunOne(cfg, taskID) {
			failed = append(failed, taskID)
		}
	}
	fmt.Printf("=== harness eval done: %s ===\n", cfg.Label)
	if len(failed) > 0 {
		fmt.Printf("no output for: %s\n", strings.Join(failed, ", "))
		return 1
	}
	return 0
}
