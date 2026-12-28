package actors

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actorfilm"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
)

type fakeWorksProvider struct {
	name     string
	works    []Work
	total    int
	notFound bool
	err      error
	calls    int
	req      WorksRequest
}

func (p *fakeWorksProvider) Name() string { return p.name }

func (p *fakeWorksProvider) Lookup(context.Context, string) (*Profile, error) {
	return nil, ErrProviderNotFound
}

func (p *fakeWorksProvider) Works(_ context.Context, req WorksRequest, page, limit int) (*WorksPage, error) {
	p.calls++
	p.req = req
	if p.err != nil {
		return nil, p.err
	}
	if p.notFound {
		return nil, ErrProviderNotFound
	}
	total := p.total
	if total == 0 {
		total = len(p.works)
	}
	start := (page - 1) * limit
	if start >= len(p.works) {
		return &WorksPage{Works: []Work{}, Total: total}, nil
	}
	end := min(len(p.works), start+limit)
	return &WorksPage{Works: append([]Work(nil), p.works[start:end]...), Total: total}, nil
}

func testWorksProfile(t *testing.T, db *ent.Client) (int, int) {
	t.Helper()
	ctx := t.Context()
	actor := db.Actor.Create().SetProvider("fanza").SetSourceID("1044864").SetName("河北彩花").SaveX(ctx)
	link(t, db, actor)
	return actor.ID, pidOf(t, db, actor.ID)
}

