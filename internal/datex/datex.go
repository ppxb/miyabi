// Package datex normalizes scraper date strings to UTC ISO dates.
package datex

import (
	"strings"
	"time"
)

const DateOnly = "2006-01-02"

// Parse tries layouts in order and returns the first successful value as a
// UTC YYYY-MM-DD date. Unknown or blank input yields an empty string.
func Parse(raw string, layouts ...string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	for _, layout := range layouts {
		if moment, err := time.Parse(layout, value); err == nil {
			return moment.UTC().Format(DateOnly)
		}
	}
	return ""
}
