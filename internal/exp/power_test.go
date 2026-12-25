package exp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildGraphAndFormatters(t *testing.T) {
	store := NewStore(t.TempDir())

	a, err := store.Add(ExperienceRecord{
		Domain:     "auth",
		Project:    "app1",
		Cue:        "Fix \"quoted\" [bracket]\n<script>alert(1)</script> header",
		Lesson:     "Sanitize headers before rendering",
		Evidence:   "repro in auth test",
		Confidence: "high",
		Tags:       []string{"security", "headers"},
	})
	if err != nil {
		t.Fatalf("add a: %v", err)
	}
	b, err := store.Add(ExperienceRecord{
		Domain:     "net",
		Project:    "app1",
		Cue:        "Handle retry timeout cleanly",
		Lesson:     "Use bounded exponential backoff",
		Evidence:   "timeout test",
		Confidence: "medium",
		Links:      []string{"auth/" + a.ID, a.ID, "missing/deadbeef"},
	})
	if err != nil {
		t.Fatalf("add b: %v", err)
	}
	c, err := store.AddWithOptions(ExperienceRecord{
		Domain:     "net",
		Project:    "app2",
		Cue:        "Replace old retry strategy with jittered backoff",
		Lesson:     "Add jitter to avoid thundering herd",
		Evidence:   "load test",
		Confidence: "high",
		Links:      []string{"net/" + b.ID},
	}, AddRecordOptions{Supersedes: []string{b.ID}})
	if err != nil {
		t.Fatalf("add c: %v", err)
	}
	// Add self-loop link directly via a record update check: add self ID on d.
	d, err := store.Add(ExperienceRecord{
		Domain:     "ops",
		Project:    "app1",
		Cue:        "Self-loop check record",
		Lesson:     "Ignore self-edges",
		Evidence:   "unit test",
		Confidence: "low",
	})
	if err != nil {
		t.Fatalf("add d: %v", err)
	}
	if _, err := store.Add(ExperienceRecord{
		ID:         d.ID,
		Domain:     "ops",
		Project:    "app1",
		Cue:        d.Cue,
		Lesson:     d.Lesson,
		Evidence:   d.Evidence,
		Confidence: "low",
		Links:      []string{d.ID, "ops/" + d.ID, "auth/" + a.ID},
	}); err != nil {
		t.Fatalf("update d: %v", err)
	}

	// Without IncludeSuperseded: b is excluded.
	gActive, err := store.BuildGraph(GraphOptions{})
	if err != nil {
		t.Fatalf("BuildGraph active: %v", err)
	}
	if gActive.TotalRecords != 3 || len(gActive.Nodes) != 3 {
		t.Fatalf("expected 3 active nodes, got total=%d nodes=%d", gActive.TotalRecords, len(gActive.Nodes))
	}
	for _, e := range gActive.Edges {
		if e.From == e.To {
			t.Fatalf("unexpected self-loop edge: %+v", e)
		}
	}
	// Only ops/d -> auth/a should remain (c -> b is filtered out because b is superseded).
	if len(gActive.Edges) != 1 || gActive.Edges[0].Kind != "link" {
		t.Fatalf("expected 1 active link edge, got %+v", gActive.Edges)
	}

	// With IncludeSuperseded: all 4 records, link + supersedes edges, deduped.
	gAll, err := store.BuildGraph(GraphOptions{IncludeSuperseded: true})
	if err != nil {
		t.Fatalf("BuildGraph all: %v", err)
	}
	if gAll.TotalRecords != 4 || len(gAll.Nodes) != 4 {
		t.Fatalf("expected 4 nodes, got total=%d nodes=%d", gAll.TotalRecords, len(gAll.Nodes))
	}
	hasSupersedes := false
	hasLinkBA := false
	seenEdge := make(map[string]int)
	for _, e := range gAll.Edges {
		key := e.From + "|" + e.To + "|" + e.Kind
		seenEdge[key]++
		if seenEdge[key] > 1 {
			t.Fatalf("duplicate edge: %s", key)
		}
		if e.From == e.To {
			t.Fatalf("self-loop edge found: %+v", e)
		}
		if e.Kind == "supersedes" && e.From == "net/"+c.Record.ID && e.To == "net/"+b.ID {
			hasSupersedes = true
		}
		if e.Kind == "link" && e.From == "net/"+b.ID && e.To == "auth/"+a.ID {
			hasLinkBA = true
		}
	}
	if !hasSupersedes {
		t.Fatalf("expected supersedes edge from c to b in %+v", gAll.Edges)
	}
	if !hasLinkBA {
		t.Fatalf("expected link edge from b to a in %+v", gAll.Edges)
	}

	// Project & Domain filters.
	gProj, err := store.BuildGraph(GraphOptions{Project: "app2", IncludeSuperseded: true})
	if err != nil {
		t.Fatalf("BuildGraph project: %v", err)
	}
	if len(gProj.Nodes) != 1 || gProj.Nodes[0].ID != c.Record.ID {
		t.Fatalf("unexpected project filter nodes: %+v", gProj.Nodes)
	}
	gDom, err := store.BuildGraph(GraphOptions{Domain: "auth"})
	if err != nil {
		t.Fatalf("BuildGraph domain: %v", err)
	}
	if len(gDom.Nodes) != 1 || gDom.Nodes[0].Domain != "auth" {
		t.Fatalf("unexpected domain filter nodes: %+v", gDom.Nodes)
	}

	// MaxNodes cap.
	gCap, err := store.BuildGraph(GraphOptions{IncludeSuperseded: true, MaxNodes: 2})
	if err != nil {
		t.Fatalf("BuildGraph capped: %v", err)
	}
	if gCap.TotalRecords != 4 || len(gCap.Nodes) != 2 {
		t.Fatalf("expected total=4 capped nodes=2, got total=%d nodes=%d", gCap.TotalRecords, len(gCap.Nodes))
	}

	// Mermaid formatting safety.
	mm := FormatGraphMermaid(gAll)
	if !strings.HasPrefix(mm, "flowchart LR\n") {
		t.Fatalf("mermaid missing flowchart header: %q", mm)
	}
	for _, want := range []string{"subgraph d0", "end", "-->", "-.->|supersedes|", "&quot;", "&#91;", "&#93;"} {
		if !strings.Contains(mm, want) {
			t.Fatalf("mermaid missing %q in:\n%s", want, mm)
		}
	}
	if strings.Contains(mm, "<script>") || strings.Contains(mm, "alert(1)\n") {
		t.Fatalf("mermaid leaked raw HTML/newline:\n%s", mm)
	}

	// DOT formatting safety.
	dot := FormatGraphDOT(gAll)
	if !strings.HasPrefix(dot, "digraph harness2 {\n") || !strings.HasSuffix(dot, "}\n") {
		t.Fatalf("invalid DOT wrapper:\n%s", dot)
	}
	for _, want := range []string{"subgraph cluster_0 {", `\"quoted\"`, `[style=dashed, label="supersedes"]`, " -> "} {
		if !strings.Contains(dot, want) {
			t.Fatalf("DOT missing %q in:\n%s", want, dot)
		}
	}
	for _, line := range strings.Split(dot, "\n") {
		if strings.Contains(line, "[label=") && strings.Contains(line, "quoted") && strings.Contains(line, "header\n") {
			t.Fatalf("DOT label contains unescaped newline: %q", line)
		}
	}

	// Empty graph formatting.
	emptyMM := FormatGraphMermaid(GraphData{})
	emptyDOT := FormatGraphDOT(GraphData{})
	if !strings.HasPrefix(emptyMM, "flowchart LR\n") || !strings.HasPrefix(emptyDOT, "digraph harness2 {\n") {
		t.Fatalf("empty formatters failed: mm=%q dot=%q", emptyMM, emptyDOT)
	}
}

