package sizex

import "testing"

func TestParse(t *testing.T) {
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
		if got := Parse(c.raw); got != c.want {
			t.Errorf("Parse(%q) = %d, want %d", c.raw, got, c.want)
		}
	}
}
