package scan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/embynotification"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/export"
	mediaimage "github.com/ppxb/miyabi/internal/image"
	"github.com/ppxb/miyabi/internal/library/scrape"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/pan"
)

func localScannerFixture(t *testing.T) *LocalScanner {
	t.Helper()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	images, err := mediaimage.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return NewLocalScanner(store.Client, images)
}

func writeLocalFile(t *testing.T, root, name string, body []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), body, 0600); err != nil {
		t.Fatal(err)
	}
}

// writeLocalVideo writes placeholder video bytes and extends the file past
// domain.MinVideoSize so the local scanner treats it as a real video.
func writeLocalVideo(t *testing.T, root, name string, body []byte) {
	t.Helper()
	writeLocalFile(t, root, name, body)
	if err := os.Truncate(filepath.Join(root, name), domain.MinVideoSize+int64(len(body))); err != nil {
		t.Fatal(err)
	}
}

type localNotifier func(context.Context, *ent.Tx, string) error

func (n localNotifier) NotifyUpdated(context.Context, string) error {
	return errors.New("local notifications must use the import transaction")
}

func (n localNotifier) NotifyUpdatedTx(ctx context.Context, tx *ent.Tx, path string) error {
	return n(ctx, tx, path)
}

// differentJPEG encodes a JPEG distinct from testJPEG so a rewritten sidecar
// changes both its bytes and its cached artwork URL.
func differentJPEG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 120, 180)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLocalScannerBatchesQueriesAndPreservesRemoteFileIdentity(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	count := 2*localScanBatchSize + 1
	for i := range count {
		writeLocalFile(t, root, fmt.Sprintf("TEST-%03d.strm", i), []byte(fmt.Sprintf("http://localhost/api/strm/play/file-%d", i)))
	}
	old := scanner.db.Movie.Create().SetCode("OLD-001").SaveX(ctx)
	remote := scanner.db.File.Create().SetFileID("file-0").SetName("remote-name.mp4").SetSize(1024).
		SetAccountID("account").SetRootID("remote-root").SetPath("original/path").SetMovieID(old.ID).SaveX(ctx)
	var movieQueries, fileQueries int
	scanner.db.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			switch query.(type) {
			case *ent.MovieQuery:
				movieQueries++
			case *ent.FileQuery:
				fileQueries++
			}
			return next.Query(ctx, query)
		})
	}))
	for run := range 2 {
		movieQueries, fileQueries = 0, 0
		result, err := scanner.Scan(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		// Per batch: one import-state file lookup (eager-loading its movie), then
		// one file read and one movie read. The post-scan stale-file lookup adds
		// one file query per run. The first run only eager-loads the one
		// pre-created file row; later runs load each batch's movies.
		wantMovieQueries := 6
		if run == 0 {
			wantMovieQueries = 4
		}
		if movieQueries != wantMovieQueries || fileQueries != 7 {
			t.Fatalf("run %d: movie queries=%d file queries=%d, want %d and 7 for %d files", run, movieQueries, fileQueries, wantMovieQueries, count)
		}
		wantAdded := count
		if run == 1 {
			wantAdded = 0
		}
		if result.MediaFiles != count || result.MoviesAdded != wantAdded || result.FilesScanned != count {
			t.Fatalf("run %d: result=%+v", run, result)
		}
		got := scanner.db.File.GetX(ctx, remote.ID)
		film := scanner.db.Movie.Query().Where(movie.CodeEQ("TEST-000")).OnlyX(ctx)
		if got.AccountID != remote.AccountID || got.RootID != remote.RootID || got.Name != remote.Name ||
			got.Size != remote.Size || got.Path != remote.Path || got.MovieID == nil || *got.MovieID != film.ID {
			t.Fatalf("import changed remote file identity or missed association: %+v", got)
		}
		if got := scanner.db.File.Query().CountX(ctx); got != count {
			t.Fatalf("file count=%d, want %d", got, count)
		}
	}
}

func TestLocalScannerIndexesSubtitlesWithOneBatchQuery(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	scanner.db.Movie.Create().SetCode("TEST-001").ExecX(ctx)
	for _, name := range []string{
		"TEST-001.mp4", "TEST-001.srt", "TEST-001.zh-CN.srt",
		"TEST-002.mp4", "TEST-002.srt",
	} {
		if domain.IsVideo(name) {
			writeLocalVideo(t, root, name, []byte("data"))
		} else {
			writeLocalFile(t, root, name, []byte("data"))
		}
	}
	var subtitleQueries int
	scanner.db.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			if _, ok := query.(*ent.SubtitleQuery); ok {
				subtitleQueries++
			}
			return next.Query(ctx, query)
		})
	}))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if subtitleQueries != 1 {
		t.Fatalf("subtitle queries=%d, want one batch prefetch", subtitleQueries)
	}
	if got := scanner.db.Subtitle.Query().CountX(ctx); got != 3 {
		t.Fatalf("subtitles=%d, want 3", got)
	}
}

func TestLocalScannerDeduplicatesPendingMoviesInSortedOrder(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	var films []*ent.Movie
	for _, code := range []string{"ZZZ-001", "YYY-001", "XXX-001", "WWW-001", "VVV-001", "AAA-001"} {
		films = append(films, scanner.db.Movie.Create().SetCode(code).SaveX(ctx))
	}
	// Lexicographic file order inserts the movie IDs in descending order, and
	// the second AAA-001 file must dedupe to the same pending ID.
	for _, code := range []string{"AAA-001", "VVV-001", "WWW-001", "XXX-001", "YYY-001", "ZZZ-001"} {
		writeLocalVideo(t, root, code+".mp4", []byte("data"))
	}
	writeLocalVideo(t, root, "AAA-001.wmv", []byte("data"))
	result, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]int, len(films))
	for i, film := range films {
		want[i] = film.ID
	}
	if !slices.Equal(result.PendingMovieIDs, want) {
		t.Fatalf("pending movie ids=%v, want %v", result.PendingMovieIDs, want)
	}
}

