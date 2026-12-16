package metadata

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
)

type sourceStub struct {
	id       string
	calls    atomic.Int32
	supports func(string) bool
	fetch    func(context.Context, string) (domain.MovieMetadata, error)
}

func (s *sourceStub) ID() string { return s.id }
func (s *sourceStub) Supports(code string) bool {
	return s.supports == nil || s.supports(code)
}
func (s *sourceStub) Fetch(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	s.calls.Add(1)
	return s.fetch(ctx, ref.Code)
}
func (*sourceStub) Media(context.Context, string) (domain.Media, error) { return domain.Media{}, nil }
func (s *sourceStub) Policy() SourcePolicy                              { return sourcePolicy(s.id) }

// sourcePolicy mirrors the production policies for the stub's known source IDs.
func sourcePolicy(id string) SourcePolicy {
	switch id {
	case "fanza":
		p := DefaultSourcePolicy()
		p.Order, p.Supplemental = -3, false
		return p
	case "fc2", "onepondo", "caribbeancom":
		p := DefaultSourcePolicy()
		p.Official = true
		return p
	case "avwho":
		p := DefaultSourcePolicy()
		p.Order, p.Timeout = -2, 12*time.Second
		return p
	case "javdb":
		p := DefaultSourcePolicy()
		p.Order, p.Timeout, p.Supplemental, p.PlotFallback = -1, 8*time.Second, false, true
		return p
	case "avmoo":
		p := DefaultSourcePolicy()
		p.Timeout = 12 * time.Second
		return p
	case "freejavbt":
		p := DefaultSourcePolicy()
		p.Order = 1
		return p
	}
	return DefaultSourcePolicy()
}
func fixture(provider, code, title string) domain.MovieMetadata {
	return domain.MovieMetadata{Detail: domain.MovieDetail{Movie: domain.Movie{Code: code, Title: title, Sources: []domain.SourceID{{Provider: provider, ID: code}}}}}
}

func TestJavDBDetailReplacesAnonymousMissAndReusesConfirmedMetadata(t *testing.T) {
	source := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return fixture("javdb", code, "Found"), nil
	}}
	s := newTestService(t, source)
	ctx := t.Context()
	s.db.MetadataCache.Create().SetProvider("javdb").SetCode("ABP-123").SetExpiresAt(time.Now().Add(time.Hour)).ExecX(ctx)
	for _, search := range []bool{true, false} {
		result, err := s.Resolve(ctx, domain.MovieRef{Code: "ABP-123", SearchJavDB: search})
		if err != nil || result.Detail.Title != "Found" || source.calls.Load() != 1 {
			t.Fatalf("search=%v calls=%d result=%+v err=%v", search, source.calls.Load(), result, err)
		}
	}
}

func TestExplicitJavDBIDOverridesDifferentCachedID(t *testing.T) {
	source := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		result := fixture("javdb", code, "Confirmed")
		result.Detail.ID = "current"
		result.Detail.Sources[0].ID = "current"
		return result, nil
	}}
	s := newTestService(t, source)
	ctx := t.Context()
	for i, code := range []string{"ABP-123", "ABP-124"} {
		previous := fixture("javdb", code, "Previous")
		previous.Detail.ID = "old"
		s.db.MetadataCache.Create().SetProvider("javdb").SetCode(code).SetResult(&previous).SetExpiresAt(time.Now().Add(time.Hour)).ExecX(ctx)
		var prefetched map[string]*ent.MetadataCache
		if i == 0 {
			prefetched = s.prefetchLayer(ctx, []string{code}, false)
		}
		got, err := s.fetch(ctx, source, domain.MovieRef{Code: code, JavdbID: "current"}, prefetched)
		if err != nil || got.Detail.ID != "current" {
			t.Fatalf("code=%s id=%s err=%v", code, got.Detail.ID, err)
		}
	}
}

func TestRefreshBypassesSuccessfulAndMissingSourceCaches(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "miss"}[missing], func(t *testing.T) {
			fresh := false
			source := &sourceStub{id: "official", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
				if missing && !fresh {
					return domain.MovieMetadata{}, ErrNotFound
				}
				title := "Old title"
				if fresh {
					title = "New title"
				}
				return fixture("official", code, title), nil
			}}
			s := newTestService(t, source)
			_, _ = s.Resolve(t.Context(), domain.MovieRef{Code: "EBWH-367"})
			fresh = true
			m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "EBWH-367", Refresh: true})
			if err != nil || m.Detail.Title != "New title" || source.calls.Load() != 2 {
				t.Fatalf("refresh used cached metadata: %+v %v", m, err)
			}
			m, err = s.Resolve(t.Context(), domain.MovieRef{Code: "EBWH-367"})
			if err != nil || m.Detail.Title != "New title" || source.calls.Load() != 2 {
				t.Fatal("fresh result not saved for ordinary requests")
			}
		})
	}
}

func TestRefreshAcceptsCompleteOfficialDataWhenJavDBFails(t *testing.T) {
	official := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("fanza", code), nil
	}}
	catalogue := &sourceStub{id: "javdb", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, context.DeadlineExceeded
	}}
	s := newTestService(t, official, catalogue)
	m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "IPZZ-960", Refresh: true})
	if err != nil || m.Detail.Code != "IPZZ-960" || m.Detail.Title != "fanza title" {
		t.Fatalf("complete official result rejected: %+v %v", m, err)
	}
}

func TestSourceFailuresExposeOnlySourceNamesAndKeepDiagnosticCauses(t *testing.T) {
	cause := &domain.RetryError{Cause: errors.New("Get https://source.example/private/path: proxyconnect tcp: connection refused")}
	for _, names := range [][]string{{"fanza"}, {"fanza", "javdb"}} {
		t.Run(strings.Join(names, "+"), func(t *testing.T) {
			var sources []Source
			for _, name := range names {
				sources = append(sources, &sourceStub{id: name, fetch: func(context.Context, string) (domain.MovieMetadata, error) {
					return domain.MovieMetadata{}, cause
				}})
			}
			s := newTestService(t, sources...)
			_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "042126_100", Refresh: true})
			want := "刮削来源查询失败: " + strings.Join(names, "、") + "，请检查网络和代理设置"
			if domain.PublicMessage(err) != want || !errors.Is(err, cause) || !strings.Contains(err.Error(), "proxyconnect tcp") {
				t.Fatalf("incorrect public message or lost diagnostics: %v", err)
			}
			if _, retry := domain.RetryDelay(err); !retry {
				t.Fatal("simplified message changed retry classification")
			}
		})
	}
}

