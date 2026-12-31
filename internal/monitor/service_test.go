package monitor

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/settings"
	"github.com/ppxb/miyabi/internal/tasks"
)

type mockDiscoverer struct {
	mu          sync.Mutex
	actorMovies map[string][]domain.Movie
	browseErr   error
	// paginate slices actorMovies by Page/Limit; backfill tests need it to
	// observe real page advancement.
	paginate  bool
	lastPage  int
	actorPage int
	// emptyMorePage returns an empty page that still advertises another page.
	emptyMorePage int
}

func newMockDiscoverer() *mockDiscoverer {
	return &mockDiscoverer{actorMovies: map[string][]domain.Movie{}}
}

// addMovie records a movie subscription the way an actor check does.
func (f fixture) addMovie(ctx context.Context, movieID string, opts AddMovieOptions) (Item, error) {
	return f.service.addMovie(ctx, domain.MovieSummary{ID: movieID, Code: "MOCK-" + movieID, Title: "Mock " + movieID,
		Cover: "https://example.com/cover.jpg", ReleaseDate: "2026-10-01"}, opts)
}

func (m *mockDiscoverer) ActorWorksPage(_ context.Context, actorID string, page int) ([]domain.Movie, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.actorPage++
	if m.browseErr != nil {
		return nil, false, m.browseErr
	}
	m.lastPage = page
	if m.emptyMorePage == page {
		return nil, true, nil
	}
	movies := m.actorMovies[actorID]
	if !m.paginate {
		return movies, false, nil
	}
	start := (page - 1) * actorFeedPageSize
	if start >= len(movies) {
		return nil, false, nil
	}
	end := start + actorFeedPageSize
	if end > len(movies) {
		end = len(movies)
	}
	return movies[start:end], end < len(movies), nil
}

// mockResolver stands in for the optional JavDB account.
type mockResolver struct {
	mu        sync.Mutex
	available bool
	ids       map[string]string
	calls     int
}

func (m *mockResolver) JavdbAvailable(context.Context) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.available
}

func (m *mockResolver) ResolveActorID(_ context.Context, names []string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if !m.available {
		return "", false, nil
	}
	for _, name := range names {
		if id := m.ids[compactActorName(name)]; id != "" {
			return id, true, nil
		}
	}
	return "", false, nil
}

func (m *mockResolver) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func compactActorName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), ""))
}

// mockFANZA knows the actresses in ids by name and lists works by actress id.
type mockFANZA struct {
	mu         sync.Mutex
	ids        map[string]string
	works      map[string][]domain.Movie
	resolveErr error
	worksErr   error
}

func (m *mockFANZA) ResolveActress(_ context.Context, names []string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.resolveErr != nil {
		return "", m.resolveErr
	}
	for _, name := range names {
		if id := m.ids[name]; id != "" {
			return id, nil
		}
	}
	return "", nil
}

func (m *mockFANZA) ActressWorks(_ context.Context, id string) ([]domain.Movie, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.worksErr != nil {
		return nil, m.worksErr
	}
	return m.works[id], nil
}

func (m *mockFANZA) ActressWorksPage(_ context.Context, id string, offset int) ([]domain.Movie, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.worksErr != nil {
		return nil, false, m.worksErr
	}
	works := m.works[id]
	if offset >= len(works) {
		return nil, false, nil
	}
	end := offset + actorFeedPageSize
	if end > len(works) {
		end = len(works)
	}
	return works[offset:end], end < len(works), nil
}

type fixture struct {
	service  *Service
	discover *mockDiscoverer
	fanza    *mockFANZA
	resolver *mockResolver
	// identities overrides the default library actor, named by its key and
	// browsed on JavDB under the same id.
	identities map[string]ActorIdentity
	// lookupErrors makes the library actor lookup fail for specific keys.
	lookupErrors map[string]error
	tasks        *tasks.Service
	client       *ent.Client
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	f := fixture{discover: newMockDiscoverer(), identities: map[string]ActorIdentity{}, lookupErrors: map[string]error{},
		fanza:    &mockFANZA{ids: map[string]string{}, works: map[string][]domain.Movie{}},
		resolver: &mockResolver{available: true, ids: map[string]string{}},
		tasks:    tasks.NewService(store.Client, tasks.NewRegistry()), client: store.Client}
	lookup := func(_ context.Context, key string) (ActorIdentity, error) {
		if lookupErr := f.lookupErrors[key]; lookupErr != nil {
			return ActorIdentity{}, lookupErr
		}
		if identity, ok := f.identities[key]; ok {
			if identity.Key == "" {
				identity.Key = key
			}
			return identity, nil
		}
		return ActorIdentity{Key: key, Name: key, Names: []string{key}, JavdbID: key}, nil
	}
	filmography := func(ctx context.Context, _ string, fanzaID string, _ time.Time) ([]domain.Movie, error) {
		if fanzaID == "" {
			return nil, nil
		}
		return f.fanza.ActressWorks(ctx, fanzaID)
	}
	f.service = New(store.Client, f.discover, f.fanza, lookup, filmography, f.tasks)
	f.service.SetActorIDResolver(f.resolver)
	return f
}

