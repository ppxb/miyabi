package javdb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
)

// MovieDetail fetches a movie from its public detail page. The anonymous App
// API detail endpoint requires login, so only the known-id web page is used.
func (c *Client) MovieDetail(ctx context.Context, movieID string) (domain.MovieDetail, error) {
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return domain.MovieDetail{}, errors.New("JavDB movie ID is required")
	}
	return c.movieDetailFromWeb(ctx, movieID, false)
}

func moviesFromWire(ctx context.Context, source []wireMovie) ([]domain.Movie, error) {
	movies := make([]domain.Movie, len(source))
	for index, item := range source {
		movie, err := movieFromWire(ctx, item)
		if err != nil {
			return nil, fmt.Errorf("decode JavDB movie %d: %w", index, err)
		}
		movies[index] = movie
	}
	return movies, nil
}

func movieFromWire(ctx context.Context, source wireMovie) (domain.Movie, error) {
	if strings.TrimSpace(source.ID) == "" {
		return domain.Movie{}, errors.New("missing id")
	}
	code := strings.TrimSpace(source.Number)
	if code == "" {
		return domain.Movie{}, errors.New("missing number")
	}

	movie := domain.Movie{
		Sources:      []domain.SourceID{{Provider: "javdb", ID: source.ID}},
		RatingSource: "javdb", RatingMax: 5,
		ID:            source.ID,
		Code:          code,
		Title:         source.Title,
		OriginTitle:   source.OriginTitle,
		Plot:          strings.TrimSpace(source.Summary),
		ReleaseDate:   source.ReleaseDate,
		Duration:      source.Duration,
		Rating:        float64(source.Score),
		Thumbnail:     javdbImageURL(source.ThumbURL),
		Cover:         javdbImageURL(source.CoverURL),
		PreviewVideo:  source.PreviewVideoURL,
		MagnetsCount:  source.MagnetsCount,
		HasSubtitle:   source.HasCNSub,
		HasPreview:    source.HasPreviewImages || source.HasPreviewVideo,
		PreviewImages: make([]domain.PreviewImage, 0, len(source.PreviewImages)),
		Actors:        make([]domain.Actor, len(source.Actors)),
		Tags:          make([]domain.Tag, len(source.Tags)),
	}
	for _, image := range source.PreviewImages {
		if image.ThumbURL == "" && image.LargeURL == "" {
			continue
		}
		movie.PreviewImages = append(movie.PreviewImages, domain.PreviewImage{
			Thumbnail: javdbImageURL(image.ThumbURL),
			Original:  javdbImageURL(image.LargeURL),
		})
	}
	for index, actor := range source.Actors {
		gender := "unknown"
		if actor.Gender != nil {
			switch *actor.Gender {
			case 0:
				gender = "female"
			case 1:
				gender = "male"
			default:
				slog.WarnContext(ctx, "unknown JavDB actor gender; using unknown",
					"movie_id", movie.ID, "field", "actors.gender", "index", index,
					"actor_id", actor.ID, "value", *actor.Gender)
			}
		}
		movie.Actors[index] = domain.Actor{Provider: "javdb",
			ID:     actor.ID,
			Name:   actor.Name,
			Gender: gender,
			Avatar: javdbImageURL(actor.AvatarURL),
		}
	}
	for index, tag := range source.Tags {
		movie.Tags[index] = domain.Tag{Provider: "javdb",
			ID:         tag.ID,
			Name:       tagDisplayName(tag),
			CategoryID: tag.CategoryID,
		}
	}
	if source.SeriesID != "" || source.SeriesName != "" {
		movie.Series = &domain.Series{Provider: "javdb", ID: source.SeriesID, Name: source.SeriesName}
	}
	if source.MakerID != "" || source.MakerName != "" {
		movie.Maker = &domain.Maker{Provider: "javdb", ID: source.MakerID, Name: source.MakerName}
	}
	if source.DirectorID != "" || source.DirectorName != "" {
		movie.Director = &domain.Director{Provider: "javdb", ID: source.DirectorID, Name: source.DirectorName}
	}
	return movie, nil
}
