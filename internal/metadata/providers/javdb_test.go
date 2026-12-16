package providers

import (
	"context"
	"errors"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/metadata"
)

type javdbStub struct {
	searched    string
	refreshes   int
	detail      domain.MovieDetail
	details     int
	err         error
	requestedID string
}

func (s *javdbStub) SearchJavDBMovieID(_ context.Context, code string) (string, error) {
	s.searched = code
	return s.detail.ID, s.err
}

func (s *javdbStub) CatalogueDetail(_ context.Context, id string) (domain.MovieDetail, error) {
	s.details++
	s.requestedID = id
	return s.detail, s.err
}

func (s *javdbStub) RefreshCatalogueDetail(ctx context.Context, id string) (domain.MovieDetail, error) {
	s.refreshes++
	return s.CatalogueDetail(ctx, id)
}

func (*javdbStub) Media(context.Context, string) (domain.Media, error) { return domain.Media{}, nil }

func TestJavDBKnownIDFetchesCatalogueDetail(t *testing.T) {
	s := &javdbStub{detail: domain.MovieDetail{Movie: domain.Movie{ID: "known", Code: "ABP-123", Title: "Title", Cover: "cover",
		Actors: []domain.Actor{{ID: "actor", Name: "Actor"}}, Tags: []domain.Tag{{ID: "tag", Name: "Tag"}}, Maker: &domain.Maker{ID: "maker", Name: "Studio"}}}}
	m, err := NewJavDB(s).Fetch(t.Context(), domain.MovieRef{Code: "ABP-123", JavdbID: "known"})
	if err != nil || s.details != 1 || s.requestedID != "known" || m.Detail.Sources[0].Provider != "javdb" || m.Detail.Actors[0].Provider != "javdb" || m.Images[0].Provider != "javdb" {
		t.Fatalf("result=%+v err=%v", m, err)
	}
	if s.detail.Actors[0].Provider != "" || s.detail.Tags[0].Provider != "" || s.detail.Maker.Provider != "" {
		t.Fatal("catalogue cache mutated")
	}
}

func TestJavDBRefreshRequestsFreshCatalogueDetail(t *testing.T) {
	s := &javdbStub{detail: domain.MovieDetail{Movie: domain.Movie{ID: "known", Code: "IPZZ-960", Title: "JavDB title"}}}
	m, err := NewJavDB(s).Fetch(t.Context(), domain.MovieRef{Code: "IPZZ-960", JavdbID: "known", Refresh: true})
	if err != nil || s.refreshes != 1 || m.Detail.Title != "JavDB title" {
		t.Fatalf("JavDB refresh skipped: %+v %v", m, err)
	}
}

func TestJavDBWithoutIDIsMetadataMiss(t *testing.T) {
	s := &javdbStub{}
	_, err := NewJavDB(s).Fetch(t.Context(), domain.MovieRef{Code: "ABP-123"})
	if !errors.Is(err, metadata.ErrNotApplicable) || !errors.Is(err, metadata.ErrNotFound) || s.details != 0 || s.searched != "" {
		t.Fatalf("missing id error = %v, detail calls = %d", err, s.details)
	}
	_, err = NewJavDB(s).Fetch(t.Context(), domain.MovieRef{Code: "ABP-123", SearchJavDB: true})
	if !errors.Is(err, metadata.ErrNotFound) || errors.Is(err, metadata.ErrNotApplicable) || s.searched != "ABP-123" {
		t.Fatalf("empty search was treated as a skipped lookup: %v", err)
	}
}

func TestJavDBInteractiveLookupVerifiesDetail(t *testing.T) {
	s := &javdbStub{detail: domain.MovieDetail{Movie: domain.Movie{ID: "found", Code: "ABP-123", Title: "Title"}}}
	ref := domain.MovieRef{Code: "abp-123", SearchJavDB: true}
	result, err := NewJavDB(s).Fetch(t.Context(), ref)
	if err != nil || s.searched != "ABP-123" || s.requestedID != "found" || result.Detail.Sources[0].ID != "found" {
		t.Fatalf("search=%q detail=%q result=%+v err=%v", s.searched, s.requestedID, result, err)
	}
	s.detail.Code = "ABP-124"
	if _, err := NewJavDB(s).Fetch(t.Context(), ref); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatal("accepted a different movie after searching by code")
	}
}

func TestJavDBDetailCannotOverrideConfirmedNumber(t *testing.T) {
	s := &javdbStub{detail: domain.MovieDetail{Movie: domain.Movie{ID: "known", Code: "ABP-124", Title: "Wrong movie"}}}
	_, err := NewJavDB(s).Fetch(t.Context(), domain.MovieRef{Code: "ABP-123", JavdbID: "known"})
	if !errors.Is(err, metadata.ErrNotFound) {
		t.Fatal("wrong movie accepted")
	}
}
