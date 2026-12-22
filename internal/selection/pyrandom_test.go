package selection

import "testing"

func TestAssignIDsMatchesPython(t *testing.T) {
	// Python: int(hashlib.sha1(b"t1|2|agg").hexdigest()[:12], 16) then
	// random.Random(seed).shuffle(sorted(labels)) -> ['agg1', 'agg2', 'base1']
	got := AssignIDs([]string{"agg1", "agg2", "base1"}, "t1", 2, "agg")
	if got["A"] != "agg1" || got["B"] != "agg2" || got["C"] != "base1" {
		t.Fatalf("AssignIDs mismatch: %v", got)
	}
}

func TestPyRandomStringSeed(t *testing.T) {
	// Python 3.14: random.Random("7:__domains__").shuffle(["a","b","c"]) -> ["c","b","a"]
	r := newPyRandomString("7:__domains__")
	items := []string{"a", "b", "c"}
	r.Shuffle(items)
	want := []string{"c", "b", "a"}
	for i := range want {
		if items[i] != want[i] {
			t.Fatalf("string seed shuffle = %v, want %v", items, want)
		}
	}
}

func TestPyRandomStringSeedTen(t *testing.T) {
	// Python 3.14: random.Random("7:__domains__").shuffle(list("abcdefghij"))
	// -> ["j","b","h","f","i","c","d","g","e","a"]
	r := newPyRandomString("7:__domains__")
	items := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}
	r.Shuffle(items)
	want := []string{"j", "b", "h", "f", "i", "c", "d", "g", "e", "a"}
	for i := range want {
		if items[i] != want[i] {
			t.Fatalf("string seed 10-item shuffle = %v, want %v", items, want)
		}
	}
}
