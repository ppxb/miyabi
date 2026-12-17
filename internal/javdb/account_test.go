package javdb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
)

type authRetryTransport struct {
	calls   int
	success []byte
}

func (t *authRetryTransport) getJSON(_ context.Context, _ string, _ url.Values, destination any) error {
	t.calls++
	if t.calls == 1 {
		return decodeEnvelope([]byte(`{"success":0,"action":"JWTVerificationError","message":"login required"}`), destination)
	}
	return decodeEnvelope(t.success, destination)
}

func (*authRetryTransport) closeIdleConnections() {}

func TestTransportAddsBearerToken(t *testing.T) {
	transport := &transport{host: "https://api.example", device: DeviceCredentials{DeviceID: "device", DeviceSecret: "secret"}}
	request, err := transport.newRequest(withAuthToken(context.Background(), "tok-123"), http.MethodGet, "/api/v1/startup", "", nil, transport.device)
	if err != nil {
		t.Fatal(err)
	}
	if got := request.Header.Get("authorization"); got != "Bearer tok-123" {
		t.Fatalf("authorization = %q", got)
	}

	anonymous, err := transport.newRequest(context.Background(), http.MethodGet, "/api/v1/startup", "", nil, transport.device)
	if err != nil {
		t.Fatal(err)
	}
	if got := anonymous.Header.Get("authorization"); got != "" {
		t.Fatalf("anonymous authorization = %q", got)
	}
}

func TestLoginWithCaptchaFetchesChallengeAndSendsFields(t *testing.T) {
	const (
		deviceID     = "device-1"
		deviceSecret = "device-secret-1"
		deviceUUID   = "00000000-0000-4000-8000-000000000000"
	)
	var captchaForm, loginForm url.Values
	var mu sync.Mutex
	var handlerErr error
	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if handlerErr == nil {
			handlerErr = err
		}
		mu.Unlock()
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			setErr(err)
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		form, err := url.ParseQuery(string(body))
		if err != nil {
			setErr(err)
			http.Error(w, "parse form", http.StatusBadRequest)
			return
		}
		if got := r.Header.Get("X-JD-Device"); got != deviceID {
			setErr(errors.New("X-JD-Device = " + got))
		}
		if len(r.Header.Get("X-JD-Nonce")) != appNonceLength {
			setErr(errors.New("X-JD-Nonce length invalid on " + r.URL.Path))
		}
		ts, err := parseInt64(r.Header.Get("X-JD-Ts"))
		if err != nil {
			setErr(errors.New("invalid X-JD-Ts on " + r.URL.Path))
		}
		canonical := jd2Canonical(r.Method, r.URL.Path, r.URL.RawQuery, body, ts, r.Header.Get("X-JD-Nonce"), deviceID)
		if got, want := r.Header.Get("X-JD-Sign"), jd2Sign([]byte(deviceSecret), canonical); got != want {
			setErr(errors.New("X-JD-Sign mismatch on " + r.URL.Path))
		}
		query := r.URL.Query()
		if query.Get("app_version_number") != appVersionNumber || query.Get("device_uuid") != deviceUUID {
			setErr(errors.New("public query params missing on " + r.URL.Path))
		}
		switch r.URL.Path {
		case "/api/v1/auth/captcha":
			captchaForm = cloneValues(form)
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"success":1,"data":{"captcha_key":"key-1","image":"image-1","expires_in":300}}`))
		case "/api/v1/sessions":
			loginForm = cloneValues(form)
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"success":1,"data":{"token":"tok-1","user":{"id":7,"name":"tester"}}}`))
		default:
			setErr(errors.New("unexpected path " + r.URL.Path))
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	fingerprint, err := netx.NewProxiedFingerprintClient(nil, netx.FingerprintOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer fingerprint.Close()

	transport := &transport{
		host:       server.URL,
		client:     fingerprintFetchClient(fingerprint),
		deviceUUID: deviceUUID,
		device:     DeviceCredentials{DeviceID: deviceID, DeviceSecret: deviceSecret},
	}
	client := clientWithTransport(transport)

	captcha, err := client.FetchCaptcha(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if captcha.CaptchaKey != "key-1" || captcha.Image != "image-1" || captcha.ExpiresIn != 300 {
		t.Fatalf("captcha = %#v", captcha)
	}

	info, err := client.LoginWithCaptcha(context.Background(), "user1", "pass1", captcha.CaptchaKey, "1234")
	if err != nil {
		t.Fatal(err)
	}
	if info.UserID != "7" || info.Username != "tester" {
		t.Fatalf("login info = %#v", info)
	}
	mu.Lock()
	gotErr := handlerErr
	mu.Unlock()
	if gotErr != nil {
		t.Fatal(gotErr)
	}
	if captchaForm.Get("captcha_key") != "" || captchaForm.Get("username") != "" {
		t.Fatalf("captcha request should not carry login fields: %#v", captchaForm)
	}
	if loginForm.Get("username") != "user1" || loginForm.Get("password") != "pass1" ||
		loginForm.Get("captcha_key") != "key-1" || loginForm.Get("captcha") != "1234" {
		t.Fatalf("login form = %#v", loginForm)
	}
	if !client.TokenValid() {
		t.Fatal("token should be valid after login")
	}
}

func cloneValues(values url.Values) url.Values {
	cloned := make(url.Values, len(values))
	for key, items := range values {
		cloned[key] = append([]string(nil), items...)
	}
	return cloned
}

func TestLoginWithCaptchaRequiresCaptchaFields(t *testing.T) {
	client := clientWithTransport(&fixtureTransport{})
	_, err := client.LoginWithCaptcha(context.Background(), "user", "pass", "", "")
	if !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("login error = %v, want invalid captcha error", err)
	}
}

