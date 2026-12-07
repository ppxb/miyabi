package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// ScanCheckpoint holds the directory queue of an interrupted scan. It lives
// outside Task.payload so listing tasks never decodes a field that grows with
// the source tree.
type ScanCheckpoint struct {
	ent.Schema
}

func (ScanCheckpoint) Fields() []ent.Field {
	return []ent.Field{
		field.Int("task_id").Positive(),
		// gzip-compressed JSON of []scan.Directory.
		field.Bytes("directories"),
	}
}

func (ScanCheckpoint) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("task", Task.Type).
			Ref("scan_checkpoint").
			Field("task_id").
			Unique().
			Required(),
	}
}
