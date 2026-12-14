package playback

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
)

func TestLocalStreamResolvesSTRMWrapper(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	root := t.TempDir()
	files := map[string]string{
		"wrapped.strm": "\n  https://cdn.example/video.mp4  \n",
		"upper.STRM":   "https://cdn.example/upper.mp4",
		"blank.strm":   "\n \t\n",
		"invalid.strm": "file:///etc/passwd",
		"video.mp4":    "video-bytes",
	}
	film := store.Client.Movie.Create().SetCode("ABP-002").SaveX(ctx)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		store.Client.File.Create().SetFileID("local-" + name).SetName(name).SetSize(int64(len(body))).
			SetAccountID(domain.LocalAccountID).SetRootID(domain.LocalAccountID).SetPath(name).SetMovieID(film.ID).ExecX(ctx)
	}
	service := New(store.Client, nil, time.Minute, func(context.Context) ([]string, error) {
		return []string{root}, nil
	})

	path, target, err := service.LocalStream(ctx, "local-wrapped.strm")
	if err != nil || path != "" || target != "https://cdn.example/video.mp4" {
		t.Fatalf("strm = path %q target %q, error %v", path, target, err)
	}
	path, target, err = service.LocalStream(ctx, "local-upper.STRM")
	if err != nil || path != "" || target != "https://cdn.example/upper.mp4" {
		t.Fatalf("uppercase strm = path %q target %q, error %v", path, target, err)
	}
	path, target, err = service.LocalStream(ctx, "local-video.mp4")
	if err != nil || target != "" || !strings.HasSuffix(path, "video.mp4") {
		t.Fatalf("file = path %q target %q, error %v", path, target, err)
	}
	for _, fileID := range []string{"local-invalid.strm", "local-blank.strm"} {
		if _, _, err := service.LocalStream(ctx, fileID); !domain.IsKind(err, domain.KindInvalid) {
			t.Fatalf("%s error = %v, want invalid", fileID, err)
		}
	}
}

func TestStartMovieResolvesLocalSTRMOnce(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	root := t.TempDir()
	const name = "ABP-003.STRM"
	body := []byte("\nhttps://cdn.example/video.m3u8?quality=high\n")
	if err := os.WriteFile(filepath.Join(root, name), body, 0o600); err != nil {
		t.Fatal(err)
	}
	film := store.Client.Movie.Create().SetCode("ABP-003").SaveX(ctx)
	store.Client.File.Create().SetFileID("local-strm").SetName(name).SetSize(int64(len(body))).
		SetAccountID(domain.LocalAccountID).SetRootID(root).SetPath(name).SetMovieID(film.ID).ExecX(ctx)
	lookups := 0
	service := New(store.Client, nil, time.Minute, func(context.Context) ([]string, error) {
		lookups++
		return []string{root}, nil
	})
	result, err := service.StartMovie(ctx, film.ID, "")
	if err != nil || lookups != 1 || len(result.Sources) != 1 || result.Sources[0].Type != "application/x-mpegurl" {
		t.Fatalf("local STRM: lookups=%d sources=%v err=%v", lookups, result.Sources, err)
	}
}

func TestStartMovieFallsBackToNextLocalFile(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "present.mp4"), []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	film := store.Client.Movie.Create().SetCode("ABP-003").SaveX(ctx)
	store.Client.File.Create().SetFileID("local-missing").SetName("ABP-003.mp4").SetSize(100).
		SetAccountID(domain.LocalAccountID).SetRootID(domain.LocalAccountID).
		SetPath("missing.mp4").SetMovieID(film.ID).ExecX(ctx)
	store.Client.File.Create().SetFileID("local-present").SetName("ABP-003.mp4").SetSize(11).
		SetAccountID(domain.LocalAccountID).SetRootID(domain.LocalAccountID).
		SetPath("present.mp4").SetMovieID(film.ID).ExecX(ctx)

	service := New(store.Client, nil, time.Minute, func(context.Context) ([]string, error) {
		return []string{root}, nil
	})

	pb, err := service.StartMovie(ctx, film.ID, "")
	if err != nil {
		t.Fatalf("start playback with missing largest file: %v", err)
	}
	if pb.FileID != "local-present" {
		t.Fatalf("played file = %q, want local-present", pb.FileID)
	}

	pf, err := service.PrimaryFile(ctx, film.ID)
	if err != nil || pf.FileID != "local-present" {
		t.Fatalf("primary file = %+v, %v", pf, err)
	}
}

func TestStartMoviePlaysLocalFile(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	root := t.TempDir()
	rel := filepath.Join("sub", "ABP-001.mp4")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, rel), []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	film := store.Client.Movie.Create().SetCode("ABP-001").SaveX(ctx)
	store.Client.File.Create().SetFileID("local-abc").SetName("ABP-001.mp4").SetSize(11).
		SetAccountID(domain.LocalAccountID).SetRootID(domain.LocalAccountID).SetPath(rel).SetMovieID(film.ID).ExecX(ctx)

	service := New(store.Client, nil, time.Minute, func(context.Context) ([]string, error) {
		return []string{root}, nil
	})

	pb, err := service.StartMovie(ctx, film.ID, "")
	if err != nil {
		t.Fatalf("start local playback: %v", err)
	}
	if pb.FileID != "local-abc" || len(pb.Sources) != 1 ||
		pb.Sources[0].Src != "/api/play-local/local-abc" || pb.Sources[0].Type != "video/mp4" ||
		pb.Source.AccountID != domain.LocalAccountID {
		t.Fatalf("unexpected local playback: %+v", pb)
	}

	abs, err := service.LocateLocalFile(ctx, "local-abc")
	if err != nil || abs != canonicalPath(filepath.Join(root, rel)) {
		t.Fatalf("locate local file = %q, %v", abs, err)
	}

	// MPV selection reports the local file so the link uses /api/play-local.
	pf, err := service.PrimaryFile(ctx, film.ID)
	if err != nil || pf.FileID != "local-abc" || !pf.Local || pf.Name != "ABP-001.mp4" {
		t.Fatalf("primary file = %+v, %v", pf, err)
	}

	// A record whose relative path escapes the configured root must be refused.
	store.Client.File.Create().SetFileID("local-out").SetName("escape.mp4").SetSize(1).
		SetAccountID(domain.LocalAccountID).SetRootID(domain.LocalAccountID).
		SetPath(filepath.Join("..", "escape.mp4")).SetMovieID(film.ID).ExecX(ctx)
	if _, err := service.LocateLocalFile(ctx, "local-out"); err == nil {
		t.Fatal("expected path traversal to be refused")
	}
}
