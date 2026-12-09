package scrape

import (
	"context"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestDirectoriesListsEveryDirectory(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	source := domain.LibrarySource{AccountID: "acc-1", Directory: domain.LibraryDirectory{ID: "10"}}
	film := store.Client.Movie.Create().SetCode("ABP-002").SaveX(ctx)
	store.Client.File.Create().SetFileID("vid-1").SetName("ABP-002-CD1.mp4").SetSize(domain.MinVideoSize).
		SetParentID("20").SetAccountID("acc-1").SetRootID("10").SetMovie(film).ExecX(ctx)
	store.Client.File.Create().SetFileID("vid-2").SetName("ABP-002-CD2.mp4").SetSize(domain.MinVideoSize).
		SetParentID("30").SetAccountID("acc-1").SetRootID("10").SetMovie(film).ExecX(ctx)

	listings := map[string][]pan.File{
		"20": {{ID: "vid-1", Name: "ABP-002-CD1.mp4", Size: domain.MinVideoSize}},
		"30": {{ID: "vid-2", Name: "ABP-002-CD2.mp4", Size: domain.MinVideoSize}},
	}
	sess := &mockSession{
		source: source,
		listFunc: func(_ context.Context, dirID string, _ int) (pan.FilePage, error) {
			files := listings[dirID]
			return pan.FilePage{Total: len(files), Files: files, Path: []pan.Directory{{ID: "10"}, {ID: dirID}}}, nil
		},
	}
	service := &Service{db: store.Client, dirCache: make(map[string]dirCacheEntry)}
	dirs, err := service.Directories(ctx, sess, MetadataPayload{Source: source, MovieID: film.ID, Code: film.Code})
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 2 || len(dirs[0].Files) != 1 || dirs[0].Files[0].ID != "vid-1" ||
		len(dirs[1].Files) != 1 || dirs[1].Files[0].ID != "vid-2" {
		t.Fatalf("directories = %+v", dirs)
	}
	if sess.listCalls.Load() != 2 {
		t.Fatalf("list calls = %d, want 2", sess.listCalls.Load())
	}
}
