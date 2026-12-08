package providers

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
)

const javbooksBase = "https://javbooks.com/"

// javbooksMaxResults bounds how many search hits are inspected; a catalogue
// number search normally returns one exact hit, and every hit costs a request.
const javbooksMaxResults = 3

var (
	javbooksContentURL = regexp.MustCompile(`/content_censored/(\d+)\.htm`)
	javbooksInfoID     = regexp.MustCompile(`/serchinfo_censored/(\d+)/`)
)

// JavBooks adapts the censored catalogue of javbooks.com, a JavBus-class
// aggregator. The site has no catalogue-number URL: a GET search returns
// internal content ids, so Fetch confirms each candidate detail page by its
// catalogue number before using it.
type JavBooks struct{ client }

func NewJavBooks(proxy *netx.ProxyManager) *JavBooks {
	return &JavBooks{newClient(proxy, javbooksBase, "", "javbooks.com", "pics.dmm.co.jp")}
}

func (*JavBooks) ID() string { return "javbooks" }

// Supports skips the FC2 and HEYZO formats, which have dedicated official
// sources; ordinary catalogue numbers are searched against the censored index.
func (*JavBooks) Supports(code string) bool {
	upper := strings.ToUpper(code)
	return upper != "" && !strings.HasPrefix(upper, "FC2") && !strings.HasPrefix(upper, "HEYZO")
}

func (s *JavBooks) Fetch(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	code := codeid.Normalize(ref.Code)
	if code == "" || !s.Supports(code) {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	searchURL := javbooksBase + "serch_censored.htm?skey=" + url.QueryEscape(code)
	body, err := s.get(ctx, searchURL)
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	for i, id := range javbooksResultIDs(body) {
		if i >= javbooksMaxResults {
			break
		}
		body, err := s.get(ctx, javbooksBase+"content_censored/"+id+".htm")
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			return domain.MovieMetadata{}, err
		}
		result, err := javbooksDetail(body, code)
		if err != nil {
			if errors.Is(err, metadata.ErrNotFound) {
				continue
			}
			return domain.MovieMetadata{}, err
		}
		return result, nil
	}
	return domain.MovieMetadata{}, metadata.ErrNotFound
}

func javbooksResultIDs(body []byte) []string {
	root, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var ids []string
	for _, link := range htmlx.Nodes(root, func(n *html.Node) bool { return n.Data == "a" }) {
		if match := javbooksContentURL.FindStringSubmatch(htmlx.Attr(link, "href")); match != nil && !seen[match[1]] {
			seen[match[1]] = true
			ids = append(ids, match[1])
		}
	}
	return ids
}

// javbooksDetail parses one detail page and rejects it when its catalogue
// number differs from the requested one.
func javbooksDetail(body []byte, code string) (domain.MovieMetadata, error) {
	root, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return domain.MovieMetadata{}, fmt.Errorf("parse javbooks page: %w", err)
	}
	if got := codeid.Normalize(javbooksFieldValue(root, "番號：")); got != code {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}

	actors := javbooksActors(root)
	movie := domain.Movie{
		Code:        code,
		Title:       javbooksTitle(root, actors),
		ReleaseDate: releaseDate(javbooksFieldValue(root, "發行時間：")),
		Duration:    htmlx.IntegerPrefix(javbooksFieldValue(root, "影片時長：")),
		Cover:       javbooksCover(root),
		Tags:        javbooksTags(root),
		Actors:      actors,
		Sources:     []domain.SourceID{{Provider: "javbooks", ID: code}},
	}
	movie.Thumbnail = movie.Cover
	if name, id := javbooksInfoLink(root, "導演：", "directorbt"); name != "" {
		movie.Director = &domain.Director{Provider: "javbooks", ID: id, Name: name}
	}
	if name, id := javbooksInfoLink(root, "發行商：", "issuerbt"); name != "" {
		movie.Maker = &domain.Maker{Provider: "javbooks", ID: id, Name: name}
	}
	if name, id := javbooksInfoLink(root, "系列：", "seriesbt"); name != "" && name != "----" {
		movie.Series = &domain.Series{Provider: "javbooks", ID: id, Name: name}
	}

	result := domain.MovieMetadata{Detail: domain.MovieDetail{Movie: movie}}
	if movie.Cover != "" {
		result.Images = append(result.Images, domain.ImageCandidate{Provider: "javbooks", URL: movie.Cover, Role: "cover"})
	}
	result.Images = append(result.Images, javbooksPreviews(root)...)
	return result, nil
}

