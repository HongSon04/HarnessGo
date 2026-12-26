package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/exp"
)

const (
	hooksRunMaxStdinBytes   = 256 * 1024
	hooksRunDefaultBudget   = 2000
	hooksRunMinBudget       = 256
	hooksRunMaxBudget       = 16000
	hooksRunStopReminder    = "If you verified a non-obvious fix this session, distill one atomic lesson via harness2_exp_add or harness2 exp distill-git."
	maxHookTargetFiles      = 10
	maxHookTargetFileDepth  = 4
	maxHookTargetFileLength = 512
)

var (
	hooksFailLineRe = regexp.MustCompile(`(?m)(?:^|\s)(?:--- FAIL:|FAIL\t|FAIL\s+\S+)`)
	hooksFailTextRe = regexp.MustCompile(`(?i)(?:\berror:\s|\bfatal:\s|\bpanic:|\bexception\b|\btraceback\b|\bsyntaxerror\b|\btypeerror\b|\breferenceerror\b|\bassertionerror\b|\bsegmentation fault\b|\bcommand not found\b|\bpermission denied\b|\bexit status [1-9]\d*|\bexited with (?:code |status )?[1-9]\d*|\bnon-zero exit\b|\berr!)`)
	hookURLRe       = regexp.MustCompile(`(?i)^(?:[a-z][a-z0-9+.-]+://|(?:mailto|data|javascript|blob|about):)`)
	hookWinDriveRe  = regexp.MustCompile(`^[A-Za-z]:/`)

	hookTargetFileKeys = map[string]bool{
		"file_path":   true,
		"path":        true,
		"TargetFile":  true,
		"paths":       true,
		"target_file": true,
		"filePath":    true,
		"targetFile":  true,
		"file_paths":  true,
		"filePaths":   true,
	}
)

type hooksRunOptions struct {
	ide         string
	event       string
	budgetChars int
	domain      string
	project     string
}

func cmdHooksRun(args []string) int {
	return runHooks(os.Stdin, os.Stdout, args)
}

// runHooks executes the active reflexion hook handler against a bounded JSON
// payload from in, writing structured guidance to out when relevant. It always
// returns 0 so IDE tool execution is never blocked by hook errors or bad input.
func runHooks(in io.Reader, out io.Writer, args []string) int {
	if out == nil {
		out = io.Discard
	}
	opts, showHelp := parseHooksRunArgs(args)
	if showHelp {
		hooksUsage()
		return 0
	}

	var payload map[string]any
	if in != nil {
		raw, err := io.ReadAll(io.LimitReader(in, hooksRunMaxStdinBytes))
		if err == nil {
			trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
			if len(trimmed) > 0 {
				var obj map[string]any
				dec := json.NewDecoder(bytes.NewReader(trimmed))
				dec.UseNumber()
				if jsonErr := dec.Decode(&obj); jsonErr == nil && obj != nil {
					payload = obj
				}
			}
		}
	}

	event := strings.TrimSpace(opts.event)
	if event == "" && payload != nil {
		event = firstStringField(payload, "hook_event_name", "hookEventName", "event")
	}
	canonEvent, kind := classifyHookEvent(event)
	if kind == "" {
		return 0
	}

	switch kind {
	case "stop":
		writeHookOutput(out, opts.ide, canonEvent, nil, hooksRunStopReminder, opts.budgetChars)
		return 0

	case "failure":
		if payload == nil {
			return 0
		}
		failed, cmdText, errText := extractToolFailure(payload)
		if !failed {
			return 0
		}
		errText, _ = truncateUTF8Bytes(errText, captureFailureMaxErrorBytes)
		cmdText, _ = truncateUTF8Bytes(cmdText, captureFailureMaxCommandBytes)
		scrubbedCmd := scrubFailureText(cmdText)
		scrubbedErr := scrubFailureText(errText)
		tokens, query := extractFailureTokens(scrubbedCmd, scrubbedErr)
		if len(tokens) == 0 || strings.TrimSpace(query) == "" {
			return 0
		}
		hits := searchHookLessons(tokens, query, opts.domain, opts.project, opts.budgetChars, 5)
		if len(hits) == 0 {
			return 0
		}
		writeHookOutput(out, opts.ide, canonEvent, hits, "Matched verified lessons for this failure.", opts.budgetChars)
		return 0

	case "prompt":
		if payload == nil {
			return 0
		}
		targetFiles := extractTargetFiles(payload)
		promptText := extractHookContextText(payload)
		if strings.TrimSpace(promptText) == "" && len(targetFiles) == 0 {
			return 0
		}
		var textTokens []string
		if strings.TrimSpace(promptText) != "" {
			promptText, _ = truncateUTF8Bytes(promptText, captureFailureMaxCommandBytes)
			scrubbed := scrubFailureText(promptText)
			textTokens, _ = extractFailureTokens("", scrubbed)
		}
		hits := recallHookPromptLessons(targetFiles, textTokens, opts.domain, opts.project, opts.budgetChars, 3)
		if len(hits) == 0 {
			return 0
		}
		writeHookOutput(out, opts.ide, canonEvent, hits, "Matched prior lessons for this context.", opts.budgetChars)
		return 0
	}
	return 0
}

