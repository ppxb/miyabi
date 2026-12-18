package emby

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/gfriends"
)

type mediaFetcherFunc func(context.Context, string) (domain.Media, error)

func (f mediaFetcherFunc) Image(ctx context.Context, candidate domain.ImageCandidate) (domain.Media, error) {
	return f(ctx, candidate.URL)
}

func TestActorSync_FindAvatarFallsBackToJavDBMedia(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Client.Actor.Create().SetProvider("javdb").SetSourceID("actor-1").SetName("三上悠亜").
		SetAvatar("https://c0.jdbstatic.com/avatars/actor-1.jpg").ExecX(t.Context())

	svc := &actorSync{db: store.Client}
	want := domain.Media{ContentType: "image/png", Body: []byte("decoded")}
	media := mediaFetcherFunc(func(_ context.Context, rawURL string) (domain.Media, error) {
		if rawURL != "https://c0.jdbstatic.com/avatars/actor-1.jpg" {
			t.Errorf("fetched %q", rawURL)
		}
		return want, nil
	})
	got, found, err := svc.findAvatar(t.Context(), nil, media, "三上悠亜", testCatalog(t, svc))
	if err != nil || !found || got.ContentType != want.ContentType || !bytes.Equal(got.Body, want.Body) {
		t.Fatalf("findAvatar = %+v, %v", got, found)
	}
	if _, found, err := svc.findAvatar(t.Context(), nil, media, "未知演员", testCatalog(t, svc)); found || err != nil {
		t.Fatal("unknown actor produced an avatar")
	}
}

func TestActorSync_FindAvatarSkipsEmptyAvatarRows(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Client.Actor.Create().SetProvider("javdb").SetSourceID("empty-avatar").SetName("Fixture Actor").SetAvatar("").ExecX(t.Context())
	store.Client.Actor.Create().SetProvider("avmoo").SetSourceID("with-avatar").SetName("Fixture Actor").
		SetAvatar("https://file.netcdn.space/avatar/fixture.jpg").ExecX(t.Context())

	svc := &actorSync{db: store.Client}
	media := mediaFetcherFunc(func(_ context.Context, rawURL string) (domain.Media, error) {
		if rawURL != "https://file.netcdn.space/avatar/fixture.jpg" {
			t.Errorf("fetched %q", rawURL)
		}
		return domain.Media{ContentType: "image/jpeg", Body: []byte("avatar")}, nil
	})
	got, found, err := svc.findAvatar(t.Context(), nil, media, "Fixture Actor", testCatalog(t, svc))
	if err != nil || !found || string(got.Body) != "avatar" {
		t.Fatalf("findAvatar = %+v, found=%v err=%v", got, found, err)
	}
}

func TestActorSync_FindAvatarTriesLaterActorRows(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Client.Actor.Create().SetProvider("javdb").SetSourceID("broken-avatar").SetName("Fallback Actor").
		SetAvatar("https://broken.example/avatar.jpg").ExecX(t.Context())
	store.Client.Actor.Create().SetProvider("avmoo").SetSourceID("working-avatar").SetName("Fallback Actor").
		SetAvatar("https://file.netcdn.space/avatar/fallback.jpg").ExecX(t.Context())

	svc := &actorSync{db: store.Client}
	media := mediaFetcherFunc(func(_ context.Context, rawURL string) (domain.Media, error) {
		if rawURL == "https://broken.example/avatar.jpg" {
			return domain.Media{}, errors.New("broken avatar")
		}
		if rawURL != "https://file.netcdn.space/avatar/fallback.jpg" {
			t.Errorf("fetched %q", rawURL)
		}
		return domain.Media{ContentType: "image/jpeg", Body: []byte("fallback")}, nil
	})
	got, found, err := svc.findAvatar(t.Context(), nil, media, "Fallback Actor", testCatalog(t, svc))
	if err != nil || !found || string(got.Body) != "fallback" {
		t.Fatalf("findAvatar = %+v, found=%v err=%v", got, found, err)
	}
}

type avatarResolverFunc func(context.Context, int) (domain.Media, bool, error)

func (f avatarResolverFunc) Avatar(ctx context.Context, pid int) (domain.Media, bool, error) {
	return f(ctx, pid)
}

