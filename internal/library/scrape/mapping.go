package scrape

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/ent/predicate"

	actorprofiles "github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/tag"
	"github.com/ppxb/miyabi/internal/nfo"
)

// DetailNFO converts a catalogue MovieDetail into an NFO Document.
func DetailNFO(detail domain.MovieDetail) nfo.Movie {
	doc := nfo.Movie{
		Zone:         detail.Zone,
		Title:        detail.Title,
		Code:         detail.Code,
		Plot:         detail.Plot,
		Premiered:    detail.ReleaseDate,
		Runtime:      detail.Duration,
		Rating:       detail.Rating,
		RatingSource: detail.RatingSource, RatingMax: detail.RatingMax,
		FieldSources: detail.FieldSources, Previews: detail.PreviewImages, PreviewVideo: detail.PreviewVideo,
	}
	if detail.Code != "" {
		doc.IDs = []nfo.UniqueID{{Type: "code", Value: detail.Code, Default: true}}
	}
	// Preserve provider source identities (e.g. the JavDB id) so a rescan and the
	// magnet lookup keep them without re-querying the source.
	for _, source := range detail.Sources {
		if source.Provider == "" || source.ID == "" {
			continue
		}
		doc.IDs = append(doc.IDs, nfo.UniqueID{Type: source.Provider, Value: source.ID})
	}
	if detail.Director != nil {
		doc.Director = nfo.Entity{Provider: detail.Director.Provider, ID: detail.Director.ID, Name: detail.Director.Name}
	}
	if detail.Maker != nil {
		doc.Studio = nfo.Entity{Provider: detail.Maker.Provider, ID: detail.Maker.ID, Name: detail.Maker.Name}
	}
	if detail.Series != nil {
		doc.Set = nfo.Series{Provider: detail.Series.Provider, ID: detail.Series.ID, Name: detail.Series.Name}
	}
	for _, person := range detail.Actors {
		doc.Actors = append(doc.Actors, nfo.Actor{
			Provider: person.Provider,
			ID:       person.ID,
			Name:     person.Name,
			Gender:   person.Gender,
			Thumb:    person.Avatar,
		})
	}
	for _, item := range detail.Tags {
		doc.Tags = append(doc.Tags, nfo.Tag{
			Provider:   item.Provider,
			ID:         item.ID,
			Name:       item.Name,
			CategoryID: item.CategoryID,
		})
		doc.Genres = append(doc.Genres, item.Name)
	}
	return doc
}

// MovieNFO reads the complete document saved by scraping or NFO import.
func MovieNFO(record *ent.Movie) (nfo.Movie, error) {
	if record.Metadata == nil {
		return nfo.Movie{}, domain.E(domain.KindInvalid, "影片资料缺失，请重新刮削", nil)
	}
	return *record.Metadata, nil
}

// parseMetadataReleaseDate accepts the common date formats found in NFO files
// and normalizes them to a UTC calendar date.
func parseMetadataReleaseDate(value string) (time.Time, error) {
	trimmed := strings.TrimSpace(value)
	for _, layout := range []string{
		time.DateOnly,
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006/01/02",
		"2006.01.02",
	} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC), nil
		}
	}
	return time.Time{}, fmt.Errorf("parse metadata release date %q: unsupported format", value)
}

type nfoActorKey struct {
	provider string
	sourceID string
}

// normalizeDocumentActors assigns stable fallback identities to NFO actors
// without a source id and folds duplicate identities within one document.
func normalizeDocumentActors(actors []nfo.Actor) []nfo.Actor {
	result := make([]nfo.Actor, 0, len(actors))
	index := make(map[nfoActorKey]int, len(actors))
	for _, person := range actors {
		if person.Name == "" {
			continue
		}
		if person.Provider == "" || person.ID == "" {
			person.Provider = "nfo"
			person.ID = domain.NormalizeActorName(person.Name)
		}
		if person.ID == "" {
			continue
		}
		key := nfoActorKey{provider: person.Provider, sourceID: person.ID}
		if existingIndex, ok := index[key]; ok {
			existing := &result[existingIndex]
			existing.Name = person.Name
			gender := actor.Gender(person.Gender)
			if gender != "" && gender != actor.GenderUnknown {
				existing.Gender = person.Gender
			}
			if person.Thumb != "" {
				existing.Thumb = person.Thumb
			}
			continue
		}
		index[key] = len(result)
		result = append(result, person)
	}
	return result
}

