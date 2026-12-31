package library

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/ent/task"
	"github.com/ppxb/miyabi/internal/library/scan"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/tasks"
)

func movieActionFixture(t *testing.T) (*libraryTestService, *ent.Movie, domain.ScanPayload) {
	t.Helper()
	lib, queued, payload := libraryFixture(t)
	if err := indexScanPage(t.Context(), lib, queued.ID, "initial", "/Movies", []scan.Video{fixtureVideo("101", "ABP-001.mp4")}, &payload); err != nil {
		t.Fatal(err)
	}
	lib.database.Task.UpdateOneID(queued.ID).SetStatus(task.StatusDone).ExecX(t.Context())
	record := lib.database.Movie.Query().OnlyX(t.Context())
	record = record.Update().SetScrapeStatus(movie.ScrapeStatusDone).SetTitle("old title").
		SetCover("old-cover").SetPoster("old-poster").SetFanarts([]string{"old-fanart"}).
		SetMetadata(&nfo.Movie{Code: record.Code, Title: "old title"}).
		SetMetadataSnapshot(&domain.MetadataSnapshot{Code: record.Code, AccountID: payload.Source.AccountID, DirectoryID: payload.Source.Directory.ID}).SaveX(t.Context())
	return lib, record, payload
}

func TestSetMovieFavoriteFiltersBrowse(t *testing.T) {
	lib, record, _ := movieActionFixture(t)
	if favorite, err := lib.SetMovieFavorite(t.Context(), record.ID, true); err != nil || !favorite {
		t.Fatalf("set favorite = %v err=%v", favorite, err)
	}
	page, err := lib.BrowseMovies(t.Context(), BrowseFilter{Page: 1, Limit: 20, Favorite: true})
	if err != nil || page.Total != 1 || len(page.Movies) != 1 || page.Movies[0].ID != record.ID || !page.Movies[0].Favorite {
		t.Fatalf("favorite browse: %+v err=%v", page, err)
	}
	all, err := lib.BrowseMovies(t.Context(), BrowseFilter{Page: 1, Limit: 20})
	if err != nil || all.Total != 1 || !all.Movies[0].Favorite {
		t.Fatalf("browse favorite flag: %+v err=%v", all, err)
	}
	if favorite, err := lib.SetMovieFavorite(t.Context(), record.ID, false); err != nil || favorite {
		t.Fatalf("unset favorite = %v err=%v", favorite, err)
	}
	page, err = lib.BrowseMovies(t.Context(), BrowseFilter{Page: 1, Limit: 20, Favorite: true})
	if err != nil || page.Total != 0 || len(page.Movies) != 0 {
		t.Fatalf("favorite browse after unset: %+v err=%v", page, err)
	}
	if _, err := lib.SetMovieFavorite(t.Context(), 999999, true); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("missing movie error = %v, want not found", err)
	}
}

func TestMovieRescrapeIsFreshScopedAndDeduplicated(t *testing.T) {
	lib, record, source := movieActionFixture(t)
	other := lib.database.Movie.Create().SetCode("IPX-002").SetScrapeStatus(movie.ScrapeStatusDone).SaveX(t.Context())
	var wg sync.WaitGroup
	results := make(chan domain.TaskInfo, 4)
	for range 4 {
		wg.Go(func() {
			info, err := lib.RescrapeMovie(t.Context(), record.ID, "")
			if err != nil {
				t.Error(err)
				return
			}
			results <- info
		})
	}
	wg.Wait()
	close(results)
	var id int
	for info := range results {
		if id != 0 && info.ID != id {
			t.Fatalf("duplicate workflow: %d != %d", info.ID, id)
		}
		id = info.ID
		if info.MovieID != record.ID || info.Code != record.Code || !info.Rebuild || info.Status != "queued" || info.Scan.MetadataTotal != 1 || info.Source != source.Source {
			t.Fatalf("wrong single-movie workflow: %+v", info)
		}
	}
	child := lib.database.Task.Query().Where(task.TypeEQ("scrape")).OnlyX(t.Context())
	input, err := tasks.DecodePayload[scrape.Payload](child.Payload)
	if err != nil || input.MovieID != record.ID || !input.Rebuild || input.MetadataReady || input.Artwork != nil {
		t.Fatalf("not a fresh JavDB-aware job: %+v, %v", input, err)
	}
	if lib.database.Movie.GetX(t.Context(), other.ID).ScrapeStatus != movie.ScrapeStatusDone {
		t.Fatal("rescrape modified a different movie")
	}
	if _, err := lib.RescrapeMovie(t.Context(), record.ID, "IPX-123"); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("correction while scraping: %v", err)
	}
}

