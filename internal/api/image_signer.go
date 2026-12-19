package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/catalogue"
	"github.com/ppxb/miyabi/internal/domain"
	lib "github.com/ppxb/miyabi/internal/library"
	"github.com/ppxb/miyabi/internal/monitor"
)

const (
	imageSignerKeySize = 32
	imageSignerKeyFile = "image-signing.key"
)

var errInvalidImageToken = errors.New("图片地址无效")

// ImageSigner mints and verifies the opaque /api/image tokens handed to the
// frontend, so the image proxy only ever fetches server-selected sources.
type ImageSigner struct {
	key []byte
}

func NewImageSigner(key []byte) (*ImageSigner, error) {
	if len(key) != imageSignerKeySize {
		return nil, fmt.Errorf("image signing key must be %d bytes", imageSignerKeySize)
	}
	return &ImageSigner{key: append([]byte(nil), key...)}, nil
}

func newEphemeralImageSigner() (*ImageSigner, error) {
	key := make([]byte, imageSignerKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate image signing key: %w", err)
	}
	return NewImageSigner(key)
}

// LoadImageSigner loads the persisted signing key from dataDir, creating it on
// first start so signed URLs stay valid across restarts.
func LoadImageSigner(dataDir string) (*ImageSigner, error) {
	path := filepath.Join(dataDir, imageSignerKeyFile)
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, imageSignerKeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("generate image signing key: %w", err)
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, fmt.Errorf("write image signing key: %w", err)
		}
		return NewImageSigner(key)
	}
	if err != nil {
		return nil, fmt.Errorf("read image signing key: %w", err)
	}
	return NewImageSigner(key)
}

func isSignableImageSource(source string) bool {
	parsed, err := url.Parse(source)
	return err == nil && parsed.Scheme == "https" && parsed.Host != ""
}

// SignedURL converts a remote image source into a signed proxy URL. Local
// paths and non-image values pass through unchanged.
func (signer *ImageSigner) SignedURL(source string) string {
	if signer == nil || !isSignableImageSource(source) {
		return source
	}
	payload := base64.RawURLEncoding.EncodeToString([]byte(source))
	mac := hmac.New(sha256.New, signer.key)
	_, _ = mac.Write([]byte(payload))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return "/api/image?t=" + payload + "." + signature
}

// Verify checks a signed token and returns the original image source.
func (signer *ImageSigner) Verify(token string) (string, error) {
	if signer == nil {
		return "", errInvalidImageToken
	}
	payload, signature, ok := strings.Cut(token, ".")
	if !ok || payload == "" || signature == "" || strings.Contains(signature, ".") {
		return "", errInvalidImageToken
	}
	mac := hmac.New(sha256.New, signer.key)
	_, _ = mac.Write([]byte(payload))
	expected := mac.Sum(nil)
	actual, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(actual, expected) {
		return "", errInvalidImageToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", errInvalidImageToken
	}
	source := string(raw)
	if !isSignableImageSource(source) {
		return "", errInvalidImageToken
	}
	return source, nil
}

func (signer *ImageSigner) signResponse(value any) any {
	switch typed := value.(type) {
	case catalogue.MoviePage:
		return signer.signCatalogueMoviePage(typed)
	case catalogue.MovieDetail:
		return signer.signCatalogueMovieDetail(typed)
	case lib.Page:
		return signer.signLibraryPage(typed)
	case []lib.Movie:
		return signer.signLibraryMovies(typed)
	case lib.MovieDetail:
		return signer.signLibraryMovieDetail(typed)
	case actors.Page:
		return signer.signActorPage(typed)
	case actors.Detail:
		return signer.signActorDetail(typed)
	case actors.WorksPage:
		return signer.signActorWorks(typed)
	case []monitor.Item:
		return signer.signMonitorItems(typed)
	case monitor.Item:
		return signer.signMonitorItem(typed)
	case []monitor.TargetItem:
		return signer.signMonitorTargetItems(typed)
	case monitor.ItemPage:
		return signer.signMonitorItemPage(typed)
	case domain.WatchHistoryPage:
		return signer.signWatchHistoryPage(typed)
	default:
		return value
	}
}

func (signer *ImageSigner) signMovie(movie domain.Movie) domain.Movie {
	movie.Thumbnail = signer.SignedURL(movie.Thumbnail)
	movie.Cover = signer.SignedURL(movie.Cover)
	if len(movie.PreviewImages) > 0 {
		previews := make([]domain.PreviewImage, len(movie.PreviewImages))
		copy(previews, movie.PreviewImages)
		for index := range previews {
			previews[index].Thumbnail = signer.SignedURL(previews[index].Thumbnail)
			previews[index].Original = signer.SignedURL(previews[index].Original)
		}
		movie.PreviewImages = previews
	}
	if len(movie.Actors) > 0 {
		movieActors := make([]domain.Actor, len(movie.Actors))
		copy(movieActors, movie.Actors)
		for index := range movieActors {
			movieActors[index].Avatar = signer.SignedURL(movieActors[index].Avatar)
		}
		movie.Actors = movieActors
	}
	return movie
}

func (signer *ImageSigner) signMovieReferences(references []domain.MovieReference) []domain.MovieReference {
	if len(references) == 0 {
		return references
	}
	out := make([]domain.MovieReference, len(references))
	copy(out, references)
	for index := range out {
		out[index].Thumbnail = signer.SignedURL(out[index].Thumbnail)
		out[index].Cover = signer.SignedURL(out[index].Cover)
	}
	return out
}

