package catalogue

import (
	"context"
	"log/slog"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/ent/tag"
)

const recommendationLimit = 12

// MetadataResolver supplies multi-source metadata for code-based details.
type MetadataResolver interface {
	Resolve(context.Context, domain.MovieRef) (domain.MovieMetadata, error)
}

// SetMetadataResolver wires the metadata layer used by DetailWithRecommendations.
// It must be called during startup, before requests are served.
func (service *Service) SetMetadataResolver(resolver MetadataResolver) {
	service.metadata = resolver
}

// DetailWithRecommendations resolves a discover detail. A valid code is resolved
// from all enabled metadata sources, including JavDB; otherwise the JavDB
// catalogue entry is used. Recommendations always come from already-indexed
// local data, never from a source's suggestion lists.
func (service *Service) DetailWithRecommendations(ctx context.Context, id, code string) (MovieDetail, error) {
	code = codeid.Normalize(code)
	if code == "" {
		code = codeid.Normalize(id)
	}
	if code == "" || !codeid.Valid(code) {
		return service.MovieDetail(ctx, id)
	}
	if service.metadata == nil {
		return MovieDetail{}, domain.E(domain.KindUnexpected, "metadata resolver is not configured", nil)
	}
	ref := domain.MovieRef{Code: code, JavdbID: service.javdbIDForDetail(ctx, id, code)}
	ref.SearchJavDB = ref.JavdbID == "" && service.JavdbAvailable(ctx)
	meta, err := service.metadata.Resolve(ctx, ref)
	if err != nil {
		return MovieDetail{}, err
	}
	detail := ProjectMetadataDetail(meta)
	if actors, related, ok := service.deriveRecommendations(ctx, meta); ok {
		detail.ActorMovies = actors
		detail.RelatedMovies = related
	}
	return detail, nil
}

// javdbIDForDetail prefers the id from a JavDB catalogue card, then the id
// persisted in the local library metadata. JavDB detail pages are id-only;
// searching for a code is no longer available anonymously.
func (service *Service) javdbIDForDetail(ctx context.Context, id, code string) string {
	if id = strings.TrimSpace(id); id != "" && !codeid.IsFormatEquivalent(id, code) {
		return id
	}
	return service.storedJavDBID(ctx, code)
}

func (service *Service) storedJavDBID(ctx context.Context, code string) string {
	if service.database != nil {
		record, err := service.database.Movie.Query().Where(movie.CodeEQ(code)).Select(movie.FieldMetadata).Only(ctx)
		if err == nil && record.Metadata != nil {
			return record.Metadata.SourceID(domain.MagnetSourceJavDB)
		}
	}
	return ""
}

// SearchJavDBMovieID accepts a single distinct identity for the requested code.
// SearchPage projects the card ID to a code, so read the original source ID.
func (service *Service) SearchJavDBMovieID(ctx context.Context, code string) (string, error) {
	page, err := service.SearchPage(ctx, code, domain.SearchOptions{Page: 1, Limit: 50})
	if err != nil {
		return "", err
	}
	var match string
	for _, item := range page.Movies {
		if !codeid.IsFormatEquivalent(item.Code, code) {
			continue
		}
		for _, source := range item.Sources {
			if source.Provider != "javdb" || source.ID == "" {
				continue
			}
			if match != "" && match != source.ID {
				return "", nil
			}
			match = source.ID
		}
	}
	return match, nil
}

// AttachRecommendations fills a saved-library detail with recommendations
// derived from its metadata. It is best-effort: query errors leave the existing
// lists unchanged.
func (service *Service) AttachRecommendations(ctx context.Context, meta domain.MovieMetadata, detail *domain.MovieDetail) {
	actors, related, ok := service.deriveRecommendations(ctx, meta)
	if !ok {
		return
	}
	detail.ActorMovies = actors
	detail.RelatedMovies = related
}

func (service *Service) deriveRecommendations(ctx context.Context, meta domain.MovieMetadata) ([]domain.MovieReference, []domain.MovieReference, bool) {
	actors, related, err := service.LocalRecommendations(ctx, meta)
	if err != nil {
		slog.WarnContext(ctx, "derive local recommendations", "error", err)
		return nil, nil, false
	}
	return actors, related, true
}

