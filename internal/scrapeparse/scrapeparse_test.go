package scrapeparse

import (
	"testing"
	"time"
)

func TestParseDate(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		layouts []string
		want    string
	}{
		{
			name:    "rfc1123 with zone",
			raw:     "Wed, 01 Oct 2025 00:30:00 +0900",
			layouts: []string{time.RFC1123Z},
			want:    "2025-09-30",
		},
		{
			name:    "rfc3339 with zone",
			raw:     "2025-10-01T00:30:00+09:00",
			layouts: []string{time.RFC3339},
			want:    "2025-09-30",
		},
		{
			name:    "dd/mm/yyyy",
			raw:     "20/11/2026",
			layouts: []string{"02/01/2006"},
			want:    "2026-11-20",
		},
		{
			name:    "blank",
			raw:     " ",
			layouts: []string{time.RFC3339},
			want:    "",
		},
		{
			name:    "invalid",
			raw:     "not-a-date",
			layouts: []string{time.RFC3339},
			want:    "",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := ParseDate(test.raw, test.layouts...); got != test.want {
				t.Fatalf("ParseDate(%q) = %q, want %q", test.raw, got, test.want)
			}
		})
	}
}

func TestParseSize(t *testing.T) {
	cases := []struct {
		raw  string
		want int64
	}{
		{"2.02GB", 2168958484},
		{"700MB", 734003200},
		{"1.5TB", 1649267441664},
		{"512KB", 524288},
		{"100B", 100},
		{"1.5 GiB", 1610612736},
		{"500 MiB", 524288000},
		{"1PB", 0},
		{"0GB", 0},
		{"invalid", 0},
		{"", 0},
	}
	for _, c := range cases {
		if got := ParseSize(c.raw); got != c.want {
			t.Errorf("ParseSize(%q) = %d, want %d", c.raw, got, c.want)
		}
	}
}
