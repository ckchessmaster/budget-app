package account

import (
	"testing"
	"time"
)

func TestParseCutoverDate(t *testing.T) {
	if got, err := ParseCutoverDate(nil); err != nil || got != nil {
		t.Fatalf("nil input: got (%v, %v), want (nil, nil)", got, err)
	}
	empty := "  "
	if got, err := ParseCutoverDate(&empty); err != nil || got != nil {
		t.Fatalf("empty input: got (%v, %v), want (nil, nil)", got, err)
	}
	valid := "2026-11-10"
	got, err := ParseCutoverDate(&valid)
	if err != nil {
		t.Fatalf("valid input error: %v", err)
	}
	want := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	if got == nil || !got.Equal(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	invalid := "11/10/2026"
	if _, err := ParseCutoverDate(&invalid); err != ErrInvalidCutoverDate {
		t.Fatalf("invalid input: got err=%v, want %v", err, ErrInvalidCutoverDate)
	}
}
