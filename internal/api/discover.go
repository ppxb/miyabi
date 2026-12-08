package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/catalogue"
	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	mediaimage "github.com/ppxb/miyabi/internal/image"
)

type CatalogueManager interface {
	Browse(context.Context, domain.BrowseOptions) ([]catalogue.Movie, error)
	BrowsePage(context.Context, domain.BrowseOptions) (catalogue.MoviePage, error)
	MovieDetail(context.Context, string) (catalogue.MovieDetail, error)
	MovieStates(context.Context, []catalogue.MovieIdentity) ([]catalogue.MovieStateItem, error)
	MagnetsByCode(ctx context.Context, code, javdbID string) ([]catalogue.Magnet, error)
	Media(context.Context, string) (domain.Media, error)
	DetailWithRecommendations(context.Context, string, string) (catalogue.MovieDetail, error)
	AttachRecommendations(context.Context, domain.MovieMetadata, *domain.MovieDetail)
	MagnetSourceSettings() []domain.SourceToggle
	UpdateMagnetSourceSettings(context.Context, []domain.SourceToggle) error
}

type ViewedManager interface {
	ViewedMovieIDs(context.Context) ([]string, error)
	AddViewedMovieIDs(context.Context, []string) error
}

// MediaFetcher downloads images for the image proxy.
type MediaFetcher interface {
	Media(context.Context, string) (domain.Media, error)
}

type discoverBrowseQuery struct {
	Zone       string   `form:"zone" binding:"excluded_with=EntityType,omitempty"`
	EntityType string   `form:"entity_type" binding:"required_with=EntityID,omitempty,oneof=actor series maker director"`
	EntityID   string   `form:"entity_id" binding:"required_with=EntityType"`
	Main       []string `form:"main" binding:"omitempty,dive,required"`
	TagIDs     []string `form:"tag_id" binding:"excluded_with=EntityType,omitempty,dive,required"`
	Year       string   `form:"year" binding:"excluded_with=EntityType,omitempty,len=4,numeric"`
	Month      string   `form:"month" binding:"excluded_with=EntityType,omitempty,oneof=1 2 3 4 5 6 7 8 9 10 11 12"`
	Sort       string   `form:"sort,default=hit" binding:"oneof=hit release score update want_watch_count watched_count"`
	Order      string   `form:"order,default=desc" binding:"oneof=asc desc"`
	Page       int      `form:"page,default=1" binding:"min=1"`
	Limit      int      `form:"limit,default=20" binding:"min=1,max=100"`
}

type discoverTagsQuery struct {
	Zone string `form:"zone,default=censored"`
}

func (q discoverBrowseQuery) validate() error {
	if err := validateDiscoverZone(q.Zone); err != nil {
		return err
	}
	for _, main := range q.Main {
		if !domain.IsMainCategory(main) {
			return fmt.Errorf("通用筛选无效：%s", main)
		}
	}
	return nil
}

func (q discoverTagsQuery) validate() error {
	return validateDiscoverZone(q.Zone)
}

func validateDiscoverZone(zone string) error {
	if zone != "" && !domain.IsMovieZone(zone) {
		return fmt.Errorf("影片分区无效：%s", zone)
	}
	return nil
}

type movieURI struct {
	ID string `uri:"id" binding:"required"`
}

type movieStatesInput struct {
	Movies []catalogue.MovieIdentity `json:"movies" binding:"required,min=1,max=100,dive"`
}

func discoverMovieStatesHandler(discover CatalogueManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		input, ok := bindJSON[movieStatesInput](c)
		if !ok {
			return
		}
		states, err := discover.MovieStates(c.Request.Context(), input.Movies)
		respond(c, states, err)
	}
}

type imageQuery struct {
	URL   string `form:"url" binding:"required,url"`
	Width int    `form:"w" binding:"omitempty,min=1,max=1600"`
}

func discoverTagsHandler(discover CatalogueManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[discoverTagsQuery](c)
		if !ok {
			return
		}
		if err := query.validate(); err != nil {
			c.Error(badRequest(err))
			return
		}
		tagger, ok := discover.(interface {
			Tags(context.Context, domain.Zone) ([]domain.TagCategory, error)
		})
		if !ok {
			respond(c, nil, domain.E(domain.KindUnexpected, "JavDB 分类不可用", nil))
			return
		}
		categories, err := tagger.Tags(c.Request.Context(), domain.Zone(query.Zone))
		respond(c, categories, err)
	}
}

