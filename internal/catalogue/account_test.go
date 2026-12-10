package catalogue

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/ent/setting"
	"github.com/ppxb/miyabi/internal/javdb"
)

func TestJavDBAccountRoundTrip(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	service, err := New(t.Context(), store.Client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	initial, err := service.JavDBConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if initial.Configured() || initial.Username != "" {
		t.Fatalf("initial config = %#v", initial)
	}

	if err := service.UpdateJavDBConfig(t.Context(), javdb.Config{Username: " user ", Password: " pass "}); err != nil {
		t.Fatal(err)
	}
	updated, err := service.JavDBConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if updated.Username != "user" || updated.Password != "pass" {
		t.Fatalf("updated config = %#v", updated)
	}

	record, err := store.Client.Setting.Query().Where(setting.Key(javdbAccountSetting)).Only(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var saved javdb.Config
	if err := json.Unmarshal(record.Value, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Username != "user" || saved.Password != "pass" {
		t.Fatalf("saved config = %#v", saved)
	}

	if err := service.UpdateJavDBConfig(t.Context(), javdb.Config{Username: "only"}); err == nil {
		t.Fatal("username without password must be rejected")
	}
}

func TestJavDBSessionRestore(t *testing.T) {
	now := time.Now()
	for _, scenario := range []struct {
		name      string
		session   javdbSession
		wantAuth  bool
		wantToken string
	}{
		{
			name:      "valid token for configured account",
			session:   javdbSession{Username: "user", Token: "tok-1", ExpiresAt: now.Add(time.Hour)},
			wantAuth:  true,
			wantToken: "tok-1",
		},
		{
			name:      "token without expiry",
			session:   javdbSession{Username: "user", Token: "tok-4"},
			wantAuth:  true,
			wantToken: "tok-4",
		},
		{
			name:      "expired token",
			session:   javdbSession{Username: "user", Token: "tok-2", ExpiresAt: now.Add(-time.Minute)},
			wantAuth:  false,
			wantToken: "",
		},
		{
			name:      "token for another account",
			session:   javdbSession{Username: "old", Token: "tok-3", ExpiresAt: now.Add(time.Hour)},
			wantAuth:  false,
			wantToken: "",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store, err := database.Open(t.Context(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			cfg := javdb.Config{Username: "user", Password: "pass"}
			if err := database.SaveSetting(t.Context(), store.Client, javdbAccountSetting, cfg); err != nil {
				t.Fatal(err)
			}
			if err := database.SaveSetting(t.Context(), store.Client, javdbSessionSetting, scenario.session); err != nil {
				t.Fatal(err)
			}

			service, err := New(t.Context(), store.Client, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()

			status, err := service.JavDBStatus(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if status.Authenticated != scenario.wantAuth {
				t.Fatalf("authenticated = %v, want %v", status.Authenticated, scenario.wantAuth)
			}
			saved, found, err := database.LoadSetting[javdbSession](t.Context(), store.Client, javdbSessionSetting)
			if err != nil {
				t.Fatal(err)
			}
			if !found || saved.Token != scenario.wantToken {
				t.Fatalf("saved session = %#v (found %v), want token %q", saved, found, scenario.wantToken)
			}
		})
	}
}

func TestJavDBSessionPersistsOnConfigUpdate(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	service, err := New(t.Context(), store.Client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	cfg := javdb.Config{Username: "user", Password: "pass"}
	if err := service.UpdateJavDBConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	expiresAt := time.Now().Add(time.Hour)
	service.javdbAccount.RestoreSession("tok-1", expiresAt)
	if err := service.UpdateJavDBConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}

	saved, found, err := database.LoadSetting[javdbSession](t.Context(), store.Client, javdbSessionSetting)
	if err != nil {
		t.Fatal(err)
	}
	if !found || saved.Username != "user" || saved.Token != "tok-1" || !saved.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("saved session = %#v (found %v)", saved, found)
	}
}

func TestJavDBInvalidateSessionMatchesToken(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	service, err := New(t.Context(), store.Client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	session := javdbSession{Username: "user", Token: "tok-2", ExpiresAt: time.Now().Add(time.Hour)}
	if err := database.SaveSetting(t.Context(), store.Client, javdbSessionSetting, session); err != nil {
		t.Fatal(err)
	}

	service.invalidateJavDBSession("tok-1")
	saved, found, err := database.LoadSetting[javdbSession](t.Context(), store.Client, javdbSessionSetting)
	if err != nil {
		t.Fatal(err)
	}
	if !found || saved.Token != "tok-2" {
		t.Fatalf("stale rejection changed session: %#v (found %v)", saved, found)
	}

	service.invalidateJavDBSession("tok-2")
	saved, found, err = database.LoadSetting[javdbSession](t.Context(), store.Client, javdbSessionSetting)
	if err != nil {
		t.Fatal(err)
	}
	if !found || saved.Token != "" {
		t.Fatalf("matching rejection did not clear session: %#v (found %v)", saved, found)
	}
}

func TestJavDBCredentialChangeClearsSession(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := database.SaveSetting(t.Context(), store.Client, javdbAccountSetting, javdb.Config{Username: "user", Password: "pass"}); err != nil {
		t.Fatal(err)
	}
	if err := database.SaveSetting(t.Context(), store.Client, javdbSessionSetting, javdbSession{
		Username: "user", Token: "tok-1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	service, err := New(t.Context(), store.Client, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	status, err := service.JavDBStatus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Authenticated {
		t.Fatal("restored session should be authenticated")
	}

	if err := service.UpdateJavDBConfig(t.Context(), javdb.Config{Username: "other", Password: "pass"}); err != nil {
		t.Fatal(err)
	}
	saved, found, err := database.LoadSetting[javdbSession](t.Context(), store.Client, javdbSessionSetting)
	if err != nil {
		t.Fatal(err)
	}
	if !found || saved.Token != "" {
		t.Fatalf("credential change did not clear session: %#v (found %v)", saved, found)
	}
	status, err = service.JavDBStatus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if status.Authenticated {
		t.Fatal("credential change should leave the account unauthenticated")
	}
}

func TestNewWithClientsRestoresAndClearsJavDBSession(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := database.SaveSetting(t.Context(), store.Client, javdbAccountSetting, javdb.Config{Username: "user", Password: "pass"}); err != nil {
		t.Fatal(err)
	}
	if err := database.SaveSetting(t.Context(), store.Client, javdbSessionSetting, javdbSession{
		Username: "user", Token: "tok-1", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	client, err := javdb.New(javdb.Options{DeviceUUID: "00000000-0000-4000-8000-000000000000"})
	if err != nil {
		t.Fatal(err)
	}
	service, err := NewWithClients(t.Context(), store.Client, client, nil, &stubLocalState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	status, err := service.JavDBStatus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Authenticated {
		t.Fatal("NewWithClients should restore the persisted session")
	}

	if err := service.UpdateJavDBConfig(t.Context(), javdb.Config{Username: "other", Password: "pass"}); err != nil {
		t.Fatal(err)
	}
	saved, found, err := database.LoadSetting[javdbSession](t.Context(), store.Client, javdbSessionSetting)
	if err != nil {
		t.Fatal(err)
	}
	if !found || saved.Token != "" {
		t.Fatalf("credential change did not clear session: %#v (found %v)", saved, found)
	}
}