func TestEnsureLoginRequiresCaptcha(t *testing.T) {
	client := clientWithTransport(&fixtureTransport{})
	client.SetCredentials("user", "pass")
	if err := client.EnsureLogin(context.Background()); !errors.Is(err, ErrCaptchaRequired) {
		t.Fatalf("EnsureLogin error = %v, want ErrCaptchaRequired", err)
	}

	client.SetCredentials("", "")
	if err := client.EnsureLogin(context.Background()); !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("EnsureLogin error = %v, want ErrLoginRequired", err)
	}
}

func TestBrowseRejectedTokenRequiresCaptchaLogin(t *testing.T) {
	loginAttempted := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		loginAttempted = true
		http.Error(w, "unexpected login attempt", http.StatusInternalServerError)
	}))
	defer server.Close()

	previousBase := webBaseURL
	webBaseURL = server.URL
	defer func() { webBaseURL = previousBase }()

	fingerprint, err := netx.NewProxiedFingerprintClient(nil, netx.FingerprintOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer fingerprint.Close()

	transport := &authRetryTransport{success: fixtureFile(t, "browse.json")}
	client := clientWithTransport(transport)
	client.fetch = fingerprintFetchClient(fingerprint)
	client.deviceUUID = "00000000-0000-4000-8000-000000000000"
	client.SetCredentials("user1", "pass1")
	client.RestoreSession("stale-token", time.Now().Add(time.Hour))
	invalidations := 0
	cleared := ""
	client.SetSessionInvalidator(func(token string) {
		invalidations++
		cleared = token
	})

	_, err = client.Browse(context.Background(), domain.BrowseOptions{
		UseAccount: true, Main: []string{"m"}, Sort: "update", Order: "desc", Page: 1, Limit: 20,
	})
	if !errors.Is(err, ErrCaptchaRequired) {
		t.Fatalf("browse error = %v, want ErrCaptchaRequired", err)
	}
	if transport.calls != 1 {
		t.Fatalf("API calls = %d, want 1", transport.calls)
	}
	if loginAttempted {
		t.Fatal("browse must not attempt an automatic login")
	}
	if token := client.accessToken(); token != "" {
		t.Fatalf("rejected token = %q, want cleared", token)
	}
	if invalidations != 1 || cleared != "stale-token" {
		t.Fatalf("session invalidations = %d (token %q), want 1 (stale-token)", invalidations, cleared)
	}
}

func TestRestoreSessionHonorsExpiry(t *testing.T) {
	client := clientWithTransport(&fixtureTransport{})
	client.SetCredentials("user", "pass")
	expiresAt := time.Now().Add(time.Hour)
	client.RestoreSession("tok-1", expiresAt)
	if !client.TokenValid() {
		t.Fatal("unexpired token should be restored")
	}
	if username, token, gotExpiry := client.SessionSnapshot(); username != "user" || token != "tok-1" || !gotExpiry.Equal(expiresAt) {
		t.Fatalf("session = %q, %q, %v", username, token, gotExpiry)
	}

	expired := clientWithTransport(&fixtureTransport{})
	expired.RestoreSession("tok-2", time.Now().Add(-time.Minute))
	if expired.TokenValid() {
		t.Fatal("expired token must be ignored")
	}
	if _, token, _ := expired.SessionSnapshot(); token != "" {
		t.Fatalf("expired token = %q, want empty", token)
	}
}

