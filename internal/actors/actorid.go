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
// across providers; see domain.SharedActorID.
func sharedActorID(provider, sourceID string, gender actor.Gender) string {
	return domain.SharedActorID(provider, sourceID, gender == actor.GenderMale)
}
