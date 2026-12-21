package pikpak

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/pan"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/shield/captcha/init" {
			fmt.Fprint(w, `{"captcha_token":"test-captcha","expires_in":300}`)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return NewWithBases(server.URL, server.URL)
}

func TestClientTransportsUseConfiguredProxy(t *testing.T) {
	const proxyURL = "http://127.0.0.1:7890"
	enabled, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: true, URL: proxyURL})
	if err != nil {
		t.Fatal(err)
	}
	client := New(enabled)
	defer client.Close()

	request, err := http.NewRequest(http.MethodGet, "https://api-drive.mypikpak.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	api, ok := client.http.Transport.(*netx.ThrottleTransport)
	if !ok {
		t.Fatalf("API transport = %T", client.http.Transport)
	}
	transports := map[string]http.RoundTripper{"api": api.Base, "media": client.media.Transport}
	for name, transport := range transports {
		base, ok := transport.(*http.Transport)
		if !ok || base.Proxy == nil {
			t.Fatalf("%s transport does not follow the upstream proxy", name)
		}
		got, err := base.Proxy(request)
		if err != nil || got == nil || got.String() != proxyURL {
			t.Fatalf("%s proxy = %v, %v; want %s", name, got, err, proxyURL)
		}
	}

	disabled, err := netx.NewProxyManager(netx.ProxyConfig{Enabled: false, URL: proxyURL})
	if err != nil {
		t.Fatal(err)
	}
	direct := New(disabled)
	defer direct.Close()
	media, ok := direct.media.Transport.(*http.Transport)
	if !ok || media.Proxy == nil {
		t.Fatal("media transport must keep resolving the proxy per request")
	}
	if got, err := media.Proxy(request); err != nil || got != nil {
		t.Fatalf("disabled proxy = %v, %v; want direct", got, err)
	}
}

func TestPollDeviceLoginMapsStates(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		body      string
		wantState pan.LoginState
	}{
		{"pending", http.StatusBadRequest, `{"error":"authorization_pending","error_code":4050}`, pan.LoginWaiting},
		{"slow down", http.StatusBadRequest, `{"error":"slow_down"}`, pan.LoginWaiting},
		{"scanned", http.StatusBadRequest, `{"error":"waiting_consent"}`, pan.LoginScanned},
		{"denied", http.StatusBadRequest, `{"error":"access_denied"}`, pan.LoginCanceled},
		{"expired", http.StatusBadRequest, `{"error":"expired_token"}`, pan.LoginExpired},
		{"invalid grant", http.StatusBadRequest, `{"error":"invalid_grant"}`, pan.LoginExpired},
		{"authorized", http.StatusOK, `{"access_token":"access","refresh_token":"refresh","expires_in":7200}`, pan.LoginAuthorized},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/auth/token" {
					t.Errorf("path = %s", r.URL.Path)
				}
				w.WriteHeader(testCase.status)
				fmt.Fprint(w, testCase.body)
			})
			_, state, err := client.PollDeviceLogin(context.Background(), "device")
			if err != nil {
				t.Fatal(err)
			}
			if state != testCase.wantState {
				t.Fatalf("state = %q, want %q", state, testCase.wantState)
			}
		})
	}
}

func TestRefreshTokenPreservesRefreshTokenWhenOmitted(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/token" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"access_token":"new-access","expires_in":7200}`)
	})
	tokens, err := client.RefreshToken(context.Background(), "old-refresh")
	if err != nil {
		t.Fatal(err)
	}
	if tokens.AccessToken != "new-access" || tokens.RefreshToken != "old-refresh" {
		t.Fatalf("tokens = %+v", tokens)
	}
}

