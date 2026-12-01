package actors

import (
	"golang.org/x/net/html"

	"github.com/ppxb/miyabi/internal/htmlx"
)

func attr(n *html.Node, key string) string { return htmlx.Attr(n, key) }

func hasClass(n *html.Node, name string) bool { return htmlx.HasClass(n, name) }

func nodes(n *html.Node, match func(*html.Node) bool) []*html.Node { return htmlx.Nodes(n, match) }

func first(n *html.Node, match func(*html.Node) bool) *html.Node { return htmlx.First(n, match) }

func tag(n *html.Node, name string) *html.Node { return htmlx.Tag(n, name) }

func elementByID(n *html.Node, id string) *html.Node { return htmlx.ElementByID(n, id) }

func text(n *html.Node) string { return htmlx.Text(n) }

func integer(s string) int { return htmlx.Integer(s) }
