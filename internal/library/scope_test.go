package library

import (
	"context"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/tasks"
)

func enableTestLocalRoot(t *testing.T, service *Service) string {
	t.Helper()
	root, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	previous := service.localSources
	service.localSources = func(ctx context.Context) ([]domain.LocalScanTarget, error) {
		var targets []domain.LocalScanTarget
		var err error
		if previous != nil {
			targets, err = previous(ctx)
		}
		return append(targets, domain.LocalScanTarget{Path: root}), err
	}
	return root
}

func TestMoviesAggregateConfiguredSources(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	enabled := domain.LibrarySource{
		AccountID: "A",
		Directory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	lib := New(store.Client, nil, tasks.NewService(store.Client, tasks.NewRegistry()), nil, Options{
		Sources: func(context.Context) ([]domain.LibrarySource, error) {
			return []domain.LibrarySource{enabled}, nil
		},
	})

	createMovie := func(code, accountID, rootID, fileID string) int {
		film := store.Client.Movie.Create().SetCode(code).SaveX(ctx)
		store.Client.File.Create().SetFileID(fileID).SetName(code + ".mp4").SetSize(1024).
			SetAccountID(accountID).SetRootID(rootID).SetMovieID(film.ID).SaveX(ctx)
		return film.ID
	}
	inSource := createMovie("ABP-001", "A", "10", "file-a")
	inOther := createMovie("ABP-002", "B", "20", "file-b")
	root := enableTestLocalRoot(t, lib)
	inLocal := createMovie("ABP-003", domain.LocalAccountID, root, "file-local")
	createMovie("ABP-004", domain.LocalAccountID, root+"-disabled", "file-disabled")

	page, err := lib.Movies(ctx, 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 {
		t.Fatalf("total = %d, want 2", page.Total)
	}
	got := make(map[int]bool, len(page.Movies))
	for _, item := range page.Movies {
		got[item.ID] = true
	}
	if !got[inSource] || !got[inLocal] {
		t.Fatalf("missing expected movies: %v", got)
	}
	if got[inOther] {
		t.Fatal("movie from a non-enabled source leaked into the library")
	}
	local, err := lib.BrowseMovies(ctx, BrowseFilter{Source: "local"})
	if err != nil || local.Total != 1 || len(local.Movies) != 1 || local.Movies[0].ID != inLocal {
		t.Fatalf("local filter = %+v, %v", local, err)
	}
	lib.localSources = func(context.Context) ([]domain.LocalScanTarget, error) { return nil, nil }
	if page, err := lib.Movies(ctx, 1, 20); err != nil || page.Total != 1 || len(page.Movies) != 1 || page.Movies[0].ID != inSource {
		t.Fatalf("after disabling local root = %+v, %v", page, err)
	}
	if _, err := lib.Movie(ctx, inLocal); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("disabled local detail = %v", err)
	}
}

func TestDisabledCloudMountDoesNotRestoreScope(t *testing.T) {
	lib, record, _ := movieActionFixture(t)
	ctx := t.Context()
	lib.sources = func(context.Context) ([]domain.LibrarySource, error) { return nil, nil }
	page, err := lib.Movies(ctx, 1, 20)
	if err != nil || page.Total != 0 || len(page.Movies) != 0 || page.Source != nil || lib.Source(ctx) != nil {
		t.Fatalf("disabled mount = %+v, %v", page, err)
	}
	if _, err := lib.RescrapeMovie(ctx, record.ID, ""); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("disabled rescrape = %v", err)
	}
}

func TestStartScanQueuesEnabledSourcesWithoutDrive(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	enabled := domain.LibrarySource{
		AccountID: "A",
		Directory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	lib := New(store.Client, nil, tasks.NewService(store.Client, tasks.NewRegistry()), nil, Options{
		Sources: func(context.Context) ([]domain.LibrarySource, error) {
			return []domain.LibrarySource{enabled}, nil
		},
	})
	info, err := lib.StartScan(ctx)
	if err != nil || info.Source != enabled {
		t.Fatalf("start scan = %+v, %v", info, err)
	}
	if count := store.Client.Task.Query().CountX(ctx); count != 1 {
		t.Fatalf("queued %d scan tasks, want 1", count)
	}
}