func enableWorksSources(t *testing.T, svc *Service, avactress, minnano bool) {
	t.Helper()
	if err := svc.UpdateSettings(t.Context(), []domain.SourceToggle{
		{ID: "avactress", Enabled: avactress},
		{ID: "minnano-av", Enabled: minnano},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWorksSyncsFallbackProviderAndMergesLibraryFirst(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	actorID, pid := testWorksProfile(t, db)
	actor := db.Actor.GetX(ctx, actorID)
	release := func(value string) time.Time {
		parsed, err := time.Parse(time.DateOnly, value)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	libOnly := db.Movie.Create().SetCode("LIB-001").SetTitle("Library Only").
		SetReleaseDate(release("2026-03-01")).AddActors(actor).SaveX(ctx)
	mergedLib := db.Movie.Create().SetCode("TST-002").SetTitle("Library Two").SetCover("https://img.example/lib2.jpg").
		SetReleaseDate(release("2026-02-01")).AddActors(actor).SaveX(ctx)

	failing := &fakeWorksProvider{name: "avactress", err: errors.New("403")}
	fallback := &fakeWorksProvider{name: "minnano-av", works: []Work{
		{Code: "TST-001", Title: "One", ReleaseDate: "2026-01-01"},
		{Code: "TST-002", Title: "External Two", ReleaseDate: "2026-02-02"},
		{Code: "TST-003", Title: "Three", ReleaseDate: "2026-01-03"},
	}}
	svc := New(db, nil, "", nil, failing, fallback)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, true)

	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if failing.calls != 1 || fallback.calls != 1 {
		t.Fatalf("provider calls = %d/%d, want 1/1", failing.calls, fallback.calls)
	}
	if fallback.req.FanzaID != "1044864" || !slices.Contains(fallback.req.Names, "河北彩花") {
		t.Fatalf("works request = %+v", fallback.req)
	}
	if page.Total != 4 || page.Limit != 8 || page.Provider != "minnano-av" || page.Syncing {
		t.Fatalf("works page = %+v", page)
	}
	gotCodes := make([]string, len(page.Works))
	for i, work := range page.Works {
		gotCodes[i] = work.Code
	}
	if !slices.Equal(gotCodes, []string{"LIB-001", "TST-002", "TST-001", "TST-003"}) {
		t.Fatalf("order = %v, want library works first", gotCodes)
	}
	if !page.Works[0].InLibrary || !page.Works[1].InLibrary || page.Works[2].InLibrary || page.Works[3].InLibrary {
		t.Fatalf("in-library flags = %+v", page.Works)
	}
	if page.Works[0].LibraryID != libOnly.ID || page.Works[1].LibraryID != mergedLib.ID ||
		page.Works[2].LibraryID != 0 || page.Works[3].LibraryID != 0 {
		t.Fatalf("library ids = %+v, want %d/%d", page.Works, libOnly.ID, mergedLib.ID)
	}

	persisted, err := db.ActorFilm.Query().Where(actorfilm.HasActorWith(actorprofile.IDEQ(pid))).
		Order(ent.Asc(actorfilm.FieldPosition)).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 3 || persisted[0].Code != "TST-001" || persisted[2].Code != "TST-003" || persisted[0].Provider != "minnano-av" {
		t.Fatalf("persisted films = %+v", persisted)
	}
	profile := db.ActorProfile.GetX(ctx, pid)
	if profile.FilmographySyncedAt == nil {
		t.Fatal("filmography sync mark was not persisted")
	}

	// Fresh persisted data is served without refetching providers.
	page, err = svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if failing.calls != 1 || fallback.calls != 1 || len(page.Works) != 4 {
		t.Fatalf("second call restarted sync: calls=%d/%d page=%+v", failing.calls, fallback.calls, page)
	}
}

func TestWorksNormalizesLegacyAvActressPortraitCoverOnRead(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	db.ActorFilm.Create().
		SetActorID(pid).
		SetProvider("avactress").
		SetCode("TST-001").
		SetTitle("One").
		SetCover("https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/tst00001/tst00001ps.jpg?h=544&t=margin&w=400").
		SetPosition(0).
		SaveX(ctx)
	db.ActorFilm.Create().
		SetActorID(pid).
		SetProvider("minnano-av").
		SetCode("TST-002").
		SetTitle("Two").
		SetCover("https://img.example/keep.jpg").
		SetPosition(1).
		SaveX(ctx)

	svc := New(db, nil, "", nil)
	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Works) != 2 {
		t.Fatalf("works = %+v", page.Works)
	}
	want := "https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/tst00001/tst00001pl.jpg?h=400&t=margin&w=600"
	if page.Works[0].Cover != want {
		t.Fatalf("cover = %q, want %q", page.Works[0].Cover, want)
	}
	if page.Works[1].Cover != "https://img.example/keep.jpg" {
		t.Fatalf("other provider cover = %q", page.Works[1].Cover)
	}
}

func TestWorksPaginatesMergedLibraryFirstEightPerPage(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	actorID, pid := testWorksProfile(t, db)
	actor := db.Actor.GetX(ctx, actorID)
	release, _ := time.Parse(time.DateOnly, "2026-02-01")
	db.Movie.Create().SetCode("TST-010").SetTitle("Library Ten").SetReleaseDate(release).AddActors(actor).SaveX(ctx)

	external := make([]Work, 0, 10)
	for i := 1; i <= 10; i++ {
		external = append(external, Work{Code: fmt.Sprintf("TST-%03d", i), Title: fmt.Sprintf("Title %d", i), ReleaseDate: fmt.Sprintf("2026-01-%02d", i)})
	}
	provider := &fakeWorksProvider{name: "avactress", works: external}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	first, err := svc.Works(ctx, pid, 1, ActorWorksPageSize)
	if err != nil {
		t.Fatal(err)
	}
	if first.Total != 10 || len(first.Works) != 8 || first.Works[0].Code != "TST-010" || first.Works[1].Code != "TST-001" {
		t.Fatalf("first page = %+v", first.Works)
	}
	second, err := svc.Works(ctx, pid, 2, ActorWorksPageSize)
	if err != nil {
		t.Fatal(err)
	}
	if second.Total != 10 || len(second.Works) != 2 || second.Works[0].Code != "TST-008" || second.Works[1].Code != "TST-009" {
		t.Fatalf("second page = %+v", second.Works)
	}
	beyond, err := svc.Works(ctx, pid, 99, ActorWorksPageSize)
	if err != nil || beyond.Total != 10 || len(beyond.Works) != 0 {
		t.Fatalf("beyond page = %+v, err=%v", beyond, err)
	}
}

func TestWorksFiltersByLibraryMembership(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	actorID, pid := testWorksProfile(t, db)
	actor := db.Actor.GetX(ctx, actorID)
	db.Movie.Create().SetCode("TST-010").SetTitle("Library Ten").AddActors(actor).SaveX(ctx)

	provider := &fakeWorksProvider{name: "avactress", works: []Work{
		{Code: "TST-001", Title: "One"},
		{Code: "TST-010", Title: "External Ten"},
		{Code: "TST-002", Title: "Two"},
	}}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	inLibrary, err := svc.WorksFiltered(ctx, pid, 1, 8, WorksFilterInLibrary)
	if err != nil {
		t.Fatal(err)
	}
	if inLibrary.Total != 1 || inLibrary.InLibraryTotal != 1 || inLibrary.NotInLibraryTotal != 2 || len(inLibrary.Works) != 1 || inLibrary.Works[0].Code != "TST-010" || !inLibrary.Works[0].InLibrary {
		t.Fatalf("in-library works = %+v", inLibrary)
	}
	notInLibrary, err := svc.WorksFiltered(ctx, pid, 1, 8, WorksFilterNotInLibrary)
	if err != nil {
		t.Fatal(err)
	}
	if notInLibrary.Total != 2 || notInLibrary.InLibraryTotal != 1 || notInLibrary.NotInLibraryTotal != 2 || len(notInLibrary.Works) != 2 || notInLibrary.Works[0].Code != "TST-001" || notInLibrary.Works[1].Code != "TST-002" {
		t.Fatalf("not-in-library works = %+v", notInLibrary)
	}
	all, err := svc.Works(ctx, pid, 1, 8)
	if err != nil || all.Total != 3 || all.InLibraryTotal != 1 || all.NotInLibraryTotal != 2 {
		t.Fatalf("all works = %+v, err=%v", all, err)
	}
}

func TestWorksAmateurFallsBackToLibrary(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	actorID, pid := testWorksProfile(t, db)
	actor := db.Actor.GetX(ctx, actorID)
	lib := db.Movie.Create().SetCode("LIB-001").SetTitle("Library Only").AddActors(actor).SaveX(ctx)

	provider := &fakeWorksProvider{name: "avactress", notFound: true}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 || page.Total != 1 || len(page.Works) != 1 || page.Provider != "library" || page.Syncing {
		t.Fatalf("works page = %+v calls=%d", page, provider.calls)
	}
	if page.Works[0].Code != "LIB-001" || !page.Works[0].InLibrary || page.Works[0].LibraryID != lib.ID {
		t.Fatalf("library fallback work = %+v", page.Works[0])
	}
	if n := db.ActorFilm.Query().CountX(ctx); n != 0 {
		t.Fatalf("external film rows = %d, want 0 for library-only actor", n)
	}
}

func TestWorksBackgroundSyncPollsThenShowsFullList(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	actorID, pid := testWorksProfile(t, db)
	actor := db.Actor.GetX(ctx, actorID)
	db.Movie.Create().SetCode("LIB-001").SetTitle("Library Only").AddActors(actor).SaveX(ctx)

	provider := &fakeWorksProvider{name: "avactress", works: []Work{
		{Code: "TST-001", Title: "External", ReleaseDate: "2026-01-01"},
	}}
	svc := New(db, nil, "", nil, provider)
	var pending []func()
	svc.background = func(fn func()) { pending = append(pending, fn) }
	enableWorksSources(t, svc, true, false)

	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if !page.Syncing || page.Total != 1 || page.Provider != "library" || len(pending) != 1 {
		t.Fatalf("initial page = %+v pending=%d", page, len(pending))
	}
	// A second request while the sync is queued does not duplicate the job.
	again, err := svc.Works(ctx, pid, 1, 8)
	if err != nil || !again.Syncing || len(pending) != 1 {
		t.Fatalf("queued page = %+v pending=%d err=%v", again, len(pending), err)
	}
	pending[0]()

	page, err = svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if page.Syncing || page.Total != 2 || len(page.Works) != 2 || page.Provider != "avactress" {
		t.Fatalf("synced page = %+v", page)
	}
	if page.Works[0].Code != "LIB-001" || !page.Works[0].InLibrary || page.Works[1].Code != "TST-001" || page.Works[1].InLibrary {
		t.Fatalf("synced works = %+v", page.Works)
	}
}

func TestWorksKeepsPollingUntilSyncSlotOpens(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001"}}}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(run func()) { run() }
	for range cap(svc.filmSyncSlots) {
		svc.filmSyncSlots <- struct{}{}
	}
	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil || !page.Syncing || provider.calls != 0 {
		t.Fatalf("waiting page = %+v calls=%d err=%v", page, provider.calls, err)
	}
	<-svc.filmSyncSlots
	page, err = svc.Works(ctx, pid, 1, 8)
	if err != nil || page.Syncing || page.Total != 1 || provider.calls != 1 {
		t.Fatalf("retried page = %+v calls=%d err=%v", page, provider.calls, err)
	}
}

func TestWorksRefreshesStaleFilmography(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001", Title: "One"}}}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	if page, err := svc.Works(ctx, pid, 1, 8); err != nil || page.Total != 1 {
		t.Fatalf("initial works = %+v, err=%v", page, err)
	}
	db.ActorProfile.UpdateOneID(pid).
		SetFilmographySyncedAt(time.Now().Add(-filmographySyncTTL - time.Minute)).ExecX(ctx)
	provider.works = []Work{{Code: "TST-001", Title: "One"}, {Code: "TST-002", Title: "Two"}}

	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if provider.calls != 2 || page.Total != 2 || page.Syncing {
		t.Fatalf("refreshed works = %+v calls=%d", page, provider.calls)
	}
	if n := db.ActorFilm.Query().CountX(ctx); n != 2 {
		t.Fatalf("refreshed rows = %d, want 2", n)
	}
}

func TestFilmographyRefreshesForFollowWhenSyncedBeforeSince(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001", Title: "One"}}}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	works, err := svc.Filmography(ctx, pid, "", time.Time{})
	if err != nil || len(works) != 1 || provider.calls != 1 {
		t.Fatalf("initial filmography = %+v calls=%d err=%v", works, provider.calls, err)
	}
	synced := *db.ActorProfile.GetX(ctx, pid).FilmographySyncedAt
	// A filmography synced after the caller's watermark is served without refetching.
	works, err = svc.Filmography(ctx, pid, "", synced.Add(-time.Minute))
	if err != nil || len(works) != 1 || provider.calls != 1 {
		t.Fatalf("fresh filmography = %+v calls=%d err=%v", works, provider.calls, err)
	}
	// A check whose watermark is at or after the last sync refreshes it.
	provider.works = []Work{{Code: "TST-002", Title: "Two"}, {Code: "TST-001", Title: "One"}}
	works, err = svc.Filmography(ctx, pid, "", synced)
	if err != nil || len(works) != 2 || provider.calls != 2 {
		t.Fatalf("refreshed filmography = %+v calls=%d err=%v", works, provider.calls, err)
	}
	// A zero watermark only refreshes after the regular TTL.
	works, err = svc.Filmography(ctx, pid, "", time.Time{})
	if err != nil || len(works) != 2 || provider.calls != 2 {
		t.Fatalf("cached filmography = %+v calls=%d err=%v", works, provider.calls, err)
	}
	db.ActorProfile.UpdateOneID(pid).
		SetFilmographySyncedAt(time.Now().Add(-filmographySyncTTL - time.Minute)).ExecX(ctx)
	provider.works = append(provider.works, Work{Code: "TST-003", Title: "Three"})
	if works, err = svc.Filmography(ctx, pid, "", time.Time{}); err != nil || len(works) != 3 || provider.calls != 3 {
		t.Fatalf("expired filmography = %+v calls=%d err=%v", works, provider.calls, err)
	}
}

func TestFilmographyUsesFANZAHintWhenProfileHasNoID(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	profile := db.ActorProfile.Create().SetMatchKey("某人").SetName("某人").SaveX(ctx)
	db.Actor.Create().SetProvider("avactress").SetSourceID("123").SetName("某人").SetProfileID(profile.ID).SaveX(ctx)
	provider := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001"}}}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	if works, err := svc.Filmography(ctx, profile.ID, "999888", time.Time{}); err != nil || len(works) != 1 {
		t.Fatalf("filmography = %+v err=%v", works, err)
	}
	if provider.req.FanzaID != "999888" {
		t.Fatalf("works request = %+v, want FANZA hint", provider.req)
	}
}