func TestMovieRescrapeDoesNotBlockMountEnqueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lib, record, _ := movieActionFixture(t)
		client := stubOf(t, lib.drive)
		client.list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
			return pan.FilePage{Path: []pan.Directory{{ID: "20", Name: "Other"}}}, nil
		}
		mountEntered := make(chan struct{})
		resumeMount := make(chan struct{})
		lib.drive.SetMountListener(func(ctx context.Context, event drive.MountEvent) error {
			close(mountEntered)
			<-resumeMount
			_, err := lib.EnqueueFreshScan(ctx, event.Source)
			return err
		})
		mounted := make(chan error, 1)
		go func() {
			_, err := lib.drive.SelectDirectoryForAccount(t.Context(), "100", "20")
			mounted <- err
		}()
		<-mountEntered
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rescraped := make(chan error, 1)
		go func() {
			_, err := lib.RescrapeMovie(ctx, record.ID, "IPX-123")
			rescraped <- err
		}()
		// The mount owns the source lock; rescrape is now waiting for it.
		synctest.Wait()
		close(resumeMount)
		synctest.Wait()
		select {
		case err := <-mounted:
			if err != nil {
				t.Fatal(err)
			}
		default:
			// Release both requests before reporting the old lock-order failure.
			cancel()
			synctest.Wait()
			<-mounted
			<-rescraped
			t.Fatal("mount enqueue and movie rescrape are waiting for each other's locks")
		}
		if err := <-rescraped; err == nil {
			t.Fatalf("movie from the previous mount was not rejected")
		}
		if source := firstMountedSource(t, lib.drive); source.Directory.ID != "20" {
			t.Fatalf("new mount was not retained: %+v", source)
		}
		queued := lib.database.Task.Query().Where(task.TypeEQ("scan"), task.StatusEQ(task.StatusQueued)).OnlyX(t.Context())
		payload, err := tasks.DecodePayload[domain.ScanPayload](queued.Payload)
		if err != nil || payload.Source.Directory.ID != "20" {
			t.Fatalf("new mount lost its scan: %+v %v", payload, err)
		}
		got := lib.database.Movie.GetX(t.Context(), record.ID)
		if got.Code != record.Code || got.ManualCode != "" || got.ScrapeStatus != movie.ScrapeStatusDone {
			t.Fatalf("rejected rescrape changed the old movie: %+v", got)
		}
		if lib.database.Task.Query().Where(task.TypeEQ("scrape")).ExistX(t.Context()) {
			t.Fatal("rejected rescrape created a metadata task")
		}
	})
}

