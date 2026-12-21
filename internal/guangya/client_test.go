package guangya

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/netx"
	"github.com/ppxb/miyabi/internal/pan"
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewWithBases(server.URL, server.URL)
}

func TestClientTransportsStayDirect(t *testing.T) {
	client := NewWithBases("http://account.invalid", "http://api.invalid")
	defer client.Close()
	api, ok := client.http.Transport.(*netx.ThrottleTransport)
	if !ok {
		t.Fatalf("API transport = %T", client.http.Transport)
	}
	apiBase, ok := api.Base.(*http.Transport)
	if !ok || apiBase.Proxy != nil {
		t.Fatal("Guangya API requests must stay direct like 115")
	}
	media, ok := client.media.Transport.(*http.Transport)
	if !ok || media.Proxy != nil {
		t.Fatal("Guangya media requests must stay direct like 115")
	}
}

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("content-type", "application/json")
	_, _ = io.WriteString(w, body)
}

func TestRefreshToken(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
		kind   domain.Kind
	}{
		{"omitted", 200, `{"access_token":"new"}`, "old", 0},
		{"rotated", 200, `{"access_token":"new","refresh_token":"next"}`, "next", 0},
		{"invalid grant", 400, `{"error":"invalid_grant"}`, "", domain.KindUnauthorized},
		{"invalid token", 403, `{"error":"invalid_token"}`, "", domain.KindUnauthorized},
		{"unauthorized", 401, "unauthorized", "", domain.KindUnauthorized},
		{"blocked", 403, `{"message":"invalid_token"}`, "", domain.KindUpstream},
		{"incomplete", 200, `{}`, "", domain.KindUpstream},
		{"temporary failure", 503, `{"error":"invalid_grant"}`, "", domain.KindUpstream},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			})
			got, err := client.RefreshToken(t.Context(), "old")
			if test.want != "" {
				if err != nil || got.AccessToken != "new" || got.RefreshToken != test.want {
					t.Fatalf("unexpected refresh result, err = %v", err)
				}
			} else if !domain.IsKind(err, test.kind) || errors.Is(err, pan.ErrUnauthorized) != (test.kind == domain.KindUnauthorized) {
				t.Fatalf("want %v, got %v", test.kind, err)
			}
		})
	}
}

func TestAccount(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/user/me":
			if r.Method != http.MethodGet {
				t.Errorf("method = %s", r.Method)
			}
			if r.Header.Get("authorization") != "Bearer token" {
				t.Errorf("authorization = %q", r.Header.Get("authorization"))
			}
			writeJSON(w, `{"sub":"user-1","name":"Tester"}`)
		case "/nd.bizassets.s/v1/get_assets":
			writeJSON(w, `{"msg":"success","data":{"totalSpaceSize":10737418240,"usedSpaceSize":2147483648}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	account, err := client.Account(context.Background(), "token")
	if err != nil {
		t.Fatal(err)
	}
	if account.ID != "user-1" || account.Name != "Tester" {
		t.Fatalf("account = %+v", account)
	}
	if account.Space.Total.Bytes != 10737418240 ||
		account.Space.Used.Bytes != 2147483648 ||
		account.Space.Remaining.Bytes != 8589934592 {
		t.Fatalf("space = %+v", account.Space)
	}
	if account.Space.Total.Formatted != "10.0 GB" || account.Space.Used.Formatted != "2.0 GB" {
		t.Fatalf("formatted space = %+v", account.Space)
	}
}

func TestListAdvancesByPageAfterShortResponses(t *testing.T) {
	client := testClient(t, func(writer http.ResponseWriter, request *http.Request) {
		var body struct{ Page int }
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		writeJSON(writer, fmt.Sprintf(`{"msg":"success","data":{"total":3,"list":[{"fileId":"%d","resType":1}]}}`, body.Page+1))
	})
	defer client.Close()
	offset := 0
	for _, want := range []string{"1", "2", "3"} {
		page, err := client.List(t.Context(), t.Name(), "0", offset, 3)
		if err != nil || len(page.Files) != 1 || page.Files[0].ID != want {
			t.Fatalf("offset=%d want file %s err=%v", offset, want, err)
		}
		if page.HasMore != nil || page.NextOffset != offset+3 || page.Total != 3 {
			t.Fatalf("unexpected pagination at offset %d", offset)
		}
		if len(page.Path) != 1 || page.Path[0].ID != "0" || page.Path[0].Name != "光鸭根目录" {
			t.Fatalf("root path = %+v", page.Path)
		}
		offset = page.NextOffset
	}
}

func TestListUsesFileIDAsPickCodeAndBuildsPath(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			writeJSON(w, `{"msg":"success","data":{"total":1,"list":[{
				"fileId":"100","parentId":"10","fileName":"Movie.mp4","fileSize":"1024",
				"resType":1,"fileType":2,"ctime":1700000000,"gcid":"GCID100",
				"fullParentIds":"10/"}]}}`)
		case "/nd.bizuserres.s/v1/file/get_file_detail":
			writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"10","fileName":"Movies","resType":2}}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	page, err := client.List(context.Background(), "token", "10", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Files) != 1 {
		t.Fatalf("files = %d", len(page.Files))
	}
	file := page.Files[0]
	if file.ID != "100" || file.PickCode != "100" || file.GCID != "GCID100" || file.Size != 1024 {
		t.Fatalf("file = %+v", file)
	}
	if len(page.Path) != 1 || page.Path[0].ID != "10" || page.Path[0].Name != "Movies" {
		t.Fatalf("path = %+v", page.Path)
	}
	if page.Total != 1 || page.HasMore != nil {
		t.Fatalf("page = %+v", page)
	}
}

func TestResolveDirectoryUsesCachedPathWithoutUpstream(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected upstream request %s", r.URL.Path)
	})
	scope := directoryScope("token")
	c.rememberDirectory(scope, fileItem{FileID: "1", Name: "Movies", ResType: 2}, true)
	c.rememberDirectory(scope, fileItem{FileID: "2", Name: "HD", ResType: 2, FullParentID: "1/"}, true)
	c.rememberDirectory(scope, fileItem{FileID: "3", Name: "Action", ResType: 2, FullParentID: "1/2/"}, true)
	info, err := c.ResolveDirectory(t.Context(), "token", "3")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "Action" || len(info.Path) != 3 ||
		info.Path[0].ID != "1" || info.Path[0].Name != "Movies" ||
		info.Path[1].ID != "2" || info.Path[1].Name != "HD" ||
		info.Path[2].ID != "3" || info.Path[2].Name != "Action" {
		t.Fatalf("resolved directory = %+v", info)
	}
}

func TestResolveDirectoryFetchesOnlyMissingDetails(t *testing.T) {
	var details atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nd.bizuserres.s/v1/file/get_file_detail" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		details.Add(1)
		var body struct {
			FileID string `json:"fileId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch body.FileID {
		case "3":
			writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"3","fileName":"Action","resType":2,"fullParentIds":"1/2/"}}}`)
		case "2":
			writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"2","fileName":"HD","resType":2,"fullParentIds":"1/"}}}`)
		default:
			t.Errorf("unexpected detail lookup %q", body.FileID)
		}
	})
	scope := directoryScope("token")
	c.rememberDirectory(scope, fileItem{FileID: "1", Name: "Movies", ResType: 2}, true)
	info, err := c.ResolveDirectory(t.Context(), "token", "3")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "Action" || len(info.Path) != 3 ||
		info.Path[0].Name != "Movies" || info.Path[1].Name != "HD" || info.Path[2].ID != "3" {
		t.Fatalf("resolved directory = %+v", info)
	}
	if got := details.Load(); got != 2 {
		t.Fatalf("detail requests = %d, want 2", got)
	}
}

