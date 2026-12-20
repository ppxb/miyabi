package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent/panaccount"
)

func newTestService(t *testing.T, mounts MountProvider) *Service {
	t.Helper()
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return New(store.Client, mounts, nil)
}

func TestReplaceValidates(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		source Source
	}{
		{"empty name", Source{ID: "1", Kind: KindLocal, Name: " ", Enabled: true, Config: map[string]string{"path": dir}}},
		{"unknown kind", Source{ID: "1", Kind: "ftp", Name: "x", Enabled: true}},
		{"local missing path", Source{ID: "1", Kind: KindLocal, Name: "x", Enabled: true}},
		{"local not directory", Source{ID: "1", Kind: KindLocal, Name: "x", Enabled: true, Config: map[string]string{"path": file}}},
		{"local missing directory", Source{ID: "1", Kind: KindLocal, Name: "x", Enabled: true, Config: map[string]string{"path": filepath.Join(dir, "nope")}}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := service.Replace(ctx, []Source{testCase.source}); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestReplaceAllowsDisabledOfflineLocalSourceAndTrims(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	offline := filepath.Join(t.TempDir(), "nas")
	dir := t.TempDir()
	saved, err := service.Replace(ctx, []Source{
		{ID: "  nas  ", Kind: KindLocal, Name: "  NAS  ", Enabled: false, Config: map[string]string{"path": "  " + offline + "  "}},
		{Kind: KindLocal, Name: "Local", Enabled: true, Config: map[string]string{"path": dir}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved[0].ID != "nas" || saved[0].Name != "NAS" || saved[0].Config["path"] != offline || saved[0].Enabled {
		t.Fatalf("disabled source was not normalized: %+v", saved[0])
	}
}

func TestReplaceRejectsDuplicateEnabledCloudAccount(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	_, err := service.Replace(ctx, []Source{
		{Kind: Kind115, Name: "one", Enabled: true, Config: map[string]string{"account_id": " A "}},
		{Kind: Kind115, Name: "two", Enabled: true, Config: map[string]string{"account_id": "A"}},
	})
	if !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("duplicate enabled cloud account error = %v", err)
	}
	saved, err := service.Replace(ctx, []Source{
		{Kind: Kind115, Name: "115", Enabled: true, Config: map[string]string{"account_id": " A "}},
		{Kind: KindPikPak, Name: "pikpak", Enabled: true, Config: map[string]string{"account_id": "A"}},
		{Kind: Kind115, Name: "disabled", Enabled: false, Config: map[string]string{"account_id": "A"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved[0].Config["account_id"] != "A" {
		t.Fatalf("cloud account id was not trimmed: %+v", saved[0])
	}
}

func TestReplaceAcceptsPikPakSource(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	saved, err := service.Replace(ctx, []Source{
		{Kind: KindPikPak, Name: "PikPak", Enabled: true, Config: map[string]string{"account_id": "pikpak-user"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 1 || saved[0].Kind != KindPikPak {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestReplaceAssignsIDAndPersists(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	dir := t.TempDir()

	saved, err := service.Replace(ctx, []Source{
		{Kind: KindLocal, Name: "Local", Enabled: true, Config: map[string]string{"path": dir}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved[0].ID == "" {
		t.Fatal("expected an assigned id")
	}
	list, err := service.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != saved[0].ID {
		t.Fatalf("list = %+v", list)
	}
}

type syncStub struct {
	calls int
	err   error
}

func (stub *syncStub) StartIncrementalSync(context.Context) (int, error) {
	stub.calls++
	return 1, stub.err
}

func TestReplaceQueuesScanTargetChanges(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	sync := &syncStub{}
	service.SetSyncScheduler(sync)
	dir := t.TempDir()
	other := t.TempDir()
	local := func(name string, enabled bool, path string) Source {
		return Source{ID: "a", Kind: KindLocal, Name: name, Enabled: enabled, Config: map[string]string{"path": path}}
	}
	replace := func(sources []Source, wantSyncs int) []Source {
		t.Helper()
		saved, err := service.Replace(ctx, sources)
		if err != nil {
			t.Fatal(err)
		}
		if sync.calls != wantSyncs {
			t.Fatalf("syncs = %d, want %d", sync.calls, wantSyncs)
		}
		return saved
	}

	replace([]Source{local("Original", true, dir)}, 1)
	replace([]Source{local("Renamed", true, dir)}, 1)
	replace([]Source{local("Renamed", false, dir)}, 2)
	replace([]Source{local("Renamed", false, other)}, 3)
	withCloud := replace([]Source{
		local("Renamed", false, other),
		{Kind: Kind115, Name: "cloud", Enabled: true, Config: map[string]string{"account_id": "A"}},
	}, 4)
	replace([]Source{withCloud[1], withCloud[0]}, 4)

	if _, err := service.Replace(ctx, []Source{{ID: "a", Kind: "ftp", Name: "x"}}); err == nil || sync.calls != 4 {
		t.Fatalf("invalid save: err = %v syncs = %d", err, sync.calls)
	}
	replace(nil, 5)
}

func TestReplaceKeepsSavedSourcesWhenSyncEnqueueFails(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	sync := &syncStub{err: errors.New("queue failed")}
	service.SetSyncScheduler(sync)
	dir := t.TempDir()

	saved, err := service.Replace(ctx, []Source{
		{Kind: KindLocal, Name: "Local", Enabled: true, Config: map[string]string{"path": dir}},
	})
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved = %+v, err = %v", saved, err)
	}
	if sync.calls != 1 {
		t.Fatalf("syncs = %d, want 1", sync.calls)
	}
	list, err := service.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v, err = %v", list, err)
	}
}

func TestLocalRoots(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	first := t.TempDir()
	second := t.TempDir()

	if _, err := service.Replace(ctx, []Source{
		{Kind: KindLocal, Name: "first", Enabled: true, Config: map[string]string{"path": first}},
		{Kind: KindLocal, Name: "second", Enabled: false, Config: map[string]string{"path": second}},
		{Kind: Kind115, Name: "cloud", Enabled: true, Config: map[string]string{"account_id": "A"}},
	}); err != nil {
		t.Fatal(err)
	}

	roots, err := service.LocalRoots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0] != first {
		t.Fatalf("roots = %v", roots)
	}
}

type fakeMounts struct {
	mounts map[string]domain.LibrarySource
}

func (f fakeMounts) Mounts(context.Context) ([]domain.LibrarySource, error) {
	result := make([]domain.LibrarySource, 0, len(f.mounts))
	for _, source := range f.mounts {
		result = append(result, source)
	}
	return result, nil
}

func TestLibrarySources(t *testing.T) {
	ctx := t.Context()
	mounted := domain.LibrarySource{
		AccountID: "A",
		Directory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"},
	}
	service := newTestService(t, fakeMounts{mounts: map[string]domain.LibrarySource{"A": mounted}})
	service.client.PanAccount.Create().SetAccountID("A").SetAccessToken("token").SaveX(ctx)

	if _, err := service.Replace(ctx, []Source{
		{Kind: Kind115, Name: "broken", Enabled: true, Config: map[string]string{"account_id": "ERR"}},
		{Kind: Kind115, Name: "bound", Enabled: true, Config: map[string]string{"account_id": "A"}},
		{Kind: Kind115, Name: "disabled", Enabled: false, Config: map[string]string{"account_id": "A"}},
		{Kind: Kind115, Name: "unmounted", Enabled: true, Config: map[string]string{"account_id": "ZZ"}},
	}); err != nil {
		t.Fatal(err)
	}

	list, err := service.LibrarySources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].AccountID != "A" || list[0].Directory.ID != "10" {
		t.Fatalf("library sources = %+v", list)
	}
}

func TestLibrarySourcesIncludesEveryMountOfAnAccount(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, fakeMounts{mounts: map[string]domain.LibrarySource{
		"A-20": {AccountID: "A", Directory: domain.LibraryDirectory{ID: "20", Name: "Shows", Path: "/Shows"}},
		"A-10": {AccountID: "A", Directory: domain.LibraryDirectory{ID: "10", Name: "Movies", Path: "/Movies"}},
	}})
	service.client.PanAccount.Create().SetAccountID("A").SetAccessToken("token").SaveX(ctx)
	if _, err := service.Replace(ctx, []Source{
		{Kind: Kind115, Name: "bound", Enabled: true, Config: map[string]string{"account_id": "A"}},
	}); err != nil {
		t.Fatal(err)
	}
	list, err := service.LibrarySources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(list))
	for _, source := range list {
		if source.AccountID != "A" {
			t.Fatalf("unexpected source %+v", source)
		}
		ids = append(ids, source.Directory.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"10", "20"}) {
		t.Fatalf("library sources = %+v", list)
	}
}

func TestLibrarySourcesSeparatesProviders(t *testing.T) {
	ctx := t.Context()
	mounts := map[string]domain.LibrarySource{
		"115-A": {
			AccountID: "A",
			Directory: domain.LibraryDirectory{ID: "10", Name: "115 media", Path: "/115"},
		},
		"guangya-A": {
			Provider:  string(KindGuangya),
			AccountID: "A",
			Directory: domain.LibraryDirectory{ID: "20", Name: "Guangya media", Path: "/guangya"},
		},
		"guangya-B": {
			Provider:  string(KindGuangya),
			AccountID: "B",
			Directory: domain.LibraryDirectory{ID: "30", Name: "Other media", Path: "/other"},
		},
		"pikpak-A": {
			Provider:  string(KindPikPak),
			AccountID: "A",
			Directory: domain.LibraryDirectory{ID: "40", Name: "PikPak media", Path: "/pikpak"},
		},
	}
	service := newTestService(t, fakeMounts{mounts: mounts})
	service.client.PanAccount.Create().SetAccountID("A").SetAccessToken("token").SaveX(ctx)
	service.client.PanAccount.Create().SetAccountID("B").SetAccessToken("token").SaveX(ctx)
	if _, err := service.Replace(ctx, []Source{
		{Kind: Kind115, Name: "115", Enabled: true, Config: map[string]string{"account_id": "A"}},
		{Kind: KindGuangya, Name: "guangya", Enabled: true, Config: map[string]string{"account_id": "A"}},
		{Kind: KindGuangya, Name: "other", Enabled: true, Config: map[string]string{"account_id": "B"}},
		{Kind: KindPikPak, Name: "pikpak", Enabled: true, Config: map[string]string{"account_id": "A"}},
	}); err != nil {
		t.Fatal(err)
	}
	list, err := service.LibrarySources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 {
		t.Fatalf("library sources = %+v", list)
	}
	byProviderAccount := make(map[string]string, len(list))
	for _, source := range list {
		provider := source.Provider
		if provider == "" {
			provider = "115"
		}
		byProviderAccount[provider+"|"+source.AccountID] = source.Directory.ID
	}
	for key, directory := range map[string]string{
		"115|A":     "10",
		"guangya|A": "20",
		"guangya|B": "30",
		"pikpak|A":  "40",
	} {
		if byProviderAccount[key] != directory {
			t.Errorf("%s directory = %q, want %q", key, byProviderAccount[key], directory)
		}
	}
}

func TestLibrarySourcesHidesSignedOutAccount(t *testing.T) {
	ctx := t.Context()
	mounts := map[string]domain.LibrarySource{
		"valid":   {AccountID: "A", Directory: domain.LibraryDirectory{ID: "10", Name: "Valid", Path: "/valid"}},
		"invalid": {AccountID: "B", Directory: domain.LibraryDirectory{ID: "20", Name: "Invalid", Path: "/invalid"}},
	}
	service := newTestService(t, fakeMounts{mounts: mounts})
	service.client.PanAccount.Create().SetAccountID("A").SetAccessToken("token").SaveX(ctx)
	// A rejected refresh clears the tokens but keeps the mount for re-login.
	service.client.PanAccount.Create().SetAccountID("B").SetDirectoryID("20").SaveX(ctx)
	if _, err := service.Replace(ctx, []Source{
		{Kind: Kind115, Name: "valid", Enabled: true, Config: map[string]string{"account_id": "A"}},
		{Kind: Kind115, Name: "invalid", Enabled: true, Config: map[string]string{"account_id": "B"}},
	}); err != nil {
		t.Fatal(err)
	}
	list, err := service.LibrarySources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].AccountID != "A" {
		t.Fatalf("library sources = %+v", list)
	}
	service.client.PanAccount.Update().
		Where(panaccount.AccountIDEQ("B")).
		SetAccessToken("fresh-token").
		ExecX(ctx)
	list, err = service.LibrarySources(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("after relogin library sources = %+v, %v", list, err)
	}
}

func TestReplaceKeepsOrderAndClears(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t, nil)
	dir := t.TempDir()
	list := []Source{
		{ID: "b", Kind: KindLocal, Name: "second", Enabled: true, Config: map[string]string{"path": dir}},
		{ID: "a", Kind: KindLocal, Name: "first", Enabled: false, Config: map[string]string{"path": dir}},
	}
	if _, err := service.Replace(ctx, list); err != nil {
		t.Fatal(err)
	}
	got, err := service.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "a" || got[1].Enabled || got[0].Config["path"] != dir {
		t.Fatalf("sources = %+v", got)
	}
	if _, err := service.Replace(ctx, []Source{list[0], list[0]}); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("duplicate ids: err = %v", err)
	}
	if _, err := service.Replace(ctx, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got, err := service.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("after clear: %+v, %v", got, err)
	}
}
