package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ActorFilm is one persisted work in an actor's external filmography, kept in
// source order until the service merges library-only works for display.
type ActorFilm struct {
	ent.Schema
}

func (ActorFilm) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (ActorFilm) Fields() []ent.Field {
	return []ent.Field{
		field.String("provider").Default(""),
		field.String("code").NotEmpty(),
		field.String("title").Default(""),
		field.String("cover").Default(""),
		field.String("release_date").Default(""),
		field.String("source_url").Default(""),
		field.Int("position").Default(0),
	}
}

func (ActorFilm) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("actor", ActorProfile.Type).
			Ref("films").
			Unique().
			Required(),
	}
}

func (ActorFilm) Indexes() []ent.Index {
	return []ent.Index{
		index.Edges("actor"),
		index.Fields("code"),
	}
}
