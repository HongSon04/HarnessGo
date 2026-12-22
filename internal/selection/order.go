package selection

// OrderGradedFirst is order_graded_first: graded items first, in their
// original relative order; nothing is discarded.
func OrderGradedFirst[T any](items []T, graded func(T) bool) []T {
	out := append([]T(nil), items...)
	// stable partition: graded first
	var first, rest []T
	for _, it := range out {
		if graded(it) {
			first = append(first, it)
		} else {
			rest = append(rest, it)
		}
	}
	return append(first, rest...)
}
