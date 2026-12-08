package pikpak

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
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
		})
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
	if first.Total != 3 || len(first.Files) != 2 || !first.HasMore {
		t.Fatalf("first page = %+v", first)
	}
	if len(first.Path) != 1 || first.Path[0].Name != "PikPak" {
		t.Fatalf("root path = %+v", first.Path)
	}

	second, err := client.List(context.Background(), "token", "0", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if second.Total != 3 || len(second.Files) != 1 || second.Files[0].ID != "file-2" || second.HasMore {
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
	if page.Files == nil || len(page.Files) != 0 || page.Total != 0 || page.HasMore {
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
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/drive/v1/files/file-1":
			fmt.Fprint(w, `{"id":"file-1","parent_id":"parent-1","name":"Movie.mp4","kind":"drive#file","size":"104857600"}`)
		case "/drive/v1/files/parent-1":
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	if _, err := client.Info(context.Background(), "token", "file-1"); err == nil {
		t.Fatal("expected parent lookup error")
	} else if errors.Is(err, pan.ErrNotFound) {
		t.Fatalf("parent lookup error treated as a missing target: %v", err)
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
			`{"id":"task-2","phase":"PHASE_TYPE_COMPLETE","progress":100,"file_id":"file-2","params":{"url":"magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},"reference_resource":{"parent_id":"folder-2"}}]}`)
	})
	page, err := client.OfflineTasks(context.Background(), "token", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tasks) != 2 || page.Tasks[0].Hash != "62CB85B6C39D7038B330EF922FE7BB830394E311" ||
		page.Tasks[0].Status != pan.OfflineStatusRunning || page.Tasks[1].Status != pan.OfflineStatusDone ||
		page.Tasks[0].DirectoryID != "folder-1" || page.Tasks[1].DirectoryID != "folder-2" {
		t.Fatalf("offline page = %+v", page)
	}
}
