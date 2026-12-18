package maintenance

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/logging"
)

func writeDataFile(t *testing.T, root, relative string, content []byte) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func storageCategory(t *testing.T, usage StorageUsage, kind string) StorageCategory {
	t.Helper()
	for _, category := range usage.Categories {
		if category.Kind == kind {
			return category
		}
	}
	t.Fatalf("missing storage category %s in %+v", kind, usage.Categories)
	return StorageCategory{}
}

func TestInfoReportsStorageBreakdown(t *testing.T) {
	service := dataFixture(t)
	ctx := t.Context()
	dataArtwork(t, service, 7)
	writeDataFile(t, service.directory, "images/thumbnails/thumb.jpg", []byte("thumb"))
	writeDataFile(t, service.directory, "subtitles/a.srt", bytes.Repeat([]byte("s"), 11))
	writeDataFile(t, service.directory, "actors/avatar.jpg", bytes.Repeat([]byte("a"), 13))
	writeDataFile(t, service.directory, "gfriends_tree.json", bytes.Repeat([]byte("g"), 17))
	writeDataFile(t, service.directory, "emby/FOO/movie.nfo", bytes.Repeat([]byte("e"), 19))
	writeDataFile(t, service.directory, "image-signing.key", bytes.Repeat([]byte("k"), 7))
	writeDataFile(t, service.directory, "miyabi.log", []byte("log!"))
	writeDataFile(t, service.directory, "miyabi.log.1", []byte("old-log"))

	info, err := service.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	usage := info.Storage
	if len(usage.Categories) != len(storageKinds) {
		t.Fatalf("categories = %d, want %d", len(usage.Categories), len(storageKinds))
	}
	var total int64
	var files int
	for index, category := range usage.Categories {
		if category.Kind != storageKinds[index] {
			t.Fatalf("category %d = %q, want %q", index, category.Kind, storageKinds[index])
		}
		total += category.SizeBytes
		files += category.FileCount
	}
	if usage.TotalSizeBytes != total || usage.FileCount != files {
		t.Fatalf("totals = %d/%d, want %d/%d", usage.TotalSizeBytes, usage.FileCount, total, files)
	}
	if usage.ImageCount != 5 || usage.NFOCount != 1 || usage.SubtitleCount != 1 {
		t.Fatalf("file types = images %d nfo %d subtitles %d", usage.ImageCount, usage.NFOCount, usage.SubtitleCount)
	}
	if database := storageCategory(t, usage, StorageDatabase); database.SizeBytes != info.DatabaseSizeBytes ||
		database.SizeBytes == 0 || database.FileCount == 0 {
		t.Fatalf("database category = %+v, database_size_bytes = %d", database, info.DatabaseSizeBytes)
	}
	if artwork := storageCategory(t, usage, StorageArtwork); artwork.SizeBytes != info.Cache.SizeBytes || artwork.FileCount != info.Cache.EntryCount {
		t.Fatalf("artwork category = %+v, cache stats = %+v", artwork, info.Cache)
	}
	thumbnails := storageCategory(t, usage, StorageThumbnails)
	if thumbnails.SizeBytes != 5 || thumbnails.FileCount != 1 {
		t.Fatalf("thumbnails category = %+v", thumbnails)
	}
	logs := storageCategory(t, usage, StorageLogs)
	if logs.SizeBytes != 11 || logs.FileCount != 2 {
		t.Fatalf("logs category = %+v", logs)
	}
	subtitles := storageCategory(t, usage, StorageSubtitles)
	if subtitles.SizeBytes != 11 || subtitles.FileCount != 1 {
		t.Fatalf("subtitles category = %+v", subtitles)
	}
	actors := storageCategory(t, usage, StorageActors)
	if actors.SizeBytes != 30 || actors.FileCount != 2 {
		t.Fatalf("actors category = %+v", actors)
	}
	emby := storageCategory(t, usage, StorageEmby)
	if emby.SizeBytes != 19 || emby.FileCount != 1 {
		t.Fatalf("emby category = %+v", emby)
	}
	other := storageCategory(t, usage, StorageOther)
	if other.SizeBytes != 7 || other.FileCount != 1 {
		t.Fatalf("other category = %+v", other)
	}
}

func TestLogMetaReportsBackupAndRotationLimit(t *testing.T) {
	service := dataFixture(t)
	path := logging.Path(service.directory)
	if err := os.WriteFile(path, []byte("current\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+logging.BackupSuffix, []byte("previous\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := service.LogMeta(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if meta.BackupPath != path+logging.BackupSuffix || meta.SizeBytes != int64(len("current\n")) ||
		meta.BackupSizeBytes != int64(len("previous\n")) || meta.MaxFileBytes != logging.MaxFileBytes ||
		meta.DroppedRecords != logging.DroppedRecords() {
		t.Fatalf("log meta = %+v", meta)
	}
	info, err := service.Logs(t.Context(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if info.BackupPath != meta.BackupPath || info.BackupSizeBytes != meta.BackupSizeBytes ||
		info.MaxFileBytes != meta.MaxFileBytes || info.DroppedRecords != meta.DroppedRecords ||
		len(info.Lines) != 1 || info.Lines[0] != "current" {
		t.Fatalf("log info = %+v", info)
	}
}
