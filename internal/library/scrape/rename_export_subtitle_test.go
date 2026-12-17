package scrape

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/export"
)

func TestCorrectedExportCleanupRemovesOwnedSubtitlesAndEmptyDirectory(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service := &Service{db: store.Client}
	record := store.Client.Movie.Create().SetCode("IPX-123").
		SetMetadataSnapshot(&domain.MetadataSnapshot{Code: "ABP-001"}).SaveX(t.Context())
	store.Client.Subtitle.Create().SetMovieID(record.ID).SetName("ABP-001.zh-CN.srt").
		SetLanguage("zh-CN").SetVersionTag("standard").SetFormat("srt").SetSource("online").
		SetSourceURL("https://example.com/sub.srt").
		SetStoragePath(filepath.Join(t.TempDir(), "sub.srt")).ExecX(t.Context())
	root := t.TempDir()
	oldDir := export.EmbyMovieDir(root, "ABP-001")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	generated := []string{
		"ABP-001.nfo", "movie.nfo", "ABP-001.strm", "ABP-001-cd1.strm",
		"poster.jpg", "fanart.jpg", "ABP-001.zh-CN.srt",
	}
	for _, name := range generated {
		if err := os.WriteFile(filepath.Join(oldDir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path, err := service.removePreviousExport(t.Context(), root, record, record.Code)
	if err != nil || path != oldDir {
		t.Fatalf("removePreviousExport = %q, %v; want %q", path, err, oldDir)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("empty old export directory remains: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(oldDir)); !os.IsNotExist(err) {
		t.Fatalf("empty prefix directory remains: %v", err)
	}
}

func TestCorrectedExportCleanupPreservesLocalSubtitles(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service := &Service{db: store.Client}
	record := store.Client.Movie.Create().SetCode("IPX-123").
		SetMetadataSnapshot(&domain.MetadataSnapshot{Code: "ABP-001"}).SaveX(t.Context())
	root := t.TempDir()
	oldDir := export.EmbyMovieDir(root, "ABP-001")
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ABP-001.nfo", "ABP-001.strm", "poster.jpg", "ABP-001.en.srt"} {
		if err := os.WriteFile(filepath.Join(oldDir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	path, err := service.removePreviousExport(t.Context(), root, record, record.Code)
	if err != nil || path != oldDir {
		t.Fatalf("removePreviousExport = %q, %v; want %q", path, err, oldDir)
	}
	if body, err := os.ReadFile(filepath.Join(oldDir, "ABP-001.en.srt")); err != nil || string(body) != "ABP-001.en.srt" {
		t.Fatalf("local subtitle changed: %q, %v", body, err)
	}
	for _, name := range []string{"ABP-001.nfo", "ABP-001.strm", "poster.jpg"} {
		if _, err := os.Stat(filepath.Join(oldDir, name)); !os.IsNotExist(err) {
			t.Fatalf("generated file remains: %s", name)
		}
	}
}
