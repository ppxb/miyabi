package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/setting"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/nfo"
	"github.com/ppxb/miyabi/internal/tasks"
)

type stubLocalState struct {
	source *domain.LibrarySource
	movies []domain.LocalMovie
}

func (s *stubLocalState) Source(context.Context) *domain.LibrarySource {
	return s.source
}

func (s *stubLocalState) MatchingMovies(_ context.Context, codes []string) ([]domain.LocalMovie, error) {
	var matches []domain.LocalMovie
	codeSet := make(map[string]bool)
	for _, code := range codes {
		codeSet[code] = true
	}
	for _, m := range s.movies {
		if codeSet[codeid.Normalize(m.Code)] {
			matches = append(matches, m)
		}
	}
	return matches, nil
}

func taskPayloadJSON(t testing.TB, value any) json.RawMessage {
	t.Helper()
	payload, err := tasks.EncodePayload(value)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestNewPersistsDeviceUUID(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	first, err := New(t.Context(), store.Client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	first.Close()

	record, err := store.Client.Setting.Query().Where(setting.Key(javdbDeviceSetting)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var firstDevice string
	if err := json.Unmarshal(record.Value, &firstDevice); err != nil {
		t.Fatal(err)
	}
	if _, err := uuid.Parse(firstDevice); err != nil {
		t.Fatalf("device UUID = %q: %v", firstDevice, err)
	}

	second, err := New(t.Context(), store.Client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	record, err = store.Client.Setting.Query().Where(setting.Key(javdbDeviceSetting)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var secondDevice string
	if err := json.Unmarshal(record.Value, &secondDevice); err != nil {
		t.Fatal(err)
	}
	if secondDevice != firstDevice {
		t.Fatalf("device UUID changed from %q to %q", firstDevice, secondDevice)
	}
}

func TestProjectMoviesOmitsInvalidDatesWithoutMutatingCatalogue(t *testing.T) {
	now := time.Now()
	today := now.Format("2006-01-02")
	past := now.AddDate(0, 0, -1).Format("2006-01-02")
	future := now.AddDate(0, 0, 1).Format("2006-01-02")
	cases := []struct {
		input  string
		date   string
		status ReleaseStatus
	}{
		{past, past, ReleaseReleased},
		{"", "", ReleaseUnknown},
		{" \t\n", "", ReleaseUnknown},
		{"2026-02-30", "", ReleaseUnknown},
		{"0000-00-00", "", ReleaseUnknown},
		{"TBA", "", ReleaseUnknown},
		{"2026-09", "", ReleaseUnknown},
		{"2026-09-10T00:00:00Z", "", ReleaseUnknown},
		{" " + today + " ", today, ReleaseReleased},
		{future, future, ReleaseUpcoming},
	}
	source := make([]domain.Movie, len(cases))
	for index, test := range cases {
		source[index] = domain.Movie{
			ID: fmt.Sprintf("movie-%d", index), Code: fmt.Sprintf("ABP-%03d", index),
			Title: "Fixture title", ReleaseDate: test.input,
		}
	}
	result := projectMovies(t.Context(), source)
	if len(result) != len(source) {
		t.Fatalf("optional dates blocked the page: %#v", result)
	}
	for index, test := range cases {
		movie := result[index]
		if movie.ReleaseDate != test.date || movie.ReleaseStatus != test.status ||
			movie.Code != source[index].Code || movie.Title != source[index].Title {
			t.Errorf("date %q damaged movie projection: %#v", test.input, movie)
		}
		if source[index].ReleaseDate != test.input {
			t.Errorf("projection mutated cached catalogue date %q to %q", test.input, source[index].ReleaseDate)
		}
	}
}

func TestProjectEmptyMoviesSkipsDatabase(t *testing.T) {
	result := projectMovies(t.Context(), nil)
	if result == nil || len(result) != 0 {
		t.Fatalf("empty projection = %#v", result)
	}
}

func TestMovieStatesUsesSourceIDBeforeCatalogueSpelling(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := t.Context()

	source := domain.LibrarySource{
		AccountID: "100", Directory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	localState := &stubLocalState{
		source: &source,
		movies: []domain.LocalMovie{
			{ID: 10, Code: "OLD-001"},
			{ID: 11, Code: "KNB-M014"},
			{ID: 12, Code: "GLOD-0436"},
		},
	}

	store.Client.OfflineDownload.Create().SetHash("fixture-hash").SetCode("PREVIOUS-002").
		SetAccountID(source.AccountID).SetDirectoryID(source.Directory.ID).SaveX(ctx)

	service := &Service{database: store.Client, local: localState}
	sourceMovies := []domain.Movie{
		{ID: "OLD-001", Code: "OLD-001"},
		{ID: "KNB-M014", Code: "KNB-M014"},
		{ID: "GLOD-0436", Code: "GLOD-0436"},
		{ID: "PREVIOUS-002", Code: "PREVIOUS-002"},
	}
	identities := make([]MovieIdentity, len(sourceMovies))
	for i, item := range sourceMovies {
		identities[i] = MovieIdentity{ID: item.ID, Code: item.Code}
	}
	result, err := service.MovieStates(ctx, identities)
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []int{10, 11, 12, 0}
	wantStates := []MovieState{MovieInLibrary, MovieInLibrary, MovieInLibrary, MovieSaving}
	for i, item := range result {
		if item.LibraryID != wantIDs[i] || item.State != wantStates[i] {
			t.Fatalf("item %d: got id=%d state=%s, want id=%d state=%s", i, item.LibraryID, item.State, wantIDs[i], wantStates[i])
		}
	}
}

type pagedBrowseProvider struct {
	pages       map[int][]domain.Movie
	calls       []domain.BrowseOptions
	searchCalls []domain.SearchOptions
}

func (p *pagedBrowseProvider) Close() {}

func (p *pagedBrowseProvider) Search(_ context.Context, _ string, options domain.SearchOptions) ([]domain.Movie, error) {
	p.searchCalls = append(p.searchCalls, options)
	return p.pages[options.Page], nil
}

func (p *pagedBrowseProvider) Browse(_ context.Context, options domain.BrowseOptions) ([]domain.Movie, error) {
	p.calls = append(p.calls, options)
	return p.pages[options.Page], nil
}

func (p *pagedBrowseProvider) MovieDetail(context.Context, string) (domain.MovieDetail, error) {
	return domain.MovieDetail{}, nil
}

func (p *pagedBrowseProvider) FetchMedia(context.Context, string) (domain.Media, error) {
	return domain.Media{}, nil
}

func TestServiceBrowsePageReportsHasMoreFromFullPage(t *testing.T) {
	provider := &pagedBrowseProvider{pages: map[int][]domain.Movie{
		1: {{ID: "movie-1", Code: "ABP-001"}, {ID: "movie-2", Code: "ABP-002"}},
		2: {{ID: "movie-3", Code: "ABP-003"}, {ID: "movie-4", Code: "ABP-004"}},
		3: {},
	}}
	service := newService(nil, provider, nil, nil, nil)

	first, err := service.BrowsePage(t.Context(), domain.BrowseOptions{Page: 1, Limit: 2, Sort: "hit", Order: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Movies) != 2 || !first.HasMore {
		t.Fatalf("first page = %#v, want two movies and has_more", first)
	}
	if len(provider.calls) != 1 || provider.calls[0].Page != 1 || provider.calls[0].Limit != 2 {
		t.Fatalf("unexpected browse calls: %#v", provider.calls)
	}

	// A full page keeps has_more even when it is the last one; the follow-up
	// request then returns an empty page instead of probing ahead.
	second, err := service.BrowsePage(t.Context(), domain.BrowseOptions{Page: 2, Limit: 2, Sort: "hit", Order: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Movies) != 2 || !second.HasMore || len(provider.calls) != 2 {
		t.Fatalf("second page = %#v, calls = %#v", second, provider.calls)
	}

	last, err := service.BrowsePage(t.Context(), domain.BrowseOptions{Page: 3, Limit: 2, Sort: "hit", Order: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(last.Movies) != 0 || last.HasMore || len(provider.calls) != 3 {
		t.Fatalf("last page = %#v, calls = %#v", last, provider.calls)
	}

	partialProvider := &pagedBrowseProvider{pages: map[int][]domain.Movie{
		1: {{ID: "movie-1", Code: "ABP-001"}},
	}}
	partialService := newService(nil, partialProvider, nil, nil, nil)
	partial, err := partialService.BrowsePage(t.Context(), domain.BrowseOptions{Page: 1, Limit: 2, Sort: "hit", Order: "desc"})
	if err != nil {
		t.Fatal(err)
	}
	if len(partial.Movies) != 1 || partial.HasMore || len(partialProvider.calls) != 1 {
		t.Fatalf("partial page = %#v, calls = %#v", partial, partialProvider.calls)
	}
}

func TestServiceSearchPageReportsHasMoreFromFullPage(t *testing.T) {
	provider := &pagedBrowseProvider{pages: map[int][]domain.Movie{
		1: {{ID: "movie-1", Code: "ABP-001"}, {ID: "movie-2", Code: "ABP-002"}},
	}}
	service := newService(nil, provider, nil, nil, nil)

	page, err := service.SearchPage(t.Context(), "ABP", domain.SearchOptions{Page: 1, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Movies) != 2 || !page.HasMore {
		t.Fatalf("page = %#v, want two movies and has_more", page)
	}
	if len(provider.searchCalls) != 1 || provider.searchCalls[0].Page != 1 || provider.searchCalls[0].Limit != 2 {
		t.Fatalf("unexpected search calls: %#v", provider.searchCalls)
	}

	partial := &pagedBrowseProvider{pages: map[int][]domain.Movie{
		1: {{ID: "movie-1", Code: "ABP-001"}},
	}}
	partialPage, err := newService(nil, partial, nil, nil, nil).
		SearchPage(t.Context(), "ABP", domain.SearchOptions{Page: 1, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(partialPage.Movies) != 1 || partialPage.HasMore {
		t.Fatalf("partial page = %#v", partialPage)
	}
}

type stubProviderWithMagnets struct {
	magnets []domain.Magnet
	movies  []domain.Movie
}

func (s *stubProviderWithMagnets) Close() {}
func (s *stubProviderWithMagnets) Search(context.Context, string, domain.SearchOptions) ([]domain.Movie, error) {
	return s.movies, nil
}
func (s *stubProviderWithMagnets) Browse(context.Context, domain.BrowseOptions) ([]domain.Movie, error) {
	return s.movies, nil
}
func (s *stubProviderWithMagnets) MovieDetail(context.Context, string) (domain.MovieDetail, error) {
	return domain.MovieDetail{Movie: domain.Movie{ID: "movie-1", Code: "SSIS-001"}}, nil
}
func (s *stubProviderWithMagnets) Magnets(context.Context, string) ([]domain.Magnet, error) {
	return s.magnets, nil
}
func (s *stubProviderWithMagnets) FetchMedia(context.Context, string) (domain.Media, error) {
	return domain.Media{}, nil
}
func (s *stubProviderWithMagnets) Name() string { return "javdb" }
func (s *stubProviderWithMagnets) Find(ctx context.Context, ref domain.MovieRef) ([]domain.Magnet, error) {
	return s.magnets, nil
}

func TestServiceMagnetsWithAggregator(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const hash = "abcdef0123456789abcdef0123456789abcdef01"
	provider := &stubProviderWithMagnets{
		magnets: []domain.Magnet{
			{
				Hash:        hash,
				Name:        "SSIS-001 Subtitle",
				Size:        2000,
				HasSubtitle: true,
				Sources:     []string{"javdb"},
				Tags:        []string{domain.MagnetTagSubtitle},
			},
			{
				Hash:    hash,
				Name:    "duplicate from primary source",
				Sources: []string{"javdb"},
			},
		},
	}

	service, err := NewWithClients(t.Context(), store.Client, provider, nil, &stubLocalState{}, provider)
	if err != nil {
		t.Fatalf("unexpected error creating service: %v", err)
	}
	defer service.Close()

	magnets, err := service.MagnetsByCode(t.Context(), "SSIS-001", "")
	if err != nil {
		t.Fatalf("unexpected error fetching magnets: %v", err)
	}
	if len(magnets) != 1 {
		t.Fatalf("expected 1 magnet, got %d", len(magnets))
	}
	if magnets[0].URI != "magnet:?xt=urn:btih:"+hash {
		t.Errorf("unexpected magnet URI: %s", magnets[0].URI)
	}

	want := magnets[0].Magnet
	// All entry points must share the populated cache, even when the source changes.
	provider.magnets = nil
	magnets[0] = Magnet{}
	domainMagnets, err := service.CatalogueMagnetsByCode(t.Context(), "ssis-001")
	if err != nil || len(domainMagnets) != 1 || !reflect.DeepEqual(domainMagnets[0], want) {
		t.Fatalf("domain magnets = %+v, error = %v, want cached %+v", domainMagnets, err, want)
	}
	domainMagnets[0] = domain.Magnet{}
	cached, err := service.MagnetsByCode(t.Context(), "SSIS-001", "")
	if err != nil || len(cached) != 1 || !reflect.DeepEqual(cached[0].Magnet, want) || cached[0].URI != "magnet:?xt=urn:btih:"+hash {
		t.Fatalf("returned slices changed cached magnets: %+v, error = %v", cached, err)
	}
}

// idOnlyJavDBSource answers like the real JavDB magnet source: only with a JavDB id.
type idOnlyJavDBSource struct{ ids []string }

func (*idOnlyJavDBSource) Name() string { return domain.MagnetSourceJavDB }
func (s *idOnlyJavDBSource) Find(_ context.Context, ref domain.MovieRef) ([]domain.Magnet, error) {
	if ref.JavdbID == "" {
		return nil, magnet.ErrSkipped
	}
	s.ids = append(s.ids, ref.JavdbID)
	return []domain.Magnet{{Hash: "1111111111111111111111111111111111111111", Name: "javdb", Sources: []string{domain.MagnetSourceJavDB}}}, nil
}

type codeOnlySource struct{}

func (codeOnlySource) Name() string { return domain.MagnetSourceSukebei }
func (codeOnlySource) Find(context.Context, domain.MovieRef) ([]domain.Magnet, error) {
	return []domain.Magnet{{Hash: "2222222222222222222222222222222222222222", Name: "sukebei", Sources: []string{domain.MagnetSourceSukebei}}}, nil
}

func TestMagnetsByCodeQueriesJavDBOnlyWithAnID(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	provider := &detailCountingProvider{}
	javdbSource := &idOnlyJavDBSource{}
	service, err := NewWithClients(t.Context(), store.Client, provider, nil, &stubLocalState{}, codeOnlySource{}, javdbSource)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	count := func(code, javdbID string) int {
		t.Helper()
		magnets, err := service.MagnetsByCode(t.Context(), code, javdbID)
		if err != nil {
			t.Fatal(err)
		}
		return len(magnets)
	}
	if got := count("SSIS-001", ""); got != 1 || len(javdbSource.ids) != 0 {
		t.Fatalf("without a JavDB id: magnets=%d javdb queries=%v", got, javdbSource.ids)
	}
	// The cached code-only result must not answer a request carrying an id.
	if got := count("SSIS-001", "ZY5eq"); got != 2 || len(javdbSource.ids) != 1 || javdbSource.ids[0] != "ZY5eq" {
		t.Fatalf("with a card's JavDB id: magnets=%d javdb queries=%v", got, javdbSource.ids)
	}
	store.Client.Movie.Create().SetCode("ABP-001").
		SetMetadata(&nfo.Movie{IDs: []nfo.UniqueID{{Type: domain.MagnetSourceJavDB, Value: "QD3n9"}}}).SaveX(t.Context())
	if got := count("ABP-001", ""); got != 2 || javdbSource.ids[len(javdbSource.ids)-1] != "QD3n9" {
		t.Fatalf("with the library's JavDB id: magnets=%d javdb queries=%v", got, javdbSource.ids)
	}
	if calls := provider.detailCalls.Load(); calls != 0 {
		t.Fatalf("code lookups fetched JavDB detail %d times", calls)
	}
}

// TestNewWithClientsHasNoJavDBMagnetSource pins that explicitly-injected clients
// (used in tests) do not include JavDB; only New() wires the opportunistic JavDB
// magnet source with the real client.
func TestNewWithClientsHasNoJavDBMagnetSource(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const hash = "abcdef0123456789abcdef0123456789abcdef01"
	primary := &stubProviderWithMagnets{
		magnets: []domain.Magnet{{Hash: hash, Name: "javdb only", Sources: []string{"javdb"}}},
	}
	service, err := NewWithClients(t.Context(), store.Client, primary, nil, &stubLocalState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	magnets, err := service.MagnetsByCode(t.Context(), "SSIS-001", "")
	if err != nil || len(magnets) != 0 {
		t.Fatalf("JavDB must not be a magnet source: %+v %v", magnets, err)
	}
}
