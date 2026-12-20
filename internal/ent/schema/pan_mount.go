package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PanMount stores one directory mounted from a pan account. An account can
// mount several directories; each mount is an independent library source.
type PanMount struct {
	ent.Schema
}

func (PanMount) Mixin() []ent.Mixin {
	return []ent.Mixin{TimeMixin{}}
}

func (PanMount) Fields() []ent.Field {
	return []ent.Field{
		field.String("account_id").
			NotEmpty(),
		field.String("provider").
			Default("115"),
		field.String("directory_id").
			NotEmpty(),
		field.String("directory_name").
			Default(""),
		field.String("directory_path").
			Default(""),
	}
}

func (PanMount) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "directory_id").Unique(),
	}
}