// LocalRecommendations derives the detail-page recommendation lists from data
// already indexed locally. It matches the movie's own metadata (actors, series,
// maker, tags) against the local library, so no extra catalogue scraping is
// needed and only locally-known titles are ever recommended.
func (service *Service) LocalRecommendations(ctx context.Context, meta domain.MovieMetadata) (actorMovies, relatedMovies []domain.MovieReference, err error) {
	actorMovies, relatedMovies = []domain.MovieReference{}, []domain.MovieReference{}
	detail := meta.Detail
	excludeCode := codeid.Normalize(detail.Code)
	seen := map[string]bool{excludeCode: true}

	var base []predicate.Movie
	if excludeCode != "" {
		base = append(base, movie.CodeNEQ(excludeCode))
	}

	if actorPred := actorPredicate(detail.Actors); actorPred != nil {
		records, queryErr := service.database.Movie.Query().
			Where(append(base, movie.HasActorsWith(actorPred))...).
			Order(ent.Desc(movie.FieldUpdatedAt)).
			Limit(recommendationLimit).
			Select(movie.FieldCode, movie.FieldCover, movie.FieldPoster, movie.FieldTitle, movie.FieldReleaseDate, movie.FieldRating).
			All(ctx)
		if queryErr != nil {
			return actorMovies, relatedMovies, queryErr
		}
		for _, record := range records {
			if seen[record.Code] {
				continue
			}
			seen[record.Code] = true
			actorMovies = append(actorMovies, localReference(record))
		}
	}

	related := make([]predicate.Movie, 0, 6)
	if series := detail.Series; series != nil {
		if series.ID != "" {
			related = append(related, movie.SeriesIDEQ(series.ID))
		}
		if series.Name != "" {
			related = append(related, movie.SeriesNameEQ(series.Name))
		}
	}
	if maker := detail.Maker; maker != nil {
		if maker.ID != "" {
			related = append(related, movie.MakerIDEQ(maker.ID))
		}
		if maker.Name != "" {
			related = append(related, movie.MakerNameEQ(maker.Name))
		}
	}
	if tagPred := tagPredicate(detail.Tags); tagPred != nil {
		related = append(related, movie.HasTagsWith(tagPred))
	}
	if len(related) > 0 {
		records, queryErr := service.database.Movie.Query().
			Where(append(base, movie.Or(related...))...).
			Order(ent.Desc(movie.FieldUpdatedAt)).
			Limit(recommendationLimit).
			Select(movie.FieldCode, movie.FieldCover, movie.FieldPoster, movie.FieldTitle, movie.FieldReleaseDate, movie.FieldRating).
			All(ctx)
		if queryErr != nil {
			return actorMovies, relatedMovies, queryErr
		}
		for _, record := range records {
			if seen[record.Code] {
				continue
			}
			seen[record.Code] = true
			relatedMovies = append(relatedMovies, localReference(record))
		}
	}
	return actorMovies, relatedMovies, nil
}

func actorPredicate(actors []domain.Actor) predicate.Actor {
	preds := make([]predicate.Actor, 0, len(actors)*2)
	for _, person := range actors {
		if person.Provider != "" && person.ID != "" {
			preds = append(preds, actor.And(actor.ProviderEQ(person.Provider), actor.SourceIDEQ(person.ID)))
		}
		if person.Name != "" {
			preds = append(preds, actor.NameEQ(person.Name))
		}
	}
	if len(preds) == 0 {
		return nil
	}
	// The detail cast is folded to one entry per actor profile, so also match
	// every other provider row of the same profile (e.g. the r18.dev romaji row
	// of a FANZA actress).
	direct := actor.Or(preds...)
	return actor.Or(direct, actor.HasProfileWith(actorprofile.HasSourcesWith(direct)))
}

func tagPredicate(tags []domain.Tag) predicate.Tag {
	preds := make([]predicate.Tag, 0, len(tags)*2)
	for _, item := range tags {
		if item.Provider != "" && item.ID != "" {
			preds = append(preds, tag.And(tag.ProviderEQ(item.Provider), tag.SourceIDEQ(item.ID)))
		}
		if item.Name != "" {
			preds = append(preds, tag.NameEQ(item.Name))
		}
	}
	if len(preds) == 0 {
		return nil
	}
	return tag.Or(preds...)
}

func localReference(record *ent.Movie) domain.MovieReference {
	// The cover is the artwork the movie cards render (the same field the
	// library list shows); the poster is only a fallback when no cover exists.
	cover := domain.ValueOrZero(record.Cover)
	thumbnail := domain.ValueOrZero(record.Poster)
	if thumbnail == "" {
		thumbnail = cover
	}
	if cover == "" {
		cover = thumbnail
	}
	reference := domain.MovieReference{
		ID:        codeid.Normalize(record.Code),
		Code:      record.Code,
		Thumbnail: thumbnail,
		Cover:     cover,
		Title:     record.Title,
	}
	if record.ReleaseDate != nil {
		reference.ReleaseDate = record.ReleaseDate.Format("2006-01-02")
	}
	if record.Rating != nil {
		reference.Rating = *record.Rating
	}
	return reference
}
