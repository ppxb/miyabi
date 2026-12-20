package providers

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

// Jav321 adapts jav321.com, a JavBus-class catalogue aggregator, into the
// metadata provider contract. Because our interface only carries a catalogue
// number, Fetch resolves the number to a detail URL through the site's POST
// search (which answers with a 301 to /video/<id>) and then parses the page.
type Jav321 struct{ client }

func NewJav321(proxy *netx.ProxyManager) *Jav321 {
	return &Jav321{newClient(proxy, "https://www.jav321.com/", "", "jav321.com")}
}

func (*Jav321) ID() string { return "jav321" }

var (
	jav321StarHref   = regexp.MustCompile(`/star/([0-9]+)`)
	jav321GenreHref  = regexp.MustCompile(`/genre/([0-9]+)`)
	jav321SeriesHref = regexp.MustCompile(`/series/([0-9]+)`)
)

// Supports mirrors the JavBus aggregator: any catalogue number except the FC2
// and HEYZO families, which dedicated sources handle.
func (*Jav321) Supports(code string) bool {
	upper := strings.ToUpper(code)
	return upper != "" && !strings.HasPrefix(upper, "FC2") && !strings.HasPrefix(upper, "HEYZO")
}

func (s *Jav321) Fetch(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	code := codeid.Normalize(ref.Code)
	if code == "" || !s.Supports(code) {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	detailURL, err := s.resolveDetailURL(ctx, code)
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	body, err := s.get(ctx, detailURL)
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	return parseJav321(string(body), s.base, code)
}

// resolveDetailURL posts the catalogue number to the site search and returns the
// /video/<id> URL it redirects to. No redirect with a /video target means the
// site has no such entry.
func (s *Jav321) resolveDetailURL(ctx context.Context, keyword string) (string, error) {
	form := url.Values{"sn": {keyword}}
	request := s.request(http.MethodPost, s.base+"search", []byte(form.Encode()), http.Header{
		"Content-Type": {"application/x-www-form-urlencoded"},
		"Referer":      {s.base},
	})
	// Read the redirect without following it; the shared client follows by default.
	response, err := s.fetch.Do(ctx, request, netx.Call{
		NoRedirect: true,
		Status: func(response *netx.Response) error {
			switch response.StatusCode {
			case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
				return netx.ErrSkipBody
			default:
				// Rate limiting and server errors must feed the shared cooldown (honouring
				// Retry-After) instead of being cached as a plain miss.
				if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
					return netx.StatusError("metadata", response.StatusCode, response.Header)
				}
				return metadata.ErrNotFound
			}
		},
	})
	if err != nil {
		return "", err
	}
	switch response.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
			return "", netx.StatusError("metadata", response.StatusCode, response.Header)
		}
		return "", metadata.ErrNotFound
	}
	loc := response.Header.Get("Location")
	if loc == "" {
		return "", metadata.ErrNotFound
	}
	target := htmlx.Absolute(s.base, loc)
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || !jav321Host(u.Hostname()) || !strings.HasPrefix(u.Path, "/video/") {
		return "", metadata.ErrNotFound
	}
	return target, nil
}

func parseJav321(body, base, code string) (domain.MovieMetadata, error) {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	number := trimColon(jav321Field(doc, "品番"))
	if number == "" || !codeid.IsEquivalent(number, code) {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	title := jav321Title(doc)
	if title == "" {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}

	m := domain.Movie{
		Code:        code,
		Title:       title,
		OriginTitle: title,
		ReleaseDate: releaseDate(trimColon(jav321Field(doc, "配信開始日"))),
		Duration:    htmlx.IntegerPrefix(trimColon(jav321Field(doc, "収録時間"))),
		Actors:      jav321Actors(doc, base),
		Tags:        jav321Tags(doc, base),
		Sources:     []domain.SourceID{{Provider: "jav321", ID: code}},
	}
	if value, err := strconv.ParseFloat(trimColon(jav321Field(doc, "平均評価")), 64); err == nil && value > 0 && value <= 5 {
		m.Rating, m.RatingMax, m.RatingSource = value, 5, "jav321"
	}
	if name, id := jav321Maker(doc); name != "" {
		m.Maker = &domain.Maker{Provider: "jav321", ID: id, Name: name}
	}
	if series := jav321Series(doc, base); series != nil {
		m.Series = series
	}

	images := jav321Images(doc, base)
	if len(images) > 0 {
		m.Cover, m.Thumbnail = images[0], images[0]
	}
	result := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: m}}
	for i, url := range images {
		role := "preview"
		if i == 0 {
			role = "cover"
		}
		result.Images = append(result.Images, domain.ImageCandidate{Provider: "jav321", URL: url, Role: role})
	}
	return result, nil
}

// jav321Field returns the text that follows a <b> label such as 品番.
func jav321Field(doc *html.Node, label string) string {
	for _, b := range htmlx.Nodes(doc, func(n *html.Node) bool { return n.Data == "b" && strings.Contains(htmlx.TextSkippingHidden(n), label) }) {
		for s := b.NextSibling; s != nil; s = s.NextSibling {
			if s.Type == html.TextNode {
				if t := strings.TrimSpace(s.Data); t != "" {
					return t
				}
			}
			if s.Type == html.ElementNode {
				if t := htmlx.TextSkippingHidden(s); t != "" {
					return t
				}
			}
		}
	}
	return ""
}

