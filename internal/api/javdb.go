package api

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/javdb"
)

// JavDBManager defines the contract for reading and saving the optional JavDB
// account used for category browsing.
type JavDBManager interface {
	JavDBConfig(context.Context) (javdb.Config, error)
	JavDBStatus(context.Context) (javdb.Status, error)
	UpdateJavDBConfig(context.Context, javdb.Config) error
}

func javdbConfigHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, err := manager.JavDBConfig(c.Request.Context())
		respond(c, cfg, err)
	}
}

func javdbStatusHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		status, err := manager.JavDBStatus(c.Request.Context())
		respond(c, status, err)
	}
}

func javdbUpdateHandler(manager JavDBManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, ok := bindJSON[javdb.Config](c)
		if !ok {
			return
		}
		if err := manager.UpdateJavDBConfig(c.Request.Context(), cfg); err != nil {
			c.Error(err)
			return
		}
		updated, err := manager.JavDBConfig(c.Request.Context())
		respond(c, updated, err)
	}
}