func TestResolveDirectoryFailsWhenAncestorLookupFails(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			FileID string `json:"fileId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch body.FileID {
		case "3":
			writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"3","fileName":"Action","resType":2,"fullParentIds":"1/2/"}}}`)
		default:
			writeJSON(w, `{"msg":"success","data":{"fileInfo":{}}}`)
		}
	})
	scope := directoryScope("token")
	c.rememberDirectory(scope, fileItem{FileID: "1", Name: "Movies", ResType: 2}, true)
	if _, err := c.ResolveDirectory(t.Context(), "token", "3"); !errors.Is(err, pan.ErrNotFound) {
		t.Fatalf("ancestor lookup error = %v", err)
	}
}

func TestResolveDirectoryRejectsFileTarget(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"9","fileName":"Movie.mp4","resType":1,"fullParentIds":"1/"}}}`)
	})
	if _, err := c.ResolveDirectory(t.Context(), "token", "9"); !domain.IsKind(err, domain.KindInvalid) {
		t.Fatalf("file target error = %v", err)
	}
}

func TestResolveDirectoryReportsMissingDirectory(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"msg":"success","data":{"fileInfo":{}}}`)
	})
	if _, err := c.ResolveDirectory(t.Context(), "token", "missing"); !errors.Is(err, pan.ErrNotFound) {
		t.Fatalf("missing directory error = %v", err)
	}
}

func TestInfoIncludesVideoGCID(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nd.bizuserres.s/v1/file/get_file_detail" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		if strings.Contains(r.URL.Path, "get_file_detail") {
			writeJSON(w, `{"msg":"success","data":{
				"fileInfo":{"fileId":"100","fileName":"Movie.mp4","fileSize":"1024","resType":1,"fullParentIds":"10/"},
				"videoResource":[
					{"gcid":"ORIGIN-GCID","info":{"source":1,"resolution":{"width":3840,"height":2160}}},
					{"gcid":"VIDEO-GCID","info":{"source":1,"defaultResolution":true,"resolution":{"width":1920,"height":1080}}}
				]}}`)
		}
	})
	info, err := client.Info(context.Background(), "token", "100")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "100" || info.PickCode != "100" || info.GCID != "VIDEO-GCID" {
		t.Fatalf("info = %+v", info)
	}
	if len(info.Path) != 1 || info.Path[0].ID != "10" {
		t.Fatalf("path = %+v", info.Path)
	}
}

func TestDownloadURLMapsSizeLimitForSidecar(t *testing.T) {
	details := 0
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/file/get_file_detail":
			details++
			writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"100","fileName":"movie.nfo","resType":1}}}`)
		case "/nd.bizuserres.s/v1/get_res_download_url":
			writeJSON(w, `{"code":254,"msg":"too large"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	for i := 0; i < 2; i++ {
		_, err := client.DownloadURL(context.Background(), "token", "100", "")
		if !errors.Is(err, pan.ErrDownloadUnavailable) {
			t.Fatalf("call %d: err = %v", i, err)
		}
	}
	if details != 2 || len(client.gcids) != 0 {
		t.Fatalf("sidecar detail requests = %d, cached GCIDs = %d; want 2 and 0", details, len(client.gcids))
	}
}

