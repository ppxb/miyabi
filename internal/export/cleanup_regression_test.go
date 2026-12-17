package export

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestRemoveMovieExportRemovesExportedSubtitlesAndDirectory(t *testing.T) {
	root := t.TempDir()
	code := "ABP-123"
	dir := EmbyMovieDir(root, code)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		code + ".nfo":             "<movie><miyabi_title>title</miyabi_title></movie>",
		"movie.nfo":               "<movie><miyabi_title>title</miyabi_title></movie>",
		code + ".strm":            STRMPlayPath + "123",
		"poster.jpg":              "poster",
		"fanart.jpg":              "fanart",
		code + ".zh-CN.srt":       "subtitle",
		code + ".extended.en.ass": "styled subtitle",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := RemoveMovieExport(root, code, code+".zh-CN.srt", code+".extended.en.ass")
	if err != nil || !removed {
		t.Fatalf("RemoveMovieExport = %v, %v; want true, nil", removed, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("exported movie directory remains: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
		t.Fatalf("empty prefix directory remains: %v", err)
	}
}

func TestRemoveMovieExportPreservesUnownedSubtitles(t *testing.T) {
	root := t.TempDir()
	code := "ABP-123"
	dir := EmbyMovieDir(root, code)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		code + ".nfo":    "<movie><miyabi_title>title</miyabi_title></movie>",
		code + ".strm":   STRMPlayPath + "123",
		"poster.jpg":     "poster",
		code + ".en.srt": "local user subtitle",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := RemoveMovieExport(root, code)
	if err != nil || !removed {
		t.Fatalf("RemoveMovieExport = %v, %v; want true, nil", removed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, code+".en.srt")); err != nil {
		t.Fatalf("unowned subtitle was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, code+".nfo")); !os.IsNotExist(err) {
		t.Fatalf("marked NFO was not removed: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("directory with user subtitle was removed: %v", err)
	}
}

func TestRemoveMovieExportCleansOwnedSubtitlesInMixedDirectory(t *testing.T) {
	root := t.TempDir()
	code := "ABP-123"
	dir := EmbyMovieDir(root, code)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		code + ".nfo":       "<movie><miyabi_title>title</miyabi_title></movie>",
		code + ".strm":      STRMPlayPath + "123",
		code + ".zh-CN.srt": "exported subtitle",
		"notes.txt":         "keep",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := RemoveMovieExport(root, code, code+".zh-CN.srt")
	if err != nil || !removed {
		t.Fatalf("RemoveMovieExport = %v, %v; want true, nil", removed, err)
	}
	if _, err := os.Stat(filepath.Join(dir, code+".zh-CN.srt")); !os.IsNotExist(err) {
		t.Fatalf("owned exported subtitle remains: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "notes.txt")); err != nil || string(body) != "keep" {
		t.Fatalf("user file changed: %q, %v", body, err)
	}
}

func TestWriteMediaCleansObsoleteSTRMOnlyWhenGenerated(t *testing.T) {
	root := t.TempDir()
	cfg := Config{EmbyDir: filepath.Join(root, "emby"), PublicURL: "http://localhost:8080", STRMToken: "tok"}
	const code = "MIDE-123"
	doc := nfo.Movie{Code: code, Title: "Clean Test"}
	single := []pan.File{{ID: "v1", Name: code + ".mp4"}}
	if _, err := WriteMedia(cfg, code, doc, single, nil, nil); err != nil {
		t.Fatalf("first export failed: %v", err)
	}
	dir := EmbyMovieDir(cfg.EmbyDir, code)
	extra := map[string]string{
		code + "-cd8.strm":    "user strm without marker",
		code + "-custom.strm": "user custom strm",
		"mide-1234.strm":      "another movie's strm",
		code + "-cd7.STRM":    STRMPlayPath + "777",
	}
	for name, body := range extra {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	twoVideos := []pan.File{
		{ID: "v1", Name: code + "-cd1.mp4"},
		{ID: "v2", Name: code + "-cd2.mp4"},
	}
	if _, err := WriteMedia(cfg, code, doc, twoVideos, nil, nil); err != nil {
		t.Fatalf("second export failed: %v", err)
	}
	for _, name := range []string{code + ".strm", code + "-cd7.STRM"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("obsolete generated strm remains: %s", name)
		}
	}
	for _, name := range []string{code + "-cd1.strm", code + "-cd2.strm", code + "-cd8.strm", code + "-custom.strm", "mide-1234.strm"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected file missing: %s, %v", name, err)
		}
	}
}
