package tree

import (
	"fmt"
	"strconv"
	"strings"
)

// This file implements the subset of Python's json.loads that CheckHooks needs,
// reproducing CPython's error messages and positions ("Expecting value: line 1
// column 1 (char 0)") so the retry feedback a model sees is the same text the
// Python original produces. It follows Modules/_json.c: the same grammar
// (including NaN/Infinity), the same error strings, and the same character
// offsets (code points, not bytes).
//
// One deviation: a lone UTF-16 surrogate produced by a "\uD800" escape is kept
// as U+FFFD, because a Go string cannot hold a surrogate code point.

// jkind is the JSON value kind.
type jkind int

const (
	jNull jkind = iota
	jBool
	jNumber
	jString
	jArray
	jObject
)

// jval is one decoded JSON value.
type jval struct {
	kind jkind
	b    bool
	num  float64
	str  string
	arr  []jval
	obj  *jobj
}

// jobj is a JSON object that keeps Python dict insertion order: a duplicate key
// keeps its first position and takes the last value.
type jobj struct {
	keys []string
	vals map[string]jval
}

// newJObj returns an empty ordered object.
func newJObj() *jobj {
	return &jobj{vals: map[string]jval{}}
}

// set inserts or replaces a key, keeping the first insertion position.
func (o *jobj) set(k string, v jval) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

// get returns the value for a key and whether it is present.
func (o *jobj) get(k string) (jval, bool) {
	v, ok := o.vals[k]
	return v, ok
}

// jsonErr is a Python json.JSONDecodeError: a message and a code-point offset.
type jsonErr struct {
	msg string
	pos int
	doc []rune
}

// Error formats the error exactly as Python's JSONDecodeError does.
func (e *jsonErr) Error() string {
	lineno := 1
	for i := 0; i < e.pos && i < len(e.doc); i++ {
		if e.doc[i] == '\n' {
			lineno++
		}
	}
	colno := e.pos + 1
	for i := e.pos - 1; i >= 0 && i < len(e.doc); i-- {
		if e.doc[i] == '\n' {
			colno = e.pos - i
			break
		}
	}
	return fmt.Sprintf("%s: line %d column %d (char %d)", e.msg, lineno, colno, e.pos)
}

// stopIter is CPython's internal StopIteration(idx), converted to an "Expecting
// value" error at the top of the scan.
type stopIter struct{ idx int }

// Error makes stopIter an error.
func (s *stopIter) Error() string { return "Expecting value" }

// jparser scans a JSON document held as code points.
type jparser struct {
	r []rune
}

// pyJSONLoads parses src like Python's json.loads and returns the value or a
// *jsonErr whose Error() text matches CPython's.
func pyJSONLoads(src string) (jval, error) {
	r := []rune(src)
	if len(r) > 0 && r[0] == '\ufeff' {
		return jval{}, &jsonErr{"Unexpected UTF-8 BOM (decode using utf-8-sig)", 0, r}
	}
	p := &jparser{r: r}
	idx := p.skipWS(0)
	v, end, err := p.scanOnce(idx)
	if err != nil {
		return jval{}, p.convert(err)
	}
	end = p.skipWS(end)
	if end != len(r) {
		return jval{}, &jsonErr{"Extra data", end, r}
	}
	return v, nil
}

// convert turns a stopIter into the "Expecting value" error Python reports.
func (p *jparser) convert(err error) error {
	if si, ok := err.(*stopIter); ok {
		return &jsonErr{"Expecting value", si.idx, p.r}
	}
	return err
}

// errAt builds a JSON error at a code-point offset.
func (p *jparser) errAt(msg string, pos int) error {
	return &jsonErr{msg, pos, p.r}
}

