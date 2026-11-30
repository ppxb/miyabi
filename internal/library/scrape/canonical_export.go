package scrape

import (
	"context"

	actorprofiles "github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/nfo"
)

// canonicalExportDocument returns an export-only copy of doc; the caller's
// document (persisted as movie metadata) is never rewritten.
func canonicalExportDocument(ctx context.Context, db *ent.Client, movieID int, doc nfo.Movie) (nfo.Movie, error) {
	actors, err := actorprofiles.CanonicalActors(ctx, db, movieID, doc.Actors)
	if err != nil {
		return nfo.Movie{}, err
	}
	doc.Actors = actors
	return doc, nil
}
