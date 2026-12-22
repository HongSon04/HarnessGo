package selection

// ShuffleWithStringSeed shuffles items in place using CPython's
// random.Random(str).shuffle, so the seeded stream order matches the Python
// original exactly.
func ShuffleWithStringSeed(items []string, seedKey string) {
	r := newPyRandomString(seedKey)
	r.Shuffle(items)
}
