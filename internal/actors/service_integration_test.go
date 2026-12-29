package actors

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/ent/actor"
	"github.com/ppxb/miyabi/internal/ent/actoralias"
	"github.com/ppxb/miyabi/internal/ent/actorimage"
	"github.com/ppxb/miyabi/internal/ent/actorprofile"
	"github.com/ppxb/miyabi/internal/ent/predicate"
	"github.com/ppxb/miyabi/internal/ent/subscription"
	"github.com/ppxb/miyabi/internal/gfriends"
)

func openDB(t *testing.T) *ent.Client {
	t.Helper()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store.Client
}

// link runs LinkProfiles for the given actors the way SaveMovieMetadata does.
func link(t *testing.T, db *ent.Client, actors ...*ent.Actor) {
	t.Helper()
	ids := make([]int, 0, len(actors))
	for _, a := range actors {
		ids = append(ids, a.ID)
	}
	if err := ent.WithTx(t.Context(), db, func(tx *ent.Tx) error { return LinkProfiles(t.Context(), tx, ids) }); err != nil {
		t.Fatal(err)
	}
}

func pidOf(t *testing.T, db *ent.Client, actorID int) int {
	t.Helper()
	r, err := db.Actor.Query().Where(actor.IDEQ(actorID)).
		WithProfile(func(q *ent.ActorProfileQuery) { q.Select(actorprofile.FieldID) }).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if r.Edges.Profile == nil {
		return 0
	}
	return r.Edges.Profile.ID
}

