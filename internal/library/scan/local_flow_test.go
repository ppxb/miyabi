package scan

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
)

func TestLocalScanSkipsVideosBelowMinVideoSize(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalFile(t, root, "AAA-001.mp4", []byte("trailer"))
	writeLocalVideo(t, root, "BBB-002.mp4", []byte("feature"))
	writeLocalFile(t, root, "CCC-003.strm", []byte("http://localhost/stream"))

	result, err := scanner.Scan(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if result.MediaFiles != 2 || result.MoviesAdded != 2 {
		t.Fatalf("result = %+v, want matches only for the qualifying video and strm", result)
	}
	if scanner.db.Movie.Query().Where(movie.CodeEQ("AAA-001")).ExistX(ctx) {
		t.Fatal("small trailer below MinVideoSize was imported")
	}
	if scanner.db.File.Query().Where(file.NameEQ("AAA-001.mp4")).ExistX(ctx) {
		t.Fatal("small trailer was indexed")
	}
	for _, code := range []string{"BBB-002", "CCC-003"} {
		if !scanner.db.Movie.Query().Where(movie.CodeEQ(code)).ExistX(ctx) {
			t.Fatalf("qualifying media %s was not imported", code)
		}
	}
}

func TestLocalScanObserverStopsAndReportsProgress(t *testing.T) {
	scanner := localScannerFixture(t)
	ctx, root := t.Context(), t.TempDir()
	writeLocalFile(t, root, "ABC-001.strm", []byte("http://localhost/stream"))
	stop := errors.New("stop scan")
	var last LocalScanProgress
	calls := 0
	_, err := scanner.ScanWithObserver(ctx, root, func(_ context.Context, progress LocalScanProgress) error {
		calls++
		last = progress
		if calls == 3 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) {
		t.Fatalf("error = %v, want observer stop", err)
	}
	if last.CurrentPath != root || last.FilesScanned != 1 || last.MediaFiles != 1 {
		t.Fatalf("last progress = %+v", last)
	}
	if scanner.db.File.Query().CountX(ctx) != 0 {
		t.Fatal("ingest ran after the observer stopped the scan")
	}
}

func TestFindMatchingArtworkSupportsJPEGAndWebP(t *testing.T) {
	dir := t.TempDir()
	poster := filepath.Join(dir, "cover.jpeg")
	fanart := filepath.Join(dir, "MOVIE-fanart.webp")
	gotPoster, gotFanart := findMatchingArtwork(dir, "MOVIE", []string{poster, fanart})
	if gotPoster != poster || gotFanart != fanart {
		t.Fatalf("artwork = %q/%q, want %q/%q", gotPoster, gotFanart, poster, fanart)
	}
	if !isImageFile("A.JPEG") || !isImageFile("a.webp") {
		t.Fatal("jpeg/webp are not recognized as image sidecars")
	}
}
