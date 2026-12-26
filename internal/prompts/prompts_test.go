package prompts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// goldenDir is where gen_goldens.py wrote the Python original's outputs.
const goldenDir = "testdata/golden"

// testBenchPrompts mirrors the BenchPrompts instances in gen_goldens.py.
func testBenchPrompts() map[string]model.BenchPrompts {
	return map[string]model.BenchPrompts{
		"default": {
			Work:                 "reconcile signed amounts in a transaction ledger",
			DomainWord:           "domain",
			DeliverableWord:      "deliverable",
			SelectionConformance: "full",
			PromptPack:           "adapt",
		},
		"full": {
			Work:                 "reconcile signed amounts in a transaction ledger",
			DomainWord:           "accounting",
			InvLevers:            "INV lever text here.",
			DomLevers:            "DOM lever text here.",
			Yardstick:            "The workbook balances to the cent and every line is traceable.",
			DeliverableWord:      "workbook",
			DomainGuidance:       "This is a ledger reconciliation task.",
			SelectionChecks:      "Totals must match the ledger.",
			SelectionLead:        "Deliver the workbook at out/recon.xlsx.",
			SelectionConformance: "full",
			PromptPack:           "adapt",
		},
		"value_only": {
			Work:                 "reconcile signed amounts in a transaction ledger",
			DomainWord:           "accounting",
			DeliverableWord:      "workbook",
			SelectionLead:        "Deliver the workbook at out/recon.xlsx.",
			SelectionConformance: "value_only",
			PromptPack:           "adapt",
		},
		"other_conf": {
			Work:                 "reconcile signed amounts in a transaction ledger",
			DomainWord:           "domain",
			DeliverableWord:      "workbook",
			SelectionConformance: "other",
			PromptPack:           "adapt",
		},
		"tts_default": {
			Work:                 "reconcile signed amounts in a transaction ledger",
			DomainWord:           "domain",
			DeliverableWord:      "deliverable",
			SelectionConformance: "full",
			PromptPack:           "tts",
		},
		"tts_full": {
			Work:                 "reconcile signed amounts in a transaction ledger",
			DomainWord:           "accounting",
			InvLevers:            "INV lever text here.",
			DomLevers:            "DOM lever text here.",
			Yardstick:            "The workbook balances to the cent and every line is traceable.",
			DeliverableWord:      "workbook",
			DomainGuidance:       "This is a ledger reconciliation task.",
			SelectionChecks:      "Totals must match the ledger.",
			SelectionLead:        "Deliver the workbook at out/recon.xlsx.",
			SelectionConformance: "full",
			PromptPack:           "tts",
		},
	}
}

// testSurfaces maps the surface name to the Go value passed to the builders.
// The golden generator used the Python SurfaceSpec objects; the Go side passes
// the equivalent model.SurfaceSpec (Name only matters to the prompt layer).
func testSurfaces() map[string]any {
	return map[string]any{
		"opencode": model.SurfaceSpec{Name: "opencode"},
		"codex":    model.SurfaceSpec{Name: "codex"},
	}
}

func readGolden(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(goldenDir, name+".txt"))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return string(b)
}

// TestGoldenManifest replays every golden case named in the manifest and
// compares byte-for-byte against the Python original's output.
func TestGoldenManifest(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	if len(names) == 0 {
		t.Fatal("manifest is empty")
	}
	bps := testBenchPrompts()
	surfaces := testSurfaces()
	matched := 0
	for _, name := range names {
		name := name
		t.Run(name, func(t *testing.T) {
			got, err := runCase(name, bps, surfaces)
			if err != nil {
				t.Fatalf("builder error: %v", err)
			}
			want := readGolden(t, name)
			if got != want {
				t.Fatalf("output differs from Python golden\n%s", firstDiff(want, got))
			}
			matched++
		})
	}
	t.Logf("matched %d/%d goldens byte-for-byte", matched, len(names))
}

// runCase parses a golden case name and invokes the matching Go builder.
func runCase(name string, bps map[string]model.BenchPrompts, surfaces map[string]any) (string, error) {
	parts := strings.Split(name, ".")
	switch parts[0] {
	case "propose":
		// propose.<bp>.<surface>.<dim>.<variant>
		bp := bps[parts[1]]
		surf := surfaces[parts[2]]
		dim := parts[3]
		opts := ProposeOptions{K: 1, Index: 1}
		variant := strings.Join(parts[4:], ".")
		switch variant {
		case "k1":
		case "byname":
			surf = parts[2] // string surface name
		case "k2.i2":
			opts.K, opts.Index = 2, 2
		case "k2.i1.round1":
			opts.K, opts.Index = 2, 1
			rt := 1
			opts.RoundT = &rt
		case "k1.round2":
			rt := 2
			opts.RoundT = &rt
		default:
			return "", errUnknownCase(name)
		}
		return Propose(bp, dim, surf, opts)
	case "aggregate":
		// aggregate.<bp>.<surface>.k<k>
		k, _ := strconv.Atoi(strings.TrimPrefix(parts[3], "k"))
		return Aggregate(bps[parts[1]], surfaces[parts[2]], k, 1)
	case "compose":
		// compose.<bp>.<surface>.t<t>k<k>
		v := strings.TrimPrefix(parts[3], "t")
		tv, _ := strconv.Atoi(v[:strings.IndexByte(v, 'k')])
		kv, _ := strconv.Atoi(v[strings.IndexByte(v, 'k')+1:])
		return ComposeRound(bps[parts[1]], surfaces[parts[2]], tv, kv)
	case "select":
		// select.<bp>.n<n>.<pool>[.assets]
		n, _ := strconv.Atoi(strings.TrimPrefix(parts[2], "n"))
		assets := ""
		if len(parts) == 5 && parts[4] == "assets" {
			assets = "    context/candidates/c1/  rendered evidence\n"
		}
		return Select(bps[parts[1]], n, parts[3], assets)
	case "experience":
		return Experience(bps[parts[1]])
	case "checks":
		return Checks(bps[parts[1]]), nil
	default:
		return "", errUnknownCase(name)
	}
}

