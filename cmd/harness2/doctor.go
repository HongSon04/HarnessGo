package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/HongSon04/HarnessGo/v2/internal/exp"
	"github.com/HongSon04/HarnessGo/v2/internal/plugin"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

const doctorStaleLockAge = 30 * time.Second

type doctorOptions struct {
	fix       bool
	jsonOut   bool
	profile   string
	homeDir   string
	cwd       string
	storeRoot string
}

type doctorCheck struct {
	Name    string         `json:"name"`
	Status  string         `json:"status"` // "ok", "warn", "error"
	Summary string         `json:"summary"`
	Details map[string]any `json:"details,omitempty"`
	Issues  []string       `json:"issues,omitempty"`
	Fixed   []string       `json:"fixed,omitempty"`
}

type doctorReport struct {
	OK       bool          `json:"ok"`
	Checks   []doctorCheck `json:"checks"`
	Errors   int           `json:"errors"`
	Warnings int           `json:"warnings"`
}

type doctorIDEConfigStatus struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Present    bool   `json:"present"`
	ValidJSON  bool   `json:"valid_json,omitempty"`
	HasBOM     bool   `json:"has_bom,omitempty"`
	Configured bool   `json:"configured,omitempty"`
	Mode       string `json:"mode,omitempty"`
	TargetOK   bool   `json:"target_ok,omitempty"`
	Issue      string `json:"issue,omitempty"`
}

func cmdDoctor(args []string) int {
	var opts doctorOptions
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--help" || a == "-h":
			fmt.Fprint(os.Stderr, `usage: harness2 doctor [--fix] [--json] [--profile NAME]

Check binary metadata, experience store health, IDE MCP configs, plugins,
optional embedding endpoint configuration, and anchored code drift.
`)
			return 0
		case a == "--fix":
			opts.fix = true
		case a == "--json":
			opts.jsonOut = true
		default:
			if val, ni, ok, err := nextFlagValue(args, i, "--profile"); ok {
				if err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
					return 1
				}
				opts.profile, i = val, ni
				continue
			}
			fmt.Fprintf(os.Stderr, "error: unknown flag or argument %q\n", a)
			return 1
		}
	}
	report := runDoctor(opts, os.Stdout)
	if !report.OK {
		return 1
	}
	return 0
}

func runDoctor(opts doctorOptions, out io.Writer) doctorReport {
	if opts.homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.homeDir = h
		}
	}
	if opts.cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			opts.cwd = wd
		}
	}
	if opts.storeRoot == "" {
		opts.storeRoot = filepath.Join(plugin.HomeDir(), "experience")
	}

	checks := []doctorCheck{
		checkDoctorBinary(),
		checkDoctorExperienceStore(opts.storeRoot, opts.fix),
		checkDoctorIDEConfigs(opts.homeDir, opts.cwd),
		checkDoctorPlugins(opts.profile),
		checkDoctorEmbeddings(),
		checkDoctorCodeDrift(opts.storeRoot, opts.cwd),
	}

	report := doctorReport{Checks: checks}
	for _, c := range checks {
		switch c.Status {
		case "error":
			report.Errors++
		case "warn":
			report.Warnings++
		}
	}
	report.OK = report.Errors == 0

	if out != nil {
		if opts.jsonOut {
			data, err := json.MarshalIndent(report, "", "  ")
			if err == nil {
				_, _ = fmt.Fprintln(out, string(data))
			}
		} else {
			writeDoctorText(out, report)
		}
	}
	return report
}

func writeDoctorText(out io.Writer, report doctorReport) {
	status := "OK"
	if !report.OK {
		status = "ERROR"
	}
	_, _ = fmt.Fprintf(out, "harness2 doctor: %s (errors=%d warnings=%d)\n", status, report.Errors, report.Warnings)
	for _, c := range report.Checks {
		label := strings.ToUpper(c.Status)
		_, _ = fmt.Fprintf(out, "  [%-5s] %-18s %s\n", label, c.Name, c.Summary)
		for _, f := range c.Fixed {
			_, _ = fmt.Fprintf(out, "          fixed: %s\n", f)
		}
		for _, issue := range c.Issues {
			_, _ = fmt.Fprintf(out, "          issue: %s\n", issue)
		}
	}
}

