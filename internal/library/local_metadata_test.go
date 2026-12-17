package library

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	scrapePkg "github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/tasks"
)

func TestApplyLocalMetadataModeQueuesAfterPublishedCheckpoint(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	film := lib.database.Movie.Create().SetCode("ABP-001").SetScrapeStatus(movie.ScrapeStatusPending).SaveX(ctx)
	body, err := tasks.EncodePayload(scrapePkg.Payload{
		MetadataPayload: scrapePkg.MetadataPayload{
			Source:  domain.LibrarySource{AccountID: "100", Directory: domain.LibraryDirectory{ID: "10"}},
			MovieID: film.ID, Code: film.Code, ScanTaskID: 9,
		},
		Completed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	published := lib.database.Task.Create().SetType(tasks.KindScrape.String()).
		SetResourceKey(fmt.Sprintf("movie:%d", film.ID)).SetPayload(body).SaveX(ctx)

	local := domain.LibrarySource{
		AccountID: domain.LocalAccountID,
		Directory: domain.LibraryDirectory{ID: t.TempDir(), Name: embyLocalDirectoryName},
	}
	lib.database.File.Create().SetFileID("local-video").SetName("ABP-001.mp4").SetSize(1).
		SetAccountID(local.AccountID).SetRootID(local.Directory.ID).SetMovieID(film.ID).ExecX(ctx)
	if err := lib.applyLocalMetadataMode(ctx, 7, domain.ScanPayload{Source: local}, []int{film.ID}); err != nil {
		t.Fatal(err)
	}
	jobs := lib.database.Task.Query().Where(task.TypeEQ(tasks.KindScrape.String())).AllX(ctx)
	if len(jobs) != 2 {
		t.Fatalf("scrape jobs=%d want 2: a published task must not block local metadata", len(jobs))
	}
	for _, job := range jobs {
		if job.ID == published.ID {
			continue
		}
		input, err := tasks.DecodePayload[scrapePkg.Payload](job.Payload)
		if err != nil || job.Status != task.StatusQueued || input.Source != local ||
			input.Rebuild || input.MovieID != film.ID || input.ScanTaskID != 7 || input.Code != film.Code {
			t.Fatalf("job=%+v payload=%+v err=%v", job, input, err)
		}
	}
}

func TestApplyLocalMetadataModeRebuildQueuesAllSourceMovies(t *testing.T) {
	lib, _, _ := libraryFixture(t)
	ctx := t.Context()
	root := t.TempDir()
	canonical, err := canonicalDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	local := domain.LibrarySource{
		AccountID: domain.LocalAccountID,
		Directory: domain.LibraryDirectory{ID: canonical, Name: "本地目录", Path: canonical},
	}
	done := lib.database.Movie.Create().SetCode("ABP-001").SetScrapeStatus(movie.ScrapeStatusDone).SetManualCode("ABP-001").SaveX(ctx)
	pending := lib.database.Movie.Create().SetCode("ABP-002").SetScrapeStatus(movie.ScrapeStatusPending).SaveX(ctx)
	for _, film := range []struct {
		id   int
		code string
	}{{done.ID, done.Code}, {pending.ID, pending.Code}} {
		lib.database.File.Create().SetFileID("local-" + film.code).SetName(film.code + ".mp4").SetSize(domain.MinVideoSize).
			SetAccountID(local.AccountID).SetRootID(local.Directory.ID).
			SetPath(filepath.Join(canonical, film.code+".mp4")).SetMovieID(film.id).ExecX(ctx)
	}
	payload := domain.ScanPayload{Source: local, Rebuild: true, MetadataOnly: true}
	if err := lib.applyLocalMetadataMode(ctx, 11, payload, nil); err != nil {
		t.Fatal(err)
	}
	jobs := lib.database.Task.Query().Where(task.TypeEQ(tasks.KindScrape.String())).AllX(ctx)
	if len(jobs) != 2 {
		t.Fatalf("scrape jobs = %d, want 2", len(jobs))
	}
	seen := make(map[int]scrapePkg.MetadataPayload, len(jobs))
	for _, job := range jobs {
		input, err := tasks.DecodePayload[scrapePkg.MetadataPayload](job.Payload)
		if err != nil || !input.Rebuild || input.Source != local || input.ScanTaskID != 11 {
			t.Fatalf("job=%+v payload=%+v err=%v", job, input, err)
		}
		seen[input.MovieID] = input
	}
	if seen[done.ID].Code != "ABP-001" || seen[done.ID].ManualCode != "ABP-001" || seen[pending.ID].Code != "ABP-002" {
		t.Fatalf("rebuild job payloads = %+v", seen)
	}
}
