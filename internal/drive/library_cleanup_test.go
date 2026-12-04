package drive

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
	"github.com/ppxb/miyabi/internal/export"
)

// Disconnecting an account must remove its indexed files and the movies that
// only had files from that account, while leaving other accounts untouched.
func TestDisconnectAccountRemovesLibraryData(t *testing.T) {
	d, _ := mountedTestDrive(t)
	ctx := t.Context()
	exportDir := t.TempDir()
	d.SetExportDir(func() string { return exportDir })

	actorRecord := d.database.Actor.Create().
		SetProvider("fanza").SetSourceID("actor-1").SetName("Actor").SaveX(ctx)
	owned := d.database.Movie.Create().
		SetCode("OWN-001").AddActors(actorRecord).SaveX(ctx)
	other := d.database.Movie.Create().SetCode("OTHER-001").SaveX(ctx)
	d.database.File.Create().
		SetFileID("owned-file").SetName("owned.mp4").SetSize(1).
		SetAccountID(testSource.AccountID).SetRootID(testSource.Directory.ID).
		SetMovieID(owned.ID).SaveX(ctx)
	d.database.File.Create().
		SetFileID("other-file").SetName("other.mp4").SetSize(1).
		SetAccountID("other-account").SetRootID("20").
		SetMovieID(other.ID).SaveX(ctx)
	ownedDir := export.EmbyMovieDir(exportDir, owned.Code)
	if err := os.MkdirAll(ownedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedDir, owned.Code+".nfo"), []byte("<movie><miyabi_zone>censored</miyabi_zone></movie>"), 0o644); err != nil {
		t.Fatal(err)
	}
	otherDir := export.EmbyMovieDir(exportDir, other.Code)
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "notes.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := d.DisconnectAccount(ctx, testSource.AccountID); err != nil {
		t.Fatal(err)
	}
	if d.database.Movie.Query().Where(movie.IDEQ(owned.ID)).ExistX(ctx) {
		t.Fatal("owned movie survived disconnect")
	}
	if !d.database.Movie.Query().Where(movie.IDEQ(other.ID)).ExistX(ctx) {
		t.Fatal("movie from another account was removed")
	}
	if d.database.File.Query().Where(file.FileIDEQ("owned-file")).ExistX(ctx) {
		t.Fatal("owned file survived disconnect")
	}
	if !d.database.File.Query().Where(file.FileIDEQ("other-file")).ExistX(ctx) {
		t.Fatal("file from another account was removed")
	}
	if _, err := os.Stat(ownedDir); !os.IsNotExist(err) {
		t.Fatal("owned movie export was not removed")
	}
	if body, err := os.ReadFile(filepath.Join(otherDir, "notes.txt")); err != nil || string(body) != "keep" {
		t.Fatalf("unrelated export changed: %q %v", body, err)
	}
	if !d.database.Actor.Query().Where(actor.IDEQ(actorRecord.ID)).ExistX(ctx) {
		t.Fatal("actor row was removed")
	}
	if d.database.Actor.Query().Where(actor.IDEQ(actorRecord.ID), actor.HasMoviesWith(movie.IDEQ(owned.ID))).ExistX(ctx) {
		t.Fatal("owned movie actor link survived disconnect")
	}
}