func parseHooksRunArgs(args []string) (hooksRunOptions, bool) {
	opts := hooksRunOptions{
		ide:         "generic",
		budgetChars: hooksRunDefaultBudget,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--help" || a == "-h" {
			return opts, true
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--ide"); ok {
			if err == nil {
				i = ni
				switch strings.ToLower(strings.TrimSpace(val)) {
				case "antigravity", "claude-code", "cursor", "generic":
					opts.ide = strings.ToLower(strings.TrimSpace(val))
				}
			}
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--event"); ok {
			if err == nil {
				opts.event, i = strings.TrimSpace(val), ni
			}
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--budget-chars"); ok {
			if err == nil {
				i = ni
				if n, convErr := strconv.Atoi(strings.TrimSpace(val)); convErr == nil {
					opts.budgetChars = clampHookBudget(n)
				}
			}
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--domain"); ok {
			if err == nil {
				opts.domain, i = strings.TrimSpace(val), ni
			}
			continue
		}
		if val, ni, ok, err := nextFlagValue(args, i, "--project"); ok {
			if err == nil {
				opts.project, i = strings.TrimSpace(val), ni
			}
			continue
		}
	}
	opts.budgetChars = clampHookBudget(opts.budgetChars)
	return opts, false
}

func clampHookBudget(n int) int {
	if n < hooksRunMinBudget {
		return hooksRunMinBudget
	}
	if n > hooksRunMaxBudget {
		return hooksRunMaxBudget
	}
	return n
}

func classifyHookEvent(event string) (canonical, kind string) {
	switch strings.ToLower(strings.TrimSpace(event)) {
	case "posttooluse", "after_tool", "tool_error", "post_tool_use":
		return "PostToolUse", "failure"
	case "sessionstart", "session_start":
		return "SessionStart", "prompt"
	case "pretooluse", "pre_tool_use":
		return "PreToolUse", "prompt"
	case "beforesubmitprompt", "before_submit_prompt":
		return "beforeSubmitPrompt", "prompt"
	case "stop":
		return "Stop", "stop"
	default:
		return "", ""
	}
}

var genericHookTokens = map[string]bool{
	"error": true, "errors": true, "failed": true, "failure": true, "fail": true,
	"panic": true, "fatal": true, "exception": true, "traceback": true,
	"exit": true, "status": true, "code": true, "stdout": true, "stderr": true,
	"bash": true, "shell": true, "sh": true, "edit": true, "write": true,
	"read": true, "grep": true, "glob": true, "tool": true, "command": true,
	"return": true, "result": true, "output": true, "message": true,
}

func filterSpecificHookTokens(tokens []string) []string {
	var out []string
	for _, t := range tokens {
		lc := strings.ToLower(strings.TrimSpace(t))
		if len(lc) < 2 || genericHookTokens[lc] {
			continue
		}
		out = append(out, lc)
	}
	return out
}

