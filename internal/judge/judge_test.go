package judge

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

type stubAdapter struct {
	scoreFn func(runDir, taskID string) (map[string]any, error)
}

func (a *stubAdapter) Spec() *model.BenchSpec                                     { return &model.BenchSpec{Name: "jb"} }
func (a *stubAdapter) Substrate() model.Substrate                                 { return nil }
func (a *stubAdapter) Tasks(string) []string                                      { return nil }
func (a *stubAdapter) DomainOf(string) string                                     { return "" }
func (a *stubAdapter) TaskPrompt(string) string                                   { return "" }
func (a *stubAdapter) Execute(string, *string, string, int) (string, error)       { return "", nil }
func (a *stubAdapter) Delivered(string) bool                                      { return true }
func (a *stubAdapter) Trajectory(string, int) string                              { return "" }
func (a *stubAdapter) DeliverableText(string) string                              { return "" }
func (a *stubAdapter) BaseHarness() string                                        { return "" }
func (a *stubAdapter) ValidateTree(model.Tree) error                              { return nil }
func (a *stubAdapter) Score(runDir, taskID string) (map[string]any, error)        { return a.scoreFn(runDir, taskID) }

func intP(v int) *int { return &v }

func TestIntPtrSupportsNumericTypes(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want int
		ok   bool
	}{
		{"float64", float64(7), 7, true},
		{"int", int(3), 3, true},
		{"int64", int64(42), 42, true},
		{"json.Number int", json.Number("12"), 12, true},
		{"json.Number float", json.Number("5.0"), 5, true},
		{"float64 NaN", math.NaN(), 0, false},
		{"float64 +Inf", math.Inf(1), 0, false},
		{"float64 -Inf", math.Inf(-1), 0, false},
		{"json.Number NaN", json.Number("NaN"), 0, false},
		{"json.Number Inf", json.Number("Inf"), 0, false},
		{"nil", nil, 0, false},
		{"bad string", "abc", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := intPtr(tc.in)
			if tc.ok {
				if got == nil || *got != tc.want {
					t.Fatalf("intPtr(%#v) = %v, want %d", tc.in, got, tc.want)
				}
			} else if got != nil {
				t.Fatalf("intPtr(%#v) = %d, want nil", tc.in, *got)
			}
		})
	}
}

func TestHasGradeAndScoredMethods(t *testing.T) {
	if HasGrade(nil, intP(1)) || HasGrade(intP(1), nil) || HasGrade(intP(0), intP(0)) || HasGrade(intP(-1), intP(2)) || HasGrade(intP(3), intP(2)) {
		t.Fatal("expected invalid grade tuples to be rejected")
	}
	if !HasGrade(intP(0), intP(5)) || !HasGrade(intP(5), intP(5)) {
		t.Fatal("expected valid in-range grades to pass")
	}

	s := &Scored{TaskID: "t1", Mode: "agg", K: 2, Label: "agg1", NPassed: intP(3), NCriteria: intP(4), AllPass: false}
	if !s.Graded() {
		t.Fatal("expected Graded=true")
	}
	if f := s.Frac(); f == nil || *f != 0.75 {
		t.Fatalf("unexpected Frac: %v", f)
	}
	d := s.ToDict()
	if d["graded"] != true || *(d["frac"].(*float64)) != 0.75 {
		t.Fatalf("unexpected ToDict: %+v", d)
	}

	ungraded := &Scored{}
	if ungraded.Graded() || ungraded.Frac() != nil {
		t.Fatalf("expected ungraded row to have nil Frac")
	}
}

func TestModeOfAndHelpers(t *testing.T) {
	if got := ModeOf(map[string]any{"mode": "agg"}); got != "agg" {
		t.Fatalf("ModeOf mode = %q", got)
	}
	if got := ModeOf(map[string]any{"arm": "seq"}); got != "seq" {
		t.Fatalf("ModeOf legacy arm = %q", got)
	}
	if got := ModeOf(nil); got != "" {
		t.Fatalf("ModeOf nil = %q", got)
	}
	if str(nil) != "" || str("x") != "x" || intVal("bad") != 0 || boolVal("nope") || !boolVal(true) {
		t.Fatal("unexpected helper return value")
	}
}

