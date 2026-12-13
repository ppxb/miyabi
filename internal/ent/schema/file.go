package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type File struct {
	ent.Schema
}

func (File) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (File) Fields() []ent.Field {
	return []ent.Field{
		field.String("file_id").NotEmpty(),
		field.Bool("is_folder").
			Default(false).
			Comment("True for an unresolved movie folder placeholder."),
		field.String("pick_code").
			Default(""),
		field.String("sha1").
			Default(""),
		field.String("name").
			NotEmpty(),
		field.Int64("size").
			NonNegative(),
		field.String("parent_id").
			Default(""),
		field.String("account_id").
			Default(""),
		field.String("root_id").
			Default(""),
		field.Int64("upload_time").
			Default(0).
			Comment("115 upload time in Unix seconds; 0 when unknown or local."),
		field.String("path").
			Default(""),
		field.String("scan_id").
			Default(""),
		field.String("sidecar_signature").
			Default("").
			Comment("Local import fingerprint of the NFO and artwork sidecars last applied; empty when unknown."),
		field.Int("movie_id").
			StorageKey("movie_files").
			Optional().
			Nillable(),
	}
}

func (File) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("movie", Movie.Type).
			Ref("files").
			Field("movie_id").
			Unique(),
	}
}

func (File) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "file_id").Unique(),
		index.Fields("file_id"), // Legacy playback links carry only the provider file ID.
		index.Fields("account_id", "root_id", "scan_id"),
		index.Fields("movie_id", "account_id", "root_id"),
		index.Fields("account_id", "root_id", "parent_id", "is_folder"),
	}
}