func TestDownloadURLUsesVODForVideo(t *testing.T) {
	var details atomic.Int32
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/file/get_file_detail":
			details.Add(1)
			writeJSON(w, `{"msg":"success","data":{
				"fileInfo":{"fileId":"100","fileName":"Movie.mp4","resType":1,"fullParentIds":"10/"},
				"videoResource":[{"gcid":"VIDEO-GCID"}]}}`)
		case "/userres/v1/file/get_vod_download_url":
			writeJSON(w, `{"msg":"success","data":{"signedURL":"https://cdn.example/vod.mp4","urlDuration":21600}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	address, err := client.DownloadURL(context.Background(), "token", "100", "")
	if err != nil {
		t.Fatal(err)
	}
	if address != "https://cdn.example/vod.mp4" {
		t.Fatalf("address = %q", address)
	}
	if got := details.Load(); got != 1 {
		t.Fatalf("download issued %d detail requests, want only the file", got)
	}
}

func TestDownloadURLReusesCachedGCIDAcrossCallsAndScopes(t *testing.T) {
	var details, vods atomic.Int32
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/file/get_file_detail":
			details.Add(1)
			writeJSON(w, `{"msg":"success","data":{
				"fileInfo":{"fileId":"100","fileName":"Movie.mp4","resType":1,"fullParentIds":"10/"},
				"videoResource":[{"gcid":"VIDEO-GCID"}]}}`)
		case "/userres/v1/file/get_vod_download_url":
			vods.Add(1)
			writeJSON(w, `{"msg":"success","data":{"signedURL":"https://cdn.example/vod.mp4","urlDuration":21600}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	for i := 0; i < 2; i++ {
		address, err := client.DownloadURL(context.Background(), "token", "100", "")
		if err != nil || address != "https://cdn.example/vod.mp4" {
			t.Fatalf("call %d: address=%q err=%v", i, address, err)
		}
	}
	if got := details.Load(); got != 1 {
		t.Fatalf("detail requests = %d, want 1 (cached GCID reused)", got)
	}
	if got := vods.Load(); got != 2 {
		t.Fatalf("vod requests = %d, want 2", got)
	}
	// The cache is scoped to the account token, so another account resolves its own GCID.
	if _, err := client.DownloadURL(context.Background(), "other-token", "100", ""); err != nil {
		t.Fatal(err)
	}
	if got := details.Load(); got != 2 {
		t.Fatalf("detail requests after other token = %d, want 2", got)
	}
}

func TestDownloadURLForgetsCachedGCIDWhenVODFails(t *testing.T) {
	var details, vods atomic.Int32
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/file/get_file_detail":
			details.Add(1)
			writeJSON(w, `{"msg":"success","data":{
				"fileInfo":{"fileId":"100","fileName":"Movie.mp4","resType":1,"fullParentIds":"10/"},
				"videoResource":[{"gcid":"VIDEO-GCID"}]}}`)
		case "/userres/v1/file/get_vod_download_url":
			if vods.Add(1) == 1 {
				writeJSON(w, `{"code":500,"msg":"temporary failure"}`)
				return
			}
			writeJSON(w, `{"msg":"success","data":{"signedURL":"https://cdn.example/vod.mp4","urlDuration":21600}}`)
		case "/nd.bizuserres.s/v1/file/get_vod_download_url":
			writeJSON(w, `{"code":500,"msg":"fallback failure"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	if _, err := client.DownloadURL(context.Background(), "token", "100", ""); err == nil {
		t.Fatal("first DownloadURL succeeded, want VOD failure")
	}
	address, err := client.DownloadURL(context.Background(), "token", "100", "")
	if err != nil || address != "https://cdn.example/vod.mp4" {
		t.Fatalf("second DownloadURL address=%q err=%v", address, err)
	}
	if got := details.Load(); got != 2 {
		t.Fatalf("detail requests = %d, want 2 (failed VOD must drop cached GCID)", got)
	}
}

func TestGCIDCacheEvictsLeastRecentlyUsedAndExpires(t *testing.T) {
	client := testClient(t, func(http.ResponseWriter, *http.Request) {})
	for i := 0; i < gcidCacheLimit; i++ {
		client.rememberGCID("scope/", fmt.Sprintf("id-%d", i), fmt.Sprintf("gcid-%d", i))
	}
	if got := client.cachedGCID("scope/", "id-0"); got != "gcid-0" {
		t.Fatalf("cached id-0 = %q", got)
	}
	client.rememberGCID("scope/", "overflow", "gcid-overflow")
	if got := client.cachedGCID("scope/", "id-0"); got != "gcid-0" {
		t.Fatalf("recently used entry evicted: %q", got)
	}
	if got := client.cachedGCID("scope/", "id-1"); got != "" {
		t.Fatalf("least recently used entry retained: %q", got)
	}
	element := client.gcids["scope/id-0"]
	entry := element.Value.(gcidCacheEntry)
	entry.expiresAt = time.Now().Add(-time.Second)
	element.Value = entry
	if got := client.cachedGCID("scope/", "id-0"); got != "" || client.gcidOrder.Len() != gcidCacheLimit-1 {
		t.Fatalf("expired entry retained: %q size=%d", got, client.gcidOrder.Len())
	}
	if got := client.cachedGCID("scope/", "overflow"); got != "gcid-overflow" {
		t.Fatalf("other entry missing: %q", got)
	}
	client.rememberGCID("scope/", "key", "old")
	client.rememberGCID("scope/", "key", "new")
	client.forgetGCID("scope/", "key", "old")
	if got := client.cachedGCID("scope/", "key"); got != "new" {
		t.Fatalf("forgetGCID removed refreshed entry: %q", got)
	}
	client.forgetGCID("scope/", "key", "new")
	if got := client.cachedGCID("scope/", "key"); got != "" {
		t.Fatalf("forgetGCID kept matching entry: %q", got)
	}
}

func TestDownloadURLUnwrapsTSDownloaderWrapper(t *testing.T) {
	inner := "https://txnj02-httpdown.guangyacdn.com/download/?fid=abc&p=xyz"
	wrapped := "https://txnj-tsdownloader.guangyacdn.com/ts_downloader?url=" + url.QueryEscape(inner)
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/file/get_file_detail":
			writeJSON(w, `{"msg":"success","data":{
				"fileInfo":{"fileId":"100","fileName":"Movie.ts","resType":1,"fullParentIds":"10/"},
				"videoResource":[{"gcid":"VIDEO-GCID"}]}}`)
		case "/userres/v1/file/get_vod_download_url":
			writeJSON(w, fmt.Sprintf(`{"msg":"success","data":{"signedURL":%q,"urlDuration":21600}}`, wrapped))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	address, err := client.DownloadURL(context.Background(), "token", "100", "")
	if err != nil {
		t.Fatal(err)
	}
	if address != inner {
		t.Fatalf("address = %q, want inner signed URL", address)
	}
}

func TestDirectMediaURL(t *testing.T) {
	inner := "https://txnj02-httpdown.guangyacdn.com/download/?fid=abc&p=xyz"
	direct := "https://txgz02-httpdown.guangyacdn.com/download/?fid=abc&p=xyz"
	cases := map[string]string{
		"https://txnj-tsdownloader.guangyacdn.com/ts_downloader?url=" + url.QueryEscape(inner):  inner,
		"https://txnj-tsdownloader.guangyacdn.com/ts_downloader/?url=" + url.QueryEscape(inner): inner,
		direct: direct,
		"https://other.example/ts_downloader?url=" + url.QueryEscape(inner):                                                        "https://other.example/ts_downloader?url=" + url.QueryEscape(inner),
		"https://txnj-tsdownloader.guangyacdn.com/ts_downloader?url=" + url.QueryEscape("http://txnj02-httpdown.guangyacdn.com/x"): "https://txnj-tsdownloader.guangyacdn.com/ts_downloader?url=" + url.QueryEscape("http://txnj02-httpdown.guangyacdn.com/x"),
		"https://txnj-tsdownloader.guangyacdn.com/ts_downloader":                                                                   "https://txnj-tsdownloader.guangyacdn.com/ts_downloader",
		"": "",
	}
	for input, want := range cases {
		if got := directMediaURL(input); got != want {
			t.Errorf("directMediaURL(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAddOfflineReturnsMagnetHash(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizcloudcollection.s/v1/resolve_res":
			writeJSON(w, `{"msg":"success","data":{"url":"magnet:?xt=urn:btih:62cb85b6c39d7038b330ef922fe7bb830394e311"}}`)
		case "/nd.bizcloudcollection.s/v1/create_task":
			writeJSON(w, `{"msg":"success","data":{"taskId":"task-1"}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	hash, err := client.AddOffline(context.Background(), "token",
		"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311&dn=x", "10")
	if err != nil {
		t.Fatal(err)
	}
	if hash != "62cb85b6c39d7038b330ef922fe7bb830394e311" {
		t.Fatalf("hash = %q", hash)
	}
}

func TestOfflineTasksMapsStatusAndPagination(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if _, ok := body["taskIds"]; ok {
			t.Error("empty taskIds must be omitted; upstream rejects it with code 112")
		}
		if size, _ := body["pageSize"].(float64); size <= 0 || size > 50 {
			t.Errorf("pageSize = %v, want 1..50", body["pageSize"])
		}
		// All statuses are required: offline sync resolves completions and
		// failures from this list instead of treating missing rows as failures.
		statuses, _ := body["status"].([]any)
		if len(statuses) != 6 {
			t.Fatalf("status filter = %v, want 0-5", body["status"])
		}
		for i, raw := range statuses {
			if raw != float64(i) {
				t.Fatalf("status filter = %v, want 0-5", body["status"])
			}
		}
		writeJSON(w, `{"msg":"success","data":{"cursor":"","list":[
			{"taskId":"t1","status":1,"progress":45.5,"fileName":"a.mp4","totalSize":"100",
			 "fileId":"f1","isDir":false,"res":"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311"},
			{"taskId":"t2","status":2,"fileName":"b.mp4","totalSize":"200","fileId":"f2","isDir":true,
			 "res":"magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
		]}}`)
	})
	page, err := client.OfflineTasks(context.Background(), "token", 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.PageCount != 1 || len(page.Tasks) != 2 {
		t.Fatalf("page = %+v", page)
	}
	if page.Tasks[0].Hash != "62cb85b6c39d7038b330ef922fe7bb830394e311" ||
		page.Tasks[0].Status != pan.OfflineStatusRunning || page.Tasks[0].Progress != 45 {
		t.Fatalf("task0 = %+v", page.Tasks[0])
	}
	if page.Tasks[1].Status != pan.OfflineStatusDone || page.Tasks[1].FileID != "f2" {
		t.Fatalf("task1 = %+v", page.Tasks[1])
	}
	empty, err := client.OfflineTasks(context.Background(), "token", 2)
	if err != nil || len(empty.Tasks) != 0 {
		t.Fatalf("page2 = %+v, err = %v", empty, err)
	}
}

func TestRemoveOfflineFindsTaskByHash(t *testing.T) {
	var deleted []string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizcloudcollection.s/v1/list_task":
			writeJSON(w, `{"msg":"success","data":{"cursor":"","list":[
				{"taskId":"t1","status":2,"fileId":"f1","res":"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311"}]}}`)
		case "/nd.bizcloudcollection.s/v2/delete_task":
			body, _ := io.ReadAll(r.Body)
			deleted = append(deleted, string(body))
			writeJSON(w, `{"msg":"success","data":{}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	err := client.RemoveOffline(context.Background(), "token",
		"62cb85b6c39d7038b330ef922fe7bb830394e311")
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 1 || !strings.Contains(deleted[0], "t1") {
		t.Fatalf("deleted = %+v", deleted)
	}
}

func TestRemoveOfflineStopsPagingAfterMatch(t *testing.T) {
	listCalls := 0
	var deleted []string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizcloudcollection.s/v1/list_task":
			listCalls++
			if listCalls > 1 {
				t.Error("followed cursor after finding the task")
				writeJSON(w, `{"msg":"success","data":{"cursor":"","list":[]}}`)
				return
			}
			writeJSON(w, `{"msg":"success","data":{"cursor":"next","list":[
				{"taskId":"t1","status":2,"fileId":"f1","res":"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311"}]}}`)
		case "/nd.bizcloudcollection.s/v2/delete_task":
			body, _ := io.ReadAll(r.Body)
			deleted = append(deleted, string(body))
			writeJSON(w, `{"msg":"success","data":{}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	err := client.RemoveOffline(context.Background(), "token",
		"62cb85b6c39d7038b330ef922fe7bb830394e311")
	if err != nil {
		t.Fatal(err)
	}
	if listCalls != 1 || len(deleted) != 1 || !strings.Contains(deleted[0], "t1") {
		t.Fatalf("list calls=%d deleted=%+v", listCalls, deleted)
	}
}

func TestRemoveOfflineFindsTaskOnLaterPage(t *testing.T) {
	listCalls := 0
	var deleted []string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizcloudcollection.s/v1/list_task":
			listCalls++
			switch listCalls {
			case 1:
				writeJSON(w, `{"msg":"success","data":{"cursor":"next","list":[
					{"taskId":"t1","status":2,"res":"magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}]}}`)
			case 2:
				writeJSON(w, `{"msg":"success","data":{"cursor":"","list":[
					{"taskId":"t2","status":2,"res":"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311"}]}}`)
			default:
				t.Error("unexpected extra list call")
				writeJSON(w, `{"msg":"success","data":{"cursor":"","list":[]}}`)
			}
		case "/nd.bizcloudcollection.s/v2/delete_task":
			body, _ := io.ReadAll(r.Body)
			deleted = append(deleted, string(body))
			writeJSON(w, `{"msg":"success","data":{}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	err := client.RemoveOffline(context.Background(), "token",
		"62cb85b6c39d7038b330ef922fe7bb830394e311")
	if err != nil {
		t.Fatal(err)
	}
	if listCalls != 2 || len(deleted) != 1 || !strings.Contains(deleted[0], "t2") {
		t.Fatalf("list calls=%d deleted=%+v", listCalls, deleted)
	}
}

func TestRemoveOfflineWalksAllPagesWhenMissing(t *testing.T) {
	listCalls := 0
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizcloudcollection.s/v1/list_task":
			listCalls++
			cursor := ""
			if listCalls == 1 {
				cursor = "next"
			}
			writeJSON(w, fmt.Sprintf(`{"msg":"success","data":{"cursor":%q,"list":[
				{"taskId":"t1","status":2,"res":"magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}]}}`, cursor))
		case "/nd.bizcloudcollection.s/v2/delete_task":
			t.Error("deleted a task for an unmatched hash")
			writeJSON(w, `{"msg":"success","data":{}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	err := client.RemoveOffline(context.Background(), "token",
		"62cb85b6c39d7038b330ef922fe7bb830394e311")
	if err != nil {
		t.Fatal(err)
	}
	if listCalls != 2 {
		t.Fatalf("list calls = %d", listCalls)
	}
}

func TestOfflineTasksAggregatesCursorPages(t *testing.T) {
	listCalls := 0
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nd.bizcloudcollection.s/v1/list_task" {
			t.Errorf("unexpected path %s", r.URL.Path)
			return
		}
		listCalls++
		cursor := ""
		if listCalls == 1 {
			cursor = "next"
		}
		writeJSON(w, fmt.Sprintf(`{"msg":"success","data":{"cursor":%q,"list":[
			{"taskId":"t%d","status":1,"progress":10,"res":"magnet:?xt=urn:btih:62CB85B6C39D7038B330EF922FE7BB830394E311"}]}}`, cursor, listCalls))
	})
	page, err := client.OfflineTasks(context.Background(), "token", 1)
	if err != nil {
		t.Fatal(err)
	}
	if listCalls != 2 || page.PageCount != 1 || len(page.Tasks) != 2 || page.Tasks[1].Hash == "" {
		t.Fatalf("list calls=%d page=%+v", listCalls, page)
	}
}

func TestNameCacheEvictsLeastRecentlyUsed(t *testing.T) {
	client := testClient(t, func(http.ResponseWriter, *http.Request) {})
	remember := func(id, name string) { client.rememberDirectory("", fileItem{FileID: id, Name: name}, true) }
	for i := 0; i < nameCacheLimit; i++ {
		remember(fmt.Sprintf("id-%d", i), fmt.Sprintf("name-%d", i))
	}
	remember("id-500", "renamed")
	if got := client.cachedDirectory("id-500").name; got != "renamed" {
		t.Fatalf("updated entry = %q", got)
	}
	if got := client.nameOrder.Len(); got != nameCacheLimit {
		t.Fatalf("cache size after update = %d", got)
	}
	if got := client.cachedDirectory("id-0").name; got != "name-0" {
		t.Fatalf("cached id-0 = %q", got)
	}
	remember("overflow", "overflow")
	if got := client.cachedDirectory("id-0").name; got != "name-0" {
		t.Fatalf("recently used entry evicted: %q", got)
	}
	if got := client.cachedDirectory("id-1").name; got != "" {
		t.Fatalf("least recently used entry retained: %q", got)
	}
	if got := client.cachedDirectory("overflow").name; got != "overflow" {
		t.Fatalf("new entry missing: %q", got)
	}
}

func TestDirectoryCacheExpiresAndScopesEntries(t *testing.T) {
	c := New()
	defer c.Close()
	c.rememberDirectory("one/", fileItem{FileID: "1", Name: "First"}, true)
	c.rememberDirectory("two/", fileItem{FileID: "1", Name: "Second"}, true)
	element := c.names["one/1"]
	entry := element.Value.(nameCacheEntry)
	entry.expiresAt = time.Now().Add(-time.Second)
	element.Value = entry
	if c.cachedDirectory("one/1").name != "" || c.cachedDirectory("two/1").name != "Second" || c.nameOrder.Len() != 1 {
		t.Fatal("expiry must affect only the matching directory and scope")
	}
}

func TestConcurrentAncestorLookupsShareOneRequest(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"10","fileName":"Movies","resType":2}}}`)
	})
	scope := directoryScope("")
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	left := make(chan struct{})
	go func() {
		defer close(left)
		c.directory(first, "", scope, "10", false)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("directory lookup did not start")
	}
	cancel()
	select {
	case <-left:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("canceled caller waited for the shared request")
	}
	const readers = 12
	results := make(chan string, readers)
	for range readers {
		go func() {
			entry, _ := c.directory(t.Context(), "", scope, "10", false)
			results <- entry.name
		}()
	}
	close(release)
	for range readers {
		if name := <-results; name != "Movies" {
			t.Fatalf("unexpected directory name %q", name)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent lookups made %d requests", calls.Load())
	}
}

func TestEmptyDirectoryRetriesIncompletePath(t *testing.T) {
	var details atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/userres/v1/file/get_file_list" {
			writeJSON(w, `{"msg":"success","data":{"list":[]}}`)
			return
		}
		if details.Add(1) == 1 {
			writeJSON(w, `{"msg":"success","data":{}}`)
			return
		}
		writeJSON(w, `{"msg":"success","data":{"fileInfo":{"fileId":"2","fileName":"B","resType":2,"fullParentIds":"1/"}}}`)
	})
	scope := directoryScope("")
	c.rememberDirectory(scope, fileItem{FileID: "1", Name: "A"}, true)
	c.rememberDirectory(scope, fileItem{FileID: "2", Name: "B"}, false)
	for i := range 3 {
		page, err := c.List(t.Context(), "", "2", 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if len(page.Path) != 1 || page.Path[0].Name != "B" {
				t.Fatalf("lost known name after failed lookup: %+v", page.Path)
			}
		} else if len(page.Path) != 2 || page.Path[0].Name != "A" || page.Path[1].Name != "B" {
			t.Fatalf("incomplete path after retry: %+v", page.Path)
		}
	}
	if details.Load() != 2 {
		t.Fatalf("directory detail requests = %d, want 2", details.Load())
	}
}

func TestEmptyDirectoryReusesListedParents(t *testing.T) {
	var details atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_file_list":
			var req struct {
				Parent string `json:"parentId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			switch req.Parent {
			case "":
				writeJSON(w, `{"data":{"list":[{"fileId":"1","fileName":"A","resType":2}]}}`)
			case "1":
				writeJSON(w, `{"data":{"list":[{"fileId":"2","fileName":"B","resType":2,"fullParentIds":"1/"}]}}`)
			default:
				writeJSON(w, `{"data":{"list":[]}}`)
			}
		default:
			details.Add(1)
			writeJSON(w, `{"data":{}}`)
		}
	})
	for _, id := range []string{"0", "1", "2", "2"} {
		page, err := c.List(t.Context(), "", id, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		if id == "2" && (len(page.Path) != 2 || page.Path[0].Name != "A" || page.Path[1].Name != "B") {
			t.Fatalf("empty directory path = %+v", page.Path)
		}
	}
	if details.Load() != 0 {
		t.Fatalf("listed ancestors required %d extra calls", details.Load())
	}
}

type probeTransport func(*http.Request) (*http.Response, error)

func (f probeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCloudTaskPaginationBounds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pages int
	}{
		{"repeated", 1},
		{"cycle", 2},
		{"limit", maxCloudTaskPages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewWithBases("", "https://example.invalid")
			calls := 0
			c.http.Transport = probeTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > maxCloudTaskPages {
					return nil, errors.New("exceeded request budget")
				}
				body := fmt.Sprintf(`{"msg":"success","data":{"cursor":"page-%d","list":[{}]}}`, calls%tc.pages)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})
			items, err := c.cloudTasks(t.Context(), "")
			if !domain.IsKind(err, domain.KindUpstream) || items != nil || calls != min(tc.pages+1, maxCloudTaskPages) {
				t.Fatalf("pagination calls=%d results=%d err=%v", calls, len(items), err)
			}
		})
	}
}

func TestReadMetadataUsesMediaTransport(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"msg":"success","data":{"signedURL":"https://example.invalid/content"}}`)
	})
	c.media.Transport = probeTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Range") != "bytes=0-2" || r.UserAgent() != pan.MediaUserAgent {
			t.Error("unexpected media request headers")
		}
		return &http.Response{StatusCode: 206, Body: io.NopCloser(strings.NewReader("abcdef"))}, nil
	})
	body, err := c.ReadMetadata(t.Context(), "", "1", 3)
	if err != nil || string(body) != "abc" {
		t.Fatalf("metadata = %q, %v", body, err)
	}
}

func TestBeginDeviceLogin(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/device/code" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			return
		}
		if body["scope"] != "user" || body["client_id"] != clientID {
			t.Errorf("body = %+v", body)
		}
		writeJSON(w, `{"device_code":"device","user_code":"user","expires_in":120,"interval":2,`+
			`"verification_uri_complete":"https://account.guangyapan.com/__/auth/device/?user_code=user"}`)
	})
	login, err := client.BeginDeviceLogin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if login.DeviceCode != "device" || login.ExpiresIn != 120 || login.VerificationURIComplete == "" {
		t.Fatalf("login = %+v", login)
	}
}

