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

// JavDB gates its anonymous App API for detail; movie detail is served from
// the public web pages.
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

	heading := htmlx.Find(document, func(n *html.Node) bool {
		return htmlx.IsElement(n, "h2") && htmlx.HasClassToken(n, "title")
	})
	if heading != nil {
		if node := htmlx.Find(heading, func(n *html.Node) bool {
			return htmlx.IsElement(n, "strong") && htmlx.HasClassToken(n, "current-title")
		}); node != nil {
			detail.Title = strings.TrimSpace(htmlx.RawText(node))
		}
		if node := htmlx.Find(heading, func(n *html.Node) bool {
			return htmlx.IsElement(n, "span") && htmlx.HasClassToken(n, "origin-title")
		}); node != nil {
			detail.OriginTitle = strings.TrimSpace(htmlx.RawText(node))
		}
	}
	if detail.Title == "" {
		detail.Title = detail.OriginTitle
	}
	if cover := htmlx.Find(document, func(n *html.Node) bool {
		return htmlx.IsElement(n, "img") && htmlx.HasClassToken(n, "video-cover")
	}); cover != nil {
		detail.Cover = htmlx.Attr(cover, "src")
		detail.Thumbnail = detail.Cover
	}

	for _, block := range htmlx.FindAll(document, func(n *html.Node) bool {
		return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "panel-block")
	}) {
		label := htmlx.Find(block, func(n *html.Node) bool { return htmlx.IsElement(n, "strong") })
		if label == nil {
			continue
		}
		key := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(htmlx.RawText(label)), ":"))
		value := htmlx.Find(block, func(n *html.Node) bool {
			return htmlx.IsElement(n, "span") && htmlx.HasClassToken(n, "value")
		})
		if value == nil {
			value = block
		}
		switch key {
		case "番號", "番号":
			if detail.Code == "" {
				detail.Code = strings.Join(strings.Fields(htmlx.RawText(value)), "")
			}
		case "日期":
			if date := strings.TrimSpace(htmlx.RawText(value)); webDatePattern.MatchString(date) {
				detail.ReleaseDate = date
			}
		case "時長", "时长":
			if match := webDurationPattern.FindStringSubmatch(htmlx.RawText(value)); len(match) == 2 {
				detail.Duration, _ = strconv.Atoi(match[1])
			}
		case "評分", "评分":
			detail.Rating = webRating(htmlx.RawText(value))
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
		detail.Title = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(htmlx.RawText(heading)), detail.Code))
	}
	detail.PreviewImages = webPreviewImages(document)
	detail.HasPreview = len(detail.PreviewImages) > 0
	detail.Magnets = webMagnets(document)
	detail.ActorMovies = webRecommendations(document, "出演")
	detail.RelatedMovies = webRecommendations(document, "喜歡", "喜欢")
	return detail, nil
}

func webMovieID(href string) string {
	parsed, err := url.Parse(strings.TrimSpace(href))
	if err != nil || !strings.HasPrefix(parsed.Path, "/v/") {
		return ""
	}
	id := strings.TrimPrefix(parsed.Path, "/v/")
	if id == "" || id == "." || id == ".." || strings.Contains(id, "/") {
		return ""
	}
	return id
}

func webRating(text string) float64 {
	if match := webRatingPattern.FindStringSubmatch(text); len(match) == 2 {
		value, _ := strconv.ParseFloat(match[1], 64)
		return value
	}
	return 0
}

