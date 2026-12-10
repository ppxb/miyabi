package javdb

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
	"golang.org/x/net/html"
)

// ActorWorksPage lists one page of an actor's works from JavDB's public actor
// page. Background actor checks use this page so the App API stays reserved for
// user-initiated catalogue calls.
func (c *Client) ActorWorksPage(ctx context.Context, actorID string, page int) ([]domain.Movie, bool, error) {
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		return nil, false, errors.New("JavDB actor id is required")
	}
	if page <= 0 {
		page = 1
	}
	var params url.Values
	if page > 1 {
		params = url.Values{"page": {strconv.Itoa(page)}}
	}
	body, err := c.fetchWebHTML(ctx, "/actors/"+url.PathEscape(actorID), params)
	if err != nil {
		return nil, false, err
	}
	return parseActorWorksPage(body)
}

// parseActorWorksPage reads the movie grid every JavDB actor page uses. Items
// without a catalogue number are skipped: the number is the cross-source
// identity, so a code-less row could not be deduplicated against FANZA.
func parseActorWorksPage(body []byte) ([]domain.Movie, bool, error) {
	document, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	hasMore := htmlFind(document, isActorNextPageLink) != nil
	list := htmlFind(document, func(n *html.Node) bool {
		return htmlIsElement(n, "div") && htmlHasClass(n, "movie-list")
	})
	if list == nil {
		return nil, false, errors.New("JavDB actor page layout changed: movie list not found")
	}

	boxes := htmlFindAll(list, func(n *html.Node) bool {
		return htmlIsElement(n, "a") && htmlHasClass(n, "box")
	})
	movies := make([]domain.Movie, 0, len(boxes))
	for _, box := range boxes {
		id := webMovieID(htmlAttr(box, "href"))
		if id == "" {
			continue
		}
		titleNode := htmlFind(box, func(n *html.Node) bool {
			return htmlIsElement(n, "div") && htmlHasClass(n, "video-title")
		})
		code := ""
		if titleNode != nil {
			if strong := htmlFind(titleNode, func(n *html.Node) bool {
				return htmlIsElement(n, "strong")
			}); strong != nil {
				code = strings.TrimSpace(htmlText(strong))
			}
		}
		if code == "" {
			continue
		}
		title := strings.TrimSpace(htmlAttr(box, "title"))
		if title == "" && titleNode != nil {
			title = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(htmlText(titleNode)), code))
		}
		cover := ""
		if image := htmlFind(box, func(n *html.Node) bool { return htmlIsElement(n, "img") }); image != nil {
			cover = htmlAttr(image, "src")
		}
		releaseDate := ""
		if meta := htmlFind(box, func(n *html.Node) bool {
			return htmlIsElement(n, "div") && htmlHasClass(n, "meta")
		}); meta != nil {
			releaseDate = strings.TrimSpace(htmlText(meta))
			if !webDatePattern.MatchString(releaseDate) {
				releaseDate = ""
			}
		}
		movies = append(movies, domain.Movie{
			Sources:     []domain.SourceID{{Provider: "javdb", ID: id}},
			ID:          id,
			Code:        code,
			Title:       title,
			Cover:       cover,
			Thumbnail:   cover,
			ReleaseDate: releaseDate,
		})
	}
	return movies, hasMore, nil
}

func isActorNextPageLink(node *html.Node) bool {
	return htmlIsElement(node, "a") &&
		(htmlHasClass(node, "pagination-next") || htmlAttr(node, "rel") == "next")
}
