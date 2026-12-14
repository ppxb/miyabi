package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
)

// TenMusume adapts 10musume.com. It shares the 1pondo JSON movie API used by
// onepondo, so only the host and id shape differ.
type TenMusume struct{ client }

func NewTenMusume(proxy *netx.ProxyManager) *TenMusume {
	return &TenMusume{newClient(proxy, "https://www.10musume.com/", "", "10musume.com")}
}

func (*TenMusume) ID() string { return "10musume" }

var tenMusumeCode = regexp.MustCompile(`^\d{6}[-_]\d{2}$`)

func (*TenMusume) Supports(code string) bool { return tenMusumeCode.MatchString(code) }

func (s *TenMusume) Fetch(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	code := codeid.Normalize(ref.Code)
	if !tenMusumeCode.MatchString(code) {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	return fetchPondoJSON(ctx, &s.client, code, strings.ReplaceAll(code, "-", "_"), "10musume", 2471)
}

// fetchPondoBody fetches the shared 1pondo-family movie JSON for movieID from
// the client's site. It is shared by the generic parser and Pacopacomama,
// whose JSON carries a richer schema.
func fetchPondoBody(ctx context.Context, c *client, movieID string) ([]byte, error) {
	return c.get(ctx, c.base+"dyn/phpauto/movie_details/movie_id/"+movieID+".json")
}

// fetchPondoJSON fetches and parses the shared 1pondo-family movie JSON for
// movieID from the client's site.
func fetchPondoJSON(ctx context.Context, c *client, code, movieID, providerID string, siteID int) (domain.MovieMetadata, error) {
	body, err := fetchPondoBody(ctx, c, movieID)
	if err != nil {
		return domain.MovieMetadata{}, err
	}
	return parsePondoMovieJSON(body, code, movieID, providerID, siteID)
}

type pondoMovie interface {
	identity() (movieID string, siteID int)
}

// Decode into the site's wire format. A valid response for another movie or
// site is a lookup miss on some sites and an upstream error on Pacopacomama.
func decodePondoMovie(body []byte, movie pondoMovie, movieID string, siteID int) (bool, error) {
	if err := json.Unmarshal(body, movie); err != nil {
		return false, err
	}
	id, site := movie.identity()
	return id == movieID && site == siteID, nil
}

type pondoFields map[string]any

func (doc pondoFields) identity() (string, int) {
	return firstText(doc, "MovieID"), intFromAny(firstValue(doc, "SiteID"))
}

// pondoDetails normalizes the shared movie fields. Sites differ in how they
// identify actors, tags and series, and in which cover variants they expose.
type pondoDetails struct {
	title, plot, release string
	seconds              int
	rating               float64
}

func (d pondoDetails) movie(code, provider string) domain.MovieDetail {
	m := domain.MovieDetail{Movie: domain.Movie{
		Code: code, Title: d.title, OriginTitle: d.title, Plot: d.plot,
		ReleaseDate: releaseDate(d.release), Duration: d.seconds / 60,
		Sources: []domain.SourceID{{Provider: provider, ID: code}},
	}, Zone: domain.ZoneUncensored}
	if d.rating > 0 && d.rating <= 5 {
		m.Rating, m.RatingMax, m.RatingSource = d.rating, 5, provider
	}
	return m
}

// parsePondoMovieJSON reads the shared 1pondo-family movie JSON (used by
// onepondo, 10musume and muramura).
func parsePondoMovieJSON(body []byte, code, movieID, providerID string, expectedSiteID int) (domain.MovieMetadata, error) {
	var doc pondoFields
	matched, err := decodePondoMovie(body, &doc, movieID, expectedSiteID)
	if err != nil {
		return domain.MovieMetadata{}, fmt.Errorf("parse %s response: %w", providerID, err)
	}
	if !matched {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	title := firstText(doc, "Title", "TitleEn")
	if title == "" {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	cover := firstText(doc, "ThumbHigh", "ThumbUltra", "MovieThumb", "ThumbLow")
	details := pondoDetails{
		title: title, plot: firstText(doc, "Desc", "DescEn"), release: firstText(doc, "Release"),
		seconds: intFromAny(firstValue(doc, "Duration")), rating: ratingFromAny(firstValue(doc, "AvgRating")),
	}
	m := details.movie(code, providerID)
	m.Cover, m.Thumbnail = cover, cover
	for _, name := range stringValues(firstValue(doc, "ActressesJa", "ActressesEn")) {
		m.Actors = append(m.Actors, domain.Actor{Provider: providerID, ID: name, Name: name})
	}
	for _, name := range stringValues(firstValue(doc, "UCNAME", "UCNAMEEn")) {
		m.Tags = append(m.Tags, domain.Tag{Provider: providerID, ID: name, Name: name})
	}
	if series := firstText(doc, "Series", "SeriesEn"); series != "" {
		m.Series = &domain.Series{Provider: providerID, ID: series, Name: series}
	}
	result := domain.MovieMetadata{Detail: m}
	if cover != "" {
		result.Images = append(result.Images, domain.ImageCandidate{Provider: providerID, URL: cover, Role: "cover", Layout: domain.CoverSingle})
	}
	return result, nil
}

func ratingFromAny(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case string:
		rating, _ := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return rating
	}
	return 0
}
