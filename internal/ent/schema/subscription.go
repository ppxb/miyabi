package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Subscription tracks wanted movies or actors to automate library intake.
type Subscription struct {
	ent.Schema
}

func (Subscription) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (Subscription) Fields() []ent.Field {
	return []ent.Field{
		field.Enum("kind").
			Values("movie", "actor").
			Default("movie"),
		// target_id is the library actor key for actors and the source movie id
		// for movies (a catalogue code on FANZA, JavDB's own id on JavDB).
		field.String("target_id").
			NotEmpty(),
		field.String("source").
			Default(""),
		// work_key is the normalized catalogue number of a movie subscription.
		// It is the cross-source identity: FANZA and JavDB list the same work
		// under different target ids. Actor subscriptions leave it NULL.
		field.String("work_key").
			Optional().
			Nillable(),
		// The ids an actor's new works are listed by: FANZA first, JavDB as fallback.
		field.String("fanza_id").
			Default(""),
		field.String("javdb_id").
			Default(""),
		field.String("code").
			Default(""),
		field.String("title").
			Default(""),
		field.String("cover").
			Default(""),
		field.String("release_date").
			Default(""),
		field.Int("origin_id").
			Optional().
			Nillable(),
		field.Enum("status").
			Values("waiting", "added", "stale", "active", "paused").
			Default("waiting"),
		field.String("cursor").
			Default(""),
		field.Time("next_check_at").
			Optional().
			Nillable(),
		field.Time("last_checked_at").
			Optional().
			Nillable(),
		field.Int("checks").
			NonNegative().
			Default(0),
		// Backfill progress for actor subscriptions: the next upstream page to
		// import, and whether the whole catalogue has been recorded. FANZA is
		// imported first; the JavDB fields track the supplementary web pass.
		field.Int("backfill_page").
			NonNegative().
			Default(0),
		field.Bool("backfill_done").
			Default(false),
		field.Int("javdb_backfill_page").
			NonNegative().
			Default(0),
		field.Bool("javdb_backfill_done").
			Default(false),
		// Earliest time a failed backfill page may be retried; nil means ready.
		field.Time("backfill_retry_at").
			Optional().
			Nillable(),
		// javdb_resolved records that a non-empty JavDB actor id has been
		// confirmed. A miss is not cached, so a later check can retry a
		// delayed or ambiguous lookup.
		field.Bool("javdb_resolved").
			Default(false),
		field.String("error").
			Optional().
			Nillable(),
		// Automatic download state for movie subscriptions created or queued
		// from followed actors. Origin records whether the work came from a
		// new-work check or from the actor's back catalogue.
		field.Enum("auto_download_state").
			Values("none", "pending", "submitted", "skipped", "failed").
			Default("none"),
		field.Enum("auto_download_origin").
			Values("none", "new", "catalogue").
			Default("none"),
		field.Time("auto_download_next_at").
			Optional().
			Nillable(),
		field.Int("auto_download_attempts").
			NonNegative().
			Default(0),
		field.String("auto_download_error").
			Optional().
			Nillable(),
	}
}

func (Subscription) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("kind", "target_id").Unique(),
		index.Fields("kind", "work_key").Unique(),
		index.Fields("status", "next_check_at"),
		// Actor feeds page by release date; id breaks ties and keeps the order stable.
		index.Fields("kind", "release_date", "id"),
		index.Fields("origin_id", "release_date", "id"),
		index.Fields("auto_download_state", "auto_download_next_at"),
	}
}
