package judge

import (
	"encoding/json"
	"testing"
)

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
