package actors

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

func newActorSourceTestClient(httpClient *http.Client, source string) *netx.Client {
	return netx.NewStdWithHTTP(httpClient, netx.Config{
		Source:  source,
		MaxBody: 8 << 20,
		Status: func(response *netx.Response) error {
			if response.StatusCode == http.StatusNotFound {
				return ErrProviderNotFound
			}
			return netx.StatusError(source, response.StatusCode, response.Header)
		},
	})
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

const avActressSearchHTML = `<html><body><ol class="roster">
<li class="roster-row"><a class="roster-link" href="/actress/1044864/">
<span class="roster-text"><span class="roster-name">河北彩花</span><span class="roster-ruby">かわきたさいか</span></span>
<span class="roster-count">289<small>作品</small></span></a></li>
</ol></body></html>`

const avActressProfileHTML = `<html><body>
<h1 class="page-h">河北彩花</h1>
<p class="profile-ruby">かわきたさいか</p>
<div class="profile">
<div class="profile-face"><img src="https://pics.dmm.co.jp/mono/actjpgs/kawakita_saika.jpg"></div>
<div class="profile-body">
<p class="profile-alias">登録名の括弧内: 河北彩伽</p>
<dl class="spec">
<div><dt>出演作品</dt><dd>289 件</dd></div>
<div><dt>バスト</dt><dd>87cm（Eカップ）</dd></div>
<div><dt>ウエスト</dt><dd>57cm</dd></div>
<div><dt>ヒップ</dt><dd>86cm</dd></div>
<div><dt>身長</dt><dd>169cm</dd></div>
<div><dt>趣味</dt><dd>映画鑑賞</dd></div>
</dl></div></div>
</body></html>`

func TestAVActressLookupResolvesAliasViaSingleSearchHit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/":
			if r.URL.Query().Get("q") == "存在しない" {
				_, _ = w.Write([]byte(`<html><body><ol class="roster"></ol></body></html>`))
				return
			}
			_, _ = w.Write([]byte(avActressSearchHTML))
		case "/actress/1044864/":
			_, _ = w.Write([]byte(avActressProfileHTML))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	actress := &AVActress{http: newActorSourceTestClient(server.Client(), "avactress"), base: server.URL + "/"}

	profile, err := actress.Lookup(context.Background(), "河北彩伽")
	if err != nil {
		t.Fatal(err)
	}
	if profile.Name != "河北彩花" || !slicesEqual(profile.Aliases, []string{"河北彩伽"}) {
		t.Fatalf("name/aliases = %q/%v", profile.Name, profile.Aliases)
	}
	if profile.Height != 169 || profile.CupSize != "E" || profile.Measurements != "B:87 / W:57 / H:86" || profile.Hobby != "映画鑑賞" {
		t.Fatalf("profile = %+v", profile)
	}
	if profile.SourceID != "1044864" || profile.Avatar != "https://pics.dmm.co.jp/mono/actjpgs/kawakita_saika.jpg" {
		t.Fatalf("source = %+v", profile)
	}
	if _, err := actress.Lookup(context.Background(), "存在しない"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("missing = %v, want ErrProviderNotFound", err)
	}
}

func TestAVActressLookupRejectsNoPrintingAvatar(t *testing.T) {
	page := strings.Replace(avActressProfileHTML,
		"https://pics.dmm.co.jp/mono/actjpgs/kawakita_saika.jpg",
		"https://pics.dmm.co.jp/mono/actjpgs/printing.jpg", 1)
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	profile, err := parseAVActressProfile(doc, "1093616", "https://avactress.net/")
	if err != nil {
		t.Fatal(err)
	}
	if profile.Avatar != "" {
		t.Fatalf("placeholder avatar = %q, want empty", profile.Avatar)
	}
}

