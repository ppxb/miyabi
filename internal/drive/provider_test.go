package drive

import (
	"context"
	"net/http"
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestNewRegistersPikPakClient(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	d, err := New(t.Context(), store.Client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if d.pikpak == nil {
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
		list: func(context.Context, string, string, int, int) (pan.FilePage, error) {
			used = ProviderGuangya
			return pan.FilePage{}, nil
		},
	}
	d, err := newDrive(t.Context(), store.Client, map[string]Client{
		Provider115:     client115,
		ProviderGuangya: clientGuangya,
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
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

	if _, err := d.FilesFor(t.Context(), "gy-account", "dir", 1); err != nil {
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
	d, err := newDrive(t.Context(), store.Client, map[string]Client{
		Provider115:     &stubClient{openMedia: media(Provider115)},
		ProviderGuangya: &stubClient{openMedia: media(ProviderGuangya)},
	}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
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
