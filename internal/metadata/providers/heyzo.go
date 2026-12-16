package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

type HEYZO struct{ client }

func NewHEYZO(proxy *netx.ProxyManager) *HEYZO {
	return &HEYZO{newClient(proxy, "https://www.heyzo.com/", "", "heyzo.com")}
}

func (*HEYZO) ID() string { return "heyzo" }

var (
	heyzoCode         = regexp.MustCompile(`^HEYZO-([0-9]+)$`)
	heyzoEntity       = regexp.MustCompile(`^/listpages/(actor|series|category)_([0-9]+)_[0-9]+(?:\.html)?$`)
	heyzoKeyword      = regexp.MustCompile(`^/search/([^/]+)(?:/[0-9]+)?(?:\.html)?$`)
	heyzoImage        = regexp.MustCompile(`^/contents/[0-9]+/([0-9]+)/(images/[^/]+|gallery/[0-9]+)\.(?:jpg|jpeg|png|webp)$`)
	heyzoGalleryThumb = regexp.MustCompile(`^/contents/[0-9]+/([0-9]+)/gallery/thumbnail_([0-9]+)\.(?:jpg|jpeg|png|webp)$`)
	heyzoFlightPush   = regexp.MustCompile(`self\.__next_f\.push\(\[1,("(?:\\.|[^"\\])*")\]\)`)
	heyzoWholeTime    = regexp.MustCompile(`"download":\{"whole":\[\{[^{}]*"duration":"(\d{1,2}):(\d{2}):(\d{2})"`)
	heyzoFullTime     = regexp.MustCompile(`"attribute_id":19,"attribute_value":"\{\\"full\\":\\"(\d{1,2}):(\d{2}):(\d{2})\\"`)
	heyzoRatingLabel  = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?) Stars?$`)
	heyzoJapaneseDate = regexp.MustCompile(`(\d{4})年(\d{1,2})月(\d{1,2})日`)
	heyzoFlightDate   = regexp.MustCompile(`"monthly_start_date":"\$D(\d{4}-\d{2}-\d{2})T`)
)

func (*HEYZO) Supports(code string) bool { return heyzoCode.MatchString(code) }

func (s *HEYZO) Fetch(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	parts := heyzoCode.FindStringSubmatch(codeid.Normalize(ref.Code))
	if parts == nil {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	body, err := s.getHTMLAccept(ctx, s.base+"movie/"+url.PathEscape(parts[1]), "text/html")
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	return parseHEYZO(body, s.base, parts[1])
}

func parseHEYZO(body, base, productID string) (domain.MovieMetadata, error) {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	canonical := htmlx.Attr(htmlx.First(doc, func(n *html.Node) bool {
		return n.Data == "link" && htmlx.Attr(n, "rel") == "canonical"
	}), "href")
	identity := heyzoURL(base, canonical)
	if identity == nil || identity.Path != "/movie/"+productID {
		return domain.MovieMetadata{}, fmt.Errorf("HEYZO 页面身份与请求不一致")
	}
	info := htmlx.First(doc, func(n *html.Node) bool { return heyzoClassPrefix(n, "Movie_movieInfo__") })
	title := htmlx.TextSkippingHidden(htmlx.Tag(info, "h1"))
	if title == "" {
		return domain.MovieMetadata{}, fmt.Errorf("HEYZO 影片页未返回标题")
	}
	m := domain.MovieDetail{Movie: domain.Movie{
		Code: "HEYZO-" + productID, Title: title, OriginTitle: title,
		Sources: []domain.SourceID{{Provider: "heyzo", ID: productID}},
		Maker:   &domain.Maker{Provider: "heyzo", ID: "heyzo", Name: "HEYZO"},
	}, Zone: domain.ZoneUncensored}
	actors, tags := make(map[string]bool), make(map[string]bool)
	for _, item := range htmlx.Nodes(info, func(n *html.Node) bool { return heyzoClassPrefix(n, "Movie_item__") }) {
		if label := htmlx.TextSkippingHidden(htmlx.Tag(item, "span")); label != "" {
			if label = strings.TrimRight(label, "：: "); label == "配信日" || label == "販売日" || label == "発売日" {
				m.ReleaseDate = heyzoReleaseDate(htmlx.TextSkippingHidden(item))
			}
		}
		for _, a := range htmlx.Nodes(item, func(n *html.Node) bool { return n.Data == "a" }) {
			u, name := heyzoURL(base, htmlx.Attr(a, "href")), htmlx.TextSkippingHidden(a)
			if u == nil || name == "" {
				continue
			}
			var tagID string
			if parts := heyzoEntity.FindStringSubmatch(u.Path); parts != nil {
				switch parts[1] {
				case "actor":
					if !actors[parts[2]] {
						m.Actors = append(m.Actors, domain.Actor{Provider: "heyzo", ID: parts[2], Name: name})
						actors[parts[2]] = true
					}
				case "series":
					m.Series = &domain.Series{Provider: "heyzo", ID: parts[2], Name: name}
				case "category":
					tagID = "category:" + parts[2]
				}
			} else if parts := heyzoKeyword.FindStringSubmatch(u.Path); parts != nil {
				tagID = "keyword:" + parts[1]
			}
			if tagID != "" && !tags[tagID] {
				m.Tags = append(m.Tags, domain.Tag{Provider: "heyzo", ID: tagID, Name: name})
				tags[tagID] = true
			}
		}
	}
	flight := heyzoFlight(body)
	if m.ReleaseDate == "" {
		m.ReleaseDate = heyzoFlightReleaseDate(flight, productID)
	}
	m.Duration = heyzoFlightDuration(flight, productID)
	if memo := htmlx.First(doc, func(n *html.Node) bool { return heyzoClassPrefix(n, "Movie_memo__") }); memo != nil {
		m.Plot = strings.TrimSpace(htmlx.TextSkippingHidden(memo))
	}
	if rating := heyzoRating(doc); rating > 0 {
		m.Rating, m.RatingMax, m.RatingSource = rating, 5, "heyzo"
	}
	m.Cover = heyzoImageURL(base, metaContent(doc, "og:image"), productID, "images/")
	m.Thumbnail = m.Cover
	result := domain.MovieMetadata{Detail: m}
	if m.Cover != "" {
		result.Images = append(result.Images, domain.ImageCandidate{Provider: "heyzo", URL: m.Cover, Role: "cover", Layout: domain.CoverSingle})
	}
	gallery := htmlx.First(doc, func(n *html.Node) bool { return heyzoClassPrefix(n, "Movie_galleryContainer__") })
	seen := make(map[string]bool)
	for _, img := range heyzoPublicImages(gallery) {
		u := heyzoGalleryPreview(base, htmlx.Attr(img, "src"), productID)
		if u != "" && !seen[u] {
			seen[u] = true
			result.Images = append(result.Images, domain.ImageCandidate{Provider: "heyzo", URL: u, Role: "preview"})
		}
	}
	return result, nil
}

func heyzoClassPrefix(n *html.Node, prefix string) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	for _, token := range strings.Fields(htmlx.Attr(n, "class")) {
		if strings.HasPrefix(token, prefix) {
			return true
		}
	}
	return false
}

