package domain

import "slices"

// MovieRef uniquely identifies a movie reference across different metadata sources.
type MovieRef struct {
	Refresh bool   `json:"refresh,omitempty"`
	Code    string `json:"code"`
	Zone    Zone   `json:"zone,omitempty"`
	// JavdbID carries a known JavDB catalogue id so the JavDB magnet source can
	// query opportunistically; empty means "no JavDB id, skip".
	JavdbID string `json:"javdb_id,omitempty"`
	// Only interactive catalogue details may use the signed-in search API.
	SearchJavDB bool `json:"-"`
}

// NormalizeRating10 converts a source rating to a 10-point scale.
// Sources that do not report a maximum are treated as 5-point scales.
func NormalizeRating10(rating, max float64) float64 {
	if rating <= 0 {
		return 0
	}
	if max <= 0 {
		max = 5
	}
	value := rating * 10 / max
	if value > 10 {
		return 10
	}
	return value
}

// LocalMovie represents the identity and library ID of a movie indexed locally.
type LocalMovie struct {
	ID   int
	Code string
}

// Zone is a movie category/section.
type Zone string

const (
	// ZoneUnknown is only returned for missing or unsupported movie types.
	// It is not a valid search, browse, or tag filter.
	ZoneUnknown    Zone = "unknown"
	ZoneAll        Zone = "all"
	ZoneCensored   Zone = "censored"
	ZoneUncensored Zone = "uncensored"
	ZoneWestern    Zone = "western"
	ZoneFC2        Zone = "fc2"
	ZoneAnime      Zone = "anime"
)

// movieZones lists the zones accepted by search, browse and tag filters.
var movieZones = []Zone{ZoneCensored, ZoneUncensored, ZoneWestern, ZoneFC2, ZoneAnime}

// mainCategories lists the JavDB main-category filter codes.
var mainCategories = []string{"p", "z", "k", "m", "c", "s", "i", "v"}

// IsMovieZone reports whether value is a supported movie zone.
func IsMovieZone(value string) bool {
	return slices.Contains(movieZones, Zone(value))
}

// IsMainCategory reports whether value is a supported JavDB main-category code.
func IsMainCategory(value string) bool {
	return slices.Contains(mainCategories, value)
}

// SearchOptions controls a movie search request.
type SearchOptions struct {
	Zone     Zone
	Sort     string
	FilterBy string
	Page     int
	Limit    int
}

// BrowseOptions controls a category browse request.
type BrowseOptions struct {
	// UseAccount allows the JavDB account token for category browsing only.
	// Entity listings and the latest/upcoming views must stay anonymous.
	UseAccount bool
	// Zone filters category/tag browsing. Empty leaves the zone unspecified;
	// entity movies always omit it.
	Zone       Zone
	EntityType EntityType
	EntityID   string
	Main       []string
	TagIDs     []string
	Year       string
	Month      string
	Sort       string
	Order      string
	Page       int
	Limit      int
}

type EntityType string

const (
	EntityActor    EntityType = "actor"
	EntitySeries   EntityType = "series"
	EntityMaker    EntityType = "maker"
	EntityDirector EntityType = "director"
)

// MovieReference is the compact recommendation returned with a movie detail.
// MovieReference is a lightweight but renderable movie entry (library
// recommendations and source suggestions).
type MovieReference struct {
	ID          string  `json:"id"`
	Code        string  `json:"code"`
	Thumbnail   string  `json:"thumbnail"`
	Cover       string  `json:"cover,omitempty"`
	Title       string  `json:"title,omitempty"`
	ReleaseDate string  `json:"release_date,omitempty"`
	Rating      float64 `json:"rating,omitempty"`
}

// MovieDetail represents full details of a movie.
type MovieDetail struct {
	Movie
	Zone          Zone             `json:"zone"`
	ActorMovies   []MovieReference `json:"actor_movies"`
	RelatedMovies []MovieReference `json:"related_movies"`
	// Magnets is populated when a provider's detail page carries magnet links.
	// It stays out of API payloads: magnets have their own endpoint and cache.
	Magnets []Magnet `json:"-"`
}

// PreviewImage is one image returned for a movie preview gallery.
type PreviewImage struct {
	Thumbnail string `json:"thumbnail"`
	Original  string `json:"original"`
}

// Actor is an actor attached to a movie. Actor names are kept in their
// provider spelling only; translated names are not identity or display data.
type Actor struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Gender   string `json:"gender"`
	Avatar   string `json:"avatar"`
}

// Tag is a content tag.
type Tag struct {
	Provider   string `json:"provider,omitempty"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	CategoryID string `json:"category_id"`
}

type Series struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
}

type Maker struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
}

type Director struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id"`
	Name     string `json:"name"`
}

// Movie is the core domain movie model.
type Movie struct {
	Sources       []SourceID        `json:"sources,omitempty"`
	FieldSources  map[string]string `json:"field_sources,omitempty"`
	RatingSource  string            `json:"rating_source,omitempty"`
	RatingMax     float64           `json:"rating_max,omitempty"`
	ID            string            `json:"id"`
	Code          string            `json:"code"`
	Title         string            `json:"title"`
	OriginTitle   string            `json:"origin_title"`
	Plot          string            `json:"plot,omitempty"`
	ReleaseDate   string            `json:"release_date"`
	Duration      int               `json:"duration"`
	Rating        float64           `json:"rating"`
	Thumbnail     string            `json:"thumbnail"`
	Cover         string            `json:"cover"`
	PreviewImages []PreviewImage    `json:"preview_images"`
	PreviewVideo  string            `json:"preview_video"`
	MagnetsCount  int               `json:"magnets_count"`
	HasSubtitle   bool              `json:"has_subtitle"`
	HasUncensored bool              `json:"has_uncensored,omitempty"`
	HasCracked    bool              `json:"has_cracked,omitempty"`
	HasPreview    bool              `json:"has_preview"`
	Actors        []Actor           `json:"actors"`
	Tags          []Tag             `json:"tags"`
	Series        *Series           `json:"series,omitempty"`
	Maker         *Maker            `json:"maker,omitempty"`
	Director      *Director         `json:"director,omitempty"`
}
