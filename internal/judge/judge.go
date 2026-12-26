// Package judge ports harness2/core/judge.py: measurement of the run that
// selection chose, after it chose it.
//
// Nothing in the method imports this module. A judge failure is nil, never a
// zero, and a nil is excluded from the denominator.
package judge

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"

	"github.com/HongSon04/HarnessGo/v2/internal/model"
)

// HasGrade reports whether a score has a valid in-range numerator and a
// positive denominator (zero passes is valid; out-of-range values are rejected,
// matching upstream PR #287).
func HasGrade(nPassed, nCriteria *int) bool {
	return nPassed != nil && nCriteria != nil && *nCriteria > 0 && *nPassed >= 0 && *nPassed <= *nCriteria
}

// Scored is one judged selection.
type Scored struct {
	TaskID       string         `json:"task_id"`
	Mode         string         `json:"mode"`
	K            int            `json:"k"`
	Label        string         `json:"label"`
	RunID        string         `json:"run_id"`
	ChosenIsBase bool           `json:"chosen_is_base"`
	SelectedAt   string         `json:"selected_at"`
	NPassed      *int           `json:"n_passed"`
	NCriteria    *int           `json:"n_criteria"`
	AllPass      bool           `json:"all_pass"`
	Raw          map[string]any `json:"raw"`
	Error        string         `json:"error"`
}

// Graded reports whether the judge succeeded, not whether the run did well.
func (s *Scored) Graded() bool { return HasGrade(s.NPassed, s.NCriteria) }

// Frac is the passed/criteria fraction, or nil when ungraded.
func (s *Scored) Frac() *float64 {
	if !s.Graded() {
		return nil
	}
	f := float64(*s.NPassed) / float64(*s.NCriteria)
	return &f
}

// ToDict renders the row with the derived frac and graded fields.
func (s *Scored) ToDict() map[string]any {
	return map[string]any{
		"task_id":        s.TaskID,
		"mode":           s.Mode,
		"k":              s.K,
		"label":          s.Label,
		"run_id":         s.RunID,
		"chosen_is_base": s.ChosenIsBase,
		"selected_at":    s.SelectedAt,
		"n_passed":       s.NPassed,
		"n_criteria":     s.NCriteria,
		"all_pass":       s.AllPass,
		"raw":            s.Raw,
		"error":          s.Error,
		"frac":           s.Frac(),
		"graded":         s.Graded(),
	}
}

// ModeOf is the mode token of a selection record, reading the legacy key too.
func ModeOf(sel map[string]any) string {
	if v, ok := sel["mode"]; ok && v != nil {
		return fmt.Sprintf("%v", v)
	}
	if v, ok := sel["arm"]; ok && v != nil {
		return fmt.Sprintf("%v", v)
	}
	return ""
}

// JudgeOne scores one run. A judge failure is recorded on the row, never raised.
func JudgeOne(adapter model.BenchmarkAdapter, taskID, mode string, k int, label, runID, runDir string, chosenIsBase bool, selectedAt string) *Scored {
	s := &Scored{
		TaskID:       taskID,
		Mode:         mode,
		K:            k,
		Label:        label,
		RunID:        runID,
		ChosenIsBase: chosenIsBase,
		SelectedAt:   selectedAt,
		Raw:          map[string]any{},
	}
	got, err := func() (got map[string]any, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("%v", r)
			}
		}()
		return adapter.Score(runDir, taskID)
	}()
	if err != nil {
		s.Error = err.Error()
		return s
	}
	if len(got) == 0 {
		s.Error = "judge returned nothing"
		return s
	}
	s.Raw = got
	s.NPassed = intPtr(got["n_passed"])
	s.NCriteria = intPtr(got["n_criteria"])
	if v, ok := got["all_pass"].(bool); ok {
		s.AllPass = v
	} else {
		s.AllPass = s.Graded() && s.NPassed != nil && s.NCriteria != nil && *s.NPassed == *s.NCriteria
	}
	return s
}

// JudgeSelections judges each selection's chosen run, given Selection.ToDict()
// records.
func JudgeSelections(adapter model.BenchmarkAdapter, selections []map[string]any, parallel int) []*Scored {
	if len(selections) == 0 {
		return []*Scored{}
	}
	if parallel < 1 {
		parallel = 8
	}
	out := make([]*Scored, len(selections))
	var wg sync.WaitGroup
	sem := make(chan struct{}, parallel)
	for i, sel := range selections {
		rd, _ := sel["chosen_run_dir"].(string)
		okv, _ := sel["ok"].(bool)
		label, _ := sel["chosen_label"].(string)
		if !okv || label == "" || rd == "" {
			out[i] = &Scored{
				TaskID:       str(sel["task_id"]),
				Mode:         ModeOf(sel),
				K:            intVal(sel["k"]),
				Label:        label,
				RunID:        str(sel["chosen_run_id"]),
				ChosenIsBase: boolVal(sel["chosen_is_base"]),
				SelectedAt:   str(sel["selected_at"]),
				Error:        "selection did not complete successfully",
				Raw:          map[string]any{},
			}
			continue
		}
		wg.Add(1)
		go func(i int, sel map[string]any, rd, label string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = JudgeOne(adapter, str(sel["task_id"]), ModeOf(sel), intVal(sel["k"]), label, str(sel["chosen_run_id"]), rd, boolVal(sel["chosen_is_base"]), str(sel["selected_at"]))
		}(i, sel, rd, label)
	}
	wg.Wait()
	return out
}

// Write writes the judged rows to a JSON file atomically.
func Write(rows []*Scored, path string) (string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dicts := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		dicts = append(dicts, r.ToDict())
	}
	data, err := json.MarshalIndent(dicts, "", "  ")
	if err != nil {
		return "", err
	}
	tmpFile, err := os.CreateTemp(dir, "judge-*.tmp")
	if err != nil {
		return "", err
	}
	tmp := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	cleanup = false
	return path, nil
}

func intPtr(v any) *int {
	switch t := v.(type) {
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return nil
		}
		n := int(t)
		return &n
	case int:
		n := t
		return &n
	case int64:
		n := int(t)
		return &n
	case json.Number:
		if n, err := t.Int64(); err == nil {
			v := int(n)
			return &v
		}
		if f, err := t.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			v := int(f)
			return &v
		}
	}
	return nil
}

func intVal(v any) int {
	if p := intPtr(v); p != nil {
		return *p
	}
	return 0
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}
