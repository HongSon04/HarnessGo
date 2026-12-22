package ledger

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestExpectedCounts(t *testing.T) {
	tests := []struct {
		k            int
		wantR, wantP int
	}{
		{0, 0, 0},
		{1, 4, 3},
		{2, 8, 6},
		{3, 12, 9},
		{5, 20, 15},
	}
	for _, tc := range tests {
		if got := ExpectedRollouts(tc.k); got != tc.wantR {
			t.Errorf("ExpectedRollouts(%d) = %d, want %d", tc.k, got, tc.wantR)
		}
		if got := ExpectedSessions(tc.k); got != tc.wantP {
			t.Errorf("ExpectedSessions(%d) = %d, want %d", tc.k, got, tc.wantP)
		}
	}
}

func TestRolloutAndSessionRecording(t *testing.T) {
	var l Ledger
	l.Mode, l.TaskID, l.K = "agg", "task-1", 1
	l.Rollout("base1", 0, false)
	l.Rollout("cand1", 0.25, true)
	l.Session("inv1", 0.5, false, 2)
	l.Session("dom1", 0, false, 1)

	if l.R() != 2 || l.P() != 2 {
		t.Errorf("R=%d P=%d, want 2 and 2", l.R(), l.P())
	}
	if l.USD() != 0.75 {
		t.Errorf("USD() = %v, want 0.75", l.USD())
	}
	if l.RolloutUSD() != 0.25 {
		t.Errorf("RolloutUSD() = %v, want 0.25", l.RolloutUSD())
	}
	if l.SessionUSD() != 0.5 {
		t.Errorf("SessionUSD() = %v, want 0.5", l.SessionUSD())
	}
	if got := l.Labels("rollout"); !reflect.DeepEqual(got, []string{"base1", "cand1"}) {
		t.Errorf("Labels(rollout) = %v", got)
	}
	if got := l.Labels("session"); !reflect.DeepEqual(got, []string{"inv1", "dom1"}) {
		t.Errorf("Labels(session) = %v", got)
	}
	if got := l.Labels("other"); got == nil || len(got) != 0 {
		t.Errorf("Labels(other) = %#v, want empty non-nil slice", got)
	}
	// Entry fields, including the Python defaults (rollout attempts 1).
	want := []Entry{
		{Kind: "rollout", Label: "base1", USD: 0, Cached: false, Attempts: 1},
		{Kind: "rollout", Label: "cand1", USD: 0.25, Cached: true, Attempts: 1},
		{Kind: "session", Label: "inv1", USD: 0.5, Cached: false, Attempts: 2},
		{Kind: "session", Label: "dom1", USD: 0, Cached: false, Attempts: 1},
	}
	if !reflect.DeepEqual(l.Entries, want) {
		t.Errorf("Entries = %+v\nwant %+v", l.Entries, want)
	}
}

