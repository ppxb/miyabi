package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/domain"
	lib "github.com/ppxb/miyabi/internal/library"
)

// ActorManager exposes the canonical actor read model.
type ActorManager interface {
	Catalog(context.Context, actors.CatalogFilter) (actors.Page, error)
	Detail(context.Context, int) (actors.Detail, error)
	FetchImage(context.Context, int, int) ([]byte, error)
	FetchAvatar(context.Context, int, int) ([]byte, error)
	Settings(context.Context) ([]domain.SourceToggle, error)
	UpdateSettings(context.Context, []domain.SourceToggle) error
	RebuildIdentities(context.Context) (int, error)
}

func actorRebuildHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		profiles, err := manager.RebuildIdentities(c.Request.Context())
		respond(c, gin.H{"profiles": profiles}, err)
	}
}

func actorSourceSettingsHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		settings, err := manager.Settings(c.Request.Context())
		respond(c, settings, err)
	}
}

func actorSourceUpdateHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		settings, ok := bindJSON[[]domain.SourceToggle](c)
		if !ok {
			return
		}
		if err := manager.UpdateSettings(c.Request.Context(), settings); err != nil {
			c.Error(err)
			return
		}
		result, err := manager.Settings(c.Request.Context())
		respond(c, result, err)
	}
}

func actorListHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		query, ok := bindQuery[struct {
			Query  string `form:"q"`
			Page   int    `form:"page,default=1" binding:"min=1"`
			Limit  int    `form:"limit,default=40" binding:"min=1,max=100"`
			Follow string `form:"follow" binding:"omitempty,oneof=followed unfollowed"`
		}](c)
		if !ok {
			return
		}
		var following *bool
		if query.Follow != "" {
			value := query.Follow == "followed"
			following = &value
		}
		result, err := manager.Catalog(c.Request.Context(), actors.CatalogFilter{
			Query:     query.Query,
			Following: following,
			Page:      query.Page,
			Limit:     query.Limit,
		})
		respond(c, result, err)
	}
}

// actorURI is the canonical actor id (ActorProfile id) in /api/actors/:key.
type actorURI struct {
	ID int `uri:"key" binding:"required,min=1"`
}

type actorDetailResponse struct {
	actors.Detail
	Films lib.Page `json:"films"`
}

func actorDetailHandler(manager ActorManager, library LibraryManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[actorURI](c)
		if !ok {
			return
		}
		query, ok := bindQuery[struct {
			Page  int `form:"page,default=1" binding:"min=1"`
			Limit int `form:"limit,default=20" binding:"min=1,max=100"`
		}](c)
		if !ok {
			return
		}
		detail, err := manager.Detail(c.Request.Context(), uri.ID)
		if err != nil {
			c.Error(err)
			return
		}
		films, err := library.BrowseMovies(c.Request.Context(), lib.BrowseFilter{
			ActorNames: detail.Names,
			Sort:       "release",
			Page:       query.Page,
			Limit:      query.Limit,
		})
		if err != nil {
			c.Error(err)
			return
		}
		respond(c, actorDetailResponse{Detail: detail, Films: films}, nil)
	}
}

func actorImageHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[struct {
			actorURI
			Index int `uri:"index" binding:"min=0,max=999"`
		}](c)
		if !ok {
			return
		}
		data, err := manager.FetchImage(c.Request.Context(), uri.ID, uri.Index)
		writeActorImage(c, data, err)
	}
}

var errAvatarWidth = errors.New("avatar width must be 128 or 256")

func actorAvatarHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[actorURI](c)
		if !ok {
			return
		}
		width, ok := avatarWidth(c.Query("w"))
		if !ok {
			c.Error(badRequest(errAvatarWidth))
			return
		}
		data, err := manager.FetchAvatar(c.Request.Context(), uri.ID, width)
		writeActorImage(c, data, err)
	}
}

// avatarWidth maps the requested variant to a width; zero means the original.
func avatarWidth(raw string) (int, bool) {
	switch raw {
	case "":
		return 0, true
	case "128":
		return 128, true
	case "256":
		return 256, true
	default:
		return 0, false
	}
}

func writeActorImage(c *gin.Context, data []byte, err error) {
	if err != nil {
		if domain.IsKind(err, domain.KindNotFound) {
			// Cache misses briefly: the avatar lookup itself is not cached, so a
			// no-store 404 would make every pagination retry the upstream search.
			c.Header("Cache-Control", "private, max-age=300")
			c.Status(http.StatusNotFound)
			return
		}
		c.Error(err)
		return
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, max-age=86400")
	if etagMatches(c.Request.Header.Values("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, http.DetectContentType(data), data)
}

// etagMatches applies the weak comparison If-None-Match requires.
func etagMatches(headers []string, etag string) bool {
	for _, header := range headers {
		for _, candidate := range strings.Split(header, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || candidate == etag || strings.TrimPrefix(candidate, "W/") == etag {
				return true
			}
		}
	}
	return false
}