func checkDoctorBinary() doctorCheck {
	exe, err := os.Executable()
	if err != nil {
		return doctorCheck{
			Name:    "binary",
			Status:  "warn",
			Summary: fmt.Sprintf("harness2 %s (%s/%s)", version, runtime.GOOS, runtime.GOARCH),
			Details: map[string]any{
				"version": version,
				"goos":    runtime.GOOS,
				"goarch":  runtime.GOARCH,
			},
			Issues: []string{fmt.Sprintf("cannot resolve executable path: %v", err)},
		}
	}
	if abs, absErr := filepath.Abs(exe); absErr == nil {
		exe = abs
	}
	return doctorCheck{
		Name:    "binary",
		Status:  "ok",
		Summary: fmt.Sprintf("harness2 %s (%s/%s) %s", version, runtime.GOOS, runtime.GOARCH, exe),
		Details: map[string]any{
			"version":    version,
			"goos":       runtime.GOOS,
			"goarch":     runtime.GOARCH,
			"executable": exe,
		},
	}
}

func checkDoctorExperienceStore(storeRoot string, fix bool) doctorCheck {
	check := doctorCheck{
		Name:   "experience_store",
		Status: "ok",
		Details: map[string]any{
			"root": storeRoot,
		},
	}
	info, err := os.Stat(storeRoot)
	if os.IsNotExist(err) {
		check.Details["exists"] = false
		check.Summary = fmt.Sprintf("not initialized yet at %s", storeRoot)
		return check
	}
	if err != nil {
		check.Status = "error"
		check.Details["exists"] = false
		check.Summary = fmt.Sprintf("cannot access %s", storeRoot)
		check.Issues = append(check.Issues, err.Error())
		return check
	}
	if !info.IsDir() {
		check.Status = "error"
		check.Details["exists"] = true
		check.Summary = fmt.Sprintf("%s is not a directory", storeRoot)
		check.Issues = append(check.Issues, "experience store root must be a directory")
		return check
	}
	check.Details["exists"] = true

	// 1. Stale .store.lock detection and optional reclaim.
	lockPath := filepath.Join(storeRoot, ".store.lock")
	if linfo, lerr := os.Stat(lockPath); lerr == nil && linfo.Mode().IsRegular() {
		age := time.Since(linfo.ModTime())
		check.Details["lock_present"] = true
		check.Details["lock_age_seconds"] = int(age.Seconds())
		if age > doctorStaleLockAge {
			check.Details["stale_lock"] = true
			if fix {
				linfo2, statErr2 := os.Stat(lockPath)
				if statErr2 != nil {
					if !os.IsNotExist(statErr2) {
						check.Status = escalateDoctorStatus(check.Status, "error")
						check.Issues = append(check.Issues, fmt.Sprintf("failed to re-stat stale .store.lock: %v", statErr2))
					}
				} else if os.SameFile(linfo, linfo2) && linfo2.ModTime().Equal(linfo.ModTime()) && time.Since(linfo2.ModTime()) > doctorStaleLockAge {
					if rmErr := os.Remove(lockPath); rmErr != nil {
						check.Status = escalateDoctorStatus(check.Status, "error")
						check.Issues = append(check.Issues, fmt.Sprintf("failed to remove stale .store.lock: %v", rmErr))
					} else {
						check.Details["stale_lock"] = false
						check.Fixed = append(check.Fixed, "reclaimed stale .store.lock")
					}
				}
			} else {
				check.Status = escalateDoctorStatus(check.Status, "warn")
				check.Issues = append(check.Issues, fmt.Sprintf("stale .store.lock detected (age %s); run --fix to reclaim", age.Round(time.Second)))
			}
		}
	}

	// 2. UTF-8 BOM check (read-only unless --fix).
	if fix {
		stripped, stripErr := tree.StripBOMs(storeRoot)
		if stripErr != nil {
			check.Status = escalateDoctorStatus(check.Status, "error")
			check.Issues = append(check.Issues, fmt.Sprintf("stripping UTF-8 BOMs failed: %v", stripErr))
		} else if len(stripped) > 0 {
			check.Details["bom_files"] = []string{}
			for _, rel := range stripped {
				check.Fixed = append(check.Fixed, "stripped UTF-8 BOM: "+rel)
			}
		}
	} else {
		bomFiles, bomErr := findBOMFiles(storeRoot)
		if bomErr != nil {
			check.Status = escalateDoctorStatus(check.Status, "warn")
			check.Issues = append(check.Issues, fmt.Sprintf("BOM scan failed: %v", bomErr))
		} else if len(bomFiles) > 0 {
			check.Details["bom_files"] = bomFiles
			check.Status = escalateDoctorStatus(check.Status, "warn")
			check.Issues = append(check.Issues, fmt.Sprintf("%d file(s) contain UTF-8 BOM; run --fix to strip", len(bomFiles)))
		}
	}

	// 3. Domain/record counts and hygiene via Consolidate(DryRun: true).
	store := exp.NewStore(storeRoot)
	stats, statsErr := store.Stats()
	if statsErr != nil {
		check.Status = escalateDoctorStatus(check.Status, "error")
		check.Issues = append(check.Issues, fmt.Sprintf("reading experience store stats: %v", statsErr))
		check.Summary = fmt.Sprintf("store error at %s", storeRoot)
		return check
	}
	check.Details["domain_count"] = stats.DomainCount
	check.Details["total_records"] = stats.TotalRecords

	cons, consErr := store.Consolidate(exp.ConsolidateOptions{DryRun: true})
	if consErr != nil {
		check.Status = escalateDoctorStatus(check.Status, "warn")
		check.Issues = append(check.Issues, fmt.Sprintf("consolidation dry-run failed: %v", consErr))
	} else {
		dups := len(cons.DuplicateClusters)
		oversized := len(cons.OversizedRecords)
		stale := len(cons.StaleCandidates)
		frag := len(cons.FragmentedProjects)
		check.Details["duplicate_clusters"] = dups
		check.Details["oversized_records"] = oversized
		check.Details["stale_candidates"] = stale
		check.Details["fragmented_projects"] = frag
		if dups > 0 || oversized > 0 || stale > 0 {
			check.Status = escalateDoctorStatus(check.Status, "warn")
			check.Issues = append(check.Issues, fmt.Sprintf("hygiene: duplicates=%d oversized=%d stale=%d", dups, oversized, stale))
		}
	}

	check.Summary = fmt.Sprintf("%d domain(s), %d record(s) at %s", stats.DomainCount, stats.TotalRecords, storeRoot)
	return check
}

