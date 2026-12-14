package monitor

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

func TestPromoteSeenFanzaBatchesAndDoesNotRewritePrefixedIDs(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	var movies []domain.Movie
	for index := 1; index <= actorFeedPageSize; index++ {
		code := fmt.Sprintf("ABP-%03d", index)
		cid := fmt.Sprintf("118abp%05d", index)
		movies = append(movies, domain.Movie{ID: cid, Code: code})
		if index == actorFeedPageSize {
			continue
		}
		if index == 1 {
			f.client.Subscription.Create().SetTargetID("xYz89").SetSource("javdb").SetCode(code).SetWorkKey(code).ExecX(ctx)
			continue
		}
		f.client.Subscription.Create().SetTargetID(cid).SetSource("fanza").SetCode(code).SetWorkKey(code).ExecX(ctx)
	}
	queries, writes := 0, 0
	f.client.Subscription.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, query ent.Query) (ent.Value, error) {
			queries++
			return next.Query(ctx, query)
		})
	}))
	f.client.Subscription.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			writes++
			return next.Mutate(ctx, mutation)
		})
	})
	for run := range 2 {
		queries, writes = 0, 0
		if err := f.service.promoteSeenFanza(ctx, mergeActorWorks(movies, nil), nil); err != nil {
			t.Fatal(err)
		}
		if queries != 1 || writes != 1-run {
			t.Fatalf("run %d: queries=%d writes=%d", run, queries, writes)
		}
	}
	row := f.client.Subscription.Query().Where(subscription.WorkKeyEQ("ABP-001")).OnlyX(ctx)
	if row.Source != "fanza" || row.TargetID != "118abp00001" {
		t.Fatalf("promoted to %s/%s", row.Source, row.TargetID)
	}
}

func TestRemoveTransfersSharedWorksByCursorWithoutCatalogue(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	owner := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("owner").SaveX(ctx)
	cursor := ActorCursor{Initialized: true, SeenMovieIDs: []string{"ABP-123", "old-id"}}
	other := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("other").SetCursor(cursor.encode()).SaveX(ctx)
	for key, target := range map[string]string{"ABP-123": "xYz89", "ABC-001": "old-id", "ABC-002": "private-id"} {
		f.client.Subscription.Create().SetTargetID(target).SetWorkKey(key).SetOriginID(owner.ID).ExecX(ctx)
	}
	if err := f.service.Remove(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	rows := f.client.Subscription.Query().Where(subscription.KindEQ(subscription.KindMovie)).AllX(ctx)
	if len(rows) != 2 {
		t.Fatalf("kept %d works, want 2", len(rows))
	}
	for _, row := range rows {
		if row.OriginID == nil || *row.OriginID != other.ID || row.TargetID == "private-id" {
			t.Fatalf("incorrect transfer for %s", row.TargetID)
		}
	}
}

func TestCheckSkipsJavDBWhenAccountLoggedOut(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = []domain.Movie{
		{ID: "A-1", Code: "A-1", Title: "FANZA", ReleaseDate: "2099-01-01"},
	}
	f.discover.actorMovies["javdb-act"] = []domain.Movie{
		{ID: "J-1", Code: "J-1", Title: "JavDB", ReleaseDate: "2099-01-01"},
	}
	f.resolver.available = false

	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 || feed[0].TargetID != "A-1" {
		t.Fatalf("logged-out check must use FANZA only: %#v %v", feed, err)
	}
	if f.discover.actorPage != 0 {
		t.Fatalf("JavDB was fetched %d times while logged out", f.discover.actorPage)
	}
}

func TestCheckMergesSourcesAndPrefersFANZA(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = []domain.Movie{
		{ID: "ABC-001", Code: "ABC-001", Title: "FANZA title", Cover: "fanza-cover", ReleaseDate: "2099-01-01"},
	}
	f.discover.actorMovies["javdb-act"] = []domain.Movie{
		{ID: "jav-abc", Code: "abc-001", Title: "JavDB title", Cover: "javdb-cover", ReleaseDate: "2099-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-abc"}}},
		{ID: "jav-only", Code: "JONLY-1", Title: "JavDB only", Cover: "javdb-only", ReleaseDate: "2099-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-only"}}},
	}

	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 2 {
		t.Fatalf("merged feed = %#v, %v; want FANZA and one JavDB-only work", feed, err)
	}
	items := make(map[string]Item, len(feed))
	for _, item := range feed {
		items[item.TargetID] = item
	}
	fanza, ok := items["ABC-001"]
	if !ok || fanza.Title != "FANZA title" || fanza.Cover != "fanza-cover" {
		t.Fatalf("the shared work must keep FANZA data: %#v", items)
	}
	if _, ok := items["jav-only"]; !ok {
		t.Fatalf("JavDB-only work missing: %#v", items)
	}
}