func TestPollDeviceLogin(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantState  pan.LoginState
		wantAccess string
	}{
		{"pending", http.StatusBadRequest, `{"error":"authorization_pending"}`, pan.LoginWaiting, ""},
		{"slow down", http.StatusBadRequest, `{"error":"slow_down"}`, pan.LoginWaiting, ""},
		{"denied", http.StatusBadRequest, `{"error":"access_denied"}`, pan.LoginCanceled, ""},
		{"expired", http.StatusBadRequest, `{"error":"expired_token"}`, pan.LoginExpired, ""},
		{"authorized", http.StatusOK,
			`{"access_token":"access","refresh_token":"refresh","expires_in":7200}`,
			pan.LoginAuthorized, "access"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/auth/token" {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode body: %v", err)
					return
				}
				if body["grant_type"] != "urn:ietf:params:oauth:grant-type:device_code" ||
					body["device_code"] != "device" || body["client_id"] != clientID {
					t.Errorf("body = %+v", body)
				}
				w.Header().Set("content-type", "application/json")
				w.WriteHeader(tc.status)
				writeJSON(w, tc.body)
			})
			tokens, state, err := client.PollDeviceLogin(context.Background(), "device")
			if err != nil {
				t.Fatal(err)
			}
			if state != tc.wantState || tokens.AccessToken != tc.wantAccess {
				t.Fatalf("state = %q, tokens = %+v", state, tokens)
			}
		})
	}
}

