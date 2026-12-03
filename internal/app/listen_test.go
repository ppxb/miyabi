package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/config"
)

// Run must bind the listening socket before it queues startup side effects, so
// a port conflict fails immediately. The App has nil services on purpose: if
// Run still started the side effects first, it would panic instead of
// returning the bind error.
func TestRunFailsBeforeStartingSideEffectsWhenPortIsBusy(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()

	application := &App{
		cfg:    &config.Config{Listen: occupied.Addr().String()},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		server: &http.Server{Addr: occupied.Addr().String()},
	}

	err = application.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("expected listen error, got %v", err)
	}
}