func (service *Service) ActorFeed(ctx context.Context, actorSubscriptionID, page, limit int) ([]Item, error) {
	result, err := service.ActorFeedPage(ctx, actorSubscriptionID, page, limit)
	return result.Items, err
}

func TestEmptyUpdateLeavesSubscriptionAndNotificationsUntouched(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	item, err := f.addMovie(ctx, "m1", AddMovieOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before := f.client.Subscription.GetX(ctx, item.ID)
	version := f.tasks.Version()
	got, err := f.service.Update(ctx, item.ID, UpdateOptions{})
	if err != nil || got.ID != item.ID || !got.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("empty update returned %+v, %v", got, err)
	}
	after := f.client.Subscription.GetX(ctx, item.ID)
	if !after.UpdatedAt.Equal(before.UpdatedAt) || f.tasks.Version() != version {
		t.Fatal("empty update wrote or published a change")
	}
}

func TestMovieSubscriptionLifecycle(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	item, err := f.addMovie(ctx, "m1", AddMovieOptions{})
	if err != nil || item.Code != "MOCK-m1" {
		t.Fatalf("addMovie: %#v %v", item, err)
	}
	if again, err := f.addMovie(ctx, "m1", AddMovieOptions{}); err != nil || again.ID != item.ID {
		t.Fatalf("re-adding a recorded work must be a no-op: %#v %v", again, err)
	}
	if list, err := f.service.List(ctx, "movie", 1, 10); err != nil || len(list) != 1 {
		t.Fatalf("List: %d %v", len(list), err)
	}
	if _, err := f.service.Update(ctx, item.ID, UpdateOptions{Status: new("paused")}); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("pausing a movie subscription must be rejected as invalid, got %v", err)
	}
	if err := f.service.Remove(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Remove(ctx, item.ID); !ent.IsNotFound(err) {
		t.Fatalf("removing a missing subscription must report not found, got %v", err)
	}
}