func searchHookLessons(tokens []string, _ string, domain, project string, budget, limit int) []exp.CompactSearchResult {
	specific := filterSpecificHookTokens(tokens)
	if len(specific) == 0 {
		return nil
	}
	query := strings.Join(specific, " ")
	results, err := expStore().SearchWithOptions(exp.SearchOptions{
		Query:           query,
		Domain:          domain,
		Project:         project,
		Compact:         true,
		BudgetChars:     budget,
		Limit:           limit,
		SkipVectorWrite: true,
	})
	if err != nil || len(results) == 0 {
		return nil
	}
	var kept []exp.SearchResult
	for _, r := range results {
		if countQueryOverlap(specific, r.Record) > 0 {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return exp.ToCompact(kept)
}

// recallHookPromptLessons recalls relevant lessons for PreToolUse / SessionStart /
// beforeSubmitPrompt hooks. When target files are extracted from the hook payload,
// it runs file-anchored RecallForFiles first (with 1-hop linked guardrails); if no
// anchored hit is found and prompt text has meaningful tokens, it falls back to
// SearchWithOptions.
func recallHookPromptLessons(targetFiles []string, textTokens []string, domain, project string, budget, limit int) []exp.CompactSearchResult {
	if len(targetFiles) > 0 {
		anchored, err := expStore().RecallForFiles(exp.FileRecallOptions{
			Files:       targetFiles,
			Domain:      domain,
			Project:     project,
			Limit:       limit,
			BudgetChars: budget,
			SpreadHops:  1,
		})
		if err == nil && len(anchored) > 0 {
			return exp.ToCompact(anchored)
		}
	}
	if len(textTokens) == 0 {
		return nil
	}
	return searchHookLessons(textTokens, strings.Join(textTokens, " "), domain, project, budget, limit)
}

// extractTargetFiles extracts normalized relative file paths from Claude Code,
// Cursor, and Antigravity hook payloads (e.g., PreToolUse / Edit / Write / Read).
// Traversal is bounded to depth 4, ignores URLs and secret-shaped strings,
// deduplicates paths, and caps the result at 10 files.
func extractTargetFiles(payload map[string]any) []string {
	if len(payload) == 0 {
		return nil
	}
	roots := hookWorkspaceRoots()
	var out []string
	seen := map[string]bool{}
	collectTargetFiles(payload, roots, &out, seen, 0)
	return out
}

func hookWorkspaceRoots() []string {
	var rawRoots []string
	if cwd, err := os.Getwd(); err == nil && strings.TrimSpace(cwd) != "" {
		rawRoots = append(rawRoots, cwd)
	}
	if cfgRoot := strings.TrimSpace(config.Root()); cfgRoot != "" {
		rawRoots = append(rawRoots, cfgRoot)
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range rawRoots {
		if abs, err := filepath.Abs(r); err == nil {
			r = abs
		}
		norm := strings.TrimSuffix(strings.ReplaceAll(filepath.Clean(r), "\\", "/"), "/")
		if norm == "" {
			continue
		}
		key := norm
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, norm)
	}
	return out
}

func collectTargetFiles(v any, roots []string, out *[]string, seen map[string]bool, depth int) {
	if depth > maxHookTargetFileDepth || v == nil || len(*out) >= maxHookTargetFiles {
		return
	}
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if len(*out) >= maxHookTargetFiles {
				return
			}
			if k == "tool_response" || k == "toolResponse" {
				continue
			}
			sub := x[k]
			if sub == nil {
				continue
			}
			if hookTargetFileKeys[k] {
				addTargetFileValue(sub, roots, out, seen, depth)
				continue
			}
			if depth < maxHookTargetFileDepth {
				switch sub.(type) {
				case map[string]any, []any, []string:
					collectTargetFiles(sub, roots, out, seen, depth+1)
				}
			}
		}
	case []any:
		for _, item := range x {
			if len(*out) >= maxHookTargetFiles {
				return
			}
			if depth < maxHookTargetFileDepth {
				collectTargetFiles(item, roots, out, seen, depth+1)
			}
		}
	}
}

func addTargetFileValue(v any, roots []string, out *[]string, seen map[string]bool, depth int) {
	if v == nil || len(*out) >= maxHookTargetFiles {
		return
	}
	addOne := func(raw string) {
		if len(*out) >= maxHookTargetFiles {
			return
		}
		norm, ok := normalizeHookTargetFile(raw, roots)
		if !ok || seen[norm] {
			return
		}
		seen[norm] = true
		*out = append(*out, norm)
	}
	switch x := v.(type) {
	case string:
		addOne(x)
	case []string:
		for _, item := range x {
			addOne(item)
		}
	case []any:
		for _, item := range x {
			if len(*out) >= maxHookTargetFiles {
				return
			}
			switch elem := item.(type) {
			case string:
				addOne(elem)
			case map[string]any:
				if depth < maxHookTargetFileDepth {
					collectTargetFiles(elem, roots, out, seen, depth+1)
				}
			}
		}
	case map[string]any:
		if depth < maxHookTargetFileDepth {
			collectTargetFiles(x, roots, out, seen, depth+1)
		}
	}
}

func containsHookSecret(s string) bool {
	for _, re := range failureSecretRes {
		if re.MatchString(s) {
			return true
		}
	}
	if failureURLUserinfoRe.MatchString(s) ||
		failureBearerRe.MatchString(s) ||
		failureStandaloneAuthRe.MatchString(s) ||
		failureKVSecretRe.MatchString(s) {
		return true
	}
	return false
}