func completeFixture(provider, code string) domain.MovieMetadata {
	m := fixture(provider, code, provider+" title")
	m.Detail.ReleaseDate, m.Detail.Duration = "2026-01-01", 120
	m.Detail.Cover = provider + " cover"
	m.Detail.Actors = []domain.Actor{{Provider: provider, ID: "actor", Name: "Actor"}}
	m.Detail.Maker = &domain.Maker{Provider: provider, ID: "maker", Name: "Studio"}
	m.Detail.Tags = []domain.Tag{{Provider: provider, ID: "tag", Name: "Genre"}}
	m.Detail.Magnets = []domain.Magnet{{Hash: "1111111111111111111111111111111111111111", Sources: []string{domain.MagnetSourceJavDB}}}
	m.Images = []domain.ImageCandidate{{Provider: provider, URL: "cover", Role: "cover"}, {Provider: provider, URL: "preview", Role: "preview"}}
	return m
}

func TestCompleteOfficialMetadataStillQueriesJavDBAndReusesCache(t *testing.T) {
	primary := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("fanza", code), nil
	}}
	fallback := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("javdb", code), nil
	}}
	s := newTestService(t, primary, fallback)
	for range 2 {
		m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
		if err != nil || m.Detail.Title != "fanza title" || m.Detail.ID != "ABP-123" || m.Detail.Actors[0].Provider != "fanza" || m.Detail.Tags[0].Provider != "fanza" {
			t.Fatalf("result=%+v err=%v", m, err)
		}
	}
	if primary.calls.Load() != 1 || fallback.calls.Load() != 1 {
		t.Fatal("catalogue identity was skipped or source cache was not reused")
	}
	for range 2 {
		if _, err := s.Fallback(t.Context(), domain.MovieRef{Code: "ABP-123"}); err != nil {
			t.Fatal(err)
		}
	}
	if fallback.calls.Load() != 1 {
		t.Fatal("image fallback did not reuse source cache")
	}
	if err := s.UpdateSettings(t.Context(), []domain.SourceToggle{{ID: "fanza", Enabled: true}, {ID: "javdb", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fallback(t.Context(), domain.MovieRef{Code: "ABP-123"}); err == nil {
		t.Fatal("disabled javdb should not be used as a fallback")
	}
}

func TestResolveAbandonsSlowSupplementalAfterRequiredFieldsComplete(t *testing.T) {
	official := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("fanza", code), nil
	}}
	catalogue := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("javdb", code), nil
	}}
	slow := &sourceStub{id: "slow", fetch: func(ctx context.Context, _ string) (domain.MovieMetadata, error) {
		<-ctx.Done()
		return domain.MovieMetadata{}, ctx.Err()
	}}

	s := newTestService(t, official, catalogue, slow)
	start := time.Now()
	result, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("slow supplemental source was not abandoned: %v", elapsed)
	}
	if slow.calls.Load() != 1 {
		t.Fatalf("slow source calls = %d, want 1", slow.calls.Load())
	}
	if len(result.Detail.Magnets) != 1 || result.Detail.Magnets[0].Hash != "1111111111111111111111111111111111111111" {
		t.Fatalf("magnets = %+v", result.Detail.Magnets)
	}
}

func TestPrefetchLayerLoadsEveryProviderAndSkipsRefresh(t *testing.T) {
	s := newTestService(t, &sourceStub{id: "fanza"})
	for _, provider := range []string{"fanza", "javdb"} {
		cached := fixture(provider, "ABP-123", provider+" title")
		if err := s.db.MetadataCache.Create().SetProvider(provider).SetCode("ABP-123").
			SetResult(&cached).SetExpiresAt(time.Now().Add(time.Hour)).Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	prefetched := s.prefetchLayer(t.Context(), []string{"ABP-123"}, false)
	if len(prefetched) != 2 || prefetched["fanza:ABP-123"] == nil || prefetched["javdb:ABP-123"] == nil {
		t.Fatalf("prefetched = %v, want both providers", prefetched)
	}
	if got := s.prefetchLayer(t.Context(), []string{"ABP-123"}, true); got != nil {
		t.Fatalf("refresh prefetched %v, want nil", got)
	}
}

func TestResolveLayerUsesPrefetchedCache(t *testing.T) {
	// The stub returns a different title, so a test only passes when the
	// prefetched entry answers the call instead of the source or the database.
	source := func(title string) *sourceStub {
		return &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
			return fixture("fanza", code, title), nil
		}}
	}

	t.Run("hit", func(t *testing.T) {
		src := source("source title")
		s := newTestService(t, src)
		cached := fixture("fanza", "ABP-123", "cached title")
		prefetched := map[string]*ent.MetadataCache{
			"fanza:ABP-123": {Provider: "fanza", Code: "ABP-123", Result: &cached, ExpiresAt: time.Now().Add(time.Hour)},
		}
		got, err := s.resolveLayer(t.Context(), src, domain.MovieRef{Code: "ABP-123"}, []string{"ABP-123"}, prefetched)
		if err != nil || got.Detail.Title != "cached title" {
			t.Fatalf("result = %+v, err = %v", got, err)
		}
		if src.calls.Load() != 0 {
			t.Fatalf("source calls = %d, want 0", src.calls.Load())
		}
	})

	t.Run("negative", func(t *testing.T) {
		src := source("source title")
		s := newTestService(t, src)
		prefetched := map[string]*ent.MetadataCache{
			"fanza:ABP-123": {Provider: "fanza", Code: "ABP-123", ExpiresAt: time.Now().Add(time.Hour)},
		}
		if _, err := s.resolveLayer(t.Context(), src, domain.MovieRef{Code: "ABP-123"}, []string{"ABP-123"}, prefetched); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if src.calls.Load() != 0 {
			t.Fatalf("source calls = %d, want 0", src.calls.Load())
		}
	})

	t.Run("same-layer timeout", func(t *testing.T) {
		src := &sourceStub{id: "javdb", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
			return domain.MovieMetadata{}, context.DeadlineExceeded
		}}
		s := newTestService(t, src)
		const code, other = "050826-001", "PONDO-050826-001"
		cached := fixture(src.id, code, "cached title")
		ref := domain.MovieRef{Code: code, JavdbID: code}
		cached.Detail.ID = ref.JavdbID
		prefetched := map[string]*ent.MetadataCache{
			"javdb:" + code: {Provider: src.id, Code: code, Result: &cached, ExpiresAt: time.Now().Add(time.Hour)},
		}
		for _, codes := range [][]string{{code, other}, {other, code}} {
			got, err := s.resolveLayer(t.Context(), src, ref, codes, prefetched)
			if err != nil || got.Detail.Code != code {
				t.Fatalf("same-layer match lost for %v: %v", codes, err)
			}
		}
	})

	t.Run("expired entry falls back to the source", func(t *testing.T) {
		src := source("fresh title")
		s := newTestService(t, src)
		stale := fixture("fanza", "ABP-123", "stale title")
		prefetched := map[string]*ent.MetadataCache{
			"fanza:ABP-123": {Provider: "fanza", Code: "ABP-123", Result: &stale, ExpiresAt: time.Now().Add(-time.Minute)},
		}
		got, err := s.resolveLayer(t.Context(), src, domain.MovieRef{Code: "ABP-123"}, []string{"ABP-123"}, prefetched)
		if err != nil || got.Detail.Title != "fresh title" {
			t.Fatalf("result = %+v, err = %v", got, err)
		}
		if src.calls.Load() != 1 {
			t.Fatalf("source calls = %d, want 1", src.calls.Load())
		}
	})

	t.Run("closed service still cancels", func(t *testing.T) {
		src := source("source title")
		s := newTestService(t, src)
		cached := fixture("fanza", "ABP-123", "cached title")
		prefetched := map[string]*ent.MetadataCache{
			"fanza:ABP-123": {Provider: "fanza", Code: "ABP-123", Result: &cached, ExpiresAt: time.Now().Add(time.Hour)},
		}
		s.Close()
		if _, err := s.resolveLayer(t.Context(), src, domain.MovieRef{Code: "ABP-123"}, []string{"ABP-123"}, prefetched); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if src.calls.Load() != 0 {
			t.Fatalf("source calls = %d, want 0", src.calls.Load())
		}
	})
}