func TestRemovingActorDropsOnlyItsOwnWorks(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	shared := domain.Movie{ID: "shared", Code: "SHARED-001", ReleaseDate: "2099-01-01"}
	for _, id := range []string{"act1", "act2"} {
		f.discover.actorMovies[id] = []domain.Movie{{ID: "new-" + id, Code: "NEW-" + id, ReleaseDate: "2099-01-01"}, shared}
	}
	// The co-starred work is recorded once, under the first actor.
	first, _ := f.service.AddActor(ctx, "act1")
	second, _ := f.service.AddActor(ctx, "act2")
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Remove(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	feed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil || len(feed) != 2 {
		t.Fatalf("only the unfollowed actor's own work must leave the feed: %#v %v", feed, err)
	}
	for _, item := range feed {
		if item.TargetID == "new-act1" || *item.OriginID != second.ID {
			t.Fatalf("remaining works must belong to the followed actor: %#v", feed)
		}
	}
}

func TestSubscriptionSettings(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	store := settings.NewStore(f.client)
	cfg, err := store.Subscription(ctx)
	if err != nil || cfg.CheckTime != "00:00" || cfg.Preferences != magnet.DefaultPreferences() || cfg.AutoDownload.Mode != settings.AutoDownloadOff {
		t.Fatalf("default settings mismatch: %#v %v", cfg, err)
	}
	cfg.CheckTime, cfg.Preferences.Subtitle = "05:30", magnet.PreferenceRequired
	cfg.Download.AutoSwitch = false
	if _, err := store.UpdateSubscription(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if saved, err := store.Subscription(ctx); err != nil || saved != cfg {
		t.Fatalf("round trip mismatch: %#v %v", saved, err)
	}
	normalized, err := store.UpdateSubscription(ctx, settings.Subscription{CheckTime: ""})
	if err != nil || normalized.CheckTime != "00:00" || normalized.AutoDownload.Mode != settings.AutoDownloadOff {
		t.Fatalf("expected normalized defaults, got %#v %v", normalized, err)
	}
	for name, mutate := range map[string]func(*settings.Subscription){
		"hour out of range": func(c *settings.Subscription) { c.CheckTime = "25:00" },
		"missing minutes":   func(c *settings.Subscription) { c.CheckTime = "4" },
		"unknown level":     func(c *settings.Subscription) { c.Preferences.HD = "sometimes" },
		"unknown auto mode": func(c *settings.Subscription) { c.AutoDownload.Mode = "everything" },
		"missing account":   func(c *settings.Subscription) { c.AutoDownload = settings.AutoDownload{Mode: settings.AutoDownloadNew} },
	} {
		bad := cfg
		mutate(&bad)
		if _, err := store.UpdateSubscription(ctx, bad); !domain.IsKind(err, domain.KindInvalid) {
			t.Errorf("%s: expected KindInvalid, got %v", name, err)
		}
	}
	cfg.AutoDownload = settings.AutoDownload{Mode: settings.AutoDownloadAll, AccountID: "account-1"}
	if saved, err := store.UpdateSubscription(ctx, cfg); err != nil || saved.AutoDownload != cfg.AutoDownload {
		t.Fatalf("auto download round trip: %#v %v", saved, err)
	}
}

func TestActorTargetsIncludeAllAvatarsNewestFirst(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	var actors []*ent.SubscriptionCreate
	for i := range 101 {
		key := strconv.Itoa(i)
		actors = append(actors, f.client.Subscription.Create().SetKind(subscription.KindActor).
			SetTargetID(key).SetTitle("Actor "+key).SetCover("avatar-"+key).SetStatus(subscription.StatusActive))
	}
	f.client.Subscription.CreateBulk(actors...).ExecX(ctx)
	targets, err := f.service.Targets(ctx, "actor")
	if err != nil || len(targets) != 101 {
		t.Fatalf("actor count=%d err=%v", len(targets), err)
	}
	if targets[0].Title != "Actor 100" || targets[0].Cover != "avatar-100" || targets[100].TargetID != "0" {
		t.Fatalf("first=%+v last=%+v", targets[0], targets[100])
	}
}

func TestSubscriptionTargetsAndPagination(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.actorMovies["act1"] = []domain.Movie{
		{ID: "m-spawned", Code: "SPAWN-001", Title: "Spawned Movie", ReleaseDate: "2099-11-01", Actors: []domain.Actor{{ID: "act1", Name: "Actor 1"}}},
	}
	actor, err := f.service.AddActor(ctx, "act1")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	m1, err := f.addMovie(ctx, "m1", AddMovieOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m2, err := f.addMovie(ctx, "m2", AddMovieOptions{})
	if err != nil {
		t.Fatal(err)
	}

	targets, err := f.service.Targets(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 4 { // 1 actor + 2 movies + 1 spawned movie
		t.Fatalf("expected 4 targets, got %d", len(targets))
	}

	movieTargets, err := f.service.Targets(ctx, "movie")
	if err != nil {
		t.Fatal(err)
	}
	if len(movieTargets) != 3 {
		t.Fatalf("expected 3 movie targets, got %d", len(movieTargets))
	}

	// Pagination test
	page1, err := f.service.List(ctx, "movie", -1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page1) != 2 {
		t.Fatalf("expected 2 items on page 1, got %d", len(page1))
	}
	page2, err := f.service.List(ctx, "movie", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 1 {
		t.Fatalf("expected 1 item on page 2, got %d", len(page2))
	}

	// ActorFeed tests
	specificFeed, err := f.service.ActorFeed(ctx, actor.ID, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(specificFeed) != 1 || specificFeed[0].TargetID != "m-spawned" {
		t.Fatalf("expected 1 spawned movie for actor, got %#v", specificFeed)
	}

	allSpawnedFeed, err := f.service.ActorFeed(ctx, 0, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(allSpawnedFeed) != 1 || allSpawnedFeed[0].TargetID != "m-spawned" {
		t.Fatalf("expected 1 spawned movie in all spawned feed, got %#v", allSpawnedFeed)
	}

	_ = m1
	_ = m2
}

func TestActorFeedPageReportsTotalWithoutOverlappingPages(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.actorMovies["act1"] = []domain.Movie{
		{ID: "m-one", Code: "ONE-001", Title: "One", ReleaseDate: "2099-11-02"},
		{ID: "m-two", Code: "TWO-001", Title: "Two", ReleaseDate: "2099-11-01"},
	}
	actor, err := f.service.AddActor(ctx, "act1")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}

	first, err := f.service.ActorFeedPage(ctx, actor.ID, 0, 1)
	if first.Page != 1 {
		t.Fatalf("non-positive page was not normalized: %d", first.Page)
	}
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.service.ActorFeedPage(ctx, actor.ID, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 1 || first.Total != 2 || first.Limit != 1 {
		t.Fatalf("first page = %#v, want one item and total 2", first)
	}
	if len(second.Items) != 1 || second.Total != 2 || second.Limit != 1 {
		t.Fatalf("second page = %#v, want one item and total 2", second)
	}
	if first.Items[0].TargetID == second.Items[0].TargetID {
		t.Fatalf("pages overlap at %q", first.Items[0].TargetID)
	}
}

func TestActorFeedPageListsFavoritedMoviesFirst(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	f.discover.actorMovies["act1"] = []domain.Movie{
		{ID: "m-new", Code: "NEW-001", Title: "New", ReleaseDate: "2099-11-02"},
		{ID: "m-old", Code: "OLD-001", Title: "Old", ReleaseDate: "2099-11-01"},
	}
	actor, err := f.service.AddActor(ctx, "act1")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.Check(ctx); err != nil {
		t.Fatal(err)
	}
	f.client.Movie.Create().SetCode("OLD-001").SetFavorite(true).SaveX(ctx)

	first, err := f.service.ActorFeedPage(ctx, actor.ID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.service.ActorFeedPage(ctx, actor.ID, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 1 || first.Items[0].TargetID != "m-old" || first.Total != 2 || !first.Items[0].Favorite {
		t.Fatalf("first page = %#v, want the favorited work first and flagged", first)
	}
	if len(second.Items) != 1 || second.Items[0].TargetID != "m-new" || second.Total != 2 || second.Items[0].Favorite {
		t.Fatalf("second page = %#v, want the remaining work unflagged", second)
	}
	all, err := f.service.ActorFeedPage(ctx, 0, 1, 10)
	if err != nil || len(all.Items) != 2 || all.Items[0].TargetID != "m-old" || !all.Items[0].Favorite || all.Items[1].Favorite {
		t.Fatalf("all actors feed = %#v err=%v, want the favorited work first and flagged", all, err)
	}
}

func TestMovieSubscription_ConstraintErrorRecoversWithoutRecursion(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	var wg sync.WaitGroup
	n := 10
	results := make([]Item, n)
	errors := make([]error, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errors[idx] = f.service.addMovie(ctx, domain.MovieSummary{
				ID: "m-race", Code: "MOCK-race", Title: "Race Title",
			}, AddMovieOptions{})
		}(i)
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		if errors[i] != nil {
			t.Fatalf("expected concurrent addMovie to succeed via constraint recovery, got error at %d: %v", i, errors[i])
		}
		if results[i].ID != results[0].ID {
			t.Fatalf("expected all results to have the same ID, got %d vs %d", results[i].ID, results[0].ID)
		}
	}

	count, err := f.client.Subscription.Query().Where(subscription.KindEQ(subscription.KindMovie), subscription.TargetIDEQ("m-race")).Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 subscription created, got %d", count)
	}
}

func TestActorSubscription_ConstraintErrorRecoversWithoutRecursion(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	var wg sync.WaitGroup
	n := 10
	results := make([]Item, n)
	errors := make([]error, n)

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errors[idx] = f.service.AddActor(ctx, "act-race")
		}(i)
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		if errors[i] != nil {
			t.Fatalf("expected concurrent AddActor to succeed via constraint recovery, got error at %d: %v", i, errors[i])
		}
		if results[i].ID != results[0].ID {
			t.Fatalf("expected all results to have the same ID, got %d vs %d", results[i].ID, results[0].ID)
		}
	}

	count, err := f.client.Subscription.Query().Where(subscription.KindEQ(subscription.KindActor), subscription.TargetIDEQ("act-race")).Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 subscription created, got %d", count)
	}
}

func TestResumingBeforeTheFirstCheckSchedulesItNow(t *testing.T) {
	f, ctx := newFixture(t), t.Context()
	actor, err := f.service.AddActor(ctx, "actor-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Update(ctx, actor.ID, UpdateOptions{Status: new("paused")}); err != nil {
		t.Fatal(err)
	}
	resumed, err := f.service.Update(ctx, actor.ID, UpdateOptions{Status: new("active")})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.NextCheckAt == nil || resumed.NextCheckAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("resuming before the first check must schedule it now: %#v", resumed)
	}
}