// javbooksTitle removes the cast list that the detail heading appends after the
// title. Only one exact suffix is removed so a title that itself ends with an
// actor name keeps it.
func javbooksTitle(root *html.Node, actors []domain.Actor) string {
	heading := htmlx.First(root, func(n *html.Node) bool { return n.Data == "div" && htmlx.Attr(n, "id") == "title" })
	title := htmlx.TextSkippingHidden(heading)
	names := make([]string, 0, len(actors))
	for _, actor := range actors {
		if name := strings.TrimSpace(actor.Name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return title
	}
	suffix := " " + strings.Join(names, " ")
	if trimmed := strings.TrimSuffix(title, suffix); trimmed != title {
		return strings.TrimSpace(trimmed)
	}
	return title
}

func javbooksField(root *html.Node, label string) *html.Node {
	for _, box := range htmlx.Nodes(root, func(n *html.Node) bool { return htmlx.HasClass(n, "infobox") }) {
		if b := htmlx.First(box, func(n *html.Node) bool { return n.Data == "b" }); b != nil && strings.TrimSpace(htmlx.TextSkippingHidden(b)) == label {
			return box
		}
	}
	return nil
}

func javbooksFieldValue(root *html.Node, label string) string {
	box := javbooksField(root, label)
	if box == nil {
		return ""
	}
	b := htmlx.First(box, func(n *html.Node) bool { return n.Data == "b" })
	return strings.TrimSpace(strings.TrimPrefix(htmlx.TextSkippingHidden(box), htmlx.TextSkippingHidden(b)))
}

func javbooksInfoLink(root *html.Node, label, marker string) (name, id string) {
	box := javbooksField(root, label)
	if box == nil {
		return "", ""
	}
	for _, link := range htmlx.Nodes(box, func(n *html.Node) bool { return n.Data == "a" }) {
		href := htmlx.Attr(link, "href")
		if strings.Contains(href, marker) {
			return htmlx.TextSkippingHidden(link), javbooksInfoIDSuffix(href)
		}
	}
	return "", ""
}

func javbooksInfoIDSuffix(href string) string {
	if match := javbooksInfoID.FindStringSubmatch(href); match != nil {
		return match[1]
	}
	return ""
}

func javbooksCover(root *html.Node) string {
	box := htmlx.Class(root, "info_cg")
	if box == nil {
		return ""
	}
	image := htmlx.First(box, func(n *html.Node) bool { return n.Data == "img" })
	return htmlx.Absolute(javbooksBase, htmlx.Attr(image, "src"))
}

func javbooksActors(root *html.Node) []domain.Actor {
	seen := make(map[string]bool)
	var actors []domain.Actor
	for _, box := range htmlx.Nodes(root, func(n *html.Node) bool { return htmlx.HasClass(n, "av_performer_cg_box") }) {
		link := htmlx.First(htmlx.Class(box, "av_performer_name_box"), func(n *html.Node) bool { return n.Data == "a" })
		if link == nil {
			continue
		}
		name, id := htmlx.TextSkippingHidden(link), javbooksInfoIDSuffix(htmlx.Attr(link, "href"))
		if name == "" || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		actor := domain.Actor{Provider: "javbooks", ID: id, Name: name}
		if image := htmlx.First(box, func(n *html.Node) bool { return n.Data == "img" }); image != nil {
			actor.Avatar = htmlx.Absolute(javbooksBase, htmlx.Attr(image, "src"))
		}
		actors = append(actors, actor)
	}
	return actors
}

func javbooksTags(root *html.Node) []domain.Tag {
	box := javbooksField(root, "影片類別：")
	if box == nil {
		return nil
	}
	seen := make(map[string]bool)
	var tags []domain.Tag
	for _, link := range htmlx.Nodes(box, func(n *html.Node) bool { return n.Data == "a" }) {
		name, id := htmlx.TextSkippingHidden(link), javbooksInfoIDSuffix(htmlx.Attr(link, "href"))
		if name == "" || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		tags = append(tags, domain.Tag{Provider: "javbooks", ID: id, Name: name})
	}
	return tags
}

func javbooksPreviews(root *html.Node) []domain.ImageCandidate {
	gallery := htmlx.Class(root, "gallery")
	if gallery == nil {
		return nil
	}
	var images []domain.ImageCandidate
	for _, link := range htmlx.Nodes(gallery, func(n *html.Node) bool { return n.Data == "a" && htmlx.Attr(n, "href") != "" }) {
		image := htmlx.First(link, func(n *html.Node) bool { return n.Data == "img" })
		if image == nil {
			continue
		}
		images = append(images, domain.ImageCandidate{
			Provider:  "javbooks",
			URL:       htmlx.Absolute(javbooksBase, htmlx.Attr(link, "href")),
			Thumbnail: htmlx.Absolute(javbooksBase, htmlx.Attr(image, "src")),
			Role:      "preview",
		})
	}
	return images
}