func TestFilmographySurfacesRefreshFailure(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress", err: errors.New("upstream 403")}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	if _, err := svc.Filmography(ctx, pid, "", time.Time{}); err == nil {
		t.Fatal("a failed filmography refresh must surface")
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
}

func TestFilmographyFailsWithoutUsableProvider(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)

	disabled := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001"}}}
	svc := New(db, nil, "", nil, disabled)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, false, false)
	if _, err := svc.Filmography(ctx, pid, "", time.Time{}); err == nil {
		t.Fatal("a disabled works provider must surface an error")
	}
	if disabled.calls != 0 {
		t.Fatalf("disabled provider calls = %d, want 0", disabled.calls)
	}

	missing := &fakeWorksProvider{name: "avactress", notFound: true}
	svc = New(db, nil, "", nil, missing)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)
	if _, err := svc.Filmography(ctx, pid, "", time.Time{}); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("missed provider err = %v, want ErrProviderNotFound", err)
	}
	if missing.calls != 1 {
		t.Fatalf("missing provider calls = %d, want 1", missing.calls)
	}
	if db.ActorProfile.GetX(ctx, pid).FilmographySyncedAt == nil {
		t.Fatal("a definitive miss must settle the filmography timestamp")
	}
	if _, err := svc.Filmography(ctx, pid, "", time.Time{}); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("retried settled miss err = %v, want ErrProviderNotFound", err)
	}
	if missing.calls != 2 {
		t.Fatalf("retried missing provider calls = %d, want 2", missing.calls)
	}
	if works, err := svc.Works(ctx, pid, 1, 8); err != nil || len(works.Works) != 0 || missing.calls != 2 {
		t.Fatalf("settled works = %+v calls=%d err=%v", works, missing.calls, err)
	}
}

