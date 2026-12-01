package providers

import (
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/metadata"
)

func TestSourcePolicies(t *testing.T) {
	tests := []struct {
		name string
		got  metadata.SourcePolicy
		want metadata.SourcePolicy
	}{
		{"fanza", (&FANZA{}).Policy(), metadata.SourcePolicy{Order: -3, Timeout: 25 * time.Second}},
		{"avwho", (&Avwho{}).Policy(), metadata.SourcePolicy{Order: -2, Timeout: 12 * time.Second, Supplemental: true}},
		{"javdb", (&JavDB{}).Policy(), metadata.SourcePolicy{Order: -1, Timeout: 8 * time.Second, PlotFallback: true}},
		{"avmoo", (&Avmoo{}).Policy(), metadata.SourcePolicy{Timeout: 12 * time.Second, Supplemental: true}},
		{"default", (&Jav321{}).Policy(), metadata.SourcePolicy{Timeout: 25 * time.Second, Supplemental: true}},
	}
	for _, test := range tests {
		if test.got != test.want {
			t.Errorf("%s: policy = %+v, want %+v", test.name, test.got, test.want)
		}
	}
}
