package monitor

import (
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/settings"
)

func saveSubscriptionSettings(t *testing.T, f fixture, mutate func(*settings.Subscription)) {
	t.Helper()
	store := settings.NewStore(f.client)
	cfg, err := store.Subscription(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mutate(&cfg)
	if _, err := store.UpdateSubscription(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

func TestActorCheckQueuesNewWorksOnlyWhenAutoDownloadEnabled(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	saveSubscriptionSettings(t, f, func(cfg *settings.Subscription) {
		cfg.AutoDownload = settings.AutoDownload{Mode: settings.AutoDownloadNew, AccountID: "account-1"}
	})
	f.identities["act"] = ActorIdentity{Key: "act", Name: "act", Names: []string{"act"}, JavdbID: "act"}
	f.discover.actorMovies["act"] = []domain.Movie{
		{ID: "act-new", Code: "NEW-001", Title: "New", ReleaseDate: "2099-01-01"},
	}
	actor, err := f.service.AddActor(ctx, "act")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, actor.ID, 1, 10)
	if err != nil || len(feed) != 1 {
		t.Fatalf("feed = %#v, %v", feed, err)
	}
	row := f.client.Subscription.GetX(ctx, feed[0].ID)
	if row.AutoDownloadState != subscription.AutoDownloadStatePending ||
		row.AutoDownloadOrigin != subscription.AutoDownloadOriginNew {
		t.Fatalf("new work was not queued: state=%s origin=%s", row.AutoDownloadState, row.AutoDownloadOrigin)
	}
	if row.AutoDownloadNextAt == nil || row.AutoDownloadNextAt.Format(dateLayout) != "2099-01-01" {
		t.Fatalf("future release was not scheduled on its release date: %v", row.AutoDownloadNextAt)
	}

	// The default off mode records the work without queueing a download.
	offFixture := newFixture(t)
	offFixture.identities["act"] = ActorIdentity{Key: "act", Name: "act", Names: []string{"act"}, JavdbID: "act"}
	offFixture.discover.actorMovies["act"] = []domain.Movie{
		{ID: "act-new", Code: "NEW-001", Title: "New", ReleaseDate: time.Now().Format(dateLayout)},
	}
	if _, err := offFixture.service.AddActor(ctx, "act"); err != nil {
		t.Fatal(err)
	}
	if err := offFixture.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	records, err := offFixture.client.Subscription.Query().Where(subscription.KindEQ(subscription.KindMovie)).All(ctx)
	if err != nil || len(records) != 1 {
		t.Fatalf("off mode movie = %#v, %v", records, err)
	}
	if records[0].AutoDownloadState != subscription.AutoDownloadStateNone {
		t.Fatalf("off mode queued a download: %s", records[0].AutoDownloadState)
	}
}

func TestBackfillQueuesCatalogueOnlyInFullMode(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       settings.AutoDownloadMode
		wantQueued bool
	}{
		{"off", settings.AutoDownloadOff, false},
		{"new", settings.AutoDownloadNew, false},
		{"all", settings.AutoDownloadAll, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ctx := newFixture(t), t.Context()
			if tc.mode != settings.AutoDownloadOff {
				saveSubscriptionSettings(t, f, func(cfg *settings.Subscription) {
					cfg.AutoDownload = settings.AutoDownload{Mode: tc.mode, AccountID: "account-1"}
				})
			}
			f.identities["act"] = ActorIdentity{Key: "act", Name: "act", Names: []string{"act"},
				FanzaID: "fanza-act", JavdbID: "javdb-act"}
			f.fanza.works["fanza-act"] = backfillMovies("BACK", 20)
			if _, err := f.service.AddActor(ctx, "act"); err != nil {
				t.Fatal(err)
			}
			if err := f.service.Check(ctx); err != nil {
				t.Fatal(err)
			}
			if err := f.service.Backfill(ctx); err != nil {
				t.Fatal(err)
			}
			movies, err := f.client.Subscription.Query().Where(subscription.KindEQ(subscription.KindMovie)).All(ctx)
			if err != nil || len(movies) != 20 {
				t.Fatalf("backfilled movies = %d, %v", len(movies), err)
			}
			var queued []*ent.Subscription
			for _, movie := range movies {
				if movie.AutoDownloadState == subscription.AutoDownloadStatePending {
					queued = append(queued, movie)
				}
			}
			if tc.wantQueued {
				if len(queued) != 20 {
					t.Fatalf("full mode queued %d of 20 works", len(queued))
				}
				for _, movie := range queued {
					if movie.AutoDownloadOrigin != subscription.AutoDownloadOriginCatalogue {
						t.Fatalf("origin = %s, want catalogue", movie.AutoDownloadOrigin)
					}
					if movie.AutoDownloadNextAt == nil || movie.AutoDownloadNextAt.After(time.Now()) {
						t.Fatalf("historical work due = %v", movie.AutoDownloadNextAt)
					}
				}
			} else if len(queued) != 0 {
				t.Fatalf("%s mode queued %d backfill works", tc.name, len(queued))
			}
		})
	}
}
