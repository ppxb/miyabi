package javdb

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
)

// Search searches JavDB's movie catalogue. JavDB only serves search to
// signed-in accounts, so an unconfigured or expired account reports a login
// error instead of a generic upstream failure.
func (c *Client) Search(ctx context.Context, keyword string, options domain.SearchOptions) ([]domain.Movie, error) {
	params, err := buildSearchParams(keyword, options)
	if err != nil {
		return nil, err
	}
	// getJSONWithAuth keeps anonymous callers working by skipping the token;
	// search itself must require a signed-in account.
	if err := c.EnsureLogin(ctx); err != nil {
		return nil, err
	}
	var data wireMoviesData
	if err := c.getJSONWithAuth(ctx, "/api/v1/advanced_search", params, &data); err != nil {
		return nil, err
	}
	return moviesFromWire(ctx, data.Movies)
}

func buildSearchParams(keyword string, options domain.SearchOptions) (url.Values, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return nil, errors.New("JavDB search keyword is required")
	}
	if options.Page <= 0 {
		options.Page = 1
	}

	// advanced_search keeps single-character CJK queries working; /api/v2/search
	// returns no movies for queries such as "母".
	params := url.Values{
		"q":    {keyword},
		"page": {strconv.Itoa(options.Page)},
	}
	if options.Limit > 0 {
		params.Set("limit", strconv.Itoa(options.Limit))
	}
	return params, nil
}