func webEntityRef(node *html.Node, prefix string) (id, name string) {
	link := htmlx.Find(node, func(n *html.Node) bool {
		return htmlx.IsElement(n, "a") && strings.Contains(htmlx.Attr(n, "href"), prefix)
	})
	if link == nil {
		return "", ""
	}
	return webEntityID(htmlx.Attr(link, "href"), prefix), strings.TrimSpace(htmlx.RawText(link))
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
	for _, link := range htmlx.FindAll(node, func(n *html.Node) bool {
		return htmlx.IsElement(n, "a") && strings.Contains(htmlx.Attr(n, "href"), "/tags")
	}) {
		name := strings.TrimSpace(htmlx.RawText(link))
		if name == "" {
			continue
		}
		id, categoryID := webTagRef(htmlx.Attr(link, "href"))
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
	container := htmlx.Find(document, func(n *html.Node) bool {
		return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "magnet-links")
	})
	if container == nil {
		return []domain.Magnet{}
	}
	magnets := make([]domain.Magnet, 0)
	for _, item := range htmlx.FindAll(container, func(n *html.Node) bool {
		return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "item")
	}) {
		link := htmlx.Find(item, func(n *html.Node) bool {
			return htmlx.IsElement(n, "a") && strings.HasPrefix(htmlx.Attr(n, "href"), "magnet:")
		})
		if link == nil {
			continue
		}
		hash := webMagnetHash(htmlx.Attr(link, "href"))
		if hash == "" {
			continue
		}
		name := ""
		if node := htmlx.Find(link, func(n *html.Node) bool {
			return htmlx.IsElement(n, "span") && htmlx.HasClassToken(n, "name")
		}); node != nil {
			name = strings.TrimSpace(htmlx.RawText(node))
		}
		magnet := domain.Magnet{
			Hash:       hash,
			Name:       name,
			FilesCount: htmlInteger(htmlx.Attr(item, "data-files")),
			CreatedAt:  webMagnetDate(htmlx.Attr(item, "data-date")),
			Sources:    []string{domain.MagnetSourceJavDB},
		}
		if size, err := strconv.ParseInt(strings.TrimSpace(htmlx.Attr(item, "data-size")), 10, 64); err == nil && size > 0 {
			magnet.Size = size << 20
		}
		for _, tag := range htmlx.FindAll(link, func(n *html.Node) bool {
			return htmlx.IsElement(n, "span") && htmlx.HasClassToken(n, "tag")
		}) {
			text := strings.TrimSpace(htmlx.RawText(tag))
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
	for _, link := range htmlx.FindAll(node, func(n *html.Node) bool {
		return htmlx.IsElement(n, "a") && strings.Contains(htmlx.Attr(n, "href"), "/actors/")
	}) {
		name := strings.TrimSpace(htmlx.RawText(link))
		id := webEntityID(htmlx.Attr(link, "href"), "/actors/")
		if name == "" || id == "" {
			continue
		}
		gender := "unknown"
		if htmlx.HasClassToken(link, "actor-female") {
			gender = "female"
		}
		actors = append(actors, domain.Actor{Provider: "javdb", ID: id, Name: name, Gender: gender})
	}
	return actors
}

func webPreviewImages(document *html.Node) []domain.PreviewImage {
	gallery := htmlx.Find(document, func(n *html.Node) bool {
		return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "preview-images")
	})
	if gallery == nil {
		return []domain.PreviewImage{}
	}
	images := make([]domain.PreviewImage, 0)
	for _, link := range htmlx.FindAll(gallery, func(n *html.Node) bool {
		return htmlx.IsElement(n, "a") && htmlx.HasClassToken(n, "tile-item")
	}) {
		original := htmlx.Attr(link, "href")
		if !strings.HasPrefix(original, "https://") {
			continue
		}
		thumbnail := ""
		if img := htmlx.Find(link, func(n *html.Node) bool { return htmlx.IsElement(n, "img") }); img != nil {
			thumbnail = htmlx.Attr(img, "src")
		}
		images = append(images, domain.PreviewImage{Thumbnail: thumbnail, Original: original})
	}
	return images
}

// webRecommendations reads a recommendation panel by the marker in its header.
// The header text differs by language, so callers pass the matching fragment.
func webRecommendations(document *html.Node, markers ...string) []domain.MovieReference {
	for _, article := range htmlx.FindAll(document, func(n *html.Node) bool {
		return htmlx.IsElement(n, "article") && htmlx.HasClassToken(n, "video-panel")
	}) {
		header := htmlx.Find(article, func(n *html.Node) bool {
			return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "message-header")
		})
		if header == nil || !webContainsAny(htmlx.RawText(header), markers) {
			continue
		}
		references := make([]domain.MovieReference, 0)
		for _, link := range htmlx.FindAll(article, func(n *html.Node) bool {
			return htmlx.IsElement(n, "a") && htmlx.HasClassToken(n, "tile-item")
		}) {
			id := webMovieID(htmlx.Attr(link, "href"))
			code := ""
			if node := htmlx.Find(link, func(n *html.Node) bool {
				return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "video-number")
			}); node != nil {
				code = strings.TrimSpace(htmlx.RawText(node))
			}
			thumbnail := ""
			if img := htmlx.Find(link, func(n *html.Node) bool { return htmlx.IsElement(n, "img") }); img != nil {
				thumbnail = htmlx.Attr(img, "src")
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
