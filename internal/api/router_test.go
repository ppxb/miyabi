package api

import (
	"io"
	"log/slog"
	"testing"

	"github.com/gin-gonic/gin"
)

// NewRouter must not change gin's process-global mode; the entry point picks it.
func TestNewRouterKeepsCallerGinMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	NewRouter(Dependencies{
		Access: NewAccessGateService("", ""),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if gin.Mode() != gin.TestMode {
		t.Fatalf("NewRouter changed gin mode to %q", gin.Mode())
	}
}