// The movie-scraped avatar and gallery pictures are not avatars: without
// gfriends or an explicit provider avatar the page falls back to text.
func TestFetchAvatarIgnoresScrapedAndGalleryImages(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	scraped := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("Fallback Avatar").
		SetAvatar("https://img.example/scraped.jpg").SaveX(ctx)
	db.Movie.Create().SetCode("AVATAR-001").AddActors(scraped).SaveX(ctx)
	link(t, db, scraped)
	pid := pidOf(t, db, scraped.ID)
	db.ActorImage.Create().SetActorID(pid).SetURL("https://img.example/gallery.jpg").
		SetProvider("avactress").SetRole("gallery").SetPosition(0).SaveX(ctx)

	svc := New(db, nil, "", nil, &fixedProvider{name: "avactress"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{{ID: "avactress", Enabled: true}, {ID: "minnano-av", Enabled: false}, {ID: "gfriends", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FetchAvatar(ctx, pid, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FetchAvatar err = %v, want ErrNotFound", err)
	}
}

func TestLinkProfilesGroupsSpellingsIntoCatalog(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a1 := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("七ツ森 りり").SaveX(ctx)
	a2 := db.Actor.Create().SetProvider("duga").SetSourceID("x2").SetName("七ツ森りり").SaveX(ctx)
	lone := db.Actor.Create().SetProvider("javdb").SetSourceID("x3").SetName("無作品").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a1, a2).SaveX(ctx)
	link(t, db, a1, a2, lone)
	link(t, db, a1, a2) // already linked: no new profile or alias

	if n := db.ActorProfile.Query().CountX(ctx); n != 2 {
		t.Fatalf("profiles = %d, want 2", n)
	}
	if n := db.ActorAlias.Query().CountX(ctx); n != 2 {
		t.Fatalf("aliases = %d, want 2", n)
	}
	if p1, p2 := pidOf(t, db, a1.ID), pidOf(t, db, a2.ID); p1 == 0 || p1 != p2 {
		t.Fatalf("spellings not on one profile: %d, %d", p1, p2)
	}

	svc := New(db, nil, "", nil)
	page, err := svc.Catalog(ctx, CatalogFilter{Page: 1, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// The actor without movies stays out of the catalog.
	if page.Total != 1 || len(page.Actors) != 1 {
		t.Fatalf("catalog = %+v", page)
	}
	got := page.Actors[0]
	if got.Name != "七ツ森 りり" || got.MovieCount != 1 || len(got.Sources) != 2 || got.Key != strconv.Itoa(pidOf(t, db, a1.ID)) {
		t.Fatalf("summary = %+v", got)
	}
	for q, want := range map[string]int{"七ツ森": 1, "ﾅﾅﾂ": 0, "りり": 1} {
		page, err := svc.Catalog(ctx, CatalogFilter{Query: q, Page: 1, Limit: 10})
		if err != nil || page.Total != want {
			t.Fatalf("search %q: total %d, err %v", q, page.Total, err)
		}
	}
}

func TestCatalogAndDetailFollowLibraryScope(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	visibleActor := db.Actor.Create().SetProvider("javdb").SetSourceID("s1").SetName("Visible").SaveX(ctx)
	hiddenActor := db.Actor.Create().SetProvider("javdb").SetSourceID("s2").SetName("Hidden").SaveX(ctx)
	sharedActor := db.Actor.Create().SetProvider("javdb").SetSourceID("s3").SetName("Shared").SaveX(ctx)
	visibleMovie := db.Movie.Create().SetCode("VIS-001").AddActors(visibleActor, sharedActor).SaveX(ctx)
	hiddenMovie := db.Movie.Create().SetCode("HID-001").AddActors(hiddenActor, sharedActor).SaveX(ctx)
	db.File.Create().SetFileID("f1").SetName("VIS-001.mp4").SetSize(1).
		SetAccountID("valid").SetRootID("visible-root").SetMovieID(visibleMovie.ID).ExecX(ctx)
	db.File.Create().SetFileID("f2").SetName("HID-001.mp4").SetSize(1).
		SetAccountID("invalid").SetRootID("hidden-root").SetMovieID(hiddenMovie.ID).ExecX(ctx)
	link(t, db, visibleActor, hiddenActor, sharedActor)

	svc := New(db, nil, "", nil)
	svc.SetFileScope(func(context.Context) (predicate.File, error) {
		return database.LibraryFiles(domain.LibrarySource{
			AccountID: "valid",
			Directory: domain.LibraryDirectory{ID: "visible-root"},
		}), nil
	})

	page, err := svc.Catalog(ctx, CatalogFilter{Page: 1, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Actors) != 2 {
		t.Fatalf("catalog = %+v", page)
	}
	byName := make(map[string]Summary, len(page.Actors))
	for _, item := range page.Actors {
		byName[item.Name] = item
	}
	if _, ok := byName["Hidden"]; ok {
		t.Fatalf("hidden actor listed: %+v", page.Actors)
	}
	if byName["Visible"].MovieCount != 1 || byName["Shared"].MovieCount != 1 {
		t.Fatalf("counts = %+v", page.Actors)
	}

	if _, err := svc.Detail(ctx, pidOf(t, db, hiddenActor.ID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hidden detail err = %v, want ErrNotFound", err)
	}
	detail, err := svc.Detail(ctx, pidOf(t, db, sharedActor.ID))
	if err != nil {
		t.Fatal(err)
	}
	if detail.MovieCount != 1 {
		t.Fatalf("shared detail count = %d, want 1", detail.MovieCount)
	}
}

func TestCatalogPagesInSQL(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("PAGE-001").SaveX(ctx)
	var created []*ent.Actor
	for _, name := range []string{"c", "a", "b"} {
		created = append(created, db.Actor.Create().SetProvider("p").SetSourceID(name).SetName(name).AddMovieIDs(m.ID).SaveX(ctx))
	}
	link(t, db, created...)

	svc := New(db, nil, "", nil)
	first, err := svc.Catalog(ctx, CatalogFilter{Page: 1, Limit: 2})
	if err != nil || first.Total != 3 || first.Limit != 2 || len(first.Actors) != 2 || first.Actors[0].Name != "a" || first.Actors[1].Name != "b" {
		t.Fatalf("page 1 = %+v, %v", first, err)
	}
	second, err := svc.Catalog(ctx, CatalogFilter{Page: 2, Limit: 2})
	if err != nil || second.Limit != 2 || len(second.Actors) != 1 || second.Actors[0].Name != "c" {
		t.Fatalf("page 2 = %+v, %v", second, err)
	}
}

func TestCatalogSortsByLibraryMovieCount(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m1 := db.Movie.Create().SetCode("SORT-001").SaveX(ctx)
	m2 := db.Movie.Create().SetCode("SORT-002").SaveX(ctx)
	m3 := db.Movie.Create().SetCode("SORT-003").SaveX(ctx)
	alpha := db.Actor.Create().SetProvider("p").SetSourceID("alpha").SetName("Alpha").AddMovieIDs(m1.ID).SaveX(ctx)
	bravo := db.Actor.Create().SetProvider("p").SetSourceID("bravo").SetName("Bravo").AddMovieIDs(m1.ID, m2.ID).SaveX(ctx)
	charlie := db.Actor.Create().SetProvider("p").SetSourceID("charlie").SetName("Charlie").AddMovieIDs(m1.ID, m2.ID).SaveX(ctx)
	deltaA := db.Actor.Create().SetProvider("p").SetSourceID("delta-a").SetName("Delta").AddMovieIDs(m1.ID).SaveX(ctx)
	deltaB := db.Actor.Create().SetProvider("q").SetSourceID("delta-b").SetName("Delta").AddMovieIDs(m1.ID).SaveX(ctx)
	link(t, db, alpha, bravo, charlie, deltaA, deltaB)
	male := db.Actor.Create().SetProvider("p").SetSourceID("male").SetName("Male Actor").SetGender(actor.GenderMale).AddMovieIDs(m1.ID, m2.ID, m3.ID).SaveX(ctx)
	link(t, db, male)
	// A male actor on Alpha's profile must not contribute to Alpha's count.
	db.Actor.UpdateOneID(male.ID).SetProfileID(pidOf(t, db, alpha.ID)).ExecX(ctx)

	svc := New(db, nil, "", nil)
	first, err := svc.Catalog(ctx, CatalogFilter{Sort: CatalogSortMovieCount, Page: 1, Limit: 2})
	if err != nil || first.Total != 4 || len(first.Actors) != 2 ||
		first.Actors[0].Name != "Bravo" || first.Actors[1].Name != "Charlie" {
		t.Fatalf("page 1 = %+v, %v", first, err)
	}
	if first.Actors[0].MovieCount != 2 || first.Actors[1].MovieCount != 2 {
		t.Fatalf("page 1 counts = %+v", first.Actors)
	}
	second, err := svc.Catalog(ctx, CatalogFilter{Sort: CatalogSortMovieCount, Page: 2, Limit: 2})
	if err != nil || len(second.Actors) != 2 ||
		second.Actors[0].Name != "Alpha" || second.Actors[1].Name != "Delta" ||
		second.Actors[0].MovieCount != 1 || second.Actors[1].MovieCount != 1 {
		t.Fatalf("page 2 = %+v, %v", second, err)
	}

	// Sorting combines with the name query and follow filter.
	for _, actorID := range []int{alpha.ID, bravo.ID, charlie.ID} {
		db.Subscription.Create().SetKind(subscription.KindActor).
			SetTargetID(strconv.Itoa(pidOf(t, db, actorID))).ExecX(ctx)
	}
	following := true
	filtered, err := svc.Catalog(ctx, CatalogFilter{
		Query: "a", Following: &following, Sort: CatalogSortMovieCount, Page: 1, Limit: 10,
	})
	if err != nil || filtered.Total != 3 || len(filtered.Actors) != 3 ||
		filtered.Actors[0].Name != "Bravo" || filtered.Actors[1].Name != "Charlie" ||
		filtered.Actors[2].Name != "Alpha" {
		t.Fatalf("filtered sorted catalog = %+v, %v", filtered, err)
	}
}

func TestCatalogSortsByScopedMovieCount(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	vis1 := db.Movie.Create().SetCode("SCOPE-SORT-1").SaveX(ctx)
	vis2 := db.Movie.Create().SetCode("SCOPE-SORT-2").SaveX(ctx)
	hid1 := db.Movie.Create().SetCode("SCOPE-SORT-3").SaveX(ctx)
	hid2 := db.Movie.Create().SetCode("SCOPE-SORT-4").SaveX(ctx)
	fast := db.Actor.Create().SetProvider("p").SetSourceID("fast").SetName("Fast").AddMovieIDs(vis1.ID, vis2.ID).SaveX(ctx)
	slow := db.Actor.Create().SetProvider("p").SetSourceID("slow").SetName("Slow").AddMovieIDs(vis1.ID, hid1.ID, hid2.ID).SaveX(ctx)
	link(t, db, fast, slow)
	for i, m := range []*ent.Movie{vis1, vis2} {
		db.File.Create().SetFileID("visible-" + strconv.Itoa(i)).SetName(m.Code + ".mp4").SetSize(1).
			SetAccountID("valid").SetRootID("visible-root").SetMovieID(m.ID).ExecX(ctx)
	}
	for i, m := range []*ent.Movie{hid1, hid2} {
		db.File.Create().SetFileID("hidden-" + strconv.Itoa(i)).SetName(m.Code + ".mp4").SetSize(1).
			SetAccountID("invalid").SetRootID("hidden-root").SetMovieID(m.ID).ExecX(ctx)
	}

	svc := New(db, nil, "", nil)
	svc.SetFileScope(func(context.Context) (predicate.File, error) {
		return database.LibraryFiles(domain.LibrarySource{
			AccountID: "valid",
			Directory: domain.LibraryDirectory{ID: "visible-root"},
		}), nil
	})
	page, err := svc.Catalog(ctx, CatalogFilter{Sort: CatalogSortMovieCount, Page: 1, Limit: 10})
	if err != nil || page.Total != 2 || len(page.Actors) != 2 ||
		page.Actors[0].Name != "Fast" || page.Actors[0].MovieCount != 2 ||
		page.Actors[1].Name != "Slow" || page.Actors[1].MovieCount != 1 {
		t.Fatalf("scoped sorted catalog = %+v, %v", page, err)
	}
}

func TestCatalogFiltersFollowing(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("FOLLOW-001").SaveX(ctx)
	followedActor := db.Actor.Create().SetProvider("p").SetSourceID("a").SetName("Followed").AddMovieIDs(m.ID).SaveX(ctx)
	otherActor := db.Actor.Create().SetProvider("p").SetSourceID("b").SetName("Other").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, followedActor, otherActor)
	profileID := pidOf(t, db, followedActor.ID)
	db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID(strconv.Itoa(profileID)).SaveX(ctx)

	svc := New(db, nil, "", nil)
	following := true
	page, err := svc.Catalog(ctx, CatalogFilter{Following: &following, Page: 1, Limit: 10})
	if err != nil || page.Total != 1 || len(page.Actors) != 1 || page.Actors[0].Name != "Followed" {
		t.Fatalf("following catalog = %+v, %v", page, err)
	}

	notFollowing := false
	page, err = svc.Catalog(ctx, CatalogFilter{Following: &notFollowing, Page: 1, Limit: 10})
	if err != nil || page.Total != 1 || len(page.Actors) != 1 || page.Actors[0].Name != "Other" {
		t.Fatalf("unfollowed catalog = %+v, %v", page, err)
	}

	page, err = svc.Catalog(ctx, CatalogFilter{Page: 1, Limit: 10})
	if err != nil || page.Total != 2 {
		t.Fatalf("all catalog = %+v, %v", page, err)
	}
}

func TestCatalogFollowingWithoutSubscriptions(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("FOLLOW-EMPTY").SaveX(ctx)
	a := db.Actor.Create().SetProvider("p").SetSourceID("a").SetName("Only").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, a)

	following := true
	page, err := New(db, nil, "", nil).Catalog(ctx, CatalogFilter{Following: &following, Page: 1, Limit: 10})
	if err != nil || page.Total != 0 || len(page.Actors) != 0 || page.Limit != 10 {
		t.Fatalf("following catalog = %+v, %v", page, err)
	}
}

func TestCatalogFollowingResolvesLegacySubscriptions(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("LEGACY-001").SaveX(ctx)
	sourceActor := db.Actor.Create().SetProvider("javdb").SetSourceID("legacy-source").SetName("Legacy Source").AddMovieIDs(m.ID).SaveX(ctx)
	fanzaActor := db.Actor.Create().SetProvider("fanza").SetSourceID("1044864").SetName("Legacy Fanza").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, sourceActor, fanzaActor)
	db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("legacy-source").SaveX(ctx)
	db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID("old-fanza-key").SetFanzaID("1044864").SaveX(ctx)

	following := true
	page, err := New(db, nil, "", nil).Catalog(ctx, CatalogFilter{Following: &following, Page: 1, Limit: 10})
	if err != nil || page.Total != 2 {
		t.Fatalf("legacy following catalog = %+v, %v", page, err)
	}
	names := make(map[string]bool, len(page.Actors))
	for _, actor := range page.Actors {
		names[actor.Name] = true
	}
	if !names["Legacy Source"] || !names["Legacy Fanza"] {
		t.Fatalf("legacy follows = %+v", page.Actors)
	}
}

func TestCatalogFollowingPrefersProfileTargetOverSourceCollision(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("COLLIDE-001").SaveX(ctx)
	followedActor := db.Actor.Create().SetProvider("javdb").SetSourceID("followed").SetName("Followed").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, followedActor)
	profileID := pidOf(t, db, followedActor.ID)
	// An unrelated provider actor whose id collides with the profile key.
	collision := db.Actor.Create().SetProvider("fanza").SetSourceID(strconv.Itoa(profileID)).SetName("Collision").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, collision)
	db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID(strconv.Itoa(profileID)).SaveX(ctx)

	following := true
	page, err := New(db, nil, "", nil).Catalog(ctx, CatalogFilter{Following: &following, Page: 1, Limit: 10})
	if err != nil || page.Total != 1 || len(page.Actors) != 1 || page.Actors[0].Name != "Followed" {
		t.Fatalf("collision follow = %+v, %v", page, err)
	}
}

func TestCatalogFollowingUsesProfileAfterUnmatchedProviderID(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("REMOTE-001").SaveX(ctx)
	actor := db.Actor.Create().SetProvider("javdb").SetSourceID("remote-source").SetName("Remote Follow").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, actor)
	profileID := pidOf(t, db, actor.ID)
	// The monitor can persist a remotely resolved id with no local Actor row.
	db.Subscription.Create().
		SetKind(subscription.KindActor).
		SetTargetID(strconv.Itoa(profileID)).
		SetFanzaID("remote-fanza-id").
		SaveX(ctx)

	following := true
	page, err := New(db, nil, "", nil).Catalog(ctx, CatalogFilter{Following: &following, Page: 1, Limit: 10})
	if err != nil || page.Total != 1 || len(page.Actors) != 1 || page.Actors[0].Name != "Remote Follow" {
		t.Fatalf("remote provider follow = %+v, %v", page, err)
	}
}

// The worker stores gfriends portraits once; they are avatars, not gallery
// images, so the detail image count stays at zero.
func TestPersistGFriendsPortraitsOnce(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a1 := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("七ツ森 りり").SaveX(ctx)
	a2 := db.Actor.Create().SetProvider("duga").SetSourceID("x2").SetName("七ツ森りり").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a1, a2).SaveX(ctx)
	link(t, db, a1, a2)

	gfDir := t.TempDir()
	tree := `{"Content":{"S":{"七ツ森りり.jpg":"a.jpg","七ツ森 りり.jpg":"b.jpg"}}}`
	if err := os.WriteFile(filepath.Join(gfDir, "gfriends_tree.json"), []byte(tree), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := New(db, gfriends.New(gfDir, nil), "", nil)
	pid := pidOf(t, db, a1.ID)

	names, err := svc.profileNames(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := svc.seedGfriendsImages(ctx, pid, names); err != nil {
			t.Fatal(err)
		}
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Aliases) != 1 || detail.Aliases[0] != "七ツ森りり" {
		t.Fatalf("aliases must exclude the display name, got %+v", detail.Aliases)
	}
	if len(detail.Names) != 2 || detail.ImageCount != 0 {
		t.Fatalf("names %v, images %d", detail.Names, detail.ImageCount)
	}
	images := db.ActorImage.Query().AllX(ctx)
	if len(images) != 2 {
		t.Fatalf("images duplicated on repeat persist: %d", len(images))
	}
	for _, image := range images {
		if image.Provider != "gfriends" || image.Role != "portrait" {
			t.Fatalf("gfriends portrait row = %+v", image)
		}
	}
	if _, err := svc.Detail(ctx, pid+100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown profile: %v", err)
	}
	// With portraits already stored the seed must skip the gfriends index
	// entirely; a nil client would panic if it looked them up again.
	svc.gfriends = nil
	if err := svc.seedGfriendsImages(ctx, pid, names); err != nil {
		t.Fatalf("seed with stored portraits = %v", err)
	}
}

type countingProvider struct {
	calls    int
	err      error
	errs     []error
	notFound bool
	name     string
}

func (p *countingProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "avactress"
}

func (p *countingProvider) Lookup(context.Context, string) (*Profile, error) {
	p.calls++
	if i := p.calls - 1; i < len(p.errs) {
		return nil, p.errs[i]
	}
	if p.notFound {
		return nil, ErrProviderNotFound
	}
	if p.err != nil {
		return nil, p.err
	}
	return &Profile{Birthday: "2000-01-01"}, nil
}

// A profile whose only alias duplicates its display name must still return an
// empty alias array; nil would serialize as JSON null and break the detail page.
func TestDetailReturnsEmptyAliasesForDuplicateName(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("fanza").SetSourceID("x1").SetName("Himari").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	detail, err := New(db, nil, "", nil).Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Aliases == nil || len(detail.Aliases) != 0 {
		t.Fatalf("aliases = %#v, want non-nil empty slice", detail.Aliases)
	}
}

func TestDetailHidesRetiredSourcesAndGallery(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	db.Actor.Create().SetProvider("avwikidb").SetSourceID("1044864").SetName("瀬戸環奈").
		SetProfileID(pid).SaveX(ctx)
	db.ActorProfile.UpdateOneID(pid).
		SetSourceURL("https://www.av-league.com/actress/1.html").
		SetSourceUrls(map[string]string{
			"av-league":  "https://www.av-league.com/actress/1.html",
			"avwikidb":   "https://avwikidb.com/actor/1044864/",
			"minnano-av": "https://www.minnano-av.com/actress2.html",
		}).ExecX(ctx)
	db.ActorImage.Create().SetActorID(pid).
		SetURL("https://www.av-league.com/image/cap.jpg").
		SetProvider("av-league").SetRole("gallery").SetPosition(0).SaveX(ctx)
	db.ActorImage.Create().SetActorID(pid).
		SetURL("https://img.example/avwikidb.jpg").
		SetProvider("avwikidb").SetRole("gallery").SetPosition(1).SaveX(ctx)

	svc := New(db, nil, "", nil, &fixedProvider{name: "minnano-av"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: false},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SourceURL != "" {
		t.Fatalf("source url = %q, want retired URL hidden", detail.SourceURL)
	}
	want := []SourceLink{{Provider: "minnano-av", URL: "https://www.minnano-av.com/actress2.html"}}
	if !slices.Equal(detail.SourceLinks, want) {
		t.Fatalf("source links = %v, want %v", detail.SourceLinks, want)
	}
	for _, source := range detail.Sources {
		if retiredActorSourceProviders[source.Provider] {
			t.Fatalf("retired source badge exposed: %+v", source)
		}
	}
	if detail.ImageCount != 0 {
		t.Fatalf("image count = %d, want retired galleries hidden", detail.ImageCount)
	}
	if _, err := svc.FetchImage(ctx, pid, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retired gallery image err = %v, want ErrNotFound", err)
	}

	db.ActorProfile.UpdateOneID(pid).
		SetSourceURL("https://www.av-league.com/actress/1.html").
		SetSourceUrls(map[string]string{
			"av-league": "https://www.av-league.com/actress/1.html",
			"avwikidb":  "https://avwikidb.com/actor/1044864/",
		}).
		ExecX(ctx)
	detail, err = svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SourceURL != "" || len(detail.SourceLinks) != 0 {
		t.Fatalf("retired-only profile exposes source = %q / %v", detail.SourceURL, detail.SourceLinks)
	}
}

// The detail page reads stored data only; it never waits on a provider.
func TestDetailDoesNotCallProviders(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	provider := &countingProvider{}
	svc := New(db, nil, "", nil, provider)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{{ID: "avactress", Enabled: true}, {ID: "minnano-av", Enabled: false}, {ID: "gfriends", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.Enriching || detail.Enriched || provider.calls != 0 {
		t.Fatalf("detail enriching=%v enriched=%v provider calls=%d", detail.Enriching, detail.Enriched, provider.calls)
	}
}

// A finished lookup (found or not) is recorded in enriched_at and never
// repeated; a transient error leaves it unset so the next round retries.
func TestEnrichPendingRecordsAttempts(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	provider := &countingProvider{name: "minnano-av", err: errors.New("timeout")}
	svc := New(db, nil, "", nil, provider)
	// gfriends is switched off so the test never reaches its remote index.
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{{ID: "avactress", Enabled: false}, {ID: "minnano-av", Enabled: true}, {ID: "gfriends", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if db.ActorProfile.GetX(ctx, pid).EnrichedAt != nil {
		t.Fatal("transient error marked the profile enriched")
	}
	provider.err = nil
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if p := db.ActorProfile.GetX(ctx, pid); p.EnrichedAt == nil || deref(p.Birthday) != "2000-01-01" {
		t.Fatalf("retry after error: enriched=%v birthday=%q", p.EnrichedAt != nil, deref(p.Birthday))
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.calls)
	}
}

// A profile whose remaining provider was switched off only needs the completion
// mark, and must not stay "enriching" forever.
func TestEnrichPendingCompletesProfilesWhenTheirProviderIsDisabled(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	db.ActorProfile.UpdateOneID(pid).SetEnrichedProviders("minnano-av").ExecX(ctx)

	other := &countingProvider{name: "minnano-av", notFound: true}
	svc := New(db, nil, "", nil, other)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{{ID: "avactress", Enabled: false}, {ID: "minnano-av", Enabled: true}, {ID: "gfriends", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if db.ActorProfile.GetX(ctx, pid).EnrichedAt == nil {
		t.Fatal("a profile with no enabled provider left was not completed")
	}
	if other.calls != 0 {
		t.Fatalf("provider calls = %d, want 0", other.calls)
	}
}

func TestEnrichPendingMarksNotFound(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("Unlisted").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-404").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	provider := &countingProvider{name: "minnano-av", notFound: true}
	svc := New(db, nil, "", nil, provider)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{{ID: "avactress", Enabled: false}, {ID: "minnano-av", Enabled: true}, {ID: "gfriends", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if db.ActorProfile.GetX(ctx, pid).EnrichedAt == nil {
		t.Fatal("not-found did not mark the profile enriched")
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
}

// The worker round handles followed profiles first and never more than one
// batch.
func TestPendingProfileIDsFollowsFirstAndCapsBatch(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("PENDING-001").SaveX(ctx)
	var followed int
	for i := range 22 {
		profile := db.ActorProfile.Create().SetMatchKey("pending-" + strconv.Itoa(i)).
			SetName("Pending " + strconv.Itoa(i)).SaveX(ctx)
		db.Actor.Create().SetProvider("p").SetSourceID(strconv.Itoa(i)).SetName(profile.Name).
			SetProfileID(profile.ID).AddMovieIDs(m.ID).SaveX(ctx)
		followed = profile.ID
	}
	enriched := db.ActorProfile.Query().Where(actorprofile.MatchKeyEQ("pending-0")).OnlyIDX(ctx)
	db.ActorProfile.UpdateOneID(enriched).SetEnrichedProviders("minnano-av").SetEnrichedAt(time.Now()).ExecX(ctx)
	db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID(strconv.Itoa(followed)).SaveX(ctx)

	svc := New(db, nil, "", nil, &countingProvider{name: "minnano-av"})
	ids, err := svc.pendingProfileIDs(ctx, []int{followed})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != enrichBatchSize || ids[0] != followed {
		t.Fatalf("pending ids = %v, want followed %d first and %d entries", ids, followed, enrichBatchSize)
	}
	if slices.Contains(ids, enriched) {
		t.Fatal("an enriched profile was selected")
	}
}

// A permanently failing head of the queue must not starve later profiles: the
// next round continues after the previous batch and wraps around.
func TestPendingProfileIDsRotatesQueue(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("PENDING-ROTATE").SaveX(ctx)
	ids := make([]int, 0, 22)
	for i := range 22 {
		profile := db.ActorProfile.Create().SetMatchKey("rotate-" + strconv.Itoa(i)).
			SetName("Rotate " + strconv.Itoa(i)).SaveX(ctx)
		db.Actor.Create().SetProvider("p").SetSourceID("r" + strconv.Itoa(i)).SetName(profile.Name).
			SetProfileID(profile.ID).AddMovieIDs(m.ID).SaveX(ctx)
		ids = append(ids, profile.ID)
	}

	svc := New(db, nil, "", nil, &countingProvider{name: "minnano-av"})
	first, err := svc.pendingProfileIDs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.pendingProfileIDs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != enrichBatchSize || len(second) != enrichBatchSize {
		t.Fatalf("batch sizes = %d/%d", len(first), len(second))
	}
	if first[0] != ids[0] || second[0] != ids[enrichBatchSize] {
		t.Fatalf("batches start at %d/%d, want %d/%d", first[0], second[0], ids[0], ids[enrichBatchSize])
	}
	seen := make(map[int]bool)
	for _, id := range append(first, second...) {
		seen[id] = true
	}
	if len(seen) != len(ids) {
		t.Fatalf("two rounds covered %d/%d profiles", len(seen), len(ids))
	}
}

// Followed profiles start the batch but must not eat it: the rest of the window
// still fills to a full batch, and the next round moves past the followed ones
// until the cycle wraps.
func TestPendingProfileIDsFollowedDoesNotRepeat(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("PENDING-FOLLOW").SaveX(ctx)
	all := make([]int, 0, 50)
	for i := range 50 {
		profile := db.ActorProfile.Create().SetMatchKey("follow-" + strconv.Itoa(i)).
			SetName("Follow " + strconv.Itoa(i)).SaveX(ctx)
		db.Actor.Create().SetProvider("p").SetSourceID("f" + strconv.Itoa(i)).SetName(profile.Name).
			SetProfileID(profile.ID).AddMovieIDs(m.ID).SaveX(ctx)
		all = append(all, profile.ID)
	}
	followed := all[:3]

	svc := New(db, nil, "", nil, &countingProvider{name: "minnano-av"})
	first, err := svc.pendingProfileIDs(ctx, followed)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != enrichBatchSize || !slices.Equal(first[:3], followed) {
		t.Fatalf("first batch = %v, want the followed profiles first and %d entries", first, enrichBatchSize)
	}
	second, err := svc.pendingProfileIDs(ctx, followed)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != enrichBatchSize {
		t.Fatalf("second batch size = %d, want %d", len(second), enrichBatchSize)
	}
	for _, id := range followed {
		if slices.Contains(second, id) {
			t.Fatalf("second batch repeated followed profile %d: %v", id, second)
		}
	}
}

// A profile whose actors have no movies is not in the catalog and is not
// enriched.
func TestPendingProfileIDsRequiresMovieActors(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("PENDING-002").SaveX(ctx)
	withoutMovie := db.ActorProfile.Create().SetMatchKey("no-movie").SetName("No Movie").SaveX(ctx)
	db.Actor.Create().SetProvider("p").SetSourceID("n1").SetName("No Movie").SetProfileID(withoutMovie.ID).SaveX(ctx)
	withMovie := db.ActorProfile.Create().SetMatchKey("with-movie").SetName("With Movie").SaveX(ctx)
	db.Actor.Create().SetProvider("p").SetSourceID("n2").SetName("With Movie").SetProfileID(withMovie.ID).AddMovieIDs(m.ID).SaveX(ctx)

	svc := New(db, nil, "", nil, &countingProvider{name: "minnano-av"})
	ids, err := svc.pendingProfileIDs(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []int{withMovie.ID}) {
		t.Fatalf("pending ids = %v, want [%d]", ids, withMovie.ID)
	}
}

// A slow lookup on one profile must not block another profile, even when the
// old 64-shard scheme would have placed both in the same shard.
func TestClaimEnrichmentOnlyBlocksTheSameProfile(t *testing.T) {
	svc := New(nil, nil, "", nil)
	release := svc.claimEnrichment(1)
	if release == nil {
		t.Fatal("first claim of profile 1 failed")
	}
	if svc.claimEnrichment(1) != nil {
		t.Fatal("profile 1 was claimed twice")
	}
	// 1 and 65 shared a shard under the old pid%64 lock.
	releaseOther := svc.claimEnrichment(65)
	if releaseOther == nil {
		t.Fatal("profile 65 was blocked by profile 1")
	}
	releaseOther()
	release()
	releaseAgain := svc.claimEnrichment(1)
	if releaseAgain == nil {
		t.Fatal("released profile 1 could not be claimed again")
	}
	releaseAgain()
}

// Merging folds the Latin profile into the CJK one and deletes it; the Latin
// name scraped later for another movie joins the merged profile via its alias.
func TestMergeMovieCrossLanguageAndLaterLatinActor(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m1 := db.Movie.Create().SetCode("MERGE-001").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("j1").SetName("瀬戸環奈").
		SetGender(actor.GenderFemale).AddMovieIDs(m1.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("javdatabase").SetSourceID("e1").SetName("Kanna Seto").
		SetGender(actor.GenderFemale).AddMovieIDs(m1.ID).SaveX(ctx)
	link(t, db, ja, en)
	enProfile := pidOf(t, db, en.ID)

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m1.ID, nil); err != nil || n != 1 {
		t.Fatalf("merged=%d, err=%v", n, err)
	}
	canonical := pidOf(t, db, ja.ID)
	if pidOf(t, db, en.ID) != canonical {
		t.Fatal("Latin actor not moved to the canonical profile")
	}
	if db.ActorProfile.Query().Where(actorprofile.ID(enProfile)).ExistX(ctx) {
		t.Fatal("merged profile was not deleted")
	}
	if _, err := svc.Detail(ctx, enProfile); !errors.Is(err, ErrNotFound) {
		t.Fatalf("merged profile page: %v", err)
	}
	if n, err := svc.MergeMovieCrossLanguage(ctx, m1.ID, nil); err != nil || n != 0 {
		t.Fatalf("repeat merge=%d, err=%v", n, err)
	}

	m2 := db.Movie.Create().SetCode("MERGE-002").SaveX(ctx)
	later := db.Actor.Create().SetProvider("duga").SetSourceID("e2").SetName("Kanna Seto").AddMovieIDs(m2.ID).SaveX(ctx)
	link(t, db, later)
	if pidOf(t, db, later.ID) != canonical {
		t.Fatal("later Latin actor did not join the merged profile")
	}
	page, err := svc.Catalog(ctx, CatalogFilter{Query: "kanna", Page: 1, Limit: 10})
	if err != nil || len(page.Actors) != 1 || page.Actors[0].MovieCount != 2 || page.Actors[0].Name != "瀬戸環奈" {
		t.Fatalf("catalog = %+v, %v", page, err)
	}
}

// A known male performer is never linked to a profile, so a Latin-named male
// performer can never be treated as the other-language profile of an actress.
func TestMergeMovieCrossLanguageSkipsMaleWithoutConfirmedCast(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-010").SaveX(ctx)
	actress := db.Actor.Create().SetProvider("fanza").SetSourceID("j10").SetName("瀬戸環奈").
		SetGender(actor.GenderFemale).AddMovieIDs(m.ID).SaveX(ctx)
	male := db.Actor.Create().SetProvider("javdb").SetSourceID("e10").SetName("John Doe").
		SetGender(actor.GenderMale).AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, actress, male)
	if pidOf(t, db, male.ID) != 0 {
		t.Fatal("male performer was linked to a profile")
	}
	// Simulate a profile created before male rows were excluded.
	maleProfile := db.ActorProfile.Create().SetMatchKey("johndoe").SetName("John Doe").SaveX(ctx).ID
	male.Update().SetProfileID(maleProfile).ExecX(ctx)

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m.ID, nil); err != nil || n != 0 {
		t.Fatalf("merged=%d, err=%v", n, err)
	}
	if pidOf(t, db, male.ID) == pidOf(t, db, actress.ID) ||
		!db.ActorProfile.Query().Where(actorprofile.ID(maleProfile)).ExistX(ctx) {
		t.Fatal("male performer was merged into the actress profile")
	}
}

func TestMergeMovieCrossLanguageRequiresExplicitFemaleWithoutConfirmedCast(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ja, en    actor.Gender
		wantMerge int
	}{
		{"unknown genders", actor.GenderUnknown, actor.GenderUnknown, 0},
		{"unknown Japanese side", actor.GenderUnknown, actor.GenderFemale, 0},
		{"unknown Latin side", actor.GenderFemale, actor.GenderUnknown, 0},
		{"known male Latin side", actor.GenderFemale, actor.GenderMale, 0},
		{"both explicit female", actor.GenderFemale, actor.GenderFemale, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := openDB(t)
			m := db.Movie.Create().SetCode("MERGE-020").SaveX(ctx)
			ja := db.Actor.Create().SetProvider("fanza").SetSourceID("j20").SetName("瀬戸環奈").
				SetGender(tc.ja).AddMovieIDs(m.ID).SaveX(ctx)
			en := db.Actor.Create().SetProvider("javdatabase").SetSourceID("e20").SetName("Kanna Seto").
				SetGender(tc.en).AddMovieIDs(m.ID).SaveX(ctx)
			link(t, db, ja, en)
			if tc.en == actor.GenderMale && pidOf(t, db, en.ID) == 0 {
				// Male rows are not linked now; keep a legacy profile so the
				// merge guard is exercised.
				p := db.ActorProfile.Create().SetMatchKey("kannaseto").SetName("Kanna Seto").SaveX(ctx)
				en.Update().SetProfileID(p.ID).ExecX(ctx)
			}
			if pidOf(t, db, ja.ID) == pidOf(t, db, en.ID) {
				t.Fatal("fixture did not create separate profiles")
			}
			svc := New(db, nil, "", nil)
			merged, err := svc.MergeMovieCrossLanguage(ctx, m.ID, nil)
			if err != nil || merged != tc.wantMerge {
				t.Fatalf("merged=%d err=%v, want %d", merged, err, tc.wantMerge)
			}
			if same := pidOf(t, db, ja.ID) == pidOf(t, db, en.ID); same != (tc.wantMerge == 1) {
				t.Fatalf("profiles merged=%v, want %d", same, tc.wantMerge)
			}
		})
	}
}

func TestMergeMovieCrossLanguageSkipsProfileWithKnownMaleRow(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-021").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("j21").SetName("瀬戸環奈").
		SetGender(actor.GenderFemale).AddMovieIDs(m.ID).SaveX(ctx)
	male := db.Actor.Create().SetProvider("javdb").SetSourceID("e21").SetName("Kanna Seto").
		SetGender(actor.GenderMale).AddMovieIDs(m.ID).SaveX(ctx)
	unknown := db.Actor.Create().SetProvider("javdatabase").SetSourceID("e22").SetName("Kanna Seto").
		SetGender(actor.GenderUnknown).AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, ja, male, unknown)
	unknownProfile := pidOf(t, db, unknown.ID)
	if unknownProfile == 0 || pidOf(t, db, ja.ID) == unknownProfile {
		t.Fatalf("fixture profiles: ja=%d unknown=%d", pidOf(t, db, ja.ID), unknownProfile)
	}
	// Simulate a profile created before male rows were excluded.
	male.Update().SetProfileID(unknownProfile).ExecX(ctx)
	if pidOf(t, db, male.ID) != pidOf(t, db, unknown.ID) || pidOf(t, db, ja.ID) == pidOf(t, db, male.ID) {
		t.Fatalf("fixture profiles: ja=%d male=%d unknown=%d", pidOf(t, db, ja.ID), pidOf(t, db, male.ID), pidOf(t, db, unknown.ID))
	}
	svc := New(db, nil, "", nil)
	if merged, err := svc.MergeMovieCrossLanguage(ctx, m.ID, []string{"瀬戸環奈"}); err != nil || merged != 0 {
		t.Fatalf("merged=%d err=%v, want 0 for a profile with a known-male row", merged, err)
	}
	if pidOf(t, db, ja.ID) == pidOf(t, db, male.ID) {
		t.Fatal("known-male profile was merged into the actress profile")
	}
}

func TestMergeMovieCrossLanguageSkipsMultiCast(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-002").SaveX(ctx)
	var cast []*ent.Actor
	for _, a := range [][2]string{{"a", "瀬戸環奈"}, {"b", "奥田咲"}, {"c", "Kanna Seto"}, {"d", "Saki Okuda"}} {
		cast = append(cast, db.Actor.Create().SetProvider("p").SetSourceID(a[0]).SetName(a[1]).AddMovieIDs(m.ID).SaveX(ctx))
	}
	link(t, db, cast...)

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m.ID, nil); err != nil || n != 0 {
		t.Fatalf("merged=%d, err=%v; want 0 for an ambiguous multi-cast", n, err)
	}
	if n := db.ActorProfile.Query().CountX(ctx); n != 4 {
		t.Fatalf("profiles = %d, want 4", n)
	}
}

// A confirmed actress list lets the merge ignore other CJK cast members, so a
// single Japanese actress still meets her Latin alias.
func TestMergeMovieCrossLanguageUsesConfirmedFemaleCast(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-003").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("j1").SetName("松永さな").AddMovieIDs(m.ID).SaveX(ctx)
	male := db.Actor.Create().SetProvider("fanza").SetSourceID("m1").SetName("黒人").AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("r18dev").SetSourceID("e1").SetName("Sana Matsunaga").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, ja, male, en)

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m.ID, []string{"松永さな"}); err != nil || n != 1 {
		t.Fatalf("merged=%d, err=%v", n, err)
	}
	if pidOf(t, db, en.ID) != pidOf(t, db, ja.ID) {
		t.Fatal("Latin actor did not join the confirmed actress profile")
	}
	if pidOf(t, db, male.ID) == pidOf(t, db, ja.ID) {
		t.Fatal("other cast member was merged into the actress profile")
	}
}

// Two confirmed actresses are ambiguous even when only one Latin alias exists.
func TestMergeMovieCrossLanguageSkipsMultipleConfirmedActresses(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-004").SaveX(ctx)
	first := db.Actor.Create().SetProvider("avwho").SetSourceID("a").SetName("紗々原ゆり").AddMovieIDs(m.ID).SaveX(ctx)
	second := db.Actor.Create().SetProvider("avwho").SetSourceID("b").SetName("蒼いおり").AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("p").SetSourceID("e").SetName("Yuri Sasahara").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, first, second, en)

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m.ID, []string{"紗々原ゆり", "蒼いおり"}); err != nil || n != 0 {
		t.Fatalf("merged=%d, err=%v; want 0 for two confirmed actresses", n, err)
	}
}

