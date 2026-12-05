package scan

import "testing"

func TestCatalogCodeRejectsCategoriesAndStripsReleaseMarkers(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{"ABC-001", "ABC-001"},
		{"ABP-123-4K", "ABP-123"},
		{"ABP-123-CHS", "ABP-123"},
		{"Season 01", ""},
		{"Season01", ""},
		{"S01", ""},
		{"Series-01", ""},
		{"Vol-01", ""},
		{"Vol01", ""},
		{"Part-1", ""},
		{"CD01", ""},
		{"HD-1080", ""},
		{"ABP-123-CD1", "ABP-123"},
		{"ABP-123-UC", "ABP-123"},
		{"ABP-123-4K-CHS", "ABP-123"},
		{"Some Release", ""},
	} {
		if got := catalogCode(tc.name); got != tc.want {
			t.Errorf("catalogCode(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
