package actors

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudscraper "github.com/Advik-B/cloudscraper/lib"
	"github.com/Advik-B/cloudscraper/lib/stealth"
)

func testMinNano(t *testing.T, handler http.HandlerFunc) *MinNano {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	scraper, err := cloudscraper.New(cloudscraper.WithStealth(stealth.Options{Enabled: false}))
	if err != nil {
		t.Fatal(err)
	}
	return &MinNano{
		base:    server.URL + "/",
		current: newMinNanoSession(scraper, ""),
		newScraper: func(string) (*cloudscraper.Scraper, error) {
			return cloudscraper.New(cloudscraper.WithStealth(stealth.Options{Enabled: false}))
		},
	}
}

func minnanoProfileHTML(id, name string) string {
	return `<!doctype html><html><head>
<link rel="canonical" href="https://www.minnano-av.com/actress` + id + `.html">
<meta property="og:url" content="https://www.minnano-av.com/actress` + id + `.html">
</head><body>
<img src="/p_actress_125_125/013/` + id + `.jpg?newav" title="` + name + `">
<div class="act-profile"><table>
<tr><td><h2>` + name + ` （みかみゆあ / Mikami Yua）</h2></td></tr>
<tr><td><span>別名</span><p>鬼頭桃菜(SKE48チームE) （ / ）</p></td></tr>
<tr><td><span>生年月日</span><p>1993年08月16日 （現在 33歳）しし座</p></td></tr>
<tr><td><span>サイズ</span><p>T159 / B88(<a href="actress_list.php?cup=G">Gカップ</a>) / W57 / H83 / S23.5</p></td></tr>
<tr><td><span>血液型</span><p><a href="actress_list.php?blood_type=A">A型</a></p></td></tr>
<tr><td><span>出身地</span><p><a href="actress_list.php?place=23">愛知県</a></p></td></tr>
<tr><td><span>趣味・特技</span><p>アダルトDVD鑑賞・中国語、韓国語</p></td></tr>
<tr><td><span>デビュー作品</span><p>Princess Peach ` + name + `（2015年06月 01日）</p></td></tr>
</table></div>
</body></html>`
}

func TestMinNanoLookupParsesProfile(t *testing.T) {
	m := testMinNano(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/search_result.php") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(minnanoProfileHTML("681074", "三上悠亜")))
	})

	p, err := m.Lookup(t.Context(), "三上悠亜")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "三上悠亜" || p.SourceID != "681074" {
		t.Fatalf("name/id = %q/%q", p.Name, p.SourceID)
	}
	if !slices.Equal(p.Aliases, []string{"鬼頭桃菜"}) {
		t.Fatalf("aliases = %v", p.Aliases)
	}
	if p.Birthday != "1993-08-16" || p.DebutDate != "2015-06-01" {
		t.Fatalf("birthday/debut = %q/%q", p.Birthday, p.DebutDate)
	}
	if p.Height != 159 || p.CupSize != "G" || p.Measurements != "B:88 / W:57 / H:83" {
		t.Fatalf("sizes = %d %q %q", p.Height, p.CupSize, p.Measurements)
	}
	if p.BloodType != "A" || p.Nationality != "愛知県" || p.Hobby != "アダルトDVD鑑賞・中国語、韓国語" {
		t.Fatalf("bio = %q %q %q", p.BloodType, p.Nationality, p.Hobby)
	}
	wantAvatar := m.base + "p_actress_125_125/013/681074.jpg?newav"
	if p.Avatar != wantAvatar {
		t.Fatalf("avatar = %q, want %q", p.Avatar, wantAvatar)
	}
	if len(p.Images) != 0 {
		t.Fatalf("images = %v, want none", p.Images)
	}
}

func TestMinNanoLookupRejectsNoPrintingAvatar(t *testing.T) {
	page := strings.Replace(minnanoProfileHTML("681074", "三上悠亜"),
		"/p_actress_125_125/013/681074.jpg?newav",
		"/p_actress_125_125/printing.jpg", 1)
	m := testMinNano(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(page))
	})

	p, err := m.Lookup(t.Context(), "三上悠亜")
	if err != nil {
		t.Fatal(err)
	}
	if p.Avatar != "" {
		t.Fatalf("placeholder avatar = %q, want empty", p.Avatar)
	}
}

