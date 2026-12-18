package maintenance

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/setting"
	"github.com/ppxb/miyabi/internal/ent/task"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/logging"
	"github.com/ppxb/miyabi/internal/tasks"
)

func dataFixture(t *testing.T) *Service {
	t.Helper()
	directory := t.TempDir()
	store, err := database.Open(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	images, err := mediaimage.NewCache(directory)
	if err != nil {
		t.Fatal(err)
	}
	scrapeSvc := scrape.New(store.Client, nil, nil, images, nil, scrape.Dependencies{})
	service, err := New(directory, store.Client, images, scrapeSvc)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func dataArtwork(t *testing.T, service *Service, seed uint8) mediaimage.Artwork {
	t.Helper()
	cover := image.NewRGBA(image.Rect(0, 0, 48, 32))
	for y := range 32 {
		for x := range 48 {
			cover.SetRGBA(x, y, color.RGBA{R: seed, G: uint8(x * 5), B: uint8(y * 7), A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, cover); err != nil {
		t.Fatal(err)
	}
	artwork, err := service.images.FromCover(encoded.Bytes(), "single")
	if err != nil {
		t.Fatal(err)
	}
	return artwork
}

func artworkURLs(artwork mediaimage.Artwork) []string {
	return []string{artwork.Poster, artwork.Fanart, artwork.Thumbnail}
}

func saveTestSetting(ctx context.Context, db *ent.Client, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode setting %s: %w", key, err)
	}
	return db.Setting.Create().SetKey(key).SetValue(jsontext.Value(encoded)).
		OnConflictColumns(setting.FieldKey).UpdateNewValues().Exec(ctx)
}

func loadTestSetting[T any](ctx context.Context, db *ent.Client, key string) (T, bool, error) {
	var value T
	record, err := db.Setting.Query().Where(setting.Key(key)).Only(ctx)
	if ent.IsNotFound(err) {
		return value, false, nil
	}
	if err != nil {
		return value, false, err
	}
	if err := json.Unmarshal(record.Value, &value); err != nil {
		return value, false, err
	}
	return value, true, nil
}

func TestInfoReusesCacheStatsWithinTTL(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	base := time.Unix(1700000000, 0)
	service.now = func() time.Time { return base }
	dataArtwork(t, service, 1)

	first, err := service.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.Cache.EntryCount != 3 {
		t.Fatalf("initial cache entries = %d", first.Cache.EntryCount)
	}

	dataArtwork(t, service, 2)
	cached, err := service.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cached.Cache.EntryCount != first.Cache.EntryCount {
		t.Fatalf("stats were rescanned before the TTL: %+v", cached.Cache)
	}

	service.now = func() time.Time { return base.Add(statsTTL + time.Second) }
	refreshed, err := service.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Cache.EntryCount != first.Cache.EntryCount+3 {
		t.Fatalf("stats were not rescanned after the TTL: %+v", refreshed.Cache)
	}

	dataArtwork(t, service, 3)
	forced, err := service.RefreshInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if forced.Cache.EntryCount != first.Cache.EntryCount+6 {
		t.Fatalf("refresh did not rescan the cache: %+v", forced.Cache)
	}
}

func TestRefreshInfoRecomputesArtworkReferences(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	service.now = func() time.Time { return time.Unix(1700000000, 0) }
	artwork := dataArtwork(t, service, 9)
	before, err := service.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if before.Cache.EntryCount != 3 || before.Cache.UnusedEntryCount != 3 {
		t.Fatalf("initial stats = %+v", before.Cache)
	}
	service.db.Movie.Create().SetCode("REF-001").SetTitle("Referenced").
		SetCover(artwork.Thumbnail).SetPoster(artwork.Poster).
		SetFanarts([]string{artwork.Fanart}).ExecX(ctx)
	cached, err := service.Info(ctx)
	if err != nil || cached.Cache.UnusedEntryCount != 3 {
		t.Fatalf("cached info must reuse the reference snapshot: %+v %v", cached.Cache, err)
	}
	forced, err := service.RefreshInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if forced.Cache.EntryCount != 3 || forced.Cache.UnusedEntryCount != 0 {
		t.Fatalf("refresh reused stale artwork references: %+v", forced.Cache)
	}
}

func TestLogMetaAndTail(t *testing.T) {
	service := dataFixture(t)
	path := logging.Path(service.directory)
	content := "first\nsecond\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	meta, err := service.LogMeta(t.Context())
	if err != nil || meta.Path != path || meta.SizeBytes != int64(len(content)) || meta.ModTime.IsZero() {
		t.Fatalf("log meta = %+v err=%v", meta, err)
	}

	info, err := service.Logs(t.Context(), 500)
	if err != nil || info.SizeBytes != meta.SizeBytes || len(info.Lines) != 2 ||
		info.Lines[0] != "first" || info.Lines[1] != "second" {
		t.Fatalf("log tail = %+v err=%v", info, err)
	}
}

func TestDataCleanupPreservesAllLibraryAndUnfinishedTaskReferences(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	db := service.db
	filmImages := dataArtwork(t, service, 10)
	additional := dataArtwork(t, service, 20)
	unused := dataArtwork(t, service, 30)
	film := db.Movie.Create().SetCode("ABP-001").SetTitle("Preserved film").
		SetCover(filmImages.Thumbnail).SetPoster(filmImages.Poster).
		SetFanarts([]string{filmImages.Fanart, additional.Fanart}).SaveX(ctx)
	// This movie has no files; another belongs to a different account/directory.
	other := db.Movie.Create().SetCode("ABP-002").SetCover(additional.Thumbnail).SetPoster(additional.Poster).SaveX(ctx)
	file := db.File.Create().SetFileID("other-video").SetName("video.mp4").SetSize(123).
		SetAccountID("other-account").SetRootID("other-directory").SetMovie(other).SaveX(ctx)
	if err := saveTestSetting(ctx, db, "preserved.setting", "unchanged"); err != nil {
		t.Fatal(err)
	}
	retained := append(artworkURLs(filmImages), artworkURLs(additional)...)
	for index, status := range []task.Status{task.StatusQueued, task.StatusRunning, task.StatusFailed} {
		artwork := dataArtwork(t, service, uint8(40+index*10))
		payload, err := tasks.EncodePayload(scrape.Payload{Artwork: &artwork})
		if err != nil {
			t.Fatal(err)
		}
		db.Task.Create().SetType("scrape").SetStatus(status).SetPayload(payload).ExecX(ctx)
		retained = append(retained, artworkURLs(artwork)...)
	}
	completed, err := tasks.EncodePayload(scrape.Payload{Artwork: &unused})
	if err != nil {
		t.Fatal(err)
	}
	db.Task.Create().SetType("scrape").SetStatus(task.StatusDone).SetPayload(completed).ExecX(ctx)
	db.Task.Create().SetType("scrape").ExecX(ctx) // A job without generated artwork.

	before, err := service.Info(ctx)
	if err != nil || before.Cache.UnusedEntryCount != 3 || before.Cache.UnusedSizeBytes <= 0 {
		t.Fatalf("before cleanup: %+v %v", before, err)
	}
	var databaseSize int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, err := os.Stat(filepath.Join(service.directory, "miyabi.db"+suffix)); err == nil {
			databaseSize += info.Size()
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if before.DataDirectory != service.directory || !filepath.IsAbs(before.DataDirectory) || before.DatabaseSizeBytes != databaseSize || databaseSize == 0 {
		t.Fatalf("incorrect data directory or database size: %+v expected size=%d", before, databaseSize)
	}
	after, err := service.ClearCache(ctx)
	if err != nil || after.Cache.UnusedEntryCount != 0 || after.Cache.UnusedSizeBytes != 0 ||
		after.Cache.SizeBytes != before.Cache.SizeBytes-before.Cache.UnusedSizeBytes {
		t.Fatalf("after cleanup: %+v %v", after, err)
	}
	for _, url := range retained {
		if _, err := service.images.ReadURL(url); err != nil {
			t.Fatalf("referenced image was removed: %s %v", url, err)
		}
	}
	for _, url := range artworkURLs(unused) {
		if _, err := service.images.ReadURL(url); !os.IsNotExist(err) {
			t.Fatalf("unused image was not removed: %s %v", url, err)
		}
	}
	if got := db.Movie.GetX(ctx, film.ID); got.Title != film.Title || *got.Cover != *film.Cover {
		t.Fatal("cache cleanup changed movie metadata")
	}
	if got := db.File.GetX(ctx, file.ID); got.FileID != file.FileID || got.Size != file.Size {
		t.Fatal("cache cleanup changed the file index")
	}
	if value, found, err := loadTestSetting[string](ctx, db, "preserved.setting"); err != nil || !found || value != "unchanged" {
		t.Fatalf("cache cleanup changed settings: %s %t %v", value, found, err)
	}
	if db.Task.Query().CountX(ctx) != 5 {
		t.Fatal("cache cleanup changed task records")
	}
	if again, err := service.ClearCache(ctx); err != nil || again.Cache != after.Cache {
		t.Fatalf("cleanup is not idempotent: %+v %v", again, err)
	}
}

func TestDataCleanupAndArtworkWritesShareAnExclusiveGate(t *testing.T) {
	service := dataFixture(t)
	unused := dataArtwork(t, service, 70)
	if !service.scrape.TryLockArtwork() {
		t.Fatal("could not acquire artwork gate")
	}
	if _, err := service.ClearCache(t.Context()); !errors.Is(err, ErrCacheBusy) {
		t.Fatalf("cleanup entered an active artwork operation: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := service.images.RLockArtwork(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("artwork write did not honor cancellation at the cleanup gate: %v", err)
	}
	service.scrape.UnlockArtwork()
	if _, err := service.ClearCache(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled cleanup error = %v", err)
	}
	for _, url := range artworkURLs(unused) {
		if _, err := service.images.ReadURL(url); err != nil {
			t.Fatal("blocked cleanup removed images")
		}
	}
	if _, err := service.ClearCache(t.Context()); err != nil {
		t.Fatalf("cleanup gate was not released: %v", err)
	}
}

func TestDataCleanupDoesNotDeleteWhenReferenceLookupFails(t *testing.T) {
	service := dataFixture(t)
	unused := dataArtwork(t, service, 80)
	if err := service.db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ClearCache(t.Context()); err == nil {
		t.Fatal("cleanup ignored an unreadable reference database")
	}
	for _, url := range artworkURLs(unused) {
		if _, err := service.images.ReadURL(url); err != nil {
			t.Fatal("failed reference lookup deleted images")
		}
	}
}

func TestDataCleanupRetainsArtworkWhenCoverFinishesBetweenReferenceQueries(t *testing.T) {
	for _, firstQuery := range []string{"task", "movie"} {
		t.Run("complete after "+firstQuery+" query", func(t *testing.T) {
			service := dataFixture(t)
			ctx := t.Context()
			artwork := dataArtwork(t, service, 90)
			film := service.db.Movie.Create().SetCode("ABP-123").SaveX(ctx)
			payload, err := tasks.EncodePayload(scrape.Payload{Artwork: &artwork})
			if err != nil {
				t.Fatal(err)
			}
			job := service.db.Task.Create().SetType("scrape").SetStatus(task.StatusRunning).SetPayload(payload).SaveX(ctx)
			completed := false
			intercept := ent.InterceptFunc(func(next ent.Querier) ent.Querier {
				return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
					result, err := next.Query(ctx, query)
					if err != nil || completed {
						return result, err
					}
					completed = true
					// Commit after cleanup has read one reference source, before it
					// reads the other. This used to miss both with movie-first reads.
					err = ent.WithTx(ctx, service.db, func(tx *ent.Tx) error {
						if err := tx.Movie.UpdateOneID(film.ID).SetPoster(artwork.Poster).
							SetCover(artwork.Thumbnail).SetFanarts([]string{artwork.Fanart}).Exec(ctx); err != nil {
							return err
						}
						return tx.Task.UpdateOneID(job.ID).SetStatus(task.StatusDone).Exec(ctx)
					})
					return result, err
				})
			})
			if firstQuery == "task" {
				service.db.Task.Intercept(intercept)
			} else {
				service.db.Movie.Intercept(intercept)
			}
			if _, err := service.ClearCache(ctx); err != nil {
				t.Fatal(err)
			}
			if !completed {
				t.Fatal("cover completion was not interleaved with cleanup")
			}
			for _, url := range artworkURLs(artwork) {
				if _, err := service.images.ReadURL(url); err != nil {
					t.Fatalf("cleanup removed artwork during task-to-movie handoff: %v", err)
				}
			}
		})
	}
}

func TestDataCleanupReadsArtworkReferencesInBatches(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	firstFilmPage := dataArtwork(t, service, 100)
	service.db.Movie.Create().SetCode("BATCH-000").
		SetCover(firstFilmPage.Thumbnail).SetPoster(firstFilmPage.Poster).
		SetFanarts([]string{firstFilmPage.Fanart}).ExecX(ctx)
	films := make([]*ent.MovieCreate, 0, artworkReferenceBatchSize-1)
	for index := 0; index < artworkReferenceBatchSize-1; index++ {
		films = append(films, service.db.Movie.Create().SetCode(fmt.Sprintf("BATCH-%03d", index+1)))
	}
	service.db.Movie.CreateBulk(films...).ExecX(ctx)
	lastFilmPage := dataArtwork(t, service, 110)
	service.db.Movie.Create().SetCode("BATCH-LAST").
		SetCover(lastFilmPage.Thumbnail).SetPoster(lastFilmPage.Poster).
		SetFanarts([]string{lastFilmPage.Fanart}).ExecX(ctx)

	jobs := make([]*ent.TaskCreate, 0, artworkReferenceBatchSize)
	for index := 0; index < artworkReferenceBatchSize; index++ {
		jobs = append(jobs, service.db.Task.Create().SetType("scrape").SetStatus(task.StatusQueued))
	}
	service.db.Task.CreateBulk(jobs...).ExecX(ctx)
	lastTaskPage := dataArtwork(t, service, 120)
	payload, err := tasks.EncodePayload(scrape.Payload{Artwork: &lastTaskPage})
	if err != nil {
		t.Fatal(err)
	}
	service.db.Task.Create().SetType("scrape").SetStatus(task.StatusQueued).SetPayload(payload).ExecX(ctx)

	if _, err := service.ClearCache(ctx); err != nil {
		t.Fatal(err)
	}
	for _, artwork := range []mediaimage.Artwork{firstFilmPage, lastFilmPage, lastTaskPage} {
		for _, url := range artworkURLs(artwork) {
			if _, err := service.images.ReadURL(url); err != nil {
				t.Fatalf("cleanup dropped artwork from a later reference page: %s %v", url, err)
			}
		}
	}
}

func TestPruneTasksDeletesOnlyOldFinishedScrapesAndScans(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	old := time.Now().AddDate(0, 0, -31)
	recent := time.Now().AddDate(0, 0, -1)
	create := func(kind string, status task.Status, updated time.Time, scanParent int) *ent.Task {
		t.Helper()
		builder := service.db.Task.Create().SetType(kind).SetStatus(status).SetUpdatedAt(updated)
		if scanParent != 0 {
			builder.SetPayload(json.RawMessage(fmt.Sprintf(`{"scan_task_id":%d}`, scanParent)))
		}
		record, err := builder.Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	create(tasks.KindScrape.String(), task.StatusDone, old, 0)
	create(tasks.KindScrape.String(), task.StatusFailed, old, 0)
	recentScrape := create(tasks.KindScrape.String(), task.StatusDone, recent, 0)
	oldQueued := create(tasks.KindScrape.String(), task.StatusQueued, old, 0)
	oldRunning := create(tasks.KindScrape.String(), task.StatusRunning, old, 0)

	create(tasks.KindScan.String(), task.StatusDone, old, 0)
	referencedScan := create(tasks.KindScan.String(), task.StatusDone, old, 0)
	service.db.OfflineDownload.Create().SetHash("hash-1").SetScanTaskID(referencedScan.ID).ExecX(ctx)
	activeChildScan := create(tasks.KindScan.String(), task.StatusDone, old, 0)
	activeChild := create(tasks.KindScrape.String(), task.StatusQueued, old, activeChildScan.ID)
	retryableChildScan := create(tasks.KindScan.String(), task.StatusDone, old, 0)
	retryableChild := create(tasks.KindScrape.String(), task.StatusFailed, recent, retryableChildScan.ID)
	oldFailedScan := create(tasks.KindScan.String(), task.StatusFailed, old, 0)
	oldRunningScan := create(tasks.KindScan.String(), task.StatusRunning, old, 0)
	finishedChildScan := create(tasks.KindScan.String(), task.StatusDone, old, 0)
	finishedChild := create(tasks.KindScrape.String(), task.StatusDone, recent, finishedChildScan.ID)

	removed, err := service.PruneTasks(ctx, time.Now().AddDate(0, 0, -30))
	if err != nil || removed != 4 {
		t.Fatalf("removed = %d, err = %v; want 4", removed, err)
	}
	remaining, err := service.db.Task.Query().IDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]bool{
		recentScrape.ID: true, oldQueued.ID: true, oldRunning.ID: true,
		referencedScan.ID: true, activeChildScan.ID: true, activeChild.ID: true,
		retryableChildScan.ID: true, retryableChild.ID: true,
		oldFailedScan.ID: true, oldRunningScan.ID: true, finishedChild.ID: true,
	}
	if len(remaining) != len(want) {
		t.Fatalf("remaining tasks = %v, want %v", remaining, want)
	}
	for _, id := range remaining {
		if !want[id] {
			t.Fatalf("task %d should not survive pruning", id)
		}
	}
}

// Old completed scans are pruned across batch boundaries.
func TestPruneTasksBatchesOldScans(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	old := time.Now().AddDate(0, 0, -31)
	const count = taskPruneBatchSize + 5
	for i := 0; i < count; i++ {
		if err := service.db.Task.Create().SetType(tasks.KindScan.String()).
			SetStatus(task.StatusDone).SetUpdatedAt(old).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := service.PruneTasks(ctx, time.Now().AddDate(0, 0, -30))
	if err != nil || removed != count {
		t.Fatalf("removed = %d, err = %v; want %d", removed, err, count)
	}
	if remaining := service.db.Task.Query().CountX(ctx); remaining != 0 {
		t.Fatalf("remaining tasks = %d, want 0", remaining)
	}
}

func TestPruneExpiredMetadataCacheDeletesOnlyExpiredRows(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	now := time.Now()
	create := func(provider, code string, expires time.Time) {
		t.Helper()
		if err := service.db.MetadataCache.Create().SetProvider(provider).SetCode(code).SetExpiresAt(expires).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	create("fanza", "ABP-001", now.Add(-time.Minute))
	create("javdb", "ABP-001", now.Add(-time.Hour))
	create("fanza", "ABP-002", now.Add(time.Hour))

	removed, err := service.PruneExpiredMetadataCache(ctx, now)
	if err != nil || removed != 2 {
		t.Fatalf("removed=%d err=%v, want 2", removed, err)
	}
	remaining := service.db.MetadataCache.Query().AllX(ctx)
	if len(remaining) != 1 || remaining[0].Provider != "fanza" || remaining[0].Code != "ABP-002" {
		t.Fatalf("remaining = %+v, want only the unexpired row", remaining)
	}
	if removed, err := service.PruneExpiredMetadataCache(ctx, now); err != nil || removed != 0 {
		t.Fatalf("second prune removed=%d err=%v, want 0", removed, err)
	}
}

func TestPruneExpiredMetadataCacheDrainsMultipleBatches(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	now := time.Now()
	builders := make([]*ent.MetadataCacheCreate, metadataCachePruneBatchSize+1)
	for i := range builders {
		builders[i] = service.db.MetadataCache.Create().
			SetProvider("fanza").SetCode(fmt.Sprintf("ABP-%03d", i)).SetExpiresAt(now.Add(-time.Minute))
	}
	if err := service.db.MetadataCache.CreateBulk(builders...).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	removed, err := service.PruneExpiredMetadataCache(ctx, now)
	if err != nil || removed != metadataCachePruneBatchSize+1 {
		t.Fatalf("removed=%d err=%v, want %d", removed, err, metadataCachePruneBatchSize+1)
	}
	if count := service.db.MetadataCache.Query().CountX(ctx); count != 0 {
		t.Fatalf("%d expired rows survived", count)
	}
}