func TestPollDeviceLoginMapsUpstreamError(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		writeJSON(w, `{"error":"server_error","error_description":"boom"}`)
	})
	_, _, err := client.PollDeviceLogin(context.Background(), "device")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if got := domain.PublicMessage(err); got != "光鸭登录失败，请稍后重试" {
		t.Fatalf("public message = %q", got)
	}
	if !domain.IsKind(err, domain.KindUpstream) {
		t.Fatalf("kind = %v", domain.KindOf(err))
	}
}

func TestLongRetryAfterIsScheduledNotWaited(t *testing.T) {
	attempts := 0
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		writeJSON(w, `{"msg":"slow down"}`)
	})
	start := time.Now()
	err := client.call(context.Background(), http.MethodPost, client.apiBase+"/slow",
		map[string]string{}, map[string]string{}, nil)
	if err == nil || !strings.Contains(err.Error(), "光鸭返回 HTTP 429") ||
		!strings.Contains(err.Error(), "slow down") {
		t.Fatalf("err = %v", err)
	}
	if wait, retry := domain.RetryDelay(err); !retry || wait != time.Minute {
		t.Fatalf("retry delay = %v, retry = %v", wait, retry)
	}
	if !domain.IsKind(err, domain.KindUpstream) {
		t.Fatalf("kind = %v", domain.KindOf(err))
	}
	if attempts != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("attempts = %d elapsed = %v", attempts, time.Since(start))
	}
}

