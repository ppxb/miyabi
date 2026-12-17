package catalogue

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ppxb/miyabi/internal/codeid"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/ent"
	"github.com/ppxb/miyabi/internal/javdb"
	"github.com/ppxb/miyabi/internal/magnet"
	"github.com/ppxb/miyabi/internal/netx"
)

const (
	javdbDeviceSetting     = "javdb.device_uuid"
	javdbDeviceAuthSetting = "javdb.device_auth"
	javdbAccountSetting    = javdb.AccountSettingKey
	javdbSessionSetting    = "javdb.session"
)

// Service combines JavDB catalogue data with Miyabi's local library and workflow state.
type Service struct {
	database     *ent.Client
	local        LocalState
	javdb        JavDBClient
	javbus       JavBusSource
	sukebei      magnet.Source
	extraMagnets []magnet.Source
	aggregator   *magnet.Aggregator
	// metadata resolves code-based discover details. It is set once during
	// startup because metadata.Service is constructed after the catalogue.
	metadata MetadataResolver

	magnetMu       sync.RWMutex
	magnetToggles  map[string]*magnet.Toggle
	magnetSettings []domain.SourceToggle

	lists   *responseCache[[]domain.Movie]
	details *responseCache[domain.MovieDetail]
	magnets *responseCache[[]domain.Magnet]
	tags    *responseCache[[]domain.TagCategory]

	// The concrete client backs the optional account settings; nil for test stubs.
	// sessionMu serializes persisted-token writes against logins and 401 clears.
	sessionMu    sync.Mutex
	accountMu    sync.RWMutex
	javdbAccount *javdb.Client
	javdbConfig  javdb.Config
}

// New creates the lazy JavDB client and restores/persists its device UUID.
// On success, Close also releases the supplied magnet source.
func New(
	ctx context.Context,
	db *ent.Client,
	proxy *netx.ProxyManager,
	local LocalState,
	supplement JavBusSource,
	sukebei magnet.Source,
	extraMagnets ...magnet.Source,
) (*Service, error) {
	deviceUUID, found, err := database.LoadSetting[string](ctx, db, javdbDeviceSetting)
	if err != nil {
		return nil, err
	}
	if !found {
		deviceUUID, err = javdb.NewDeviceUUID()
		if err != nil {
			return nil, err
		}
		if err := database.SaveSetting(ctx, db, javdbDeviceSetting, deviceUUID); err != nil {
			return nil, err
		}
	}

	account, _, err := database.LoadSetting[javdb.Config](ctx, db, javdbAccountSetting)
	if err != nil {
		return nil, err
	}
	device, _, err := database.LoadSetting[javdb.DeviceCredentials](ctx, db, javdbDeviceAuthSetting)
	if err != nil {
		return nil, err
	}
	client, err := javdb.New(javdb.Options{
		DeviceUUID: deviceUUID,
		Device:     device,
		Proxy:      proxy,
	})
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			client.Close()
		}
	}()
	client.SetCredentials(account.Username, account.Password)

	// Wire the real JavDB client as an opportunistic magnet source. It only
	// queries when a movie's JavDB id is known and skips silently otherwise.
	magnetSources := make([]magnet.Source, 0, len(extraMagnets)+1)
	magnetSources = append(magnetSources, extraMagnets...)
	magnetSources = append(magnetSources, javdb.NewMagnetSource(client))
	service := newService(db, client, supplement, local, sukebei, magnetSources...)
	service.javdbAccount = client
	service.javdbConfig = account
	client.SetDevicePersister(service.saveJavDBDevice)
	client.SetSessionInvalidator(service.invalidateJavDBSession)
	if err := service.restoreJavDBSession(ctx, account, client); err != nil {
		return nil, err
	}
	if err := service.restoreMagnetSettings(ctx); err != nil {
		return nil, err
	}
	ok = true
	return service, nil
}

// NewWithClients assembles explicit clients using the same cache and aggregation
// pipeline as New. JavDB is required for catalogue metadata; JavBus and Sukebei
// supply magnets and either may be nil. Close releases all clients.
func NewWithClients(
	ctx context.Context,
	db *ent.Client,
	primary JavDBClient,
	supplement JavBusSource,
	local LocalState,
	sukebei magnet.Source,
	extraMagnets ...magnet.Source,
) (*Service, error) {
	service := newService(db, primary, supplement, local, sukebei, extraMagnets...)
	account, _, err := database.LoadSetting[javdb.Config](ctx, db, javdbAccountSetting)
	if err != nil {
		return nil, err
	}
	device, _, err := database.LoadSetting[javdb.DeviceCredentials](ctx, db, javdbDeviceAuthSetting)
	if err != nil {
		return nil, err
	}
	service.javdbConfig = account
	if accountClient, ok := primary.(*javdb.Client); ok {
		accountClient.SetCredentials(account.Username, account.Password)
		accountClient.RestoreDevice(device)
		accountClient.SetDevicePersister(service.saveJavDBDevice)
		service.javdbAccount = accountClient
		accountClient.SetSessionInvalidator(service.invalidateJavDBSession)
		if err := service.restoreJavDBSession(ctx, account, accountClient); err != nil {
			return nil, err
		}
	}
	if err := service.restoreMagnetSettings(ctx); err != nil {
		return nil, err
	}
	return service, nil
}