func TestOfficialMetadataWinsAndJavDBConfirmsIdentity(t *testing.T) {
	primary := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return fixture("fanza", code, "Official title"), nil
	}}
	fallback := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := completeFixture("javdb", code)
		m.Detail.Sources[0].ID = "catalogue-id"
		return m, nil
	}}
	s := newTestService(t, primary, fallback)
	m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
	if err != nil || m.Detail.Title != "Official title" || m.Detail.ID != "catalogue-id" || m.Detail.FieldSources["title"] != "fanza" || m.Detail.FieldSources["actors"] != "javdb" {
		t.Fatalf("merge=%+v err=%v", m, err)
	}
	if primary.calls.Load() != 1 || fallback.calls.Load() != 1 {
		t.Fatalf("sources were not all queried: primary=%d javdb=%d", primary.calls.Load(), fallback.calls.Load())
	}
}

func TestOfficialMetadataRemainsUsableWithoutJavDB(t *testing.T) {
	for _, failure := range []error{ErrNotFound, errors.New("network unavailable")} {
		t.Run(failure.Error(), func(t *testing.T) {
			primary := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
				return completeFixture("fanza", code), nil
			}}
			catalogue := &sourceStub{id: "javdb", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
				return domain.MovieMetadata{}, failure
			}}
			s := newTestService(t, primary, catalogue)
			m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
			if err != nil || m.Detail.ID != "" || m.Detail.Title != "fanza title" || len(m.Detail.PreviewImages) != 1 || m.Detail.Tags[0].Provider != "fanza" {
				t.Fatalf("official metadata lost: %+v %v", m, err)
			}
		})
	}
}

func TestStrongerJavDBIdentityWinsBeforeAnySourceDowngrade(t *testing.T) {
	primary := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		if code == "118ABP-123" {
			return domain.MovieMetadata{}, ErrNotFound
		}
		return completeFixture("fanza", code), nil
	}}
	fallback := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("javdb", code), nil
	}}
	s := newTestService(t, primary, fallback)
	m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "118ABP-123"})
	if err != nil || m.Detail.Code != "118ABP-123" || m.Detail.Sources[0].Provider != "javdb" || primary.calls.Load() != 1 {
		t.Fatalf("strong identity lost: %+v %v", m, err)
	}
}

func TestPrimaryFailureCanUseSameIdentityFallbackButNeverWeakerIdentity(t *testing.T) {
	primary := &sourceStub{id: "fanza", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, errors.New("network unavailable")
	}}
	fallback := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("javdb", code), nil
	}}
	s := newTestService(t, primary, fallback)
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "118ABP-123"}); err != nil {
		t.Fatal(err)
	}
	fallback.fetch = func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, ErrNotFound
	}
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "118ABP-124"}); err == nil {
		t.Fatal("network failure became a weaker match")
	}
	if primary.calls.Load() != 2 || fallback.calls.Load() != 2 {
		t.Fatal("weaker layers were queried after network failure")
	}
}