// A known-male Latin co-star is not the confirmed actress and must not be
// folded into her profile.
func TestMergeMovieCrossLanguageSkipsKnownMaleLatinActor(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-007").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("j1").SetName("松永さな").AddMovieIDs(m.ID).SaveX(ctx)
	male := db.Actor.Create().SetProvider("fanza").SetSourceID("m1").SetName("John Doe").SetGender(actor.GenderMale).AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, ja, male)
	if pidOf(t, db, male.ID) == 0 {
		// Male rows are not linked now; keep a legacy profile so the merge
		// guard is exercised.
		p := db.ActorProfile.Create().SetMatchKey("johndoe").SetName("John Doe").SaveX(ctx)
		male.Update().SetProfileID(p.ID).ExecX(ctx)
	}

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m.ID, []string{"松永さな"}); err != nil || n != 0 {
		t.Fatalf("merged=%d, err=%v; want 0 for a known-male Latin co-star", n, err)
	}
	if pidOf(t, db, male.ID) == pidOf(t, db, ja.ID) {
		t.Fatal("known-male Latin co-star was merged into the actress profile")
	}
}

// A confirmed Latin-only name (e.g. miru) does not prove a CJK profile is the
// same person, so it must not trigger a merge.
func TestMergeMovieCrossLanguageSkipsLatinConfirmedName(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-005").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("j1").SetName("坂道みる").AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("p").SetSourceID("e1").SetName("miru").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, ja, en)

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m.ID, []string{"miru"}); err != nil || n != 0 {
		t.Fatalf("merged=%d, err=%v; want 0 for a Latin-only confirmed name", n, err)
	}
}

