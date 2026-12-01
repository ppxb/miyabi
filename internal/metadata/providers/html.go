package providers

import (
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"

	"github.com/ppxb/miyabi/internal/htmlx"
)

func attr(n *html.Node, key string) string { return htmlx.Attr(n, key) }

func hasClass(n *html.Node, name string) bool { return htmlx.HasClass(n, name) }

func nodes(n *html.Node, match func(*html.Node) bool) []*html.Node { return htmlx.Nodes(n, match) }

func first(n *html.Node, match func(*html.Node) bool) *html.Node { return htmlx.First(n, match) }

func tag(n *html.Node, name string) *html.Node { return htmlx.Tag(n, name) }

func class(n *html.Node, name string) *html.Node { return htmlx.Class(n, name) }

func text(n *html.Node) string { return htmlx.TextSkippingHidden(n) }

func rawText(n *html.Node) string { return htmlx.RawText(n) }

func absolute(base, ref string) string { return htmlx.Absolute(base, ref) }

func integer(s string) int { return htmlx.IntegerPrefix(s) }

var date = regexp.MustCompile(`\d{4}[-/]\d{2}[-/]\d{2}`)

func releaseDate(s string) string {
	s = strings.ReplaceAll(date.FindString(s), "/", "-")
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return ""
	}
	return s
}
