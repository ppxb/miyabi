package library

import (
	"context"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
)

func TestMovieComputesScopeOnce(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	film := lib.database.Movie.Create().SetCode("ABP-778").SaveX(ctx)
	service := &Service{database: lib.database, drive: lib.drive}
	lib.database.File.Create().SetFileID("detail-once").SetName("ABP-778.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(enableTestLocalRoot(t, service)).
		SetPath("ABP-778.mp4").SetMovieID(film.ID).ExecX(ctx)
	calls := 0
	// Mimic the production Sources callback, which also reads the mounts.
	service.sources = func(ctx context.Context) ([]domain.LibrarySource, error) {
		calls++
		return lib.drive.Mounts(ctx)
	}
	if _, err := service.Movie(ctx, film.ID); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("movie detail resolved sources %d times, want 1", calls)
	}
}
