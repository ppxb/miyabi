package monitor

import (
	"testing"

	"github.com/ppxb/miyabi/internal/ent/setting"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

func TestMigrateWorkKeysFoldsCrossSourceRows(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	first := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("act-a").
		SetStatus(subscription.StatusActive).SaveX(ctx)
	second := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("act-b").
		SetStatus(subscription.StatusActive).SaveX(ctx)
	// Two source ids for one work; both are JavDB-style ids so the deleted row
	// is keyed by an id that is not the work key itself.
	f.client.Subscription.Create().SetKind(subscription.KindMovie).SetTargetID("javdb-a").
		SetCode("ABC-001").SetOriginID(first.ID).SaveX(ctx)
	f.client.Subscription.Create().SetKind(subscription.KindMovie).SetTargetID("javdb-b").
		SetCode("abc-001").SetOriginID(second.ID).SaveX(ctx)
	f.client.ActorWork.Create().SetActorSubscriptionID(first.ID).SetMovieTargetID("ABC-001").ExecX(ctx)
	f.client.ActorWork.Create().SetActorSubscriptionID(second.ID).SetMovieTargetID("javdb-b").ExecX(ctx)
	f.client.ActorWork.Create().SetActorSubscriptionID(second.ID).SetMovieTargetID("ABC-001").ExecX(ctx)

	if err := f.service.MigrateWorkKeys(ctx); err != nil {
		t.Fatal(err)
	}

	movies, err := f.client.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie)).All(ctx)
	if err != nil || len(movies) != 1 {
		t.Fatalf("movie rows after migration = %d, %v; want one", len(movies), err)
	}
	movie := movies[0]
	if movie.TargetID != "javdb-a" || movie.WorkKey == nil || *movie.WorkKey != "ABC-001" {
		t.Fatalf("kept row = target %q work key %v, want the first row folded onto ABC-001",
			movie.TargetID, movie.WorkKey)
	}
	rows, err := f.client.ActorWork.Query().All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("catalogue rows after migration = %d, %v; want two", len(rows), err)
	}
	for _, row := range rows {
		// "javdb-b" only existed on the deleted row, so this also proves the
		// mapping covers rows that were folded away.
		if row.MovieTargetID != "ABC-001" {
			t.Fatalf("catalogue row key = %q, want ABC-001", row.MovieTargetID)
		}
	}
	if count, err := f.client.Setting.Query().
		Where(setting.Key(workKeyMigrationSetting)).Count(ctx); err != nil || count != 1 {
		t.Fatalf("migration marker rows = %d, %v; want one", count, err)
	}

	// Rerunning without the marker must be a no-op on migrated data.
	f.client.Setting.Delete().Where(setting.Key(workKeyMigrationSetting)).ExecX(ctx)
	if err := f.service.MigrateWorkKeys(ctx); err != nil {
		t.Fatal(err)
	}
	if movies, err := f.client.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie)).All(ctx); err != nil || len(movies) != 1 {
		t.Fatalf("second migration changed movies: %d %v", len(movies), err)
	}
	if rows, err := f.client.ActorWork.Query().All(ctx); err != nil || len(rows) != 2 {
		t.Fatalf("second migration changed catalogue rows: %d %v", len(rows), err)
	}
}
