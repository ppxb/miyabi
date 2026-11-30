package export

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/config"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestExportUsesResolvedApplicationDefaults(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("MIYABI_DATA_DIR", filepath.Join(root, "custom-data"))
	t.Setenv("MIYABI_LISTEN", ":9090")
	t.Setenv("MIYABI_LOG_LEVEL", "info")
	t.Setenv("MIYABI_EMBY_DIR", "")
	t.Setenv("MIYABI_ACCESS_PASSWORD", "password")
	wantDir := filepath.Join(root, "custom-data", "emby")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	doc := nfo.Movie{Code: "ABP-123", Title: "Saved title"}
	if _, err := WriteMedia(Config{EmbyDir: cfg.EmbyDir, PublicURL: cfg.PublicURL, STRMToken: cfg.STRMToken}, doc.Code, doc,
		[]pan.File{{ID: "video-1", Name: "ABP-123.mp4"}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(wantDir, "ABP", doc.Code, doc.Code+".strm"))
	if err != nil {
		t.Fatal(err)
	}
	playURL, err := url.Parse(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if playURL.Scheme != "http" || playURL.Hostname() == "" || playURL.Port() != "9090" ||
		playURL.Path != "/api/strm/play/video-1" || cfg.STRMToken == "" || playURL.Query().Get("token") != cfg.STRMToken {
		t.Fatalf("incorrect exported playback URL: %s", playURL)
	}
	if _, err := os.Stat(filepath.Join(root, "data")); !os.IsNotExist(err) {
		t.Fatalf("unexpected fallback data directory: %v", err)
	}
}

func TestExportRejectsMissingDestinationsBeforeCreatingFiles(t *testing.T) {
	for _, tc := range []struct {
		name, directory, publicURL string
	}{
		{"missing directory", "", "http://localhost:9090"},
		{"blank directory", " \t", "http://localhost:9090"},
		{"missing URL", "exports", ""},
		{"blank URL", "exports", " \t"},
		{"slash-only URL", "exports", " / "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			doc := nfo.Movie{Code: "ABP-123", Title: "Saved title"}
			_, err := WriteMedia(Config{EmbyDir: tc.directory, PublicURL: tc.publicURL, STRMToken: ""}, doc.Code, doc,
				[]pan.File{{ID: "video-1", Name: "ABP-123.mp4"}}, []byte("poster"), []byte("fanart"))
			if err == nil {
				t.Fatal("missing export destination accepted")
			}
			entries, err := os.ReadDir(".")
			if err != nil || len(entries) != 0 {
				t.Fatalf("invalid export created files: %v, %v", entries, err)
			}
		})
	}
}