func TestFollowProfileIDResolvesProfileAndLegacySourceID(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	first := db.ActorProfile.Create().SetMatchKey("甲").SetName("甲").SaveX(ctx)
	second := db.ActorProfile.Create().SetMatchKey("乙").SetName("乙").SaveX(ctx)
	db.Actor.Create().SetProvider("avactress").SetSourceID("1044864").SetName("乙").SetProfileID(second.ID).SaveX(ctx)
	svc := New(db, nil, "", nil)

	if id, err := svc.FollowProfileID(ctx, fmt.Sprint(second.ID), ""); err != nil || id != second.ID {
		t.Fatalf("profile key resolved %d, %v; want %d", id, err, second.ID)
	}
	if id, err := svc.FollowProfileID(ctx, "legacy-fanza-key", "1044864"); err != nil || id != second.ID {
		t.Fatalf("legacy target resolved %d, %v; want %d", id, err, second.ID)
	}
	// A legacy numeric provider id that collides with another profile id must
	// still resolve through the FANZA source id.
	if id, err := svc.FollowProfileID(ctx, fmt.Sprint(first.ID), "1044864"); err != nil || id != second.ID {
		t.Fatalf("colliding legacy target resolved %d, %v; want %d", id, err, second.ID)
	}
	if _, err := svc.FollowProfileID(ctx, "missing", "999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing follow err = %v, want ErrNotFound", err)
	}
}

