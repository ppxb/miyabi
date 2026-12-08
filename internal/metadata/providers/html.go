package providers

import (
	"regexp"
	"strings"
	"time"
)

var date = regexp.MustCompile(`\d{4}[-/]\d{2}[-/]\d{2}`)

func releaseDate(s string) string {
	s = strings.ReplaceAll(date.FindString(s), "/", "-")
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return ""
	}
	return s
}