func TestRefreshTokenClassifiesErrors(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantUnauth   bool
		wantUpstream bool
	}{
		{"invalid grant", http.StatusBadRequest, `{"error":"invalid_grant"}`, true, false},
		{"explicit rejection in success body", http.StatusOK, `{"error":"invalid_grant"}`, true, false},
		{"invalid token", http.StatusForbidden, `{"error":"invalid_token"}`, true, false},
		{"unauthorized text", http.StatusUnauthorized, `unauthorized`, true, false},
		{"blocked", http.StatusForbidden, `{"message":"blocked"}`, false, true},
		{"invalid request", http.StatusBadRequest, `{"error":"invalid_request"}`, false, true},
		{"server error", http.StatusInternalServerError, `internal error`, false, true},
		{"malformed success", http.StatusOK, `<html>proxy error</html>`, false, true},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(testCase.status)
				fmt.Fprint(w, testCase.body)
			})
			_, err := client.RefreshToken(context.Background(), "refresh")
			if err == nil {
				t.Fatal("expected error")
			}
			if errors.Is(err, pan.ErrUnauthorized) != testCase.wantUnauth {
				t.Fatalf("errors.Is(ErrUnauthorized) = %v, err = %v", errors.Is(err, pan.ErrUnauthorized), err)
			}
			if domain.IsKind(err, domain.KindUpstream) != testCase.wantUpstream {
				t.Fatalf("domain.IsKind(Upstream) = %v, err = %v", domain.IsKind(err, domain.KindUpstream), err)
			}
			if testCase.status >= 500 {
				var upstream *domain.HTTPError
				if !errors.As(err, &upstream) || upstream.StatusCode != testCase.status {
					t.Fatalf("lost upstream status: %v", err)
				}
			}
		})
	}
}

func TestListAllowsRateLimitWordsInNames(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"files":[{"id":"1","name":"限流 rate limit.mp4","kind":"drive#file"}]}`)
	})
	page, err := client.List(t.Context(), "token", "0", 0, 10)
	if err != nil || len(page.Files) != 1 || page.Files[0].Name != "限流 rate limit.mp4" {
		t.Fatalf("list = %+v, err = %v", page, err)
	}
}

func TestInfoClassifiesHTTPFailures(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		kind   domain.Kind
	}{
		{404, "missing", domain.KindNotFound},
		{403, "blocked", domain.KindUpstream},
		{403, `{"message":"rate limit"}`, domain.KindRateLimited},
		{429, "busy", domain.KindRateLimited},
		{503, "unavailable", domain.KindUpstream},
	} {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(test.status)
			fmt.Fprint(w, test.body)
		})
		_, err := client.Info(t.Context(), "token", "file")
		if !domain.IsKind(err, test.kind) || errors.Is(err, pan.ErrNotFound) != (test.status == 404) {
			t.Errorf("HTTP %d %s: %v", test.status, test.body, err)
		}
		if test.status == 503 {
			var upstream *domain.HTTPError
			if !errors.As(err, &upstream) || upstream.StatusCode != 503 || upstream.RetryAfter != 120*time.Second {
				t.Errorf("missing retry metadata: %v", err)
			}
		}
	}
}

func TestAccountEndpointNotFoundIsUpstreamFailure(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	_, err := client.Account(t.Context(), "token")
	var upstream *domain.HTTPError
	if !errors.As(err, &upstream) || upstream.StatusCode != 404 || errors.Is(err, pan.ErrNotFound) {
		t.Fatalf("account endpoint HTTP 404: %v", err)
	}
}

func TestCaptchaFailureIsNotAccountRejection(t *testing.T) {
	for _, status := range []int{401, 403, 404} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			fmt.Fprint(w, `{"error":"invalid_token"}`)
		}))
		client := NewWithBases(server.URL, server.URL)
		_, err := client.Info(t.Context(), "token", "file")
		server.Close()
		if !domain.IsKind(err, domain.KindUpstream) {
			t.Errorf("captcha HTTP %d: %v", status, err)
		}
	}
}

func TestListFetchesAllPagesAndCaches(t *testing.T) {
	calls := 0
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/drive/v1/files" {
			t.Errorf("path = %s", r.URL.Path)
			return
		}
		if r.Header.Get("x-captcha-token") != "test-captcha" {
			t.Errorf("x-captcha-token = %q", r.Header.Get("x-captcha-token"))
		}
		if parent := r.URL.Query().Get("parent_id"); parent != "" && parent != "folder-1" {
			t.Errorf("unexpected parent_id = %q", parent)
		}
		calls++
		if r.URL.Query().Get("page_token") == "" {
			fmt.Fprint(w, `{"files":[{"id":"folder-1","parent_id":"","name":"Media","kind":"drive#folder"},`+
				`{"id":"file-1","parent_id":"","name":"a.mp4","kind":"drive#file","size":"10"}],"next_page_token":"next"}`)
			return
		}
		fmt.Fprint(w, `{"files":[{"id":"file-2","parent_id":"","name":"b.mp4","kind":"drive#file","size":"20"}]}`)
	})

	first, err := client.List(context.Background(), "token", "0", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if first.Total != 3 || len(first.Files) != 2 || first.HasMore == nil || !*first.HasMore {
		t.Fatalf("first page = %+v", first)
	}
	if len(first.Path) != 1 || first.Path[0].Name != "PikPak" {
		t.Fatalf("root path = %+v", first.Path)
	}

	second, err := client.List(context.Background(), "token", "0", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if second.Total != 3 || len(second.Files) != 1 || second.Files[0].ID != "file-2" || second.HasMore == nil || *second.HasMore {
		t.Fatalf("second page = %+v", second)
	}
	if calls != 2 {
		t.Fatalf("file list calls = %d, want 2", calls)
	}

	subfolder, err := client.List(context.Background(), "token", "folder-1", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(subfolder.Path) != 2 || subfolder.Path[1].ID != "folder-1" || subfolder.Path[1].Name != "Media" {
		t.Fatalf("subfolder path = %+v", subfolder.Path)
	}
}

func TestAccountReadsWrappedQuotaAndSendsClientHeaders(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/user/me":
			fmt.Fprint(w, `{"data":{"value":{"data":{"sub":"pikpak-user","name":"Tester","picture":"https://img.example/avatar.png"}}}}`)
		case "/drive/v1/about":
			if r.Header.Get("x-client-id") == "" || r.Header.Get("x-client-version") == "" {
				t.Errorf("missing PikPak client headers")
			}
			fmt.Fprint(w, `{"data":{"value":{"quota":{"limit":"2048","usage":"512"}}}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	account, err := client.Account(context.Background(), "token")
	if err != nil {
		t.Fatal(err)
	}
	if account.ID != "pikpak-user" || account.Name != "Tester" {
		t.Fatalf("account = %+v", account)
	}
	if account.Space.Total.Bytes != 2048 || account.Space.Used.Bytes != 512 || account.Space.Remaining.Bytes != 1536 {
		t.Fatalf("space = %+v", account.Space)
	}
}

