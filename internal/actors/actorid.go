package actors

import (
	"maps"
	"slices"

	"github.com/ppxb/miyabi/internal/ent/actor"
)

// actorIDNamespaces maps providers that share one actor id space. FANZA and
// r18.dev both use DMM actress ids, so the same id names the same person.
var actorIDNamespaces = map[string]string{
	"fanza":  "dmm",
	"r18dev": "dmm",
}

// actorIDProviders lists the providers whose ids can bridge profiles.
func actorIDProviders() []string {
	return slices.Sorted(maps.Keys(actorIDNamespaces))
}

// sharedActorID returns the namespace-qualified id that links actor rows
// across providers. It returns "" when the provider has no shared namespace,
// the id is not numeric, or the row is a known male actor: r18.dev lists
// actresses only, so a numeric match with a male performer is coincidental.
func sharedActorID(provider, sourceID string, gender actor.Gender) string {
	namespace, ok := actorIDNamespaces[provider]
	if !ok || sourceID == "" || gender == actor.GenderMale {
		return ""
	}
	for _, r := range sourceID {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return namespace + ":" + sourceID
}
