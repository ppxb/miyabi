package providers

import (
	"regexp"
	"strings"
	"time"

	"github.com/ppxb/miyabi/internal/htmlx"
	"golang.org/x/net/html"
)

var date = regexp.MustCompile(`\d{4}[-/]\d{2}[-/]\d{2}`)

func releaseDate(s string) string {
	s = strings.ReplaceAll(date.FindString(s), "/", "-")
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return ""
	}
	return s
}

func metaContent(doc *html.Node, property string) string {
	return htmlx.Attr(htmlx.First(doc, func(n *html.Node) bool { return n.Data == "meta" && htmlx.Attr(n, "property") == property }), "content")
}