// Re-scraping may attach several actor rows to the same profile; they are not
// an ambiguous cast.
func TestMergeMovieCrossLanguageDeduplicatesSameProfileRows(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-006").SaveX(ctx)
	first := db.Actor.Create().SetProvider("fanza").SetSourceID("j1").SetName("松永さな").AddMovieIDs(m.ID).SaveX(ctx)
	second := db.Actor.Create().SetProvider("javdb").SetSourceID("j2").SetName("松永さな").AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("r18dev").SetSourceID("e1").SetName("Sana Matsunaga").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, first, second, en)
	if pidOf(t, db, first.ID) != pidOf(t, db, second.ID) {
		t.Fatal("same-name actors did not share a profile")
	}

	svc := New(db, nil, "", nil)
	if n, err := svc.MergeMovieCrossLanguage(ctx, m.ID, []string{"松永さな"}); err != nil || n != 1 {
		t.Fatalf("merged=%d, err=%v", n, err)
	}
	if pidOf(t, db, en.ID) != pidOf(t, db, first.ID) {
		t.Fatal("Latin actor did not join the actress profile")
	}
}

// A linked actor renamed by a later scrape keeps its profile and the new
// spelling becomes a searchable alias.
func TestLinkProfilesAliasesRenamedLinkedActor(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("RENAME-001").SaveX(ctx)
	a := db.Actor.Create().SetProvider("javdatabase").SetSourceID("e1").SetName("Kanna Seto").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	a = a.Update().SetName("Seto Kanna").SaveX(ctx)
	link(t, db, a)
	if pidOf(t, db, a.ID) != pid || db.ActorProfile.Query().CountX(ctx) != 1 {
		t.Fatal("rename moved the actor to another profile")
	}
	page, err := New(db, nil, "", nil).Catalog(ctx, CatalogFilter{Query: "seto kanna", Page: 1, Limit: 10})
	if err != nil || page.Total != 1 {
		t.Fatalf("new spelling not searchable: %+v, %v", page, err)
	}
}

func TestIdentityListsSpellingsAndProviderIDs(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a1 := db.Actor.Create().SetProvider("fanza").SetSourceID("1044864").SetName("河北彩花").SaveX(ctx)
	a2 := db.Actor.Create().SetProvider("javdb").SetSourceID("ZY5eq").SetName("河北 彩花").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a1, a2).SaveX(ctx)
	link(t, db, a1, a2)
	pid := pidOf(t, db, a1.ID)
	db.ActorAlias.Create().SetActorID(pid).SetAlias("河北彩伽").SetNormalized("河北彩伽").SaveX(ctx)

	identity, err := New(db, nil, "", nil).Identity(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if identity.SourceIDs["fanza"] != "1044864" || identity.SourceIDs["javdb"] != "ZY5eq" {
		t.Fatalf("provider ids: %#v", identity.SourceIDs)
	}
	if identity.Names[0] != identity.Name || !slices.Contains(identity.Names, "河北 彩花") || !slices.Contains(identity.Names, "河北彩伽") {
		t.Fatalf("spellings: %#v", identity)
	}
	if _, err := New(db, nil, "", nil).Identity(ctx, pid+100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing actor: %v", err)
	}
}

type fixedProvider struct {
	name    string
	profile *Profile
	calls   int
}

func (p *fixedProvider) Name() string { return p.name }

func (p *fixedProvider) Lookup(context.Context, string) (*Profile, error) {
	p.calls++
	return p.profile, nil
}

type aliasLookupProvider struct {
	name     string
	profiles map[string]*Profile
	calls    []string
}

func (p *aliasLookupProvider) Name() string { return p.name }

func (p *aliasLookupProvider) Lookup(_ context.Context, name string) (*Profile, error) {
	p.calls = append(p.calls, name)
	if profile, ok := p.profiles[name]; ok {
		return profile, nil
	}
	return nil, ErrProviderNotFound
}

func TestEnrichPendingConsultsNewProviderOnEnrichedProfile(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("fanza").SetSourceID("1044864").SetName("河北彩花").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	db.ActorProfile.UpdateOneID(pid).
		SetEnrichedProviders("avactress,av-league").
		SetEnrichedAt(time.Now()).ExecX(ctx)

	provider := &fixedProvider{name: "minnano-av", profile: &Profile{Name: "河北彩伽", Birthday: "1999-04-24"}}
	svc := New(db, nil, "", nil, provider)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: false},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.Enriching || detail.Enriched {
		t.Fatalf("profile missing a newly enabled provider: enriching=%v enriched=%v", detail.Enriching, detail.Enriched)
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
	p := db.ActorProfile.GetX(ctx, pid)
	if p.EnrichedAt == nil || !strings.Contains(p.EnrichedProviders, "minnano-av") || deref(p.Birthday) != "1999-04-24" {
		t.Fatalf("backfilled profile = providers:%q birthday:%q enriched:%v", p.EnrichedProviders, deref(p.Birthday), p.EnrichedAt != nil)
	}
	detail, err = svc.Detail(ctx, pid)
	if err != nil || detail.Enriching || !detail.Enriched {
		t.Fatalf("detail after backfill enriching=%v enriched=%v err=%v", detail.Enriching, detail.Enriched, err)
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls after completion = %d, want 1", provider.calls)
	}
}