func discoverBrowseHandler(discover CatalogueManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[discoverBrowseQuery](c)
		if !ok {
			return
		}
		if err := query.validate(); err != nil {
			c.Error(badRequest(err))
			return
		}
		page, err := discover.BrowsePage(c.Request.Context(), domain.BrowseOptions{
			// Only category browse (zone/tag/year/month) may use the account
			// token; latest/upcoming and entity listings stay anonymous.
			UseAccount: query.EntityType == "" && (query.Zone != "" || len(query.TagIDs) > 0 || query.Year != "" || query.Month != ""),
			Zone:       domain.Zone(query.Zone),
			EntityType: domain.EntityType(query.EntityType),
			EntityID:   query.EntityID,
			Main:       query.Main,
			TagIDs:     query.TagIDs,
			Year:       query.Year,
			Month:      query.Month,
			Sort:       query.Sort,
			Order:      query.Order,
			Page:       query.Page,
			Limit:      query.Limit,
		})
		if err != nil {
			respond(c, nil, err)
			return
		}
		trimBrowseMovies(page.Movies)
		respond(c, page, nil)
	}
}

// trimBrowseMovies keeps browse pages to the fields their cards need. Cast,
// tags, previews and plot belong to the detail response, which is fetched when
// a card opens; dropping them here avoids transferring them twice.
func trimBrowseMovies(movies []catalogue.Movie) {
	for i := range movies {
		movie := &movies[i]
		movie.Plot = ""
		movie.PreviewImages = []domain.PreviewImage{}
		movie.PreviewVideo = ""
		movie.MagnetsCount = 0
		movie.HasPreview = false
		movie.Actors = []domain.Actor{}
		movie.Tags = []domain.Tag{}
		movie.FieldSources = nil
	}
}

type discoverMovieQuery struct {
	Code    string `form:"code" binding:"omitempty,max=200"`
	JavdbID string `form:"javdb_id" binding:"omitempty,max=64"`
}

func discoverMovieHandler(discover CatalogueManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[movieURI](c)
		if !ok {
			return
		}
		query, ok := bindQuery[discoverMovieQuery](c)
		if !ok {
			return
		}
		detailID := uri.ID
		if query.JavdbID != "" {
			detailID = query.JavdbID
		}
		detail, err := discover.DetailWithRecommendations(c.Request.Context(), detailID, query.Code)
		respond(c, detail, err)
	}
}

type discoverMagnetsQuery struct {
	Code    string `form:"code" binding:"omitempty,max=200"`
	JavdbID string `form:"javdb_id" binding:"omitempty,max=64"`
}

func discoverMagnetsHandler(discover CatalogueManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[movieURI](c)
		if !ok {
			return
		}
		query, ok := bindQuery[discoverMagnetsQuery](c)
		if !ok {
			return
		}
		// Magnets are looked up by code only, like the discover identity; the
		// path id is the code for clients that omit it.
		code := codeid.Normalize(query.Code)
		if code == "" {
			code = codeid.Normalize(uri.ID)
		}
		if !codeid.Valid(code) {
			respond(c, nil, domain.E(domain.KindInvalid, "缺少有效番号，无法查询磁力", nil))
			return
		}
		magnets, err := discover.MagnetsByCode(c.Request.Context(), code, query.JavdbID)
		respond(c, magnets, err)
	}
}

func imageHandler(discover MediaFetcher, images *mediaimage.Cache) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[imageQuery](c)
		if !ok {
			return
		}
		media, err := images.Thumbnail(c.Request.Context(), query.URL, query.Width, discover.Media)
		if err != nil {
			c.Error(err)
			return
		}
		sum := sha256.Sum256(media.Body)
		etag := `"` + hex.EncodeToString(sum[:]) + `"`
		c.Header("ETag", etag)
		c.Header("Cache-Control", "private, max-age=86400")
		if etagMatches(c.Request.Header.Values("If-None-Match"), etag) {
			c.Status(http.StatusNotModified)
			return
		}
		c.Data(http.StatusOK, media.ContentType, media.Body)
	}
}

type addViewedInput struct {
	IDs []string `json:"ids" binding:"required,min=1,max=1000"`
}

func discoverViewedHandler(viewed ViewedManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		ids, err := viewed.ViewedMovieIDs(c.Request.Context())
		respond(c, ids, err)
	}
}

func discoverAddViewedHandler(viewed ViewedManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		input, ok := bindJSON[addViewedInput](c)
		if !ok {
			return
		}
		err := viewed.AddViewedMovieIDs(c.Request.Context(), input.IDs)
		respond(c, nil, err)
	}
}
