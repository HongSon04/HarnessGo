// Package demo ports harness2/demo.py: a deterministic local adapter for
// exercising the real adaptation workflow.
package demo

import (
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
	"github.com/HongSon04/HarnessGo/v2/internal/model"
	"github.com/HongSon04/HarnessGo/v2/internal/proposer"
	"github.com/HongSon04/HarnessGo/v2/internal/substrate/opencode"
	"github.com/HongSon04/HarnessGo/v2/internal/tree"
)

// BaseScript is the harness script the demo starts from.
const BaseScript = `import csv
import sys
from decimal import Decimal

with open(sys.argv[1]) as source:
    amounts = [Decimal(row['amount']) for row in csv.DictReader(source)]
total = sum((amount for amount in amounts if amount > 0), Decimal(0))
print(f'Total: {total:.2f}')
`

// Adapter is the deterministic local benchmark adapter.
type Adapter struct {
	Root           string
	Sub            *opencode.Substrate
	SpecVal        *model.BenchSpec
	mu             sync.Mutex
	ExecutionCount int
}

// New builds the demo adapter and lays down its base harness and task sources.
func New(root string) (*Adapter, error) {
	a := &Adapter{Root: root, Sub: &opencode.Substrate{}}
	channel := model.ChannelSpec{Kind: "opencode", Model: "local/deterministic", Effort: "high", Steps: 120, Timeout: 3600}
	a.SpecVal = &model.BenchSpec{
		Name:                 "demo",
		RunsRoot:             filepath.Join(root, "runs"),
		InstallMode:          "workspace_config",
		Prompts:              model.BenchPrompts{Work: "reconcile signed amounts in a transaction ledger", DomainWord: "domain", DeliverableWord: "deliverable", PromptPack: "adapt", SelectionConformance: "full"},
		Channels:             map[string]model.ChannelSpec{"proposer": channel, "selector": channel},
		LeakGlobs:            []string{"reference_answer.txt"},
		ObsTrunc:             model.ObsTruncDef,
		ProposerDeliverables: "contents",
	}
	base := map[string]string{}
	for _, name := range a.Sub.Surface().AlwaysOn {
		base[name] = ""
	}
	base["systemprompt.md"] = "Reconcile the ledger using python scripts/summarize.py.\n"
	base["scripts/summarize.py"] = BaseScript
	if _, err := tree.WriteTree(a.Sub.Surface(), base, a.BaseHarness(), false); err != nil {
		return nil, err
	}
	for _, t := range []struct{ id, amounts string }{
		{"ledger-1", "100.25\n-20.10\n5.00\n"},
		{"ledger-2", "35.50\n-10.25\n-5.00\n"},
	} {
		src := a.TaskFiles2(t.id)
		if err := os.MkdirAll(src, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(src, "ledger.csv"), []byte("amount\n"+t.amounts), 0o644); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// Spec returns the benchmark spec.
func (a *Adapter) Spec() *model.BenchSpec { return a.SpecVal }

// Substrate returns the substrate.
func (a *Adapter) Substrate() model.Substrate { return a.Sub }

// Tasks lists the demo task ids.
func (a *Adapter) Tasks(split string) []string { return []string{"ledger-1", "ledger-2"} }

// DomainOf is the single demo domain.
func (a *Adapter) DomainOf(taskID string) string { return "accounting" }

// TaskPrompt is the task as the agent received it.
func (a *Adapter) TaskPrompt(taskID string) string {
	return "Sum every signed amount in ledger.csv. Return Total: with two decimal places."
}

// TaskFiles is the source material directory for one task.
func (a *Adapter) TaskFiles(taskID string) (string, bool) {
	return filepath.Join(a.Root, "sources", taskID), true
}

// BaseHarness is the unmodified starting harness directory.
func (a *Adapter) BaseHarness() string { return filepath.Join(a.Root, "base") }

// ValidateTree enforces the demo's one tree invariant.
func (a *Adapter) ValidateTree(t model.Tree) error {
	if _, ok := t["scripts/summarize.py"]; !ok {
		return fmt.Errorf("The local executor requires scripts/summarize.py")
	}
	return nil
}

// Execute runs the harness script against the task's ledger.
func (a *Adapter) Execute(taskID string, harnessDir *string, runID string, timeout int) (string, error) {
	a.mu.Lock()
	a.ExecutionCount++
	a.mu.Unlock()
	runDir := filepath.Join(a.Root, "executions", runID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", err
	}
	base := a.BaseHarness()
	if harnessDir != nil && *harnessDir != "" {
		base = *harnessDir
	}
	script := filepath.Join(base, "scripts", "summarize.py")
	csvPath := filepath.Join(a.TaskFiles2(taskID), "ledger.csv")
	py := pythonExe()
	cmd := exec.Command(py, script, csvPath)
	cmd.Env = envList(config.ScrubEnv(nil))
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("demo execution failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "answer.txt"), out, 0o644); err != nil {
		return "", err
	}
	traj := "[ACTION] Run scripts/summarize.py on ledger.csv\n[OBSERVATION]\n" + string(out)
	if err := os.WriteFile(filepath.Join(runDir, "trajectory.md"), []byte(traj), 0o644); err != nil {
		return "", err
	}
	return runDir, nil
}

// TaskFiles2 is the string-only form of TaskFiles.
func (a *Adapter) TaskFiles2(taskID string) string {
	return filepath.Join(a.Root, "sources", taskID)
}

// Delivered reports whether the rollout produced its answer.
func (a *Adapter) Delivered(runDir string) bool {
	_, err := os.Stat(filepath.Join(runDir, "answer.txt"))
	return err == nil
}

// Trajectory reads the rollout trajectory.
func (a *Adapter) Trajectory(runDir string, obsTrunc int) string {
	data, _ := os.ReadFile(filepath.Join(runDir, "trajectory.md"))
	return string(data)
}

// DeliverableText reads the produced answer.
func (a *Adapter) DeliverableText(runDir string) string {
	data, _ := os.ReadFile(filepath.Join(runDir, "answer.txt"))
	return string(data)
}

// DeliverableFiles lists the produced artifacts.
func (a *Adapter) DeliverableFiles(runDir string) map[string]string {
	return map[string]string{"answer.txt": a.DeliverableText(runDir)}
}

// Score is unused by the demo.
func (a *Adapter) Score(runDir, taskID string) (map[string]any, error) { return nil, nil }

// Proposer is the scripted deterministic proposer: it edits the harness script
// and picks the candidate whose total matches the ledger.
type Proposer struct {
	*proposer.Proposer
	mu    sync.Mutex
	Calls []model.Reply
}

// NewProposer builds the scripted proposer.
func NewProposer(spec model.ChannelSpec) *Proposer {
	p, _ := proposer.NewProposer(spec, "", 2, "", "")
	return &Proposer{Proposer: p}
}

// ChannelSpec is the channel this proposer runs on.
func (p *Proposer) ChannelSpec() model.ChannelSpec { return p.Proposer.Spec }

// AuditDirectory is the audit trail directory.
func (p *Proposer) AuditDirectory() string { return p.Proposer.AuditDir }

// Call answers from script instead of a model.
func (p *Proposer) Call(mission, contextDir, label string, opts model.CallOptions) (model.Reply, error) {
	ctx := contextDir
	workspace := ""
	text := ""
	if strings.HasPrefix(label, "select.") {
		expected := sumLedger(filepath.Join(ctx, "source", "ledger.csv"))
		matches, _ := filepath.Glob(filepath.Join(ctx, "candidates", "*.md"))
		chosen := ""
		for _, m := range matches {
			data, _ := os.ReadFile(m)
			if strings.Contains(string(data), fmt.Sprintf("Total: %.2f", expected)) {
				chosen = strings.TrimSuffix(filepath.Base(m), ".md")
				break
			}
		}
		text = fmt.Sprintf("<why>The signed total matches the source ledger.</why>\n```choice\n%s\n```", chosen)
	} else if strings.HasPrefix(label, "experience.") {
		changed := readFile(filepath.Join(ctx, "harness", "scripts", "summarize.py")) != readFile(filepath.Join(ctx, "base_harness", "scripts", "summarize.py"))
		text = "<edits>\ncomponent: scripts/summarize.py\ncandidates: inv1\nchange: dropped the positive-only filter from the amount sum\nobserved: the probe total included the credits the base run omitted\nverdict: " + map[bool]string{true: "helped", false: "no observed effect"}[changed] + "\n</edits>\n\n"
		if changed {
			text += "<experience>\ncue: When a ledger includes credits and debits\nlesson: Include both signs when summing in scripts/summarize.py.\nevidence: The scripts/summarize.py row -- removing the positive-only filter changed the probe total to include the credits omitted by the base trajectory.\nconfidence: high for this observed arithmetic contrast\n</experience>"
		} else {
			text += "NO_ENTRY"
		}
	} else {
		workspace = filepath.Join(ctx, "harness")
		script := filepath.Join(workspace, "scripts", "summarize.py")
		body := readFile(script)
		body = strings.ReplaceAll(body, " if amount > 0", "")
		_ = os.WriteFile(script, []byte(body), 0o644)
		text = "<notes>Keep signed amounts: the base total omitted credits in the source ledger.</notes>"
	}
	reply := model.Reply{Label: label, Text: text, OK: true, Attempts: 1, Workspace: workspace}
	p.mu.Lock()
	p.Calls = append(p.Calls, reply)
	p.mu.Unlock()
	return reply, nil
}

func sumLedger(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	r := csv.NewReader(f)
	rows, err := r.ReadAll()
	if err != nil {
		return 0
	}
	total := 0.0
	for i, row := range rows {
		if i == 0 || len(row) == 0 {
			continue
		}
		v, _ := strconv.ParseFloat(strings.TrimSpace(row[0]), 64)
		total += v
	}
	return total
}

func readFile(p string) string {
	data, _ := os.ReadFile(p)
	return string(data)
}

func pythonExe() string {
	if p, err := exec.LookPath("python"); err == nil {
		return p
	}
	return "python"
}

func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}