func TestRetryAfterRetriesWithReplayedBody(t *testing.T) {
	var bodies []string
	attempts := 0
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if attempts == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		writeJSON(w, `{"msg":"success","data":{"ok":true}}`)
	})
	var out struct {
		OK bool `json:"ok"`
	}
	err := client.callAPI(context.Background(), "token", "/retry", map[string]string{"album": "ABC-123"}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || len(bodies) != 2 || bodies[0] != bodies[1] || !strings.Contains(bodies[0], "ABC-123") || !out.OK {
		t.Fatalf("attempts = %d bodies = %q out = %+v", attempts, bodies, out)
	}
}

func TestMediaTransportBoundsResponseHeaders(t *testing.T) {
	client := NewWithBases("http://account.invalid", "http://api.invalid")
	transport, ok := client.media.Transport.(*http.Transport)
	if !ok || transport.ResponseHeaderTimeout != 35*time.Second {
		t.Fatalf("media response header timeout = %v", transport.ResponseHeaderTimeout)
	}
}

func TestCloseClosesIdleMediaConnections(t *testing.T) {
	closed := make(chan struct{}, 1)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}
	server.Start()
	defer server.Close()

	client := NewWithBases(server.URL, server.URL)
	response, err := client.OpenMedia(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()

	client.Close()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close left the idle media connection open")
	}
}

