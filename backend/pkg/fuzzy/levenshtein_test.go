package fuzzy

import (
	"math"
	"testing"
)

func TestLevenshteinAndSimilarity(t *testing.T) {
	if d := LevenshteinDistance("kitten", "sitting"); d != 3 {
		t.Fatalf("LevenshteinDistance(kitten, sitting) = %d, want 3", d)
	}
	if s := Similarity("Burger Bar", "BURGER BAR"); s != 1.0 {
		t.Fatalf("Similarity = %f, want 1.0", s)
	}
	if s := Similarity("Burger Bar", "Target"); s >= 0.5 {
		t.Fatalf("expected low similarity, got %f", s)
	}
}

func TestSimilarityAtLeast(t *testing.T) {
	if got := SimilarityAtLeast("starbucks", "starbucks", 0.78); got != 1.0 {
		t.Fatalf("SimilarityAtLeast identical = %f, want 1.0", got)
	}
	if got := SimilarityAtLeast("Burger Bar", "BURGER BAR", 0.78); got != 1.0 {
		t.Fatalf("SimilarityAtLeast case-insensitive = %f, want 1.0", got)
	}
	if got := SimilarityAtLeast("", "", 0.78); got != 1.0 {
		t.Fatalf("SimilarityAtLeast both empty = %f, want 1.0", got)
	}
	if got := SimilarityAtLeast("", "x", 0.78); got != 0 {
		t.Fatalf("SimilarityAtLeast one empty = %f, want 0", got)
	}
	if got := SimilarityAtLeast("Burger Bar", "Target", 0.78); got != 0 {
		t.Fatalf("SimilarityAtLeast dissimilar = %f, want 0", got)
	}
	// Length-bound: edit distance >= |la-lb|, so these can never reach 0.78.
	if got := SimilarityAtLeast("starbucks", "sb", 0.78); got != 0 {
		t.Fatalf("SimilarityAtLeast length-bound = %f, want 0", got)
	}
	// A pair just above the threshold must return the exact Similarity value.
	sim := Similarity("starbuks", "starbucks") // one deletion: 1 - 1/9
	if sim < 0.78 {
		t.Fatalf("test fixture wrong: Similarity = %f, want >= 0.78", sim)
	}
	if got := SimilarityAtLeast("starbuks", "starbucks", 0.78); math.Abs(got-sim) > 1e-12 {
		t.Fatalf("SimilarityAtLeast = %f, want the exact Similarity %f", got, sim)
	}
	// A pair below the threshold must return 0.
	if simLow := Similarity("starbuckss", "starbucks"); simLow < 0.78 {
		if got := SimilarityAtLeast("starbuckss", "starbucks", 0.78); got != 0 {
			t.Fatalf("SimilarityAtLeast below threshold = %f, want 0", got)
		}
	}
	if got := SimilarityAtLeast("zzzzzzzzzzzzzz", "starbucks", 0.78); got != 0 {
		t.Fatalf("SimilarityAtLeast dissimilar = %f, want 0", got)
	}
}

// TestSimilarityAtLeastAgreesWithSimilarity checks the contract thresholded callers
// rely on: accept/reject always matches Similarity(a,b) >= minSim, and accepted pairs
// get the identical float64.
func TestSimilarityAtLeastAgreesWithSimilarity(t *testing.T) {
	pairs := []struct{ a, b string }{
		{"kitten", "sitting"},
		{"starbucks #412", "starbucks #419"},
		{"trader joe's #12", "trader joe's #21"},
		{"TARGET", "target coffee"},
		{"acme payroll direct dep", "acme payroll"},
		{"vet clinic", "veterinary hospital"},
		{"a", "aaaaaaaaaaaaaaaaaaaaaa"},
		{"aaaaaaaaaaaaaaaaaaaaaa", "a"},
		{"café müller", "cafe miller"},
		{"", ""},
		{"", "x"},
		{"x", ""},
		{"identical", "identical"},
		{"grocery store 1234", "grocery store 12345"},
		{"grocery store", "GROCERY STORE"},
	}
	thresholds := []float64{0.0, 0.25, 0.5, 0.78, 0.9, 0.99, 1.0}

	for _, p := range pairs {
		for _, minSim := range thresholds {
			want := Similarity(p.a, p.b)
			accepted := want >= minSim
			got := SimilarityAtLeast(p.a, p.b, minSim)
			if accepted {
				if math.Abs(got-want) > 1e-12 {
					t.Errorf("SimilarityAtLeast(%q, %q, %f) = %f, want exact Similarity %f", p.a, p.b, minSim, got, want)
				}
			} else if got != 0 {
				t.Errorf("SimilarityAtLeast(%q, %q, %f) = %f, want 0 (Similarity = %f)", p.a, p.b, minSim, got, want)
			}
		}
	}
}

// TestSimilarityAtLeastRandomAgreement stress-checks the agreement contract across
// random short strings around the 0.78 threshold used by merchant scoring.
func TestSimilarityAtLeastRandomAgreement(t *testing.T) {
	alphabet := []rune("abcsuxyz")
	rnd := uint64(0x9E3779B97F4A7C15)
	next := func(n int) int {
		rnd ^= rnd << 13
		rnd ^= rnd >> 7
		rnd ^= rnd << 17
		return int(rnd % uint64(n))
	}
	for i := 0; i < 20000; i++ {
		la, lb := next(12)+1, next(12)+1
		var ra, rb []rune
		for j := 0; j < la; j++ {
			ra = append(ra, alphabet[next(len(alphabet))])
		}
		for j := 0; j < lb; j++ {
			rb = append(rb, alphabet[next(len(alphabet))])
		}
		a, b := string(ra), string(rb)
		minSim := 0.78
		want := Similarity(a, b)
		got := SimilarityAtLeast(a, b, minSim)
		if want >= minSim {
			if math.Abs(got-want) > 1e-12 {
				t.Fatalf("SimilarityAtLeast(%q, %q) = %f, want %f", a, b, got, want)
			}
		} else if got != 0 {
			t.Fatalf("SimilarityAtLeast(%q, %q) = %f, want 0 (Similarity = %f)", a, b, got, want)
		}
	}
}
