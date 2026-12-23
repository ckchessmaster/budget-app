package fuzzy

import (
	"math"
	"strings"
	"unicode/utf8"
)

// LevenshteinDistance computes the edit distance between two strings in runes.
func LevenshteinDistance(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}

	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}

	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			minVal := del
			if ins < minVal {
				minVal = ins
			}
			if sub < minVal {
				minVal = sub
			}
			curr[j] = minVal
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

// Similarity returns a normalized similarity score in [0.0, 1.0].
func Similarity(a, b string) float64 {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" && nb == "" {
		return 1.0
	}
	maxLen := utf8.RuneCountInString(na)
	if lenB := utf8.RuneCountInString(nb); lenB > maxLen {
		maxLen = lenB
	}
	if maxLen == 0 {
		return 1.0
	}
	dist := LevenshteinDistance(na, nb)
	return 1.0 - float64(dist)/float64(maxLen)
}

// SimilarityAtLeast returns the normalized similarity between a and b only when it is
// at least minSim; otherwise it returns 0. Accept/reject always agrees with
// Similarity(a, b) >= minSim, and accepted pairs get the exact same float64, so it is
// a drop-in fast path for thresholded callers.
//
// Two early exits make it cheap to score one string against thousands of candidates:
//   - the length-difference bound rejects pairs whose best possible similarity is
//     already below the threshold, with no DP work at all;
//   - the DP aborts as soon as the row minimum proves the final edit distance cannot
//     reach maxAllowedDist.
func SimilarityAtLeast(a, b string, minSim float64) float64 {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" && nb == "" {
		if 1.0 >= minSim {
			return 1.0
		}
		return 0
	}
	ra := []rune(na)
	rb := []rune(nb)
	la, lb := len(ra), len(rb)
	if la == 0 || lb == 0 {
		// One side empty: the distance is the other side's length, so the similarity
		// is 0 — which is also what a below-threshold pair returns.
		return 0
	}

	maxLen := la
	if lb > maxLen {
		maxLen = lb
	}

	// Edit distance is at least the length difference, so the best-case similarity
	// is 1 - |la-lb|/maxLen. Evaluate that best case with the exact expression the
	// final check uses: float64 division and subtraction are monotonic in the
	// distance, so if the best case falls below the threshold no distance can reach
	// it, and if it does not, the exact DP plus final check decide. Comparing a
	// rearranged bound like absDiff > (1-minSim)*maxLen instead would falsely reject
	// exact-boundary pairs to float64 rounding (e.g. ("abcde", "abcd") at 0.8,
	// where (1.0-0.8)*5 computes 0.9999999999999999 < 1).
	absDiff := la - lb
	if absDiff < 0 {
		absDiff = -absDiff
	}
	if 1.0-float64(absDiff)/float64(maxLen) < minSim {
		return 0
	}

	// Largest distance that can still yield similarity >= minSim. The epsilon absorbs
	// float representation error in the bound; the final similarity check re-validates
	// the exact comparison, so a slightly generous maxDist can only cost a few extra
	// DP cells, never correctness.
	maxDist := int(math.Floor((1.0-minSim)*float64(maxLen) + 1e-9))

	// One allocation backs both DP rows.
	buf := make([]int, 2*(lb+1))
	prev := buf[:lb+1]
	curr := buf[lb+1:]
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		rowMin := i
		ri := ra[i-1]
		for j := 1; j <= lb; j++ {
			cost := 1
			if ri == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			minVal := del
			if ins < minVal {
				minVal = ins
			}
			if sub < minVal {
				minVal = sub
			}
			curr[j] = minVal
			if minVal < rowMin {
				rowMin = minVal
			}
		}
		// Adjacent rows differ by at most 1 in any column, so the final distance is
		// bounded below by rowMin - (la - i). Once that exceeds maxDist the threshold
		// is unreachable and the DP can stop.
		if rowMin-(la-i) > maxDist {
			return 0
		}
		prev, curr = curr, prev
	}

	dist := prev[lb]
	sim := 1.0 - float64(dist)/float64(maxLen)
	if sim >= minSim {
		return sim
	}
	return 0
}
