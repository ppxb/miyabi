package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ActorProfile is the project-canonical actor identity, decoupled from any single
// provider. Provider-scoped rows live in Actor and point here via the profile edge.
type ActorProfile struct {
	ent.Schema
}

func (ActorProfile) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (ActorProfile) Fields() []ent.Field {
	return []ent.Field{
		field.String("match_key").
			NotEmpty().
			Unique().
			Comment("Normalized name used to merge provider-scoped actors."),
		field.String("name").
			NotEmpty(),
		field.Enum("gender").
			Values("female", "male", "unknown").
			Default("unknown"),
		field.String("avatar").
			Optional().
			Nillable(),
		field.String("summary").Optional().Nillable(),
		field.String("birthday").Optional().Nillable(),
		field.Int("height").Optional().Nillable(),
		field.String("cup_size").Optional().Nillable(),
		field.String("measurements").Optional().Nillable(),
		field.String("blood_type").Optional().Nillable(),
		field.String("nationality").Optional().Nillable(),
		field.String("hobby").Optional().Nillable(),
		field.String("skill").Optional().Nillable(),
		field.String("debut_date").Optional().Nillable(),
		field.String("source_url").Optional().Nillable(),
		field.JSON("source_urls", map[string]string{}).
			Optional().
			Comment("Provider page URLs that supplied the profile, keyed by provider."),
		field.Time("enriched_at").
			Optional().
			Nillable().
			Comment("Set once actor providers were consulted (found or not); nil retries on the next detail view."),
		field.String("enriched_providers").
			Default("").
			Comment("Comma-separated providers already consulted for this profile."),
		field.Time("enrich_retry_at").
			Optional().
			Nillable().
			Comment("Defers the profile while a provider is cooling down, so the other providers are not asked again."),
		field.Time("filmography_synced_at").
			Optional().
			Nillable().
			Comment("Set once the actor's external filmography was synchronized into ActorFilm rows."),
	}
}

func (ActorProfile) Indexes() []ent.Index {
	return []ent.Index{
		// Catalog pages order by name; id keeps the order stable for equal names.
		index.Fields("name", "id"),
	}
}

func (ActorProfile) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("sources", Actor.Type).
			Ref("profile"),
		edge.To("aliases", ActorAlias.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("images", ActorImage.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("films", ActorFilm.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