func TestCheckPromotesSeenJavDBWorkToFANZA(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"}, JavdbID: "javdb-act"}
	f.discover.actorMovies["javdb-act"] = []domain.Movie{
		{ID: "jav-abc", Code: "ABC-001", Title: "JavDB title", Cover: "javdb-cover", ReleaseDate: "2099-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-abc"}}},
	}
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, actor.ID, 1, 10)
	if err != nil || len(feed) != 1 || feed[0].TargetID != "jav-abc" || feed[0].Title != "JavDB title" {
		t.Fatalf("first check = %#v, %v; want the JavDB row", feed, err)
	}

	// FANZA starts listing the same work after the cursor already saw it under
	// the JavDB catalogue. The existing row must take FANZA's fields.
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = []domain.Movie{
		{ID: "ABC-001", Code: "ABC-001", Title: "FANZA title", Cover: "fanza-cover", ReleaseDate: "2099-01-01"},
	}
	f.forceDue(t, actor.ID)
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.client.Subscription.GetX(ctx, actor.ID)
	if record.FanzaID != "fanza-act" {
		t.Fatalf("FANZA source not added: %+v", record)
	}
	feed, err = f.service.ActorFeed(ctx, actor.ID, 1, 10)
	if err != nil || len(feed) != 1 {
		t.Fatalf("feed = %#v, %v", feed, err)
	}
	if feed[0].TargetID != "ABC-001" || feed[0].Title != "FANZA title" || feed[0].Cover != "fanza-cover" {
		t.Fatalf("seen work did not take FANZA data: %#v", feed[0])
	}
}

