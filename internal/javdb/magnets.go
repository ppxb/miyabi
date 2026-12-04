package javdb

import (
	"context"
	"errors"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/magnet"
)

// Magnets returns the magnets embedded in the public movie detail page.
// JavDB no longer serves the anonymous /api/v4/movies/{id}/magnets endpoint;
// its detail page remains the only anonymous source of magnet links.
func (c *Client) Magnets(ctx context.Context, movieID string) ([]domain.Magnet, error) {
	movieID = strings.TrimSpace(movieID)
	if movieID == "" {
		return nil, errors.New("JavDB movie ID is required")
	}
	detail, err := c.movieDetailFromWeb(ctx, movieID, true)
	if err != nil {
		return nil, err
	}
	return detail.Magnets, nil
}

// MagnetSource adapts the client to magnet.Source. It only queries when the
// caller supplies a JavDB id; otherwise it is skipped so the aggregator ignores
// it without counting a failure.
type MagnetSource struct{ client *Client }

func NewMagnetSource(client *Client) *MagnetSource { return &MagnetSource{client: client} }

func (*MagnetSource) Name() string { return domain.MagnetSourceJavDB }

func (s *MagnetSource) Find(ctx context.Context, ref domain.MovieRef) ([]domain.Magnet, error) {
	if strings.TrimSpace(ref.JavdbID) == "" {
		return nil, magnet.ErrSkipped
	}
	return s.client.Magnets(ctx, ref.JavdbID)
}