func TestEnrichRetriesMissingProviderWithAliasFromOtherSource(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("fanza").SetSourceID("1044864").SetName("河北彩花").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	actress := &fixedProvider{name: "avactress", profile: &Profile{
		Name: "河北彩花", Aliases: []string{"河北彩伽"},
		SourceURL: "https://avactress.net/actress/1044864/",
	}}
	minnano := &aliasLookupProvider{name: "minnano-av", profiles: map[string]*Profile{
		"河北彩伽": {Name: "河北彩伽", Birthday: "1999-04-24", SourceURL: "https://www.minnano-av.com/actress2.html"},
	}}
	svc := New(db, nil, "", nil, actress, minnano)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.enrichProfile(ctx, pid, "河北彩花"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(minnano.calls, []string{"河北彩花", "河北彩伽"}) {
		t.Fatalf("minnano calls = %v, want the display name then the discovered alias", minnano.calls)
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Birthday != "1999-04-24" || detail.Enriching {
		t.Fatalf("detail = birthday:%q enriching:%v", detail.Birthday, detail.Enriching)
	}
}

// Every enabled provider is consulted once; their profiles merge field by
// field in provider order. Explicit avatars land as avatar rows and galleries
// as gallery rows, each keeping its own source.
func TestEnrichMergesProviderFields(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	league := &fixedProvider{name: "avactress", profile: &Profile{
		Name: "瀬戸環奈", Birthday: "2000-01-01", Height: 160, CupSize: "D",
		Measurements: "B:88 / W:58 / H:88",
		SourceURL:    "https://avactress.net/actress/1/", SourceID: "1",
		Images: []string{"https://img.example/league.jpg"},
	}}
	minnano := &fixedProvider{name: "minnano-av", profile: &Profile{
		Name: "瀬戸環奈", Birthday: "2001-02-03", BloodType: "A", Nationality: "東京都",
		Hobby: "映画鑑賞", DebutDate: "2019-07-01", Aliases: []string{"せと かんな"},
		SourceURL: "https://www.minnano-av.com/actress2.html", SourceID: "2",
		Avatar: "https://img.example/minnano-avatar.jpg",
	}}
	svc := New(db, nil, "", nil, league, minnano)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}

	if err := svc.enrichProfile(ctx, pid, "瀬戸環奈"); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if league.calls != 1 || minnano.calls != 1 {
		t.Fatalf("lookups = %d/%d, want 1/1", league.calls, minnano.calls)
	}
	if detail.Birthday != "2000-01-01" {
		t.Fatalf("birthday = %q, want the first provider's", detail.Birthday)
	}
	if detail.BloodType != "A" || detail.Nationality != "東京都" || detail.Hobby != "映画鑑賞" || detail.DebutDate != "2019-07-01" {
		t.Fatalf("merged bio = %+v", detail)
	}
	if detail.SourceURL != league.profile.SourceURL {
		t.Fatalf("source url = %q", detail.SourceURL)
	}
	if !slices.Contains(detail.Aliases, "せと かんな") {
		t.Fatalf("aliases = %v", detail.Aliases)
	}
	roles := make(map[string]string)
	for _, image := range db.ActorImage.Query().AllX(ctx) {
		roles[image.Provider+"/"+image.Role] = image.URL
	}
	want := map[string]string{
		"avactress/gallery": "https://img.example/league.jpg",
		"minnano-av/avatar": "https://img.example/minnano-avatar.jpg",
	}
	for key, url := range want {
		if roles[key] != url {
			t.Fatalf("image %s = %q, want %q (all: %v)", key, roles[key], url, roles)
		}
	}
	if _, ok := roles["minnano-av/gallery"]; ok {
		t.Fatalf("minnano has no gallery, got %v", roles)
	}
	if detail.ImageCount != 1 {
		t.Fatalf("gallery count = %d, want 1", detail.ImageCount)
	}
	wantLinks := []SourceLink{
		{Provider: "avactress", URL: league.profile.SourceURL},
		{Provider: "minnano-av", URL: minnano.profile.SourceURL},
	}
	if !slices.Equal(detail.SourceLinks, wantLinks) {
		t.Fatalf("source links = %v", detail.SourceLinks)
	}
}

type failingProvider struct{ name string }

func (p *failingProvider) Name() string { return p.name }

func (p *failingProvider) Lookup(context.Context, string) (*Profile, error) {
	return nil, errors.New("lookup failed")
}

// One provider failing must not discard another's successful profile; the
// attempt stays unmarked so the failed provider is retried later.
func TestEnrichKeepsSuccessfulProviderWhenAnotherFails(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	league := &fixedProvider{name: "avactress", profile: &Profile{Birthday: "2000-01-01"}}
	svc := New(db, nil, "", nil, league, &failingProvider{name: "minnano-av"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}

	if err := svc.enrichProfile(ctx, pid, "瀬戸環奈"); err == nil {
		t.Fatal("enrichProfile swallowed the provider error")
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Birthday != "2000-01-01" {
		t.Fatalf("birthday = %q, want the successful provider's", detail.Birthday)
	}
	if db.ActorProfile.GetX(ctx, pid).EnrichedAt != nil {
		t.Fatal("a failed provider must leave enriched_at unset")
	}
}

// The avatar falls back to an explicit provider avatar when gfriends has none,
// in provider order; gallery pictures never become the avatar.
func TestFetchAvatarUsesProviderAvatarWithoutGFriends(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte(r.URL.Path))
	}))
	t.Cleanup(server.Close)

	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("TEST-001").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	db.ActorImage.Create().SetActorID(pid).SetURL(server.URL + "/minnano-avatar.jpg").
		SetProvider("minnano-av").SetRole("avatar").SetPosition(1).SaveX(ctx)
	db.ActorImage.Create().SetActorID(pid).SetURL(server.URL + "/league-gallery.jpg").
		SetProvider("avactress").SetRole("gallery").SetPosition(0).SaveX(ctx)

	svc := New(db, nil, "", actorTestImageClient(server.Client()), &fixedProvider{name: "avactress"}, &fixedProvider{name: "minnano-av"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	// avactress has only a gallery row, so the minnano avatar is used.
	data, err := svc.FetchAvatar(ctx, pid, 0)
	if err != nil || string(data) != "/minnano-avatar.jpg" {
		t.Fatalf("avatar = %q, err = %v", data, err)
	}

}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

// gfriends portraits outrank explicit provider avatars, and neither enters the
// gallery.
func TestFetchAvatarPrefersGFriendsPortrait(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	dir := t.TempDir()
	tree := `{"Content":{"S":{"瀬戸環奈.jpg":"S/avatar.jpg"}}}`
	if err := os.WriteFile(filepath.Join(dir, "gfriends_tree.json"), []byte(tree), 0o644); err != nil {
		t.Fatal(err)
	}
	gfHTTP := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/jpeg"}},
			Body:       io.NopCloser(strings.NewReader("gfriends-avatar")),
		}, nil
	})}

	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("AVATAR-002").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	db.ActorImage.Create().SetActorID(pid).SetURL("S/avatar.jpg").
		SetProvider("gfriends").SetRole("portrait").SetPosition(0).SaveX(ctx)
	db.ActorImage.Create().SetActorID(pid).SetURL("https://img.example/provider-avatar.jpg").
		SetProvider("avactress").SetRole("avatar").SetPosition(0).SaveX(ctx)
	db.ActorImage.Create().SetActorID(pid).SetURL("https://img.example/gallery.jpg").
		SetProvider("avactress").SetRole("gallery").SetPosition(1).SaveX(ctx)

	svc := New(db, gfriends.New(dir, gfHTTP), "", nil, &fixedProvider{name: "avactress"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: false},
		{ID: "gfriends", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	data, err := svc.FetchAvatar(ctx, pid, 0)
	if err != nil || string(data) != "gfriends-avatar" {
		t.Fatalf("avatar = %q, err = %v", data, err)
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil || detail.ImageCount != 1 {
		t.Fatalf("gallery count = %d, err = %v", detail.ImageCount, err)
	}
}

// A gfriends "nowprinting" placeholder counts as missing, so the explicit
// provider avatar is used.
func TestFetchAvatarSkipsGFriendsPlaceholder(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	dir := t.TempDir()
	tree := `{"Content":{"S":{"瀬戸環奈.jpg":"S/nowprinting.png"}}}`
	if err := os.WriteFile(filepath.Join(dir, "gfriends_tree.json"), []byte(tree), 0o644); err != nil {
		t.Fatal(err)
	}
	gfHTTP := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"image/png"}},
			Body:       io.NopCloser(strings.NewReader("placeholder")),
		}, nil
	})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("provider-avatar"))
	}))
	t.Cleanup(server.Close)

	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("AVATAR-003").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	db.ActorImage.Create().SetActorID(pid).SetURL("S/nowprinting.png").
		SetProvider("gfriends").SetRole("portrait").SetPosition(0).SaveX(ctx)
	db.ActorImage.Create().SetActorID(pid).SetURL(server.URL + "/provider.jpg").
		SetProvider("avactress").SetRole("avatar").SetPosition(0).SaveX(ctx)

	svc := New(db, gfriends.New(dir, gfHTTP), "", actorTestImageClient(server.Client()), &fixedProvider{name: "avactress"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: false},
		{ID: "gfriends", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	data, err := svc.FetchAvatar(ctx, pid, 0)
	if err != nil || string(data) != "provider-avatar" {
		t.Fatalf("avatar = %q, err = %v", data, err)
	}
}

// avactress can serve DMM's printing.jpg "no printing" placeholder. It must be
// skipped, including a resize cached before placeholder detection, so the next
// provider's real portrait wins.
func TestFetchAvatarSkipsNoPrintingProviderPlaceholder(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	dir := t.TempDir()
	imageBytes := testAvatarJPEG(t, 400, 200)
	var placeholderRequests, minnanoRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "printing") {
			placeholderRequests.Add(1)
			http.Error(w, "placeholder must not be fetched", http.StatusInternalServerError)
			return
		}
		minnanoRequests.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBytes)
	}))
	t.Cleanup(server.Close)

	a := db.Actor.Create().SetProvider("fanza").SetSourceID("x1").SetName("成望るか").SaveX(ctx)
	db.Movie.Create().SetCode("AVATAR-006").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)
	placeholderURL := server.URL + "/mono/actjpgs/printing.jpg"
	minnanoURL := server.URL + "/p_actress_125_125/021/192120.jpg?newav"
	db.ActorImage.Create().SetActorID(pid).SetURL(placeholderURL).
		SetProvider("avactress").SetRole("avatar").SetPosition(1).SaveX(ctx)
	db.ActorImage.Create().SetActorID(pid).SetURL(minnanoURL).
		SetProvider("minnano-av").SetRole("avatar").SetPosition(0).SaveX(ctx)

	svc := New(db, nil, dir, actorTestImageClient(server.Client()),
		&fixedProvider{name: "avactress"}, &fixedProvider{name: "minnano-av"})
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	// Reproduce the placeholder resize cached before placeholder detection.
	variantPath := svc.avatarVariantPath(imageSource{provider: "avactress", ref: placeholderURL}, 128)
	if err := os.MkdirAll(filepath.Dir(variantPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(variantPath, []byte("cached-placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}

	data, err := svc.FetchAvatar(ctx, pid, 128)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || bytes.Equal(data, []byte("cached-placeholder")) {
		t.Fatalf("avatar = %q, want the minnano portrait", data)
	}
	if placeholderRequests.Load() != 0 {
		t.Fatalf("placeholder URL fetched %d times", placeholderRequests.Load())
	}
	if minnanoRequests.Load() != 1 {
		t.Fatalf("minnano requests = %d, want 1", minnanoRequests.Load())
	}
}

// A provider avatar that is a "no printing" placeholder is not persisted, and
// without any real source the avatar request reports not found so the UI shows
// the actor's initial.
func TestEnrichmentRejectsPlaceholderAvatarAndFetchFallsBack(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("AVATAR-007").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	league := &fixedProvider{name: "avactress", profile: &Profile{
		Name: "瀬戸環奈", Avatar: "https://pics.dmm.co.jp/mono/actjpgs/printing.jpg",
	}}
	minnano := &fixedProvider{name: "minnano-av", profile: &Profile{Name: "瀬戸環奈"}}
	svc := New(db, nil, "", nil, league, minnano)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.enrichProfile(ctx, pid, "瀬戸環奈"); err != nil {
		t.Fatal(err)
	}
	if rows := db.ActorImage.Query().AllX(ctx); len(rows) != 0 {
		t.Fatalf("image rows = %+v, want no placeholder avatar stored", rows)
	}
	if _, err := svc.FetchAvatar(ctx, pid, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("FetchAvatar err = %v, want ErrNotFound", err)
	}
}

// The worker stores a provider's explicit avatar and gallery images under
// their own roles, and only the gallery counts toward the detail image count.
func TestEnrichPendingStoresAvatarAndGallery(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("瀬戸環奈").SaveX(ctx)
	db.Movie.Create().SetCode("AVATAR-004").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	league := &fixedProvider{name: "avactress", profile: &Profile{
		Name: "瀬戸環奈", Images: []string{"https://img.example/g1.jpg"},
	}}
	minnano := &fixedProvider{name: "minnano-av", profile: &Profile{
		Name: "瀬戸環奈", Avatar: "https://img.example/avatar.webp",
	}}
	svc := New(db, nil, "", nil, league, minnano)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnrichPending(ctx); err != nil {
		t.Fatal(err)
	}
	rows := db.ActorImage.Query().AllX(ctx)
	if len(rows) != 2 {
		t.Fatalf("image rows = %+v, want avatar and gallery", rows)
	}
	for _, row := range rows {
		switch row.Role {
		case "avatar":
			if row.URL != "https://img.example/avatar.webp" {
				t.Fatalf("avatar row = %+v", row)
			}
		case "gallery":
			if row.URL != "https://img.example/g1.jpg" {
				t.Fatalf("gallery row = %+v", row)
			}
		default:
			t.Fatalf("unexpected role %q", row.Role)
		}
	}
	detail, err := svc.Detail(ctx, pid)
	if err != nil || detail.ImageCount != 1 {
		t.Fatalf("gallery count = %d, err = %v", detail.ImageCount, err)
	}
}

// A provider lookup returns the Japanese name for a profile still named in
// Romaji; enrichment promotes it and keeps the old spelling searchable.
func TestEnrichPromotesJapaneseName(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	a := db.Actor.Create().SetProvider("javdb").SetSourceID("x1").SetName("Kanna Seto").SaveX(ctx)
	db.Movie.Create().SetCode("RENAME-002").AddActors(a).SaveX(ctx)
	link(t, db, a)
	pid := pidOf(t, db, a.ID)

	provider := &fixedProvider{name: "avactress", profile: &Profile{Name: "瀬戸環奈"}}
	svc := New(db, nil, "", nil, provider)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: false},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.enrichProfile(ctx, pid, "Kanna Seto"); err != nil {
		t.Fatal(err)
	}
	p := db.ActorProfile.GetX(ctx, pid)
	if p.Name != "瀬戸環奈" || p.MatchKey != "瀬戸環奈" {
		t.Fatalf("profile identity = %q/%q", p.Name, p.MatchKey)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.NormalizedEQ("kannaseto")).ExistX(ctx) {
		t.Fatal("old Romanized name is not searchable")
	}
	page, err := svc.Catalog(ctx, CatalogFilter{Query: "kanna", Page: 1, Limit: 10})
	if err != nil || page.Total != 1 || page.Actors[0].Name != "瀬戸環奈" {
		t.Fatalf("catalog = %+v, %v", page, err)
	}
}

func TestProviderDisplayNamePrefersJapanese(t *testing.T) {
	if got := providerDisplayName("Kanna Seto", []string{"Kanna Seto", "瀬戸環奈", "せと かんな"}); got != "せと かんな" {
		t.Fatalf("display name = %q", got)
	}
	if got := providerDisplayName("Kanna Seto", []string{"Kanna Seto"}); got != "Kanna Seto" {
		t.Fatalf("fallback display name = %q", got)
	}
}

// A provider name that appends the former name in parentheses joins both the
// current and former spelling into one profile.
func TestLinkProfilesSplitsFormerName(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("SPLIT-001").SaveX(ctx)
	compound := db.Actor.Create().SetProvider("fanza").SetSourceID("s1").SetName("小日向みゆう（清原みゆう）").AddMovieIDs(m.ID).SaveX(ctx)
	former := db.Actor.Create().SetProvider("javbus").SetSourceID("s2").SetName("清原みゆう").AddMovieIDs(m.ID).SaveX(ctx)
	current := db.Actor.Create().SetProvider("avmoo").SetSourceID("s3").SetName("小日向みゆう").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, compound, former, current)

	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want 1", n)
	}
	pid := pidOf(t, db, compound.ID)
	if p1, p2 := pidOf(t, db, former.ID), pidOf(t, db, current.ID); p1 != pid || p2 != pid {
		t.Fatalf("spellings on different profiles: %d %d %d", pid, p1, p2)
	}
	p := db.ActorProfile.GetX(ctx, pid)
	if p.Name != "小日向みゆう" || p.MatchKey != "小日向みゆう" {
		t.Fatalf("profile identity = %q/%q", p.Name, p.MatchKey)
	}
	for _, want := range []string{"小日向みゆう（清原みゆう）", "清原みゆう"} {
		if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.AliasEQ(want)).ExistX(ctx) {
			t.Fatalf("alias %q missing", want)
		}
	}
	page, err := New(db, nil, "", nil).Catalog(ctx, CatalogFilter{Query: "清原", Page: 1, Limit: 10})
	if err != nil || page.Total != 1 {
		t.Fatalf("search by former name = %+v, %v", page, err)
	}
}

// When the former name was scraped first, a later compound spelling renames the
// profile to the current name and keeps the former spelling searchable.
func TestLinkProfilesRenamesFormerNameProfile(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("SPLIT-002").SaveX(ctx)
	former := db.Actor.Create().SetProvider("javbus").SetSourceID("r1").SetName("清原みゆう").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, former)
	pid := pidOf(t, db, former.ID)

	compound := db.Actor.Create().SetProvider("fanza").SetSourceID("r2").SetName("小日向みゆう（清原みゆう）").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, compound)
	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want 1", n)
	}
	if pidOf(t, db, compound.ID) != pid {
		t.Fatal("compound spelling moved to another profile")
	}
	p := db.ActorProfile.GetX(ctx, pid)
	if p.Name != "小日向みゆう" || p.MatchKey != "小日向みゆう" {
		t.Fatalf("profile identity = %q/%q", p.Name, p.MatchKey)
	}
	for _, want := range []string{"清原みゆう", "小日向みゆう（清原みゆう）"} {
		if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.AliasEQ(want)).ExistX(ctx) {
			t.Fatalf("alias %q missing", want)
		}
	}
}

