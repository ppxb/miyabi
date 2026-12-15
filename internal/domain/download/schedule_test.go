package download

import (
	"testing"
	"time"
)

func TestInitialAttemptWaitsForFutureReleaseDate(t *testing.T) {
	now := time.Date(2026, 12, 15, 18, 30, 0, 0, time.Local)
	future := InitialAttempt("2026-12-20", now)
	want := time.Date(2026, 12, 20, 0, 0, 0, 0, time.Local)
	if !future.Equal(want) {
		t.Fatalf("future release due = %v, want %v", future, want)
	}
	for _, releaseDate := range []string{"2026-12-15", "2026-12-14", "2020-01-01", "", "not-a-date"} {
		if got := InitialAttempt(releaseDate, now); !got.Equal(now) {
			t.Fatalf("release %q due = %v, want now %v", releaseDate, got, now)
		}
	}
}