func TestCredentialChangeClearsSession(t *testing.T) {
	client := clientWithTransport(&fixtureTransport{})
	client.SetCredentials("user1", "pass1")
	client.RestoreSession("tok-1", time.Now().Add(time.Hour))
	invalidations := 0
	cleared := ""
	client.SetSessionInvalidator(func(token string) {
		invalidations++
		cleared = token
	})

	client.SetCredentials("user2", "pass2")
	if client.TokenValid() {
		t.Fatal("token should be cleared after credentials change")
	}
	if invalidations != 1 || cleared != "tok-1" {
		t.Fatalf("session invalidations = %d (token %q), want 1 (tok-1)", invalidations, cleared)
	}

	client.SetCredentials("user2", "pass2")
	if invalidations != 1 {
		t.Fatalf("unchanged credentials must not notify again, got %d", invalidations)
	}
}

func TestRequiresWebFallbackRecognizesAuthActions(t *testing.T) {
	for _, scenario := range []struct {
		action string
		want   bool
	}{
		{action: "JWTVerificationError", want: true},
		{action: "LoginRequired", want: true},
		{action: "TokenExpired", want: true},
		{action: "TokenInvalid", want: true},
		{action: "Unauthorized", want: true},
		{action: "AuthRequired", want: true},
		{action: "TokenQuotaExceeded", want: false},
		{action: "LoginRateLimited", want: false},
		{action: "MovieNotFound", want: false},
	} {
		if got := requiresWebFallback(&APIError{Action: scenario.action}); got != scenario.want {
			t.Fatalf("requiresWebFallback(%q) = %v, want %v", scenario.action, got, scenario.want)
		}
	}
}

func TestTagsPrefersLocalizedCategory(t *testing.T) {
	transport := &fixtureTransport{responses: map[string][]byte{
		"/api/v2/tags": []byte(`{"success":true,"data":{"tags":[{"category":"Body","category_zht":"身材"}]}}`),
	}}
	categories, err := clientWithTransport(transport).Tags(t.Context(), domain.ZoneCensored)
	if err != nil || len(categories) != 1 || categories[0].Name != "身材" {
		t.Fatalf("localized categories = %#v, %v", categories, err)
	}
}

func TestTagsParsesTaxonomy(t *testing.T) {
	transport := &fixtureTransport{responses: map[string][]byte{
		"/api/v2/tags": fixtureFile(t, "tags_zh.json"),
	}}
	client := clientWithTransport(transport)

	categories, err := client.Tags(context.Background(), domain.ZoneCensored)
	if err != nil {
		t.Fatal(err)
	}
	if len(categories) != 1 || categories[0].ID != "category-1" || categories[0].Name != "身材" || len(categories[0].Tags) != 2 {
		t.Fatalf("categories = %#v", categories)
	}
	if categories[0].Tags[0].Name != "高挑" {
		t.Fatalf("first tag = %#v", categories[0].Tags[0])
	}
	if categories[0].Tags[1].Name != "纖細" {
		t.Fatalf("second tag = %#v", categories[0].Tags[1])
	}
}

func TestEntityBrowseDoesNotLogin(t *testing.T) {
	transport := &fixtureTransport{responses: map[string][]byte{
		"/api/v1/movies/tags": fixtureFile(t, "browse.json"),
	}}
	client := clientWithTransport(transport)
	client.SetCredentials("user", "pass")

	if _, err := client.Browse(context.Background(), domain.BrowseOptions{
		EntityType: domain.EntityActor, EntityID: "actor-1",
		Sort: "release", Order: "desc", Page: 1, Limit: 20,
	}); err != nil {
		t.Fatalf("entity browse should not require login: %v", err)
	}
}

func TestLoginInfoParsesUser(t *testing.T) {
	info := loginInfo("fallback", json.RawMessage(`{"id":42,"name":"tester"}`))
	if info.UserID != "42" || info.Username != "tester" {
		t.Fatalf("info = %#v", info)
	}
	if empty := loginInfo("fallback", nil); empty.Username != "fallback" || empty.UserID != "" {
		t.Fatalf("empty info = %#v", empty)
	}
}
