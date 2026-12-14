package monitor

import (
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/setting"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

func TestMigrateWorkKeysPrefersFanzaAndPreservesOwners(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	if err := database.SaveSetting(ctx, f.client, "subscription.work_key_migrated", true); err != nil {
		t.Fatal(err)
	}
	first := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("act-a").SaveX(ctx)
	second := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("act-b").SaveX(ctx)
	f.client.Subscription.Create().SetTargetID("xYz89").SetCode("ABP-123").SetWorkKey("ABP-123").SetOriginID(first.ID).
		SetTitle("JavDB").SetCover("cover").SetReleaseDate("2026-01-01").ExecX(ctx)
	f.client.Subscription.Create().SetTargetID("118abp00123").SetCode("abp-123").SetOriginID(second.ID).SetTitle("FANZA").ExecX(ctx)
	f.client.Subscription.Create().SetTargetID("ABC-001").SetCode("ABC-001").SetOriginID(first.ID).ExecX(ctx)
	f.client.Subscription.Create().SetTargetID("jav-abc").SetCode("ABC-001").SetOriginID(second.ID).ExecX(ctx)
	if err := f.service.MigrateWorkKeys(ctx); err != nil {
		t.Fatal(err)
	}
	for key, target := range map[string]string{"ABP-123": "118abp00123", "ABC-001": "ABC-001"} {
		row := f.client.Subscription.Query().Where(subscription.WorkKeyEQ(key)).OnlyX(ctx)
		if row.Source != "fanza" || row.TargetID != target {
			t.Fatalf("%s migrated to %s/%s", key, row.Source, row.TargetID)
		}
		if key == "ABP-123" && (row.Title != "FANZA" || row.Cover != "cover" || row.ReleaseDate != "2026-01-01") {
			t.Fatal("migration lost known metadata")
		}
	}
	if err := f.service.Remove(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if count := f.client.Subscription.Query().Where(subscription.OriginIDEQ(first.ID)).CountX(ctx); count != 2 {
		t.Fatalf("first actor kept %d works, want 2", count)
	}
}

func TestMigrateOldCursorSurvivesFanzaPromotion(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	owner := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("owner").SaveX(ctx)
	cursor := ActorCursor{Initialized: true, SeenMovieIDs: []string{"xYz89"}}
	other := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("other").SetCursor(cursor.encode()).SaveX(ctx)
	work := f.client.Subscription.Create().SetTargetID("xYz89").SetCode("ABP-123").SetOriginID(owner.ID).SaveX(ctx)
	if err := f.service.MigrateWorkKeys(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.addMovie(ctx, domain.MovieSummary{ID: "118abp00123", Code: "ABP-123"}, AddMovieOptions{Source: "fanza"}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Remove(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	row := f.client.Subscription.GetX(ctx, work.ID)
	if row.TargetID != "118abp00123" || row.OriginID == nil || *row.OriginID != other.ID {
		t.Fatal("shared work did not survive target change and unfollow")
	}
}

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
