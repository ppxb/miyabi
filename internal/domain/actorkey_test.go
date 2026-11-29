package domain

import (
	"slices"
	"testing"
)

func TestSplitActorName(t *testing.T) {
	tests := []struct {
		name    string
		primary string
		aliases []string
	}{
		{"汐世（有栖花あか）", "汐世", []string{"有栖花あか"}},
		{"Nia(伊東める)", "Nia", []string{"伊東める"}},
		{"河北彩花（河北彩伽、河北彩花）", "河北彩花", []string{"河北彩伽"}},
		{"佐藤ののか（加藤ももか,かとうももか）", "佐藤ののか", []string{"加藤ももか", "かとうももか"}},
		{"坂道みる", "坂道みる", nil},
		{"みなみ羽琉（みなと羽琉） ", "みなみ羽琉", []string{"みなと羽琉"}},
		{"（旧名）", "（旧名）", nil},
		{"A（B）C", "A（B）C", nil},
		{"A（B（C））", "A（B（C））", nil},
		{"A（B", "A（B", nil},
		{"A（）", "A（）", nil},
		{"  七ツ森 りり  ", "七ツ森 りり", nil},
	}
	for _, test := range tests {
		primary, aliases := SplitActorName(test.name)
		if primary != test.primary || !slices.Equal(aliases, test.aliases) {
			t.Errorf("SplitActorName(%q) = %q, %v; want %q, %v", test.name, primary, aliases, test.primary, test.aliases)
		}
	}
}