func TestUSDMatchesPythonRoundAndSum(t *testing.T) {
	// Golden values captured from Python 3.12+ (compensated sum) and round(x, 6).
	tests := []struct {
		name string
		vals []float64
		want float64
	}{
		{"empty", nil, 0},
		{"zero", []float64{0}, 0},
		{"simple", []float64{0.1, 0.2}, 0.3},
		{"ten tenths", []float64{0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1}, 1.0},
		{"half-even 0.0000005", []float64{0.0000005}, 0.0},
		{"half-even 1.5e-6", []float64{0.0000015}, 0.000002},
		{"half-even 2.5e-6", []float64{0.0000025}, 0.000003},
		{"half-even 3.5e-6", []float64{0.0000035}, 0.000003},
		{"half-even 4.5e-6", []float64{0.0000045}, 0.000005},
		{"half-even 1.0000015", []float64{1.0000015}, 1.000001},
		{"half-even 1.0000005", []float64{1.0000005}, 1.000001},
		{"half-even 0.1234565", []float64{0.1234565}, 0.123456},
		{"half-even 0.1234575", []float64{0.1234575}, 0.123457},
		{"half-even 1.1234565", []float64{1.1234565}, 1.123457},
		{"half-even 123456.1234565", []float64{123456.1234565}, 123456.123457},
		{"half-even 123456.1234575", []float64{123456.1234575}, 123456.123457},
		{"half-even 1234567.8901235", []float64{1234567.8901235}, 1234567.890124},
		{"tiny", []float64{1e-7}, 0},
		{"negative half-even", []float64{-0.0000005}, math.Copysign(0, -1)},
		{"negative 1.5e-6", []float64{-0.0000015}, -0.000002},
		{"negative 2.5e-6", []float64{-0.0000025}, -0.000003},
		{"compensated 1e16 + 1 - 1e16", []float64{1e16, 1.0, -1e16}, 1.0},
		{"compensated 1e16 + 1 + 1 - 1e16", []float64{1e16, 1.0, 1.0, -1e16}, 2.0},
		{"compensated 1e16 + 1 - 1e16 + 1", []float64{1e16, 1.0, -1e16, 1.0}, 2.0},
		{"compensated 1e100 + 1 - 1e100", []float64{1e100, 1.0, -1e100}, 1.0},
		{"compensated 1e16 + 1e-16 - 1e16 rounds to zero", []float64{1e16, 1e-16, -1e16}, 0},
		{"compensated 1e17 + 1 - 1e17", []float64{1e17, 1.0, -1e17}, 1.0},
		{"compensated 1e16 + 1 - 1e16 + 1 - 1e16", []float64{1e16, 1.0, -1e16, 1.0, -1e16}, -9999999999999998.0},
		{"mixed golden", []float64{0.0000005, 0.0000015, 0.0000025, 0.1, 0.2, 1e-7, 2.5e-6, 1.0000005, 1.0000015}, 2.300009},
		{"overflow to inf", []float64{1e308, 1e308, -1e308}, math.Inf(1)},
		{"inf then -inf is nan", []float64{math.Inf(1), 1.0, math.Inf(-1)}, math.NaN()},
		{"inf stays inf", []float64{math.Inf(1), 1.0}, math.Inf(1)},
		{"large finite unchanged", []float64{1e20}, 1e20},
		{"1e308 unchanged", []float64{1e308}, 1e308},
		{"denormal rounds to zero", []float64{5e-324}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l := Ledger{Mode: "agg", TaskID: "t", K: 1}
			for _, v := range tc.vals {
				l.Rollout("x", v, false)
			}
			got := l.USD()
			if math.IsNaN(tc.want) {
				if !math.IsNaN(got) {
					t.Errorf("USD() = %v, want NaN", got)
				}
				return
			}
			if got != tc.want {
				t.Errorf("USD() = %v (%b), want %v (%b)", got, math.Float64bits(got), tc.want, math.Float64bits(tc.want))
			}
			if tc.want == 0 && !math.IsInf(got, 0) && math.Signbit(got) != math.Signbit(tc.want) {
				t.Errorf("USD() sign = %v, want sign %v", got, tc.want)
			}
		})
	}
}

func TestCompensatedSumMatchesPythonSum(t *testing.T) {
	// Raw sum() results captured from Python 3.12+ (before round(x, 6)).
	tests := []struct {
		name string
		vals []float64
		want float64
	}{
		{"1e16 + 1 - 1e16", []float64{1e16, 1.0, -1e16}, 1.0},
		{"1e16 + 1e-16 - 1e16", []float64{1e16, 1e-16, -1e16}, 1e-16},
		{"1e16 + 1e-16 + 1e-16 - 1e16", []float64{1e16, 1e-16, 1e-16, -1e16}, 2e-16},
		{"1.0 + 3e-16 - 1.0", []float64{1.0, 1e-16, 1e-16, 1e-16, -1.0}, 3e-16},
		{"1e16 + 1 + 1 + 1 - 1e16", []float64{1e16, 1.0, 1.0, 1.0, -1e16}, 3.0},
		{"1e16 + 1 - 1e16 + 1 - 1e16", []float64{1e16, 1.0, -1e16, 1.0, -1e16}, -9999999999999998.0},
		{"1e16 + 1e16 + 1 - 1e16 - 1e16", []float64{1e16, 1e16, 1.0, -1e16, -1e16}, 1.0},
		{"1e300 + 1e300 - 1e300 - 1e300", []float64{1e300, 1e300, -1e300, -1e300}, 0.0},
		{"ten tenths", []float64{0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1, 0.1}, 1.0},
		{"mixed golden", []float64{0.0000005, 0.0000015, 0.0000025, 0.1, 0.2, 1e-7, 2.5e-6, 1.0000005, 1.0000015}, 2.3000091},
		{"overflow to inf", []float64{1e308, 1e308, -1e308}, math.Inf(1)},
		{"inf then -inf is nan", []float64{math.Inf(1), 1.0, math.Inf(-1)}, math.NaN()},
		{"-0.0 alone is 0.0", []float64{math.Copysign(0, -1)}, 0.0},
		{"-1e-300 + 1e-300", []float64{-1e-300, 1e-300}, 0.0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entries := make([]Entry, len(tc.vals))
			for i, v := range tc.vals {
				entries[i] = Entry{Kind: "rollout", Label: "x", USD: v, Attempts: 1}
			}
			got := sumUSD(entries, "")
			if math.IsNaN(tc.want) {
				if !math.IsNaN(got) {
					t.Errorf("sumUSD() = %v, want NaN", got)
				}
				return
			}
			if got != tc.want || (got == 0 && math.Signbit(got)) {
				t.Errorf("sumUSD() = %v (%b), want %v (%b)", got, math.Float64bits(got), tc.want, math.Float64bits(tc.want))
			}
		})
	}
}