type errUnknownCase string

func (e errUnknownCase) Error() string { return "unknown golden case " + string(e) }

// firstDiff reports the first differing byte offset with surrounding context.
func firstDiff(want, got string) string {
	n := len(want)
	if len(got) < n {
		n = len(got)
	}
	for i := 0; i < n; i++ {
		if want[i] != got[i] {
			lo := i - 40
			if lo < 0 {
				lo = 0
			}
			hiW := i + 40
			if hiW > len(want) {
				hiW = len(want)
			}
			hiG := i + 40
			if hiG > len(got) {
				hiG = len(got)
			}
			return "first diff at byte " + strconv.Itoa(i) +
				"\n  want[" + strconv.Itoa(lo) + ":" + strconv.Itoa(hiW) + "]=" + strconv.Quote(want[lo:hiW]) +
				"\n  got [" + strconv.Itoa(lo) + ":" + strconv.Itoa(hiG) + "]=" + strconv.Quote(got[lo:hiG]) +
				"\n  len want=" + strconv.Itoa(len(want)) + " got=" + strconv.Itoa(len(got))
		}
	}
	return "common prefix equal; len want=" + strconv.Itoa(len(want)) + " got=" + strconv.Itoa(len(got))
}

// TestErrorMessages checks the error text matches Python's ValueError messages.
func TestErrorMessages(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "errors.json"))
	if err != nil {
		t.Fatalf("read errors.json: %v", err)
	}
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("parse errors.json: %v", err)
	}
	bp := testBenchPrompts()["default"]
	got := map[string]string{}
	_, err = Propose(bp, "XYZ", "opencode", ProposeOptions{})
	got["unknown_dim"] = err.Error()
	_, err = Propose(bp, "INV", "nope", ProposeOptions{})
	got["unknown_surface"] = err.Error()
	_, err = Propose(bp, "INV", model.SurfaceSpec{Name: "nope"}, ProposeOptions{})
	got["unknown_surface_spec"] = err.Error()
	_, err = Select(bp, 2, "nope", "")
	got["unknown_pool"] = err.Error()
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: want %q, got %q", k, w, got[k])
		}
	}
}

// TestRender checks the str.format-compatible render helper.
func TestRender(t *testing.T) {
	cases := []struct {
		tmpl string
		vars map[string]string
		want string
	}{
		{"hello {name}", map[string]string{"name": "world"}, "hello world"},
		{"{{literal}} {name}", map[string]string{"name": "x"}, "{literal} x"},
		{"a {{ b }} c", nil, "a { b } c"},
		{"{a}{b}{a}", map[string]string{"a": "1", "b": "2"}, "121"},
		{"no placeholders", nil, "no placeholders"},
		{"{missing} stays", map[string]string{"x": "y"}, "{missing} stays"},
		{"value {with} braces", map[string]string{"with": "a{b}c"}, "value a{b}c braces"},
	}
	for _, c := range cases {
		if got := render(c.tmpl, c.vars); got != c.want {
			t.Errorf("render(%q) = %q, want %q", c.tmpl, got, c.want)
		}
	}
}

// TestTidy checks blank-run collapsing and trailing newline.
func TestTidy(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"a\n\n\nb", "a\n\nb\n"},
		{"  a\n\n\n\nb  ", "a\n\nb\n"},
		{"a", "a\n"},
		{"a\n\nb\n", "a\n\nb\n"},
	}
	for _, c := range cases {
		if got := _tidy(c.in); got != c.want {
			t.Errorf("_tidy(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestSurfaceName checks both SurfaceSpec and string surface forms resolve.
func TestSurfaceName(t *testing.T) {
	bp := testBenchPrompts()["default"]
	a, err := Propose(bp, "INV", "opencode", ProposeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Propose(bp, "INV", model.SurfaceSpec{Name: "opencode"}, ProposeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatal("string surface and SurfaceSpec surface produced different output")
	}
	// Pointer form too.
	c, err := Propose(bp, "INV", &model.SurfaceSpec{Name: "opencode"}, ProposeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if a != c {
		t.Fatal("pointer SurfaceSpec surface produced different output")
	}
}

// TestVersion checks the version constant.
func TestVersion(t *testing.T) {
	if VERSION != "harness2-1" {
		t.Fatalf("VERSION = %q", VERSION)
	}
}

// TestChecks checks the public Checks helper mirrors _checks.
func TestChecks(t *testing.T) {
	if got := Checks(model.BenchPrompts{}); got != "" {
		t.Errorf("empty checks: got %q", got)
	}
	bp := model.BenchPrompts{SelectionChecks: "  totals match  "}
	want := "# WHAT CORRECTNESS MEANS FOR THIS WORK\n\ntotals match"
	if got := Checks(bp); got != want {
		t.Errorf("checks: got %q want %q", got, want)
	}
}