func TestReadMetadataKeepsRetryHint(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nd.bizuserres.s/v1/get_res_download_url":
			writeJSON(w, `{"msg":"success","data":{"signedURL":"`+server.URL+`/cdn"}}`)
		case "/cdn":
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client := NewWithBases(server.URL, server.URL)
	start := time.Now()
	_, err := client.ReadMetadata(context.Background(), "token", "file", 5)
	if err == nil || !strings.Contains(err.Error(), "读取光鸭文件返回 HTTP 503") {
		t.Fatalf("err = %v", err)
	}
	if wait, retry := domain.RetryDelay(err); !retry || wait != 30*time.Second {
		t.Fatalf("retry delay = %v, retry = %v", wait, retry)
	}
	if !domain.IsKind(err, domain.KindUpstream) {
		t.Fatalf("kind = %v", domain.KindOf(err))
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("long Retry-After waited inline: %v", time.Since(start))
	}
}

func TestListPropagatesDirectoryFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		detail func(http.ResponseWriter)
		check  func(error) bool
	}{
		{
			name:   "unauthorized",
			detail: func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) },
			check:  func(err error) bool { return errors.Is(err, pan.ErrUnauthorized) },
		},
		{
			name:   "rate limited status",
			detail: func(w http.ResponseWriter) { w.WriteHeader(http.StatusTooManyRequests) },
			check: func(err error) bool {
				var status *statusError
				return errors.As(err, &status) && status.status == http.StatusTooManyRequests
			},
		},
		{
			name:   "rate limited message",
			detail: func(w http.ResponseWriter) { writeJSON(w, `{"code":1,"msg":"请求过于频繁"}`) },
			check:  func(err error) bool { return domain.IsKind(err, domain.KindRateLimited) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/userres/v1/file/get_file_list":
					writeJSON(w, `{"msg":"success","data":{"list":[]}}`)
				case "/nd.bizuserres.s/v1/file/get_file_detail":
					tc.detail(w)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			page, err := client.List(t.Context(), "token", "2", 0, 50)
			if err == nil || !tc.check(err) {
				t.Fatalf("page=%+v err=%v", page, err)
			}
		})
	}
}