func avActressWorksHTML(total, start, count, page int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<html><body><span class="block-sub">%d件 / %dページ目</span><ul class="works">`, total, page)
	for n := start; n < start+count; n++ {
		contentID := fmt.Sprintf("tst%05d", n)
		fmt.Fprintf(&b, `<li class="wk"><a href="/work/videoa/%s/">
<span class="wk-img"><img src="https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/%s/%sps.jpg?w=147&amp;h=200&amp;t=margin"></span>
<span class="wk-title">Title %d</span>
<span class="wk-meta"><time datetime="2026-02-%02d">2026.02.%02d</time></span>
</a></li>`, contentID, contentID, contentID, n, n, n)
	}
	b.WriteString(`</ul></body></html>`)
	return b.String()
}

func TestAVActressWorksPaginationAndCoverUpgrade(t *testing.T) {
	requests := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		switch r.URL.Path {
		case "/actress/1044864/":
			_, _ = w.Write([]byte(avActressWorksHTML(45, 1, 30, 1)))
		case "/actress/1044864/page/2/":
			_, _ = w.Write([]byte(avActressWorksHTML(45, 31, 15, 2)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	actress := &AVActress{http: newActorSourceTestClient(server.Client(), "avactress"), base: server.URL + "/"}
	req := WorksRequest{FanzaID: "1044864"}

	page1, err := actress.Works(context.Background(), req, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if page1.Total != 45 || len(page1.Works) != 10 || page1.Works[0].Code != "TST-001" || page1.Works[0].Title != "Title 1" {
		t.Fatalf("page1 = %+v", page1)
	}
	if page1.Works[0].ReleaseDate != "2026-02-01" || page1.Works[0].SourceURL != server.URL+"/work/videoa/tst00001/" {
		t.Fatalf("work = %+v", page1.Works[0])
	}
	cover, err := url.Parse(page1.Works[0].Cover)
	if err != nil {
		t.Fatal(err)
	}
	if cover.Host != "awsimgsrc.dmm.co.jp" || !strings.HasSuffix(cover.Path, "/tst00001pl.jpg") {
		t.Fatalf("cover = %q, want landscape pl.jpg", page1.Works[0].Cover)
	}
	if cover.Query().Get("w") != "600" || cover.Query().Get("h") != "400" || cover.Query().Get("t") != "margin" {
		t.Fatalf("cover query = %v", cover.Query())
	}
	page4, err := actress.Works(context.Background(), req, 4, 10)
	if err != nil {
		t.Fatal(err)
	}
	if page4.Works[0].Code != "TST-031" || page4.Works[9].Code != "TST-040" {
		t.Fatalf("page4 = %+v", page4)
	}
	if requests["/actress/1044864/"] != 1 || requests["/actress/1044864/page/2/"] != 1 {
		t.Fatalf("requests = %v", requests)
	}
	page5, err := actress.Works(context.Background(), req, 5, 10)
	if err != nil {
		t.Fatal(err)
	}
	if page5.Total != 45 || len(page5.Works) != 5 || page5.Works[0].Code != "TST-041" || page5.Works[4].Code != "TST-045" {
		t.Fatalf("page5 = %+v", page5)
	}
}

func TestAVActressWorksRejectsRepeatedPageBeforeCaching(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(avActressWorksHTML(60, 1, 30, 1)))
	}))
	defer server.Close()
	actress := &AVActress{http: newActorSourceTestClient(server.Client(), "avactress"), base: server.URL + "/"}
	_, _, err := actress.worksFromID(t.Context(), "1044864", 0, 50)
	if err == nil || errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("repeated page err = %v, want retryable error", err)
	}
	if _, found := actress.pages.get("1044864:2"); found {
		t.Fatal("repeated page was cached under the requested page number")
	}
}

func TestAVActressUnrecognizedSearchPageIsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><body>blocked</body></html>`))
	}))
	defer server.Close()
	actress := &AVActress{http: newActorSourceTestClient(server.Client(), "avactress"), base: server.URL + "/"}
	if _, err := actress.Lookup(context.Background(), "某人"); err == nil || errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("unrecognized search page err = %v, want retryable error", err)
	}
}

func TestAVActressWorksParsesAbsoluteWorkLinks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/actress/1044864/" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`<html><body><span class="block-sub">1件 / 1ページ目</span><ul class="works">
<li class="wk"><a href="https://avactress.net/work/videoa/ofje00688/">
<span class="wk-img"><img src="https://awsimgsrc.dmm.co.jp/pics_dig/digital/video/ofje00688/ofje00688ps.jpg?w=147&h=200"></span>
<span class="wk-title">Title</span><time datetime="2026-01-08">2026.01.08</time>
</a></li></ul></body></html>`))
	}))
	defer server.Close()
	actress := &AVActress{http: newActorSourceTestClient(server.Client(), "avactress"), base: server.URL + "/"}
	page, err := actress.Works(context.Background(), WorksRequest{FanzaID: "1044864"}, 1, 8)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Works) != 1 || page.Works[0].Code != "OFJE-688" {
		t.Fatalf("works = %+v", page)
	}
	if page.Works[0].SourceURL != "https://avactress.net/work/videoa/ofje00688/" {
		t.Fatalf("source url = %q", page.Works[0].SourceURL)
	}
}

func TestAVActressWorksRejectsUnverifiedSingleSearchHit(t *testing.T) {
	worksCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/":
			_, _ = w.Write([]byte(avActressSearchHTML))
		case "/actress/1044864/":
			_, _ = w.Write([]byte(avActressProfileHTML))
		default:
			worksCalled = true
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	actress := &AVActress{http: newActorSourceTestClient(server.Client(), "avactress"), base: server.URL + "/"}
	if _, err := actress.Works(context.Background(), WorksRequest{Names: []string{"别人"}}, 1, 10); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("unverified search hit err = %v, want ErrProviderNotFound", err)
	}
	if worksCalled {
		t.Fatal("works were fetched for an unverified single search hit")
	}
}

func TestFANZACodeFromContentID(t *testing.T) {
	for contentID, want := range map[string]string{
		"ofje00688": "OFJE-688",
		"ssis001":   "SSIS-001",
		"savr01259": "SAVR-1259",
	} {
		if got := fanzaCodeFromContentID(contentID); got != want {
			t.Fatalf("fanzaCodeFromContentID(%q) = %q, want %q", contentID, got, want)
		}
	}
}
