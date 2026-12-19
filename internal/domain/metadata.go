package domain

// SourceID belongs to one provider; it is never a JavDB discovery ID implicitly.
type SourceID struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

// CoverLayout distinguishes a single composition from a front/back jacket.
type CoverLayout string

const (
	CoverSingle CoverLayout = "single"
	CoverJacket CoverLayout = "jacket"
)

// ImageCandidate describes a source image's intended use before downloading it.
type ImageCandidate struct {
	Provider  string      `json:"provider" xml:"provider,attr"`
	URL       string      `json:"url" xml:",chardata"`
	Thumbnail string      `json:"thumbnail,omitempty" xml:"thumbnail,attr,omitempty"`
	Role      string      `json:"role" xml:"role,attr"` // cover, poster, preview or avatar
	Layout    CoverLayout `json:"layout,omitempty" xml:"layout,attr,omitempty"`
	Width     int         `json:"width,omitempty" xml:"width,attr,omitempty"`
	Height    int         `json:"height,omitempty" xml:"height,attr,omitempty"`
}

// MovieMetadata is independent of ownership and media-file indexing.
type MovieMetadata struct {
	Detail MovieDetail      `json:"detail"`
	Images []ImageCandidate `json:"images"`
	// FemaleCast is the actress list confirmed by a female-only source (avwho).
	// It disambiguates cross-language actor merges and is not exported as movie data.
	FemaleCast []string `json:"female_cast,omitempty"`
	// MaleActors are male performers dropped from the actress cast; scrapes use
	// them to correct legacy actor rows without exposing them as cast.
	MaleActors []Actor `json:"-"`
}

// MetadataSnapshot records the videos exported for a movie in one library source.
// Videos is a fingerprint of the video identities, names, locations, sizes, and hashes.
type MetadataSnapshot struct {
	Code          string `json:"code,omitempty"`
	AccountID     string `json:"account_id"`
	DirectoryID   string `json:"directory_id"`
	Videos        string `json:"videos"`
	PosterVersion int    `json:"poster_version,omitempty"`
}