func TestFilmographyWaitsForQueuedBackgroundSync(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001", Title: "One"}}}
	svc := New(db, nil, "", nil, provider)
	queued := make(chan func(), 1)
	svc.background = func(fn func()) { queued <- fn }
	enableWorksSources(t, svc, true, false)

	if _, err := svc.Works(ctx, pid, 1, 8); err != nil {
		t.Fatal(err)
	}
	type result struct {
		works []Work
		err   error
	}
	done := make(chan result, 1)
	go func() {
		works, err := svc.Filmography(ctx, pid, "", time.Time{})
		done <- result{works, err}
	}()
	(<-queued)()
	got := <-done
	if got.err != nil || len(got.works) != 1 || provider.calls != 1 {
		t.Fatalf("waited filmography = %+v calls=%d err=%v", got.works, provider.calls, got.err)
	}
}

func TestWorksSyncFailureBacksOffAndPreservesRows(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001", Title: "One"}}}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	if page, err := svc.Works(ctx, pid, 1, 8); err != nil || page.Total != 1 {
		t.Fatalf("initial works = %+v, err=%v", page, err)
	}
	db.ActorProfile.UpdateOneID(pid).
		SetFilmographySyncedAt(time.Now().Add(-filmographySyncTTL - time.Minute)).ExecX(ctx)
	provider.err = errors.New("upstream 403")

	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Syncing || len(page.Works) != 1 || page.Works[0].Code != "TST-001" {
		t.Fatalf("failed refresh page = %+v", page)
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.calls)
	}
	// The failed sync applies a backoff, so another request neither retries nor
	// keeps the frontend polling.
	page, err = svc.Works(ctx, pid, 1, 8)
	if err != nil || page.Total != 1 || page.Syncing || provider.calls != 2 {
		t.Fatalf("backoff page = %+v calls=%d err=%v", page, provider.calls, err)
	}
}

