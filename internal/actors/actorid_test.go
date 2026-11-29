package actors

import (
	"testing"

	"github.com/ppxb/miyabi/internal/ent/actor"
)

func TestSharedActorID(t *testing.T) {
	cases := []struct {
		provider, sourceID string
		gender             actor.Gender
		want               string
	}{
		{"fanza", "1060480", actor.GenderFemale, "dmm:1060480"},
		{"r18dev", "1060480", actor.GenderUnknown, "dmm:1060480"},
		{"fanza", "1060480", actor.GenderMale, ""},
		{"javdb", "1060480", actor.GenderUnknown, ""},
		{"fanza", "abc", actor.GenderFemale, ""},
		{"fanza", "", actor.GenderFemale, ""},
	}
	for _, test := range cases {
		if got := sharedActorID(test.provider, test.sourceID, test.gender); got != test.want {
			t.Errorf("sharedActorID(%q, %q, %q) = %q, want %q", test.provider, test.sourceID, test.gender, got, test.want)
		}
	}
}