// markMaleActors corrects actor rows recorded before male performers were
// recognised and detaches them from the actress catalog.
func markMaleActors(ctx context.Context, tx *ent.Tx, actors []nfo.Actor) error {
	for _, person := range actors {
		if person.Provider == "" || person.ID == "" {
			continue
		}
		if err := tx.Actor.Update().
			Where(actor.ProviderEQ(person.Provider), actor.SourceIDEQ(person.ID)).
			SetGender(actor.GenderMale).ClearProfile().Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// SaveMovieMetadata updates an ent.Movie record and associates actors and tags from an NFO document.
func SaveMovieMetadata(ctx context.Context, tx *ent.Tx, id int, doc nfo.Movie) error {
	update := tx.Movie.UpdateOneID(id).SetMetadata(&doc).SetTitle(doc.Title).SetScrapeStatus(movie.ScrapeStatusPending).
		ClearActors().ClearTags().ClearReleaseDate().ClearDuration().ClearRating().
		ClearDirectorID().ClearDirectorName().ClearMakerID().ClearMakerName().ClearSeriesID().ClearSeriesName()
	if doc.Code != "" {
		update.SetCode(doc.Code)
	}
	if strings.TrimSpace(doc.Premiered) != "" {
		date, err := parseMetadataReleaseDate(doc.Premiered)
		if err != nil {
			return err
		}
		update.SetReleaseDate(date)
	}
	if doc.Runtime > 0 {
		update.SetDuration(doc.Runtime)
	}
	if doc.Rating > 0 {
		update.SetRating(doc.Rating)
	}
	if doc.Director.ID != "" {
		update.SetDirectorID(doc.Director.ID)
	}
	if doc.Director.Name != "" {
		update.SetDirectorName(doc.Director.Name)
	}
	if doc.Studio.ID != "" {
		update.SetMakerID(doc.Studio.ID)
	}
	if doc.Studio.Name != "" {
		update.SetMakerName(doc.Studio.Name)
	}
	if doc.Set.ID != "" {
		update.SetSeriesID(doc.Set.ID)
	}
	if doc.Set.Name != "" {
		update.SetSeriesName(doc.Set.Name)
	}
	actors := normalizeDocumentActors(doc.Actors)
	actorPredicates := make([]predicate.Actor, 0, len(actors))
	for _, person := range actors {
		actorPredicates = append(actorPredicates, actor.And(actor.ProviderEQ(person.Provider), actor.SourceIDEQ(person.ID)))
	}
	if len(actors) > 0 {
		// Resolve existing values in one query so a batch upsert still preserves
		// an avatar or gender that this document does not supply.
		existing, err := tx.Actor.Query().Where(actor.Or(actorPredicates...)).All(ctx)
		if err != nil {
			return err
		}
		existingByKey := make(map[nfoActorKey]*ent.Actor, len(existing))
		for _, record := range existing {
			existingByKey[nfoActorKey{provider: record.Provider, sourceID: record.SourceID}] = record
		}
		builders := make([]*ent.ActorCreate, 0, len(actors))
		for _, person := range actors {
			gender := actor.Gender(person.Gender)
			if gender == "" {
				gender = actor.GenderUnknown
			}
			avatar := person.Thumb
			if record := existingByKey[nfoActorKey{provider: person.Provider, sourceID: person.ID}]; record != nil {
				if gender == actor.GenderUnknown {
					gender = record.Gender
				}
				if avatar == "" && record.Avatar != nil {
					avatar = *record.Avatar
				}
			}
			if gender == "" {
				gender = actor.GenderUnknown
			}
			builder := tx.Actor.Create().
				SetProvider(person.Provider).SetSourceID(person.ID).
				SetName(person.Name).SetGender(gender)
			if avatar != "" {
				builder.SetAvatar(avatar)
			}
			builders = append(builders, builder)
		}
		if err := tx.Actor.CreateBulk(builders...).
			OnConflictColumns(actor.FieldProvider, actor.FieldSourceID).
			UpdateNewValues().Exec(ctx); err != nil {
			return err
		}
		ids, err := tx.Actor.Query().Where(actor.Or(actorPredicates...)).IDs(ctx)
		if err != nil {
			return err
		}
		// Link new actors to their canonical profile in the same transaction, so
		// every actor written by scrapes or local NFO imports is in the catalog.
		if err := actorprofiles.LinkProfiles(ctx, tx, ids); err != nil {
			return err
		}
		update.AddActorIDs(ids...)
	}
	tags := make([]*ent.TagCreate, 0, len(doc.Tags))
	tagPredicates := make([]predicate.Tag, 0, len(doc.Tags))
	for _, item := range doc.Tags {
		if item.Name == "" {
			continue
		}
		if item.Provider == "" || item.ID == "" {
			item.Provider = "nfo"
			item.ID = item.Name
		}
		tags = append(tags, tx.Tag.Create().SetProvider(item.Provider).SetSourceID(item.ID).SetName(item.Name).SetCategoryID(item.CategoryID))
		tagPredicates = append(tagPredicates, tag.And(tag.ProviderEQ(item.Provider), tag.SourceIDEQ(item.ID)))
	}
	if len(tags) > 0 {
		if err := tx.Tag.CreateBulk(tags...).OnConflictColumns(tag.FieldProvider, tag.FieldSourceID).UpdateNewValues().Exec(ctx); err != nil {
			return err
		}
		ids, err := tx.Tag.Query().Where(tag.Or(tagPredicates...)).IDs(ctx)
		if err != nil {
			return err
		}
		update.AddTagIDs(ids...)
	}
	return update.Exec(ctx)
}
