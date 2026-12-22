package schedule

import (
	"reflect"
	"testing"
)

func TestStreamOrderSeededMatchesPython(t *testing.T) {
	// Python: random.Random("7:__domains__").shuffle(["a","b","c"]) -> ['c','b','a']
	byDomain := map[string][]string{"a": {"t1"}, "b": {"t2"}, "c": {"t3"}}
	seed := 7
	stream, err := StreamOrder(byDomain, &seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range stream {
		got = append(got, p.Domain)
	}
	want := []string{"c", "b", "a"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("domain order = %v, want %v", got, want)
	}
}
