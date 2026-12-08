package datex

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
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
			if got := Parse(test.raw, test.layouts...); got != test.want {
				t.Fatalf("Parse(%q) = %q, want %q", test.raw, got, test.want)
			}
		})
	}
}
