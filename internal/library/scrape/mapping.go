package scrape

import (
	"context"
	"fmt"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"strconv"
	"time"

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

// SaveMovieMetadata updates an ent.Movie record and associates actors and tags from an NFO document.
func SaveMovieMetadata(ctx context.Context, tx *ent.Tx, id int, doc nfo.Movie) error {
	update := tx.Movie.UpdateOneID(id).SetMetadata(&doc).SetTitle(doc.Title).SetScrapeStatus(movie.ScrapeStatusPending).
		ClearActors().ClearTags().ClearReleaseDate().ClearDuration().ClearRating().
		ClearDirectorID().ClearDirectorName().ClearMakerID().ClearMakerName().ClearSeriesID().ClearSeriesName()
	if doc.Code != "" {
		update.SetCode(doc.Code)
	}
	if doc.Premiered != "" {
		date, err := time.Parse(time.DateOnly, doc.Premiered)
		if err != nil {
			return fmt.Errorf("parse metadata release date: %w", err)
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
	actorPredicates := make([]predicate.Actor, 0, len(doc.Actors))
	for index, person := range doc.Actors {
		if person.Name == "" {
			continue
		}
		if person.Provider == "" || person.ID == "" {
			person.Provider = "nfo"
			person.ID = doc.Code + ":" + strconv.Itoa(index)
		}
		gender := actor.Gender(person.Gender)
		if gender == "" {
			gender = actor.GenderUnknown
		}
		// A conflict updates only what this document supplied: an absent avatar or
		// gender must not wipe the value an earlier scrape stored.
		err := tx.Actor.Create().SetProvider(person.Provider).SetSourceID(person.ID).SetName(person.Name).
			SetGender(gender).SetAvatar(person.Thumb).
			OnConflictColumns(actor.FieldProvider, actor.FieldSourceID).
			Update(func(u *ent.ActorUpsert) {
				u.UpdateUpdatedAt()
				u.UpdateName()
				if gender != actor.GenderUnknown {
					u.UpdateGender()
				}
				if person.Thumb != "" {
					u.UpdateAvatar()
				}
			}).Exec(ctx)
		if err != nil {
			return err
		}
		actorPredicates = append(actorPredicates, actor.And(actor.ProviderEQ(person.Provider), actor.SourceIDEQ(person.ID)))
	}
	if len(actorPredicates) > 0 {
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