func TestFANZAFirstAndJavDBSecondSurviveSavedSettings(t *testing.T) {
	old := newTestService(t, &sourceStub{id: "fc2"})
	if err := old.UpdateSettings(t.Context(), []domain.SourceToggle{{ID: "fc2", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	s, err := New(t.Context(), old.db, &sourceStub{id: "fanza"}, &sourceStub{id: "fc2"}, &sourceStub{id: "javdb"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	want := []domain.SourceToggle{{ID: "fanza", Enabled: true}, {ID: "javdb", Enabled: true}, {ID: "fc2", Enabled: false}}
	if !reflect.DeepEqual(s.Settings(), want) {
		t.Fatalf("order=%v", s.Settings())
	}
	reversed := []domain.SourceToggle{want[1], want[0], want[2]}
	if err := s.UpdateSettings(t.Context(), reversed); err == nil {
		t.Fatal("FANZA can lose its priority")
	}
}

func TestJavDBHonorsSavedSwitch(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := database.SaveSetting(t.Context(), store.Client, "metadata.sources", []domain.SourceToggle{
		{ID: "javdb", Enabled: false}, {ID: "fanza", Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	primary := &sourceStub{id: "fanza", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		t.Error("disabled source queried")
		return domain.MovieMetadata{}, ErrNotFound
	}}
	fallback := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("javdb", code), nil
	}}
	s, err := New(t.Context(), store.Client, fallback, primary)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	want := []domain.SourceToggle{{ID: "fanza", Enabled: false}, {ID: "javdb", Enabled: false}}
	if !reflect.DeepEqual(s.Settings(), want) {
		t.Fatalf("public settings = %v", s.Settings())
	}
	if err := s.UpdateSettings(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	for _, resolve := range []func(context.Context, domain.MovieRef) (domain.MovieMetadata, error){s.Resolve, s.Fallback} {
		if _, err := resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); err == nil {
			t.Fatal("disabled javdb still resolved")
		}
	}
}

// Actor names are deduplicated across sources, so the confirmed actress list
// must survive the merge on the movie metadata itself.
func TestResolveKeepsConfirmedFemaleCastAfterActorMerge(t *testing.T) {
	avwho := &sourceStub{id: "avwho", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := fixture("avwho", code, "Official-ish title")
		m.Detail.Actors = []domain.Actor{{Provider: "avwho", ID: "松永さな", Name: "松永さな", Gender: "female"}}
		m.FemaleCast = []string{"松永さな"}
		return m, nil
	}}
	fanza := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := fixture("fanza", code, "FANZA title")
		m.Detail.Actors = []domain.Actor{{Provider: "fanza", ID: "1", Name: "松永さな", Gender: "female"}}
		return m, nil
	}}
	s := newTestService(t, avwho, fanza)
	m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "WANZ-889"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.FemaleCast, []string{"松永さな"}) {
		t.Fatalf("female cast = %v", m.FemaleCast)
	}
	if len(m.Detail.Actors) != 1 || m.Detail.Actors[0].Provider != "fanza" {
		t.Fatalf("actors = %+v, want the deduplicated FANZA actor", m.Detail.Actors)
	}
}

// Once avwho confirms a cast, its actress list replaces the union from other
// sources; same-name entries keep their best available ID/avatar.
func TestResolveRestrictsCastToConfirmedFemaleCast(t *testing.T) {
	avwho := &sourceStub{id: "avwho", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := fixture("avwho", code, "title")
		m.Detail.Actors = []domain.Actor{{Provider: "avwho", ID: "https://avwho.com/actress/matsunaga", Name: "松永さな", Gender: "female"}}
		m.FemaleCast = []string{"松永さな"}
		return m, nil
	}}
	fanza := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := fixture("fanza", code, "title")
		m.Detail.Actors = []domain.Actor{
			{Provider: "fanza", ID: "1", Name: "松永さな", Gender: "female"},
			{Provider: "fanza", ID: "2", Name: "黒人", Gender: "male"},
			{Provider: "r18dev", ID: "3", Name: "Sana Matsunaga", Gender: "unknown"},
		}
		return m, nil
	}}
	s := newTestService(t, avwho, fanza)
	m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "WANZ-889"})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Detail.Actors) != 1 || m.Detail.Actors[0].Name != "松永さな" || m.Detail.Actors[0].Provider != "fanza" {
		t.Fatalf("actors = %+v, want only the confirmed actress with FANZA metadata", m.Detail.Actors)
	}
	if !slices.Equal(m.FemaleCast, []string{"松永さな"}) {
		t.Fatalf("female cast = %v", m.FemaleCast)
	}
}

// The cast is maintained for actresses only, whether or not a female-only
// source confirms it: a male performer from FANZA is dropped either way.
func TestResolveDropsMalePerformersWithoutAvwho(t *testing.T) {
	fanza := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := fixture("fanza", code, "FANZA title")
		m.Detail.Actors = []domain.Actor{
			{Provider: "fanza", ID: "1", Name: "松永さな", Gender: "female"},
			{Provider: "fanza", ID: "2", Name: "黒人", Gender: "male"},
		}
		return m, nil
	}}
	s := newTestService(t, fanza)
	m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "WANZ-889"})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Detail.Actors) != 1 || m.Detail.Actors[0].Name != "松永さな" {
		t.Fatalf("actors = %+v, want only the actress", m.Detail.Actors)
	}
}

func TestResolveCountsOnlyApplicableCatalogues(t *testing.T) {
	for _, tc := range []struct {
		name string
		miss error
		want domain.Kind
	}{
		{"anonymous JavDB", ErrNotApplicable, domain.KindUpstream},
		{"empty JavDB search", ErrNotFound, domain.KindNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fanza := &sourceStub{id: "fanza", supports: func(string) bool { return false }}
			javdb := &sourceStub{id: "javdb", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
				return domain.MovieMetadata{}, tc.miss
			}}
			community := &sourceStub{id: "fc2db", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
				return domain.MovieMetadata{}, context.DeadlineExceeded
			}}
			s := newTestService(t, fanza, javdb, community)
			_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "FC2-PPV-5012219", SearchJavDB: tc.miss == ErrNotFound})
			_, retry := domain.RetryDelay(err)
			if domain.KindOf(err) != tc.want || retry != (tc.want == domain.KindUpstream) || fanza.calls.Load() != 0 {
				t.Fatalf("err=%v retry=%v FANZA calls=%d", err, retry, fanza.calls.Load())
			}
		})
	}
}

