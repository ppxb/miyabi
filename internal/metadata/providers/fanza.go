package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
	"github.com/ppxb/miyabi/internal/netx"
)

type FANZA struct {
	client
	endpoint string
}

func NewFANZA(proxy *netx.ProxyManager) *FANZA {
	return &FANZA{
		client:   newClient(proxy, "https://video.dmm.co.jp/", "", "dmm.co.jp"),
		endpoint: "https://api.video.dmm.co.jp/graphql",
	}
}

func (*FANZA) ID() string { return "fanza" }

var fanzaNumber = regexp.MustCompile(`^([0-9]*[A-Z][A-Z0-9]*)-([0-9]+)([A-Z]?)$`)

func (*FANZA) Supports(code string) bool {
	return fanzaNumber.MatchString(code) && !strings.HasPrefix(code, "FC2-") && !strings.HasPrefix(code, "HEYZO-")
}

const fanzaSearchQuery = `query MovieSearch($keyword: String!, $offset: Int!) {
  legacySearchPPV(limit: 40, offset: $offset, sort: RECOMMENDED,
    queryWord: $keyword, includeExplicit: true, excludeUndelivered: false) {
    result { contents { id } pageInfo { hasNext } }
  }
}`

const fanzaDetailQuery = `query MovieDetail($id: ID!) {
  ppvContent(id: $id) {
    id makerContentId floor title duration deliveryStartDate makerReleasedAt description
    packageImage { largeUrl mediumUrl }
    sampleImages { imageUrl largeImageUrl }
    actresses { id name imageUrl }
    histrions { id name }
    amateurActress { id name imageUrl }
    maker { id name } series { id name } directors { id name } genres { id name }
  }
  reviewSummary(contentId: $id) { average }
}`

type fanzaIdentity struct {
	ID   string `json:"id"`
	Code string `json:"makerContentId"`
}

type fanzaEntity struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ImageURL string `json:"imageUrl"`
}

type fanzaMovie struct {
	fanzaIdentity
	Floor, Title, Description          string
	Duration                           int
	DeliveryStartDate, MakerReleasedAt *time.Time
	PackageImage                       struct {
		LargeURL  string `json:"largeUrl"`
		MediumURL string `json:"mediumUrl"`
	}
	SampleImages []struct {
		ImageURL      string `json:"imageUrl"`
		LargeImageURL string `json:"largeImageUrl"`
	}
	Actresses, Histrions []fanzaEntity
	AmateurActress       *fanzaEntity
	Maker, Series        *fanzaEntity
	Directors, Genres    []fanzaEntity
}

func (s *FANZA) Fetch(ctx context.Context, ref domain.MovieRef) (domain.MovieMetadata, error) {
	code := codeid.Normalize(ref.Code)
	parts := fanzaNumber.FindStringSubmatch(code)
	if parts == nil || !s.Supports(code) {
		return domain.MovieMetadata{}, metadata.ErrNotFound
	}
	// These are search terms, never assumed content IDs. The API's official
	// makerContentId must still confirm every candidate, including distributor IDs.
	digital := strings.ToLower(parts[1] + strings.Repeat("0", max(0, 5-len(parts[2]))) + parts[2] + parts[3])
	compact := strings.ToLower(parts[1] + parts[2] + parts[3])
	queries := []string{digital}
	if compact != digital {
		queries = append(queries, compact)
	}
	// A second keyword is only tried after every prior candidate missed.
	seen := make(map[string]bool)
	for _, keyword := range queries {
		identities, err := s.search(ctx, keyword, code, seen)
		if err != nil {
			return domain.MovieMetadata{}, err
		}
		id, err := matchFANZA(identities, code)
		if err != nil {
			return domain.MovieMetadata{}, err
		}
		if id == "" {
			continue
		}
		var response struct {
			Content *fanzaMovie               `json:"ppvContent"`
			Review  struct{ Average float64 } `json:"reviewSummary"`
		}
		if err := s.graphQL(ctx, fanzaDetailQuery, map[string]any{"id": id}, &response); err != nil {
			return domain.MovieMetadata{}, err
		}
		if response.Content == nil {
			return domain.MovieMetadata{}, metadata.ErrNotFound
		}
		m := response.Content
		if m.ID != id || !codeid.IsFormatEquivalent(m.Code, code) || strings.TrimSpace(m.Title) == "" {
			return domain.MovieMetadata{}, fmt.Errorf("FANZA 详情与已确认影片不一致: %s", id)
		}
		return fanzaMetadata(*m, response.Review.Average), nil
	}
	return domain.MovieMetadata{}, metadata.ErrNotFound
}