func TestSyncStoresModesIdempotencyAndSecretRejection(t *testing.T) {
	local := NewStore(t.TempDir())
	remote := NewStore(t.TempDir())

	// Same-root rejection.
	if _, err := SyncStores(local, NewStore(local.Root), SyncOptions{}); err == nil {
		t.Fatal("expected error for identical store roots")
	}
	if _, err := SyncStores(local, remote, SyncOptions{Direction: "sideways"}); err == nil {
		t.Fatal("expected error for invalid direction")
	}

	// Seed shared + local-only + remote-only records.
	sharedLocal, err := local.Add(ExperienceRecord{
		ID:         "shared001",
		Domain:     "go",
		Cue:        "Always check context cancellation",
		Lesson:     "Old local lesson",
		Evidence:   "local v1",
		Confidence: "medium",
		Tags:       []string{"go", "ctx"},
		Links:      []string{"go/localonly1"},
		Hits:       5,
		HelpfulCount: 3,
		StaleCount: 0,
	})
	if err != nil {
		t.Fatalf("seed sharedLocal: %v", err)
	}
	if _, err := local.Add(ExperienceRecord{
		ID:         "localonly1",
		Domain:     "go",
		Cue:        "Use t.TempDir in Go tests",
		Lesson:     "Avoid polluting repo workspace",
		Evidence:   "test hygiene",
		Confidence: "high",
		Tags:       []string{"testing"},
	}); err != nil {
		t.Fatalf("seed localonly: %v", err)
	}

	if _, err := remote.Add(ExperienceRecord{
		ID:         "shared001",
		Domain:     "go",
		Cue:        "Always check context cancellation",
		Lesson:     "Newer remote lesson",
		Evidence:   "remote v2",
		Confidence: "high",
		Tags:       []string{"context", "go"},
		Links:      []string{"go/remoteonly1"},
		Hits:       2,
		HelpfulCount: 4,
		StaleCount: 1,
	}); err != nil {
		t.Fatalf("seed sharedRemote: %v", err)
	}
	if _, err := remote.Add(ExperienceRecord{
		ID:         "remoteonly1",
		Domain:     "sql",
		Cue:        "Always parameterize SQL queries",
		Lesson:     "Prevent SQL injection",
		Evidence:   "security review",
		Confidence: "high",
		Tags:       []string{"security"},
	}); err != nil {
		t.Fatalf("seed remoteonly: %v", err)
	}

	// Make remote shared001 strictly newer than local shared001.
	setRecordTimestamps(t, filepath.Join(local.Root, "go", recordsFileName), map[string]string{
		sharedLocal.ID: "2026-01-01T00:00:00Z",
	})
	setRecordTimestamps(t, filepath.Join(remote.Root, "go", recordsFileName), map[string]string{
		"shared001": "2026-06-01T00:00:00Z",
	})

	// Inject a secret-tainted record directly into remote JSON so Store.Add won't block it.
	fakeKey := "sk_live_" + "1234567890" + "abcdefghijklmno"
	taintedPath := filepath.Join(remote.Root, "leak", recordsFileName)
	if err := os.MkdirAll(filepath.Dir(taintedPath), 0o755); err != nil {
		t.Fatalf("mkdir leak: %v", err)
	}
	taintedJSON := `[{"id":"bad001","domain":"leak","cue":"leaked key","lesson":"token ` + fakeKey + `","evidence":"raw","confidence":"low","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`
	if err := os.WriteFile(taintedPath, []byte(taintedJSON), 0o644); err != nil {
		t.Fatalf("write tainted: %v", err)
	}

	// DryRun must not mutate either store.
	dry, err := SyncStores(local, remote, SyncOptions{DryRun: true, Direction: "both"})
	if err != nil {
		t.Fatalf("SyncStores dry-run: %v", err)
	}
	if !dry.DryRun || dry.Direction != "both" {
		t.Fatalf("unexpected dry-run metadata: %+v", dry)
	}
	if dry.PulledAdded != 1 || dry.PulledUpdated != 1 || dry.PushedAdded != 1 || dry.PushedUpdated != 1 || dry.Rejected != 1 {
		t.Fatalf("unexpected dry-run report: %+v", dry)
	}
	if len(dry.Errors) != 1 || strings.Contains(dry.Errors[0], fakeKey) {
		t.Fatalf("secret error missing or echoed secret: %+v", dry.Errors)
	}
	if _, found, _ := local.Get("sql", "remoteonly1"); found {
		t.Fatal("dry-run mutated local store")
	}
	if _, found, _ := remote.Get("go", "localonly1"); found {
		t.Fatal("dry-run mutated remote store")
	}

	// Real sync: direction=pull first on fresh pair to verify pull-only leaves remote untouched.
	pullLocal := NewStore(t.TempDir())
	pullRep, err := SyncStores(pullLocal, remote, SyncOptions{Direction: "pull"})
	if err != nil {
		t.Fatalf("SyncStores pull: %v", err)
	}
	if pullRep.PulledAdded != 2 || pullRep.PushedAdded != 0 || pullRep.Rejected != 1 {
		t.Fatalf("unexpected pull report: %+v", pullRep)
	}
	if _, found, _ := pullLocal.Get("leak", "bad001"); found {
		t.Fatal("pull accepted tainted secret record")
	}

	// Push-only into a fresh remote.
	pushRemote := NewStore(t.TempDir())
	pushRep, err := SyncStores(local, pushRemote, SyncOptions{Direction: "push"})
	if err != nil {
		t.Fatalf("SyncStores push: %v", err)
	}
	if pushRep.PushedAdded != 2 || pushRep.PulledAdded != 0 {
		t.Fatalf("unexpected push report: %+v", pushRep)
	}
	if _, found, _ := pushRemote.Get("go", "localonly1"); !found {
		t.Fatal("push did not copy localonly1")
	}

	// Full bidirectional sync.
	rep1, err := SyncStores(local, remote, SyncOptions{Direction: "both"})
	if err != nil {
		t.Fatalf("SyncStores both #1: %v", err)
	}
	if rep1.PulledAdded != 1 || rep1.PulledUpdated != 1 || rep1.PushedAdded != 1 || rep1.PushedUpdated != 1 || rep1.Rejected != 1 {
		t.Fatalf("unexpected both report #1: %+v", rep1)
	}

	// Verify newest-wins + union tags/links + max counters (never double-counted).
	gotLocal, ok, err := local.Get("go", "shared001")
	if err != nil || !ok {
		t.Fatalf("get merged local shared001: ok=%v err=%v", ok, err)
	}
	if gotLocal.Lesson != "Newer remote lesson" || gotLocal.Confidence != "high" {
		t.Fatalf("expected newer remote fields to win, got %+v", gotLocal)
	}
	if gotLocal.Hits != 5 || gotLocal.HelpfulCount != 4 || gotLocal.StaleCount != 1 {
		t.Fatalf("expected max counters (5,4,1), got (%d,%d,%d)", gotLocal.Hits, gotLocal.HelpfulCount, gotLocal.StaleCount)
	}
	if len(gotLocal.Tags) != 3 || len(gotLocal.Links) != 2 {
		t.Fatalf("expected unioned tags(3)/links(2), got tags=%v links=%v", gotLocal.Tags, gotLocal.Links)
	}
	if _, found, _ := local.Get("leak", "bad001"); found {
		t.Fatal("bidirectional sync accepted secret record")
	}

	// Second sync must be strictly idempotent.
	rep2, err := SyncStores(local, remote, SyncOptions{Direction: "both"})
	if err != nil {
		t.Fatalf("SyncStores both #2: %v", err)
	}
	if rep2.PulledAdded != 0 || rep2.PulledUpdated != 0 || rep2.PushedAdded != 0 || rep2.PushedUpdated != 0 {
		t.Fatalf("second sync was not idempotent: %+v", rep2)
	}
	gotLocal2, _, _ := local.Get("go", "shared001")
	if gotLocal2.Hits != 5 || gotLocal2.HelpfulCount != 4 || gotLocal2.StaleCount != 1 {
		t.Fatalf("second sync mutated counters: %+v", gotLocal2)
	}
}

func TestDistillGitCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}

	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")

	srcPath := filepath.Join(repo, "internal", "auth", "handler.go")
	if err := os.MkdirAll(filepath.Dir(srcPath), 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := os.WriteFile(srcPath, []byte("package auth\n\nfunc Handle() {}\n"), 0o644); err != nil {
		t.Fatalf("write initial file: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "feat: initial auth handler")

	// Commit with a fix + fake secrets in both message and diff (split literals!).
	fakeStripe := "sk_live_" + "0123456789" + "abcdefghijklmno"
	fakeBearer := "Bear" + "er " + "supersecret" + "token98765"
	fakeURL := "https://ad" + "min:s3cr" + "etpass@api.example.com/v1"
	fakeKV := "api_" + "key=" + "mysecretvalue1234"
	updated := "package auth\n\n// endpoint " + fakeURL + "\nconst header = \"" + fakeBearer + "\"\nconst cfg = \"" + fakeKV + "\"\nfunc Handle() error { return nil }\n"
	if err := os.WriteFile(srcPath, []byte(updated), 0o644); err != nil {
		t.Fatalf("write updated file: %v", err)
	}
	runGit("add", ".")
	msg := "fix(auth): validate timeout token\n\nPrevent race using key " + fakeStripe
	runGit("commit", "-m", msg)

	// Flag injection rejected.
	if _, err := DistillGitCommit(GitDistillOptions{RepoDir: repo, Rev: "--exec=id"}); err == nil {
		t.Fatal("expected flag injection rev to be rejected")
	}
	if _, err := DistillGitCommit(GitDistillOptions{RepoDir: repo, Rev: "HEAD;whoami"}); err == nil {
		t.Fatal("expected shell metachar rev to be rejected")
	}
	if _, err := DistillGitCommit(GitDistillOptions{RepoDir: repo, Rev: "doesnotexist999"}); err == nil {
		t.Fatal("expected error for nonexistent rev")
	}

	draft, err := DistillGitCommit(GitDistillOptions{RepoDir: repo, Rev: "HEAD"})
	if err != nil {
		t.Fatalf("DistillGitCommit: %v", err)
	}
	if draft.ShortRev == "" || len(draft.ShortRev) > 12 {
		t.Fatalf("unexpected short rev: %q", draft.ShortRev)
	}
	if draft.SuggestedDomain != "auth" {
		t.Fatalf("expected inferred domain 'auth', got %q", draft.SuggestedDomain)
	}
	if draft.SecretsScrubbed < 4 {
		t.Fatalf("expected >=4 scrubbed secrets, got %d", draft.SecretsScrubbed)
	}
	combined := draft.Subject + "\n" + draft.SuggestedCue + "\n" + draft.SuggestedLesson + "\n" + draft.SuggestedEvidence
	for _, secret := range []string{fakeStripe, "supersecret" + "token98765", "s3cr" + "etpass", "mysecretvalue1234"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("secret leaked in distilled draft: %s", combined)
		}
	}
	if len(draft.FilesChanged) != 1 || draft.FilesChanged[0] != "internal/auth/handler.go" {
		t.Fatalf("unexpected files changed: %+v", draft.FilesChanged)
	}

	// Draft.Record must be directly accepted by Store.Add!
	store := NewStore(t.TempDir())
	saved, err := store.Add(draft.Record)
	if err != nil {
		t.Fatalf("store.Add(draft.Record) failed: %v", err)
	}
	if saved.Domain != "auth" || saved.ID == "" {
		t.Fatalf("unexpected saved record: %+v", saved)
	}
}