func TestResolveStudioFailureCanUseSameIdentity(t *testing.T) {
	studio := &sourceStub{id: "fc2", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, context.DeadlineExceeded
	}}
	javdb := &sourceStub{id: "javdb", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, ErrNotFound
	}}
	community := &sourceStub{id: "fc2db", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		if code == "FC2-PPV-5012219" {
			return domain.MovieMetadata{}, ErrNotFound
		}
		return fixture("fc2db", code, "same identity"), nil
	}}
	s := newTestService(t, studio, javdb, community)
	_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "FC2-PPV-5012219", SearchJavDB: true})
	if !domain.IsKind(err, domain.KindUpstream) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a catalogue miss hid the studio outage: %v", err)
	}
	got, err := s.Resolve(t.Context(), domain.MovieRef{Code: "FC2-PPV-4810350", SearchJavDB: true})
	if err != nil || got.Detail.Code != "FC2-PPV-4810350" {
		t.Fatalf("same-layer match lost: code=%q err=%v", got.Detail.Code, err)
	}
}

func TestResolveWaitsForStudioAfterCommunityFieldsComplete(t *testing.T) {
	started := make(chan struct{})
	studio := &sourceStub{id: "fc2", fetch: func(ctx context.Context, code string) (domain.MovieMetadata, error) {
		close(started)
		select {
		case <-ctx.Done():
			return domain.MovieMetadata{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
			return fixture("fc2", code, "official title"), nil
		}
	}}
	community := &sourceStub{id: "fc2db", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		<-started
		return completeFixture("fc2db", code), nil
	}}
	javdb := &sourceStub{id: "javdb", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, ErrNotFound
	}}
	s := newTestService(t, javdb, studio, community)
	got, err := s.Resolve(t.Context(), domain.MovieRef{Code: "FC2-PPV-5012219", SearchJavDB: true})
	if err != nil || got.Detail.Title != "official title" || len(got.Detail.Sources) != 2 {
		t.Fatalf("studio result was abandoned: sources=%v err=%v", got.Detail.Sources, err)
	}
}

func TestCompleteStudioResultPreservesEarlierConflict(t *testing.T) {
	conflict := domain.E(domain.KindConflict, "同层候选无法唯一匹配影片", nil)
	reported := make(chan struct{})
	community := &sourceStub{id: "fc2db", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		close(reported)
		return domain.MovieMetadata{}, conflict
	}}
	studio := &sourceStub{id: "fc2", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		<-reported
		return completeFixture("fc2", code), nil
	}}
	s := newTestService(t, community, studio)
	_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "FC2-PPV-5012219"})
	if !errors.Is(err, conflict) {
		t.Fatalf("early completion hid the identity conflict: %v", err)
	}
}

func TestCanceledResolveWithoutEligibleSources(t *testing.T) {
	s := newTestService(t, &sourceStub{id: "fanza", supports: func(string) bool { return false }})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, code := range []string{"", "HEYZO-4003"} {
		if _, err := s.Resolve(ctx, domain.MovieRef{Code: code}); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled lookup for %q returned %v", code, err)
		}
	}
}

func TestStudioOutageStopsWeakerMatchesAndRetainsRetry(t *testing.T) {
	const retryAfter = 2 * suppCooldownDuration
	studio := &sourceStub{id: "onepondo", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, &domain.RetryError{Cause: context.DeadlineExceeded, After: retryAfter}
	}}
	s := newTestService(t, studio)
	if s.slotsFor(studio) != s.suppSlots {
		t.Fatal("studio occupied a primary slot")
	}
	for i := range suppFailureThreshold + 1 {
		_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "1PONDO-050826-001"})
		wait, retry := domain.RetryDelay(err)
		if domain.KindOf(err) != domain.KindUpstream || !retry {
			t.Fatalf("attempt %d: err=%v retry=%v", i, err, retry)
		}
		if i < suppFailureThreshold && (!errors.Is(err, context.DeadlineExceeded) || int(studio.calls.Load()) != i+1) {
			t.Fatalf("lost cause or tried a weaker identity: %v, calls=%d", err, studio.calls.Load())
		}
		if i == suppFailureThreshold && (!errors.Is(err, errSourceCooldown) || wait <= suppCooldownDuration || studio.calls.Load() != suppFailureThreshold) {
			t.Fatalf("cooldown not respected: %v, wait=%v calls=%d", err, wait, studio.calls.Load())
		}
	}
}

func TestCommunityOutageStillAllowsStudioPrefixFallback(t *testing.T) {
	community := &sourceStub{id: "avwho", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, context.DeadlineExceeded
	}}
	studio := &sourceStub{id: "caribbeancom", supports: func(code string) bool { return code == "121626-001" },
		fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
			return fixture("caribbeancom", code, "confirmed by studio"), nil
		}}
	s := newTestService(t, community, studio)
	got, err := s.Resolve(t.Context(), domain.MovieRef{Code: "CARIB-121626-001"})
	if err != nil || got.Detail.Code != "121626-001" || studio.calls.Load() != 1 || community.calls.Load() != 1 {
		t.Fatalf("err=%v studio=%d community=%d", err, studio.calls.Load(), community.calls.Load())
	}
}

func TestSameLayerIdentityConflictSurvivesAggregation(t *testing.T) {
	community := &sourceStub{id: "avwho", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		if code == "1PONDO-050826-001" {
			return domain.MovieMetadata{}, ErrNotFound
		}
		return fixture("avwho", code, "ambiguous"), nil
	}}
	s := newTestService(t, community)
	_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "1PONDO-050826-001"})
	if domain.KindOf(err) != domain.KindConflict {
		t.Fatalf("expected ambiguous candidates to conflict, got %v", err)
	}
}

func TestDistinctOfficialCataloguesConflictOnSharedBareCode(t *testing.T) {
	caribbean := &sourceStub{id: "caribbeancom", supports: func(code string) bool { return code == "120526-001" },
		fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
			return fixture("caribbeancom", code, "caribbean title"), nil
		}}
	onepondo := &sourceStub{id: "onepondo", supports: func(code string) bool { return code == "120526-001" },
		fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
			return fixture("onepondo", code, "onepondo title"), nil
		}}
	s := newTestService(t, caribbean, onepondo)
	got, err := s.Resolve(t.Context(), domain.MovieRef{Code: "120526-001"})
	if domain.KindOf(err) != domain.KindConflict || len(got.Detail.Sources) != 0 {
		t.Fatalf("different official movies merged: sources=%v err=%v", got.Detail.Sources, err)
	}
	// One studio missing the code is not a conflict.
	onepondo.fetch = func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, ErrNotFound
	}
	got, err = s.Resolve(t.Context(), domain.MovieRef{Code: "120526-001", Refresh: true})
	if err != nil || got.Detail.Title != "caribbean title" || len(got.Detail.Sources) != 1 || got.Detail.Sources[0].Provider != "caribbeancom" {
		t.Fatalf("single studio confirmation rejected: %+v %v", got.Detail, err)
	}
}