func TestDirectoryPropagatesCanceledContext(t *testing.T) {
	client := testClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("canceled lookup reached upstream")
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	entry, err := client.directory(ctx, "token", directoryScope("token"), "10", false)
	if !errors.Is(err, context.Canceled) || entry.name != "" {
		t.Fatalf("entry=%+v err=%v", entry, err)
	}
}

func TestVODURLDoesNotFallbackForFatalErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		cancel bool
		check  func(error) bool
	}{
		{
			name:   "unauthorized",
			status: http.StatusUnauthorized,
			check:  func(err error) bool { return errors.Is(err, pan.ErrUnauthorized) },
		},
		{
			name:   "rate limited",
			status: http.StatusTooManyRequests,
			check: func(err error) bool {
				var status *statusError
				return errors.As(err, &status) && status.status == http.StatusTooManyRequests
			},
		},
		{
			name:   "canceled",
			status: http.StatusOK,
			cancel: true,
			check:  func(err error) bool { return errors.Is(err, context.Canceled) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fallbackCalls := 0
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/nd.bizuserres.s/v1/file/get_vod_download_url" {
					fallbackCalls++
				}
				if tc.cancel {
					w.WriteHeader(http.StatusOK)
					return
				}
				w.WriteHeader(tc.status)
			})
			ctx := t.Context()
			if tc.cancel {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			if _, err := client.vodURL(ctx, "token", "file", "gcid"); err == nil || !tc.check(err) {
				t.Fatalf("err=%v", err)
			}
			if fallbackCalls != 0 {
				t.Fatalf("fallback called %d times after fatal error", fallbackCalls)
			}
		})
	}
}

func TestVODURLFallsBackForGenericFailure(t *testing.T) {
	var primary, fallback int
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userres/v1/file/get_vod_download_url":
			primary++
			w.WriteHeader(http.StatusInternalServerError)
		case "/nd.bizuserres.s/v1/file/get_vod_download_url":
			fallback++
			writeJSON(w, `{"msg":"success","data":{"signedURL":"https://cdn.example/vod.mp4"}}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	address, err := client.vodURL(t.Context(), "token", "file", "gcid")
	if err != nil || address != "https://cdn.example/vod.mp4" || primary != 1 || fallback != 1 {
		t.Fatalf("address=%q primary=%d fallback=%d err=%v", address, primary, fallback, err)
	}
}