func (signer *ImageSigner) signMovieDetail(detail domain.MovieDetail) domain.MovieDetail {
	detail.Movie = signer.signMovie(detail.Movie)
	detail.ActorMovies = signer.signMovieReferences(detail.ActorMovies)
	detail.RelatedMovies = signer.signMovieReferences(detail.RelatedMovies)
	return detail
}

func (signer *ImageSigner) signCatalogueMoviePage(page catalogue.MoviePage) catalogue.MoviePage {
	if len(page.Movies) > 0 {
		movies := make([]catalogue.Movie, len(page.Movies))
		copy(movies, page.Movies)
		for index := range movies {
			movies[index].Movie = signer.signMovie(movies[index].Movie)
		}
		page.Movies = movies
	}
	return page
}

func (signer *ImageSigner) signCatalogueMovieDetail(detail catalogue.MovieDetail) catalogue.MovieDetail {
	detail.Movie.Movie = signer.signMovie(detail.Movie.Movie)
	detail.ActorMovies = signer.signMovieReferences(detail.ActorMovies)
	detail.RelatedMovies = signer.signMovieReferences(detail.RelatedMovies)
	return detail
}

func (signer *ImageSigner) signLibraryMovie(movie lib.Movie) lib.Movie {
	if movie.Cover != nil {
		cover := signer.SignedURL(*movie.Cover)
		movie.Cover = &cover
	}
	if movie.Poster != nil {
		poster := signer.SignedURL(*movie.Poster)
		movie.Poster = &poster
	}
	movie.Fanart = signer.SignedURL(movie.Fanart)
	return movie
}

func (signer *ImageSigner) signLibraryMovies(movies []lib.Movie) []lib.Movie {
	if len(movies) == 0 {
		return movies
	}
	out := make([]lib.Movie, len(movies))
	for index, movie := range movies {
		out[index] = signer.signLibraryMovie(movie)
	}
	return out
}

func (signer *ImageSigner) signLibraryPage(page lib.Page) lib.Page {
	page.Movies = signer.signLibraryMovies(page.Movies)
	return page
}

func (signer *ImageSigner) signLibraryMovieDetail(detail lib.MovieDetail) lib.MovieDetail {
	detail.MovieDetail = signer.signMovieDetail(detail.MovieDetail)
	return detail
}

func (signer *ImageSigner) signActorSummary(summary actors.Summary) actors.Summary {
	summary.Avatar = signer.SignedURL(summary.Avatar)
	if len(summary.Sources) > 0 {
		sources := make([]actors.Source, len(summary.Sources))
		copy(sources, summary.Sources)
		for index := range sources {
			sources[index].Avatar = signer.SignedURL(sources[index].Avatar)
		}
		summary.Sources = sources
	}
	return summary
}

func (signer *ImageSigner) signActorPage(page actors.Page) actors.Page {
	if len(page.Actors) > 0 {
		signedActors := make([]actors.Summary, len(page.Actors))
		for index, actor := range page.Actors {
			signedActors[index] = signer.signActorSummary(actor)
		}
		page.Actors = signedActors
	}
	return page
}

func (signer *ImageSigner) signActorDetail(detail actors.Detail) actors.Detail {
	detail.Summary = signer.signActorSummary(detail.Summary)
	return detail
}

func (signer *ImageSigner) signActorWorks(page actors.WorksPage) actors.WorksPage {
	if len(page.Works) == 0 {
		return page
	}
	works := make([]actors.Work, len(page.Works))
	copy(works, page.Works)
	for index := range works {
		works[index].Cover = signer.SignedURL(works[index].Cover)
	}
	page.Works = works
	return page
}

func (signer *ImageSigner) signMonitorItem(item monitor.Item) monitor.Item {
	item.Cover = signer.SignedURL(item.Cover)
	return item
}

func (signer *ImageSigner) signMonitorItems(items []monitor.Item) []monitor.Item {
	if len(items) == 0 {
		return items
	}
	out := make([]monitor.Item, len(items))
	for index, item := range items {
		out[index] = signer.signMonitorItem(item)
	}
	return out
}

func (signer *ImageSigner) signMonitorTargetItems(items []monitor.TargetItem) []monitor.TargetItem {
	if len(items) == 0 {
		return items
	}
	out := make([]monitor.TargetItem, len(items))
	copy(out, items)
	for index := range out {
		out[index].Cover = signer.SignedURL(out[index].Cover)
	}
	return out
}

func (signer *ImageSigner) signMonitorItemPage(page monitor.ItemPage) monitor.ItemPage {
	page.Items = signer.signMonitorItems(page.Items)
	return page
}

func (signer *ImageSigner) signWatchHistoryPage(page domain.WatchHistoryPage) domain.WatchHistoryPage {
	if len(page.Items) == 0 {
		return page
	}
	items := make([]domain.WatchHistoryItem, len(page.Items))
	copy(items, page.Items)
	for index := range items {
		if items[index].Cover != nil {
			cover := signer.SignedURL(*items[index].Cover)
			items[index].Cover = &cover
		}
		if items[index].Poster != nil {
			poster := signer.SignedURL(*items[index].Poster)
			items[index].Poster = &poster
		}
		if len(items[index].Actors) > 0 {
			actors := make([]domain.Actor, len(items[index].Actors))
			copy(actors, items[index].Actors)
			for actorIndex := range actors {
				actors[actorIndex].Avatar = signer.SignedURL(actors[actorIndex].Avatar)
			}
			items[index].Actors = actors
		}
	}
	page.Items = items
	return page
}