func TestOfficialPrefixDisambiguatesSharedBareCode(t *testing.T) {
	caribbean := &sourceStub{id: "caribbeancom", supports: func(code string) bool {
		return code == "CARIB-120526-001" || code == "120526-001"
	}, fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return fixture("caribbeancom", code, "caribbean title"), nil
	}}
	onepondo := &sourceStub{id: "onepondo", supports: func(code string) bool {
		return code == "1PONDO-120526-001" || code == "120526-001"
	}, fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return fixture("onepondo", code, "onepondo title"), nil
	}}
	s := newTestService(t, caribbean, onepondo)
	for _, tc := range []struct{ code, provider, title string }{
		{"CARIB-120526-001", "caribbeancom", "caribbean title"},
		{"1PONDO-120526-001", "onepondo", "onepondo title"},
	} {
		got, err := s.Resolve(t.Context(), domain.MovieRef{Code: tc.code})
		if err != nil || got.Detail.Code != tc.code || got.Detail.Title != tc.title ||
			len(got.Detail.Sources) != 1 || got.Detail.Sources[0].Provider != tc.provider {
			t.Fatalf("%s routed incorrectly: %+v %v", tc.code, got.Detail, err)
		}
	}
}

// avwho is best-effort: a Cloudflare error must not prevent later code layers
// from resolving through the other sources.
func TestAvwhoErrorDoesNotStopLaterCodeLayers(t *testing.T) {
	avwho := &sourceStub{id: "avwho", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, errors.New("cloudflare challenge")
	}}
	official := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		if code != "CARIB-060326-001" {
			return domain.MovieMetadata{}, ErrNotFound
		}
		return fixture("fanza", code, "resolved on the second layer"), nil
	}}
	s := newTestService(t, avwho, official)
	m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "CARIB-060326-001-C"})
	if err != nil || m.Detail.Code != "CARIB-060326-001" {
		t.Fatalf("movie=%+v err=%v; avwho error stopped a later layer", m, err)
	}
}

// With the authoritative sources simply missing, a supplemental source's outage
// is still a not-found, not a scrape failure.
func TestSupplementalSourceFailuresKeepNotFoundClassification(t *testing.T) {
	official := &sourceStub{id: "fanza", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, ErrNotFound
	}}
	avwho := &sourceStub{id: "avwho", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, errors.New("avwho blocked")
	}}
	brand := &sourceStub{id: "muramura", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, errors.New("muramura down")
	}}
	s := newTestService(t, official, avwho, brand)
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// With no authoritative source enabled, a supplemental outage is still a scrape
// failure: nothing else could have confirmed the title.
func TestSupplementalOutageWithoutAuthoritativeSourceIsUpstream(t *testing.T) {
	cause := errors.New("muramura down")
	brand := &sourceStub{id: "muramura", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, cause
	}}
	s := newTestService(t, brand)
	_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
	if domain.KindOf(err) != domain.KindUpstream || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want an upstream failure", err)
	}
}

// An authoritative outage can hide a title, so it is reported as a scrape
// failure that asks about the network instead of a plain miss.
func TestAuthoritativeSourceFailureSurfacesAsUpstream(t *testing.T) {
	cause := errors.New("javdb down")
	official := &sourceStub{id: "fanza", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, ErrNotFound
	}}
	catalogue := &sourceStub{id: "javdb", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, cause
	}}
	s := newTestService(t, official, catalogue)
	_, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
	if domain.KindOf(err) != domain.KindUpstream || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want an upstream failure", err)
	}
}

