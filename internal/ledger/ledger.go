// Package ledger ports harness2/core/ledger.py: budget accounting.
//
// R = 4k rollouts and P = 3k improvement stages. Base executions count toward
// each mode. Retries are separate invocation counts; selection and reflection
// are recorded outside this ledger.
//
// Two Python details are reproduced deliberately so totals and error text
// match the original:
//
//   - Python 3.12+ sum() over floats uses Neumaier compensated summation
//     (CPython's cs_add/cs_to_double). The USD totals here use the same
//     algorithm, so they agree with Python's sum() to the last bit.
//   - round(x, 6) rounds the exact binary value of the double to six decimal
//     places with round-half-even; it is implemented via Go's correctly
//     rounded fixed-precision formatting and re-parsing.
package ledger

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ExpectedRollouts returns R = 4k: k shared base + 2k candidates + k finals.
// Mirrors ledger.expected_rollouts.
func ExpectedRollouts(k int) int {
	return 4 * k
}

// ExpectedSessions returns P = 3k: k INV + k DOM + k compositions (parallel:
// agg1..aggk; sequential: c1..ck). Mirrors ledger.expected_sessions.
func ExpectedSessions(k int) int {
	return 3 * k
}

// BudgetError is returned by Ledger.AssertIdentity when the ledger did not
// land on the budget identity. It mirrors ledger.BudgetError (which subclasses
// AssertionError in Python).
type BudgetError struct {
	// Msg is the full multi-line message, identical to Python's str(error).
	Msg string
	// Mode, TaskID and K identify the ledger that failed.
	Mode   string
	TaskID string
	K      int
	// R and P are the recorded counts; WantR and WantP the expected ones.
	R, P         int
	WantR, WantP int
	// Rollouts and Sessions are the recorded labels, in order.
	Rollouts []string
	Sessions []string
	// Duplicates are the labels repeated within one kind, sorted.
	Duplicates []string
}

// Error returns the full multi-line message, matching Python's str(error).
func (e *BudgetError) Error() string { return e.Msg }

// Entry is one recorded spend: a rollout or a session. Mirrors ledger.Entry.
type Entry struct {
	// Kind is "rollout" or "session".
	Kind string
	// Label is the run or stage label.
	Label string
	// USD is the cost of the entry.
	USD float64
	// Cached reports whether the result came from a cache.
	Cached bool
	// Attempts is the invocation count (1 for rollouts and by default for
	// sessions).
	Attempts int
}

// Ledger is everything one mode spent on one task, recorded as it happens.
// Mirrors ledger.Ledger.
type Ledger struct {
	// Mode is the on-disk recursion mode token ("agg" or "seq").
	Mode string
	// TaskID is the task the mode ran.
	TaskID string
	// K is the recursion width/depth parameter.
	K int
	// Entries are the recorded spends, in the order they were recorded.
	Entries []Entry
}

// Rollout records one rollout. It mirrors ledger.Ledger.rollout(label, usd=0.0,
// cached=False); the entry's Attempts is 1, as with Python's Entry default.
func (l *Ledger) Rollout(label string, usd float64, cached bool) {
	l.Entries = append(l.Entries, Entry{Kind: "rollout", Label: label, USD: usd, Cached: cached, Attempts: 1})
}

// Session records one improvement-stage session. It mirrors
// ledger.Ledger.session(label, usd=0.0, cached=False, attempts=1).
func (l *Ledger) Session(label string, usd float64, cached bool, attempts int) {
	l.Entries = append(l.Entries, Entry{Kind: "session", Label: label, USD: usd, Cached: cached, Attempts: attempts})
}

// R returns the number of recorded rollouts.
func (l *Ledger) R() int {
	n := 0
	for _, e := range l.Entries {
		if e.Kind == "rollout" {
			n++
		}
	}
	return n
}

// P returns the number of recorded sessions.
func (l *Ledger) P() int {
	n := 0
	for _, e := range l.Entries {
		if e.Kind == "session" {
			n++
		}
	}
	return n
}

// USD returns the total recorded cost, rounded to 6 decimals like Python's
// round(sum(...), 6).
func (l *Ledger) USD() float64 {
	return round6(sumUSD(l.Entries, ""))
}

// RolloutUSD returns the recorded rollout cost, rounded to 6 decimals.
func (l *Ledger) RolloutUSD() float64 {
	return round6(sumUSD(l.Entries, "rollout"))
}

// SessionUSD returns the recorded session cost, rounded to 6 decimals.
func (l *Ledger) SessionUSD() float64 {
	return round6(sumUSD(l.Entries, "session"))
}

// Labels returns the labels of the entries of the given kind, in recorded
// order. The result is never nil, so it encodes as a JSON array.
func (l *Ledger) Labels(kind string) []string {
	out := make([]string, 0)
	for _, e := range l.Entries {
		if e.Kind == kind {
			out = append(out, e.Label)
		}
	}
	return out
}

