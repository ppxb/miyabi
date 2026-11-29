package domain

// MovieRef uniquely identifies a movie reference across different metadata sources.
type MovieRef struct {
	Refresh bool   `json:"refresh,omitempty"`
	Code    string `json:"code"`
	Zone    Zone   `json:"zone,omitempty"`
	// JavdbID carries a known JavDB catalogue id so the JavDB magnet source can
	// query opportunistically; empty means "no JavDB id, skip".
	JavdbID string `json:"javdb_id,omitempty"`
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
	NameZHT    string `json:"name_zht"`
	CategoryID string `json:"category_id"`
}

// TagOption is a content tag or a browse option such as year or resource type.
type TagOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TagCategory groups the taxonomy returned by metadata providers.
type TagCategory struct {
	ID   string      `json:"id"`
	Name string      `json:"name"`
	Tags []TagOption `json:"tags"`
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
