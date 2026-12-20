package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

type panDirectoryStub struct {
	DriveManager
}

func (panDirectoryStub) FilesFor(_ context.Context, accountID, directoryID string, page int) (pan.FilePage, error) {
	if accountID != "account" || directoryID != "Vfolder-123" || page != 2 {
		return pan.FilePage{}, domain.E(domain.KindInvalid, "unexpected directory request", nil)
	}
	return pan.FilePage{
		Files: []pan.File{{ID: "file-1", Name: "video.mp4", Size: 10}},
		Path:  []pan.Directory{{ID: "0", Name: "PikPak"}, {ID: directoryID, Name: "Movies"}},
		Total: 1,
	}, nil
}

func (panDirectoryStub) SetMountsForAccount(_ context.Context, accountID string, directoryIDs []string) ([]domain.LibraryDirectory, error) {
	if accountID != "account" || len(directoryIDs) != 2 || directoryIDs[0] != "Vfolder-123" || directoryIDs[1] != "Vfolder-456" {
		return nil, domain.E(domain.KindInvalid, "unexpected directory request", nil)
	}
	return []domain.LibraryDirectory{
		{ID: "Vfolder-123", Name: "Movies", Path: "/Movies"},
		{ID: "Vfolder-456", Name: "Shows", Path: "/Shows"},
	}, nil
}

func panDirectoryRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := gin.New()
	router.Use(errorMiddleware(logger))
	router.GET("/accounts/:accountID/files", panAccountFilesHandler(panDirectoryStub{}))
	router.PUT("/accounts/:accountID/mounts", panAccountSetMountsHandler(panDirectoryStub{}))
	return router
}

func TestPanFilesAcceptsPikPakDirectoryID(t *testing.T) {
	router := panDirectoryRouter()
	request := httptest.NewRequest(http.MethodGet, "/accounts/account/files?directory_id=Vfolder-123&page=2", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var page panFilePageResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Files) != 1 || page.Files[0].ID != "file-1" {
		t.Fatalf("page = %+v", page)
	}
}

func TestPanSetMountsAcceptsPikPakDirectoryIDs(t *testing.T) {
	router := panDirectoryRouter()
	body := bytes.NewBufferString(`{"ids":["Vfolder-123","Vfolder-456"]}`)
	request := httptest.NewRequest(http.MethodPut, "/accounts/account/mounts", body)
	request.Header.Set("content-type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var directories []domain.LibraryDirectory
	if err := json.Unmarshal(recorder.Body.Bytes(), &directories); err != nil {
		t.Fatal(err)
	}
	if len(directories) != 2 || directories[0].ID != "Vfolder-123" || directories[1].ID != "Vfolder-456" {
		t.Fatalf("directories = %+v", directories)
	}
}