func (s *FANZA) search(ctx context.Context, keyword, code string, seen map[string]bool) ([]fanzaIdentity, error) {
	var identities []fanzaIdentity
	exactID := ""
	const pageSize, maxCandidates = 40, 120
	for offset := 0; ; offset += pageSize {
		var response struct {
			Search *struct {
				Result *struct {
					Contents []struct{ ID string }
					Page     *struct{ HasNext bool } `json:"pageInfo"`
				}
			} `json:"legacySearchPPV"`
		}
		if err := s.graphQL(ctx, fanzaSearchQuery, map[string]any{"keyword": keyword, "offset": offset}, &response); err != nil {
			return nil, err
		}
		if response.Search == nil || response.Search.Result == nil || response.Search.Result.Page == nil {
			return nil, fmt.Errorf("FANZA 未返回完整检索结果")
		}
		page := response.Search.Result
		if offset+pageSize >= maxCandidates && page.Page.HasNext {
			// An unread page can still contain a second exact match.
			return nil, domain.E(domain.KindConflict, "FANZA 检索候选过多，无法可靠确认影片", nil)
		}
		var ids []string
		for _, item := range page.Contents {
			if !seen[item.ID] {
				seen[item.ID] = true
				ids = append(ids, item.ID)
			}
		}
		if len(ids) > 0 {
			// Batch identity-only lookups avoid downloading every unrelated film's
			// full metadata and avoid guessing studio prefixes from content IDs.
			var declarations, selections []string
			variables := make(map[string]any, len(ids))
			for i, id := range ids {
				name := fmt.Sprintf("id%d", i)
				declarations = append(declarations, "$"+name+": ID!")
				selections = append(selections, fmt.Sprintf("m%d: ppvContent(id: $%s) { id makerContentId }", i, name))
				variables[name] = id
			}
			query := "query MovieIdentities(" + strings.Join(declarations, ",") + ") {" + strings.Join(selections, " ") + "}"
			var matched map[string]*fanzaIdentity
			if err := s.graphQL(ctx, query, variables, &matched); err != nil {
				return nil, err
			}
			for i, id := range ids {
				key := fmt.Sprintf("m%d", i)
				identity, present := matched[key]
				if !present {
					return nil, fmt.Errorf("FANZA 未返回候选身份")
				}
				if identity != nil {
					if identity.ID != id || identity.Code == "" {
						return nil, fmt.Errorf("FANZA 返回了无效候选身份")
					}
					if codeid.Normalize(identity.Code) == code {
						if exactID != "" {
							return nil, domain.E(domain.KindConflict, "FANZA 同番号对应多个商品，无法唯一匹配", nil)
						}
						exactID = id
					}
					identities = append(identities, *identity)
				}
			}
		}
		if !page.Page.HasNext {
			return identities, nil
		}
	}
}

func matchFANZA(identities []fanzaIdentity, code string) (string, error) {
	for _, exact := range []bool{true, false} {
		id := ""
		for _, identity := range identities {
			matches := codeid.IsFormatEquivalent(identity.Code, code)
			if exact {
				matches = codeid.Normalize(identity.Code) == code
			}
			if !matches {
				continue
			}
			if id != "" && id != identity.ID {
				return "", domain.E(domain.KindConflict, "FANZA 同番号对应多个商品，无法唯一匹配", nil)
			}
			id = identity.ID
		}
		if id != "" {
			return id, nil
		}
	}
	return "", nil
}

