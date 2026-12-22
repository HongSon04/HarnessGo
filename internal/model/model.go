// Package model holds the shared contract types for the native Go port of Harness2.
//
// These types are the single source of truth that every other package compiles
// against. They mirror harness2/core/spec.py, harness2/core/tree.py and
// harness2/substrate/base.py one-for-one so the port stays auditable against the
// Python original.
package model

// Tree is the editable c1..c8 harness surface: relative path -> file content.
type Tree map[string]string

// SurfaceSpec is the editable surface of one agent framework: paths, caps and
// per-surface rules. Port of core/tree.py:SurfaceSpec.
type SurfaceSpec struct {
	Name                 string
	AlwaysOn             []string
	AlwaysOnMax          int
	AlwaysOnCapReason    string
	SkillDir             string
	SkillNameRule        string
	TriggerHint          string
	AutotriggerFile      string
	TriggerLine          string
	SubagentRequiresMode bool
	PluginDir            string // "" means no plugin surface
	HooksFile            string // "" means no hooks file
	HookEvents           []string
	CompileSkillScripts  bool
	RejectEmptyAlwaysOn  bool
	Stubs                [][2]string
}

// BenchPrompts is the benchmark-shaped text the shared prompts interpolate.
type BenchPrompts struct {
	Work                 string
	DomainWord           string
	InvLevers            string
	DomLevers            string
	Yardstick            string
	DeliverableWord      string
	DomainGuidance       string
	SelectionChecks      string
	SelectionLead        string
	SelectionConformance string
	PromptPack           string
}

// ChannelSpec describes how to reach one model on one proposer/selector channel.
type ChannelSpec struct {
	Kind    string
	Model   string
	Effort  string
	Steps   int
	Timeout int
}

// BenchSpec is the static description of one (benchmark, substrate) cell.
type BenchSpec struct {
	Name                 string
	RunsRoot             string
	InstallMode          string
	Prompts              BenchPrompts
	Channels             map[string]ChannelSpec
	DomainWord           string
	LeakGlobs            []string
	AllowSubagents       bool
	ReservedScripts      []string
	ProposerDeliverables string
	StateDeliverable     bool
	ObsTrunc             int
}

// RunView is what the method knows about one finished rollout. Never carries a score.
type RunView struct {
	Label     string
	RunID     string
	RunDir    string
	OK        bool
	Delivered bool
	CostUSD   float64
	WallS     float64
	Error     string
}

// Install is a materialised harness ready for a launcher; Fingerprint digests the
// SOURCE tree.
type Install struct {
	StagingDir  string
	Fingerprint string
	Extras      map[string]string
}

// RunRequest is one execution request handed to a benchmark-supplied launcher.
type RunRequest struct {
	TaskRef string
	RunIDs  []string
	Timeout int
}

// Reply is one proposer session: what came back, what it cost, where the audit is.
// Port of core/proposer.py:Reply.
type Reply struct {
	Label     string
	Text      string
	OK        bool
	CostUSD   float64
	WallS     float64
	Attempts  int
	Cached    bool
	Channel   string
	Error     string
	Audit     string
	Workspace string
}

// CallOptions are the per-call knobs of a proposer session.
type CallOptions struct {
	System      string
	Timeout     int
	MaxAttempts int
	Harvest     string
}

// Proposer runs agentic sessions on one channel, with an audit trail and a cache.
type Proposer interface {
	Call(mission string, contextDir string, label string, opts CallOptions) (Reply, error)
}

// Substrate is the full substrate interface, benchmark-free.
type Substrate interface {
	Name() string
	Surface() SurfaceSpec
	Materialise(treeDir string, spec BenchSpec, ctx map[string]string) (Install, error)
	Execute(taskRef string, install Install, runIDs []string, timeout int) ([]string, error)
	ReadTrajectory(streamPath string, obsTrunc int, maxChars int, argsTrunc int) (string, error)
	Preflight() error
}

// BenchmarkAdapter is what core needs of a benchmark. Implement these and the
// whole method works.
type BenchmarkAdapter interface {
	Spec() *BenchSpec
	Substrate() Substrate
	Tasks(split string) []string
	DomainOf(taskID string) string
	TaskPrompt(taskID string) string
	Execute(taskID string, harnessDir *string, runID string, timeout int) (string, error)
	Delivered(runDir string) bool
	Trajectory(runDir string, obsTrunc int) string
	DeliverableText(runDir string) string
	BaseHarness() string
	ValidateTree(tree Tree) error
	Score(runDir string, taskID string) (map[string]any, error)
}

// Optional adapter capabilities. The Python original reaches these with getattr;
// Go reaches them with a type assertion, so absence is a compile-safe no-op.

type TaskFilesProvider interface {
	TaskFiles(taskID string) (string, bool)
}

type PromptsProvider interface {
	PromptsFor(taskID string) BenchPrompts
}

type ReferenceDomainOrderProvider interface {
	ReferenceDomainOrder() []string
}

type BatchExecutor interface {
	ExecuteMany(taskID string, harnessDir *string, runIDs []string) ([]string, error)
}

type ArtifactsIntactChecker interface {
	ArtifactsIntact(runDir string) bool
}

type DeliverableFilesProvider interface {
	DeliverableFiles(runDir string) map[string]string
}

type DeliverableImagesProvider interface {
	DeliverableImages(runDir string) []string
}

type Preflighter interface {
	Preflight() error
}

type DeliverableListingProvider interface {
	DeliverableListing(runDir string) []string
}

type DeliverableAssetsProvider interface {
	DeliverableAssets(runDir string) []string
}

type DeliverableAssetsNoteProvider interface {
	DeliverableAssetsNote(names []string) string
}

type DeliverableAssetsLineProvider interface {
	DeliverableAssetsLine(shown string) string
}

type DeliverableAssetsReferenceOnlyProvider interface {
	DeliverableAssetsReferenceOnly() bool
}

// Constants mirrored from the Python original.
const (
	MethodVersion = 2
	MarkFile      = ".adapt_complete"
	MarkVersion   = 1
	PhaseWidth    = 2
	TransportTrys = 2
	ProposerConc  = 2
	ObsTruncDef   = 50000
)

// Channels are the proposer/selector channels the method knows.
var Channels = []string{"claude_cli", "opencode"}

// InstallModes are the substrate-native delivery channels for always-on text.
var InstallModes = []string{"workspace_agents_md", "home_dir_jinja", "workspace_config", "codex_root"}

// Modes are the two recursion modes the method has, as on-disk tokens.
var Modes = []string{"agg", "seq"}

// ModeNames maps the on-disk token to the human name.
var ModeNames = map[string]string{"agg": "parallel", "seq": "sequential"}

// ModeAliases accepts either spelling on the command line.
var ModeAliases = map[string]string{
	"agg": "agg", "seq": "seq", "parallel": "agg", "sequential": "seq",
}

// ReservedScripts are basenames the harness never lets a proposal ship.
var ReservedScripts = map[string]bool{"read_doc.py": true, "pack.py": true, "unpack.py": true}