func TestMinNanoLookupFollowsListPage(t *testing.T) {
	m := testMinNano(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search_result.php":
			_, _ = w.Write([]byte(`<html><body><table class="tbllist actress">
<tr><td><h2><a href="actress872837.html">相澤麗羅</a></h2></td></tr>
<tr><td><h2><a href="actress999999.html">相澤麗子</a></h2></td></tr>
</table></body></html>`))
		case "/actress872837.html":
			_, _ = w.Write([]byte(minnanoProfileHTML("872837", "相澤麗羅")))
		default:
			http.NotFound(w, r)
		}
	})

	p, err := m.Lookup(t.Context(), "相澤 麗羅")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "相澤麗羅" || p.SourceID != "872837" {
		t.Fatalf("profile = %q/%q", p.Name, p.SourceID)
	}
}

// A valid result list without an exact name match is a miss, not a retryable
// challenge.
func TestMinNanoLookupListWithoutExactMatch(t *testing.T) {
	m := testMinNano(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search_result.php" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`<html><body><table class="tbllist actress">
<tr><td><h2><a href="actress999999.html">相澤麗子</a></h2></td></tr>
</table></body></html>`))
	})
	if _, err := m.Lookup(t.Context(), "三上悠亜"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("err = %v, want ErrProviderNotFound", err)
	}
}

func TestMinNanoLookupZeroResults(t *testing.T) {
	m := testMinNano(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><body><table class="tbllist actress"></table>
<p>女優検索結果。0名のAV女優が見つかりました</p></body></html>`))
	})
	if _, err := m.Lookup(t.Context(), "三上悠亚"); !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("err = %v, want ErrProviderNotFound", err)
	}
}

// A challenge or layout change after a search hit is retryable, not a miss.
func TestMinNanoLookupUnrecognizedPageIsAnError(t *testing.T) {
	m := testMinNano(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>Just a moment...</title></head><body></body></html>`))
	})
	if _, err := m.Lookup(t.Context(), "三上悠亜"); err == nil || errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("err = %v, want a retryable error", err)
	}
}

// A lookup must stop waiting when its context ends even though the
// cloudscraper request itself cannot be cancelled.
func TestMinNanoGetHonorsContextCancellation(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	m := testMinNano(t, func(w http.ResponseWriter, _ *http.Request) {
		started <- struct{}{}
		<-release
		_, _ = w.Write([]byte("ok"))
	})
	session, err := m.sessionFor()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := m.get(ctx, session, m.base+"slow")
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("get did not return after context cancellation")
	}
}

// After a cancelled request abandons its session, later lookups must not queue
// behind the still-running cloudscraper call.
func TestMinNanoAbandonedSessionDoesNotBlockLaterLookups(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-release
			return
		}
		if strings.HasPrefix(r.URL.Path, "/search_result.php") {
			_, _ = w.Write([]byte(minnanoProfileHTML("681074", "三上悠亜")))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	build := func(string) (*cloudscraper.Scraper, error) {
		return cloudscraper.New(cloudscraper.WithStealth(stealth.Options{Enabled: false}))
	}
	m := &MinNano{
		base:           server.URL + "/",
		newScraper:     build,
		requestTimeout: time.Second,
	}
	session, err := m.sessionFor()
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		_, err := m.get(ctx, session, m.base+"slow")
		first <- err
	}()
	deadline := time.After(2 * time.Second)
	for calls.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("first request did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first error = %v, want context.Canceled", err)
	}
	finished := make(chan error, 1)
	go func() {
		_, err := m.Lookup(t.Context(), "三上悠亜")
		finished <- err
	}()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("lookup after abandonment = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lookup blocked behind abandoned session")
	}
	close(release)
}

func TestMinNanoGetHonorsExplicitTimeout(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	defer close(release)
	scraper, err := cloudscraper.New(cloudscraper.WithStealth(stealth.Options{Enabled: false}))
	if err != nil {
		t.Fatal(err)
	}
	m := &MinNano{
		base:           server.URL + "/",
		current:        newMinNanoSession(scraper, ""),
		requestTimeout: 30 * time.Millisecond,
	}
	session, err := m.sessionFor()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := m.get(t.Context(), session, m.base+"slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
}
