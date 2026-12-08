// Package sizex parses human-readable byte sizes from scraper payloads.
package sizex

import (
	"regexp"
	"strconv"
	"strings"
)

var pattern = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)?)\s*((?:[kmgt]i?)?b)$`)

// units maps normalized unit labels to byte multipliers. Decimal-looking labels
// (KB) and IEC labels (KiB) are both 1024-based, matching the sources.
var units = map[string]int64{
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

// Parse converts a size such as "700MB" or "1.5 GiB" into bytes. Invalid input
// yields 0.
func Parse(raw string) int64 {
	match := pattern.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return 0
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil || value <= 0 {
		return 0
	}
	return int64(value * float64(units[strings.ToUpper(match[2])]))
}