func jav321Maker(doc *html.Node) (name, id string) {
	for _, b := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "b" && strings.Contains(htmlx.TextSkippingHidden(n), "メーカー")
	}) {
		for s := b.NextSibling; s != nil; s = s.NextSibling {
			if s.Type == html.ElementNode && s.Data == "a" && strings.Contains(htmlx.Attr(s, "href"), "/company") {
				name = htmlx.TextSkippingHidden(s)
				if name == "" {
					return "", ""
				}
				return name, name
			}
		}
	}
	return "", ""
}

// jav321Title reads the work title from h3, skipping the <small> suffix that
// repeats the catalogue number and performers.
func jav321Title(doc *html.Node) string {
	h3 := htmlx.Tag(doc, "h3")
	if h3 == nil {
		return ""
	}
	var parts []string
	for child := h3.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == "small" {
			continue
		}
		if text := htmlx.TextSkippingHidden(child); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}

// jav321Actors collects the performer links under the 出演者 label.
func jav321Actors(doc *html.Node, base string) []domain.Actor {
	var actors []domain.Actor
	seen := make(map[string]bool)
	for _, a := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "a" && strings.Contains(htmlx.Attr(n, "href"), "/star/")
	}) {
		name := htmlx.TextSkippingHidden(a)
		parts := jav321StarHref.FindStringSubmatch(pathOf(htmlx.Absolute(base, htmlx.Attr(a, "href"))))
		if parts == nil || name == "" || seen[parts[1]] {
			continue
		}
		seen[parts[1]] = true
		actors = append(actors, domain.Actor{Provider: "jav321", ID: parts[1], Name: name})
	}
	return actors
}

// jav321Tags collects the genre links that follow the ジャンル label, stopping at
// the next label or line break.
func jav321Tags(doc *html.Node, base string) []domain.Tag {
	var tags []domain.Tag
	seen := make(map[string]bool)
	for _, b := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "b" && strings.Contains(htmlx.TextSkippingHidden(n), "ジャンル")
	}) {
		for s := b.NextSibling; s != nil; s = s.NextSibling {
			if s.Type == html.ElementNode && (s.Data == "b" || s.Data == "br") {
				break
			}
			if s.Type != html.ElementNode || s.Data != "a" {
				continue
			}
			name := htmlx.TextSkippingHidden(s)
			parts := jav321GenreHref.FindStringSubmatch(pathOf(htmlx.Absolute(base, htmlx.Attr(s, "href"))))
			if parts == nil || name == "" || seen[parts[1]] {
				continue
			}
			seen[parts[1]] = true
			tags = append(tags, domain.Tag{Provider: "jav321", ID: parts[1], Name: name})
		}
	}
	return tags
}

// jav321Series reads the series link under the シリーズ label.
func jav321Series(doc *html.Node, base string) *domain.Series {
	for _, b := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "b" && strings.Contains(htmlx.TextSkippingHidden(n), "シリーズ")
	}) {
		for s := b.NextSibling; s != nil; s = s.NextSibling {
			if s.Type == html.ElementNode && (s.Data == "b" || s.Data == "br") {
				break
			}
			if s.Type != html.ElementNode || s.Data != "a" {
				continue
			}
			name := htmlx.TextSkippingHidden(s)
			if name == "" {
				continue
			}
			id := name
			if parts := jav321SeriesHref.FindStringSubmatch(pathOf(htmlx.Absolute(base, htmlx.Attr(s, "href")))); parts != nil {
				id = parts[1]
			}
			return &domain.Series{Provider: "jav321", ID: id, Name: name}
		}
	}
	return nil
}

// jav321Images reads the work's cover and sample screenshots from
// div.col-xs-12.col-md-12 > p > a > img. The img src points at pics.dmm.co.jp
// over plain http; the site mirrors the same path under its own https host, so
// rewrite to that mirror for a stable, referer-free fetch.
func jav321Images(doc *html.Node, base string) []string {
	var images []string
	seen := make(map[string]bool)
	for _, div := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "div" && htmlx.HasClass(n, "col-xs-12") && htmlx.HasClass(n, "col-md-12")
	}) {
		for _, p := range htmlx.Nodes(div, func(n *html.Node) bool { return n.Data == "p" }) {
			for _, a := range htmlx.Nodes(p, func(n *html.Node) bool { return n.Data == "a" }) {
				for _, img := range htmlx.Nodes(a, func(n *html.Node) bool { return n.Data == "img" }) {
					mirror := jav321Mirror(base, htmlx.Attr(img, "src"))
					if mirror == "" || seen[mirror] {
						continue
					}
					seen[mirror] = true
					images = append(images, mirror)
				}
			}
		}
	}
	return images
}

func jav321Mirror(base, src string) string {
	if src == "" {
		return ""
	}
	u, err := url.Parse(htmlx.Absolute(base, src))
	if err != nil || (u.Hostname() != "" && !hostMatches(u.Hostname(), "dmm.co.jp", "jav321.com")) {
		return ""
	}
	path := u.Path
	for strings.HasPrefix(path, "//") {
		path = path[1:]
	}
	if path == "" {
		return ""
	}
	return "https://www.jav321.com" + path
}

func jav321Host(host string) bool {
	return hostMatches(host, "jav321.com")
}

func trimColon(value string) string {
	return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(value), ":"))
}