func TestJudgeOneHandlesSuccessEmptyErrorAndPanic(t *testing.T) {
	a := &stubAdapter{scoreFn: func(rd, tid string) (map[string]any, error) {
		switch tid {
		case "ok_derived":
			return map[string]any{"n_passed": 4, "n_criteria": 4}, nil
		case "ok_explicit":
			return map[string]any{"n_passed": 2, "n_criteria": 4, "all_pass": true}, nil
		case "empty":
			return nil, nil
		case "err":
			return nil, errors.New("judge failed")
		case "panic":
			panic("judge exploded")
		case "nan":
			return map[string]any{"n_passed": math.NaN(), "n_criteria": 4}, nil
		}
		return nil, nil
	}}

	s1 := JudgeOne(a, "ok_derived", "agg", 1, "agg1", "r1", "/d", false, "now")
	if !s1.Graded() || !s1.AllPass || s1.Error != "" {
		t.Fatalf("ok_derived unexpected: %+v", s1)
	}
	s2 := JudgeOne(a, "ok_explicit", "agg", 1, "agg1", "r1", "/d", false, "now")
	if !s2.AllPass || *s2.Frac() != 0.5 {
		t.Fatalf("ok_explicit unexpected: %+v", s2)
	}
	s3 := JudgeOne(a, "empty", "agg", 1, "agg1", "r1", "/d", false, "now")
	if s3.Graded() || s3.Error != "judge returned nothing" {
		t.Fatalf("empty unexpected: %+v", s3)
	}
	s4 := JudgeOne(a, "err", "agg", 1, "agg1", "r1", "/d", false, "now")
	if s4.Error != "judge failed" {
		t.Fatalf("err unexpected: %+v", s4)
	}
	s5 := JudgeOne(a, "panic", "agg", 1, "agg1", "r1", "/d", false, "now")
	if !strings.Contains(s5.Error, "judge exploded") {
		t.Fatalf("panic unexpected: %+v", s5)
	}
	s6 := JudgeOne(a, "nan", "agg", 1, "agg1", "r1", "/d", false, "now")
	if s6.Graded() || s6.NPassed != nil {
		t.Fatalf("nan should be ungraded with nil NPassed: %+v", s6)
	}
}

func TestJudgeSelectionsOrderAndWrite(t *testing.T) {
	a := &stubAdapter{scoreFn: func(rd, tid string) (map[string]any, error) {
		return map[string]any{"n_passed": 1, "n_criteria": 2}, nil
	}}
	if empty := JudgeSelections(a, nil, 0); len(empty) != 0 {
		t.Fatalf("expected empty slice, got %+v", empty)
	}

	sels := []map[string]any{
		{"task_id": "t0", "mode": "agg", "k": 1, "ok": false, "chosen_label": "", "chosen_run_dir": ""},
		{"task_id": "t1", "arm": "seq", "k": float64(2), "ok": true, "chosen_label": "c1", "chosen_run_dir": "/r1", "chosen_run_id": "rid1", "chosen_is_base": true, "selected_at": "ts"},
		{"task_id": "t2", "mode": "agg", "k": 2, "ok": true, "chosen_label": "agg1", "chosen_run_dir": "/r2"},
	}
	rows := JudgeSelections(a, sels, 0)
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(rows))
	}
	if rows[0].TaskID != "t0" || rows[0].Error != "selection did not complete successfully" {
		t.Fatalf("row 0 unexpected: %+v", rows[0])
	}
	if rows[1].TaskID != "t1" || rows[1].Mode != "seq" || rows[1].K != 2 || !rows[1].ChosenIsBase || !rows[1].Graded() {
		t.Fatalf("row 1 unexpected: %+v", rows[1])
	}
	if rows[2].TaskID != "t2" || !rows[2].Graded() {
		t.Fatalf("row 2 unexpected: %+v", rows[2])
	}

	outPath := filepath.Join(t.TempDir(), "nested", "scored.json")
	written, err := Write(rows, outPath)
	if err != nil || written != outPath {
		t.Fatalf("Write failed: %q, %v", written, err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil || len(decoded) != 3 {
		t.Fatalf("decoded JSON unexpected: len=%d err=%v", len(decoded), err)
	}
}
