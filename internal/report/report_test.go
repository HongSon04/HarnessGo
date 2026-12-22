package report

import (
	"strings"
	"testing"
)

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
	if !strings.Contains(out, "gap-test") {
		t.Fatalf("expected title in render output: %q", out)
	}
}
