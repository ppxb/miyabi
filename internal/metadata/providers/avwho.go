package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
	"golang.org/x/net/html"
	"golang.org/x/time/rate"
)

const avwhoBaseURL = "https://avwho.com/"

// Avwho adapts avwho.com product pages. Its JSON-LD carries the complete
// actress list, which the merge layer also uses to disambiguate cross-language
// actor identities.
type Avwho struct {
	client client
	base   string
}

func NewAvwho(proxy *netx.ProxyManager) *Avwho {
	s := &Avwho{
		client: newClient(proxy, avwhoBaseURL, "", "avwho.com", "pics.dmm.co.jp", "awsimgsrc.dmm.co.jp"),
		base:   avwhoBaseURL,
	}
	// avwho is a Cloudflare-fronted community site; keep page requests modest so
	// a full-library scrape does not trip its rate limiting.
	s.client.limiter = rate.NewLimiter(rate.Every(time.Second), 4)
	return s
}

func (*Avwho) ID() string { return "avwho" }

func (*Avwho) Supports(code string) bool {
	upper := strings.ToUpper(strings.TrimSpace(code))
	return upper != "" && !strings.HasPrefix(upper, "FC2") && !strings.HasPrefix(upper, "HEYZO")
}

func (s *Avwho) Media(ctx context.Context, target string) (domain.Media, error) {
	return s.client.Media(ctx, target)
}

func (s *Avwho) MediaHeader(ctx context.Context, target string) (domain.Media, bool, error) {
	return s.client.MediaHeader(ctx, target)
}

type avwhoMovie struct {
	Type              string          `json:"@type"`
	Name              string          `json:"name"`
	Identifier        string          `json:"identifier"`
	DatePublished     string          `json:"datePublished"`
	Image             json.RawMessage `json:"image"`
	Actor             []avwhoPerson   `json:"actor"`
	ProductionCompany *avwhoName      `json:"productionCompany"`
}

type avwhoPerson struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type avwhoName struct {
	Name string `json:"name"`
}

type avwhoDocument struct {
	Graph []avwhoMovie `json:"@graph"`
}

func (s *Avwho) Fetch(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	code := codeid.Normalize(ref.Code)
	if code == "" || !s.Supports(code) {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	body, err := s.client.get(ctx, s.base+"product/"+url.PathEscape(code))
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	return parseAvwhoProduct(body, code, s.base)
}

func parseAvwhoProduct(body []byte, code, base string) (domain.MovieMetadata, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return domain.MovieMetadata{}, fmt.Errorf("parse avwho page: %w", err)
	}
	if title := htmlx.Tag(doc, "title"); title != nil && strings.Contains(htmlx.TextSkippingHidden(title), "ページが見つかりません") {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	movie, err := avwhoMovieData(doc)
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	if movie == nil {
		return domain.MovieMetadata{}, fmt.Errorf("avwho page %s has no movie data", code)
	}
	if movie.Identifier == "" || !codeid.IsFormatEquivalent(movie.Identifier, code) {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	if strings.TrimSpace(movie.Name) == "" {
		return domain.MovieMetadata{}, fmt.Errorf("avwho page %s has no title", movie.Identifier)
	}

	detail := domain.Movie{
		Code:        code,
		Title:       strings.TrimSpace(movie.Name),
		OriginTitle: strings.TrimSpace(movie.Name),
		ReleaseDate: releaseDate(movie.DatePublished),
		Cover:       htmlx.Absolute(base, avwhoImage(movie.Image)),
		Sources:     []domain.SourceID{{Provider: "avwho", ID: movie.Identifier}},
	}
	detail.Thumbnail = detail.Cover
	if movie.ProductionCompany != nil {
		if name := strings.TrimSpace(movie.ProductionCompany.Name); name != "" {
			detail.Maker = &domain.Maker{Provider: "avwho", ID: name, Name: name}
		}
	}
	seenActors := make(map[string]bool)
	var femaleCast []string
	for _, person := range movie.Actor {
		name := strings.TrimSpace(person.Name)
		if name == "" || seenActors[name] {
			continue
		}
		seenActors[name] = true
		id := strings.TrimSpace(person.URL)
		if id == "" {
			id = name
		}
		detail.Actors = append(detail.Actors, domain.Actor{
			Provider: "avwho",
			ID:       id,
			Name:     name,
			Gender:   "female",
		})
		femaleCast = append(femaleCast, name)
	}
	seenTags := make(map[string]bool)
	for _, link := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "a" && htmlx.HasClass(n, "genre-tag")
	}) {
		name := strings.TrimSpace(htmlx.TextSkippingHidden(link))
		href := htmlx.Attr(link, "href")
		id := href
		if parsed, err := url.Parse(href); err == nil {
			id = strings.TrimPrefix(parsed.Path, "/genre/")
		}
		if name == "" || id == "" || seenTags[id] {
			continue
		}
		seenTags[id] = true
		detail.Tags = append(detail.Tags, domain.Tag{Provider: "avwho", ID: id, Name: name})
	}

	result := domain.MovieMetadata{
		Detail:     domain.MovieDetail{Movie: detail},
		FemaleCast: femaleCast,
	}
	if detail.Cover != "" {
		result.Images = append(result.Images, domain.ImageCandidate{Provider: "avwho", URL: detail.Cover, Role: "cover"})
	}
	seenSamples := make(map[string]bool)
	for _, img := range htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "img" && strings.Contains(htmlx.Attr(n, "alt"), "サンプル")
	}) {
		sample := htmlx.Absolute(base, htmlx.Attr(img, "src"))
		if sample == "" || seenSamples[sample] {
			continue
		}
		seenSamples[sample] = true
		result.Images = append(result.Images, domain.ImageCandidate{Provider: "avwho", URL: sample, Role: "preview"})
	}
	return result, nil
}

// avwhoMovieData returns the Movie object from the page's JSON-LD, if present.
// Other JSON-LD blocks (breadcrumbs, website, etc.) are ignored; one malformed
// block must not hide a valid Movie block in another script.
func avwhoMovieData(doc *html.Node) (*avwhoMovie, error) {
	var parseErr error
	scripts := htmlx.Nodes(doc, func(n *html.Node) bool {
		return n.Data == "script" && htmlx.Attr(n, "type") == "application/ld+json"
	})
	for _, script := range scripts {
		var document avwhoDocument
		if err := json.Unmarshal([]byte(htmlx.RawText(script)), &document); err != nil {
			if parseErr == nil {
				parseErr = err
			}
			continue
		}
		for i := range document.Graph {
			if document.Graph[i].Type == "Movie" {
				return &document.Graph[i], nil
			}
		}
	}
	if parseErr != nil {
		return nil, fmt.Errorf("parse avwho JSON-LD: %w", parseErr)
	}
	return nil, nil
}

// avwhoImage accepts both schema.org image encodings (a string or an object
// with a url field).
func avwhoImage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var direct string
	if err := json.Unmarshal(raw, &direct); err == nil {
		return direct
	}
	var object struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return ""
	}
	return object.URL
}
