package actors

import (
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/actor"
)

// actorIDProviders lists the providers whose ids can bridge profiles.
func actorIDProviders() []string {
	return domain.ActorIDProviders()
}

// sharedActorID returns the namespace-qualified id that links actor rows
// across providers; see domain.SharedActorID. r18.dev lists actresses only, so
// a numeric id match with a male performer is coincidental and never bridges.
func sharedActorID(provider, sourceID string, gender actor.Gender) string {
	if gender == actor.GenderMale {
		return ""
	}
	return domain.SharedActorID(provider, sourceID)
}
