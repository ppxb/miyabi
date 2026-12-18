package api

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/emby"
)

// MediaServerManager defines the contract for reading, saving, and testing media server settings.
type MediaServerManager interface {
	Config(context.Context, string) (emby.Config, error)
	RetryPending(context.Context) error
	UpdateConfig(context.Context, string, emby.Config) error
	Test(context.Context, string, emby.Config) (emby.ServerInfo, error)
}

func mediaServerConfigHandler(manager MediaServerManager, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, err := manager.Config(c.Request.Context(), kind)
		respond(c, cfg, err)
	}
}

func mediaServerUpdateHandler(manager MediaServerManager, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, ok := bindJSON[emby.Config](c)
		if !ok {
			return
		}
		if err := manager.UpdateConfig(c.Request.Context(), kind, cfg); err != nil {
			c.Error(err)
			return
		}
		updated, err := manager.Config(c.Request.Context(), kind)
		respond(c, updated, err)
	}
}

func mediaServerTestHandler(manager MediaServerManager, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var cfg emby.Config
		if c.Request.ContentLength != 0 {
			bodyConfig, ok := bindJSON[emby.Config](c)
			if !ok {
				return
			}
			cfg = bodyConfig
		} else {
			var err error
			cfg, err = manager.Config(c.Request.Context(), kind)
			if err != nil {
				c.Error(err)
				return
			}
		}
		info, err := manager.Test(c.Request.Context(), kind, cfg)
		respond(c, info, err)
	}
}
