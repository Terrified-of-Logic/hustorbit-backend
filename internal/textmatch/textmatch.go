// Package textmatch normalizes and compares the short labels used for course
// names, competition topics and profile interests.
package textmatch

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Normalize folds a label to its comparison form: NFKC, lower case, no spaces.
func Normalize(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(norm.NFKC.String(value)), ""))
}

// Dice scores two normalized labels from 0 to 1 with the longest common
// subsequence: 1 means the labels share every character in order.
func Dice(left, right []rune) float64 {
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	previous, current := make([]int, len(right)+1), make([]int, len(right)+1)
	for _, a := range left {
		for j, b := range right {
			if a == b {
				current[j+1] = previous[j] + 1
			} else {
				current[j+1] = max(previous[j+1], current[j])
			}
		}
		previous, current = current, previous
	}
	return 2 * float64(previous[len(right)]) / float64(len(left)+len(right))
}
