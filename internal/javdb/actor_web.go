package javdb

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/ppxb/miyabi/internal/domain"
	"github.com/ppxb/miyabi/internal/htmlx"
	"golang.org/x/net/html"
)

var actorIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ActorWorksPage lists one page of an actor's works from JavDB's public actor
// page. Background actor checks use this page so the App API stays reserved for
// user-initiated catalogue calls.
func (c *Client) ActorWorksPage(ctx context.Context, actorID string, page int) ([]domain.Movie, bool, error) {
	actorID = strings.TrimSpace(actorID)
	if actorID == "" {
		return nil, false, errors.New("JavDB actor id is required")
	}
	if !actorIDPattern.MatchString(actorID) {
		return nil, false, errors.New("JavDB actor id is invalid")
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
	return parseActorWorksPage(body, page)
}

// parseActorWorksPage reads the movie grid every JavDB actor page uses. Items
// without a catalogue number are skipped: the number is the cross-source
// identity, so a code-less row could not be deduplicated against FANZA.
func parseActorWorksPage(body []byte, page int) ([]domain.Movie, bool, error) {
	document, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	hasMore := actorHasNextPage(document, page)
	list := htmlx.Find(document, func(n *html.Node) bool {
		return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "movie-list")
	})
	if list == nil {
		return nil, false, errors.New("JavDB actor page layout changed: movie list not found")
	}
	cards := htmlx.FindAll(list, func(n *html.Node) bool {
		return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "item")
	})
	boxes := htmlx.FindAll(list, func(n *html.Node) bool {
		return htmlx.IsElement(n, "a") && htmlx.HasClassToken(n, "box")
	})
	if len(cards) > 0 && len(boxes) == 0 {
		return nil, false, errors.New("JavDB actor page layout changed: movie cards not found")
	}
	hasTitle := false
	for _, box := range boxes {
		if htmlx.Find(box, func(n *html.Node) bool {
			return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "video-title")
		}) != nil {
			hasTitle = true
			break
		}
	}
	if len(boxes) > 0 && !hasTitle {
		return nil, false, errors.New("JavDB actor page layout changed: movie title not found")
	}
	hasMovieLink := false
	for _, box := range boxes {
		if webMovieID(htmlx.Attr(box, "href")) != "" {
			hasMovieLink = true
			break
		}
	}
	if len(boxes) > 0 && !hasMovieLink {
		return nil, false, errors.New("JavDB actor page layout changed: movie links not found")
	}

	movies := make([]domain.Movie, 0, len(boxes))
	for _, box := range boxes {
		id := webMovieID(htmlx.Attr(box, "href"))
		if id == "" {
			continue
		}
		titleNode := htmlx.Find(box, func(n *html.Node) bool {
			return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "video-title")
		})
		code := ""
		if titleNode != nil {
			if strong := htmlx.Find(titleNode, func(n *html.Node) bool {
				return htmlx.IsElement(n, "strong")
			}); strong != nil {
				code = strings.TrimSpace(htmlx.RawText(strong))
			}
		}
		if code == "" {
			continue
		}
		title := strings.TrimSpace(htmlx.Attr(box, "title"))
		if title == "" && titleNode != nil {
			title = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(htmlx.RawText(titleNode)), code))
		}
		cover := ""
		if image := htmlx.Find(box, func(n *html.Node) bool { return htmlx.IsElement(n, "img") }); image != nil {
			cover = htmlx.Attr(image, "src")
		}
		releaseDate := ""
		if meta := htmlx.Find(box, func(n *html.Node) bool {
			return htmlx.IsElement(n, "div") && htmlx.HasClassToken(n, "meta")
		}); meta != nil {
			releaseDate = strings.TrimSpace(htmlx.RawText(meta))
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

// actorHasNextPage reports whether the pagination link points past page.
// Disabled, empty, and self-referencing links are ignored so the last page does
// not cause a retry loop.
func actorHasNextPage(document *html.Node, page int) bool {
	for _, node := range htmlx.FindAll(document, isActorNextPageLink) {
		if htmlHasAttr(node, "disabled") || htmlx.HasClassToken(node, "disabled") {
			continue
		}
		href := strings.TrimSpace(htmlx.Attr(node, "href"))
		if href == "" || href == "#" {
			continue
		}
		parsed, err := url.Parse(href)
		if err != nil {
			continue
		}
		raw := parsed.Query().Get("page")
		if parsed.Path == "" && raw == "" {
			continue
		}
		if raw == "" {
			return true
		}
		next, err := strconv.Atoi(raw)
		if err != nil {
			return true
		}
		if next > page {
			return true
		}
	}
	return false
}

func isActorNextPageLink(node *html.Node) bool {
	return htmlx.IsElement(node, "a") &&
		(htmlx.HasClassToken(node, "pagination-next") || htmlx.Attr(node, "rel") == "next")
}

func htmlHasAttr(node *html.Node, key string) bool {
	if node == nil {
		return false
	}
	for _, attr := range node.Attr {
		if attr.Key == key {
			return true
		}
	}
	return false
}