func TestFANZAResolutionResetsLegacyJavDBBackfill(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"}, JavdbID: "javdb-act"}
	f.discover.actorMovies["javdb-act"] = backfillMovies("JAVDB", 1)
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	// Simulate a row written by the old single-source worker: its JavDB-only
	// backfill is marked done in the FANZA progress fields.
	if err := f.client.Subscription.UpdateOneID(actor.ID).SetBackfillDone(true).SetBackfillPage(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = backfillMovies("FANZA", 1)
	f.forceDue(t, actor.ID)
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.actorSubscription(t)
	if record.FanzaID != "fanza-act" || record.BackfillDone || record.BackfillPage != 0 {
		t.Fatalf("legacy JavDB backfill was not reset: fanza=%q done=%v page=%d",
			record.FanzaID, record.BackfillDone, record.BackfillPage)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 || feed[0].TargetID != "FANZA-000" {
		t.Fatalf("FANZA backfill after resolution = %#v, %v", feed, err)
	}
}

func TestCheckSucceedsWhenJavDBFails(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = []domain.Movie{
		{ID: "A-1", Code: "A-1", Title: "FANZA", ReleaseDate: "2099-01-01"},
	}
	f.discover.browseErr = errors.New("JavDB down")

	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatalf("one successful source must make the check succeed: %v", err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 || feed[0].TargetID != "A-1" {
		t.Fatalf("feed = %#v, %v", feed, err)
	}
}

func TestCheckSucceedsWhenFANZAFails(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.worksErr = errors.New("FANZA down")
	f.discover.actorMovies["javdb-act"] = []domain.Movie{
		{ID: "jav-only", Code: "JONLY-1", Title: "JavDB", ReleaseDate: "2099-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-only"}}},
	}

	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatalf("one successful source must make the check succeed: %v", err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 || feed[0].TargetID != "jav-only" {
		t.Fatalf("feed = %#v, %v", feed, err)
	}
}

func TestCheckDefersWhenBothSourcesFail(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.worksErr = errors.New("FANZA down")
	f.discover.browseErr = errors.New("JavDB down")

	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err == nil {
		t.Fatal("both sources failing must defer the check")
	}
	record := f.client.Subscription.GetX(ctx, actor.ID)
	if record.Checks != 0 || record.NextCheckAt == nil {
		t.Fatalf("a deferred check must stay due soon: checks=%d next=%v", record.Checks, record.NextCheckAt)
	}
}

func TestCheckResolvesJavdbIDOnce(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Example Actor", Names: []string{"Example Actor"}}
	f.resolver.ids[compactActorName("Example Actor")] = "jav-resolved"
	f.discover.actorMovies["jav-resolved"] = []domain.Movie{
		{ID: "jav-only", Code: "JONLY-1", Title: "JavDB", ReleaseDate: "2099-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-only"}}},
	}

	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.client.Subscription.GetX(ctx, actor.ID)
	if record.JavdbID != "jav-resolved" || !record.JavdbResolved {
		t.Fatalf("resolved source = %q resolved=%v", record.JavdbID, record.JavdbResolved)
	}
	if calls := f.resolver.callCount(); calls != 1 {
		t.Fatalf("JavDB lookup ran %d times, want once", calls)
	}
	if feed, err := f.service.ActorFeed(ctx, 0, 1, 10); err != nil || len(feed) != 1 || feed[0].TargetID != "jav-only" {
		t.Fatalf("feed = %#v, %v", feed, err)
	}

	f.forceDue(t, actor.ID)
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if calls := f.resolver.callCount(); calls != 1 {
		t.Fatalf("a later check repeated the JavDB lookup: %d", calls)
	}
}

func TestBackfillImportsJavDBAfterFANZA(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = backfillMovies("FANZA", 45)
	f.discover.paginate = true
	f.discover.actorMovies["javdb-act"] = []domain.Movie{
		{ID: "jav-only-1", Code: "JONLY-1", Title: "JavDB 1", ReleaseDate: "2020-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-only-1"}}},
		{ID: "jav-only-2", Code: "JONLY-2", Title: "JavDB 2", ReleaseDate: "2020-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-only-2"}}},
	}
	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.service.Backfill(ctx); err != nil {
			t.Fatal(err)
		}
	}
	record := f.actorSubscription(t)
	if !record.BackfillDone || record.JavdbBackfillDone {
		t.Fatalf("FANZA backfill state = done %v, JavDB done %v", record.BackfillDone, record.JavdbBackfillDone)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	record = f.actorSubscription(t)
	if !record.JavdbBackfillDone || record.JavdbBackfillPage != 1 {
		t.Fatalf("JavDB backfill state = page %d done %v", record.JavdbBackfillPage, record.JavdbBackfillDone)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 100)
	if err != nil || len(feed) != 47 {
		t.Fatalf("backfilled feed = %d, %v; want 45 FANZA + 2 JavDB", len(feed), err)
	}
}