func TestUSDKindsAreSeparate(t *testing.T) {
	l := Ledger{Mode: "agg", TaskID: "t", K: 1}
	l.Rollout("r", 0.1, false)
	l.Session("s", 0.2, false, 1)
	l.Rollout("r2", 0.3, false)
	if got := l.RolloutUSD(); got != 0.4 {
		t.Errorf("RolloutUSD() = %v, want 0.4", got)
	}
	if got := l.SessionUSD(); got != 0.2 {
		t.Errorf("SessionUSD() = %v, want 0.2", got)
	}
	if got := l.USD(); got != 0.6 {
		t.Errorf("USD() = %v, want 0.6", got)
	}
}

// completeAgg builds a valid agg ledger for k=1.
func completeAgg() *Ledger {
	l := &Ledger{Mode: "agg", TaskID: "task-1", K: 1}
	for _, lab := range []string{"base1", "cand1", "cand2", "final1"} {
		l.Rollout(lab, 0, false)
	}
	l.Session("inv1", 0.1234567, true, 2)
	l.Session("dom1", 0.0000004, false, 1)
	l.Session("agg1", 1.0, false, 1)
	return l
}

func TestAssertIdentityPasses(t *testing.T) {
	if err := completeAgg().AssertIdentity(); err != nil {
		t.Errorf("AssertIdentity() = %v, want nil", err)
	}
	// k=2 agg: 8 rollouts, 6 sessions.
	l := &Ledger{Mode: "agg", TaskID: "task-1", K: 2}
	for _, lab := range []string{"base1", "base2", "cand1", "cand2", "cand3", "cand4", "final1", "final2"} {
		l.Rollout(lab, 0, false)
	}
	for _, lab := range []string{"inv1", "inv2", "dom1", "dom2", "agg1", "agg2"} {
		l.Session(lab, 0.5, lab == "inv1", 3)
	}
	if err := l.AssertIdentity(); err != nil {
		t.Errorf("AssertIdentity(k=2) = %v, want nil", err)
	}
	// k=0: nothing recorded is a valid identity.
	empty := &Ledger{Mode: "seq", TaskID: "t", K: 0}
	if err := empty.AssertIdentity(); err != nil {
		t.Errorf("AssertIdentity(k=0) = %v, want nil", err)
	}
}

