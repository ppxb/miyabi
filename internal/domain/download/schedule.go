package download

import "time"

const dateLayout = "2006-01-02"

// InitialAttempt returns when a work's first automatic download attempt is
// due: on its release day when that is still ahead, otherwise immediately.
func InitialAttempt(releaseDate string, now time.Time) time.Time {
	date, err := time.ParseInLocation(dateLayout, releaseDate, time.Local)
	if err != nil {
		return now
	}
	release := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.Local)
	if release.After(now) {
		return release
	}
	return now
}