func TestBackfillSkipsJavDBWhenLoggedOut(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = backfillMovies("FANZA", 1)
	f.discover.actorMovies["javdb-act"] = []domain.Movie{
		{ID: "jav-only", Code: "JONLY-1", Title: "JavDB", ReleaseDate: "2020-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-only"}}},
	}
	f.resolver.available = false
	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.service.Backfill(ctx); err != nil {
			t.Fatal(err)
		}
	}
	record := f.actorSubscription(t)
	if !record.BackfillDone || record.JavdbBackfillPage != 0 || record.JavdbBackfillDone {
		t.Fatalf("logged-out backfill = page %d done %v/%v", record.JavdbBackfillPage, record.BackfillDone, record.JavdbBackfillDone)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 || feed[0].TargetID != "FANZA-000" {
		t.Fatalf("feed = %#v, %v", feed, err)
	}
	if count, err := f.client.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie), subscription.TargetIDEQ("jav-only")).Count(ctx); err != nil || count != 0 {
		t.Fatalf("JavDB backfill ran while logged out: count=%d err=%v", count, err)
	}
}

func TestCheckRetriesJavdbLookupAfterNoMatch(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Example", Names: []string{"Example"}, FanzaID: "fanza-act"}
	f.fanza.works["fanza-act"] = []domain.Movie{
		{ID: "A-1", Code: "A-1", Title: "FANZA", ReleaseDate: "2099-01-01"},
	}
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.client.Subscription.GetX(ctx, actor.ID)
	if record.JavdbID != "" || record.JavdbResolved {
		t.Fatalf("a missed lookup must not be cached: id=%q resolved=%v", record.JavdbID, record.JavdbResolved)
	}
	if calls := f.resolver.callCount(); calls != 1 {
		t.Fatalf("first lookup calls = %d, want 1", calls)
	}

	f.resolver.ids[compactActorName("Example")] = "jav-resolved"
	f.discover.actorMovies["jav-resolved"] = []domain.Movie{
		{ID: "jav-only", Code: "JONLY-1", Title: "JavDB", ReleaseDate: "2099-01-01",
			Sources: []domain.SourceID{{Provider: "javdb", ID: "jav-only"}}},
	}
	f.forceDue(t, actor.ID)
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	record = f.client.Subscription.GetX(ctx, actor.ID)
	if record.JavdbID != "jav-resolved" || !record.JavdbResolved {
		t.Fatalf("a later lookup was not retried: id=%q resolved=%v", record.JavdbID, record.JavdbResolved)
	}
	if calls := f.resolver.callCount(); calls != 2 {
		t.Fatalf("retry lookup calls = %d, want 2", calls)
	}
}

func TestFANZAResolutionResetsInProgressJavDBBackfill(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"}, JavdbID: "javdb-act"}
	f.discover.actorMovies["javdb-act"] = backfillMovies("JAVDB", 1)
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	// Simulate an old single-source worker that was partway through the JavDB
	// backfill when the library actor gained a FANZA id.
	if err := f.client.Subscription.UpdateOneID(actor.ID).SetBackfillPage(3).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	f.identities["act"] = ActorIdentity{Key: "act", Name: "Act", Names: []string{"Act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = backfillMovies("FANZA", 1)
	f.forceDue(t, actor.ID)
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.actorSubscription(t)
	if record.FanzaID != "fanza-act" || record.BackfillDone || record.BackfillPage != 0 {
		t.Fatalf("in-progress JavDB backfill was not reset: fanza=%q done=%v page=%d",
			record.FanzaID, record.BackfillDone, record.BackfillPage)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 || feed[0].TargetID != "FANZA-000" {
		t.Fatalf("FANZA backfill after resolution = %#v, %v", feed, err)
	}
}

func TestFANZAOverlayKeepsExistingFieldsWhenFANZAIsEmpty(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	item, err := f.addMovie(ctx, "jav-abc", AddMovieOptions{Source: "javdb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.addMovie(ctx,
		domain.MovieSummary{ID: "MOCK-jav-abc", Code: "MOCK-jav-abc"},
		AddMovieOptions{Source: "fanza"}); err != nil {
		t.Fatal(err)
	}
	record := f.client.Subscription.GetX(ctx, item.ID)
	if record.Title != "Mock jav-abc" || record.Cover == "" || record.ReleaseDate != "2026-10-01" {
		t.Fatalf("empty FANZA fields overwrote the JavDB row: %+v", record)
	}
}