// The GraphQL API expects its device header and no User-Agent at all.
var fanzaGraphQLHeaders = http.Header{"Fanza-Device": {"BROWSER"}, "User-Agent": {""}}

func (s *FANZA) graphQL(ctx context.Context, query string, variables map[string]any, result any) error {
	body, err := s.postJSONWith(ctx, s.endpoint, map[string]any{"query": query, "variables": variables}, fanzaGraphQLHeaders, "FANZA", 4<<20, nil)
	if err != nil {
		return err
	}
	var envelope struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("decode FANZA response: %w", err)
	}
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("FANZA GraphQL: %s", envelope.Errors[0].Message)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return fmt.Errorf("FANZA 未返回查询数据")
	}
	return json.Unmarshal(envelope.Data, result)
}

func fanzaMetadata(source fanzaMovie, rating float64) domain.MovieMetadata {
	m := domain.MovieDetail{Movie: domain.Movie{
		Code: codeid.Normalize(source.Code), Title: source.Title, OriginTitle: source.Title,
		Plot:     strings.TrimSpace(source.Description),
		Duration: source.Duration / 60,
		Rating:   rating, RatingMax: 5, RatingSource: "fanza",
		Sources: []domain.SourceID{{Provider: "fanza", ID: source.ID}},
		Cover:   source.PackageImage.LargeURL, Thumbnail: source.PackageImage.MediumURL,
	}}
	if m.Cover == "" {
		m.Cover = m.Thumbnail
	}
	if m.Thumbnail == "" {
		m.Thumbnail = m.Cover
	}
	switch source.Floor {
	case "AV", "AMATEUR":
		m.Zone = domain.ZoneCensored
	case "ANIME":
		m.Zone = domain.ZoneAnime
	default:
		m.Zone = domain.ZoneUnknown
	}
	m.ReleaseDate = fanzaReleaseDate(source.MakerReleasedAt, source.DeliveryStartDate)
	for _, actor := range source.Actresses {
		m.Actors = append(m.Actors, domain.Actor{Provider: "fanza", ID: actor.ID, Name: actor.Name, Avatar: actor.ImageURL, Gender: "female"})
	}
	for _, actor := range source.Histrions {
		m.Actors = append(m.Actors, domain.Actor{Provider: "fanza", ID: actor.ID, Name: actor.Name, Gender: "male"})
	}
	if len(m.Actors) == 0 && source.AmateurActress != nil && source.AmateurActress.Name != "" {
		a := source.AmateurActress
		m.Actors = append(m.Actors, domain.Actor{Provider: "fanza", ID: a.ID, Name: a.Name, Avatar: a.ImageURL, Gender: "unknown"})
	}
	if source.Maker != nil {
		m.Maker = &domain.Maker{Provider: "fanza", ID: source.Maker.ID, Name: source.Maker.Name}
	}
	if source.Series != nil {
		m.Series = &domain.Series{Provider: "fanza", ID: source.Series.ID, Name: source.Series.Name}
	}
	if len(source.Directors) > 0 {
		d := source.Directors[0]
		m.Director = &domain.Director{Provider: "fanza", ID: d.ID, Name: d.Name}
	}
	for _, genre := range source.Genres {
		m.Tags = append(m.Tags, domain.Tag{Provider: "fanza", ID: genre.ID, Name: genre.Name})
	}
	result := domain.MovieMetadata{Detail: m}
	if m.Cover != "" {
		result.Images = append(result.Images, domain.ImageCandidate{Provider: "fanza", URL: m.Cover, Role: "cover"})
	}
	for _, image := range source.SampleImages {
		url := image.LargeImageURL
		if url == "" {
			url = image.ImageURL
		}
		if url != "" {
			result.Images = append(result.Images, domain.ImageCandidate{Provider: "fanza", URL: url, Thumbnail: image.ImageURL, Role: "preview"})
		}
	}
	return result
}