func TestAssertIdentityErrorTexts(t *testing.T) {
	// Golden texts captured from the Python original.
	t.Run("wrong counts", func(t *testing.T) {
		l := &Ledger{Mode: "agg", TaskID: "task-1", K: 1}
		l.Rollout("base1", 0, false)
		l.Rollout("cand1", 0, false)
		l.Session("inv1", 0, false, 1)
		want := "agg-1 task-1: R=2 (want 4), P=1 (want 3)\n" +
			"  rollouts: base1, cand1\n" +
			"  sessions: inv1"
		err := l.AssertIdentity()
		if err == nil {
			t.Fatal("AssertIdentity() = nil, want error")
		}
		if err.Error() != want {
			t.Errorf("error text\n got:\n%s\nwant:\n%s", err.Error(), want)
		}
		var be *BudgetError
		if !errors.As(err, &be) {
			t.Fatalf("error is %T, want *BudgetError", err)
		}
		if be.Mode != "agg" || be.TaskID != "task-1" || be.K != 1 || be.R != 2 || be.P != 1 || be.WantR != 4 || be.WantP != 3 {
			t.Errorf("BudgetError fields = %+v", be)
		}
		if !reflect.DeepEqual(be.Rollouts, []string{"base1", "cand1"}) || !reflect.DeepEqual(be.Sessions, []string{"inv1"}) {
			t.Errorf("BudgetError labels = %v / %v", be.Rollouts, be.Sessions)
		}
		if len(be.Duplicates) != 0 {
			t.Errorf("Duplicates = %v, want none", be.Duplicates)
		}
	})

	t.Run("duplicates with correct counts", func(t *testing.T) {
		l := &Ledger{Mode: "seq", TaskID: "task-2", K: 1}
		for _, lab := range []string{"c1", "c1", "base1", "final1"} {
			l.Rollout(lab, 0, false)
		}
		l.Session("inv1", 0, false, 1)
		l.Session("dom1", 0, false, 1)
		l.Session("c1", 0, false, 1)
		want := "seq-1 task-2: R=4 (want 4), P=3 (want 3)\n" +
			"  rollouts: c1, c1, base1, final1\n" +
			"  sessions: inv1, dom1, c1\n" +
			"  DUPLICATE labels: ['c1'] -- a repeated label means two stages wrote the same run id and one silently overwrote the other, so a candidate the ledger counts was never actually produced"
		err := l.AssertIdentity()
		if err == nil {
			t.Fatal("AssertIdentity() = nil, want error")
		}
		if err.Error() != want {
			t.Errorf("error text\n got:\n%s\nwant:\n%s", err.Error(), want)
		}
		var be *BudgetError
		if !errors.As(err, &be) {
			t.Fatalf("error is %T, want *BudgetError", err)
		}
		if !reflect.DeepEqual(be.Duplicates, []string{"c1"}) {
			t.Errorf("Duplicates = %v, want [c1]", be.Duplicates)
		}
	})

	t.Run("duplicates checked before counts", func(t *testing.T) {
		// Counts are wrong AND there is a duplicate: both appear, and the
		// duplicate line is present.
		l := &Ledger{Mode: "agg", TaskID: "t", K: 1}
		l.Rollout("x", 0, false)
		l.Rollout("x", 0, false)
		err := l.AssertIdentity()
		if err == nil {
			t.Fatal("AssertIdentity() = nil, want error")
		}
		msg := err.Error()
		if !strings.Contains(msg, "R=2 (want 4), P=0 (want 3)") {
			t.Errorf("missing count line in:\n%s", msg)
		}
		if !strings.Contains(msg, "  DUPLICATE labels: ['x'] -- ") {
			t.Errorf("missing duplicate line in:\n%s", msg)
		}
		if !strings.Contains(msg, "  sessions: (none)") {
			t.Errorf("missing (none) sessions line in:\n%s", msg)
		}
	})

	t.Run("empty ledger", func(t *testing.T) {
		l := &Ledger{Mode: "agg", TaskID: "t", K: 1}
		want := "agg-1 t: R=0 (want 4), P=0 (want 3)\n" +
			"  rollouts: (none)\n" +
			"  sessions: (none)"
		err := l.AssertIdentity()
		if err == nil || err.Error() != want {
			t.Errorf("AssertIdentity() = %v, want %q", err, want)
		}
	})

	t.Run("same label across kinds is not a duplicate", func(t *testing.T) {
		// A label repeated once per kind is not a duplicate in Python; only
		// within-kind repetition counts. Build a valid agg ledger whose
		// rollout and session labels overlap.
		l := &Ledger{Mode: "agg", TaskID: "t", K: 1}
		for _, lab := range []string{"base1", "cand1", "cand2", "final1"} {
			l.Rollout(lab, 0, false)
		}
		l.Session("base1", 0, false, 1)
		l.Session("dom1", 0, false, 1)
		l.Session("agg1", 0, false, 1)
		if err := l.AssertIdentity(); err != nil {
			t.Errorf("AssertIdentity() = %v, want nil (cross-kind overlap is not a duplicate)", err)
		}
	})

	t.Run("duplicates sorted and deduplicated", func(t *testing.T) {
		l := &Ledger{Mode: "agg", TaskID: "t", K: 1}
		for _, lab := range []string{"b", "b", "a", "a", "a"} {
			l.Rollout(lab, 0, false)
		}
		l.Session("z", 0, false, 1)
		l.Session("z", 0, false, 1)
		err := l.AssertIdentity()
		if err == nil {
			t.Fatal("expected error")
		}
		var be *BudgetError
		if !errors.As(err, &be) {
			t.Fatal("not a BudgetError")
		}
		if !reflect.DeepEqual(be.Duplicates, []string{"a", "b", "z"}) {
			t.Errorf("Duplicates = %v, want [a b z]", be.Duplicates)
		}
		if !strings.Contains(err.Error(), "DUPLICATE labels: ['a', 'b', 'z'] -- ") {
			t.Errorf("unexpected list repr in:\n%s", err.Error())
		}
	})
}

