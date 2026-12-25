package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"harness2/internal/exp"
)

const (
	hooksRunMaxStdinBytes = 256 * 1024
	hooksRunDefaultBudget = 2000
	hooksRunMinBudget     = 256
	hooksRunMaxBudget     = 16000
	hooksRunStopReminder  = "If you verified a non-obvious fix this session, distill one atomic lesson via harness2_exp_add or harness2 exp distill-git."
)

var (
	hooksFailLineRe = regexp.MustCompile(`(?m)(?:^|\s)(?:--- FAIL:|FAIL\t|FAIL\s+\S+)`)
	hooksFailTextRe = regexp.MustCompile(`(?i)(?:\berror:\s|\bfatal:\s|\bpanic:|\bexception\b|\btraceback\b|\bsyntaxerror\b|\btypeerror\b|\breferenceerror\b|\bassertionerror\b|\bsegmentation fault\b|\bcommand not found\b|\bpermission denied\b|\bexit status [1-9]\d*|\bexited with (?:code |status )?[1-9]\d*|\bnon-zero exit\b|\berr!)`)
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
		promptText := extractHookContextText(payload)
		if strings.TrimSpace(promptText) == "" {
			return 0
		}
		promptText, _ = truncateUTF8Bytes(promptText, captureFailureMaxCommandBytes)
		scrubbed := scrubFailureText(promptText)
		tokens, query := extractFailureTokens("", scrubbed)
		if len(tokens) == 0 || strings.TrimSpace(query) == "" {
			return 0
		}
		hits := searchHookLessons(tokens, query, opts.domain, opts.project, opts.budgetChars, 3)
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
