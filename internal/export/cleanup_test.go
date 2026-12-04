package export

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveMovieExportOnlyDeletesMiyabiGeneratedFiles(t *testing.T) {
	root := t.TempDir()

	customDir := EmbyMovieDir(root, "CUSTOM-001")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	customFile := filepath.Join(customDir, "notes.txt")
	if err := os.WriteFile(customFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	removed, err := RemoveMovieExport(root, "CUSTOM-001")
	if err != nil || removed {
		t.Fatalf("custom directory removed=%v err=%v", removed, err)
	}
	if body, err := os.ReadFile(customFile); err != nil || string(body) != "keep" {
		t.Fatalf("custom file changed: %q %v", body, err)
	}

	movieDir := EmbyMovieDir(root, "ABP-123")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"ABP-123.nfo":   "<movie><miyabi_zone>censored</miyabi_zone></movie>",
		"ABP-123.strm":  STRMPlayPath + "123",
		"poster.jpg":    "poster",
		"user-note.txt": "keep",
	} {
		if err := os.WriteFile(filepath.Join(movieDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err = RemoveMovieExport(root, "ABP-123")
	if err != nil || !removed {
		t.Fatalf("Miyabi export removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(movieDir, "user-note.txt")); err != nil {
		t.Fatal("user file was deleted from a mixed export directory")
	}
	for _, name := range []string{"ABP-123.nfo", "ABP-123.strm"} {
		if _, err := os.Stat(filepath.Join(movieDir, name)); !os.IsNotExist(err) {
			t.Fatalf("generated file remains: %s", name)
		}
	}
	if _, err := os.Stat(filepath.Join(movieDir, "poster.jpg")); err != nil {
		t.Fatal("unverified image should be preserved in a mixed directory")
	}
}
