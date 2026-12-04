package javdb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	http "github.com/bogdanfinn/fhttp"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

// JavDB gates its anonymous App API for search and detail. Movie detail is
// served from the public web pages; search requires a configured account.
const (
	webUserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
	webMaxBody    = 4 << 20
	webAcceptHead = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"
)

// webBaseURL is the public site that serves the anonymous pages.
var webBaseURL = "https://javdb.com"

var (
	webDurationPattern = regexp.MustCompile(`(\d+)`)
	webRatingPattern   = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*分`)
	webDatePattern     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// requiresWebFallback reports whether the API refused the request in a way the
// public web pages can serve (missing token or a challenge-style rejection).
func requiresWebFallback(err error) bool {
	var api *APIError
	if errors.As(err, &api) {
		return strings.EqualFold(api.Action, "JWTVerificationError")
	}
	var response *HTTPError
	if errors.As(err, &response) {
		return response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden
	}
	return false
}

// fetchWebHTML downloads one public page through the fingerprint client so it
// keeps the configured proxy and browser TLS profile.
func (c *Client) fetchWebHTML(ctx context.Context, path string, params url.Values) ([]byte, error) {
	if c.fingerprint == nil {
		return nil, errors.New("JavDB web client is unavailable")
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, err
	}
	endpoint := webBaseURL + path
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create JavDB web request: %w", err)
	}
	request.Header.Set("user-agent", webUserAgent)
	request.Header.Set("accept", webAcceptHead)
	request.Header.Set("accept-language", defaultLanguage)

	response, err := c.fingerprint.Do(request)
	if err != nil {
		return nil, &networkError{err: err}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.CopyN(io.Discard, response.Body, 4096)
		return nil, &HTTPError{StatusCode: response.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, webMaxBody+1))
	if err != nil {
		return nil, &networkError{err: fmt.Errorf("read JavDB web response: %w", err)}
	}
	if len(body) > webMaxBody {
		return nil, &networkError{err: fmt.Errorf("JavDB web response exceeded %d bytes", webMaxBody)}
	}
	if netx.IsCloudflareInterstitial(body) {
		return nil, &networkError{err: errors.New("JavDB web challenge encountered")}
	}
	return body, nil
}

// movieDetailFromWeb fetches a public movie page. useCache is true for magnet
// lookups, which can reuse the page fetched for metadata; ordinary detail
// requests bypass the page cache so refresh/rebuild sees current data.
func (c *Client) movieDetailFromWeb(ctx context.Context, movieID string, useCache bool) (domain.MovieDetail, error) {
	if useCache && c.webDetails != nil {
		if detail, ok := c.webDetails.Get(movieID); ok {
			return detail, nil
		}
	}
	// Metadata and magnet requests for one movie arrive together; share the
	// detail-page fetch so JavDB is not hit twice.
	result := c.detailFetches.DoChan(movieID, func() (any, error) {
		if useCache && c.webDetails != nil {
			if detail, ok := c.webDetails.Get(movieID); ok {
				return detail, nil
			}
		}
		body, err := c.fetchWebHTML(context.WithoutCancel(ctx), "/v/"+url.PathEscape(movieID), nil)
		if err != nil {
			return domain.MovieDetail{}, err
		}
		detail, err := parseWebMovieDetail(body, movieID)
		if err != nil {
			return domain.MovieDetail{}, err
		}
		if detail.Code == "" || detail.Title == "" {
			return domain.MovieDetail{}, errors.New("JavDB web page has no movie details")
		}
		if c.webDetails != nil {
			c.webDetails.Set(movieID, detail)
		}
		return detail, nil
	})
	select {
	case <-ctx.Done():
		return domain.MovieDetail{}, ctx.Err()
	case fetched := <-result:
		if fetched.Err != nil {
			return domain.MovieDetail{}, fetched.Err
		}
		return fetched.Val.(domain.MovieDetail), nil
	}
}

func parseWebMovieDetail(raw []byte, movieID string) (domain.MovieDetail, error) {
	document, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return domain.MovieDetail{}, err
	}
	movie := domain.Movie{
		Sources:      []domain.SourceID{{Provider: "javdb", ID: movieID}},
		RatingSource: "javdb", RatingMax: 5,
		ID: movieID,
	}
	detail := domain.MovieDetail{Movie: movie, Zone: domain.ZoneUnknown}

	heading := htmlFind(document, func(n *html.Node) bool {
		return htmlIsElement(n, "h2") && htmlHasClass(n, "title")
	})
	if heading != nil {
		if node := htmlFind(heading, func(n *html.Node) bool {
			return htmlIsElement(n, "strong") && htmlHasClass(n, "current-title")
		}); node != nil {
			detail.Title = strings.TrimSpace(htmlText(node))
		}
		if node := htmlFind(heading, func(n *html.Node) bool {
			return htmlIsElement(n, "span") && htmlHasClass(n, "origin-title")
		}); node != nil {
			detail.OriginTitle = strings.TrimSpace(htmlText(node))
		}
	}
	if detail.Title == "" {
		detail.Title = detail.OriginTitle
	}
	if cover := htmlFind(document, func(n *html.Node) bool {
		return htmlIsElement(n, "img") && htmlHasClass(n, "video-cover")
	}); cover != nil {
		detail.Cover = htmlAttr(cover, "src")
		detail.Thumbnail = detail.Cover
	}

	for _, block := range htmlFindAll(document, func(n *html.Node) bool {
		return htmlIsElement(n, "div") && htmlHasClass(n, "panel-block")
	}) {
		label := htmlFind(block, func(n *html.Node) bool { return htmlIsElement(n, "strong") })
		if label == nil {
			continue
		}
		key := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(htmlText(label)), ":"))
		value := htmlFind(block, func(n *html.Node) bool {
			return htmlIsElement(n, "span") && htmlHasClass(n, "value")
		})
		if value == nil {
			value = block
		}
		switch key {
		case "番號", "番号":
			if detail.Code == "" {
				detail.Code = strings.Join(strings.Fields(htmlText(value)), "")
			}
		case "日期":
			if date := strings.TrimSpace(htmlText(value)); webDatePattern.MatchString(date) {
				detail.ReleaseDate = date
			}
		case "時長", "时长":
			if match := webDurationPattern.FindStringSubmatch(htmlText(value)); len(match) == 2 {
				detail.Duration, _ = strconv.Atoi(match[1])
			}
		case "評分", "评分":
			detail.Rating = webRating(htmlText(value))
		case "導演", "导演":
			if id, name := webEntityRef(value, "/directors/"); id != "" {
				detail.Director = &domain.Director{Provider: "javdb", ID: id, Name: name}
			}
		case "片商", "發行商", "发行商":
			if id, name := webEntityRef(value, "/makers/"); id != "" {
				detail.Maker = &domain.Maker{Provider: "javdb", ID: id, Name: name}
			}
		case "系列":
			if id, name := webEntityRef(value, "/series/"); id != "" {
				detail.Series = &domain.Series{Provider: "javdb", ID: id, Name: name}
			}
		case "類別", "类别":
			detail.Tags = webTags(value)
		case "演員", "演员":
			detail.Actors = webActors(value)
		}
	}

	if detail.Title == "" && heading != nil {
		detail.Title = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(htmlText(heading)), detail.Code))
	}
	detail.PreviewImages = webPreviewImages(document)
	detail.HasPreview = len(detail.PreviewImages) > 0
	detail.Magnets = webMagnets(document)
	detail.ActorMovies = webRecommendations(document, "出演")
	detail.RelatedMovies = webRecommendations(document, "喜歡", "喜欢")
	return detail, nil
}

func webMovieID(href string) string {
	parsed, err := url.Parse(href)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(parsed.Path, "/v/")
}

func webRating(text string) float64 {
	if match := webRatingPattern.FindStringSubmatch(text); len(match) == 2 {
		value, _ := strconv.ParseFloat(match[1], 64)
		return value
	}
	return 0
}

func webEntityRef(node *html.Node, prefix string) (id, name string) {
	link := htmlFind(node, func(n *html.Node) bool {
		return htmlIsElement(n, "a") && strings.Contains(htmlAttr(n, "href"), prefix)
	})
	if link == nil {
		return "", ""
	}
	return webEntityID(htmlAttr(link, "href"), prefix), strings.TrimSpace(htmlText(link))
}

func webEntityID(href, prefix string) string {
	index := strings.Index(href, prefix)
	if index < 0 {
		return ""
	}
	rest := href[index+len(prefix):]
	if cut := strings.IndexAny(rest, "?#"); cut >= 0 {
		rest = rest[:cut]
	}
	return strings.TrimSuffix(rest, "/")
}

func webTags(node *html.Node) []domain.Tag {
	tags := make([]domain.Tag, 0)
	for _, link := range htmlFindAll(node, func(n *html.Node) bool {
		return htmlIsElement(n, "a") && strings.Contains(htmlAttr(n, "href"), "/tags")
	}) {
		name := strings.TrimSpace(htmlText(link))
		if name == "" {
			continue
		}
		id, categoryID := webTagRef(htmlAttr(link, "href"))
		tags = append(tags, domain.Tag{Provider: "javdb", ID: id, Name: name, CategoryID: categoryID})
	}
	return tags
}

// webTagRef reads the c<category>=<tag> query used by the public tag filters.
func webTagRef(href string) (id, categoryID string) {
	parsed, err := url.Parse(href)
	if err != nil {
		return "", ""
	}
	for key, values := range parsed.Query() {
		if len(values) == 0 || len(key) < 2 || key[0] != 'c' {
			continue
		}
		category := key[1:]
		if _, err := strconv.Atoi(category); err != nil {
			continue
		}
		return strings.TrimSpace(values[0]), category
	}
	return "", ""
}

var webMagnetHashPattern = regexp.MustCompile(`(?i)urn:btih:([0-9a-f]{40})`)

// webMagnets reads the magnet panel of a public movie page. The panel is the
// only remaining source: JavDB retired the anonymous magnets API.
func webMagnets(document *html.Node) []domain.Magnet {
	container := htmlFind(document, func(n *html.Node) bool {
		return htmlIsElement(n, "div") && htmlHasClass(n, "magnet-links")
	})
	if container == nil {
		return []domain.Magnet{}
	}
	magnets := make([]domain.Magnet, 0)
	for _, item := range htmlFindAll(container, func(n *html.Node) bool {
		return htmlIsElement(n, "div") && htmlHasClass(n, "item")
	}) {
		link := htmlFind(item, func(n *html.Node) bool {
			return htmlIsElement(n, "a") && strings.HasPrefix(htmlAttr(n, "href"), "magnet:")
		})
		if link == nil {
			continue
		}
		hash := webMagnetHash(htmlAttr(link, "href"))
		if hash == "" {
			continue
		}
		name := ""
		if node := htmlFind(link, func(n *html.Node) bool {
			return htmlIsElement(n, "span") && htmlHasClass(n, "name")
		}); node != nil {
			name = strings.TrimSpace(htmlText(node))
		}
		magnet := domain.Magnet{
			Hash:       hash,
			Name:       name,
			FilesCount: htmlInteger(htmlAttr(item, "data-files")),
			CreatedAt:  webMagnetDate(htmlAttr(item, "data-date")),
			Sources:    []string{domain.MagnetSourceJavDB},
		}
		if size, err := strconv.ParseInt(strings.TrimSpace(htmlAttr(item, "data-size")), 10, 64); err == nil && size > 0 {
			magnet.Size = size << 20
		}
		for _, tag := range htmlFindAll(link, func(n *html.Node) bool {
			return htmlIsElement(n, "span") && htmlHasClass(n, "tag")
		}) {
			text := strings.TrimSpace(htmlText(tag))
			if text == "" {
				continue
			}
			duplicate := false
			for _, existing := range magnet.Tags {
				if existing == text {
					duplicate = true
					break
				}
			}
			if !duplicate {
				magnet.Tags = append(magnet.Tags, text)
			}
			switch {
			case strings.Contains(text, domain.MagnetTagSubtitle):
				magnet.HasSubtitle = true
			case text == domain.MagnetTagHD:
				magnet.HD = true
			}
		}
		magnets = append(magnets, magnet)
	}
	return magnets
}

func webMagnetHash(href string) string {
	match := webMagnetHashPattern.FindStringSubmatch(href)
	if len(match) != 2 {
		return ""
	}
	return strings.ToLower(match[1])
}

func webMagnetDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) != 8 {
		return ""
	}
	if _, err := strconv.Atoi(value); err != nil {
		return ""
	}
	return value[:4] + "-" + value[4:6] + "-" + value[6:]
}

func webActors(node *html.Node) []domain.Actor {
	actors := make([]domain.Actor, 0)
	for _, link := range htmlFindAll(node, func(n *html.Node) bool {
		return htmlIsElement(n, "a") && strings.Contains(htmlAttr(n, "href"), "/actors/")
	}) {
		name := strings.TrimSpace(htmlText(link))
		id := webEntityID(htmlAttr(link, "href"), "/actors/")
		if name == "" || id == "" {
			continue
		}
		gender := "unknown"
		if htmlHasClass(link, "actor-female") {
			gender = "female"
		}
		actors = append(actors, domain.Actor{Provider: "javdb", ID: id, Name: name, Gender: gender})
	}
	return actors
}

func webPreviewImages(document *html.Node) []domain.PreviewImage {
	gallery := htmlFind(document, func(n *html.Node) bool {
		return htmlIsElement(n, "div") && htmlHasClass(n, "preview-images")
	})
	if gallery == nil {
		return []domain.PreviewImage{}
	}
	images := make([]domain.PreviewImage, 0)
	for _, link := range htmlFindAll(gallery, func(n *html.Node) bool {
		return htmlIsElement(n, "a") && htmlHasClass(n, "tile-item")
	}) {
		original := htmlAttr(link, "href")
		if !strings.HasPrefix(original, "https://") {
			continue
		}
		thumbnail := ""
		if img := htmlFind(link, func(n *html.Node) bool { return htmlIsElement(n, "img") }); img != nil {
			thumbnail = htmlAttr(img, "src")
		}
		images = append(images, domain.PreviewImage{Thumbnail: thumbnail, Original: original})
	}
	return images
}

// webRecommendations reads a recommendation panel by the marker in its header.
// The header text differs by language, so callers pass the matching fragment.
func webRecommendations(document *html.Node, markers ...string) []domain.MovieReference {
	for _, article := range htmlFindAll(document, func(n *html.Node) bool {
		return htmlIsElement(n, "article") && htmlHasClass(n, "video-panel")
	}) {
		header := htmlFind(article, func(n *html.Node) bool {
			return htmlIsElement(n, "div") && htmlHasClass(n, "message-header")
		})
		if header == nil || !webContainsAny(htmlText(header), markers) {
			continue
		}
		references := make([]domain.MovieReference, 0)
		for _, link := range htmlFindAll(article, func(n *html.Node) bool {
			return htmlIsElement(n, "a") && htmlHasClass(n, "tile-item")
		}) {
			id := webMovieID(htmlAttr(link, "href"))
			code := ""
			if node := htmlFind(link, func(n *html.Node) bool {
				return htmlIsElement(n, "div") && htmlHasClass(n, "video-number")
			}); node != nil {
				code = strings.TrimSpace(htmlText(node))
			}
			thumbnail := ""
			if img := htmlFind(link, func(n *html.Node) bool { return htmlIsElement(n, "img") }); img != nil {
				thumbnail = htmlAttr(img, "src")
			}
			if id == "" || code == "" {
				continue
			}
			references = append(references, domain.MovieReference{ID: id, Code: code, Thumbnail: thumbnail, Cover: thumbnail})
		}
		return references
	}
	return []domain.MovieReference{}
}

func webContainsAny(text string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func htmlInteger(value string) int {
	number, _ := strconv.Atoi(strings.TrimSpace(value))
	return number
}

func htmlIsElement(node *html.Node, tag string) bool { return htmlx.IsElement(node, tag) }

func htmlHasClass(node *html.Node, class string) bool { return htmlx.HasClassToken(node, class) }

func htmlAttr(node *html.Node, key string) string { return htmlx.Attr(node, key) }

func htmlText(node *html.Node) string { return htmlx.RawText(node) }

func htmlFind(node *html.Node, match func(*html.Node) bool) *html.Node {
	return htmlx.Find(node, match)
}

func htmlFindAll(node *html.Node, match func(*html.Node) bool) []*html.Node {
	return htmlx.FindAll(node, match)
}