func TestListReturnsEmptyArrayForEmptyDirectory(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"files":[]}`)
	})
	page, err := client.List(context.Background(), "token", "0", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if page.Files == nil || len(page.Files) != 0 || page.Total != 0 || page.HasMore == nil || *page.HasMore {
		t.Fatalf("empty page = %+v", page)
	}
}

func TestListResolvesNestedDirectoryAfterRestart(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/files/folder-2":
			fmt.Fprint(w, `{"id":"folder-2","parent_id":"folder-1","name":"Child","kind":"drive#folder"}`)
		case "/drive/v1/files/folder-1":
			fmt.Fprint(w, `{"id":"folder-1","parent_id":"","name":"Media","kind":"drive#folder"}`)
		case "/drive/v1/files":
			fmt.Fprint(w, `{"files":[]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	page, err := client.List(context.Background(), "token", "folder-2", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Path) != 3 || page.Path[1].ID != "folder-1" || page.Path[1].Name != "Media" || page.Path[2].ID != "folder-2" {
		t.Fatalf("nested path = %+v", page.Path)
	}
}

func TestResolveDirectoryUsesCachedMetadataWithoutRequest(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected upstream request %s", r.URL.Path)
	})
	acctKey := accountCacheKey("token")
	client.rememberDirectory(acctKey, "folder-1", "", "Media")
	client.rememberDirectory(acctKey, "folder-2", "folder-1", "Child")
	info, err := client.ResolveDirectory(context.Background(), "token", "folder-2")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "Child" || len(info.Path) != 3 ||
		info.Path[1].ID != "folder-1" || info.Path[1].Name != "Media" ||
		info.Path[2].ID != "folder-2" || info.Path[2].Name != "Child" {
		t.Fatalf("resolved directory = %+v", info)
	}
}

