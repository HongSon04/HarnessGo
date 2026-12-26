package report

import (
	"math"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/judge"
)

func intP(v int) *int { return &v }

func TestRenderDoesNotPanicOnUnexpectedModeTokens(t *testing.T) {
	s1 := 0.5
	s2 := 0.75
	rows := []*Summary{
		{Mode: "agg", K: 1, N: 1, Score: &s1},
		{Mode: "custom", K: 1, N: 1, Score: &s2},
	}
	out := Render(rows, "test", "lab")
	if !strings.Contains(out, "test") {
		t.Fatalf("unexpected render output: %q", out)
	}
}

func TestRenderHandlesAggAndSeqGap(t *testing.T) {
	a := 0.5
	b := 0.8
	rows := []*Summary{
		{Mode: "agg", K: 1, N: 1, Score: &a},
		{Mode: "seq", K: 1, N: 1, Score: &b},
	}
	out := Render(rows, "gap-test", "lab")
	if !strings.Contains(out, "gap-test") || !strings.Contains(out, "NOISE FLOOR") || !strings.Contains(out, "0.30 pt") {
		t.Fatalf("expected title and noise floor in render output: %q", out)
	}
}

func TestRenderSkipsNaNNoiseFloor(t *testing.T) {
	a := math.NaN()
	b := 50.0
	rows := []*Summary{
		{Mode: "agg", K: 1, N: 1, Score: &a},
		{Mode: "seq", K: 1, N: 1, Score: &b},
	}
	out := Render(rows, "nan-test", "jb")
	if strings.Contains(out, "NaN pt") {
		t.Fatalf("expected NaN noise floor note skipped, got:\n%s", out)
	}
}

func TestSummariseAndWarnings(t *testing.T) {
	rows := []*judge.Scored{
		{Mode: "agg", K: 2, Label: "agg1", NPassed: intP(1), NCriteria: intP(2), AllPass: false, Raw: map[string]any{"metric": "weighted"}},
		{Mode: "agg", K: 2, Label: "inv1", NPassed: intP(2), NCriteria: intP(2), AllPass: true, Raw: map[string]any{"metric": "unweighted"}},
		{Mode: "agg", K: 2, Label: "base1", ChosenIsBase: true, NPassed: intP(0), NCriteria: intP(2), AllPass: false},
		{Mode: "agg", K: 2, Label: "base2", ChosenIsBase: true, NPassed: intP(1), NCriteria: intP(2), AllPass: false},
		// Ungraded row excluded from denominator.
		{Mode: "agg", K: 2, Label: "agg2", NPassed: nil, NCriteria: intP(2)},
		{Mode: "seq", K: 1, Label: "c1", NPassed: intP(1), NCriteria: intP(1), AllPass: true},
		{Mode: "seq", K: 2, Label: "c2", NPassed: intP(1), NCriteria: intP(2), AllPass: false},
		{Mode: "seq", K: 2, Label: "dom1", NPassed: intP(1), NCriteria: intP(2), AllPass: false},
		{Mode: "custom", K: 2, Label: "x1", NPassed: intP(1), NCriteria: intP(2)},
		{Mode: "empty", K: 3, Label: "e1"},
	}
	fellBack := map[string]int{"agg|2": 3}
	usd := map[string]float64{"agg|2": 1.236}
	sums := Summarise(rows, fellBack, usd)
	if len(sums) != 5 {
		t.Fatalf("expected 5 summaries, got %d", len(sums))
	}
	// Sorted by (K, Mode): seq|1, agg|2, custom|2, seq|2, empty|3.
	if sums[0].Mode != "seq" || sums[0].K != 1 || *sums[0].Score != 100 || *sums[0].AllPass != 100 {
		t.Fatalf("unexpected seq|1 summary: %+v", sums[0])
	}
	agg2 := sums[1]
	if agg2.Mode != "agg" || agg2.K != 2 || agg2.N != 4 || agg2.NUngraded != 1 {
		t.Fatalf("unexpected agg|2 counts: %+v", agg2)
	}
	if agg2.ChoseFinal != 1 || agg2.ChoseCandidate != 1 || agg2.KeptBase != 2 || agg2.FellBack != 3 || agg2.USD != 1.24 {
		t.Fatalf("unexpected agg|2 provenance/cost: %+v", agg2)
	}
	if *agg2.Score != 50 || *agg2.AllPass != 25 {
		t.Fatalf("unexpected agg|2 scores: score=%v pass=%v", *agg2.Score, *agg2.AllPass)
	}
	if len(agg2.Metrics) != 2 || agg2.Metrics[0] != "unweighted" || agg2.Metrics[1] != "weighted" {
		t.Fatalf("unexpected agg|2 metrics: %v", agg2.Metrics)
	}
	if line := sums[4].Line("jb"); !strings.Contains(line, "no graded task") {
		t.Fatalf("unexpected empty line: %q", line)
	}

	// Verify all warning branches + deterministic order when input slice is reversed.
	baseHeavy := &Summary{Mode: "agg", K: 2, N: 5, KeptBase: 4, ChoseFinal: 1, FellBack: 2, Metrics: []string{"a", "b"}, Score: floatP(40), AllPass: floatP(20), NUngraded: 1}
	out := Render([]*Summary{sums[4], baseHeavy}, "", "jb")
	for _, want := range []string{
		"fell back 2",
		"ungraded 1",
		"only 1/5 tasks",
		"reference output on 4/5 tasks",
		"2 stage(s) fell back",
		"MIXED scoring units (a, b)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Render missing %q:\n%s", want, out)
		}
	}
	if got := deref(nil); got != 0 {
		t.Fatalf("deref(nil) = %v, want 0", got)
	}
	if got := kind(&judge.Scored{Mode: "agg", K: 1, Label: "base1"}); got != "base" {
		t.Fatalf("kind(base1) = %q", got)
	}
}

func floatP(v float64) *float64 { return &v }
