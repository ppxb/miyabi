package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
)

type linkOffline struct {
	OfflineManager
	accountID   string
	directoryID string
	link        string
}

func (m *linkOffline) AcceptLink(_ context.Context, accountID, directoryID, link string) (domain.OfflineSubmission, error) {
	m.accountID, m.directoryID, m.link = accountID, directoryID, link
	return domain.OfflineSubmission{TaskID: 9, Hash: "fixture-hash"}, nil
}

func TestOfflineLinkAddValidatesAndAccepts(t *testing.T) {
	m := &linkOffline{}
	router := gin.New()
	router.Use(errorMiddleware(slog.New(slog.NewTextHandler(io.Discard, nil))))
	router.POST("/offline/tasks", offlineLinkAddHandler(m))

	valid := `{"account_id":"account-1","directory_id":"dir-1","link":"magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/offline/tasks", strings.NewReader(valid)))
	if w.Code != http.StatusAccepted || m.accountID != "account-1" || m.directoryID != "dir-1" || !strings.Contains(m.link, "btih:") {
		t.Fatalf("accepted link = %d %s %+v", w.Code, w.Body.String(), m)
	}

	for _, body := range []string{
		`{"directory_id":"dir-1","link":"magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`,
		`{"account_id":"account-1","directory_id":"dir-1"}`,
	} {
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/offline/tasks", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid link body %s = %d %s", body, w.Code, w.Body.String())
		}
	}
}