// Response caches absorb repeated page loads. Lists and details stay short-lived
// so JavDB edits surface within minutes. Magnet lists change slowly once a
// release is out, so they are kept for hours; an empty magnet list is retried
// after magnetsEmptyTTL because it usually means the release is still fresh.
const (
	listCacheSize, listCacheTTL       = 128, time.Minute
	detailCacheSize, detailCacheTTL   = 256, 5 * time.Minute
	magnetsCacheSize, magnetsCacheTTL = 512, 6 * time.Hour
	tagCacheSize, tagCacheTTL         = 8, 24 * time.Hour
	magnetsEmptyTTL                   = 5 * time.Minute
)

func newService(database *ent.Client, primary JavDBClient, supplement JavBusSource, local LocalState, sukebei magnet.Source, extraMagnets ...magnet.Source) *Service {
	// Magnet sources are the supplementary providers plus any extra sources. JavDB
	// (wired by New) is one extra source that self-skips without a JavDB id.
	sources := make([]magnet.Source, 0, 2+len(extraMagnets))
	if supplement != nil {
		sources = append(sources, supplement)
	}
	if sukebei != nil {
		sources = append(sources, sukebei)
	}
	for _, extra := range extraMagnets {
		if extra != nil {
			sources = append(sources, extra)
		}
	}
	toggled, toggles, magnetSettings := applyMagnetToggles(sources)
	return &Service{
		database:       database,
		javdb:          primary,
		javbus:         supplement,
		sukebei:        sukebei,
		extraMagnets:   extraMagnets,
		magnetToggles:  toggles,
		magnetSettings: magnetSettings,
		aggregator:     magnet.NewAggregator(toggled, 0),
		lists:          newResponseCache[[]domain.Movie](listCacheSize, listCacheTTL),
		details:        newResponseCache[domain.MovieDetail](detailCacheSize, detailCacheTTL),
		magnets:        newResponseCache[[]domain.Magnet](magnetsCacheSize, magnetsCacheTTL),
		tags:           newResponseCache[[]domain.TagCategory](tagCacheSize, tagCacheTTL),
		local:          local,
	}
}

func (service *Service) Close() {
	service.javdb.Close()
	if service.javbus != nil {
		service.javbus.Close()
	}
	if service.sukebei != nil {
		if closer, ok := service.sukebei.(interface{ Close() }); ok {
			closer.Close()
		}
	}
	for _, extra := range service.extraMagnets {
		if closer, ok := extra.(interface{ Close() }); ok {
			closer.Close()
		}
	}
}

func (service *Service) Browse(
	ctx context.Context,
	options domain.BrowseOptions,
) ([]Movie, error) {
	key := fmt.Sprintf("browse:%#v", options)
	movies, err := service.lists.get(ctx, key, func(ctx context.Context) ([]domain.Movie, time.Duration, error) {
		movies, err := service.javdb.Browse(ctx, options)
		return movies, 0, err
	})
	if err != nil {
		return nil, fmt.Errorf("browse JavDB: %w", err)
	}
	return projectMovies(ctx, movies), nil
}

// SearchPage returns one account-gated JavDB search page. Like BrowsePage, the
// upstream response has no total or next-page flag, so a full page reports
// has_more.
func (service *Service) SearchPage(ctx context.Context, keyword string, options domain.SearchOptions) (MoviePage, error) {
	key := fmt.Sprintf("search:%s:%#v", keyword, options)
	movies, err := service.lists.get(ctx, key, func(ctx context.Context) ([]domain.Movie, time.Duration, error) {
		movies, err := service.javdb.Search(ctx, keyword, options)
		return movies, 0, err
	})
	if err != nil {
		return MoviePage{}, fmt.Errorf("search JavDB: %w", err)
	}
	projected := projectMovies(ctx, movies)
	return MoviePage{Movies: projected, HasMore: options.Limit > 0 && len(projected) == options.Limit}, nil
}

// BrowsePage returns one browse page. The JavDB response consumed here carries
// no total or next-page flag, so a full page is reported as having more instead
// of probing the next page: that extra upstream request and rate-limiter wait
// would delay every full page. Following has_more may therefore land on one
// empty page when the total is an exact multiple of the page size.
func (service *Service) BrowsePage(ctx context.Context, options domain.BrowseOptions) (MoviePage, error) {
	movies, err := service.Browse(ctx, options)
	if err != nil {
		return MoviePage{}, err
	}
	return MoviePage{Movies: movies, HasMore: options.Limit > 0 && len(movies) == options.Limit}, nil
}

