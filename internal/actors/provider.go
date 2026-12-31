package actors

import (
	"context"
	"errors"
)

// ErrProviderNotFound means an actor data source has no record for the name.
var ErrProviderNotFound = errors.New("actor provider not found")

// Profile is the richer actor record an ActorProvider can supply.
type Profile struct {
	Name         string
	Summary      string
	Birthday     string
	Height       int
	CupSize      string
	Measurements string
	BloodType    string
	Nationality  string
	Hobby        string
	Skill        string
	DebutDate    string
	SourceURL    string
	SourceID     string
	// Avatar is the source's explicit portrait for the actor. Images is the
	// gallery and must not be used as an avatar fallback.
	Avatar  string
	Aliases []string
	Images  []string
}

// Provider is an actor data source keyed by name (metatube ActorProvider-like).
type Provider interface {
	// Name identifies the source, e.g. "avactress".
	Name() string
	// Lookup resolves an actor profile by (display) name; ErrProviderNotFound
	// when the source has no matching actor.
	Lookup(ctx context.Context, name string) (*Profile, error)
}

// Work is one title in an actor's external filmography.
type Work struct {
	Code        string `json:"code"`
	Title       string `json:"title"`
	Cover       string `json:"cover,omitempty"`
	ReleaseDate string `json:"release_date,omitempty"`
	SourceURL   string `json:"source_url,omitempty"`
	InLibrary   bool   `json:"in_library,omitempty"`
	LibraryID   int    `json:"library_id,omitempty"`
	Favorite    bool   `json:"favorite,omitempty"`
}

// WorksRequest identifies the actor whose filmography is requested. Providers
// prefer the shared FANZA actress id and fall back to searching the names.
type WorksRequest struct {
	FanzaID string
	Names   []string
}

// WorksPage is one page of an actor's filmography after merging library works.
type WorksPage struct {
	Works             []Work `json:"works"`
	Total             int    `json:"total"`
	InLibraryTotal    int    `json:"in_library_total"`
	NotInLibraryTotal int    `json:"not_in_library_total"`
	Page              int    `json:"page"`
	Limit             int    `json:"limit"`
	Provider          string `json:"provider,omitempty"`
	Syncing           bool   `json:"syncing,omitempty"`
}

// WorksProvider is an actor source that can also list the actor's filmography.
type WorksProvider interface {
	Provider
	Works(ctx context.Context, req WorksRequest, page, limit int) (*WorksPage, error)
}
