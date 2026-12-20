package drive

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/pan"
	"github.com/ppxb/miyabi/internal/pikpak"
)

const pikpakDeviceCodeResponse = `{"device_code":"device","user_code":"user","expires_in":300,"interval":2,` +
	`"verification_uri_complete":"https://mypikpak.com/drive/qr-login?user_code=user"}`

func newPikPakLoginDrive(t *testing.T, handler http.HandlerFunc) *Drive {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := pikpak.NewWithBases(server.URL, server.URL)
	d := newDrive(nil, map[string]*storageProvider{ProviderPikPak: newPikPakProvider(client)})
	t.Cleanup(d.Close)
	return d
}

func beginPikPakLogin(t *testing.T, d *Drive) LoginSession {
	t.Helper()
	session, err := d.BeginLogin(context.Background(), ProviderPikPak)
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == "" || session.QRCodeURL == "" {
		t.Fatalf("session = %+v", session)
	}
	return session
}

func TestPikPakLoginBeginsDeviceAuthorization(t *testing.T) {
	d := newPikPakLoginDrive(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/device/code" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, pikpakDeviceCodeResponse)
	})
	session := beginPikPakLogin(t, d)
	want := "https://mypikpak.com/drive/qr-login?user_code=user"
	if session.QRCodeURL != want {
		t.Fatalf("qr url = %q, want %q", session.QRCodeURL, want)
	}
}

func TestPikPakLoginStatusWaitsForAuthorization(t *testing.T) {
	d := newPikPakLoginDrive(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/device/code":
			fmt.Fprint(w, pikpakDeviceCodeResponse)
		case "/v1/auth/token":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"authorization_pending","error_code":4050}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	session := beginPikPakLogin(t, d)
	status, err := d.LoginStatus(context.Background(), ProviderPikPak, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != pan.LoginWaiting {
		t.Fatalf("state = %q", status.State)
	}
}

func TestPikPakLoginExpiresStaleSession(t *testing.T) {
	d := newPikPakLoginDrive(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, pikpakDeviceCodeResponse)
	})
	session := beginPikPakLogin(t, d)
	d.mu.Lock()
	d.providers[ProviderPikPak].session.expiresAt = time.Now().Add(-time.Second)
	d.mu.Unlock()
	status, err := d.LoginStatus(context.Background(), ProviderPikPak, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != pan.LoginExpired {
		t.Fatalf("state = %q", status.State)
	}
}

func TestPikPakLoginReplacedSessionIsCanceled(t *testing.T) {
	d := newPikPakLoginDrive(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, pikpakDeviceCodeResponse)
	})
	first := beginPikPakLogin(t, d)
	beginPikPakLogin(t, d)
	status, err := d.LoginStatus(context.Background(), ProviderPikPak, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != pan.LoginCanceled {
		t.Fatalf("state = %q", status.State)
	}
}

func TestPikPakLoginStoresAuthorizedAccount(t *testing.T) {
	d := newTestDrive(t, &stubClient{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/device/code":
			fmt.Fprint(w, pikpakDeviceCodeResponse)
		case "/v1/auth/token":
			fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","expires_in":7200}`)
		case "/v1/user/me":
			fmt.Fprint(w, `{"sub":"pikpak-user","name":"Tester","picture":"https://img.example/avatar.png"}`)
		case "/drive/v1/about":
			fmt.Fprint(w, `{"quota":{"limit":"1024","usage":"0"}}`)
		case "/v1/shield/captcha/init":
			fmt.Fprint(w, `{"captcha_token":"test-captcha","expires_in":300}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	d.providers[ProviderPikPak] = newPikPakProvider(pikpak.NewWithBases(server.URL, server.URL))

	session := beginPikPakLogin(t, d)
	status, err := d.LoginStatus(t.Context(), ProviderPikPak, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != pan.LoginAuthorized || status.AccountID != "pikpak-user" {
		t.Fatalf("status = %+v", status)
	}
	tokens := testToken(t, d, "pikpak-user")
	if tokens.AccessToken != "access" || tokens.RefreshToken != "refresh" {
		t.Fatalf("tokens = %+v", tokens)
	}
	record, err := d.accountRecord(t.Context(), "pikpak-user")
	if err != nil {
		t.Fatal(err)
	}
	if record.Provider != ProviderPikPak {
		t.Fatalf("provider = %q, want %q", record.Provider, ProviderPikPak)
	}

	// Repeated polls after success must keep reporting the same account.
	again, err := d.LoginStatus(t.Context(), ProviderPikPak, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.State != pan.LoginAuthorized || again.AccountID != "pikpak-user" {
		t.Fatalf("repeated status = %+v", again)
	}
}

func TestPikPakLoginUnknownSessionExpires(t *testing.T) {
	d := newPikPakLoginDrive(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, pikpakDeviceCodeResponse)
	})
	status, err := d.LoginStatus(context.Background(), ProviderPikPak, "missing")
	if err != nil {
		t.Fatal(err)
	}
	if status.State != pan.LoginExpired {
		t.Fatalf("state = %q", status.State)
	}
}

func TestPikPakSelectDirectoryMountsSource(t *testing.T) {
	d := newTestDrive(t, &stubClient{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/shield/captcha/init" {
			fmt.Fprint(w, `{"captcha_token":"test-captcha","expires_in":300}`)
			return
		}
		if r.URL.Path != "/drive/v1/files" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.URL.Query().Get("parent_id") == "" {
			fmt.Fprint(w, `{"files":[{"id":"folder-1","parent_id":"","name":"Movies","kind":"drive#folder"}]}`)
			return
		}
		fmt.Fprint(w, `{"files":[]}`)
	}))
	t.Cleanup(server.Close)
	d.providers[ProviderPikPak] = newPikPakProvider(pikpak.NewWithBases(server.URL, server.URL))
	if err := d.saveAccountTokens(t.Context(), "pikpak-user", testTokens("pikpak"), ProviderPikPak); err != nil {
		t.Fatal(err)
	}

	if _, err := d.FilesFor(t.Context(), "pikpak-user", "0", 1); err != nil {
		t.Fatal(err)
	}
	directory, err := d.SelectDirectoryForAccount(t.Context(), "pikpak-user", "folder-1")
	if err != nil {
		t.Fatal(err)
	}
	if directory.ID != "folder-1" || directory.Name != "Movies" {
		t.Fatalf("directory = %+v", directory)
	}
	record, err := d.accountRecord(t.Context(), "pikpak-user")
	if err != nil {
		t.Fatal(err)
	}
	source, ok, err := d.MountFor(t.Context(), "pikpak-user", "folder-1")
	if err != nil || !ok || record.Provider != ProviderPikPak || source.Directory.ID != "folder-1" || source.Provider != ProviderPikPak {
		t.Fatalf("record = %+v, mount = %+v ok=%t err=%v", record, source, ok, err)
	}
}