func normalizeHookTargetFile(raw string, roots []string) (string, bool) {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') ||
			(s[0] == '\'' && s[len(s)-1] == '\'') ||
			(s[0] == '`' && s[len(s)-1] == '`') {
			s = strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	if s == "" || len(s) > maxHookTargetFileLength {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return "", false
		}
	}
	if hookURLRe.MatchString(s) || containsHookSecret(s) {
		return "", false
	}

	slashed := strings.ReplaceAll(s, "\\", "/")
	isAbs := strings.HasPrefix(slashed, "/") || hookWinDriveRe.MatchString(slashed)

	rel := slashed
	if isAbs {
		if hookWinDriveRe.MatchString(slashed) {
			slashed = slashed[:2] + path.Clean(slashed[2:])
		} else {
			slashed = path.Clean(slashed)
		}
		rel = slashed
		matchedRoot := false
		for _, root := range roots {
			caseFold := runtime.GOOS == "windows" || hookWinDriveRe.MatchString(slashed)
			if caseFold {
				ls := strings.ToLower(slashed)
				lr := strings.ToLower(root)
				if ls == lr {
					return "", false
				}
				if strings.HasPrefix(ls, lr+"/") {
					rel = slashed[len(root)+1:]
					matchedRoot = true
					break
				}
			} else {
				if slashed == root {
					return "", false
				}
				if strings.HasPrefix(slashed, root+"/") {
					rel = slashed[len(root)+1:]
					matchedRoot = true
					break
				}
			}
		}
		if !matchedRoot {
			if hookWinDriveRe.MatchString(rel) {
				rel = rel[2:]
			}
			rel = strings.TrimLeft(rel, "/")
		}
	}

	cleaned := path.Clean(rel)
	cleaned = strings.TrimPrefix(cleaned, "./")
	cleaned = strings.TrimLeft(cleaned, "/")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") || strings.HasSuffix(cleaned, "/..") {
		return "", false
	}
	return cleaned, true
}

func writeHookOutput(out io.Writer, ide, event string, lessons []exp.CompactSearchResult, hint string, budget int) {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	if ide == "claude-code" {
		ctxText := hint
		if len(lessons) > 0 {
			ctxText = formatHookContext(lessons, budget)
		}
		_ = enc.Encode(map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":     event,
				"additionalContext": ctxText,
			},
		})
		return
	}
	if len(lessons) == 0 {
		_ = enc.Encode(map[string]any{
			"event": event,
			"hint":  hint,
		})
		return
	}
	_ = enc.Encode(map[string]any{
		"event":           event,
		"matched_lessons": lessons,
		"hint":            hint,
	})
}

func formatHookContext(lessons []exp.CompactSearchResult, budget int) string {
	var b strings.Builder
	b.WriteString("Harness2 recalled verified lessons:")
	for _, l := range lessons {
		line := "\n- [" + l.Domain + "/" + l.ID
		if l.Confidence != "" {
			line += " | " + l.Confidence
		}
		line += "] " + collapseSingleLine(l.Cue) + " -> " + collapseSingleLine(l.Lesson)
		if b.Len()+len(line) > budget {
			remaining := budget - b.Len()
			if remaining > 40 {
				cut, _ := truncateUTF8Bytes(line, remaining-3)
				b.WriteString(cut + "...")
			}
			break
		}
		b.WriteString(line)
	}
	return b.String()
}