func TestResolveDirectoryFetchesMetadataWithoutListing(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/files/folder-2":
			fmt.Fprint(w, `{"id":"folder-2","parent_id":"folder-1","name":"Child","kind":"drive#folder"}`)
		case "/drive/v1/files/folder-1":
			fmt.Fprint(w, `{"id":"folder-1","parent_id":"","name":"Media","kind":"drive#folder"}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	})
	info, err := client.ResolveDirectory(context.Background(), "token", "folder-2")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "Child" || len(info.Path) != 3 ||
		info.Path[1].ID != "folder-1" || info.Path[1].Name != "Media" ||
		info.Path[2].ID != "folder-2" || info.Path[2].Name != "Child" {
		t.Fatalf("resolved directory = %+v", info)
	}
}

func TestInfoResolvesFileParentPath(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/files/file-1":
			fmt.Fprint(w, `{"id":"file-1","parent_id":"folder-1","name":"Movie.mp4","kind":"drive#file","size":"10"}`)
		case "/drive/v1/files/folder-1":
			fmt.Fprint(w, `{"id":"folder-1","parent_id":"","name":"Media","kind":"drive#folder"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	info, err := client.Info(context.Background(), "token", "file-1")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "file-1" || info.Name != "Movie.mp4" || len(info.Path) != 2 || info.Path[1].ID != "folder-1" {
		t.Fatalf("info = %+v", info)
	}
}

func TestDownloadAndPlayURLUseFileMedia(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/drive/v1/files/file-1" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		fmt.Fprint(w, `{"id":"file-1","parent_id":"","name":"Movie.mp4","kind":"drive#file",`+
			`"web_content_link":"https://cdn.example/download.mp4",`+
			`"medias":[{"link":{"url":"https://cdn.example/1080.mp4"},"video":{"height":1080},"is_origin":true},`+
			`{"link":{"url":"https://cdn.example/720.mp4"},"video":{"height":720}}]}`)
	})
	download, err := client.DownloadURL(context.Background(), "token", "file-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if download != "https://cdn.example/download.mp4" {
		t.Fatalf("download = %q", download)
	}
	sources, err := client.PlayURL(context.Background(), "token", "file-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources[0].Definition != 1080 || sources[0].Height != 1080 || sources[1].Height != 720 {
		t.Fatalf("sources = %+v", sources)
	}
}

func TestTranscodeOnlyFileRequiresPlayURL(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"file","medias":[{"link":{"url":"https://cdn.example/720.mp4"},"video":{"height":720}}]}`)
	})
	if url, err := client.DownloadURL(t.Context(), "token", "file", ""); url != "" || !errors.Is(err, pan.ErrDownloadUnavailable) {
		t.Fatalf("download = %q, err = %v", url, err)
	}
	sources, err := client.PlayURL(t.Context(), "token", "file", "")
	if err != nil || len(sources) != 1 || sources[0].Height != 720 {
		t.Fatalf("playback = %+v, err = %v", sources, err)
	}
}

func TestGetFileMapsMissingFileToPanNotFound(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/drive/v1/files/missing" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		fmt.Fprint(w, `{}`)
	})
	if _, err := client.getFile(context.Background(), "token", "missing"); !errors.Is(err, pan.ErrNotFound) {
		t.Fatalf("getFile missing error = %v, want ErrNotFound", err)
	}
}

// A parent directory lookup failure must not look like a missing target file.
func TestInfoParentLookupFailureIsNotMissingOutput(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/drive/v1/files/file-1":
				fmt.Fprint(w, `{"id":"file-1","parent_id":"parent-1","name":"Movie.mp4","kind":"drive#file","size":"104857600"}`)
			case "/drive/v1/files/parent-1":
				w.WriteHeader(status)
				fmt.Fprint(w, `{}`)
			default:
				t.Errorf("unexpected path %s", r.URL.Path)
			}
		})
		_, err := client.Info(t.Context(), "token", "file-1")
		if err == nil || errors.Is(err, pan.ErrNotFound) {
			t.Errorf("parent HTTP %d: expected a distinct parent lookup error, got %v", status, err)
		}
	}
}

func TestOfflineTasksMapsPikPakPhases(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/drive/v1/tasks" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		fmt.Fprint(w, `{"tasks":[`+
			`{"id":"task-1","phase":"PHASE_TYPE_RUNNING","progress":42,"file_id":"file-1","params":{"url":"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311"},"reference_resource":{"parent_id":"folder-1"}},`+
			`{"id":"task-2","phase":"PHASE_TYPE_COMPLETE","progress":100,"file_id":"file-2","params":{"url":"magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},"reference_resource":{"parent_id":"folder-2"}},`+
			`{"id":"task-3","phase":"PHASE_TYPE_PENDING","progress":0,"file_id":"","params":{"url":"magnet:?xt=urn:btih:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"},"reference_resource":{"parent_id":""}}]}`)
	})
	page, err := client.OfflineTasks(context.Background(), "token", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tasks) != 3 || page.Tasks[0].Hash != "62cb85b6c39d7038b330ef922fe7bb830394e311" ||
		page.Tasks[0].Status != pan.OfflineStatusRunning || page.Tasks[1].Status != pan.OfflineStatusDone ||
		page.Tasks[0].DirectoryID != "folder-1" || page.Tasks[1].DirectoryID != "folder-2" ||
		page.Tasks[2].DirectoryID != "0" {
		t.Fatalf("offline page = %+v", page)
	}
}

