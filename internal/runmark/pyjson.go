package runmark

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// encodeMarkerJSON renders a marker payload exactly as Python's
// json.dumps(payload, indent=2, sort_keys=True) does: keys sorted, two-space
// indentation, ", " / ": " separators, ensure_ascii escaping, and Python's
// shortest-round-trip float repr. The only difference is the line ending: "\n"
// here, where Python's text-mode write produced "\r\n" on Windows.
func encodeMarkerJSON(v any) []byte {
	var b strings.Builder
	writePyJSON(&b, v, 0)
	return []byte(b.String())
}

// writePyJSON appends v to b at the given nesting depth.
func writePyJSON(b *strings.Builder, v any, depth int) {
	if v == nil {
		b.WriteString("null")
		return
	}
	switch x := v.(type) {
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writePyJSONString(b, x)
	case float64:
		b.WriteString(pyFloatJSON(x))
	case float32:
		b.WriteString(pyFloatJSON(float64(x)))
	case int:
		b.WriteString(strconv.Itoa(x))
	case int8:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int16:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int32:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case uint:
		b.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint8:
		b.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint16:
		b.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint32:
		b.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint64:
		b.WriteString(strconv.FormatUint(x, 10))
	case json.Number:
		b.WriteString(string(x))
	case map[string]any:
		writePyJSONMap(b, x, depth)
	case []any:
		writePyJSONList(b, x, depth)
	default:
		writePyJSONReflect(b, v, depth)
	}
}

// writePyJSONMap writes a string-keyed map with sorted keys.
func writePyJSONMap(b *strings.Builder, m map[string]any, depth int) {
	if len(m) == 0 {
		b.WriteString("{}")
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b.WriteString("{\n")
	for i, k := range keys {
		writeIndent(b, depth+1)
		writePyJSONString(b, k)
		b.WriteString(": ")
		writePyJSON(b, m[k], depth+1)
		if i < len(keys)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	writeIndent(b, depth)
	b.WriteByte('}')
}

// writePyJSONList writes a slice of any values.
func writePyJSONList(b *strings.Builder, xs []any, depth int) {
	if len(xs) == 0 {
		b.WriteString("[]")
		return
	}
	b.WriteString("[\n")
	for i, x := range xs {
		writeIndent(b, depth+1)
		writePyJSON(b, x, depth+1)
		if i < len(xs)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	writeIndent(b, depth)
	b.WriteByte(']')
}

// writePyJSONReflect handles the remaining map and slice types (for example
// []string or map[string]string) that callers may put in Extra.
func writePyJSONReflect(b *strings.Builder, v any, depth int) {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			b.WriteString("null")
			return
		}
		m := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			m[iter.Key().String()] = iter.Value().Interface()
		}
		writePyJSONMap(b, m, depth)
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			b.WriteString("null")
			return
		}
		xs := make([]any, rv.Len())
		for i := range xs {
			xs[i] = rv.Index(i).Interface()
		}
		writePyJSONList(b, xs, depth)
	case reflect.Pointer, reflect.Interface:
		if rv.IsNil() {
			b.WriteString("null")
			return
		}
		writePyJSON(b, rv.Elem().Interface(), depth)
	default:
		b.WriteString("null")
	}
}

// writeIndent writes depth levels of two-space indentation.
func writeIndent(b *strings.Builder, depth int) {
	for i := 0; i < depth; i++ {
		b.WriteString("  ")
	}
}

// writePyJSONString writes a JSON string literal the way Python's json module
// does with ensure_ascii=True: quote, backslash and the short control escapes
// are used, every other character outside printable ASCII (0x20..0x7e) is
// written as a lowercase \uXXXX escape, and code points above the BMP become a
// UTF-16 surrogate pair.
func writePyJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			switch {
			case r >= 0x20 && r <= 0x7e:
				b.WriteRune(r)
			case r <= 0xffff:
				writeUnicodeEscape(b, r)
			default:
				r -= 0x10000
				writeUnicodeEscape(b, 0xd800+(r>>10))
				writeUnicodeEscape(b, 0xdc00+(r&0x3ff))
			}
		}
	}
	b.WriteByte('"')
}

// writeUnicodeEscape writes \uXXXX with lowercase hex digits.
func writeUnicodeEscape(b *strings.Builder, r rune) {
	const hexDigits = "0123456789abcdef"
	b.WriteString(`\u`)
	b.WriteByte(hexDigits[(r>>12)&0xf])
	b.WriteByte(hexDigits[(r>>8)&0xf])
	b.WriteByte(hexDigits[(r>>4)&0xf])
	b.WriteByte(hexDigits[r&0xf])
}

// decodePyJSON decodes a JSON object the way Python's json.loads does for the
// scalar types that appear in markers: a number written without a fraction or
// exponent becomes an int64 (when it fits), anything else becomes a float64.
// encoding/json would make every number a float64, which would turn Python's
// "marker version 2 != 1" into "marker version 2.0 != 1".
func decodePyJSON(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, &json.UnmarshalTypeError{Value: "non-object", Type: reflect.TypeOf(map[string]any(nil))}
	}
	return normalizePyNumbers(obj).(map[string]any), nil
}

// normalizePyNumbers walks a decoded JSON value and converts json.Number
// values to int64 (integer literals that fit) or float64.
func normalizePyNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		s := string(x)
		if !strings.ContainsAny(s, ".eE") {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				return n
			}
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return s
	case map[string]any:
		for k, val := range x {
			x[k] = normalizePyNumbers(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = normalizePyNumbers(val)
		}
		return x
	default:
		return v
	}
}

// pyFloatJSON formats a float for the JSON encoder. Python's json module
// writes NaN, Infinity and -Infinity for non-finite values by default.
func pyFloatJSON(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return pyFloatRepr(f)
}

// pyFloatRepr formats a finite float exactly as Python's repr()/str() does:
// the shortest string that round-trips, in fixed notation when the decimal
// exponent is in [-4, 15] and scientific notation otherwise, with a trailing
// ".0" on integral fixed values and a signed, at-least-two-digit exponent.
func pyFloatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	neg := math.Signbit(f)
	if f == 0 {
		if neg {
			return "-0.0"
		}
		return "0.0"
	}
	// Shortest round-trip digits in scientific form: "d.dddde±XX".
	sci := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	ePos := strings.IndexByte(sci, 'e')
	mant := sci[:ePos]
	exp, _ := strconv.Atoi(sci[ePos+1:])
	digits := strings.Replace(mant, ".", "", 1)

	var out string
	if exp < -4 || exp >= 16 {
		// Scientific: one digit before the point, only if there are more.
		if len(digits) > 1 {
			out = digits[:1] + "." + digits[1:]
		} else {
			out = digits
		}
		sign := "+"
		e := exp
		if e < 0 {
			sign = "-"
			e = -e
		}
		es := strconv.Itoa(e)
		if len(es) < 2 {
			es = "0" + es
		}
		out += "e" + sign + es
	} else {
		// Fixed notation.
		var intPart, fracPart string
		if exp >= 0 {
			if len(digits) > exp+1 {
				intPart = digits[:exp+1]
				fracPart = digits[exp+1:]
			} else {
				intPart = digits + strings.Repeat("0", exp+1-len(digits))
				fracPart = "0"
			}
		} else {
			intPart = "0"
			fracPart = strings.Repeat("0", -exp-1) + digits
		}
		out = intPart + "." + fracPart
	}
	if neg {
		return "-" + out
	}
	return out
}
