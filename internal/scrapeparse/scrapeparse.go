// Package scrapeparse parses shared scraper fields such as dates and byte sizes.
package scrapeparse

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var sizePattern = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)?)\s*((?:[kmgt]i?)?b)$`)

// sizeUnits maps normalized unit labels to byte multipliers. Decimal-looking
// labels (KB) and IEC labels (KiB) are both 1024-based, matching the sources.
var sizeUnits = map[string]int64{
	"B":   1,
	"KB":  1 << 10,
	"MB":  1 << 20,
	"GB":  1 << 30,
	"TB":  1 << 40,
	"KIB": 1 << 10,
	"MIB": 1 << 20,
	"GIB": 1 << 30,
	"TIB": 1 << 40,
}

// ParseDate tries layouts in order and returns the first successful value as a
// UTC YYYY-MM-DD date. Unknown or blank input yields an empty string.
func ParseDate(raw string, layouts ...string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	for _, layout := range layouts {
		if moment, err := time.Parse(layout, value); err == nil {
			return moment.UTC().Format(time.DateOnly)
		}
	}
	return ""
}

// ParseSize converts a size such as "700MB" or "1.5 GiB" into bytes. Invalid
// input yields 0.
func ParseSize(raw string) int64 {
	match := sizePattern.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return 0
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil || value <= 0 {
		return 0
	}
	return int64(value * float64(sizeUnits[strings.ToUpper(match[2])]))
}
