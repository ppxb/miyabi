package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"

	"github.com/ppxb/miyabi/internal/domain"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	lib "github.com/ppxb/miyabi/internal/library"
)

type LibraryManager interface {
	ViewedManager
	Movies(context.Context, int, int) (lib.Page, error)
	BrowseMovies(context.Context, lib.BrowseFilter) (lib.Page, error)
	FilterOptions(context.Context) (lib.FilterOptions, error)
	TopRated(context.Context, int) ([]lib.Movie, error)
	Movie(context.Context, int) (lib.MovieDetail, error)
	Preview(context.Context, int, int) (domain.ImageCandidate, error)
	StartScan(context.Context) (domain.TaskInfo, error)
	StartRebuild(context.Context) (domain.TaskInfo, error)
	StartIncrementalSync(context.Context) (int, error)
	PendingCount(context.Context) (int, error)
	RescrapeMovie(context.Context, int, string) (domain.TaskInfo, error)
	RescrapeFailed(context.Context) (created, reused, skipped int, err error)
	FailedRescrapeCount(context.Context) (int, error)
}

func libraryMovieScrapeHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			ID int `uri:"id" binding:"min=1"`
		}](c)
		if !ok {
			return
		}
		input, ok := bindJSON[struct {
			Code string `json:"code" binding:"max=120"`
		}](c)
		if !ok {
			return
		}
		job, err := library.RescrapeMovie(c.Request.Context(), uri.ID, input.Code)
		accepted(c, job, err)
	}
}

func libraryRebuildHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		job, err := library.StartRebuild(c.Request.Context())
		accepted(c, job, err)
	}
}

func libraryScrapeFailedHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		created, reused, skipped, err := library.RescrapeFailed(c.Request.Context())
		respond(c, gin.H{"created": created, "reused": reused, "skipped": skipped}, err)
	}
}

func libraryScrapeFailedCountHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		count, err := library.FailedRescrapeCount(c.Request.Context())
		respond(c, gin.H{"count": count}, err)
	}
}

func libraryPendingHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		count, err := library.PendingCount(c.Request.Context())
		respond(c, gin.H{"count": count}, err)
	}
}

func libraryTopRatedHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			Limit int `form:"limit,default=12" binding:"min=1,max=50"`
		}](c)
		if !ok {
			return
		}
		movies, err := library.TopRated(c.Request.Context(), query.Limit)
		respond(c, movies, err)
	}
}

func libraryBrowseHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			Query        string   `form:"q"`
			Sort         string   `form:"sort,default=recent"`
			Source       string   `form:"source"`
			ScrapeStatus string   `form:"status"`
			HighRated    bool     `form:"high"`
			ActorNames   []string `form:"actor"`
			MakerNames   []string `form:"maker"`
			SeriesNames  []string `form:"series"`
			Page         int      `form:"page,default=1" binding:"min=1"`
			Limit        int      `form:"limit,default=20" binding:"min=1,max=100"`
		}](c)
		if !ok {
			return
		}
		filter := lib.BrowseFilter{
			Query:        query.Query,
			Sort:         query.Sort,
			Source:       query.Source,
			ScrapeStatus: query.ScrapeStatus,
			HighRated:    query.HighRated,
			ActorNames:   query.ActorNames,
			MakerNames:   query.MakerNames,
			SeriesNames:  query.SeriesNames,
			Page:         query.Page,
			Limit:        query.Limit,
		}
		movies, err := library.BrowseMovies(c.Request.Context(), filter)
		respond(c, movies, err)
	}
}

func libraryFilterOptionsHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		options, err := library.FilterOptions(c.Request.Context())
		respond(c, options, err)
	}
}

func libraryMovieHandler(library LibraryManager, discover CatalogueManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			ID int `uri:"id" binding:"min=1"`
		}](c)
		if !ok {
			return
		}
		detail, err := library.Movie(c.Request.Context(), uri.ID)
		if err == nil {
			// Recommendations come from the saved metadata and the local library,
			// matching the discover detail without a catalogue request.
			discover.AttachRecommendations(c.Request.Context(), domain.MovieMetadata{Detail: detail.MovieDetail}, &detail.MovieDetail)
		}
		respond(c, detail, err)
	}
}

var errPreviewWidth = errors.New("preview width must be 320 or 480")

// previewWidth maps the requested preview variant to a width; zero means the
// original image.
func previewWidth(raw string) (int, bool) {
	switch raw {
	case "":
		return 0, true
	case "320":
		return 320, true
	case "480":
		return 480, true
	default:
		return 0, false
	}
}

func libraryPreviewHandler(library LibraryManager, metadata MetadataManager, images *mediaimage.Cache) gin.HandlerFunc {
	var requests singleflight.Group
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			ID    int `uri:"id" binding:"min=1"`
			Index int `uri:"index" binding:"min=0"`
		}](c)
		if !ok {
			return
		}
		width, ok := previewWidth(c.Query("w"))
		if !ok {
			c.Error(badRequest(errPreviewWidth))
			return
		}
		candidate, err := library.Preview(c.Request.Context(), uri.ID, uri.Index)
		if err != nil {
			c.Error(err)
			return
		}
		if c.Query("thumb") == "1" && candidate.Thumbnail != "" {
			candidate.URL = candidate.Thumbnail
		}
		// Concurrent requesters share one provider fetch, and resized variants are
		// cached on disk. A caller that leaves must not cancel the shared work.
		fetchCtx := context.WithoutCancel(c.Request.Context())
		key := candidate.Provider + "\x00" + mediaimage.ThumbnailKey(candidate.URL, width)
		value, err, _ := requests.Do(key, func() (any, error) {
			if width <= 0 {
				return metadata.Image(fetchCtx, candidate)
			}
			return images.Thumbnail(fetchCtx, candidate.URL, width, func(ctx context.Context, url string) (domain.Media, error) {
				request := candidate
				request.URL = url
				return metadata.Image(ctx, request)
			})
		})
		if err != nil {
			c.Error(err)
			return
		}
		media, _ := value.(domain.Media)
		sum := sha256.Sum256(media.Body)
		etag := `"` + hex.EncodeToString(sum[:]) + `"`
		c.Header("ETag", etag)
		c.Header("Cache-Control", "private, max-age=3600")
		if etagMatches(c.Request.Header.Values("If-None-Match"), etag) {
			c.Status(http.StatusNotModified)
			return
		}
		c.Data(http.StatusOK, media.ContentType, media.Body)
	}
}

type ArtworkReader interface {
	Artwork(string) ([]byte, error)
}

func libraryArtworkHandler(artwork ArtworkReader) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			Key string `uri:"key" binding:"required,len=64,hexadecimal"`
		}](c)
		if !ok {
			return
		}
		body, err := artwork.Artwork(uri.Key)
		if err != nil {
			c.Error(err)
			return
		}
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		c.Data(http.StatusOK, "image/jpeg", body)
	}
}

type libraryPageQuery struct {
	Page  int `form:"page,default=1" binding:"min=1"`
	Limit int `form:"limit,default=20" binding:"min=1,max=100"`
}

func libraryMoviesHandler(library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[libraryPageQuery](c)
		if !ok {
			return
		}
		movies, err := library.Movies(c.Request.Context(), query.Page, query.Limit)
		respond(c, movies, err)
	}
}

func libraryScanHandler(library LibraryManager, emby EmbyManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := emby.RetryPending(c.Request.Context()); err != nil {
			c.Error(err)
			return
		}
		task, err := library.StartScan(c.Request.Context())
		accepted(c, task, err)
	}
}
