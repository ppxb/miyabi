package monitor

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorwork"
	"github.com/ppxb/miyabi/internal/ent/subscription"
)

func backfillMovies(prefix string, count int) []domain.Movie {
	movies := make([]domain.Movie, count)
	for i := range count {
		code := fmt.Sprintf("%s-%03d", prefix, i)
		movies[i] = domain.Movie{ID: code, Code: code, Title: code, ReleaseDate: "2020-01-01"}
	}
	return movies
}

func (f fixture) actorSubscription(t *testing.T) *ent.Subscription {
	t.Helper()
	record, err := f.client.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestBackfillImportsActorCatalogueInPages(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "act", Names: []string{"act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = backfillMovies("BACK", 45)
	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	// The first check fixes the source and takes the baseline; the old works
	// must not be tracked by it.
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if feed, err := f.service.ActorFeed(ctx, 0, 1, 100); err != nil || len(feed) != 0 {
		t.Fatalf("the first check must not import the back catalogue: %d %v", len(feed), err)
	}

	for range 2 {
		if err := f.service.Backfill(ctx); err != nil {
			t.Fatal(err)
		}
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 100)
	if err != nil || len(feed) != 45 {
		t.Fatalf("backfill feed = %d, %v; want the whole catalogue", len(feed), err)
	}
	record := f.actorSubscription(t)
	if record.BackfillPage != 2 || !record.BackfillDone {
		t.Fatalf("backfill progress = page %d done %v, want page 2 done", record.BackfillPage, record.BackfillDone)
	}
	// A finished subscription is no longer selected.
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestBackfillPageRollsBackAndRetriesWithoutDuplicates(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	actor := f.client.Subscription.Create().SetKind(subscription.KindActor).SetStatus(subscription.StatusActive).
		SetTargetID("actor").SetFanzaID("source").SaveX(ctx)
	movies := backfillMovies("PAGE", actorFeedPageSize)
	movies = append(movies, movies[0], domain.Movie{ID: movies[1].ID, Code: "OTHER-123"})
	movies = append([]domain.Movie{{ID: movies[0].ID}}, movies...)
	failure := errors.New("fixture page failure")
	fail := true
	failMovieSpawn(f.client, movies[10].ID, &fail, failure)
	if err := f.service.recordBackfillPage(ctx, actor, movies, "fanza", false); !errors.Is(err, failure) {
		t.Fatalf("page failure = %v", err)
	}
	if record := f.actorSubscription(t); record.BackfillPage != 0 || record.BackfillRetryAt == nil ||
		f.client.Subscription.Query().CountX(ctx) != 1 || f.client.ActorWork.Query().CountX(ctx) != 0 {
		t.Fatal("failed page left partial data, moved the cursor or missed the cooldown")
	}
	fail = false
	if err := f.service.recordBackfillPage(ctx, actor, movies, "fanza", false); err != nil {
		t.Fatal(err)
	}
	if record := f.actorSubscription(t); record.BackfillPage != 1 || record.BackfillRetryAt != nil ||
		f.client.Subscription.Query().CountX(ctx) != actorFeedPageSize+1 || f.client.ActorWork.Query().CountX(ctx) != actorFeedPageSize {
		t.Fatal("page retry did not import each work exactly once")
	}
	if !f.client.Subscription.Query().Where(subscription.WorkKeyEQ("PAGE-000")).ExistX(ctx) {
		t.Fatal("duplicate source ID lost its catalogue code")
	}
}

func TestRemoveTransfersWorksAcrossBatches(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	first := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("first").SaveX(ctx)
	second := f.client.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("second").SaveX(ctx)
	const shared = 2*subscriptionBatchSize + 1
	for _, movie := range backfillMovies("MANY", shared+1) {
		f.client.Subscription.Create().SetTargetID(movie.ID).SetWorkKey(movie.Code).SetOriginID(first.ID).ExecX(ctx)
		if movie.ID != "MANY-000" {
			f.client.ActorWork.Create().SetActorSubscriptionID(second.ID).SetMovieTargetID(movie.Code).ExecX(ctx)
		}
	}
	if err := f.service.Remove(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if count := f.client.Subscription.Query().Where(subscription.OriginIDEQ(second.ID)).CountX(ctx); count != shared {
		t.Fatalf("transferred %d works, want %d", count, shared)
	}
	if f.client.Subscription.Query().CountX(ctx) != shared+1 {
		t.Fatal("unshared work survived removal")
	}
}

func TestBackfillWaitsForFirstCheck(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["act"] = ActorIdentity{Key: "act", Name: "act", Names: []string{"act"},
		FanzaID: "fanza-act", JavdbID: "javdb-act"}
	f.fanza.works["fanza-act"] = backfillMovies("BACK", 3)
	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if feed, err := f.service.ActorFeed(ctx, 0, 1, 10); err != nil || len(feed) != 0 {
		t.Fatalf("backfill must wait for the first check: %d %v", len(feed), err)
	}
	if record := f.actorSubscription(t); record.BackfillPage != 0 || record.BackfillDone {
		t.Fatalf("progress moved before the first check: page %d done %v", record.BackfillPage, record.BackfillDone)
	}
}

func TestBackfillAdvancesJavdbPages(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.paginate = true
	f.discover.actorMovies["act"] = backfillMovies("BACK", 45)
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
	if f.discover.lastPage != 2 {
		t.Fatalf("backfill browsed page %d, want page 2", f.discover.lastPage)
	}
	if feed, err := f.service.ActorFeed(ctx, 0, 1, 100); err != nil || len(feed) != 45 {
		t.Fatalf("backfill feed = %d, %v; want the whole catalogue", len(feed), err)
	}
}

func TestBackfillRotatesBetweenActors(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.actorMovies["act-a"] = backfillMovies("A", 2)
	f.discover.actorMovies["act-b"] = backfillMovies("B", 2)
	for _, key := range []string{"act-a", "act-b"} {
		if _, err := f.service.AddActor(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	done := func() int {
		records, err := f.client.Subscription.Query().
			Where(subscription.KindEQ(subscription.KindActor), subscription.JavdbBackfillDoneEQ(true)).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(records)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if got := done(); got != 1 {
		t.Fatalf("one page finished %d actors, want exactly one", got)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if got := done(); got != 2 {
		t.Fatalf("two pages finished %d actors, want both", got)
	}
}

func TestRemoveTransfersWorkListedInAnotherCatalogue(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	shared := domain.Movie{ID: "shared", Code: "SHARED-001", ReleaseDate: "2020-01-01"}
	f.discover.actorMovies["act-a"] = []domain.Movie{
		{ID: "a-only", Code: "A-ONLY", ReleaseDate: "2020-01-01"}, shared,
	}
	f.discover.actorMovies["act-b"] = []domain.Movie{
		{ID: "b-only", Code: "B-ONLY", ReleaseDate: "2020-01-01"}, shared,
	}
	first, err := f.service.AddActor(ctx, "act-a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.service.AddActor(ctx, "act-b")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	// The shared work fell out of the bounded cursor seen list, as old
	// backfilled works do; only the catalogue index still knows about it.
	if err := f.client.Subscription.UpdateOneID(second.ID).
		SetCursor(`{"initialized":true,"seen_movie_ids":["b-only"]}`).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.service.Backfill(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count, err := f.client.ActorWork.Query().
		Where(actorwork.ActorSubscriptionID(second.ID), actorwork.MovieTargetID("SHARED-001")).
		Count(ctx); err != nil || count != 1 {
		t.Fatalf("shared work missing from the second catalogue index: count=%d err=%v", count, err)
	}

	if err := f.service.Remove(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 2 {
		t.Fatalf("feed after unfollow = %d, %v; want the shared and the other actor's work", len(feed), err)
	}
	var transferred *Item
	for index := range feed {
		switch feed[index].TargetID {
		case "a-only":
			t.Fatal("a work no other actor lists must be deleted")
		case "shared":
			transferred = &feed[index]
		}
	}
	if transferred == nil || transferred.OriginID == nil || *transferred.OriginID != second.ID {
		t.Fatalf("shared work must move to the other actor: %#v", transferred)
	}
	if count, err := f.client.ActorWork.Query().
		Where(actorwork.ActorSubscriptionID(first.ID)).Count(ctx); err != nil || count != 0 {
		t.Fatalf("unfollowed actor's catalogue rows = %d, %v; want 0", count, err)
	}
}

func TestRemoveIgnoresCatalogueRowsOfMissingActors(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.actorMovies["act"] = backfillMovies("W", 1)
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	// A stale row left by a deleted actor must not keep the work alive.
	if err := f.client.ActorWork.Create().
		SetActorSubscriptionID(9999).SetMovieTargetID("W-000").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Remove(ctx, actor.ID); err != nil {
		t.Fatal(err)
	}
	if feed, err := f.service.ActorFeed(ctx, 0, 1, 10); err != nil || len(feed) != 0 {
		t.Fatalf("a missing actor must not own the work: %d %v", len(feed), err)
	}
	if count, err := f.client.ActorWork.Query().
		Where(actorwork.ActorSubscriptionID(actor.ID)).Count(ctx); err != nil || count != 0 {
		t.Fatalf("removed actor's catalogue rows = %d, %v; want 0", count, err)
	}
}

func TestRemoveClearsCatalogueRowsWithoutWorks(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.client.ActorWork.Create().
		SetActorSubscriptionID(actor.ID).SetMovieTargetID("old").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Remove(ctx, actor.ID); err != nil {
		t.Fatal(err)
	}
	if count, err := f.client.ActorWork.Query().
		Where(actorwork.ActorSubscriptionID(actor.ID)).Count(ctx); err != nil || count != 0 {
		t.Fatalf("catalogue rows after removing an actor without works = %d, %v; want 0", count, err)
	}
}

func TestCrossSourceWorkSharesOneSubscription(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["fanza-actor"] = ActorIdentity{Key: "fanza-actor", Name: "FANZA Actor",
		Names: []string{"FANZA Actor"}, FanzaID: "fanza-1", JavdbID: "javdb-1"}
	f.fanza.works["fanza-1"] = []domain.Movie{
		{ID: "ABC-001", Code: "ABC-001", Title: "Shared", ReleaseDate: "2020-01-01"},
	}
	f.discover.actorMovies["javdb-actor"] = []domain.Movie{
		{ID: "javdb-abc", Code: "abc-001", Title: "Shared", ReleaseDate: "2020-01-01"},
	}

	followed, err := f.service.AddActor(ctx, "fanza-actor")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}

	other, err := f.service.AddActor(ctx, "javdb-actor")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}

	movies, err := f.client.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie)).All(ctx)
	if err != nil || len(movies) != 1 {
		t.Fatalf("cross-source subscriptions = %d, %v; want one row per work", len(movies), err)
	}
	if movie := movies[0]; movie.TargetID != "ABC-001" || movie.WorkKey == nil || *movie.WorkKey != "ABC-001" {
		t.Fatalf("kept row = target %q work key %v, want the FANZA row", movie.TargetID, movie.WorkKey)
	}

	if err := f.service.Remove(ctx, followed.ID); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 {
		t.Fatalf("shared work lost after unfollow: %d %v", len(feed), err)
	}
	if feed[0].OriginID == nil || *feed[0].OriginID != other.ID {
		t.Fatalf("shared work origin = %v, want the JavDB actor %d", feed[0].OriginID, other.ID)
	}
}

func TestCrossSourceWorkJavdbFirst(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.identities["fanza-actor"] = ActorIdentity{Key: "fanza-actor", Name: "FANZA Actor",
		Names: []string{"FANZA Actor"}, FanzaID: "fanza-1", JavdbID: "javdb-1"}
	f.fanza.works["fanza-1"] = []domain.Movie{
		{ID: "ABC-001", Code: "ABC-001", Title: "Shared", ReleaseDate: "2020-01-01"},
	}
	f.discover.actorMovies["javdb-actor"] = []domain.Movie{
		{ID: "javdb-abc", Code: "abc-001", Title: "Shared", ReleaseDate: "2020-01-01"},
	}

	other, err := f.service.AddActor(ctx, "javdb-actor")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}

	followed, err := f.service.AddActor(ctx, "fanza-actor")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}

	movies, err := f.client.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie)).All(ctx)
	if err != nil || len(movies) != 1 {
		t.Fatalf("cross-source subscriptions = %d, %v; want one row per work", len(movies), err)
	}
	if movie := movies[0]; movie.TargetID != "ABC-001" || movie.WorkKey == nil || *movie.WorkKey != "ABC-001" {
		t.Fatalf("kept row = target %q work key %v, want the FANZA row", movie.TargetID, movie.WorkKey)
	}

	if err := f.service.Remove(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 {
		t.Fatalf("shared work lost after unfollow: %d %v", len(feed), err)
	}
	if feed[0].OriginID == nil || *feed[0].OriginID != followed.ID {
		t.Fatalf("shared work origin = %v, want the FANZA actor %d", feed[0].OriginID, followed.ID)
	}
}

func TestBackfillReusesMovieRowWithoutWorkKey(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	// The row predates the work key and is still owned by the actor, so the
	// orphan cleanup keeps it.
	legacy, err := f.client.Subscription.Create().
		SetKind(subscription.KindMovie).SetTargetID("legacy-1").SetCode("").SetOriginID(actor.ID).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.discover.actorMovies["act"] = []domain.Movie{
		{ID: "legacy-1", Code: "LEGACY-001", Title: "Legacy", ReleaseDate: "2020-01-01"},
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	movies, err := f.client.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindMovie)).All(ctx)
	if err != nil || len(movies) != 1 || movies[0].ID != legacy.ID {
		t.Fatalf("a row without a work key must be reused: %d %v", len(movies), err)
	}
	if count, err := f.client.ActorWork.Query().
		Where(actorwork.ActorSubscriptionID(actor.ID), actorwork.MovieTargetID("LEGACY-001")).
		Count(ctx); err != nil || count != 1 {
		t.Fatalf("catalogue index for the reused work = %d, %v; want 1", count, err)
	}
}

func TestRemoveTransfersWorkWithoutCode(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	first, err := f.service.AddActor(ctx, "act-a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.service.AddActor(ctx, "act-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.Subscription.Create().
		SetKind(subscription.KindMovie).SetTargetID("legacy-1").SetCode("").SetOriginID(first.ID).
		Save(ctx); err != nil {
		t.Fatal(err)
	}
	// A row written before the work key existed is keyed by the source id.
	if err := f.client.ActorWork.Create().
		SetActorSubscriptionID(second.ID).SetMovieTargetID("legacy-1").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Remove(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 1 {
		t.Fatalf("a code-less work listed by another actor was lost: %d %v", len(feed), err)
	}
	if feed[0].OriginID == nil || *feed[0].OriginID != second.ID {
		t.Fatalf("code-less work origin = %v, want the other actor %d", feed[0].OriginID, second.ID)
	}
}

func TestBackfillFailureKeepsThePageQueued(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.actorMovies["act"] = backfillMovies("BACK", 3)
	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	f.discover.browseErr = errors.New("upstream down")
	if err := f.service.Backfill(ctx); err == nil {
		t.Fatal("a failed page must surface an error")
	}
	if record := f.actorSubscription(t); record.BackfillPage != 0 || record.BackfillDone {
		t.Fatalf("a failed page advanced progress: page %d done %v", record.BackfillPage, record.BackfillDone)
	}
}

func TestBackfillContinuesPastEmptyJavDBPage(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.paginate = true
	f.discover.emptyMorePage = 1
	f.discover.actorMovies["act"] = backfillMovies("BACK", 45)
	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.actorSubscription(t)
	if record.JavdbBackfillDone || record.JavdbBackfillPage != 1 {
		t.Fatalf("an empty page with more pages ended the walk: page=%d done=%v",
			record.JavdbBackfillPage, record.JavdbBackfillDone)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	record = f.actorSubscription(t)
	if !record.JavdbBackfillDone || record.JavdbBackfillPage != 2 {
		t.Fatalf("the next page did not finish the walk: page=%d done=%v",
			record.JavdbBackfillPage, record.JavdbBackfillDone)
	}
	if feed, err := f.service.ActorFeed(ctx, 0, 1, 100); err != nil || len(feed) != 5 {
		t.Fatalf("works imported after the empty page = %d, %v; want 5", len(feed), err)
	}
}

func TestBackfillStopsAtJavdbPageLimit(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.paginate = true
	f.discover.actorMovies["javdb-actor"] = backfillMovies("BACK", 5)
	f.discover.emptyMorePage = maxJavdbBackfillPages
	actor := f.client.Subscription.Create().SetKind(subscription.KindActor).SetStatus(subscription.StatusActive).
		SetTargetID("actor").SetJavdbID("javdb-actor").SetChecks(1).
		SetJavdbBackfillPage(maxJavdbBackfillPages - 1).SaveX(ctx)
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	record := f.client.Subscription.GetX(ctx, actor.ID)
	if record.JavdbBackfillDone || record.JavdbBackfillPage != maxJavdbBackfillPages || f.discover.actorPage != 1 {
		t.Fatalf("the last page must still be fetched: page=%d done=%v requests=%d", record.JavdbBackfillPage, record.JavdbBackfillDone, f.discover.actorPage)
	}
	if err := f.client.Subscription.UpdateOneID(actor.ID).SetBackfillRetryAt(time.Now().Add(-time.Minute)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	requests := f.discover.actorPage
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	record = f.client.Subscription.GetX(ctx, actor.ID)
	if !record.JavdbBackfillDone || record.JavdbBackfillPage != maxJavdbBackfillPages || f.discover.actorPage != requests || record.BackfillRetryAt != nil {
		t.Fatalf("page limit must finish without fetching or advancing past the limit: page=%d done=%v requests=%d retry=%v",
			record.JavdbBackfillPage, record.JavdbBackfillDone, f.discover.actorPage, record.BackfillRetryAt)
	}
}

func TestBackfillFailureCooldownSkipsFailedActor(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.paginate = true
	f.discover.actorMovies["act"] = backfillMovies("BACK", 3)
	if _, err := f.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	actor := f.actorSubscription(t)
	f.discover.browseErr = errors.New("upstream down")
	if err := f.service.Backfill(ctx); err == nil {
		t.Fatal("a failed page must surface an error")
	}
	record := f.actorSubscription(t)
	if record.BackfillRetryAt == nil {
		t.Fatal("a failed page must enter cooldown")
	}
	if until := time.Until(*record.BackfillRetryAt); until < backfillRetryDelay-time.Minute || until > backfillRetryDelay {
		t.Fatalf("cooldown = %v, want about %v", until, backfillRetryDelay)
	}
	requests := f.discover.actorPage
	f.discover.browseErr = nil
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if f.discover.actorPage != requests {
		t.Fatalf("a cooling actor was fetched again: requests %d -> %d", requests, f.discover.actorPage)
	}
	if err := f.client.Subscription.UpdateOneID(actor.ID).SetBackfillRetryAt(time.Now().Add(-time.Minute)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	record = f.actorSubscription(t)
	if record.BackfillRetryAt != nil || record.JavdbBackfillPage != 1 {
		t.Fatalf("a due retry must resume and clear cooldown: retry=%v page=%d", record.BackfillRetryAt, record.JavdbBackfillPage)
	}
}

func TestBackfillFanzaFailureEntersCooldown(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	actor := f.client.Subscription.Create().SetKind(subscription.KindActor).SetStatus(subscription.StatusActive).
		SetTargetID("actor").SetFanzaID("source").SetChecks(1).SaveX(ctx)
	f.fanza.worksErr = errors.New("upstream down")
	if err := f.service.Backfill(ctx); err == nil {
		t.Fatal("a failed page must surface an error")
	}
	record := f.client.Subscription.GetX(ctx, actor.ID)
	if record.BackfillRetryAt == nil || record.BackfillPage != 0 {
		t.Fatalf("a failed FANZA page must enter cooldown without moving progress: %#v", record)
	}
}