// A source that answers with an unusable identity is a miss, not a network
// outage: later code layers and sources can still resolve the movie.
func TestIncompleteSourceResultCountsAsNotFound(t *testing.T) {
	official := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return fixture("fanza", code, ""), nil
	}}
	s := newTestService(t, official)
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func newTestService(t *testing.T, sources ...Source) *Service {
	t.Helper()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s, err := New(t.Context(), store.Client, sources...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestSourceSettingsFollowRegisteredSources(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	saved := []domain.SourceToggle{{ID: "removed", Enabled: true}, {ID: "retained", Enabled: false}}
	if err := database.SaveSetting(t.Context(), store.Client, "metadata.sources", saved); err != nil {
		t.Fatal(err)
	}
	s, err := New(t.Context(), store.Client, &sourceStub{id: "added"}, &sourceStub{id: "retained"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	want := []domain.SourceToggle{{ID: "retained", Enabled: false}, {ID: "added", Enabled: true}}
	if got := s.Settings(); !reflect.DeepEqual(got, want) {
		t.Fatalf("settings = %+v, want %+v", got, want)
	}
	if err := s.UpdateSettings(t.Context(), saved); err == nil {
		t.Fatal("removed source can still be enabled")
	}
	if err := s.UpdateSettings(t.Context(), want); err != nil {
		t.Fatal(err)
	}
}

func TestResolveWithoutJavDBMergesInPriorityOrderAndPersistsCache(t *testing.T) {
	primary := &sourceStub{id: "primary", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := fixture("primary", code, "Primary title")
		m.Detail.Actors = []domain.Actor{{Provider: "primary", ID: "a", Name: "Same name"}}
		return m, nil
	}}
	secondary := &sourceStub{id: "secondary", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		m := fixture("secondary", code, "Secondary title")
		m.Detail.Rating = 8
		m.Detail.RatingMax = 10
		m.Detail.Actors = []domain.Actor{{Provider: "secondary", ID: "a", Name: "Same name"}}
		m.Images = []domain.ImageCandidate{{Provider: "secondary", URL: "https://image.example/full.jpg", Role: "cover"}}
		return m, nil
	}}
	s := newTestService(t, primary, secondary)
	for range 2 {
		m, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
		if err != nil {
			t.Fatal(err)
		}
		if m.Detail.ID != "" || m.Detail.Title != "Primary title" || len(m.Detail.Actors) != 1 || m.Detail.Actors[0].Provider != "primary" || m.Detail.RatingSource != "secondary" || m.Detail.RatingMax != 10 || len(m.Images) != 1 {
			t.Fatalf("unexpected merge: %+v", m)
		}
	}
	if primary.calls.Load() != 1 || secondary.calls.Load() != 1 {
		t.Fatal("hot cache fetched sources again")
	}
	if err := s.UpdateSettings(t.Context(), []domain.SourceToggle{{ID: "secondary", Enabled: true}, {ID: "primary", Enabled: false}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"})
	if err != nil || got.Detail.Title != "Secondary title" {
		t.Fatalf("disabled source contributed: %+v %v", got, err)
	}
	if primary.calls.Load() != 1 || secondary.calls.Load() != 1 {
		t.Fatal("settings change discarded source cache")
	}
	// A separate service instance reads the persisted source results and settings.
	reopened, err := New(t.Context(), s.db, primary, secondary)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err := reopened.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); err != nil {
		t.Fatal(err)
	}
	if secondary.calls.Load() != 1 {
		t.Fatal("cache did not survive service recreation")
	}
}

func TestConcurrentQueriesShareOneFetchAndCallerCancellation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var startOnce sync.Once
	source := &sourceStub{id: "fixture", fetch: func(ctx context.Context, code string) (domain.MovieMetadata, error) {
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
			return fixture("fixture", code, "Title"), nil
		case <-ctx.Done():
			return domain.MovieMetadata{}, ctx.Err()
		}
	}}
	s := newTestService(t, source)
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() { _, err := s.Resolve(ctx, domain.MovieRef{Code: "ABP-123"}); first <- err }()
	<-started
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); err != nil {
				t.Error(err)
			}
		})
	}
	// Wait until at least one concurrent caller has joined the shared inflight fetch
	// before cancelling the first caller; otherwise cancelling the sole waiter legitimately aborts the fetch.
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.RLock()
		waiters := 0
		for _, call := range s.flights {
			if call.waiters > waiters {
				waiters = call.waiters
			}
		}
		s.mu.RUnlock()
		if waiters > 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for concurrent callers to join inflight fetch")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	close(release)
	wg.Wait()
	if source.calls.Load() != 1 {
		t.Fatalf("concurrent callers fetched %d times", source.calls.Load())
	}
}

func TestSourceFailureIsRetriedAndCannotDowngradeIdentity(t *testing.T) {
	source := &sourceStub{id: "fanza"}
	source.fetch = func(_ context.Context, code string) (domain.MovieMetadata, error) {
		if source.calls.Load() == 1 {
			return domain.MovieMetadata{}, errors.New("network unavailable")
		}
		return fixture("fixture", code, "Recovered"), nil
	}
	s := newTestService(t, source)
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "118ABP-123"}); err == nil {
		t.Fatal("network failure was ignored")
	}
	if source.calls.Load() != 1 {
		t.Fatal("network failure triggered weaker matching")
	}
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "118ABP-123"}); err != nil {
		t.Fatal(err)
	}
	if source.calls.Load() != 2 {
		t.Fatal("network error was cached as not found")
	}
}

func TestWrongFilmIsNeverCachedOrMerged(t *testing.T) {
	wrong := &sourceStub{id: "wrong", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return fixture("wrong", "ABP-124", "Wrong"), nil
	}}
	s := newTestService(t, wrong)
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); err == nil {
		t.Fatal("accepted wrong film")
	}
	if got := s.db.MetadataCache.Query().CountX(t.Context()); got != 0 {
		t.Fatalf("cached %d invalid matches", got)
	}
}

func TestConfirmedMissIsCachedAndSourceSettingsValidate(t *testing.T) {
	source := &sourceStub{id: "fixture", fetch: func(context.Context, string) (domain.MovieMetadata, error) {
		return domain.MovieMetadata{}, ErrNotFound
	}}
	s := newTestService(t, source)
	for range 2 {
		if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
	}
	if source.calls.Load() != 1 {
		t.Fatalf("negative cache missed: %d", source.calls.Load())
	}
	if err := s.UpdateSettings(t.Context(), []domain.SourceToggle{{ID: "unknown", Enabled: true}}); err == nil {
		t.Fatal("unknown source accepted")
	}
}

type headerSourceStub struct {
	sourceStub
	media      domain.Media
	complete   bool
	err        error
	calls      int
	mediaCalls int
}

func (s *headerSourceStub) MediaHeader(context.Context, string) (domain.Media, bool, error) {
	s.calls++
	return s.media, s.complete, s.err
}

func (s *headerSourceStub) Media(context.Context, string) (domain.Media, error) {
	s.mediaCalls++
	return domain.Media{Body: []byte("full")}, nil
}

type fullSourceStub struct{ sourceStub }

func (*fullSourceStub) Media(context.Context, string) (domain.Media, error) {
	return domain.Media{Body: []byte("full")}, nil
}

func TestImageHeaderUsesPrefixCapableSources(t *testing.T) {
	streaming := &headerSourceStub{sourceStub: sourceStub{id: "official"}, media: domain.Media{Body: []byte("prefix")}}
	service := newTestService(t, streaming)
	media, complete, err := service.ImageHeader(t.Context(), domain.ImageCandidate{Provider: "official", URL: "https://example.test/a.jpg"})
	if err != nil || complete || string(media.Body) != "prefix" || streaming.calls != 1 || streaming.mediaCalls != 0 {
		t.Fatalf("header = %q complete=%v calls=%d mediaCalls=%d err=%v", media.Body, complete, streaming.calls, streaming.mediaCalls, err)
	}
}

// Sources without prefix support keep the old full-download behavior.
func TestImageHeaderFallsBackToFullImage(t *testing.T) {
	full := &fullSourceStub{sourceStub{id: "official"}}
	service := newTestService(t, full)
	media, complete, err := service.ImageHeader(t.Context(), domain.ImageCandidate{Provider: "official", URL: "https://example.test/a.jpg"})
	if err != nil || !complete || string(media.Body) != "full" {
		t.Fatalf("fallback = %q complete=%v err=%v", media.Body, complete, err)
	}
}