// ReconcileIdentities repairs profiles written before compound names were
// split, moving actors, aliases and follows to the current-name profile.
func TestReconcileIdentitiesMergesLegacyDuplicates(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("LEGACY-001").SaveX(ctx)
	stale := db.ActorProfile.Create().SetMatchKey("汐世（有栖花あか）").SetName("汐世（有栖花あか）").
		SetSourceUrls(map[string]string{"javdb": "https://javdb.test/actor/1"}).SaveX(ctx)
	former := db.ActorProfile.Create().SetMatchKey("有栖花あか").SetName("有栖花あか").
		SetSourceUrls(map[string]string{"fanza": "https://fanza.test/actress/2"}).SaveX(ctx)
	a1 := db.Actor.Create().SetProvider("fanza").SetSourceID("l1").SetName("汐世（有栖花あか）").SetProfileID(stale.ID).AddMovieIDs(m.ID).SaveX(ctx)
	a2 := db.Actor.Create().SetProvider("javbus").SetSourceID("l2").SetName("有栖花あか").SetProfileID(former.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(stale.ID).SetAlias("汐世（有栖花あか）").SetNormalized("汐世（有栖花あか）").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(former.ID).SetAlias("有栖花あか").SetNormalized("有栖花あか").SaveX(ctx)
	db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID(strconv.Itoa(stale.ID)).SetFanzaID("canon").SaveX(ctx)
	mergedFollow := db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID(strconv.Itoa(former.ID)).
		SetFanzaID("merged").SetJavdbID("merged-javdb").SaveX(ctx)
	discovered := db.Subscription.Create().SetKind(subscription.KindMovie).SetTargetID("DISC-001").
		SetOriginID(mergedFollow.ID).SaveX(ctx)

	svc := New(db, nil, "", nil)
	merged, err := svc.ReconcileIdentities(ctx)
	if err != nil || merged != 1 {
		t.Fatalf("merged=%d err=%v", merged, err)
	}
	pid := pidOf(t, db, a1.ID)
	if pidOf(t, db, a2.ID) != pid {
		t.Fatal("actors not merged")
	}
	if db.ActorProfile.Query().Where(actorprofile.ID(former.ID)).ExistX(ctx) {
		t.Fatal("former profile still exists")
	}
	p := db.ActorProfile.GetX(ctx, pid)
	if p.Name != "汐世" || p.MatchKey != "汐世" {
		t.Fatalf("profile identity = %q/%q", p.Name, p.MatchKey)
	}
	if len(p.SourceUrls) != 2 || p.SourceUrls["javdb"] == "" || p.SourceUrls["fanza"] == "" {
		t.Fatalf("source urls = %#v", p.SourceUrls)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.NormalizedEQ("有栖花あか")).ExistX(ctx) {
		t.Fatal("former-name alias missing")
	}
	follow, err := db.Subscription.Query().
		Where(subscription.KindEQ(subscription.KindActor), subscription.TargetIDEQ(strconv.Itoa(pid))).Only(ctx)
	if err != nil {
		t.Fatalf("surviving follow: %v", err)
	}
	if follow.FanzaID != "canon" || follow.JavdbID != "merged-javdb" {
		t.Fatalf("follow ids = %q/%q", follow.FanzaID, follow.JavdbID)
	}
	if db.Subscription.Query().Where(subscription.IDEQ(mergedFollow.ID)).ExistX(ctx) {
		t.Fatal("merged follow still exists")
	}
	if db.Subscription.Query().Where(subscription.KindEQ(subscription.KindActor), subscription.TargetIDEQ(strconv.Itoa(former.ID))).ExistX(ctx) {
		t.Fatal("orphan actor follow left behind")
	}
	if origin := db.Subscription.GetX(ctx, discovered.ID).OriginID; origin == nil || *origin != follow.ID {
		t.Fatalf("discovered movie origin = %v, want %d", origin, follow.ID)
	}

	before := db.ActorProfile.GetX(ctx, pid)
	aliasesBefore := db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid))).CountX(ctx)
	if merged, err := svc.ReconcileIdentities(ctx); err != nil || merged != 0 {
		t.Fatalf("repeat merged=%d err=%v", merged, err)
	}
	after := db.ActorProfile.GetX(ctx, pid)
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatal("second reconcile wrote the profile")
	}
	if aliasesAfter := db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid))).CountX(ctx); aliasesAfter != aliasesBefore {
		t.Fatalf("second reconcile changed aliases: %d -> %d", aliasesBefore, aliasesAfter)
	}
}

// An alias written before the split ("X（Y）") still joins the profile it
// renamed and the profile created for Y.
func TestReconcileIdentitiesSplitsLegacyAlias(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("LEGACY-002").SaveX(ctx)
	current := db.ActorProfile.Create().SetMatchKey("小日向みゆう").SetName("小日向みゆう").SaveX(ctx)
	former := db.ActorProfile.Create().SetMatchKey("清原みゆう").SetName("清原みゆう").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("la1").SetName("小日向みゆう").SetProfileID(current.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.Actor.Create().SetProvider("javbus").SetSourceID("la2").SetName("清原みゆう").SetProfileID(former.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(current.ID).SetAlias("小日向みゆう").SetNormalized("小日向みゆう").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(current.ID).SetAlias("小日向みゆう（清原みゆう）").SetNormalized("小日向みゆう（清原みゆう）").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(former.ID).SetAlias("清原みゆう").SetNormalized("清原みゆう").SaveX(ctx)

	svc := New(db, nil, "", nil)
	merged, err := svc.ReconcileIdentities(ctx)
	if err != nil || merged != 1 {
		t.Fatalf("merged=%d err=%v", merged, err)
	}
	if db.ActorProfile.Query().Where(actorprofile.ID(former.ID)).ExistX(ctx) {
		t.Fatal("former profile still exists")
	}
	p := db.ActorProfile.GetX(ctx, current.ID)
	if p.Name != "小日向みゆう" || p.MatchKey != "小日向みゆう" {
		t.Fatalf("profile identity = %q/%q", p.Name, p.MatchKey)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(current.ID)), actoralias.NormalizedEQ("清原みゆう")).ExistX(ctx) {
		t.Fatal("former name alias missing")
	}
}

// A provider alias learned on a detail view folds the matching profile into
// the viewed one, so the open page keeps its id.
func TestEnrichMergesAliasCollision(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("ENRICH-MERGE-001").SaveX(ctx)
	viewed := db.ActorProfile.Create().SetMatchKey("kannaseto").SetName("Kanna Seto").SaveX(ctx)
	matched := db.ActorProfile.Create().SetMatchKey("瀬戸環奈").SetName("瀬戸環奈").SaveX(ctx)
	db.Actor.Create().SetProvider("duga").SetSourceID("e1").SetName("Kanna Seto").SetProfileID(viewed.ID).AddMovieIDs(m.ID).SaveX(ctx)
	a2 := db.Actor.Create().SetProvider("fanza").SetSourceID("j1").SetName("瀬戸環奈").SetProfileID(matched.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(viewed.ID).SetAlias("Kanna Seto").SetNormalized("kannaseto").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(viewed.ID).SetAlias("瀬戸環奈").SetNormalized("瀬戸環奈").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(matched.ID).SetAlias("瀬戸環奈").SetNormalized("瀬戸環奈").SaveX(ctx)
	// Another overlapping pair must stay untouched by the targeted merge.
	otherA := db.ActorProfile.Create().SetMatchKey("other-a").SetName("Other A").SaveX(ctx)
	otherB := db.ActorProfile.Create().SetMatchKey("other-b").SetName("Other B").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(otherA.ID).SetAlias("shared").SetNormalized("shared").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(otherB.ID).SetAlias("shared").SetNormalized("shared").SaveX(ctx)

	provider := &fixedProvider{name: "avactress", profile: &Profile{Name: "瀬戸環奈"}}
	svc := New(db, nil, "", nil, provider)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: false},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	// The provider name already belongs to another profile and is already an
	// alias here, so no alias is added; the blocked rename alone must still
	// fold that profile in, and the survivor takes the Japanese name.
	if err := svc.enrichProfile(ctx, viewed.ID, "Kanna Seto"); err != nil {
		t.Fatal(err)
	}
	if db.ActorProfile.Query().Where(actorprofile.ID(matched.ID)).ExistX(ctx) {
		t.Fatal("alias-matched profile still exists")
	}
	if pidOf(t, db, a2.ID) != viewed.ID {
		t.Fatal("matched actor did not move to the viewed profile")
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(viewed.ID)), actoralias.NormalizedEQ("kannaseto")).ExistX(ctx) {
		t.Fatal("old spelling alias missing")
	}
	// The shared spelling is deleted from the merged profile, not copied over.
	if n := db.ActorAlias.Query().Where(actoralias.NormalizedEQ("瀬戸環奈")).CountX(ctx); n != 1 {
		t.Fatalf("瀬戸環奈 aliases = %d, want 1", n)
	}
	if p := db.ActorProfile.GetX(ctx, viewed.ID); p.EnrichedAt == nil || p.Name != "瀬戸環奈" || p.MatchKey != "瀬戸環奈" {
		t.Fatalf("surviving profile = %q/%q enriched=%v", p.Name, p.MatchKey, p.EnrichedAt != nil)
	}
	if !db.ActorProfile.Query().Where(actorprofile.IDIn(otherA.ID, otherB.ID)).ExistX(ctx) {
		t.Fatal("targeted merge touched an unrelated identity group")
	}
}

// A targeted merge follows shared provider ids, so a profile linked only by a
// DMM id joins the enriched group without a full scan.
func TestEnrichMergesSharedActorIDGroup(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("ENRICH-MERGE-ID-001").SaveX(ctx)
	viewed := db.ActorProfile.Create().SetMatchKey("kannaseto").SetName("Kanna Seto").SaveX(ctx)
	ja := db.ActorProfile.Create().SetMatchKey("瀬戸環奈").SetName("瀬戸環奈").SaveX(ctx)
	en := db.ActorProfile.Create().SetMatchKey("nenetanaka").SetName("Nene Tanaka").SaveX(ctx)
	db.Actor.Create().SetProvider("duga").SetSourceID("i1").SetName("Kanna Seto").SetProfileID(viewed.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("777").SetName("瀬戸環奈").SetProfileID(ja.ID).AddMovieIDs(m.ID).SaveX(ctx)
	enActor := db.Actor.Create().SetProvider("r18dev").SetSourceID("777").SetName("Nene Tanaka").SetProfileID(en.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(viewed.ID).SetAlias("Kanna Seto").SetNormalized("kannaseto").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(ja.ID).SetAlias("瀬戸環奈").SetNormalized("瀬戸環奈").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(en.ID).SetAlias("Nene Tanaka").SetNormalized("nenetanaka").SaveX(ctx)

	provider := &fixedProvider{name: "avactress", profile: &Profile{Name: "瀬戸環奈"}}
	svc := New(db, nil, "", nil, provider)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: false},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.enrichProfile(ctx, viewed.ID, "Kanna Seto"); err != nil {
		t.Fatal(err)
	}
	if db.ActorProfile.Query().Where(actorprofile.IDIn(ja.ID, en.ID)).ExistX(ctx) {
		t.Fatal("shared-id profiles still exist")
	}
	if pidOf(t, db, enActor.ID) != viewed.ID {
		t.Fatal("shared-id actor did not move to the viewed profile")
	}
	if p := db.ActorProfile.GetX(ctx, viewed.ID); p.Name != "瀬戸環奈" {
		t.Fatalf("surviving name = %q", p.Name)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(viewed.ID)), actoralias.NormalizedEQ("nenetanaka")).ExistX(ctx) {
		t.Fatal("shared-id spelling missing")
	}
}