func heyzoPublicImages(gallery *html.Node) []*html.Node {
	var images []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode {
			class := htmlx.Attr(n, "class")
			if strings.Contains(class, "guestBlurredThumbnail") || strings.Contains(class, "guestLockedThumbnail") {
				return
			}
			if n.Data == "img" {
				images = append(images, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(gallery)
	return images
}

// heyzoGalleryPreview resolves the gallery thumbnail rendered through Next's
// image proxy to the public original it represents.
func heyzoGalleryPreview(base, raw, productID string) string {
	if raw == "" {
		return ""
	}
	if parsed, err := url.Parse(raw); err == nil && parsed.Path == "/_next/image" {
		raw = parsed.Query().Get("url")
	}
	u := heyzoURL(base, raw)
	if u == nil {
		return ""
	}
	if match := heyzoGalleryThumb.FindStringSubmatch(u.Path); match != nil {
		if match[1] != productID {
			return ""
		}
		u.Path = strings.Replace(u.Path, "/gallery/thumbnail_", "/gallery/", 1)
		u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	}
	return heyzoImageURL(base, u.String(), productID, "gallery/")
}

func heyzoFlight(body string) string {
	var flight strings.Builder
	for _, match := range heyzoFlightPush.FindAllStringSubmatch(body, -1) {
		var chunk string
		if json.Unmarshal([]byte(match[1]), &chunk) == nil {
			flight.WriteString(chunk)
		}
	}
	return flight.String()
}

func heyzoFlightDuration(flight, productID string) int {
	start := strings.Index(flight, `"movie_id":"`+productID+`"`)
	if start < 0 {
		return 0
	}
	section := flight[start:]
	if match := heyzoWholeTime.FindStringSubmatch(section); match != nil {
		if seconds := heyzoDurationSeconds(match[1], match[2], match[3]); seconds > 0 {
			return seconds
		}
	}
	if match := heyzoFullTime.FindStringSubmatch(section); match != nil {
		return heyzoDurationSeconds(match[1], match[2], match[3])
	}
	return 0
}

func heyzoDurationSeconds(hours, minutes, seconds string) int {
	h, _ := strconv.Atoi(hours)
	m, _ := strconv.Atoi(minutes)
	s, _ := strconv.Atoi(seconds)
	return h*60 + m + s/60
}

func heyzoFlightReleaseDate(flight, productID string) string {
	start := strings.Index(flight, `"movie_id":"`+productID+`"`)
	if start < 0 {
		return ""
	}
	match := heyzoFlightDate.FindStringSubmatch(flight[start:])
	if match == nil {
		return ""
	}
	if _, err := time.Parse(time.DateOnly, match[1]); err != nil {
		return ""
	}
	return match[1]
}

func heyzoReleaseDate(text string) string {
	if match := heyzoJapaneseDate.FindStringSubmatch(text); match != nil {
		year, _ := strconv.Atoi(match[1])
		month, _ := strconv.Atoi(match[2])
		day, _ := strconv.Atoi(match[3])
		value := fmt.Sprintf("%04d-%02d-%02d", year, month, day)
		if _, err := time.Parse(time.DateOnly, value); err == nil {
			return value
		}
	}
	return releaseDate(text)
}

func heyzoRating(doc *html.Node) float64 {
	rating := htmlx.First(doc, func(n *html.Node) bool {
		return htmlx.Attr(n, "role") == "img" && heyzoClassPrefix(n, "Movie_rating__")
	})
	if rating == nil {
		return 0
	}
	match := heyzoRatingLabel.FindStringSubmatch(strings.TrimSpace(htmlx.Attr(rating, "aria-label")))
	if match == nil {
		return 0
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil || value <= 0 || value > 5 {
		return 0
	}
	return value
}

func heyzoHost(host string) bool {
	return hostMatches(host, "heyzo.com")
}

func heyzoURL(base, ref string) *url.URL {
	return mediaURL(base, ref, heyzoHost)
}

func heyzoImageURL(base, ref, productID, folder string) string {
	u := heyzoURL(base, ref)
	if u == nil {
		return ""
	}
	parts := heyzoImage.FindStringSubmatch(u.Path)
	if parts == nil || parts[1] != productID || !strings.HasPrefix(parts[2], folder) {
		return ""
	}
	return u.String()
}
