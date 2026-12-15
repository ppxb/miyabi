package api

import (
	"context"

	"github.com/gin-gonic/gin"
)

// ServerSettings exposes the instance-wide external service address.
type ServerSettings interface {
	PublicURL() string
	UpdatePublicURL(context.Context, string) (string, error)
}

type serverSettingsBody struct {
	PublicURL string `json:"public_url" binding:"max=512"`
}

func serverSettingsGetHandler(server ServerSettings) gin.HandlerFunc {
	return func(c *gin.Context) {
		respond(c, serverSettingsBody{PublicURL: server.PublicURL()}, nil)
	}
}

func serverSettingsUpdateHandler(server ServerSettings) gin.HandlerFunc {
	return func(c *gin.Context) {
		body, ok := bindJSON[serverSettingsBody](c)
		if !ok {
			return
		}
		publicURL, err := server.UpdatePublicURL(c.Request.Context(), body.PublicURL)
		if err != nil {
			c.Error(err)
			return
		}
		respond(c, serverSettingsBody{PublicURL: publicURL}, nil)
	}
}
