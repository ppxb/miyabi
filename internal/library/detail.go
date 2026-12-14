package library

import (
	"context"
	"fmt"

	actorprofiles "github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/movieflags"
	"github.com/ppxb/miyabi/internal/nfo"
)

type MovieDetail struct {
	domain.MovieDetail
	LibraryID    int                `json:"library_id"`
	ScrapeStatus movie.ScrapeStatus `json:"scrape_status"`
	Source       string             `json:"source,omitempty"`
	FileSources  []string           `json:"file_sources,omitempty"`
}

// Movie reads saved metadata within the same scope as the library list. Opening
// a detail never resolves a catalogue identity or starts a scraping task.
func (s *Service) Movie(ctx context.Context, id int) (MovieDetail, error) {
	sources, err := s.enabledSources(ctx)
	if err != nil {
		return MovieDetail{}, err
	}
	scope := sources.fileScope("")
	record, err := s.detailRecordInScope(ctx, id, scope)
	if err != nil {
		return MovieDetail{}, err
	}
	doc := domain.ValueOrZero(record.Metadata)
	detail := MovieDetail{LibraryID: record.ID, ScrapeStatus: record.ScrapeStatus}
	detail.MovieDetail = domain.MovieDetail{
		Zone: doc.Zone,
		Movie: domain.Movie{
			ID: record.Code, Code: record.Code, Title: doc.Title, Plot: doc.Plot,
			ReleaseDate: doc.Premiered, Duration: doc.Runtime,
			Rating: domain.NormalizeRating10(doc.Rating, doc.RatingMax), RatingMax: 10,
			RatingSource: doc.RatingSource, FieldSources: doc.FieldSources,
			Thumbnail: domain.ValueOrZero(record.Cover), Cover: domain.ValueOrZero(record.Poster),
			Actors: []domain.Actor{}, Tags: []domain.Tag{}, PreviewImages: []domain.PreviewImage{},
		},
		ActorMovies: []domain.MovieReference{}, RelatedMovies: []domain.MovieReference{},
	}
	if len(record.Fanarts) > 0 {
		detail.Cover = record.Fanarts[0]
	}
	if detail.Zone == "" {
		detail.Zone = domain.ZoneUnknown
	}
	for _, id := range doc.IDs {
		detail.Sources = append(detail.Sources, domain.SourceID{Provider: id.Type, ID: id.Value})
	}
	// Sources spell one actress in several scripts (FANZA kanji, r18.dev
	// romaji); fold them to one entry per actor profile, as the export does.
	actors, err := actorprofiles.CanonicalActors(ctx, s.database, record.ID, doc.Actors)
	if err != nil {
		return MovieDetail{}, err
	}
	for _, person := range actors {
		detail.Actors = append(detail.Actors, domain.Actor{Provider: person.Provider, ID: person.ID,
			Name: person.Name, Gender: person.Gender})
	}
	for _, tag := range doc.Tags {
		detail.Tags = append(detail.Tags, domain.Tag{Provider: tag.Provider, ID: tag.ID,
			Name: tag.Name, CategoryID: tag.CategoryID})
	}
	if doc.Studio.Name != "" {
		detail.Maker = &domain.Maker{Provider: doc.Studio.Provider, ID: doc.Studio.ID, Name: doc.Studio.Name}
	}
	if doc.Set.Name != "" {
		detail.Series = &domain.Series{Provider: doc.Set.Provider, ID: doc.Set.ID, Name: doc.Set.Name}
	}
	if doc.Director.Name != "" {
		detail.Director = &domain.Director{Provider: doc.Director.Provider, ID: doc.Director.ID, Name: doc.Director.Name}
	}
	candidates := previewCandidates(doc)
	for i, candidate := range candidates {
		url := fmt.Sprintf("/api/library/movies/%d/previews/%d?v=%d", record.ID, i, record.UpdatedAt.UnixMilli())
		thumbnail := url
		if candidate.Thumbnail != "" && candidate.Thumbnail != candidate.URL {
			thumbnail = url + "&thumb=1"
		}
		detail.PreviewImages = append(detail.PreviewImages, domain.PreviewImage{Original: url, Thumbnail: thumbnail})
	}
	detail.HasPreview = len(detail.PreviewImages) > 0
	// Derive the display flags from indexed files and subtitles so they survive
	// metadata rescrapes and match the library lists. The sources loaded for the
	// scope check are reused here instead of querying mounts a second time.
	providers, mounted := sourceBadgeMaps(sources.all)
	flags, err := movieflags.Load(ctx, s.database, []int{record.ID}, providers, mounted, scope)
	if err != nil {
		return MovieDetail{}, err
	}
	detail.Source = flags.Source[record.ID]
	detail.FileSources = flags.Sources[record.ID]
	detail.HasSubtitle = flags.HasSubtitle[record.ID]
	detail.HasUncensored = flags.HasUncensored[record.ID]
	detail.HasCracked = flags.HasCracked[record.ID]
	return detail, nil
}

func (s *Service) Preview(ctx context.Context, id, index int) (domain.ImageCandidate, error) {
	record, err := s.detailRecord(ctx, id, movie.FieldMetadata)
	if err != nil {
		return domain.ImageCandidate{}, err
	}
	candidates := previewCandidates(domain.ValueOrZero(record.Metadata))
	if index < 0 || index >= len(candidates) {
		return domain.ImageCandidate{}, domain.E(domain.KindNotFound, "预览图不存在", nil)
	}
	return candidates[index], nil
}

func (s *Service) detailRecord(ctx context.Context, id int, fields ...string) (*ent.Movie, error) {
	scope, err := s.scope(ctx)
	if err != nil {
		return nil, err
	}
	return s.detailRecordInScope(ctx, id, scope, fields...)
}

func (s *Service) detailRecordInScope(ctx context.Context, id int, scope predicate.File, fields ...string) (*ent.Movie, error) {
	query := s.database.Movie.Query().Where(movie.IDEQ(id), movie.HasFilesWith(scope))
	var record *ent.Movie
	var err error
	if len(fields) > 0 {
		record, err = query.Select(fields...).Only(ctx)
	} else {
		record, err = query.Only(ctx)
	}
	if ent.IsNotFound(err) {
		return nil, domain.E(domain.KindNotFound, "影片不在当前媒体库中", err)
	}
	return record, err
}

func previewCandidates(doc nfo.Movie) []domain.ImageCandidate {
	var images []domain.ImageCandidate
	for _, candidate := range doc.Images {
		if candidate.Role == "preview" && candidate.Provider != "" && candidate.URL != "" {
			images = append(images, candidate)
		}
	}
	return images
}