func TestIncompleteFilmographyPreservesLastSync(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress"}
	svc := New(db, nil, "", nil, provider)
	if err := svc.replaceActorFilms(ctx, pid, provider.name, []Work{{Code: "OLD-001"}}); err != nil {
		t.Fatal(err)
	}
	before := db.ActorProfile.GetX(ctx, pid).FilmographySyncedAt
	for _, count := range []int{0, 1, actorWorksMaxLimit, actorWorksMaxLimit + 1} {
		provider.total = actorWorksMaxLimit + 2
		provider.works = make([]Work, count)
		for index := range provider.works {
			provider.works[index].Code = fmt.Sprintf("NEW-%03d", index+1)
		}
		if err := svc.syncFilmography(ctx, pid, WorksRequest{}); err == nil || errors.Is(err, ErrProviderNotFound) {
			t.Fatalf("%d of %d works: expected retryable error, got %v", count, provider.total, err)
		}
		_, works, err := svc.persistedWorks(ctx, pid)
		after := db.ActorProfile.GetX(ctx, pid).FilmographySyncedAt
		if err != nil || len(works) != 1 || works[0].Code != "OLD-001" || !before.Equal(*after) {
			t.Fatalf("partial refresh changed previous sync: works=%+v synced=%v err=%v", works, after, err)
		}
	}
}

