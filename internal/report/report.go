// Package report ports harness2/core/report.py: judged selections -> the
// figure each benchmark reports, plus pick provenance and warnings.
//
// Ungraded rows and tasks that never completed are excluded from the
// denominator rather than counted as failures.
package report

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/judge"
)

// Summary is one (mode, k) line of the report.
type Summary struct {
	Mode           string
	K              int
	N              int
	NUngraded      int
	Score          *float64
	AllPass        *float64
	KeptBase       int
	ChoseFinal     int
	ChoseCandidate int
	FellBack       int
	USD            float64
	Metrics        []string
}

// Name is the human name of the mode and scale.
func (s *Summary) Name() string {
	name := s.Mode
	if n, ok := modeNames[s.Mode]; ok {
		name = n
	}
	return fmt.Sprintf("%s k=%d", name, s.K)
}

// Line is the printable one-line summary.
func (s *Summary) Line(bench string) string {
	if s.N == 0 {
		return fmt.Sprintf("  %s: no graded task", s.Name())
	}
	figures := fmt.Sprintf("score %6.2f%%", deref(s.Score))
	if bench == "lab" {
		figures = fmt.Sprintf("partial %6.2f%% | pass %5.1f%%", deref(s.Score), deref(s.AllPass))
	}
	pick := fmt.Sprintf(" | picked output: final %d / candidate %d / base %d", s.ChoseFinal, s.ChoseCandidate, s.KeptBase)
	fb := ""
	if s.FellBack > 0 {
		fb = fmt.Sprintf(" | fell back %d", s.FellBack)
	}
	ug := ""
	if s.NUngraded > 0 {
		ug = fmt.Sprintf(" | ungraded %d", s.NUngraded)
	}
	return fmt.Sprintf("  %s: n=%3d | %s%s%s%s", s.Name(), s.N, figures, pick, fb, ug)
}

var modeNames = map[string]string{"agg": "parallel", "seq": "sequential"}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func kind(r *judge.Scored) string {
	lbl := r.Label
	if strings.HasPrefix(lbl, "base") {
		return "base"
	}
	if r.Mode == "agg" {
		if strings.HasPrefix(lbl, "agg") {
			return "final"
		}
		return "candidate"
	}
	if r.Mode == "seq" {
		for i := 1; i <= r.K; i++ {
			if lbl == fmt.Sprintf("c%d", i) {
				return "final"
			}
		}
		return "candidate"
	}
	return "candidate"
}

// Summarise produces one Summary per (mode, k). Ungraded rows are counted, then
// excluded.
func Summarise(rows []*judge.Scored, fellBack map[string]int, usd map[string]float64) []*Summary {
	keys := map[string][2]any{}
	for _, r := range rows {
		key := fmt.Sprintf("%s|%d", r.Mode, r.K)
		keys[key] = [2]any{r.Mode, r.K}
	}
	var ordered []string
	for k := range keys {
		ordered = append(ordered, k)
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := keys[ordered[i]], keys[ordered[j]]
		if a[1].(int) != b[1].(int) {
			return a[1].(int) < b[1].(int)
		}
		return a[0].(string) < b[0].(string)
	})
	var out []*Summary
	for _, key := range ordered {
		mode := keys[key][0].(string)
		k := keys[key][1].(int)
		var group, good []*judge.Scored
		for _, r := range rows {
			if r.Mode == mode && r.K == k {
				group = append(group, r)
				if r.Graded() {
					good = append(good, r)
				}
			}
		}
		metrics := map[string]bool{}
		for _, r := range good {
			if m, ok := r.Raw["metric"].(string); ok && m != "" {
				metrics[m] = true
			}
		}
		var units []string
		for m := range metrics {
			units = append(units, m)
		}
		sort.Strings(units)
		s := &Summary{
			Mode:      mode,
			K:         k,
			N:         len(good),
			NUngraded: len(group) - len(good),
			FellBack:  fellBack[key],
			USD:       math.Round(usd[key]*100) / 100,
			Metrics:   units,
		}
		for _, r := range good {
			if r.ChosenIsBase {
				s.KeptBase++
			}
			switch kind(r) {
			case "final":
				s.ChoseFinal++
			case "candidate":
				s.ChoseCandidate++
			}
		}
		if len(good) > 0 {
			sum := 0.0
			pass := 0
			for _, r := range good {
				if f := r.Frac(); f != nil {
					sum += *f
				}
				if r.AllPass {
					pass++
				}
			}
			score := math.Round(100*sum/float64(len(good))*100) / 100
			allPass := math.Round(100*float64(pass)/float64(len(good))*100) / 100
			s.Score = &score
			s.AllPass = &allPass
		}
		out = append(out, s)
	}
	return out
}

// Render is the printable summary block.
func Render(summaries []*Summary, title, bench string) string {
	var lines []string
	if title != "" {
		n := len(title)
		if n < 40 {
			n = 40
		}
		lines = append(lines, title, strings.Repeat("=", n))
	}
	sorted := append([]*Summary(nil), summaries...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].K != sorted[j].K {
			return sorted[i].K < sorted[j].K
		}
		return sorted[i].Mode < sorted[j].Mode
	})
	for _, s := range sorted {
		lines = append(lines, s.Line(bench))
	}

	at1 := map[string]*Summary{}
	for _, s := range sorted {
		if s.K == 1 && s.Score != nil {
			at1[s.Mode] = s
		}
	}
	agg, okA := at1["agg"]
	seq, okS := at1["seq"]
	if okA && okS && agg.Score != nil && seq.Score != nil &&
		!math.IsNaN(*agg.Score) && !math.IsNaN(*seq.Score) &&
		!math.IsInf(*agg.Score, 0) && !math.IsInf(*seq.Score, 0) {
		gap := math.Abs(*agg.Score - *seq.Score)
		lines = append(lines, "",
			"  NOTE  at k=1 the parallel and sequential modes are the same procedure (one INVARIANT draw, one DOMAIN draw, one composition).",
			fmt.Sprintf("        The %.2f pt between them is therefore a NOISE FLOOR, not a result -- an effect at k>=2 has to clear it.", gap))
	}

	for _, s := range sorted {
		if s.N > 0 && float64(s.ChoseFinal) <= 0.25*float64(s.N) {
			lines = append(lines, "",
				fmt.Sprintf("  WARNING  %s: the mode's own final was chosen on only %d/%d tasks. These records include outputs outside the published pool of %d composed finals.", s.Name(), s.ChoseFinal, s.N, s.K))
		}
	}
	for _, s := range sorted {
		if s.N > 0 && float64(s.KeptBase) >= 0.8*float64(s.N) {
			lines = append(lines, "",
				fmt.Sprintf("  WARNING  %s: selection chose a reference output on %d/%d tasks, outside the published pool of composed outputs.", s.Name(), s.KeptBase, s.N))
		}
	}
	for _, s := range sorted {
		if s.FellBack > 0 {
			lines = append(lines, "",
				fmt.Sprintf("  WARNING  %s: %d stage(s) fell back to the inherited harness. Inspect the stage errors when interpreting these results.", s.Name(), s.FellBack))
		}
	}
	for _, s := range sorted {
		if len(s.Metrics) > 1 {
			lines = append(lines, "",
				fmt.Sprintf("  WARNING  %s: graded rows carry MIXED scoring units (%s). The score averages weighted points with unweighted criteria counts (about 20 pt apart on JobBench); re-judge the fallback rows before comparing this line with any published number.", s.Name(), strings.Join(s.Metrics, ", ")))
		}
	}
	return strings.Join(lines, "\n")
}