func TestToDictKeysAndValues(t *testing.T) {
	l := completeAgg()
	got := l.ToDict()
	want := map[string]any{
		"mode":             "agg",
		"task_id":          "task-1",
		"k":                1,
		"R":                4,
		"expected_R":       4,
		"P":                3,
		"session_attempts": 4,
		"expected_P":       3,
		"usd":              1.123457,
		"rollout_usd":      0.0,
		"session_usd":      1.123457,
		"rollouts":         []string{"base1", "cand1", "cand2", "final1"},
		"sessions":         []string{"inv1", "dom1", "agg1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ToDict() =\n%#v\nwant\n%#v", got, want)
	}
	if len(got) != 13 {
		t.Errorf("ToDict() has %d keys, want 13", len(got))
	}
}

func TestToDictEmpty(t *testing.T) {
	l := &Ledger{Mode: "agg", TaskID: "t", K: 1}
	got := l.ToDict()
	want := map[string]any{
		"mode":             "agg",
		"task_id":          "t",
		"k":                1,
		"R":                0,
		"expected_R":       4,
		"P":                0,
		"session_attempts": 0,
		"expected_P":       3,
		"usd":              0.0,
		"rollout_usd":      0.0,
		"session_usd":      0.0,
		"rollouts":         []string{},
		"sessions":         []string{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ToDict() =\n%#v\nwant\n%#v", got, want)
	}
	// JSON shape: empty labels must be [] not null, and 0.0 costs encode as 0,
	// matching Python's json.dumps of the empty ledger's to_dict().
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if _, ok := back["rollouts"].([]any); !ok {
		t.Errorf("rollouts encoded as %T, want JSON array", back["rollouts"])
	}
	if _, ok := back["sessions"].([]any); !ok {
		t.Errorf("sessions encoded as %T, want JSON array", back["sessions"])
	}
}

func TestToDictK2Golden(t *testing.T) {
	l := &Ledger{Mode: "agg", TaskID: "task-1", K: 2}
	for _, lab := range []string{"base1", "base2", "cand1", "cand2", "cand3", "cand4", "final1", "final2"} {
		l.Rollout(lab, 0, false)
	}
	for _, lab := range []string{"inv1", "inv2", "dom1", "dom2", "agg1", "agg2"} {
		attempts := 1
		if lab == "inv1" {
			attempts = 3
		}
		l.Session(lab, 0.5, lab == "inv1", attempts)
	}
	got := l.ToDict()
	if got["R"] != 8 || got["P"] != 6 || got["expected_R"] != 8 || got["expected_P"] != 6 {
		t.Errorf("counts = %v", got)
	}
	if got["session_attempts"] != 8 {
		t.Errorf("session_attempts = %v, want 8", got["session_attempts"])
	}
	if got["usd"] != 3.0 || got["session_usd"] != 3.0 || got["rollout_usd"] != 0.0 {
		t.Errorf("usd fields = %v / %v / %v", got["usd"], got["session_usd"], got["rollout_usd"])
	}
}

func TestPyListRepr(t *testing.T) {
	tests := []struct {
		in   []string
		want string
	}{
		{[]string{"c1"}, "['c1']"},
		{[]string{"a", "b"}, "['a', 'b']"},
		{[]string{"it's"}, `["it's"]`},
		{[]string{`it's "q"`}, `['it\'s "q"']`},
		{[]string{"a\\b"}, `['a\\b']`},
		{[]string{"tab\there"}, `['tab\there']`},
		{[]string{"café"}, "['café']"},
		{[]string{}, "[]"},
	}
	for _, tc := range tests {
		if got := pyListRepr(tc.in); got != tc.want {
			t.Errorf("pyListRepr(%q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}
