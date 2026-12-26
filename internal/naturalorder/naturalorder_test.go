package naturalorder

import "testing"

// A page cursor skips or repeats names when three of them compare in a circle.
func TestCompareIsAnOrder(t *testing.T) {
	names := []string{"", " a", "2", "007", "\u0663", "100", "a", "B", "b 2", "b 10"}
	for i, a := range names {
		for j, b := range names {
			if got := Compare(a, b); (got < 0) != (i < j) || (got > 0) != (i > j) {
				t.Errorf("Compare(%q, %q) = %d", a, b, got)
			}
		}
	}
}
