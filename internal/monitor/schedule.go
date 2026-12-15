package monitor

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/settings"
)

const (
	dateLayout = "2006-01-02"
	// Actor cursors keep the newest IDs and tolerate a month of late indexing
	// so a delayed listing still counts as new while old backfills do not.
	seenMovieLimit        = 300
	backfillToleranceDays = 30
)

// ActorCursor is what an actor subscription remembers between checks: the
// works already seen and the newest release date that has actually shipped.
type ActorCursor struct {
	Initialized       bool     `json:"initialized"`
	LatestReleaseDate string   `json:"latest_release_date"`
	SeenMovieIDs      []string `json:"seen_movie_ids"`
}

func decodeCursor(raw string) (ActorCursor, error) {
	var cursor ActorCursor
	if raw == "" {
		return cursor, nil
	}
	if err := json.Unmarshal([]byte(raw), &cursor); err != nil {
		return ActorCursor{}, fmt.Errorf("decode subscription cursor: %w", err)
	}
	return cursor, nil
}

func (cursor ActorCursor) encode() string {
	encoded, _ := json.Marshal(cursor)
	return string(encoded)
}

// snapshotCursor takes a works page as the baseline.
func snapshotCursor(movies []domain.Movie, today string) ActorCursor {
	return ActorCursor{Initialized: true}.advance(movies, today)
}

// cursorMovieKey is the cross-source seen identity. FANZA ids are catalogue
// codes; JavDB ids are opaque, so the normalized code keeps one work from
// counting as two when both sources list it. Code-less works fall back to the
// source id.
func cursorMovieKey(movie domain.Movie) string {
	if key := codeid.Normalize(movie.Code); key != "" {
		return key
	}
	return movie.ID
}

// newWorks returns unseen works that are not older than the watermark minus
// the backfill tolerance.
func (cursor ActorCursor) newWorks(movies []domain.Movie) []domain.Movie {
	seen := make(map[string]bool, len(cursor.SeenMovieIDs))
	for _, id := range cursor.SeenMovieIDs {
		seen[id] = true
	}
	threshold := ""
	if watermark, err := time.Parse(dateLayout, cursor.LatestReleaseDate); err == nil {
		threshold = watermark.AddDate(0, 0, -backfillToleranceDays).Format(dateLayout)
	}
	var result []domain.Movie
	for _, movie := range movies {
		key := cursorMovieKey(movie)
		if seen[key] || (threshold != "" && movie.ReleaseDate != "" && movie.ReleaseDate < threshold) {
			continue
		}
		result = append(result, movie)
	}
	return result
}

// advance marks the page seen, raises the watermark to the newest release
// that is not in the future, and bounds the seen list to the newest IDs.
func (cursor ActorCursor) advance(movies []domain.Movie, today string) ActorCursor {
	cursor.Initialized = true
	seen := make(map[string]bool, len(cursor.SeenMovieIDs))
	for _, id := range cursor.SeenMovieIDs {
		seen[id] = true
	}
	// Pages list newest first; append oldest first so trimming drops old IDs.
	for i := len(movies) - 1; i >= 0; i-- {
		movie := movies[i]
		key := cursorMovieKey(movie)
		if !seen[key] {
			seen[key] = true
			cursor.SeenMovieIDs = append(cursor.SeenMovieIDs, key)
		}
		if movie.ReleaseDate != "" && movie.ReleaseDate <= today && movie.ReleaseDate > cursor.LatestReleaseDate {
			cursor.LatestReleaseDate = movie.ReleaseDate
		}
	}
	if len(cursor.SeenMovieIDs) > seenMovieLimit {
		cursor.SeenMovieIDs = cursor.SeenMovieIDs[len(cursor.SeenMovieIDs)-seenMovieLimit:]
	}
	return cursor
}

// nextDaily is the next occurrence of the daily check time after now.
func nextDaily(now time.Time, checkTime string) time.Time {
	next := checkTimeOn(now, checkTime)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func checkTimeOn(day time.Time, checkTime string) time.Time {
	if !settings.ValidCheckTime(checkTime) {
		checkTime = settings.DefaultCheckTime
	}
	var hour, minute int
	_, _ = fmt.Sscanf(checkTime, "%d:%d", &hour, &minute)
	day = day.In(time.Local)
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, time.Local)
}