func (service *Service) CatalogueDetail(ctx context.Context, movieID string) (domain.MovieDetail, error) {
	return service.details.get(ctx, movieID, func(ctx context.Context) (domain.MovieDetail, time.Duration, error) {
		detail, err := service.javdb.MovieDetail(ctx, movieID)
		if err != nil {
			return domain.MovieDetail{}, 0, err
		}
		detail.Tags = namedMovieTags(detail.Tags)
		return detail, 0, nil
	})
}

func (service *Service) RefreshCatalogueDetail(ctx context.Context, movieID string) (domain.MovieDetail, error) {
	service.details.invalidate(movieID)
	return service.CatalogueDetail(ctx, movieID)
}

func (service *Service) MovieDetail(ctx context.Context, movieID string) (MovieDetail, error) {
	movie, err := service.CatalogueDetail(ctx, movieID)
	if err != nil {
		return MovieDetail{}, fmt.Errorf("get JavDB movie detail: %w", err)
	}
	normalizeDetailRating(&movie.Movie)
	projected := projectMovies(ctx, []domain.Movie{movie.Movie})
	return MovieDetail{
		Movie:         projected[0],
		Zone:          movie.Zone,
		ActorMovies:   movie.ActorMovies,
		RelatedMovies: movie.RelatedMovies,
	}, nil
}

// BrowseMovies returns browsed movies as domain types for callers requiring domain boundaries.
func (service *Service) BrowseMovies(ctx context.Context, options domain.BrowseOptions) ([]domain.Movie, error) {
	movies, err := service.Browse(ctx, options)
	if err != nil {
		return nil, err
	}
	res := make([]domain.Movie, len(movies))
	for i, m := range movies {
		res[i] = m.Movie
	}
	return res, nil
}

func (service *Service) Media(ctx context.Context, rawURL string) (domain.Media, error) {
	media, err := service.javdb.FetchMedia(ctx, rawURL)
	if err != nil {
		return domain.Media{}, fmt.Errorf("fetch JavDB media: %w", err)
	}
	return media, nil
}

// ProjectMetadataDetail converts resolved multi-source metadata into the discover
// detail response, deriving release status the same way as the catalogue path.
func ProjectMetadataDetail(meta domain.MovieMetadata) MovieDetail {
	movie := meta.Detail.Movie
	if movie.Actors == nil {
		movie.Actors = []domain.Actor{}
	}
	if movie.Tags == nil {
		movie.Tags = []domain.Tag{}
	}
	if movie.PreviewImages == nil {
		movie.PreviewImages = []domain.PreviewImage{}
	}
	actorMovies := meta.Detail.ActorMovies
	if actorMovies == nil {
		actorMovies = []domain.MovieReference{}
	}
	relatedMovies := meta.Detail.RelatedMovies
	if relatedMovies == nil {
		relatedMovies = []domain.MovieReference{}
	}
	normalizeDetailRating(&movie)
	projected := projectMovies(context.Background(), []domain.Movie{movie})
	return MovieDetail{
		Movie:         projected[0],
		Zone:          meta.Detail.Zone,
		ActorMovies:   actorMovies,
		RelatedMovies: relatedMovies,
	}
}

// normalizeDetailRating keeps detail metrics on one scale. Cards keep their
// source scale; only the detail projection promises a 10-point maximum.
func normalizeDetailRating(movie *domain.Movie) {
	if movie.Rating <= 0 {
		movie.RatingMax = 10
		return
	}
	movie.Rating = domain.NormalizeRating10(movie.Rating, movie.RatingMax)
	movie.RatingMax = 10
}

func projectMovies(
	ctx context.Context,
	source []domain.Movie,
) []Movie {
	if len(source) == 0 {
		return []Movie{}
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	result := make([]Movie, len(source))
	for index, item := range source {
		item.ID = codeid.Normalize(item.Code)
		releaseStatus := ReleaseUnknown
		item.ReleaseDate = strings.TrimSpace(item.ReleaseDate)
		if item.ReleaseDate != "" {
			releaseDate, err := time.ParseInLocation("2006-01-02", item.ReleaseDate, time.Local)
			if err != nil {
				slog.WarnContext(ctx, "invalid JavDB release date; omitting date",
					"movie_id", item.ID, "field", "release_date", "value", item.ReleaseDate)
				item.ReleaseDate = ""
			} else if releaseDate.After(today) {
				releaseStatus = ReleaseUpcoming
			} else {
				releaseStatus = ReleaseReleased
			}
		}
		result[index] = Movie{
			Movie:         item,
			ReleaseStatus: releaseStatus,
		}
	}
	return result
}