func TestMovieRescrapeQueueWaitDoesNotHoldDatabaseWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lib, record, _ := movieActionFixture(t)
		if err := lib.tasks.Queue().Lock(t.Context()); err != nil {
			t.Fatal(err)
		}
		unlock := sync.OnceFunc(lib.tasks.Queue().Unlock)
		defer unlock()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		finished := make(chan error, 1)
		go func() {
			_, err := lib.RescrapeMovie(ctx, record.ID, "IPX-123")
			finished <- err
		}()
		synctest.Wait()
		// Queue owners can write while rescrape waits; starting the transaction
		// before acquiring the queue would invert the writer/queue lock order.
		written := make(chan error, 1)
		go func() {
			written <- lib.database.Task.Create().SetType("unrelated").Exec(t.Context())
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if err := <-written; err != nil {
			t.Fatalf("rescrape held the database writer while waiting for the queue: %v", err)
		}
		if err := <-finished; !errors.Is(err, context.Canceled) {
			t.Fatalf("queue wait ignored cancellation: %v", err)
		}
		// Clearing the mount must acquire the source lock even while the test
		// still owns the queue, proving cancellation released source protection.
		if err := lib.drive.ClearDirectoryForAccount(t.Context(), "100"); err != nil {
			t.Fatal(err)
		}
		got := lib.database.Movie.GetX(t.Context(), record.ID)
		if got.Code != record.Code || got.ManualCode != "" || got.ScrapeStatus != movie.ScrapeStatusDone {
			t.Fatalf("canceled rescrape changed the movie: %+v", got)
		}
		if lib.database.Task.Query().Where(task.TypeEQ("scrape")).ExistX(t.Context()) {
			t.Fatal("canceled rescrape created a metadata task")
		}
	})
}

