package settings

import (
	"testing"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
)

func TestServerSettingsRoundTripAndValidation(t *testing.T) {
	ctx := t.Context()
	store, err := database.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if _, found, err := LoadServer(ctx, store.Client); err != nil || found {
		t.Fatalf("initial load found = %v, err = %v", found, err)
	}
	saved, err := SaveServer(ctx, store.Client, Server{PublicURL: "  https://miyabi.example.com/ "})
	if err != nil || saved.PublicURL != "https://miyabi.example.com" {
		t.Fatalf("saved = %+v, err = %v", saved, err)
	}
	loaded, found, err := LoadServer(ctx, store.Client)
	if err != nil || !found || loaded != saved {
		t.Fatalf("loaded = %+v, found = %v, err = %v", loaded, found, err)
	}
	for _, invalid := range []string{"miyabi.example.com", "ftp://miyabi.example.com", "http://miyabi.example.com?x=1"} {
		if _, err := SaveServer(ctx, store.Client, Server{PublicURL: invalid}); !domain.IsKind(err, domain.KindInvalid) {
			t.Fatalf("invalid %q: err = %v", invalid, err)
		}
	}
	cleared, err := SaveServer(ctx, store.Client, Server{PublicURL: "  "})
	if err != nil || cleared.PublicURL != "" {
		t.Fatalf("cleared = %+v, err = %v", cleared, err)
	}
}