func TestAddOfflineNormalizesRootDirectory(t *testing.T) {
	type payload struct {
		ParentID   string `json:"parent_id"`
		FolderType string `json:"folder_type"`
	}
	var payloads []payload
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/drive/v1/files" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			return
		}
		var body payload
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, body)
		fmt.Fprint(w, `{"task":{"id":"task-1"}}`)
	})
	cases := []struct {
		directory, parent, folderType string
	}{
		{"", "", "DOWNLOAD"},
		{"0", "", "DOWNLOAD"},
		{"root", "", "DOWNLOAD"},
		{"folder-1", "folder-1", ""},
	}
	for _, tc := range cases {
		if _, err := client.AddOffline(context.Background(), "token",
			"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311", tc.directory); err != nil {
			t.Fatal(err)
		}
	}
	if len(payloads) != len(cases) {
		t.Fatalf("payloads = %+v", payloads)
	}
	for i, tc := range cases {
		if payloads[i].ParentID != tc.parent || payloads[i].FolderType != tc.folderType {
			t.Fatalf("directory %q payload = %+v, want parent=%q folder_type=%q",
				tc.directory, payloads[i], tc.parent, tc.folderType)
		}
	}
}

func makeTestJWT(t *testing.T, sub, jti string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payloadBytes, err := json.Marshal(map[string]string{"sub": sub, "jti": jti})
	if err != nil {
		t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	return header + "." + payload + ".sig"
}

func TestMultiAccountIsolationAcrossCaptchaListsAndDirs(t *testing.T) {
	tokenA1 := makeTestJWT(t, "user-a", "1")
	tokenA2 := makeTestJWT(t, "user-a", "2")
	tokenB := makeTestJWT(t, "user-b", "1")

	var captchaUsers []string
	var listCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/shield/captcha/init":
			var body struct {
				Meta map[string]string `json:"meta"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			uid := body.Meta["user_id"]
			captchaUsers = append(captchaUsers, uid)
			fmt.Fprintf(w, `{"captcha_token":"cap-%s","expires_in":300}`, uid)
		case "/drive/v1/files/shared-dir":
			if r.Header.Get("authorization") == "Bearer "+tokenB {
				if got := r.Header.Get("x-captcha-token"); got != "cap-user-b" {
					t.Errorf("user-b captcha = %q", got)
				}
				fmt.Fprint(w, `{"id":"shared-dir","parent_id":"","name":"DirB","kind":"drive#folder"}`)
				return
			}
			if got := r.Header.Get("x-captcha-token"); got != "cap-user-a" {
				t.Errorf("user-a captcha = %q", got)
			}
			fmt.Fprint(w, `{"id":"shared-dir","parent_id":"","name":"DirA","kind":"drive#folder"}`)
		case "/drive/v1/files":
			listCalls.Add(1)
			if r.Header.Get("authorization") == "Bearer "+tokenB {
				fmt.Fprint(w, `{"files":[{"id":"b1","parent_id":"shared-dir","name":"b.mp4","kind":"drive#file","size":"2"}]}`)
				return
			}
			fmt.Fprint(w, `{"files":[{"id":"a1","parent_id":"shared-dir","name":"a.mp4","kind":"drive#file","size":"1"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	client := NewWithBases(server.URL, server.URL)

	pageA, err := client.List(context.Background(), tokenA1, "shared-dir", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	pageB, err := client.List(context.Background(), tokenB, "shared-dir", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if pageA.Path[1].Name != "DirA" || len(pageA.Files) != 1 || pageA.Files[0].ID != "a1" {
		t.Fatalf("pageA = %+v", pageA)
	}
	if pageB.Path[1].Name != "DirB" || len(pageB.Files) != 1 || pageB.Files[0].ID != "b1" {
		t.Fatalf("pageB = %+v", pageB)
	}

	// Refreshed token for user-a (same sub) reuses user-a's cached list & dirs without extra upstream calls.
	pageA2, err := client.List(context.Background(), tokenA2, "shared-dir", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pageA2.Files) != 1 || pageA2.Files[0].ID != "a1" {
		t.Fatalf("pageA2 = %+v", pageA2)
	}
	if got := listCalls.Load(); got != 2 {
		t.Fatalf("list calls = %d, want 2", got)
	}
	for _, uid := range captchaUsers {
		if uid != "user-a" && uid != "user-b" {
			t.Fatalf("unexpected captcha user_id %q", uid)
		}
	}
}

func TestCaptchaAndListFilesSingleflight(t *testing.T) {
	var captchaCalls atomic.Int32
	var listCalls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/shield/captcha/init":
			captchaCalls.Add(1)
			time.Sleep(40 * time.Millisecond)
			fmt.Fprint(w, `{"captcha_token":"sf-cap","expires_in":300}`)
		case "/drive/v1/files":
			listCalls.Add(1)
			time.Sleep(40 * time.Millisecond)
			fmt.Fprint(w, `{"files":[{"id":"f1","parent_id":"","name":"a.mp4","kind":"drive#file","size":"1"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	client := NewWithBases(server.URL, server.URL)

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			page, err := client.List(context.Background(), "token", "0", 0, 100)
			if err != nil {
				errs <- err
				return
			}
			if len(page.Files) != 1 || page.Files[0].ID != "f1" {
				errs <- fmt.Errorf("unexpected page %+v", page)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := captchaCalls.Load(); got != 1 {
		t.Fatalf("captcha init calls = %d, want 1", got)
	}
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("list calls = %d, want 1", got)
	}
}

func TestCachesRespectBoundsAndRefreshExpiredDirMeta(t *testing.T) {
	name := "OldName"
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/files/dir-1":
			fmt.Fprintf(w, `{"id":"dir-1","parent_id":"","name":%q,"kind":"drive#folder"}`, name)
		case "/drive/v1/files/dir-2":
			fmt.Fprint(w, `{"id":"dir-2","parent_id":"dir-1","name":"Child","kind":"drive#folder"}`)
		case "/drive/v1/files":
			fmt.Fprint(w, `{"files":[]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})

	now := time.Now()
	for i := range maxListCacheEntries + 10 {
		client.storeList(fmt.Sprintf("k-%d", i), nil, now.Add(time.Duration(i)*time.Millisecond))
	}
	if got := len(client.lists); got > maxListCacheEntries {
		t.Fatalf("lists cache len = %d, want <= %d", got, maxListCacheEntries)
	}
	for i := range maxCaptchaEntries + 10 {
		client.storeCaptcha(fmt.Sprintf("c-%d", i), captchaEntry{token: "t", expiresAt: now.Add(time.Duration(i+1) * time.Second)}, now)
	}
	if got := len(client.captchas); got > maxCaptchaEntries {
		t.Fatalf("captchas cache len = %d, want <= %d", got, maxCaptchaEntries)
	}
	for i := range maxDirMetaEntries + 10 {
		client.rememberDirectory("acct", fmt.Sprintf("d-%d", i), "", "name")
	}
	if got := len(client.dirs); got > maxDirMetaEntries {
		t.Fatalf("dirs cache len = %d, want <= %d", got, maxDirMetaEntries)
	}

	page1, err := client.List(context.Background(), "token", "dir-1", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page1.Path[1].Name != "OldName" {
		t.Fatalf("initial dir name = %q, want OldName", page1.Path[1].Name)
	}
	// Expire cached dir metadata and rename upstream; next call must refresh.
	name = "NewName"
	acctKey := accountCacheKey("token")
	client.mu.Lock()
	entry := client.dirs[acctKey+"|dir-1"]
	entry.expiresAt = time.Now().Add(-time.Second)
	client.dirs[acctKey+"|dir-1"] = entry
	client.mu.Unlock()

	page2, err := client.List(context.Background(), "token", "dir-1", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page2.Path[1].Name != "NewName" {
		t.Fatalf("refreshed dir name = %q, want NewName", page2.Path[1].Name)
	}

	// Child dir cached while parent dir is evicted must re-resolve parent path.
	if _, err := client.List(context.Background(), "token", "dir-2", 0, 1); err != nil {
		t.Fatal(err)
	}
	name = "ParentRecovered"
	client.mu.Lock()
	delete(client.dirs, acctKey+"|dir-1")
	client.mu.Unlock()

	page3, err := client.List(context.Background(), "token", "dir-2", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page3.Path) != 3 || page3.Path[1].Name != "ParentRecovered" || page3.Path[2].Name != "Child" {
		t.Fatalf("recovered nested path = %+v", page3.Path)
	}
}

func TestListSingleEntryFastPathDoesNotCrawlAllPages(t *testing.T) {
	var listCalls int
	var limits []string
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/files/folder-1":
			fmt.Fprint(w, `{"id":"folder-1","parent_id":"","name":"Media","kind":"drive#folder"}`)
		case "/drive/v1/files":
			listCalls++
			limits = append(limits, r.URL.Query().Get("limit"))
			if r.URL.Query().Get("limit") == "1" {
				fmt.Fprint(w, `{"files":[{"id":"f1","parent_id":"folder-1","name":"a.mp4","kind":"drive#file","size":"1"}],"next_page_token":"page-2"}`)
				return
			}
			if r.URL.Query().Get("page_token") == "" {
				fmt.Fprint(w, `{"files":[{"id":"f1","parent_id":"folder-1","name":"a.mp4","kind":"drive#file","size":"1"}],"next_page_token":"page-2"}`)
				return
			}
			fmt.Fprint(w, `{"files":[{"id":"f2","parent_id":"folder-1","name":"b.mp4","kind":"drive#file","size":"2"}]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})

	probe, err := client.List(context.Background(), "token", "folder-1", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if listCalls != 1 || limits[0] != "1" || probe.HasMore == nil || !*probe.HasMore || len(probe.Files) != 1 || len(probe.Path) != 2 || probe.Path[1].Name != "Media" {
		t.Fatalf("probe = %+v, calls=%d limits=%v", probe, listCalls, limits)
	}

	// Fast path must not pollute the full-directory cache.
	full, err := client.List(context.Background(), "token", "folder-1", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if full.Total != 2 || len(full.Files) != 2 || listCalls != 3 {
		t.Fatalf("full = %+v, calls=%d limits=%v", full, listCalls, limits)
	}
}

func TestSpacePreservesQuotaErrors(t *testing.T) {
	t.Run("primary error with empty fallback", func(t *testing.T) {
		fallbackCalls := 0
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/drive/v1/about" && r.URL.RawQuery == "with_quotas=true" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			fallbackCalls++
			fmt.Fprint(w, `{}`)
		})
		if space, err := client.space(t.Context(), "token"); err == nil || space != (pan.AccountSpace{}) || fallbackCalls != 1 {
			t.Fatalf("space=%+v fallback=%d err=%v", space, fallbackCalls, err)
		}
	})

	t.Run("empty primary with failed fallback", func(t *testing.T) {
		fallbackCalls := 0
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/drive/v1/about" && r.URL.RawQuery == "with_quotas=true" {
				fmt.Fprint(w, `{}`)
				return
			}
			fallbackCalls++
			w.WriteHeader(http.StatusInternalServerError)
		})
		if space, err := client.space(t.Context(), "token"); err == nil || space != (pan.AccountSpace{}) || fallbackCalls != 1 {
			t.Fatalf("space=%+v fallback=%d err=%v", space, fallbackCalls, err)
		}
	})

	t.Run("fallback success", func(t *testing.T) {
		fallbackCalls := 0
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/drive/v1/about" && r.URL.RawQuery == "with_quotas=true" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			fallbackCalls++
			fmt.Fprint(w, `{"data":{"value":{"quota":{"limit":"2048","usage":"512"}}}}`)
		})
		space, err := client.space(t.Context(), "token")
		if err != nil || space.Total.Bytes != 2048 || space.Used.Bytes != 512 || fallbackCalls != 1 {
			t.Fatalf("space=%+v fallback=%d err=%v", space, fallbackCalls, err)
		}
	})
}
