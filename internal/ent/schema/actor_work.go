package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ActorWork records one work in a followed actor's catalogue. It lets an
// unfollow hand a shared work to another actor that also lists it, instead of
// deleting the work from that actor's feed.
type ActorWork struct {
	ent.Schema
}

func (ActorWork) Fields() []ent.Field {
	return []ent.Field{
		field.Int("actor_subscription_id").
			Positive(),
		// The subscription work key (normalized catalogue number), so a work
		// shared across FANZA and JavDB links to one entry.
		field.String("movie_target_id").
			NotEmpty(),
	}
}

func (ActorWork) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("actor_subscription_id", "movie_target_id").Unique(),
		index.Fields("movie_target_id"),
	}
}