// A refused range request must not drop a candidate the plain download can serve.
func TestImageHeaderFallsBackWhenProbingFails(t *testing.T) {
	streaming := &headerSourceStub{sourceStub: sourceStub{id: "official"}, err: errors.New("range rejected")}
	service := newTestService(t, streaming)
	media, complete, err := service.ImageHeader(t.Context(), domain.ImageCandidate{Provider: "official", URL: "https://example.test/a.jpg"})
	if err != nil || !complete || string(media.Body) != "full" || streaming.mediaCalls != 1 {
		t.Fatalf("fallback = %q complete=%v mediaCalls=%d err=%v", media.Body, complete, streaming.mediaCalls, err)
	}
}

func TestImageHeaderKeepsNotFoundWithoutRedownload(t *testing.T) {
	streaming := &headerSourceStub{sourceStub: sourceStub{id: "official"}, err: ErrNotFound}
	service := newTestService(t, streaming)
	_, _, err := service.ImageHeader(t.Context(), domain.ImageCandidate{Provider: "official", URL: "https://example.test/a.jpg"})
	if !errors.Is(err, ErrNotFound) || streaming.mediaCalls != 0 {
		t.Fatalf("err = %v, mediaCalls = %d", err, streaming.mediaCalls)
	}
}

func TestAbandonedSupplementalCancelsUnderlyingFetchAndFreesSlot(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	official := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		<-started
		return completeFixture("fanza", code), nil
	}}
	catalogue := &sourceStub{id: "javdb", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		<-started
		return completeFixture("javdb", code), nil
	}}
	slow := &sourceStub{id: "slow", fetch: func(ctx context.Context, _ string) (domain.MovieMetadata, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return domain.MovieMetadata{}, ctx.Err()
	}}

	s := newTestService(t, official, catalogue, slow)
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-123"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("abandoned supplemental fetch did not cancel its underlying context")
	}
}

func TestAuthoritativeSourceNotStarvedByBlockedSupplementalSlots(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var sources []Source
	for i := range suppSlotCapacity + 2 {
		id := "supp-" + string(rune('a'+i))
		sources = append(sources, &sourceStub{id: id, fetch: func(ctx context.Context, _ string) (domain.MovieMetadata, error) {
			select {
			case <-release:
				return domain.MovieMetadata{}, ErrNotFound
			case <-ctx.Done():
				return domain.MovieMetadata{}, ctx.Err()
			}
		}})
	}
	official := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return completeFixture("fanza", code), nil
	}}
	sources = append(sources, official)

	s := newTestService(t, sources...)
	// Saturate all supplemental slots with background calls.
	for i := range suppSlotCapacity {
		go func(code string) {
			_, _ = s.fetch(t.Context(), sources[i], domain.MovieRef{Code: code}, nil)
		}("XYZ-00" + string(rune('1'+i)))
	}
	deadline := time.Now().Add(time.Second)
	for len(s.suppSlots) < suppSlotCapacity && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(s.suppSlots) < suppSlotCapacity {
		t.Fatalf("supplemental slots not saturated: %d/%d", len(s.suppSlots), suppSlotCapacity)
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, err := s.fetch(ctx, official, domain.MovieRef{Code: "ABP-123"}, nil)
	if err != nil || got.Detail.Title != "fanza title" {
		t.Fatalf("authoritative fetch starved: got=%+v err=%v", got, err)
	}
}

func TestSupplementalCircuitBreakerCooldownAndRefreshBypass(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	supp := &sourceStub{id: "flaky", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		if fail.Load() {
			return domain.MovieMetadata{}, errors.New("upstream 503")
		}
		return fixture("flaky", code, "Recovered title"), nil
	}}
	s := newTestService(t, supp)
	for i := range suppFailureThreshold {
		code := "ABP-00" + string(rune('1'+i))
		if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: code}); err == nil {
			t.Fatalf("attempt %d unexpectedly succeeded", i+1)
		}
	}
	if supp.calls.Load() != suppFailureThreshold {
		t.Fatalf("calls = %d, want %d", supp.calls.Load(), suppFailureThreshold)
	}
	// Next normal resolve must skip the cooled-down supplemental source.
	if _, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-009"}); err == nil {
		t.Fatal("expected upstream error while in cooldown")
	}
	if supp.calls.Load() != suppFailureThreshold {
		t.Fatalf("cooled-down source was still queried: calls=%d", supp.calls.Load())
	}
	// Explicit refresh bypasses cooldown and resets health on success.
	fail.Store(false)
	got, err := s.Resolve(t.Context(), domain.MovieRef{Code: "ABP-009", Refresh: true})
	if err != nil || got.Detail.Title != "Recovered title" {
		t.Fatalf("refresh did not recover source: got=%+v err=%v", got, err)
	}
	if s.inCooldown("flaky") {
		t.Fatal("source remained in cooldown after successful refresh")
	}
}

func TestPrefetchedMissSkipsRedundantCacheLookup(t *testing.T) {
	src := &sourceStub{id: "fanza", fetch: func(_ context.Context, code string) (domain.MovieMetadata, error) {
		return fixture("fanza", code, "Live title"), nil
	}}
	s := newTestService(t, src)
	// Seed a DB row that is intentionally absent from the caller's prefetched map.
	cached := fixture("fanza", "ABP-123", "DB title")
	if err := s.db.MetadataCache.Create().SetProvider("fanza").SetCode("ABP-123").
		SetResult(&cached).SetExpiresAt(time.Now().Add(time.Hour)).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	emptyPrefetch := map[string]*ent.MetadataCache{}
	got, err := s.resolveLayer(t.Context(), src, domain.MovieRef{Code: "ABP-123"}, []string{"ABP-123"}, emptyPrefetch)
	if err != nil || got.Detail.Title != "Live title" || src.calls.Load() != 1 {
		t.Fatalf("expected prefetch miss to skip redundant DB lookup: got=%+v calls=%d err=%v", got, src.calls.Load(), err)
	}
}