func TestFetchAllWorksValidatesBeforeDeduplication(t *testing.T) {
	provider := &fakeWorksProvider{works: make([]Work, actorWorksMaxLimit+1)}
	for index := range provider.works {
		provider.works[index].Code = "TST-001"
	}
	provider.works[actorWorksMaxLimit].Code = "TST-002"
	works, err := fetchAllWorks(t.Context(), provider, WorksRequest{})
	if err != nil || len(works) != 2 || works[1].Code != "TST-002" {
		t.Fatalf("deduplicated works = %+v, err=%v", works, err)
	}
}

func TestWorksNotFoundPreservesExistingRows(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)
	provider := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001", Title: "One"}}}
	svc := New(db, nil, "", nil, provider)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, true, false)

	if _, err := svc.Works(ctx, pid, 1, 8); err != nil {
		t.Fatal(err)
	}
	db.ActorProfile.UpdateOneID(pid).
		SetFilmographySyncedAt(time.Now().Add(-filmographySyncTTL - time.Minute)).ExecX(ctx)
	provider.works = nil
	provider.notFound = true

	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Works) != 1 || page.Works[0].Code != "TST-001" || page.Syncing {
		t.Fatalf("not-found refresh page = %+v", page)
	}
	if n := db.ActorFilm.Query().CountX(ctx); n != 1 {
		t.Fatalf("persisted rows = %d, want existing row kept", n)
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.calls)
	}
}

