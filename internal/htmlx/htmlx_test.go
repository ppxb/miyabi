package htmlx

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func parse(t *testing.T, source string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestTextVariants(t *testing.T) {
	doc := parse(t, `<html><body>
<script>junk</script>
<style>.card{color:red}</style>
<div class="card">Hello   <span style="display:none">hidden</span> world</div>
<span style=" zoom: 0.01 ">tiny</span>
<div style="zoom:0.010000">tiny too</div>
</body></html>`)

	if got := Text(doc); got != "Hello hidden world tiny tiny too" {
		t.Fatalf("Text = %q", got)
	}
	if got := TextSkippingHidden(doc); got != "Hello world" {
		t.Fatalf("TextSkippingHidden = %q", got)
	}
	raw := RawText(doc)
	if !strings.Contains(raw, "junk") || !strings.Contains(raw, ".card{color:red}") || !strings.Contains(raw, "Hello   ") || !strings.Contains(raw, "hidden") {
		t.Fatalf("RawText = %q", raw)
	}
}

func TestFirstOnlyMatchesElementsButFindDoesNot(t *testing.T) {
	doc := parse(t, `<html><body><div id="x">text</div></body></html>`)
	isText := func(n *html.Node) bool { return n.Type == html.TextNode }
	if got := Find(doc, isText); got == nil || got.Type != html.TextNode {
		t.Fatalf("Find text node = %+v", got)
	}
	if got := First(doc, isText); got != nil {
		t.Fatalf("First matched a non-element node: %+v", got)
	}
}

func TestAbsolute(t *testing.T) {
	if got := Absolute("https://example.com/a/", "/img/x.jpg"); got != "https://example.com/img/x.jpg" {
		t.Fatalf("Absolute = %q", got)
	}
	if got := Absolute("https://example.com/", ""); got != "" {
		t.Fatalf("Absolute empty ref = %q", got)
	}
}

func TestIntegerVariants(t *testing.T) {
	if got := Integer("B:88(Gカップ)"); got != 88 {
		t.Fatalf("Integer = %d", got)
	}
	if got := Integer("23.5"); got != 23 {
		t.Fatalf("Integer fractional = %d", got)
	}
	if got := IntegerPrefix("23.5"); got != 0 {
		t.Fatalf("IntegerPrefix fractional = %d, want the legacy 0", got)
	}
}

func TestClassMatching(t *testing.T) {
	div := Tag(parse(t, `<div class="a b">x</div>`), "div")
	if div == nil || !HasClass(div, "b") || !HasClassToken(div, "b") {
		t.Fatalf("class matching failed: %+v", div)
	}
	if HasClassToken(div, "a b") {
		t.Fatal("HasClassToken accepted a partial value")
	}
	if !HasClass(div, "a b") {
		t.Fatal("HasClass must keep its substring matching behavior")
	}
}
