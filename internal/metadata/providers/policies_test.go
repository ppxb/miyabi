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
		{"fc2", (&FC2{}).Policy(), metadata.SourcePolicy{Timeout: 25 * time.Second, Supplemental: true, Official: true}},
		{"fc2db", (&FC2DB{}).Policy(), metadata.DefaultSourcePolicy()},
		{"heyzo", (&HEYZO{}).Policy(), metadata.SourcePolicy{Timeout: 25 * time.Second, Supplemental: true, Official: true}},
		{"default", (&Jav321{}).Policy(), metadata.SourcePolicy{Timeout: 25 * time.Second, Supplemental: true}},
	}
	for _, test := range tests {
		if test.got != test.want {
			t.Errorf("%s: policy = %+v, want %+v", test.name, test.got, test.want)
		}
	}
}

func TestOfficialCatalogueRouting(t *testing.T) {
	for _, src := range []metadata.Source{&Caribbeancom{}, &CaribbeancomPremium{}, &OnePondo{}, &Pacopacomama{}, &TenMusume{}, &MuraMura{}} {
		if !src.Policy().Official || src.Supports("121226_1282") != (src.ID() == "muramura") {
			t.Fatalf("unexpected four-digit date routing for %s", src.ID())
		}
	}
	if (&Heydouga{}).Supports("HEYDOUGA-4030") || (&Heydouga{}).Supports("HEYDOUGA-403-1938") || (&OnePondo{}).Supports("1PONDO-050826") {
		t.Fatal("a prefix alone cannot confirm an incomplete studio code")
	}
}