func testCatalog(t *testing.T, svc *actorSync) *actorCatalog {
	t.Helper()
	catalog, err := svc.loadCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

// A known actor uses the app's own avatar chain, so Emby shows what the UI shows.
func TestActorSync_FindAvatarUsesAppChainForKnownProfile(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile := store.Client.ActorProfile.Create().SetMatchKey("yua").SetName("三上悠亜").SaveX(ctx)
	store.Client.Actor.Create().SetProvider("fanza").SetSourceID("a1").SetName("三上悠亜").
		SetProfileID(profile.ID).SetAvatar("https://scraped.example/a.jpg").ExecX(ctx)

	svc := &actorSync{db: store.Client, avatars: avatarResolverFunc(func(_ context.Context, pid int) (domain.Media, bool, error) {
		if pid != profile.ID {
			t.Errorf("profile %d, want %d", pid, profile.ID)
		}
		return domain.Media{ContentType: "image/png", Body: []byte("profile-avatar")}, true, nil
	})}
	media := mediaFetcherFunc(func(context.Context, string) (domain.Media, error) {
		t.Error("scraped avatar used instead of the app chain")
		return domain.Media{}, nil
	})
	got, found, err := svc.findAvatar(ctx, nil, media, "三上悠亜", testCatalog(t, svc))
	if err != nil || !found || string(got.Body) != "profile-avatar" {
		t.Fatalf("findAvatar = %+v, found=%v err=%v", got, found, err)
	}
}

// The exported NFO carries the profile's canonical name, which a renamed
// profile keeps even when no actor row uses it.
func TestActorSync_FindAvatarMatchesRenamedProfile(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile := store.Client.ActorProfile.Create().SetMatchKey("瀬戸環奈").SetName("瀬戸環奈").SaveX(ctx)
	store.Client.ActorAlias.Create().SetActorID(profile.ID).SetAlias("Kanna Seto").SetNormalized("kannaseto").SaveX(ctx)
	store.Client.Actor.Create().SetProvider("duga").SetSourceID("e1").SetName("Kanna Seto").
		SetProfileID(profile.ID).ExecX(ctx)

	svc := &actorSync{db: store.Client, avatars: avatarResolverFunc(func(_ context.Context, pid int) (domain.Media, bool, error) {
		if pid != profile.ID {
			t.Errorf("profile %d, want %d", pid, profile.ID)
		}
		return domain.Media{ContentType: "image/png", Body: []byte("renamed-profile-avatar")}, true, nil
	})}
	media := mediaFetcherFunc(func(context.Context, string) (domain.Media, error) {
		t.Error("scraped avatar used instead of the app chain")
		return domain.Media{}, nil
	})
	got, found, err := svc.findAvatar(ctx, nil, media, "瀬戸環奈", testCatalog(t, svc))
	if err != nil || !found || string(got.Body) != "renamed-profile-avatar" {
		t.Fatalf("findAvatar = %+v, found=%v err=%v", got, found, err)
	}
}

// The avatar scraped with the movie stays the last resort when the app chain
// has nothing for the profile.
func TestActorSync_FindAvatarFallsBackWhenProfileHasNoAvatar(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profile := store.Client.ActorProfile.Create().SetMatchKey("yua").SetName("三上悠亜").SaveX(ctx)
	store.Client.Actor.Create().SetProvider("fanza").SetSourceID("a1").SetName("三上悠亜").
		SetProfileID(profile.ID).SetAvatar("https://scraped.example/a.jpg").ExecX(ctx)

	svc := &actorSync{db: store.Client, avatars: avatarResolverFunc(func(context.Context, int) (domain.Media, bool, error) {
		return domain.Media{}, false, nil
	})}
	media := mediaFetcherFunc(func(_ context.Context, rawURL string) (domain.Media, error) {
		if rawURL != "https://scraped.example/a.jpg" {
			t.Errorf("fetched %q", rawURL)
		}
		return domain.Media{ContentType: "image/jpeg", Body: []byte("scraped")}, nil
	})
	got, found, err := svc.findAvatar(ctx, nil, media, "三上悠亜", testCatalog(t, svc))
	if err != nil || !found || string(got.Body) != "scraped" {
		t.Fatalf("findAvatar = %+v, found=%v err=%v", got, found, err)
	}
}

func TestActorSync_NegativeCache(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	svc := &actorSync{db: store.Client}
	actorName := "nonexistent-actor"

	// Initially not cached
	if svc.isAvatarNotFound(actorName) {
		t.Fatal("expected actor not in negative cache initially")
	}

	callCount := 0
	media := mediaFetcherFunc(func(_ context.Context, _ string) (domain.Media, error) {
		callCount++
		return domain.Media{}, nil
	})

	// First lookup: not found, marks negative cache
	_, found, err := svc.findAvatar(t.Context(), nil, media, actorName, testCatalog(t, svc))
	if err != nil || found {
		t.Fatal("expected avatar not found")
	}
	svc.markAvatarNotFound(t.Context(), personItem{Name: actorName})

	if !svc.isAvatarNotFound(actorName) {
		t.Fatal("expected actor to be in negative cache after marking")
	}

	// Now add actor to DB
	store.Client.Actor.Create().SetProvider("javdb").SetSourceID("act-new").SetName(actorName).
		SetAvatar("https://example.com/avatar.jpg").ExecX(t.Context())

	// Second lookup: hits negative cache, does not query DB or media fetcher
	_, found, err = svc.findAvatar(t.Context(), nil, media, actorName, testCatalog(t, svc))
	if found {
		t.Fatal("expected negative cache to return false without looking up")
	}
	if callCount != 0 {
		t.Fatalf("expected 0 media calls due to negative cache, got %d", callCount)
	}

	// Clear negative cache
	svc.clearCache()
	if svc.isAvatarNotFound(actorName) {
		t.Fatal("expected negative cache cleared")
	}

	// Third lookup: cache cleared, finds actor
	_, found, err = svc.findAvatar(t.Context(), nil, media, actorName, testCatalog(t, svc))
	if !found {
		t.Fatal("expected avatar found after clearing negative cache")
	}
	if callCount != 1 {
		t.Fatalf("expected 1 media call after cache cleared, got %d", callCount)
	}
}

func TestAvatarSyncProbesOnlyUnverifiedTags(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var probes, runs atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Persons":
			tag := "first"
			if runs.Add(1) >= 3 {
				tag = "changed"
			}
			io.WriteString(w, `{"Items":[{"Id":"a","Name":"A","PrimaryImageTag":"`+tag+`"},{"Id":"b","Name":"B","ImageTags":{"Primary":"first"}}]}`)
		case "/Items/a/Images", "/Items/b/Images":
			probes.Add(1)
			if runs.Load() == 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			io.WriteString(w, `[{"ImageType":"Primary","Width":80,"Height":120}]`)
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
	}))
	defer server.Close()
	svc := newActorSync(store.Client, newEmbyClient(), nil, nil, nil, nil)
	defer svc.close()
	svc.avatarNotFound["expired"] = avatarMiss{expiresAt: time.Now().Add(-time.Minute)}
	svc.markAvatarNotFound(t.Context(), personItem{Name: "missing"})
	svc.markAvatarNotFound(t.Context(), personItem{ID: "a", Name: "A", PrimaryImageTag: "broken"})
	check := func(want int32) {
		t.Helper()
		probes.Store(0)
		if _, err := svc.syncAvatars(t.Context(), Config{ServerURL: server.URL}); err != nil {
			t.Fatal(err)
		}
		if got := probes.Load(); got != want {
			t.Fatalf("sync %d: probes=%d, want %d", runs.Load(), got, want)
		}
	}
	check(2)
	if _, found := svc.avatarNotFound["expired"]; found || svc.isAvatarNotFound("A") || !svc.isAvatarNotFound("missing") {
		t.Fatal("only unexpired misses with matching tags should survive")
	}
	check(0)
	check(1) // The changed image cannot be verified yet.
	check(1) // Retry the same tag after the temporary error.
	check(0)
	svc.reconfigure(true)
	check(2)
}