func TestRescrapeFailedQueuesOnlyFailedMoviesAndMarksThemPending(t *testing.T) {
	lib, done, payload := movieActionFixture(t)
	ctx := t.Context()
	db := lib.database

	failed := db.Movie.Create().SetCode("IPX-002").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	db.File.Create().SetFileID("102").SetName("IPX-002.mp4").SetSize(1 << 30).
		SetAccountID(payload.Source.AccountID).SetRootID(payload.Source.Directory.ID).SetMovieID(failed.ID).ExecX(ctx)
	// A second movie on the same source must share the cloud workflow.
	failedSameSource := db.Movie.Create().SetCode("IPX-003").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	db.File.Create().SetFileID("103").SetName("IPX-003.mp4").SetSize(1 << 30).
		SetAccountID(payload.Source.AccountID).SetRootID(payload.Source.Directory.ID).SetMovieID(failedSameSource.ID).ExecX(ctx)

	root, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root2, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lib.localSources = func(context.Context) ([]domain.LocalScanTarget, error) {
		return []domain.LocalScanTarget{{Path: root}, {Path: root2}}, nil
	}
	local := db.Movie.Create().SetCode("LOC-001").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	db.File.Create().SetFileID(domain.LocalFileIDPrefix + "1").SetName("LOC-001.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(root).
		SetPath(filepath.Join(root, "LOC-001.mp4")).SetMovieID(local.ID).ExecX(ctx)
	// A second local root shares the account but needs its own workflow.
	localOtherRoot := db.Movie.Create().SetCode("LOC-004").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	db.File.Create().SetFileID(domain.LocalFileIDPrefix + "4").SetName("LOC-004.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(root2).
		SetPath(filepath.Join(root2, "LOC-004.mp4")).SetMovieID(localOtherRoot.ID).ExecX(ctx)

	count, err := lib.FailedRescrapeCount(ctx)
	if err != nil || count != 4 {
		t.Fatalf("FailedRescrapeCount = %d, %v", count, err)
	}
	created, reused, skipped, err := lib.RescrapeFailed(ctx)
	if err != nil || created != 4 || reused != 0 || skipped != 0 {
		t.Fatalf("RescrapeFailed = created %d reused %d skipped %d err %v", created, reused, skipped, err)
	}
	payloads := scrapePayloadsByMovie(t, lib)
	if len(payloads) != 4 {
		t.Fatalf("scrape tasks = %d, want 4", len(payloads))
	}
	// Each source gets its own bulk workflow so a job is never filed under a
	// parent describing another account or directory.
	parents := make(map[string]int)
	for _, row := range db.Task.Query().Where(task.TypeEQ("scan")).Order(ent.Asc(task.FieldID)).AllX(ctx) {
		input, err := tasks.DecodePayload[domain.ScanPayload](row.Payload)
		if err != nil || !input.BulkRescrape {
			continue
		}
		if row.Status != task.StatusDone {
			t.Fatalf("bulk workflow status = %s", row.Status)
		}
		parents[input.Source.AccountID+"\x00"+input.Source.Directory.ID] = row.ID
	}
	if len(parents) != 3 {
		t.Fatalf("bulk workflows = %d, want one per source", len(parents))
	}
	jobParent := func(id int) (int, bool) {
		job, ok := payloads[id]
		return job.ScanTaskID, ok && job.Rebuild
	}
	cloudJob, ok := payloads[failed.ID]
	if !ok || !cloudJob.Rebuild || cloudJob.Source != payload.Source {
		t.Fatalf("115 failed movie job = %+v", cloudJob)
	}
	cloudParent := parents[cloudJob.Source.AccountID+"\x00"+cloudJob.Source.Directory.ID]
	if cloudParent == 0 || cloudJob.ScanTaskID != cloudParent {
		t.Fatalf("115 job parent = %d, want %d", cloudJob.ScanTaskID, cloudParent)
	}
	if parent, ok := jobParent(failedSameSource.ID); !ok || parent != cloudParent {
		t.Fatalf("second 115 job parent = %d, want shared %d", parent, cloudParent)
	}
	localJob, ok := payloads[local.ID]
	if !ok || !localJob.Rebuild || localJob.Source.AccountID != domain.LocalAccountID {
		t.Fatalf("local failed movie job = %+v", localJob)
	}
	localParent := parents[localJob.Source.AccountID+"\x00"+localJob.Source.Directory.ID]
	if localParent == 0 || localJob.ScanTaskID != localParent {
		t.Fatalf("local job parent = %d, want %d", localJob.ScanTaskID, localParent)
	}
	otherRootJob, ok := payloads[localOtherRoot.ID]
	if !ok || !otherRootJob.Rebuild || otherRootJob.Source.AccountID != domain.LocalAccountID {
		t.Fatalf("second local root job = %+v", otherRootJob)
	}
	otherRootParent := parents[otherRootJob.Source.AccountID+"\x00"+otherRootJob.Source.Directory.ID]
	if otherRootParent == 0 || otherRootJob.ScanTaskID != otherRootParent {
		t.Fatalf("second local root parent = %d, want %d", otherRootJob.ScanTaskID, otherRootParent)
	}
	if otherRootJob.ScanTaskID == localJob.ScanTaskID {
		t.Fatalf("different local roots shared workflow %d", localJob.ScanTaskID)
	}
	if cloudJob.ScanTaskID == localJob.ScanTaskID {
		t.Fatalf("different sources shared workflow %d", cloudJob.ScanTaskID)
	}
	if canonical, err := canonicalDirectory(root); err != nil || localJob.Source.Directory.ID != canonical {
		t.Fatalf("local source = %q, want %q (err %v)", localJob.Source.Directory.ID, canonical, err)
	}
	if _, ok := payloads[done.ID]; ok {
		t.Fatal("completed movie was enqueued")
	}
	for _, id := range []int{failed.ID, failedSameSource.ID, local.ID, localOtherRoot.ID} {
		if got := db.Movie.GetX(ctx, id).ScrapeStatus; got != movie.ScrapeStatusPending {
			t.Fatalf("failed movie %d status = %s, want pending", id, got)
		}
	}
	if got := db.Movie.GetX(ctx, done.ID).ScrapeStatus; got != movie.ScrapeStatusDone {
		t.Fatalf("completed movie status = %s, want done", got)
	}
	if count, err := lib.FailedRescrapeCount(ctx); err != nil || count != 0 {
		t.Fatalf("FailedRescrapeCount after enqueue = %d, %v", count, err)
	}

	// A second click finds nothing left to retry and does not stack duplicates.
	created, reused, skipped, err = lib.RescrapeFailed(ctx)
	if err != nil || created != 0 || reused != 0 || skipped != 0 {
		t.Fatalf("second RescrapeFailed = created %d reused %d skipped %d err %v", created, reused, skipped, err)
	}
	if count := db.Task.Query().Where(task.TypeEQ("scrape")).CountX(ctx); count != 4 {
		t.Fatalf("scrape tasks after second retry = %d, want 4", count)
	}
}

func TestRescrapeFailedSkipsUnmappedAndMetadataOnlyMovies(t *testing.T) {
	lib, _, _ := movieActionFixture(t)
	ctx := t.Context()
	db := lib.database

	lib.sources = func(context.Context) ([]domain.LibrarySource, error) {
		return nil, nil
	}
	unmounted := db.Movie.Create().SetCode("AAA-001").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	db.File.Create().SetFileID("201").SetName("AAA-001.mp4").SetSize(1).
		SetAccountID("999").SetRootID("20").SetMovieID(unmounted.ID).ExecX(ctx)

	outside := db.Movie.Create().SetCode("LOC-002").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	db.File.Create().SetFileID(domain.LocalFileIDPrefix + "2").SetName("LOC-002.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID("local").
		SetPath(filepath.Join(t.TempDir(), "LOC-002.mp4")).SetMovieID(outside.ID).ExecX(ctx)

	root, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lib.localSources = func(context.Context) ([]domain.LocalScanTarget, error) {
		return []domain.LocalScanTarget{{Path: root, MetadataOnly: true}}, nil
	}
	metadataOnly := db.Movie.Create().SetCode("LOC-003").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
	db.File.Create().SetFileID(domain.LocalFileIDPrefix + "3").SetName("LOC-003.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(root).
		SetPath(filepath.Join(root, "LOC-003.mp4")).SetMovieID(metadataOnly.ID).ExecX(ctx)

	if count, err := lib.FailedRescrapeCount(ctx); err != nil || count != 0 {
		t.Fatalf("FailedRescrapeCount = %d, %v", count, err)
	}
	created, reused, skipped, err := lib.RescrapeFailed(ctx)
	if err != nil || created != 0 || reused != 0 || skipped != 1 {
		t.Fatalf("RescrapeFailed = created %d reused %d skipped %d err %v", created, reused, skipped, err)
	}
	if count := db.Task.Query().Where(task.TypeEQ("scrape")).CountX(ctx); count != 0 {
		t.Fatalf("scrape tasks = %d, want 0", count)
	}
	for _, id := range []int{unmounted.ID, outside.ID, metadataOnly.ID} {
		if got := db.Movie.GetX(ctx, id).ScrapeStatus; got != movie.ScrapeStatusFailed {
			t.Fatalf("skipped movie %d status = %s, want failed", id, got)
		}
	}
}

func TestLocalCorrectionWithoutDrive(t *testing.T) {
	fixture, _, _ := libraryFixture(t)
	lib := New(fixture.database, nil, fixture.tasks, nil, Options{})
	ctx := t.Context()
	root := enableTestLocalRoot(t, lib)
	film := lib.database.Movie.Create().SetCode("LOC-001").SaveX(ctx)
	lib.database.File.Create().SetFileID("local-video").SetName("LOC-001.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(root).SetMovieID(film.ID).ExecX(ctx)
	info, err := lib.RescrapeMovie(ctx, film.ID, "ipx123")
	if err != nil || info.Source.AccountID != domain.LocalAccountID || info.Source.Directory.ID != root || info.Code != "IPX-123" {
		t.Fatalf("local correction = %+v, %v", info, err)
	}
	job := scrapePayloadsByMovie(t, fixture)[film.ID]
	if job.Source != info.Source || !job.Rebuild || job.ManualCode != "IPX-123" {
		t.Fatalf("local scrape job = %+v", job)
	}
}

func TestRescrapeUsesConfiguredCloudProviderAndRoot(t *testing.T) {
	for _, provider := range []string{"guangya", "pikpak"} {
		t.Run(provider, func(t *testing.T) {
			lib, _, payload := libraryFixture(t)
			ctx := t.Context()
			source := payload.Source
			source.AccountID = "account-" + provider
			source.Provider = provider
			lib.database.PanAccount.Create().SetAccountID(source.AccountID).SetProvider(provider).
				SetAccessToken(t.Name()).ExecX(ctx)
			lib.database.PanMount.Create().SetAccountID(source.AccountID).SetProvider(provider).
				SetDirectoryID(source.Directory.ID).SetDirectoryName(source.Directory.Name).
				SetDirectoryPath(source.Directory.Path).ExecX(ctx)
			record := lib.database.Movie.Create().SetCode("ABP-001").SetScrapeStatus(movie.ScrapeStatusDone).SaveX(ctx)
			lib.database.File.Create().SetFileID("original").SetName("ABP-001.mp4").SetSize(1).
				SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetMovieID(record.ID).ExecX(ctx)
			registry, err := drive.New(ctx, lib.database, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(registry.Close)
			lib.Service = New(lib.database, registry, lib.tasks, lib.images, Options{})
			lib.sources = func(context.Context) ([]domain.LibrarySource, error) {
				return []domain.LibrarySource{source}, nil
			}
			info, err := lib.RescrapeMovie(ctx, record.ID, "")
			if err != nil || info.Source != source {
				t.Fatalf("single rescrape = %+v, %v", info, err)
			}
			failed := lib.database.Movie.Create().SetCode("ABP-002").SetScrapeStatus(movie.ScrapeStatusFailed).SaveX(ctx)
			lib.database.File.Create().SetFileID("bad-root").SetName("ABP-002.mp4").SetSize(1).
				SetAccountID(source.AccountID).SetRootID("disabled").SetMovieID(failed.ID).ExecX(ctx)
			if count, err := lib.FailedRescrapeCount(ctx); err != nil || count != 0 {
				t.Fatalf("disabled root count = %d, %v", count, err)
			}
			lib.database.File.Create().SetFileID("good-root").SetName("ABP-002.mp4").SetSize(1).
				SetAccountID(source.AccountID).SetRootID(source.Directory.ID).SetMovieID(failed.ID).ExecX(ctx)
			created, _, _, err := lib.RescrapeFailed(ctx)
			if err != nil || created != 1 || scrapePayloadsByMovie(t, lib)[failed.ID].Source != source {
				t.Fatalf("bulk rescrape = %d, %v", created, err)
			}
		})
	}
}

func scrapePayloadsByMovie(t *testing.T, lib *libraryTestService) map[int]scrape.MetadataPayload {
	t.Helper()
	result := make(map[int]scrape.MetadataPayload)
	for _, row := range lib.database.Task.Query().Where(task.TypeEQ("scrape")).AllX(t.Context()) {
		input, err := tasks.DecodePayload[scrape.MetadataPayload](row.Payload)
		if err != nil {
			t.Fatal(err)
		}
		result[input.MovieID] = input
	}
	return result
}

func TestMovieCorrectionValidatesBeforeChangingIdentity(t *testing.T) {
	lib, record, _ := movieActionFixture(t)
	lib.database.Movie.Create().SetCode("IPX-123").ExecX(t.Context())
	for _, code := range []string{"../movie", "https://example.com/ABP-123", "IPX-123"} {
		if _, err := lib.RescrapeMovie(t.Context(), record.ID, code); err == nil {
			t.Fatalf("accepted invalid or duplicate code %q", code)
		}
	}
	got := lib.database.Movie.GetX(t.Context(), record.ID)
	if got.Code != record.Code || got.ManualCode != "" || got.ScrapeStatus != movie.ScrapeStatusDone {
		t.Fatalf("rejected correction changed movie: %+v", got)
	}
	if _, err := lib.RescrapeMovie(t.Context(), 999, ""); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("accepted movie outside current source: %v", err)
	}
}

func TestManualCorrectionSurvivesRebuildAndStaleTaskFailure(t *testing.T) {
	lib, record, source := movieActionFixture(t)
	ctx := t.Context()
	info, err := lib.RescrapeMovie(ctx, record.ID, "ipx123")
	if err != nil {
		t.Fatal(err)
	}
	got := lib.database.Movie.GetX(ctx, record.ID)
	if info.Code != "IPX-123" || got.Code != info.Code || got.ManualCode != info.Code || got.Title != "" || got.Cover != nil || got.Poster != nil || len(got.Fanarts) != 0 || got.MetadataSnapshot.Code != "ABP-001" {
		t.Fatalf("wrong correction: %+v", got)
	}
	file := lib.database.File.Query().OnlyX(ctx)
	if file.Name != "ABP-001.mp4" || domain.ValueOrZero(file.MovieID) != record.ID {
		t.Fatal("correction renamed or detached the video")
	}
	child := lib.database.Task.Query().Where(task.TypeEQ("scrape")).OnlyX(ctx)
	if err := lib.tasks.Queue().Finish(ctx, child.ID, errors.New("source failed")); err != nil {
		t.Fatal(err)
	}
	if lib.database.Movie.GetX(ctx, record.ID).ScrapeStatus != movie.ScrapeStatusFailed {
		t.Fatal("failed refresh did not mark the movie failed")
	}
	oldBody, _ := tasks.EncodePayload(scrape.MetadataPayload{Rebuild: true, Source: source.Source, MovieID: record.ID, Code: "ABP-001"})
	old := lib.database.Task.Create().SetType("scrape").SetPayload(oldBody).SaveX(ctx)
	lib.database.Movie.UpdateOneID(record.ID).SetScrapeStatus(movie.ScrapeStatusDone).ExecX(ctx)
	if err := lib.tasks.Queue().Finish(ctx, old.ID, errors.New("stale failure")); err != nil {
		t.Fatal(err)
	}
	if lib.database.Movie.GetX(ctx, record.ID).ScrapeStatus != movie.ScrapeStatusDone {
		t.Fatal("stale task overwrote the corrected movie status")
	}
	client := stubOf(t, lib.drive)
	client.list = func(context.Context, string, string, int, int) (pan.FilePage, error) {
		return pan.FilePage{Total: 2, Path: []pan.Directory{{ID: "10", Name: "Movies"}}, Files: []pan.File{
			{ID: "101", ParentID: "10", Name: "ABP-001-renamed.mp4", Size: 1 << 30},
			{ID: "nfo", ParentID: "10", Name: "ABP-001.nfo", PickCode: "old-nfo"},
		}}, nil
	}
	client.readMetadata = func(context.Context, string, string, int64) ([]byte, error) {
		t.Error("manual correction read a stale remote NFO")
		return nil, errors.New("stale NFO")
	}
	queued, err := lib.StartRebuild(ctx)
	if err != nil {
		t.Fatal(err)
	}
	parent := lib.database.Task.GetX(ctx, queued.ID)
	if err := lib.Scan(ctx, tasks.Job{ID: parent.ID, Payload: parent.Payload}); err != nil {
		t.Fatal(err)
	}
	if lib.database.Movie.Query().CountX(ctx) != 1 || lib.database.Movie.GetX(ctx, record.ID).Code != "IPX-123" {
		t.Fatal("rebuild restored the filename's incorrect identity")
	}
	child = lib.database.Task.Query().Where(task.TypeEQ("scrape"), task.StatusEQ(task.StatusQueued)).OnlyX(ctx)
	input, err := tasks.DecodePayload[scrape.MetadataPayload](child.Payload)
	if err != nil || input.Code != "IPX-123" || input.ManualCode != "IPX-123" {
		t.Fatalf("rebuild lost manual identity: %+v %v", input, err)
	}
}
