package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/ppxb/miyabi/internal/actors"
	"github.com/ppxb/miyabi/internal/domain"
)

// ActorManager exposes the canonical actor read model.
type ActorManager interface {
	Catalog(context.Context, actors.CatalogFilter) (actors.Page, error)
	Detail(context.Context, int) (actors.Detail, error)
	Works(context.Context, int, int, int) (actors.WorksPage, error)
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
			Sort   string `form:"sort" binding:"omitempty,oneof=name movie_count"`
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
			Sort:      query.Sort,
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

func actorDetailHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[actorURI](c)
		if !ok {
			return
		}
		detail, err := manager.Detail(c.Request.Context(), uri.ID)
		respond(c, detail, err)
	}
}

type filteredActorWorks interface {
	WorksFiltered(context.Context, int, int, int, actors.WorksFilter) (actors.WorksPage, error)
}

func actorWorksHandler(manager ActorManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		uri, ok := bindURI[actorURI](c)
		if !ok {
			return
		}
		query, ok := bindQuery[struct {
			Page   int    `form:"page,default=1" binding:"min=1,max=100000000"`
			Limit  int    `form:"limit,default=8" binding:"min=1,max=50"`
			Filter string `form:"filter" binding:"omitempty,oneof=in_library not_in_library"`
		}](c)
		if !ok {
			return
		}
		filter := actors.WorksFilter(query.Filter)
		var result actors.WorksPage
		var err error
		if filter != actors.WorksFilterAll {
			if filtered, ok := manager.(filteredActorWorks); ok {
				result, err = filtered.WorksFiltered(c.Request.Context(), uri.ID, query.Page, query.Limit, filter)
			} else {
				result, err = manager.Works(c.Request.Context(), uri.ID, query.Page, query.Limit)
			}
		} else {
			result, err = manager.Works(c.Request.Context(), uri.ID, query.Page, query.Limit)
		}
		respond(c, result, err)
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

var errAvatarWidth = errors.New("头像宽度仅支持 128 或 256")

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
	writeCachedImage(c, data, http.DetectContentType(data), 86400)
}