func TestAvatarFailureIsRetriedOnNextSync(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Client.Actor.Create().SetProvider("javdb").SetSourceID("retry-actor").SetName("Retry Actor").SetAvatar("https://example.com/avatar.jpg").ExecX(t.Context())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/Persons" {
			_, _ = io.WriteString(w, `{"Items":[{"Id":"person-1","Name":"Retry Actor"}]}`)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	calls := 0
	media := mediaFetcherFunc(func(context.Context, string) (domain.Media, error) {
		calls++
		if calls == 1 {
			return domain.Media{}, errors.New("temporary network failure")
		}
		return domain.Media{ContentType: "image/png", Body: []byte("avatar")}, nil
	})
	svc, err := NewService(t.Context(), store.Client, Config{Enabled: true, ServerURL: server.URL, APIKey: "test"}, Dependencies{Media: media})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	if _, err := svc.actors.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if svc.actors.isAvatarNotFound("Retry Actor") {
		t.Fatal("temporary failure cached as missing")
	}
	count, err := svc.actors.run(t.Context())
	if err != nil || count != 1 || calls != 2 {
		t.Fatalf("retry uploaded=%d calls=%d err=%v", count, calls, err)
	}
}

type avatarTransport func(*http.Request) (*http.Response, error)

func (f avatarTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAvatarSyncRepairsBrokenImagesAndPreservesHealthyOrUnverifiableImages(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.Client.Actor.Create().SetProvider("javdb").SetSourceID("fallback").SetName("Fallback").SetAvatar("https://cdn.example/encoded.jpg").ExecX(t.Context())
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gfriends_tree.json"), []byte(`{"Content":{"S":{"Broken.jpg":"broken.png"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	downloads := 0
	g := gfriends.New(dir, &http.Client{Transport: avatarTransport(func(r *http.Request) (*http.Response, error) {
		downloads++
		if !strings.HasSuffix(r.URL.Path, "/Content/S/broken.png") {
			t.Errorf("unexpected avatar download: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body.Bytes()))}, nil
	})})
	uploads := map[string]int{}
	var uploadsMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Persons":
			io.WriteString(w, `{"Items":[{"Id":"healthy","Name":"Healthy","ImageTags":{"Primary":"tag"}},{"Id":"broken","Name":"Broken","PrimaryImageTag":"bad"},{"Id":"fallback","Name":"Fallback"},{"Id":"unavailable","Name":"Unavailable","ImageTags":{"Primary":"tag"}}]}`)
		case "/Items/healthy/Images":
			io.WriteString(w, `[{"ImageType":"Primary","Width":2,"Height":3,"Size":0}]`)
		case "/Items/broken/Images":
			io.WriteString(w, `[{"ImageType":"Primary","Size":0}]`)
		case "/Items/unavailable/Images":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/Items/broken/Images/Primary", "/Items/fallback/Images/Primary":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "image/png" {
				t.Error("incorrect avatar upload")
			}
			uploaded, _ := io.ReadAll(r.Body)
			decoded, err := base64.StdEncoding.DecodeString(string(uploaded))
			if err != nil {
				t.Errorf("upload body is not base64: %v", err)
			} else if !bytes.Equal(decoded, body.Bytes()) {
				t.Error("upload body differs from avatar bytes")
			}
			if _, err := png.Decode(bytes.NewReader(decoded)); err != nil {
				t.Error(err)
			}
			uploadsMu.Lock()
			uploads[r.URL.Path]++
			uploadsMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	fallbacks := 0
	media := mediaFetcherFunc(func(_ context.Context, address string) (domain.Media, error) {
		fallbacks++
		if address != "https://cdn.example/encoded.jpg" {
			t.Errorf("wrong fallback source: %s", address)
		}
		return domain.Media{ContentType: "image/png", Body: body.Bytes()}, nil
	})
	cfg := Config{Enabled: true, ServerURL: server.URL, APIKey: "key"}
	sync := newActorSync(store.Client, newEmbyClient(), func() Config { return cfg }, g, media, nil)
	defer sync.close()
	count, err := sync.run(t.Context())
	if err != nil || count != 2 || downloads != 1 || fallbacks != 1 {
		t.Fatalf("uploaded=%d downloads=%d fallbacks=%d err=%v", count, downloads, fallbacks, err)
	}
	uploadsMu.Lock()
	defer uploadsMu.Unlock()
	if len(uploads) != 2 || uploads["/Items/broken/Images/Primary"] != 1 || uploads["/Items/fallback/Images/Primary"] != 1 {
		t.Fatalf("unexpected uploads: %v", uploads)
	}
}
