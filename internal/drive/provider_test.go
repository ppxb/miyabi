package drive

import (
	"context"
	"net/http"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestNewRegistersPikPakClient(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	d, err := New(t.Context(), store.Client, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if _, ok := d.providerClient(ProviderPikPak); !ok {
		t.Fatal("pikpak client was not registered")
	}
}

func TestFilesForRoutesToAccountProvider(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	used := ""
	client115 := &stubClient{
		list: func(context.Context, string, string, int, int) (pan.FilePage, error) {
			used = Provider115
			return pan.FilePage{}, nil
		},
	}
	clientGuangya := &stubClient{
		list: func(_ context.Context, _, _ string, offset, _ int) (pan.FilePage, error) {
			if offset != 0 {
				t.Errorf("first page offset = %d", offset)
			}
			used = ProviderGuangya
			return pan.FilePage{}, nil
		},
	}
	d := newDrive(store.Client, map[string]*storageProvider{
		Provider115:     {client: client115},
		ProviderGuangya: {client: clientGuangya},
	})
	if _, err := store.Client.PanAccount.Create().
		SetAccountID("gy-account").
		SetProvider(ProviderGuangya).
		SetAccessToken("token").
		SetDirectoryID("dir").
		SetDirectoryName("Media").
		SetDirectoryPath("/Media").
		Save(t.Context()); err != nil {
		t.Fatal(err)
	}

	if _, err := d.FilesFor(t.Context(), "gy-account", "dir", 0); err != nil {
		t.Fatal(err)
	}
	if used != ProviderGuangya {
		t.Fatalf("used provider = %q, want %q", used, ProviderGuangya)
	}
}

func TestOpenMediaForRoutesToAccountProvider(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	calls := map[string]int{}
	media := func(provider string) func(context.Context, string, string, http.Header) (*http.Response, error) {
		return func(_ context.Context, method, address string, _ http.Header) (*http.Response, error) {
			if method != http.MethodHead || address != "https://cdn.example/video.mp4" {
				t.Errorf("media request = %s %s", method, address)
			}
			calls[provider]++
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}, nil
		}
	}
	d := newDrive(store.Client, map[string]*storageProvider{
		Provider115:     {client: &stubClient{openMedia: media(Provider115)}},
		ProviderGuangya: {client: &stubClient{openMedia: media(ProviderGuangya)}},
	})
	if _, err := store.Client.PanAccount.Create().
		SetAccountID("gy-account").
		SetProvider(ProviderGuangya).
		SetAccessToken("token").
		Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	response, err := d.OpenMediaFor(t.Context(), "gy-account", http.MethodHead, "https://cdn.example/video.mp4", http.Header{})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if calls[ProviderGuangya] != 1 || calls[Provider115] != 0 {
		t.Fatalf("provider calls = %v, want only %q", calls, ProviderGuangya)
	}
}

func TestOfflineTasksDirectoryHandling(t *testing.T) {
	tests := []struct {
		name      string
		provider  string
		remoteDir string
		wantDir   string
	}{
		{name: "guangya fills missing directory", provider: ProviderGuangya, wantDir: "dir-guangya"},
		{name: "pikpak keeps provider directory", provider: ProviderPikPak, remoteDir: "remote-folder", wantDir: "remote-folder"},
		{name: "pikpak does not invent a directory", provider: ProviderPikPak, wantDir: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, err := database.Open(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })

			client := &stubClient{
				offlineTasks: func(context.Context, string, int) (pan.OfflinePage, error) {
					return pan.OfflinePage{PageCount: 1, OmitsTargetDirectory: test.provider == ProviderGuangya, Tasks: []pan.OfflineTask{{
						Hash: "hash", Status: pan.OfflineStatusRunning, DirectoryID: test.remoteDir,
					}}}, nil
				},
			}
			d := newDrive(store.Client, map[string]*storageProvider{test.provider: {client: client}})
			accountID := "account-" + test.provider
			directoryID := "dir-" + test.provider
			if _, err := store.Client.PanAccount.Create().
				SetAccountID(accountID).
				SetProvider(test.provider).
				SetAccessToken("token").
				Save(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Client.PanMount.Create().
				SetAccountID(accountID).
				SetProvider(test.provider).
				SetDirectoryID(directoryID).
				SetDirectoryName("Media").
				SetDirectoryPath("/Media").
				Save(t.Context()); err != nil {
				t.Fatal(err)
			}
			source := domain.LibrarySource{
				AccountID: accountID,
				Directory: domain.LibraryDirectory{ID: directoryID, Name: "Media", Path: "/Media"},
			}
			sess, err := d.OpenSource(t.Context(), source)
			if err != nil {
				t.Fatal(err)
			}
			page, err := sess.OfflineTasks(t.Context(), 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Tasks) != 1 || page.Tasks[0].DirectoryID != test.wantDir {
				t.Fatalf("tasks = %+v, want DirectoryID %q", page.Tasks, test.wantDir)
			}
		})
	}
}