// Detail reflects a merge completed by the enrichment worker instead of the
// pre-merge snapshot.
func TestDetailRefreshesAfterEnrichMerge(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("ENRICH-MERGE-002").SaveX(ctx)
	viewed := db.ActorProfile.Create().SetMatchKey("kannaseto").SetName("Kanna Seto").SaveX(ctx)
	matched := db.ActorProfile.Create().SetMatchKey("瀬戸環奈").SetName("瀬戸環奈").SaveX(ctx)
	db.Actor.Create().SetProvider("duga").SetSourceID("e2").SetName("Kanna Seto").SetProfileID(viewed.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("j2").SetName("瀬戸環奈").SetProfileID(matched.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(viewed.ID).SetAlias("Kanna Seto").SetNormalized("kannaseto").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(matched.ID).SetAlias("瀬戸環奈").SetNormalized("瀬戸環奈").SaveX(ctx)

	provider := &fixedProvider{name: "avactress", profile: &Profile{Name: "瀬戸環奈", Aliases: []string{"Kanna Seto"}}}
	svc := New(db, nil, "", nil, provider)
	if err := svc.UpdateSettings(ctx, []domain.SourceToggle{
		{ID: "avactress", Enabled: true},
		{ID: "minnano-av", Enabled: false},
		{ID: "gfriends", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.enrichProfile(ctx, viewed.ID, "Kanna Seto"); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.Detail(ctx, viewed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Key != strconv.Itoa(viewed.ID) || detail.MovieCount != 1 || detail.Enriching {
		t.Fatalf("detail summary = %+v enriching=%v", detail.Summary, detail.Enriching)
	}
	if detail.Name != "瀬戸環奈" || !slices.Contains(detail.Names, "瀬戸環奈") || !slices.Contains(detail.Aliases, "Kanna Seto") {
		t.Fatalf("merged spellings missing: name=%q names=%v aliases=%v", detail.Name, detail.Names, detail.Aliases)
	}
	if db.ActorProfile.Query().Where(actorprofile.ID(matched.ID)).ExistX(ctx) {
		t.Fatal("alias-matched profile still exists")
	}
}

// FANZA and r18.dev share the DMM actress id, so a later row with the same id
// joins the existing profile even when its name is a different script.
func TestLinkProfilesBridgesSharedActorID(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("DMM-ID-001").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("1060480").SetName("田中ねね").
		SetGender(actor.GenderFemale).AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("r18dev").SetSourceID("1060480").SetName("Nene Tanaka").
		AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, ja)
	link(t, db, en)

	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want 1", n)
	}
	pid := pidOf(t, db, ja.ID)
	if pidOf(t, db, en.ID) != pid {
		t.Fatal("shared DMM id did not join the profile")
	}
	if p := db.ActorProfile.GetX(ctx, pid); p.Name != "田中ねね" {
		t.Fatalf("profile name = %q", p.Name)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.AliasEQ("Nene Tanaka")).ExistX(ctx) {
		t.Fatal("cross-script spelling missing")
	}
}

// Both rows in one write are grouped by the shared DMM id even though their
// names are in different scripts; the id itself is not stored as an alias.
func TestLinkProfilesGroupsSameBatchBySharedActorID(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("DMM-ID-005").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("1060480").SetName("田中ねね").
		SetGender(actor.GenderFemale).AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("r18dev").SetSourceID("1060480").SetName("Nene Tanaka").
		AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, ja, en)

	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want 1", n)
	}
	pid := pidOf(t, db, ja.ID)
	if pidOf(t, db, en.ID) != pid {
		t.Fatal("same-batch shared id did not group the rows")
	}
	if p := db.ActorProfile.GetX(ctx, pid); p.Name != "田中ねね" {
		t.Fatalf("profile name = %q", p.Name)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.AliasEQ("Nene Tanaka")).ExistX(ctx) {
		t.Fatal("cross-script spelling missing")
	}
	if db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.NormalizedEQ("dmm:1060480")).ExistX(ctx) {
		t.Fatal("shared id leaked into the alias table")
	}
}

// When a row's name and shared id point at different profiles, the hard id
// wins and the conflicting name is not recorded as an alias, so reconciliation
// does not merge the two people through it.
func TestLinkProfilesPrefersSharedActorIDOverConflictingName(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("DMM-ID-004").SaveX(ctx)
	nameProfile := db.ActorProfile.Create().SetMatchKey("x").SetName("X").SaveX(ctx)
	idProfile := db.ActorProfile.Create().SetMatchKey("y").SetName("Y").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("111").SetName("X").
		SetGender(actor.GenderFemale).SetProfileID(nameProfile.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("222").SetName("Y").
		SetGender(actor.GenderFemale).SetProfileID(idProfile.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(nameProfile.ID).SetAlias("X").SetNormalized("x").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(idProfile.ID).SetAlias("Y").SetNormalized("y").SaveX(ctx)

	// The r18.dev row shares actress X's name but carries actress Y's DMM id.
	r18 := db.Actor.Create().SetProvider("r18dev").SetSourceID("222").SetName("X").AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, r18)
	if pidOf(t, db, r18.ID) != idProfile.ID {
		t.Fatal("shared id did not win over the conflicting name")
	}
	if db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(idProfile.ID)), actoralias.NormalizedEQ("x")).ExistX(ctx) {
		t.Fatal("conflicting name was recorded as an alias")
	}
	svc := New(db, nil, "", nil)
	if merged, err := svc.ReconcileIdentities(ctx); err != nil || merged != 0 {
		t.Fatalf("merged=%d err=%v", merged, err)
	}
	if n := db.ActorProfile.Query().CountX(ctx); n != 2 {
		t.Fatalf("profiles = %d, want 2", n)
	}
}

// Translation-only providers never create a profile or add an alias; their
// rows join an existing profile only by an exact spelling.
func TestLinkProfilesKeepsTranslationProviderCastOnly(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("FREE-001").SaveX(ctx)
	unmatched := db.Actor.Create().SetProvider("freejavbt").SetSourceID("田中寧寧").SetName("田中寧寧").
		AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, unmatched)
	if n := db.ActorProfile.Query().CountX(ctx); n != 0 {
		t.Fatalf("profiles = %d, want 0", n)
	}
	if pidOf(t, db, unmatched.ID) != 0 {
		t.Fatal("translation-only actor created a profile")
	}

	// The cast row matches through an alias, not the profile's match key.
	profile := db.ActorProfile.Create().SetMatchKey("japanese-name").SetName("Japanese Name").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("j1").SetName("Japanese Name").SetProfileID(profile.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(profile.ID).SetAlias("田中ねね").SetNormalized("田中ねね").SaveX(ctx)
	matched := db.Actor.Create().SetProvider("freejavbt").SetSourceID("田中 ねね").SetName("田中 ねね").
		AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, matched)
	if pidOf(t, db, matched.ID) != profile.ID {
		t.Fatal("translation-only row did not join the exact profile")
	}
	if n := db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(profile.ID))).CountX(ctx); n != 1 {
		t.Fatalf("aliases = %d, want 1", n)
	}
}

// Cast-only matching runs after this transaction's aliases are written, so a
// row can join a spelling created in the same batch.
func TestLinkProfilesCastOnlySeesSameBatchAliases(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("FREE-002").SaveX(ctx)
	trusted := db.Actor.Create().SetProvider("fanza").SetSourceID("t1").SetName("Japanese Name（田中ねね）").
		AddMovieIDs(m.ID).SaveX(ctx)
	cast := db.Actor.Create().SetProvider("freejavbt").SetSourceID("c1").SetName("田中 ねね").
		AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, trusted, cast)

	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want 1", n)
	}
	pid := pidOf(t, db, trusted.ID)
	if pidOf(t, db, cast.ID) != pid {
		t.Fatal("cast row missed the alias written in the same batch")
	}
	if db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.AliasEQ("田中 ねね")).ExistX(ctx) {
		t.Fatal("cast-only spelling was recorded as an alias")
	}
}

// A known male performer is skipped and never bridged to an r18.dev actress
// row that shares the numeric id.
func TestLinkProfilesDoesNotBridgeMaleActorID(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("DMM-ID-002").SaveX(ctx)
	male := db.Actor.Create().SetProvider("fanza").SetSourceID("1060480").SetName("男優").
		SetGender(actor.GenderMale).AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("r18dev").SetSourceID("1060480").SetName("Nene Tanaka").
		AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, male)
	link(t, db, en)

	if pidOf(t, db, male.ID) != 0 {
		t.Fatal("male performer was linked to a profile")
	}
	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want 1", n)
	}
}

func TestReconcileIdentitiesBridgesSharedActorID(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("DMM-ID-003").SaveX(ctx)
	jaProfile := db.ActorProfile.Create().SetMatchKey("田中ねね").SetName("田中ねね").SaveX(ctx)
	// The shared provider ID must bridge profiles in different read batches.
	others := make([]*ent.ActorProfileCreate, rebuildBatchSize-1)
	for i := range others {
		name := "other" + strconv.Itoa(i)
		others[i] = db.ActorProfile.Create().SetMatchKey(name).SetName(name)
	}
	db.ActorProfile.CreateBulk(others...).ExecX(ctx)
	enProfile := db.ActorProfile.Create().SetMatchKey("nenetanaka").SetName("Nene Tanaka").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("1060480").SetName("田中ねね").
		SetGender(actor.GenderFemale).SetProfileID(jaProfile.ID).AddMovieIDs(m.ID).SaveX(ctx)
	en := db.Actor.Create().SetProvider("r18dev").SetSourceID("1060480").SetName("Nene Tanaka").
		SetProfileID(enProfile.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(jaProfile.ID).SetAlias("田中ねね").SetNormalized("田中ねね").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(enProfile.ID).SetAlias("Nene Tanaka").SetNormalized("nenetanaka").SaveX(ctx)

	svc := New(db, nil, "", nil)
	merged, err := svc.ReconcileIdentities(ctx)
	if err != nil || merged != 1 {
		t.Fatalf("merged=%d err=%v", merged, err)
	}
	if db.ActorProfile.Query().Where(actorprofile.ID(enProfile.ID)).ExistX(ctx) {
		t.Fatal("r18.dev profile still exists")
	}
	if pidOf(t, db, en.ID) != jaProfile.ID {
		t.Fatal("r18.dev actor did not move")
	}
	if p := db.ActorProfile.GetX(ctx, jaProfile.ID); p.Name != "田中ねね" {
		t.Fatalf("profile name = %q", p.Name)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(jaProfile.ID)), actoralias.AliasEQ("Nene Tanaka")).ExistX(ctx) {
		t.Fatal("cross-script spelling missing")
	}
	if merged, err := svc.ReconcileIdentities(ctx); err != nil || merged != 0 {
		t.Fatalf("repeat merged=%d err=%v", merged, err)
	}
}

func TestProfileIdentityKeepsSharedIDsOutOfNameIndex(t *testing.T) {
	entry := newProfileIdentity(&ent.ActorProfile{ID: 1, Name: "田中ねね", MatchKey: "田中ねね"},
		map[string]bool{"dmm:1060480": true})
	if !slices.Equal(entry.ids, []string{"dmm:1060480"}) {
		t.Fatalf("ids = %v", entry.ids)
	}
	if slices.Contains(entry.index, "dmm:1060480") {
		t.Fatalf("shared id leaked into name index: %v", entry.index)
	}
}

func TestReconcileIdentitiesDoesNotTreatSharedIDAsName(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	lookalike := db.ActorProfile.Create().SetMatchKey("dmm:1060480").SetName("dmm:1060480").SaveX(ctx)
	ja := db.Actor.Create().SetProvider("fanza").SetSourceID("1060480").SetName("田中ねね").
		SetGender(actor.GenderFemale).SaveX(ctx)
	link(t, db, ja)
	jaProfile := pidOf(t, db, ja.ID)
	if jaProfile == 0 || jaProfile == lookalike.ID {
		t.Fatalf("fixture profiles: ja=%d lookalike=%d", jaProfile, lookalike.ID)
	}
	svc := New(db, nil, "", nil)
	if merged, err := svc.ReconcileIdentities(ctx); err != nil || merged != 0 {
		t.Fatalf("merged=%d err=%v", merged, err)
	}
	if err := svc.mergeAliasCollisions(ctx, jaProfile); err != nil {
		t.Fatal(err)
	}
	if !db.ActorProfile.Query().Where(actorprofile.ID(lookalike.ID)).ExistX(ctx) {
		t.Fatal("shared id key merged an unrelated name profile")
	}
	if n := db.ActorProfile.Query().CountX(ctx); n != 2 {
		t.Fatalf("profiles = %d, want 2", n)
	}
}