// AssertIdentity returns a *BudgetError unless the recorded entries show
// exactly R=4k and P=3k with no duplicate label. Duplicates are checked before
// the counts, because a duplicate can satisfy them.
//
// The error message has the same shape as Python's:
//
//	<mode>-<k> <task_id>: R=<r> (want <want_r>), P=<p> (want <want_p>)
//	  rollouts: <labels or (none)>
//	  sessions: <labels or (none)>
//	  DUPLICATE labels: <python list repr> -- a repeated label means ...
func (l *Ledger) AssertIdentity() error {
	wantR, wantP := ExpectedRollouts(l.K), ExpectedSessions(l.K)
	rl, sl := l.Labels("rollout"), l.Labels("session")
	dupes := duplicates(rl, sl)
	r, p := l.R(), l.P()
	if len(dupes) == 0 && r == wantR && p == wantP {
		return nil
	}
	detail := []string{
		fmt.Sprintf("%s-%d %s: R=%d (want %d), P=%d (want %d)", l.Mode, l.K, l.TaskID, r, wantR, p, wantP),
		"  rollouts: " + joinOrNone(rl),
		"  sessions: " + joinOrNone(sl),
	}
	if len(dupes) > 0 {
		detail = append(detail, fmt.Sprintf(
			"  DUPLICATE labels: %s -- a repeated label means two stages wrote the same run id and one silently overwrote the other, so a candidate the ledger counts was never actually produced",
			pyListRepr(dupes),
		))
	}
	return &BudgetError{
		Msg:        strings.Join(detail, "\n"),
		Mode:       l.Mode,
		TaskID:     l.TaskID,
		K:          l.K,
		R:          r,
		P:          p,
		WantR:      wantR,
		WantP:      wantP,
		Rollouts:   rl,
		Sessions:   sl,
		Duplicates: dupes,
	}
}

// ToDict returns the ledger as a map with the same keys Python's
// Ledger.to_dict() produces: mode, task_id, k, R, expected_R, P,
// session_attempts, expected_P, usd, rollout_usd, session_usd, rollouts,
// sessions.
//
// Counts are int and costs are float64. Python returns int 0 for an empty
// ledger's costs (round(0, 6) on the int sum) and float 0.0 once any entry
// exists; Go has only float64 here, so an empty ledger's costs are float64(0)
// (which encoding/json renders as 0, matching Python's int case).
func (l *Ledger) ToDict() map[string]any {
	attempts := 0
	for _, e := range l.Entries {
		if e.Kind == "session" {
			attempts += e.Attempts
		}
	}
	return map[string]any{
		"mode":             l.Mode,
		"task_id":          l.TaskID,
		"k":                l.K,
		"R":                l.R(),
		"expected_R":       ExpectedRollouts(l.K),
		"P":                l.P(),
		"session_attempts": attempts,
		"expected_P":       ExpectedSessions(l.K),
		"usd":              l.USD(),
		"rollout_usd":      l.RolloutUSD(),
		"session_usd":      l.SessionUSD(),
		"rollouts":         l.Labels("rollout"),
		"sessions":         l.Labels("session"),
	}
}

// duplicates returns the labels repeated within rollouts or within sessions,
// sorted. A label appearing once in each kind is not a duplicate, matching
// Python's per-kind count.
func duplicates(rollouts, sessions []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, labels := range [][]string{rollouts, sessions} {
		counts := map[string]int{}
		for _, label := range labels {
			counts[label]++
		}
		for label, n := range counts {
			if n > 1 && !seen[label] {
				seen[label] = true
				out = append(out, label)
			}
		}
	}
	sort.Strings(out)
	return out
}

// joinOrNone joins labels with ", " or returns "(none)" when there are none.
func joinOrNone(labels []string) string {
	if len(labels) == 0 {
		return "(none)"
	}
	return strings.Join(labels, ", ")
}

// sumUSD sums the USD of the entries of the given kind ("" means all), using
// CPython 3.12+'s Neumaier compensated summation so the result matches
// Python's sum() bit for bit.
func sumUSD(entries []Entry, kind string) float64 {
	acc := compensatedSum{hi: 0}
	for _, e := range entries {
		if kind != "" && e.Kind != kind {
			continue
		}
		acc = csAdd(acc, e.USD)
	}
	return csToDouble(acc)
}

// compensatedSum is CPython's CompensatedSum: a high-order running sum and a
// low-order compensation for lost bits.
type compensatedSum struct {
	hi float64
	lo float64
}

// csAdd is CPython's cs_add (Neumaier summation).
func csAdd(total compensatedSum, x float64) compensatedSum {
	t := total.hi + x
	if math.Abs(total.hi) >= math.Abs(x) {
		total.lo += (total.hi - t) + x
	} else {
		total.lo += (x - t) + total.hi
	}
	return compensatedSum{hi: t, lo: total.lo}
}

// csToDouble is CPython's cs_to_double: add the compensation only when it is
// finite and non-zero, so an infinite or overflowed sum is not turned into NaN.
func csToDouble(total compensatedSum) float64 {
	if total.lo != 0 && !math.IsInf(total.lo, 0) && !math.IsNaN(total.lo) {
		return total.hi + total.lo
	}
	return total.hi
}

// round6 rounds x to six decimal places the way Python's round(x, 6) does:
// the exact binary value is rounded to six decimals with round-half-even, then
// re-parsed to the nearest double. Non-finite values are returned unchanged.
func round6(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	r, err := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 6, 64), 64)
	if err != nil {
		return x
	}
	return r
}

// pyListRepr renders a string slice the way Python's repr() renders a list of
// strings: ['a', 'b'], with Python's string repr quoting and escaping.
func pyListRepr(items []string) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, s := range items {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(pyStrRepr(s))
	}
	b.WriteByte(']')
	return b.String()
}

// pyStrRepr renders a string the way Python's repr() does: single quotes
// unless the string contains a single quote and no double quote; backslash,
// quote and control characters escaped; printable non-ASCII kept as-is.
func pyStrRepr(s string) string {
	quote := byte('\'')
	if strings.ContainsRune(s, '\'') && !strings.ContainsRune(s, '"') {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, r := range s {
		switch {
		case r == rune(quote) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	b.WriteByte(quote)
	return b.String()
}