func TestLocalScannerSkipsSubtitleCoveredByExportedTrack(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	film := scanner.db.Movie.Create().SetCode("TEST-001").SaveX(ctx)
	scanner.db.Subtitle.Create().SetMovieID(film.ID).SetName("track.srt").
		SetFormat("srt").SetLanguage("zh-CN").SetVersionTag("standard").
		SetSource("online").SetSourceURL("https://example.com/track.srt").ExecX(ctx)
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("data"))
	writeLocalFile(t, root, "TEST-001.srt", []byte("data"))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if got := scanner.db.Subtitle.Query().CountX(ctx); got != 1 {
		t.Fatalf("subtitles=%d, want the exported track only", got)
	}
}

func TestLocalImportSkipsCompletedExportsWithCachedArtwork(t *testing.T) {
	for _, cached := range []bool{true, false} {
		t.Run(fmt.Sprint("cached=", cached), func(t *testing.T) {
			scanner := localScannerFixture(t)
			ctx, root := t.Context(), t.TempDir()
			var notified []string
			scanner.notifier = localNotifier(func(_ context.Context, _ *ent.Tx, path string) error {
				notified = append(notified, path)
				return nil
			})
			artwork, err := scanner.images.FromCover(testJPEG(t), "single")
			if err != nil {
				t.Fatal(err)
			}
			builder := scanner.db.Movie.Create().SetCode("ABP-001").SetTitle("library title").SetScrapeStatus(movie.ScrapeStatusDone)
			if cached {
				builder.SetPoster(artwork.Poster).SetCover(artwork.Thumbnail).SetFanarts([]string{artwork.Fanart})
			}
			film := builder.SaveX(ctx)
			scanner.db.File.Create().SetFileID("remote-1").SetName("ABP-001.mp4").SetSize(1 << 30).
				SetAccountID("account").SetRootID("root").SetPath("/Movies/ABP-001.mp4").SetMovieID(film.ID).ExecX(ctx)
			if _, err := export.WriteMedia(export.Config{EmbyDir: root, PublicURL: "http://localhost"}, "ABP-001",
				nfo.Movie{Code: "ABP-001", Title: "exported title"}, []pan.File{{ID: "remote-1", Name: "ABP-001.mp4"}},
				testJPEG(t), testJPEG(t)); err != nil {
				t.Fatal(err)
			}
			result, err := scanner.Scan(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			got := scanner.db.Movie.GetX(ctx, film.ID)
			if cached {
				// The export is Miyabi's own output: no metadata rewrite, re-encoded artwork or Emby refresh.
				if got.Title != "library title" || got.Poster == nil || *got.Poster != artwork.Poster || len(notified) != 0 || result.NFORead != 0 {
					t.Fatalf("completed export was imported again: %+v notified=%v result=%+v", got, notified, result)
				}
				return
			}
			// Without cached artwork the import still restores it from the export.
			if got.Title != "exported title" || got.Poster == nil || *got.Poster == "" || len(notified) != 1 || result.NFORead != 1 {
				t.Fatalf("export without cached artwork was not restored: %+v notified=%v result=%+v", got, notified, result)
			}
		})
	}
}

func TestLocalImportKeepsManualIdentityWhenOldExportStillExists(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	record := scanner.db.Movie.Create().SetCode("IPX-123").SetManualCode("IPX-123").
		SetTitle("corrected").SetScrapeStatus(movie.ScrapeStatusFailed).SetCover("correct-cover").SaveX(ctx)
	remote := scanner.db.File.Create().SetFileID("remote-1").SetName("ABP-001.mp4").SetSize(1 << 30).
		SetAccountID("account").SetRootID("root").SetMovieID(record.ID).SaveX(ctx)
	writeLocalFile(t, root, "ABP-001.strm", []byte("http://localhost/api/strm/play/remote-1"))
	body, err := nfo.Encode(nfo.Movie{Code: "ABP-001", Title: "stale"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "ABP-001.nfo", body)
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	got := scanner.db.Movie.GetX(ctx, record.ID)
	if got.Code != "IPX-123" || got.Title != "corrected" || got.ScrapeStatus != movie.ScrapeStatusFailed || got.Cover == nil || *got.Cover != "correct-cover" || scanner.db.Movie.Query().CountX(ctx) != 1 {
		t.Fatalf("stale NFO replaced corrected metadata: %+v", got)
	}
	if got := scanner.db.File.GetX(ctx, remote.ID); got.MovieID == nil || *got.MovieID != record.ID || got.Name != remote.Name {
		t.Fatal("stale export reassigned the corrected movie's video")
	}
}

func TestLocalBatchObservesNFOIdentityAndRankingChanges(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	old := scanner.db.Movie.Create().SetCode("AAA-001").SaveX(ctx)
	decorated := scanner.db.Movie.Create().SetCode("200GANA-3458").SaveX(ctx)
	scanner.db.Movie.Create().SetCode("GANA-3458").ExecX(ctx)
	for _, entry := range []struct{ stem, code, id string }{
		{"AAA-001-01", "ZZZ-009", "renamed"},
		{"AAA-001-02", "AAA-001", ""},
		{"ZZZ-009", "ZZZ-009", "renamed"},
		{"200GANA-3458", "200GANA-3458", "scraped"},
		{"GANA-3458", "", ""},
	} {
		writeLocalFile(t, root, entry.stem+".strm", []byte("http://localhost/api/strm/play/"+entry.stem))
		if entry.code != "" {
			doc := nfo.Movie{Code: entry.code}
			if entry.id != "" {
				doc.IDs = []nfo.UniqueID{{Type: "javdb", Default: true, Value: entry.id}}
			}
			body, err := nfo.Encode(doc)
			if err != nil {
				t.Fatal(err)
			}
			writeLocalFile(t, root, entry.stem+".nfo", body)
		}
	}
	result, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if result.MoviesAdded != 1 || result.NFORead != 4 || result.MediaFiles != 5 {
		t.Fatalf("unexpected result after NFO identity changes: %+v", result)
	}
	for _, id := range []string{"AAA-001-01", "ZZZ-009"} {
		record := scanner.db.File.Query().Where(file.FileIDEQ(id)).OnlyX(ctx)
		if record.MovieID == nil || *record.MovieID != old.ID {
			t.Fatalf("renamed movie was not reused for %s: %+v", id, record)
		}
	}
	remaining := scanner.db.File.Query().Where(file.FileIDEQ("AAA-001-02")).OnlyX(ctx)
	if remaining.MovieID == nil || *remaining.MovieID == old.ID {
		t.Fatal("old lookup bucket retained the renamed movie")
	}
	gana := scanner.db.File.Query().Where(file.FileIDEQ("GANA-3458")).OnlyX(ctx)
	if gana.MovieID == nil || *gana.MovieID != decorated.ID {
		t.Fatal("batch did not observe the newly scraped candidate's priority")
	}
}

func TestLocalBatchCommitRollbackAndCancellation(t *testing.T) {
	for _, outcome := range []string{"commit", "failure", "cancel", "second batch failure"} {
		t.Run(outcome, func(t *testing.T) {
			scanner := localScannerFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			root := t.TempDir()
			writeLocalFile(t, root, "poster.jpg", testJPEG(t))
			count := 2
			if outcome == "second batch failure" {
				count = localScanBatchSize + 1
			}
			for i := range count {
				stem := fmt.Sprintf("TEST-%03d", i)
				writeLocalVideo(t, root, stem+".mp4", []byte("video"))
				writeLocalFile(t, root, stem+".srt", []byte("subtitle"))
			}
			failure := errors.New("notification persistence failed")
			calls := 0
			scanner.SetMediaNotifier(localNotifier(func(ctx context.Context, tx *ent.Tx, path string) error {
				calls++
				if err := tx.EmbyNotification.Create().SetTarget("emby").SetPath(path).OnConflictColumns(embynotification.FieldTarget, embynotification.FieldPath).UpdateNewValues().Exec(ctx); err != nil {
					return err
				}
				// Readers on another connection must see only previously committed batches.
				wantVisible := (calls - 1) * localScanBatchSize
				if got := scanner.db.File.Query().CountX(ctx); got != wantVisible {
					t.Errorf("uncommitted files visible: %d, want %d", got, wantVisible)
				}
				if got := scanner.db.EmbyNotification.Query().CountX(ctx); got != calls-1 {
					t.Errorf("uncommitted notification visible: %d, want %d", got, calls-1)
				}
				if outcome == "cancel" {
					cancel()
					return ctx.Err()
				}
				if outcome == "failure" || outcome == "second batch failure" && calls == 2 {
					return failure
				}
				return nil
			}))
			_, err := scanner.Scan(ctx, root)
			want := 0
			switch outcome {
			case "commit":
				want = count
				if err != nil {
					t.Fatal(err)
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation lost: %v", err)
				}
			default:
				if !errors.Is(err, failure) {
					t.Fatalf("notification failure lost: %v", err)
				}
				if calls == 2 {
					want = localScanBatchSize
				}
			}
			if files, movies, subs := scanner.db.File.Query().CountX(t.Context()), scanner.db.Movie.Query().CountX(t.Context()), scanner.db.Subtitle.Query().CountX(t.Context()); files != want || movies != want || subs != want {
				t.Fatalf("partial batch: files=%d movies=%d subtitles=%d, want %d each", files, movies, subs, want)
			}
			wantNotifications := 0
			if want > 0 {
				wantNotifications = 1
			}
			if got := scanner.db.EmbyNotification.Query().CountX(t.Context()); got != wantNotifications {
				t.Fatalf("notifications=%d, want %d", got, wantNotifications)
			}
			if !scanner.images.TryLockArtwork() {
				t.Fatal("artwork lock leaked after batch completion")
			}
			scanner.images.UnlockArtwork()
		})
	}
}

func TestLocalArtworkPreparationAllowsWritesAndBlocksPruningUntilCommit(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	scraper := scrape.New(scanner.db, nil, nil, scanner.images, nil, scrape.Dependencies{})
	magic := "local-scan-test:" + root // Unique even when this test is run repeatedly.
	decoded := 0
	image.RegisterFormat("local-scan-test", magic, func(io.Reader) (image.Image, error) {
		decoded++
		writeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := scanner.db.Movie.Create().SetCode("CONCURRENT-001").Exec(writeCtx); err != nil {
			t.Errorf("image decoder held the database writer: %v", err)
		}
		if scraper.TryLockArtwork() {
			scraper.UnlockArtwork()
			t.Error("cache maintenance could run during local artwork preparation")
		}
		return image.NewRGBA(image.Rect(0, 0, 16, 24)), nil
	}, nil)
	writeLocalFile(t, root, "TEST-001.strm", []byte("http://localhost/api/strm/play/local"))
	writeLocalFile(t, root, "poster.jpg", []byte(magic))
	notified := false
	scanner.SetMediaNotifier(localNotifier(func(ctx context.Context, tx *ent.Tx, path string) error {
		notified = true
		if scraper.TryLockArtwork() {
			scraper.UnlockArtwork()
			t.Error("cache protection ended before movie references committed")
		}
		return tx.EmbyNotification.Create().SetPath(path).Exec(ctx)
	}))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if decoded != 1 || !notified {
		t.Fatalf("test missed image decoding or commit: decoded=%d notified=%t", decoded, notified)
	}
	film := scanner.db.Movie.Query().Where(movie.CodeEQ("TEST-001")).OnlyX(ctx)
	if exists, err := scanner.images.Exists(scrape.MovieArtwork(film)); err != nil || !exists {
		t.Fatalf("committed artwork missing: %v", err)
	}
	if !scraper.TryLockArtwork() {
		t.Fatal("artwork lock leaked after commit")
	}
	scraper.UnlockArtwork()
}

func TestLocalScanRemovesDeletedFilesAndUnreferencedMovies(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx := t.Context()
	root, other := t.TempDir(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	writeLocalVideo(t, root, "TEST-002.mp4", []byte("video"))
	writeLocalVideo(t, other, "KEEP-001.mp4", []byte("video"))
	if _, err := scanner.Scan(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	// A cloud row that happens to live under the scanned path is not local data.
	scanner.db.File.Create().SetFileID("remote-1").SetName("REMOTE-1.mp4").SetSize(1).
		SetAccountID("account").SetRootID("root").SetPath(filepath.Join(root, "REMOTE-1.mp4")).SaveX(ctx)

	if err := os.Remove(filepath.Join(root, "TEST-001.mp4")); err != nil {
		t.Fatal(err)
	}
	writeLocalVideo(t, root, "TEST-003.mp4", []byte("video"))
	result, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemovedFiles != 1 || result.RemovedMovies != 1 {
		t.Fatalf("removals = %d files, %d movies, want 1 and 1", result.RemovedFiles, result.RemovedMovies)
	}
	if scanner.db.File.Query().Where(file.NameEQ("TEST-001.mp4")).ExistX(ctx) {
		t.Fatal("deleted file row survived the rescan")
	}
	if scanner.db.Movie.Query().Where(movie.CodeEQ("TEST-001")).ExistX(ctx) {
		t.Fatal("movie without files survived the rescan")
	}
	for _, name := range []string{"TEST-002.mp4", "TEST-003.mp4", "KEEP-001.mp4", "REMOTE-1.mp4"} {
		if !scanner.db.File.Query().Where(file.NameEQ(name)).ExistX(ctx) {
			t.Fatalf("file row %s was removed", name)
		}
	}
}

func TestLocalScanCleanupStaysWithinScannedRoot(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx := t.Context()
	root, other := t.TempDir(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	writeLocalVideo(t, root, "TEST-003.mp4", []byte("video"))
	writeLocalVideo(t, other, "TEST-002.mp4", []byte("video"))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Scan(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "TEST-001.mp4")); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if scanner.db.File.Query().Where(file.NameEQ("TEST-001.mp4")).ExistX(ctx) {
		t.Fatal("deleted file row survived the rescan")
	}
	for _, name := range []string{"TEST-002.mp4", "TEST-003.mp4"} {
		if !scanner.db.File.Query().Where(file.NameEQ(name)).ExistX(ctx) {
			t.Fatalf("cleanup removed the row for %s", name)
		}
	}
}

func TestLocalScanCleanupKeepsMoviesWithCloudFiles(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	writeLocalVideo(t, root, "TEST-002.mp4", []byte("video"))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	film := scanner.db.Movie.Query().Where(movie.CodeEQ("TEST-001")).OnlyX(ctx)
	scanner.db.File.Create().SetFileID("cloud-1").SetName("TEST-001.mp4").SetSize(1).
		SetAccountID("account").SetRootID("root").SetPath("/Movies/TEST-001.mp4").SetMovieID(film.ID).SaveX(ctx)
	if err := os.Remove(filepath.Join(root, "TEST-001.mp4")); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if scanner.db.File.Query().Where(file.NameEQ("TEST-001.mp4"), file.AccountIDEQ(domain.LocalAccountID)).ExistX(ctx) {
		t.Fatal("stale local file row survived the rescan")
	}
	if !scanner.db.Movie.Query().Where(movie.IDEQ(film.ID)).ExistX(ctx) {
		t.Fatal("movie still backed by a cloud file was deleted")
	}
}

// Stale rows are checked in batches; surviving files in the first and last
// batch prove no batch is skipped. An exact multiple of the batch size also
// exercises the empty batch that ends the loop.
func TestLocalRescanMigratesLegacyRootBeforeManualSkip(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	row := scanner.db.File.Query().OnlyX(ctx)
	if row.RootID != root {
		t.Fatalf("new root = %q, want %q", row.RootID, root)
	}
	row.Update().SetRootID(domain.LocalAccountID).ExecX(ctx)
	scanner.db.Movie.UpdateOneID(*row.MovieID).SetManualCode("TEST-002").ExecX(ctx)
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	updated := scanner.db.File.Query().OnlyX(ctx)
	if updated.ID != row.ID || updated.RootID != root || *updated.MovieID != *row.MovieID {
		t.Fatalf("migrated file = %+v", updated)
	}
}

func TestLegacyRootMigrationKeepsUnidentifiedMediaAndSkipsSibling(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "movie.mp4", []byte("video"))
	for name, path := range map[string]string{
		"movie":   filepath.Join(root, "movie.mp4"),
		"missing": filepath.Join(root, "gone.mp4"),
		"sibling": filepath.Join(root+"-other", "sibling.mp4"),
	} {
		scanner.db.File.Create().SetFileID(name).SetName(name + ".mp4").SetSize(1).
			SetAccountID(domain.LocalAccountID).SetRootID(domain.LocalAccountID).SetPath(path).ExecX(ctx)
	}
	result, err := scanner.Scan(ctx, root)
	if err != nil || result.RemovedFiles != 1 {
		t.Fatalf("migration = %+v, %v", result, err)
	}
	if scanner.db.File.Query().Where(file.FileIDEQ("movie")).OnlyX(ctx).RootID != root ||
		scanner.db.File.Query().Where(file.FileIDEQ("sibling")).OnlyX(ctx).RootID != domain.LocalAccountID {
		t.Fatal("legacy migration did not respect directory boundaries")
	}
}

func TestRemoveStaleLocalFilesChecksEveryBatch(t *testing.T) {
	for _, total := range []int{staleFileBatchSize, 2*staleFileBatchSize + 3} {
		t.Run(fmt.Sprintf("%d rows", total), func(t *testing.T) {
			scanner := localScannerFixture(t)
			ctx, root := t.Context(), t.TempDir()
			kept := map[int]bool{0: true, total - 1: true}
			seen := make(map[string]bool)
			for i := 0; i < total; i++ {
				name := fmt.Sprintf("TEST-%04d.mp4", i)
				if kept[i] {
					seen[filepath.Join(root, name)] = true
				}
				scanner.db.File.Create().SetFileID(fmt.Sprintf("local-%d", i)).SetName(name).SetSize(1).
					SetAccountID(domain.LocalAccountID).SetRootID(root).
					SetPath(filepath.Join(root, name)).ExecX(ctx)
			}
			removed, movies, err := scanner.removeStaleLocalFiles(ctx, root, seen)
			if err != nil {
				t.Fatal(err)
			}
			if removed != total-len(kept) || movies != 0 {
				t.Fatalf("removals = %d files, %d movies, want %d and 0", removed, movies, total-len(kept))
			}
			if remaining := scanner.db.File.Query().CountX(ctx); remaining != len(kept) {
				t.Fatalf("remaining local files = %d, want %d", remaining, len(kept))
			}
			for i := range kept {
				if !scanner.db.File.Query().Where(file.FileIDEQ(fmt.Sprintf("local-%d", i))).ExistX(ctx) {
					t.Fatalf("existing file in row %d was removed", i)
				}
			}
		})
	}
}

func TestLocalScanRemovesDeletedLinkedSTRM(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalFile(t, root, "LINK-001.strm", []byte("http://localhost/api/strm/play/remote-1"))
	writeLocalVideo(t, root, "TEST-002.mp4", []byte("video"))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	row := scanner.db.File.Query().Where(file.FileIDEQ("remote-1")).OnlyX(ctx)
	if row.AccountID != domain.LocalAccountID {
		t.Fatalf("linked .strm row account = %s", row.AccountID)
	}
	if err := os.Remove(filepath.Join(root, "LINK-001.strm")); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if scanner.db.File.Query().Where(file.FileIDEQ("remote-1")).ExistX(ctx) {
		t.Fatal("deleted .strm row survived the rescan")
	}
}

func TestLocalScanEmptyDirectoryWithoutIndexSucceeds(t *testing.T) {
	scanner := localScannerFixture(t)
	result, err := scanner.Scan(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if result.RemovedFiles != 0 || result.RemovedMovies != 0 {
		t.Fatalf("removals = %d files, %d movies, want none", result.RemovedFiles, result.RemovedMovies)
	}
}

func TestLocalScanKeepsIndexWhenDirectoryIsEmpty(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "TEST-001.mp4")); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Scan(ctx, root); err == nil {
		t.Fatal("an empty local directory must not delete the indexed library")
	}
	if !scanner.db.File.Query().Where(file.NameEQ("TEST-001.mp4")).ExistX(ctx) {
		t.Fatal("indexed file row was removed by an empty scan")
	}
}

// BE-L-14: an unchanged local library must not be re-read, re-encoded or
// rewritten on every rescan, while a changed NFO still applies.
func TestLocalRescanSkipsUnchangedSidecars(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	notified := 0
	scanner.SetMediaNotifier(localNotifier(func(context.Context, *ent.Tx, string) error {
		notified++
		return nil
	}))
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	nfoBody, err := nfo.Encode(nfo.Movie{Code: "TEST-001", Title: "first import"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "TEST-001.nfo", nfoBody)
	writeLocalFile(t, root, "poster.jpg", testJPEG(t))
	writeLocalFile(t, root, "fanart.jpg", testJPEG(t))
	first, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if first.NFORead != 1 || notified != 1 {
		t.Fatalf("first import: nfo=%d notified=%d", first.NFORead, notified)
	}
	film := scanner.db.Movie.Query().Where(movie.CodeEQ("TEST-001")).OnlyX(ctx)
	record := scanner.db.File.Query().OnlyX(ctx)
	if record.SidecarSignature == "" {
		t.Fatal("import did not record the sidecar signature")
	}
	// A later scrape must survive a rescan of unchanged sidecars.
	scanner.db.Movie.UpdateOneID(film.ID).SetTitle("rescraped").SaveX(ctx)

	second, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if second.NFORead != 0 || notified != 1 {
		t.Fatalf("unchanged rescan: nfo=%d notified=%d", second.NFORead, notified)
	}
	if got := scanner.db.Movie.GetX(ctx, film.ID); got.Title != "rescraped" {
		t.Fatalf("unchanged rescan rewrote metadata: %q", got.Title)
	}

	// A changed NFO invalidates the fingerprint and is applied again.
	nfoBody, err = nfo.Encode(nfo.Movie{Code: "TEST-001", Title: "second import"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "TEST-001.nfo", nfoBody)
	third, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if third.NFORead != 1 || notified != 2 {
		t.Fatalf("changed rescan: nfo=%d notified=%d", third.NFORead, notified)
	}
	if got := scanner.db.Movie.GetX(ctx, film.ID); got.Title != "second import" {
		t.Fatalf("changed NFO was not applied: %q", got.Title)
	}
}

// BE-L-14: a broken NFO must never be fingerprinted, so every rescan retries it.
func TestLocalRescanRetriesBrokenNFO(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	writeLocalFile(t, root, "TEST-001.nfo", []byte("<movie><title>truncated"))
	for run := range 2 {
		result, err := scanner.Scan(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if result.NFORead != 0 {
			t.Fatalf("run %d: broken NFO counted as read: %+v", run, result)
		}
		if got := scanner.db.File.Query().OnlyX(ctx).SidecarSignature; got != "" {
			t.Fatalf("run %d: broken NFO was fingerprinted: %q", run, got)
		}
	}
}

// BE-L-14: replacing a poster is a sidecar change, so the import applies the
// unchanged NFO again and caches new artwork.
func TestLocalRescanReimportsChangedPoster(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	notified := 0
	scanner.SetMediaNotifier(localNotifier(func(context.Context, *ent.Tx, string) error {
		notified++
		return nil
	}))
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	nfoBody, err := nfo.Encode(nfo.Movie{Code: "TEST-001", Title: "from nfo"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "TEST-001.nfo", nfoBody)
	writeLocalFile(t, root, "poster.jpg", testJPEG(t))
	writeLocalFile(t, root, "fanart.jpg", testJPEG(t))
	first, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	film := scanner.db.Movie.Query().Where(movie.CodeEQ("TEST-001")).OnlyX(ctx)
	record := scanner.db.File.Query().OnlyX(ctx)
	if first.NFORead != 1 || notified != 1 || record.SidecarSignature == "" || film.Poster == nil {
		t.Fatalf("first import: nfo=%d notified=%d record=%+v film=%+v", first.NFORead, notified, record, film)
	}
	poster, signature := *film.Poster, record.SidecarSignature
	// Only the poster changes; the stale title must be restored by the reimport.
	scanner.db.Movie.UpdateOneID(film.ID).SetTitle("stale").SaveX(ctx)
	writeLocalFile(t, root, "poster.jpg", differentJPEG(t))
	second, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if second.NFORead != 1 || notified != 2 {
		t.Fatalf("changed poster: nfo=%d notified=%d", second.NFORead, notified)
	}
	film = scanner.db.Movie.GetX(ctx, film.ID)
	record = scanner.db.File.Query().OnlyX(ctx)
	if film.Title != "from nfo" || film.Poster == nil || *film.Poster == poster {
		t.Fatalf("changed poster was not reimported: title=%q poster=%v", film.Title, film.Poster)
	}
	if record.SidecarSignature == signature {
		t.Fatal("changed poster did not update the sidecar signature")
	}
}

// BE-L-14: file facts are checked separately from sidecars, so a rewritten
// video is imported again even when its NFO and artwork are unchanged.
func TestLocalRescanReimportsWhenMediaFileChanges(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	notified := 0
	scanner.SetMediaNotifier(localNotifier(func(context.Context, *ent.Tx, string) error {
		notified++
		return nil
	}))
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	nfoBody, err := nfo.Encode(nfo.Movie{Code: "TEST-001", Title: "from nfo"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "TEST-001.nfo", nfoBody)
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	record := scanner.db.File.Query().OnlyX(ctx)
	if record.SidecarSignature == "" || notified != 1 {
		t.Fatalf("first import: record=%+v notified=%d", record, notified)
	}
	body := []byte("a longer video body")
	writeLocalVideo(t, root, "TEST-001.mp4", body)
	result, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if result.NFORead != 1 || notified != 2 {
		t.Fatalf("changed media file: nfo=%d notified=%d", result.NFORead, notified)
	}
	if got := scanner.db.File.Query().OnlyX(ctx); got.Size != domain.MinVideoSize+int64(len(body)) {
		t.Fatalf("media file size was not refreshed: %d, want %d", got.Size, domain.MinVideoSize+int64(len(body)))
	}
}

func TestLocalRescanRestoresMissingCachedArtwork(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cacheDir := t.TempDir()
	images, err := mediaimage.NewCache(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	scanner := NewLocalScanner(store.Client, images)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	nfoBody, err := nfo.Encode(nfo.Movie{Code: "TEST-001", Title: "from nfo"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "TEST-001.nfo", nfoBody)
	writeLocalFile(t, root, "poster.jpg", testJPEG(t))
	writeLocalFile(t, root, "fanart.jpg", testJPEG(t))
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	film := store.Client.Movie.Query().Where(movie.CodeEQ("TEST-001")).OnlyX(ctx)
	if exists, err := images.Exists(scrape.MovieArtwork(film)); err != nil || !exists {
		t.Fatalf("first import did not cache artwork: %v", err)
	}
	// Removing one cache entry must force the import to restore it, not leave
	// the movie pointing at a missing file.
	cached := filepath.Join(cacheDir, "images", strings.TrimPrefix(*film.Poster, mediaimage.URLPrefix)+".jpg")
	if err := os.Remove(cached); err != nil {
		t.Fatal(err)
	}
	second, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if second.NFORead != 1 {
		t.Fatalf("missing artwork did not trigger preparation: nfo=%d", second.NFORead)
	}
	film = store.Client.Movie.GetX(ctx, film.ID)
	if exists, err := images.Exists(scrape.MovieArtwork(film)); err != nil || !exists {
		t.Fatalf("missing artwork was not restored: %v", err)
	}
	third, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if third.NFORead != 0 {
		t.Fatalf("restored artwork was prepared again: nfo=%d", third.NFORead)
	}
}

func TestLocalScanKeepsRowsForUnidentifiedFilesStillOnDisk(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	movieDir := filepath.Join(root, "无码影片")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLocalVideo(t, movieDir, "movie.mp4", []byte("video"))
	nfoBytes, err := nfo.Encode(nfo.Movie{Code: "ABP-777", Title: "NFO only title"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, movieDir, "movie.nfo", nfoBytes)
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	film := scanner.db.Movie.Query().Where(movie.CodeEQ("ABP-777")).OnlyX(ctx)
	if err := os.Remove(filepath.Join(movieDir, "movie.nfo")); err != nil {
		t.Fatal(err)
	}
	// Without its NFO the file can no longer be identified, but it still exists.
	if _, err := scanner.Scan(ctx, root); err != nil {
		t.Fatal(err)
	}
	record := scanner.db.File.Query().Where(file.NameEQ("movie.mp4")).OnlyX(ctx)
	if record.MovieID == nil || *record.MovieID != film.ID {
		t.Fatalf("file still on disk lost its movie association: %+v", record)
	}
}

// BE-L-14: a valid NFO whose metadata cannot be saved must not be
// fingerprinted, so every rescan retries the failed write.
func TestLocalRescanRetriesFailedMetadataWrite(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	nfoBody, err := nfo.Encode(nfo.Movie{Code: "TEST-001", Title: "bad date", Premiered: "not-a-date"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "TEST-001.nfo", nfoBody)
	for run := range 2 {
		result, err := scanner.Scan(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if result.NFORead != 1 {
			t.Fatalf("run %d: failed metadata write was not retried: %+v", run, result)
		}
		if got := scanner.db.File.Query().OnlyX(ctx).SidecarSignature; got != "" {
			t.Fatalf("run %d: failed metadata write was fingerprinted: %q", run, got)
		}
	}
}

// BE-L-14: a sidecarless video is fingerprinted as well, so a rescan does not
// notify Emby again for an unchanged directory.
func TestLocalRescanSkipsSidecarlessVideos(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	notified := 0
	scanner.SetMediaNotifier(localNotifier(func(context.Context, *ent.Tx, string) error {
		notified++
		return nil
	}))
	writeLocalVideo(t, root, "TEST-001.mp4", []byte("video"))
	first, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if first.NFORead != 0 || notified != 1 {
		t.Fatalf("first import: nfo=%d notified=%d", first.NFORead, notified)
	}
	if record := scanner.db.File.Query().OnlyX(ctx); record.SidecarSignature == "" {
		t.Fatal("sidecarless import did not record a fingerprint")
	}
	second, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if second.NFORead != 0 || second.MoviesAdded != 0 || notified != 1 {
		t.Fatalf("sidecarless rescan: nfo=%d added=%d notified=%d", second.NFORead, second.MoviesAdded, notified)
	}
}

func TestFindMatchingSidecarsRequireExactName(t *testing.T) {
	dir := t.TempDir()
	join := func(name string) string { return filepath.Join(dir, name) }
	movieNFO := join("movie.nfo")
	if got := findMatchingNFO(dir, "video", "ABP-001", []string{movieNFO}); got != "" {
		t.Fatalf("generic movie.nfo bound to unrelated media: %q", got)
	}
	if got := findMatchingNFO(dir, "movie", "", []string{movieNFO}); got != movieNFO {
		t.Fatalf("movie.nfo did not match movie-named media: %q", got)
	}
	lone := join("AAA-111.nfo")
	if got := findMatchingNFO(dir, "video", "ABP-001", []string{lone}); got != "" {
		t.Fatalf("lone NFO bound despite mismatched code: %q", got)
	}
	if got := findMatchingNFO(dir, "ABP-001-title", "ABP-001", []string{join("ABP-001.nfo")}); got == "" {
		t.Fatal("code-named NFO did not match")
	}
	if got := findMatchingNFO(dir, "ABP-001-title", "ABP-001", []string{lone}); got != "" {
		t.Fatalf("unrelated code-named NFO matched: %q", got)
	}

	sub := join("AAA-111.srt")
	if got := findMatchingSubtitles("video", "ABP-001", []string{sub}); len(got) != 0 {
		t.Fatalf("lone subtitle bound despite mismatched stem/code: %v", got)
	}
	if got := findMatchingSubtitles("AAA-111-title", "AAA-111", []string{sub}); !slices.Equal(got, []string{sub}) {
		t.Fatalf("code-prefixed subtitle = %v", got)
	}
	if got := findMatchingSubtitles("ABP-001", "ABP-001", []string{join("ABP-001.zh-CN.srt")}); len(got) != 1 {
		t.Fatalf("stem-prefixed subtitle = %v", got)
	}
}

func TestLocalScanDoesNotSerializeSidecarsAcrossSharedDirectory(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "AAA-001.mp4", []byte("first"))
	writeLocalVideo(t, root, "BBB-002.mp4", []byte("second"))
	nfoBody, err := nfo.Encode(nfo.Movie{Code: "AAA-001", Title: "wrong movie metadata"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "movie.nfo", nfoBody)
	writeLocalFile(t, root, "CCC-003.srt", []byte("subtitle"))
	result, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaFiles != 2 || result.MoviesAdded != 2 || result.NFORead != 0 || len(result.PendingMovieIDs) != 2 {
		t.Fatalf("shared sidecars were applied: %+v", result)
	}
	if got := scanner.db.Subtitle.Query().CountX(ctx); got != 0 {
		t.Fatalf("foreign subtitle was indexed: %d", got)
	}
	for _, code := range []string{"AAA-001", "BBB-002"} {
		film := scanner.db.Movie.Query().Where(movie.CodeEQ(code)).OnlyX(ctx)
		if film.Title == "wrong movie metadata" || film.ScrapeStatus != movie.ScrapeStatusPending {
			t.Fatalf("movie %s consumed foreign NFO: %+v", code, film)
		}
	}
}

func TestLocalScanBindsExactSidecarsInSharedDirectory(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalVideo(t, root, "AAA-001.mp4", []byte("first"))
	writeLocalVideo(t, root, "BBB-002.mp4", []byte("second"))
	nfoBody, err := nfo.Encode(nfo.Movie{Code: "AAA-001", Title: "exact NFO"})
	if err != nil {
		t.Fatal(err)
	}
	writeLocalFile(t, root, "AAA-001.nfo", nfoBody)
	writeLocalFile(t, root, "AAA-001.srt", []byte("aaa subtitle"))
	writeLocalFile(t, root, "BBB-002.srt", []byte("bbb subtitle"))
	result, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaFiles != 2 || result.MoviesAdded != 2 || result.NFORead != 1 {
		t.Fatalf("exact sidecars were not applied: %+v", result)
	}
	aaa := scanner.db.Movie.Query().Where(movie.CodeEQ("AAA-001")).OnlyX(ctx)
	bbb := scanner.db.Movie.Query().Where(movie.CodeEQ("BBB-002")).OnlyX(ctx)
	if aaa.Title != "exact NFO" || aaa.ScrapeStatus != movie.ScrapeStatusDone {
		t.Fatalf("exact NFO was not applied: %+v", aaa)
	}
	if bbb.Title == "exact NFO" || bbb.ScrapeStatus != movie.ScrapeStatusPending {
		t.Fatalf("NFO leaked to another movie: %+v", bbb)
	}
	subs := scanner.db.Subtitle.Query().AllX(ctx)
	if len(subs) != 2 {
		t.Fatalf("subtitles = %d, want 2", len(subs))
	}
	for _, sub := range subs {
		want := aaa.ID
		if sub.Name == "BBB-002.srt" {
			want = bbb.ID
		}
		if sub.MovieID != want {
			t.Fatalf("subtitle %s bound to movie %d, want %d", sub.Name, sub.MovieID, want)
		}
	}
}

func TestLocalArtworkFailuresAreLoggedAndRetried(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	prepare := func(name, poster, fanart string) *localMedia {
		t.Helper()
		media := &localMedia{path: filepath.Join(root, name), name: name, posterPath: poster, fanartPath: fanart}
		if err := scanner.prepareMedia(ctx, media); err != nil {
			t.Fatal(err)
		}
		return media
	}

	invalid := filepath.Join(root, "invalid.jpg")
	writeLocalFile(t, root, "invalid.jpg", []byte("not an image"))
	media := prepare("AAA-001.mp4", invalid, "")
	if media.artwork != (mediaimage.Artwork{}) || sidecarsApplied(media, true) {
		t.Fatalf("invalid poster produced artwork or fingerprint: %+v", media)
	}
	if !strings.Contains(logs.String(), "failed to restore local artwork") || !strings.Contains(logs.String(), invalid) {
		t.Fatalf("restore failure not logged: %q", logs.String())
	}

	missing := filepath.Join(root, "missing.jpg")
	media = prepare("BBB-002.mp4", missing, "")
	if media.artwork != (mediaimage.Artwork{}) || sidecarsApplied(media, true) {
		t.Fatalf("missing poster produced artwork or fingerprint: %+v", media)
	}
	if !strings.Contains(logs.String(), "failed to read local poster") || !strings.Contains(logs.String(), missing) {
		t.Fatalf("poster read failure not logged: %q", logs.String())
	}

	empty := filepath.Join(root, "empty.jpg")
	writeLocalFile(t, root, "empty.jpg", nil)
	media = prepare("CCC-003.mp4", empty, "")
	if media.artwork != (mediaimage.Artwork{}) || sidecarsApplied(media, true) {
		t.Fatalf("empty poster produced artwork or fingerprint: %+v", media)
	}
	if !strings.Contains(logs.String(), "local poster is empty") || !strings.Contains(logs.String(), empty) {
		t.Fatalf("empty poster not logged: %q", logs.String())
	}

	poster := filepath.Join(root, "poster.jpg")
	writeLocalFile(t, root, "poster.jpg", testJPEG(t))
	media = prepare("DDD-004.mp4", poster, missing)
	if media.artwork == (mediaimage.Artwork{}) || !media.fanartFailed || sidecarsApplied(media, true) {
		t.Fatalf("fanart fallback state = %+v", media)
	}
	if !strings.Contains(logs.String(), "failed to read local fanart") || !strings.Contains(logs.String(), missing) {
		t.Fatalf("fanart read failure not logged: %q", logs.String())
	}
}
