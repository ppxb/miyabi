package drive

import (
	"testing"

	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/file"
	"github.com/ppxb/miyabi/internal/ent/movie"
)

// Disconnecting an account must remove its indexed files and the movies that
// only had files from that account, while leaving other accounts untouched.
func TestDisconnectAccountRemovesLibraryData(t *testing.T) {
	d, _ := mountedTestDrive(t)
	ctx := t.Context()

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
	if !d.database.Actor.Query().Where(actor.IDEQ(actorRecord.ID)).ExistX(ctx) {
		t.Fatal("actor row was removed")
	}
	if d.database.Actor.Query().Where(actor.IDEQ(actorRecord.ID), actor.HasMoviesWith(movie.IDEQ(owned.ID))).ExistX(ctx) {
		t.Fatal("owned movie actor link survived disconnect")
	}
}