// isJSONWS reports whether r is JSON whitespace: space, tab, newline, return.
func isJSONWS(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

// skipWS returns the first index at or after i that is not JSON whitespace.
func (p *jparser) skipWS(i int) int {
	for i < len(p.r) && isJSONWS(p.r[i]) {
		i++
	}
	return i
}

// hasPrefix reports whether the code points at idx start with lit.
func (p *jparser) hasPrefix(idx int, lit string) bool {
	if idx+len(lit) > len(p.r) {
		return false
	}
	for i := 0; i < len(lit); i++ {
		if p.r[idx+i] != rune(lit[i]) {
			return false
		}
	}
	return true
}

// scanOnce scans one JSON value starting at idx, returning the value and the
// index just past it.
func (p *jparser) scanOnce(idx int) (jval, int, error) {
	if idx >= len(p.r) {
		return jval{}, 0, &stopIter{idx}
	}
	c := p.r[idx]
	switch {
	case c == '"':
		s, end, err := p.scanString(idx + 1)
		if err != nil {
			return jval{}, 0, err
		}
		return jval{kind: jString, str: s}, end, nil
	case c == '{':
		return p.parseObject(idx + 1)
	case c == '[':
		return p.parseArray(idx + 1)
	case c == 'n' && p.hasPrefix(idx, "null"):
		return jval{kind: jNull}, idx + 4, nil
	case c == 't' && p.hasPrefix(idx, "true"):
		return jval{kind: jBool, b: true}, idx + 4, nil
	case c == 'f' && p.hasPrefix(idx, "false"):
		return jval{kind: jBool, b: false}, idx + 5, nil
	}
	if end, ok := p.matchNumber(idx); ok {
		num, _ := strconv.ParseFloat(string(p.r[idx:end]), 64)
		return jval{kind: jNumber, num: num}, end, nil
	}
	if c == 'N' && p.hasPrefix(idx, "NaN") {
		return jval{kind: jNumber, num: nan()}, idx + 3, nil
	}
	if c == 'I' && p.hasPrefix(idx, "Infinity") {
		return jval{kind: jNumber, num: inf(1)}, idx + 8, nil
	}
	if c == '-' && p.hasPrefix(idx, "-Infinity") {
		return jval{kind: jNumber, num: inf(-1)}, idx + 9, nil
	}
	return jval{}, 0, &stopIter{idx}
}

// matchNumber matches Python's NUMBER_RE at idx:
// (-?(?:0|[1-9][0-9]*))(\.[0-9]+)?([eE][-+]?[0-9]+)?
func (p *jparser) matchNumber(idx int) (int, bool) {
	r := p.r
	j := idx
	isDigit := func(k int) bool { return k < len(r) && r[k] >= '0' && r[k] <= '9' }
	if j < len(r) && r[j] == '-' {
		j++
	}
	switch {
	case j < len(r) && r[j] == '0':
		j++
	case j < len(r) && r[j] >= '1' && r[j] <= '9':
		j++
		for isDigit(j) {
			j++
		}
	default:
		return 0, false
	}
	if j+1 < len(r) && r[j] == '.' && isDigit(j+1) {
		j += 2
		for isDigit(j) {
			j++
		}
	}
	if j < len(r) && (r[j] == 'e' || r[j] == 'E') {
		k := j + 1
		if k < len(r) && (r[k] == '+' || r[k] == '-') {
			k++
		}
		if isDigit(k) {
			k++
			for isDigit(k) {
				k++
			}
			j = k
		}
	}
	return j, true
}

// hexVal returns the value of a hex digit, or -1.
func hexVal(r rune) rune {
	switch {
	case r >= '0' && r <= '9':
		return r - '0'
	case r >= 'a' && r <= 'f':
		return r - 'a' + 10
	case r >= 'A' && r <= 'F':
		return r - 'A' + 10
	}
	return -1
}

// scanString scans a JSON string whose opening quote is at end-1, returning the
// decoded text and the index just past the closing quote.
func (p *jparser) scanString(end int) (string, int, error) {
	r := p.r
	begin := end - 1
	var b strings.Builder
	for {
		next := end
		var c rune
		for ; next < len(r); next++ {
			d := r[next]
			if d == '"' || d == '\\' {
				c = d
				break
			}
			if d <= 0x1f {
				return "", 0, p.errAt("Invalid control character at", next)
			}
		}
		if c == '"' {
			b.WriteString(string(r[end:next]))
			return b.String(), next + 1, nil
		}
		if c != '\\' {
			return "", 0, p.errAt("Unterminated string starting at", begin)
		}
		b.WriteString(string(r[end:next]))
		next++
		if next == len(r) {
			return "", 0, p.errAt("Unterminated string starting at", begin)
		}
		ch := r[next]
		if ch != 'u' {
			end = next + 1
			switch ch {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case '/':
				b.WriteByte('/')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				return "", 0, p.errAt(`Invalid \escape`, end-2)
			}
			continue
		}
		next++
		end = next + 4
		if end >= len(r) {
			return "", 0, p.errAt(`Invalid \uXXXX escape`, next-1)
		}
		var cp rune
		for ; next < end; next++ {
			d := hexVal(r[next])
			if d < 0 {
				return "", 0, p.errAt(`Invalid \uXXXX escape`, end-5)
			}
			cp = cp<<4 | d
		}
		if cp >= 0xd800 && cp <= 0xdbff && end+6 < len(r) && r[next] == '\\' && r[next+1] == 'u' {
			next += 2
			end += 6
			var cp2 rune
			for ; next < end; next++ {
				d := hexVal(r[next])
				if d < 0 {
					return "", 0, p.errAt(`Invalid \uXXXX escape`, end-5)
				}
				cp2 = cp2<<4 | d
			}
			if cp2 >= 0xdc00 && cp2 <= 0xdfff {
				cp = 0x10000 + ((cp - 0xd800) << 10) + (cp2 - 0xdc00)
			} else {
				end -= 6
			}
		}
		if cp >= 0xd800 && cp <= 0xdfff {
			cp = 0xfffd
		}
		b.WriteRune(cp)
	}
}

// parseObject parses a JSON object whose opening brace is at idx-1.
func (p *jparser) parseObject(idx int) (jval, int, error) {
	r := p.r
	endIdx := len(r) - 1
	obj := newJObj()
	idx = p.skipWS(idx)
	if idx > endIdx || r[idx] != '}' {
		for {
			if idx > endIdx || r[idx] != '"' {
				return jval{}, 0, p.errAt("Expecting property name enclosed in double quotes", idx)
			}
			key, next, err := p.scanString(idx + 1)
			if err != nil {
				return jval{}, 0, err
			}
			idx = next
			idx = p.skipWS(idx)
			if idx > endIdx || r[idx] != ':' {
				return jval{}, 0, p.errAt("Expecting ':' delimiter", idx)
			}
			idx++
			idx = p.skipWS(idx)
			val, next, err := p.scanOnce(idx)
			if err != nil {
				return jval{}, 0, p.convert(err)
			}
			idx = next
			obj.set(key, val)
			idx = p.skipWS(idx)
			if idx <= endIdx && r[idx] == '}' {
				idx++
				break
			}
			if idx > endIdx || r[idx] != ',' {
				return jval{}, 0, p.errAt("Expecting ',' delimiter", idx)
			}
			commaIdx := idx
			idx++
			idx = p.skipWS(idx)
			if idx <= endIdx && r[idx] == '}' {
				return jval{}, 0, p.errAt("Illegal trailing comma before end of object", commaIdx)
			}
		}
	} else {
		idx++
	}
	return jval{kind: jObject, obj: obj}, idx, nil
}

// parseArray parses a JSON array whose opening bracket is at idx-1.
func (p *jparser) parseArray(idx int) (jval, int, error) {
	r := p.r
	out := []jval{}
	idx = p.skipWS(idx)
	if idx < len(r) && r[idx] == ']' {
		return jval{kind: jArray, arr: out}, idx + 1, nil
	}
	for {
		val, next, err := p.scanOnce(idx)
		if err != nil {
			return jval{}, 0, p.convert(err)
		}
		idx = next
		out = append(out, val)
		idx = p.skipWS(idx)
		if idx < len(r) && r[idx] == ']' {
			idx++
			break
		}
		if idx >= len(r) || r[idx] != ',' {
			return jval{}, 0, p.errAt("Expecting ',' delimiter", idx)
		}
		commaIdx := idx
		idx++
		nextchar := rune(',')
		if idx < len(r) {
			if isJSONWS(r[idx]) {
				idx++
				if idx < len(r) && isJSONWS(r[idx]) {
					idx = p.skipWS(idx + 1)
				}
				if idx < len(r) {
					nextchar = r[idx]
				}
			} else {
				nextchar = r[idx]
			}
		}
		if nextchar == ']' {
			return jval{}, 0, p.errAt("Illegal trailing comma before end of array", commaIdx)
		}
	}
	return jval{kind: jArray, arr: out}, idx, nil
}