func extractToolFailure(payload map[string]any) (failed bool, cmdText, errText string) {
	var cmdParts []string
	var errParts []string
	var outParts []string

	if toolName := firstStringField(payload, "tool_name", "toolName"); toolName != "" {
		cmdParts = append(cmdParts, toolName)
	}
	if rawInput, ok := payload["tool_input"]; ok {
		collectContextStrings(rawInput, &cmdParts, 0)
	} else if rawInput, ok := payload["toolInput"]; ok {
		collectContextStrings(rawInput, &cmdParts, 0)
	}
	for _, k := range []string{"command", "cmd", "file_path", "filePath", "path"} {
		if s := stringValue(payload[k]); s != "" {
			cmdParts = append(cmdParts, s)
		}
	}

	checkContainer := func(m map[string]any) {
		for _, k := range []string{"exit_code", "exitCode", "return_code", "returnCode", "exitStatus", "exit_status"} {
			if code, ok := parseNonZeroExitCode(m[k]); ok && code {
				failed = true
			}
		}
		for _, k := range []string{"is_error", "isError"} {
			if b, ok := m[k].(bool); ok && b {
				failed = true
			}
		}
		if st := strings.ToLower(strings.TrimSpace(stringValue(m["status"]))); st == "error" || st == "failed" || st == "failure" {
			failed = true
		}
		if e := m["error"]; e != nil {
			var es []string
			collectAllStrings(e, &es, 0)
			joined := strings.TrimSpace(strings.Join(es, " "))
			if joined != "" && !isBenignErrorString(joined) {
				failed = true
				errParts = append(errParts, joined)
			}
		}
		for _, k := range []string{"stderr", "err", "traceback"} {
			if v, ok := m[k]; ok && v != nil {
				collectAllStrings(v, &errParts, 0)
			}
		}
		for _, k := range []string{"stdout", "output", "message", "content", "result"} {
			if v, ok := m[k]; ok && v != nil {
				collectAllStrings(v, &outParts, 0)
			}
		}
	}

	checkContainer(payload)
	for _, respKey := range []string{"tool_response", "toolResponse"} {
		rawResp, ok := payload[respKey]
		if !ok || rawResp == nil {
			continue
		}
		switch v := rawResp.(type) {
		case map[string]any:
			checkContainer(v)
		case string:
			if strings.TrimSpace(v) != "" {
				outParts = append(outParts, v)
			}
		default:
			collectAllStrings(v, &outParts, 0)
		}
	}

	combinedSignal := strings.Join(append(append([]string{}, errParts...), outParts...), "\n")
	if !failed && hasFailureSignalText(combinedSignal) {
		failed = true
	}
	if !failed {
		return false, "", ""
	}
	cmdText = strings.Join(cmdParts, " ")
	if len(errParts) > 0 {
		errText = strings.Join(append(errParts, outParts...), "\n")
	} else {
		errText = strings.Join(outParts, "\n")
	}
	return true, cmdText, errText
}

func hasFailureSignalText(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	return hooksFailLineRe.MatchString(s) || hooksFailTextRe.MatchString(s)
}

func isBenignErrorString(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "null", "none", "false", "ok", "nil", "no error", "no errors":
		return true
	default:
		return false
	}
}

func parseNonZeroExitCode(v any) (nonZero, ok bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i != 0, true
		}
		if f, err := x.Float64(); err == nil {
			return f != 0, true
		}
	case float64:
		return x != 0, true
	case int:
		return x != 0, true
	case int64:
		return x != 0, true
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return i != 0, true
		}
	}
	return false, false
}

func extractHookContextText(payload map[string]any) string {
	var parts []string
	for _, k := range []string{"prompt", "user_prompt", "userPrompt", "query", "message", "command", "cmd", "file_path", "filePath", "path"} {
		if s := stringValue(payload[k]); s != "" {
			parts = append(parts, s)
		}
	}
	if toolName := firstStringField(payload, "tool_name", "toolName"); toolName != "" {
		parts = append(parts, toolName)
	}
	for _, k := range []string{"tool_input", "toolInput"} {
		if v, ok := payload[k]; ok && v != nil {
			collectContextStrings(v, &parts, 0)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func firstStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := stringValue(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func stringValue(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func collectContextStrings(v any, out *[]string, depth int) {
	if depth > 4 || v == nil {
		return
	}
	switch x := v.(type) {
	case string:
		if s := strings.TrimSpace(x); s != "" {
			*out = append(*out, s)
		}
	case map[string]any:
		for _, k := range []string{"command", "cmd", "query", "prompt", "file_path", "filePath", "path", "pattern", "url", "args"} {
			if sub, ok := x[k]; ok && sub != nil {
				collectContextStrings(sub, out, depth+1)
			}
		}
	case []any:
		for _, item := range x {
			collectContextStrings(item, out, depth+1)
		}
	}
}

func collectAllStrings(v any, out *[]string, depth int) {
	if depth > 4 || v == nil {
		return
	}
	switch x := v.(type) {
	case string:
		if s := strings.TrimSpace(x); s != "" {
			*out = append(*out, s)
		}
	case map[string]any:
		for _, k := range []string{"error", "stderr", "stdout", "output", "message", "text", "content", "detail", "reason"} {
			if sub, ok := x[k]; ok && sub != nil {
				collectAllStrings(sub, out, depth+1)
			}
		}
	case []any:
		for _, item := range x {
			collectAllStrings(item, out, depth+1)
		}
	}
}