func TestWorksSkipsDisabledProviderAndReturnsEmptyWhenNoneAnswer(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	_, pid := testWorksProfile(t, db)

	disabled := &fakeWorksProvider{name: "avactress", works: []Work{{Code: "TST-001"}}}
	missing := &fakeWorksProvider{name: "minnano-av", notFound: true}
	svc := New(db, nil, "", nil, disabled, missing)
	svc.background = func(fn func()) { fn() }
	enableWorksSources(t, svc, false, true)

	page, err := svc.Works(ctx, pid, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.calls != 0 || missing.calls != 1 {
		t.Fatalf("provider calls = %d/%d, want 0/1", disabled.calls, missing.calls)
	}
	if page.Total != 0 || page.Page != 1 || page.Limit != 8 || page.Works == nil || len(page.Works) != 0 {
		t.Fatalf("works page = %+v", page)
	}
}

func TestWorksRequestUsesFANZAIDAndSourceURLFallback(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	profile := db.ActorProfile.Create().SetMatchKey("河北彩花").SetName("河北彩花").
		SetSourceUrls(map[string]string{"avactress": "https://avactress.net/actress/1044864/"}).SaveX(ctx)
	db.Actor.Create().SetProvider("javdb").SetSourceID("abc").SetName("河北彩花").SetProfileID(profile.ID).SaveX(ctx)
	req := worksRequestFor(profile)
	if req.FanzaID != "1044864" || !slices.Contains(req.Names, "河北彩花") {
		t.Fatalf("request = %+v", req)
	}
}

func TestSliceWorksPageOutOfRangeKeepsTotal(t *testing.T) {
	pages := map[int]sourceWorkPage{
		1: {works: make([]Work, 30), total: 45},
		2: {works: make([]Work, 15), total: 45},
	}
	fetch := func(page int) (sourceWorkPage, error) {
		if result, ok := pages[page]; ok {
			return result, nil
		}
		return sourceWorkPage{}, ErrProviderNotFound
	}

	// Offset 50 lands on upstream page 2 past its 15 entries.
	works, total, err := sliceWorksPage(50, 10, 30, fetch)
	if err != nil || total != 45 || len(works) != 0 {
		t.Fatalf("past-page window = %v, total=%d, err=%v", works, total, err)
	}
	// Offset 60 targets a missing upstream page; page 1 supplies the total.
	works, total, err = sliceWorksPage(60, 10, 30, fetch)
	if err != nil || total != 45 || len(works) != 0 {
		t.Fatalf("missing-page window = %v, total=%d, err=%v", works, total, err)
	}
}

func TestSliceWorksPageRejectsGapBeforeNextPage(t *testing.T) {
	fetch := func(page int) (sourceWorkPage, error) {
		count := 30
		if page == 1 {
			count--
		}
		return sourceWorkPage{works: make([]Work, count), total: 60}, nil
	}
	if _, _, err := sliceWorksPage(0, 50, 30, fetch); err == nil {
		t.Fatal("a short source page must not be filled from the next page")
	}
}

func TestSliceWorksPageEightPerPageCrossesUpstreamBoundary(t *testing.T) {
	numbered := func(start, count int) []Work {
		works := make([]Work, count)
		for i := range count {
			works[i] = Work{Code: fmt.Sprintf("TST-%03d", start+i)}
		}
		return works
	}
	pages := map[int]sourceWorkPage{
		1: {works: numbered(1, 30), total: 45},
		2: {works: numbered(31, 15), total: 45},
	}
	fetch := func(page int) (sourceWorkPage, error) {
		if result, ok := pages[page]; ok {
			return result, nil
		}
		return sourceWorkPage{}, ErrProviderNotFound
	}

	works, total, err := sliceWorksPage(24, ActorWorksPageSize, 30, fetch)
	if err != nil || total != 45 || len(works) != 8 {
		t.Fatalf("boundary window = %d works, total=%d, err=%v", len(works), total, err)
	}
	if works[0].Code != "TST-025" || works[5].Code != "TST-030" || works[6].Code != "TST-031" || works[7].Code != "TST-032" {
		t.Fatalf("boundary works = %+v", works)
	}
	works, total, err = sliceWorksPage(32, ActorWorksPageSize, 30, fetch)
	if err != nil || total != 45 || len(works) != 8 || works[0].Code != "TST-033" || works[7].Code != "TST-040" {
		t.Fatalf("next window = %+v, total=%d, err=%v", works, total, err)
	}
}

func TestMergeProfileFilmsMovesUniqueRows(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	canonical := db.ActorProfile.Create().SetMatchKey("canonical").SetName("Canonical").SaveX(ctx)
	merged := db.ActorProfile.Create().SetMatchKey("merged").SetName("Merged").
		SetFilmographySyncedAt(time.Now()).SaveX(ctx)
	db.ActorFilm.Create().SetActorID(canonical.ID).SetProvider("avactress").SetCode("TST-001").SetPosition(0).SaveX(ctx)
	db.ActorFilm.Create().SetActorID(merged.ID).SetProvider("avactress").SetCode("TST-001").SetPosition(0).SaveX(ctx)
	db.ActorFilm.Create().SetActorID(merged.ID).SetProvider("avactress").SetCode("TST-002").SetPosition(1).SaveX(ctx)

	svc := New(db, nil, "", nil)
	if err := svc.mergeProfiles(ctx, canonical.ID, merged.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := db.ActorFilm.Query().Order(ent.Asc(actorfilm.FieldPosition)).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Code != "TST-001" || rows[1].Code != "TST-002" || rows[1].Position != 1 {
		t.Fatalf("merged films = %+v", rows)
	}
	if n := db.ActorFilm.Query().Where(actorfilm.HasActorWith(actorprofile.IDEQ(canonical.ID))).CountX(ctx); n != 2 {
		t.Fatalf("canonical films = %d, want 2", n)
	}
	profile := db.ActorProfile.GetX(ctx, canonical.ID)
	if profile.FilmographySyncedAt == nil {
		t.Fatal("merged profile sync mark was not copied")
	}
}

func TestWorksNormalizesPageAndLimit(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	profile := db.ActorProfile.Create().SetMatchKey("empty").SetName("Empty").SaveX(ctx)
	db.Actor.Create().SetProvider("javdb").SetSourceID("x").SetName("Empty").SetProfileID(profile.ID).SaveX(ctx)
	svc := New(db, nil, "", nil)
	page, err := svc.Works(ctx, profile.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Page != 1 || page.Limit != ActorWorksPageSize {
		t.Fatalf("page/limit = %d/%d", page.Page, page.Limit)
	}
}