func findBOMFiles(dir string) ([]string, error) {
	bom := []byte{0xEF, 0xBB, 0xBF}
	var found []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		lower := strings.ToLower(d.Name())
		if !strings.HasSuffix(lower, ".json") && !strings.HasSuffix(lower, ".md") {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		var hdr [3]byte
		n, _ := io.ReadFull(f, hdr[:])
		_ = f.Close()
		if n == 3 && bytes.Equal(hdr[:], bom) {
			rel, relErr := filepath.Rel(dir, path)
			if relErr != nil {
				rel = path
			}
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(found)
	return found, err
}

func checkDoctorIDEConfigs(home, cwd string) doctorCheck {
	type ideSpec struct {
		name    string
		path    string
		rootKey string
	}
	specs := []ideSpec{
		{name: "antigravity", path: filepath.Join(home, ".gemini", "config", "plugins", "harness2", "mcp_config.json"), rootKey: "mcpServers"},
		{name: "cursor", path: filepath.Join(home, ".cursor", "mcp.json"), rootKey: "mcpServers"},
		{name: "windsurf", path: filepath.Join(home, ".codeium", "windsurf", "mcp_config.json"), rootKey: "mcpServers"},
		{name: "vscode", path: filepath.Join(cwd, ".vscode", "mcp.json"), rootKey: "servers"},
		{name: "perch", path: filepath.Join(cwd, ".perch", "mcp.json"), rootKey: "mcpServers"},
		{name: "cline", path: vscodeGlobalStoragePath(home, "saoudrizwan.claude-dev", "settings", "cline_mcp_settings.json"), rootKey: "mcpServers"},
		{name: "roo-code", path: vscodeGlobalStoragePath(home, "rooveterinaryinc.roo-cline", "settings", "cline_mcp_settings.json"), rootKey: "mcpServers"},
		{name: "claude-desktop", path: claudeDesktopConfigPath(home), rootKey: "mcpServers"},
		{name: "claude-code", path: filepath.Join(home, ".claude.json"), rootKey: "mcpServers"},
	}

	check := doctorCheck{
		Name:   "ide_configs",
		Status: "ok",
	}
	var (
		statuses   []doctorIDEConfigStatus
		present    int
		configured int
	)

	for _, sp := range specs {
		st := inspectIDEConfig(sp.name, sp.path, sp.rootKey)
		if st.Present {
			present++
		}
		if st.Configured {
			configured++
		}
		if st.Issue != "" {
			if st.Present && (!st.ValidJSON || (st.Configured && !st.TargetOK)) {
				check.Status = escalateDoctorStatus(check.Status, "error")
			} else {
				check.Status = escalateDoctorStatus(check.Status, "warn")
			}
			check.Issues = append(check.Issues, fmt.Sprintf("%s: %s", sp.name, st.Issue))
		}
		statuses = append(statuses, st)
	}

	check.Details = map[string]any{
		"checked":    len(specs),
		"present":    present,
		"configured": configured,
		"configs":    statuses,
	}
	check.Summary = fmt.Sprintf("%d/%d config(s) present, %d wired to harness2", present, len(specs), configured)
	return check
}

func inspectIDEConfig(name, path, rootKey string) doctorIDEConfigStatus {
	st := doctorIDEConfigStatus{Name: name, Path: path}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return st
	}
	if err != nil {
		st.Present = true
		st.Issue = fmt.Sprintf("unreadable config %s: %v", path, err)
		return st
	}
	st.Present = true
	bom := []byte{0xEF, 0xBB, 0xBF}
	if bytes.HasPrefix(data, bom) {
		st.HasBOM = true
		data = bytes.TrimPrefix(data, bom)
	}

	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		st.ValidJSON = false
		st.Issue = fmt.Sprintf("invalid JSON: %v", err)
		return st
	}
	st.ValidJSON = true

	var issues []string
	if st.HasBOM {
		issues = append(issues, "contains UTF-8 BOM")
	}

	servers, _ := doc[rootKey].(map[string]any)
	if servers == nil && rootKey == "mcpServers" {
		servers, _ = doc["servers"].(map[string]any)
	}
	entry, ok := servers["harness2"].(map[string]any)
	if !ok || entry == nil {
		st.Configured = false
		st.Issue = strings.Join(issues, "; ")
		return st
	}
	st.Configured = true

	if rawURL := firstNonEmptyString(entry, "url", "serverUrl"); rawURL != "" {
		st.Mode = "http"
		if _, err := validateMCPHTTPURL(rawURL); err != nil {
			st.TargetOK = false
			issues = append(issues, err.Error())
		} else {
			st.TargetOK = true
		}
	} else if cmd, ok := entry["command"].(string); ok && strings.TrimSpace(cmd) != "" {
		st.Mode = "stdio"
		cmd = strings.TrimSpace(cmd)
		if filepath.IsAbs(cmd) || strings.ContainsAny(cmd, `/\`) {
			if fi, statErr := os.Stat(cmd); statErr != nil || fi.IsDir() {
				st.TargetOK = false
				issues = append(issues, fmt.Sprintf("configured executable not found: %s", cmd))
			} else {
				st.TargetOK = true
			}
		} else if _, lookErr := exec.LookPath(cmd); lookErr != nil {
			st.TargetOK = false
			issues = append(issues, fmt.Sprintf("configured executable not on PATH: %s", cmd))
		} else {
			st.TargetOK = true
		}
	} else {
		st.TargetOK = false
		issues = append(issues, "harness2 entry has neither command nor url")
	}

	st.Issue = strings.Join(issues, "; ")
	return st
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func checkDoctorPlugins(profileName string) doctorCheck {
	check := doctorCheck{
		Name:   "plugins",
		Status: "ok",
	}
	prof, err := plugin.LoadProfile(profileName)
	if err != nil {
		check.Status = "error"
		check.Summary = fmt.Sprintf("profile %q could not be loaded", profileName)
		check.Issues = append(check.Issues, err.Error())
		return check
	}
	entries, discoverErr := plugin.DoctorProfile(prof)
	failed := 0
	for _, e := range entries {
		if !e.OK {
			failed++
			check.Issues = append(check.Issues, fmt.Sprintf("%s: %s", e.Name, strings.Join(e.Issues, "; ")))
		}
	}
	if discoverErr != nil {
		check.Status = "error"
		check.Issues = append(check.Issues, discoverErr.Error())
	}
	if failed > 0 {
		check.Status = "error"
	}
	check.Details = map[string]any{
		"profile":      prof.Name,
		"plugin_count": len(entries),
		"failed":       failed,
		"entries":      entries,
	}
	if len(entries) == 0 && discoverErr == nil {
		check.Summary = "no external plugins discovered"
		return check
	}
	check.Summary = fmt.Sprintf("%d/%d external plugin(s) OK (profile=%s)", len(entries)-failed, len(entries), prof.Name)
	return check
}

func checkDoctorEmbeddings() doctorCheck {
	rawURL := strings.TrimSpace(os.Getenv("HARNESS2_EMBED_URL"))
	model := strings.TrimSpace(os.Getenv("HARNESS2_EMBED_MODEL"))
	if model == "" {
		model = "nomic-embed-text"
	}
	apiKeySet := strings.TrimSpace(os.Getenv("HARNESS2_EMBED_API_KEY")) != ""

	check := doctorCheck{
		Name:   "embeddings",
		Status: "ok",
		Details: map[string]any{
			"configured":         rawURL != "",
			"api_key_configured": apiKeySet,
		},
	}
	if rawURL == "" {
		check.Summary = "disabled (HARNESS2_EMBED_URL not set)"
		return check
	}
	check.Details["model"] = model

	u, err := url.Parse(rawURL)
	if err != nil {
		check.Status = "error"
		check.Summary = "invalid HARNESS2_EMBED_URL"
		check.Issues = append(check.Issues, fmt.Sprintf("invalid URL: %v", err))
		return check
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.Hostname() == "" || u.User != nil {
		check.Status = "error"
		check.Summary = "invalid HARNESS2_EMBED_URL"
		check.Issues = append(check.Issues, "HARNESS2_EMBED_URL must be an http:// or https:// URL with host and no embedded credentials")
		return check
	}
	safeURL := scheme + "://" + u.Host + u.Path
	check.Details["url"] = safeURL
	if scheme == "http" && !isLoopbackHost(u.Hostname()) {
		check.Status = "warn"
		check.Issues = append(check.Issues, "HARNESS2_EMBED_URL uses non-loopback plaintext http:// (prefer https://)")
	}
	check.Summary = fmt.Sprintf("configured (%s, model=%s)", safeURL, model)
	return check
}

func hasGitMarker(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func resolveDoctorDriftRepo(cwd string) string {
	if hasGitMarker(cwd) {
		if abs, err := filepath.Abs(cwd); err == nil {
			return abs
		}
	}
	if auditRoot, err := defaultAuditPath(); err == nil && hasGitMarker(auditRoot) {
		return auditRoot
	}
	return ""
}

func doctorExpStore(storeRoot string) *exp.Store {
	if absRoot, err := filepath.Abs(storeRoot); err == nil {
		cleaned := filepath.Clean(absRoot)
		def := expStore()
		defClean := filepath.Clean(def.Root)
		if (runtime.GOOS == "windows" && strings.EqualFold(cleaned, defClean)) || cleaned == defClean {
			return def
		}
	}
	return exp.NewStore(storeRoot)
}

func checkDoctorCodeDrift(storeRoot, cwd string) doctorCheck {
	check := doctorCheck{
		Name:   "code_drift",
		Status: "ok",
		Details: map[string]any{
			"anchored_records": 0,
			"drifted_count":    0,
		},
	}
	absRoot := resolveDoctorDriftRepo(cwd)
	if absRoot == "" {
		check.Details["skipped"] = true
		check.Summary = "skipped (no git repository detected)"
		return check
	}
	check.Details["repo_root"] = absRoot

	rep, err := doctorExpStore(storeRoot).DetectDrift(absRoot, exp.DriftOptions{})
	if err != nil {
		check.Status = "warn"
		check.Summary = fmt.Sprintf("code drift check failed for %s", absRoot)
		check.Issues = append(check.Issues, err.Error())
		return check
	}
	check.Details["repo_root"] = rep.RepoRoot
	check.Details["scanned_records"] = rep.ScannedRecords
	check.Details["anchored_records"] = rep.AnchoredRecords
	check.Details["drifted_count"] = rep.DriftedCount

	if rep.DriftedCount > 0 {
		check.Status = "warn"
		check.Summary = fmt.Sprintf("%d drifted anchor(s) across %d anchored record(s) in %s", rep.DriftedCount, rep.AnchoredRecords, rep.RepoRoot)
		const maxListed = 10
		for i, item := range rep.Items {
			if i >= maxListed {
				check.Issues = append(check.Issues, fmt.Sprintf("... and %d more drifted anchor(s); run `harness2 exp drift`", len(rep.Items)-maxListed))
				break
			}
			check.Issues = append(check.Issues, fmt.Sprintf("%s (%s): %s", item.Ref, item.Kind, item.Target))
		}
		return check
	}
	check.Summary = fmt.Sprintf("%d anchored record(s), 0 drifted in %s", rep.AnchoredRecords, rep.RepoRoot)
	return check
}

func escalateDoctorStatus(cur, next string) string {
	rank := func(s string) int {
		switch s {
		case "error":
			return 2
		case "warn":
			return 1
		default:
			return 0
		}
	}
	if rank(next) > rank(cur) {
		return next
	}
	return cur
}