func TestActorDetailAndWorksFollowMergedProfile(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MERGE-LOOKUP-001").SaveX(ctx)
	viewed := db.ActorProfile.Create().SetMatchKey("kannaseto").SetName("Kanna Seto").SaveX(ctx)
	matched := db.ActorProfile.Create().SetMatchKey("瀬戸環奈").SetName("瀬戸環奈").SaveX(ctx)
	db.Actor.Create().SetProvider("duga").SetSourceID("e3").SetName("Kanna Seto").SetProfileID(viewed.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("j3").SetName("瀬戸環奈").SetProfileID(matched.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(viewed.ID).SetAlias("Kanna Seto").SetNormalized("kannaseto").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(matched.ID).SetAlias("瀬戸環奈").SetNormalized("瀬戸環奈").SaveX(ctx)

	svc := New(db, nil, "", nil)
	if err := svc.mergeProfiles(ctx, matched.ID, viewed.ID); err != nil {
		t.Fatal(err)
	}
	final := db.ActorProfile.Create().SetMatchKey("final").SetName("Final").SaveX(ctx)
	if err := svc.mergeProfiles(ctx, final.ID, matched.ID); err != nil {
		t.Fatal(err)
	}
	svc = New(db, nil, "", nil)
	detail, err := svc.Detail(ctx, viewed.ID)
	if err != nil || detail.Key != strconv.Itoa(final.ID) || detail.MovieCount != 1 {
		t.Fatalf("redirected detail = %+v, err=%v", detail, err)
	}
	works, err := svc.Works(ctx, viewed.ID, 1, 8)
	if err != nil || works.Total != 1 || works.Works[0].LibraryID != m.ID {
		t.Fatalf("redirected works = %+v, err=%v", works, err)
	}
	svc.SetFileScope(func(context.Context) (predicate.File, error) {
		return database.LibraryFiles(domain.LibrarySource{AccountID: "other", Directory: domain.LibraryDirectory{ID: "other"}}), nil
	})
	if _, err := svc.Detail(ctx, viewed.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("out-of-scope redirect err = %v", err)
	}
}

// Profiles enriched before provider aliases were captured are retried once;
// the settings marker keeps the pass from repeating.
func TestBackfillActorAliases(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	now := time.Now()
	stale := db.ActorProfile.Create().SetMatchKey("miru").SetName("miru").SetEnrichedAt(now).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(stale.ID).SetAlias("miru").SetNormalized("miru").SaveX(ctx)
	withAlias := db.ActorProfile.Create().SetMatchKey("坂道みる").SetName("坂道みる").SetEnrichedAt(now).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(withAlias.ID).SetAlias("坂道みる").SetNormalized("坂道みる").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(withAlias.ID).SetAlias("miru").SetNormalized("miru").SaveX(ctx)
	fresh := db.ActorProfile.Create().SetMatchKey("新人").SetName("新人").SaveX(ctx)

	svc := New(db, nil, "", nil)
	reset, err := svc.BackfillActorAliases(ctx)
	if err != nil || reset != 2 {
		t.Fatalf("reset=%d err=%v", reset, err)
	}
	if db.ActorProfile.GetX(ctx, stale.ID).EnrichedAt != nil {
		t.Fatal("stale enrichment was not cleared")
	}
	if db.ActorProfile.GetX(ctx, withAlias.ID).EnrichedAt != nil {
		t.Fatal("pre-alias enrichment was not cleared")
	}
	if db.ActorProfile.GetX(ctx, fresh.ID).EnrichedAt != nil {
		t.Fatal("unenriched profile was touched")
	}

	db.ActorProfile.UpdateOneID(stale.ID).SetEnrichedAt(now).ExecX(ctx)
	if reset, err := svc.BackfillActorAliases(ctx); err != nil || reset != 0 {
		t.Fatalf("second reset=%d err=%v", reset, err)
	}
	if db.ActorProfile.GetX(ctx, stale.ID).EnrichedAt == nil {
		t.Fatal("second pass cleared a profile")
	}
}

// RebuildIdentities recreates profiles from stored actor rows without
// re-scraping movies; freejavbt rows stay cast-only.
func TestRebuildIdentitiesFromExistingActors(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("REBUILD-001").SaveX(ctx)
	movieSub := db.Subscription.Create().SetKind(subscription.KindMovie).SetTargetID("REBUILD-002").SaveX(ctx)
	tagRow := db.Tag.Create().SetProvider("javdb").SetSourceID("tag-1").SetName("Tag").
		SetCategoryID("category-1").SaveX(ctx)

	trusted := db.Actor.Create().SetProvider("fanza").SetSourceID("a1").SetName("X").AddMovieIDs(m.ID).SaveX(ctx)
	cast := db.Actor.Create().SetProvider("freejavbt").SetSourceID("c1").SetName("田中寧寧").AddMovieIDs(m.ID).SaveX(ctx)
	old := db.ActorProfile.Create().SetMatchKey("x").SetName("X").SaveX(ctx)
	cn := db.ActorProfile.Create().SetMatchKey("田中寧寧").SetName("田中寧寧").SaveX(ctx)
	trusted.Update().SetProfileID(old.ID).ExecX(ctx)
	cast.Update().SetProfileID(cn.ID).ExecX(ctx)
	db.ActorAlias.Create().SetActorID(old.ID).SetAlias("X").SetNormalized("x").SaveX(ctx)
	db.ActorAlias.Create().SetActorID(cn.ID).SetAlias("田中寧寧").SetNormalized("田中寧寧").SaveX(ctx)
	db.ActorImage.Create().SetActorID(old.ID).SetURL("https://example.invalid/x.jpg").
		SetProvider("gfriends").SetRole("portrait").SetPosition(0).SaveX(ctx)
	db.Subscription.Create().SetKind(subscription.KindActor).SetTargetID(strconv.Itoa(old.ID)).SaveX(ctx)

	svc := New(db, nil, "", nil)
	profiles, err := svc.RebuildIdentities(ctx)
	if err != nil || profiles != 1 {
		t.Fatalf("profiles=%d err=%v", profiles, err)
	}
	if n := db.Actor.Query().CountX(ctx); n != 2 {
		t.Fatalf("actor rows = %d, want 2", n)
	}
	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want 1", n)
	}
	if n := db.ActorAlias.Query().CountX(ctx); n != 1 {
		t.Fatalf("aliases = %d, want 1", n)
	}
	if n := db.ActorImage.Query().CountX(ctx); n != 0 {
		t.Fatalf("images = %d, want 0", n)
	}
	if db.Subscription.Query().Where(subscription.KindEQ(subscription.KindActor)).ExistX(ctx) {
		t.Fatal("actor follows were not removed")
	}
	if !db.Subscription.Query().Where(subscription.IDEQ(movieSub.ID)).ExistX(ctx) {
		t.Fatal("movie subscription was removed")
	}
	db.Movie.GetX(ctx, m.ID)
	db.Tag.GetX(ctx, tagRow.ID)
	pid := pidOf(t, db, trusted.ID)
	if pid == 0 {
		t.Fatal("trusted actor was not relinked")
	}
	if pid == cn.ID || pid == old.ID {
		t.Fatal("an old profile survived the rebuild")
	}
	if p := db.ActorProfile.GetX(ctx, pid); p.Name != "X" {
		t.Fatalf("profile name = %q", p.Name)
	}
	if pidOf(t, db, cast.ID) != 0 {
		t.Fatal("freejavbt row was relinked")
	}
	if profiles, err := svc.RebuildIdentities(ctx); err != nil || profiles != 1 {
		t.Fatalf("second profiles=%d err=%v", profiles, err)
	}
}

// Male performer rows are never linked to a profile or listed in the catalog,
// and a rebuild removes a stale profile that only a male row pointed at.
func TestActorLibraryExcludesMalePerformers(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("MALE-001").SaveX(ctx)
	female := db.Actor.Create().SetProvider("javdb").SetSourceID("f1").SetName("彩月七緒").
		SetGender(actor.GenderFemale).AddMovieIDs(m.ID).SaveX(ctx)
	male := db.Actor.Create().SetProvider("javdb").SetSourceID("m1").SetName("神けんたろう").
		SetGender(actor.GenderMale).AddMovieIDs(m.ID).SaveX(ctx)
	link(t, db, female, male)
	if pidOf(t, db, male.ID) != 0 {
		t.Fatal("male performer was linked to a profile")
	}
	if pidOf(t, db, female.ID) == 0 {
		t.Fatal("female performer was not linked")
	}
	svc := New(db, nil, "", nil)
	page, err := svc.Catalog(ctx, CatalogFilter{Page: 1, Limit: 10})
	if err != nil || page.Total != 1 || len(page.Actors) != 1 || page.Actors[0].Name != "彩月七緒" {
		t.Fatalf("catalog = %+v, err=%v", page, err)
	}

	// A profile from before the fix is hidden even while it still has a male
	// source row with a movie, and a rebuild drops it entirely.
	stale := db.ActorProfile.Create().SetMatchKey("神けんたろう").SetName("神けんたろう").SaveX(ctx)
	male.Update().SetProfileID(stale.ID).ExecX(ctx)
	page, err = svc.Catalog(ctx, CatalogFilter{Page: 1, Limit: 10})
	if err != nil || page.Total != 1 || len(page.Actors) != 1 || page.Actors[0].Name != "彩月七緒" {
		t.Fatalf("catalog with stale male profile = %+v, err=%v", page, err)
	}
	profiles, err := svc.RebuildIdentities(ctx)
	if err != nil || profiles != 1 {
		t.Fatalf("rebuild profiles=%d err=%v", profiles, err)
	}
	if pidOf(t, db, male.ID) != 0 {
		t.Fatal("male performer was linked during rebuild")
	}
	if n := db.ActorProfile.Query().Where(actorprofile.MatchKeyEQ("神けんたろう")).CountX(ctx); n != 0 {
		t.Fatalf("stale male profiles = %d, want 0", n)
	}
}

// The rebuild folds an identity whose spellings land in different batches.
func TestRebuildIdentitiesMergesAcrossBatches(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("REBUILD-002").SaveX(ctx)
	first := db.Actor.Create().SetProvider("fanza").SetSourceID("a1").SetName("X").AddMovieIDs(m.ID).SaveX(ctx)
	second := db.Actor.Create().SetProvider("javbus").SetSourceID("a2").SetName("Z").AddMovieIDs(m.ID).SaveX(ctx)
	third := db.Actor.Create().SetProvider("fanza").SetSourceID("a3").SetName("X（Z）").AddMovieIDs(m.ID).SaveX(ctx)

	svc := New(db, nil, "", nil)
	profiles, err := svc.rebuildIdentities(ctx, 1)
	if err != nil || profiles != 1 {
		t.Fatalf("profiles=%d err=%v", profiles, err)
	}
	pid := pidOf(t, db, first.ID)
	if pid == 0 || pidOf(t, db, second.ID) != pid || pidOf(t, db, third.ID) != pid {
		t.Fatalf("actors not merged across batches: %d %d %d", pid, pidOf(t, db, second.ID), pidOf(t, db, third.ID))
	}
	if p := db.ActorProfile.GetX(ctx, pid); p.Name != "X" {
		t.Fatalf("profile name = %q", p.Name)
	}
	if !db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(pid)), actoralias.NormalizedEQ("z")).ExistX(ctx) {
		t.Fatal("cross-batch alias missing")
	}
}

// A cast-only row in an earlier batch joins the trusted profile created later.
func TestRebuildIdentitiesLinksEarlierCastOnlyRow(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("REBUILD-003").SaveX(ctx)
	cast := db.Actor.Create().SetProvider("freejavbt").SetSourceID("c1").SetName("Z").AddMovieIDs(m.ID).SaveX(ctx)
	trusted := db.Actor.Create().SetProvider("fanza").SetSourceID("a1").SetName("X（Z）").AddMovieIDs(m.ID).SaveX(ctx)

	svc := New(db, nil, "", nil)
	profiles, err := svc.rebuildIdentities(ctx, 1)
	if err != nil || profiles != 1 {
		t.Fatalf("profiles=%d err=%v", profiles, err)
	}
	pid := pidOf(t, db, trusted.ID)
	if pid == 0 || pidOf(t, db, cast.ID) != pid {
		t.Fatalf("earlier cast-only row not linked: trusted=%d cast=%d", pid, pidOf(t, db, cast.ID))
	}
}

func TestRebuildIdentitiesPropagatesReconcileError(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("REBUILD-005").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("a1").SetName("X").AddMovieIDs(m.ID).SaveX(ctx)
	db.Actor.Create().SetProvider("javbus").SetSourceID("a2").SetName("Z").AddMovieIDs(m.ID).SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("a3").SetName("X（Z）").AddMovieIDs(m.ID).SaveX(ctx)

	injected := errors.New("injected reconcile failure")
	updates := 0
	db.ActorProfile.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if m.Op() == ent.OpUpdateOne {
				updates++
				return nil, injected
			}
			return next.Mutate(ctx, m)
		})
	})
	svc := New(db, nil, "", nil)
	profiles, err := svc.rebuildIdentities(ctx, 1)
	if !errors.Is(err, injected) || profiles != 0 || updates != 1 {
		t.Fatalf("profiles=%d updates=%d err=%v", profiles, updates, err)
	}
	if n := db.ActorProfile.Query().CountX(ctx); n != 2 {
		t.Fatalf("profiles after failed reconcile = %d, want committed rebuild profiles", n)
	}
}

// A cancelled rebuild leaves the old actor identity model untouched.
func TestRebuildIdentitiesRollsBackOnCancelledContext(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	m := db.Movie.Create().SetCode("REBUILD-004").SaveX(ctx)
	profile := db.ActorProfile.Create().SetMatchKey("x").SetName("X").SaveX(ctx)
	db.Actor.Create().SetProvider("fanza").SetSourceID("a1").SetName("X").SetProfileID(profile.ID).AddMovieIDs(m.ID).SaveX(ctx)
	db.ActorAlias.Create().SetActorID(profile.ID).SetAlias("X").SetNormalized("x").SaveX(ctx)

	svc := New(db, nil, "", nil)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.rebuildIdentities(cancelled, 1); err == nil {
		t.Fatal("cancelled rebuild succeeded")
	}
	if n := db.ActorProfile.Query().CountX(ctx); n != 1 {
		t.Fatalf("profiles = %d, want the old profile", n)
	}
	if n := db.ActorAlias.Query().CountX(ctx); n != 1 {
		t.Fatalf("aliases = %d, want the old alias", n)
	}
}

// A warmed settings cache still reflects an update, and a fresh service reads
// the persisted switches.
func TestActorSettingsCacheRefresh(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	svc := New(db, nil, "", nil)
	if _, err := svc.Settings(ctx); err != nil {
		t.Fatal(err)
	}
	updated := []domain.SourceToggle{
		{ID: "avactress", Enabled: false},
		{ID: "minnano-av", Enabled: true},
		{ID: "gfriends", Enabled: false},
	}
	if err := svc.UpdateSettings(ctx, updated); err != nil {
		t.Fatal(err)
	}
	for name, service := range map[string]*Service{"updated": svc, "fresh": New(db, nil, "", nil)} {
		settings, err := service.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(settings) != len(updated) {
			t.Fatalf("%s settings = %+v", name, settings)
		}
		for i, item := range updated {
			if settings[i] != item {
				t.Fatalf("%s settings = %+v", name, settings)
			}
		}
	}
}

// applyProfiles batches every provider's images into one write and keeps the
// avatar-first, provider-ordered position sequence; repeating it adds nothing.
func TestApplyProfilesBatchesImagesAndAliases(t *testing.T) {
	ctx := t.Context()
	db := openDB(t)
	profile := db.ActorProfile.Create().SetMatchKey("x").SetName("X").SaveX(ctx)
	svc := New(db, nil, "", nil)
	found := []providerProfile{
		{name: "alpha", profile: &Profile{Name: "X", Summary: "bio", Avatar: "a-avatar", Aliases: []string{"X Alias"}, Images: []string{"a1", "a2"}}},
		{name: "beta", profile: &Profile{Avatar: "b-avatar", Images: []string{"b1"}}},
	}
	for round, wantAdded := range []int{2, 0} {
		added, blocked, err := svc.applyProfiles(ctx, profile.ID, found)
		if err != nil || blocked || added != wantAdded {
			t.Fatalf("round %d: added=%d blocked=%v err=%v", round, added, blocked, err)
		}
	}
	images := db.ActorImage.Query().
		Where(actorimage.HasActorWith(actorprofile.ID(profile.ID))).
		Order(ent.Asc(actorimage.FieldPosition)).
		AllX(ctx)
	want := []struct{ provider, url, role string }{
		{"alpha", "a-avatar", "avatar"},
		{"alpha", "a1", "gallery"},
		{"alpha", "a2", "gallery"},
		{"beta", "b-avatar", "avatar"},
		{"beta", "b1", "gallery"},
	}
	if len(images) != len(want) {
		t.Fatalf("images = %d, want %d", len(images), len(want))
	}
	for i, expected := range want {
		got := images[i]
		if got.Provider != expected.provider || got.URL != expected.url || got.Role != expected.role || got.Position != i {
			t.Fatalf("image %d = %+v, want %+v at position %d", i, got, expected, i)
		}
	}
	if n := db.ActorAlias.Query().Where(actoralias.HasActorWith(actorprofile.ID(profile.ID))).CountX(ctx); n != 2 {
		t.Fatalf("aliases = %d, want 2", n)
	}
}
