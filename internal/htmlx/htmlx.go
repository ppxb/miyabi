// Package htmlx holds the small HTML traversal helpers shared by the scrapers.
package htmlx

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// Attr returns the value of the first attribute named key, or "" when the
// node or the attribute is missing.
func Attr(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// HasClass reports whether the class attribute contains name as a token.
func HasClass(n *html.Node, name string) bool {
	return strings.Contains(" "+Attr(n, "class")+" ", " "+name+" ")
}

// HasClassToken reports whether name is exactly one of the whitespace-delimited
// class fields.
func HasClassToken(n *html.Node, name string) bool {
	for _, field := range strings.Fields(Attr(n, "class")) {
		if field == name {
			return true
		}
	}
	return false
}

// Nodes returns every element node matching match, in document order.
func Nodes(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var result []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode && match(n) {
			result = append(result, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return result
}

// First returns the first element node matching match, or nil.
func First(n *html.Node, match func(*html.Node) bool) *html.Node {
	var found *html.Node
	var walk func(*html.Node) bool
	walk = func(node *html.Node) bool {
		if node == nil {
			return false
		}
		if node.Type == html.ElementNode && match(node) {
			found = node
			return true
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(n)
	return found
}

// Find returns the first node matching match, element or not. The match
// function decides what counts as a hit.
func Find(n *html.Node, match func(*html.Node) bool) *html.Node {
	if n == nil {
		return nil
	}
	if match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := Find(c, match); found != nil {
			return found
		}
	}
	return nil
}

// FindAll returns every node matching match, element or not.
func FindAll(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var found []*html.Node
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if match(current) {
			found = append(found, current)
		}
		for c := current.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return found
}

// Tag returns the first element with the given tag name.
func Tag(n *html.Node, name string) *html.Node {
	return First(n, func(n *html.Node) bool { return n.Data == name })
}

// Class returns the first element whose class contains name.
func Class(n *html.Node, name string) *html.Node {
	return First(n, func(n *html.Node) bool { return HasClass(n, name) })
}

// ElementByID returns the first element whose id attribute equals id.
func ElementByID(n *html.Node, id string) *html.Node {
	return First(n, func(n *html.Node) bool { return Attr(n, "id") == id })
}

// IsElement reports whether n is an element with the given tag name,
// case-insensitively.
func IsElement(n *html.Node, tag string) bool {
	return n.Type == html.ElementNode && strings.EqualFold(n.Data, tag)
}

// Text collects the text below n, skipping script/style and collapsing
// whitespace.
func Text(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Data == "script" || n.Data == "style" {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// TextSkippingHidden is Text that also skips display:none and zoom:0.01
// subtrees.
func TextSkippingHidden(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		style := strings.ReplaceAll(Attr(n, "style"), " ", "")
		if n.Data == "script" || n.Data == "style" || strings.Contains(style, "display:none") || strings.Contains(style, "zoom:0.01") {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// RawText concatenates the text nodes below n without filtering or collapsing
// whitespace.
func RawText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// Absolute resolves ref against base, returning "" when either URL is invalid.
func Absolute(base, ref string) string {
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	b, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return b.ResolveReference(u).String()
}

var (
	integerPattern = regexp.MustCompile(`\d+`)
	numberPattern  = regexp.MustCompile(`\d+(?:\.\d+)?`)
)

// Integer parses the first run of digits in s, returning 0 when there is none.
func Integer(s string) int {
	v, _ := strconv.Atoi(integerPattern.FindString(s))
	return v
}

// IntegerPrefix parses the first number in s, which may carry a fractional
// part. Atoi then fails on the fraction and yields 0, which keeps the metadata
// providers' original parsing behavior for such inputs.
func IntegerPrefix(s string) int {
	v, _ := strconv.Atoi(numberPattern.FindString(s))
	return v
}

var (
	japaneseDatePrefix = regexp.MustCompile(`^(\d{4})年(\d{1,2})月(\d{1,2})日`)
	japaneseDateInText = regexp.MustCompile(`(\d{4})年\s*(\d{1,2})月\s*(\d{1,2})日`)
)

// JapaneseDate reads a date at the start of a field, ignoring a trailing age or label.
func JapaneseDate(value string) string {
	return formatJapaneseDate(japaneseDatePrefix.FindStringSubmatch(strings.TrimSpace(value)))
}

// FindJapaneseDate also accepts dates embedded in prose with spaces after 年 and 月.
func FindJapaneseDate(value string) string {
	return formatJapaneseDate(japaneseDateInText.FindStringSubmatch(value))
}

func formatJapaneseDate(parts []string) string {
	if parts == nil {
		return ""
	}
	return fmt.Sprintf("%s-%02d-%02d", parts[1], Integer(parts[2]), Integer(parts[3]))
}
