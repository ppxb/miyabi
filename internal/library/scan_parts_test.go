package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/export"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestScanRepairsReportedLetterPartsAndExportsInOrder(t *testing.T) {
	lib, client := panConcurrencyFixture(t)
	ctx, source := t.Context(), firstMountedSource(t, lib.drive)
	cfg := export.Config{EmbyDir: t.TempDir(), PublicURL: "http://localhost"}
	lib.scanner = scan.New(lib.drive, lib.database, lib.images, lib.tasks, export.NewManager(cfg), func(context.Context) error { return nil })
	// The real 115 sample lists B first; each part is also on a separate page.
	videos := []pan.File{
		{ID: "3537613304031610685", ParentID: "parts", Name: "onsd-340B.mp4", Size: 914101803},
		{ID: "3537613304031610684", ParentID: "parts", Name: "onsd-340A.mp4", Size: 1899803752},
	}
	for _, video := range videos {
		code := scan.IdentifyVideo(video).Code
		film := lib.database.Movie.Create().SetCode(code).SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
		lib.database.File.Create().SetFileID(video.ID).SetName(video.Name).SetSize(video.Size).
			SetParentID(video.ParentID).SetAccountID(source.AccountID).SetRootID(source.Directory.ID).
			SetPath("/Movies/onsd-340/" + video.Name).SetMovie(film).ExecX(ctx)
		if _, err := export.WriteMedia(export.Config{EmbyDir: cfg.EmbyDir, PublicURL: cfg.PublicURL, STRMToken: ""}, code, nfo.Movie{Code: code}, []pan.File{video}, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	client.list = func(_ context.Context, _, id string, offset, _ int) (pan.FilePage, error) {
		if id == source.Directory.ID {
			return pan.FilePage{Files: []pan.File{{ID: "parts", Name: "onsd-340", IsDirectory: true}}, Total: 1,
				Path: []pan.Directory{{ID: source.Directory.ID}}}, nil
		}
		if id != "parts" || offset >= len(videos) {
			return pan.FilePage{}, fmt.Errorf("unexpected directory page %s/%d", id, offset)
		}
		return pan.FilePage{Files: videos[offset : offset+1], Total: 2, HasMore: new(offset == 0),
			Path: []pan.Directory{{ID: source.Directory.ID}, {ID: "parts"}}}, nil
	}
	for attempt := range 2 {
		body, _ := tasks.EncodePayload(domain.ScanPayload{Source: source})
		job := lib.database.Task.Create().SetType("scan").SetPayload(body).SaveX(ctx)
		if err := lib.Scan(ctx, tasks.Job{ID: job.ID, Payload: job.Payload}); err != nil {
			t.Fatal(err)
		}
		film := lib.database.Movie.Query().WithFiles().OnlyX(ctx)
		if film.Code != "ONSD-340" || len(film.Edges.Files) != 2 || lib.database.File.Query().CountX(ctx) != 2 {
			t.Fatalf("rescan %d did not group the original files: %+v", attempt, film)
		}
		child := lib.database.Task.Query().Where(task.TypeEQ("scrape")).OnlyX(ctx)
		input, err := tasks.DecodePayload[scrape.MetadataPayload](child.Payload)
		if err != nil || input.Code != film.Code || input.MovieID != film.ID {
			t.Fatalf("wrong scrape identity: %+v, %v", input, err)
		}
		progress, err := tasks.DecodePayload[domain.ScanPayload](lib.database.Task.GetX(ctx, job.ID).Payload)
		if err != nil || progress.Scan.Movies != 1 || progress.Scan.MatchedFiles != 2 ||
			progress.Scan.Stage != "done" || len(progress.ObsoleteCodes) != 0 {
			t.Fatalf("wrong scan progress: %+v, %v", progress, err)
		}
		if attempt == 0 && progress.Scan.RemovedMovies != 2 {
			t.Fatalf("old records were not counted: %+v", progress.Scan)
		}
	}
	for _, old := range []string{"ONSD-340A", "ONSD-340B"} {
		if _, err := os.Stat(export.EmbyMovieDir(cfg.EmbyDir, old)); !os.IsNotExist(err) {
			t.Fatalf("obsolete export %s remains: %v", old, err)
		}
	}
	film := lib.database.Movie.Query().WithFiles().OnlyX(ctx)
	var files []pan.File
	for _, file := range film.Edges.Files {
		files = append(files, pan.File{ID: file.FileID, Name: file.Name})
	}
	if _, err := export.WriteMedia(export.Config{EmbyDir: cfg.EmbyDir, PublicURL: cfg.PublicURL, STRMToken: ""}, film.Code, nfo.Movie{Code: film.Code}, files, nil, nil); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{videos[1].ID, videos[0].ID} {
		name := fmt.Sprintf("ONSD-340-cd%d.strm", i+1)
		body, err := os.ReadFile(filepath.Join(export.EmbyMovieDir(cfg.EmbyDir, film.Code), name))
		if err != nil || !strings.Contains(string(body), "/"+want+"\n") {
			t.Fatalf("incorrect part order in %s: %s, %v", name, body, err)
		}
	}
}
